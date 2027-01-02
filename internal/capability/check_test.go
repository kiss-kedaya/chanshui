package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var sumPairRe = regexp.MustCompile(`equal to (\d+)\+(\d+)`)

func extractToolNameAndArgs(t *testing.T, body map[string]any, mode string, requireForced bool) (string, string, int) {
	t.Helper()
	var prompt string
	if mode == "openai" {
		prompt = body["input"].([]any)[0].(map[string]any)["content"].(string)
	} else {
		prompt = body["messages"].([]any)[0].(map[string]any)["content"].(string)
	}
	tools, _ := body["tools"].([]any)
	if len(tools) != 1 || (requireForced && body["tool_choice"] == nil) {
		t.Fatalf("missing tool definition (requireForced=%v tool_choice=%#v): %#v", requireForced, body["tool_choice"], body["tools"])
	}
	toolObj, _ := tools[0].(map[string]any)
	var toolName string
	if fn, ok := toolObj["function"].(map[string]any); ok {
		toolName, _ = fn["name"].(string)
	} else {
		toolName, _ = toolObj["name"].(string)
	}
	if toolName == "" || toolName == "audit_echo" {
		t.Fatalf("expected randomized tool name (not static audit_echo), got %q", toolName)
	}
	start := strings.Index(prompt, "nonce ") + 6
	nonce := strings.Fields(prompt[start:])[0]
	match := sumPairRe.FindStringSubmatch(prompt)
	if len(match) != 3 {
		t.Fatalf("missing randomized a+b pair in prompt: %q", prompt)
	}
	a, _ := strconv.Atoi(match[1])
	b, _ := strconv.Atoi(match[2])
	if a < 11 || a > 49 || b < 11 || b > 49 {
		t.Fatalf("arithmetic operands out of 11..49 range: %d+%d", a, b)
	}
	return toolName, nonce, a + b
}

func TestStructuredToolProbeAcrossProtocols(t *testing.T) {
	for _, mode := range []string{"anthropic", "openai", "chat"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Fatal(e)
				}
				if respondToolRoundtrip(t, w, body, mode) {
					return
				}
				toolName, nonce, sum := extractToolNameAndArgs(t, body, mode, true)
				args := map[string]any{"nonce": nonce, "sum": sum}
				raw, _ := json.Marshal(args)
				var reply any
				switch mode {
				case "anthropic":
					reply = map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "call_test", "name": toolName, "input": args}}, "usage": map[string]int{"input_tokens": 10}}
				case "openai":
					reply = map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "call_id": "call_test", "name": toolName, "arguments": string(raw)}}}
				default:
					reply = map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "", "tool_calls": []any{map[string]any{"id": "call_test", "type": "function", "function": map[string]string{"name": toolName, "arguments": string(raw)}}}}, "finish_reason": "tool_calls"}}}
				}
				json.NewEncoder(w).Encode(reply)
			}))
			defer s.Close()
			r, e := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: mode}, "claude-opus-5", 10)
			if e != nil || r.Pass == nil || !*r.Pass {
				t.Fatal(r, e)
			}
		})
	}
}

