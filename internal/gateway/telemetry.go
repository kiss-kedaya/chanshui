package gateway

import (
	"context"
	"strings"
	"sync"

	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

const maxTelemetryEvents = 512

// ProbeCallEvent captures zero-cost wire telemetry from each outbound upstream
// HTTP probe call so cross-stage forensics can inspect message ID prefixes,
// echoed model names, error wrapper consistency, and estimated vs billed tokens.
type ProbeCallEvent struct {
	Probe        string `json:"probe,omitempty"`
	Protocol     string `json:"protocol,omitempty"`
	MsgIDPrefix  string `json:"msg_id_prefix,omitempty"`
	RespModel    string `json:"resp_model,omitempty"`
	ErrWrapper   string `json:"err_wrapper,omitempty"`
	Status       int    `json:"status"`
	BilledIn     int    `json:"billed_in"`
	InputTokens  int    `json:"input_tokens"`
	CacheRead    int    `json:"cache_read,omitempty"`
	CacheWrite   int    `json:"cache_write,omitempty"`
	OutputTokens int    `json:"output_tokens"`
	EstIn        int    `json:"est_in,omitempty"`
	Ms           int64  `json:"ms"`
	UsagePresent bool   `json:"usage_present"`
	HasImage     bool   `json:"has_image,omitempty"`
	HasTools     bool   `json:"has_tools,omitempty"`
	HasPDF       bool   `json:"has_pdf,omitempty"`
	HasSchema    bool   `json:"has_schema,omitempty"`
	HasPriorSig  bool   `json:"has_prior_sig,omitempty"`
}

// TelemetryTracker collects bounded wire telemetry safely across concurrent probes.
type TelemetryTracker struct {
	mu     sync.Mutex
	events []ProbeCallEvent
}

// Record appends ev up to maxTelemetryEvents (512). Safe on a nil receiver.
func (t *TelemetryTracker) Record(ev ProbeCallEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if len(t.events) < maxTelemetryEvents {
		t.events = append(t.events, ev)
	}
	t.mu.Unlock()
}

// Snapshot returns a shallow copy of recorded events. Safe on a nil receiver.
func (t *TelemetryTracker) Snapshot() []ProbeCallEvent {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.events) == 0 {
		return nil
	}
	out := make([]ProbeCallEvent, len(t.events))
	copy(out, t.events)
	return out
}

type probeTagKey struct{}

// WithProbeTag attaches a logical probe stage label to ctx for wire telemetry.
func WithProbeTag(ctx context.Context, tag string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, probeTagKey{}, strings.TrimSpace(tag))
}

// ProbeTag returns the logical probe tag previously attached with WithProbeTag.
func ProbeTag(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tag, _ := ctx.Value(probeTagKey{}).(string)
	return tag
}

// ClassifyMsgIDPrefix categorizes upstream response IDs into coarse infrastructure
// prefix classes: msg_01, msg_bdrk_, msg_vrtx_, resp_, chatcmpl_, or other.
func ClassifyMsgIDPrefix(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	if s == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(s, "msg_bdrk_"):
		return "msg_bdrk_"
	case strings.HasPrefix(s, "msg_vrtx_"):
		return "msg_vrtx_"
	case strings.HasPrefix(s, "msg_01"):
		return "msg_01"
	case strings.HasPrefix(s, "resp_"):
		return "resp_"
	case strings.HasPrefix(s, "chatcmpl-") || strings.HasPrefix(s, "chatcmpl_"):
		return "chatcmpl_"
	default:
		return "other"
	}
}

// ClassifyErrWrapper categorizes an upstream error string by wire envelope/wrapper
// style: sse_data_rid, newapi_rid, bedrock, vertex, anthropic_1p, bare_custom, or other.
func ClassifyErrWrapper(errText string) string {
	trimmed := strings.TrimSpace(errText)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.Contains(lower, `data: {"error":`) ||
		strings.Contains(lower, `data:{"error":`) ||
		strings.Contains(lower, `data: {"type":"error"`) ||
		strings.Contains(lower, `data:{"type":"error"`):
		return "sse_data_rid"
	case strings.Contains(lower, "(request id:") || strings.Contains(lower, "request id:"):
		return "newapi_rid"
	case strings.Contains(lower, "validationexception") ||
		strings.Contains(lower, "bedrock runtime") ||
		strings.Contains(lower, "x-amzn-requestid") ||
		strings.Contains(lower, "invocation of model"):
		return "bedrock"
	case strings.Contains(lower, "thinking.signature: invalid signature") ||
		strings.Contains(lower, "aiplatform.googleapis.com") ||
		strings.Contains(lower, "vertex") ||
		(strings.Contains(lower, "signature: invalid signature") && !strings.Contains(lower, "`signature`")):
		return "vertex"
	case strings.Contains(lower, "return the original signed block unchanged") ||
		strings.Contains(lower, "invalid thinking signature") ||
		strings.Contains(lower, "local thinking") ||
		strings.Contains(lower, "replay service"):
		return "bare_custom"
	case (strings.Contains(lower, "invalid `signature` in `thinking` block")) ||
		strings.Contains(lower, "invalid_request_error") ||
		strings.Contains(lower, "platform.claude.com/docs") ||
		strings.Contains(lower, "docs.anthropic.com") ||
		strings.Contains(lower, "docs.claude.com") ||
		strings.Contains(lower, "extra inputs are not permitted") ||
		strings.Contains(lower, "`temperature` is deprecated") ||
		strings.Contains(lower, "which is the maximum allowed number of output tokens"):
		return "anthropic_1p"
	default:
		// Catch bare custom short strings such as "HTTP 400 Invalid signature"
		// lacking official field paths.
		norm := strings.TrimSpace(strings.TrimPrefix(lower, "http 400"))
		norm = strings.TrimSpace(strings.TrimPrefix(norm, "http 422"))
		if norm == "invalid signature" || norm == "invalid thinking block" {
			return "bare_custom"
		}
		return "other"
	}
}

