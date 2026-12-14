package gptcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func sseResponseCompleted(id, object, tier string, inTok, outTok, cachedTok, reasoningTok int, encryptedContent string) string {
	var b strings.Builder
	seq := 0
	b.WriteString("event: response.created\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.created","sequence_number":%d,"response":{"id":%q,"object":%q,"status":"in_progress","service_tier":%q}}`, seq, id, object, tier))
	b.WriteString("\n\n")
	seq++
	b.WriteString("event: response.in_progress\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.in_progress","sequence_number":%d,"response":{"id":%q,"object":%q,"status":"in_progress","service_tier":%q}}`, seq, id, object, tier))
	b.WriteString("\n\n")
	seq++
	if encryptedContent != "" {
		b.WriteString("event: response.output_item.added\n")
		b.WriteString(fmt.Sprintf(`data: {"type":"response.output_item.added","sequence_number":%d,"item":{"id":"rs_01","type":"reasoning"}}`, seq))
		b.WriteString("\n\n")
		seq++
		b.WriteString("event: response.output_item.done\n")
		b.WriteString(fmt.Sprintf(`data: {"type":"response.output_item.done","sequence_number":%d,"item":{"id":"rs_01","type":"reasoning","encrypted_content":%q}}`, seq, encryptedContent))
		b.WriteString("\n\n")
		seq++
	}
	b.WriteString("event: response.output_item.added\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.output_item.added","sequence_number":%d,"item":{"id":"msg_01","type":"message","content":[]}}`, seq))
	b.WriteString("\n\n")
	seq++
	b.WriteString("event: response.output_text.delta\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.output_text.delta","sequence_number":%d,"delta":"OK"}`, seq))
	b.WriteString("\n\n")
	seq++
	b.WriteString("event: response.output_item.done\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.output_item.done","sequence_number":%d,"item":{"id":"msg_01","type":"message","content":[{"type":"output_text","text":"OK"}]}}`, seq))
	b.WriteString("\n\n")
	seq++
	outputJSON := `[{"id":"msg_01","type":"message","content":[{"type":"output_text","text":"OK"}]}]`
	if encryptedContent != "" {
		outputJSON = fmt.Sprintf(`[{"id":"rs_01","type":"reasoning","encrypted_content":%q},{"id":"msg_01","type":"message","content":[{"type":"output_text","text":"OK"}]}]`, encryptedContent)
	}
	b.WriteString("event: response.completed\n")
	b.WriteString(fmt.Sprintf(
		`data: {"type":"response.completed","sequence_number":%d,"response":{"id":%q,"object":%q,"status":"completed","service_tier":%q,"output":%s,"usage":{"input_tokens":%d,"input_tokens_details":{"cached_tokens":%d},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":%d}}}}`,
		seq, id, object, tier, outputJSON, inTok, cachedTok, outTok, reasoningTok,
	))
	b.WriteString("\n\n")
	return b.String()
}

func isInvalidInputPartReq(body map[string]any) bool {
	items, ok := body["input"].([]any)
	if !ok {
		return false
	}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok {
			continue
		}
		for _, p := range parts {
			pm, ok := p.(map[string]any)
			if ok && pm["type"] == "invalid_part_probe" {
				return true
			}
		}
	}
	return false
}

func isInvalidProtocolEnumReq(body map[string]any) bool {
	if inc, ok := body["include"].([]any); ok {
		for _, item := range inc {
			if item == "invalid_include_probe" {
				return true
			}
		}
	}
	if txt, ok := body["text"].(map[string]any); ok {
		if f, ok := txt["format"].(map[string]any); ok && f["type"] == "invalid_format_probe" {
			return true
		}
	}
	return false
}

func isEncryptedReasoningReq(body map[string]any) bool {
	inc, ok := body["include"].([]any)
	if !ok {
		return false
	}
	for _, item := range inc {
		if item == "reasoning.encrypted_content" {
			return true
		}
	}
	return false
}

func findCheck(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, checks)
	return Check{}
}

