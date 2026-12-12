package api

import (
	"context"
	"encoding/json"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func postPublic(s *Server, body, addr string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/audits", strings.NewReader(body))
	r.RemoteAddr = addr
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestPublicAuditSectionsRateAndHistory(t *testing.T) {
	s, up, _, _ := testSetup(t)
	body := `{"base_url":"` + up.URL + `","api_key":"secret-never-persist","model":"claude-opus-5","timeout":10,"sections":["injection"]}`
	first := postPublic(s, body, "203.0.113.10:1234")
	if first.Code != 202 {
		t.Fatalf("create %d %s", first.Code, first.Body.String())
	}
	var created struct {
		ID        string   `json:"id"`
		ReportID  string   `json:"report_id"`
		ReportURL string   `json:"report_url"`
		Sections  []string `json:"sections"`
		PollURL   string   `json:"poll_url"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(first.Body.String(), "secret-never-persist") || created.PollURL != "/api/v1/audits/"+created.ID || created.ReportID != created.ID || created.ReportURL != "/history?id="+created.ID {
		t.Fatalf("response leaked or urls wrong: %s", first.Body.String())
	}
	if len(created.Sections) != 1 || created.Sections[0] != "injection" {
		t.Fatalf("sections %+v", created.Sections)
	}
	task := s.find(created.ID)
	task.mu.Lock()
	ids := make([]string, 0, len(task.Probes))
	for _, probe := range task.Probes {
		ids = append(ids, probe.ID)
	}
	source := task.Source
	task.mu.Unlock()
	if source != "api" || strings.Join(ids, ",") != "injection" {
		t.Fatalf("task source %s probes %v", source, ids)
	}
	items, err := s.store.ListBefore(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("api audit entered global history feed: %+v", items)
	}
	// Public API report is directly viewable via /api/reports/{id} (backing report_url),
	// while web-only /api/detect/{id} stays 404.
	if w := getJSON(t, s.Handler(), "/api/reports/"+created.ID); w.Code != 200 {
		t.Fatalf("/api/reports/%s -> %d %s", created.ID, w.Code, w.Body.String())
	}
	if w := getJSON(t, s.Handler(), "/api/detect/"+created.ID); w.Code != 404 {
		t.Fatalf("/api/detect/%s -> %d %s", created.ID, w.Code, w.Body.String())
	}
	poll := httptest.NewRequest(http.MethodGet, created.PollURL, nil)
	pw := httptest.NewRecorder()
	s.Handler().ServeHTTP(pw, poll)
	if pw.Code != 200 || !strings.Contains(pw.Body.String(), `"model":"claude-opus-5"`) || !strings.Contains(pw.Body.String(), `"report_url":"/history?id=`+created.ID+`"`) {
		t.Fatalf("poll %d %s", pw.Code, pw.Body.String())
	}
	// Wait for completion and verify /api/v1/audits/{id} survives memory eviction / restart.
	_ = waitTask(t, s, created.ID)
	s.mu.Lock()
	delete(s.tasks, created.ID)
	s.mu.Unlock()
	restarted, err := New(s.store, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	afterRestart := getJSON(t, restarted.Handler(), created.PollURL)
	if afterRestart.Code != 200 || !strings.Contains(afterRestart.Body.String(), `"model":"claude-opus-5"`) {
		t.Fatalf("poll after restart %d %s", afterRestart.Code, afterRestart.Body.String())
	}
	countReq := httptest.NewRequest(http.MethodGet, "/api/v1", nil)
	cw := httptest.NewRecorder()
	s.Handler().ServeHTTP(cw, countReq)
	if cw.Code != 200 || !strings.Contains(cw.Body.String(), `"public_audits":1`) || !strings.Contains(cw.Body.String(), `"retention":"30d"`) || !strings.Contains(cw.Body.String(), `"gpt_official"`) {
		t.Fatalf("count %d %s", cw.Code, cw.Body.String())
	}
	spec := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
	sw := httptest.NewRecorder()
	s.Handler().ServeHTTP(sw, spec)
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), `"openapi":"3.1.0"`) || !strings.Contains(sw.Body.String(), "/api/v1/audits/{id}") || !strings.Contains(sw.Body.String(), `"capability"`) || !strings.Contains(sw.Body.String(), `"mode"`) || !strings.Contains(sw.Body.String(), `"gpt_official"`) || !strings.Contains(sw.Body.String(), `"preset"`) || !strings.Contains(sw.Body.String(), `"claude_deep"`) {
		t.Fatalf("openapi %d %s", sw.Code, sw.Body.String())
	}
	second := postPublic(s, body, "203.0.113.10:4321")
	if second.Code != 429 || second.Header().Get("Retry-After") == "" {
		t.Fatalf("rate %d %s retry %q", second.Code, second.Body.String(), second.Header().Get("Retry-After"))
	}
	pollAgain := httptest.NewRequest(http.MethodGet, created.PollURL, nil)
	pollAgain.RemoteAddr = "203.0.113.10:4321"
	pw = httptest.NewRecorder()
	s.Handler().ServeHTTP(pw, pollAgain)
	if pw.Code != 200 {
		t.Fatalf("poll counted against rate limit: %d", pw.Code)
	}
	denied := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"sections":["thinking"]}`, "203.0.113.20:1")
	if denied.Code != 400 {
		t.Fatalf("thinking-only non-claude %d %s", denied.Code, denied.Body.String())
	}
	skipped := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"sections":"all"}`, "203.0.113.20:1")
	var all struct {
		Sections []string `json:"sections"`
		Skipped  []struct {
			ID string `json:"id"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal(skipped.Body.Bytes(), &all); err != nil {
		t.Fatal(err, skipped.Body.String())
	}
	if skipped.Code != 202 {
		t.Fatalf("all %d %s", skipped.Code, skipped.Body.String())
	}
	for _, id := range all.Sections {
		if id == "thinking" {
			t.Fatalf("non-claude all included thinking: %+v", all)
		}
	}
	foundSkip := false
	for _, item := range all.Skipped {
		if item.ID == "thinking" {
			foundSkip = true
		}
	}
	if !foundSkip || !containsSection(all.Sections, "cache") || !containsSection(all.Sections, "iq") {
		t.Fatalf("all sections %+v skipped %+v", all.Sections, all.Skipped)
	}
	count, err := s.store.PublicAuditCount(context.Background())
	if err != nil || count != 2 {
		t.Fatalf("count %d %v", count, err)
	}
}

func TestBuildTotalSelectedSectionOnly(t *testing.T) {
	total := buildTotalFor(Verdict{Injection: map[string]any{"score": 10}}, "claude-opus-4-6", map[string]bool{"injection": true})
	if total.Score != 100 || total.Mode != "channel" {
		t.Fatalf("selected injection score %d mode %q %+v", total.Score, total.Mode, total.Parts)
	}
	for _, part := range total.Parts {
		if part.Key != "injection" && part.Applicable {
			t.Fatalf("unrequested section counted %+v", part)
		}
	}
}

func TestPublicAuditDeepSeekOfficialSectionGating(t *testing.T) {
	s, up, _, _ := testSetup(t)
	denied := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"sections":["deepseek_official"]}`, "203.0.113.30:1")
	if denied.Code != 400 {
		t.Fatalf("deepseek_official-only non-deepseek %d %s", denied.Code, denied.Body.String())
	}
	okDS := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"deepseek-v4-pro","timeout":10,"sections":["deepseek_official"]}`, "203.0.113.31:1")
	if okDS.Code != 202 {
		t.Fatalf("deepseek_official on deepseek model %d %s", okDS.Code, okDS.Body.String())
	}
}

