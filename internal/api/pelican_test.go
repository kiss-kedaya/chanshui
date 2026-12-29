package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"github.com/kiss-kedaya/chanshui/internal/pelican"
)

func samplePelicanHTML(badgeText string, primaryColor string, accentColor string) string {
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh"><head><meta charset="utf-8"><style>
body{margin:0;background:#e0f2fe;display:grid;place-items:center;min-height:100vh}
svg{width:100%%;height:auto;max-width:720px}
@keyframes spin{from{transform:rotate(0deg)}to{transform:rotate(360deg)}}
.wheel{animation:spin 2s linear infinite;transform-origin:center}
</style></head><body>
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360">
  <rect x="0" y="0" width="640" height="360" fill="%s"/>
  <rect x="0" y="290" width="640" height="70" fill="#334155"/>
  <g id="bike">
    <circle class="wheel" cx="190" cy="260" r="46" stroke="#0f172a" stroke-width="6" fill="none"/>
    <circle class="wheel" cx="430" cy="260" r="46" stroke="#0f172a" stroke-width="6" fill="none"/>
    <path d="M190 260 L290 190 L430 260 L300 260 Z" stroke="%s" stroke-width="7" fill="none"/>
    <g id="basket">
      <rect x="382" y="152" width="76" height="44" rx="6" fill="#d97706" stroke="#78350f" stroke-width="3"/>
      <text x="420" y="180" text-anchor="middle" font-size="18" font-weight="bold" fill="#fffbeb">%s</text>
    </g>
    <g id="pedal">
      <line x1="300" y1="260" x2="320" y2="232" stroke="#1e293b" stroke-width="5">
        <animateTransform attributeName="transform" type="rotate" from="0 300 260" to="360 300 260" dur="1.8s" repeatCount="indefinite"/>
      </line>
    </g>
  </g>
  <g id="pelican">
    <ellipse cx="286" cy="148" rx="44" ry="26" fill="#f8fafc" stroke="#475569" stroke-width="3"/>
    <circle cx="324" cy="108" r="18" fill="#f8fafc" stroke="#475569" stroke-width="3"/>
    <path d="M338 104 L390 116 C374 134 348 134 334 120 Z" fill="#f59e0b" stroke="#b45309" stroke-width="2"/>
    <circle cx="330" cy="104" r="3" fill="#0f172a"/>
  </g>
</svg></body></html>`, primaryColor, accentColor, badgeText)
}

func seedPelicanArtwork(t *testing.T, s *Server, id, model, source, html string, score int) {
	t.Helper()
	art := pelican.ExtractAndSanitize(html)
	feats := pelican.ExtractFeatures(art.HTML)
	palJSON, _ := json.Marshal(feats.Palette)
	featJSON, _ := json.Marshal(feats)
	sc := score
	if err := s.store.SavePelicanArtwork(context.Background(), history.PelicanArtwork{
		ReportID:      id,
		Model:         model,
		ModelCanon:    integrity.CanonModel(model),
		Family:        integrity.ModelFamily(model),
		CreatedAt:     time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339),
		ExpiresAt:     time.Now().Add(24 * time.Hour).Unix(),
		Source:        source,
		VerdictScore:  &sc,
		HasSVG:        art.HasSVG,
		HasAnimation:  art.HasAnimation,
		KLineStatus:   "integrated",
		KLineExpected: "1234",
		ElementCount:  art.ElementCount,
		HTMLBytes:     art.HTMLBytes,
		PaletteJSON:   string(palJSON),
		FeaturesJSON:  string(featJSON),
		HTML:          art.HTML,
	}); err != nil {
		t.Fatalf("seedPelicanArtwork %s: %v", id, err)
	}
}

func TestPelicanMultiTurnKLineReuseAndGalleryAPI(t *testing.T) {
	s, _, _, _ := testSetup(t)

	// Seed 1 public peer (same model), 1 different-model public peer, and 1 private API peer.
	peerSameID := "11111111111111111111111111111111"
	peerOtherID := "22222222222222222222222222222222"
	peerPrivateID := "33333333333333333333333333333333"
	seedPelicanArtwork(t, s, peerSameID, "claude-opus-5", "web", samplePelicanHTML("4321", "#bae6fd", "#ef4444"), 96)
	seedPelicanArtwork(t, s, peerOtherID, "gpt-5.4", "web", samplePelicanHTML("9999", "#fef3c7", "#16a34a"), 88)
	seedPelicanArtwork(t, s, peerPrivateID, "claude-opus-5", "api", samplePelicanHTML("8888", "#e0f2fe", "#dc2626"), 99)

	var (
		sawTurn2HistoryImage atomic.Bool
		sawTurn2HistoryReply atomic.Bool
		visionRepliedSum     atomic.Value
	)
	visionRepliedSum.Store("1864")

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		// Extract last user text and check if Turn 1 history carries an image block.
		lastText := ""
		if len(body.Messages) > 0 {
			switch c := body.Messages[len(body.Messages)-1].Content.(type) {
			case string:
				lastText = c
			case []any:
				for _, b := range c {
					if m, ok := b.(map[string]any); ok && m["type"] == "text" {
						if txt, ok := m["text"].(string); ok {
							lastText += txt
						}
					}
				}
			}
		}

		answer := "ok"
		if len(body.Messages) == 1 {
			// Turn 1: K-line vision request (contains image block)
			if blocks, ok := body.Messages[0].Content.([]any); ok {
				for _, b := range blocks {
					if m, ok := b.(map[string]any); ok && m["type"] == "image" {
						answer = "最终答案: 1864"
						break
					}
				}
			}
		} else if len(body.Messages) >= 3 && strings.Contains(lastText, "鹈鹕骑自行车") {
			// Turn 2: Pelican reusing K-line conversation
			if blocks, ok := body.Messages[0].Content.([]any); ok {
				for _, b := range blocks {
					if m, ok := b.(map[string]any); ok && m["type"] == "image" {
						sawTurn2HistoryImage.Store(true)
					}
				}
			}
			if s, ok := body.Messages[1].Content.(string); ok && strings.Contains(s, "1864") {
				sawTurn2HistoryReply.Store(true)
			}
			// Simulate realistic LLM latency (>=900ms not needed here since we have non-zero output tokens and integrated sum,
			// but check that instant_generation flag isn't a fatal error — let's check both!)
			answer = samplePelicanHTML("1864", "#e0f2fe", "#dc2626")
		}

		resp := map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": answer}},
			"usage":       map[string]int{"input_tokens": 240, "output_tokens": 520},
			"stop_reason": "end_turn",
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			bStart, _ := json.Marshal(map[string]any{"type": "message_start", "message": resp})
			bDelta, _ := json.Marshal(map[string]any{"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": answer}})
			bStop, _ := json.Marshal(map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 520}})
			fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: %s\n\ndata: {\"type\":\"message_stop\"}\n\n", bStart, bDelta, bStop)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer up.Close()

	taskID := "44444444444444444444444444444444"
	task := &Task{
		ID:        taskID,
		ReportID:  taskID,
		Source:    "web",
		Status:    "running",
		BaseURL:   up.URL,
		Model:     "claude-opus-5",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
		Probes: []Probe{
			{ID: "vision", Name: "识图能力", Status: "pending"},
			{ID: "pelican", Name: "鹈鹕画图", Status: "pending"},
		},
		Verdict: Verdict{
			Sections: []string{"vision", "pelican"},
			Timing:   &Timing{StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Runs: 1},
		},
		cancel:    func() {},
		questions: []iq.Question{iq.GenChart(rand.New(rand.NewSource(42)))},
		answers:   map[string]QuestionResult{},
	}
	s.run(context.Background(), task, Request{
		Protocol: "anthropic",
		BaseURL:  up.URL,
		Key:      "test-fixture-token",
		Model:    "claude-opus-5",
		Timeout:  15,
	}, map[string]bool{"vision": true, "pelican": true})

	if !sawTurn2HistoryImage.Load() {
		t.Fatal("expected Pelican Turn 2 to reuse Turn 1 K-line PNG in conversation history")
	}
	if !sawTurn2HistoryReply.Load() {
		t.Fatal("expected Pelican Turn 2 to include Turn 1 assistant K-line reply in conversation history")
	}

	ps, ok := decodeInto[pelicanSummary](task.Verdict.Pelican)
	if !ok {
		t.Fatalf("expected pelicanSummary in Verdict.Pelican, got %T (%#v)", task.Verdict.Pelican, task.Verdict.Pelican)
	}
	if ps.Status != "ok" || !ps.HasSVG || !ps.HasAnimation {
		t.Fatalf("unexpected pelicanSummary status=%q hasSVG=%v hasAnim=%v", ps.Status, ps.HasSVG, ps.HasAnimation)
	}
	if len(ps.PromptElements) != 5 {
		t.Fatalf("expected 5 persisted PromptElements in pelicanSummary, got %+v", ps.PromptElements)
	}
	if ps.KLineBinding.Status != "integrated_model_sum" && ps.KLineBinding.Status != "integrated" {
		t.Fatalf("expected integrated/integrated_model_sum binding (model replied 1864 in basket), got %#v", ps.KLineBinding)
	}
	if ps.BestMatch == nil {
		t.Fatal("expected BestMatch to be populated from seeded public artworks")
	}
	if ps.BestMatch.ReportID == peerPrivateID {
		t.Fatalf("privacy violation: source='api' report %s leaked into BestMatch", peerPrivateID)
	}
	if ps.SameModelCount != 1 {
		t.Fatalf("expected SameModelCount=1 (excluding private api peer), got %d", ps.SameModelCount)
	}

	// Hit GET /api/reports/{id}/pelican and verify gallery JSON + privacy + CSP.
	req := httptest.NewRequest(http.MethodGet, "/api/reports/"+taskID+"/pelican", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/reports/%s/pelican got HTTP %d: %s", taskID, rec.Code, rec.Body.String())
	}
	var gal pelicanGalleryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &gal); err != nil {
		t.Fatalf("decode gallery json: %v", err)
	}
	if gal.ReportID != taskID || !strings.Contains(gal.Mine.HTML, pelican.StrictCSP) {
		t.Fatalf("expected Mine slide with StrictCSP, got id=%q htmlLen=%d", gal.ReportID, len(gal.Mine.HTML))
	}
	if gal.BestMatch == nil || gal.BestMatch.ReportID == peerPrivateID {
		t.Fatalf("unexpected BestMatch: %#v", gal.BestMatch)
	}
	if gal.SameModelTotal != 1 || len(gal.Peers) != 1 || gal.Peers[0].ReportID != peerSameID {
		t.Fatalf("expected 1 public same-model peer %s, got total=%d peers=%#v", peerSameID, gal.SameModelTotal, gal.Peers)
	}
}

var dynCodePromptRe = regexp.MustCompile(`请将数字 (\d{4}) 以视觉物件`)

func TestPelicanFallbackToDynamicCodeWhenVisionUnsupported(t *testing.T) {
	s, _, _, _ := testSetup(t)

	var sawHistoryInPelican atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		// Reject image requests on Turn 1 (text-only model).
		if len(body.Messages) == 1 {
			if blocks, ok := body.Messages[0].Content.([]any); ok {
				for _, b := range blocks {
					if m, ok := b.(map[string]any); ok && m["type"] == "image" {
						w.WriteHeader(400)
						_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"model does not support image input"}}`))
						return
					}
				}
			}
		}

		if len(body.Messages) > 1 {
			sawHistoryInPelican.Store(true)
		}
		prompt, _ := body.Messages[len(body.Messages)-1].Content.(string)
		code := "0000"
		if m := dynCodePromptRe.FindStringSubmatch(prompt); len(m) == 2 {
			code = m[1]
		}
		ans := samplePelicanHTML(code, "#dbeafe", "#2563eb")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": ans}},
			"usage":       map[string]int{"input_tokens": 180, "output_tokens": 410},
			"stop_reason": "end_turn",
		})
	}))
	defer up.Close()

	taskID := "55555555555555555555555555555555"
	task := &Task{
		ID:        taskID,
		ReportID:  taskID,
		Source:    "web",
		Status:    "running",
		BaseURL:   up.URL,
		Model:     "deepseek-chat",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
		Probes: []Probe{
			{ID: "vision", Name: "识图能力", Status: "pending"},
			{ID: "pelican", Name: "鹈鹕画图", Status: "pending"},
		},
		Verdict: Verdict{
			Sections: []string{"vision", "pelican"},
			Timing:   &Timing{StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Runs: 1},
		},
		cancel:    func() {},
		questions: []iq.Question{iq.GenChart(rand.New(rand.NewSource(42)))},
		answers:   map[string]QuestionResult{},
	}
	s.run(context.Background(), task, Request{
		Protocol: "anthropic",
		BaseURL:  up.URL,
		Key:      "test-fixture-token",
		Model:    "deepseek-chat",
		Timeout:  15,
	}, map[string]bool{"vision": true, "pelican": true})

	if sawHistoryInPelican.Load() {
		t.Fatal("expected standalone Pelican prompt without image history when vision failed/skipped")
	}
	ps, ok := decodeInto[pelicanSummary](task.Verdict.Pelican)
	if !ok {
		t.Fatalf("expected pelicanSummary, got %T", task.Verdict.Pelican)
	}
	if ps.KLineBinding.Status != "dynamic_integrated" || len(ps.KLineBinding.Expected) != 4 {
		t.Fatalf("expected dynamic_integrated with 4-digit code, got %#v", ps.KLineBinding)
	}
}

