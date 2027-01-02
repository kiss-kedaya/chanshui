package cachecheck

import (
	"context"
	"encoding/json"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func cacheMetric(read, write, input, output int) gateway.Metrics {
	return gateway.Metrics{Protocol: "messages", UsagePresent: true, CacheReadReported: true, CacheWriteReported: true, CacheRead: read, CacheCreation1h: write, InputTokens: input, OutputTokens: output}
}

func ratioText(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 2, 64)
}

func TestCacheEquation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		metrics []gateway.Metrics
		status  string
		ratio   string
	}{
		{"growing", []gateway.Metrics{cacheMetric(0, 4600, 8, 1), cacheMetric(4600, 2100, 8, 1), cacheMetric(6700, 1100, 8, 1)}, "pass", "100.00"},
		{"partial", []gateway.Metrics{cacheMetric(0, 4600, 8, 1), cacheMetric(4500, 2200, 8, 1), cacheMetric(5360, 2400, 8, 1)}, "mismatch", "80.00"},
		{"overread-visible", []gateway.Metrics{cacheMetric(0, 1000, 8, 1), cacheMetric(1000, 0, 8, 1), cacheMetric(1010, 20, 8, 1)}, "pass", "101.00"},
		{"zero", []gateway.Metrics{cacheMetric(0, 0, 8, 1), cacheMetric(0, 0, 8, 1), cacheMetric(0, 0, 8, 1)}, "unknown", ""},
		{"slack-20", []gateway.Metrics{cacheMetric(0, 10000, 8, 1), cacheMetric(10000, 1380, 8, 1), cacheMetric(11400, 92, 8, 1)}, "pass", "100.18"},
		{"warm", []gateway.Metrics{cacheMetric(3635, 0, 12, 4), cacheMetric(3904, 0, 3, 4), cacheMetric(3905, 0, 3, 4)}, "pass", "100.03"},
		{"flat", []gateway.Metrics{cacheMetric(4739, 0, 7, 16), cacheMetric(4739, 0, 816, 16), cacheMetric(4739, 0, 826, 16)}, "mismatch", "100.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := FromMetrics(tc.metrics, "prefix", "messages", false)
			if r.Status != tc.status || ratioText(r.ThirdReadRatio) != tc.ratio {
				t.Fatalf("status %s ratio %s, want %s %s", r.Status, ratioText(r.ThirdReadRatio), tc.status, tc.ratio)
			}
			if tc.name != "zero" && r.Samples[1].HitRate == nil {
				t.Fatal("per-request hit rate missing")
			}
			if tc.name == "zero" && r.Samples[1].HitRate != nil {
				t.Fatal("zero baseline invented a hit rate")
			}
			if r.Pass != nil && *r.Pass && r.Expected == 0 {
				t.Fatal("zero cannot pass")
			}
			if tc.name == "slack-20" && r.Delta != 20 {
				t.Fatalf("delta = %d, want 20", r.Delta)
			}
			if tc.name == "partial" && r.Pass != nil && *r.Pass {
				t.Fatal("100 token gap must stay a mismatch")
			}
		})
	}
}

func TestMissingCacheWriteDoesNotBecomeZero(t *testing.T) {
	m := []gateway.Metrics{cacheMetric(0, 1000, 8, 1), cacheMetric(1000, 0, 8, 1), cacheMetric(1000, 0, 8, 1)}
	m[1].CacheWriteReported = false
	r := FromMetrics(m, "prefix", "messages", false)
	if r.Pass != nil || r.ThirdReadRatio != nil || r.Samples[2].HitRate != nil || ratioText(r.Samples[1].HitRate) != "100.00" {
		t.Fatalf("missing usage became zero: %+v", r)
	}
	for i := range m {
		m[i].Protocol = "chat"
	}
	r = FromMetrics(m, "prefix", "chat", false)
	if r.Pass != nil || r.ThirdReadRatio != nil || r.Samples[2].HitRate != nil || ratioText(r.Samples[1].HitRate) != "100.00" {
		t.Fatalf("missing write must not invent the next rate: %+v", r)
	}
}

func TestFailedThirdRequestCannotPass(t *testing.T) {
	m := []gateway.Metrics{cacheMetric(0, 1000, 8, 1), cacheMetric(1000, 100, 8, 1), cacheMetric(1100, 100, 8, 1)}
	m[2].Err = "failed"
	r := FromMetrics(m, "prefix", "messages", false)
	if r.Pass != nil || r.ThirdReadRatio != nil {
		t.Fatalf("failed request passed: %+v", r)
	}
}

