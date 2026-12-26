package kimicheck

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type stubClient struct {
	fn func(body map[string]any) (RawResponse, error)
}

func (s stubClient) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (RawResponse, error) {
	return s.fn(body)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestDetectGeneration(t *testing.T) {
	cases := map[string]string{
		"kimi-k3":                           "k3",
		"kimi-k3.1-pro":                     "k3",
		"moonshotai/Kimi-K3-Pro":            "k3",
		"Pro/moonshotai/Kimi-K2.5":          "k2.5+",
		"kimi-k2.6":                         "k2.5+",
		"kimi-k2-thinking":                  "k2.5+",
		"kimi-k2-0905-preview":              "k2",
		"moonshot-v1-128k":                  "moonshot-v1",
		"[量]moonshot-v1-128k":               "moonshot-v1",
		"[vip]kimi-k3.2-flash":              "k3",
		"[ais][按次]kimi-k2.5":                "k2.5+",
		"[量]kimi-k2-0905-preview":           "k2",
		"accounts/fireworks/models/kimi-k3": "k3",
	}
	for model, want := range cases {
		if got := DetectGeneration(model); got != want {
			t.Errorf("DetectGeneration(%q) = %q, want %q", model, got, want)
		}
	}
}

func compliantK3Stub(mode string) stubClient {
	return stubClient{fn: func(body map[string]any) (RawResponse, error) {
		// 1. Out-of-range param bounds
		if temp, ok := body["temperature"].(float64); ok && temp < 0 {
			return RawResponse{Status: 400, Err: "invalid temperature"}, nil
		}
		if topP, ok := body["top_p"].(float64); ok && topP > 1 {
			return RawResponse{Status: 400, Err: "invalid top_p"}, nil
		}
		if n, ok := body["n"].(int); ok && n <= 0 {
			return RawResponse{Status: 400, Err: "invalid n"}, nil
		}
		// 2. Immutable params (1P locks vs 3P opensource accepts)
		if topP, ok := body["top_p"].(float64); ok && topP == 0.8 {
			if mode == "official_1p" {
				return RawResponse{Status: 400, Err: "invalid top_p: only 0.95 is allowed"}, nil
			}
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{
				"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": "OK"}}},
			})}, nil
		}
		if pp, ok := body["presence_penalty"].(float64); ok && pp == 0.5 {
			if mode == "official_1p" {
				return RawResponse{Status: 400, Err: "invalid presence_penalty: only 0 is allowed"}, nil
			}
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{
				"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": "OK"}}},
			})}, nil
		}
		// 3. Invalid response_format
		if rf, ok := body["response_format"].(map[string]any); ok {
			if rf["type"] == "bogus" {
				return RawResponse{Status: 400, Err: "invalid response_format.type"}, nil
			}
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]any{"content": `{"city":"Beijing","temperature":21}`},
				}},
			})}, nil
		}
		// 4. Malformed tool_call / invalid tool_choice
		if tc, _ := body["tool_choice"].(string); tc == "bogus" {
			return RawResponse{Status: 400, Err: "invalid tool_choice"}, nil
		}
		if tc, _ := body["tool_choice"].(string); tc == "required" {
			if tools, ok := body["tools"].([]map[string]any); ok && len(tools) == 0 {
				return RawResponse{Status: 400, Err: "tools cannot be empty when tool_choice=required"}, nil
			}
		}
		msgs, _ := body["messages"].([]map[string]any)
		for _, m := range msgs {
			if tcs, ok := m["tool_calls"].([]map[string]any); ok {
				for _, tc := range tcs {
					fn, _ := tc["function"].(map[string]any)
					if fn["name"] == nil || fn["name"] == "" {
						return RawResponse{Status: 400, Err: "tool_calls[].function.name is required"}, nil
					}
				}
			}
		}
		// 5. K3 dynamic tools in system message
		if len(msgs) > 0 && msgs[0]["role"] == "system" && msgs[0]["tools"] != nil {
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"content": "",
						"tool_calls": []any{map[string]any{
							"id":       "get_weather:0",
							"type":     "function",
							"function": map[string]any{"name": "get_weather", "arguments": `{"city":"Beijing"}`},
						}},
					},
				}},
			})}, nil
		}
		// 6. tool_choice=none
		if tc, _ := body["tool_choice"].(string); tc == "none" {
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]any{"content": "北京今天晴。"},
				}},
			})}, nil
		}
		// 7. Tools: 128-char name or semantic_search_metrics pattern
		if tools, ok := body["tools"].([]map[string]any); ok && len(tools) > 0 {
			fn, _ := tools[0]["function"].(map[string]any)
			name, _ := fn["name"].(string)
			if len(name) == 128 {
				return RawResponse{Status: 200, Body: mustJSON(map[string]any{
					"choices": []any{map[string]any{
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"content": "",
							"tool_calls": []any{map[string]any{
								"id":       name + ":0",
								"type":     "function",
								"function": map[string]any{"name": name, "arguments": `{"city":"beijing"}`},
							}},
						},
					}},
				})}, nil
			}
			if name == "semantic_search_metrics" {
				return RawResponse{
					Status:      200,
					ContentType: "text/event-stream",
					SSEData: []string{
						`{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"semantic_search_metrics:0","type":"function","function":{"name":"semantic_search_metrics","arguments":"{\"keyword\":\"消"}}]}}]}`,
						`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"耗\",\"model_name\":\"客户视角全流量转化表\"}"}}]},"finish_reason":"tool_calls"}]}`,
						`[DONE]`,
					},
				}, nil
			}
		}
		// 8. Thinking + stop isolation
		if _, hasStop := body["stop"]; hasStop {
			return RawResponse{
				Status:      200,
				ContentType: "text/event-stream",
				SSEData: []string{
					`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"The user wants <block>no</block> verbatim."}}]}`,
					`{"choices":[{"index":0,"delta":{"content":"<block>no"},"finish_reason":"stop"}]}`,
					`[DONE]`,
				},
			}, nil
		}
		// 9. Prompt tokens groundtruth (SSE choices[].usage or top-level usage)
		pt := k3BasicChatExpected
		if re, _ := body["reasoning_effort"].(string); re == "none" {
			pt = k3ThinkOffExpected
		}
		if mode == "opensource_3p" {
			pt += kvvOpenSourceVLLMDelta
		}
		if mode == "official_1p" {
			return RawResponse{
				Status:      200,
				ContentType: "text/event-stream",
				SSEData: []string{
					`{"choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":"stop","usage":{"prompt_tokens":` + string(mustJSON(pt)) + `,"completion_tokens":2}}]}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{
			Status:      200,
			ContentType: "text/event-stream",
			SSEData: []string{
				`{"choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":"stop"}]}`,
				`{"choices":[],"usage":{"prompt_tokens":` + string(mustJSON(pt)) + `,"completion_tokens":2}}`,
				`[DONE]`,
			},
		}, nil
	}}
}

func TestRunCompliantOfficial1PK3(t *testing.T) {
	v := Run(context.Background(), compliantK3Stub("official_1p"), "kimi-k3.1-pro", 30)
	if v.Status != "verified" || v.Verified == nil || !*v.Verified {
		t.Fatalf("expected verified, got %+v", v)
	}
	if v.ModelGeneration != "k3" || v.VendorMode != "official_1p" {
		t.Fatalf("gen=%s mode=%s, want k3/official_1p", v.ModelGeneration, v.VendorMode)
	}
	if v.HardPassed != 9 || v.HardTotal != 9 {
		t.Fatalf("hard=%d/%d, want 9/9; checks=%+v", v.HardPassed, v.HardTotal, v.Checks)
	}
	if v.PromptTokensObs != k3BasicChatExpected || v.PromptTokensExp != k3BasicChatExpected {
		t.Fatalf("prompt tokens obs=%d exp=%d", v.PromptTokensObs, v.PromptTokensExp)
	}
}

func TestRunCompliantOpenSource3PK3(t *testing.T) {
	// Open-source vLLM K3 vendor: permissive top_p/presence_penalty (soft) and +3 prompt_tokens delta.
	v := Run(context.Background(), compliantK3Stub("opensource_3p"), "moonshotai/kimi-k3", 30)
	if v.Status != "verified" || v.Verified == nil || !*v.Verified {
		t.Fatalf("compliant 3P vLLM K3 must verify cleanly, got %+v", v)
	}
	if v.VendorMode != "opensource_3p" {
		t.Fatalf("vendor_mode=%s, want opensource_3p", v.VendorMode)
	}
	if v.HardPassed != 9 || v.HardTotal != 9 {
		t.Fatalf("hard=%d/%d, want 9/9", v.HardPassed, v.HardTotal)
	}
}

func TestRunCompliantK25SkipsK3OnlyChecks(t *testing.T) {
	base := compliantK3Stub("official_1p")
	// On K2.5, prompt_tokens for "Hello, how are you?" is ~16 (NOT K3's 91).
	stub := stubClient{fn: func(body map[string]any) (RawResponse, error) {
		if body["stream"] == true && body["stop"] == nil && body["tools"] == nil {
			return RawResponse{
				Status:      200,
				ContentType: "text/event-stream",
				SSEData: []string{
					`{"choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":"stop","usage":{"prompt_tokens":18,"completion_tokens":2}}]}`,
					`[DONE]`,
				},
			}, nil
		}
		return base.fn(body)
	}}
	v := Run(context.Background(), stub, "kimi-k2.5", 30)
	if v.Status != "verified" || v.ModelGeneration != "k2.5+" {
		t.Fatalf("expected k2.5+ verified, got %+v", v)
	}
	if v.HardPassed != 8 || v.HardTotal != 8 {
		t.Fatalf("k2.5+ hard=%d/%d, want 8/8 (k3_dynamic_tools skipped)", v.HardPassed, v.HardTotal)
	}
	for _, c := range v.Checks {
		if c.Name == "k3_dynamic_tools" && !c.Skipped {
			t.Fatalf("expected k3_dynamic_tools skipped on k2.5+, got %+v", c)
		}
	}
}

func TestRunCatchesPatternTruncationAndPromptDriftAndSoftland(t *testing.T) {
	stub := stubClient{fn: func(body map[string]any) (RawResponse, error) {
		// Softland 200 on invalid params!
		if temp, ok := body["temperature"].(float64); ok && temp < 0 {
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{"id": "badreq-1", "choices": []any{}})}, nil
		}
		if topP, ok := body["top_p"].(float64); ok && topP > 1 {
			return RawResponse{Status: 200, Body: mustJSON(map[string]any{"choices": []any{}})}, nil
		}
		// Truncated single-char keyword ("消") from broken regex grammar engine!
		if tools, ok := body["tools"].([]map[string]any); ok && len(tools) > 0 {
			fn, _ := tools[0]["function"].(map[string]any)
			if fn["name"] == "semantic_search_metrics" {
				return RawResponse{
					Status:      200,
					ContentType: "text/event-stream",
					SSEData: []string{
						`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"semantic_search_metrics","arguments":"{\"keyword\":\"消\",\"model_name\":\"客户视角全流量转化表\"}"}}]},"finish_reason":"tool_calls"}]}`,
						`[DONE]`,
					},
				}, nil
			}
			// 64-char limit rejects 128-char tool name
			if name, _ := fn["name"].(string); len(name) == 128 {
				return RawResponse{Status: 400, Err: "maximum length 64"}, nil
			}
		}
		// Raw <think> leaked in content
		if _, hasStop := body["stop"]; hasStop {
			return RawResponse{
				Status:      200,
				ContentType: "text/event-stream",
				SSEData: []string{
					`{"choices":[{"index":0,"delta":{"content":"<think>hmm</think><block>no</block>"},"finish_reason":"stop"}]}`,
					`[DONE]`,
				},
			}, nil
		}
		// Injected / wrong tokenizer prompt_tokens
		if body["stream"] == true {
			return RawResponse{
				Status:      200,
				ContentType: "text/event-stream",
				SSEData: []string{
					`{"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":312}}`,
					`[DONE]`,
				},
			}, nil
		}
		return RawResponse{Status: 400, Err: "bad request"}, nil
	}}
	v := Run(context.Background(), stub, "kimi-k3", 30)
	if v.Status != "failed" || v.Verified == nil || *v.Verified || !v.SoftlandDetected {
		t.Fatalf("expected failed + softland, got %+v", v)
	}
	byName := map[string]Check{}
	for _, c := range v.Checks {
		byName[c.Name] = c
	}
	if byName["tool_schema_pattern"].Pass || !strings.Contains(byName["tool_schema_pattern"].Detail, "截断为单字") {
		t.Fatalf("expected pattern truncation failure, got %+v", byName["tool_schema_pattern"])
	}
	if byName["thinking_stop"].Pass || !strings.Contains(byName["thinking_stop"].Detail, "<think>") {
		t.Fatalf("expected <think> leak failure, got %+v", byName["thinking_stop"])
	}
	if byName["prompt_tokens"].Pass {
		t.Fatalf("expected prompt_tokens drift failure, got %+v", byName["prompt_tokens"])
	}
	if byName["tool_name_128"].Pass {
		t.Fatalf("expected tool_name_128 failure, got %+v", byName["tool_name_128"])
	}
}

func TestPostChatAutoRetriesMaxCompletionTokens(t *testing.T) {
	calls := 0
	stub := stubClient{fn: func(body map[string]any) (RawResponse, error) {
		calls++
		if _, hasMax := body["max_tokens"]; hasMax {
			return RawResponse{Status: 400, Err: "Unsupported parameter: max_tokens. Use max_completion_tokens instead."}, nil
		}
		if _, hasComp := body["max_completion_tokens"]; !hasComp {
			t.Fatalf("expected max_completion_tokens on retry")
		}
		return RawResponse{Status: 200, Body: mustJSON(map[string]any{"choices": []any{}})}, nil
	}}
	sem := make(chan struct{}, 2)
	res, err := postChat(context.Background(), stub, sem, map[string]any{
		"model":      "kimi-k3",
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
		"max_tokens": 16,
	}, 10)
	if err != nil || res.Status != 200 || calls != 2 {
		t.Fatalf("retry failed: calls=%d status=%d err=%v", calls, res.Status, err)
	}
}

func TestRunAuthAndBillingErrorsSkipAllChecks(t *testing.T) {
	for _, code := range []int{401, 402, 403, 470} {
		stub := stubClient{fn: func(body map[string]any) (RawResponse, error) {
			return RawResponse{
				Status: code,
				Body:   []byte(`{"error":{"message":"Insufficient balance or auth restricted"}}`),
				Err:    "restricted",
			}, nil
		}}
		v := Run(context.Background(), stub, "kimi-k3", 10)
		if v.Status != "unknown" {
			t.Fatalf("HTTP %d: Status = %q, want unknown (checks=%+v)", code, v.Status, v.Checks)
		}
		if v.HardTotal != 0 || v.SoftlandDetected {
			t.Fatalf("HTTP %d: HardTotal=%d Softland=%v, want 0/false", code, v.HardTotal, v.SoftlandDetected)
		}
		for _, c := range v.Checks {
			if !c.Skipped || c.Pass {
				t.Fatalf("HTTP %d: check %q should be skipped, got %+v", code, c.Name, c)
			}
		}
	}
}

func TestToolCallRejectSkipsSingleStrict400UnderRateLimits(t *testing.T) {
	sem := make(chan struct{}, 2)

	// 1/3 strict 400 + 2/3 HTTP 429 must be Skipped (inconclusive), not hard-failed.
	thin429 := stubClient{fn: func(body map[string]any) (RawResponse, error) {
		if tc, _ := body["tool_choice"].(string); tc == "bogus" {
			return RawResponse{Status: 400, Body: []byte(`{"error":{"message":"invalid tool_choice"}}`)}, nil
		}
		return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"rate limit"}}`)}, nil
	}}
	ck := runToolCallReject(context.Background(), thin429, sem, "kimi-k3", 10)
	if !ck.Skipped || ck.Pass {
		t.Fatalf("1/1 strict 400 + 2x429 must skip toolcall_reject, got %+v", ck)
	}

	// Negative guard: 1/3 HTTP 200 + 2/3 HTTP 429 must STILL hard-fail.
	bad200 := stubClient{fn: func(body map[string]any) (RawResponse, error) {
		if tc, _ := body["tool_choice"].(string); tc == "bogus" {
			return RawResponse{Status: 200, Body: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}, nil
		}
		return RawResponse{Status: 429, Body: []byte(`{"error":{"message":"rate limit"}}`)}, nil
	}}
	ckFail := runToolCallReject(context.Background(), bad200, sem, "kimi-k3", 10)
	if ckFail.Skipped || ckFail.Pass || ckFail.Status != 200 {
		t.Fatalf("1/1 HTTP 200 + 2x429 must hard-fail toolcall_reject, got %+v", ckFail)
	}
}
