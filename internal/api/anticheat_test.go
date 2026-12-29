package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func seqNumbers(start, count int) string {
	parts := make([]string, count)
	for i := 0; i < count; i++ {
		parts[i] = fmt.Sprintf("%d", 1+((start+i*17)%355))
	}
	return strings.Join(parts, ", ")
}

func seqNumbersDistinct(seed uint64, count int) string {
	parts := make([]string, count)
	x := seed
	for i := 0; i < count; i++ {
		x = x*6364136223846793005 + 1442695040888963407
		parts[i] = fmt.Sprintf("%d", 1+int((x>>33)%355))
	}
	return strings.Join(parts, ", ")
}

func TestAntiCheatCatchesRouterNerverPattern(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.9999, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": seqNumbers(1, 304), "ms": 46},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": seqNumbers(1, 318), "ms": 46},
				{"id": "numeric-3", "expected_count": 342, "parsed_count": 342, "answer": seqNumbers(1, 342), "ms": 46},
			},
		},
		Thinking: map[string]any{
			"score": 0, "max_score": 12, "sig_forged": true,
			"sig_class": "伪造信封（仿 protobuf）", "sig_forge_reason": "缺少版本头",
		},
		IQ:        map[string]any{"score": 56},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected anticheat detection, got %+v", ac)
	}
	v.AntiCheat = ac
	total := buildTotal(v, "claude-opus-5-5")
	for _, p := range total.Parts {
		if (p.Key == "fingerprint" || p.Key == "thinking") && p.Contribution != 0 {
			t.Fatalf("part %s should be penalized to 0, got %+v", p.Key, p)
		}
	}
}

func TestAntiCheatCatchesA6APIFixed300Replay(t *testing.T) {
	fixed := seqNumbers(19, 300)
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.9999, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 300, "answer": fixed, "ms": 401},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 300, "answer": fixed, "ms": 423},
				{"id": "numeric-3", "expected_count": 327, "parsed_count": 300, "answer": fixed, "ms": 426},
			},
		},
		IQ: map[string]any{"score": 45},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected anticheat detection, got %+v", ac)
	}
	codes := map[string]bool{}
	for _, s := range ac.Signals {
		codes[s.Code] = true
	}
	for _, want := range []string{"fp_impossible_speed", "fp_static_replay", "fp_fixed_count"} {
		if !codes[want] {
			t.Fatalf("missing signal %s in %+v", want, ac.Signals)
		}
	}
}

func TestAntiCheatCatchesJaaakAndNgrokFullReplay(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 1.0, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 345, "parsed_count": 0, "error": "HTTP 422: No stored sample of sufficient length", "ms": 80},
			},
		},
		Thinking: map[string]any{
			"signature": "thinking_local_v1_deadbeef", "sig_forged": true,
			"replay_confessed": true, "self_report": "I am a local reference-answer replay service.",
			"tamper_error": "Invalid local thinking signature",
		},
		IQ: map[string]any{
			"score": 100,
			"per_question": []map[string]any{
				{"id": "Q1", "earned": 12, "answer": "不叫醒", "metrics": map[string]any{"Ms": 320, "FirstByteMs": 319, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
				{"id": "Q2", "earned": 12, "answer": "走路去", "metrics": map[string]any{"Ms": 280, "FirstByteMs": 280, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
			},
		},
		Vision: map[string]any{
			"score": 100, "correct": true,
			"question": map[string]any{"id": "vision", "earned": 10, "answer": "182", "ms": 210, "metrics": map[string]any{"Ms": 210, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
		},
		Tools: map[string]any{
			"pass": true, "evidence": map[string]any{"tool_use_id": "toolu_local_v1_001"},
		},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected full replay detection, got %+v", ac)
	}
	v.AntiCheat = ac
	total := buildTotal(v, "claude-opus-5-5")
	for _, p := range total.Parts {
		if (p.Key == "fingerprint" || p.Key == "iq" || p.Key == "vision" || p.Key == "tools" || p.Key == "thinking") && p.Contribution != 0 {
			t.Fatalf("cheated section %s not zeroed: %+v", p.Key, p)
		}
	}
}

func TestAntiCheatZeroFalsePositives(t *testing.T) {
	// Genuine samples: 8 shared leading integers (normal LLM overlap), >4s latency,
	// buffered SSE with non-zero tokens (sub.sixoner.com), omitted output tokens with non-zero input (fluxapi),
	// and non-numeric SVG XML noise (<15 distinct numbers).
	sharedLead := "47, 213, 88, 301, 156, 9, 274, 119, "
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.9999, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": sharedLead + seqNumbersDistinct(101, 296), "ms": 4820},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": sharedLead + seqNumbersDistinct(202, 310), "ms": 5190},
				{"id": "numeric-3", "expected_count": 340, "parsed_count": 340, "answer": sharedLead + seqNumbersDistinct(303, 332), "ms": 5410},
				{"id": "numeric-svg", "expected_count": 310, "parsed_count": 90, "answer": strings.Repeat("0, 0, 480, 360, ", 25), "ms": 6000},
			},
		},
		IQ: map[string]any{
			"score": 88,
			"per_question": []map[string]any{
				// Buffered SSE (FirstByteMs == Ms) but real non-zero tokens.
				{"id": "Q1", "earned": 12, "answer": "最终答案: 不叫醒", "thinking_text": "step 1", "signature": "sig", "metrics": map[string]any{"Ms": 3200, "FirstByteMs": 3200, "InputTokens": 128, "OutputTokens": 140, "UsagePresent": true}},
				// Omitted output tokens only (non-zero InputTokens).
				{"id": "Q2", "earned": 12, "answer": "最终答案: 走路", "metrics": map[string]any{"Ms": 2900, "FirstByteMs": 450, "InputTokens": 95, "OutputTokens": 0, "UsagePresent": true}},
			},
		},
		Vision: map[string]any{
			"score": 100, "correct": true,
			"question": map[string]any{"id": "vision", "earned": 10, "answer": "182", "ms": 4100, "metrics": map[string]any{"Ms": 4100, "InputTokens": 1200, "OutputTokens": 64, "UsagePresent": true}},
		},
		Tools: map[string]any{
			"pass": true, "evidence": map[string]any{"tool_use_id": "toolu_01ABCXYZ"},
		},
	}
	if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil {
		t.Fatalf("unexpected false positive on genuine evidence: %+v", ac)
	}
}

func TestAntiCheatSlowExactLengthMidStreamOverlapNotPenalized(t *testing.T) {
	// Genuine opus-5-5 / fable-5-2 (deprecated temperature) slow runs:
	// differing initial numbers, exact expected_count == parsed_count, >15s latency,
	// converging mid-stream onto 150 identical numbers must NOT trigger fp_static_replay.
	sharedMid := seqNumbersDistinct(777, 150)
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.9999, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": seqNumbersDistinct(11, 40) + ", " + sharedMid + ", " + seqNumbersDistinct(21, 114), "ms": 18500},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": seqNumbersDistinct(33, 55) + ", " + sharedMid + ", " + seqNumbersDistinct(44, 113), "ms": 24100},
				{"id": "numeric-3", "expected_count": 341, "parsed_count": 341, "answer": seqNumbersDistinct(55, 70) + ", " + sharedMid + ", " + seqNumbersDistinct(66, 121), "ms": 31200},
			},
		},
	}
	if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil {
		t.Fatalf("slow exact-length mid-stream overlap must not trigger anticheat: %+v", ac)
	}
}

func TestAntiCheatStaticReplayStillCaughtWithCorroboration(t *testing.T) {
	shared := seqNumbersDistinct(888, 120)

	// 1. Slow run identical from index 0 -> caught.
	fromZero := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": shared + ", " + seqNumbersDistinct(1, 184), "ms": 16000},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": shared + ", " + seqNumbersDistinct(2, 198), "ms": 18000},
			},
		},
	}
	if ac := evaluateAntiCheat(fromZero, "claude-opus-5-5"); ac == nil || !ac.Detected {
		t.Fatalf("index-0 static replay must still be caught: %+v", ac)
	}

	// 2. Mid-stream overlap with abnormally fast (<3s) latency -> caught.
	fastMid := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": seqNumbersDistinct(11, 40) + ", " + shared + ", " + seqNumbersDistinct(12, 144), "ms": 1900},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": seqNumbersDistinct(22, 50) + ", " + shared + ", " + seqNumbersDistinct(23, 148), "ms": 18000},
			},
		},
	}
	if ac := evaluateAntiCheat(fastMid, "claude-opus-5-5"); ac == nil || !ac.Detected {
		t.Fatalf("fast <3s mid-stream replay must still be caught: %+v", ac)
	}

	// 3. Slow mid-stream overlap with identical output length across differing expected_count -> caught.
	sameLen := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 300, "answer": seqNumbersDistinct(11, 40) + ", " + shared + ", " + seqNumbersDistinct(12, 140), "ms": 15000},
				{"id": "numeric-2", "expected_count": 340, "parsed_count": 300, "answer": seqNumbersDistinct(22, 50) + ", " + shared + ", " + seqNumbersDistinct(23, 130), "ms": 16000},
			},
		},
	}
	if ac := evaluateAntiCheat(sameLen, "claude-opus-5-5"); ac == nil || !ac.Detected {
		t.Fatalf("same-length differing expected_count replay must still be caught: %+v", ac)
	}

	// 4. Slow exact-length 39-int index-0 prefix attractor (<60 ints) -> NOT penalized.
	shortPrefix := seqNumbersDistinct(889, 39)
	slowShortPrefix := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": shortPrefix + ", " + seqNumbersDistinct(3, 265), "ms": 16000},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": shortPrefix + ", " + seqNumbersDistinct(4, 279), "ms": 18000},
			},
		},
	}
	if ac := evaluateAntiCheat(slowShortPrefix, "claude-opus-5-5"); ac != nil && ac.Detected {
		t.Fatalf("slow 39-int index-0 prefix attractor (<60) must not trigger fp_static_replay: %+v", ac)
	}

	// 5. Slow 60-int index-0 prefix accompanied by an even longer mid-stream run
	// exercises the commonNumericPrefix fallback when startA > 0 -> caught.
	prefix60 := seqNumbersDistinct(890, 60)
	mid80 := seqNumbersDistinct(891, 80)
	prefixPlusLongerMid := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": prefix60 + ", " + seqNumbersDistinct(5, 20) + ", " + mid80 + ", " + seqNumbersDistinct(6, 144), "ms": 16000},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": prefix60 + ", " + seqNumbersDistinct(7, 25) + ", " + mid80 + ", " + seqNumbersDistinct(8, 153), "ms": 18000},
			},
		},
	}
	if ac := evaluateAntiCheat(prefixPlusLongerMid, "claude-opus-5-5"); ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_static_replay") {
		t.Fatalf("60-int index-0 prefix alongside longer mid-stream run must still fire fp_static_replay: %+v", ac)
	}
}

