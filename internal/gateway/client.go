package gateway

import (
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

const (
	DefaultUA           = "claude-cli/" + DefaultCLIVersion + " (external, cli)"
	DefaultCompatibleUA = "openai-go/1.0"
)

type ThinkingConfig struct {
	Type         string `json:"type"`
	Display      string `json:"display,omitempty"`
	BudgetTokens int    `json:"budget_tokens"`
}

type CacheControl struct {
	TTL string
}

type SystemBlock struct {
	Text         string
	CacheControl *CacheControl
}

// Image is one inline prompt image; Data is raw bytes and each protocol
// encodes it as base64 itself.
type Image struct {
	MIME string
	Data []byte
}

type TextBlock struct {
	Text         string
	CacheControl *CacheControl
}

type CallRequest struct {
	Validate                 func(Metrics) error
	ToolReply                *ToolReply
	Tools                    []ToolDefinition
	ForceTool                string
	WebSearch                bool
	suppressWebSearchInclude bool
	useMaxCompletionTokens   bool
	protocolOverride         string
	Effort                   string
	// SuppressDefaultEffort keeps the client-wide default out of this request.
	// Fingerprint sampling must not add a reasoning level of its own.
	SuppressDefaultEffort  bool
	Model                  string
	MaxTokens              int
	Prompt                 string
	Images                 []Image
	PromptCacheControl     *CacheControl
	UserPrefix             []TextBlock
	History                []ConversationMessage
	System                 []SystemBlock
	Thinking               *ThinkingConfig
	Temperature            *float64
	PriorUser              string
	PriorThinking          string
	PriorAnswer            string
	PriorSignature         string
	StopOnInvalidSignature bool
	Stream                 bool
	// Betas are extra anthropic-beta flags the caller asked for. They are
	// merged with the flags this client adds itself, never replaced.
	Betas []string
	// PromptCacheKey is forwarded as body["prompt_cache_key"] on OpenAI
	// /v1/responses requests to keep multi-turn probes pinned to one cache lane.
	PromptCacheKey string
	// TimeoutSeconds overrides the per-request timeout when > 0. When 0 the
	// request runs under the context deadline only.
	TimeoutSeconds int
}

// thinkingDisplayUpdatesBeta gates thinking.display="updates". Without it the
// API accepts only the generally available display values and returns 400.
const thinkingDisplayUpdatesBeta = "thinking-display-updates-2026-08-18"

// betaHeader builds one comma-separated anthropic-beta value. Caller flags are
// kept as given; flags required by the request body are appended when missing.
// Duplicates are dropped, order is preserved.
func betaHeader(req CallRequest) string {
	var flags []string
	seen := map[string]bool{}
	add := func(raw string) {
		for _, f := range strings.Split(raw, ",") {
			f = strings.TrimSpace(f)
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			flags = append(flags, f)
		}
	}
	for _, b := range req.Betas {
		add(b)
	}
	hasSignedThinking := req.PriorSignature != ""
	if !hasSignedThinking {
		for _, m := range req.History {
			if m.Role == "assistant" && m.Signature != "" {
				hasSignedThinking = true
				break
			}
		}
	}
	if hasSignedThinking && req.Thinking != nil && req.Thinking.Type == "enabled" {
		add("interleaved-thinking-2025-05-14")
	}
	if req.Thinking != nil && req.Thinking.Display == "updates" {
		add(thinkingDisplayUpdatesBeta)
	}
	return strings.Join(flags, ",")
}

type ConversationMessage struct {
	Role         string
	Content      string
	Thinking     string
	Signature    string
	Images       []Image
	CacheControl *CacheControl
}

type Metrics struct {
	ToolCalls          []ToolCall
	WebSearchInvoked   bool
	WebSearchCompleted bool
	SearchURLs         []string
	Attempts           int
	Protocol           string
	// Effort is the reasoning effort actually sent on the final attempt; an
	// empty value means the request went out without one. EffortFallback marks
	// a retry that dropped the site default because the upstream rejected it.
	Effort                  string
	EffortFallback          bool
	CacheReadReported       bool
	CacheWriteReported      bool
	PromptCacheMissReported bool
	Status                  int
	Ms                      int64
	Err                     string
	Answer                  string
	Blocks                  []string
	StopReason              string
	RefusalCategory         string
	InputTokens             int
	RawInputTokens          int
	OutputTokens            int
	OutputReported          bool
	// ThinkingTokens comes from usage.output_tokens_details.thinking_tokens.
	ThinkingTokens         int
	ThinkingTokensReported bool
	HasReasoningBlock      bool
	CacheCreation5m        int
	CacheCreation1h        int
	CacheRead              int
	promptCacheMissTokens  int
	ThinkLen               int
	SigLen                 int
	ThinkingText           string
	Signature              string
	// CacheHeader is the first non-empty of x-cache / cf-cache-status.
	CacheHeader   string
	ResponseID    string
	ResponseModel string
	// Via is "direct" for plain HTTP transport, "proxy" once a proxy
	// transport is installed on Client.HTTP.
	Via string
	// SSEFrames holds raw `data: ` payload lines when Stream is true.
	UsagePresent   bool
	StreamComplete bool
	FirstByteMs    int64
	SSEFrames      []string
}

type Client struct {
	Mode string
	// DefaultEffort is used when a request does not set one. Detection runs at
	// "medium"; a rejected effort falls back to sending nothing.
	DefaultEffort string
	NoRetry       bool
	// AllowAdaptation lets CallMessages still run bounded deterministic
	// compatibility adaptations (e.g. stream:true on stream-only endpoints or
	// 404 /responses -> /chat/completions fallback) when NoRetry disables
	// transient 5xx/429 backoff retries.
	AllowAdaptation bool
	RetryDelay      time.Duration
	BaseURL         string
	Key             string
	HTTP            *http.Client
	UA              string
	sdkUA           string
	Usage           *UsageTracker
	Telemetry       *TelemetryTracker
	ClaudeCodeMimic bool
	CodexCLIMimic   bool
	ClientDeviceID  string
	ClientSessionID string
}

func apiBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	for _, suffix := range []string{"/chat/completions", "/messages", "/responses", "/models"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimRight(strings.TrimSuffix(base, suffix), "/")
			break
		}
	}
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return base
}

type wireSystemBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text"`
	CacheControl *map[string]any `json:"cache_control,omitempty"`
}

type wireThinking struct {
	Type         string `json:"type"`
	Display      string `json:"display,omitempty"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type wireMetadata struct {
	UserID string `json:"user_id"`
}

type wireRequest struct {
	Temperature  *float64          `json:"temperature,omitempty"`
	Tools        []any             `json:"tools,omitempty"`
	ToolChoice   any               `json:"tool_choice,omitempty"`
	OutputConfig map[string]string `json:"output_config,omitempty"`
	Metadata     *wireMetadata     `json:"metadata,omitempty"`
	Model        string            `json:"model"`
	MaxTokens    int               `json:"max_tokens"`
	Stream       bool              `json:"stream"`
	System       []wireSystemBlock `json:"system,omitempty"`
	Thinking     *wireThinking     `json:"thinking,omitempty"`
	Messages     []wireMessage     `json:"messages"`
}

type wireMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func (c *Client) ua() string {
	if c.UA != "" {
		return c.UA
	}
	if c.ClaudeCodeMimic {
		return DefaultUA
	}
	return c.defaultSDKUA()
}

func (c *Client) compatibleUA() string {
	if c.UA != "" {
		return c.UA
	}
	return DefaultCompatibleUA
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// CallMessages POSTs one /v1/messages request and returns full response
// metrics. HTTP-level errors and API error bodies land in Metrics.Err, not in
// the returned Go error; the Go error is reserved for transport failures.
// 429 handling is the caller's job.
func (c *Client) callMessagesOnce(ctx context.Context, req CallRequest) (Metrics, error) {
	base := apiBase(c.BaseURL)
	wire := wireRequest{
		Model:     req.Model,
		MaxTokens: req.MaxTokens,
		Stream:    req.Stream,
		Messages:  make([]wireMessage, 0, len(req.History)+1),
	}
	for _, message := range req.History {
		var content any
		if message.Role == "assistant" && message.Signature != "" {
			text := strings.TrimSpace(message.Content)
			if text == "" {
				text = "Done."
			}
			content = []any{
				map[string]any{"type": "thinking", "thinking": message.Thinking, "signature": message.Signature},
				map[string]any{"type": "text", "text": text},
			}
		} else if len(message.Images) > 0 {
			content = userContent(nil, message.Content, message.CacheControl, message.Images)
		} else {
			content = messageContent(message.Content, message.CacheControl)
		}
		wire.Messages = append(wire.Messages, wireMessage{Role: message.Role, Content: content})
	}
	if req.PriorSignature != "" {
		priorText := strings.TrimSpace(req.PriorAnswer)
		if priorText == "" {
			priorText = "Done."
		}
		wire.Messages = append(wire.Messages,
			wireMessage{Role: "user", Content: req.PriorUser},
			wireMessage{Role: "assistant", Content: []any{
				map[string]any{"type": "thinking", "thinking": req.PriorThinking, "signature": req.PriorSignature},
				map[string]any{"type": "text", "text": priorText},
			}},
		)
	}
	wire.Messages = append(wire.Messages, wireMessage{Role: "user", Content: userContent(req.UserPrefix, req.Prompt, req.PromptCacheControl, req.Images)})
	if req.ToolReply != nil {
		reply := req.ToolReply
		wire.Messages = append(wire.Messages, wireMessage{Role: "assistant", Content: []any{map[string]any{"type": "tool_use", "id": reply.Call.ID, "name": reply.Call.Name, "input": reply.Call.Arguments}}}, wireMessage{Role: "user", Content: []any{map[string]any{"type": "tool_result", "tool_use_id": reply.Call.ID, "content": reply.Output}}})
	}
	if req.Effort != "" {
		wire.OutputConfig = map[string]string{"effort": req.Effort}
	}
	for _, b := range req.System {
		sb := wireSystemBlock{Type: "text", Text: b.Text}
		if b.CacheControl != nil {
			cc := map[string]any{"type": "ephemeral"}
			if b.CacheControl.TTL != "" {
				cc["ttl"] = b.CacheControl.TTL
			}
			sb.CacheControl = &cc
		}
		wire.System = append(wire.System, sb)
	}
	if req.Thinking != nil {
		wire.Thinking = &wireThinking{
			Type:         req.Thinking.Type,
			Display:      req.Thinking.Display,
			BudgetTokens: req.Thinking.BudgetTokens,
		}
	}
	wire.Temperature = req.Temperature
	wire.Tools, wire.ToolChoice = toolWire(req, "messages")
	if c.ClaudeCodeMimic {
		wire.Metadata = &wireMetadata{UserID: c.metadataUserID()}
		wire.System = c.prependMimicWireSystem(wire.System, firstUserTextFromWire(wire.Messages))
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return Metrics{}, fmt.Errorf("marshal request: %w", err)
	}

	callCtx := ctx
	if req.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, base+"/messages", bytes.NewReader(body))
	if err != nil {
		return Metrics{}, fmt.Errorf("build request: %w", err)
	}
	c.applyClaudeHeaders(httpReq, betaHeader(req), "/messages")

	start := time.Now()
	httpResp, err := c.http().Do(httpReq)
	if err != nil {
		return Metrics{Ms: time.Since(start).Milliseconds()}, fmt.Errorf("do request: %s", Redact(err.Error()))
	}
	defer httpResp.Body.Close()

	m := Metrics{
		Status: httpResp.StatusCode, Protocol: "messages",
		Ms:  time.Since(start).Milliseconds(),
		Via: "direct",
	}
	defer func() {
		cacheWrite := m.CacheCreation5m + m.CacheCreation1h
		c.recordUsage(m.InputTokens, m.OutputTokens, m.CacheRead, cacheWrite)
		if c.Telemetry != nil {
			estIn, hasImg, hasTools, hasPriorSig := estimateCallRequestShape(req)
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
				Ms:           m.Ms,
				UsagePresent: m.UsagePresent,
				HasImage:     hasImg,
				HasTools:     hasTools,
				HasPriorSig:  hasPriorSig,
			})
		}
	}()
	m.CacheHeader = firstNonEmpty(httpResp.Header.Get("x-cache"), httpResp.Header.Get("cf-cache-status"))

	readErr := func() error {
		if req.Stream && httpResp.StatusCode == 200 && strings.Contains(httpResp.Header.Get("Content-Type"), "text/event-stream") {
			return c.readStream(httpResp.Body, &m)
		}
		raw, err := io.ReadAll(io.LimitReader(httpResp.Body, 8<<20))
		if err != nil {
			return err
		}
		return parseMessagesBody(raw, &m)
	}()
	if httpResp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(httpResp.Header.Get("content-type")), "text/html") && strings.Contains(strings.ToLower(httpResp.Header.Get("server")), "cloudflare") {
		m.Err = "HTTP 403 Cloudflare WAF blocked the source address"
	}
	m.FirstByteMs = m.Ms
	m.Ms = time.Since(start).Milliseconds()
	if readErr != nil {
		if m.Err == "" {
			m.Err = "HTTP " + itoa(httpResp.StatusCode) + " read: " + trunc(Redact(readErr.Error()), 200)
		}
		return m, nil
	}
	if m.Err == "" && httpResp.StatusCode != 200 {
		m.Err = "HTTP " + itoa(httpResp.StatusCode)
	}
	return m, nil
}

func messageContent(text string, cache *CacheControl) any {
	if cache == nil {
		return text
	}
	return []any{textPart(text, cache)}
}

func userContent(prefix []TextBlock, prompt string, promptCache *CacheControl, images []Image) any {
	if len(prefix) == 0 && len(images) == 0 {
		return messageContent(prompt, promptCache)
	}
	blocks := make([]any, 0, len(prefix)+len(images)+1)
	for _, block := range prefix {
		blocks = append(blocks, textPart(block.Text, block.CacheControl))
	}
	if strings.TrimSpace(prompt) != "" {
		blocks = append(blocks, textPart(prompt, promptCache))
	}
	for _, img := range images {
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": img.MIME,
				"data":       base64.StdEncoding.EncodeToString(img.Data),
			},
		})
	}
	return blocks
}

func textPart(text string, cache *CacheControl) map[string]any {
	part := map[string]any{"type": "text", "text": text}
	if cache == nil {
		return part
	}
	control := map[string]any{"type": "ephemeral"}
	if cache.TTL != "" {
		control["ttl"] = cache.TTL
	}
	part["cache_control"] = control
	return part
}

func userPlain(q CallRequest) string {
	var b strings.Builder
	for _, block := range q.UserPrefix {
		b.WriteString(block.Text)
	}
	b.WriteString(q.Prompt)
	return b.String()
}

// readStream consumes an SSE body: every `data: ` payload is kept verbatim in
// Metrics.SSEFrames until the [DONE] sentinel or EOF. The [DONE] sentinel
// itself is not recorded. Non-`data:` lines (event names, blank separators,
// comments) are skipped.
func (c *Client) readStream(body io.Reader, m *Metrics) error {
	return parseStream(body, m)
}

type apiErrorBody struct {
	Type  string         `json:"type"`
	Error *apiErrorInner `json:"error"`
}

type apiErrorInner struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type messagesResponse struct {
	ID          string         `json:"id"`
	Content     []contentBlock `json:"content"`
	Model       string         `json:"model"`
	StopReason  string         `json:"stop_reason"`
	StopDetails *struct {
		Type     string `json:"type"`
		Category string `json:"category"`
	} `json:"stop_details"`
	Usage usageBlock `json:"usage"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
}