func TestRunOfficial1PDirectReasoningPassAndUsage(t *testing.T) {
	var reqCount atomic.Int32
	var active atomic.Int32
	var maxActive atomic.Int32
	var mu sync.Mutex
	var seenStreams []bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Accept"); got != "text/event-stream" {
			t.Errorf("Accept = %q, want text/event-stream", got)
		}
		reqCount.Add(1)
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(10 * time.Millisecond)

		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Verify Codex + 1P compatible payload shape on every probe.
		if _, isArr := body["input"].([]any); !isArr {
			t.Errorf("expected input array, got %T (%v)", body["input"], body["input"])
		}
		if store, ok := body["store"].(bool); !ok || store {
			t.Errorf("expected store=false, got %v", body["store"])
		}
		if _, hasMaxOut := body["max_output_tokens"]; hasMaxOut {
			t.Errorf("unexpected max_output_tokens on probe: %v", body["max_output_tokens"])
		}
		if instr, _ := body["instructions"].(string); strings.TrimSpace(instr) == "" {
			t.Errorf("expected non-empty instructions")
		}
		streamVal, _ := body["stream"].(bool)
		mu.Lock()
		seenStreams = append(seenStreams, streamVal)
		mu.Unlock()

		w.Header().Set("x-request-id", "req_1p_direct_001")
		w.Header().Set("openai-processing-ms", "42")

		// Hard 2: input_strictness
		if isInvalidInputPartReq(body) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"input[0].content[0].type","message":"Invalid value: 'invalid_part_probe'."}}`))
			return
		}

		// Hard 3: protocol_strictness
		if isInvalidProtocolEnumReq(body) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"text.format.type","message":"Invalid value: 'invalid_format_probe'."}}`))
			return
		}

		// Soft 1: param_passthrough (1P API strictly rejects temperature=99/top_p=5)
		if temp, ok := body["temperature"].(float64); ok && temp > 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"unsupported_parameter","param":"temperature","message":"Unsupported parameter: 'temperature'"}}`))
			return
		}

		// Soft 3: encrypted_reasoning
		if isEncryptedReasoningReq(body) {
			rObj, _ := body["reasoning"].(map[string]any)
			if effort, _ := rObj["effort"].(string); effort != "medium" {
				t.Errorf("encrypted_reasoning effort = %q, want medium", effort)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_enc_001", "response", "default", 30, 28, 10, 18, "gAAAAABnEncryptedReasoningBlob12345")))
			return
		}

		// Hard 1: responses_wire
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_wire_001", "response", "default", 20, 4, 5, 0, "")))
	}))
	defer srv.Close()

	usage := &gateway.UsageTracker{}
	c := gateway.Client{
		BaseURL: srv.URL,
		Key:     "test-key",
		HTTP:    srv.Client(),
		Usage:   usage,
	}

	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "official" {
		t.Fatalf("Status = %q, want official (summary=%q, checks=%+v)", v.Status, v.Summary, v.Checks)
	}
	if v.ChannelMode != "official_api" {
		t.Fatalf("ChannelMode = %q, want official_api", v.ChannelMode)
	}
	if v.HardPassed != 3 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
	}
	if v.SoftlandDetected {
		t.Fatalf("SoftlandDetected = true, want false")
	}
	if v.ServiceTier != "default" {
		t.Fatalf("ServiceTier = %q, want default", v.ServiceTier)
	}
	if reqCount.Load() != 5 {
		t.Fatalf("request count = %d, want 5 (service_tier reuses wire)", reqCount.Load())
	}
	if maxActive.Load() > maxConcurrency {
		t.Fatalf("max concurrency = %d, want <= %d", maxActive.Load(), maxConcurrency)
	}
	for i, s := range seenStreams {
		if !s {
			t.Fatalf("request #%d did not set stream=true", i+1)
		}
	}

	for _, name := range []string{"responses_wire", "input_strictness", "protocol_strictness", "param_passthrough", "service_tier", "encrypted_reasoning"} {
		chk := findCheck(t, v.Checks, name)
		if !chk.Pass || chk.Skipped {
			t.Errorf("check %q = %+v, want pass=true skipped=false", name, chk)
		}
	}
	for _, softName := range []string{"param_passthrough", "service_tier", "encrypted_reasoning"} {
		if !findCheck(t, v.Checks, softName).Soft {
			t.Errorf("%s should be Soft=true", softName)
		}
	}
	wire := findCheck(t, v.Checks, "responses_wire")
	if !strings.Contains(wire.Detail, "items=msg_") || !strings.Contains(wire.Detail, "seq=") {
		t.Errorf("responses_wire detail missing item/seq telemetry: %q", wire.Detail)
	}

	// Verify UsageTracker accounted for all 5 HTTP calls without double-counting cached tokens.
	// Check 1: in=20 (cached=5 -> billable 15), out=4
	// Check 6: in=30 (cached=10 -> billable 20), out=28
	// Checks 2, 3, 4: HTTP 400 -> 0 tokens, +3 requests
	snap := usage.Snapshot()
	if snap.Requests != 5 || snap.InputTokens != 35 || snap.OutputTokens != 32 || snap.CacheReadTokens != 15 {
		t.Fatalf("usage snapshot = %+v, want req=5 in=35 out=32 cacheRead=15", snap)
	}
}

func TestRunOfficialCodexOAuthPass(t *testing.T) {
	cases := []struct {
		name           string
		sendTurnHeader bool
		wireInTokens   int
	}{
		{name: "codex_with_header_and_5071_in", sendTurnHeader: true, wireInTokens: 5071},
		{name: "codex_without_header_5071_in", sendTurnHeader: false, wireInTokens: 5071},
		{name: "codex_stripped_sampling_only", sendTurnHeader: false, wireInTokens: 45},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if tc.sendTurnHeader {
					w.Header().Set("x-codex-turn-state", "turn_state_token_abc")
				}
				if isInvalidInputPartReq(body) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"input","message":"Invalid content type: 'invalid_part_probe'"}}`))
					return
				}
				if isInvalidProtocolEnumReq(body) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"include","message":"Invalid include value"}}`))
					return
				}
				if _, hasTemp := body["temperature"]; hasTemp {
					// Legitimate Codex OAuth relay strips temperature/top_p and forwards -> HTTP 200!
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_strip", "response", "default", tc.wireInTokens, 12, 0, 0, "")))
					return
				}
				if isEncryptedReasoningReq(body) {
					// Even if encrypted_content absent and reasoning_tokens=0, Soft check must not penalize!
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_enc", "response", "default", tc.wireInTokens, 18, 0, 0, "")))
					return
				}
				// Wire check mimicking user screenshot (in=5071, out=40, service_tier=default)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_02afa16a760737b6016abcd", "response", "default", tc.wireInTokens, 40, 0, 0, "")))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "official" {
				t.Fatalf("Status = %q, want official (summary=%q, checks=%+v)", v.Status, v.Summary, v.Checks)
			}
			if v.ChannelMode != "official_codex" {
				t.Fatalf("ChannelMode = %q, want official_codex", v.ChannelMode)
			}
			if v.HardPassed != 3 || v.HardTotal != 3 {
				t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
			}
			if v.SoftlandDetected {
				t.Fatalf("SoftlandDetected = true, want false on Codex OAuth relay")
			}
			pp := findCheck(t, v.Checks, "param_passthrough")
			if !pp.Soft || pp.Pass || pp.Skipped {
				t.Fatalf("param_passthrough = %+v, want soft=true pass=false skipped=false", pp)
			}
			if tc.wireInTokens > 1000 {
				wire := findCheck(t, v.Checks, "responses_wire")
				if !strings.Contains(wire.Detail, "Codex 默认指令") {
					t.Errorf("expected Codex instructions telemetry in wire detail: %q", wire.Detail)
				}
			}
		})
	}
}

func TestRunServiceTiersAllSevenOfficial(t *testing.T) {
	for _, tier := range []string{"auto", "default", "flex", "scale", "priority", "fast", "ultrafast"} {
		t.Run("valid_"+tier, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"rejected"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_tier_01", "response", tier, 16, 4, 0, 0, "")))
			}))
			defer srv.Close()

			v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-4o", 10)
			if v.Status != "official" || v.ServiceTier != tier {
				t.Fatalf("Status=%q ServiceTier=%q, want official/%s", v.Status, v.ServiceTier, tier)
			}
			st := findCheck(t, v.Checks, "service_tier")
			if !st.Soft || !st.Pass || st.Skipped {
				t.Fatalf("service_tier(%s) = %+v, want soft=true pass=true", tier, st)
			}
		})
	}

	t.Run("nonstandard_tier_soft_only", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_tier_02", "response", "custom_tier", 16, 4, 0, 0, "")))
		}))
		defer srv.Close()

		v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-4o", 10)
		if v.Status != "official" {
			t.Fatalf("non-standard soft service_tier must not break official verdict, got %q", v.Status)
		}
		if st := findCheck(t, v.Checks, "service_tier"); !st.Soft || st.Pass {
			t.Fatalf("service_tier = %+v, want soft=true pass=false", st)
		}
	})
}

func TestRunGPT5ChatSnapshotsAndGPT4SkipReasoning(t *testing.T) {
	for _, model := range []string{
		"gpt-5-chat-latest",
		"gpt-5.1-chat-latest",
		"gpt-5.2-chat-latest",
		"gpt-5.3-chat-latest",
		"openai/gpt-5-chat",
		"gpt-4o",
		"gpt-4.1",
		"gpt-4.5-preview",
	} {
		t.Run(model, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if isEncryptedReasoningReq(body) {
					t.Errorf("encrypted_reasoning probe should not be sent for non-reasoning model %s", model)
				}
				if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_chat_001", "response", "scale", 12, 3, 0, 0, "")))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
			v := Run(context.Background(), c, model, 10)
			if v.Status != "official" {
				t.Fatalf("Status = %q, want official (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardPassed != 3 || v.HardTotal != 3 {
				t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 4 {
				t.Fatalf("hits = %d, want 4 (wire + input_strictness + protocol_strictness + param_passthrough)", hits.Load())
			}
			if enc := findCheck(t, v.Checks, "encrypted_reasoning"); !enc.Skipped || !enc.Soft {
				t.Errorf("encrypted_reasoning should be skipped+soft for %s: %+v", model, enc)
			}
		})
	}
}

func TestRunSSEValidationErrorAcceptedNotSoftland(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isInvalidInputPartReq(body) {
			// Flat OpenAI ResponseErrorEvent on HTTP 200 SSE stream
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: error\n" +
				`data: {"type":"error","code":"invalid_value","param":"input[0].content[0].type","message":"Invalid content part type","sequence_number":0}` + "\n\n"))
			return
		}
		if isInvalidProtocolEnumReq(body) {
			// response.failed validation error on HTTP 200 SSE stream
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: response.failed\n" +
				`data: {"type":"response.failed","sequence_number":1,"response":{"id":"resp_err_01","object":"response","status":"failed","error":{"type":"invalid_request_error","code":"invalid_value","param":"text.format.type","message":"Unsupported format type"}}}` + "\n\n"))
			return
		}
		if body["temperature"] != nil {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: error\n" +
				`data: {"type":"error","code":"unsupported_parameter","param":"temperature","message":"Unsupported parameter"}` + "\n\n"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_sse_val", "response", "default", 14, 5, 0, 0, "")))
	}))
	defer srv.Close()

	v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-4o", 10)
	if v.SoftlandDetected {
		t.Fatalf("SSE validation error must NOT trigger SoftlandDetected (checks=%+v)", v.Checks)
	}
	if v.Status != "official" || v.HardPassed != 3 || v.HardTotal != 3 {
		t.Fatalf("Status=%q Hard=%d/%d, want official 3/3 (checks=%+v)", v.Status, v.HardPassed, v.HardTotal, v.Checks)
	}
	if v.ChannelMode != "official_api" {
		t.Fatalf("ChannelMode = %q, want official_api", v.ChannelMode)
	}
	for _, name := range []string{"input_strictness", "protocol_strictness", "param_passthrough"} {
		if chk := findCheck(t, v.Checks, name); !chk.Pass || chk.Skipped {
			t.Errorf("%s = %+v, want pass=true skipped=false", name, chk)
		}
	}
}

func TestRunEncryptedContentInOutputItemDoneAndReasoningItemFallback(t *testing.T) {
	t.Run("output_item_done_only_wins_over_added", func(t *testing.T) {
		doneBlob := "gAAAAABnAuthoritativeEncryptedPayloadFromOutputItemDone_1234567890"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
				return
			}
			if isEncryptedReasoningReq(body) {
				// Emit incomplete blob on added, authoritative blob ONLY on output_item.done,
				// and omit encrypted_content from response.completed.response.output.
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(
					"event: response.created\n" +
						`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_enc_done","object":"response","status":"in_progress"}}` + "\n\n" +
						"event: response.output_item.added\n" +
						`data: {"type":"response.output_item.added","sequence_number":1,"item":{"id":"rs_99","type":"reasoning","encrypted_content":"short"}}` + "\n\n" +
						"event: response.output_item.done\n" +
						fmt.Sprintf(`data: {"type":"response.output_item.done","sequence_number":2,"item":{"id":"rs_99","type":"reasoning","encrypted_content":%q}}`, doneBlob) + "\n\n" +
						"event: response.completed\n" +
						`data: {"type":"response.completed","sequence_number":3,"response":{"id":"resp_enc_done","object":"response","status":"completed","output":[{"id":"msg_99","type":"message","content":[{"type":"output_text","text":"59"}]}],"usage":{"input_tokens":32,"output_tokens":14,"output_tokens_details":{"reasoning_tokens":0}}}}` + "\n\n",
				))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_wire_done", "response", "default", 15, 4, 0, 0, "")))
		}))
		defer srv.Close()

		v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-5.4", 10)
		enc := findCheck(t, v.Checks, "encrypted_reasoning")
		if !enc.Pass || !enc.Soft || !strings.Contains(enc.Detail, fmt.Sprintf("%d 字符", len(doneBlob))) {
			t.Fatalf("encrypted_reasoning = %+v, want pass with len %d", enc, len(doneBlob))
		}
	})

	t.Run("rs_item_passes_without_encrypted_content_or_tokens", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
				return
			}
			if isEncryptedReasoningReq(body) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(
					"event: response.created\n" +
						`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_rs_only","object":"response","status":"in_progress"}}` + "\n\n" +
						"event: response.output_item.done\n" +
						`data: {"type":"response.output_item.done","sequence_number":1,"item":{"id":"rs_only_01","type":"reasoning"}}` + "\n\n" +
						"event: response.completed\n" +
						`data: {"type":"response.completed","sequence_number":2,"response":{"id":"resp_rs_only","object":"response","status":"completed","output":[{"id":"rs_only_01","type":"reasoning"},{"id":"msg_1","type":"message"}],"usage":{"input_tokens":28,"output_tokens":10,"output_tokens_details":{"reasoning_tokens":0}}}}` + "\n\n",
				))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_wire_rs", "response", "default", 15, 4, 0, 0, "")))
		}))
		defer srv.Close()

		v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "o3", 10)
		enc := findCheck(t, v.Checks, "encrypted_reasoning")
		if !enc.Pass || !enc.Soft || !strings.Contains(enc.Detail, "rs_") {
			t.Fatalf("encrypted_reasoning = %+v, want pass via rs_ reasoning item", enc)
		}
	})
}