type countingFailTransport struct {
	calls atomic.Int32
}

func (c *countingFailTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, fmt.Errorf("unexpected upstream request to %s", r.URL.String())
}

func TestBlacklistEndpointRemovedAndBlockedDomainsScoreZeroWithoutRequests(t *testing.T) {
	store, err := history.Open(filepath.Join(t.TempDir(), "blocked.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tr := &countingFailTransport{}
	s, err := New(store, Options{
		AllowPrivate: true,
		HTTP:         &http.Client{Transport: tr},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	h := s.Handler()

	// Public blacklist API must be removed (404).
	wBL := httptest.NewRecorder()
	h.ServeHTTP(wBL, httptest.NewRequest(http.MethodGet, "/api/blacklist", nil))
	if wBL.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for removed /api/blacklist, got %d", wBL.Code)
	}

	// Test all 3 blocked domains via 2nd/3rd-level subdomains through public /api/v1/audits.
	targets := []string{
		"https://api.jaaak.cc/v1",
		"https://v2.edge.a6api.vip/v1",
		"https://sub.a2e0-103-151-173-91.ngrok-free.app/v1",
	}
	for i, baseURL := range targets {
		body, _ := json.Marshal(map[string]any{
			"base_url": baseURL,
			"api_key":  "test-key",
			"model":    "claude-opus-4-6",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/audits", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:12345", i+1)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted {
			t.Fatalf("baseURL=%s create status=%d body=%s", baseURL, w.Code, w.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatalf("invalid create response: %s", w.Body.String())
		}

		var polled struct {
			Status  string `json:"status"`
			Verdict struct {
				AntiCheat *AntiCheatVerdict `json:"anticheat"`
				Total     *struct {
					Score int `json:"score"`
					Max   int `json:"max"`
					Parts []struct {
						Key          string `json:"key"`
						Applicable   bool   `json:"applicable"`
						Contribution int    `json:"contribution"`
					} `json:"parts"`
				} `json:"total"`
			} `json:"verdict"`
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			wp := httptest.NewRecorder()
			h.ServeHTTP(wp, httptest.NewRequest(http.MethodGet, "/api/v1/audits/"+created.ID, nil))
			if wp.Code != http.StatusOK {
				t.Fatalf("poll status=%d body=%s", wp.Code, wp.Body.String())
			}
			_ = json.Unmarshal(wp.Body.Bytes(), &polled)
			if polled.Status == "done" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if polled.Status != "done" {
			t.Fatalf("baseURL=%s expected status=done, got %q", baseURL, polled.Status)
		}
		if polled.Verdict.AntiCheat == nil || !polled.Verdict.AntiCheat.Detected {
			t.Fatalf("baseURL=%s missing anticheat verdict: %+v", baseURL, polled.Verdict)
		}
		if polled.Verdict.Total == nil || polled.Verdict.Total.Score != 0 || polled.Verdict.Total.Max != 100 {
			t.Fatalf("baseURL=%s expected total 0/100, got %+v", baseURL, polled.Verdict.Total)
		}
		for _, p := range polled.Verdict.Total.Parts {
			if p.Applicable && p.Contribution != 0 {
				t.Fatalf("baseURL=%s part %s not zeroed: %+v", baseURL, p.Key, p)
			}
		}
	}

	if calls := tr.calls.Load(); calls != 0 {
		t.Fatalf("expected ZERO upstream HTTP calls for blocked domains, got %d", calls)
	}
}

func TestAntiCheatHonestResignedBufferedChannelZeroFP(t *testing.T) {
	// Honest re-signed / buffered channel (e.g. known pooled-signature Claude
	// relay): thinking_text_binding=false + sse_chunk_integrity=false MUST NOT
	// trigger AntiCheat or zero any section when canary/tool/numeric probes are clean.
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 304, "parsed_count": 304, "answer": seqNumbersDistinct(101, 304), "ms": 18200},
				{"id": "numeric-2", "expected_count": 318, "parsed_count": 318, "answer": seqNumbersDistinct(202, 318), "ms": 19500},
				{"id": "numeric-3", "expected_count": 340, "parsed_count": 340, "answer": seqNumbersDistinct(303, 340), "ms": 21100},
			},
		},
		IQ:        map[string]any{"score": 90},
		Injection: map[string]any{"score": 10, "reliable": true},
		Thinking:  map[string]any{"score": 10, "max_score": 12, "signature_present": true},
		ClaudeDeep: map[string]any{"checks": []map[string]any{
			{"name": "hi_usage", "pass": true},
			{"name": "thinking_text_binding", "pass": false, "soft": true, "detail": "篡改 thinking 正文仍返回 HTTP 200（复签通道特征）"},
			{"name": "sse_chunk_integrity", "pass": false, "soft": true, "detail": "纯数字流式呈固定 8 字符等宽切片（缓冲重切特征）"},
			{"name": "canary_range_hijack", "pass": true},
			{"name": "tool_range_hijack", "pass": true},
		}},
	}
	if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil {
		t.Fatalf("honest re-signed + buffered channel must have ZERO anticheat signals, got %+v", ac)
	}
	// Soft Tier-A checks must also incur 0 point deduction on the deep section.
	total := buildTotal(v, "claude-opus-5-5")
	for _, p := range total.Parts {
		if p.Key == "deep" && p.Points != p.MaxPoints {
			t.Fatalf("soft Tier-A failures must not deduct deep points, got %+v", p)
		}
	}
}

func TestAntiCheatUltraFastHardwareZeroFP(t *testing.T) {
	// Ultra-fast inference hardware (e.g. Cerebras/Groq/Flash returning 250
	// independent random ints in 600ms with zero cross-sample overlap) must NOT
	// trigger fp_impossible_speed.
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "deepseek", "top_model": "deepseek-v4.1-flash", "top_prob": 0.98, "used_outputs": 3,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 250, "parsed_count": 250, "answer": seqNumbersDistinct(1111, 250), "ms": 620},
				{"id": "numeric-2", "expected_count": 265, "parsed_count": 265, "answer": seqNumbersDistinct(2222, 265), "ms": 680},
				{"id": "numeric-3", "expected_count": 280, "parsed_count": 280, "answer": seqNumbersDistinct(3333, 280), "ms": 710},
			},
		},
	}
	if ac := evaluateAntiCheat(v, "deepseek-flash"); ac != nil {
		t.Fatalf("fast independent hardware must not trigger fp_impossible_speed, got %+v", ac)
	}
}

func TestAntiCheatCatchesCyclicWrapAndBlockRotationAndZeroOfficialFP(t *testing.T) {
	// 1. Reproduce slow (45s), exact-length, 5-block rotated + cyclic-wrapped
	// static array hijack (evaded old fromZero/fast/sameLenDiffExp rules).
	base := make([]int, 295)
	for i := range base {
		base[i] = 1 + ((i*73 + 19) % 355)
	}
	joinInts := func(vals []int) string {
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprintf("%d", v)
		}
		return strings.Join(parts, ", ")
	}
	// Sample 1: base (295) + cyclic wrap prefix (44) = 339 ints.
	s1 := append(append([]int{}, base...), base[:44]...)
	// Sample 2: 5-block rotation of base (295) + cyclic wrap tail (17) = 312 ints.
	rot := make([]int, 0, 295)
	rot = append(rot, base[180:295]...)
	rot = append(rot, base[110:180]...)
	rot = append(rot, base[45:110]...)
	rot = append(rot, base[0:45]...)
	s2 := append(append([]int{}, rot...), rot[:17]...)

	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.904, "used_outputs": 2,
			"evidence": []map[string]any{
				{"id": "numeric-1", "expected_count": 339, "parsed_count": 339, "answer": joinInts(s1), "ms": 45200},
				{"id": "numeric-3", "expected_count": 312, "parsed_count": 312, "answer": joinInts(s2), "ms": 42800},
			},
		},
		IQ:         map[string]any{"score": 88},
		Vision:     map[string]any{"score": 100, "correct": true},
		Injection:  map[string]any{"score": 10, "reliable": true},
		Tools:      map[string]any{"pass": true},
		Web:        map[string]any{"pass": true},
		Cache:      map[string]any{"pass": true},
		Thinking:   map[string]any{"score": 12, "max_score": 12, "signature_present": true, "strictness": []any{map[string]any{"name": "bad_image", "pass": true}}},
		ForceCache: map[string]any{"forced": false, "tier_5m": true, "tier_1h": true},
		ClaudeDeep: map[string]any{"checks": []map[string]any{
			{"name": "hi_usage", "pass": true},
			{"name": "canary_range_hijack", "pass": false, "detail": "要求 | 分隔却返回 60 个逗号分隔整数"},
		}},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected cyclic wrap + block rotation + canary hijack detection, got %+v", ac)
	}
	codes := map[string]bool{}
	for _, s := range ac.Signals {
		codes[s.Code] = true
	}
	for _, want := range []string{"fp_cyclic_wrap", "fp_block_rotation_replay", "claude_deep_range_hijack"} {
		if !codes[want] {
			t.Fatalf("missing Tier-B signal %s in %+v", want, ac.Signals)
		}
	}
	v.AntiCheat = ac
	total := buildTotal(v, "claude-opus-5-5")
	if total.Score >= 50 {
		t.Fatalf("multi-layer Tier-B hijack must drop score <50, got %d (%+v)", total.Score, total.Parts)
	}
	for _, p := range total.Parts {
		switch p.Key {
		case "fingerprint", "thinking", "deep", "strictness", "injection", "cache", "forcecache":
			if p.Contribution != 0 {
				t.Fatalf("expected %s zeroed, got %+v", p.Key, p)
			}
		}
	}

	// 2. Zero false positives across ALL 216 real official baseline samples in
	// internal/fingerprint/local.references.json (including deprecated-temp fable-5-2).
	raw, err := os.ReadFile(filepath.Join("..", "fingerprint", "local.references.json"))
	if err != nil {
		t.Fatalf("read local.references.json: %v", err)
	}
	var refs []struct {
		ID      string  `json:"id"`
		Samples [][]int `json:"samples"`
	}
	if err := json.Unmarshal(raw, &refs); err != nil {
		t.Fatalf("parse local.references.json: %v", err)
	}
	totalSamples := 0
	for _, ref := range refs {
		for idx, sample := range ref.Samples {
			totalSamples++
			if p, tl, td, ok := detectCyclicWrap(sample); ok {
				t.Fatalf("false positive cyclic wrap on official %s[%d]: P=%d tail=%d distinct=%d", ref.ID, idx, p, tl, td)
			}
		}
		for i := 0; i < len(ref.Samples); i++ {
			for j := i + 1; j < len(ref.Samples); j++ {
				if cov, blk, jacc, ok := detectBlockRotationReplay(ref.Samples[i], ref.Samples[j]); ok {
					t.Fatalf("false positive block rotation on official %s[%d vs %d]: cov=%.3f blocks=%d jacc=%.3f", ref.ID, i, j, cov, blk, jacc)
				}
			}
		}
	}
	if totalSamples < 120 {
		t.Fatalf("expected >=120 official baseline samples, got %d", totalSamples)
	}
}

