package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (c *Client) callCompatibleOnce(ctx context.Context, q CallRequest) (Metrics, error) {
	protocol := c.ProtocolFor(q.Model)
	if q.protocolOverride != "" {
		protocol = q.protocolOverride
	}
	base := apiBase(c.BaseURL)
	messages := []map[string]any{}
	var system strings.Builder
	for _, b := range q.System {
		system.WriteString(b.Text)
		system.WriteByte('\n')
	}
	if system.Len() > 0 {
		messages = append(messages, map[string]any{"role": "system", "content": system.String()})
	}
	for _, message := range q.History {
		var content any = message.Content
		if len(message.Images) > 0 {
			content = wireContentWithImages(message.Content, message.Images, protocol)
		}
		messages = append(messages, map[string]any{"role": message.Role, "content": content})
	}
	messages = append(messages, map[string]any{"role": "user", "content": userWireContent(q, protocol)})
	body := map[string]any{"model": q.Model, "stream": q.Stream}
	if q.Temperature != nil {
		body["temperature"] = *q.Temperature
	}
	path := "/chat/completions"
	if protocol == "responses" {
		path = "/responses"
		body["input"] = messages
		if q.MaxTokens > 0 {
			body["max_output_tokens"] = q.MaxTokens
		}
		if q.Effort != "" {
			body["reasoning"] = map[string]string{"effort": q.Effort}
		}
		if q.PromptCacheKey != "" {
			body["prompt_cache_key"] = q.PromptCacheKey
		}
		if q.WebSearch && !q.suppressWebSearchInclude {
			body["include"] = []string{"web_search_call.action.sources"}
		}
	} else {
		body["messages"] = messages
		if q.MaxTokens > 0 {
			if q.useMaxCompletionTokens {
				body["max_completion_tokens"] = q.MaxTokens
			} else {
				body["max_tokens"] = q.MaxTokens
			}
		}
		if q.Stream {
			body["stream_options"] = map[string]bool{"include_usage": true}
		}
		if q.Effort != "" {
			body["reasoning_effort"] = q.Effort
		}
	}
	if defs, choice := toolWire(q, protocol); len(defs) > 0 {
		body["tools"] = defs
		if choice != nil {
			body["tool_choice"] = choice
		}
	}
	if q.ToolReply != nil {
		r := q.ToolReply
		if protocol == "responses" {
			items := []any{}
			for _, msg := range messages {
				items = append(items, msg)
			}
			call := map[string]any{"type": "function_call", "call_id": r.Call.ID, "name": r.Call.Name, "arguments": string(r.Call.Arguments)}
			if r.Call.ResponseID != "" {
				call["id"] = r.Call.ResponseID
			}
			if r.Call.ResponseState != "" {
				call["status"] = r.Call.ResponseState
			}
			for _, item := range r.Call.Reasoning {
				items = append(items, item)
			}
			items = append(items, call, map[string]any{"type": "function_call_output", "call_id": r.Call.ID, "output": r.Output})
			body["input"] = items
		} else {
			items := []any{}
			for _, msg := range messages {
				items = append(items, msg)
			}
			call := map[string]any{"type": "function", "id": r.Call.ID, "function": map[string]string{"name": r.Call.Name, "arguments": string(r.Call.Arguments)}}
			if len(r.Call.ExtraContent) > 0 {
				call["extra_content"] = r.Call.ExtraContent
			}
			items = append(items, map[string]any{"role": "assistant", "content": "", "tool_calls": []any{call}}, map[string]string{"role": "tool", "tool_call_id": r.Call.ID, "content": r.Output})
			body["messages"] = items
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Metrics{}, err
	}
	if q.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(q.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, "POST", base+path, bytes.NewReader(raw))
	if err != nil {
		return Metrics{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", "application/json")
	c.applyCodexHeaders(req)
	start := time.Now()
	resp, err := c.http().Do(req)
	if err != nil {
		return Metrics{}, fmt.Errorf("%s", Redact(err.Error()))
	}
	defer resp.Body.Close()
	m := Metrics{Status: resp.StatusCode, Protocol: protocol, Via: "direct", FirstByteMs: time.Since(start).Milliseconds()}
	defer func() {
		c.recordCompatibleMetrics(m)
		if c.Telemetry != nil {
			estIn, hasImg, hasTools, hasPriorSig := estimateCallRequestShape(q)
			cacheWrite := m.CacheCreation5m + m.CacheCreation1h
			ms := m.Ms
			if ms == 0 {
				ms = time.Since(start).Milliseconds()
			}
			c.recordTelemetry(ProbeCallEvent{
				Probe:        ProbeTag(ctx),
				Protocol:     m.Protocol,
				MsgIDPrefix:  ClassifyMsgIDPrefix(m.ResponseID),
				RespModel:    m.ResponseModel,
				ErrWrapper:   ClassifyErrWrapper(m.Err),
				Status:       m.Status,
				BilledIn:     m.InputTokens + m.CacheRead + cacheWrite,
				InputTokens:  m.InputTokens,
				CacheRead:    m.CacheRead,
				CacheWrite:   cacheWrite,
				OutputTokens: m.OutputTokens,
				EstIn:        estIn,
				Ms:           ms,
				UsagePresent: m.UsagePresent,
				HasImage:     hasImg,
				HasTools:     hasTools,
				HasPriorSig:  hasPriorSig,
			})
		}
	}()
	if resp.StatusCode != 200 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		m.Ms = time.Since(start).Milliseconds()
		if resp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(resp.Header.Get("content-type")), "text/html") && strings.Contains(strings.ToLower(resp.Header.Get("server")), "cloudflare") {
			m.Err = "HTTP 403 Cloudflare WAF blocked the source address"
			return m, nil
		}
		var apiErr struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(errBody, &apiErr) == nil && apiErr.Error.Message != "" {
			m.Err = fmt.Sprintf("HTTP %d %s %s", resp.StatusCode, apiErr.Error.Type, Redact(apiErr.Error.Message))
		} else {
			m.Err = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return m, nil
	}
	if q.Stream && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		err = parseCompatibleStream(resp.Body, protocol, &m)
	} else {
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err == nil {
			err = parseCompatibleJSON(raw, protocol, &m)
		}
	}
	if err != nil {
		m.Err = Redact(err.Error())
	}
	m.Ms = time.Since(start).Milliseconds()
	return m, nil
}
func compatibleUsage(u map[string]json.RawMessage, m *Metrics) {
	if len(u) == 0 {
		return
	}
	present := func(v json.RawMessage) bool {
		return len(v) > 0 && string(v) != "null"
	}
	readInt := func(k string) int {
		var n int
		json.Unmarshal(u[k], &n)
		return n
	}
	nonNegRaw := func(v json.RawMessage) (int, bool) {
		if len(v) == 0 {
			return 0, false
		}
		if string(v) == "null" {
			return 0, true
		}
		var n int
		if json.Unmarshal(v, &n) != nil {
			return 0, false
		}
		if n < 0 {
			n = 0
		}
		return n, true
	}
	_, hasInput := u["input_tokens"]
	_, hasPrompt := u["prompt_tokens"]
	m.UsagePresent = (hasInput && present(u["input_tokens"])) || (hasPrompt && present(u["prompt_tokens"]))
	m.InputTokens = readInt("input_tokens")
	if present(u["prompt_tokens"]) {
		m.InputTokens = readInt("prompt_tokens")
	}
	m.RawInputTokens = m.InputTokens
	m.OutputTokens = readInt("output_tokens")
	m.OutputReported = present(u["output_tokens"])
	if present(u["completion_tokens"]) {
		m.OutputTokens = readInt("completion_tokens")
		m.OutputReported = true
	}
	var inputDetails, promptDetails map[string]json.RawMessage
	json.Unmarshal(u["input_tokens_details"], &inputDetails)
	json.Unmarshal(u["prompt_tokens_details"], &promptDetails)
	// Nested keys win even when they are zero or null. Positive top-level
	// aliases are only a fallback. This is the sub2api responses/chat order.
	switch {
	case len(inputDetails["cached_tokens"]) > 0:
		m.CacheRead, m.CacheReadReported = nonNegRaw(inputDetails["cached_tokens"])
	case len(promptDetails["cached_tokens"]) > 0:
		m.CacheRead, m.CacheReadReported = nonNegRaw(promptDetails["cached_tokens"])
	case present(u["cache_read_input_tokens"]):
		m.CacheRead, m.CacheReadReported = nonNegRaw(u["cache_read_input_tokens"])
	case present(u["cache_read_tokens"]):
		m.CacheRead, m.CacheReadReported = nonNegRaw(u["cache_read_tokens"])
	case present(u["cached_tokens"]):
		m.CacheRead, m.CacheReadReported = nonNegRaw(u["cached_tokens"])
	case present(u["prompt_cache_hit_tokens"]):
		m.CacheRead, m.CacheReadReported = nonNegRaw(u["prompt_cache_hit_tokens"])
	}
	nestedWrite := false
	m.promptCacheMissTokens = 0
	m.PromptCacheMissReported = false
	switch {
	case len(inputDetails["cache_write_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(inputDetails["cache_write_tokens"])
		nestedWrite = m.CacheWriteReported
	case len(promptDetails["cache_write_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(promptDetails["cache_write_tokens"])
		nestedWrite = m.CacheWriteReported
	case len(inputDetails["cache_creation_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(inputDetails["cache_creation_tokens"])
		nestedWrite = m.CacheWriteReported
	case len(promptDetails["cache_creation_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(promptDetails["cache_creation_tokens"])
		nestedWrite = m.CacheWriteReported
	case len(inputDetails["cached_creation_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(inputDetails["cached_creation_tokens"])
		nestedWrite = m.CacheWriteReported
	case len(promptDetails["cached_creation_tokens"]) > 0:
		m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(promptDetails["cached_creation_tokens"])
		nestedWrite = m.CacheWriteReported
	}
	if nestedWrite {
		m.CacheCreation1h = 0
	} else {
		switch {
		case present(u["cache_write_tokens"]) && readInt("cache_write_tokens") > 0:
			m.CacheCreation5m = readInt("cache_write_tokens")
			m.CacheWriteReported = true
		case present(u["cache_creation_input_tokens"]) && readInt("cache_creation_input_tokens") > 0:
			m.CacheCreation5m = readInt("cache_creation_input_tokens")
			m.CacheWriteReported = true
		case present(u["cache_write_input_tokens"]) && readInt("cache_write_input_tokens") > 0:
			m.CacheCreation5m = readInt("cache_write_input_tokens")
			m.CacheWriteReported = true
		case present(u["cache_creation_tokens"]) && readInt("cache_creation_tokens") > 0:
			m.CacheCreation5m = readInt("cache_creation_tokens")
			m.CacheWriteReported = true
		}
		var creation struct {
			Five *int `json:"ephemeral_5m_input_tokens"`
			Hour *int `json:"ephemeral_1h_input_tokens"`
		}
		if json.Unmarshal(u["cache_creation"], &creation) == nil && (creation.Five != nil || creation.Hour != nil) {
			aggregate := m.CacheCreation5m
			m.CacheCreation5m, m.CacheCreation1h = 0, 0
			if creation.Five != nil {
				m.CacheCreation5m = *creation.Five
			}
			if creation.Hour != nil {
				m.CacheCreation1h = *creation.Hour
			}
			if aggregate > m.CacheCreation5m+m.CacheCreation1h {
				m.CacheCreation5m = aggregate - m.CacheCreation1h
			}
			m.CacheWriteReported = true
		}
		if !m.CacheWriteReported && present(u["prompt_cache_miss_tokens"]) {
			m.CacheCreation5m, m.CacheWriteReported = nonNegRaw(u["prompt_cache_miss_tokens"])
			if m.CacheWriteReported {
				m.promptCacheMissTokens = m.CacheCreation5m
				m.PromptCacheMissReported = true
			}
		}
	}
	for _, rawWriteDetails := range []json.RawMessage{inputDetails["cache_write_tokens_details"], promptDetails["cache_write_tokens_details"]} {
		if len(rawWriteDetails) == 0 {
			continue
		}
		var writeDetails struct {
			TTL30m *int `json:"ttl_30m_tokens"`
			TTL12h *int `json:"ttl_12h_tokens"`
		}
		if json.Unmarshal(rawWriteDetails, &writeDetails) == nil && (writeDetails.TTL30m != nil || writeDetails.TTL12h != nil) {
			t30, t12 := 0, 0
			if writeDetails.TTL30m != nil && *writeDetails.TTL30m > 0 {
				t30 = *writeDetails.TTL30m
			}
			if writeDetails.TTL12h != nil && *writeDetails.TTL12h > 0 {
				t12 = *writeDetails.TTL12h
			}
			if t30+t12 > m.CacheCreation5m+m.CacheCreation1h {
				m.CacheCreation5m, m.CacheCreation1h = t30, t12
				m.promptCacheMissTokens = 0
				m.PromptCacheMissReported = false
			}
			m.CacheWriteReported = true
			break
		}
	}
	// Compatible APIs count cached tokens inside input/prompt_tokens.
	m.InputTokens -= m.CacheRead + m.CacheCreation5m + m.CacheCreation1h
	if m.InputTokens < 0 {
		m.InputTokens = 0
	}
	var outputDetailFields map[string]json.RawMessage
	outputRaw := u["output_tokens_details"]
	if outputRaw == nil {
		outputRaw = u["completion_tokens_details"]
	}
	if json.Unmarshal(outputRaw, &outputDetailFields) == nil {
		for _, key := range []string{"thinking_tokens", "reasoning_tokens", "thoughtsTokenCount", "thoughts_token_count"} {
			if rawVal, ok := outputDetailFields[key]; ok && present(rawVal) {
				m.ThinkingTokensReported = true
				var v int
				if json.Unmarshal(rawVal, &v) == nil && v > m.ThinkingTokens {
					m.ThinkingTokens = v
				}
			}
		}
	}
	for _, key := range []string{"thoughtsTokenCount", "thoughts_token_count", "reasoning_tokens", "thinking_tokens"} {
		if present(u[key]) {
			m.ThinkingTokensReported = true
			if v := readInt(key); v > m.ThinkingTokens {
				m.ThinkingTokens = v
			}
		}
	}
}

// recordCompatibleMetrics logs UsageTracker stats while keeping DeepSeek's
// regular uncached prompt_cache_miss_tokens accounted under input_tokens rather
// than billable cache_write_tokens, without altering Metrics.CacheCreation5m
// needed by cachecheck and inject's uncached-write guards.
func (c *Client) recordCompatibleMetrics(m Metrics) {
	billableIn := m.InputTokens
	billableWrite := m.CacheCreation5m + m.CacheCreation1h
	if m.promptCacheMissTokens > 0 && billableWrite >= m.promptCacheMissTokens {
		billableWrite -= m.promptCacheMissTokens
		if m.RawInputTokens > 0 {
			billableIn = m.RawInputTokens - m.CacheRead - billableWrite
			if billableIn < 0 {
				billableIn = 0
			}
		} else {
			billableIn += m.promptCacheMissTokens
		}
	}
	c.recordUsage(billableIn, m.OutputTokens, m.CacheRead, billableWrite)
}

func hasReasoningValue(reasoningContent string, reasoning json.RawMessage) bool {
	if reasoningContent != "" {
		return true
	}
	trimmed := strings.TrimSpace(string(reasoning))
	if trimmed == "" || trimmed == "null" || trimmed == `""` || trimmed == "[]" || trimmed == "{}" {
		return false
	}
	return true
}

func extractReasoningText(reasoningContent string, reasoning json.RawMessage) string {
	if reasoningContent != "" {
		return reasoningContent
	}
	if len(reasoning) == 0 || string(reasoning) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(reasoning, &s) == nil {
		return s
	}
	return ""
}

func parseCompatibleJSON(raw []byte, protocol string, m *Metrics) error {
	extractToolEvidence(raw, protocol, m)
	var d struct {
		ID                string `json:"id"`
		Model             string `json:"model"`
		Error             json.RawMessage
		Status            string
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage         map[string]json.RawMessage
		UsageMetadata *struct {
			ThoughtsTokenCount *int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
		Output []struct {
			Type    string
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			}
			Summary []struct{ Type, Text string }
		}
		Choices []struct {
			Message struct {
				Content          string          `json:"content"`
				Refusal          string          `json:"refusal"`
				ReasoningContent string          `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return fmt.Errorf("invalid upstream JSON")
	}
	if len(d.Error) > 0 && string(d.Error) != "null" {
		return fmt.Errorf("upstream error")
	}
	m.ResponseID = firstNonEmpty(d.ID, m.ResponseID)
	m.ResponseModel = firstNonEmpty(d.Model, m.ResponseModel)
	compatibleUsage(d.Usage, m)
	if d.UsageMetadata != nil && d.UsageMetadata.ThoughtsTokenCount != nil {
		m.ThinkingTokensReported = true
		if *d.UsageMetadata.ThoughtsTokenCount > m.ThinkingTokens {
			m.ThinkingTokens = *d.UsageMetadata.ThoughtsTokenCount
		}
	}
	if protocol == "responses" {
		if d.Output == nil {
			return fmt.Errorf("missing response output")
		}
		sawRefusal := false
		var refusalText string
		for _, o := range d.Output {
			if o.Type == "reasoning" {
				m.HasReasoningBlock = true
				for _, s := range o.Summary {
					m.ThinkingText += s.Text
				}
			}
			for _, b := range o.Content {
				switch b.Type {
				case "output_text":
					m.Answer += b.Text
				case "refusal":
					sawRefusal = true
					if b.Refusal != "" {
						refusalText += b.Refusal
					} else if b.Text != "" {
						refusalText += b.Text
					}
				case "reasoning_text", "summary_text":
					m.HasReasoningBlock = true
					m.ThinkingText += b.Text
				}
			}
		}
		if m.Answer == "" && refusalText != "" {
			m.Answer = refusalText
		}
		m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
		if m.ThinkLen > 0 {
			m.HasReasoningBlock = true
		}
		m.StopReason = "end_turn"
		if sawRefusal {
			m.StopReason = "refusal"
		} else if d.Status == "incomplete" {
			if d.IncompleteDetails != nil && d.IncompleteDetails.Reason == "content_filter" {
				m.StopReason = "refusal"
			} else {
				m.StopReason = "max_tokens"
			}
		}
	} else {
		if len(d.Choices) == 0 {
			return fmt.Errorf("missing choices")
		}
		m.Answer = d.Choices[0].Message.Content
		sawRefusal := false
		if m.Answer == "" && d.Choices[0].Message.Refusal != "" {
			m.Answer = d.Choices[0].Message.Refusal
			sawRefusal = true
		}
		if hasReasoningValue(d.Choices[0].Message.ReasoningContent, d.Choices[0].Message.Reasoning) {
			m.HasReasoningBlock = true
		}
		if rt := extractReasoningText(d.Choices[0].Message.ReasoningContent, d.Choices[0].Message.Reasoning); rt != "" {
			m.ThinkingText = rt
			m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
		}
		m.StopReason = d.Choices[0].FinishReason
		if m.StopReason == "length" {
			m.StopReason = "max_tokens"
		} else if sawRefusal || m.StopReason == "content_filter" {
			m.StopReason = "refusal"
		}
	}
	return nil
}
func parseCompatibleStream(body io.Reader, protocol string, m *Metrics) error {
	limit := maxSSEStreamBytes
	lr := &io.LimitedReader{R: body, N: limit + 1}
	scanner := bufio.NewScanner(lr)
	scanner.Buffer(make([]byte, 65536), 4<<20)
	var lines []string
	var sawStreamRefusal bool
	var answerBuf strings.Builder
	var thinkingBuf strings.Builder
	defer func() {
		if answerBuf.Len() > 0 {
			m.Answer += answerBuf.String()
		}
		if thinkingBuf.Len() > 0 {
			m.ThinkingText += thinkingBuf.String()
		}
		if m.ThinkingText != "" {
			m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
		}
	}()
	flush := func() error {
		if len(lines) == 0 {
			return nil
		}
		raw := strings.Join(lines, "\n")
		lines = nil
		if raw == "[DONE]" {
			m.StreamComplete = true
			return nil
		}
		var d struct {
			ID            string `json:"id"`
			Model         string `json:"model"`
			Type          string
			Delta         string
			Response      json.RawMessage
			Item          map[string]any
			Annotation    map[string]any
			Usage         map[string]json.RawMessage
			UsageMetadata *struct {
				ThoughtsTokenCount *int `json:"thoughtsTokenCount"`
			} `json:"usageMetadata"`
			Error   json.RawMessage
			Choices []struct {
				Delta struct {
					Content          string          `json:"content"`
					Refusal          string          `json:"refusal"`
					ReasoningContent string          `json:"reasoning_content"`
					Reasoning        json.RawMessage `json:"reasoning"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return fmt.Errorf("invalid SSE JSON")
		}
		if d.ID != "" && m.ResponseID == "" {
			m.ResponseID = d.ID
		}
		if d.Model != "" && m.ResponseModel == "" {
			m.ResponseModel = d.Model
		}
		if d.Type == "error" || d.Type == "response.failed" || (len(d.Error) > 0 && string(d.Error) != "null") {
			if detail := extractStreamErrorDetail(d.Error, d.Response); detail != "" {
				return fmt.Errorf("upstream stream error: %s", detail)
			}
			return fmt.Errorf("upstream stream error")
		}
		if d.UsageMetadata != nil && d.UsageMetadata.ThoughtsTokenCount != nil {
			m.ThinkingTokensReported = true
			if *d.UsageMetadata.ThoughtsTokenCount > m.ThinkingTokens {
				m.ThinkingTokens = *d.UsageMetadata.ThoughtsTokenCount
			}
		}
		if protocol == "responses" {
			switch d.Type {
			case "response.created", "response.in_progress":
				if len(d.Response) > 0 && string(d.Response) != "null" {
					var hdr struct {
						ID    string `json:"id"`
						Model string `json:"model"`
					}
					if json.Unmarshal(d.Response, &hdr) == nil {
						m.ResponseID = firstNonEmpty(hdr.ID, m.ResponseID)
						m.ResponseModel = firstNonEmpty(hdr.Model, m.ResponseModel)
					}
				}
			case "response.output_text.delta":
				answerBuf.WriteString(d.Delta)
			case "response.refusal.delta":
				sawStreamRefusal = true
				answerBuf.WriteString(d.Delta)
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				m.HasReasoningBlock = true
				thinkingBuf.WriteString(d.Delta)
			case "response.output_item.done":
				extractResponsesSearchItem(d.Item, m)
			case "response.output_text.annotation.added":
				if d.Annotation != nil && d.Annotation["type"] == "url_citation" {
					addSearchURL(m, d.Annotation["url"])
				}
			case "response.completed", "response.incomplete":
				prevThinking := m.ThinkingText + thinkingBuf.String()
				prevHasReasoning := m.HasReasoningBlock
				answerBuf.Reset()
				thinkingBuf.Reset()
				m.Answer = ""
				m.ThinkingText = ""
				if err := parseCompatibleJSON(d.Response, protocol, m); err != nil {
					return err
				}
				if sawStreamRefusal && m.StopReason != "refusal" {
					m.StopReason = "refusal"
				}
				if m.ThinkingText == "" && prevThinking != "" {
					m.ThinkingText = prevThinking
					m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
				}
				m.HasReasoningBlock = m.HasReasoningBlock || prevHasReasoning
				m.StreamComplete = true
			}
		} else {
			for _, c := range d.Choices {
				answerBuf.WriteString(c.Delta.Content)
				if c.Delta.Refusal != "" {
					sawStreamRefusal = true
					answerBuf.WriteString(c.Delta.Refusal)
				}
				if hasReasoningValue(c.Delta.ReasoningContent, c.Delta.Reasoning) {
					m.HasReasoningBlock = true
				}
				if rt := extractReasoningText(c.Delta.ReasoningContent, c.Delta.Reasoning); rt != "" {
					thinkingBuf.WriteString(rt)
				}
				if c.FinishReason != nil {
					m.StopReason = *c.FinishReason
					if m.StopReason == "length" {
						m.StopReason = "max_tokens"
					} else if sawStreamRefusal || m.StopReason == "content_filter" {
						m.StopReason = "refusal"
					}
				}
			}
			if len(d.Usage) > 0 {
				compatibleUsage(d.Usage, m)
			}
		}
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			if m.StreamComplete {
				return nil
			}
		} else if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !m.StreamComplete && lr.N == 0 {
		return streamSizeLimitError(limit)
	}
	if err := flush(); err != nil {
		return err
	}
	if !m.StreamComplete {
		return fmt.Errorf("upstream stream interrupted")
	}
	return nil
}

// userWireContent renders the prompt plus any inline images in the shape the
// selected OpenAI-compatible protocol expects.
func userWireContent(q CallRequest, protocol string) any {
	return wireContentWithImages(userPlain(q), q.Images, protocol)
}

func wireContentWithImages(text string, images []Image, protocol string) any {
	if len(images) == 0 {
		return text
	}
	parts := []any{}
	if protocol == "responses" {
		if strings.TrimSpace(text) != "" {
			parts = append(parts, map[string]any{"type": "input_text", "text": text})
		}
		for _, img := range images {
			parts = append(parts, map[string]any{"type": "input_image", "image_url": dataURL(img)})
		}
		return parts
	}
	if strings.TrimSpace(text) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	for _, img := range images {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL(img)}})
	}
	return parts
}

func extractStreamErrorDetail(errRaw, respRaw json.RawMessage) string {
	parseErr := func(raw json.RawMessage) string {
		if len(raw) == 0 || string(raw) == "null" {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		var obj struct {
			Code    string `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			parts := make([]string, 0, 2)
			if obj.Code != "" {
				parts = append(parts, obj.Code)
			} else if obj.Type != "" {
				parts = append(parts, obj.Type)
			}
			if obj.Message != "" {
				parts = append(parts, obj.Message)
			}
			if len(parts) > 0 {
				return strings.Join(parts, ": ")
			}
		}
		return ""
	}
	if s := parseErr(errRaw); s != "" {
		return s
	}
	if len(respRaw) > 0 && string(respRaw) != "null" {
		var env struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(respRaw, &env) == nil {
			if s := parseErr(env.Error); s != "" {
				return s
			}
		}
	}
	return ""
}

func dataURL(img Image) string {
	return "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
}
