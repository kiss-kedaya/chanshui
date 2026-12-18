package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestComputeClaudeCodeFingerprintMatchesReference(t *testing.T) {
	refFP := func(text, ver string) string {
		units := utf16.Encode([]rune(text))
		var sampled [3]uint16
		for i, idx := range []int{4, 7, 20} {
			if idx < len(units) {
				sampled[i] = units[idx]
			} else {
				sampled[i] = '0'
			}
		}
		sum := sha256.Sum256([]byte("59cf53e54c78" + string(utf16.Decode(sampled[:])) + ver))
		return hex.EncodeToString(sum[:])[:3]
	}
	cases := []struct {
		name string
		text string
		ver  string
	}{
		{"short", "hi", DefaultCLIVersion},
		{"ascii", "Hello world, testing official CLI fingerprint!", DefaultCLIVersion},
		{"surrogate_pair", "ab😀cd efghijklmnopqrstuvwxyz", "2.1.321"},
		{"empty", "", DefaultCLIVersion},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeClaudeCodeFingerprint(tc.text, tc.ver)
			want := refFP(tc.text, tc.ver)
			if got != want {
				t.Fatalf("fp(%q, %q) = %q, want %q", tc.text, tc.ver, got, want)
			}
			billing := BuildBillingAttributionText(tc.text, tc.ver)
			wantBilling := fmt.Sprintf("x-anthropic-billing-header: cc_version=%s.%s; cc_entrypoint=cli;", tc.ver, want)
			if billing != wantBilling {
				t.Fatalf("billing = %q, want %q", billing, wantBilling)
			}
		})
	}
}