func TestToolsRandomizesNameArithmeticAndConfirmPrefix(t *testing.T) {
	seenNames := map[string]bool{}
	seenTokens := map[string]bool{}
	for i := 0; i < 4; i++ {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Fatal(e)
			}
			if respondToolRoundtrip(t, w, body, "anthropic") {
				return
			}
			toolName, nonce, sum := extractToolNameAndArgs(t, body, "anthropic", true)
			seenNames[toolName] = true
			args := map[string]any{"nonce": nonce, "sum": sum}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]any{"type": "tool_use", "id": "call_test", "name": toolName, "input": args}},
				"usage":   map[string]int{"input_tokens": 10},
			})
		}))
		r, e := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "anthropic"}, "claude-opus-5", 10)
		s.Close()
		if e != nil || r.Pass == nil || !*r.Pass {
			t.Fatalf("run %d failed: r=%+v e=%v", i, r, e)
		}
		ev, _ := r.Evidence.(map[string]any)
		tok, _ := ev["confirmation_received"].(string)
		if strings.HasPrefix(tok, "tool-confirm-") || tok == "" {
			t.Fatalf("unexpected static confirmation token: %q", tok)
		}
		seenTokens[tok] = true
	}
	if len(seenNames) < 2 {
		t.Fatalf("expected distinct randomized tool names across runs, got %v", seenNames)
	}
	if len(seenTokens) < 4 {
		t.Fatalf("expected unique confirmation tokens across runs, got %v", seenTokens)
	}
}
func TestNetworkNeedsSearchEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		pass       bool
	}{{"claim", `{"content":[{"type":"text","text":"I searched online, https://example.com"}]}`, false}, {"evidence", `{"content":[{"type":"server_tool_use","id":"search_1","name":"web_search","input":{"query":"go releases"}},{"type":"web_search_tool_result","tool_use_id":"search_1","content":[{"type":"web_search_result","url":"https://github.com/golang/go/releases","title":"Go releases"}]}]}`, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
			defer s.Close()
			r, e := Web(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "anthropic"}, "claude-opus-5", 10)
			got := r.Pass != nil && *r.Pass
			if e != nil || got != tc.pass {
				t.Fatal(r, e)
			}
		})
	}
	r, e := Web(context.Background(), gateway.Client{Mode: "chat"}, "gpt-6-sol", 10)
	if e != nil || r.Status != "unknown" {
		t.Fatal(r, e)
	}
}

func TestResponsesWebEvidenceFromActionAndSSE(t *testing.T) {
	cases := []struct {
		name string
		sse  string
		pass bool
	}{
		{
			name: "open_page_action_url_without_annotations",
			sse:  "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"open_page\",\"url\":\"https://github.com/golang/go/releases\"}},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Latest Go release is go1.26.2\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":8}}}\n\n",
			pass: true,
		},
		{
			name: "search_action_sources_in_output_item_done",
			sse: "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"sources\":[{\"type\":\"url\",\"url\":\"https://go.dev/doc/devel/release\"}]}}}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\"},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Latest Go release\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":8}}}\n\n",
			pass: true,
		},
		{
			name: "empty_completed_web_search_call_still_unknown",
			sse:  "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\"},{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"See https://github.com/golang/go/releases\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":8}}}\n\n",
			pass: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawInclude []any
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if inc, ok := body["include"].([]any); ok {
					sawInclude = inc
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, tc.sse)
			}))
			defer s.Close()
			res, err := Web(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "openai"}, "gpt-6.3-astra", 10)
			if len(sawInclude) != 1 || sawInclude[0] != "web_search_call.action.sources" {
				t.Fatalf("case %s: request include = %#v, want [web_search_call.action.sources]", tc.name, sawInclude)
			}
			got := res.Pass != nil && *res.Pass
			if err != nil || got != tc.pass {
				t.Fatalf("case %s: got pass=%v status=%s err=%v evidence=%#v", tc.name, got, res.Status, err, res.Evidence)
			}
		})
	}
}

