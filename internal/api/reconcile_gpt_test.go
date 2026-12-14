package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func legacyScreenshotVerdictJSON(t *testing.T, withAntiCheat bool) (json.RawMessage, int) {
	t.Helper()
	// Exact user screenshot reproduction: genuine Codex OAuth GPT-5.4 channel
	// falsely penalized to 0/3 (softland_detected=true) on v0.1.110.
	// Raw weights: fingerprint(36) + injection(13) + tools(10) + web(8) + vision(8) + gpt_official(10) = 85.
	// Without gpt_official: 75/85 -> rescaled score ~88 (or with cache(5): 80/90 -> ~89; let's compute exact legacy score via buildTotal).
	v := Verdict{
		ScoringVersion: "2026-12-13-v11-channel-split",
		Fingerprint:    map[string]any{"family": "gpt", "top_model": "gpt-5.4", "basis": "numeric", "top_prob": 0.9999, "used_outputs": 4},
		Injection:      map[string]any{"score": 10},
		Tools:          map[string]any{"pass": true},
		Web:            map[string]any{"status": "pass", "pass": true, "protocol": "responses"},
		Vision:         map[string]any{"score": 100, "recognized": true},
		Cache:          map[string]any{"pass": true},
		GPTOfficial: map[string]any{
			"model":             "gpt-5.4",
			"status":            "unofficial",
			"service_tier":      "default",
			"softland_detected": true,
			"hard_passed":       1,
			"hard_total":        3,
			"summary":           "检测到非法参数返回 HTTP 200 软着陆/静默忽略，核心协议校验通过 1/3，判定为非官方渠道。",
			"checks": []any{
				map[string]any{
					"name":   "responses_wire",
					"title":  "Responses 原生协议",
					"pass":   true,
					"status": 200,
					"detail": "SSE 协议完整（response.completed，id=resp_02afa16a760737b6016...，in=5071，out=40）",
				},
				map[string]any{
					"name":   "param_strictness",
					"title":  "参数边界校验",
					"pass":   false,
					"status": 200,
					"detail": "越界参数（temperature=99, top_p=5）返回 HTTP 200 静默放行，疑似软着陆伪装",
				},
				map[string]any{
					"name":   "reasoning_effort",
					"title":  "推理参数支持",
					"pass":   false,
					"status": 200,
					"detail": "非法 reasoning.effort=ultra_invalid_tier 返回 HTTP 200，疑似静默忽略或剥离推理参数",
				},
				map[string]any{
					"name":   "service_tier",
					"title":  "服务档位回显",
					"pass":   true,
					"soft":   true,
					"status": 200,
					"detail": "service_tier=default",
				},
				map[string]any{
					"name":   "encrypted_reasoning",
					"title":  "加密推理块支持",
					"pass":   false,
					"soft":   true,
					"status": 200,
					"detail": "未返回 reasoning.encrypted_content 且 reasoning_tokens=0（佐证项，不影响主判定）",
				},
			},
		},
	}
	if withAntiCheat {
		v.AntiCheat = map[string]any{
			"detected":        true,
			"confirmed_count": 1,
			"penalized_parts": []any{"fingerprint", "tools"},
			"signals": []any{
				map[string]any{
					"code":     "fingerprint_static_array",
					"section":  "fingerprint",
					"severity": "confirmed",
					"title":    "静态指纹数组作假",
					"detail":   "confirmed replay",
				},
			},
		}
	}
	legacyTotal := buildTotal(v, "gpt-5.4")
	v.Total = legacyTotal
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	// Inject a custom unknown key to prove unknown keys survive round-trip untouched.
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["future_custom_meta"] = json.RawMessage(`{"keep":true}`)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out, legacyTotal.Score
}

