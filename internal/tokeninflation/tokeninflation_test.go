package tokeninflation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	mathrand "math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func TestEstimateTokensDeepSeekHeuristic(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	// 100 ASCII chars * 0.3 = 30
	if got := EstimateTokens(strings.Repeat("a", 100)); got != 30 {
		t.Fatalf("100 en = %d, want 30", got)
	}
	// 100 Chinese chars * 0.6 = 60
	if got := EstimateTokens(strings.Repeat("中", 100)); got != 60 {
		t.Fatalf("100 zh = %d, want 60", got)
	}
	// Mixed: 50 ASCII (15) + 50 Chinese (30) = 45
	if got := EstimateTokens(strings.Repeat("a", 50) + strings.Repeat("中", 50)); got != 45 {
		t.Fatalf("mixed = %d, want 45", got)
	}
}

func TestCalibrateFamilyRates(t *testing.T) {
	cases := []struct {
		model      string
		wantFamily string
		wantRate   float64
	}{
		{"gpt-6.3-astra", "gpt", 0.178},
		{"openai/gpt-6.2-sol", "gpt", 0.178},
		{"o3-mini", "gpt", 0.178},
		{"codex-mini-latest", "gpt", 0.178},
		{"deepseek-chat", "deepseek", 0.177},
		{"deepseek/deepseek-reasoner", "deepseek", 0.177},
		{"claude-opus-4-6", "claude_legacy", 0.200},
		{"anthropic/claude-sonnet-4-5-20250929", "claude_legacy", 0.200},
		{"claude-3-5-sonnet-20241022", "claude_legacy", 0.200},
		{"claude-opus-4-20250514", "claude_legacy", 0.200},
		{"claude-haiku-4-5", "claude_legacy", 0.200},
		{"claude-opus-4-7", "claude_new", 0.331},
		{"claude-opus-4-8", "claude_new", 0.331},
		{"claude-opus-5", "claude_new", 0.331},
		{"claude-opus-5-5", "claude_new", 0.331},
		{"claude-fable-5-1", "claude_new", 0.331},
		{"gemini-3-pro", "generic_bpe", 0.190},
		{"grok-4", "generic_bpe", 0.190},
		{"kimi-k2.5", "generic_bpe", 0.190},
	}
	for _, tc := range cases {
		fam, rate := calibrateFamily(tc.model)
		if fam != tc.wantFamily || rate != tc.wantRate {
			t.Errorf("calibrateFamily(%q) = (%q, %.3f), want (%q, %.3f)", tc.model, fam, rate, tc.wantFamily, tc.wantRate)
		}
	}
}

type mockOpts struct {
	protocol              string // "messages" | "responses" | "chat"
	rate                  float64
	inMult                float64
	outMult               float64
	fixedOverhead         int
	thinkTokensT2         int
	reportThinkField      bool // emit thinking_tokens / reasoning_tokens even when 0
	emitReasoningBlock    bool
	tinyExtraOut          map[int]int // call# (1-based) -> extra hidden output tokens
	turnOverheadOverride  map[int]int // call# (1-based) -> override fixed overhead (simulate pool hop)
	turnCacheReadOverride map[int]int // call# (1-based) -> cache_read
}

type mockStats struct {
	calls     int
	msgCounts []int
	efforts   []string
	sawBrand  bool
}

func makeProse(sentences int) string {
	var b strings.Builder
	for i := 0; i < sentences; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(englishCorpus[i%len(englishCorpus)])
	}
	return b.String()
}

func extractTextStrings(raw any) []string {
	switch v := raw.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					out = append(out, s)
				} else if s, ok := m["content"].(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}

