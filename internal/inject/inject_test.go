package inject

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"io"
	"net/http"
	"net/http/httptest"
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
