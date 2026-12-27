package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutoTool400FallsBackToChat(t *testing.T) {
	var messages, chat int
	var chatChoice bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/messages":
			messages++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"tools are not supported on messages"}}`))
		case "/v1/chat/completions":
			chat++
			_, chatChoice = body["tool_choice"]
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": map[string]any{"nonce": "n", "sum": 42}}}}}, "finish_reason": "tool_calls"}}})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-opus-5", Tools: []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}}, ForceTool: "audit_echo"})
	if err != nil || m.Err != "" || m.Protocol != "chat" || len(m.ToolCalls) != 1 || messages != 2 || chat != 1 || chatChoice {
		t.Fatalf("m=%+v err=%v messages=%d chat=%d chatChoice=%v", m, err, messages, chat, chatChoice)
	}
}

func TestForcedTool400StaysOnMessagesInAutoMode(t *testing.T) {
	var messages, chat int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/messages":
			messages++
			w.Header().Set("Content-Type", "application/json")
			if _, forced := body["tool_choice"]; forced {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Forced tool use is not supported on this model"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "audit_echo", "input": map[string]any{"nonce": "n", "sum": 42}}},
				"stop_reason": "tool_use",
				"usage":       map[string]int{"input_tokens": 10, "output_tokens": 5},
			})
		case "/v1/chat/completions":
			chat++
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-opus-5-5", Tools: []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}}, ForceTool: "audit_echo"})
	if err != nil || m.Err != "" || m.Protocol != "messages" || len(m.ToolCalls) != 1 || messages != 2 || chat != 0 {
		t.Fatalf("m=%+v err=%v messages=%d chat=%d", m, err, messages, chat)
	}
}

func TestChatTool400DropsForcedChoiceInsteadOfRepeatingIt(t *testing.T) {
	var choices []any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if choice, ok := body["tool_choice"]; ok {
			choices = append(choices, choice)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"tool_choice unsupported"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "no tool"}, "finish_reason": "stop"}}})
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, Mode: "chat", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{Model: "fixture", Tools: []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}}, ForceTool: "audit_echo"})
	if err != nil || m.Err != "" || m.Attempts != 2 || len(choices) != 1 {
		t.Fatalf("m=%+v err=%v choices=%d", m, err, len(choices))
	}
}

func TestForcedToolChoiceParameterErrorsDoNotRepeatAcrossProtocols(t *testing.T) {
	for _, tc := range []struct {
		name, mode, path string
		status           int
	}{
		{name: "chat-422", mode: "chat", path: "/v1/chat/completions", status: http.StatusUnprocessableEntity},
		{name: "anthropic-400", mode: "anthropic", path: "/v1/messages", status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var forced int
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Fatalf("path=%s want %s", r.URL.Path, tc.path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				if _, ok := body["tool_choice"]; ok {
					forced++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"tool_choice unsupported"}}`))
					return
				}
				if tc.mode == "anthropic" {
					_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
			}))
			defer s.Close()
			c := Client{BaseURL: s.URL, Mode: tc.mode, RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{Model: "fixture", Tools: []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}}, ForceTool: "audit_echo"})
			if err != nil || m.Err != "" || m.Attempts != 2 || forced != 1 || m.Answer != "ok" {
				t.Fatalf("m=%+v err=%v forced=%d", m, err, forced)
			}
		})
	}
}

func TestResponses404FallbackUsesSameRetryBudget(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/v1/responses" {
			w.WriteHeader(404)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Error(r.URL.Path)
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"fallback"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":1}}`))
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, RetryDelay: time.Millisecond}
	m, e := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6-sol", Prompt: "x"})
	if e != nil || m.Err != "" || m.Answer != "fallback" || m.Attempts != 2 || calls.Load() != 2 {
		t.Fatal(m, e, calls.Load())
	}
}
func TestResponsesAndChatStreaming(t *testing.T) {
	for _, c := range []struct{ protocol, body, answer string }{{"responses", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n", "hi"}, {"chat", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n", "hi"}} {
		t.Run(c.protocol, func(t *testing.T) {
			var m Metrics
			if e := parseCompatibleStream(bytes.NewBufferString(c.body), c.protocol, &m); e != nil || m.Answer != c.answer || m.InputTokens != 10 || !m.StreamComplete {
				t.Fatal(m, e)
			}
			var bad Metrics
			if e := parseCompatibleStream(strings.NewReader("data: {}\n\n"), c.protocol, &bad); e == nil {
				t.Fatal("truncated stream accepted")
			}
		})
	}
}

func TestAnthropicAdaptiveThinking400RetriesWithoutThinking(t *testing.T) {
	var thinkingTypes []string
	var maxTokensSeen []float64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if th, ok := body["thinking"].(map[string]any); ok {
			typ, _ := th["type"].(string)
			thinkingTypes = append(thinkingTypes, typ)
			mt, _ := body["max_tokens"].(float64)
			maxTokensSeen = append(maxTokensSeen, mt)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"adaptive thinking is not supported on this model"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}, "usage": map[string]any{"input_tokens": 3, "output_tokens": 1}})
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, Mode: "anthropic", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-opus-4-5", MaxTokens: 64, Thinking: &ThinkingConfig{Type: "adaptive", Display: "summarized"}})
	if err != nil || m.Err != "" || len(thinkingTypes) != 2 || thinkingTypes[0] != "adaptive" || thinkingTypes[1] != "enabled" || maxTokensSeen[1] < 2048 || m.Attempts != 3 || m.Answer != "ok" {
		t.Fatalf("m=%+v err=%v types=%v maxTokens=%v", m, err, thinkingTypes, maxTokensSeen)
	}
}

