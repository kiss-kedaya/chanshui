package inject

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func injectionServer(t *testing.T, injected, framing int, scale float64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		n := len(req.Messages[len(req.Messages)-1].Content)
		total := int(float64(n)*scale) + injected + framing
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": "OK"}},
			"stop_reason": "end_turn",
			"usage":       map[string]int{"input_tokens": total, "output_tokens": 1},
		})
	}))
}

func TestMeasureUsesTwoIndependentRequests(t *testing.T) {
	s := injectionServer(t, 44, 10, 0.75)
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "fixture")
	if err != nil || len(r.Points) != 2 || r.Inj < 53 || r.Inj > 55 || !r.Reliable || r.Score == nil {
		t.Fatalf("result=%+v err=%v", r, err)
	}
	if r.Slope < 0.74 || r.Slope > 0.76 || r.Note == "" {
		t.Fatalf("fit=%+v", r)
	}
}

func TestMeasureDoesNotReturnCacheReport(t *testing.T) {
	s := injectionServer(t, 6, 12, 1)
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "fixture")
	if err != nil || r.Inj != 18 || len(r.Points) != 2 {
		t.Fatalf("result=%+v err=%v", r, err)
	}
	if raw, _ := json.Marshal(r); string(raw) == "" || string(raw) == "null" {
		t.Fatal("missing independent injection result")
	}
}

func TestMeasureRetriesEachFailedRequestWithoutRepeatingWholeProbe(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		n := len(req.Messages[len(req.Messages)-1].Content)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":%d,"output_tokens":1}}`, n+44)
	}))
	defer s.Close()
	old := BackoffDelay
	BackoffDelay = time.Millisecond
	defer func() { BackoffDelay = old }()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, RetryDelay: time.Millisecond}, "fixture")
	if err != nil || r.Score == nil || calls.Load() != 4 {
		t.Fatalf("result=%+v err=%v calls=%d", r, err, calls.Load())
	}
}

func TestMeasureCannotScoreFailedSample(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "fixture")
	if err == nil || r.Score != nil || calls.Load() != 1 {
		t.Fatalf("result=%+v err=%v calls=%d", r, err, calls.Load())
	}
}

func TestMeasureKeepsUsageWhenReplyThinks(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		n := len(req.Messages[len(req.Messages)-1].Content)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"content":[{"type":"thinking","thinking":"need more room","signature":"sig"},{"type":"text","text":""}],"stop_reason":"max_tokens","usage":{"input_tokens":%d,"output_tokens":16}}`, n+40)
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "fixture")
	if err != nil || r.Score == nil || *r.Score != 10 || r.Inj < 39 || r.Inj > 41 {
		t.Fatalf("result=%+v err=%v", r, err)
	}
}

func TestNegativeInterceptIsNotScored(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		n := len(req.Messages[len(req.Messages)-1].Content)
		total := 20
		if n > 10 {
			total = 10
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":%d,"output_tokens":1}}`, total)
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "fixture")
	if err != nil || r.Reliable || r.Score != nil || r.Inj != 0 {
		t.Fatalf("negative intercept scored: %+v %v", r, err)
	}
}

// Claude routes hide a system prefix and deduct it from usage, so the old
// two-sample intercept sees zero. The cache write threshold reveals it.
func TestMeasureClaudeUsesCacheThreshold(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := 0
		if len(body.System) > 0 {
			n = len(body.System[0].Text)
		}
		usage := map[string]int{"input_tokens": n/4 + 11, "output_tokens": 1}
		if n >= 1600 {
			usage = map[string]int{"input_tokens": 11, "output_tokens": 1, "cache_creation_input_tokens": n / 4}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": "OK"}},
			"usage":       usage,
			"stop_reason": "end_turn",
		})
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-opus-5-5")
	if err != nil || r.Mode != "cache_threshold" || r.Threshold < 380 || r.Threshold > 420 || r.Inj < 90 || r.Inj > 132 || r.Score == nil || *r.Score != 8 {
		t.Fatalf("result=%+v err=%v", r, err)
	}
}