func startMockUpstream(t *testing.T, opts mockOpts) (*httptest.Server, *mockStats) {
	t.Helper()
	if opts.protocol == "" {
		opts.protocol = "messages"
	}
	if opts.rate <= 0 {
		opts.rate = rateClaudeNew
	}
	if opts.inMult <= 0 {
		opts.inMult = 1.0
	}
	if opts.outMult <= 0 {
		opts.outMult = 1.0
	}
	st := &mockStats{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.calls++
		call := st.calls

		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode: %v", err)
			w.WriteHeader(400)
			return
		}
		// Ensure outbound requests never contain literal product name.
		rawBytes, _ := json.Marshal(payload)
		if strings.Contains(strings.ToLower(string(rawBytes)), "chanshui") {
			st.sawBrand = true
		}

		// Record effort sent by probe.
		effort := ""
		if oc, ok := payload["output_config"].(map[string]any); ok {
			if e, ok := oc["effort"].(string); ok {
				effort = e
			}
		}
		if re, ok := payload["reasoning"].(map[string]any); ok {
			if e, ok := re["effort"].(string); ok {
				effort = e
			}
		}
		if e, ok := payload["reasoning_effort"].(string); ok && effort == "" {
			effort = e
		}
		st.efforts = append(st.efforts, effort)

		// Extract conversation messages across /messages, /responses, /chat.
		var msgTexts []string
		if msgs, ok := payload["messages"].([]any); ok {
			st.msgCounts = append(st.msgCounts, len(msgs))
			for _, raw := range msgs {
				if m, ok := raw.(map[string]any); ok {
					msgTexts = append(msgTexts, extractTextStrings(m["content"])...)
				}
			}
		} else if inp, ok := payload["input"].([]any); ok {
			st.msgCounts = append(st.msgCounts, len(inp))
			for _, raw := range inp {
				if m, ok := raw.(map[string]any); ok {
					msgTexts = append(msgTexts, extractTextStrings(m["content"])...)
				}
			}
		}

		// Compute true tokenized input with realistic per-turn framing (~6-8 tok).
		trueIn := 0
		for _, txt := range msgTexts {
			if txt == "Hi" || txt == "OK" {
				trueIn += 1
			} else {
				trueIn += estimateWithRate(txt, opts.rate)
			}
		}
		// Add realistic message framing: 0 on turn 1 (included in fixedOverhead),
		// +6 on turn 2->3 echo and +8 on other turns.
		turns := len(msgTexts) / 2 // 0, 1, 2, 3, 4
		trueIn += turns * 7

		overhead := opts.fixedOverhead
		if ov, ok := opts.turnOverheadOverride[call]; ok {
			overhead = ov
		}
		// Include system prefix if ClaudeCodeMimic sent one and fixedOverhead wasn't overridden.
		if _, hasSys := payload["system"]; hasSys && opts.turnOverheadOverride == nil {
			overhead += gateway.DefaultClaudeMimicSystemTokens
		}

		repIn := int(math.Round(float64(trueIn)*opts.inMult)) + overhead
		cacheRead := 0
		if cr, ok := opts.turnCacheReadOverride[call]; ok {
			cacheRead = cr
		}

		// Pick realistic reply text per turn role.
		var ans string
		switch call {
		case 1:
			ans = "Hello! How can I help you?"
		case 2:
			ans = makeProse(16) // ~1,657 chars -> ~295 tok (GPT) / ~548 tok (Claude new)
		default:
			ans = "OK"
		}

		trueVisOut := 1
		if ans != "OK" {
			trueVisOut = estimateWithRate(ans, opts.rate)
		}
		thinkTok := 0
		if call == 2 && opts.thinkTokensT2 > 0 {
			thinkTok = int(math.Round(float64(opts.thinkTokensT2) * opts.outMult))
		}
		extraOut := opts.tinyExtraOut[call]
		repOut := int(math.Round(float64(trueVisOut)*opts.outMult)) + thinkTok + extraOut

		w.Header().Set("Content-Type", "application/json")
		switch opts.protocol {
		case "responses":
			output := []map[string]any{}
			if call == 2 && opts.emitReasoningBlock {
				output = append(output, map[string]any{
					"type":    "reasoning",
					"summary": []map[string]any{{"type": "summary_text", "text": "Brief summary."}},
				})
			}
			output = append(output, map[string]any{
				"type": "message",
				"role": "assistant",
				"content": []map[string]any{
					{"type": "output_text", "text": ans},
				},
			})
			usage := map[string]any{
				"input_tokens":  repIn,
				"output_tokens": repOut,
				"input_tokens_details": map[string]any{
					"cached_tokens": cacheRead,
				},
			}
			if opts.reportThinkField || thinkTok > 0 {
				usage["output_tokens_details"] = map[string]any{
					"reasoning_tokens": thinkTok,
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     fmt.Sprintf("resp_%d", call),
				"status": "completed",
				"output": output,
				"usage":  usage,
			})

		case "chat":
			msg := map[string]any{
				"role":    "assistant",
				"content": ans,
			}
			if call == 2 && opts.emitReasoningBlock {
				msg["reasoning_content"] = "Brief summary."
			}
			usage := map[string]any{
				"prompt_tokens":     repIn,
				"completion_tokens": repOut,
				"prompt_tokens_details": map[string]any{
					"cached_tokens": cacheRead,
				},
			}
			if opts.reportThinkField || thinkTok > 0 {
				usage["completion_tokens_details"] = map[string]any{
					"reasoning_tokens": thinkTok,
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      fmt.Sprintf("chatcmpl_%d", call),
				"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": "stop"}},
				"usage":   usage,
			})

		default: // "messages"
			content := []map[string]any{}
			if call == 2 && opts.emitReasoningBlock {
				content = append(content, map[string]any{
					"type":      "thinking",
					"thinking":  "Short thinking summary of the prose plan.",
					"signature": "sig_test_12345",
				})
			}
			content = append(content, map[string]any{"type": "text", "text": ans})
			usage := map[string]any{
				"input_tokens":            maxInt(repIn-cacheRead, 0),
				"cache_read_input_tokens": cacheRead,
				"output_tokens":           repOut,
			}
			if opts.reportThinkField || thinkTok > 0 {
				usage["output_tokens_details"] = map[string]any{
					"thinking_tokens": thinkTok,
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          fmt.Sprintf("msg_%d", call),
				"type":        "message",
				"role":        "assistant",
				"stop_reason": "end_turn",
				"content":     content,
				"usage":       usage,
			})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, st
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func TestRunHonestGPTResponsesWithThinking(t *testing.T) {
	srv, st := startMockUpstream(t, mockOpts{
		protocol:         "responses",
		rate:             rateGPT,
		inMult:           1.0,
		outMult:          1.0,
		fixedOverhead:    10,
		thinkTokensT2:    1034,
		reportThinkField: true,
	})
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}

	res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(42)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if st.sawBrand {
		t.Fatal("outbound request must never contain brand name")
	}
	if st.calls != 4 {
		t.Fatalf("calls = %d, want 4 (no T5 on honest route)", st.calls)
	}
	wantCounts := []int{1, 3, 5, 7}
	for i, want := range wantCounts {
		if st.msgCounts[i] != want {
			t.Fatalf("turn %d msg count = %d, want %d (counts=%v)", i+1, st.msgCounts[i], want, st.msgCounts)
		}
	}
	if res.Method != MethodName {
		t.Fatalf("method = %q, want %q", res.Method, MethodName)
	}
	if res.TokenizerFamily != "gpt" || res.CalibratedRate != rateGPT {
		t.Fatalf("family/rate = %q/%.3f, want gpt/%.3f", res.TokenizerFamily, res.CalibratedRate, rateGPT)
	}
	if res.FixedOverhead == nil || *res.FixedOverhead != 10 {
		t.Fatalf("fixed_overhead = %v, want 10", res.FixedOverhead)
	}
	if res.EffortUsed != "low" {
		t.Fatalf("effort_used = %q, want low", res.EffortUsed)
	}
	if res.ConfirmTurnUsed {
		t.Fatal("confirm_turn_used should be false on honest route")
	}
	if res.PayloadStatus != "normal" || res.EchoStatus != "normal" || res.Status != "normal" {
		t.Fatalf("statuses = payload:%q echo:%q overall:%q (reason=%s)", res.PayloadStatus, res.EchoStatus, res.Status, res.Reason)
	}
	if res.EchoThinkingTokens == nil || *res.EchoThinkingTokens != 1034 {
		t.Fatalf("echo_thinking_tokens = %v, want 1034", res.EchoThinkingTokens)
	}
	if res.EchoOutputInflationPct == nil || math.Abs(*res.EchoOutputInflationPct) > 5 {
		t.Fatalf("echo_output_inflation_pct = %v, want ~0%%", res.EchoOutputInflationPct)
	}
	if res.PayloadInputInflationPct == nil || math.Abs(*res.PayloadInputInflationPct) > 5 {
		t.Fatalf("payload_input_inflation_pct = %v, want ~0%%", res.PayloadInputInflationPct)
	}
}