func TestAnthropicAdaptiveThinking400FallsBackToEnabledOnLegacy45(t *testing.T) {
	var betas []string
	var budgets []float64
	var maxTokens []float64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		betas = append(betas, r.Header.Get("anthropic-beta"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		th, _ := body["thinking"].(map[string]any)
		mt, _ := body["max_tokens"].(float64)
		maxTokens = append(maxTokens, mt)
		if th != nil && th["type"] == "adaptive" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"adaptive thinking is not supported on claude-opus-4-5"}}`))
			return
		}
		b, _ := th["budget_tokens"].(float64)
		budgets = append(budgets, b)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}, "usage": map[string]any{"input_tokens": 3, "output_tokens": 1}})
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, Mode: "anthropic", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{
		Model: "claude-opus-4-5", MaxTokens: 256,
		PriorUser: "q", PriorThinking: "t", PriorSignature: "sig",
		Prompt:   "ok",
		Thinking: &ThinkingConfig{Type: "adaptive"},
	})
	if err != nil || m.Err != "" || m.Attempts != 2 || m.Answer != "ok" {
		t.Fatalf("m=%+v err=%v", m, err)
	}
	if len(budgets) != 1 || budgets[0] != 1024 || len(maxTokens) != 2 || maxTokens[1] != 2048 {
		t.Fatalf("budgets=%v maxTokens=%v", budgets, maxTokens)
	}
	if betas[0] != "" || betas[1] != "interleaved-thinking-2025-05-14" {
		t.Fatalf("betas=%v, want [\"\" \"interleaved-thinking-2025-05-14\"]", betas)
	}
}

func TestAutoWebSearchEffort400StaysOnMessages(t *testing.T) {
	for _, defaultEffort := range []string{"high", "medium"} {
		t.Run("default_"+defaultEffort, func(t *testing.T) {
			var messages, chat int
			var sawEffort []bool
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch r.URL.Path {
				case "/v1/messages":
					messages++
					_, hasOC := body["output_config"]
					sawEffort = append(sawEffort, hasOC)
					w.Header().Set("Content-Type", "application/json")
					if hasOC {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"This model does not support the effort parameter."}}`))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"content": []any{
							map[string]any{"type": "server_tool_use", "id": "srvtoolu_1", "name": "web_search", "input": map[string]any{"query": "golang releases"}},
							map[string]any{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []any{map[string]any{"type": "web_search_result", "url": "https://github.com/golang/go/releases", "title": "Go Releases"}}},
							map[string]any{"type": "text", "text": "Latest Go release found."},
						},
						"stop_reason": "end_turn",
						"usage":       map[string]int{"input_tokens": 20, "output_tokens": 10},
					})
				case "/v1/chat/completions":
					chat++
					w.WriteHeader(http.StatusNotFound)
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
			}))
			defer s.Close()

			c := Client{BaseURL: s.URL, Mode: "auto", DefaultEffort: defaultEffort, RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{
				Model:     "claude-haiku-4-5-20251001",
				Prompt:    "Use web search to find the latest Go release.",
				WebSearch: true,
				MaxTokens: 1024,
			})
			if err != nil || m.Err != "" || m.Protocol != "messages" || !m.WebSearchCompleted || len(m.SearchURLs) != 1 {
				t.Fatalf("m=%+v err=%v", m, err)
			}
			if messages != 2 || chat != 0 || m.Attempts != 2 || !m.EffortFallback || m.Effort != "" {
				t.Fatalf("messages=%d chat=%d m=%+v", messages, chat, m)
			}
			if len(sawEffort) != 2 || !sawEffort[0] || sawEffort[1] {
				t.Fatalf("sawEffort=%v, want [true false]", sawEffort)
			}
		})
	}
}