func TestRunSoftlandTwoOfTwoStructural200AndExplicitMarker(t *testing.T) {
	t.Run("two_of_two_structural_200", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Fake soft-landing relay returns HTTP 200 to EVERYTHING including both invalid structural probes.
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_soft_01", "response", "default", 15, 3, 0, 0, "")))
		}))
		defer srv.Close()

		v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-5", 10)
		if !v.SoftlandDetected {
			t.Fatalf("SoftlandDetected = false, want true when 2/2 structural probes return 200")
		}
		if v.Status != "unofficial" {
			t.Fatalf("Status = %q, want unofficial", v.Status)
		}
		if v.HardPassed != 1 || v.HardTotal != 3 {
			t.Fatalf("Hard = %d/%d, want 1/3", v.HardPassed, v.HardTotal)
		}
		if v.ChannelMode != "unknown" {
			t.Fatalf("ChannelMode = %q, want unknown on softland", v.ChannelMode)
		}
		for _, name := range []string{"input_strictness", "protocol_strictness"} {
			chk := findCheck(t, v.Checks, name)
			if chk.Pass || chk.Skipped || chk.Status != 200 {
				t.Fatalf("%s = %+v, want pass=false skipped=false status=200", name, chk)
			}
		}
	})

	t.Run("explicit_badreq_softland_marker_single_probe", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if isInvalidInputPartReq(body) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"badreq-12345","object":"response","_bad_request_softland":true}`))
				return
			}
			if isInvalidProtocolEnumReq(body) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid enum"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_wire_01", "response", "default", 15, 3, 0, 0, "")))
		}))
		defer srv.Close()

		v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-4o", 10)
		if !v.SoftlandDetected || v.Status != "unofficial" {
			t.Fatalf("explicit softland marker must trigger SoftlandDetected+unofficial, got softland=%v status=%q", v.SoftlandDetected, v.Status)
		}
	})
}

func TestRunPartialOneOfTwoStructural200IsSuspicious(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isInvalidInputPartReq(body) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"bad input part"}}`))
			return
		}
		// Only protocol_strictness returns plain 200 (no explicit badreq marker)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_partial_01", "response", "default", 15, 4, 0, 0, "")))
	}))
	defer srv.Close()

	v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-5.4", 10)
	if v.SoftlandDetected {
		t.Fatalf("single structural 200 without explicit marker must NOT trigger SoftlandDetected")
	}
	if v.Status != "suspicious" {
		t.Fatalf("Status = %q, want suspicious (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 2 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 2/3", v.HardPassed, v.HardTotal)
	}
}