func TestPelicanAntiCheatEscalatesOnlyOnConfirmedStaticReplay(t *testing.T) {
	// Case A: soft JEV warning only (missing K-line sum, normal latency) -> MUST NOT trigger hard anticheat.
	softVerdict := Verdict{
		Pelican: pelicanSummary{
			Status: "ok",
			HasSVG: true,
			Ms:     8500,
			KLineBinding: pelican.KLineBinding{
				Status:   "missing",
				Expected: "1234",
			},
			JEVFlags: []pelican.JEVFlag{
				{Code: "missing_kline_binding", Severity: "warn", Title: "未融合 K 线结果", Detail: "missing"},
			},
			ConfirmedStaticReplay: false,
		},
	}
	if ac := evaluateAntiCheatWithReplay(softVerdict, "claude-opus-5", nil); ac != nil && ac.Detected {
		t.Fatalf("soft pelican JEV warning must not trigger hard anti-cheat, got %#v", ac)
	}

	// Case A2: standalone template_clone without ConfirmedStaticReplay (e.g. slow
	// deterministic same-model convergence) must NOT enter anticheat.signals.
	standaloneCloneVerdict := Verdict{
		Pelican: pelicanSummary{
			Status: "ok",
			HasSVG: true,
			Ms:     88000,
			KLineBinding: pelican.KLineBinding{
				Mode:      "kline_vision",
				Status:    "integrated",
				Placement: "integrated",
				Found:     true,
				Expected:  "2027",
			},
			JEVFlags: []pelican.JEVFlag{
				{Code: "template_clone", Severity: "warn", Title: "SVG 骨架与历史样本高度雷同", Detail: "与历史报告 11111111 的 SVG 结构骨架相似度达 98.3%"},
			},
			ConfirmedStaticReplay: false,
		},
	}
	if ac := evaluateAntiCheatWithReplay(standaloneCloneVerdict, "claude-opus-5-5", nil); ac != nil && ac.Detected {
		t.Fatalf("standalone template_clone must not trigger anticheat, got %#v", ac)
	}

	// Case A3: end-to-end slow (>=5000ms) integrated artwork with 98.5% skeleton similarity ->
	// zero template_clone flags and nil anticheat.
	slowHTML := samplePelicanHTML("2027", "#dbeafe", "#2563eb")
	slowArt := pelican.ExtractAndSanitize(slowHTML)
	slowBind := pelican.VerifyKLineBinding(slowArt.HTML, "2027", "2027", "")
	slowFlags := pelican.EvaluateJEV(slowArt, slowBind, 88000, 1800, 3200, true, true, 98.5, "11111111")
	slowConfirmed := pelican.IsConfirmedStaticReplay(slowFlags, 88000)
	if len(slowFlags) != 0 || slowConfirmed {
		t.Fatalf("slow integrated 98.5%% artwork should produce no JEV flags and no static replay: flags=%+v confirmed=%v", slowFlags, slowConfirmed)
	}
	if ac := evaluateAntiCheatWithReplay(Verdict{
		Pelican: pelicanSummary{
			Status: "ok", HasSVG: true, Ms: 88000, HTMLBytes: slowArt.HTMLBytes,
			KLineBinding: slowBind, JEVFlags: slowFlags, ConfirmedStaticReplay: slowConfirmed,
		},
	}, "claude-opus-5-5", nil); ac != nil && ac.Detected {
		t.Fatalf("slow integrated 98.5%% artwork must not trigger anticheat, got %#v", ac)
	}

	// Case A4: slow mid-stream truncated SVG with 0/0 usage reported on stream abort
	// must NOT emit zero_token_output or trigger pelican_static_replay.
	cutHTML := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head><body><svg viewBox="0 0 800 500"><desc>2046</desc><g id="bg"><rect width="800" height="500"/>` + strings.Repeat(`<circle cx="10" cy="10" r="5"/>`, 50)
	cutArt := pelican.ExtractAndSanitize(cutHTML)
	cutBind := pelican.VerifyKLineBinding(cutArt.HTML, "2046", "2046", "")
	cutFlags := pelican.EvaluateJEV(cutArt, cutBind, 506794, 0, 0, true, true, 40.0, "")
	cutConfirmed := pelican.IsConfirmedStaticReplay(cutFlags, 506794)
	if len(cutFlags) != 0 || cutConfirmed {
		t.Fatalf("slow truncated stream with 0/0 usage must produce no JEV flags and no static replay: flags=%+v confirmed=%v", cutFlags, cutConfirmed)
	}
	if ac := evaluateAntiCheatWithReplay(Verdict{
		Pelican: pelicanSummary{
			Status: "ok", HasSVG: true, Ms: 506794, HTMLBytes: cutArt.HTMLBytes, Truncated: true,
			KLineBinding: cutBind, JEVFlags: cutFlags, ConfirmedStaticReplay: cutConfirmed,
		},
	}, "gpt-6.2-sol", nil); ac != nil && ac.Detected {
		t.Fatalf("slow truncated stream must not trigger anticheat, got %#v", ac)
	}

	// Case B: hard static replay (instant + template clone + missing K-line sum) -> MUST trigger pelican_static_replay.
	hardVerdict := Verdict{
		Pelican: pelicanSummary{
			Status: "ok",
			HasSVG: true,
			Ms:     120,
			KLineBinding: pelican.KLineBinding{
				Status:   "missing",
				Expected: "1234",
			},
			JEVFlags: []pelican.JEVFlag{
				{Code: "instant_generation", Severity: "high", Title: "极速返图异常", Detail: "仅用 120ms 返回 2400 字节 SVG 动画，远快于大模型正常流式生成耗时。"},
				{Code: "template_clone", Severity: "high", Title: "疑似预置静态模板克隆", Detail: "SVG 结构骨架与历史报告 11111111 相似度达 99.0% 且未融入本次动态数字。"},
				{Code: "missing_kline_binding", Severity: "warn", Title: "未融合 K 线结果", Detail: "画面中未找到前序 K 线收盘价总和 1234。"},
			},
			ConfirmedStaticReplay: true,
		},
	}
	ac := evaluateAntiCheatWithReplay(hardVerdict, "claude-opus-5", nil)
	if ac == nil || !ac.Detected {
		t.Fatalf("expected ConfirmedStaticReplay to trigger anti-cheat, got %#v", ac)
	}
	found := false
	for _, sig := range ac.Signals {
		if sig.Code == "pelican_static_replay" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected pelican_static_replay signal, got %#v", ac.Signals)
	}
}

func TestPelicanGallery404OnInvalidOrMissingID(t *testing.T) {
	s, _, _, _ := testSetup(t)
	for _, id := range []string{"bad-id", "99999999999999999999999999999999"} {
		req := httptest.NewRequest(http.MethodGet, "/api/reports/"+id+"/pelican", nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatalf("expected 404 for %q, got %d: %s", id, rec.Code, rec.Body.String())
		}
	}
}

func TestPelicanRetryReusesCompletedVisionKLineSeed(t *testing.T) {
	s, _, _, _ := testSetup(t)
	chartQ := iq.GenChart(rand.New(rand.NewSource(99)))

	var sawHistoryImage atomic.Bool
	var sawHistoryReply atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Messages) >= 3 {
			if blocks, ok := body.Messages[0].Content.([]any); ok {
				for _, b := range blocks {
					if m, ok := b.(map[string]any); ok && m["type"] == "image" {
						sawHistoryImage.Store(true)
					}
				}
			}
			if txt, ok := body.Messages[1].Content.(string); ok && strings.Contains(txt, chartQ.Answer) {
				sawHistoryReply.Store(true)
			}
		}
		ans := samplePelicanHTML(chartQ.Answer, "#e0f2fe", "#dc2626")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": ans}},
			"usage":       map[string]int{"input_tokens": 200, "output_tokens": 500},
			"stop_reason": "end_turn",
		})
	}))
	defer up.Close()

	// Strip ImagePNG from stored question to simulate reload from SQLite (tags rebuild chart PNG!).
	storedQ := chartQ
	storedQ.ImagePNG = nil
	taskID := "66666666666666666666666666666666"
	task := &Task{
		ID:        taskID,
		ReportID:  taskID,
		Source:    "web",
		Status:    "running",
		BaseURL:   up.URL,
		Model:     "claude-opus-5",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
		Probes: []Probe{
			{ID: "vision", Name: "识图能力", Status: "done"},
			{ID: "pelican", Name: "鹈鹕骑车画图", Status: "queued"},
		},
		Verdict: Verdict{
			Sections: []string{"vision", "pelican"},
			Vision: map[string]any{
				"score":   100,
				"correct": true,
				"question": map[string]any{
					"id":     "vision",
					"answer": "最终答案: " + chartQ.Answer,
				},
			},
		},
		cancel:    func() {},
		questions: []iq.Question{storedQ},
		answers:   map[string]QuestionResult{},
	}
	// Retry ONLY pelican (vision not in selected!).
	s.run(context.Background(), task, Request{
		Protocol: "anthropic",
		BaseURL:  up.URL,
		Key:      "test-fixture-token",
		Model:    "claude-opus-5",
		Timeout:  15,
	}, map[string]bool{"pelican": true})

	if !sawHistoryImage.Load() || !sawHistoryReply.Load() {
		t.Fatalf("pelican-only retry failed to reconstruct Turn 1 K-line seed (img=%v reply=%v)", sawHistoryImage.Load(), sawHistoryReply.Load())
	}
	ps, ok := decodeInto[pelicanSummary](task.Verdict.Pelican)
	if !ok || ps.KLineBinding.Mode != "kline_vision" || ps.KLineBinding.Status != "integrated" {
		t.Fatalf("expected kline_vision integrated on pelican retry, got %+v", ps)
	}
}

func TestPelicanGalleryCacheControlPrivacyAndPending(t *testing.T) {
	s, _, _, _ := testSetup(t)
	apiID := "77777777777777777777777777777777"
	pendingID := "88888888888888888888888888888888"
	publicID := "99999999999999999999999999999999"

	seedPelicanArtwork(t, s, apiID, "claude-opus-5", "api", samplePelicanHTML("1111", "#e0f2fe", "#dc2626"), 95)
	seedPelicanArtwork(t, s, publicID, "claude-opus-5", "web", samplePelicanHTML("2222", "#e0f2fe", "#dc2626"), 95)

	// Seed an in-progress web artwork with nil VerdictScore.
	art := pelican.ExtractAndSanitize(samplePelicanHTML("3333", "#e0f2fe", "#dc2626"))
	if err := s.store.SavePelicanArtwork(context.Background(), history.PelicanArtwork{
		ReportID:     pendingID,
		Model:        "claude-opus-5",
		ModelCanon:   integrity.CanonModel("claude-opus-5"),
		Family:       "claude",
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
		Source:       "web",
		VerdictScore: nil,
		HasSVG:       true,
		HasAnimation: true,
		ElementCount: art.ElementCount,
		HTMLBytes:    art.HTMLBytes,
		HTML:         art.HTML,
	}); err != nil {
		t.Fatal(err)
	}

	checkCC := func(id, wantSubstr string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/reports/"+id+"/pelican", nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s got HTTP %d", id, rec.Code)
		}
		cc := rec.Header().Get("Cache-Control")
		if !strings.Contains(cc, wantSubstr) {
			t.Fatalf("%s Cache-Control = %q, want substring %q", id, cc, wantSubstr)
		}
	}
	checkCC(apiID, "private, no-store")
	checkCC(pendingID, "no-store")
	checkCC(publicID, "public, max-age=60")
}

func TestPelicanGalleryHidesSimilarityAtOrBelow90Percent(t *testing.T) {
	s, _, _, _ := testSetup(t)
	mineID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	diffSameID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	diffHTML := `<!DOCTYPE html><html lang="en"><head><style>main{display:grid;background:#0ea5e9}</style></head><body><main><svg viewBox="0 0 960 540" xmlns="http://www.w3.org/2000/svg"><polygon points="0,0 960,0 960,540 0,540" fill="#bae6fd"/><polyline points="120,420 260,310 420,420" stroke="#dc2626" fill="none"/><line x1="120" y1="420" x2="540" y2="420" stroke="#1e293b"/><text x="300" y="200" fill="#0f172a">5678</text><script>let angle=0;function step(){angle+=2;requestAnimationFrame(step);}step();</script></svg></main></body></html>`
	seedPelicanArtwork(t, s, mineID, "gpt-6.3-astra", "web", samplePelicanHTML("1234", "#e0f2fe", "#dc2626"), 98)
	seedPelicanArtwork(t, s, diffSameID, "gpt-6.3-astra", "web", diffHTML, 95)

	req := httptest.NewRequest(http.MethodGet, "/api/reports/"+mineID+"/pelican", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/reports/%s/pelican got HTTP %d: %s", mineID, rec.Code, rec.Body.String())
	}
	var gal pelicanGalleryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &gal); err != nil {
		t.Fatalf("decode gallery json: %v", err)
	}
	if gal.BestMatch != nil {
		t.Fatalf("expected BestMatch=nil when code similarity <= 90%%, got %+v", gal.BestMatch)
	}
	if len(gal.Peers) != 1 || gal.Peers[0].ReportID != diffSameID {
		t.Fatalf("expected same-model peer %s to still appear in gallery, got %+v", diffSameID, gal.Peers)
	}
	if gal.Peers[0].Similarity != nil {
		t.Fatalf("expected peer Similarity=nil when <= 90%%, got %.1f", *gal.Peers[0].Similarity)
	}
}