func TestAutoForcedToolEffort400DropsEffortFirstAndKeepsForceTool(t *testing.T) {
	var messages, chat int
	var sawChoice, sawEffort []bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/messages":
			messages++
			_, hasChoice := body["tool_choice"]
			_, hasOC := body["output_config"]
			sawChoice = append(sawChoice, hasChoice)
			sawEffort = append(sawEffort, hasOC)
			w.Header().Set("Content-Type", "application/json")
			if hasOC {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"This model does not support the effort parameter."}}`))
				return
			}
			if !hasChoice {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"expected tool_choice to remain intact"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "audit_echo", "input": map[string]any{"nonce": "n", "sum": 42}}},
				"stop_reason": "tool_use",
				"usage":       map[string]int{"input_tokens": 10, "output_tokens": 5},
			})
		case "/v1/chat/completions":
			chat++
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()

	c := Client{BaseURL: s.URL, Mode: "auto", DefaultEffort: "high", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{
		Model:     "claude-haiku-4-5-20251001",
		Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
		ForceTool: "audit_echo",
	})
	if err != nil || m.Err != "" || m.Protocol != "messages" || len(m.ToolCalls) != 1 || messages != 2 || chat != 0 || !m.EffortFallback || m.Effort != "" {
		t.Fatalf("m=%+v err=%v messages=%d chat=%d", m, err, messages, chat)
	}
	if len(sawChoice) != 2 || !sawChoice[0] || !sawChoice[1] || !sawEffort[0] || sawEffort[1] {
		t.Fatalf("sawChoice=%v sawEffort=%v, want choice=[true true] effort=[true false]", sawChoice, sawEffort)
	}
}

func TestAutoTool400WithDefaultEffortFallsBackToChatWithinBudget(t *testing.T) {
	for _, rejectChatEffort := range []bool{false, true} {
		name := "chat_accepts_effort"
		if rejectChatEffort {
			name = "chat_also_rejects_effort"
		}
		t.Run(name, func(t *testing.T) {
			var messages, chat int
			var chatChoice bool
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch r.URL.Path {
				case "/v1/messages":
					messages++
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"tools are not supported on messages"}}`))
				case "/v1/chat/completions":
					chat++
					_, chatChoice = body["tool_choice"]
					w.Header().Set("Content-Type", "application/json")
					if rejectChatEffort && body["reasoning_effort"] != nil {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"reasoning_effort is not supported"}}`))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []any{map[string]any{
							"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": map[string]any{"nonce": "n", "sum": 42}}}}},
							"finish_reason": "tool_calls",
						}},
					})
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
			}))
			defer s.Close()

			c := Client{BaseURL: s.URL, Mode: "auto", DefaultEffort: "high", RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{
				Model:     "claude-opus-5",
				Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
				ForceTool: "audit_echo",
			})
			wantChat := 1
			if rejectChatEffort {
				wantChat = 2
			}
			if err != nil || m.Err != "" || m.Protocol != "chat" || len(m.ToolCalls) != 1 || messages != 2 || chat != wantChat || chatChoice {
				t.Fatalf("m=%+v err=%v messages=%d chat=%d chatChoice=%v", m, err, messages, chat, chatChoice)
			}
		})
	}
}

func TestAutoAdaptiveThinking400WithToolsOrWebSearchStaysOnMessages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		webSearch     bool
		tools         []ToolDefinition
		forceTool     string
		rejectEnabled bool
		wantAttempts  int
		wantTypes     []string
	}{
		{
			name:          "web_search_falls_back_to_enabled",
			webSearch:     true,
			rejectEnabled: false,
			wantAttempts:  2,
			wantTypes:     []string{"adaptive", "enabled"},
		},
		{
			name:          "tools_falls_back_to_enabled_then_nil",
			tools:         []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			forceTool:     "audit_echo",
			rejectEnabled: true,
			wantAttempts:  3,
			wantTypes:     []string{"adaptive", "enabled", ""},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chat int
			var seenTypes []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if r.URL.Path == "/v1/chat/completions" {
					chat++
					w.WriteHeader(http.StatusNotFound)
					return
				}
				typ := ""
				if th, ok := body["thinking"].(map[string]any); ok {
					typ, _ = th["type"].(string)
				}
				seenTypes = append(seenTypes, typ)
				w.Header().Set("Content-Type", "application/json")
				if typ == "adaptive" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"'claude-haiku-4-5-20251001' does not support adaptive thinking."}}`))
					return
				}
				if typ == "enabled" && tc.rejectEnabled {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Thinking may not be enabled when tool_choice forces tool use."}}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content":     []any{map[string]any{"type": "text", "text": "ok"}},
					"stop_reason": "end_turn",
					"usage":       map[string]int{"input_tokens": 5, "output_tokens": 2},
				})
			}))
			defer s.Close()

			c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{
				Model:     "claude-haiku-4-5-20251001",
				MaxTokens: 256,
				WebSearch: tc.webSearch,
				Tools:     tc.tools,
				ForceTool: tc.forceTool,
				Thinking:  &ThinkingConfig{Type: "adaptive"},
			})
			if err != nil || m.Err != "" || m.Protocol != "messages" || chat != 0 || m.Attempts != tc.wantAttempts {
				t.Fatalf("m=%+v err=%v chat=%d seenTypes=%v", m, err, chat, seenTypes)
			}
			if len(seenTypes) != len(tc.wantTypes) {
				t.Fatalf("seenTypes=%v want %v", seenTypes, tc.wantTypes)
			}
			for i := range seenTypes {
				if seenTypes[i] != tc.wantTypes[i] {
					t.Fatalf("seenTypes=%v want %v", seenTypes, tc.wantTypes)
				}
			}
		})
	}
}

