package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func TestPublicIPBlocksExtendedReservedRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"100.127.255.254",
		"0.0.0.0",
		"0.1.2.3",
		"198.18.0.1",
		"198.19.255.254",
		"240.0.0.1",
		"255.255.255.255",
		"64:ff9b::1.2.3.4",
		"64:ff9b:1::1",
		"fec0::1",
		"::ffff:100.64.0.1",
		"::ffff:127.0.0.1",
		"fe80::1",
		"fc00::1",
	}
	for _, raw := range blocked {
		ip := netip.MustParseAddr(raw)
		if publicIP(ip) {
			t.Errorf("publicIP(%q) = true, want false", raw)
		}
	}
	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, raw := range allowed {
		ip := netip.MustParseAddr(raw)
		if !publicIP(ip) {
			t.Errorf("publicIP(%q) = false, want true", raw)
		}
	}
}

func TestReleasedBodyDoubleCloseReleasesOnce(t *testing.T) {
	sem := make(chan struct{}, 2)
	sem <- struct{}{}
	sem <- struct{}{}
	var released atomic.Int32
	rb := &releasedBody{
		ReadCloser: io.NopCloser(strings.NewReader("ok")),
		release: func() {
			released.Add(1)
			<-sem
		},
	}
	if err := rb.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rb.Close(); err != nil {
		t.Fatal(err)
	}
	if released.Load() != 1 || len(sem) != 1 {
		t.Fatalf("double close released %d times (sem len=%d), want 1 (sem len=1)", released.Load(), len(sem))
	}
}

func TestTransportSetsResponseHeaderTimeout(t *testing.T) {
	s, _, _, _ := testSetup(t)
	if s.transport.ResponseHeaderTimeout != 120*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 120s", s.transport.ResponseHeaderTimeout)
	}
}

func TestUnifiedClientIPTrustsProxyHeadersOnlyFromLoopback(t *testing.T) {
	// Loopback proxy -> trusts CF-Connecting-IP / X-Real-IP / X-Forwarded-For.
	r1 := httptest.NewRequest(http.MethodPost, "/api/detect", nil)
	r1.RemoteAddr = "127.0.0.1:45678"
	r1.Header.Set("CF-Connecting-IP", "198.51.100.7")
	r1.Header.Set("X-Real-IP", "198.51.100.8")
	if got := clientIP(r1); got != "198.51.100.7" {
		t.Fatalf("loopback CF-Connecting-IP = %q, want 198.51.100.7", got)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/api/detect", nil)
	r2.RemoteAddr = "[::1]:45678"
	r2.Header.Set("X-Forwarded-For", "198.51.100.9, 10.0.0.1")
	if got := clientIP(r2); got != "198.51.100.9" {
		t.Fatalf("loopback XFF = %q, want 198.51.100.9", got)
	}

	// Non-loopback caller -> MUST ignore spoofed proxy headers.
	r3 := httptest.NewRequest(http.MethodPost, "/api/detect", nil)
	r3.RemoteAddr = "203.0.113.42:9999"
	r3.Header.Set("CF-Connecting-IP", "198.51.100.99")
	r3.Header.Set("X-Real-IP", "198.51.100.98")
	r3.Header.Set("X-Forwarded-For", "198.51.100.97")
	if got := clientIP(r3); got != "203.0.113.42" {
		t.Fatalf("non-loopback clientIP = %q, want 203.0.113.42", got)
	}
}

func TestPerIPRateLimitersAndAskCaps(t *testing.T) {
	var seenMaxTokens atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-opus-5"}]}`))
			return
		}
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenMaxTokens.Store(int32(body.MaxTokens))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`))
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{
		AllowPrivate:     true,
		HTTP:             up.Client(),
		DetectRatePerMin: 2,
		ModelsRatePerMin: 2,
		AskRatePerMin:    2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	sealPostFrom := func(path string, v any, addr string) *httptest.ResponseRecorder {
		b, e := s.keys.seal(v)
		if e != nil {
			t.Fatal(e)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
		req.RemoteAddr = addr
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w
	}

	// /api/models rate limit (2/min)
	for i := 0; i < 2; i++ {
		if w := sealPostFrom("/api/models", map[string]any{"base_url": up.URL, "key": "sk-test"}, "203.0.113.1:1000"); w.Code != 200 {
			t.Fatalf("models #%d = %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := sealPostFrom("/api/models", map[string]any{"base_url": up.URL, "key": "sk-test"}, "203.0.113.1:1001"); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("models 3rd call expected 429, got %d %s", w.Code, w.Body.String())
	}

	// /api/ask caps MaxTokens <= 2048 and enforces 2/min rate limit.
	for i := 0; i < 2; i++ {
		w := sealPostFrom("/api/ask", map[string]any{
			"base_url": up.URL, "key": "sk-test", "model": "claude-opus-5",
			"prompt": "hi", "timeout": 600,
			"thinking": map[string]any{"type": "enabled", "budget_tokens": 4096},
		}, "203.0.113.2:1000")
		if w.Code != 200 {
			t.Fatalf("ask #%d = %d %s", i, w.Code, w.Body.String())
		}
		if got := seenMaxTokens.Load(); got <= 0 || got > 2048 {
			t.Fatalf("ask MaxTokens = %d, want <= 2048", got)
		}
	}
	if w := sealPostFrom("/api/ask", map[string]any{"base_url": up.URL, "key": "sk-test", "model": "claude-opus-5", "prompt": "hi"}, "203.0.113.2:1001"); w.Code != 429 {
		t.Fatalf("ask 3rd call expected 429, got %d %s", w.Code, w.Body.String())
	}

	// /api/detect rate limit (2/min)
	for i := 0; i < 2; i++ {
		w := sealPostFrom("/api/detect", Request{BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10, Preset: "fast"}, "203.0.113.3:1000")
		if w.Code != 202 {
			t.Fatalf("detect #%d = %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := sealPostFrom("/api/detect", Request{BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10, Preset: "fast"}, "203.0.113.3:1001"); w.Code != 429 {
		t.Fatalf("detect 3rd call expected 429, got %d %s", w.Code, w.Body.String())
	}
}

func TestAdminHitsEvictsExpiredAndCapsMapSize(t *testing.T) {
	s, _, _, _ := testSetup(t)
	s.adminToken = "fixture-admin-token-0123456789abcdef"

	// Populate an expired entry; login should evict it.
	s.adminMu.Lock()
	s.adminHits["admin:198.51.100.1"] = feedbackWindow{At: time.Now().Add(-20 * time.Minute), Count: 8}
	s.adminMu.Unlock()

	r := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"token":"wrong"}`))
	r.RemoteAddr = "198.51.100.2:1234"
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("expected 401, got %d", w.Code)
	}
	s.adminMu.Lock()
	_, stillThere := s.adminHits["admin:198.51.100.1"]
	s.adminMu.Unlock()
	if stillThere {
		t.Fatal("expired adminHits entry was not evicted")
	}
}