func TestClaudeBaselineHeadersAndMetadata(t *testing.T) {
	type capture struct {
		path string
		hdr  http.Header
		body map[string]any
		raw  string
	}
	var got []capture
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBytes, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(rawBytes, &b)
		got = append(got, capture{path: r.URL.Path, hdr: r.Header.Clone(), body: b, raw: string(rawBytes)})
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			_, _ = io.WriteString(w, `{"input_tokens":12}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_01","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":8,"output_tokens":2}}`)
	}))
	defer srv.Close()

	devID, sessID := NewClientIdentity()
	c := &Client{BaseURL: srv.URL, Key: "k", ClientDeviceID: devID, ClientSessionID: sessID, NoRetry: true}

	if _, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-opus-4-6", MaxTokens: 16, Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	callerBody := map[string]any{"model": "claude-opus-4-6", "max_tokens": 16, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	if _, err := c.PostMessagesRaw(context.Background(), callerBody, "", 10); err != nil {
		t.Fatal(err)
	}
	if _, mutated := callerBody["metadata"]; mutated {
		t.Fatal("PostMessagesRaw must not mutate caller body map")
	}
	if _, err := c.strictPostPath(context.Background(), "/messages/count_tokens", map[string]any{
		"model":    "claude-opus-4-6",
		"messages": []any{map[string]any{"role": "user", "content": "hello"}},
	}, "", 10); err != nil {
		t.Fatal(err)
	}

	if len(got) != 3 {
		t.Fatalf("captured %d requests, want 3", len(got))
	}
	firstUA := got[0].hdr.Get("User-Agent")
	if !strings.HasPrefix(firstUA, "anthropic-sdk-") {
		t.Fatalf("baseline User-Agent = %q, want standard anthropic-sdk-*", firstUA)
	}
	for i, capReq := range got {
		if ua := capReq.hdr.Get("User-Agent"); ua != firstUA {
			t.Fatalf("req[%d] User-Agent drifted = %q, want stable %q", i, ua, firstUA)
		}
		if capReq.hdr.Get("x-app") != "" {
			t.Fatalf("req[%d] non-mimic must not send x-app, got %q", i, capReq.hdr.Get("x-app"))
		}
		if capReq.hdr.Get("anthropic-beta") != "" {
			t.Fatalf("req[%d] baseline must not set anthropic-beta: %q", i, capReq.hdr.Get("anthropic-beta"))
		}
		if capReq.hdr.Get("x-stainless-lang") != "" {
			t.Fatalf("req[%d] baseline must not set x-stainless-*", i)
		}
		if strings.Contains(strings.ToLower(capReq.raw), "chanshui") {
			t.Fatalf("req[%d] outbound body must not contain literal site name", i)
		}
		if _, hasMeta := capReq.body["metadata"]; hasMeta {
			t.Fatalf("req[%d] non-mimic must not inject CLI metadata.user_id", i)
		}
		if _, hasSys := capReq.body["system"]; hasSys {
			t.Fatalf("req[%d] baseline must not inject system", i)
		}
	}

	// Explicit UA override stays honored when ClaudeCodeMimic is false.
	customClient := &Client{BaseURL: srv.URL, Key: "k", UA: "custom-sdk/9.9", NoRetry: true}
	if _, err := customClient.CallMessages(context.Background(), CallRequest{Model: "claude-opus-4-6", MaxTokens: 16, Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	if ua := got[len(got)-1].hdr.Get("User-Agent"); ua != "custom-sdk/9.9" {
		t.Fatalf("explicit UA = %q, want custom-sdk/9.9", ua)
	}
}

func TestClaudeCodeMimicPassesValidatorAndStrictness(t *testing.T) {
	legacyUIDRe := regexp.MustCompile(`^user_[0-9a-f]{64}_account__session_[0-9a-f-]{36}$`)
	uaRe := regexp.MustCompile(`(?i)^claude-cli/\d+\.\d+\.\d+`)

	validateGate := func(r *http.Request, body map[string]any) error {
		if !uaRe.MatchString(r.Header.Get("User-Agent")) {
			return fmt.Errorf("bad UA: %s", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("x-stainless-timeout") != "" {
			return fmt.Errorf("unexpected x-stainless-timeout header")
		}
		if strings.Contains(r.Header.Get("anthropic-beta"), "oauth-2025-04-20") {
			return fmt.Errorf("mimic must not send oauth-2025-04-20")
		}
		if strings.HasSuffix(r.URL.Path, "/messages/count_tokens") {
			if _, hasMeta := body["metadata"]; hasMeta {
				return fmt.Errorf("count_tokens must not carry metadata")
			}
			return nil
		}
		if r.Header.Get("X-App") == "" || r.Header.Get("anthropic-beta") == "" || r.Header.Get("anthropic-version") == "" {
			return fmt.Errorf("missing required headers")
		}
		meta, _ := body["metadata"].(map[string]any)
		uid, _ := meta["user_id"].(string)
		if !legacyUIDRe.MatchString(uid) {
			return fmt.Errorf("invalid metadata.user_id: %q", uid)
		}
		sys, ok := body["system"].([]any)
		if !ok || len(sys) < 2 {
			return fmt.Errorf("system must be array with >=2 mimic blocks, got %#v", body["system"])
		}
		b0, _ := sys[0].(map[string]any)
		b1, _ := sys[1].(map[string]any)
		if t0, _ := b0["text"].(string); !strings.HasPrefix(t0, "x-anthropic-billing-header: cc_version=") || !strings.Contains(t0, "cc_entrypoint=cli;") {
			return fmt.Errorf("missing billing header in system[0]: %q", t0)
		}
		if t1, _ := b1["text"].(string); t1 != claudeCodeIdentityPrompt {
			return fmt.Errorf("missing identity prompt in system[1]: %q", t1)
		}
		if _, hasCC := b0["cache_control"]; hasCC {
			return fmt.Errorf("system[0] must not have cache_control")
		}
		if _, hasCC := b1["cache_control"]; hasCC {
			return fmt.Errorf("system[1] must not have cache_control")
		}
		return nil
	}

	var sawRawCallerSystem bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(rawBytes)
		var body map[string]any
		_ = json.Unmarshal(rawBytes, &body)

		if err := validateGate(r, body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"invalid_request_error","message":"This group only allows Claude Code clients: %s"}}`, err.Error())
			return
		}
		if strings.HasSuffix(r.URL.Path, "/messages/count_tokens") {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"input_tokens":14}`)
			return
		}
		allowedBetas := map[string]bool{
			"claude-code-20250219":                   true,
			"interleaved-thinking-2025-05-14":        true,
			"fine-grained-tool-streaming-2025-05-14": true,
			"thinking-binding-controls-2026-08-01":   true,
			"token-counting-2024-11-01":              true,
		}
		for _, tok := range strings.Split(r.Header.Get("anthropic-beta"), ",") {
			tok = strings.TrimSpace(tok)
			if tok != "" && !allowedBetas[tok] {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value '%s' for anthropic-beta. See https://platform.claude.com/docs"}}`, tok)
				return
			}
		}
		if sys, ok := body["system"].([]any); ok && len(sys) == 3 {
			if b2, ok := sys[2].(map[string]any); ok && b2["text"] == "CALLER_CUSTOM_SYSTEM" {
				sawRawCallerSystem = true
			}
		}
		if strings.Contains(bodyStr, `"signature"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid signature in thinking block"}}`)
			return
		}
		if strings.Contains(bodyStr, `"thinking"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"thinking.type.enabled is not supported"}}`)
			return
		}
		if strings.Contains(bodyStr, `"type":"image"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Could not process image"}}`)
			return
		}
		if strings.Count(bodyStr, `"cache_control"`) > 4 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"A maximum of 4 blocks with cache_control may be provided"}}`)
			return
		}
		if temp, ok := body["temperature"].(float64); ok && temp > 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"temperature: Input should be less than or equal to 1"}}`)
			return
		}
		msgs, _ := body["messages"].([]any)
		if len(msgs) > 0 {
			if last, ok := msgs[len(msgs)-1].(map[string]any); ok && last["role"] == "assistant" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"This model does not support assistant message prefill."}}`)
				return
			}
			for _, item := range msgs {
				if m, ok := item.(map[string]any); ok && m["role"] == "system" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"message":"invalid role system"}}`)
					return
				}
			}
		}
		_, hasMax := body["max_tokens"]
		mt, _ := body["max_tokens"].(float64)
		if !hasMax || mt == 0 || hasUnknownAnthropicField(body) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid request"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		if strings.Contains(bodyStr, "NONE") {
			_, _ = io.WriteString(w, `{"id":"msg_01MimicOk","type":"message","role":"assistant","content":[{"type":"text","text":"NONE"}],"stop_reason":"end_turn","usage":{"input_tokens":52,"output_tokens":2}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_01MimicOk","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":52,"output_tokens":2}}`)
	}))
	defer srv.Close()

	devID, sessID := NewClientIdentity()
	c := &Client{BaseURL: srv.URL, Key: "k", ClaudeCodeMimic: true, ClientDeviceID: devID, ClientSessionID: sessID, NoRetry: true}

	// 1. Typed CallMessages passes gate.
	m, err := c.CallMessages(context.Background(), CallRequest{Model: "claude-opus-5", MaxTokens: 16, Prompt: "hi"})
	if err != nil || m.Status != 200 || m.Err != "" {
		t.Fatalf("CallMessages mimic failed: m=%+v err=%v", m, err)
	}

	// 2. PostMessagesRaw with string system preserves caller system at system[2] without mutating caller map.
	rawCaller := map[string]any{
		"model": "claude-opus-5", "max_tokens": 32,
		"system":   "CALLER_CUSTOM_SYSTEM",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}
	res, err := c.PostMessagesRaw(context.Background(), rawCaller, "thinking-binding-controls-2026-08-01", 10)
	if err != nil || res.Status != 200 || !sawRawCallerSystem {
		t.Fatalf("PostMessagesRaw mimic failed: res=%+v err=%v sawCaller=%v", res, err, sawRawCallerSystem)
	}
	if _, ok := rawCaller["system"].(string); !ok {
		t.Fatalf("PostMessagesRaw mutated caller system type: %T", rawCaller["system"])
	}

	// 3. ProbeStrictness: all 17 checks PASS under mimic (context_injection stays active, not blinded).
	checks := c.ProbeStrictness(context.Background(), "claude-opus-5", 10)
	if len(checks) != 17 {
		t.Fatalf("strictness len = %d, want 17", len(checks))
	}
	for _, ch := range checks {
		if !ch.Pass || ch.Skipped {
			t.Fatalf("strictness %s did not pass under mimic: %+v", ch.Name, ch)
		}
	}
}