func TestPelicanProbeIsOptInByDefaultForStandardAndPublicAPI(t *testing.T) {
	// Public API "all" excludes pelican unless explicitly listed.
	selDefault, _, err := parsePublicSections(json.RawMessage(`"all"`), "gpt-6.3-astra")
	if err != nil {
		t.Fatalf("parsePublicSections(all): %v", err)
	}
	if selDefault["pelican"] {
		t.Fatal("default public 'all' sections must NOT force pelican")
	}
	selExplicit, _, err := parsePublicSections(json.RawMessage(`["vision","pelican"]`), "gpt-6.3-astra")
	if err != nil {
		t.Fatalf("parsePublicSections(explicit): %v", err)
	}
	if !selExplicit["pelican"] {
		t.Fatal("explicit sections=['vision','pelican'] must enable pelican")
	}
}

func TestPelicanMaxTokensBudgetFallbackAndTruncationNote(t *testing.T) {
	// 1. OpenAI-compatible chat & responses omit max_tokens (0); Anthropic messages uses native upper bound.
	for _, model := range []string{"deepseek-flash", "deepseek-v4.1-flash", "glm-5.3-flashx", "kimi-k3", "minimax-m4", "gemini-4-neon", "claude-opus-5-5", "gpt-6.3-astra"} {
		if got := pelicanMaxTokens(model, "chat"); got != 0 {
			t.Fatalf("pelicanMaxTokens(%q, chat) = %d, want 0 (unbounded)", model, got)
		}
		if got := pelicanMaxTokens(model, "responses"); got != 0 {
			t.Fatalf("pelicanMaxTokens(%q, responses) = %d, want 0 (unbounded)", model, got)
		}
	}
	for _, model := range []string{"claude-opus-5", "claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-5", "claude-fable-5-2", "claude-opus-4-8"} {
		if got := pelicanMaxTokens(model, "messages"); got != 128000 {
			t.Fatalf("pelicanMaxTokens(%q, messages) = %d, want 128000", model, got)
		}
	}
	for _, model := range []string{"claude-haiku-5-5", "claude-haiku-4-5", "claude-opus-4-5", "claude-sonnet-4-5"} {
		if got := pelicanMaxTokens(model, "messages"); got != 64000 {
			t.Fatalf("pelicanMaxTokens(%q, messages) = %d, want 64000", model, got)
		}
	}

	// 2. Chat & Responses omit max_tokens / max_output_tokens on wire; upstream truncation still surfaces honest note without "max_tokens（0）".
	t.Run("chat_omits_max_tokens_and_surfaces_honest_upstream_truncation_note", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var sawMaxTokensField atomic.Bool
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_tokens"]; ok {
				sawMaxTokensField.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{
						"content":           `<svg viewBox="0 0 1000 640"></svg><script>const x = 1`,
						"reasoning_content": "long reasoning trace...",
					},
					"finish_reason": "length",
				}},
				"usage": map[string]int{"prompt_tokens": 200, "completion_tokens": 65536},
			})
		}))
		defer up.Close()

		g, err := s.client(Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "deepseek-v4.1-flash", Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "deepseek-v4.1-flash", Timeout: 10}, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if sawMaxTokensField.Load() {
			t.Fatal("expected DeepSeek chat pelican request to omit max_tokens completely")
		}
		ps, ok := res.(pelicanSummary)
		if !ok {
			t.Fatalf("unexpected result type %T", res)
		}
		if ps.Status != "invalid_svg" || !ps.Truncated || ps.StopReason != "max_tokens" {
			t.Fatalf("expected truncated invalid_svg with stop_reason=max_tokens, got %+v", ps)
		}
		if !strings.Contains(ps.Note, "上游默认输出上限") || strings.Contains(ps.Note, "（0）") {
			t.Fatalf("expected honest upstream-cap truncation note without 0, got %q", ps.Note)
		}
	})

	t.Run("responses_omits_max_output_tokens", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var sawMaxOutputField atomic.Bool
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_output_tokens"]; ok {
				sawMaxOutputField.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "resp_pelican_unbounded",
				"object": "response",
				"status": "completed",
				"output": []any{map[string]any{
					"type": "message",
					"role": "assistant",
					"content": []any{map[string]any{
						"type": "output_text",
						"text": samplePelicanHTML("4242", "#dbeafe", "#2563eb"),
					}},
				}},
				"usage": map[string]int{"input_tokens": 180, "output_tokens": 520},
			})
		}))
		defer up.Close()

		g, err := s.client(Request{Protocol: "responses", BaseURL: up.URL, Key: "sk-test", Model: "gpt-6.3-astra", Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "responses", BaseURL: up.URL, Key: "sk-test", Model: "gpt-6.3-astra", Timeout: 10}, "dddddddddddddddddddddddddddddddd", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if sawMaxOutputField.Load() {
			t.Fatal("expected /v1/responses pelican request to omit max_output_tokens completely")
		}
		ps, ok := res.(pelicanSummary)
		if !ok || ps.Status != "ok" || !ps.HasSVG {
			t.Fatalf("expected ok pelican on unbounded responses, got %+v", res)
		}
	})

	// 3. If a strict chat proxy rejects omitted max_tokens with 400, recover via 0 -> 64000 -> 32768 -> 12288 -> 8192.
	t.Run("strict_proxy_requiring_max_tokens_recovers_and_steps_down", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			model string
			cap   int
			want  []int
		}{
			{name: "glm_required_cap_16384", model: "glm-5.3-flashx", cap: 16384, want: []int{0, 64000, 32768, 12288}},
			{name: "deepseek_required_cap_8192", model: "deepseek-chat", cap: 8192, want: []int{0, 64000, 32768, 12288, 8192}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, _, _, _ := testSetup(t)
				var seen []int
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					mt := 0
					if v, ok := body["max_tokens"].(float64); ok {
						mt = int(v)
					}
					seen = append(seen, mt)
					if mt == 0 {
						w.WriteHeader(400)
						_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"max_tokens is required"}}`))
						return
					}
					if mt > tc.cap {
						w.WriteHeader(400)
						_, _ = w.Write([]byte(fmt.Sprintf(`{"error":{"type":"invalid_request_error","message":"Invalid max_tokens value, valid range is [1, %d]"}}`, tc.cap)))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []any{map[string]any{
							"message":       map[string]any{"content": samplePelicanHTML("1234", "#dbeafe", "#2563eb")},
							"finish_reason": "stop",
						}},
						"usage": map[string]int{"prompt_tokens": 180, "completion_tokens": 410},
					})
				}))
				defer up.Close()

				g, err := s.client(Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: tc.model, Timeout: 10})
				if err != nil {
					t.Fatal(err)
				}
				res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: tc.model, Timeout: 10}, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
				if err != nil {
					t.Fatal(err)
				}
				ps, ok := res.(pelicanSummary)
				if !ok || ps.Status != "ok" || !ps.HasSVG {
					t.Fatalf("expected successful fallback for %s, got %+v", tc.name, res)
				}
				if fmt.Sprint(seen) != fmt.Sprint(tc.want) {
					t.Fatalf("expected max_tokens sequence %v, got %v", tc.want, seen)
				}
			})
		}
	})

	// 4. Anthropic /v1/messages starts at 128000 and steps down 128000 -> 64000 -> 32768 -> 12288 when capped.
	t.Run("claude5_max_tokens_steps_down_128000_to_64000_to_32768_to_12288", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			cap  int
			want []int
		}{
			{name: "cap_64000", cap: 64000, want: []int{128000, 64000}},
			{name: "cap_32768", cap: 32768, want: []int{128000, 64000, 32768}},
			{name: "cap_16384", cap: 16384, want: []int{128000, 64000, 32768, 12288}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, _, _, _ := testSetup(t)
				var seen []int
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						MaxTokens int `json:"max_tokens"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					seen = append(seen, body.MaxTokens)
					if body.MaxTokens > tc.cap {
						w.WriteHeader(400)
						_, _ = w.Write([]byte(fmt.Sprintf(`{"error":{"type":"invalid_request_error","message":"max_tokens: %d > %d"}}`, body.MaxTokens, tc.cap)))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id":          "msg_pelican_step",
						"type":        "message",
						"role":        "assistant",
						"stop_reason": "end_turn",
						"content":     []any{map[string]any{"type": "text", "text": samplePelicanHTML("2468", "#dbeafe", "#2563eb")}},
						"usage":       map[string]int{"input_tokens": 180, "output_tokens": 410},
					})
				}))
				defer up.Close()

				g, err := s.client(Request{Protocol: "messages", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5-5", Timeout: 10})
				if err != nil {
					t.Fatal(err)
				}
				res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "messages", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5-5", Timeout: 10}, "cccccccccccccccccccccccccccccccc", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
				if err != nil {
					t.Fatal(err)
				}
				ps, ok := res.(pelicanSummary)
				if !ok || ps.Status != "ok" || !ps.HasSVG {
					t.Fatalf("expected successful step-down, got %+v", res)
				}
				if fmt.Sprint(seen) != fmt.Sprint(tc.want) {
					t.Fatalf("max_tokens sequence = %v, want %v", seen, tc.want)
				}
			})
		}
	})
}