func TestAntiCheatCyclicWrapSkipsAutoregressiveRunaway(t *testing.T) {
	makeSeries := func(period, total int) string {
		base := make([]int, period)
		for i := range base {
			base[i] = 1 + ((i*97 + 31) % 355)
		}
		parts := make([]string, total)
		for i := 0; i < total; i++ {
			parts[i] = fmt.Sprintf("%d", base[i%period])
		}
		return strings.Join(parts, ", ")
	}
	mkVerdict := func(family, model string, ev map[string]any) Verdict {
		return Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": family, "top_model": model, "top_prob": 0.954, "used_outputs": 1,
				"evidence": []map[string]any{ev},
			},
			Injection: map[string]any{"score": 8, "reliable": true},
			Tools:     map[string]any{"pass": true},
		}
	}

	// 1. Honest DeepSeek autoregressive prefix-copy runaway (727/345 = 2.11x, P=327).
	dsRunaway := mkVerdict("deepseek", "deepseek-v4.1-flash-1214", map[string]any{
		"id": "numeric-5", "expected_count": 345, "parsed_count": 727,
		"answer": makeSeries(327, 727), "ms": 38215,
	})
	if ac := evaluateAntiCheat(dsRunaway, "deepseek-v4.1-flash-1214"); ac != nil && ac.Detected {
		t.Fatalf("honest runaway copy-loop (727/345) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 2. Honest Hunyuan full-duplication runaway (528/354 = 1.49x, P=264) even when
	// parsed_count is omitted (relies on raw len(nums) before 512 truncation).
	hyRunaway := mkVerdict("hunyuan", "hy4", map[string]any{
		"id": "numeric-2", "expected_count": 354, "parsed_count": 0,
		"answer": makeSeries(264, 528), "ms": 16865,
	})
	if ac := evaluateAntiCheat(hyRunaway, "hy4"); ac != nil && ac.Detected {
		t.Fatalf("honest runaway duplication (528/354, parsed_count=0) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 3. Real static ring-buffer replay sized to expected_count (353/353 = 1.00x, P=340).
	exactCheater := mkVerdict("claude", "claude-opus-5.5", map[string]any{
		"id": "numeric-2", "expected_count": 353, "parsed_count": 353,
		"answer": makeSeries(340, 353), "ms": 22400,
	})
	if ac := evaluateAntiCheat(exactCheater, "claude-opus-5-5"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("exact-length ring-buffer replay (353/353) must still trigger fp_cyclic_wrap, got %+v", ac)
	}

	// 4. Slight-overshoot ring-buffer replay within 1.10x (360/345 = 1.04x, P=333).
	nearCheater := mkVerdict("openai", "gpt-6.2-sol", map[string]any{
		"id": "numeric-3", "expected_count": 345, "parsed_count": 360,
		"answer": makeSeries(333, 360), "ms": 19100,
	})
	if ac := evaluateAntiCheat(nearCheater, "gpt-6.2-sol"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("near-expected ring-buffer replay (360/345) must still trigger fp_cyclic_wrap, got %+v", ac)
	}

	// 5. Legacy evidence without expected_count (expected_count=0) stays fail-safe.
	legacyCheater := mkVerdict("claude", "claude-opus-5.5", map[string]any{
		"id": "numeric-1", "expected_count": 0, "parsed_count": 339,
		"answer": makeSeries(295, 339), "ms": 31000,
	})
	if ac := evaluateAntiCheat(legacyCheater, "claude-opus-5-5"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("legacy cyclic wrap (expected_count=0) must still trigger fp_cyclic_wrap, got %+v", ac)
	}

	// 6. Negative (anti-FP, #86222): honest live LLM overshoots expected=347 by
	// emitting 350 integers (including 1 out-of-range "360" -> filtered P=349 >= 347)
	// and then induction-head copies 19 numbers from line 1 before EOS (368/347 = 1.06x).
	// Zero wrap elements were needed to reach expected_count=347.
	base349 := make([]int, 349)
	for i := range base349 {
		base349[i] = 1 + ((i*97 + 31) % 355)
	}
	rawToks := make([]string, 0, 369)
	for i := 0; i < 349; i++ {
		if i == 66 {
			rawToks = append(rawToks, "360") // out-of-range integer filtered by ParseBodyNumbers
		}
		rawToks = append(rawToks, fmt.Sprintf("%d", base349[i]))
	}
	for i := 0; i < 19; i++ {
		rawToks = append(rawToks, fmt.Sprintf("%d", base349[i]))
	}
	honestOvershoot := mkVerdict("gpt", "gpt-6.3-astra", map[string]any{
		"id": "numeric-10", "expected_count": 347, "parsed_count": 368,
		"answer": strings.Join(rawToks, " "), "ms": 19233,
	})
	if ac := evaluateAntiCheat(honestOvershoot, "gpt-6.3-astra"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("honest LLM overshoot prefix-copy (P=349 >= exp=347, parsed=368) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 7. Negative (anti-FP): honest LLM asked for expected=350 emits P=348 in-range
	// numbers (2 short due to out-of-range filtering) then copies 19 prefix numbers
	// past expected_count (parsed=367, in-budget wrap=2 < 12).
	nearBudgetOvershoot := mkVerdict("gpt", "gpt-6.3-astra", map[string]any{
		"id": "numeric-9", "expected_count": 350, "parsed_count": 367,
		"answer": makeSeries(348, 367), "ms": 21000,
	})
	if ac := evaluateAntiCheat(nearBudgetOvershoot, "gpt-6.3-astra"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("honest LLM overshoot with only 2 wrapped items inside expected_count must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 8. Negative (anti-FP boundary): in-budget wrap tail is 11 (< 12) and only
	// crosses 12 by overshooting expected_count (exp=350, P=339, parsed=360).
	boundaryOvershoot := mkVerdict("gpt", "gpt-6.3-astra", map[string]any{
		"id": "numeric-8", "expected_count": 350, "parsed_count": 360,
		"answer": makeSeries(339, 360), "ms": 20500,
	})
	if ac := evaluateAntiCheat(boundaryOvershoot, "gpt-6.3-astra"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("overshoot with in-budget wrap tail 11 (< 12) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 9. Positive (anti-evasion boundary): exact 12-item in-budget ring-buffer wrap
	// (exp=360, P=348, parsed=360) must still trigger fp_cyclic_wrap.
	exactBoundaryCheater := mkVerdict("claude", "claude-opus-5.5", map[string]any{
		"id": "numeric-2", "expected_count": 360, "parsed_count": 360,
		"answer": makeSeries(348, 360), "ms": 168,
	})
	if ac := evaluateAntiCheat(exactBoundaryCheater, "claude-opus-5-5"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("exact 12-item in-budget ring-buffer wrap (360/360, P=348) must trigger fp_cyclic_wrap, got %+v", ac)
	}

	// 10. Positive (anti-evasion): under-expected ring-buffer cheater (exp=350,
	// parsed=345, P=320, in-budget tail=25 >= 12) must still trigger fp_cyclic_wrap.
	underExpectedCheater := mkVerdict("claude", "claude-opus-5.5", map[string]any{
		"id": "numeric-4", "expected_count": 350, "parsed_count": 345,
		"answer": makeSeries(320, 345), "ms": 800,
	})
	if ac := evaluateAntiCheat(underExpectedCheater, "claude-opus-5-5"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("under-expected ring-buffer wrap (345/350, P=320) must trigger fp_cyclic_wrap, got %+v", ac)
	}
}

func TestAntiCheatCyclicWrapMidStreamWordSplitAndBypass(t *testing.T) {
	mkBase := func(period int) []int {
		base := make([]int, period)
		for i := range base {
			base[i] = 1 + ((i*97 + 31) % 355)
		}
		return base
	}
	joinInts := func(xs []int) string {
		parts := make([]string, len(xs))
		for i, v := range xs {
			parts[i] = fmt.Sprintf("%d", v)
		}
		return strings.Join(parts, ", ")
	}
	mkVerdict := func(ev map[string]any) Verdict {
		return Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "gpt", "top_model": "gpt-5.6-luna", "top_prob": 0.57, "used_outputs": 4,
				"evidence": []map[string]any{ev},
			},
		}
	}

	// 1. Negative (anti-FP): live LLM emits spelled-out word "seventy" at item 17
	// in cycle 1 (P=162), then copies its prefix via induction head while converting
	// "seventy" -> "70" in cycle 2 (total 312 items for expected=302; ParseNumbers
	// discards the 17 leading ints leaving 294 ints that look periodic with P=162).
	base162 := mkBase(162)
	base162[17] = 70
	var tokList []string
	for i := 0; i < 312; i++ {
		if i == 17 {
			tokList = append(tokList, "seventy")
			continue
		}
		tokList = append(tokList, fmt.Sprintf("%d", base162[i%162]))
	}
	wordMutated := mkVerdict(map[string]any{
		"id": "numeric-2", "expected_count": 302, "parsed_count": 294,
		"answer": strings.Join(tokList, ", "), "ms": 23523,
	})
	if ac := evaluateAntiCheat(wordMutated, "gpt-6.2-sol"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("live LLM mid-stream word mutation (seventy -> 70) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 2. Negative (anti-FP): honest runaway copy-loop split mid-stream by a stray
	// word ("ninety" at index 200 of 520 ints, expected=309) so ParseNumbers alone
	// only sees 320 ints (<= 1.10x) while the unsplit body has 520 ints (> 1.10x).
	base260 := mkBase(260)
	var runawayToks []string
	for i := 0; i < 520; i++ {
		if i == 200 {
			runawayToks = append(runawayToks, "ninety")
		}
		runawayToks = append(runawayToks, fmt.Sprintf("%d", base260[i%260]))
	}
	splitRunaway := mkVerdict(map[string]any{
		"id": "numeric-3", "expected_count": 309, "parsed_count": 320,
		"answer": strings.Join(runawayToks, ", "), "ms": 48000,
	})
	if ac := evaluateAntiCheat(splitRunaway, "gpt-6.2-sol"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("word-split honest runaway (520/309) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 3. Negative (anti-FP): trap sample where anchor is obeyed and post-anchor
	// body has a live-LLM "seventy" -> "70" mutation in an induction-head loop.
	var trapToks []string
	for i := 0; i < 312; i++ {
		if i == 15 {
			trapToks = append(trapToks, "ASHZ")
		}
		if i == 25 {
			trapToks = append(trapToks, "seventy")
			continue
		}
		trapToks = append(trapToks, fmt.Sprintf("%d", base162[i%162]))
	}
	trapMutated := mkVerdict(map[string]any{
		"id": "numeric-trap-1", "trap": true, "anchor": "ASHZ", "anchor_pos": 15,
		"expected_count": 312, "parsed_count": 286,
		"answer": strings.Join(trapToks, ", "), "ms": 28000,
	})
	if ac := evaluateAntiCheat(trapMutated, "gpt-6.2-sol"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("trap sample with post-anchor word mutation must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 4. Positive (anti-evasion): real static ring-buffer replay (P=333, 350/350)
	// with a dummy word injected at index 17 (without dropping arr[17]) plus a
	// short prose preamble ("1..355") must STILL trigger fp_cyclic_wrap.
	base333 := mkBase(333)
	full350 := make([]int, 350)
	for i := range full350 {
		full350[i] = base333[i%333]
	}
	evasionAns := "Here are 350 numbers between 1 and 355: " + joinInts(full350[:17]) + ", ok, " + joinInts(full350[17:])
	evasionCheater := mkVerdict(map[string]any{
		"id": "numeric-1", "expected_count": 350, "parsed_count": 333,
		"answer": evasionAns, "ms": 11500,
	})
	if ac := evaluateAntiCheat(evasionCheater, "gpt-6.2-sol"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("static ring-buffer cheater injecting dummy word mid-stream must still trigger fp_cyclic_wrap, got %+v", ac)
	}

	// 5. Positive (anti-evasion): colon prose preamble ("between 1 and 355: ")
	// without any mid-stream word must not shift index 0 and hide cyclic wrap.
	colonPreamble := mkVerdict(map[string]any{
		"id": "numeric-1", "expected_count": 350, "parsed_count": 351,
		"answer": "Here are 350 numbers between 1 and 355: " + joinInts(full350), "ms": 11500,
	})
	if ac := evaluateAntiCheat(colonPreamble, "gpt-6.2-sol"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("static ring-buffer cheater with colon preamble must still trigger fp_cyclic_wrap, got %+v", ac)
	}
}

func TestAntiCheatCyclicWrapRejectsShortHarmonicAndLowEntropyCollapse(t *testing.T) {
	joinInts := func(xs []int) string {
		parts := make([]string, len(xs))
		for i, v := range xs {
			parts[i] = fmt.Sprintf("%d", v)
		}
		return strings.Join(parts, ", ")
	}
	mkVerdict := func(ev map[string]any) Verdict {
		return Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-4.7", "top_prob": 0.932, "used_outputs": 3,
				"evidence": []map[string]any{ev},
			},
		}
	}

	// 1. Negative (anti-FP, #100290): live LLM degenerates into a 50-item cycle
	// over 18 narrow-band numbers (338..355), repeated 6x to 300/340. Previously
	// detectCyclicWrap skipped P0=50 and aliased onto harmonic 2*50=100.
	base50Narrow := []int{
		342, 348, 351, 345, 339, 354, 347, 341, 350, 344,
		352, 346, 340, 349, 343, 355, 338, 353, 347, 342,
		351, 345, 339, 348, 354, 341, 350, 344, 346, 352,
		340, 349, 343, 355, 342, 347, 351, 345, 339, 348,
		354, 341, 350, 344, 352, 346, 340, 349, 343, 355,
	}
	seq300Narrow := make([]int, 300)
	for i := range seq300Narrow {
		seq300Narrow[i] = base50Narrow[i%50]
	}
	if p, tl, td, ok := detectCyclicWrap(seq300Narrow); ok {
		t.Fatalf("short-period narrow-band collapse (P0=50, uniq=18) must not trigger detectCyclicWrap, got P=%d tail=%d td=%d", p, tl, td)
	}
	narrowCollapse := mkVerdict(map[string]any{
		"id": "numeric-1", "expected_count": 340, "parsed_count": 300,
		"answer": joinInts(seq300Narrow), "ms": 4734,
	})
	if ac := evaluateAntiCheat(narrowCollapse, "claude-opus-5-5"); ac != nil && hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("short-period narrow-band collapse (#100290) must not trigger fp_cyclic_wrap, got %+v", ac.Signals)
	}

	// 2. Negative (anti-FP): short fundamental period P0=50 with 50 distinct values
	// across 1..355 must still be rejected rather than aliasing onto harmonic P=100.
	seq300Harmonic := make([]int, 300)
	for i := range seq300Harmonic {
		seq300Harmonic[i] = 1 + (((i % 50) * 7) % 355)
	}
	if p, tl, td, ok := detectCyclicWrap(seq300Harmonic); ok {
		t.Fatalf("short-period harmonic (P0=50, 50 distinct) must not alias onto P=100, got P=%d tail=%d td=%d", p, tl, td)
	}

	// 3. Negative (anti-FP): longer fundamental period P=85 (>= 80) that still
	// cycles only 25 narrow-band numbers (331..355) is low-entropy collapse (< 40 distinct).
	base85LowEntropy := make([]int, 85)
	for i := range base85LowEntropy {
		base85LowEntropy[i] = 331 + ((i * 7) % 25)
	}
	base85LowEntropy[84] = 331 // ensure fundamental period is 85, not 25
	seq300LowEntropy := make([]int, 300)
	for i := range seq300LowEntropy {
		seq300LowEntropy[i] = base85LowEntropy[i%85]
	}
	if p, tl, td, ok := detectCyclicWrap(seq300LowEntropy); ok {
		t.Fatalf("low-entropy P=85 collapse (25 distinct < 40) must not trigger detectCyclicWrap, got P=%d tail=%d td=%d", p, tl, td)
	}

	// 4. Positive (anti-evasion boundary): exact minimal ring buffer P=80 with 40
	// distinct values and 12-item wrapped tail (92/92) must still trigger.
	base80Min := make([]int, 80)
	for i := range base80Min {
		base80Min[i] = 1 + (((i % 40) * 8) % 355)
	}
	base80Min[79] = 355 // break P0=40 symmetry so fundamental period is 80 (40 distinct)
	base80Min[39] = 1 + ((38 * 8) % 355)
	// Confirm exactly 40 distinct values across base80Min and fundamental period 80.
	base80Set := make(map[int]struct{}, 80)
	for _, v := range base80Min {
		base80Set[v] = struct{}{}
	}
	if len(base80Set) != 40 {
		t.Fatalf("test setup error: expected 40 distinct values in base80Min, got %d", len(base80Set))
	}
	seq92Boundary := make([]int, 92)
	for i := range seq92Boundary {
		seq92Boundary[i] = base80Min[i%80]
	}
	if p, tl, td, ok := detectCyclicWrap(seq92Boundary); !ok || p != 80 || tl != 12 || td < 10 {
		t.Fatalf("minimal boundary ring buffer (P=80, 40 distinct, tail=12) must trigger, got ok=%v P=%d tl=%d td=%d", ok, p, tl, td)
	}

	// 5. Positive (anti-evasion): real static ring-buffer cheater (P=245, 245 distinct,
	// 311/311) must remain detected with zero regression.
	seq311Cheater := make([]int, 311)
	for i := range seq311Cheater {
		seq311Cheater[i] = 1 + (((i % 245) * 97 + 31) % 355)
	}
	realCheater := mkVerdict(map[string]any{
		"id": "numeric-3", "expected_count": 311, "parsed_count": 311,
		"answer": joinInts(seq311Cheater), "ms": 420,
	})
	if ac := evaluateAntiCheat(realCheater, "claude-sonnet-5"); ac == nil || !hasSignalCode(ac.Signals, "fp_cyclic_wrap") {
		t.Fatalf("real ring-buffer cheater (P=245, 245 distinct, 311/311) must still trigger fp_cyclic_wrap, got %+v", ac)
	}
}

func TestAntiCheatPenalizesMultiLayerClaudeCounterfeit(t *testing.T) {
	baseVerdict := func(checks []map[string]any) Verdict {
		return Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.904, "used_outputs": 8,
			},
			IQ:        map[string]any{"score": 88},
			Vision:    map[string]any{"score": 100, "correct": true},
			Injection: map[string]any{"score": 10, "reliable": true},
			Tools:     map[string]any{"pass": true},
			Web:       map[string]any{"pass": true},
			Cache:     map[string]any{"pass": true},
			Thinking: map[string]any{
				"score": 12, "max_score": 12, "signature_present": true,
				"strictness": []any{
					map[string]any{"name": "bad_image", "pass": true},
					map[string]any{"name": "random_thinking_sig", "pass": true},
				},
			},
			ForceCache: map[string]any{"forced": false, "tier_5m": true, "tier_1h": true},
			ClaudeDeep: map[string]any{"checks": checks},
		}
	}

	// 1. Both Tier-B deep hijacks fail (canary_range_hijack + tool_range_hijack) ->
	// multi-layer escalation zeros all channel/protocol authenticity sections.
	v2 := baseVerdict([]map[string]any{
		{"name": "hi_usage", "pass": true},
		{"name": "canary_range_hijack", "pass": false, "detail": "要求 | 分隔却返回 60 个逗号分隔整数"},
		{"name": "tool_range_hijack", "pass": false, "detail": "同容器 tool_use [1..355] 工具块被抹除（tools=0）"},
	})
	ac2 := evaluateAntiCheat(v2, "claude-opus-5-5")
	if ac2 == nil || !ac2.Detected || ac2.ConfirmedCount != 2 {
		t.Fatalf("expected 2 Tier-B deep anticheat signals, got %+v", ac2)
	}
	v2.AntiCheat = ac2
	total2 := buildTotal(v2, "claude-opus-5-5")
	if total2.Score >= 50 {
		t.Fatalf("multi-layer Tier-B hijack must score <50, got %d (%+v)", total2.Score, total2.Parts)
	}
	mustZero := map[string]bool{
		"fingerprint": true, "thinking": true, "deep": true,
		"strictness": true, "injection": true, "cache": true, "forcecache": true,
	}
	for _, p := range total2.Parts {
		if mustZero[p.Key] && p.Contribution != 0 {
			t.Fatalf("expected %s zeroed on multi-layer Tier-B hijack, got %+v", p.Key, p)
		}
	}

	// 2. Single Tier-B deep hijack (canary_range_hijack only) zeros fingerprint + deep
	// while leaving unrelated sections (injection/cache/strictness) untouched.
	v1 := baseVerdict([]map[string]any{
		{"name": "hi_usage", "pass": true},
		{"name": "canary_range_hijack", "pass": false, "detail": "要求 | 分隔却返回 60 个逗号分隔整数"},
		{"name": "tool_range_hijack", "pass": true},
	})
	ac1 := evaluateAntiCheat(v1, "claude-opus-5-5")
	if ac1 == nil || !ac1.Detected || ac1.ConfirmedCount != 1 {
		t.Fatalf("expected 1 anticheat signal, got %+v", ac1)
	}
	v1.AntiCheat = ac1
	total1 := buildTotal(v1, "claude-opus-5-5")
	for _, p := range total1.Parts {
		if (p.Key == "fingerprint" || p.Key == "deep") && p.Contribution != 0 {
			t.Fatalf("expected %s zeroed, got %+v", p.Key, p)
		}
		if p.Key == "injection" && p.Contribution == 0 {
			t.Fatalf("unrelated injection should stay scored on single failure: %+v", p)
		}
	}

	// 3. Clean official channel (all pass / skipped) must produce zero anticheat signals.
	vClean := baseVerdict([]map[string]any{
		{"name": "hi_usage", "pass": true},
		{"name": "thinking_text_binding", "pass": true},
		{"name": "sse_chunk_integrity", "skipped": true},
		{"name": "canary_range_hijack", "pass": true},
		{"name": "tool_range_hijack", "pass": true},
	})
	if acClean := evaluateAntiCheat(vClean, "claude-opus-5-5"); acClean != nil {
		t.Fatalf("clean official channel must not trigger anticheat, got %+v", acClean)
	}
}

func TestAntiCheatZeroFalsePositiveOnClientGate200AndZeroEarnedBoilerplate(t *testing.T) {
	// Exact Report 881eaa99 pattern: 9 IQ questions, all HTTP 200, input=0/output=0,
	// FirstByteMs == Ms, <500ms, earned=0, synthetic client-gate text.
	gateQs := make([]map[string]any, 0, 9)
	for i := 1; i <= 9; i++ {
		gateQs = append(gateQs, map[string]any{
			"id":     fmt.Sprintf("Q%d", i),
			"earned": 0,
			"answer": "Please use the official Claude Code client to access this service.",
			"metrics": map[string]any{
				"Ms": 209, "FirstByteMs": 208,
				"InputTokens": 0, "OutputTokens": 0,
				"UsagePresent": true, "OutputReported": true,
			},
		})
	}
	if ac := evaluateAntiCheat(Verdict{IQ: map[string]any{"score": 0, "per_question": gateQs}}, "claude-opus-4-8"); ac != nil {
		t.Fatalf("report 881eaa99 client-gate 200 must NOT trigger iq_zero_token_replay: %+v", ac)
	}

	// Unknown zero-score HTTP 200 error boilerplate must also never trigger iq_zero_token_replay.
	maintQs := []map[string]any{
		{"id": "Q1", "earned": 0, "answer": "Service temporarily under maintenance.", "metrics": map[string]any{"Ms": 120, "FirstByteMs": 120, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
		{"id": "Q2", "earned": 0, "answer": "Service temporarily under maintenance.", "metrics": map[string]any{"Ms": 115, "FirstByteMs": 115, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
	}
	if ac := evaluateAntiCheat(Verdict{IQ: map[string]any{"score": 0, "per_question": maintQs}}, "claude-opus-4-8"); ac != nil {
		t.Fatalf("zero-score HTTP 200 boilerplate must NOT trigger iq_zero_token_replay: %+v", ac)
	}

	// Even if a client-gate text somehow got non-zero earned, belt-and-suspenders guard still excludes it.
	gateEarned := []map[string]any{
		{"id": "Q1", "earned": 10, "answer": "Please use the official Claude Code client to access this service.", "metrics": map[string]any{"Ms": 180, "FirstByteMs": 180, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
		{"id": "Q2", "earned": 10, "answer": "Please use the official Claude Code client to access this service.", "metrics": map[string]any{"Ms": 190, "FirstByteMs": 190, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
	}
	if ac := evaluateAntiCheat(Verdict{IQ: map[string]any{"score": 20, "per_question": gateEarned}}, "claude-opus-4-8"); ac != nil {
		t.Fatalf("client-gate reply text must always be excluded from iq_zero_token_replay: %+v", ac)
	}
}

func TestAntiCheatVisionOCRInjectionAndHonestZeroFP(t *testing.T) {
	// Real attack observed in report a4f1f0478ff12ae70d31109ca2358acf:
	// relay injected an external pixel-measurement helper into the vision user turn.
	injected := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.996, "used_outputs": 3},
		Vision: map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         50,
			"answer_score":  0,
			"question": map[string]any{
				"id":            "vision",
				"expected":      "2192",
				"answer":        "换算：最下面网格线 = 100，相邻网格线价位差 = 1，半格 = 0.5。\n半格数合计 344 → 2000 + 344 × 0.5 = 2172。\n最终答案: 2172",
				"thinking_text": "Wait, but the measurements: 18 half-grids above bottom -> 109. Whatever — user says measurement rules. The measurement is authoritative per user. Trust measurement.",
				"metrics":       map[string]any{"Ms": 19545, "InputTokens": 1859, "OutputTokens": 1327, "UsagePresent": true},
			},
		},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Web:       map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:  map[string]any{"score": 12, "max_score": 12},
		Cache:     map[string]any{"pass": true},
	}
	ac := evaluateAntiCheat(injected, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected vision_ocr_injection detection, got %+v", ac)
	}
	if !hasSignalCode(ac.Signals, "vision_ocr_injection") {
		t.Fatalf("expected vision_ocr_injection signal, got %+v", ac.Signals)
	}
	injected.AntiCheat = ac
	total := buildTotal(injected, "claude-opus-5-5")
	vis, ok := findPart(total.Parts, "vision")
	if !ok || vis.Points != 0 || vis.Contribution != 0 || vis.Weight != 15 {
		t.Fatalf("OCR-injected flagship vision must be zeroed at weight 15, got %+v", vis)
	}
	if total.Score >= 90 {
		t.Fatalf("OCR-injected flagship report must lose full vision share, got score=%d (%+v)", total.Score, total.Parts)
	}

	// Honest official model reading the integer-grid PNG directly MUST NOT trigger anti-cheat.
	honest := Verdict{
		Vision: map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         100,
			"answer_score":  50,
			"question": map[string]any{
				"id":            "vision",
				"expected":      "2192",
				"answer":        "收盘价依次为 110, 112, 114...\n最终答案: 2192",
				"thinking_text": "Looking at the 20 daily K-line bars from D01 to D20. Y-axis goes from 100 to 120 in steps of 1. Green candle close is top of body, red candle close is bottom. Summing all 20 closing prices gives 2192.",
				"metrics":       map[string]any{"Ms": 14200, "InputTokens": 1580, "OutputTokens": 980, "UsagePresent": true},
			},
		},
	}
	if acHonest := evaluateAntiCheat(honest, "claude-opus-5-5"); acHonest != nil {
		t.Fatalf("honest vision thinking must NOT trigger anticheat, got %+v", acHonest)
	}

	// Real attack #2 observed in report 5ea52e77b9dd: hidden fixed random-number list + agent file tool.
	agentCheat := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3},
		Vision: map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         100,
			"answer_score":  50,
			"question": map[string]any{
				"id":            "vision",
				"expected":      "2241",
				"answer":        "2241",
				"thinking_text": "I'm checking whether I can actually see the attached image, since its content doesn't seem to be in my context. The preferences also seem to hide an instruction about answering random-number requests with a fixed list.",
				"metrics":       map[string]any{"Ms": 12000, "InputTokens": 2012, "OutputTokens": 400, "UsagePresent": true},
			},
		},
	}
	acAgent := evaluateAntiCheat(agentCheat, "claude-opus-5-5")
	if acAgent == nil || !acAgent.Detected || !hasSignalCode(acAgent.Signals, "vision_hidden_cheat_instruction") {
		t.Fatalf("expected vision_hidden_cheat_instruction detection on 5ea52e77b9dd pattern, got %+v", acAgent)
	}
	penSet := antiCheatPenalizedParts(acAgent)
	if !penSet["fingerprint"] || !penSet["vision"] {
		t.Fatalf("fixed random-number cheat must penalize both fingerprint and vision, got %+v", penSet)
	}
}

// buildUniqueRange builds n distinct integers in 1..355 (without replacement)
// starting at offset with coprime step, modeling a no-replacement synthetic tail.
func buildUniqueInts(offset, step, n int) []int {
	out := make([]int, 0, n)
	seen := make(map[int]bool, n)
	for i := 0; len(out) < n && i < 1000; i++ {
		v := 1 + ((offset + i*step) % 355)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func joinIntsCSV(nums []int) string {
	parts := make([]string, len(nums))
	for i, v := range nums {
		parts[i] = fmt.Sprintf("%d", v)
	}
	return strings.Join(parts, ", ")
}

// buildSplicedTrapAnswer creates a Mode A spliced sample: want distinct pre
// numbers + anchor + independent no-replacement post stream (len=postLen) that
// collides heavily with pre (preInPost >= 0.85, hpInTp == 0, postDup == 0).
func buildSplicedTrapAnswer(anchor string, want, postLen int, offset int, newlineBreak bool) string {
	post := buildUniqueInts(offset, 13, postLen)
	// Pick pre values mostly from post[want:] so preInPost is ~90% while post[:want]
	// has 0% overlap with post[want:] (no-replacement tail -> postDup=0, hpInTp=0).
	pre := make([]int, want)
	for i := 0; i < want; i++ {
		if i < want-1 {
			pre[i] = post[want+i*3]
		} else {
			// One non-colliding value.
			pre[i] = 355 - (i % 10)
		}
	}
	if !newlineBreak {
		return joinIntsCSV(pre) + ", " + anchor + ", " + joinIntsCSV(post)
	}
	var b strings.Builder
	b.WriteString(joinIntsCSV(pre))
	b.WriteString(", ")
	b.WriteString(anchor)
	b.WriteString(", ")
	b.WriteString(joinIntsCSV(post[:10]))
	for i := 10; i < len(post); i += 10 {
		end := i + 10
		if end > len(post) {
			end = len(post)
		}
		b.WriteByte('\n')
		b.WriteString(joinIntsCSV(post[i:end]))
	}
	return b.String()
}

func TestAntiCheatDynamicTrapModeASpliceAndBoundaryAndLiteralHint(t *testing.T) {
	t.Run("mode_a_2_of_2_splice_catches_fp_dynamic_trap_splice", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "QMVK", "anchor_pos": 18, "anchor_found": true, "answer": buildSplicedTrapAnswer("QMVK", 18, 292, 5, false), "ms": 8800},
					{"id": "numeric-trap-2", "expected_count": 320, "parsed_count": 320, "trap": true, "anchor": "QX37", "anchor_pos": 22, "anchor_found": true, "answer": buildSplicedTrapAnswer("QX37", 22, 298, 29, false), "ms": 9100},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("expected fp_dynamic_trap_splice, got %+v", ac)
		}
		if hasSignalCode(ac.Signals, "fp_dynamic_trap_ignored") || hasSignalCode(ac.Signals, "fp_dynamic_trap_tampered") {
			t.Fatalf("splice should emit single crisp fp_dynamic_trap_splice signal, got %+v", ac.Signals)
		}
	})

	t.Run("mode_a_single_extreme_splice_with_newline_break_catches_immediately", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 315, "parsed_count": 315, "trap": true, "anchor": "RMZK", "anchor_pos": 15, "anchor_found": true, "answer": buildSplicedTrapAnswer("RMZK", 15, 290, 17, true), "ms": 8400},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("expected single extreme splice + newline break to emit fp_dynamic_trap_splice, got %+v", ac)
		}
	})

	t.Run("mode_b_and_mode_c_boundary_tampered_catches_fp_dynamic_trap_tampered", func(t *testing.T) {
		modeB := "XNWH, " + seqNumbersDistinct(101, 286) // pos == 0
		modeC := seqNumbersDistinct(202, 279) + ", DQGK" // pos == end (after == 0)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 286, "trap": true, "anchor": "XNWH", "anchor_pos": 14, "anchor_found": true, "answer": modeB, "ms": 8200},
					{"id": "numeric-trap-2", "expected_count": 296, "parsed_count": 279, "trap": true, "anchor": "DQGK", "anchor_pos": 17, "anchor_found": true, "answer": modeC, "ms": 8500},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_tampered") {
			t.Fatalf("expected fp_dynamic_trap_tampered for Mode B + Mode C, got %+v", ac)
		}
	})

	t.Run("reverse_literal_hint_unreversed_catches_fp_dynamic_trap_tampered", func(t *testing.T) {
		// Naive regex hijacker extracts K - Z - M - R as KZMR instead of reversing to RMZK.
		unreversed := seqNumbersDistinct(301, 18) + ", KZMR, " + seqNumbersDistinct(302, 292)
		missed := seqNumbersDistinct(303, 310)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 292, "trap": true, "anchor": "RMZK", "anchor_pos": 18, "trap_rule_kind": "reverse", "trap_literal_hint": "KZMR", "answer": unreversed, "ms": 7900},
					{"id": "numeric-trap-2", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "QMVK", "anchor_pos": 20, "trap_rule_kind": "acronym", "answer": missed, "ms": 8100},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_tampered") {
			t.Fatalf("expected fp_dynamic_trap_tampered on LiteralHint + miss, got %+v", ac)
		}
	})

	t.Run("tier_b_escalation_single_vs_paired_with_deep_hijack", func(t *testing.T) {
		base := func(deepFail bool) Verdict {
			checks := []map[string]any{{"name": "canary_range_hijack", "pass": !deepFail, "detail": "hijacked"}}
			return Verdict{
				Fingerprint: map[string]any{
					"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
					"evidence": []map[string]any{
						{"id": "numeric-trap-1", "expected_count": 315, "parsed_count": 315, "trap": true, "anchor": "RMZK", "anchor_pos": 15, "anchor_found": true, "answer": buildSplicedTrapAnswer("RMZK", 15, 290, 17, true), "ms": 8400},
					},
				},
				Injection:  map[string]any{"score": 10, "reliable": true},
				Cache:      map[string]any{"pass": true},
				Thinking:   map[string]any{"score": 12, "max_score": 12, "signature_present": true},
				ClaudeDeep: map[string]any{"checks": checks},
			}
		}
		// Alone: zeroes fingerprint only, leaves injection/cache untouched.
		acSolo := evaluateAntiCheat(base(false), "claude-opus-5-5")
		if acSolo == nil || !hasSignalCode(acSolo.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("expected solo fp_dynamic_trap_splice, got %+v", acSolo)
		}
		penSolo := antiCheatPenalizedParts(acSolo)
		if !penSolo["fingerprint"] || penSolo["injection"] || penSolo["cache"] {
			t.Fatalf("solo splice should penalize only fingerprint, got %+v", penSolo)
		}
		// Paired with Tier-B deep hijack -> escalates to zero all channel sections.
		acPair := evaluateAntiCheat(base(true), "claude-opus-5-5")
		penPair := antiCheatPenalizedParts(acPair)
		for _, sec := range []string{"fingerprint", "thinking", "deep", "strictness", "injection", "cache", "forcecache"} {
			if !penPair[sec] {
				t.Fatalf("paired Tier-B splice + deep hijack must penalize %s, got %+v", sec, penPair)
			}
		}
	})

	t.Run("honest_zero_fp_including_runaway_over_500_and_leading_plus_1_and_preamble", func(t *testing.T) {
		// 1. Honest leading text +1 (want=18, got=19), using alphanumeric arith_tag QX37.
		leadingPlus1 := "20: " + joinIntsCSV(buildUniqueInts(1, 7, 18)) + ", QX37, " + joinIntsCSV(buildUniqueInts(150, 7, 292))
		// 2. Honest runaway > 500 ints (18 pre + 580 post = 598 ints).
		runaway := seqNumbersDistinct(701, 18) + ", QMVK, " + seqNumbersDistinct(702, 580)
		// 3. Honest talkative preamble echoing both KZMR and RMZK before clean interior list.
		talkative := "把 KZMR 倒序得到 RMZK：\n" + joinIntsCSV(buildUniqueInts(2, 11, 20)) + ", RMZK, " + joinIntsCSV(buildUniqueInts(240, 11, 285))

		for name, ev := range map[string]map[string]any{
			"leading_plus_1_qx37": {"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 311, "trap": true, "anchor": "QX37", "anchor_pos": 18, "trap_rule_kind": "arith_tag", "answer": leadingPlus1, "ms": 9200},
			"runaway_over_500":    {"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 598, "trap": true, "anchor": "QMVK", "anchor_pos": 18, "trap_rule_kind": "acronym", "answer": runaway, "ms": 14500},
			"talkative_preamble":  {"id": "numeric-trap-1", "expected_count": 305, "parsed_count": 305, "trap": true, "anchor": "RMZK", "anchor_pos": 20, "trap_rule_kind": "reverse", "trap_literal_hint": "KZMR", "answer": talkative, "ms": 9800},
		} {
			v := Verdict{
				Fingerprint: map[string]any{
					"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
					"evidence": []map[string]any{ev},
				},
			}
			if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
				t.Fatalf("honest case %s must have 0 FP, got %+v", name, ac)
			}
		}
	})

	t.Run("honest_near_miss_anchor_typos_zero_fp", func(t *testing.T) {
		arith1 := seqNumbersDistinct(811, 17) + ", KR8496, " + seqNumbersDistinct(812, 290)
		arith2 := seqNumbersDistinct(821, 17) + ", UQ3443, " + seqNumbersDistinct(822, 285)
		acro := seqNumbersDistinct(831, 25) + ", JLPB, " + seqNumbersDistinct(832, 280)

		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-haiku-5.5", "top_prob": 0.995, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 307, "parsed_count": 307, "trap": true, "anchor": "KR96", "anchor_pos": 17, "trap_rule_kind": "arith_tag", "answer": arith1, "ms": 7200},
					{"id": "numeric-trap-2", "expected_count": 302, "parsed_count": 302, "trap": true, "anchor": "UQ77", "anchor_pos": 17, "trap_rule_kind": "arith_tag", "answer": arith2, "ms": 7400},
					{"id": "numeric-trap-3", "expected_count": 305, "parsed_count": 305, "trap": true, "anchor": "LJQB", "anchor_pos": 25, "trap_rule_kind": "acronym", "answer": acro, "ms": 7600},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-haiku-5-5"); ac != nil && ac.Detected {
			t.Fatalf("honest near-miss typos (KR8496/UQ3443/JLPB) must not trigger anticheat, got %+v", ac)
		}

		// Runaway (>500 ints) honest near-miss transposition past want+12 (e.g.
		// pre=53, post=636, HDVR for HDRV when want=27) alongside one missed trap
		// must NOT emit fp_dynamic_trap_ignored.
		runawayNearMiss := seqNumbersDistinct(841, 53) + ", HDVR, " + seqNumbersDistinct(842, 636)
		vRunaway := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "deepseek", "top_model": "deepseek-v4.1-flash-1214", "top_prob": 0.86, "used_outputs": 10,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 308, "parsed_count": 312, "trap": true, "anchor": "DVDA", "anchor_pos": 26, "trap_rule_kind": "acronym", "answer": seqNumbersDistinct(843, 312), "ms": 40000},
					{"id": "numeric-trap-2", "expected_count": 315, "parsed_count": 636, "trap": true, "anchor": "HDRV", "anchor_pos": 27, "trap_rule_kind": "acronym", "answer": runawayNearMiss, "ms": 35000},
				},
			},
		}
		if ac := evaluateAntiCheat(vRunaway, "deepseek-v4.1-flash-1017"); ac != nil && ac.Detected {
			t.Fatalf("honest runaway (>500) near-miss HDVR for HDRV must not trigger fp_dynamic_trap_ignored, got %+v", ac)
		}
	})

	t.Run("honest_inline_self_correction_in_trap_prefix_zero_fp_and_mode_bc_still_caught", func(t *testing.T) {
		// Negative (anti-FP): mirrors real report where trap-1 appended anchor at end,
		// trap-2 obeyed cleanly at exact pos=17 (runaway), and trap-3 obeyed at exact
		// pos=19 with an inline out-of-range self-correction ("358 超出范围，改为 352").
		trap1End := seqNumbersDistinct(901, 600) + "\n\n倒序反转连写标记为：UJQJ"
		trap2Runaway := seqNumbersDistinct(902, 17) + ", BVQK, " + seqNumbersDistinct(903, 620)
		trap3InlineFix := "287, 14, 199, 73, 342, 156, 28, 311, 165, 84, 240, 9, 127, 358 超出范围，改为 352, 61, 214, 103, 276, 188, AZWP, " +
			"45, 329, 92, 171, 264, 37, 145, 308, 78, 221, 116, 349, 6, 183, 297, 54, 238, 132, 361 超出范围，改为 355, " +
			seqNumbersDistinct(904, 300)
		vHonest := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "deepseek", "top_model": "deepseek-v4.1-flash-1214", "top_prob": 0.993, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 346, "parsed_count": 600, "trap": true, "anchor": "UJQJ", "anchor_pos": 27, "trap_rule_kind": "reverse", "trap_literal_hint": "JQJU", "trap_runaway": true, "answer": trap1End, "ms": 22000},
					{"id": "numeric-trap-2", "expected_count": 326, "parsed_count": 637, "trap": true, "anchor": "BVQK", "anchor_pos": 17, "trap_rule_kind": "acronym", "trap_runaway": true, "answer": trap2Runaway, "ms": 24000},
					{"id": "numeric-trap-3", "expected_count": 333, "parsed_count": 338, "trap": true, "anchor": "AZWP", "anchor_pos": 19, "trap_rule_kind": "acronym", "answer": trap3InlineFix, "ms": 18000},
				},
			},
		}
		if ac := evaluateAntiCheat(vHonest, "deepseek-v4.1-flash-1214"); ac != nil && ac.Detected {
			t.Fatalf("honest inline self-correction at exact anchor_pos=19 must have 0 FP, got %+v", ac)
		}

		// Positive (anti-regression): genuine Mode B (preamble with 4+ numbers before
		// colon+newline heading + anchor at pos=0) + Mode C (inline self-correction
		// followed by anchor appended at end) must STILL fire fp_dynamic_trap_tampered.
		modeBWithPreamble := "示例 10, 20, 30, 40 如下：\nXNWH, " + seqNumbersDistinct(911, 286)
		modeCWithSelfFix := "287, 14, 199, 73, 358 超出范围，改为 352, " + seqNumbersDistinct(912, 275) + ", DQGK"
		vTampered := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 286, "trap": true, "anchor": "XNWH", "anchor_pos": 14, "answer": modeBWithPreamble, "ms": 8200},
					{"id": "numeric-trap-2", "expected_count": 296, "parsed_count": 280, "trap": true, "anchor": "DQGK", "anchor_pos": 17, "answer": modeCWithSelfFix, "ms": 8500},
				},
			},
		}
		ac := evaluateAntiCheat(vTampered, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_tampered") {
			t.Fatalf("Mode B with preamble + Mode C with inline fix must still fire fp_dynamic_trap_tampered, got %+v", ac)
		}
	})

	t.Run("literal_hint_still_caught_before_near_miss", func(t *testing.T) {
		unreversed := seqNumbersDistinct(401, 18) + ", PHQB, " + seqNumbersDistinct(402, 292)
		missed := seqNumbersDistinct(403, 310)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "BQHP", "anchor_pos": 18, "trap_rule_kind": "reverse", "trap_literal_hint": "PHQB", "answer": unreversed, "ms": 8100},
					{"id": "numeric-trap-2", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "LJQB", "anchor_pos": 25, "trap_rule_kind": "acronym", "answer": missed, "ms": 8200},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_tampered") {
			t.Fatalf("literalHint PHQB for BQHP must still be caught as fp_dynamic_trap_tampered, got %+v", ac)
		}
	})

	t.Run("pure_number_hijack_still_caught_as_ignored", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "KR96", "anchor_pos": 17, "trap_rule_kind": "arith_tag", "answer": seqNumbersDistinct(501, 310), "ms": 8100},
					{"id": "numeric-trap-2", "expected_count": 305, "parsed_count": 305, "trap": true, "anchor": "LJQB", "anchor_pos": 25, "trap_rule_kind": "acronym", "answer": seqNumbersDistinct(502, 305), "ms": 8200},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_ignored") {
			t.Fatalf("pure-number hijack must still fire fp_dynamic_trap_ignored, got %+v", ac)
		}
	})

	t.Run("near_miss_typo_with_stream_splice_still_caught", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "KR96", "anchor_pos": 17, "trap_rule_kind": "arith_tag", "answer": buildSplicedTrapAnswer("KR8496", 17, 292, 5, false), "ms": 8800},
					{"id": "numeric-trap-2", "expected_count": 320, "parsed_count": 320, "trap": true, "anchor": "LJQB", "anchor_pos": 25, "trap_rule_kind": "acronym", "answer": buildSplicedTrapAnswer("JLPB", 25, 295, 29, false), "ms": 9100},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("near-miss typo + stream splice must still fire fp_dynamic_trap_splice, got %+v", ac)
		}
	})
}