func TestToolsTurn2ErrorReturnsUnknownAndNilPass(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Fatal(e)
		}
		msgs, _ := body["messages"].([]any)
		if len(msgs) >= 3 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"turn 2 failed"}}`))
			return
		}
		toolName, nonce, sum := extractToolNameAndArgs(t, body, "anthropic", false)
		args := map[string]any{"nonce": nonce, "sum": sum}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]any{"type": "tool_use", "id": "call_turn1", "name": toolName, "input": args}},
			"usage":   map[string]int{"input_tokens": 10},
		})
	}))
	defer s.Close()

	res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "anthropic", NoRetry: true}, "claude-opus-5-5", 10)
	if err == nil {
		t.Fatalf("expected error on turn-2 failure, got nil (res=%+v)", res)
	}
	if res.Status != "unknown" || res.Pass != nil {
		t.Fatalf("turn-2 error must return status=unknown and pass=nil, got status=%q pass=%v", res.Status, res.Pass)
	}
	if strings.Contains(res.Reason, "未收到名称、参数均正确的结构化工具调用") {
		t.Fatalf("turn-2 error leaked turn-1 fail reason: %q", res.Reason)
	}
	if !strings.Contains(res.Reason, "结果回传") {
		t.Fatalf("expected roundtrip-error reason, got %q", res.Reason)
	}
}

func TestToolsOmitsForcedChoiceOnClaude55AndKeepsOnHaiku55(t *testing.T) {
	cases := []struct {
		model       string
		wantForced  bool
		rejectForce bool
	}{
		{model: "claude-opus-5-5", wantForced: false, rejectForce: true},
		{model: "claude-opus-5.5", wantForced: false, rejectForce: true},
		{model: "claude-sonnet-5-5", wantForced: false, rejectForce: true},
		{model: "claude-fable-5-1", wantForced: false, rejectForce: true},
		{model: "claude-fable-5-2", wantForced: false, rejectForce: true},
		{model: "claude-haiku-5-5", wantForced: true, rejectForce: false},
		{model: "claude-opus-5", wantForced: true, rejectForce: false},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			var sawForced bool
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Fatal(e)
				}
				if respondToolRoundtrip(t, w, body, "anthropic") {
					return
				}
				_, forced := body["tool_choice"]
				sawForced = forced
				if tc.rejectForce && forced {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"model does not support forced tool_choice; use auto or none"}}`))
					return
				}
				toolName, nonce, sum := extractToolNameAndArgs(t, body, "anthropic", tc.wantForced)
				args := map[string]any{"nonce": nonce, "sum": sum}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content": []any{map[string]any{"type": "tool_use", "id": "call_test", "name": toolName, "input": args}},
					"usage":   map[string]int{"input_tokens": 10},
				})
			}))
			defer s.Close()

			res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "anthropic"}, tc.model, 10)
			if err != nil || res.Pass == nil || !*res.Pass {
				t.Fatalf("model=%s failed: res=%+v err=%v", tc.model, res, err)
			}
			if sawForced != tc.wantForced {
				t.Fatalf("model=%s sawForced=%v want %v", tc.model, sawForced, tc.wantForced)
			}
			if res.Attempts != 2 {
				t.Fatalf("model=%s attempts=%d want 2 (no wasted 400 roundtrip)", tc.model, res.Attempts)
			}
		})
	}
}

