package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestUsageTrackerConcurrentAndNilSafe(t *testing.T) {
	var nilTracker *UsageTracker
	nilTracker.Record(10, 20, 30, 40)
	if snap := nilTracker.Snapshot(); snap.TotalTokens != 0 || snap.Requests != 0 {
		t.Fatalf("nil tracker snapshot = %+v, want zero", snap)
	}

	u := &UsageTracker{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u.Record(100, 25, 50, 10)
			u.Record(-5, -1, 0, 0)
		}()
	}
	wg.Wait()

	snap := u.Snapshot()
	if snap.InputTokens != 800 || snap.OutputTokens != 200 || snap.CacheReadTokens != 400 || snap.CacheWriteTokens != 80 {
		t.Fatalf("unexpected breakdown: %+v", snap)
	}
	if snap.TotalTokens != 1480 {
		t.Fatalf("TotalTokens = %d, want 1480", snap.TotalTokens)
	}
	if snap.Requests != 16 {
		t.Fatalf("Requests = %d, want 16", snap.Requests)
	}
}

func TestClientUsageTracksAllProtocolsWithoutDoubleCountingCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/messages":
			if r.Header.Get("anthropic-beta") == "strict-probe" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"bad field"}}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"id":"msg_1",
				"content":[{"type":"text","text":"OK"}],
				"stop_reason":"end_turn",
				"usage":{
					"input_tokens":120,
					"output_tokens":30,
					"cache_read_input_tokens":500,
					"cache_creation_input_tokens":200,
					"cache_creation":{"ephemeral_5m_input_tokens":150,"ephemeral_1h_input_tokens":50}
				}
			}`))
		case "/v1/chat/completions":
			// OpenAI-compatible prompt_tokens (400) already includes cached_tokens (250).
			_, _ = w.Write([]byte(`{
				"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],
				"usage":{
					"prompt_tokens":400,
					"completion_tokens":45,
					"prompt_tokens_details":{"cached_tokens":250}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tracker := &UsageTracker{}
	c := Client{BaseURL: srv.URL, Key: "sk-test", NoRetry: true, HTTP: srv.Client(), Usage: tracker}

	if _, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-sonnet-5", Prompt: "hi", MaxTokens: 16}); err != nil {
		t.Fatalf("CallMessages claude: %v", err)
	}
	if _, err := c.CallMessages(context.Background(), CallRequest{Model: "deepseek-chat", Prompt: "hi", MaxTokens: 16}); err != nil {
		t.Fatalf("CallMessages compatible: %v", err)
	}
	if _, err := c.PostMessagesRaw(context.Background(), map[string]any{"model": "claude-sonnet-5", "max_tokens": 16, "messages": []any{}}, "", 5); err != nil {
		t.Fatalf("PostMessagesRaw: %v", err)
	}
	if _, err := c.strictPostPath(context.Background(), "/messages", map[string]any{"model": "claude-sonnet-5"}, "strict-probe", 5); err != nil {
		t.Fatalf("strictPostPath 400: %v", err)
	}
	if _, err := c.strictPostPath(context.Background(), "/messages", map[string]any{"model": "claude-sonnet-5"}, "", 5); err != nil {
		t.Fatalf("strictPostPath 200: %v", err)
	}

	snap := tracker.Snapshot()
	// 3x claude messages (each: in=120, out=30, cr=500, cw=200 -> 850)
	// + 1x compatible chat (prompt=400 incl cached=250 -> in=150, out=45, cr=250, cw=0 -> 445)
	// + 1x strict 400 (0 tokens, +1 request)
	wantIn := 120*3 + 150
	wantOut := 30*3 + 45
	wantCR := 500*3 + 250
	wantCW := 200 * 3
	wantTotal := wantIn + wantOut + wantCR + wantCW
	if snap.InputTokens != wantIn || snap.OutputTokens != wantOut || snap.CacheReadTokens != wantCR || snap.CacheWriteTokens != wantCW || snap.TotalTokens != wantTotal || snap.Requests != 5 {
		t.Fatalf("snapshot = %+v, want in=%d out=%d cr=%d cw=%d total=%d req=5", snap, wantIn, wantOut, wantCR, wantCW, wantTotal)
	}
}

func TestUsageTrackerDeepSeekPromptCacheMissCountsAsInputNotCacheWrite(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if stream, _ := reqBody["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":200,\"completion_tokens\":10,\"prompt_cache_hit_tokens\":50,\"prompt_cache_miss_tokens\":150}}\n\ndata: [DONE]\n\n"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],
				"usage":{
					"prompt_tokens":300,
					"completion_tokens":20,
					"prompt_cache_hit_tokens":120,
					"prompt_cache_miss_tokens":180
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tracker := &UsageTracker{}
	c := Client{BaseURL: srv.URL, Key: "sk-test", NoRetry: true, HTTP: srv.Client(), Usage: tracker}

	m, err := c.CallMessages(context.Background(), CallRequest{Model: "deepseek-chat", Prompt: "hi", MaxTokens: 16})
	if err != nil {
		t.Fatalf("CallMessages deepseek: %v", err)
	}
	// Preserve Metrics write-chain invariant for cachecheck & inject (Input + Write == miss).
	if m.InputTokens != 0 || m.CacheRead != 120 || m.CacheCreation5m != 180 || !m.CacheWriteReported {
		t.Fatalf("unexpected Metrics for deepseek: in=%d read=%d write=%d writeRep=%v", m.InputTokens, m.CacheRead, m.CacheCreation5m, m.CacheWriteReported)
	}

	// Verify PostChatRaw JSON and SSE paths both record uncached miss under InputTokens, not CacheWriteTokens.
	if _, err := c.PostChatRaw(context.Background(), "/chat/completions", map[string]any{"model": "deepseek-chat", "messages": []any{}}, 5); err != nil {
		t.Fatalf("PostChatRaw JSON deepseek: %v", err)
	}
	if _, err := c.PostChatRaw(context.Background(), "/chat/completions", map[string]any{"model": "deepseek-chat", "stream": true, "messages": []any{}}, 5); err != nil {
		t.Fatalf("PostChatRaw SSE deepseek: %v", err)
	}

	snap := tracker.Snapshot()
	// 2x JSON (in=180, out=20, cr=120, cw=0) + 1x SSE (in=150, out=10, cr=50, cw=0)
	if snap.InputTokens != 510 || snap.OutputTokens != 50 || snap.CacheReadTokens != 290 || snap.CacheWriteTokens != 0 || snap.TotalTokens != 850 || snap.Requests != 3 {
		t.Fatalf("deepseek usage snapshot = %+v, want in=510 out=50 cr=290 cw=0 total=850 req=3", snap)
	}
}