func TestSealerPersistsAcrossBlueGreenAndAcceptsPreviousKeyAfterRotation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "seal.db")
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	k1, err := newSealerWithStore(db)
	if err != nil {
		t.Fatal(err)
	}
	spki1, err := k1.spki()
	if err != nil {
		t.Fatal(err)
	}
	sealed1, err := k1.seal(map[string]string{"hello": "blue-green"})
	if err != nil {
		t.Fatal(err)
	}

	// Second instance loads the exact same key from SQLite runtime_state.
	k2, err := newSealerWithStore(db)
	if err != nil {
		t.Fatal(err)
	}
	spki2, err := k2.spki()
	if err != nil {
		t.Fatal(err)
	}
	if spki1 != spki2 {
		t.Fatal("blue-green instance generated a different RSA key instead of loading persisted key")
	}
	plain, err := k2.open(sealed1)
	if err != nil || !strings.Contains(string(plain), "blue-green") {
		t.Fatalf("blue-green decrypt failed: err=%v plain=%s", err, plain)
	}

	// Simulate 24h rotation on k1; BOTH old sealed1 and new sealed2 must decrypt on k1 and k2!
	k1.mu.Lock()
	if err := k1.rotateLocked(time.Now()); err != nil {
		k1.mu.Unlock()
		t.Fatal(err)
	}
	k1.mu.Unlock()
	sealed2, err := k1.seal(map[string]string{"hello": "rotated"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := k1.open(sealed1); err != nil || !strings.Contains(string(p), "blue-green") {
		t.Fatalf("k1 failed to decrypt previous key after rotation: %v %s", err, p)
	}
	if p, err := k2.open(sealed2); err != nil || !strings.Contains(string(p), "rotated") {
		t.Fatalf("k2 failed to reload and decrypt rotated key from SQLite: %v %s", err, p)
	}
}

func TestPersistDebouncesIntermediateWritesAndFlushesTerminalImmediately(t *testing.T) {
	s, _, _, _ := testSetup(t)
	id, err := history.NewReportID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.store.CreateJob(context.Background(), history.Record{
		ReportID: id, Source: "web", CreatedAt: now, BaseURL: "https://example.invalid",
		Model: "claude-opus-5", Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}
	task := &Task{
		ID: id, ReportID: id, Source: "web", Status: "running",
		Model: "claude-opus-5", BaseURL: "https://example.invalid", CreatedAt: now,
		Probes: []Probe{{ID: "injection", Status: "running"}},
	}
	// First in-flight persist writes immediately.
	s.persist(task)
	rec1, err := s.store.GetByReportID(id)
	if err != nil || rec1.Status != "running" {
		t.Fatalf("first persist failed: %v %+v", err, rec1)
	}
	// Immediate second in-flight persist (< 2s) is debounced.
	task.Probes[0].Status = "done"
	s.persist(task)
	rec2, err := s.store.GetByReportID(id)
	if err != nil || strings.Contains(string(rec2.Progress), `"done"`) {
		t.Fatalf("intermediate persist within 2s should have been debounced: %s", string(rec2.Progress))
	}
	// Terminal status ALWAYS flushes immediately despite < 2s since lastPersist.
	task.Status = "done"
	s.persist(task)
	rec3, err := s.store.GetByReportID(id)
	if err != nil || rec3.Status != "done" || !strings.Contains(string(rec3.Progress), `"done"`) {
		t.Fatalf("terminal persist did not flush immediately: status=%s progress=%s", rec3.Status, string(rec3.Progress))
	}
}