func TestPublicAuditKimiKVVSectionGating(t *testing.T) {
	s, up, _, _ := testSetup(t)
	denied := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"sections":["kimi_kvv"]}`, "203.0.113.32:1")
	if denied.Code != 400 {
		t.Fatalf("kimi_kvv-only non-kimi %d %s", denied.Code, denied.Body.String())
	}
	okKimi := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"moonshotai/kimi-k3","timeout":10,"sections":["kimi_kvv"]}`, "203.0.113.33:1")
	if okKimi.Code != 202 {
		t.Fatalf("kimi_kvv on kimi model %d %s", okKimi.Code, okKimi.Body.String())
	}
	okMoonshot := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"moonshot-v1-128k","timeout":10,"sections":["kimi_kvv"]}`, "203.0.113.34:1")
	if okMoonshot.Code != 202 {
		t.Fatalf("kimi_kvv on moonshot model %d %s", okMoonshot.Code, okMoonshot.Body.String())
	}
}

func TestPublicAuditGPTOfficialSectionGatingAndPresets(t *testing.T) {
	s, up, _, _ := testSetup(t)
	denied := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"claude-opus-5","timeout":10,"sections":["gpt_official"]}`, "203.0.113.50:1")
	if denied.Code != 400 {
		t.Fatalf("gpt_official-only non-gpt %d %s", denied.Code, denied.Body.String())
	}
	okGPT := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"sections":["gpt_official"]}`, "203.0.113.51:1")
	if okGPT.Code != 202 {
		t.Fatalf("gpt_official on gpt model %d %s", okGPT.Code, okGPT.Body.String())
	}
	// Preset "fast" schedules fast channel probes only (no IQ/vision).
	fastW := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"preset":"fast"}`, "203.0.113.52:1")
	if fastW.Code != 202 {
		t.Fatalf("preset fast %d %s", fastW.Code, fastW.Body.String())
	}
	var fastCreated struct {
		ID       string   `json:"id"`
		Sections []string `json:"sections"`
	}
	_ = json.Unmarshal(fastW.Body.Bytes(), &fastCreated)
	if !containsSection(fastCreated.Sections, "gpt_official") || !containsSection(fastCreated.Sections, "fingerprint") || containsSection(fastCreated.Sections, "iq") || containsSection(fastCreated.Sections, "vision") {
		t.Fatalf("fast sections unexpected: %+v", fastCreated.Sections)
	}
	// Deep flags wired on /api/v1/audits schedule claude_deep & cache_force.
	deepW := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"claude-opus-5","timeout":10,"sections":["thinking"],"claude_deep":true,"force_cache":true}`, "203.0.113.53:1")
	if deepW.Code != 202 {
		t.Fatalf("deep flags %d %s", deepW.Code, deepW.Body.String())
	}
	var deepCreated struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(deepW.Body.Bytes(), &deepCreated)
	task := s.find(deepCreated.ID)
	task.mu.Lock()
	var probeIDs []string
	for _, p := range task.Probes {
		probeIDs = append(probeIDs, p.ID)
	}
	task.mu.Unlock()
	joined := strings.Join(probeIDs, ",")
	if !strings.Contains(joined, "claude_deep") || !strings.Contains(joined, "cache_force") {
		t.Fatalf("expected claude_deep and cache_force probes, got %v", probeIDs)
	}
	// Invalid preset rejected with 400.
	badPreset := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"gpt-5.4","timeout":10,"preset":"turbo"}`, "203.0.113.54:1")
	if badPreset.Code != 400 {
		t.Fatalf("invalid preset %d %s", badPreset.Code, badPreset.Body.String())
	}
}