func TestToolsRoundtripTokenBoundaryMatching(t *testing.T) {
	const tok = "ok-896c8a4eaeb0ab1296058809"
	// Honest channels wrapping the exact 96-bit confirmation token in prose,
	// markdown, CJK punctuation, or inline <think> blocks must pass.
	for _, tc := range []struct {
		name   string
		answer string
		want   bool
	}{
		{"bare_exact", tok, true},
		{"english_prose_prefix", "Our request went through—here's the confirmation token:\n\n" + tok, true},
		{"claude_preamble", "I'll verify that value now.\n\n" + tok, true},
		{"deepseek_inline_think", "<think>\nReply with the confirmation token.\n</think>\n" + tok, true},
		{"markdown_backticks_and_period", "Token: `" + tok + "`.", true},
		{"cjk_wrapper", "工具返回的确认令牌是 " + tok + "，本次校验调用已完成。", true},
		{"cjk_paren_adjacent", "（确认）" + tok, true},
		// Genuine failures / corrupted or extended tokens must still fail.
		{"empty_answer", "", false},
		{"missing_token_prose", "I'll call the tool as requested.", false},
		{"truncated_token", tok[:len(tok)-8], false},
		{"newline_split_token", tok[:9] + "\n" + tok[9:], false},
		{"extended_hex_suffix", tok + "b32862af", false},
		{"extended_hyphen_suffix", tok + "-extra", false},
		{"prefixed_token", "x-" + tok, false},
		{"wrong_hex_digit", "ok-896c8a4eaeb0ab1296058808", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := containsExactToken(tc.answer, tok); got != tc.want {
				t.Fatalf("containsExactToken(%q, %q) = %v, want %v", tc.answer, tok, got, tc.want)
			}
		})
	}

	// End-to-end Tools() verification: prose-wrapped exact token passes; extended hex fails.
	for _, tc := range []struct {
		name     string
		wrap     func(token string) string
		wantPass bool
	}{
		{"prose_wrapped_passes", func(token string) string { return "Here is the confirmation token:\n\n`" + token + "`" }, true},
		{"corrupted_extended_fails", func(token string) string { return token + "deadbeef" }, false},
	} {
		t.Run("e2e_"+tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Fatal(e)
				}
				msgs, _ := body["messages"].([]any)
				if len(msgs) >= 3 {
					last := msgs[len(msgs)-1].(map[string]any)
					b := last["content"].([]any)[0].(map[string]any)
					token, _ := b["content"].(string)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"content": []any{map[string]any{"type": "text", "text": tc.wrap(token)}},
						"usage":   map[string]int{"input_tokens": 10},
					})
					return
				}
				toolName, nonce, sum := extractToolNameAndArgs(t, body, "anthropic", false)
				args := map[string]any{"nonce": nonce, "sum": sum}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content": []any{map[string]any{"type": "tool_use", "id": "call_test", "name": toolName, "input": args}},
					"usage":   map[string]int{"input_tokens": 10},
				})
			}))
			defer s.Close()
			res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "anthropic"}, "claude-opus-5-5", 10)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotPass := res.Pass != nil && *res.Pass
			if gotPass != tc.wantPass {
				t.Fatalf("e2e %s: got pass=%v (status=%s, reason=%q), want %v", tc.name, gotPass, res.Status, res.Reason, tc.wantPass)
			}
		})
	}
}
func respondToolRoundtrip(t *testing.T, w http.ResponseWriter, body map[string]any, mode string) bool {
	var items []any
	if mode == "openai" {
		items, _ = body["input"].([]any)
	} else {
		items, _ = body["messages"].([]any)
	}
	if len(items) < 3 {
		return false
	}
	last := items[len(items)-1].(map[string]any)
	var token string
	switch mode {
	case "openai":
		if last["call_id"] != "call_test" {
			t.Error("wrong call_id")
		}
		token, _ = last["output"].(string)
		if strings.HasPrefix(token, "tool-confirm-") {
			t.Errorf("confirmation token leaked static prefix: %q", token)
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": token}}}}})
	case "anthropic":
		blocks := last["content"].([]any)
		b := blocks[0].(map[string]any)
		if b["tool_use_id"] != "call_test" {
			t.Error("wrong tool_use_id")
		}
		token, _ = b["content"].(string)
		if strings.HasPrefix(token, "tool-confirm-") {
			t.Errorf("confirmation token leaked static prefix: %q", token)
		}
		json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]string{"type": "text", "text": token}}})
	default:
		if last["tool_call_id"] != "call_test" {
			t.Error("wrong tool_call_id")
		}
		token, _ = last["content"].(string)
		if strings.HasPrefix(token, "tool-confirm-") {
			t.Errorf("confirmation token leaked static prefix: %q", token)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": token}, "finish_reason": "stop"}}})
	}
	return true
}