func TestAutoPromptCacheKey400WithToolsStaysOnResponses(t *testing.T) {
	var responses, chat int
	var sawChoice []bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/responses":
			responses++
			_, hasChoice := body["tool_choice"]
			sawChoice = append(sawChoice, hasChoice)
			w.Header().Set("Content-Type", "application/json")
			if _, hasPCK := body["prompt_cache_key"]; hasPCK {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unknown parameter: 'prompt_cache_key'"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "completed",
				"output": []any{map[string]any{"type": "function_call", "call_id": "call_1", "name": "audit_echo", "arguments": `{"nonce":"n","sum":42}`}},
			})
		case "/v1/chat/completions":
			chat++
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()

	c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{
		Model:          "gpt-5",
		Tools:          []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
		ForceTool:      "audit_echo",
		PromptCacheKey: "probe-key",
	})
	if err != nil || m.Err != "" || m.Protocol != "responses" || len(m.ToolCalls) != 1 || responses != 2 || chat != 0 {
		t.Fatalf("m=%+v err=%v responses=%d chat=%d", m, err, responses, chat)
	}
	if len(sawChoice) != 2 || !sawChoice[0] || !sawChoice[1] {
		t.Fatalf("sawChoice=%v, want [true true]", sawChoice)
	}
}

func TestResponsesStreamRecoveryAndChatToolsReset(t *testing.T) {
	t.Run("chinese_stream_only_message", func(t *testing.T) {
		var responses, chat int
		var sawStreams []bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/v1/responses" {
				chat++
				w.WriteHeader(http.StatusNotFound)
				return
			}
			responses++
			streamed, _ := body["stream"].(bool)
			sawStreams = append(sawStreams, streamed)
			if !streamed {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"本站只支持流式请求，请在客户端开启流式输出（\"stream\": true）"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":8,\"output_tokens\":2}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "hi", MaxTokens: 32})
		if err != nil || m.Err != "" || m.Protocol != "responses" || m.Answer != "ok" || responses != 2 || chat != 0 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d sawStreams=%v", m, err, responses, chat, sawStreams)
		}
		if len(sawStreams) != 2 || sawStreams[0] || !sawStreams[1] {
			t.Fatalf("sawStreams=%v want [false true]", sawStreams)
		}
	})

	t.Run("redacted_400_web_search_stays_on_responses", func(t *testing.T) {
		var responses, chat int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/v1/responses" {
				chat++
				w.WriteHeader(http.StatusNotFound)
				return
			}
			responses++
			if streamed, _ := body["stream"].(bool); !streamed {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"query\":\"golang\"}},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\",\"annotations\":[{\"type\":\"url_citation\",\"url\":\"https://go.dev\"}]}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "search", WebSearch: true, MaxTokens: 64})
		if err != nil || m.Err != "" || m.Protocol != "responses" || !m.WebSearchCompleted || responses != 2 || chat != 0 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d", m, err, responses, chat)
		}
	})

	t.Run("responses_tools_stream_fallback_resets_chat_stream_false", func(t *testing.T) {
		var responses, chat int
		var chatStreamed bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch r.URL.Path {
			case "/v1/responses":
				responses++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"tools are not supported on responses"}}`))
			case "/v1/chat/completions":
				chat++
				chatStreamed, _ = body["stream"].(bool)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{
						"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{"nonce":"n","sum":42}`}}}},
						"finish_reason": "tool_calls",
					}},
				})
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.3-astra",
			Stream:    true,
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err != "" || m.Protocol != "chat" || len(m.ToolCalls) != 1 || chat != 1 || chatStreamed || responses != 2 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d chatStreamed=%v", m, err, responses, chat, chatStreamed)
		}
	})

	t.Run("responses_refusal_block_and_stream_failed_detail", func(t *testing.T) {
		var m Metrics
		body := "data: {\"type\":\"response.refusal.delta\",\"delta\":\"Sorry, I cannot assist.\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"refusal\",\"refusal\":\"Sorry, I cannot assist.\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"
		if err := parseCompatibleStream(bytes.NewBufferString(body), "responses", &m); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if m.StopReason != "refusal" || !strings.Contains(m.Answer, "Sorry, I cannot assist.") {
			t.Fatalf("refusal metrics = %+v", m)
		}

		var failed Metrics
		failedSSE := "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"violates usage policy\"}}}\n\n"
		err := parseCompatibleStream(bytes.NewBufferString(failedSSE), "responses", &failed)
		if err == nil || !strings.Contains(err.Error(), "invalid_prompt") {
			t.Fatalf("expected invalid_prompt detail, got err=%v", err)
		}
	})

	t.Run("responses_web_search_action_and_sse_events_preserve_urls_without_dup_tools", func(t *testing.T) {
		var m Metrics
		sse := strings.Join([]string{
			`data: {"type":"response.output_item.done","item":{"type":"web_search_call","status":"completed","action":{"type":"open_page","url":"https://github.com/golang/go/releases"}}}`,
			`data: {"type":"response.output_item.done","item":{"type":"web_search_call","status":"completed","action":{"type":"search","queries":["go release"],"sources":[{"type":"url","url":"https://go.dev/doc/devel/release"}]}}}`,
			`data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"x\":1}"}}`,
			`data: {"type":"response.output_text.annotation.added","annotation":{"type":"url_citation","url":"https://pkg.go.dev"}}`,
			`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"web_search_call","status":"completed"},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"x\":1}"},{"type":"message","content":[{"type":"output_text","text":"Go latest release"}]}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		}, "\n\n") + "\n\n"
		if err := parseCompatibleStream(bytes.NewBufferString(sse), "responses", &m); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !m.WebSearchCompleted {
			t.Fatal("expected WebSearchCompleted=true")
		}
		if len(m.SearchURLs) != 3 {
			t.Fatalf("SearchURLs = %v, want 3 deduplicated structured URLs", m.SearchURLs)
		}
		if len(m.ToolCalls) != 1 {
			t.Fatalf("ToolCalls = %+v, want exactly 1 (must not duplicate from output_item.done)", m.ToolCalls)
		}

		// Negative: in_progress web_search_call must not be treated as completed or trusted for URLs.
		var inProg Metrics
		inProgSSE := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"web_search_call","status":"in_progress","action":{"type":"open_page","url":"https://example.com"}}],"usage":{"input_tokens":10,"output_tokens":5}}}` + "\n\n"
		if err := parseCompatibleStream(bytes.NewBufferString(inProgSSE), "responses", &inProg); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if inProg.WebSearchCompleted || len(inProg.SearchURLs) != 0 {
			t.Fatalf("in_progress web_search_call should not pass: completed=%v urls=%v", inProg.WebSearchCompleted, inProg.SearchURLs)
		}
	})
}

func TestAdaptationExecutesAfterTransientRetriesExhausted(t *testing.T) {
	calls := 0
	var sawForced []bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, forced := body["tool_choice"]
		sawForced = append(sawForced, forced)
		w.Header().Set("Content-Type", "application/json")
		if calls <= 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"No available accounts"}}`))
			return
		}
		if forced {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"claude-opus-5-5 does not support forced tool_choice; use auto or none"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []any{map[string]any{"type": "tool_use", "id": "toolu_ok", "name": "audit_echo", "input": map[string]any{"nonce": "n", "sum": 42}}},
			"stop_reason": "tool_use",
			"usage":       map[string]int{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer s.Close()

	c := Client{BaseURL: s.URL, Mode: "anthropic", RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{
		Model:     "claude-opus-5.5",
		Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
		ForceTool: "audit_echo",
	})
	if err != nil || m.Err != "" || len(m.ToolCalls) != 1 || calls != 5 || m.Attempts != 5 {
		t.Fatalf("expected adapted request to run after 3 transient 503s: m=%+v err=%v calls=%d sawForced=%v", m, err, calls, sawForced)
	}
	if sawForced[4] {
		t.Fatalf("attempt 5 must omit tool_choice after adaptation: sawForced=%v", sawForced)
	}
}

func TestAdaptationAfterTransientRetriesStopsOnFurther503AndRespectsNoRetry(t *testing.T) {
	t.Run("bounded_when_adapted_attempt_also_503", func(t *testing.T) {
		calls := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, forced := body["tool_choice"]
			w.Header().Set("Content-Type", "application/json")
			if calls == 4 && forced {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"claude-opus-5-5 does not support forced tool_choice"}}`))
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "anthropic", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "claude-opus-5.5",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err == "" || calls != 5 || m.Attempts != 5 {
			t.Fatalf("expected single bounded adapted attempt after exhausted 503s: calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("no_retry_never_adapts", func(t *testing.T) {
		calls := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"claude-opus-5-5 does not support forced tool_choice"}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "anthropic", NoRetry: true, RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "claude-opus-5.5",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err == "" || calls != 1 || m.Attempts != 1 {
			t.Fatalf("NoRetry must stop after 1 call: calls=%d m=%+v err=%v", calls, m, err)
		}
	})
}

