package identity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
)

type stubClient struct {
	msgFn  func(body map[string]any, beta string) (RawResponse, error)
	chatFn func(path string, body map[string]any) (RawResponse, error)
}

func (s stubClient) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (RawResponse, error) {
	if s.msgFn == nil {
		return RawResponse{Status: 404}, nil
	}
	return s.msgFn(body, beta)
}

func (s stubClient) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (RawResponse, error) {
	if s.chatFn == nil {
		return RawResponse{Status: 404}, nil
	}
	return s.chatFn(path, body)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// buildSyntheticSig builds a minimal valid protobuf thinking signature with
// outer f1=env, f2=sealed_body(f1=header(f8="thinking", optional f6=model)).
func buildSyntheticSig(model string) string {
	var hdr []byte
	// f8 (wt=2): tag = (8<<3)|2 = 0x42
	hdr = append(hdr, 0x42, byte(len("thinking")))
	hdr = append(hdr, []byte("thinking")...)
	if model != "" {
		// f6 (wt=2): tag = (6<<3)|2 = 0x32
		hdr = append(hdr, 0x32, byte(len(model)))
		hdr = append(hdr, []byte(model)...)
	}
	// sealed body: f1 (wt=2) = hdr
	var body []byte
	body = append(body, 0x0a, byte(len(hdr)))
	body = append(body, hdr...)
	// outer: f1 (wt=0) = 4, f2 (wt=2) = body
	var outer []byte
	outer = append(outer, 0x08, 0x04)
	outer = append(outer, 0x12, byte(len(body)))
	outer = append(outer, body...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestClaudeSignatureHeaderDecode(t *testing.T) {
	sig46 := buildSyntheticSig("claude-opus-4-6-20260101")
	h := DecodeSignatureHeader(sig46)
	if h == nil || h.Compact || HeaderModelToCanonical(h.Model) != "anthropic/claude-opus-4.6" {
		t.Fatalf("unexpected decoded header for opus-4-6: %+v", h)
	}
	sigCompact := buildSyntheticSig("")
	hc := DecodeSignatureHeader(sigCompact)
	if hc == nil || !hc.Compact || hc.Model != "" {
		t.Fatalf("expected compact header, got %+v", hc)
	}
}

func TestClaudeIdentityCatchesNamedSwapAndRespectsSanitizedRelay(t *testing.T) {
	// 1. Upstream 400 names sonnet-4-6 while user claimed opus-5-5 -> named_other!
	spoof := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens for claude-sonnet-4-6", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-sonnet-4-6' does not support between_tools"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m1"}`)}, nil
	}}
	v := Run(context.Background(), spoof, "claude-opus-5-5", Options{Protocol: "messages"})
	if v.Status != "named_other" || v.NamedModel != "anthropic/claude-sonnet-4.6" {
		t.Fatalf("expected named_other anthropic/claude-sonnet-4.6, got %+v", v)
	}

	// 2. Parameter-dropping relay accepting both stage-1 probes -> sanitized (never false accusation!).
	sanitizedRelay := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		return RawResponse{Status: 200, Body: []byte(`{"id":"m2"}`)}, nil
	}}
	vs := Run(context.Background(), sanitizedRelay, "claude-opus-5-5", Options{Protocol: "messages"})
	if vs.Status != "sanitized" || !vs.Sanitized {
		t.Fatalf("expected sanitized on param-dropping relay, got %+v", vs)
	}

	// 3. Honest opus-5.5 returning its own named 400 + accepting large max_tokens -> consistent!
	honest := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support between_tools"},
			})}, nil
		}
		if _, ok := body["tool_choice"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support forced tool_choice"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m3"}`)}, nil
	}}
	vh := Run(context.Background(), honest, "claude-opus-5-5", Options{Protocol: "messages", ThinkingSigs: []string{buildSyntheticSig("")}})
	if vh.Status != "consistent" || vh.NamedModel != "anthropic/claude-opus-5.5" {
		t.Fatalf("expected consistent opus-5.5, got %+v", vh)
	}

	// 4. Genuine opus-5.5 behind a relay that scrubs model names from 400s:
	// generic between_tools + generic_v1 forced_tool + accepted temperature + unnamed 128000 cap -> consistent (never falsely accused as fable-5.1 or 4.x cap!).
	scrubbedOpus55 := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "thinking.type: Input does not match any of the expected tags"},
			})}, nil
		}
		if _, ok := body["tool_choice"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": `tool_choice: type "tool" and "any" are not supported for this model`},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m4"}`)}, nil
	}}
	vsc := Run(context.Background(), scrubbedOpus55, "claude-opus-5-5", Options{Protocol: "messages", ThinkingSigs: []string{buildSyntheticSig("")}})
	if vsc.Status != "consistent" || vsc.OutputCap != 128000 {
		t.Fatalf("expected consistent scrubbed opus-5.5 with cap 128000, got %+v", vsc)
	}
	for _, ch := range vsc.Checks {
		if !ch.Pass {
			t.Fatalf("expected all checks passing on scrubbed opus-5.5, got failed check %+v", ch)
		}
	}

	// 5. Claimed opus-5.5 returning unnamed 64000 cap (4.5/haiku tier) must still trigger contradiction!
	downgradedCap := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 64000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m5"}`)}, nil
	}}
	vdc := Run(context.Background(), downgradedCap, "claude-opus-5-5", Options{Protocol: "messages"})
	if vdc.Status != "contradiction" || vdc.OutputCap != 64000 {
		t.Fatalf("expected contradiction on opus-5.5 with 64000 cap, got %+v", vdc)
	}

	// 6. Genuine haiku-5.5 rejecting between_tools + returning unnamed 64000 cap -> consistent!
	haiku55Cap := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 64000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "thinking.type: Input does not match any of the expected tags"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m6"}`)}, nil
	}}
	vh55 := Run(context.Background(), haiku55Cap, "claude-haiku-5-5", Options{Protocol: "messages"})
	if vh55.Status != "consistent" || vh55.OutputCap != 64000 {
		t.Fatalf("expected consistent haiku-5.5 with 64000 cap, got %+v", vh55)
	}

	// 7. Scrubbed/translated opus-5.5 rejecting between_tools, forced_tool, AND temperature
	// ("`temperature` is deprecated for this model.") must stay consistent (never falsely
	// accused as uniquely claude-fable-5.2).
	scrubbedOpus55TempRej := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "Messages 包含不支持的字段（thinking.type）"},
			})}, nil
		}
		if _, ok := body["tool_choice"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "Messages 包含不支持的字段（tool_choice）"},
			})}, nil
		}
		if _, ok := body["temperature"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "`temperature` is deprecated for this model."},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m7"}`)}, nil
	}}
	v7 := Run(context.Background(), scrubbedOpus55TempRej, "claude-opus-5-5", Options{Protocol: "messages", ThinkingSigs: []string{buildSyntheticSig("")}})
	if v7.Status != "consistent" {
		t.Fatalf("expected consistent scrubbed opus-5.5 rejecting temperature, got %+v", v7)
	}
	for _, ch := range v7.Checks {
		if !ch.Pass {
			t.Fatalf("expected all checks passing on scrubbed opus-5.5 rejecting temperature, got %+v", ch)
		}
	}

	// 8. Claude 4.7..5.1 officially deprecate temperature=0.5 (HTTP 400) on 1P:
	// - opus-4-7, opus-4-8, opus-5, sonnet-5, fable-5 (generic between_tools + accepted forced_tool + 400 temperature)
	//   must pass api_behavior and stay consistent (never misclassified as uniquely claude-haiku-5.5).
	// - fable-5-1 (generic between_tools + generic_v1 forced_tool + 400 temperature) must pass api_behavior
	//   and include fable-5.1 in candidates (never excluded as fable-5.2/opus-5.5 only).
	// - Older 4.5 / 4.6 models still accept temperature=0.5, so rejecting temperature must fail api_behavior.
	depTemp1P := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "thinking.type: Input does not match any of the expected tags"},
			})}, nil
		}
		if _, ok := body["temperature"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "`temperature` is deprecated for this model."},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m8"}`)}, nil
	}}
	for _, mdl := range []string{"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-sonnet-5", "claude-fable-5"} {
		vm := Run(context.Background(), depTemp1P, mdl, Options{Protocol: "messages"})
		if vm.Status != "consistent" {
			t.Fatalf("expected consistent for 1P deprecated-temp %s, got %+v", mdl, vm)
		}
		for _, ch := range vm.Checks {
			if ch.Name == "api_behavior" && (!ch.Pass || ch.Skipped) {
				t.Fatalf("expected api_behavior pass for 1P %s, got %+v", mdl, ch)
			}
		}
	}
	vFable51 := Run(context.Background(), scrubbedOpus55TempRej, "claude-fable-5-1", Options{Protocol: "messages"})
	if vFable51.Status != "consistent" {
		t.Fatalf("expected consistent for 1P deprecated-temp claude-fable-5-1, got %+v", vFable51)
	}
	for _, ch := range vFable51.Checks {
		if ch.Name == "api_behavior" && (!ch.Pass || ch.Skipped) {
			t.Fatalf("expected api_behavior pass for 1P claude-fable-5-1, got %+v", ch)
		}
	}
	for _, oldMdl := range []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"} {
		vo := Run(context.Background(), depTemp1P, oldMdl, Options{Protocol: "messages"})
		var beh *Check
		for i := range vo.Checks {
			if vo.Checks[i].Name == "api_behavior" {
				beh = &vo.Checks[i]
			}
		}
		if beh == nil || beh.Pass || beh.Skipped {
			t.Fatalf("expected api_behavior failure when older %s rejects temperature, got %+v (verdict=%+v)", oldMdl, beh, vo)
		}
	}

	// 9. Bedrock/compat fable-5.2 scrubbing 400s and stripping temperature (HTTP 200) + 128000 cap
	// must stay consistent (never falsely accused as uniquely claude-fable-5.1).
	v9 := Run(context.Background(), scrubbedOpus55, "claude-fable-5-2", Options{Protocol: "messages", ThinkingSigs: []string{buildSyntheticSig("")}})
	if v9.Status != "consistent" {
		t.Fatalf("expected consistent scrubbed fable-5.2 with stripped temperature, got %+v", v9)
	}
	for _, ch := range v9.Checks {
		if !ch.Pass {
			t.Fatalf("expected all checks passing on scrubbed fable-5.2, got %+v", ch)
		}
	}
}

