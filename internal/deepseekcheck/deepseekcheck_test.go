package deepseekcheck

import (
	"context"
	"encoding/json"
	"testing"
)

type stubClient struct {
	fn func(path string, body map[string]any) (RawResponse, error)
}

func (s stubClient) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (RawResponse, error) {
	return s.fn(path, body)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRunDetectsOfficialDeepSeekChannel(t *testing.T) {
	c := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 200, Body: []byte(`{"results":[{"title":"DeepSeek","site_icon":"https://cdn.deepseek.com/site-icons/x"}]}`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid temperature value, the valid range of temperature is [0, 2] (request_id: 6646716a-4328-46d5-9620-7d294cdb72f0)","type":"invalid_request_error"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid top_p value, the valid range of top_p is (0, 1.0] (request_id: da33c72a-7a24-475f-86d8-3cd046819aa8)","type":"invalid_request_error"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid n value (currently only n = 1 is supported) (request_id: 90d24247-83b8-4793-a561-16749ee8fb1a)","type":"invalid_request_error"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid max_tokens value, the valid range of max_tokens is [1, 393216] (request_id: 641781b2-12a7-4d68-a457-8d1817d67e71)","type":"invalid_request_error"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"dc8f541c-44e1-427c-9df0-05812a930688","object":"chat.completion.chunk","created":1796237771,"model":"deepseek-v4-pro","system_fingerprint":"d400d062347a13495558bb956f2a0a0c","choices":[{"index":0,"delta":{"content":"323","reasoning_content":null},"logprobs":null,"finish_reason":null}]}`,
					`{"id":"dc8f541c-44e1-427c-9df0-05812a930688","object":"chat.completion.chunk","created":1796237771,"model":"deepseek-v4-pro","system_fingerprint":"d400d062347a13495558bb956f2a0a0c","choices":[{"index":0,"delta":{"content":"","reasoning_content":null},"logprobs":null,"finish_reason":"stop"}],"usage":{"prompt_tokens":95,"completion_tokens":20,"total_tokens":115,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":95}}`,
					`[DONE]`,
				},
			}, nil
		}
		if _, hasTools := body["tools"]; hasTools {
			return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
				"id": "92c232a2-50b6-4286-b865-6e9458333b4a", "system_fingerprint": "d400d062347a13495558bb956f2a0a0c",
				"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{map[string]any{"id": "call_00_BapzbV0rsAhcf0FTuhtR8210"}}}}},
			})}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "604e6a9d-58a8-4a4d-8f8c-2545a562c19f", "system_fingerprint": "d400d062347a13495558bb956f2a0a0c",
			"choices": []any{map[string]any{
				"message": map[string]any{"role": "assistant", "content": "Paris"},
				"logprobs": map[string]any{
					"reasoning_content": []any{map[string]any{
						"token": "We", "logprob": -0.0001, "bytes": []int{87, 101},
						"top_logprobs": []any{map[string]any{"token": "We", "logprob": -0.0001, "bytes": []int{87, 101}}},
					}},
				},
			}},
			"usage": map[string]any{
				"prompt_tokens": 94, "completion_tokens": 24, "total_tokens": 118,
				"prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 94,
				"prompt_tokens_details": map[string]int{"cached_tokens": 0},
			},
		})}, nil
	}}

	v := Run(context.Background(), c, "deepseek-v4-pro", Options{}, 20)
	if v.Status != "official" || v.Official == nil || !*v.Official {
		t.Fatalf("expected official verdict, got %+v", v)
	}
	if v.HardPassed != 6 || v.HardTotal != 6 || v.Passed != 7 || v.Total != 7 {
		t.Fatalf("unexpected counts: %+v", v)
	}
}