func TestClaudeRejectsForcedToolMatrix(t *testing.T) {
	yes := []string{
		"claude-opus-5-6",
		"claude-opus-5.6",
		"claude-opus-5-6-20261201",
		"claude-sonnet-5-6",
		"claude-sonnet-5.6",
		"claude-opus-5-5",
		"claude-opus-5.5",
		"claude-opus-5-5-20260701",
		"[pool]anthropic/claude-opus-5.5",
		"claude-sonnet-5-5",
		"claude-sonnet-5.5",
		"claude-fable-5-1",
		"claude-fable-5.1",
		"claude-fable-5-2",
		"claude-fable-5.2",
	}
	for _, mdl := range yes {
		if !ClaudeRejectsForcedTool(mdl) {
			t.Errorf("ClaudeRejectsForcedTool(%q) = false, want true", mdl)
		}
	}
	no := []string{
		"claude-haiku-5-5",
		"claude-haiku-5.5",
		"claude-opus-5",
		"claude-opus-5-20260701",
		"claude-sonnet-5",
		"claude-fable-5",
		"claude-opus-4-8",
		"claude-opus-4-7",
		"claude-opus-4-6",
		"claude-haiku-4-5-20251001",
		"claude-opus-5-50",
		"gpt-6.3-astra",
		"deepseek-v4.1-flash",
	}
	for _, mdl := range no {
		if ClaudeRejectsForcedTool(mdl) {
			t.Errorf("ClaudeRejectsForcedTool(%q) = true, want false", mdl)
		}
	}
}