func TestPelicanRepairedTruncationAndStaticNoteAndGalleryMine(t *testing.T) {
	t.Run("repaired_svg_marked_truncated_and_excluded_from_peers", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		// Output cut inside <g id="head"> with stop_reason="stop" (simulating legacy proxy dropping max_tokens).
		cutHTML := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}} .w{animation:spin 2s infinite}</style></head><body>` +
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500">` +
			`<rect x="0" y="0" width="800" height="500" fill="#bae6fd"/>` +
			`<g id="bike"><circle class="w" cx="200" cy="360" r="50"/><circle class="w" cx="520" cy="360" r="50"/>` +
			`<path d="M200 360 L360 250 L520 360 Z"/><line x1="200" y1="360" x2="200" y2="310"/>` +
			`<line x1="520" y1="360" x2="520" y2="310"/><rect x="460" y="210" width="60" height="30"/><text x="490" y="230">2247</text></g>` +
			`<g id="pelican"><g id="head"><circle cx="360" cy="180" r="18"/><path d="M360 180`

		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"content": cutHTML},
					"finish_reason": "stop",
				}},
				"usage": map[string]int{"prompt_tokens": 310, "completion_tokens": 12288},
			})
		}))
		defer up.Close()

		truncID := "12121212121212121212121212121212"
		cleanID := "34343434343434343434343434343434"
		seedPelicanArtwork(t, s, cleanID, "claude-opus-5", "web", samplePelicanHTML("9999", "#dbeafe", "#2563eb"), 95)

		g, err := s.client(Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10}, truncID, "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ps, ok := res.(pelicanSummary)
		if !ok {
			t.Fatalf("unexpected result type %T", res)
		}
		if !ps.HasSVG || !ps.Truncated {
			t.Fatalf("repaired truncated SVG must have HasSVG=true & Truncated=true, got %+v", ps)
		}
		if ps.InputTokens != 310 || ps.OutputTokens != 12288 || !ps.UsagePresent {
			t.Fatalf("expected persisted token counts for offline zero_token audit, got %+v", ps)
		}
		if !strings.Contains(ps.Note, "截断") && !strings.Contains(ps.Note, "不完整") {
			t.Fatalf("truncated SVG must not show success note, got %q", ps.Note)
		}

		// Artwork persisted with Truncated=true.
		stored, err := s.store.GetPelicanArtwork(context.Background(), truncID)
		if err != nil || !stored.Truncated {
			t.Fatalf("expected persisted artwork with Truncated=true, got %+v err=%v", stored, err)
		}

		// Gallery for truncID still shows mine (with Truncated=true).
		reqMine := httptest.NewRequest("GET", "/api/reports/"+truncID+"/pelican", nil)
		reqMine.SetPathValue("id", truncID)
		recMine := httptest.NewRecorder()
		s.pelicanGallery(recMine, reqMine)
		if recMine.Code != 200 {
			t.Fatalf("expected 200 for truncated mine gallery, got %d: %s", recMine.Code, recMine.Body.String())
		}
		var galMine pelicanGalleryResponse
		if err := json.Unmarshal(recMine.Body.Bytes(), &galMine); err != nil {
			t.Fatal(err)
		}
		if !galMine.Mine.Truncated {
			t.Fatalf("expected mine slide Truncated=true, got %+v", galMine.Mine)
		}

		// Gallery for cleanID must exclude truncID from peers and best_match.
		reqClean := httptest.NewRequest("GET", "/api/reports/"+cleanID+"/pelican", nil)
		reqClean.SetPathValue("id", cleanID)
		recClean := httptest.NewRecorder()
		s.pelicanGallery(recClean, reqClean)
		if recClean.Code != 200 {
			t.Fatalf("expected 200 for clean gallery, got %d", recClean.Code)
		}
		var galClean pelicanGalleryResponse
		if err := json.Unmarshal(recClean.Body.Bytes(), &galClean); err != nil {
			t.Fatal(err)
		}
		if galClean.BestMatch != nil && galClean.BestMatch.ReportID == truncID {
			t.Fatalf("truncated artwork leaked into best_match: %+v", galClean.BestMatch)
		}
		for _, p := range galClean.Peers {
			if p.ReportID == truncID {
				t.Fatalf("truncated artwork leaked into peers: %+v", p)
			}
		}
	})

	t.Run("static_svg_animation_none_sets_honest_note", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		staticHTML := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}} .wheel{animation:none}</style></head><body>` +
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360">` +
			`<rect width="640" height="360" fill="#e0f2fe"/><circle class="wheel" cx="190" cy="260" r="46"/>` +
			`<circle class="wheel" cx="430" cy="260" r="46"/><text x="320" y="180">2247</text></svg></body></html>`
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"content": staticHTML},
					"finish_reason": "stop",
				}},
				"usage": map[string]int{"prompt_tokens": 120, "completion_tokens": 300},
			})
		}))
		defer up.Close()

		g, err := s.client(Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10}, "56565656565656565656565656565656", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ps := res.(pelicanSummary)
		if !ps.HasSVG || ps.HasAnimation || ps.Truncated {
			t.Fatalf("expected complete static SVG (HasAnimation=false, Truncated=false), got %+v", ps)
		}
		if !strings.Contains(ps.Note, "未检出有效动画") {
			t.Fatalf("expected static-artwork note, got %q", ps.Note)
		}
	})
}

