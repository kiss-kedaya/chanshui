package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func TestTokenizerAndIdentitySignalsRunCleanlyInFastAuditWithoutPartialOnSkip(t *testing.T) {
	s, _, _, _ := testSetup(t)

	// Simulate an upstream that answers Messages for Claude probes cleanly,
	// omits usage on tokenizer probes (must skip without failing task to partial),
	// and returns a clean Claude Opus 5.5 named 400 on between_tools/forced_tool.
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if _, hasThinking := body["thinking"]; hasThinking {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support between_tools"},
			})
			return
		}
		if tc, ok := body["tool_choice"].(map[string]any); ok && tc["type"] == "any" {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support forced tool_choice"},
			})
			return
		}
		// Standard Messages response without usage -> tokenizer skips cleanly,
		// output_cap accepts 10000000 as 5.x.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_test_1",
			"stop_reason": "end_turn",
			"content":     []any{map[string]any{"type": "text", "text": "OK"}},
		})
	}))
	defer up.Close()

	q := Request{
		BaseURL: up.URL,
		Key:     "test-key",
		Model:   "claude-opus-5-5",
		Timeout: 15,
	}
	task := &Task{
		ID:        "tok_id_e2e_test",
		Status:    "running",
		BaseURL:   q.BaseURL,
		Model:     q.Model,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Probes: []Probe{
			{ID: "tokenizer", Name: "分词器探测", Status: "queued"},
			{ID: "identity_signals", Name: "API 物理身份", Status: "queued"},
		},
		answers: map[string]QuestionResult{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	task.cancel = cancel
	defer cancel()

	selected := map[string]bool{"tokenizer": true, "identity_signals": true}
	s.run(ctx, task, q, selected)

	if task.Status != "done" {
		t.Fatalf("expected task status=done even when tokenizer skips due to missing usage, got %q (probes=%+v)", task.Status, task.Probes)
	}
	raw, err := json.Marshal(task.Verdict)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Tokenizer struct {
			Status string `json:"status"`
		} `json:"tokenizer"`
		IdentitySignals struct {
			Family     string `json:"family"`
			Status     string `json:"status"`
			NamedModel string `json:"named_model"`
		} `json:"identity_signals"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Tokenizer.Status != "skipped" {
		t.Fatalf("expected tokenizer status=skipped, got %+v (raw=%s)", parsed.Tokenizer, string(raw))
	}
	if parsed.IdentitySignals.Family != "claude" || parsed.IdentitySignals.Status != "consistent" || !strings.Contains(parsed.IdentitySignals.NamedModel, "claude-opus-5.5") {
		t.Fatalf("expected consistent claude identity_signals, got %+v", parsed.IdentitySignals)
	}
}

func TestTokenizerAdapterResponsesStreamAndAdaptation(t *testing.T) {
	t.Run("responses_defaults_to_stream_true_on_first_try", func(t *testing.T) {
		for _, mode := range []string{"openai", "auto"} {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/v1/responses" {
					t.Errorf("mode=%s unexpected path %s", mode, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["stream"] != true {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}],\"usage\":{\"input_tokens\":137,\"output_tokens\":2}}}\n\n"))
			}))
			ad := tokenizerAdapter{g: gateway.Client{BaseURL: srv.URL, Key: "k", Mode: mode, HTTP: srv.Client()}}
			rep, err := ad.ProbeTokenizerInput(context.Background(), "gpt-6.3-astra", "hello probe", 10)
			srv.Close()
			if err != nil || calls != 1 || !rep.HasUsage || rep.InputTokens != 137 {
				t.Fatalf("mode=%s want first-try stream success: calls=%d rep=%+v err=%v", mode, calls, rep, err)
			}
		}
	})

	t.Run("auto_responses_404_adapts_to_chat", func(t *testing.T) {
		var respCalls, chatCalls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/responses":
				respCalls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","message":"not found"}}`))
			case "/v1/chat/completions":
				chatCalls++
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":88,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ad := tokenizerAdapter{g: gateway.Client{BaseURL: srv.URL, Key: "k", Mode: "auto", HTTP: srv.Client()}}
		rep, err := ad.ProbeTokenizerInput(context.Background(), "gpt-6.3-astra", "hello probe", 10)
		if err != nil || respCalls != 1 || chatCalls != 1 || !rep.HasUsage || rep.InputTokens != 88 {
			t.Fatalf("want responses->chat adaptation: resp=%d chat=%d rep=%+v err=%v", respCalls, chatCalls, rep, err)
		}
	})

	t.Run("chat_defaults_non_stream_and_adapts_on_stream_only", func(t *testing.T) {
		var sawStreams []bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			isStream, _ := body["stream"].(bool)
			sawStreams = append(sawStreams, isStream)
			if !isStream {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"只接受流式输出，请设置 stream=true"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":64,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"))
		}))
		defer srv.Close()

		ad := tokenizerAdapter{g: gateway.Client{BaseURL: srv.URL, Key: "k", Mode: "auto", HTTP: srv.Client()}}
		rep, err := ad.ProbeTokenizerInput(context.Background(), "deepseek-v4.1-flash", "hello probe", 10)
		if err != nil || !rep.HasUsage || rep.InputTokens != 64 || len(sawStreams) != 2 || sawStreams[0] || !sawStreams[1] {
			t.Fatalf("want [false true] chat adaptation: saw=%v rep=%+v err=%v", sawStreams, rep, err)
		}
	})

	t.Run("messages_keeps_non_stream_and_sums_cache_tokens", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] == true {
				t.Errorf("messages probe must keep stream=false by default")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","stop_reason":"end_turn","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":12,"cache_creation_input_tokens":512,"cache_read_input_tokens":0,"output_tokens":2}}`))
		}))
		defer srv.Close()

		ad := tokenizerAdapter{g: gateway.Client{BaseURL: srv.URL, Key: "k", Mode: "anthropic", HTTP: srv.Client()}}
		rep, err := ad.ProbeTokenizerInput(context.Background(), "claude-opus-5-5", "hello probe", 10)
		if err != nil || calls != 1 || !rep.HasUsage || rep.InputTokens != 524 {
			t.Fatalf("want messages non-stream 524: calls=%d rep=%+v err=%v", calls, rep, err)
		}
	})

	t.Run("transient_503_remains_single_shot", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
		}))
		defer srv.Close()

		ad := tokenizerAdapter{g: gateway.Client{BaseURL: srv.URL, Key: "k", Mode: "openai", HTTP: srv.Client(), RetryDelay: time.Millisecond}}
		rep, err := ad.ProbeTokenizerInput(context.Background(), "gpt-6.3-astra", "hello probe", 10)
		if err == nil || calls != 1 || rep.Status != http.StatusServiceUnavailable {
			t.Fatalf("want single-shot 503 failure: calls=%d rep=%+v err=%v", calls, rep, err)
		}
	})
}