func TestMessagesStreamPreservesSSEErrorDetail(t *testing.T) {
	var m Metrics
	sse := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"
	err := parseStream(strings.NewReader(sse), &m)
	if err == nil || !strings.Contains(err.Error(), "overloaded_error") || !strings.Contains(err.Error(), "Overloaded") {
		t.Fatalf("expected SSE error type and message preserved, got err=%v", err)
	}

	var bare Metrics
	err = parseStream(strings.NewReader("data: {\"type\":\"error\"}\n\n"), &bare)
	if err == nil || err.Error() != "upstream SSE error" {
		t.Fatalf("expected bare upstream SSE error fallback, got err=%v", err)
	}
}

func TestResponsesWebSearchRequestsActionSourcesIncludeAndFallsBackCleanly(t *testing.T) {
	t.Run("sends_include_only_for_web_search", func(t *testing.T) {
		var sawIncludes []any
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sawIncludes = append(sawIncludes, body["include"])
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"sources\":[{\"type\":\"url\",\"url\":\"https://go.dev/doc/devel/release\"}]}},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "openai", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "search", WebSearch: true, Stream: true, MaxTokens: 64})
		if err != nil || m.Err != "" || !m.WebSearchCompleted || len(m.SearchURLs) != 1 || m.Attempts != 1 {
			t.Fatalf("web search call failed: m=%+v err=%v", m, err)
		}
		_, err = c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "hi", Stream: true, MaxTokens: 32})
		if err != nil {
			t.Fatalf("plain call failed: %v", err)
		}
		if len(sawIncludes) != 2 {
			t.Fatalf("sawIncludes=%#v", sawIncludes)
		}
		inc, ok := sawIncludes[0].([]any)
		if !ok || len(inc) != 1 || inc[0] != "web_search_call.action.sources" {
			t.Fatalf("web search include = %#v, want [web_search_call.action.sources]", sawIncludes[0])
		}
		if sawIncludes[1] != nil {
			t.Fatalf("non-web-search call unexpectedly sent include = %#v", sawIncludes[1])
		}
	})

	t.Run("explicit_include_400_retries_on_responses_without_chat_downgrade", func(t *testing.T) {
		var responses, chat int
		var sawIncludeFlags []bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/v1/responses" {
				chat++
				w.WriteHeader(http.StatusNotFound)
				return
			}
			responses++
			_, hasInc := body["include"]
			sawIncludeFlags = append(sawIncludeFlags, hasInc)
			if hasInc {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Invalid value: 'web_search_call.action.sources' in include[0]"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"query\":\"golang\"}},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\",\"annotations\":[{\"type\":\"url_citation\",\"url\":\"https://go.dev\"}]}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "search", WebSearch: true, Stream: true, MaxTokens: 64})
		if err != nil || m.Err != "" || m.Protocol != "responses" || !m.WebSearchCompleted || len(m.SearchURLs) != 1 || responses != 2 || chat != 0 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d sawIncludeFlags=%v", m, err, responses, chat, sawIncludeFlags)
		}
		if len(sawIncludeFlags) != 2 || !sawIncludeFlags[0] || sawIncludeFlags[1] {
			t.Fatalf("sawIncludeFlags=%v want [true false]", sawIncludeFlags)
		}
	})

	t.Run("redacted_400_on_streaming_web_search_drops_include_before_chat", func(t *testing.T) {
		var responses, chat int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/v1/responses" {
				chat++
				w.WriteHeader(http.StatusNotFound)
				return
			}
			responses++
			if _, hasInc := body["include"]; hasInc {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"open_page\",\"url\":\"https://go.dev\"}},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "search", WebSearch: true, Stream: true, MaxTokens: 64})
		if err != nil || m.Err != "" || m.Protocol != "responses" || !m.WebSearchCompleted || len(m.SearchURLs) != 1 || responses != 2 || chat != 0 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d", m, err, responses, chat)
		}
	})

	t.Run("explicit_web_search_unsupported_does_not_waste_include_retry", func(t *testing.T) {
		var responses, chat int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/responses":
				responses++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Tool type 'web_search' is not supported"}}`))
			case "/v1/chat/completions":
				chat++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"no web"},"finish_reason":"stop"}]}`))
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "search", WebSearch: true, Stream: true, MaxTokens: 64})
		if err != nil || m.Err != "" || m.Protocol != "chat" || responses != 1 || chat != 1 {
			t.Fatalf("m=%+v err=%v responses=%d chat=%d", m, err, responses, chat)
		}
	})
}

func TestAllowAdaptationWithNoRetry(t *testing.T) {
	t.Run("stream_only_responses_redacted_400_adapts_once", func(t *testing.T) {
		calls := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] != true {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}],\"usage\":{\"input_tokens\":42,\"output_tokens\":2}}}\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "openai", NoRetry: true, AllowAdaptation: true, RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "hi", MaxTokens: 16, Stream: false, SuppressDefaultEffort: true})
		if err != nil || m.Err != "" || calls != 2 || m.Attempts != 2 || m.RawInputTokens != 42 || !m.UsagePresent {
			t.Fatalf("expected single stream adaptation: calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("requires_stream_chinese_accept_phrase_adapts_once", func(t *testing.T) {
		calls := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] != true {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"仅接受流式输出，请在客户端把 stream 设为 true 后再试。"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":64,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", NoRetry: true, AllowAdaptation: true, RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "deepseek-v4.1-flash", Prompt: "hi", MaxTokens: 16, Stream: false, SuppressDefaultEffort: true})
		if err != nil || m.Err != "" || calls != 2 || m.RawInputTokens != 64 || !m.UsagePresent {
			t.Fatalf("expected requiresStream adaptation: calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("transient_503_and_429_still_do_not_retry", func(t *testing.T) {
		for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
			}))
			c := Client{BaseURL: s.URL, Mode: "openai", NoRetry: true, AllowAdaptation: true, RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "hi", MaxTokens: 16, Stream: true, SuppressDefaultEffort: true})
			s.Close()
			if err != nil || m.Err == "" || calls != 1 || m.Attempts != 1 {
				t.Fatalf("status=%d must not retry transient errors: calls=%d m=%+v err=%v", status, calls, m, err)
			}
		}
	})

	t.Run("chat_max_tokens_unsupported_adapts_once_with_allow_adaptation", func(t *testing.T) {
		calls := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, hasLegacy := body["max_tokens"]; hasLegacy {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`))
				return
			}
			if got, _ := body["max_completion_tokens"].(float64); got != 16 {
				t.Fatalf("expected max_completion_tokens=16, got %#v", body["max_completion_tokens"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":19,"completion_tokens":2}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", NoRetry: true, AllowAdaptation: true, RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", Prompt: "hi", MaxTokens: 16, SuppressDefaultEffort: true})
		if err != nil || m.Err != "" || calls != 2 || m.Attempts != 2 || m.RawInputTokens != 19 || !m.UsagePresent {
			t.Fatalf("expected single max_completion_tokens adaptation: calls=%d m=%+v err=%v", calls, m, err)
		}
	})
}