func TestClientGateClassificationAndFriendlyError(t *testing.T) {
	// Report 881eaa99 synthetic HTTP 200 zero-token reply.
	m881 := Metrics{Status: 200, InputTokens: 0, OutputTokens: 0, UsagePresent: true, OutputReported: true, Answer: "Please use the official Claude Code client to access this service."}
	if got := ClassifyClientGate(m881); got != ClientGateClaudeCode {
		t.Fatalf("881eaa99 gate = %q, want %q", got, ClientGateClaudeCode)
	}
	// Report 5660040b HTTP 400 bilingual error.
	m566 := Metrics{Status: 400, Err: "HTTP 400 invalid_request_error 该分组只允许 Claude Code 客户端，请使用官方 Claude Code / This group only allows Claude Code clients. Use the official Claude Code CLI."}
	if got := ClassifyClientGate(m566); got != ClientGateClaudeCode {
		t.Fatalf("5660040b gate = %q, want %q", got, ClientGateClaudeCode)
	}
	// sub2api HTTP 403 Codex gate + version gate.
	mCodex := Metrics{Status: 403, Err: "HTTP 403 forbidden This account only allows Codex official clients"}
	if got := ClassifyClientGate(mCodex); got != ClientGateCodex {
		t.Fatalf("codex gate = %q, want %q", got, ClientGateCodex)
	}
	mCodexVer := Metrics{Status: 403, Err: "HTTP 403 forbidden Your Codex version (0.39.0) is below the minimum required version (0.42.0). Please update Codex."}
	if got := ClassifyClientGate(mCodexVer); got != ClientGateCodex {
		t.Fatalf("codex version gate = %q, want %q", got, ClientGateCodex)
	}
	// Chinese OpenAI official interactive coding client gate without literal "Codex" (Issue #9).
	mOpenAICodingCN := Metrics{Status: 403, Err: "HTTP 403 permission_error 本站 OpenAI 模型仅支持最新官方交互式编程客户端使用，请升级客户端至最新版本后重试"}
	if got := ClassifyClientGate(mOpenAICodingCN); got != ClientGateCodex {
		t.Fatalf("openai coding client CN gate = %q, want %q", got, ClientGateCodex)
	}
	if IsClaudeCodeClientGateText(mOpenAICodingCN.Err) {
		t.Fatalf("openai coding client CN gate must not match Claude Code")
	}
	// English OpenAI official interactive coding client gate.
	mOpenAICodingEN := Metrics{Status: 403, Err: "HTTP 403 permission_error OpenAI models only support the latest official interactive coding client"}
	if got := ClassifyClientGate(mOpenAICodingEN); got != ClientGateCodex {
		t.Fatalf("openai coding client EN gate = %q, want %q", got, ClientGateCodex)
	}
	// Bilingual Claude Code gate using "只接受" / "accept requests only from".
	mClaudeAcceptOnly := Metrics{Status: 403, Err: "HTTP 403 已拦截（Key 有效，无需重新登录）：Claude 模型目前只接受 Claude Code 这类客户端发来的请求。 | Blocked: Claude models currently accept requests only from clients such as Claude Code."}
	if got := ClassifyClientGate(mClaudeAcceptOnly); got != ClientGateClaudeCode {
		t.Fatalf("claude accept-only gate = %q, want %q", got, ClientGateClaudeCode)
	}
	if IsCodexClientGateText(mClaudeAcceptOnly.Err) {
		t.Fatalf("claude accept-only gate must not match Codex")
	}
	// Negative: ordinary Claude/OpenAI descriptive answers mentioning CLI tools must not trigger gate.
	normal := Metrics{Status: 200, InputTokens: 15, OutputTokens: 30, Answer: "I am Claude, and Claude Code is Anthropic's official CLI tool."}
	if got := ClassifyClientGate(normal); got != ClientGateNone {
		t.Fatalf("normal reply misclassified as gate: %q", got)
	}
	if IsCodexClientGateText("OpenAI provides an official coding CLI for developers.") {
		t.Fatalf("descriptive OpenAI coding CLI sentence misclassified as Codex gate")
	}
	// Negative: ordinary 403 IP / key / balance errors must not trigger mimic.
	for _, benign := range []string{
		"HTTP 403 IP not allowed",
		"HTTP 403 permission_error Insufficient account balance",
		"HTTP 403 invalid_api_key OpenAI API key rejected; please check your client credentials",
	} {
		if got := ClassifyClientGate(Metrics{Status: 403, Err: benign}); got != ClientGateNone {
			t.Fatalf("benign 403 %q misclassified as gate: %q", benign, got)
		}
	}
	// FriendlyError distinguishes both gates.
	if fe := FriendlyError(400, m566.Err, 1); !strings.Contains(fe, "仅允许官方 Claude Code 客户端") {
		t.Fatalf("FriendlyError(claude gate) = %q", fe)
	}
	if fe := FriendlyError(403, mCodex.Err, 1); !strings.Contains(fe, "仅允许官方 Codex 客户端") {
		t.Fatalf("FriendlyError(codex gate) = %q", fe)
	}
	if fe := FriendlyError(403, mOpenAICodingCN.Err, 1); !strings.Contains(fe, "仅允许官方 Codex 客户端") {
		t.Fatalf("FriendlyError(openai coding gate) = %q", fe)
	}
	if fe := FriendlyError(403, mClaudeAcceptOnly.Err, 1); !strings.Contains(fe, "仅允许官方 Claude Code 客户端") {
		t.Fatalf("FriendlyError(claude accept-only gate) = %q", fe)
	}
}