// Regression for report 1c981fa64726fcc2746238a2508c18b2: a relay that prepends
// ~59k billed tokens inside cache_read + cache_write causes threshold (26099) >>
// nominal (512). Must report visible_injection (~59k, score 0), never 0 / 10.
func TestMeasureClaudeDetectsMassiveBilledInjection(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := 0
		if len(body.System) > 0 {
			n = len(body.System[0].Text)
		}
		write := 26099 + n/3
		read := 32951
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]string{"type": "text", "text": "OK"}},
			"usage": map[string]int{
				"input_tokens":                2,
				"output_tokens":               1,
				"cache_read_input_tokens":     read,
				"cache_creation_input_tokens": write,
			},
			"stop_reason": "end_turn",
		})
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-sonnet-5")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Mode != "visible_injection" || r.Inj < 58000 || r.Inj > 60000 || r.Score == nil || *r.Score != 0 {
		t.Fatalf("massive billed injection misclassified: %+v", r)
	}
}

// Regression for official DeepSeek report 1db8098354d26cfa6073685c9d178599:
// DeepSeek splits prompt_tokens into prompt_cache_hit_tokens + prompt_cache_miss_tokens,
// so compatibleUsage maps miss tokens to CacheCreation5m (Write) and subtracts Input to 0.
// Uncached writes must still fit cleanly instead of being rejected as "all cached".
func TestMeasureDeepSeekPromptCacheMissNotRejected(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		n := len(req.Messages[len(req.Messages)-1].Content)
		total := 31
		if n > 10 {
			total = 830
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]string{"role": "assistant", "content": "OK"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":            total,
				"completion_tokens":        1,
				"total_tokens":             total + 1,
				"prompt_cache_hit_tokens":  0,
				"prompt_cache_miss_tokens": total,
				"prompt_tokens_details":    map[string]int{"cached_tokens": 0},
			},
		})
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "deepseek-flash")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !r.Reliable || r.Score == nil || *r.Score != 10 || r.Inj < 30 || r.Inj > 32 || r.Slope < 0.49 || r.Slope > 0.51 {
		t.Fatalf("official deepseek cache-miss misclassified: %+v", r)
	}

	// Pure cache-read (input=0, write=0, cached_tokens=total) must still be rejected.
	sRead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		total := 31
		if len(req.Messages[len(req.Messages)-1].Content) > 10 {
			total = 830
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]string{"role": "assistant", "content": "OK"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":         total,
				"completion_tokens":     1,
				"prompt_tokens_details": map[string]int{"cached_tokens": total},
			},
		})
	}))
	defer sRead.Close()
	rRead, err := Measure(context.Background(), gateway.Client{BaseURL: sRead.URL, NoRetry: true}, "deepseek-flash")
	if err != nil || rRead.Reliable || rRead.Score != nil {
		t.Fatalf("pure cache-read should remain unreliable: %+v err=%v", rRead, err)
	}
}