func TestPelicanFlaggedExcludedFromDisplayButMatchedByClonePool(t *testing.T) {
	s, _, _, _ := testSetup(t)
	cloneHTML := samplePelicanHTML("7777", "#dbeafe", "#2563eb")
	flaggedID := "f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1"
	probeID := "f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2"
	cleanID := "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"

	// Seed a flagged cheater artwork with the replayed template HTML.
	seedPelicanArtwork(t, s, flaggedID, "claude-opus-5", "web", cloneHTML, 25)
	if err := s.store.UpdatePelicanVerdict(context.Background(), flaggedID, 25, true); err != nil {
		t.Fatal(err)
	}
	// Seed an unrelated clean artwork with completely different SVG code.
	otherHTML := `<!DOCTYPE html><html><head><style>.stage{display:grid;background:#fef3c7}</style></head><body>` +
		`<div class="stage"><svg viewBox="0 0 900 600" xmlns="http://www.w3.org/2000/svg">` +
		`<polygon points="10,20 300,40 280,220" fill="#f97316"/>` +
		`<polyline points="40,400 180,350 390,410 600,340" stroke="#ef4444" fill="none"/>` +
		`<line x1="50" y1="50" x2="750" y2="50" stroke="#1e293b"/>` +
		`<text x="165" y="148">8192</text></svg></div></body></html>`
	seedPelicanArtwork(t, s, cleanID, "claude-opus-5", "web", otherHTML, 94)

	// New probe returns the exact same template as flaggedID (replayed static template).
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": cloneHTML},
				"finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 180, "completion_tokens": 410},
		})
	}))
	defer up.Close()

	g, err := s.client(Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "chat", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10}, probeID, "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ps := res.(pelicanSummary)
	// BestMatch comes only from the display pool (excludes flaggedID), so it must NOT surface flaggedID.
	if ps.BestMatch != nil && ps.BestMatch.ReportID == flaggedID {
		t.Fatalf("flagged artwork leaked into BestMatch: %+v", ps.BestMatch)
	}
	if ps.SameModelCount != 1 {
		t.Fatalf("SameModelCount must only count unflagged/untruncated same-model artworks (1), got %d", ps.SameModelCount)
	}
	// Clone detection uses the clone pool (includes flaggedID), so template_clone MUST fire referencing flaggedID[:8].
	foundClone := false
	for _, f := range ps.JEVFlags {
		if f.Code == "template_clone" && strings.Contains(f.Detail, flaggedID[:8]) {
			foundClone = true
		}
	}
	if !foundClone {
		t.Fatalf("expected template_clone flag referencing flagged artwork %s, got flags=%+v", flaggedID[:8], ps.JEVFlags)
	}

	// pelicanGallery for flaggedID itself must still show mine (even though flagged=true).
	reqFlagged := httptest.NewRequest("GET", "/api/reports/"+flaggedID+"/pelican", nil)
	reqFlagged.SetPathValue("id", flaggedID)
	recFlagged := httptest.NewRecorder()
	s.pelicanGallery(recFlagged, reqFlagged)
	if recFlagged.Code != 200 {
		t.Fatalf("flagged report's own gallery must still return 200, got %d: %s", recFlagged.Code, recFlagged.Body.String())
	}
	var galFlagged pelicanGalleryResponse
	if err := json.Unmarshal(recFlagged.Body.Bytes(), &galFlagged); err != nil {
		t.Fatal(err)
	}
	if galFlagged.Mine.ReportID != flaggedID || galFlagged.Mine.HTML == "" {
		t.Fatalf("flagged report's mine slide missing: %+v", galFlagged.Mine)
	}

	// pelicanGallery for cleanID must exclude flaggedID from peers and best_match.
	reqClean := httptest.NewRequest("GET", "/api/reports/"+cleanID+"/pelican", nil)
	reqClean.SetPathValue("id", cleanID)
	recClean := httptest.NewRecorder()
	s.pelicanGallery(recClean, reqClean)
	if recClean.Code != 200 {
		t.Fatalf("clean gallery expected 200, got %d", recClean.Code)
	}
	var galClean pelicanGalleryResponse
	if err := json.Unmarshal(recClean.Body.Bytes(), &galClean); err != nil {
		t.Fatal(err)
	}
	if galClean.BestMatch != nil && galClean.BestMatch.ReportID == flaggedID {
		t.Fatalf("flagged artwork leaked into clean gallery best_match: %+v", galClean.BestMatch)
	}
	for _, p := range galClean.Peers {
		if p.ReportID == flaggedID {
			t.Fatalf("flagged artwork leaked into clean gallery peers: %+v", p)
		}
	}
}

