package thinking

import "context"

// Local mirror of the gateway client's request/response types.
// The real gateway package (internal/gateway) lives in another worktree;
// the integrator adapts these shapes onto it. Do not import gateway here.

// ThinkingConfig mirrors gateway.ThinkingConfig.
type ThinkingConfig struct {
	Type    string `json:"type"`
	Display string `json:"display,omitempty"`
}

// Message mirrors gateway.Message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// CallRequest mirrors gateway.CallRequest.
type CallRequest struct {
	Model       string          `json:"model"`
	MaxTokens   int             `json:"max_tokens"`
	Temperature *float64        `json:"temperature,omitempty"`
	System      string          `json:"system,omitempty"`
	Messages    []Message       `json:"messages"`
	Thinking    *ThinkingConfig `json:"thinking,omitempty"`
	// Replay is set only by signature audit. Thinking stays nil.
	Replay *Replay `json:"replay,omitempty"`
	// StopOnInvalidSignature stops the transport on the expected forged-signature 400.
	StopOnInvalidSignature bool   `json:"-"`
	Stream                 bool   `json:"stream,omitempty"`
	Effort                 string `json:"effort,omitempty"`
}

// Replay is one assistant thinking block followed by a short user turn.
type Replay struct {
	PriorUser    string `json:"prior_user"`
	ThinkingText string `json:"thinking_text,omitempty"`
	PriorAnswer  string `json:"prior_answer,omitempty"`
	Signature    string `json:"signature"`
	FollowUp     string `json:"follow_up"`
}

// Metrics mirrors gateway.Metrics (subset of fields needed for the
// thinking check plus the shared bookkeeping fields).
type Metrics struct {
	Status          int
	Ms              int64
	Err             string
	Answer          string
	Blocks          string
	ThinkLen        int
	SigLen          int
	ThinkingText    string
	Signature       string
	InputTokens     int
	OutputTokens    int
	ThinkingTokens  int
	StopReason      string
	RefusalCategory string
}

// Caller mirrors the gateway client surface used by Check.
type Caller interface {
	CallMessages(ctx context.Context, req CallRequest) (Metrics, error)
}

// StrictnessCheck is one Anthropic Messages validation probe: a real upstream
// rejects the malformed request with 400.
type StrictnessCheck struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Status  int    `json:"status"`
	Pass    bool   `json:"pass"`
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// StrictnessProber is optional; only the Claude adapter implements it.
type StrictnessProber interface {
	ProbeStrictness(ctx context.Context, model string) []StrictnessCheck
}