func TestClaudeNominalHaiku55AndLegacy(t *testing.T) {
	cases := map[string]int{
		// 4096-token minimum models
		"claude-opus-4-6":           4096,
		"claude-opus-4-6-20260205":  4096,
		"anthropic/claude-opus-4.6": 4096,
		"claude-opus-4-5-20251101":  4096,
		"claude-haiku-4-5-20251001": 4096,
		// 2048-token minimum models
		"claude-opus-4-7":           2048,
		"claude-mythos-preview":     2048,
		"claude-3-5-haiku-20241022": 2048,
		"claude-3-haiku-20240307":   2048,
		// 1024-token minimum models
		"claude-opus-4-8":            1024,
		"claude-sonnet-5":            1024,
		"claude-sonnet-5-20260701":   1024,
		"claude-sonnet-4-6":          1024,
		"claude-sonnet-4-5-20250929": 1024,
		"claude-sonnet-4-20250514":   1024,
		"claude-opus-4-1-20250805":   1024,
		"claude-opus-4-20250514":     1024,
		"claude-3-7-sonnet-20250219": 1024,
		"claude-3-5-sonnet-20241022": 1024,
		// 512-token minimum models (5+ default)
		"claude-fable-5":           512,
		"claude-fable-5-2":         512,
		"claude-mythos-5":          512,
		"claude-mythos-5-2":        512,
		"claude-opus-5":            512,
		"claude-opus-5-5":          512,
		"claude-sonnet-5-5":        512,
		"claude-sonnet-5-5-202609": 512,
		"claude-haiku-5-5":         512,
		"claude-haiku-5":           512,
	}
	for model, want := range cases {
		if got := claudeNominal(model); got != want {
			t.Errorf("claudeNominal(%q) = %d, want %d", model, got, want)
		}
	}

	// Official claude-haiku-5-5 writes cache starting at 512 tokens; must report
	// nominal=512, hidden=0, score=10 instead of false 1536 hidden injection.
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := 0
		if len(body.System) > 0 {
			n = len(body.System[0].Text)
		}
		toks := n / 4
		usage := map[string]int{"input_tokens": toks + 11, "output_tokens": 1}
		if toks >= 512 {
			usage = map[string]int{"input_tokens": 11, "output_tokens": 1, "cache_creation_input_tokens": toks}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": "OK"}},
			"usage":       usage,
			"stop_reason": "end_turn",
		})
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-haiku-5-5")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Nominal != 512 || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("official claude-haiku-5-5 misclassified: %+v", r)
	}
}

func TestMeasureClaude4096ThresholdEstablishesWrite(t *testing.T) {
	// Simulate an older tokenizer (~10 chars/token on repeated phrases) with
	// official 4096-token minimum: requires hi to start at 1500 and double past
	// 2400 (up to 4800) to establish the first cache write cleanly.
	maxN := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := 0
		if len(body.System) > 0 {
			n = len(body.System[0].Text)
		}
		if n > maxN {
			maxN = n
		}
		toks := n / 10
		usage := map[string]int{"input_tokens": toks + 11, "output_tokens": 1}
		if toks >= 4096 {
			usage = map[string]int{"input_tokens": 11, "output_tokens": 1, "cache_creation_input_tokens": toks}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]string{"type": "text", "text": "OK"}},
			"usage":       usage,
			"stop_reason": "end_turn",
		})
	}))
	defer s.Close()
	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-opus-4-6")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Nominal != 4096 || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("official claude-opus-4-6 misclassified: %+v", r)
	}
	if maxN < 40960 {
		t.Fatalf("maxN = %d, expected doubling beyond 2400 reps to clear 4096 threshold", maxN)
	}
}

func withFastGPTWarmDelay(t *testing.T) {
	t.Helper()
	old := gptWarmDelay
	gptWarmDelay = time.Millisecond
	t.Cleanup(func() { gptWarmDelay = old })
}