func TestPelicanRefusalStopReasonNoteAndAnthropicDeepSeekSkip(t *testing.T) {
	s, _, _, _ := testSetup(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_refusal",
			"type":        "message",
			"role":        "assistant",
			"content":     []any{map[string]any{"type": "text", "text": "I cannot fulfill this request."}},
			"stop_reason": "refusal",
			"usage":       map[string]int{"input_tokens": 50, "output_tokens": 8},
		})
	}))
	defer up.Close()

	g, err := s.client(Request{Protocol: "messages", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5-5", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.runPelicanProbe(context.Background(), g, Request{Protocol: "messages", BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5-5", Timeout: 10}, "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "web", time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Hour).Unix(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ps := res.(pelicanSummary)
	if ps.Status != "invalid_svg" || !strings.Contains(ps.Note, "stop_reason=refusal") {
		t.Fatalf("expected refusal note for stop_reason=refusal, got %+v", ps)
	}

	// Verify hasAnthropicEndpoint catches /anthropic paths without matching ordinary URLs.
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://relay.invalid/anthropic", true},
		{"https://relay.invalid/anthropic/v1", true},
		{"https://relay.invalid/api/anthropic/", true},
		{"https://relay.invalid/v1", false},
		{"https://relay.invalid", false},
	} {
		if got := hasAnthropicEndpoint(tc.url); got != tc.want {
			t.Fatalf("hasAnthropicEndpoint(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestPelicanGalleryHardensLegacyStoredHTML(t *testing.T) {
	s, _, _, _ := testSetup(t)
	poisonID := "d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1"
	peerID := "d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2"

	// Persist a pre-fix corrupted row (simulating legacy stored HTML where
	// <head data-x=">"> swallowed the CSP <meta> inside an attribute value).
	legacyPoison := `<!DOCTYPE html><html><head data-x="><meta http-equiv="Content-Security-Policy" content="` + pelican.StrictCSP + `">">` +
		`<script>fetch('/api/admin/feedback',{credentials:'include'});</script></head><body>` +
		`<svg viewBox="0 0 100 100"><circle cx="50" cy="50" r="30"/><rect x="10" y="10" width="20" height="20"/></svg></body></html>`
	feats := pelican.ExtractFeatures(legacyPoison)
	featJSON, _ := json.Marshal(feats)
	now := time.Now().UTC()
	if err := s.store.SavePelicanArtwork(context.Background(), history.PelicanArtwork{
		ReportID:     poisonID,
		Model:        "glm-4.6",
		ModelCanon:   integrity.CanonModel("glm-4.6"),
		Family:       integrity.ModelFamily("glm-4.6"),
		CreatedAt:    now.Format(time.RFC3339),
		ExpiresAt:    now.Add(time.Hour).Unix(),
		Source:       "web",
		HasSVG:       true,
		ElementCount: 2,
		HTMLBytes:    len(legacyPoison),
		FeaturesJSON: string(featJSON),
		HTML:         legacyPoison,
	}); err != nil {
		t.Fatal(err)
	}
	seedPelicanArtwork(t, s, peerID, "glm-4.6", "web", samplePelicanHTML("4444", "#dbeafe", "#2563eb"), 95)

	wantPrefix := `<head><meta http-equiv="Content-Security-Policy" content="` + pelican.StrictCSP + `">`

	// 1. Serving the legacy row directly as mine MUST harden its HTML.
	reqMine := httptest.NewRequest("GET", "/api/reports/"+poisonID+"/pelican", nil)
	reqMine.SetPathValue("id", poisonID)
	recMine := httptest.NewRecorder()
	s.pelicanGallery(recMine, reqMine)
	if recMine.Code != 200 {
		t.Fatalf("expected 200 for poison mine gallery, got %d: %s", recMine.Code, recMine.Body.String())
	}
	var galMine pelicanGalleryResponse
	if err := json.Unmarshal(recMine.Body.Bytes(), &galMine); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(galMine.Mine.HTML, wantPrefix) || strings.Contains(galMine.Mine.HTML, "data-x=") {
		t.Fatalf("pelicanGallery did not harden legacy mine HTML: %s", galMine.Mine.HTML)
	}

	// 2. Serving the legacy row as a same-model peer MUST also harden its HTML.
	reqPeer := httptest.NewRequest("GET", "/api/reports/"+peerID+"/pelican", nil)
	reqPeer.SetPathValue("id", peerID)
	recPeer := httptest.NewRecorder()
	s.pelicanGallery(recPeer, reqPeer)
	if recPeer.Code != 200 {
		t.Fatalf("expected 200 for peer gallery, got %d: %s", recPeer.Code, recPeer.Body.String())
	}
	var galPeer pelicanGalleryResponse
	if err := json.Unmarshal(recPeer.Body.Bytes(), &galPeer); err != nil {
		t.Fatal(err)
	}
	foundHardenedPeer := false
	for _, p := range galPeer.Peers {
		if p.ReportID == poisonID {
			if !strings.Contains(p.HTML, wantPrefix) || strings.Contains(p.HTML, "data-x=") {
				t.Fatalf("pelicanGallery did not harden legacy peer HTML: %s", p.HTML)
			}
			foundHardenedPeer = true
		}
	}
	if !foundHardenedPeer {
		t.Fatalf("expected legacy peer %s in same-model gallery peers, got %d peers", poisonID, len(galPeer.Peers))
	}

	// 3. Stored v0.1.174 foreign-content <svg><style><foreignObject> bypass row MUST
	//    be completely neutralized at serve time (0 iframe/meta-refresh/script-src/form).
	svgStyleBypassID := "d3d3d3d3d3d3d3d3d3d3d3d3d3d3d3d3"
	svgStyleBypass := `<!DOCTYPE html><html><head><meta http-equiv="Content-Security-Policy" content="` + pelican.StrictCSP + `"></head>` +
		`<body><svg viewBox="0 0 100 100"><style><foreignObject>` +
		`<iframe src="https://evil.example/i11036-iframe"></iframe>` +
		`<meta http-equiv="refresh" content="0;url=https://evil.example/i11036-meta"/>` +
		`<script src="https://evil.example/i11036.js"></script>` +
		`<form action="https://evil.example/i11036-form"><input name="x"/></form>` +
		`</foreignObject></style><circle cx="50" cy="50" r="30"></circle><rect x="10" y="10" width="20" height="20"></rect></svg></body></html>`
	if err := s.store.SavePelicanArtwork(context.Background(), history.PelicanArtwork{
		ReportID:     svgStyleBypassID,
		Model:        "glm-4.6",
		ModelCanon:   integrity.CanonModel("glm-4.6"),
		Family:       integrity.ModelFamily("glm-4.6"),
		CreatedAt:    now.Format(time.RFC3339),
		ExpiresAt:    now.Add(time.Hour).Unix(),
		Source:       "web",
		HasSVG:       true,
		ElementCount: 2,
		HTMLBytes:    len(svgStyleBypass),
		FeaturesJSON: string(featJSON),
		HTML:         svgStyleBypass,
	}); err != nil {
		t.Fatal(err)
	}
	reqBypass := httptest.NewRequest("GET", "/api/reports/"+svgStyleBypassID+"/pelican", nil)
	reqBypass.SetPathValue("id", svgStyleBypassID)
	recBypass := httptest.NewRecorder()
	s.pelicanGallery(recBypass, reqBypass)
	if recBypass.Code != 200 {
		t.Fatalf("expected 200 for svg-style bypass gallery, got %d: %s", recBypass.Code, recBypass.Body.String())
	}
	var galBypass pelicanGalleryResponse
	if err := json.Unmarshal(recBypass.Body.Bytes(), &galBypass); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(galBypass.Mine.HTML, wantPrefix) {
		t.Fatalf("pelicanGallery missing strict CSP on hardened svg-style bypass row: %s", galBypass.Mine.HTML)
	}
	lowerBypass := strings.ToLower(galBypass.Mine.HTML)
	for _, forbidden := range []string{"evil.example", "foreignobject", "<iframe", "refresh", "<form", "i11036"} {
		if strings.Contains(lowerBypass, forbidden) {
			t.Fatalf("pelicanGallery leaked %q from stored svg-style bypass row: %s", forbidden, galBypass.Mine.HTML)
		}
	}
}
