package gateway

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

func parseStream(body io.Reader, m *Metrics) error {
	sc := bufio.NewScanner(io.LimitReader(body, 8<<20))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var parts []string
	type toolBuffer struct {
		id       string
		name     string
		args     strings.Builder
		fallback json.RawMessage
	}
	tools := map[int]*toolBuffer{}
	thinkingByIdx := map[int]*thinkingBlock{}
	var thinkingOrder []int
	getThinking := func(idx int) *thinkingBlock {
		tb, ok := thinkingByIdx[idx]
		if !ok {
			tb = &thinkingBlock{}
			thinkingByIdx[idx] = tb
			thinkingOrder = append(thinkingOrder, idx)
		}
		return tb
	}
	flush := func() error {
		if len(parts) == 0 {
			return nil
		}
		payload := strings.Join(parts, "\n")
		parts = nil
		if m.StreamComplete {
			return nil
		}
		if payload == "[DONE]" {
			m.StreamComplete = true
			return nil
		}
		m.SSEFrames = append(m.SSEFrames, payload)
		var e struct {
			Index        int
			Type         string
			Message      json.RawMessage
			ContentBlock contentBlock `json:"content_block"`
			Delta        struct {
				Type, Text, Thinking, Signature string
				PartialJSON                     string `json:"partial_json"`
				StopReason                      string `json:"stop_reason"`
				StopDetails                     *struct {
					Type     string `json:"type"`
					Category string `json:"category"`
				} `json:"stop_details"`
			}
			Usage map[string]json.RawMessage
			Error *apiErrorInner
		}
		if err := json.Unmarshal([]byte(payload), &e); err != nil {
			return fmt.Errorf("invalid SSE JSON")
		}
		switch e.Type {
		case "message_start":
			if err := parseMessagesBody(e.Message, m); err != nil {
				return err
			}
		case "content_block_start":
			m.Blocks = append(m.Blocks, e.ContentBlock.Type)
			m.Answer += e.ContentBlock.Text
			if e.ContentBlock.Type == "thinking" || e.ContentBlock.Type == "redacted_thinking" || e.ContentBlock.Thinking != "" || e.ContentBlock.Signature != "" {
				m.HasReasoningBlock = true
				tb := getThinking(e.Index)
				tb.thinking += e.ContentBlock.Thinking
				tb.signature += e.ContentBlock.Signature
			}
			if e.ContentBlock.Type == "tool_use" {
				tools[e.Index] = &toolBuffer{id: e.ContentBlock.ID, name: e.ContentBlock.Name, fallback: e.ContentBlock.Input}
			}
		case "content_block_delta":
			m.Answer += e.Delta.Text
			if e.Delta.Type == "thinking_delta" || e.Delta.Type == "signature_delta" || e.Delta.Thinking != "" || e.Delta.Signature != "" {
				m.HasReasoningBlock = true
				tb := getThinking(e.Index)
				tb.thinking += e.Delta.Thinking
				tb.signature += e.Delta.Signature
			}
			if e.Delta.Type == "input_json_delta" {
				if tool := tools[e.Index]; tool != nil {
					tool.args.WriteString(e.Delta.PartialJSON)
				}
			}
		case "content_block_stop":
			if tool := tools[e.Index]; tool != nil {
				args := json.RawMessage(tool.args.String())
				if len(args) == 0 {
					args = tool.fallback
				}
				if tool.id != "" && tool.name != "" && json.Valid(args) {
					m.ToolCalls = append(m.ToolCalls, ToolCall{ID: tool.id, Name: tool.name, Arguments: args})
				}
				delete(tools, e.Index)
			}
		case "message_delta":
			if e.Delta.StopReason != "" {
				m.StopReason = e.Delta.StopReason
			}
			if e.Delta.StopDetails != nil {
				if e.Delta.StopDetails.Category != "" {
					m.RefusalCategory = e.Delta.StopDetails.Category
				} else if e.Delta.StopDetails.Type == "refusal" {
					m.RefusalCategory = "refusal"
				}
			}
		case "message_stop":
			m.StreamComplete = true
		case "error":
			if e.Error == nil {
				return fmt.Errorf("upstream SSE error")
			}
		}
		if e.Error != nil {
			if msg := strings.TrimSpace(e.Error.Message); msg != "" {
				if e.Error.Type != "" {
					return fmt.Errorf("upstream SSE error: %s: %s", e.Error.Type, msg)
				}
				return fmt.Errorf("upstream SSE error: %s", msg)
			}
			if e.Error.Type != "" {
				return fmt.Errorf("upstream SSE error: %s", e.Error.Type)
			}
			return fmt.Errorf("upstream SSE error")
		}
		skipCacheReset := false
		if raw, ok := e.Usage["cache_read_input_tokens"]; ok && string(raw) != "null" && m.CacheRead > 0 {
			var next int
			if json.Unmarshal(raw, &next) == nil && next == 0 {
				skipCacheReset = true
			}
		}
		for k, v := range e.Usage {
			if string(v) == "null" {
				continue
			}
			if skipCacheReset && (k == "cache_read_input_tokens" || k == "cache_creation" || k == "cache_creation_input_tokens") {
				continue
			}
			switch k {
			case "input_tokens":
				if err := json.Unmarshal(v, &m.InputTokens); err != nil {
					return err
				}
				m.UsagePresent = true
			case "output_tokens":
				if err := json.Unmarshal(v, &m.OutputTokens); err != nil {
					return err
				}
				m.OutputReported = true
			case "cache_read_input_tokens":
				m.CacheReadReported = true
				if err := json.Unmarshal(v, &m.CacheRead); err != nil {
					return err
				}
			case "cache_creation":
				var cache struct {
					Five int `json:"ephemeral_5m_input_tokens"`
					Hour int `json:"ephemeral_1h_input_tokens"`
				}
				if err := json.Unmarshal(v, &cache); err != nil {
					return err
				}
				m.CacheCreation5m = cache.Five
				m.CacheCreation1h = cache.Hour
				m.CacheWriteReported = true
			case "cache_creation_input_tokens":
				m.CacheWriteReported = true
				var n int
				if err := json.Unmarshal(v, &n); err != nil {
					return err
				}
				if _, ok := e.Usage["cache_creation"]; !ok {
					m.CacheCreation5m = n - m.CacheCreation1h
					if m.CacheCreation5m < 0 {
						m.CacheCreation5m = 0
					}
				}
			case "output_tokens_details":
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(v, &fields); err != nil {
					return err
				}
				for _, rk := range []string{"thinking_tokens", "reasoning_tokens"} {
					if rawTok, ok := fields[rk]; ok && string(rawTok) != "null" {
						m.ThinkingTokensReported = true
						var tok int
						if err := json.Unmarshal(rawTok, &tok); err != nil {
							return err
						}
						if tok > m.ThinkingTokens {
							m.ThinkingTokens = tok
						}
					}
				}
			case "thinking_tokens", "reasoning_tokens":
				m.ThinkingTokensReported = true
				var tok int
				if err := json.Unmarshal(v, &tok); err != nil {
					return err
				}
				if tok > m.ThinkingTokens {
					m.ThinkingTokens = tok
				}
			}
		}
		if len(thinkingOrder) > 0 {
			ordered := make([]thinkingBlock, 0, len(thinkingOrder))
			for _, idx := range thinkingOrder {
				ordered = append(ordered, *thinkingByIdx[idx])
			}
			m.ThinkingText, m.Signature = selectThinkingBlock(ordered)
		}
		m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
		m.SigLen = len(m.Signature)
		if m.ThinkLen > 0 || m.SigLen > 0 {
			m.HasReasoningBlock = true
		}
		return nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			if m.StreamComplete {
				return nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			parts = append(parts, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if !m.StreamComplete {
		return fmt.Errorf("SSE stream ended without message_stop or [DONE]")
	}
	return nil
}