func TestChatMaxTokensFallbackToMaxCompletionTokens(t *testing.T) {
	t.Run("chat_mode_switches_and_preserves_force_tool_and_effort", func(t *testing.T) {
		var calls int
		var sawLegacy, sawCompletion, sawToolChoice, sawEffort bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.URL.Path != "/v1/chat/completions" {
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_tokens"]; ok {
				sawLegacy = true
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`))
				return
			}
			if mt, _ := body["max_completion_tokens"].(float64); mt == 256 {
				sawCompletion = true
			}
			_, sawToolChoice = body["tool_choice"]
			sawEffort = body["reasoning_effort"] == "high"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{"ok":true}`}}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 21, "completion_tokens": 9},
			})
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "high", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.3-astra",
			MaxTokens: 256,
			Prompt:    "call tool",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err != "" || calls != 2 || !sawLegacy || !sawCompletion || !sawToolChoice || !sawEffort || len(m.ToolCalls) != 1 {
			t.Fatalf("calls=%d legacy=%v comp=%v tool=%v effort=%v m=%+v err=%v", calls, sawLegacy, sawCompletion, sawToolChoice, sawEffort, m, err)
		}
	})

	t.Run("auto_mode_responses_404_then_chat_max_completion_tokens", func(t *testing.T) {
		var responsesCalls, chatCalls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/responses" {
				responsesCalls++
				w.WriteHeader(http.StatusNotFound)
				return
			}
			chatCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_tokens"]; ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`))
				return
			}
			if _, ok := body["max_completion_tokens"]; !ok {
				t.Fatalf("expected max_completion_tokens on chat retry")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"42"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "auto", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", MaxTokens: 128, Prompt: "hi", SuppressDefaultEffort: true})
		if err != nil || m.Err != "" || responsesCalls != 1 || chatCalls != 2 || m.Protocol != "chat" || m.Answer != "42" {
			t.Fatalf("resp=%d chat=%d m=%+v err=%v", responsesCalls, chatCalls, m, err)
		}
	})

	t.Run("honest_chat_relay_keeps_max_tokens_single_call", func(t *testing.T) {
		var calls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_tokens"]; !ok {
				t.Fatalf("expected max_tokens on initial chat request")
			}
			if _, ok := body["max_completion_tokens"]; ok {
				t.Fatalf("unexpected max_completion_tokens on initial chat request")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":1}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", MaxTokens: 64, Prompt: "hi", SuppressDefaultEffort: true})
		if err != nil || m.Err != "" || calls != 1 || m.Answer != "ok" {
			t.Fatalf("calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("numeric_budget_cap_400_does_not_switch_to_max_completion_tokens", func(t *testing.T) {
		var calls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"max_tokens: 128000 exceeds model maximum 8192"}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "deepseek-v4.1-flash", MaxTokens: 128000, Prompt: "hi", SuppressDefaultEffort: true})
		if err != nil || m.Err == "" || calls != 1 {
			t.Fatalf("numeric cap error must not trigger max_completion_tokens retry: calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("stops_after_single_retry_if_max_completion_tokens_also_rejected", func(t *testing.T) {
		var calls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6.3-astra", MaxTokens: 64, Prompt: "hi", SuppressDefaultEffort: true})
		if err != nil || m.Err == "" || calls != 2 {
			t.Fatalf("expected exactly 2 calls without looping: calls=%d m=%+v err=%v", calls, m, err)
		}
	})
}

