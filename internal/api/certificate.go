package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

const (
	certHMACStateKey = "cert_hmac_secret_v1"
	certIssuer       = "chanshui.dev"
)

// CertMeta carries cryptographic provenance metadata attached to completed
// reports so third parties can verify authenticity and detect tampering.
type CertMeta struct {
	CertNo    string `json:"cert_no"`
	Sig       string `json:"sig"`
	VerifyURL string `json:"verify_url"`
	IssuedAt  string `json:"issued_at"`
	ExpiresAt int64  `json:"expires_at"`
	Issuer    string `json:"issuer"`
}

type persistedCertSecret struct {
	Secret string `json:"secret"`
}

func loadOrCreateCertSecret(store *history.Store) (string, error) {
	if store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		raw, err := store.LoadRuntimeState(ctx, certHMACStateKey)
		cancel()
		if err == nil && len(raw) > 0 {
			var st persistedCertSecret
			if json.Unmarshal(raw, &st) == nil && len(st.Secret) >= 32 {
				return st.Secret, nil
			}
			// Support bare JSON string if stored directly.
			var plain string
			if json.Unmarshal(raw, &plain) == nil && len(plain) >= 32 {
				return plain, nil
			}
		}
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("cert secret generation: %w", err)
	}
	secret := hex.EncodeToString(buf[:])
	if store != nil {
		if encoded, err := json.Marshal(persistedCertSecret{Secret: secret}); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = store.SaveRuntimeState(ctx, certHMACStateKey, encoded)
			cancel()
		}
	}
	return secret, nil
}

// certNo formats a deterministic certificate number "CS-YYYYMMDD-<8HEX>".
func certNo(createdAt, reportID string) string {
	datePart := time.Now().UTC().Format("20060102")
	raw := strings.TrimSpace(createdAt)
	if raw != "" {
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			datePart = ts.UTC().Format("20060102")
		} else if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			datePart = ts.UTC().Format("20060102")
		}
	}
	prefix := strings.ToUpper(strings.TrimSpace(reportID))
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	return "CS-" + datePart + "-" + prefix
}

// certSig computes a deterministic 16-char lowercase hex HMAC-SHA256 signature
// binding the report identity, timestamp, model, total score, and scoring version.
func certSig(secret, reportID, createdAt, model string, totalScore int, scoringVersion string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "v1|%s|%s|%s|%d|%s", reportID, createdAt, model, totalScore, scoringVersion)
	return hex.EncodeToString(mac.Sum(nil))[:16]
}

func extractCertFields(verdict json.RawMessage) (score int, mode string, scoringVersion string, hasScore bool) {
	var doc struct {
		ScoringVersion string `json:"scoring_version"`
		Total          *struct {
			Score *int   `json:"score"`
			Mode  string `json:"mode"`
		} `json:"total"`
	}
	if len(verdict) == 0 || json.Unmarshal(verdict, &doc) != nil {
		return 0, "", "", false
	}
	scoringVersion = doc.ScoringVersion
	if doc.Total != nil {
		mode = doc.Total.Mode
		if doc.Total.Score != nil {
			score = *doc.Total.Score
			hasScore = true
		}
	}
	return score, mode, scoringVersion, hasScore
}

func extractLegacyTotalScore(verdict json.RawMessage) (int, bool) {
	var doc struct {
		GPTOfficial *struct {
			LegacyTotalScore *int `json:"legacy_total_score"`
		} `json:"gpt_official"`
	}
	if len(verdict) == 0 || json.Unmarshal(verdict, &doc) != nil {
		return 0, false
	}
	if doc.GPTOfficial == nil || doc.GPTOfficial.LegacyTotalScore == nil {
		return 0, false
	}
	return *doc.GPTOfficial.LegacyTotalScore, true
}

func certVerifyURL(reportID, sig string) string {
	return fmt.Sprintf("https://%s/history?id=%s&verify=%s", certIssuer, reportID, sig)
}

func (s *Server) buildCertMeta(reportID, createdAt, model, status string, expiresAt int64, verdict json.RawMessage) *CertMeta {
	if status != "done" && status != "partial" {
		return nil
	}
	if s == nil || s.certSecret == "" || !history.ValidReportID(reportID) {
		return nil
	}
	score, _, scoringVersion, _ := extractCertFields(verdict)
	sig := certSig(s.certSecret, reportID, createdAt, model, score, scoringVersion)
	return &CertMeta{
		CertNo:    certNo(createdAt, reportID),
		Sig:       sig,
		VerifyURL: certVerifyURL(reportID, sig),
		IssuedAt:  createdAt,
		ExpiresAt: expiresAt,
		Issuer:    certIssuer,
	}
}

