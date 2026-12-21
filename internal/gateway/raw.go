package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// RawResult is the subset of a Messages response the deep Claude checks need.
type RawResult struct {
	Status        int
	Err           string
	Answer        string
	StopReason    string
	ResponseID    string
	ResponseModel string
	Transforms    []string
	// HasInputTransformations reports whether the upstream sent the
	// input_transformations field (emitted under thinking-binding-controls beta,
	// as [] when nothing was transformed).
	HasInputTransformations bool
	Fields                  []string
	InputTokens             int
	OutputTokens            int
	ThinkingTokens          int
	ThinkingLen             int
	ThinkingText            string
	Signature               string
	ToolUseCount            int
	ToolUseInput            string
	CacheCreation5m         int
	CacheCreation1h         int
	CacheRead               int
	HasCompaction           bool
	AppliedEdits            int
	ClearedInputTokens      int
	// TextChunkLens and TextChunkTimesMs record rune lengths and relative arrival
	// timestamps (ms since request start) of non-empty SSE text_delta frames.
	TextChunkLens    []int
	TextChunkTimesMs []int64
	RawBody          []byte
}

// PostMessagesRaw POSTs an arbitrary Messages body. The deep checks need
// request shapes the typed client does not model: block_binding, context
// management edits, assistant tool_use turns and extra beta headers.
func (c *Client) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (RawResult, error) {
	var out RawResult
	wireBody := c.applyClaudeRawBody(body, "/messages")
	raw, err := json.Marshal(wireBody)
	if err != nil {
		return out, err
	}
	callCtx := ctx
	if timeoutSeconds > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, apiBase(c.BaseURL)+"/messages", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	c.applyClaudeHeaders(req, beta, "/messages")
	reqStart := time.Now()
	resp, err := c.http().Do(req)
	if err != nil {
		return out, fmt.Errorf("%s", Redact(err.Error()))
	}
	defer resp.Body.Close()
	defer func() {
		cacheWrite := out.CacheCreation5m + out.CacheCreation1h
		c.recordUsage(out.InputTokens, out.OutputTokens, out.CacheRead, cacheWrite)
		if c.Telemetry != nil {
			estIn, hasImg, hasTools, hasPDF, hasSchema, hasPriorSig := inspectRawMessagesBody(body)
			c.recordTelemetry(ProbeCallEvent{
				Probe:        ProbeTag(ctx),
				Protocol:     "messages",
				MsgIDPrefix:  ClassifyMsgIDPrefix(out.ResponseID),
				RespModel:    out.ResponseModel,
				ErrWrapper:   ClassifyErrWrapper(out.Err),
				Status:       out.Status,
				BilledIn:     out.InputTokens + out.CacheRead + cacheWrite,
				InputTokens:  out.InputTokens,
				CacheRead:    out.CacheRead,
				CacheWrite:   cacheWrite,
				OutputTokens: out.OutputTokens,
				EstIn:        estIn,
				Ms:           time.Since(reqStart).Milliseconds(),
				UsagePresent: out.InputTokens > 0 || out.OutputTokens > 0 || out.CacheRead > 0 || cacheWrite > 0,
				HasImage:     hasImg,
				HasTools:     hasTools,
				HasPDF:       hasPDF,
				HasSchema:    hasSchema,
				HasPriorSig:  hasPriorSig,
			})
		}
	}()
	out.Status = resp.StatusCode
	if out.Status == 200 && wantsStream(body) {
		parseSSEStream(io.LimitReader(resp.Body, maxSSEStreamBytes), reqStart, &out)
		return out, nil
	}
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	out.RawBody = payload
	var parsed struct {
		ID         string   `json:"id"`
		Model      string   `json:"model"`
		StopReason string   `json:"stop_reason"`
		Usage      rawUsage `json:"usage"`
		Error      struct {
			Message string `json:"message"`
		} `json:"error"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			Input     json.RawMessage `json:"input"`
		} `json:"content"`
		ContextManagement struct {
			AppliedEdits []struct {
				Type               string `json:"type"`
				ClearedToolUses    int    `json:"cleared_tool_uses"`
				ClearedInputTokens int    `json:"cleared_input_tokens"`
			} `json:"applied_edits"`
		} `json:"context_management"`
		InputTransformations json.RawMessage `json:"input_transformations"`
	}
	if err := json.Unmarshal(payload, &parsed); err == nil {
		out.ResponseID = firstNonEmpty(parsed.ID, out.ResponseID)
		out.ResponseModel = firstNonEmpty(parsed.Model, out.ResponseModel)
		out.StopReason = parsed.StopReason
		applyRawUsage(parsed.Usage, &out)
		out.Err = strings.TrimSpace(parsed.Error.Message)
		var thinkBlocks []thinkingBlock
		for _, block := range parsed.Content {
			switch block.Type {
			case "text":
				out.Answer += block.Text
			case "thinking", "redacted_thinking":
				if block.Thinking != "" {
					out.ThinkingLen += len([]rune(block.Thinking))
				}
				thinkBlocks = append(thinkBlocks, thinkingBlock{thinking: block.Thinking, signature: block.Signature})
			case "tool_use":
				out.ToolUseCount++
				if len(block.Input) > 0 {
					out.ToolUseInput += string(block.Input)
				}
			case "compaction":
				out.HasCompaction = true
			}
		}
		if len(thinkBlocks) > 0 {
			out.ThinkingText, out.Signature = selectThinkingBlock(thinkBlocks)
		}
		out.AppliedEdits = len(parsed.ContextManagement.AppliedEdits)
		for _, ed := range parsed.ContextManagement.AppliedEdits {
			out.ClearedInputTokens += ed.ClearedInputTokens
		}
		applyInputTransformations(parsed.InputTransformations, &out)
		var fields map[string]json.RawMessage
		if json.Unmarshal(payload, &fields) == nil {
			for key := range fields {
				out.Fields = append(out.Fields, key)
			}
		}
	}
	if out.Err == "" && out.Status != 200 {
		out.Err = strings.TrimSpace(string(payload))
		if len(out.Err) > 300 {
			out.Err = out.Err[:300]
		}
	}
	return out, nil
}

type rawCacheCreation struct {
	Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
	Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
}

type rawUsageIteration struct {
	Type               string            `json:"type"`
	InputTokens        int               `json:"input_tokens"`
	OutputTokens       int               `json:"output_tokens"`
	CacheReadInput     int               `json:"cache_read_input_tokens"`
	CacheCreationInput int               `json:"cache_creation_input_tokens"`
	CacheCreation      *rawCacheCreation `json:"cache_creation"`
}

type rawUsage struct {
	InputTokens         int               `json:"input_tokens"`
	OutputTokens        int               `json:"output_tokens"`
	CacheReadInput      int               `json:"cache_read_input_tokens"`
	CacheCreationInput  int               `json:"cache_creation_input_tokens"`
	CacheCreation       *rawCacheCreation `json:"cache_creation"`
	OutputTokensDetails struct {
		ThinkingTokens int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	Iterations []rawUsageIteration `json:"iterations"`
}

func applyRawUsage(usage rawUsage, out *RawResult) {
	in := usage.InputTokens
	outTok := usage.OutputTokens
	read := usage.CacheReadInput
	var c5, c1 int
	hasBreakdown := false
	if usage.CacheCreation != nil {
		c5 = usage.CacheCreation.Ephemeral5m
		c1 = usage.CacheCreation.Ephemeral1h
		hasBreakdown = c5 > 0 || c1 > 0
	}
	createTotal := usage.CacheCreationInput
	// Compaction responses can report top-level input_tokens=0 while billing
	// per-iteration counts inside usage.iterations.
	if len(usage.Iterations) > 0 && in == 0 {
		var iterIn, iterOut, iterRead, iter5m, iter1h int
		for _, it := range usage.Iterations {
			iterIn += it.InputTokens
			iterOut += it.OutputTokens
			iterRead += it.CacheReadInput
			var ic5, ic1 int
			if it.CacheCreation != nil {
				ic5 = it.CacheCreation.Ephemeral5m
				ic1 = it.CacheCreation.Ephemeral1h
			}
			if it.CacheCreationInput > ic5+ic1 {
				ic5 = it.CacheCreationInput - ic1
			}
			iter5m += ic5
			iter1h += ic1
		}
		if iterIn > 0 {
			in = iterIn
		}
		if outTok == 0 && iterOut > 0 {
			outTok = iterOut
		}
		if read == 0 && iterRead > 0 {
			read = iterRead
		}
		if !hasBreakdown && createTotal == 0 && (iter5m > 0 || iter1h > 0) {
			c5, c1 = iter5m, iter1h
			hasBreakdown = true
		}
	}
	if in > 0 {
		out.InputTokens = in
	}
	if outTok > 0 {
		out.OutputTokens = outTok
	}
	if usage.OutputTokensDetails.ThinkingTokens > 0 {
		out.ThinkingTokens = usage.OutputTokensDetails.ThinkingTokens
	}
	if read > 0 {
		out.CacheRead = read
	}
	if hasBreakdown {
		out.CacheCreation5m = c5
		out.CacheCreation1h = c1
	}
	if createTotal > out.CacheCreation5m+out.CacheCreation1h {
		out.CacheCreation5m = createTotal - out.CacheCreation1h
	}
}

func applyInputTransformations(raw json.RawMessage, out *RawResult) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return
	}
	out.HasInputTransformations = true
	var transforms []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &transforms) == nil {
		seen := make(map[string]bool, len(out.Transforms))
		for _, existing := range out.Transforms {
			seen[existing] = true
		}
		for _, t := range transforms {
			if t.Type != "" && !seen[t.Type] {
				seen[t.Type] = true
				out.Transforms = append(out.Transforms, t.Type)
			}
		}
	}
}

func wantsStream(body map[string]any) bool {
	stream, _ := body["stream"].(bool)
	return stream
}

// parseSSEStream incrementally scans SSE lines so chunk arrival timestamps can
// be measured accurately alongside usage, text, and thinking signatures.
func parseSSEStream(r io.Reader, reqStart time.Time, out *RawResult) {
	thinkingByIdx := map[int]*thinkingBlock{}
	var thinkingOrder []int
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for scanner.Scan() {
		applySSELine(scanner.Text(), time.Since(reqStart).Milliseconds(), true, out, thinkingByIdx, &thinkingOrder)
	}
	finalizeSSEThinking(thinkingByIdx, thinkingOrder, out)
}

// parseSSEUsage walks buffered Stream events. Usage and cache counters arrive in
// message_start / message_delta; text and signatures arrive as deltas.
func parseSSEUsage(payload []byte, out *RawResult) {
	thinkingByIdx := map[int]*thinkingBlock{}
	var thinkingOrder []int
	for _, line := range strings.Split(string(payload), "\n") {
		applySSELine(line, 0, false, out, thinkingByIdx, &thinkingOrder)
	}
	finalizeSSEThinking(thinkingByIdx, thinkingOrder, out)
}

func finalizeSSEThinking(thinkingByIdx map[int]*thinkingBlock, thinkingOrder []int, out *RawResult) {
	if len(thinkingOrder) > 0 {
		ordered := make([]thinkingBlock, 0, len(thinkingOrder))
		for _, idx := range thinkingOrder {
			ordered = append(ordered, *thinkingByIdx[idx])
		}
		out.ThinkingText, out.Signature = selectThinkingBlock(ordered)
	}
}

func applySSELine(line string, elapsedMs int64, recordTime bool, out *RawResult, thinkingByIdx map[int]*thinkingBlock, thinkingOrder *[]int) {
	getThinking := func(idx int) *thinkingBlock {
		tb, ok := thinkingByIdx[idx]
		if !ok {
			tb = &thinkingBlock{}
			thinkingByIdx[idx] = tb
			*thinkingOrder = append(*thinkingOrder, idx)
		}
		return tb
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "data:") {
		return
	}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if data == "" || data == "[DONE]" {
		return
	}
	var event struct {
		Index   int    `json:"index"`
		Type    string `json:"type"`
		Message struct {
			ID                   string          `json:"id"`
			Model                string          `json:"model"`
			Usage                rawUsage        `json:"usage"`
			InputTransformations json.RawMessage `json:"input_transformations"`
		} `json:"message"`
		ContentBlock struct {
			Type      string `json:"type"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
		} `json:"content_block"`
		Delta struct {
			Type                 string          `json:"type"`
			Text                 string          `json:"text"`
			Thinking             string          `json:"thinking"`
			Signature            string          `json:"signature"`
			PartialJSON          string          `json:"partial_json"`
			StopReason           string          `json:"stop_reason"`
			InputTransformations json.RawMessage `json:"input_transformations"`
		} `json:"delta"`
		ContextManagement struct {
			AppliedEdits []struct {
				Type               string `json:"type"`
				ClearedInputTokens int    `json:"cleared_input_tokens"`
			} `json:"applied_edits"`
		} `json:"context_management"`
		InputTransformations json.RawMessage `json:"input_transformations"`
		Usage                rawUsage        `json:"usage"`
		Error                struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(data), &event) != nil {
		return
	}
	switch event.Type {
	case "message_start":
		out.ResponseID = firstNonEmpty(event.Message.ID, out.ResponseID)
		out.ResponseModel = firstNonEmpty(event.Message.Model, out.ResponseModel)
		applyRawUsage(event.Message.Usage, out)
		applyInputTransformations(event.Message.InputTransformations, out)
	case "content_block_start":
		switch event.ContentBlock.Type {
		case "compaction":
			out.HasCompaction = true
		case "tool_use":
			out.ToolUseCount++
		case "thinking", "redacted_thinking":
			tb := getThinking(event.Index)
			if event.ContentBlock.Thinking != "" {
				tb.thinking += event.ContentBlock.Thinking
				out.ThinkingLen += len([]rune(event.ContentBlock.Thinking))
			}
			if event.ContentBlock.Signature != "" {
				tb.signature += event.ContentBlock.Signature
			}
		}
	case "content_block_delta":
		switch event.Delta.Type {
		case "text_delta":
			if event.Delta.Text != "" {
				out.Answer += event.Delta.Text
				out.TextChunkLens = append(out.TextChunkLens, len([]rune(event.Delta.Text)))
				if recordTime {
					out.TextChunkTimesMs = append(out.TextChunkTimesMs, elapsedMs)
				}
			}
		case "thinking_delta":
			if event.Delta.Thinking != "" {
				getThinking(event.Index).thinking += event.Delta.Thinking
				out.ThinkingLen += len([]rune(event.Delta.Thinking))
			}
		case "signature_delta":
			if event.Delta.Signature != "" {
				getThinking(event.Index).signature += event.Delta.Signature
			}
		case "input_json_delta":
			if event.Delta.PartialJSON != "" {
				out.ToolUseInput += event.Delta.PartialJSON
			}
		}
	case "message_delta":
		applyRawUsage(event.Usage, out)
		applyInputTransformations(event.InputTransformations, out)
		applyInputTransformations(event.Delta.InputTransformations, out)
		if event.Delta.StopReason != "" {
			out.StopReason = event.Delta.StopReason
		}
		if len(event.ContextManagement.AppliedEdits) > 0 {
			out.AppliedEdits = len(event.ContextManagement.AppliedEdits)
			cleared := 0
			for _, ed := range event.ContextManagement.AppliedEdits {
				cleared += ed.ClearedInputTokens
			}
			out.ClearedInputTokens = cleared
		}
	case "error":
		out.Err = strings.TrimSpace(event.Error.Message)
	}
}