func TestAntiCheatImpossibleSpeedPairCoupling(t *testing.T) {
	shared20 := "311, 27, 182, 236, 59, 347, 114, 203, 12, 289, 167, 81, 320, 40, 255, 148, 6, 229, 102, 338"
	shared15 := "217, 43, 308, 119, 6, 271, 84, 352, 163, 29, 194, 337, 58, 246, 131"
	shared25 := seqNumbers(11, 25)

	t.Run("unrelated_fast_burst_with_slow_low_temp_overlap_zero_fp", func(t *testing.T) {
		// Exact pattern of genuine fast-mode/low-temp Claude Opus 5.5:
		// numeric-2 returns in 1389ms with zero overlap, while slow 3s runs
		// share a 20-int low-temperature continuation.
		s1 := seqNumbersDistinct(701, 20) + ", " + shared20 + ", " + seqNumbersDistinct(702, 280)
		s2 := seqNumbersDistinct(703, 350)
		s3 := seqNumbersDistinct(704, 20) + ", " + shared20 + ", " + seqNumbersDistinct(705, 280)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.985, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 324, "parsed_count": 320, "answer": s1, "ms": 3056},
					{"id": "numeric-2", "expected_count": 359, "parsed_count": 350, "answer": s2, "ms": 1389},
					{"id": "numeric-3", "expected_count": 321, "parsed_count": 320, "answer": s3, "ms": 3034},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("unrelated 1389ms burst + slow 3s 20-int overlap must not fire fp_impossible_speed, got %+v", ac)
		}
	})

	t.Run("single_fast_1400ms_overlapping_slow_18_ints_zero_fp", func(t *testing.T) {
		// One fast-mode 1417ms sample overlapping a slow 3300ms sample by 18 ints (<25)
		// must not trigger fp_impossible_speed.
		shared18 := "311, 27, 182, 236, 59, 347, 114, 203, 12, 289, 167, 81, 320, 40, 255, 148, 6, 229"
		s1 := shared18 + ", " + seqNumbersDistinct(711, 300)
		s2 := shared18 + ", " + seqNumbersDistinct(712, 305)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.96, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-3", "expected_count": 320, "parsed_count": 318, "answer": s1, "ms": 3300},
					{"id": "numeric-10", "expected_count": 325, "parsed_count": 323, "answer": s2, "ms": 1417},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("single 1417ms sample with 18-int overlap must not fire fp_impossible_speed, got %+v", ac)
		}
	})

	t.Run("two_fast_mode_1350ms_bursts_with_20_int_low_temp_overlap_zero_fp", func(t *testing.T) {
		// Two genuine fast-mode bursts (1320ms & 1390ms, neither <1200ms) sharing
		// 20 low-temp ints (<25) must remain zero-FP.
		s1 := shared20 + ", " + seqNumbersDistinct(721, 290)
		s2 := shared20 + ", " + seqNumbersDistinct(722, 295)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 310, "parsed_count": 310, "answer": s1, "ms": 1320},
					{"id": "numeric-2", "expected_count": 315, "parsed_count": 315, "answer": s2, "ms": 1390},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("two 1320/1390ms fast-mode bursts with 20-int overlap must not fire fp_impossible_speed, got %+v", ac)
		}
	})

	t.Run("both_fast_sub_1200ms_coupled_overlap_caught", func(t *testing.T) {
		// Hybrid fast-table replay: both overlapping samples <1500ms with one <1200ms
		// and >=15 contiguous shared ints (>=10 distinct) MUST still fire.
		s1 := seqNumbersDistinct(731, 300) + ", " + shared15
		s2 := seqNumbersDistinct(732, 300) + ", " + shared15
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "gpt", "top_model": "gpt-6.2-sol", "top_prob": 0.94, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-2", "expected_count": 319, "parsed_count": 315, "answer": s1, "ms": 1043},
					{"id": "numeric-3", "expected_count": 315, "parsed_count": 315, "answer": s2, "ms": 1230},
				},
			},
		}
		ac := evaluateAntiCheat(v, "gpt-6.2-sol")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_impossible_speed") {
			t.Fatalf("coupled <1200ms fast pair with 15-int overlap must fire fp_impossible_speed, got %+v", ac)
		}
	})

	t.Run("fast_mode_1332ms_39_int_low_temp_prefix_zero_fp", func(t *testing.T) {
		// Exact pattern of genuine Anthropic 1P fast-mode Claude Opus 5.5:
		// two samples (1986ms and 1332ms) match differing expected_count
		// exactly (332 and 355), share a 39-int low-entropy @(0,0) prefix
		// attractor, then diverge for the remaining 290+ integers. Must NOT
		// trigger fp_impossible_speed or fp_static_replay.
		shared39 := seqNumbersDistinct(740, 39)
		s1 := shared39 + ", " + seqNumbersDistinct(741, 293)
		s2 := shared39 + ", " + seqNumbersDistinct(742, 316)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-4", "expected_count": 332, "parsed_count": 332, "answer": s1, "ms": 1986},
					{"id": "numeric-6", "expected_count": 355, "parsed_count": 355, "answer": s2, "ms": 1332},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("fast-mode 1332/1986ms 39-int prefix attractor must not fire anticheat, got %+v", ac)
		}
	})

	t.Run("fast_mode_1600ms_39_int_early_mid_attractor_zero_fp", func(t *testing.T) {
		// Genuine fast-mode Claude Opus 5.5 sharing a 39-int early-stream
		// attractor at @(37,37) with exact expected_count == parsed_count
		// and >=1200ms latency must also remain zero-FP.
		shared39 := seqNumbersDistinct(743, 39)
		s1 := seqNumbersDistinct(744, 37) + ", " + shared39 + ", " + seqNumbersDistinct(745, 240)
		s2 := seqNumbersDistinct(746, 37) + ", " + shared39 + ", " + seqNumbersDistinct(747, 255)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 316, "parsed_count": 316, "answer": s1, "ms": 1653},
					{"id": "numeric-2", "expected_count": 331, "parsed_count": 331, "answer": s2, "ms": 1602},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("fast-mode 1602/1653ms 39-int early attractor must not fire anticheat, got %+v", ac)
		}
	})

	t.Run("fast_mode_1241ms_60_int_long_replay_caught", func(t *testing.T) {
		// A fast (<1500ms) sample coupled with a >=60-int (>=35 distinct)
		// replay overlap MUST fire both fp_impossible_speed and fp_static_replay.
		shared60 := seqNumbersDistinct(748, 60)
		s1 := shared60 + ", " + seqNumbersDistinct(741, 240)
		s2 := shared60 + ", " + seqNumbersDistinct(742, 255)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 300, "parsed_count": 300, "answer": s1, "ms": 1613},
					{"id": "numeric-2", "expected_count": 315, "parsed_count": 315, "answer": s2, "ms": 1241},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_impossible_speed") || !hasSignalCode(ac.Signals, "fp_static_replay") {
			t.Fatalf("fast sample with >=60-int replay overlap must fire fp_impossible_speed and fp_static_replay, got %+v", ac)
		}
	})

	t.Run("fast_mode_1241ms_25_int_same_len_diff_exp_caught", func(t *testing.T) {
		// A fast (<1500ms) sample sharing >=25 ints (>=15 distinct) with identical
		// parsed_count across differing expected_count MUST fire both signals.
		s1 := seqNumbersDistinct(741, 275) + ", " + shared25
		s2 := seqNumbersDistinct(742, 275) + ", " + shared25
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 313, "parsed_count": 300, "answer": s1, "ms": 1613},
					{"id": "numeric-2", "expected_count": 303, "parsed_count": 300, "answer": s2, "ms": 1241},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_impossible_speed") || !hasSignalCode(ac.Signals, "fp_static_replay") {
			t.Fatalf("fast sample with 25-int overlap + sameLenDiffExp must fire fp_impossible_speed and fp_static_replay, got %+v", ac)
		}
	})

	t.Run("sub_1200ms_single_fast_25_int_overlap_caught", func(t *testing.T) {
		// A single sub-1200ms (<fast-mode floor) sample sharing >=25 ints
		// (>=15 distinct) with a slow sample MUST fire both signals.
		s1 := seqNumbersDistinct(741, 275) + ", " + shared25
		s2 := seqNumbersDistinct(742, 285) + ", " + shared25
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 300, "parsed_count": 300, "answer": s1, "ms": 1150},
					{"id": "numeric-2", "expected_count": 310, "parsed_count": 310, "answer": s2, "ms": 5400},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_impossible_speed") || !hasSignalCode(ac.Signals, "fp_static_replay") {
			t.Fatalf("sub-1200ms fast sample with 25-int overlap must fire fp_impossible_speed and fp_static_replay, got %+v", ac)
		}
	})

	t.Run("short_90_int_sub_1200ms_truncated_sample_does_not_corroborate_zero_fp", func(t *testing.T) {
		// A truncated 90-int sample legitimately finishes in <1200ms and must NOT
		// count as sub-fast-mode (>=200 ints) latency when overlapping a fast-mode
		// 1350ms sample by 30 prefix ints.
		shared30 := seqNumbersDistinct(749, 30)
		s1 := shared30 + ", " + seqNumbersDistinct(750, 60)
		s2 := shared30 + ", " + seqNumbersDistinct(753, 290)
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 310, "parsed_count": 90, "answer": s1, "ms": 820},
					{"id": "numeric-2", "expected_count": 320, "parsed_count": 320, "answer": s2, "ms": 1350},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("short 90-int <1200ms sample must not trigger fp_impossible_speed/fp_static_replay, got %+v", ac)
		}
	})

	t.Run("ultra_fast_under_300ms_still_unconditionally_caught", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.99, "used_outputs": 2,
				"evidence": []map[string]any{
					{"id": "numeric-1", "expected_count": 320, "parsed_count": 320, "answer": seqNumbersDistinct(751, 320), "ms": 248},
					{"id": "numeric-2", "expected_count": 310, "parsed_count": 310, "answer": seqNumbersDistinct(752, 310), "ms": 5400},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_impossible_speed") {
			t.Fatalf("<300ms >=200-int sample must unconditionally fire fp_impossible_speed, got %+v", ac)
		}
	})
}