func TestSiteStatsEndpointIncludesWebAndPublicAPIAndETag(t *testing.T) {
	s, up, _, _ := testSetup(t)
	now := time.Now().UTC().Format(time.RFC3339)

	// One web job in detections.
	webID, err := history.NewReportID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.CreateJob(context.Background(), history.Record{
		ReportID:  webID,
		CreatedAt: now,
		BaseURL:   up.URL,
		Model:     "claude-opus-5",
		Verdict:   json.RawMessage(`{}`),
		Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
		t.Fatal(err)
	}

	// One public API audit.
	res := postPublic(s, `{"base_url":"`+up.URL+`","api_key":"secret-never-persist","model":"claude-opus-5","timeout":10,"sections":["injection"]}`, "203.0.113.40:1")
	if res.Code != 202 {
		t.Fatalf("postPublic %d %s", res.Code, res.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("GET /api/stats %d %s", w.Code, w.Body.String())
	}
	var got history.AuditStats
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode /api/stats: %v", err)
	}
	if got.Today != 2 || got.Total != 2 || got.TodayWeb != 1 || got.TodayAPI != 1 || got.TotalWeb != 1 || got.TotalAPI != 1 {
		t.Fatalf("/api/stats = %+v, want today=2 total=2 (web=1 api=1)", got)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag on /api/stats")
	}
	req304 := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	req304.Header.Set("If-None-Match", etag)
	w304 := httptest.NewRecorder()
	s.Handler().ServeHTTP(w304, req304)
	if w304.Code != 304 {
		t.Fatalf("If-None-Match %d, want 304", w304.Code)
	}

	// /api/v1 keeps public_audits=1 and exposes combined today_audits/total_audits=2.
	v1Req := httptest.NewRequest(http.MethodGet, "/api/v1", nil)
	v1W := httptest.NewRecorder()
	s.Handler().ServeHTTP(v1W, v1Req)
	if v1W.Code != 200 {
		t.Fatalf("GET /api/v1 %d %s", v1W.Code, v1W.Body.String())
	}
	var meta struct {
		PublicAudits int64 `json:"public_audits"`
		TodayAudits  int64 `json:"today_audits"`
		TotalAudits  int64 `json:"total_audits"`
	}
	if err := json.Unmarshal(v1W.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.PublicAudits != 1 || meta.TodayAudits != 2 || meta.TotalAudits != 2 {
		t.Fatalf("/api/v1 meta = %+v, want public=1 today=2 total=2", meta)
	}
}