type reportLookup struct {
	ReportID  string
	Model     string
	CreatedAt string
	Status    string
	ExpiresAt int64
	Verdict   json.RawMessage
}

func (s *Server) lookupReportForCert(id string) (*reportLookup, int) {
	if t := s.find(id); t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.refreshUsageLocked()
		if t.ExpiresAt <= time.Now().Unix() {
			return nil, http.StatusGone
		}
		verdict, _ := json.Marshal(t.Verdict)
		if reconciled, _, changed := reconcileGPTVerdictJSON(t.Model, verdict); changed {
			verdict = reconciled
		}
		return &reportLookup{
			ReportID:  t.ID,
			Model:     t.Model,
			CreatedAt: t.CreatedAt,
			Status:    t.Status,
			ExpiresAt: t.ExpiresAt,
			Verdict:   verdict,
		}, http.StatusOK
	}
	if s.store != nil {
		if rec, err := s.store.GetByReportID(id); err == nil {
			if rec.ExpiresAt <= time.Now().Unix() {
				return nil, http.StatusGone
			}
			verdict := rec.Verdict
			if reconciled, _, changed := reconcileGPTVerdictJSON(rec.Model, verdict); changed {
				verdict = reconciled
			}
			return &reportLookup{
				ReportID:  rec.ReportID,
				Model:     rec.Model,
				CreatedAt: rec.CreatedAt,
				Status:    rec.Status,
				ExpiresAt: rec.ExpiresAt,
				Verdict:   verdict,
			}, http.StatusOK
		}
	}
	return nil, http.StatusNotFound
}

func (s *Server) verifyReport(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !history.ValidReportID(id) {
		reply(w, http.StatusBadRequest, map[string]any{"verified": false, "tampered": false, "error": "检测 ID 无效"})
		return
	}
	rep, code := s.lookupReportForCert(id)
	if code == http.StatusGone {
		reply(w, http.StatusGone, map[string]any{"verified": false, "tampered": false, "error": "报告已过期"})
		return
	}
	if rep == nil {
		reply(w, http.StatusNotFound, map[string]any{"verified": false, "tampered": false, "error": "报告不存在或已过期（有效期30天）"})
		return
	}
	if rep.Status != "done" && rep.Status != "partial" {
		reply(w, http.StatusConflict, map[string]any{"verified": false, "tampered": false, "status": rep.Status, "error": "检测尚未完成，暂未签发证书"})
		return
	}
	score, mode, scoringVersion, _ := extractCertFields(rep.Verdict)
	expectedSig := certSig(s.certSecret, rep.ReportID, rep.CreatedAt, rep.Model, score, scoringVersion)
	cno := certNo(rep.CreatedAt, rep.ReportID)
	vurl := certVerifyURL(rep.ReportID, expectedSig)

	verified := true
	tampered := false
	superseded := false
	origin, hasOrigin := extractRescoreOrigin(rep.Verdict)
	if gotSig := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sig"))); gotSig != "" {
		verified = len(gotSig) == len(expectedSig) && subtle.ConstantTimeCompare([]byte(gotSig), []byte(expectedSig)) == 1
		if !verified {
			if legacyScore, ok := extractLegacyTotalScore(rep.Verdict); ok && legacyScore != score {
				svs := []string{scoringVersion}
				if hasOrigin && origin.ScoringVersion != scoringVersion {
					svs = append(svs, origin.ScoringVersion)
				}
				for _, sv := range svs {
					legacySig := certSig(s.certSecret, rep.ReportID, rep.CreatedAt, rep.Model, legacyScore, sv)
					if len(gotSig) == len(legacySig) && subtle.ConstantTimeCompare([]byte(gotSig), []byte(legacySig)) == 1 {
						verified = true
						break
					}
				}
			}
		}
		if !verified && hasOrigin {
			for _, sv := range []string{origin.ScoringVersion, scoringVersion} {
				originSig := certSig(s.certSecret, rep.ReportID, rep.CreatedAt, rep.Model, origin.Score, sv)
				if len(gotSig) == len(originSig) && subtle.ConstantTimeCompare([]byte(gotSig), []byte(originSig)) == 1 {
					verified, superseded = true, true
					break
				}
			}
		}
		tampered = !verified
	}
	resp := map[string]any{
		"verified":        verified,
		"tampered":        tampered,
		"superseded":      superseded,
		"issuer":          certIssuer,
		"cert_no":         cno,
		"report_id":       rep.ReportID,
		"model":           rep.Model,
		"score":           score,
		"mode":            mode,
		"scoring_version": scoringVersion,
		"issued_at":       rep.CreatedAt,
		"expires_at":      rep.ExpiresAt,
		"sig":             expectedSig,
		"verify_url":      vurl,
	}
	if superseded {
		resp["original_score"] = origin.Score
		resp["original_scoring_version"] = origin.ScoringVersion
		resp["rescored_at"] = origin.At
	}
	reply(w, http.StatusOK, resp)
}