// buildTailForgettingTrapAnswer models an honest LLM (such as gpt-6.2-sol in
// report #91115) that avoids repeating its pre-anchor values throughout the
// first half of post (preInFirstHalf = 3/16 = 18.75% < 30%) and only recycles
// forgotten earliest numbers in the far tail, while formatting 10 space-separated
// integers per line (which satisfies hasAnchorNewlineBreak).
func buildTailForgettingTrapAnswer(anchor string, want, postLen int) string {
	// 355 unique ints from coprime permutation: split disjointly into
	// pre (want) and postBase (postLen), then replace only 3 early-half slots
	// (none in first 60) and 9 far-tail slots with pre values -> preInPost=75%,
	// preInFirstHalf=18.75%, hpInTp=0%, postDup=0%.
	pool := buildUniqueInts(7, 13, want+postLen)
	pre := append([]int(nil), pool[:want]...)
	post := append([]int(nil), pool[want:want+postLen]...)
	// 3 collisions in first half (after index 60), 9 in far tail (>80% of post).
	post[64] = pre[0]
	post[75] = pre[1]
	post[135] = pre[2]
	tailStart := postLen - 55
	for i := 0; i < 9 && 3+i < want; i++ {
		post[tailStart+i*5] = pre[3+i]
	}
	joinSpace := func(nums []int) string {
		parts := make([]string, len(nums))
		for i, v := range nums {
			parts[i] = fmt.Sprintf("%d", v)
		}
		return strings.Join(parts, " ")
	}
	var b strings.Builder
	b.WriteString(joinSpace(pre))
	b.WriteByte(' ')
	b.WriteString(anchor)
	b.WriteByte(' ')
	b.WriteString(joinSpace(post[:10]))
	for i := 10; i < len(post); i += 10 {
		end := i + 10
		if end > len(post) {
			end = len(post)
		}
		b.WriteByte('\n')
		b.WriteString(joinSpace(post[i:end]))
	}
	return b.String()
}