// ChatRawResult holds the unparsed response payload and SSE frames for
// OpenAI-compatible protocol audits such as DeepSeek official channel verification.
type ChatRawResult struct {
	Status      int
	ContentType string
	Body        []byte
	SSEData     []string
	Ms          int64
	Err         string
}

// PostChatRaw sends a raw JSON body to an OpenAI-compatible path (defaulting to
// /chat/completions) while keeping raw wire bytes, SSE data lines, and usage
// tracking intact.
func (c *Client) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (ChatRawResult, error) {
	var out ChatRawResult
	if path == "" {
		path = "/chat/completions"
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, err
	}
	callCtx := ctx
	if timeoutSeconds > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, apiBase(c.BaseURL)+path, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.compatibleUA())
	start := time.Now()
	resp, err := c.http().Do(req)
	if err != nil {
		out.Ms = time.Since(start).Milliseconds()
		return out, fmt.Errorf("%s", Redact(err.Error()))
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out.Ms = time.Since(start).Milliseconds()
	out.Status = resp.StatusCode
	out.ContentType = resp.Header.Get("Content-Type")
	out.Body = payload

	// Record token usage so total audit consumption stays accurate.
	if out.Status == http.StatusOK && (wantsStream(body) || strings.Contains(strings.ToLower(out.ContentType), "text/event-stream")) {
		var m Metrics
		for _, line := range strings.Split(string(payload), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" {
				continue
			}
			out.SSEData = append(out.SSEData, data)
			if data == "[DONE]" {
				continue
			}
			var chunk struct {
				Usage   map[string]json.RawMessage `json:"usage"`
				Choices []struct {
					Usage map[string]json.RawMessage `json:"usage"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(data), &chunk) == nil {
				if len(chunk.Usage) > 0 {
					compatibleUsage(chunk.Usage, &m)
				} else {
					for _, ch := range chunk.Choices {
						if len(ch.Usage) > 0 {
							compatibleUsage(ch.Usage, &m)
							break
						}
					}
				}
			}
		}
		if m.UsagePresent || m.OutputTokens > 0 {
			c.recordCompatibleMetrics(m)
		} else {
			c.recordUsage(0, 0, 0, 0)
		}
		return out, nil
	}
	if out.Status == http.StatusOK && path == "/chat/completions" {
		var parsed struct {
			Usage map[string]json.RawMessage `json:"usage"`
		}
		if json.Unmarshal(payload, &parsed) == nil && len(parsed.Usage) > 0 {
			var m Metrics
			compatibleUsage(parsed.Usage, &m)
			c.recordCompatibleMetrics(m)
			return out, nil
		}
	}
	c.recordUsage(0, 0, 0, 0)
	if out.Status != http.StatusOK {
		var apiErr struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(payload, &apiErr) == nil && strings.TrimSpace(apiErr.Error.Message) != "" {
			out.Err = strings.TrimSpace(apiErr.Error.Message)
		} else {
			out.Err = fmt.Sprintf("HTTP %d", out.Status)
		}
	}
	return out, nil
}