type gptTestReq struct {
	Model          string `json:"model"`
	Stream         bool   `json:"stream"`
	PromptCacheKey string `json:"prompt_cache_key"`
	Reasoning      *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	Input []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"input"`
}

func countProbeUnits(t *testing.T, sys string) int {
	t.Helper()
	lower := strings.ToLower(sys)
	for _, banned := range []string{"cache threshold probe", "prefix context buffer", "session memory window"} {
		if strings.Contains(lower, banned) {
			t.Errorf("cache probe system text leaked static phrase %q: %q", banned, sys[:min(80, len(sys))])
		}
	}
	if !strings.HasPrefix(sys, "Ref: ") {
		t.Errorf("unexpected cache probe header: %q", sys[:min(60, len(sys))])
		return 0
	}
	idx := strings.Index(sys, "\n\n")
	if idx < 0 {
		return 0
	}
	bodyLen := len(sys) - (idx + 2)
	return bodyLen / 12
}

func decodeGPTTestReq(t *testing.T, r *http.Request) (gptTestReq, string, int) {
	t.Helper()
	var req gptTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Fatalf("decode responses req: %v", err)
	}
	sys := ""
	for _, msg := range req.Input {
		if msg.Role == "system" {
			sys = msg.Content
			break
		}
	}
	// Natural English RFC prose averages ~4 bytes/token (12 bytes/unit = 3 tokens)
	// plus ~12 tokens for Ref header + user turn framing.
	units := countProbeUnits(t, sys)
	toks := 12 + units*3
	return req, sys, toks
}

func writeGPTTestResp(w http.ResponseWriter, inputTokens, cachedTokens, writeTokens int) {
	details := map[string]any{"cached_tokens": cachedTokens}
	if writeTokens > 0 {
		details["cached_creation_tokens"] = writeTokens
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"output": []any{map[string]any{
			"type":    "message",
			"content": []any{map[string]string{"type": "output_text", "text": "OK"}},
		}},
		"usage": map[string]any{
			"input_tokens":         inputTokens,
			"output_tokens":        2,
			"input_tokens_details": details,
		},
	})
}

func TestMeasureGPTCleanSingleShotReadTrigger(t *testing.T) {
	withFastGPTWarmDelay(t)
	var seenKey string
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		req, _, toks := decodeGPTTestReq(t, r)
		if req.PromptCacheKey == "" || strings.HasPrefix(req.PromptCacheKey, "pck-") {
			t.Errorf("prompt_cache_key = %q, want plain random key without pck- prefix", req.PromptCacheKey)
		}
		if len(req.PromptCacheKey) < 16 {
			t.Errorf("prompt_cache_key too short: %q", req.PromptCacheKey)
		}
		if strings.Contains(strings.ToLower(req.PromptCacheKey), "chanshui") {
			t.Errorf("prompt_cache_key must not contain fingerprint string: %q", req.PromptCacheKey)
		}
		if seenKey == "" {
			seenKey = req.PromptCacheKey
		} else if req.PromptCacheKey != seenKey {
			t.Errorf("prompt_cache_key drifted: got %q, want %q", req.PromptCacheKey, seenKey)
		}
		cached := 0
		if toks >= 1014 {
			cached = (toks / 128) * 128
			if cached == 0 {
				cached = 128
			}
		}
		writeGPTTestResp(w, toks, cached, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.6-terra")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Mode != "cache_threshold" || r.Nominal != 1024 || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("clean single-shot GPT misclassified: %+v", r)
	}
	if r.Threshold < 1010 || r.Threshold > 1035 {
		t.Fatalf("unexpected threshold=%d (calls=%d)", r.Threshold, calls.Load())
	}
	hasRead := false
	for _, p := range r.Points {
		if p.Read > 0 {
			hasRead = true
			break
		}
	}
	if !hasRead {
		t.Fatalf("expected Read > 0 recorded on triggered GPT points: %+v", r.Points)
	}
	if !strings.HasPrefix(r.Note, "GPT 按缓存首写/首读阈值反推：首触 ") {
		t.Fatalf("unexpected note: %q", r.Note)
	}
}

func TestMeasureGPTCleanTwoShotWarmReadTrigger(t *testing.T) {
	withFastGPTWarmDelay(t)
	var mu sync.Mutex
	seenPrefix := map[string]int{}
	sawLowEffort := false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, sys, toks := decodeGPTTestReq(t, r)
		if req.Reasoning != nil && req.Reasoning.Effort == "low" {
			sawLowEffort = true
		}
		mu.Lock()
		seenPrefix[sys]++
		hits := seenPrefix[sys]
		mu.Unlock()
		cached := 0
		if hits >= 2 && toks >= 1024 {
			cached = (toks / 128) * 128
		}
		writeGPTTestResp(w, toks, cached, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-6.2-sol")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !sawLowEffort {
		t.Fatalf("expected reasoning.effort=low for gpt-6 model")
	}
	if r.Mode != "cache_threshold" || r.Nominal != 1024 || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("clean two-shot GPT misclassified: %+v", r)
	}
	if r.Threshold < 1020 || r.Threshold > 1060 {
		t.Fatalf("unexpected two-shot threshold=%d", r.Threshold)
	}
}

func TestMeasureGPTHiddenUnbilled250Injection(t *testing.T) {
	withFastGPTWarmDelay(t)
	const hiddenInjected = 250
	var mu sync.Mutex
	seenPrefix := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sys, toks := decodeGPTTestReq(t, r)
		mu.Lock()
		seenPrefix[sys]++
		hits := seenPrefix[sys]
		mu.Unlock()
		cached := 0
		if hits >= 2 && toks+hiddenInjected >= 1024 {
			cached = ((toks + hiddenInjected) / 128) * 128
			if cached > toks {
				cached = toks
			}
		}
		writeGPTTestResp(w, toks, cached, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Mode != "cache_threshold" || !r.Reliable || r.Score == nil || *r.Score != 8 {
		t.Fatalf("hidden 250 GPT misclassified: %+v", r)
	}
	if r.Inj < 220 || r.Inj > 270 {
		t.Fatalf("hidden inj=%d, want near 250 (threshold=%d)", r.Inj, r.Threshold)
	}
}

func TestMeasureGPTHiddenUnbilled1500Injection(t *testing.T) {
	withFastGPTWarmDelay(t)
	t.Run("deducted_cached_tokens", func(t *testing.T) {
		var calls atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _, toks := decodeGPTTestReq(t, r)
			// 1,500-token hidden unbilled prefix means even reps=0 triggers cache.
			writeGPTTestResp(w, toks, toks, 0)
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "cache_threshold" || !r.Reliable || r.Inj < 1000 || r.Score == nil || *r.Score > 6 {
			t.Fatalf("hidden 1500 GPT misclassified: %+v", r)
		}
		if !strings.Contains(r.Note, "隐藏前缀已达或超过 1,024 token。") {
			t.Fatalf("expected floor warning in note, got %q", r.Note)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected 2 calls when reps=0 already triggers, got %d", calls.Load())
		}
	})

	t.Run("leaked_unbilled_cached_tokens", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _, toks := decodeGPTTestReq(t, r)
			// Relay deducts 1,500 hidden tokens from input_tokens but leaks cached_tokens=1408.
			writeGPTTestResp(w, toks, 1408, 0)
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "cache_threshold" || !r.Reliable || r.Threshold >= 200 || r.Inj < 1380 || r.Score == nil || *r.Score > 6 {
			t.Fatalf("hidden 1500 leaked-cached GPT misclassified: %+v", r)
		}
		if !strings.Contains(r.Note, "隐藏前缀已达或超过 1,024 token。") {
			t.Fatalf("expected floor warning in note, got %q", r.Note)
		}
	})
}

func TestMeasureGPTLargeVisibleBilledInjectionFastPath(t *testing.T) {
	withFastGPTWarmDelay(t)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _, toks := decodeGPTTestReq(t, r)
		total := 4338 + toks
		writeGPTTestResp(w, total, 4224, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-6.3-astra")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2-request fast-path stop, got %d calls", calls.Load())
	}
	if r.Mode != "visible_injection" || !r.Reliable || r.Inj < 4325 || r.Inj > 4365 || r.Score == nil || *r.Score != 4 {
		t.Fatalf("large visible GPT injection misclassified: %+v", r)
	}
	if !strings.Contains(r.Note, "实测可见注入约") || strings.Contains(r.Note, "首触") {
		t.Fatalf("unexpected fast-path note: %q", r.Note)
	}
}

func TestMeasureGPTNonCachingFallbackToLinearRegression(t *testing.T) {
	withFastGPTWarmDelay(t)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _, toks := decodeGPTTestReq(t, r)
		// Never reports cache read or write; adds 320 visible overhead tokens.
		writeGPTTestResp(w, 320+toks, 0, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-4o-mini")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if c := calls.Load(); c < 3 || c > 4 {
		t.Fatalf("expected 3-4 requests for non-caching fallback, got %d", c)
	}
	if r.Mode != "" || !r.Reliable || r.Inj < 315 || r.Inj > 340 || r.Score == nil || *r.Score != 8 {
		t.Fatalf("non-caching GPT fallback misclassified: %+v", r)
	}
	if r.Note != "两次独立采样估计固定开销（上游未触发 1,024 缓存门槛，已自动回退线性拟合）。" {
		t.Fatalf("unexpected fallback note: %q", r.Note)
	}
}

func TestMeasureGPTModerateVisibleInjectionAndHeavyCompressionExpansion(t *testing.T) {
	withFastGPTWarmDelay(t)

	t.Run("moderate_visible_injection_post_binary_search", func(t *testing.T) {
		// 450-token visible billed prefix (< 1024 so doesn't take 2-req fast-path),
		// triggers caching once total >= 1024; must classify as visible_injection with （首触 ...）.
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _, toks := decodeGPTTestReq(t, r)
			total := 450 + toks
			cached := 0
			if total >= 1024 {
				cached = (total / 128) * 128
			}
			writeGPTTestResp(w, total, cached, 0)
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "visible_injection" || !r.Reliable || r.Inj < 445 || r.Inj > 475 || r.Score == nil || *r.Score != 8 {
			t.Fatalf("moderate visible GPT injection misclassified: %+v", r)
		}
		if !strings.Contains(r.Note, "（首触 ") || !strings.Contains(r.Note, "实测可见注入约") {
			t.Fatalf("expected post-search visible injection note with 首触, got %q", r.Note)
		}
	})

	t.Run("heavy_compression_expands_to_840_and_falls_back_in_4_calls", func(t *testing.T) {
		var calls atomic.Int32
		maxReps := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, sys, _ := decodeGPTTestReq(t, r)
			reps := countProbeUnits(t, sys)
			if reps > maxReps {
				maxReps = reps
			}
			// Heavy tokenizer compression: 1.5 tokens/unit -> reps=420 is only 642 tokens (< 1088).
			total := 12 + (reps*3)/2
			writeGPTTestResp(w, total, 0, 0)
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if maxReps < 835 || maxReps > 845 {
			t.Fatalf("expected expansion to ~840 units, got maxReps=%d", maxReps)
		}
		if calls.Load() != 4 {
			t.Fatalf("expected exactly 4 calls (p0 + 420 + 840 cold + 840 warm), got %d", calls.Load())
		}
		if r.Mode != "" || !r.Reliable || r.Score == nil || *r.Score != 10 {
			t.Fatalf("heavy-compression non-caching fallback failed: %+v", r)
		}
	})
}

func TestMeasureGPTPoolHopProtection(t *testing.T) {
	withFastGPTWarmDelay(t)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		_, _, toks := decodeGPTTestReq(t, r)
		// Req 1 (p0) hops onto a bloated account (5000 tokens), req 2 (pHiCold)
		// lands on a clean account (1272 tokens) -> negative slope triggers p0 retry.
		if n == 1 {
			writeGPTTestResp(w, 5000, 0, 0)
			return
		}
		cached := 0
		if toks >= 1024 {
			cached = (toks / 128) * 128
		}
		writeGPTTestResp(w, toks, cached, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-5.4")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Mode != "cache_threshold" || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("pool-hop recovery failed: %+v", r)
	}
	for _, p := range r.Points {
		if p.Total >= 4000 {
			t.Fatalf("stale anomalous p0 point leaked into result.Points: %+v", r.Points)
		}
	}
}

func TestMeasureClaudeCodeMimicCompensation(t *testing.T) {
	newMimicServer := func(t *testing.T, extraBilled int) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				System []struct {
					Text string `json:"text"`
				} `json:"system"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode claude req: %v", err)
			}
			if len(body.System) != 3 {
				t.Fatalf("expected 3 system blocks under ClaudeCodeMimic (billing+identity+probe), got %d", len(body.System))
			}
			probeToks := len(body.System[2].Text) / 4
			mimicToks := gateway.DefaultClaudeMimicSystemTokens
			prefixToks := mimicToks + extraBilled + probeToks
			usage := map[string]int{"input_tokens": prefixToks + 11, "output_tokens": 1}
			if prefixToks >= 512 {
				usage = map[string]int{"input_tokens": 11, "output_tokens": 1, "cache_creation_input_tokens": prefixToks}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]string{"type": "text", "text": "OK"}},
				"usage":       usage,
				"stop_reason": "end_turn",
			})
		}))
	}

	t.Run("clean_mimic_stays_cache_threshold_zero_hidden", func(t *testing.T) {
		s := newMimicServer(t, 0)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true, ClaudeCodeMimic: true}, "claude-sonnet-5-5")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "cache_threshold" || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
			t.Fatalf("clean mimic Claude misclassified: %+v", r)
		}
		if strings.Contains(r.Note, "兼容模拟") {
			t.Fatalf("cache_threshold note should stay canonical for trNote regex, got %q", r.Note)
		}
	})

	t.Run("borderline_extra_does_not_false_trigger_due_to_mimic_overhead", func(t *testing.T) {
		// 165 upstream + 11 framing + 44 mimic = 220 raw intercept (>= 200),
		// but subtracting 44 mimic overhead brings it to 176 (< 200).
		s := newMimicServer(t, 165)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true, ClaudeCodeMimic: true}, "claude-sonnet-5-5")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "cache_threshold" {
			t.Fatalf("expected mimic overhead subtraction to avoid false visible_injection, got %+v", r)
		}
	})

	t.Run("real_visible_injection_subtracts_mimic_overhead", func(t *testing.T) {
		// 300 upstream visible injection + 11 framing + 44 mimic = 355 raw -> ~311 after deducting 44.
		s := newMimicServer(t, 300)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true, ClaudeCodeMimic: true}, "claude-sonnet-5-5")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if r.Mode != "visible_injection" || !r.Reliable || r.Score == nil || *r.Score != 8 {
			t.Fatalf("visible injection under mimic misclassified: %+v", r)
		}
		if r.Inj < 295 || r.Inj > 325 {
			t.Fatalf("visible inj=%d, expected ~311 after deducting %d mimic tokens", r.Inj, gateway.DefaultClaudeMimicSystemTokens)
		}
		if !strings.HasSuffix(r.Note, " 已扣除兼容模拟固定系统提示开销。") {
			t.Fatalf("expected mimic compensation suffix in note, got %q", r.Note)
		}
	})
}