func TestCollectKeepsStablePrefixBreakpoints(t *testing.T) {
	for _, mode := range []string{"anthropic", "chat", "openai"} {
		t.Run(mode, func(t *testing.T) {
			var bodies []map[string]any
			inFlight, maxFlight := 0, 0
			var flight sync.Mutex
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				flight.Lock()
				inFlight++
				if inFlight > maxFlight {
					maxFlight = inFlight
				}
				flight.Unlock()
				defer func() {
					flight.Lock()
					inFlight--
					flight.Unlock()
				}()
				var q map[string]any
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					t.Error(err)
				}
				bodies = append(bodies, q)
				turn := len(bodies)
				read, write := 0, 2000
				if turn > 1 {
					read = 2000 + (turn-2)*40
					write = 40
				}
				if turn == cacheTurns {
					write = 20
				}
				usage := map[string]int{"input_tokens": 8, "output_tokens": 1, "cache_read_input_tokens": read, "cache_creation_input_tokens": write}
				w.Header().Set("Content-Type", "application/json")
				if mode == "anthropic" {
					json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]string{"type": "text", "text": "OK"}}, "stop_reason": "end_turn", "usage": usage})
				} else if mode == "chat" {
					usage["prompt_tokens"] = read + write + 8
					json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "OK"}, "finish_reason": "stop"}}, "usage": usage})
				} else {
					usage["input_tokens"] = read + write + 8
					json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": "OK"}}}}, "usage": usage})
				}
			}))
			defer s.Close()
			r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, Mode: mode, NoRetry: true}, "claude-opus-5", 10)
			if err != nil || len(bodies) != cacheTurns || r.Pass == nil || !*r.Pass {
				t.Fatalf("%+v %v bodies=%d", r, err, len(bodies))
			}
			if ratioText(r.ThirdReadRatio) != "100.00" {
				t.Fatal(ratioText(r.ThirdReadRatio), r)
			}
			if r.Samples[cacheTurns-2].RequestHash == r.Samples[cacheTurns-1].RequestHash {
				t.Fatal("last two requests are identical")
			}
			if maxFlight != 1 {
				t.Fatalf("cache rounds overlapped: %d", maxFlight)
			}
			if !strings.Contains(r.Reason, "缓存") {
				t.Fatal(r.Reason)
			}
			var system0 string
			for i, body := range bodies {
				system, msgs := conversation(t, mode, body)
				if i == 0 {
					system0 = system
				} else if system != system0 {
					t.Fatal("system prefix changed between rounds")
				}
				if len(msgs) != 1+i*2 {
					t.Fatalf("turn %d message count %d", i+1, len(msgs))
				}
				if msgs[len(msgs)-1].role != "user" || msgs[len(msgs)-1].text != cacheTurnPrompt(i) {
					t.Fatalf("turn %d tail %#v", i+1, msgs[len(msgs)-1])
				}
				if i > 0 && (msgs[len(msgs)-2].role != "assistant" || msgs[len(msgs)-2].text != "OK") {
					t.Fatalf("turn %d replay %#v", i+1, msgs[len(msgs)-2])
				}
			}
			if len(system0) < 4500 {
				t.Fatalf("system prefix too short: %d", len(system0))
			}
			if mode == "anthropic" {
				assertAnthropicBreakpoints(t, bodies)
			}
		})
	}
}

type spoken struct {
	role string
	text string
}

func conversation(t *testing.T, mode string, body map[string]any) (string, []spoken) {
	t.Helper()
	raw := body["messages"]
	if mode == "openai" {
		raw = body["input"]
	}
	msgs, _ := raw.([]any)
	if mode == "anthropic" {
		system, _ := body["system"].([]any)
		if len(system) != 1 {
			t.Fatalf("anthropic system blocks %d", len(system))
		}
		block := system[0].(map[string]any)
		cc := block["cache_control"].(map[string]any)
		if cc["type"] != "ephemeral" {
			t.Fatalf("system cache_control %#v", cc)
		}
		if _, ok := cc["ttl"]; ok {
			t.Fatalf("system ttl %#v", cc)
		}
		out := make([]spoken, 0, len(msgs))
		for _, item := range msgs {
			msg := item.(map[string]any)
			out = append(out, spoken{role: msg["role"].(string), text: userText(t, msg["content"])})
		}
		return block["text"].(string), out
	}
	if len(msgs) < 2 {
		t.Fatalf("message count %d", len(msgs))
	}
	system := msgs[0].(map[string]any)
	if system["role"] != "system" {
		t.Fatalf("system role %#v", system["role"])
	}
	out := make([]spoken, 0, len(msgs)-1)
	for _, item := range msgs[1:] {
		msg := item.(map[string]any)
		out = append(out, spoken{role: msg["role"].(string), text: msg["content"].(string)})
	}
	return strings.TrimRight(system["content"].(string), "\n"), out
}

func userText(t *testing.T, content any) string {
	t.Helper()
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, item := range v {
			b.WriteString(item.(map[string]any)["text"].(string))
		}
		return b.String()
	default:
		t.Fatalf("content %#v", content)
		return ""
	}
}