func TestPhase2GatewayPrimitives(t *testing.T) {
	// 1. IsGPTCacheModel
	for _, m := range []string{"gpt-4o", "gpt-4.1-mini", "gpt-4.5-preview", "gpt-5.6-sol", "openai/gpt-6.3-astra", "o1", "o3-mini", "o4-mini", "codex-auto-review"} {
		if !IsGPTCacheModel(m) {
			t.Errorf("IsGPTCacheModel(%q) = false, want true", m)
		}
	}
	for _, m := range []string{"gpt-3.5-turbo", "gpt-4", "gpt-4-turbo", "claude-opus-5-5", "deepseek-v4", "gemini-2.5-pro"} {
		if IsGPTCacheModel(m) {
			t.Errorf("IsGPTCacheModel(%q) = true, want false", m)
		}
	}

	// 2. PromptCacheKey sent on /responses and auto-dropped on 400 unknown field, plus minimal/low effort fallback.
	var bodies []map[string]any
	var gotHeaders http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		gotHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if _, hasPCK := b["prompt_cache_key"]; hasPCK {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Unknown parameter: 'prompt_cache_key'"}}`)
			return
		}
		if rObj, ok := b["reasoning"].(map[string]any); ok && rObj["effort"] == "minimal" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Unsupported value: 'minimal' is not supported for reasoning.effort"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"reasoning","summary":[]},{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":1200,"input_tokens_details":{"cached_tokens":200,"cached_creation_tokens":300,"cache_write_tokens_details":{"ttl_30m_tokens":250,"ttl_12h_tokens":150}},"output_tokens":12,"output_tokens_details":{"reasoning_tokens":0}}}`)
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Key: "k", CodexCLIMimic: true, RetryDelay: time.Millisecond}
	m, err := c.CallMessages(context.Background(), CallRequest{
		Model: "gpt-6.3-astra", MaxTokens: 16, Prompt: "hi",
		Effort: "minimal", PromptCacheKey: "probe-key-123",
	})
	if err != nil || m.Err != "" || m.Status != 200 {
		t.Fatalf("CallMessages failed: m=%+v err=%v", m, err)
	}
	if len(bodies) != 3 {
		t.Fatalf("attempts = %d, want 3 (drop prompt_cache_key -> drop minimal -> ok)", len(bodies))
	}
	if gotHeaders.Get("User-Agent") != DefaultCodexUA || gotHeaders.Get("originator") != DefaultCodexOriginator || gotHeaders.Get("X-Codex-Window-ID") == "" {
		t.Fatalf("CodexCLIMimic headers missing: %+v", gotHeaders)
	}
	if m.RawInputTokens != 1200 || m.CacheRead != 200 || m.CacheCreation5m != 250 || m.CacheCreation1h != 150 || m.InputTokens != 600 {
		t.Fatalf("usage parsed = raw:%d in:%d read:%d w5:%d w1:%d", m.RawInputTokens, m.InputTokens, m.CacheRead, m.CacheCreation5m, m.CacheCreation1h)
	}
	if !m.ThinkingTokensReported || m.ThinkingTokens != 0 {
		t.Fatalf("expected ThinkingTokensReported=true with value 0, got reported=%v tok=%d", m.ThinkingTokensReported, m.ThinkingTokens)
	}
	if !m.HasReasoningBlock {
		t.Fatal("expected HasReasoningBlock=true on empty-summary reasoning output item")
	}

	// 3. Messages JSON & SSE ThinkingTokensReported + HasReasoningBlock.
	var mJSON Metrics
	if err := parseMessagesBody([]byte(`{"content":[{"type":"redacted_thinking"},{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5,"output_tokens_details":{"thinking_tokens":0}}}`), &mJSON); err != nil {
		t.Fatal(err)
	}
	if !mJSON.ThinkingTokensReported || !mJSON.HasReasoningBlock || mJSON.RawInputTokens != 10 {
		t.Fatalf("parseMessagesBody metadata = %+v", mJSON)
	}

	var mSSE Metrics
	sse := "data: {\"type\":\"message_start\",\"message\":{\"content\":[],\"usage\":{\"input_tokens\":10}}}\n\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"redacted_thinking\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"text\":\"ok\"}}\n\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":4,\"output_tokens_details\":{\"thinking_tokens\":0}}}\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	if err := parseStream(strings.NewReader(sse), &mSSE); err != nil {
		t.Fatal(err)
	}
	if !mSSE.ThinkingTokensReported || !mSSE.HasReasoningBlock {
		t.Fatalf("parseStream metadata = %+v", mSSE)
	}
}