func TestRunHonestClaudeNewAndLegacy(t *testing.T) {
	t.Run("claude_new_with_thinking", func(t *testing.T) {
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "messages",
			rate:             rateClaudeNew,
			fixedOverhead:    7,
			thinkTokensT2:    2568,
			reportThinkField: true,
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "claude-opus-5", 10, mathrand.New(mathrand.NewSource(11)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if res.TokenizerFamily != "claude_new" || res.CalibratedRate != rateClaudeNew {
			t.Fatalf("family/rate = %q/%.3f", res.TokenizerFamily, res.CalibratedRate)
		}
		if res.Status != "normal" || res.PayloadStatus != "normal" || res.EchoStatus != "normal" {
			t.Fatalf("status=%q payload=%q echo=%q reason=%s", res.Status, res.PayloadStatus, res.EchoStatus, res.Reason)
		}
	})

	t.Run("claude_legacy_no_thinking", func(t *testing.T) {
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "messages",
			rate:             rateClaudeLegacy,
			fixedOverhead:    12,
			reportThinkField: true,
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "claude-opus-4-6", 10, mathrand.New(mathrand.NewSource(12)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if res.TokenizerFamily != "claude_legacy" || res.CalibratedRate != rateClaudeLegacy {
			t.Fatalf("family/rate = %q/%.3f", res.TokenizerFamily, res.CalibratedRate)
		}
		if res.Status != "normal" {
			t.Fatalf("status=%q reason=%s", res.Status, res.Reason)
		}
	})
}

func TestRunHonestDeepSeekWithFixedOverhead(t *testing.T) {
	srv, st := startMockUpstream(t, mockOpts{
		protocol:         "chat",
		rate:             rateDeepSeek,
		fixedOverhead:    53,
		reportThinkField: true,
	})
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "deepseek-chat", 10, mathrand.New(mathrand.NewSource(5)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if st.calls != 4 {
		t.Fatalf("calls = %d, want 4", st.calls)
	}
	if res.TokenizerFamily != "deepseek" || res.Status != "normal" {
		t.Fatalf("family=%q status=%q reason=%s", res.TokenizerFamily, res.Status, res.Reason)
	}
	if res.FixedOverhead == nil || *res.FixedOverhead != 53 {
		t.Fatalf("fixed_overhead = %v, want 53", res.FixedOverhead)
	}
	if len(st.efforts) == 0 || st.efforts[0] != "none" {
		t.Fatalf("deepseek T1 effort = %v, want none", st.efforts)
	}
}

func TestRunUnattributedReasoningZeroFalsePositive(t *testing.T) {
	t.Run("state2a_reasoning_block_without_thinking_tokens", func(t *testing.T) {
		// Simulates gpt-6.2-sol via /messages where thinking summary block is emitted
		// and 1100 thinking tokens are billed inside output_tokens with no thinking_tokens field.
		srv, st := startMockUpstream(t, mockOpts{
			protocol:           "messages",
			rate:               rateGPT,
			fixedOverhead:      10,
			emitReasoningBlock: true,
			tinyExtraOut:       map[int]int{2: 1100},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "anthropic", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(21)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if res.EchoStatus != "unattributed_reasoning" {
			t.Fatalf("echo_status = %q, want unattributed_reasoning", res.EchoStatus)
		}
		if res.EchoOutputInflationPct != nil || res.OutputInflationPct != nil {
			t.Fatalf("output pct should be nil for unattributed reasoning, got echo=%v out=%v", res.EchoOutputInflationPct, res.OutputInflationPct)
		}
		if !res.Rounds[1].ReasoningUnattributed {
			t.Fatal("T2 should be flagged reasoning_unattributed")
		}
		if res.PayloadStatus != "normal" || res.Status != "normal" {
			t.Fatalf("status = %q, payload = %q, want normal (reason=%s)", res.Status, res.PayloadStatus, res.Reason)
		}
	})

	t.Run("state2b_tiny_turn_hidden_thinking_excess", func(t *testing.T) {
		// No thinking block and no thinking_tokens field, but T1/T3/T4 tiny replies report
		// hidden thinking excess (+36, +58, +25) matching live gpt-6.2-sol /messages behavior.
		srv, _ := startMockUpstream(t, mockOpts{
			protocol:      "messages",
			rate:          rateGPT,
			fixedOverhead: 10,
			tinyExtraOut:  map[int]int{1: 36, 2: 1100, 3: 58, 4: 25},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "anthropic", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(22)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if res.EchoStatus != "unattributed_reasoning" {
			t.Fatalf("echo_status = %q, want unattributed_reasoning", res.EchoStatus)
		}
		if res.Status != "normal" {
			t.Fatalf("status = %q, want normal (reason=%s)", res.Status, res.Reason)
		}
	})

	t.Run("state2_still_catches_input_inflation", func(t *testing.T) {
		// Unattributed reasoning must never mask genuine 1.5x input inflation.
		srv, st := startMockUpstream(t, mockOpts{
			protocol:           "messages",
			rate:               rateGPT,
			inMult:             1.50,
			emitReasoningBlock: true,
			tinyExtraOut:       map[int]int{2: 1100},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "anthropic", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(23)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 5 || !res.ConfirmTurnUsed {
			t.Fatalf("expected 5 calls with T5 confirm, got calls=%d confirm=%v", st.calls, res.ConfirmTurnUsed)
		}
		if res.EchoStatus != "unattributed_reasoning" {
			t.Fatalf("echo_status = %q, want unattributed_reasoning", res.EchoStatus)
		}
		if res.PayloadStatus != "inflated" || res.Status != "inflated" {
			t.Fatalf("payload=%q status=%q, want inflated", res.PayloadStatus, res.Status)
		}
	})
}

func TestRunPoolHopImmunity(t *testing.T) {
	t.Run("t1_to_t2_hop_with_cache_read_jump", func(t *testing.T) {
		// Live pattern: T1 on Account A (overhead 10), T2-T4 on Account B (overhead 4350, cache_read 3968).
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "responses",
			rate:             rateGPT,
			reportThinkField: true,
			turnOverheadOverride: map[int]int{
				1: 10,
				2: 4350,
				3: 4350,
				4: 4350,
			},
			turnCacheReadOverride: map[int]int{
				2: 3968,
				3: 4224,
				4: 4480,
			},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.3-astra", 10, mathrand.New(mathrand.NewSource(31)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if !res.Rounds[1].PoolHop || !res.PoolHopDetected {
			t.Fatalf("expected T2 pool_hop detected, got round=%+v detected=%v", res.Rounds[1], res.PoolHopDetected)
		}
		if res.EchoStatus != "normal" || res.PayloadStatus != "normal" || res.Status != "normal" {
			t.Fatalf("echo=%q payload=%q status=%q, want normal", res.EchoStatus, res.PayloadStatus, res.Status)
		}
	})

	t.Run("t4_one_time_hop_refuted_by_t5", func(t *testing.T) {
		// T1-T3 on Account A (overhead 10), T4 hops to Account B (+4350, cold cache_read=0),
		// T5 stays on Account B (normal delta ~1.0x) -> payload_status = pool_hop, overall normal.
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "responses",
			rate:             rateGPT,
			reportThinkField: true,
			turnOverheadOverride: map[int]int{
				1: 10,
				2: 10,
				3: 10,
				4: 4350,
				5: 4350,
			},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(32)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 5 || !res.ConfirmTurnUsed {
			t.Fatalf("expected 5 calls with T5 confirm, got calls=%d confirm=%v", st.calls, res.ConfirmTurnUsed)
		}
		if res.PayloadStatus != "pool_hop" || res.PayloadInputInflationPct != nil {
			t.Fatalf("payload_status=%q pct=%v, want pool_hop/nil", res.PayloadStatus, res.PayloadInputInflationPct)
		}
		if !res.PoolHopDetected {
			t.Fatal("expected pool_hop_detected = true")
		}
		if res.EchoStatus != "normal" || res.Status != "normal" {
			t.Fatalf("echo=%q status=%q, want normal", res.EchoStatus, res.Status)
		}
	})

	t.Run("t4_down_hop_t5_up_hop_oscillation_no_false_positive", func(t *testing.T) {
		// T1-T3 on Account B (+4350), T4 drops to Account A (+10 => dRep <= 0), T5 bounces back to B (+4350).
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "responses",
			rate:             rateGPT,
			reportThinkField: true,
			turnOverheadOverride: map[int]int{
				1: 4350,
				2: 4350,
				3: 4350,
				4: 10,
				5: 4350,
			},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.3-astra", 10, mathrand.New(mathrand.NewSource(33)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 5 || !res.ConfirmTurnUsed {
			t.Fatalf("expected 5 calls, got %d", st.calls)
		}
		if res.PayloadStatus != "pool_hop" || res.Status != "normal" {
			t.Fatalf("oscillation should stay pool_hop/normal, got payload=%q status=%q", res.PayloadStatus, res.Status)
		}
	})
}

func TestRunDetectsUniformFiftyPercentInflationAcrossFamilies(t *testing.T) {
	families := []struct {
		name     string
		model    string
		protocol string
		rate     float64
	}{
		{"gpt", "gpt-6.3-astra", "responses", rateGPT},
		{"claude_new", "claude-opus-5", "messages", rateClaudeNew},
		{"deepseek", "deepseek-chat", "chat", rateDeepSeek},
	}
	for _, tc := range families {
		t.Run(tc.name, func(t *testing.T) {
			srv, st := startMockUpstream(t, mockOpts{
				protocol:         tc.protocol,
				rate:             tc.rate,
				inMult:           1.50,
				outMult:          1.50,
				fixedOverhead:    12,
				reportThinkField: true,
			})
			gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
			res, err := RunWithRand(context.Background(), gw, tc.model, 10, mathrand.New(mathrand.NewSource(7)))
			if err != nil {
				t.Fatalf("RunWithRand error: %v", err)
			}
			if st.calls != 5 || !res.ConfirmTurnUsed {
				t.Fatalf("expected 5 calls with T5 confirm, got calls=%d confirm=%v", st.calls, res.ConfirmTurnUsed)
			}
			if res.PayloadStatus != "inflated" || res.Status != "inflated" {
				t.Fatalf("payload=%q status=%q, want inflated (reason=%s)", res.PayloadStatus, res.Status, res.Reason)
			}
			if res.PayloadInputInflationPct == nil || *res.PayloadInputInflationPct < 45 || *res.PayloadInputInflationPct > 55 {
				t.Fatalf("payload pct = %v, want ~50%%", res.PayloadInputInflationPct)
			}
			if res.InputInflationPct == nil || *res.InputInflationPct < 45 || *res.InputInflationPct > 55 {
				t.Fatalf("compat input_inflation_pct = %v, want ~50%%", res.InputInflationPct)
			}
		})
	}
}

func TestRunDetectsOutputOnlyInflation(t *testing.T) {
	t.Run("no_thinking_output_1.5x", func(t *testing.T) {
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "messages",
			rate:             rateClaudeNew,
			inMult:           1.0,
			outMult:          1.50,
			reportThinkField: true,
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(99)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4 (input normal -> no T5 needed)", st.calls)
		}
		if res.PayloadStatus != "normal" {
			t.Fatalf("payload_status = %q, want normal", res.PayloadStatus)
		}
		if res.EchoStatus != "inflated" || res.Status != "inflated" {
			t.Fatalf("echo=%q status=%q, want inflated (reason=%s)", res.EchoStatus, res.Status, res.Reason)
		}
		if res.EchoOutputInflationPct == nil || *res.EchoOutputInflationPct < 45 || *res.EchoOutputInflationPct > 55 {
			t.Fatalf("echo pct = %v, want ~50%%", res.EchoOutputInflationPct)
		}
	})

	t.Run("with_thinking_both_inflated_1.5x", func(t *testing.T) {
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "responses",
			rate:             rateGPT,
			inMult:           1.0,
			outMult:          1.50,
			thinkTokensT2:    1000,
			reportThinkField: true,
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(100)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if res.EchoStatus != "inflated" || res.Status != "inflated" {
			t.Fatalf("echo=%q status=%q, want inflated (reason=%s)", res.EchoStatus, res.Status, res.Reason)
		}
		if res.EchoOutputInflationPct == nil || *res.EchoOutputInflationPct < 45 || *res.EchoOutputInflationPct > 55 {
			t.Fatalf("echo pct = %v, want ~50%%", res.EchoOutputInflationPct)
		}
	})
}

func TestRunDetectsInputOnlyInflation(t *testing.T) {
	srv, st := startMockUpstream(t, mockOpts{
		protocol:         "messages",
		rate:             rateClaudeNew,
		inMult:           1.50,
		outMult:          1.0,
		reportThinkField: true,
	})
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "claude-opus-5", 10, mathrand.New(mathrand.NewSource(55)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if st.calls != 5 || !res.ConfirmTurnUsed {
		t.Fatalf("expected 5 calls with T5 confirm, got calls=%d confirm=%v", st.calls, res.ConfirmTurnUsed)
	}
	if res.PayloadStatus != "inflated" || res.Status != "inflated" {
		t.Fatalf("payload=%q status=%q, want inflated", res.PayloadStatus, res.Status)
	}
}

func TestRunClaudeCodeMimicOverhead(t *testing.T) {
	srv, st := startMockUpstream(t, mockOpts{
		protocol:         "messages",
		rate:             rateClaudeNew,
		fixedOverhead:    10,
		reportThinkField: true,
	})
	gw := gateway.Client{
		BaseURL:         srv.URL,
		Key:             "test-key",
		HTTP:            srv.Client(),
		NoRetry:         true,
		ClaudeCodeMimic: true,
	}
	res, err := RunWithRand(context.Background(), gw, "claude-opus-5-5", 10, mathrand.New(mathrand.NewSource(77)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if st.calls != 4 {
		t.Fatalf("calls = %d, want 4", st.calls)
	}
	if res.Status != "normal" {
		t.Fatalf("status = %q, want normal (reason=%s)", res.Status, res.Reason)
	}
	if res.FixedOverhead == nil || *res.FixedOverhead != 10+gateway.DefaultClaudeMimicSystemTokens {
		t.Fatalf("fixed_overhead = %v, want %d", res.FixedOverhead, 10+gateway.DefaultClaudeMimicSystemTokens)
	}
	if !strings.Contains(res.Note, "Claude Code") {
		t.Fatalf("expected mimic note, got: %s", res.Note)
	}
}

func TestRunStopsEarlyOnPermanentAuthError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"invalid key"}}`))
	}))
	defer srv.Close()

	gw := gateway.Client{BaseURL: srv.URL, Key: "bad", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(1)))
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if calls != 1 {
		t.Fatalf("permanent 401 should stop after 1 call, got %d", calls)
	}
	if res.Status != "unknown" {
		t.Fatalf("status = %q, want unknown", res.Status)
	}
}

func TestRunFixedPromptOverheadDoesNotTriggerFalseInflation(t *testing.T) {
	// Fixed +4350 prompt overhead (Codex account pattern) with 1.0x slope must stay normal
	// and cleanly report fixed_overhead without tripping multiplier inflation.
	srv, st := startMockUpstream(t, mockOpts{
		protocol:         "responses",
		rate:             rateGPT,
		fixedOverhead:    4350,
		reportThinkField: true,
	})
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "gpt-6.3-astra", 10, mathrand.New(mathrand.NewSource(42)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if st.calls != 4 {
		t.Fatalf("calls = %d, want 4", st.calls)
	}
	if res.Status != "normal" || res.PayloadStatus != "normal" || res.EchoStatus != "normal" {
		t.Fatalf("fixed overhead falsely flagged: status=%q payload=%q echo=%q reason=%s", res.Status, res.PayloadStatus, res.EchoStatus, res.Reason)
	}
	if res.FixedOverhead == nil || *res.FixedOverhead < 4340 {
		t.Fatalf("fixed_overhead = %v, want ~4350", res.FixedOverhead)
	}
}

func TestRunSilentNonSplitState3(t *testing.T) {
	t.Run("fast_silent_output_1.5x_still_inflated", func(t *testing.T) {
		// Silent non-split endpoint (no thinking_tokens field, no reasoning block, instant FirstByteMs)
		// inflating output 1.5x must still be flagged inflated.
		srv, st := startMockUpstream(t, mockOpts{
			protocol:         "chat",
			rate:             rateGPT,
			inMult:           1.0,
			outMult:          1.50,
			reportThinkField: false,
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "chat", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "gpt-6.3-astra", 10, mathrand.New(mathrand.NewSource(61)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if st.calls != 4 {
			t.Fatalf("calls = %d, want 4", st.calls)
		}
		if res.EchoStatus != "inflated" || res.Status != "inflated" {
			t.Fatalf("fast silent 1.5x output: echo=%q status=%q, want inflated (reason=%s)", res.EchoStatus, res.Status, res.Reason)
		}
	})

	t.Run("slow_reasoning_model_silent_endpoint_capped_to_elevated", func(t *testing.T) {
		// Reasoning-capable model behind a silent non-split proxy with FirstByteMs >= 2500ms
		// and clean input payload is conservatively capped to elevated instead of inflated.
		pctZero := 0.5
		res := Result{
			Status: "unknown",
			Method: MethodName,
			Rounds: []Round{
				{Index: 1, Role: "anchor", Range: "anchor", InputReported: true, ReportedInput: 11, OutputReported: true, ReportedOutput: 6, OutputChars: 18},
				{Index: 2, Role: "generate", Range: "generate", InputReported: true, ReportedInput: 60, OutputReported: true, ReportedOutput: 520, OutputChars: 1650, FirstByteMs: 4200},
				{Index: 3, Role: "echo", Range: "echo", InputReported: true, ReportedInput: 366, DeltaReportedInput: 306, OutputReported: true, ReportedOutput: 2, OutputChars: 2},
				{Index: 4, Role: "payload", Range: "payload", InputReported: true, ReportedInput: 1860, DeltaEstimatedInput: 1490, DeltaReportedInput: 1494, DeltaInputInflationPct: &pctZero, OutputReported: true, ReportedOutput: 2, OutputChars: 2},
			},
		}
		records := []turnRecord{
			{roundIdx: 0, answerText: "Hello, how can I?"},
			{roundIdx: 1, answerText: makeProse(16)},
			{roundIdx: 2, answerText: "OK"},
			{roundIdx: 3, answerText: "OK"},
		}
		summarizeV2(&res, records, "gpt-6.2-sol", rateGPT, false)
		if res.PayloadStatus != "normal" {
			t.Fatalf("payload_status = %q, want normal", res.PayloadStatus)
		}
		if res.EchoStatus != "elevated" || res.Status != "elevated" {
			t.Fatalf("slow silent reasoning model: echo=%q status=%q, want elevated (reason=%s)", res.EchoStatus, res.Status, res.Reason)
		}
	})
}

func TestRunT3DownwardPoolHopAfterT2SpikeNoFalsePositive(t *testing.T) {
	// Live regression (9de90c3b67 / b4ad610904 / bc5bbe109a):
	// T1 on clean shard (overhead=16), T2 jumps to overhead shard (+252 -> 268),
	// T3 returns to clean shard (overhead=16) so dRep is positive (~62 >= minEchoVisibleDelta)
	// yet far below 0.65 * DeltaEstimatedInput (~295). Must flag t3.PoolHop=true, not +2000% inflated.
	srv, _ := startMockUpstream(t, mockOpts{
		protocol:         "responses",
		rate:             rateGPT,
		reportThinkField: true,
		turnOverheadOverride: map[int]int{
			1: 16,
			2: 268,
			3: 16,
			4: 16,
		},
	})
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "gpt-6.2-sol", 10, mathrand.New(mathrand.NewSource(71)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if len(res.Rounds) < 3 || !res.Rounds[2].PoolHop || !res.PoolHopDetected {
		t.Fatalf("expected T3 downward pool_hop detected, got rounds=%+v pool_hop=%v", res.Rounds, res.PoolHopDetected)
	}
	if res.EchoStatus != "pool_hop" || res.Status != "normal" {
		t.Fatalf("echo=%q status=%q, want pool_hop/normal (reason=%s)", res.EchoStatus, res.Status, res.Reason)
	}
	if res.EchoOutputInflationPct != nil {
		t.Fatalf("echo_output_inflation_pct should be nil on pool_hop, got %v", *res.EchoOutputInflationPct)
	}
}

func TestRunHiddenThinkingZeroReportedAndPartialSummarizedThinking(t *testing.T) {
	t.Run("zero_reported_thinking_tokens_does_not_suppress_tiny_turn_detection", func(t *testing.T) {
		// Live regression (3af674d897 / 507d1e9c51):
		// Upstream reports thinking_tokens=0 (ThinkingTokensReported=true) while still billing
		// hidden reasoning tokens inside output_tokens on tiny "OK" turns (55-64 tok).
		srv, _ := startMockUpstream(t, mockOpts{
			protocol:         "messages",
			rate:             rateClaudeNew,
			fixedOverhead:    10,
			reportThinkField: true,
			tinyExtraOut:     map[int]int{1: 42, 2: 900, 3: 58, 4: 64},
		})
		gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "anthropic", HTTP: srv.Client(), NoRetry: true}
		res, err := RunWithRand(context.Background(), gw, "claude-opus-5-5", 10, mathrand.New(mathrand.NewSource(81)))
		if err != nil {
			t.Fatalf("RunWithRand error: %v", err)
		}
		if res.EchoStatus != "unattributed_reasoning" || res.Status != "normal" {
			t.Fatalf("zero-reported hidden thinking misclassified: echo=%q payload=%q status=%q (reason=%s)", res.EchoStatus, res.PayloadStatus, res.Status, res.Reason)
		}
		if res.EchoOutputInflationPct != nil {
			t.Fatalf("expected nil EchoOutputInflationPct for unattributed_reasoning, got %v", *res.EchoOutputInflationPct)
		}
	})

	t.Run("partial_summarized_thinking_tokens_on_normal_payload_is_unattributed", func(t *testing.T) {
		// Live regression (d41e6e9e17):
		// Claude with PayloadStatus="normal" (-1.8%), HasReasoningBlock=true, rep=1355,
		// partial summarized thinking_tokens=373, vis=420 -> must NOT falsely report +134% inflated.
		pctNeg := -1.8
		res := Result{
			Status: "unknown",
			Method: MethodName,
			Rounds: []Round{
				{Index: 1, Role: "anchor", Range: "anchor", InputReported: true, ReportedInput: 10, OutputReported: true, ReportedOutput: 12, OutputChars: 24},
				{Index: 2, Role: "generate", Range: "generate", InputReported: true, ReportedInput: 65, OutputReported: true, ReportedOutput: 1355, OutputChars: 1300, EstimatedOutput: 430, ThinkingTokens: 373, ThinkingTokensReported: true, HasReasoningBlock: true},
				{Index: 3, Role: "echo", Range: "echo", InputReported: true, ReportedInput: 491, DeltaEstimatedInput: 436, DeltaReportedInput: 426, OutputReported: true, ReportedOutput: 3, OutputChars: 2},
				{Index: 4, Role: "payload", Range: "payload", InputReported: true, ReportedInput: 3200, DeltaEstimatedInput: 2760, DeltaReportedInput: 2710, DeltaInputInflationPct: &pctNeg, OutputReported: true, ReportedOutput: 3, OutputChars: 2},
			},
		}
		records := []turnRecord{
			{roundIdx: 0, answerText: "Hello! How can I help?"},
			{roundIdx: 1, answerText: makeProse(12)},
			{roundIdx: 2, answerText: "OK"},
			{roundIdx: 3, answerText: "OK"},
		}
		summarizeV2(&res, records, "claude-opus-5-5", rateClaudeNew, false)
		if res.PayloadStatus != "normal" {
			t.Fatalf("payload_status = %q, want normal", res.PayloadStatus)
		}
		if res.EchoStatus != "unattributed_reasoning" || res.Status != "normal" {
			t.Fatalf("partial summarized thinking misclassified: echo=%q status=%q reason=%s", res.EchoStatus, res.Status, res.Reason)
		}
		if res.EchoOutputInflationPct != nil || !res.Rounds[1].ReasoningUnattributed {
			t.Fatalf("expected nil echo pct and ReasoningUnattributed=true, got pct=%v round=%+v", res.EchoOutputInflationPct, res.Rounds[1])
		}
	})

	t.Run("partial_thinking_does_not_mask_inflated_payload", func(t *testing.T) {
		pctInf := 50.0
		res := Result{
			Status: "unknown",
			Method: MethodName,
			Rounds: []Round{
				{Index: 1, Role: "anchor", Range: "anchor", InputReported: true, ReportedInput: 10, OutputReported: true, ReportedOutput: 12, OutputChars: 24},
				{Index: 2, Role: "generate", Range: "generate", InputReported: true, ReportedInput: 65, OutputReported: true, ReportedOutput: 1355, OutputChars: 1300, EstimatedOutput: 430, ThinkingTokens: 373, ThinkingTokensReported: true, HasReasoningBlock: true},
				{Index: 3, Role: "echo", Range: "echo", InputReported: true, ReportedInput: 491, DeltaEstimatedInput: 436, DeltaReportedInput: 426, OutputReported: true, ReportedOutput: 3, OutputChars: 2},
				{Index: 4, Role: "payload", Range: "payload", InputReported: true, ReportedInput: 4600, DeltaEstimatedInput: 2760, DeltaReportedInput: 4140, DeltaInputInflationPct: &pctInf, OutputReported: true, ReportedOutput: 3, OutputChars: 2},
				{Index: 5, Role: "confirm", Range: "confirm", InputReported: true, ReportedInput: 7100, DeltaEstimatedInput: 1660, DeltaReportedInput: 2490, DeltaInputInflationPct: &pctInf, OutputReported: true, ReportedOutput: 3, OutputChars: 2},
			},
		}
		records := []turnRecord{
			{roundIdx: 0, answerText: "Hello! How can I help?"},
			{roundIdx: 1, answerText: makeProse(12)},
			{roundIdx: 2, answerText: "OK"},
			{roundIdx: 3, answerText: "OK"},
			{roundIdx: 4, answerText: "OK"},
		}
		summarizeV2(&res, records, "claude-opus-5-5", rateClaudeNew, false)
		if res.PayloadStatus != "inflated" || res.Status != "inflated" {
			t.Fatalf("inflated payload must stay inflated: payload=%q echo=%q status=%q", res.PayloadStatus, res.EchoStatus, res.Status)
		}
	})
}