func assertAnthropicBreakpoints(t *testing.T, bodies []map[string]any) {
	t.Helper()
	for i, body := range bodies {
		msgs := body["messages"].([]any)
		markedUsers := 0
		for n, item := range msgs {
			msg := item.(map[string]any)
			content := msg["content"]
			isLast := n == len(msgs)-1
			prevUser := i > 0 && n == len(msgs)-3
			if msg["role"] == "assistant" {
				if _, ok := content.([]any); ok {
					t.Fatalf("turn %d assistant should be plain text", i+1)
				}
				continue
			}
			part, ok := content.([]any)
			if !ok {
				if isLast || prevUser {
					t.Fatalf("turn %d user %d missing breakpoint %#v", i+1, n, content)
				}
				continue
			}
			if len(part) != 1 {
				t.Fatalf("turn %d user %d content %#v", i+1, n, content)
			}
			block := part[0].(map[string]any)
			cc, exists := block["cache_control"].(map[string]any)
			if isLast || prevUser {
				if !exists || cc["type"] != "ephemeral" {
					t.Fatalf("turn %d user breakpoint %#v", i+1, block)
				}
				if _, hasTTL := cc["ttl"]; hasTTL {
					t.Fatalf("turn %d ttl %#v", i+1, cc)
				}
				markedUsers++
			} else if exists {
				if n != 0 {
					t.Fatalf("turn %d extra breakpoint %#v", i+1, block)
				}
				markedUsers++
				continue
			}
		}
		// Turn 1 has one user line. From turn 2 the anchor (first user) and
		// the sliding tail breakpoint both exist; from turn 3 the previous
		// user line carries the inherited breakpoint as well.
		want := 1
		if i == 1 {
			want = 2
		} else if i > 1 {
			want = 3
		}
		if markedUsers != want {
			t.Fatalf("turn %d marked users %d want %d", i+1, markedUsers, want)
		}
	}
}

func TestReportedJobChainMidEvictionFailsDespiteALateMatch(t *testing.T) {
	rounds := [][2]int{{0, 3968}, {3968, 54}, {0, 4060}, {4060, 38}, {4098, 38}, {4136, 38}}
	m := make([]gateway.Metrics, len(rounds))
	for i, pair := range rounds {
		m[i] = cacheMetric(pair[0], pair[1], 4, 6)
	}
	r := FromMetrics(m, "prefix", "messages", false)
	if r.Status != "mismatch" || r.Pass == nil || *r.Pass || ratioText(r.ThirdReadRatio) != "100.00" || r.Delta != 0 {
		t.Fatalf("mid-chain eviction must not pass: status %s ratio %s delta %d", r.Status, ratioText(r.ThirdReadRatio), r.Delta)
	}
	if ratioText(r.Samples[2].HitRate) != "0.00" || ratioText(r.Samples[5].HitRate) != "100.00" || r.Samples[0].HitRate != nil {
		t.Fatalf("row rates = %s %s %v", ratioText(r.Samples[2].HitRate), ratioText(r.Samples[5].HitRate), r.Samples[0].HitRate)
	}
	if r.Transitions[1].Pass == nil || *r.Transitions[1].Pass {
		t.Fatal("round 3 must stay a miss")
	}
}

func TestPrefixHashStaysStableWhenHistoryIsReplayed(t *testing.T) {
	rows := [][2]int{{0, 3971}, {3971, 38}, {0, 4047}, {4047, 38}, {4085, 38}, {4123, 38}}
	m := make([]gateway.Metrics, len(rows))
	for i, row := range rows {
		m[i] = cacheMetric(row[0], row[1], 4, 6)
	}
	r := FromMetrics(m, "prefix", "messages", false)
	if len(r.Samples) != len(rows) {
		t.Fatalf("samples %d", len(r.Samples))
	}
}
func TestSingleMidChainEvictionIsNotAPass(t *testing.T) {
	rows := [][2]int{{0, 3971}, {3971, 38}, {0, 4047}, {4047, 38}, {4085, 38}, {4123, 38}}
	m := make([]gateway.Metrics, len(rows))
	for i, row := range rows {
		m[i] = cacheMetric(row[0], row[1], 4, 6)
	}
	r := FromMetrics(m, "prefix", "messages", false)
	if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
		t.Fatalf("mid-chain eviction = status %s pass %v reason %s", r.Status, r.Pass, r.Reason)
	}
	if r.Transitions[1].Pass == nil || *r.Transitions[1].Pass {
		t.Fatal("round 3 must stay a miss")
	}
}
func TestDelayedCacheReadCanPassWhenLaterLinksAreStable(t *testing.T) {
	m := []gateway.Metrics{
		cacheMetric(0, 0, 6022, 8),
		cacheMetric(0, 0, 6054, 8),
		cacheMetric(5888, 0, 198, 8),
		cacheMetric(5888, 0, 230, 8),
		cacheMetric(5888, 0, 262, 8),
		cacheMetric(5888, 0, 294, 8),
	}
	r := FromMetrics(m, "prefix", "responses", false)
	if r.Status != "pass" || r.Pass == nil || !*r.Pass || ratioText(r.ThirdReadRatio) != "100.00" {
		t.Fatalf("delayed cache read = status %s ratio %s pass %v reason %s", r.Status, ratioText(r.ThirdReadRatio), r.Pass, r.Reason)
	}
	// Delayed warmup must not hide a broken final link or missing usage.
	m[5].CacheRead = 5000
	r = FromMetrics(m, "prefix", "responses", false)
	if r.Pass == nil || *r.Pass {
		t.Fatal("broken final link passed after delayed warmup")
	}
	m[4].CacheWriteReported = false
	r = FromMetrics(m, "prefix", "responses", false)
	if r.Pass != nil {
		t.Fatal("missing final-link usage became a verdict")
	}
}