type usageBlock struct {
	InputTokens   int `json:"input_tokens"`
	OutputTokens  int `json:"output_tokens"`
	CacheCreation *struct {
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokensDetails      *struct {
		ThinkingTokens int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// extractFlatErrorMessage extracts an error summary from flat JSON error bodies
// ({"message":...}, {"detail":...}, {"msg":...}, {"error":"..."}) or falls back
// to a redacted body snippet so non-Anthropic 401/403/4xx responses are never
// masked as "invalid Messages response: content missing".
func extractFlatErrorMessage(status int, obj map[string]json.RawMessage, raw []byte) string {
	for _, key := range []string{"message", "detail", "msg", "error_description", "error"} {
		v, ok := obj[key]
		if !ok || len(v) == 0 {
			continue
		}
		var s string
		if json.Unmarshal(v, &s) == nil && strings.TrimSpace(s) != "" {
			return fmt.Sprintf("HTTP %s %s", itoa(status), trunc(Redact(strings.TrimSpace(s)), 512))
		}
	}
	if snippet := strings.TrimSpace(string(raw)); snippet != "" {
		return fmt.Sprintf("HTTP %s %s", itoa(status), trunc(Redact(snippet), 512))
	}
	return "HTTP " + itoa(status)
}

// parseMessagesBody fills Metrics from a Messages API JSON body, handling
// both success payloads and error bodies (nested {"error":{...}}, flat JSON
// {"message"/"detail"/"msg"/"error":...}, and non-JSON >=400 error bodies).
func parseMessagesBody(raw []byte, m *Metrics) error {
	var apiErr apiErrorBody
	if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != nil {
		m.Err = fmt.Sprintf("HTTP %s %s %s", itoa(m.Status), apiErr.Error.Type, trunc(Redact(apiErr.Error.Message), 512))
	}
	extractToolEvidence(raw, "messages", m)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		if m.Status >= 400 && m.Err == "" {
			if snippet := strings.TrimSpace(string(raw)); snippet != "" {
				m.Err = fmt.Sprintf("HTTP %s %s", itoa(m.Status), trunc(Redact(snippet), 512))
			} else {
				m.Err = "HTTP " + itoa(m.Status)
			}
			return nil
		}
		return err
	}
	if m.Status >= 400 && m.Err == "" {
		m.Err = extractFlatErrorMessage(m.Status, obj, raw)
	}
	if _, ok := obj["content"]; !ok && m.Err == "" {
		return fmt.Errorf("invalid Messages response: content missing")
	}
	_, m.UsagePresent = obj["usage"]
	var usageFields map[string]json.RawMessage
	json.Unmarshal(obj["usage"], &usageFields)
	_, m.CacheReadReported = usageFields["cache_read_input_tokens"]
	_, m.CacheWriteReported = usageFields["cache_creation_input_tokens"]
	if string(usageFields["cache_creation_input_tokens"]) == "null" {
		m.CacheWriteReported = false
	}
	if string(usageFields["cache_read_input_tokens"]) == "null" {
		m.CacheReadReported = false
	}
	if string(usageFields["input_tokens"]) == "null" || usageFields["input_tokens"] == nil {
		m.UsagePresent = false
	}
	m.OutputReported = usageFields["output_tokens"] != nil && string(usageFields["output_tokens"]) != "null"
	var creationFields map[string]json.RawMessage
	if json.Unmarshal(usageFields["cache_creation"], &creationFields) == nil {
		for _, field := range []string{"ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"} {
			if v := creationFields[field]; v != nil && string(v) != "null" {
				m.CacheWriteReported = true
			}
		}
	}
	var outputDetailFields map[string]json.RawMessage
	if json.Unmarshal(usageFields["output_tokens_details"], &outputDetailFields) == nil {
		for _, field := range []string{"thinking_tokens", "reasoning_tokens"} {
			if v := outputDetailFields[field]; v != nil && string(v) != "null" {
				m.ThinkingTokensReported = true
			}
		}
	}
	var resp messagesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		if m.Err != "" {
			return nil
		}
		return err
	}
	var thinkBlocks []thinkingBlock
	for _, b := range resp.Content {
		m.Blocks = append(m.Blocks, b.Type)
		switch b.Type {
		case "thinking", "redacted_thinking":
			m.HasReasoningBlock = true
			thinkBlocks = append(thinkBlocks, thinkingBlock{thinking: b.Thinking, signature: b.Signature})
		case "text":
			m.Answer += b.Text
		}
	}
	if len(thinkBlocks) > 0 {
		m.ThinkingText, m.Signature = selectThinkingBlock(thinkBlocks)
		m.ThinkLen = utf8.RuneCountInString(m.ThinkingText)
		m.SigLen = len(m.Signature)
		if m.ThinkLen > 0 || m.SigLen > 0 {
			m.HasReasoningBlock = true
		}
	}
	m.ResponseID = firstNonEmpty(resp.ID, m.ResponseID)
	m.ResponseModel = firstNonEmpty(resp.Model, m.ResponseModel)
	m.StopReason = resp.StopReason
	if resp.StopDetails != nil {
		if resp.StopDetails.Category != "" {
			m.RefusalCategory = resp.StopDetails.Category
		} else if resp.StopDetails.Type == "refusal" {
			m.RefusalCategory = "refusal"
		}
	}
	m.InputTokens = resp.Usage.InputTokens
	m.RawInputTokens = resp.Usage.InputTokens
	m.OutputTokens = resp.Usage.OutputTokens
	if resp.Usage.CacheCreation != nil {
		m.CacheCreation5m = resp.Usage.CacheCreation.Ephemeral5m
		m.CacheCreation1h = resp.Usage.CacheCreation.Ephemeral1h
	}
	if resp.Usage.CacheCreationInputTokens > m.CacheCreation5m+m.CacheCreation1h {
		m.CacheCreation5m = resp.Usage.CacheCreationInputTokens - m.CacheCreation1h
	}
	m.CacheRead = resp.Usage.CacheReadInputTokens
	if resp.Usage.OutputTokensDetails != nil {
		m.ThinkingTokens = resp.Usage.OutputTokensDetails.ThinkingTokens
	}
	return nil
}

type thinkingBlock struct {
	thinking  string
	signature string
}

// selectThinkingBlock picks one intact (thinking, signature) pair from one or
// more thinking blocks without concatenating distinct signatures together.
// Signed blocks always outrank unsigned ones; ties prefer longer thinking text,
// then longer signature, then earlier appearance.
func selectThinkingBlock(blocks []thinkingBlock) (thinking, signature string) {
	bestIdx := -1
	for i, b := range blocks {
		if b.thinking == "" && b.signature == "" {
			continue
		}
		if bestIdx < 0 {
			bestIdx = i
			continue
		}
		best := blocks[bestIdx]
		bSigned := b.signature != ""
		bestSigned := best.signature != ""
		if bSigned && !bestSigned {
			bestIdx = i
			continue
		}
		if bSigned != bestSigned {
			continue
		}
		if len(b.thinking) > len(best.thinking) || (len(b.thinking) == len(best.thinking) && len(b.signature) > len(best.signature)) {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return "", ""
	}
	return blocks[bestIdx].thinking, blocks[bestIdx].signature
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}