func TestToolsChatReasoningEffortNoneRoundtrip(t *testing.T) {
	var totalCalls int
	var efforts []any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalCalls++
		var body map[string]any
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Fatal(e)
		}
		efforts = append(efforts, body["reasoning_effort"])
		if body["reasoning_effort"] != "none" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Function tools with reasoning_effort are not supported for gpt-6.3-astra in /v1/chat/completions. To use function tools, use /v1/responses or set reasoning_effort to 'none'."}}`))
			return
		}
		if respondToolRoundtrip(t, w, body, "chat") {
			return
		}
		toolName, nonce, sum := extractToolNameAndArgs(t, body, "chat", true)
		raw, _ := json.Marshal(map[string]any{"nonce": nonce, "sum": sum})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "", "tool_calls": []any{map[string]any{"id": "call_test", "type": "function", "function": map[string]string{"name": toolName, "arguments": string(raw)}}}},
				"finish_reason": "tool_calls",
			}},
		})
	}))
	defer s.Close()

	res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "chat", DefaultEffort: "medium"}, "gpt-6.3-astra", 10)
	if err != nil || res.Pass == nil || !*res.Pass || res.Status != "pass" {
		t.Fatalf("expected chat tools roundtrip pass after reasoning_effort=none adaptation, got res=%+v err=%v", res, err)
	}
	// Turn 1: medium (400) -> none (200); Turn 2: directly reuses none (200) -> 3 calls total.
	if totalCalls != 3 || len(efforts) != 3 || efforts[0] != "medium" || efforts[1] != "none" || efforts[2] != "none" {
		t.Fatalf("expected 3 calls with efforts [medium none none], got totalCalls=%d efforts=%#v", totalCalls, efforts)
	}
}

func TestToolsChatReturnsExtraContentWithToolResult(t *testing.T) {
	const extra = `{"google":{"thought_signature":"CiQBjz1rX2R1bW15K3NpZ25hdHVyZS9ieXRlcw=="}}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var body map[string]any
		var wire struct {
			Messages []struct {
				ToolCalls []struct {
					ExtraContent json.RawMessage `json:"extra_content"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Error(err)
		}
		if n := len(wire.Messages); n >= 3 {
			calls := wire.Messages[n-2].ToolCalls
			if len(calls) != 1 || string(calls[0].ExtraContent) != extra {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Function call is missing a thought_signature in functionCall parts. This is required for tools to work correctly, ...","status":"INVALID_ARGUMENT"}}`))
				return
			}
			respondToolRoundtrip(t, w, body, "chat")
			return
		}
		toolName, nonce, sum := extractToolNameAndArgs(t, body, "chat", true)
		args, _ := json.Marshal(map[string]any{"nonce": nonce, "sum": sum})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "", "tool_calls": []any{map[string]any{"id": "call_test", "type": "function", "function": map[string]string{"name": toolName, "arguments": string(args)}, "extra_content": json.RawMessage(extra)}}}, "finish_reason": "tool_calls"}}})
	}))
	defer s.Close()

	res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "chat", NoRetry: true}, "gemini-3.5-flash", 10)
	if err != nil || res.Pass == nil || !*res.Pass || res.Status != "pass" {
		t.Fatalf("expected tools pass when extra_content returns with the result, got res=%+v err=%v", res, err)
	}
}

func TestToolsResponsesReturnsReasoningWithToolResult(t *testing.T) {
	const reasoning = `{"encrypted_content":"gAAAAABrN9A5","id":"rs_test","summary":[],"type":"reasoning"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var body map[string]any
		var wire struct {
			Input []json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Error(err)
		}
		if n := len(wire.Input); n >= 3 {
			if string(wire.Input[n-3]) != reasoning {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Item 'fc_test' of type 'function_call' was provided without its required 'reasoning' item: 'rs_test'.","type":"invalid_request_error","param":"input","code":null}}`))
				return
			}
			respondToolRoundtrip(t, w, body, "openai")
			return
		}
		toolName, nonce, sum := extractToolNameAndArgs(t, body, "openai", true)
		args, _ := json.Marshal(map[string]any{"nonce": nonce, "sum": sum})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{json.RawMessage(reasoning), map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": toolName, "arguments": string(args), "status": "completed"}}})
	}))
	defer s.Close()

	res, err := Tools(context.Background(), gateway.Client{BaseURL: s.URL, Mode: "openai", NoRetry: true}, "gpt-5.6-terra", 10)
	if err != nil || res.Pass == nil || !*res.Pass || res.Status != "pass" {
		t.Fatalf("expected tools pass when the reasoning item returns with the result, got res=%+v err=%v", res, err)
	}
}
