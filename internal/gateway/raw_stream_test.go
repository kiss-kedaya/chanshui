package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPostMessagesRawStreamUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\n")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":2,\"cache_creation\":{\"ephemeral_5m_input_tokens\":5900},\"cache_read_input_tokens\":0}}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n")
	}))
	defer up.Close()
	client := Client{BaseURL: up.URL, Key: "k"}
	res, err := client.PostMessagesRaw(context.Background(), map[string]any{
		"model": "claude-opus-5", "stream": true, "max_tokens": 16,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 200 || res.InputTokens != 2 || res.CacheCreation5m != 5900 || res.StopReason != "end_turn" || res.Answer != "OK" {
		t.Fatalf("stream result = %+v", res)
	}
	if len(res.TextChunkLens) != 1 || res.TextChunkLens[0] != 2 || len(res.TextChunkTimesMs) != 1 {
		t.Fatalf("stream text chunk telemetry = lens:%v times:%v", res.TextChunkLens, res.TextChunkTimesMs)
	}
}

func TestPostMessagesRawSSEPreserves1hCacheCreationAcrossTotalOnlyDelta(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":2,\"cache_creation_input_tokens\":7000,\"cache_creation\":{\"ephemeral_5m_input_tokens\":0,\"ephemeral_1h_input_tokens\":7000},\"cache_read_input_tokens\":0}}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"cache_creation_input_tokens\":7000,\"output_tokens\":4}}\n\n")
	}))
	defer up.Close()
	res, err := (&Client{BaseURL: up.URL, Key: "k"}).PostMessagesRaw(context.Background(), map[string]any{
		"model": "claude-opus-5-5", "stream": true, "max_tokens": 16,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.CacheCreation1h != 7000 || res.CacheCreation5m != 0 || res.InputTokens != 2 || res.OutputTokens != 4 {
		t.Fatalf("1h cache_creation was clobbered by total-only message_delta: %+v", res)
	}
}

func TestPostMessagesRawSSEThinkingIsolationTransformationsAndIterations(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"input_transformations\":[{\"type\":\"thinking_dropped\"}],\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"secret thought\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sigA\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"thinking\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"longer second thought\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sigB\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"final answer\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"compaction\"},\"usage\":{\"input_tokens\":0,\"output_tokens\":210,\"output_tokens_details\":{\"thinking_tokens\":140},\"iterations\":[{\"type\":\"compaction\",\"input_tokens\":52000,\"cache_read_input_tokens\":1000,\"cache_creation\":{\"ephemeral_5m_input_tokens\":300,\"ephemeral_1h_input_tokens\":200},\"output_tokens\":180},{\"type\":\"message\",\"input_tokens\":1200,\"cache_creation_input_tokens\":50,\"output_tokens\":30}]}}\n\n")
	}))
	defer up.Close()
	client := Client{BaseURL: up.URL, Key: "k"}
	res, err := client.PostMessagesRaw(context.Background(), map[string]any{
		"model": "claude-opus-5-5", "stream": true, "max_tokens": 1024,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "final answer" {
		t.Fatalf("thinking_delta polluted Answer: %q", res.Answer)
	}
	if res.ThinkingTokens != 140 || !res.HasInputTransformations || len(res.Transforms) != 1 || res.Transforms[0] != "thinking_dropped" {
		t.Fatalf("unexpected thinking/transforms: %+v", res)
	}
	if res.Signature != "sigB" {
		t.Fatalf("multi-block signatures must not concatenate: got %q", res.Signature)
	}
	if res.InputTokens != 53200 || res.CacheRead != 1000 || res.CacheCreation5m != 350 || res.CacheCreation1h != 200 || res.OutputTokens != 210 {
		t.Fatalf("iterations usage not summed cleanly: %+v", res)
	}
}

func TestPostMessagesRawJSONCompactionIterations(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		fmt.Fprint(w, `{
			"id":"msg_cmp",
			"stop_reason":"compaction",
			"content":[{"type":"compaction","content":"summary"}],
			"usage":{
				"input_tokens":0,
				"output_tokens":250,
				"iterations":[
					{"type":"compaction","input_tokens":55000,"output_tokens":250,"cache_read_input_tokens":400,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":50}}
				]
			}
		}`)
	}))
	defer up.Close()
	res, err := (&Client{BaseURL: up.URL, Key: "k"}).PostMessagesRaw(context.Background(), map[string]any{
		"model": "claude-opus-5-5", "max_tokens": 2048, "messages": []any{},
	}, "compact-2026-01-12", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasCompaction || res.InputTokens != 55000 || res.CacheRead != 400 || res.CacheCreation5m != 100 || res.CacheCreation1h != 50 {
		t.Fatalf("JSON compaction iterations mismatch: %+v", res)
	}
}