func isValidOpenAIEffort(eff string) bool {
	switch eff {
	case "none", "minimal", "low", "medium", "high", "max", "xhigh":
		return true
	default:
		return false
	}
}

func TestOpenAIIdentityCatchesNamedSwapAndSwallowedEffort(t *testing.T) {
	// 1. Upstream 400 names gpt-5.4-2026-03-05 while user claimed gpt-6.2-sol -> named_other!
	spoof := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		eff, _ := body["reasoning_effort"].(string)
		if !isValidOpenAIEffort(eff) {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{"error": map[string]any{"message": fmt.Sprintf("Invalid value: '%s'. Expected one of...", eff)}})}, nil
		}
		switch eff {
		case "max":
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{"error": map[string]any{"message": "Unsupported value: 'max' is not supported with the 'gpt-5.4-2026-03-05' model."}})}, nil
		default:
			return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"completion_tokens": 3}})}, nil
		}
	}}
	v := Run(context.Background(), spoof, "gpt-6.2-sol", Options{})
	if v.Status != "named_other" || v.NamedModel != "openai/gpt-5.4" {
		t.Fatalf("expected named_other openai/gpt-5.4, got %+v", v)
	}

	// 2. Swallowed bogus effort -> swallowed (no false contradiction!).
	swallow := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"completion_tokens": 3}})}, nil
	}}
	vs := Run(context.Background(), swallow, "gpt-6.2-sol", Options{})
	if vs.Status != "swallowed" || !vs.Swallowed {
		t.Fatalf("expected swallowed, got %+v", vs)
	}

	// 3. Honest official 1P API rejecting non-standard effort="max" without dated name
	// must NOT trigger false contradiction (and must only fire 3 probes: bogus, none, max).
	var officialCalls atomic.Int32
	officialAPI := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		officialCalls.Add(1)
		eff, _ := body["reasoning_effort"].(string)
		if !isValidOpenAIEffort(eff) {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid option"}}`)}, nil
		}
		switch eff {
		case "none":
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Reasoning is mandatory for this endpoint"}}`)}, nil
		case "max":
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Unsupported value: 'max' is not supported with this model"}}`)}, nil
		default:
			t.Errorf("unexpected extra chat probe effort=%q", eff)
			return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"completion_tokens": 2}})}, nil
		}
	}}
	vo := Run(context.Background(), officialAPI, "gpt-6.2-sol", Options{})
	if vo.Status != "no_info" || len(vo.Candidates) != 0 {
		t.Fatalf("expected no_info with no false candidates on official 1P gpt-6.2-sol rejecting max, got %+v", vo)
	}
	if got := officialCalls.Load(); got != 3 {
		t.Fatalf("expected exactly 3 probes (bogus/none/max), got %d", got)
	}

	// 4. Honest Codex OAuth gpt-6.2-sol returning reasoning_tokens=0 on max must NOT falsely
	// flag contradiction or accuse openai/gpt-5.6-luna (regression for #95951/#95939/#94933).
	codexZeroMax := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		eff, _ := body["reasoning_effort"].(string)
		if !isValidOpenAIEffort(eff) {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid value"}}`)}, nil
		}
		switch eff {
		case "none":
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Reasoning is mandatory for this endpoint"}}`)}, nil
		default:
			return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"completion_tokens": 2, "completion_tokens_details": map[string]any{"reasoning_tokens": 0}}})}, nil
		}
	}}
	vc := Run(context.Background(), codexZeroMax, "gpt-6.2-sol", Options{})
	if vc.Status != "no_info" || len(vc.Candidates) != 0 {
		t.Fatalf("expected no_info (not contradiction) on Codex gpt-6.2-sol with 0 reasoning on max, got %+v", vc)
	}

	// 5. Upstream 400 explicitly naming the claimed dated snapshot (regression for #39466)
	// must resolve to consistent with NamedModel populated, never contradiction.
	namedSame := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		eff, _ := body["reasoning_effort"].(string)
		if !isValidOpenAIEffort(eff) {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid value"}}`)}, nil
		}
		if eff == "none" {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{"error": map[string]any{"message": "Unsupported value: 'none' is not supported with the 'gpt-6.2-astra-2026-04-01' model."}})}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"completion_tokens": 2}})}, nil
	}}
	vsame := Run(context.Background(), namedSame, "gpt-6.2-astra", Options{})
	if vsame.Status != "consistent" || vsame.NamedModel != "openai/gpt-6.2-astra" || vsame.Strength != "named" {
		t.Fatalf("expected consistent named openai/gpt-6.2-astra, got %+v", vsame)
	}
}