func TestChatToolsReasoningEffortNoneAdaptation(t *testing.T) {
	const officialErr = `{"error":{"type":"invalid_request_error","message":"Function tools with reasoning_effort are not supported for gpt-6.3-astra in /v1/chat/completions. To use function tools, use /v1/responses or set reasoning_effort to 'none'."}}`

	t.Run("chat_tools_adapts_to_reasoning_effort_none_preserving_force_tool", func(t *testing.T) {
		var calls int
		var efforts []any
		var sawToolChoiceOnRetry bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			efforts = append(efforts, body["reasoning_effort"])
			if body["reasoning_effort"] != "none" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(officialErr))
				return
			}
			_, sawToolChoiceOnRetry = body["tool_choice"]
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{"ok":true}`}}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 24, "completion_tokens": 11},
			})
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.3-astra",
			MaxTokens: 512,
			Prompt:    "call tool",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err != "" || calls != 2 || !sawToolChoiceOnRetry || m.Effort != "none" || !m.EffortFallback || len(m.ToolCalls) != 1 {
			t.Fatalf("calls=%d efforts=%v toolChoice=%v m=%+v err=%v", calls, efforts, sawToolChoiceOnRetry, m, err)
		}
		if efforts[0] != "medium" || efforts[1] != "none" {
			t.Fatalf("efforts = %#v, want [medium none]", efforts)
		}
	})

	t.Run("chains_max_completion_tokens_then_reasoning_effort_none", func(t *testing.T) {
		var calls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["max_tokens"]; ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`))
				return
			}
			if body["reasoning_effort"] != "none" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(officialErr))
				return
			}
			if _, ok := body["tool_choice"]; !ok {
				t.Fatalf("expected tool_choice preserved across max_completion_tokens + reasoning_effort=none adaptations")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{"ok":true}`}}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 20, "completion_tokens": 8},
			})
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.2-astra",
			MaxTokens: 512,
			Prompt:    "call tool",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err != "" || calls != 3 || m.Effort != "none" || !m.EffortFallback || len(m.ToolCalls) != 1 {
			t.Fatalf("calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("suppressed_default_effort_still_sets_none_when_required", func(t *testing.T) {
		var calls int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["reasoning_effort"] != "none" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(officialErr))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_3", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{}`}}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 18, "completion_tokens": 6},
			})
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:                 "gpt-6.3-astra",
			MaxTokens:             512,
			Prompt:                "call tool",
			SuppressDefaultEffort: true,
			Tools:                 []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
		})
		if err != nil || m.Err != "" || calls != 2 || m.Effort != "none" || !m.EffortFallback {
			t.Fatalf("calls=%d m=%+v err=%v", calls, m, err)
		}
	})

	t.Run("generic_effort_rejection_still_omits_reasoning_effort", func(t *testing.T) {
		var calls int
		var sawNone bool
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["reasoning_effort"] == "none" {
				sawNone = true
			}
			if _, ok := body["reasoning_effort"]; ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unrecognized request argument supplied: reasoning_effort"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"tool_calls": []any{map[string]any{"id": "call_4", "type": "function", "function": map[string]any{"name": "audit_echo", "arguments": `{}`}}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 16, "completion_tokens": 5},
			})
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.3-astra",
			MaxTokens: 512,
			Prompt:    "call tool",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
		})
		if err != nil || m.Err != "" || calls != 2 || sawNone || m.Effort != "" || !m.EffortFallback {
			t.Fatalf("generic rejection must omit reasoning_effort instead of sending none: calls=%d sawNone=%v m=%+v err=%v", calls, sawNone, m, err)
		}
	})

	t.Run("terminates_cleanly_if_none_is_also_rejected", func(t *testing.T) {
		var calls int
		var efforts []any
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			efforts = append(efforts, body["reasoning_effort"])
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(officialErr))
		}))
		defer s.Close()

		c := Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium", RetryDelay: time.Millisecond}
		m, err := c.CallMessages(context.Background(), CallRequest{
			Model:     "gpt-6.3-astra",
			MaxTokens: 512,
			Prompt:    "call tool",
			Tools:     []ToolDefinition{{Name: "audit_echo", Parameters: map[string]any{"type": "object"}}},
			ForceTool: "audit_echo",
		})
		if err != nil || m.Err == "" || calls != 4 {
			t.Fatalf("expected 4 bounded attempts (medium -> none -> omit -> drop ForceTool): calls=%d efforts=%v m=%+v err=%v", calls, efforts, m, err)
		}
		if efforts[0] != "medium" || efforts[1] != "none" || efforts[2] != nil || efforts[3] != nil {
			t.Fatalf("unexpected effort sequence: %#v", efforts)
		}
	})
}