func TestRunOversizedSSELineFailsWireViaScannerErr(t *testing.T) {
	prevLimit := sseMaxLineBytes
	sseMaxLineBytes = 512
	defer func() { sseMaxLineBytes = prevLimit }()

	hugeDelta := strings.Repeat("A", 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: response.created\n" +
				`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_big_1","object":"response","status":"in_progress"}}` + "\n\n" +
				"event: response.output_text.delta\n" +
				fmt.Sprintf(`data: {"type":"response.output_text.delta","sequence_number":1,"delta":%q}`, hugeDelta) + "\n\n" +
				"event: response.completed\n" +
				`data: {"type":"response.completed","sequence_number":2,"response":{"id":"resp_big_1","object":"response","status":"completed","usage":{"input_tokens":10,"output_tokens":5}}}` + "\n\n",
		))
	}))
	defer srv.Close()

	v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, "gpt-4o", 10)
	wire := findCheck(t, v.Checks, "responses_wire")
	if wire.Pass || wire.Skipped {
		t.Fatalf("responses_wire = %+v, want pass=false skipped=false on oversized SSE line", wire)
	}
	if !strings.Contains(wire.Detail, "SSE 流解析错误") {
		t.Fatalf("responses_wire detail missing scanner error note: %q", wire.Detail)
	}
	if v.Status != "suspicious" || v.HardPassed != 2 || v.HardTotal != 3 {
		t.Fatalf("Status=%q Hard=%d/%d, want suspicious 2/3", v.Status, v.HardPassed, v.HardTotal)
	}
}