type rescoreOrigin struct {
	Score          int
	ScoringVersion string
	At             string
}

// extractRescoreOrigin returns the pre-rescore score/scoring_version recorded
// by the historical rescore so certificates issued before it stay verifiable
// (reported as superseded rather than tampered).
func extractRescoreOrigin(verdict json.RawMessage) (rescoreOrigin, bool) {
	var doc struct {
		Rescore *struct {
			FromScore          *int   `json:"from_score"`
			FromScoringVersion string `json:"from_scoring_version"`
			At                 string `json:"at"`
		} `json:"rescore"`
	}
	if len(verdict) == 0 || json.Unmarshal(verdict, &doc) != nil || doc.Rescore == nil || doc.Rescore.FromScore == nil {
		return rescoreOrigin{}, false
	}
	return rescoreOrigin{Score: *doc.Rescore.FromScore, ScoringVersion: doc.Rescore.FromScoringVersion, At: doc.Rescore.At}, true
}

func (s *Server) reportBadge(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !history.ValidReportID(id) {
		reply(w, http.StatusBadRequest, map[string]string{"error": "检测 ID 无效"})
		return
	}
	rep, code := s.lookupReportForCert(id)
	if code == http.StatusGone {
		reply(w, http.StatusGone, map[string]string{"error": "报告已过期"})
		return
	}
	if rep == nil {
		reply(w, http.StatusNotFound, map[string]string{"error": "报告不存在或已过期（有效期30天）"})
		return
	}
	score, _, _, hasScore := extractCertFields(rep.Verdict)
	svg := renderBadgeSVG(rep.Model, score, rep.Status, hasScore)
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(svg))
}

func renderBadgeSVG(model string, score int, status string, hasScore bool) string {
	leftText := certIssuer
	modelClean := strings.TrimSpace(model)
	if modelClean == "" {
		modelClean = "unknown"
	}
	runes := []rune(modelClean)
	if len(runes) > 48 {
		modelClean = string(runes[:45]) + "..."
	}
	var rightText, color string
	if (status == "done" || status == "partial") && hasScore {
		rightText = fmt.Sprintf("%s · %d/100", modelClean, score)
		switch {
		case score >= 85:
			color = "#16a34a"
		case score >= 60:
			color = "#d97706"
		default:
			color = "#dc2626"
		}
	} else {
		rightText = fmt.Sprintf("%s · %s", modelClean, status)
		color = "#64748b"
	}

	leftWidth := 86
	rightWidth := utf8.RuneCountInString(rightText)*7 + 22
	if rightWidth < 96 {
		rightWidth = 96
	}
	totalWidth := leftWidth + rightWidth
	leftCenter := leftWidth * 5
	rightCenter := (leftWidth + rightWidth/2) * 10
	leftEsc := html.EscapeString(leftText)
	rightEsc := html.EscapeString(rightText)
	ariaEsc := html.EscapeString(leftText + ": " + rightText)

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="22" role="img" aria-label="%s">`+
		`<title>%s</title>`+
		`<clipPath id="r"><rect width="%d" height="22" rx="4" fill="#fff"/></clipPath>`+
		`<g clip-path="url(#r)">`+
		`<rect width="%d" height="22" fill="#1e293b"/>`+
		`<rect x="%d" width="%d" height="22" fill="%s"/>`+
		`</g>`+
		`<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" text-rendering="geometricPrecision" font-size="110">`+
		`<text x="%d" y="150" transform="scale(.1)" fill="#f8fafc">%s</text>`+
		`<text x="%d" y="150" transform="scale(.1)" fill="#ffffff" font-weight="600">%s</text>`+
		`</g>`+
		`</svg>`,
		totalWidth, ariaEsc, ariaEsc,
		totalWidth,
		leftWidth, leftWidth, rightWidth, color,
		leftCenter, leftEsc,
		rightCenter, rightEsc,
	)
}