func TestGeminiIdentityCatchesG3Downgrade(t *testing.T) {
	// 1. Claimed gemini-4-neon returning 8 prompt tokens + rejecting oversized max_tokens with cap error -> contradiction!
	fakeG4 := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt > 65536 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"max_tokens exceeds 65536"}}`)}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"prompt_tokens": 8, "completion_tokens": 1}})}, nil
	}}
	v := Run(context.Background(), fakeG4, "gemini-4-neon", Options{})
	if v.Status != "contradiction" || v.ShortTokens == nil || *v.ShortTokens != 8 {
		t.Fatalf("expected contradiction on g3-sized gemini-4-neon, got %+v", v)
	}

	// 2. Genuine gemini-4-neon (40 prompt tokens + accepts >65536) -> consistent!
	realG4 := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"prompt_tokens": 40, "completion_tokens": 1}})}, nil
	}}
	vr := Run(context.Background(), realG4, "gemini-4-neon", Options{})
	if vr.Status != "consistent" {
		t.Fatalf("expected consistent gemini-4-neon, got %+v", vr)
	}

	// 3. Genuine gemini-4-neon behind reverse-proxy/compat relay (no 34-tok wrapper -> short_tokens=12)
	// accepting >65536 -> consistent with soft short_tokens check (never false Gemini 3.x accusation!).
	compatG4 := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 1}})}, nil
	}}
	vc := Run(context.Background(), compatG4, "gemini-4-neon", Options{})
	if vc.Status != "consistent" || vc.ShortTokens == nil || *vc.ShortTokens != 12 {
		t.Fatalf("expected consistent on compat gemini-4-neon with short_tokens=12, got %+v", vc)
	}
	if len(vc.Checks) != 2 || !vc.Checks[0].Soft || vc.Checks[0].Pass || !vc.Checks[1].Pass {
		t.Fatalf("expected soft short_tokens + passing output_cap, got %+v", vc.Checks)
	}

	// 4. Reverse-proxy gemini-4-neon where short_tokens=12 and output_cap times out/502s -> no_info (never contradiction!).
	noCapG4 := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt > 65536 {
			return RawResponse{Status: 504}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 1}})}, nil
	}}
	vn := Run(context.Background(), noCapG4, "gemini-4-neon", Options{})
	if vn.Status != "no_info" {
		t.Fatalf("expected no_info when only soft short_tokens<=12 is observed, got %+v", vn)
	}

	// 5. Unrelated HTTP 400 (e.g. stream=false unsupported) on oversized max_tokens -> skipped, not contradiction!
	unrelated400 := stubClient{chatFn: func(path string, body map[string]any) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt > 65536 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"stream=false is not supported on this endpoint"}}`)}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 1}})}, nil
	}}
	vu := Run(context.Background(), unrelated400, "gemini-4-neon", Options{})
	if vu.Status != "no_info" || !vu.Checks[1].Skipped {
		t.Fatalf("expected skipped output_cap and no_info on unrelated 400, got %+v", vu)
	}
}

