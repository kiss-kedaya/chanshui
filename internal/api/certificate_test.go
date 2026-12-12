package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func TestCertificateDeterministicNoAndSig(t *testing.T) {
	id := "abcdef0123456789abcdef0123456789"
	createdAt := "2026-12-13T01:23:45Z"
	gotNo := certNo(createdAt, id)
	if gotNo != "CS-20261213-ABCDEF01" {
		t.Fatalf("certNo = %q, want CS-20261213-ABCDEF01", gotNo)
	}
	sig1 := certSig("secret-key-0123456789abcdef0123456789abcdef", id, createdAt, "claude-opus-5-5", 98, "2026-12-13-v11-channel-split")
	sig2 := certSig("secret-key-0123456789abcdef0123456789abcdef", id, createdAt, "claude-opus-5-5", 98, "2026-12-13-v11-channel-split")
	if len(sig1) != 16 || sig1 != sig2 || sig1 != strings.ToLower(sig1) {
		t.Fatalf("unexpected sig: %q vs %q", sig1, sig2)
	}
	if sigScore := certSig("secret-key-0123456789abcdef0123456789abcdef", id, createdAt, "claude-opus-5-5", 97, "2026-12-13-v11-channel-split"); sigScore == sig1 {
		t.Fatal("changing score did not change signature")
	}
	if sigModel := certSig("secret-key-0123456789abcdef0123456789abcdef", id, createdAt, "gpt-6.1-sol", 98, "2026-12-13-v11-channel-split"); sigModel == sig1 {
		t.Fatal("changing model did not change signature")
	}
}

func TestCertificateVerifyAndBadgeEndpointsAndBlueGreenParity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cert.db")
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s1, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	// Second blue-green instance sharing the same SQLite DB must load the exact same HMAC secret.
	s2, err := New(db, Options{AllowPrivate: true, SkipRecover: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s1.certSecret == "" || s1.certSecret != s2.certSecret {
		t.Fatalf("blue-green cert HMAC secret mismatch: %q vs %q", s1.certSecret, s2.certSecret)
	}

	id := "0123456789abcdef0123456789abcdef"
	createdAt := "2026-12-13T04:05:06Z"
	verdict := json.RawMessage(`{"scoring_version":"2026-12-13-v11-channel-split","total":{"score":96,"max":100,"mode":"channel"}}`)
	if _, err := db.CreateJob(context.Background(), history.Record{
		ReportID: id, Source: "web", CreatedAt: createdAt, BaseURL: "https://hidden.invalid",
		Model: "claude-opus-5-5", Verdict: verdict, Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}
	score := 96
	if err := db.UpdateJob(context.Background(), history.Record{
		ReportID: id, Status: "done", Verdict: verdict, TotalScore: &score,
	}, json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}

	// GET /api/reports/{id} includes cert block.
	repW := getJSON(t, s1.Handler(), "/api/reports/"+id)
	if repW.Code != http.StatusOK {
		t.Fatalf("report %d %s", repW.Code, repW.Body.String())
	}
	var rep struct {
		Cert *CertMeta `json:"cert"`
	}
	if err := json.Unmarshal(repW.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Cert == nil || rep.Cert.CertNo != "CS-20261213-01234567" || len(rep.Cert.Sig) != 16 || rep.Cert.Issuer != "chanshui.dev" {
		t.Fatalf("unexpected cert metadata: %+v", rep.Cert)
	}
	wantVerifyURL := "https://chanshui.dev/history?id=" + id + "&verify=" + rep.Cert.Sig
	if rep.Cert.VerifyURL != wantVerifyURL {
		t.Fatalf("verify_url = %q, want %q", rep.Cert.VerifyURL, wantVerifyURL)
	}

	// Verify on peer instance s2 without ?sig=
	vNoSig := getJSON(t, s2.Handler(), "/api/reports/"+id+"/verify")
	if vNoSig.Code != http.StatusOK {
		t.Fatalf("verify no sig %d %s", vNoSig.Code, vNoSig.Body.String())
	}
	var vRes struct {
		Verified       bool   `json:"verified"`
		Tampered       bool   `json:"tampered"`
		Issuer         string `json:"issuer"`
		CertNo         string `json:"cert_no"`
		ReportID       string `json:"report_id"`
		Model          string `json:"model"`
		Score          int    `json:"score"`
		Mode           string `json:"mode"`
		ScoringVersion string `json:"scoring_version"`
		Sig            string `json:"sig"`
		VerifyURL      string `json:"verify_url"`
	}
	if err := json.Unmarshal(vNoSig.Body.Bytes(), &vRes); err != nil {
		t.Fatal(err)
	}
	if !vRes.Verified || vRes.Tampered || vRes.Score != 96 || vRes.Mode != "channel" || vRes.Sig != rep.Cert.Sig {
		t.Fatalf("verify without sig failed: %+v", vRes)
	}

	// Verify with matching ?sig=
	vGood := getJSON(t, s2.Handler(), "/api/reports/"+id+"/verify?sig="+rep.Cert.Sig)
	if vGood.Code != http.StatusOK || !strings.Contains(vGood.Body.String(), `"verified":true`) || !strings.Contains(vGood.Body.String(), `"tampered":false`) {
		t.Fatalf("verify valid sig failed: %d %s", vGood.Code, vGood.Body.String())
	}

	// Verify with tampered ?sig=
	vBad := getJSON(t, s2.Handler(), "/api/reports/"+id+"/verify?sig=0000000000000000")
	if vBad.Code != http.StatusOK || !strings.Contains(vBad.Body.String(), `"verified":false`) || !strings.Contains(vBad.Body.String(), `"tampered":true`) {
		t.Fatalf("verify tampered sig failed: %d %s", vBad.Code, vBad.Body.String())
	}

	// Badge SVG endpoint + strict XML escaping on hostile model name.
	badgeW := httptest.NewRecorder()
	s2.Handler().ServeHTTP(badgeW, httptest.NewRequest(http.MethodGet, "/api/reports/"+id+"/badge.svg", nil))
	if badgeW.Code != http.StatusOK {
		t.Fatalf("badge %d %s", badgeW.Code, badgeW.Body.String())
	}
	if ct := badgeW.Header().Get("Content-Type"); ct != "image/svg+xml; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := badgeW.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if !strings.Contains(badgeW.Body.String(), "chanshui.dev") || !strings.Contains(badgeW.Body.String(), "claude-opus-5-5 · 96/100") {
		t.Fatalf("badge content unexpected: %s", badgeW.Body.String())
	}

	xssID := "fedcba9876543210fedcba9876543210"
	s2.mu.Lock()
	s2.tasks[xssID] = &Task{
		ID: xssID, ReportID: xssID, Status: "done",
		Model:     `"><script>alert(1)</script>`,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Verdict:   Verdict{Total: map[string]any{"score": 50}},
	}
	s2.mu.Unlock()
	xssW := httptest.NewRecorder()
	s2.Handler().ServeHTTP(xssW, httptest.NewRequest(http.MethodGet, "/api/reports/"+xssID+"/badge.svg", nil))
	if xssW.Code != http.StatusOK {
		t.Fatalf("xss badge %d", xssW.Code)
	}
	if strings.Contains(xssW.Body.String(), "<script>") || !strings.Contains(xssW.Body.String(), "&lt;script&gt;") {
		t.Fatalf("badge did not XML-escape model name: %s", xssW.Body.String())
	}
}