func (c *Client) recordTelemetry(ev ProbeCallEvent) {
	if c == nil || c.Telemetry == nil {
		return
	}
	c.Telemetry.Record(ev)
}

func estimateCallRequestShape(req CallRequest) (estIn int, hasImage, hasTools, hasPriorSig bool) {
	var b strings.Builder
	for _, s := range req.System {
		b.WriteString(s.Text)
		b.WriteByte('\n')
	}
	for _, h := range req.History {
		b.WriteString(h.Content)
		b.WriteByte('\n')
		if len(h.Images) > 0 {
			hasImage = true
		}
	}
	if strings.TrimSpace(req.PriorSignature) != "" {
		hasPriorSig = true
		b.WriteString(req.PriorUser)
		b.WriteByte('\n')
		b.WriteString(req.PriorThinking)
		b.WriteByte('\n')
		b.WriteString(req.PriorAnswer)
		b.WriteByte('\n')
	}
	for _, p := range req.UserPrefix {
		b.WriteString(p.Text)
		b.WriteByte('\n')
	}
	b.WriteString(req.Prompt)
	if len(req.Images) > 0 {
		hasImage = true
	}
	if req.ToolReply != nil {
		b.WriteByte('\n')
		b.WriteString(req.ToolReply.Output)
		hasTools = true
	}
	if len(req.Tools) > 0 || req.WebSearch {
		hasTools = true
	}
	return polygen.EstimateTokensUpper(b.String()), hasImage, hasTools, hasPriorSig
}

func inspectRawMessagesBody(body map[string]any) (estIn int, hasImage, hasTools, hasPDF, hasSchema, hasPriorSig bool) {
	if body == nil {
		return 0, false, false, false, false, false
	}
	if tools, ok := body["tools"]; ok && tools != nil {
		switch v := tools.(type) {
		case []any:
			hasTools = len(v) > 0
		case []map[string]any:
			hasTools = len(v) > 0
		}
	}
	if of, ok := body["output_format"]; ok && of != nil {
		hasSchema = true
	}
	if oc, ok := body["output_config"].(map[string]any); ok && oc["format"] != nil {
		hasSchema = true
	}

	var b strings.Builder
	appendText := func(s string) {
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	var walkContent func(v any)
	walkContent = func(v any) {
		switch x := v.(type) {
		case string:
			appendText(x)
		case []any:
			for _, item := range x {
				walkContent(item)
			}
		case []map[string]any:
			for _, item := range x {
				walkContent(item)
			}
		case map[string]any:
			typ, _ := x["type"].(string)
			switch typ {
			case "image", "image_url", "input_image":
				hasImage = true
			case "document":
				hasPDF = true
				if src, ok := x["source"].(map[string]any); ok {
					if mt, _ := src["media_type"].(string); strings.Contains(strings.ToLower(mt), "pdf") {
						hasPDF = true
					}
				}
			case "tool_use":
				hasTools = true
			case "tool_result":
				hasTools = true
				walkContent(x["content"])
			case "thinking":
				if t, ok := x["thinking"].(string); ok {
					appendText(t)
				}
				if sig, ok := x["signature"].(string); ok && strings.TrimSpace(sig) != "" {
					hasPriorSig = true
				}
			default:
				if t, ok := x["text"].(string); ok {
					appendText(t)
				}
				if c, ok := x["content"]; ok {
					walkContent(c)
				}
			}
		}
	}

	if sys, ok := body["system"]; ok {
		walkContent(sys)
	}
	if msgs, ok := body["messages"]; ok {
		walkContent(msgs)
	}
	return polygen.EstimateTokensUpper(b.String()), hasImage, hasTools, hasPDF, hasSchema, hasPriorSig
}