func TestReadOnlyCacheUsesLastReadOverTotal(t *testing.T) {
	rows := [][2]int{{0, 6367}, {6144, 255}, {6272, 255}, {6272, 200}, {6272, 180}, {6272, 255}}
	m := make([]gateway.Metrics, len(rows))
	for i, row := range rows {
		m[i] = cacheMetric(row[0], 0, row[1], 1)
		m[i].CacheWriteReported = false
		m[i].CacheCreation1h = 0
		m[i].CacheCreation5m = 0
	}
	r := FromMetrics(m, "prefix", "messages", false)
	if r.Status != "pass" || r.Pass == nil || !*r.Pass || ratioText(r.ThirdReadRatio) != "96.09" {
		t.Fatalf("readonly pass = status %s ratio %s pass %v", r.Status, ratioText(r.ThirdReadRatio), r.Pass)
	}
	if r.ThirdReadBaseline != 6272 {
		t.Fatalf("baseline %d, want 6272", r.ThirdReadBaseline)
	}
	if ratioText(r.Samples[0].HitRate) != "0.00" || ratioText(r.Samples[1].HitRate) != "96.02" || ratioText(r.Samples[5].HitRate) != "96.09" {
		t.Fatalf("row rates %s %s %s", ratioText(r.Samples[0].HitRate), ratioText(r.Samples[1].HitRate), ratioText(r.Samples[5].HitRate))
	}
}

func TestReadOnlyCacheColdStartWithoutReadField(t *testing.T) {
	inputs := []int{1909, 143, 169, 195, 221, 247}
	m := make([]gateway.Metrics, len(inputs))
	for i, input := range inputs {
		m[i] = gateway.Metrics{
			Protocol:       "chat",
			UsagePresent:   true,
			InputTokens:    input,
			OutputTokens:   4,
			OutputReported: true,
			Attempts:       1,
		}
		if i == 0 {
			continue
		}
		m[i].CacheRead = 1792
		m[i].CacheReadReported = true
		m[i].CacheWriteReported = false
	}
	r := FromMetrics(m, "prefix", "chat", false)
	if r.Status != "pass" || r.Pass == nil || !*r.Pass {
		t.Fatalf("cold-start read-only = status %s pass %v reason %s", r.Status, r.Pass, r.Reason)
	}
	if ratioText(r.ThirdReadRatio) != "87.89" {
		t.Fatalf("ratio %s, want 87.89", ratioText(r.ThirdReadRatio))
	}
	if r.ThirdReadBaseline != 1792 || r.Expected != 1792 || r.Actual != 1792 || r.Delta != 0 {
		t.Fatalf("baseline=%d expected=%d actual=%d delta=%d", r.ThirdReadBaseline, r.Expected, r.Actual, r.Delta)
	}
	if r.Samples[0].HitRate != nil {
		t.Fatalf("unreported first read got hit rate %v", *r.Samples[0].HitRate)
	}
	if ratioText(r.Samples[1].HitRate) != "92.61" {
		t.Fatalf("second hit rate %s, want 92.61", ratioText(r.Samples[1].HitRate))
	}
	if len(r.Transitions) != 5 || r.Transitions[0].Pass == nil || !*r.Transitions[0].Pass || r.Transitions[4].Pass == nil || !*r.Transitions[4].Pass {
		t.Fatalf("transitions %+v", r.Transitions)
	}
}