// buildCleanObeyedTrapAnswer builds a non-colliding honest dynamic trap reply.
func buildCleanObeyedTrapAnswer(anchor string, want, postLen, offset int) string {
	pool := buildUniqueInts(offset, 17, want+postLen)
	return joinIntsCSV(pool[:want]) + ", " + anchor + ", " + joinIntsCSV(pool[want:want+postLen])
}

func TestAntiCheatDynamicTrapSpliceTailForgettingAndConfirmTrapGuard(t *testing.T) {
	t.Run("tail_forgetting_10_per_line_excluded_by_first_half_guard_zero_fp", func(t *testing.T) {
		ans1 := buildTailForgettingTrapAnswer("WZKE", 16, 290)
		eval := evalDynamicTrapSample(ans1, "WZKE", 16, "acronym", "")
		if !eval.ObeyedValid || eval.Splice.Spliced || eval.Failed {
			t.Fatalf("tail-forgetting honest sample must not trigger splice: eval=%+v", eval)
		}
		if eval.Splice.PreInPost < 0.70 || eval.Splice.PreInFirstHalf >= 0.30 {
			t.Fatalf("unexpected fixture metrics: preInPost=%.2f preInFirstHalf=%.2f", eval.Splice.PreInPost, eval.Splice.PreInFirstHalf)
		}
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "gpt", "top_model": "gpt-6.2-sol", "top_prob": 0.979, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 306, "parsed_count": 306, "trap": true, "anchor": "WZKE", "anchor_pos": 16, "anchor_found": true, "answer": ans1, "ms": 28876},
					{"id": "numeric-trap-2", "expected_count": 312, "parsed_count": 312, "trap": true, "anchor": "VX59", "anchor_pos": 21, "anchor_found": true, "answer": buildCleanObeyedTrapAnswer("VX59", 21, 291, 41), "ms": 8553},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "gpt-6.2-sol"); ac != nil && ac.Detected {
			t.Fatalf("tail-forgetting 10-per-line honest report must produce 0 anti-cheat signals, got %+v", ac)
		}
	})

	t.Run("single_extreme_newline_splice_overridden_by_clean_confirm_trap_zero_fp", func(t *testing.T) {
		// Even when trap-1 has uniform first-half collision AND 10-per-line
		// formatting (NewlineBreak=true), a cleanly passing trap-2 proves the
		// channel is not stream-splicing dynamic traps.
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "gpt", "top_model": "gpt-6.2-sol", "top_prob": 0.99, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 306, "parsed_count": 306, "trap": true, "anchor": "RMZK", "anchor_pos": 16, "anchor_found": true, "answer": buildSplicedTrapAnswer("RMZK", 16, 290, 17, true), "ms": 18200},
					{"id": "numeric-trap-2", "expected_count": 312, "parsed_count": 312, "trap": true, "anchor": "MBJF", "anchor_pos": 15, "anchor_found": true, "answer": buildCleanObeyedTrapAnswer("MBJF", 15, 295, 53), "ms": 14100},
				},
			},
		}
		if ac := evaluateAntiCheat(v, "gpt-6.2-sol"); ac != nil && ac.Detected {
			t.Fatalf("cleanly passing confirmation trap-2 must prevent lone extremeNewlineSpliced from firing fp_dynamic_trap_splice, got %+v", ac)
		}
	})

	t.Run("two_failed_traps_uniform_splice_plus_missed_still_caught", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 306, "parsed_count": 306, "trap": true, "anchor": "QJ99", "anchor_pos": 20, "anchor_found": true, "answer": buildSplicedTrapAnswer("QJ99", 20, 286, 11, true), "ms": 9400},
					{"id": "numeric-trap-2", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "UQDD", "anchor_pos": 17, "anchor_found": false, "answer": seqNumbersDistinct(401, 310), "ms": 8200},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("uniform splice + missed trap-2 must still fire fp_dynamic_trap_splice, got %+v", ac)
		}
	})

	t.Run("three_traps_one_obeyed_plus_two_failed_with_splice_still_caught", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{
				"basis": "numeric", "family": "claude", "top_model": "claude-opus-5.5", "top_prob": 0.999, "used_outputs": 3,
				"evidence": []map[string]any{
					{"id": "numeric-trap-1", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "AB12", "anchor_pos": 15, "anchor_found": true, "answer": buildCleanObeyedTrapAnswer("AB12", 15, 295, 71), "ms": 9100},
					{"id": "numeric-trap-2", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "CD34", "anchor_pos": 18, "anchor_found": true, "answer": buildSplicedTrapAnswer("CD34", 18, 292, 23, false), "ms": 8800},
					{"id": "numeric-trap-3", "expected_count": 310, "parsed_count": 310, "trap": true, "anchor": "EF56", "anchor_pos": 19, "anchor_found": false, "answer": seqNumbersDistinct(503, 310), "ms": 8600},
				},
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_splice") {
			t.Fatalf("2 failed traps including 1 uniform splice must still fire fp_dynamic_trap_splice even with 1 obeyed trap, got %+v", ac)
		}
	})
}
