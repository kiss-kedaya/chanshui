package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestTelemetryTrackerBoundsConcurrencyAndContextTags(t *testing.T) {
	// Nil safety
	var nilTracker *TelemetryTracker
	nilTracker.Record(ProbeCallEvent{Probe: "x"})
	if snap := nilTracker.Snapshot(); snap != nil {
		t.Fatalf("nil snapshot = %v, want nil", snap)
	}
	if got := ProbeTag(nil); got != "" {
		t.Fatalf("ProbeTag(nil) = %q, want empty", got)
	}
	ctx := WithProbeTag(context.Background(), "  thinking_audit  ")
	if got := ProbeTag(ctx); got != "thinking_audit" {
		t.Fatalf("ProbeTag = %q, want thinking_audit", got)
	}

	// Concurrent writes exceeding 512 cap
	tr := &TelemetryTracker{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				tr.Record(ProbeCallEvent{Probe: fmt.Sprintf("w%d-%d", worker, i), Status: 200})
			}
		}(g)
	}
	wg.Wait()
	snap := tr.Snapshot()
	if len(snap) != maxTelemetryEvents {
		t.Fatalf("Snapshot len = %d, want %d", len(snap), maxTelemetryEvents)
	}
	// Mutating snapshot must not affect tracker state.
	snap[0].Probe = "mutated"
	if tr.Snapshot()[0].Probe == "mutated" {
		t.Fatal("Snapshot did not return an isolated copy")
	}
}

func TestClassifyMsgIDPrefixAndErrWrapper(t *testing.T) {
	idCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"msg_01AbCdEf123", "msg_01"},
		{"msg_bdrk_01XyZ", "msg_bdrk_"},
		{"msg_vrtx_01PqR", "msg_vrtx_"},
		{"resp_68a1b2c3", "resp_"},
		{"chatcmpl-9f8e7d6c", "chatcmpl_"},
		{"chatcmpl_9f8e7d6c", "chatcmpl_"},
		{"cmpl-unknown-123", "other"},
	}
	for _, tc := range idCases {
		if got := ClassifyMsgIDPrefix(tc.in); got != tc.want {
			t.Errorf("ClassifyMsgIDPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	errCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{`HTTP 400 data: {"error":{"type":"invalid_request_error","message":"bad"}} (request id: 20261216)`, "sse_data_rid"},
		{`HTTP 400 invalid_request_error messages.1.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block (request id: 20261216001)`, "newapi_rid"},
		{`HTTP 400 ValidationException: Invalid signature in thinking block`, "bedrock"},
		{`HTTP 400 thinking.signature: Invalid signature`, "vertex"},
		{`HTTP 400 invalid_request_error messages.1.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block`, "anthropic_1p"},
		{`HTTP 400 invalid_request_error Invalid thinking signature`, "bare_custom"},
		{`HTTP 400 messages.1.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block. Return the original signed block unchanged.`, "bare_custom"},
		{`HTTP 502 bad gateway`, "other"},
	}
	for _, tc := range errCases {
		if got := ClassifyErrWrapper(tc.in); got != tc.want {
			t.Errorf("ClassifyErrWrapper(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWireTelemetryCapturesMessagesCompatibleAndRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_bdrk_01Stream\",\"model\":\"claude-opus-5-5\",\"content\":[],\"usage\":{\"input_tokens\":120}}}\n\n"+
					"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n"+
					"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}\n\n"+
					"data: {\"type\":\"message_stop\"}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"msg_01JsonTest","model":"claude-opus-5-5","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":45,"output_tokens":5,"cache_read_input_tokens":10,"cache_creation_input_tokens":20}}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"chatcmpl-abc123","model":"deepseek-chat","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":3}}`)
		case "/v1/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_9988\",\"model\":\"gpt-6.2-sol\"}}\n\n"+
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_9988\",\"model\":\"gpt-6.2-sol\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}],\"usage\":{\"input_tokens\":50,\"output_tokens\":6,\"input_tokens_details\":{\"cached_tokens\":10}}}}\n\n")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	tr := &TelemetryTracker{}
	c := &Client{BaseURL: srv.URL, Key: "k", NoRetry: true, Telemetry: tr}

	// 1. Messages JSON with image + tools
	m1, err := c.CallMessages(WithProbeTag(context.Background(), "iq_vision"), CallRequest{
		Model: "claude-opus-5-5", MaxTokens: 16, Prompt: "inspect image",
		Images: []Image{{MIME: "image/png", Data: []byte("fake")}},
		Tools:  []ToolDefinition{{Name: "calc", Description: "d", Parameters: map[string]any{"type": "object"}}},
	})
	if err != nil || m1.ResponseID != "msg_01JsonTest" || m1.ResponseModel != "claude-opus-5-5" {
		t.Fatalf("m1 = %+v err=%v", m1, err)
	}

	// 2. PostMessagesRaw SSE with PDF + JSON schema
	rawRes, err := c.PostMessagesRaw(WithProbeTag(context.Background(), "claude_pdf"), map[string]any{
		"model": "claude-opus-5-5", "max_tokens": 16, "stream": true,
		"output_config": map[string]any{"format": map[string]any{"type": "json_schema"}},
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": "JVBERg=="}},
				map[string]any{"type": "text", "text": "Reply OK"},
			},
		}},
	}, "", 10)
	if err != nil || rawRes.ResponseID != "msg_bdrk_01Stream" || rawRes.ResponseModel != "claude-opus-5-5" {
		t.Fatalf("rawRes = %+v err=%v", rawRes, err)
	}

	// 3. Compatible Chat JSON
	m3, err := c.CallMessages(WithProbeTag(context.Background(), "chat_probe"), CallRequest{
		Model: "deepseek-chat", MaxTokens: 16, Prompt: "hello",
	})
	if err != nil || m3.ResponseID != "chatcmpl-abc123" || m3.ResponseModel != "deepseek-chat" {
		t.Fatalf("m3 = %+v err=%v", m3, err)
	}

	// 4. Compatible Responses SSE
	m4, err := c.CallMessages(WithProbeTag(context.Background(), "resp_probe"), CallRequest{
		Model: "gpt-6.2-sol", MaxTokens: 16, Prompt: "hello responses", Stream: true,
	})
	if err != nil || m4.ResponseID != "resp_9988" || m4.ResponseModel != "gpt-6.2-sol" {
		t.Fatalf("m4 = %+v err=%v", m4, err)
	}

	events := tr.Snapshot()
	if len(events) != 4 {
		t.Fatalf("recorded %d telemetry events, want 4: %+v", len(events), events)
	}
	if events[0].Probe != "iq_vision" || events[0].MsgIDPrefix != "msg_01" || events[0].BilledIn != 75 || !events[0].HasImage || !events[0].HasTools || events[0].EstIn <= 0 {
		t.Fatalf("event[0] = %+v", events[0])
	}
	if events[1].Probe != "claude_pdf" || events[1].MsgIDPrefix != "msg_bdrk_" || !events[1].HasPDF || !events[1].HasSchema || events[1].RespModel != "claude-opus-5-5" {
		t.Fatalf("event[1] = %+v", events[1])
	}
	if events[2].Probe != "chat_probe" || events[2].MsgIDPrefix != "chatcmpl_" || events[2].Protocol != "chat" || events[2].BilledIn != 30 {
		t.Fatalf("event[2] = %+v", events[2])
	}
	if events[3].Probe != "resp_probe" || events[3].MsgIDPrefix != "resp_" || events[3].Protocol != "responses" || events[3].BilledIn != 50 {
		t.Fatalf("event[3] = %+v", events[3])
	}
}