func TestReadOnlyZeroReadIsZeroNotUnknown(t *testing.T) {
	m := []gateway.Metrics{cacheMetric(0, 0, 100, 1), cacheMetric(0, 0, 80, 1)}
	for i := range m {
		m[i].CacheWriteReported = false
		m[i].CacheCreation1h = 0
	}
	r := FromMetrics(m, "prefix", "chat", false)
	if r.Status == "unknown" || r.Pass == nil || *r.Pass || ratioText(r.ThirdReadRatio) != "0.00" {
		t.Fatalf("zero read = status %s ratio %s pass %v", r.Status, ratioText(r.ThirdReadRatio), r.Pass)
	}
	if r.ThirdReadBaseline != 0 || r.Samples[1].HitRate == nil || ratioText(r.Samples[1].HitRate) != "0.00" {
		t.Fatal("zero read invented a write baseline")
	}
}

func TestPrefixSentencesMatchesModelMinimums(t *testing.T) {
	for _, m := range []string{"claude-opus-4-6", "claude-opus-4-5-20251101", "claude-haiku-4-5-20251001"} {
		n := prefixSentences(m)
		if n < 360 {
			t.Errorf("prefixSentences(%q) = %d, want >= 360", m, n)
		}
		if text := cacheSystemText(n); len(text) < 20000 {
			t.Errorf("cacheSystemText(%d) len = %d, want >= 20000 for 4096-min model %q", n, len(text), m)
		}
	}
	for _, m := range []string{"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5-5", "claude-sonnet-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2", "claude-mythos-preview", "gpt-6-sol"} {
		if n := prefixSentences(m); n != 170 {
			t.Errorf("prefixSentences(%q) = %d, want 170", m, n)
		}
	}
}

func TestCollectSetsPerSessionPromptCacheKeyForResponsesWithFallback(t *testing.T) {
	t.Run("stable_key_on_responses_omitted_elsewhere", func(t *testing.T) {
		var keys []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			k, _ := body["prompt_cache_key"].(string)
			keys = append(keys, k)
			turn := len(keys)
			read := 0
			if turn > 1 {
				read = 2048
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "completed",
				"output": []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": "OK"}}}},
				"usage": map[string]any{
					"input_tokens":         2200,
					"output_tokens":        2,
					"input_tokens_details": map[string]int{"cached_tokens": read},
				},
			})
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "openai", RetryDelay: time.Millisecond}, "gpt-5.4", 10)
		if err != nil || r.Pass == nil || !*r.Pass {
			t.Fatalf("responses Collect failed: r=%+v err=%v", r, err)
		}
		if len(keys) != cacheTurns || len(keys[0]) < 16 || strings.Contains(strings.ToLower(keys[0]), "chanshui") {
			t.Fatalf("unexpected prompt_cache_key list: %v", keys)
		}
		for i := 1; i < len(keys); i++ {
			if keys[i] != keys[0] {
				t.Fatalf("prompt_cache_key drifted on turn %d: got %q want %q", i+1, keys[i], keys[0])
			}
		}
	})

	t.Run("falls_back_when_upstream_rejects_prompt_cache_key", func(t *testing.T) {
		var sawKey, sawWithoutKey int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if k, _ := body["prompt_cache_key"].(string); k != "" {
				sawKey++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unknown parameter: 'prompt_cache_key'."}}`))
				return
			}
			sawWithoutKey++
			read := 0
			if sawWithoutKey > 1 {
				read = 2048
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "completed",
				"output": []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": "OK"}}}},
				"usage": map[string]any{
					"input_tokens":         2200,
					"output_tokens":        2,
					"input_tokens_details": map[string]int{"cached_tokens": read},
				},
			})
		}))
		defer s.Close()

		r, err := Measure(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "openai", RetryDelay: time.Millisecond}, "gpt-5.4", 10)
		if err != nil || r.Pass == nil || !*r.Pass {
			t.Fatalf("expected fallback after prompt_cache_key 400: r=%+v err=%v", r, err)
		}
		if sawKey == 0 || sawWithoutKey != cacheTurns {
			t.Fatalf("sawKey=%d sawWithoutKey=%d, want >0 and %d", sawKey, sawWithoutKey, cacheTurns)
		}
	})
}