func TestRunChatOnly404And405SkipVsOpenAIModeFail(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(fmt.Sprintf("auto_mode_HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "auto", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unknown" {
				t.Fatalf("Status = %q, want unknown", v.Status)
			}
			if v.HardTotal != 0 || v.HardPassed != 0 {
				t.Fatalf("Hard = %d/%d, want 0/0", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 1 {
				t.Fatalf("hits = %d, want 1 (dependent checks should short-circuit)", hits.Load())
			}
			wire := findCheck(t, v.Checks, "responses_wire")
			if !wire.Skipped || !strings.Contains(wire.Detail, "上游未开放 /v1/responses 端点") {
				t.Fatalf("responses_wire = %+v, want skipped with clear detail", wire)
			}
		})

		t.Run(fmt.Sprintf("openai_mode_HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "openai", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unofficial" {
				t.Fatalf("Status = %q, want unofficial", v.Status)
			}
			if v.HardTotal != 1 || v.HardPassed != 0 {
				t.Fatalf("Hard = %d/%d, want 0/1", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 1 {
				t.Fatalf("hits = %d, want 1", hits.Load())
			}
			wire := findCheck(t, v.Checks, "responses_wire")
			if wire.Skipped || wire.Pass {
				t.Fatalf("responses_wire = %+v, want pass=false skipped=false in openai mode", wire)
			}
		})
	}
}

func TestRunChatModeSkipsWithoutNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "chat", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "unknown" {
		t.Fatalf("Status = %q, want unknown", v.Status)
	}
	if v.HardTotal != 0 || hits.Load() != 0 {
		t.Fatalf("HardTotal=%d hits=%d, want 0/0", v.HardTotal, hits.Load())
	}
	if len(v.Checks) != 6 {
		t.Fatalf("len(Checks) = %d, want 6", len(v.Checks))
	}
	for _, chk := range v.Checks {
		if !chk.Skipped {
			t.Errorf("check %q not skipped in chat mode: %+v", chk.Name, chk)
		}
	}
}

func TestRunTransient429And503AndRateLimit400Skip(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "429_rate_limit", status: http.StatusTooManyRequests, body: `{"error":{"message":"rate limit exceeded"}}`},
		{name: "503_outage", status: http.StatusServiceUnavailable, body: `service unavailable`},
		{name: "408_timeout", status: http.StatusRequestTimeout, body: `request timeout`},
		{name: "401_unauthorized", status: http.StatusUnauthorized, body: `{"error":{"message":"invalid api key"}}`},
		{name: "400_rate_limit_text", status: http.StatusBadRequest, body: `{"error":{"message":"Too many concurrent requests, please slow down"}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unknown" {
				t.Fatalf("Status = %q, want unknown (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardTotal != 0 || v.SoftlandDetected {
				t.Fatalf("HardTotal=%d Softland=%v, want 0/false", v.HardTotal, v.SoftlandDetected)
			}
			for _, chk := range v.Checks {
				if !chk.Skipped {
					t.Errorf("check %q was not skipped: %+v", chk.Name, chk)
				}
			}
		})
	}
}

func TestRunCodexAndGPT6ReasoningAndMimicHeaders(t *testing.T) {
	const fixedSession = "11111111-2222-4333-8444-555555555555"

	for _, model := range []string{"codex-mini-latest", "gpt-6", "openai/gpt-5-codex", "o4-mini"} {
		t.Run(model, func(t *testing.T) {
			var checkedHeaders atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Accept"); got != "text/event-stream" {
					t.Errorf("Accept = %q, want text/event-stream", got)
				}
				if got := r.Header.Get("User-Agent"); got != gateway.DefaultCodexUA {
					t.Errorf("User-Agent = %q, want %q", got, gateway.DefaultCodexUA)
				}
				if got := r.Header.Get("originator"); got != gateway.DefaultCodexOriginator {
					t.Errorf("originator = %q, want %q", got, gateway.DefaultCodexOriginator)
				}
				if got := r.Header.Get("version"); got != gateway.DefaultCodexCLIVersion {
					t.Errorf("version = %q, want %q", got, gateway.DefaultCodexCLIVersion)
				}
				if got := r.Header.Get("OpenAI-Beta"); got != "responses=experimental" {
					t.Errorf("OpenAI-Beta = %q, want responses=experimental", got)
				}
				if got := r.Header.Get("X-Codex-Window-ID"); got != fixedSession {
					t.Errorf("X-Codex-Window-ID = %q, want %q", got, fixedSession)
				}
				if got := r.Header.Get("session_id"); got != fixedSession {
					t.Errorf("session_id = %q, want %q", got, fixedSession)
				}
				if got := r.Header.Get("session-id"); got != fixedSession {
					t.Errorf("session-id = %q, want %q", got, fixedSession)
				}
				if got := r.Header.Get("thread-id"); got != fixedSession {
					t.Errorf("thread-id = %q, want %q", got, fixedSession)
				}
				if got := r.Header.Get("x-client-request-id"); len(got) != 36 {
					t.Errorf("x-client-request-id = %q, want 36-char UUID", got)
				}
				checkedHeaders.Add(1)

				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"invalid structure"}}`))
					return
				}
				if _, ok := body["temperature"]; ok {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"temperature not supported"}}`))
					return
				}
				if isEncryptedReasoningReq(body) {
					// Pass via reasoning_tokens > 0 even without encrypted_content
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_enc", "response", "priority", 25, 32, 0, 24, "")))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_wire", "response", "priority", 18, 6, 0, 0, "")))
			}))
			defer srv.Close()

			c := gateway.Client{
				BaseURL:         srv.URL,
				Key:             "test-key",
				HTTP:            srv.Client(),
				CodexCLIMimic:   true,
				ClientSessionID: fixedSession,
			}
			v := Run(context.Background(), c, model, 10)
			if v.Status != "official" {
				t.Fatalf("Status = %q, want official (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardPassed != 3 || v.HardTotal != 3 {
				t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
			}
			if v.ServiceTier != "priority" {
				t.Fatalf("ServiceTier = %q, want priority", v.ServiceTier)
			}
			if checkedHeaders.Load() != 5 {
				t.Fatalf("checkedHeaders = %d, want 5", checkedHeaders.Load())
			}
			if enc := findCheck(t, v.Checks, "encrypted_reasoning"); enc.Skipped || !enc.Pass {
				t.Errorf("encrypted_reasoning = %+v, want pass=true skipped=false", enc)
			}
		})
	}
}

func TestRunSuspiciousWhenWireMalformedButStrictPasses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid payload from https://secret-relay.example.com/v1"}}`))
			return
		}
		// Fake relay returns chat-completion style ID & missing object="response"
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("chatcmpl-fake-123", "chat.completion", "", 10, 2, 0, 0, "")))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-4o", 10)
	if v.Status != "suspicious" {
		t.Fatalf("Status = %q, want suspicious (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 2 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 2/3", v.HardPassed, v.HardTotal)
	}
	if wire := findCheck(t, v.Checks, "responses_wire"); wire.Pass || wire.Skipped {
		t.Fatalf("responses_wire = %+v, want fail", wire)
	}
	// Verify upstream host redaction in error details.
	inp := findCheck(t, v.Checks, "input_strictness")
	if strings.Contains(inp.Detail, "secret-relay.example.com") {
		t.Fatalf("upstream host leaked in detail: %q", inp.Detail)
	}
}