func TestListModelsAuthHeaderSeparationAndAutoFallback(t *testing.T) {
	t.Run("anthropic_mode_only_x_api_key", func(t *testing.T) {
		var gotHdr http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHdr = r.Header.Clone()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"claude-opus-5-5"}]}`)
		}))
		defer srv.Close()

		c := &Client{BaseURL: srv.URL, Key: "k-anth", Mode: "anthropic", NoRetry: true}
		ids, err := c.ListModels(context.Background())
		if err != nil || len(ids) != 1 || ids[0] != "claude-opus-5-5" {
			t.Fatalf("ListModels = %v err=%v", ids, err)
		}
		if gotHdr.Get("x-api-key") != "k-anth" || gotHdr.Get("anthropic-version") != "2023-06-01" {
			t.Fatalf("missing anthropic headers: %+v", gotHdr)
		}
		if gotHdr.Get("Authorization") != "" {
			t.Fatalf("anthropic mode must not send Authorization header: %q", gotHdr.Get("Authorization"))
		}
	})

	for _, mode := range []string{"openai", "chat", "responses"} {
		t.Run(mode+"_mode_only_bearer", func(t *testing.T) {
			var gotHdr http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHdr = r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":[{"id":"gpt-6.2-sol"}]}`)
			}))
			defer srv.Close()

			c := &Client{BaseURL: srv.URL, Key: "k-oai", Mode: mode, NoRetry: true}
			ids, err := c.ListModels(context.Background())
			if err != nil || len(ids) != 1 || ids[0] != "gpt-6.2-sol" {
				t.Fatalf("ListModels = %v err=%v", ids, err)
			}
			if gotHdr.Get("Authorization") != "Bearer k-oai" {
				t.Fatalf("missing Bearer header: %+v", gotHdr)
			}
			if gotHdr.Get("x-api-key") != "" || gotHdr.Get("anthropic-version") != "" {
				t.Fatalf("%s mode must not send x-api-key or anthropic-version: %+v", mode, gotHdr)
			}
		})
	}

	t.Run("auto_mode_bearer_first_then_x_api_key_on_401", func(t *testing.T) {
		var hdrs []http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hdrs = append(hdrs, r.Header.Clone())
			if r.Header.Get("x-api-key") == "k-auto" && r.Header.Get("Authorization") == "" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":[{"id":"claude-sonnet-5-5"}]}`)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"use x-api-key"}}`)
		}))
		defer srv.Close()

		c := &Client{BaseURL: srv.URL, Key: "k-auto", Mode: "auto", NoRetry: true}
		ids, err := c.ListModels(context.Background())
		if err != nil || len(ids) != 1 || ids[0] != "claude-sonnet-5-5" {
			t.Fatalf("ListModels auto fallback = %v err=%v", ids, err)
		}
		if len(hdrs) != 2 {
			t.Fatalf("expected 2 requests (Bearer -> x-api-key), got %d", len(hdrs))
		}
		if hdrs[0].Get("Authorization") != "Bearer k-auto" || hdrs[0].Get("x-api-key") != "" {
			t.Fatalf("first auto request headers wrong: %+v", hdrs[0])
		}
		if hdrs[1].Get("x-api-key") != "k-auto" || hdrs[1].Get("anthropic-version") != "2023-06-01" || hdrs[1].Get("Authorization") != "" {
			t.Fatalf("fallback auto request headers wrong: %+v", hdrs[1])
		}
		if !strings.HasPrefix(hdrs[1].Get("User-Agent"), "anthropic-sdk-") {
			t.Fatalf("fallback anthropic UA = %q, want anthropic-sdk-*", hdrs[1].Get("User-Agent"))
		}
	})
}