func TestReadOnlyLongChainToleratesSingleIsolatedShardDrop(t *testing.T) {
	makeReadOnly := func(reads [][2]int) []gateway.Metrics {
		out := make([]gateway.Metrics, len(reads))
		for i, pair := range reads {
			out[i] = gateway.Metrics{
				Protocol:           "responses",
				UsagePresent:       true,
				CacheReadReported:  true,
				CacheWriteReported: false,
				CacheRead:          pair[0],
				InputTokens:        pair[1],
				OutputTokens:       4,
				OutputReported:     true,
			}
		}
		return out
	}

	// 14 turns (official Codex shape): 1 cold + 12 warm hits (~96%) + 1 isolated shard drop at turn 8 -> turn 9 re-hits -> PASS.
	longOneDrop := [][2]int{
		{0, 6000}, {5888, 220}, {6016, 220}, {6144, 220}, {6272, 220},
		{6400, 220}, {6528, 220}, {0, 6800}, {6656, 220}, {6784, 220},
		{6912, 220}, {7040, 220}, {7168, 220}, {7296, 220},
	}
	r := FromMetrics(makeReadOnly(longOneDrop), "prefix", "responses", false)
	if r.Status != "pass" || r.Pass == nil || !*r.Pass {
		t.Fatalf("14-turn read-only chain with 1 isolated drop (>=85%% + re-hit) should pass: status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
	}

	// 10 turns boundary: 1 cold + 8 warm hits (~97%) + 1 isolated drop at turn 6 -> turn 7 re-hits -> overall ~86% >= 85% -> PASS.
	tenOneDrop := [][2]int{
		{0, 6000}, {5888, 150}, {6016, 150}, {6144, 150}, {6272, 150},
		{0, 6500}, {6400, 150}, {6528, 150}, {6656, 150}, {6784, 150},
	}
	r10 := FromMetrics(makeReadOnly(tenOneDrop), "prefix", "responses", false)
	if r10.Status != "pass" || r10.Pass == nil || !*r10.Pass {
		t.Fatalf("10-turn boundary with 1 isolated drop (>=85%% + re-hit) should pass: status=%s pass=%v reason=%s", r10.Status, r10.Pass, r10.Reason)
	}

	// 2 drops in 14 turns must still FAIL (mismatch).
	longTwoDrops := append([][2]int(nil), longOneDrop...)
	longTwoDrops[10] = [2]int{0, 7100}
	r2 := FromMetrics(makeReadOnly(longTwoDrops), "prefix", "responses", false)
	if r2.Status != "mismatch" || r2.Pass == nil || *r2.Pass {
		t.Fatalf("2 drops in 14 turns must mismatch: status=%s pass=%v reason=%s", r2.Status, r2.Pass, r2.Reason)
	}

	// Low overall hit rate (<85%) with 1 drop must still FAIL (mismatch).
	lowRate := [][2]int{
		{0, 6000}, {4200, 1800}, {4200, 1800}, {4200, 1800}, {4200, 1800},
		{0, 6000}, {4200, 1800}, {4200, 1800}, {4200, 1800}, {4200, 1800},
	}
	rLow := FromMetrics(makeReadOnly(lowRate), "prefix", "responses", false)
	if rLow.Status != "mismatch" || rLow.Pass == nil || *rLow.Pass {
		t.Fatalf("overall hit rate <85%% with 1 drop must mismatch: status=%s pass=%v reason=%s", rLow.Status, rLow.Pass, rLow.Reason)
	}

	// Drop on final turn (no subsequent turn to re-hit) must FAIL (mismatch).
	lastDrop := append([][2]int(nil), longOneDrop...)
	lastDrop[7] = [2]int{6656, 220}
	lastDrop[13] = [2]int{0, 7500}
	rLast := FromMetrics(makeReadOnly(lastDrop), "prefix", "responses", false)
	if rLast.Status != "mismatch" || rLast.Pass == nil || *rLast.Pass {
		t.Fatalf("final turn drop without re-hit must mismatch: status=%s pass=%v reason=%s", rLast.Status, rLast.Pass, rLast.Reason)
	}

	// Short 6-turn chain (<10) with a mid-chain drop must NOT be tolerated -> mismatch.
	shortDrop := [][2]int{{0, 6000}, {5888, 150}, {0, 6100}, {6016, 150}, {6144, 150}, {6272, 150}}
	rShort := FromMetrics(makeReadOnly(shortDrop), "prefix", "responses", false)
	if rShort.Status != "mismatch" || rShort.Pass == nil || *rShort.Pass {
		t.Fatalf("short 6-turn chain with drop must mismatch: status=%s pass=%v reason=%s", rShort.Status, rShort.Pass, rShort.Reason)
	}
}

func TestImplicitZeroWriteResponsesCacheStepUp(t *testing.T) {
	makeImplicit := func(pairs [][2]int) []gateway.Metrics {
		out := make([]gateway.Metrics, len(pairs))
		for i, p := range pairs {
			// p = {read, uncached_input} with CacheWriteReported=true, Write=0
			// (mirrors OpenAI GPT-6.x Responses returning cache_write_tokens: 0).
			out[i] = gateway.Metrics{
				Protocol:           "responses",
				UsagePresent:       true,
				CacheReadReported:  true,
				CacheWriteReported: true,
				CacheRead:          p[0],
				InputTokens:        p[1],
				OutputTokens:       24,
				OutputReported:     true,
			}
		}
		return out
	}

	t.Run("cold_start_final_turn_128_step_up_passes", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {6016, 618},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != 128 {
			t.Fatalf("expected pass for +128 implicit step-up, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
	})

	t.Run("warm_start_two_128_step_ups_pass", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{5888, 636}, {6016, 530}, {6016, 552}, {6016, 574}, {6016, 596}, {6144, 490},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != 128 {
			t.Fatalf("expected pass for warm implicit step-ups, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
	})

	t.Run("warm_start_growth_only_on_final_turn_passes", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{5888, 636}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {6016, 618},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass {
			t.Fatalf("expected pass when warm implicit cache crosses 128-token boundary on final turn, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("final_turn_single_block_128_jitter_passes", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {5760, 874},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != -128 {
			t.Fatalf("expected pass on single-block -128 implicit jitter, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
		if !strings.Contains(r.Reason, "128 token") {
			t.Fatalf("expected 128-token jitter reason, got %q", r.Reason)
		}
	})

	t.Run("oscillating_codex_chain_ending_in_single_block_jitter_passes", func(t *testing.T) {
		// Real official Responses implicit-cache shape: peak 5888, last 5760 (97.83% retained).
		m := makeImplicit([][2]int{
			{0, 6337}, {5888, 471}, {5632, 749}, {5760, 643}, {5888, 537}, {5760, 687},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != -128 {
			t.Fatalf("expected pass on oscillating implicit chain ending in -128, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
	})

	t.Run("negative_two_block_256_drop_still_fails", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {5632, 1002},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("expected mismatch on -256 two-block cache drop, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_cumulative_multi_turn_bleed_fails", func(t *testing.T) {
		// -128 every turn bleeds 512 tokens below peak 5888 -> must fail.
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5760, 808}, {5632, 958}, {5504, 1108}, {5376, 1258},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("expected mismatch on cumulative multi-turn bleed, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_small_prompt_low_retention_128_drop_fails", func(t *testing.T) {
		// 1024 -> 896 is -128 but only 87.5% retained (<90%) -> must fail.
		m := makeImplicit([][2]int{
			{0, 1200}, {1024, 200}, {1024, 222}, {1024, 244}, {1024, 266}, {896, 416},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("expected mismatch on <90%% retention drop, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_messages_protocol_128_drop_still_fails", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {5760, 874},
		})
		for i := range m {
			m[i].Protocol = "messages"
		}
		r := FromMetrics(m, "prefix", "messages", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("expected mismatch on messages protocol -128 drop, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_fabricated_read_exceeding_prior_total_fails", func(t *testing.T) {
		m := makeImplicit([][2]int{
			{0, 6524}, {5888, 658}, {5888, 680}, {5888, 702}, {5888, 724}, {7000, 100},
		})
		r := FromMetrics(m, "prefix", "responses", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("expected mismatch when read exceeds prior total, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_explicit_write_chain_overread_still_fails", func(t *testing.T) {
		m := []gateway.Metrics{
			cacheMetric(0, 4600, 8, 1),
			cacheMetric(4600, 100, 500, 1),
			cacheMetric(4900, 0, 200, 1), // delta = +200 > 64 despite explicit write chain
		}
		r := FromMetrics(m, "prefix", "messages", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("explicit write chain with +200 overread must still mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})
}

func TestPromptCacheMissBlockAlignedChain(t *testing.T) {
	makeMissChain := func(pairs [][2]int) []gateway.Metrics {
		out := make([]gateway.Metrics, len(pairs))
		for i, p := range pairs {
			// p = {prompt_cache_hit_tokens, prompt_cache_miss_tokens}
			out[i] = gateway.Metrics{
				Protocol:                "chat",
				UsagePresent:            true,
				CacheReadReported:       true,
				CacheWriteReported:      true,
				PromptCacheMissReported: true,
				CacheRead:               p[0],
				CacheCreation5m:         p[1],
				InputTokens:             0,
				OutputTokens:            32,
				OutputReported:          true,
			}
		}
		return out
	}

	t.Run("official_deepseek_warm_256_block_step_passes", func(t *testing.T) {
		// Real official DeepSeek V4.1-Flash-1214 shape (256-token KV page step on turn 3, delta=-101 on turn 6).
		m := makeMissChain([][2]int{
			{1681, 253}, {1681, 279}, {1937, 49}, {1937, 75}, {1937, 101}, {1937, 127},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != -101 {
			t.Fatalf("expected pass for official DeepSeek 256-block cache, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
		for _, tr := range r.Transitions {
			if tr.Pass == nil || !*tr.Pass {
				t.Fatalf("expected all transitions passing on official 256-block chain, got %+v", tr)
			}
		}
	})

	t.Run("official_deepseek_cold_128_block_step_passes", func(t *testing.T) {
		// Real official DeepSeek V4.1-Flash-1214 shape (cold start -> 1792 -> +128 step to 1920, delta=-118).
		m := makeMissChain([][2]int{
			{0, 1934}, {1792, 168}, {1792, 194}, {1792, 220}, {1792, 246}, {1920, 144},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != -118 {
			t.Fatalf("expected pass for official DeepSeek 128-block cache, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
	})

	t.Run("official_deepseek_cold_256_final_step_passes", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1935}, {1757, 204}, {1757, 230}, {1757, 256}, {1757, 282}, {2013, 52},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass || r.Delta != -26 {
			t.Fatalf("expected pass for official DeepSeek final-turn 256-block step, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
	})

	t.Run("negative_mid_chain_partial_drop_fails", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1934}, {1792, 168}, {1024, 962}, {1792, 220}, {1792, 246}, {1920, 144},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("mid-chain partial drop must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_mid_chain_eviction_to_zero_fails", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1934}, {1792, 168}, {0, 1986}, {1792, 220}, {1792, 246}, {1920, 144},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("mid-chain zero eviction must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_final_turn_drop_fails", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1934}, {1792, 168}, {1920, 66}, {1920, 92}, {1920, 118}, {1792, 272},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("final turn drop 1920->1792 must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_shared_system_only_large_miss_fails", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1934}, {1024, 936}, {1024, 962}, {1024, 988}, {1024, 1014}, {1024, 1040},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("large uncached gap (-1014) must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_fabricated_overread_fails", func(t *testing.T) {
		m := makeMissChain([][2]int{
			{0, 1934}, {1792, 168}, {1792, 194}, {1792, 220}, {1792, 246}, {2200, 0},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("fabricated read above prior total must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("official_deepseek_512_l2_page_floor_passes", func(t *testing.T) {
		// DeepSeek shared 3FS L2 cache serves 512-token pages: 2000 -> 1536 (delta=-464)
		// and 2026 -> 1536 (delta=-490) are exact 512-token page floors before crossing 2048.
		m := makeMissChain([][2]int{
			{0, 2000}, {1536, 490}, {1536, 516}, {2048, 30}, {2048, 56}, {2048, 82},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "pass" || r.Pass == nil || !*r.Pass {
			t.Fatalf("expected pass for official 512-token L2 page-floor chain, got status=%s pass=%v delta=%d reason=%s", r.Status, r.Pass, r.Delta, r.Reason)
		}
		for _, tr := range r.Transitions {
			if tr.Pass == nil || !*tr.Pass {
				t.Fatalf("expected all transitions passing on 512-token page-floor chain, got %+v", tr)
			}
		}
	})

	t.Run("negative_512_page_below_floor_still_fails", func(t *testing.T) {
		// 1024 on expected 2000 is below floor(2000/512)*512=1536 and must still mismatch.
		m := makeMissChain([][2]int{
			{0, 2000}, {1024, 1002}, {1536, 516}, {2048, 30}, {2048, 56}, {2048, 82},
		})
		r := FromMetrics(m, "prefix", "chat", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("below-floor 512-token read (1024 vs floor 1536) must mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})

	t.Run("negative_explicit_anthropic_write_stale_prefix_still_fails", func(t *testing.T) {
		// Explicit cache_creation_input_tokens (PromptCacheMissReported=false) with -101/-172 delta must STILL fail.
		m := []gateway.Metrics{
			cacheMetric(0, 4244, 4, 1),
			cacheMetric(4244, 43, 4, 1),
			cacheMetric(4287, 43, 4, 1),
			cacheMetric(4244, 129, 4, 1),
			cacheMetric(4244, 172, 4, 1),
			cacheMetric(4244, 215, 4, 1),
		}
		r := FromMetrics(m, "prefix", "messages", false)
		if r.Status != "mismatch" || r.Pass == nil || *r.Pass {
			t.Fatalf("explicit Anthropic stale-prefix chain must still mismatch, got status=%s pass=%v reason=%s", r.Status, r.Pass, r.Reason)
		}
	})
}

func TestPrefixSentencesClearsGemini3PointReleaseMinimum(t *testing.T) {
	for _, m := range []string{"gemini-3.8-flash", "gemini-3.7-flash", "gemini-3.5-flash", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite", "gemini-3.1-pro-preview", "google/gemini-3.5-flash", "[ent-0.1]gemini-3.1-pro-preview"} {
		n := prefixSentences(m)
		if n < 520 || n > 540 {
			t.Errorf("prefixSentences(%q) = %d, want 520..540", m, n)
		}
		if text := cacheSystemText(n); len(text) < 29000 {
			t.Errorf("cacheSystemText(%d) len = %d, want >= 29000 for 6144-min model %q", n, len(text), m)
		}
	}
	for _, m := range []string{"gemini-3-flash-preview", "gemini-4-carbon", "gpt-6-sol"} {
		if n := prefixSentences(m); n != 170 {
			t.Errorf("prefixSentences(%q) = %d, want 170", m, n)
		}
	}
}