func seedLegacyReport(t *testing.T, db *history.Store, reportID, createdAt, model string, verdict json.RawMessage, score int) {
	t.Helper()
	if _, err := db.CreateJob(context.Background(), history.Record{
		ReportID:  reportID,
		Source:    "web",
		CreatedAt: createdAt,
		BaseURL:   "https://codex-relay.invalid/v1",
		Model:     model,
		Verdict:   verdict,
		Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatalf("CreateJob(%s): %v", reportID, err)
	}
	if err := db.UpdateJob(context.Background(), history.Record{
		ReportID:   reportID,
		Status:     "done",
		Verdict:    verdict,
		TotalScore: &score,
		Family:     "gpt",
	}, json.RawMessage(`[]`)); err != nil {
		t.Fatalf("UpdateJob(%s): %v", reportID, err)
	}
}

func TestHistoricalGPTReconciliationBackfillCertVerifyAndAntiCheat(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "reconcile.db")
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Pre-seed cert secret before reconciliation so we can mint a pre-reconciliation QR signature!
	certSecret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	secretRaw, _ := json.Marshal(persistedCertSecret{Secret: certSecret})
	if err := db.SaveRuntimeState(context.Background(), certHMACStateKey, secretRaw); err != nil {
		t.Fatal(err)
	}

	codexID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cheaterID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	createdAt := "2026-12-13T02:00:00Z"

	codexLegacyRaw, codexLegacyScore := legacyScreenshotVerdictJSON(t, false)
	if codexLegacyScore >= 100 {
		t.Fatalf("expected legacy softland score < 100, got %d", codexLegacyScore)
	}
	cheaterLegacyRaw, cheaterLegacyScore := legacyScreenshotVerdictJSON(t, true)
	if cheaterLegacyScore >= 60 {
		t.Fatalf("expected anticheat legacy score < 60, got %d", cheaterLegacyScore)
	}

	seedLegacyReport(t, db, codexID, createdAt, "gpt-5.4", codexLegacyRaw, codexLegacyScore)
	seedLegacyReport(t, db, cheaterID, createdAt, "gpt-5.4", cheaterLegacyRaw, cheaterLegacyScore)

	// Mint the pre-reconciliation QR certificate signature (as exported in v0.1.110).
	legacySig := certSig(certSecret, codexID, createdAt, "gpt-5.4", codexLegacyScore, "2026-12-13-v11-channel-split")

	// Start server -> triggers idempotent startup backfill!
	s1, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	s1Closed := false
	defer func() {
		if !s1Closed {
			s1.Close()
		}
	}()

	// 1. Verify runtime_state marker recorded.
	marker, err := db.LoadRuntimeState(context.Background(), gptReconcileStateKey)
	if err != nil || len(marker) == 0 {
		t.Fatalf("expected runtime_state marker %q, err=%v raw=%q", gptReconcileStateKey, err, string(marker))
	}

	// 2. Verify /api/history reflects restored score=100 for codex report and penalized score for cheater.
	histW := getJSON(t, s1.Handler(), "/api/history?limit=10")
	if histW.Code != http.StatusOK {
		t.Fatalf("history %d %s", histW.Code, histW.Body.String())
	}
	var histItems []history.Summary
	if err := json.Unmarshal(histW.Body.Bytes(), &histItems); err != nil {
		t.Fatal(err)
	}
	foundCodex, foundCheater := false, false
	for _, it := range histItems {
		switch it.ReportID {
		case codexID:
			foundCodex = true
			if it.TotalScore == nil || *it.TotalScore != 100 {
				t.Fatalf("codex history TotalScore = %v, want 100", it.TotalScore)
			}
		case cheaterID:
			foundCheater = true
			if it.TotalScore == nil || *it.TotalScore >= 60 {
				t.Fatalf("cheater history TotalScore = %v, must remain heavily penalized (<60)", it.TotalScore)
			}
		}
	}
	if !foundCodex || !foundCheater {
		t.Fatalf("missing history entries: codex=%v cheater=%v", foundCodex, foundCheater)
	}

	// 3. Verify /api/reports/{id} returns reconciled gpt_official, score=100, legacy_total_score, and preserved unknown field.
	repW := getJSON(t, s1.Handler(), "/api/reports/"+codexID)
	if repW.Code != http.StatusOK {
		t.Fatalf("report %d %s", repW.Code, repW.Body.String())
	}
	var repDoc struct {
		Cert        *CertMeta       `json:"cert"`
		VerdictJSON json.RawMessage `json:"verdict_json"`
	}
	if err := json.Unmarshal(repW.Body.Bytes(), &repDoc); err != nil {
		t.Fatal(err)
	}
	var parsedVerdict struct {
		FutureCustomMeta *struct {
			Keep bool `json:"keep"`
		} `json:"future_custom_meta"`
		Total struct {
			Score int `json:"score"`
		} `json:"total"`
		GPTOfficial struct {
			Status           string `json:"status"`
			ChannelMode      string `json:"channel_mode"`
			SoftlandDetected bool   `json:"softland_detected"`
			HardPassed       int    `json:"hard_passed"`
			HardTotal        int    `json:"hard_total"`
			LegacyTotalScore *int   `json:"legacy_total_score"`
		} `json:"gpt_official"`
	}
	if err := json.Unmarshal(repDoc.VerdictJSON, &parsedVerdict); err != nil {
		t.Fatal(err)
	}
	if parsedVerdict.Total.Score != 100 {
		t.Fatalf("reconciled total.score = %d, want 100", parsedVerdict.Total.Score)
	}
	gpo := parsedVerdict.GPTOfficial
	if gpo.Status != "official" || gpo.ChannelMode != "official_codex" || gpo.SoftlandDetected || gpo.HardPassed != 1 || gpo.HardTotal != 1 {
		t.Fatalf("unexpected reconciled gpt_official: %+v", gpo)
	}
	if gpo.LegacyTotalScore == nil || *gpo.LegacyTotalScore != codexLegacyScore {
		t.Fatalf("legacy_total_score = %v, want %d", gpo.LegacyTotalScore, codexLegacyScore)
	}
	if parsedVerdict.FutureCustomMeta == nil || !parsedVerdict.FutureCustomMeta.Keep {
		t.Fatalf("unknown verdict_json key was lost during reconciliation")
	}

	// 4. Verify badge SVG displays 100/100.
	badgeW := getJSON(t, s1.Handler(), "/api/reports/"+codexID+"/badge.svg")
	if badgeW.Code != http.StatusOK || !strings.Contains(badgeW.Body.String(), "100/100") {
		t.Fatalf("badge %d %s", badgeW.Code, badgeW.Body.String())
	}

	// 5. Verify /api/reports/{id}/verify accepts BOTH new sig (score 100) AND legacy sig (old score),
	// while rejecting forged sig=0000000000000000 as tampered=true!
	newSig := certSig(certSecret, codexID, createdAt, "gpt-5.4", 100, "2026-12-13-v11-channel-split")
	if repDoc.Cert == nil || repDoc.Cert.Sig != newSig {
		t.Fatalf("report cert.sig = %+v, want %q", repDoc.Cert, newSig)
	}
	checkVerify := func(sig string, wantVerified, wantTampered bool) {
		t.Helper()
		w := getJSON(t, s1.Handler(), "/api/reports/"+codexID+"/verify?sig="+sig)
		if w.Code != http.StatusOK {
			t.Fatalf("verify(%s) %d %s", sig, w.Code, w.Body.String())
		}
		var out struct {
			Verified bool `json:"verified"`
			Tampered bool `json:"tampered"`
			Score    int  `json:"score"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Verified != wantVerified || out.Tampered != wantTampered || out.Score != 100 {
			t.Fatalf("verify(%s) = %+v, want verified=%v tampered=%v score=100", sig, out, wantVerified, wantTampered)
		}
	}
	checkVerify(newSig, true, false)
	checkVerify(legacySig, true, false)
	checkVerify("0000000000000000", false, true)

	// 6. Verify anti-cheat penalized report kept fingerprint & tools at 0 contribution!
	cheaterW := getJSON(t, s1.Handler(), "/api/reports/"+cheaterID)
	if cheaterW.Code != http.StatusOK {
		t.Fatalf("cheater report %d %s", cheaterW.Code, cheaterW.Body.String())
	}
	var cheaterDoc struct {
		VerdictJSON struct {
			Total struct {
				Score int `json:"score"`
				Parts []struct {
					Key          string `json:"key"`
					Points       int    `json:"points"`
					Contribution int    `json:"contribution"`
				} `json:"parts"`
			} `json:"total"`
		} `json:"verdict_json"`
	}
	if err := json.Unmarshal(cheaterW.Body.Bytes(), &cheaterDoc); err != nil {
		t.Fatal(err)
	}
	for _, p := range cheaterDoc.VerdictJSON.Total.Parts {
		if (p.Key == "fingerprint" || p.Key == "tools") && (p.Points != 0 || p.Contribution != 0) {
			t.Fatalf("anti-cheat penalized part %q must stay 0, got %+v", p.Key, p)
		}
	}

	// 7. Second startup is a strict no-op (runtime_state marker already set).
	s1.Close()
	s1Closed = true
	s2, err := New(db, Options{AllowPrivate: true, SkipRecover: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	scanned, updated, alreadyDone, err := db.ReconcileDetectionsOnce(
		context.Background(),
		gptReconcileStateKey,
		`%"gpt_official"%`,
		func(c history.LegacyGPTCandidate) (json.RawMessage, *int, bool) {
			t.Fatalf("transform must not be called when alreadyDone=true")
			return nil, nil, false
		},
	)
	if err != nil || !alreadyDone || scanned != 0 || updated != 0 {
		t.Fatalf("2nd reconcile = scanned:%d updated:%d alreadyDone:%v err:%v, want 0/0/true/nil", scanned, updated, alreadyDone, err)
	}

	// 8. On-read safety net: a legacy row inserted directly AFTER startup still reconciles on /api/reports/{id}, /verify, and /badge.svg!
	unmigratedID := "cccccccccccccccccccccccccccccccc"
	seedLegacyReport(t, db, unmigratedID, createdAt, "gpt-5.4", codexLegacyRaw, codexLegacyScore)
	unmigW := getJSON(t, s2.Handler(), "/api/reports/"+unmigratedID)
	if unmigW.Code != http.StatusOK || !strings.Contains(unmigW.Body.String(), `"channel_mode":"official_codex"`) {
		t.Fatalf("on-read safety net failed on /api/reports: %d %s", unmigW.Code, unmigW.Body.String())
	}
	unmigLegacySig := certSig(certSecret, unmigratedID, createdAt, "gpt-5.4", codexLegacyScore, "2026-12-13-v11-channel-split")
	unmigVerifyW := getJSON(t, s2.Handler(), "/api/reports/"+unmigratedID+"/verify?sig="+unmigLegacySig)
	if unmigVerifyW.Code != http.StatusOK || !strings.Contains(unmigVerifyW.Body.String(), `"verified":true`) || !strings.Contains(unmigVerifyW.Body.String(), `"score":100`) {
		t.Fatalf("on-read safety net failed on /verify: %d %s", unmigVerifyW.Code, unmigVerifyW.Body.String())
	}
	unmigBadgeW := getJSON(t, s2.Handler(), "/api/reports/"+unmigratedID+"/badge.svg")
	if unmigBadgeW.Code != http.StatusOK || !strings.Contains(unmigBadgeW.Body.String(), "100/100") {
		t.Fatalf("on-read safety net failed on /badge.svg: %d %s", unmigBadgeW.Code, unmigBadgeW.Body.String())
	}
}