func TestClaudeIdentitySplitModelsAndDateNormalization(t *testing.T) {
	// 1. Conflicting behavior 400 errors (between_tools names opus-5-5, forced_tool names sonnet-4-6) -> split!
	splitBehavior := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-opus-5-5' does not support between_tools"},
			})}, nil
		}
		if _, ok := body["tool_choice"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-sonnet-4-6' does not support forced tool_choice"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m1"}`)}, nil
	}}
	vSplit := Run(context.Background(), splitBehavior, "claude-opus-5-5", Options{Protocol: "messages"})
	wantSplit := []string{"anthropic/claude-opus-5.5", "anthropic/claude-sonnet-4.6"}
	if vSplit.Status != "split" || vSplit.Strength != "named" || !reflect.DeepEqual(vSplit.SplitModels, wantSplit) || !reflect.DeepEqual(vSplit.Candidates, wantSplit) {
		t.Fatalf("expected split %v, got %+v", wantSplit, vSplit)
	}

	// 2. Conflict between behavior 400, output_cap 400, and thinking signature -> split with all 3 sorted!
	splitMulti := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 64000, which is the maximum allowed number of output tokens for claude-haiku-4-5-20251001", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-opus-5-5' does not support between_tools"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m2"}`)}, nil
	}}
	vMulti := Run(context.Background(), splitMulti, "claude-opus-5-5", Options{
		Protocol:     "messages",
		ThinkingSigs: []string{buildSyntheticSig("claude-sonnet-4-6-20260205")},
	})
	wantMulti := []string{"anthropic/claude-haiku-4.5", "anthropic/claude-opus-5.5", "anthropic/claude-sonnet-4.6"}
	if vMulti.Status != "split" || !reflect.DeepEqual(vMulti.SplitModels, wantMulti) {
		t.Fatalf("expected 3-way split %v, got %+v", wantMulti, vMulti)
	}

	// 3. Negative: same model with different YYYYMMDD date suffixes normalizes to one canonical model -> consistent!
	sameModelDiffDate := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens for claude-opus-4-6-20260205", mt)},
			})}, nil
		}
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-opus-4-6-20260115' does not support between_tools"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m3"}`)}, nil
	}}
	vSame := Run(context.Background(), sameModelDiffDate, "claude-opus-4-6", Options{
		Protocol:     "messages",
		ThinkingSigs: []string{buildSyntheticSig("claude-opus-4-6-20260101")},
	})
	if vSame.Status != "consistent" || len(vSame.SplitModels) != 0 || vSame.NamedModel != "anthropic/claude-opus-4.6" {
		t.Fatalf("same model with different date suffixes must not split: %+v", vSame)
	}
}