func TestMeasureGPTProbeSendsStreamTrueAndWarmRetryPreventsDrift(t *testing.T) {
	withFastGPTWarmDelay(t)
	var mu sync.Mutex
	seen := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, sys, toks := decodeGPTTestReq(t, r)
		if !req.Stream {
			t.Errorf("GPT injection probe must set stream=true to avoid non-stream 429 blocks")
		}
		mu.Lock()
		seen[sys]++
		hits := seen[sys]
		mu.Unlock()
		cached := 0
		if toks >= 1024 {
			// Initial high probe hits on 2nd request (twoShot=true), while mid
			// points near 1024..1250 simulate slow shard indexing that only hits
			// on the 3rd request (warm confirmation retry).
			if toks >= 1250 && hits >= 2 {
				cached = (toks / 128) * 128
			} else if toks < 1250 && hits >= 3 {
				cached = (toks / 128) * 128
			}
		}
		writeGPTTestResp(w, toks, cached, 0)
	}))
	defer s.Close()

	r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "gpt-6.2-sol")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if r.Mode != "cache_threshold" || !r.Reliable || r.Inj != 0 || r.Score == nil || *r.Score != 10 {
		t.Fatalf("expected clean cache_threshold with warm retry, got %+v", r)
	}
	if r.Threshold < 1016 || r.Threshold > 1060 {
		t.Fatalf("threshold=%d drifted far above 1024 despite warm retry", r.Threshold)
	}
}

