package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseCompatibleStreamHandlesOver8MiBDeepSeekSSE(t *testing.T) {
	// Simulate a realistic DeepSeek V4.1-Flash-1214 Pelican SSE stream (~32k
	// single-token frames x ~295 B/frame = ~9.4 MiB), which previously hit the
	// 8 MiB LimitReader mid-JSON and failed with misleading "invalid SSE JSON".
	const frames = 32000
	frame := "data: {\"id\":\"chatcmpl-ds-1214-pelican-00000001\",\"object\":\"chat.completion.chunk\",\"created\":1797500000,\"model\":\"deepseek-v4.1-flash-1214\",\"system_fingerprint\":\"73542ed2c8053d571c85d712aa4ac397\",\"choices\":[{\"index\":0,\"delta\":{\"content\":null,\"reasoning_content\":\"a\"},\"logprobs\":null,\"finish_reason\":null}]}\n\n"
	tail := "data: {\"id\":\"chatcmpl-ds-1214-pelican-00000001\",\"object\":\"chat.completion.chunk\",\"created\":1797500000,\"model\":\"deepseek-v4.1-flash-1214\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"<html><svg></svg></html>\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":200,\"completion_tokens\":32000,\"total_tokens\":32200}}\n\n" +
		"data: [DONE]\n\n"

	var b strings.Builder
	b.Grow(frames*len(frame) + len(tail))
	for i := 0; i < frames; i++ {
		b.WriteString(frame)
	}
	b.WriteString(tail)
	if b.Len() <= 8<<20 {
		t.Fatalf("test stream len = %d, want > 8 MiB", b.Len())
	}

	var m Metrics
	if err := parseCompatibleStream(strings.NewReader(b.String()), "chat", &m); err != nil {
		t.Fatalf("parseCompatibleStream failed on >8 MiB DeepSeek SSE (%d bytes): %v", b.Len(), err)
	}
	if !m.StreamComplete {
		t.Fatal("StreamComplete = false, want true")
	}
	if m.Answer != "<html><svg></svg></html>" {
		t.Fatalf("Answer = %q, want <html><svg></svg></html>", m.Answer)
	}
	if m.ThinkLen != frames {
		t.Fatalf("ThinkLen = %d, want %d", m.ThinkLen, frames)
	}
	if m.OutputTokens != frames || m.StopReason != "stop" {
		t.Fatalf("OutputTokens=%d StopReason=%q, want %d/stop", m.OutputTokens, m.StopReason, frames)
	}
}

func TestParseStreamHandlesOver8MiBMessagesSSEAndCapsRetainedFrames(t *testing.T) {
	// Simulate a >8.5 MiB Anthropic /v1/messages SSE stream (e.g. 64k Claude 5+
	// Pelican run) and verify both completion and bounded SSEFrames retention.
	const frames = 60000
	head := "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_over8m\",\"model\":\"claude-opus-5-5\",\"content\":[],\"usage\":{\"input_tokens\":500}}}\n\n"
	delta := "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"abcd1234567890abcdef1234567890abcdef1234567890abcd\"}}\n\n"
	tail := "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"<html><svg></svg></html>\"}}\n\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":55000}}\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"

	var b strings.Builder
	b.Grow(len(head) + frames*len(delta) + len(tail))
	b.WriteString(head)
	for i := 0; i < frames; i++ {
		b.WriteString(delta)
	}
	b.WriteString(tail)
	if b.Len() <= 8<<20 {
		t.Fatalf("test stream len = %d, want > 8 MiB", b.Len())
	}

	var m Metrics
	if err := parseStream(strings.NewReader(b.String()), &m); err != nil {
		t.Fatalf("parseStream failed on >8 MiB Messages SSE (%d bytes): %v", b.Len(), err)
	}
	if !m.StreamComplete {
		t.Fatal("StreamComplete = false, want true")
	}
	if m.Answer != "<html><svg></svg></html>" {
		t.Fatalf("Answer = %q, want <html><svg></svg></html>", m.Answer)
	}
	if len(m.SSEFrames) != maxRetainedSSEFrames {
		t.Fatalf("len(SSEFrames) = %d, want capped at %d", len(m.SSEFrames), maxRetainedSSEFrames)
	}
}

func TestSSEStreamLimitReturnsExplicitErrorNotInvalidJSONAndDoesNotRetry(t *testing.T) {
	orig := maxSSEStreamBytes
	maxSSEStreamBytes = 1024
	t.Cleanup(func() { maxSSEStreamBytes = orig })

	cases := []struct {
		name  string
		model string
		chunk string
	}{
		{
			name:  "compatible_chat",
			model: "deepseek-v4.1-flash-1214",
			chunk: "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"0123456789abcdef0123456789abcdef\"}}]}\n\n",
		},
		{
			name:  "anthropic_messages",
			model: "claude-opus-5-5",
			chunk: "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"0123456789abcdef0123456789abcdef\"}}\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				for i := 0; i < 40; i++ {
					_, _ = io.WriteString(w, tc.chunk)
				}
			}))
			defer srv.Close()

			c := Client{BaseURL: srv.URL, Key: "k", RetryDelay: time.Millisecond}
			m, err := c.CallMessages(context.Background(), CallRequest{
				Model:     tc.model,
				Prompt:    "draw",
				MaxTokens: 1024,
				Stream:    true,
			})
			if err != nil {
				t.Fatalf("unexpected Go error: %v", err)
			}
			if calls.Load() != 1 || m.Attempts != 1 {
				t.Fatalf("overflow stream must not retry: calls=%d attempts=%d err=%q", calls.Load(), m.Attempts, m.Err)
			}
			if !strings.Contains(m.Err, "SSE stream exceeded") {
				t.Fatalf("Err = %q, want SSE stream exceeded", m.Err)
			}
			if strings.Contains(m.Err, "invalid SSE JSON") {
				t.Fatalf("Err must not be mislabeled as invalid SSE JSON: %q", m.Err)
			}
		})
	}
}

func TestGenuineInvalidSSEJSONStillReported(t *testing.T) {
	body := "data: {not-valid-json\n\n"
	var mc Metrics
	if err := parseCompatibleStream(strings.NewReader(body), "chat", &mc); err == nil || !strings.Contains(err.Error(), "invalid SSE JSON") {
		t.Fatalf("parseCompatibleStream err = %v, want invalid SSE JSON", err)
	}
	var mm Metrics
	if err := parseStream(strings.NewReader(body), &mm); err == nil || !strings.Contains(err.Error(), "invalid SSE JSON") {
		t.Fatalf("parseStream err = %v, want invalid SSE JSON", err)
	}
	if err := streamSizeLimitError(32 << 20); err.Error() != fmt.Sprintf("SSE stream exceeded %d MiB limit", 32) {
		t.Fatalf("streamSizeLimitError(32MiB) = %q", err.Error())
	}
}