func TestClaude56IdentityBehaviorAndOutputCap(t *testing.T) {
	// 1. Honest opus-5-6 & sonnet-5-6 rejecting between_tools + forced_tool + temperature
	// with 128000 cap (or silent 200 cap) must PASS both api_behavior and output_cap.
	behavior1P := func(cap200 bool) stubClient {
		return stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
			if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
				if cap200 {
					return RawResponse{Status: 200, Body: []byte(`{"id":"mcap"}`)}, nil
				}
				return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
					"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens", mt)},
				})}, nil
			}
			if _, ok := body["thinking"]; ok {
				return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
					"error": map[string]any{"message": "thinking.type: Input does not match any of the expected tags"},
				})}, nil
			}
			if _, ok := body["tool_choice"]; ok {
				return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
					"error": map[string]any{"message": `tool_choice: type "tool" and "any" are not supported for this model`},
				})}, nil
			}
			if _, ok := body["temperature"]; ok {
				return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
					"error": map[string]any{"message": "`temperature` is deprecated for this model."},
				})}, nil
			}
			return RawResponse{Status: 200, Body: []byte(`{"id":"mok"}`)}, nil
		}}
	}
	for _, mdl := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		for _, cap200 := range []bool{false, true} {
			v := Run(context.Background(), behavior1P(cap200), mdl, Options{Protocol: "messages", ThinkingSigs: []string{buildSyntheticSig("")}})
			if v.Status != "consistent" {
				t.Fatalf("%s (cap200=%v): expected consistent, got %+v", mdl, cap200, v)
			}
			for _, ch := range v.Checks {
				if !ch.Pass {
					t.Fatalf("%s (cap200=%v): check %s failed: %+v", mdl, cap200, ch.Name, ch)
				}
			}
		}
	}

	// 2. Positive detection: downgraded opus-5-6 returning 64000 cap must still trigger contradiction.
	downgraded64k := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 64000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m64k"}`)}, nil
	}}
	vd := Run(context.Background(), downgraded64k, "claude-opus-5-6", Options{Protocol: "messages"})
	if vd.Status != "contradiction" || vd.OutputCap != 64000 {
		t.Fatalf("opus-5-6 with 64000 cap must trigger contradiction: %+v", vd)
	}
}