func TestMeasureClaudeFallbackToLinearFitWhenCacheWriteUnestablished(t *testing.T) {
	newNoCacheClaudeServer := func(t *testing.T, extraOverhead int, mimic bool) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				System []struct {
					Text string `json:"text"`
				} `json:"system"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode claude req: %v", err)
			}
			probeText := ""
			if len(body.System) > 0 {
				probeText = body.System[len(body.System)-1].Text
			}
			total := len(probeText)/4 + 11 + extraOverhead
			if mimic {
				total += gateway.DefaultClaudeMimicSystemTokens
			}
			w.Header().Set("Content-Type", "application/json")
			// Never returns cache_creation_input_tokens (e.g. relay strips cache_control).
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]string{"type": "text", "text": "OK"}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": total, "output_tokens": 1},
			})
		}))
	}

	t.Run("clean_non_caching_claude_falls_back_cleanly", func(t *testing.T) {
		s := newNoCacheClaudeServer(t, 0, false)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-opus-5-5")
		if err != nil {
			t.Fatalf("expected linear fallback without error, got err=%v", err)
		}
		if !r.Reliable || r.Mode != "" || len(r.Points) != 2 || r.Score == nil || *r.Score != 10 {
			t.Fatalf("unexpected fallback result: %+v", r)
		}
		if r.Inj < 9 || r.Inj > 13 {
			t.Fatalf("inj = %d, want ~11", r.Inj)
		}
		if !strings.Contains(r.Note, "自动回退线性拟合") {
			t.Fatalf("note missing fallback explanation: %q", r.Note)
		}
	})

	t.Run("injected_non_caching_claude_estimates_visible_overhead", func(t *testing.T) {
		s := newNoCacheClaudeServer(t, 500, false)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-sonnet-5-5")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if !r.Reliable || r.Mode != "" || r.Score == nil || *r.Score != 8 || r.Inj < 505 || r.Inj > 520 {
			t.Fatalf("injected fallback result = %+v, want ~511 score 8", r)
		}
	})

	t.Run("mimic_non_caching_claude_deducts_mimic_offset", func(t *testing.T) {
		s := newNoCacheClaudeServer(t, 0, true)
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true, ClaudeCodeMimic: true}, "claude-sonnet-5-5")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if !r.Reliable || r.Score == nil || *r.Score != 10 || r.Inj > 20 {
			t.Fatalf("mimic fallback should deduct mimic overhead: %+v", r)
		}
	})

	t.Run("all_cached_non_writing_claude_marks_unreliable_without_error", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				System []struct {
					Text string `json:"text"`
				} `json:"system"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			n := 0
			if len(body.System) > 0 {
				n = len(body.System[0].Text)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]string{"type": "text", "text": "OK"}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": 0, "cache_read_input_tokens": n/4 + 11, "output_tokens": 1},
			})
		}))
		defer s.Close()
		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-opus-5-5")
		if err != nil || r.Reliable || r.Score != nil {
			t.Fatalf("all-cached non-writing fallback should be unreliable with nil err: r=%+v err=%v", r, err)
		}
	})
}