func TestRunCatchesUnofficialReverseProxyWithSoftland(t *testing.T) {
	c := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`404 page not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 200, Body: []byte(`{"_bad_request_softland":true,"id":"badreq-1796238332039433470","choices":[{"message":{"content":"（请求参数有误，请检查后重试。）"}}]}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 200, Body: []byte(`{"_bad_request_softland":true,"id":"badreq-1796238324104777922","choices":[{"message":{"content":"（请求参数有误，请检查后重试。）"}}]}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 200, Body: []byte(`{"id":"181601df-925e-43e5-8132-f0f077b7e877","system_fingerprint":"b4c47456e81da881a4ebf6d959d5e748","choices":[{"message":{"content":""}}]}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 500, Body: []byte(`{"error":{"message":"Upstream gateway error","type":"api_error"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"ec1e0052-2103-478e-9a82-ca18d68e28d8","system_fingerprint":"b4c47456e81da881a4ebf6d959d5e748","object":"chat.completion.chunk","created":1796237800,"model":"deepseek-v4-pro","choices":[{"index":0,"delta":{"content":"323"},"finish_reason":null}]}`,
					`{"choices":[{"delta":{"content":""},"finish_reason":"stop","index":0}],"created":1796237800,"id":"ec1e0052-2103-478e-9a82-ca18d68e28d8","model":"deepseek-v4-pro","object":"chat.completion.chunk","system_fingerprint":"b4c47456e81da881a4ebf6d959d5e748","usage":{"completion_tokens":22,"prompt_tokens":95,"prompt_tokens_details":{"cached_tokens":0},"total_tokens":117}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "e58600c1-5e80-4bb8-b885-30d3cbf7b4ce", "system_fingerprint": "6a11befebaeef44d9746cc87bc95bbeb",
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Paris"}, "logprobs": nil}},
			"usage":   map[string]any{"prompt_tokens": 46, "completion_tokens": 14, "total_tokens": 60, "prompt_tokens_details": map[string]int{"cached_tokens": 0}},
		})}, nil
	}}

	v := Run(context.Background(), c, "deepseek-v4.1-flash", Options{ToolCallID: "call_7b243a4b24a74456aebedf44"}, 20)
	if v.Status != "unofficial" || v.Official == nil || *v.Official || !v.SoftlandDetected {
		t.Fatalf("expected unofficial verdict with softland, got %+v", v)
	}
	if v.HardPassed != 0 || v.HardTotal != 5 {
		t.Fatalf("expected 0/5 hard checks passing, got %d/%d (%+v)", v.HardPassed, v.HardTotal, v.Checks)
	}
}

func TestRunOfficialRelayWithoutSearchAndRotatedFingerprintStillOfficial(t *testing.T) {
	c := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid temperature value, the valid range of temperature is [0, 2] (request_id: 11111111-1111-1111-1111-111111111111)"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid top_p value, the valid range of top_p is (0, 1.0] (request_id: 22222222-2222-2222-2222-222222222222)"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid n value (currently only n = 1 is supported) (request_id: 33333333-3333-3333-3333-333333333333)"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid max_tokens value, the valid range of max_tokens is [1, 393216] (request_id: 44444444-4444-4444-4444-444444444444)"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","system_fingerprint":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","choices":[{"index":0,"delta":{"content":"323"},"logprobs":null,"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "1", "system_fingerprint": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "Paris"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "Paris", "logprob": 0.0, "bytes": []int{80, 97, 114, 105, 115}, "top_logprobs": []any{map[string]any{"token": "Paris", "logprob": 0.0}}}}},
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 20},
		})}, nil
	}}

	v := Run(context.Background(), c, "deepseek-v4-pro", Options{ToolCallID: "call_00_AbCdEfGh12345678"}, 20)
	if v.Status != "official" || v.Official == nil || !*v.Official {
		t.Fatalf("official chat-only relay with rotated 32-hex fp must remain official: %+v", v)
	}
	if v.HardPassed != 5 || v.HardTotal != 5 {
		t.Fatalf("expected 5/5 hard checks passing, got %d/%d", v.HardPassed, v.HardTotal)
	}
}

func TestRunOfficialRelayWithRewritten400AndFPProdFormat(t *testing.T) {
	const fp = "fp_ffc7281d48_prod1017_fp8_kvcache"
	c := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"bad request"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"bad request"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"bad request"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"bad request"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","system_fingerprint":"` + fp + `","choices":[{"index":0,"delta":{"content":"323"},"logprobs":null,"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "1", "system_fingerprint": fp,
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "Paris"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "Paris", "logprob": 0.0, "bytes": []int{80, 97, 114, 105, 115}, "top_logprobs": []any{map[string]any{"token": "Paris", "logprob": 0.0}}}}},
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 20},
		})}, nil
	}}

	v := Run(context.Background(), c, "deepseek-v4.1-flash", Options{ToolCallID: "call_00_AbCdEfGh12345678"}, 20)
	if v.Status != "official" || v.Official == nil || !*v.Official {
		t.Fatalf("official relay with rewritten 400 + fp_*_prod* should remain official: %+v", v)
	}
	if v.HardPassed != 5 || v.HardTotal != 5 {
		t.Fatalf("expected 5/5 hard checks passing, got %d/%d (%+v)", v.HardPassed, v.HardTotal, v.Checks)
	}

	// Without static snapshot, fp_*_prod* passes as soft; garbage still hard-fails.
	noSnap := evalSystemFingerprint(fp, "", RawResponse{Status: 200}, nil, RawResponse{Status: 200}, nil)
	if !noSnap.Pass || !noSnap.Soft {
		t.Fatalf("fp_*_prod* without snapshot should pass soft: %+v", noSnap)
	}
	badFP := evalSystemFingerprint("custom-proxy-fp", "", RawResponse{Status: 200}, nil, RawResponse{Status: 200}, nil)
	if badFP.Pass || badFP.Soft {
		t.Fatalf("non-official fingerprint must hard-fail: %+v", badFP)
	}
}

func TestRunSkipsDeadEndpointsAndAnthropicProtocolWithoutFalseUnofficial(t *testing.T) {
	// 1. SkippedProtocolVerdict for Anthropic Messages endpoints: unknown status, all checks skipped.
	sv := SkippedProtocolVerdict("messages")
	if sv.Status != "unknown" || sv.Official != nil || sv.HardTotal != 0 || len(sv.Checks) == 0 {
		t.Fatalf("unexpected SkippedProtocolVerdict: %+v", sv)
	}
	for _, c := range sv.Checks {
		if !c.Skipped || c.Pass {
			t.Fatalf("all checks in SkippedProtocolVerdict must be skipped: %+v", c)
		}
	}

	// 2. Dead/billing HTTP 401/402/403/404 endpoints must skip all hard checks (unknown, never unofficial).
	for _, status := range []int{401, 402, 403, 404} {
		c := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
			return RawResponse{Status: status, Body: []byte(`{"error":{"message":"route, auth, or balance rejected"}}`)}, nil
		}}
		v := Run(context.Background(), c, "deepseek-flash", Options{}, 20)
		if v.Status != "unknown" || v.Official != nil || v.HardTotal != 0 {
			t.Fatalf("HTTP %d dead channel must yield unknown/0 hard checks, got %+v", status, v)
		}
		for _, ck := range v.Checks {
			if !ck.Soft && (!ck.Skipped || ck.Pass) {
				t.Fatalf("HTTP %d: hard check %s should be skipped, got %+v", status, ck.Name, ck)
			}
			if status == 402 && ck.Name == "native_search" && !ck.Skipped {
				t.Fatalf("HTTP 402: native_search should be skipped, got %+v", ck)
			}
		}
	}

	// 2b. Partial billing/non-200 baseline (logprobs=400, sse=402, reused official tool_call_id):
	// sse_wire, param_strictness, usage_cache_fields, and system_fingerprint must all skip rather than
	// triple-penalizing into unofficial when zero HTTP 200 chat responses were received.
	partial402Client := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{Status: 402, Body: []byte(`{"error":{"message":"Insufficient Balance"}}`), Err: "HTTP 402"}, nil
		}
		return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"logprobs unsupported"}}`), Err: "HTTP 400"}, nil
	}}
	v402 := Run(context.Background(), partial402Client, "deepseek-v4.1-flash", Options{ToolCallID: "call_00_FKyMHw3e6C9RMkjoQXP42138"}, 20)
	if v402.Status != "suspicious" || v402.Official != nil || v402.HardPassed != 1 || v402.HardTotal != 2 {
		t.Fatalf("logprobs=400 + sse=402 + official tool_call_id must yield suspicious 1/2 (not unofficial 1/4), got %+v", v402)
	}
	for _, ck := range v402.Checks {
		switch ck.Name {
		case "sse_wire", "system_fingerprint", "param_strictness", "usage_cache_fields":
			if !ck.Skipped {
				t.Fatalf("expected %s skipped when zero HTTP 200 baselines exist, got %+v", ck.Name, ck)
			}
		case "logprobs":
			if ck.Skipped || ck.Pass {
				t.Fatalf("expected logprobs hard fail on HTTP 400, got %+v", ck)
			}
		case "tool_call_id":
			if ck.Skipped || !ck.Pass {
				t.Fatalf("expected reused official tool_call_id to pass, got %+v", ck)
			}
		}
	}

	// 2c. Positive guard: when SSE returns HTTP 200 without system_fingerprint (even if logprobs=400),
	// system_fingerprint must STILL hard-fail so third-party proxies keep being caught.
	thirdPartySSE200 := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"323"},"finish_reason":"stop"}]}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"logprobs unsupported"}}`), Err: "HTTP 400"}, nil
	}}
	v3p := Run(context.Background(), thirdPartySSE200, "deepseek-v4.1-flash", Options{ToolCallID: "call_edcfc2b53d154d4ebab1abfc"}, 20)
	if v3p.Status != "unofficial" || v3p.Official == nil || *v3p.Official {
		t.Fatalf("3P proxy returning SSE 200 without system_fingerprint must still be unofficial, got %+v", v3p)
	}
	for _, ck := range v3p.Checks {
		if ck.Name == "system_fingerprint" && (ck.Skipped || ck.Pass) {
			t.Fatalf("expected system_fingerprint to hard-fail when SSE returned HTTP 200 without fp, got %+v", ck)
		}
	}

	// 3. All-400 dead endpoints (invalid model name with request_id, or MissingSessionID)
	// must skip logprobs/sse_wire/system_fingerprint AND param_strictness (never falsely pass 4/4!).
	dead400Bodies := []string{
		`{"error":{"message":"The supported API model names are deepseek-flash, deepseek-v4-pro (request_id: 6646716a-4328-46d5-9620-7d294cdb72f0)","type":"invalid_request_error"}}`,
		`{"error":{"message":"MissingSessionID: session_id header required","type":"invalid_request_error"}}`,
	}
	for _, body := range dead400Bodies {
		c := stubClient{fn: func(path string, req map[string]any) (RawResponse, error) {
			return RawResponse{Status: 400, Body: []byte(body), Err: body}, nil
		}}
		v := Run(context.Background(), c, "deepseek-v4.1-flash-1214", Options{}, 20)
		if v.Status != "unknown" || v.Official != nil || v.HardTotal != 0 {
			t.Fatalf("all-400 dead channel (%s) must yield unknown/0 hard checks, got %+v", body, v)
		}
		for _, ck := range v.Checks {
			if !ck.Soft && (!ck.Skipped || ck.Pass) {
				t.Fatalf("all-400 dead channel: hard check %s should be skipped, got %+v", ck.Name, ck)
			}
		}
	}
}

func TestAntiSpoofingHardening(t *testing.T) {
	// 1. tool_call_id strictness: genuine call_00_ / call_00_ET_ mixed-case pass;
	// call_0_<hex> (#31625) and all-lowercase call_00_<hex> fail.
	validIDs := []string{
		"call_00_BapzbV0rsAhcf0FTuhtR8210",
		"call_00_ET_AbCdEfGhIjKlMnOp1234",
		"call_00_FKyMHw3e6C9RMkjoQXP42138",
	}
	for _, id := range validIDs {
		ck := evalToolCallID(id, false, RawResponse{}, nil)
		if !ck.Pass {
			t.Fatalf("genuine official tool_call_id %s must pass, got %+v", id, ck)
		}
	}
	forgedIDs := []string{
		"call_0_b4ed179a85c07c2469b3e883",  // single-zero hex (#31625)
		"call_00_b4ed179a85c07c2469b3e883", // all-lowercase hex
		"call_00_ABCDEFGH12345678901234",   // all-uppercase
		"call_7b243a4b24a74456aebedf44",    // missing 00_
	}
	for _, id := range forgedIDs {
		ck := evalToolCallID(id, false, RawResponse{}, nil)
		if ck.Pass || ck.Skipped {
			t.Fatalf("forged tool_call_id %s must hard-fail, got %+v", id, ck)
		}
	}

	// 2. logprobs physics & math validation:
	// 2a. Over-budget 34 tokens vs max_tokens=24 (#31625) must fail.
	many := make([]map[string]any, 34)
	for i := range many {
		many[i] = map[string]any{"token": "a", "logprob": -0.1, "bytes": []int{97}, "top_logprobs": []any{map[string]any{"token": "a", "logprob": -0.1}}}
	}
	overBudget := evalLogprobs(RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
		"choices": []any{map[string]any{
			"message":  map[string]any{"content": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			"logprobs": map[string]any{"content": many},
		}},
	})}, nil)
	if overBudget.Pass {
		t.Fatalf("34 logprob tokens for max_tokens=24 must fail: %+v", overBudget)
	}

	// 2b. Impossible positive logprob, unsorted top_logprobs, prob sum > 1, mismatched bytes, mismatched message content.
	badCases := []struct {
		name string
		body map[string]any
	}{
		{"positive_logprob", map[string]any{
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "42", "logprob": 0.5, "bytes": []int{52, 50}}}},
			}},
		}},
		{"unsorted_top_logprobs", map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{
					"token": "42", "logprob": -0.5, "bytes": []int{52, 50},
					"top_logprobs": []any{
						map[string]any{"token": "41", "logprob": -0.9},
						map[string]any{"token": "42", "logprob": -0.5},
					},
				}}},
			}},
		}},
		{"prob_sum_exceeds_one", map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{
					"token": "42", "logprob": -0.1, "bytes": []int{52, 50},
					"top_logprobs": []any{
						map[string]any{"token": "42", "logprob": -0.1},
						map[string]any{"token": "43", "logprob": -0.2},
					},
				}}},
			}},
		}},
		{"bytes_mismatch", map[string]any{
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "42", "logprob": -0.1, "bytes": []int{65, 66}}}},
			}},
		}},
		{"content_text_mismatch", map[string]any{
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "67"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "Paris", "logprob": -0.01, "bytes": []int{80, 97, 114, 105, 115}}}},
			}},
		}},
	}
	for _, tc := range badCases {
		ck := evalLogprobs(RawResponse{Status: 200, Body: mustJSON(t, tc.body)}, nil)
		if ck.Pass {
			t.Fatalf("case %s must fail evalLogprobs, got %+v", tc.name, ck)
		}
	}

	// 2c. Partial split UTF-8 BPE token (containing U+FFFD) must NOT false-fail.
	splitUTF8 := evalLogprobs(RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"content": "中"},
			"logprobs": map[string]any{"content": []any{
				map[string]any{"token": "\ufffd", "logprob": -0.05, "bytes": []int{228, 184}},
				map[string]any{"token": "\ufffd", "logprob": -0.01, "bytes": []int{173}},
			}},
		}},
	})}, nil)
	if !splitUTF8.Pass {
		t.Fatalf("valid split UTF-8 BPE token must not false-fail: %+v", splitUTF8)
	}

	// 3. Composite spoofing downgrade: NO request_id on 400 AND SSE stripped logprobs -> suspicious!
	spoofAdapter := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid temperature value, valid range [0, 2]"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid top_p value, valid range (0, 1.0]"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid n value (only n = 1)"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid max_tokens value, range [1, 393216]"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","system_fingerprint":"73542ed2c8053d571c85d712aa4ac397","choices":[{"index":0,"delta":{"content":"323"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "1", "system_fingerprint": "73542ed2c8053d571c85d712aa4ac397",
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "42", "logprob": -0.001, "bytes": []int{52, 50}, "top_logprobs": []any{map[string]any{"token": "42", "logprob": -0.001}}}}},
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 20},
		})}, nil
	}}
	vSpoof := Run(context.Background(), spoofAdapter, "deepseek-v4.1-flash", Options{ToolCallID: "call_00_AbCdEfGh12345678"}, 20)
	if vSpoof.Status != "suspicious" || vSpoof.Official != nil {
		t.Fatalf("missing request_id + stripped SSE logprobs without /tools/search must downgrade to suspicious, got %+v", vSpoof)
	}

	// 4. Legitimate relay stripping ONLY SSE logprobs (while keeping official request_id) stays official.
	legitSSEStripped := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid temperature value [0, 2] (request_id: 11111111-1111-1111-1111-111111111111)"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid top_p value (0, 1.0] (request_id: 22222222-2222-2222-2222-222222222222)"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid n value (only n = 1) (request_id: 33333333-3333-3333-3333-333333333333)"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid max_tokens value [1, 393216] (request_id: 44444444-4444-4444-4444-444444444444)"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","system_fingerprint":"73542ed2c8053d571c85d712aa4ac397","choices":[{"index":0,"delta":{"content":"323"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "1", "system_fingerprint": "73542ed2c8053d571c85d712aa4ac397",
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "42", "logprob": -0.001, "bytes": []int{52, 50}, "top_logprobs": []any{map[string]any{"token": "42", "logprob": -0.001}}}}},
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 20},
		})}, nil
	}}
	vLegit := Run(context.Background(), legitSSEStripped, "deepseek-v4.1-flash", Options{ToolCallID: "call_00_AbCdEfGh12345678"}, 20)
	if vLegit.Status != "official" || vLegit.Official == nil || !*vLegit.Official {
		t.Fatalf("legitimate official relay with request_id + stripped SSE logprobs must remain official, got %+v", vLegit)
	}
}

func TestParamStrictnessSkipsThinStrict400UnderRateLimits(t *testing.T) {
	// 1. Official channel where 1/4 invalid-param probe returns official 400 and 3/4 hit HTTP 429:
	// param_strictness must be Skipped (inconclusive), NOT hard-failed, so the official channel stays official.
	rateLimitedOfficial := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if path == "/tools/search" {
			return RawResponse{Status: 404, Body: []byte(`not found`)}, nil
		}
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"Invalid temperature value [0, 2] (request_id: 11111111-1111-1111-1111-111111111111)"}}`)}, nil
		}
		if tp, ok := body["top_p"].(int); ok && tp > 1 {
			return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"rate limit"}}`)}, nil
		}
		if n, ok := body["n"].(int); ok && n > 1 {
			return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"rate limit"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"rate limit"}}`)}, nil
		}
		if stream, _ := body["stream"].(bool); stream {
			return RawResponse{
				Status: 200,
				SSEData: []string{
					`{"id":"1","object":"chat.completion.chunk","system_fingerprint":"73542ed2c8053d571c85d712aa4ac397","choices":[{"index":0,"delta":{"content":"323"},"logprobs":null,"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 200, Body: mustJSON(t, map[string]any{
			"id": "1", "system_fingerprint": "73542ed2c8053d571c85d712aa4ac397",
			"choices": []any{map[string]any{
				"message":  map[string]any{"content": "42"},
				"logprobs": map[string]any{"content": []any{map[string]any{"token": "42", "logprob": -0.001, "bytes": []int{52, 50}, "top_logprobs": []any{map[string]any{"token": "42", "logprob": -0.001}}}}},
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "prompt_cache_hit_tokens": 0, "prompt_cache_miss_tokens": 20},
		})}, nil
	}}
	vOfficial := Run(context.Background(), rateLimitedOfficial, "deepseek-v4.1-flash", Options{ToolCallID: "call_00_AbCdEfGh12345678"}, 20)
	if vOfficial.Status != "official" || vOfficial.Official == nil || !*vOfficial.Official || vOfficial.HardPassed != 5 || vOfficial.HardTotal != 5 {
		t.Fatalf("official channel with 1/4 strict 400 + 3/4 HTTP 429 must skip param_strictness and stay official (5/5), got %+v", vOfficial)
	}
	for _, ck := range vOfficial.Checks {
		if ck.Name == "param_strictness" && (!ck.Skipped || ck.Pass) {
			t.Fatalf("param_strictness should be skipped on 1/1 strict 400 + 3x429, got %+v", ck)
		}
	}

	// 2. Gateway-rewritten 400 on 2/4 probes + 2/4 HTTP 429 must also skip rather than hard-fail.
	rewrittenTwo := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"bad request"}}`)}, nil
		}
		if mt, ok := body["max_tokens"].(int); ok && mt == 0 {
			return RawResponse{Status: 422, Body: []byte(`{"error":{"message":"unprocessable"}}`)}, nil
		}
		return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"too many requests"}}`)}, nil
	}}
	ck2, soft2, _ := runParamStrictness(context.Background(), rewrittenTwo, "deepseek-v4.1-flash", 10)
	if !ck2.Skipped || ck2.Pass || soft2 {
		t.Fatalf("2/2 rewritten 400/422 + 2x429 must skip without softland, got ck=%+v soft=%v", ck2, soft2)
	}

	// 3. Negative guard A: 1/4 HTTP 200 softland + 3/4 HTTP 429 must STILL hard-fail!
	softlandOne := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 200, Body: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}, nil
		}
		return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"too many requests"}}`)}, nil
	}}
	ck200, _, _ := runParamStrictness(context.Background(), softlandOne, "deepseek-v4.1-flash", 10)
	if ck200.Skipped || ck200.Pass || ck200.Status != 200 {
		t.Fatalf("1/1 HTTP 200 + 3x429 must hard-fail, got %+v", ck200)
	}

	// 4. Negative guard B: 1/4 HTTP 500 + 3/4 HTTP 429 must STILL hard-fail!
	err500One := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		if temp, ok := body["temperature"].(int); ok && temp > 2 {
			return RawResponse{Status: 500, Body: []byte(`{"error":{"message":"internal error"}}`)}, nil
		}
		return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"too many requests"}}`)}, nil
	}}
	ck500, _, _ := runParamStrictness(context.Background(), err500One, "deepseek-v4.1-flash", 10)
	if ck500.Skipped || ck500.Pass || ck500.Status != 500 {
		t.Fatalf("1/1 HTTP 500 + 3x429 must hard-fail, got %+v", ck500)
	}

	// 5. Relay pool-exhaustion HTTP 400 ("No available accounts") must skip rather
	// than falsely passing param_strictness as an official validation rejection.
	noAccounts := stubClient{fn: func(path string, body map[string]any) (RawResponse, error) {
		return RawResponse{Status: 400, Body: []byte(`{"error":{"type":"upstream_error","message":"No available accounts: no available accounts"}}`)}, nil
	}}
	ckPool, softPool, _ := runParamStrictness(context.Background(), noAccounts, "deepseek-v4.1-flash", 10)
	if !ckPool.Skipped || ckPool.Pass || softPool {
		t.Fatalf("pool exhaustion 400 must skip param_strictness instead of falsely passing, got ck=%+v soft=%v", ckPool, softPool)
	}
}

func TestExpectedFingerprintStripsBracketAndNestedProviderPrefixes(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{"[量]deepseek-flash", "73542ed2c8053d571c85d712aa4ac397"},
		{"[ais][按次]deepseek-v4.1-flash-1017", "bc19ba97cbe016479903222bb1578db6"},
		{"Pro/deepseek-ai/deepseek-v4-pro", "d400d062347a13495558bb956f2a0a0c"},
		{"[vip]deepseek-ai/deepseek-v4.1-flash-1214", "73542ed2c8053d571c85d712aa4ac397"},
		{"[量]unknown-model", ""},
	}
	for _, tc := range cases {
		if got := expectedFingerprint(tc.model); got != tc.want {
			t.Errorf("expectedFingerprint(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}