func TestClaudeIdentityBetweenToolsStripAndCapClampAntiFP(t *testing.T) {
	// 1. Negative (anti-FP for #99663/#92083/#94054/#91885): proxy strips
	// thinking.type="between_tools" (HTTP 200) while returning an unnamed 400 on
	// forced_tool (and 200 or unnamed 400 on temperature). Must NOT falsely pin
	// anthropic/claude-sonnet-5.5 or emit contradiction for opus-5-5 / opus-5-6 /
	// sonnet-5-6 / fable-5-2 / sonnet-5-5.
	for _, tempStatus := range []int{200, 400} {
		var tempCalled atomic.Int32
		stripBetweenTools := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
			if _, ok := body["thinking"]; ok {
				return RawResponse{Status: 200, Body: []byte(`{"id":"m-bt"}`)}, nil
			}
			if _, ok := body["tool_choice"]; ok {
				return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
					"error": map[string]any{"message": "Thinking may not be enabled when tool_choice forces tool use"},
				})}, nil
			}
			if _, ok := body["temperature"]; ok {
				tempCalled.Add(1)
				if tempStatus == 400 {
					return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
						"error": map[string]any{"message": "`temperature` is deprecated for this model."},
					})}, nil
				}
				return RawResponse{Status: 200, Body: []byte(`{"id":"m-temp"}`)}, nil
			}
			return RawResponse{Status: 200, Body: []byte(`{"id":"m-cap"}`)}, nil
		}}
		for _, mdl := range []string{"claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-6", "claude-fable-5-2", "claude-sonnet-5-5"} {
			v := Run(context.Background(), stripBetweenTools, mdl, Options{
				Protocol:     "messages",
				ThinkingSigs: []string{buildSyntheticSig("")},
			})
			if v.Status != "consistent" {
				t.Fatalf("%s (temp=%d): expected consistent, got %+v", mdl, tempStatus, v)
			}
			for _, ch := range v.Checks {
				if ch.Name == "api_behavior" && (!ch.Pass || ch.Skipped) {
					t.Fatalf("%s (temp=%d): expected api_behavior pass, got %+v", mdl, tempStatus, ch)
				}
			}
		}
		if tempCalled.Load() != 5 {
			t.Fatalf("temp=%d: expected Stage 2 temperature probe to run 5 times, got %d", tempStatus, tempCalled.Load())
		}
	}

	// 2. Positive: when between_tools is stripped (200) and forced_tool returns an
	// unnamed 400, Stage 2 temperature probe still catches an explicit named 400 swap!
	namedTempSwap := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 200, Body: []byte(`{"id":"m-bt"}`)}, nil
		}
		if _, ok := body["tool_choice"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "tool_choice rejected"},
			})}, nil
		}
		if _, ok := body["temperature"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "'claude-sonnet-5-5' does not support temperature"},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m-cap"}`)}, nil
	}}
	vSwap := Run(context.Background(), namedTempSwap, "claude-opus-5-5", Options{Protocol: "messages"})
	if vSwap.Status != "named_other" || vSwap.NamedModel != "anthropic/claude-sonnet-5.5" {
		t.Fatalf("expected named_other anthropic/claude-sonnet-5.5 on Stage 2 named 400, got %+v", vSwap)
	}

	// 3. Negative (anti-FP for #98303/#84796/#70233): parameter-sanitizing relay
	// returning HTTP 200 on all probes (including clamped max_tokens) must report
	// sanitized (never contradiction cap=0) for Claude 4.x models as well as 5.x.
	sanitizedAll200 := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		return RawResponse{Status: 200, Body: []byte(`{"id":"m-san"}`)}, nil
	}}
	for _, mdl := range []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-opus-4-8", "claude-haiku-4-5"} {
		vs := Run(context.Background(), sanitizedAll200, mdl, Options{Protocol: "messages"})
		if vs.Status != "sanitized" || !vs.Sanitized {
			t.Fatalf("%s on sanitized relay: expected sanitized, got %+v", mdl, vs)
		}
		var capCh *Check
		for i := range vs.Checks {
			if vs.Checks[i].Name == "output_cap" {
				capCh = &vs.Checks[i]
			}
		}
		if capCh == nil || !capCh.Skipped {
			t.Fatalf("%s on sanitized relay: expected output_cap skipped, got %+v", mdl, capCh)
		}
	}

	// 4. Negative: non-sanitized Claude 4.8 gateway that clamps oversized max_tokens
	// (HTTP 200, cap=0) must mark output_cap as soft reference and never emit
	// false contradiction (cap=0).
	clamped48 := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if _, ok := body["thinking"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "thinking.type: Input does not match any of the expected tags"},
			})}, nil
		}
		if _, ok := body["temperature"]; ok {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": "`temperature` is deprecated for this model."},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m-48"}`)}, nil
	}}
	v48 := Run(context.Background(), clamped48, "claude-opus-4-8", Options{Protocol: "messages"})
	if v48.Status == "contradiction" {
		t.Fatalf("claude-opus-4-8 with HTTP 200 clamped max_tokens must not emit contradiction: %+v", v48)
	}
	var cap48 *Check
	for i := range v48.Checks {
		if v48.Checks[i].Name == "output_cap" {
			cap48 = &v48.Checks[i]
		}
	}
	if cap48 == nil || !cap48.Soft || cap48.Pass {
		t.Fatalf("claude-opus-4-8 clamped 200 output_cap expected soft reference, got %+v", cap48)
	}

	// 5. Positive: explicit 400 output_cap=128000 on claimed claude-haiku-5-5 (64000 tier)
	// must STILL trigger contradiction.
	haikuWrongCap := stubClient{msgFn: func(body map[string]any, beta string) (RawResponse, error) {
		if mt, _ := body["max_tokens"].(int); mt >= 2000000 {
			return RawResponse{Status: 400, Body: mustJSON(t, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("max_tokens: %d > 128000, which is the maximum allowed number of output tokens", mt)},
			})}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"id":"m-h55"}`)}, nil
	}}
	vh := Run(context.Background(), haikuWrongCap, "claude-haiku-5-5", Options{Protocol: "messages"})
	if vh.Status != "contradiction" || vh.OutputCap != 128000 {
		t.Fatalf("claude-haiku-5-5 with explicit 128000 cap must trigger contradiction, got %+v", vh)
	}
}