func TestEstimateVisibleInjectionClampsNonPositiveIntercept(t *testing.T) {
	t.Run("techdoc_zero_injection_negative_intercept_no_fallback_false_positive", func(t *testing.T) {
		points := []Point{{N: 2226, Total: 836}, {N: 4431, Total: 1669}}
		got, ok := estimateVisibleInjection(points, 512, false, 0, 0.27)
		if ok || got != 0 {
			t.Fatalf("estimateVisibleInjection() = (%d, %v), want (0, false)", got, ok)
		}
	})

	t.Run("zero_intercept_stays_zero", func(t *testing.T) {
		points := []Point{{N: 2000, Total: 760}, {N: 4000, Total: 1520}}
		got, ok := estimateVisibleInjection(points, 512, false, 0, 0.27)
		if ok || got != 0 {
			t.Fatalf("estimateVisibleInjection() = (%d, %v), want (0, false)", got, ok)
		}
	})

	t.Run("techdoc_real_visible_injection_detected", func(t *testing.T) {
		points := []Point{{N: 2226, Total: 1236}, {N: 4431, Total: 2069}}
		got, ok := estimateVisibleInjection(points, 512, false, 0, 0.27)
		if !ok || got < 390 || got > 400 {
			t.Fatalf("estimateVisibleInjection() = (%d, %v), want (~395, true)", got, ok)
		}
	})
}

func TestGPTProbeEffortStripsRelayBracketPrefixes(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{"gpt-6.3-astra", "low"},
		{"[量]gpt-6.3-astra", "low"},
		{"[ais][按次]o3-mini", "low"},
		{"openai/[vip]gpt-6.2-sol", "low"},
		{"[vip]gpt-4o", ""},
		{"[量]claude-opus-5-5", ""},
	}
	for _, tc := range cases {
		if got := gptProbeEffort(tc.model); got != tc.want {
			t.Errorf("gptProbeEffort(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}