func TestStreamStopDetailsAndMultiThinkingBlocks(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"message_start","message":{"content":[],"usage":{"input_tokens":10}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"short"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-first"}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"thinking"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"much longer intact reasoning block"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"sig-second"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"}},"usage":{"output_tokens":15}}`,
		`data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"
	var m Metrics
	if err := parseStream(strings.NewReader(body), &m); err != nil {
		t.Fatal(err)
	}
	if m.StopReason != "refusal" || m.RefusalCategory != "cyber" {
		t.Fatalf("stop_details not parsed in stream: stop=%q refusal=%q", m.StopReason, m.RefusalCategory)
	}
	if m.ThinkingText != "much longer intact reasoning block" || m.Signature != "sig-second" {
		t.Fatalf("stream multi-block thinking corrupted: text=%q sig=%q", m.ThinkingText, m.Signature)
	}

	// Non-streaming JSON must also avoid concatenating distinct thinking signatures.
	var jm Metrics
	jsonBody := `{"content":[{"type":"thinking","thinking":"part one","signature":"sig1"},{"type":"thinking","thinking":"part two is longer","signature":"sig2"},{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":8}}`
	if err := parseMessagesBody([]byte(jsonBody), &jm); err != nil {
		t.Fatal(err)
	}
	if jm.ThinkingText != "part two is longer" || jm.Signature != "sig2" || jm.Answer != "done" {
		t.Fatalf("JSON multi-block thinking corrupted: %+v", jm)
	}
}

func TestCompatibleReasoningParsingJSONAndSSE(t *testing.T) {
	// 1. Chat JSON with reasoning_content + duplicate reasoning + thoughtsTokenCount.
	var m1 Metrics
	raw1 := []byte(`{"choices":[{"message":{"content":"42","reasoning_content":"step by step","reasoning":"step by step"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":30,"thoughtsTokenCount":18}}`)
	if err := parseCompatibleJSON(raw1, "chat", &m1); err != nil {
		t.Fatal(err)
	}
	if m1.Answer != "42" || m1.ThinkingText != "step by step" || m1.ThinkLen != len("step by step") || m1.ThinkingTokens != 18 {
		t.Fatalf("chat JSON reasoning mismatch: %+v", m1)
	}

	// 2. Chat JSON with reasoning string only (no reasoning_content) + usageMetadata.thoughtsTokenCount.
	var m2 Metrics
	raw2 := []byte(`{"choices":[{"message":{"content":"ok","reasoning":"gemini thought"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20},"usageMetadata":{"thoughtsTokenCount":15}}`)
	if err := parseCompatibleJSON(raw2, "chat", &m2); err != nil {
		t.Fatal(err)
	}
	if m2.ThinkingText != "gemini thought" || m2.ThinkingTokens != 15 {
		t.Fatalf("chat JSON gemini reasoning mismatch: %+v", m2)
	}

	// 3. Chat JSON with non-string reasoning object must not break JSON parsing.
	var m3 Metrics
	raw3 := []byte(`{"choices":[{"message":{"content":"ok","reasoning":{"effort":"low"}},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	if err := parseCompatibleJSON(raw3, "chat", &m3); err != nil || m3.Answer != "ok" || m3.ThinkingText != "" {
		t.Fatalf("non-string reasoning broke parse: %+v err=%v", m3, err)
	}

	// 4. Chat SSE with reasoning_content and reasoning deltas + completion_tokens_details.reasoning_tokens.
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"think 1 "}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"think 2"}}]}`,
		`data: {"choices":[{"delta":{"content":"ans"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":40,"completion_tokens_details":{"reasoning_tokens":32}}}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	var m4 Metrics
	if err := parseCompatibleStream(strings.NewReader(sse), "chat", &m4); err != nil {
		t.Fatal(err)
	}
	if m4.Answer != "ans" || m4.ThinkingText != "think 1 think 2" || m4.ThinkLen != len("think 1 think 2") || m4.ThinkingTokens != 32 {
		t.Fatalf("chat SSE reasoning mismatch: %+v", m4)
	}
}