func TestRunUnofficialWhenAllHardFailWithoutSoftland(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte(`bad media`))
			return
		}
		if body["temperature"] != nil {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		// Non-SSE plain JSON returned despite stream:true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"fake_1","object":"text_completion"}`))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-4o", 10)
	if v.Status != "unofficial" {
		t.Fatalf("Status = %q, want unofficial (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 0 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 0/3", v.HardPassed, v.HardTotal)
	}
}

func TestRunEncryptedReasoningSkippedWhenWireFails(t *testing.T) {
	var sawEnc atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isEncryptedReasoningReq(body) {
			sawEnc.Store(true)
		}
		if isInvalidInputPartReq(body) || isInvalidProtocolEnumReq(body) || body["temperature"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"bad","object":"wrong"}`))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if sawEnc.Load() {
		t.Fatalf("encrypted_reasoning probe should not run when responses_wire failed")
	}
	if enc := findCheck(t, v.Checks, "encrypted_reasoning"); !enc.Skipped || !enc.Soft {
		t.Fatalf("encrypted_reasoning = %+v, want skipped+soft", enc)
	}
	if v.Status != "suspicious" || v.HardPassed != 2 || v.HardTotal != 3 {
		t.Fatalf("Status=%q Hard=%d/%d, want suspicious 2/3", v.Status, v.HardPassed, v.HardTotal)
	}
}

func TestRunInlineSSETransientErrorSkipsCleanly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.failed\n" +
			`data: {"type":"response.failed","response":{"id":"resp_fail_1","object":"response","error":{"code":"rate_limit_exceeded","message":"Rate limit reached"}}}` + "\n\n"))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "unknown" || v.SoftlandDetected || v.HardTotal != 0 {
		t.Fatalf("Status=%q Softland=%v HardTotal=%d, want unknown/false/0 (checks=%+v)", v.Status, v.SoftlandDetected, v.HardTotal, v.Checks)
	}
}

func TestIsReasoningModel(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"gpt-5", true},
		{"gpt-5.4", true},
		{"gpt-5-codex", true},
		{"gpt-6", true},
		{"gpt-6-mini", true},
		{"o1", true},
		{"o1-pro", true},
		{"o3", true},
		{"o3-mini", true},
		{"o4-mini", true},
		{"codex", true},
		{"codex-mini-latest", true},
		{"openai/gpt-5.4", true},
		{"Pro/openai/o3-mini", true},
		{"gpt-5-chat", false},
		{"gpt-5-chat-latest", false},
		{"gpt-5.1-chat-latest", false},
		{"gpt-5.2-chat-latest", false},
		{"gpt-5.3-chat-latest", false},
		{"openai/gpt-5.2-chat-latest", false},
		{"gpt-4o", false},
		{"gpt-4o-mini", false},
		{"gpt-4.1", false},
		{"gpt-4.1-mini", false},
		{"gpt-4.5", false},
		{"gpt-4.5-preview", false},
	}
	for _, tc := range cases {
		if got := isReasoningModel(tc.model); got != tc.want {
			t.Errorf("isReasoningModel(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestRunInlineSSEConcurrencyAndRetryLaterSkip(t *testing.T) {
	cases := []struct {
		name string
		code string
		msg  string
	}{
		{name: "concurrency_code", code: "gateway_concurrency_limit", msg: "Too many active requests"},
		{name: "concurrent_message", code: "upstream_error", msg: "Max concurrent sessions reached"},
		{name: "please_retry_later", code: "busy", msg: "System overloaded, please retry later"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: response.failed\n" +
					fmt.Sprintf(`data: {"type":"response.failed","response":{"id":"resp_conc_1","object":"response","error":{"code":%q,"message":%q}}}`, tc.code, tc.msg) + "\n\n"))
			}))
			defer srv.Close()

			v := Run(context.Background(), gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}, "gpt-5.4", 10)
			if v.Status != "unknown" || v.HardTotal != 0 {
				t.Fatalf("transient concurrency SSE error must skip, got status=%q hard=%d/%d checks=%+v", v.Status, v.HardPassed, v.HardTotal, v.Checks)
			}
			wire := findCheck(t, v.Checks, "responses_wire")
			if !wire.Skipped || wire.Pass {
				t.Fatalf("responses_wire = %+v, want skipped", wire)
			}
		})
	}
}

func TestMaxConcurrencyCapsAndFriendlyTransportError(t *testing.T) {
	if maxConcurrency != 2 {
		t.Fatalf("maxConcurrency = %d, want 2", maxConcurrency)
	}
	if got := probeTimeout(120, 45); got != 45 {
		t.Fatalf("probeTimeout(120, 45) = %d, want 45", got)
	}
	if got := probeTimeout(120, 60); got != 60 {
		t.Fatalf("probeTimeout(120, 60) = %d, want 60", got)
	}

	chk, unsupported := evalResponsesWire(responsesResult{}, fmt.Errorf(`Post "https://secret-relay.example.com/v1/responses": context deadline exceeded`), "auto")
	if unsupported || !chk.Skipped || chk.Pass {
		t.Fatalf("evalResponsesWire transport error = %+v unsupported=%v", chk, unsupported)
	}
	if !strings.Contains(chk.Detail, "上游响应超时") || strings.Contains(chk.Detail, "secret-relay.example.com") {
		t.Fatalf("expected FriendlyError redacted timeout in detail, got %q", chk.Detail)
	}
}
