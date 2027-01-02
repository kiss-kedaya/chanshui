package identity

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

// RawResponse is the minimal HTTP wire snapshot read by physical identity probes.
// Only fixed codes, counts, and canonical model IDs ever leave this package.
type RawResponse struct {
	Status int
	Body   []byte
	Err    string
}

// Client abstracts raw protocol requests so identity probes reuse gateway.Client
// (SSRF guard, TLS, usage tracking, mimic headers) and stay easy to unit-test.
type Client interface {
	PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (RawResponse, error)
	PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (RawResponse, error)
}

// Options passes passive telemetry already captured earlier in the audit
// (such as Claude thinking signatures) so no duplicate calls are fired.
type Options struct {
	Protocol         string   // messages | responses | chat | gemini | auto
	ThinkingSigs     []string // already-collected Claude thinking signatures
	TimeoutSeconds   int
	HasAnthropicPath bool
}

// Check is one atomic physical identity observation.
type Check struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Status  int    `json:"status,omitempty"`
	Pass    bool   `json:"pass"`
	Skipped bool   `json:"skipped,omitempty"`
	Soft    bool   `json:"soft,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Verdict is the persisted prompt-proof API physical identity report.
type Verdict struct {
	Family          string   `json:"family"` // claude | gpt | gemini
	Status          string   `json:"status"` // consistent | contradiction | named_other | split | sanitized | swallowed | no_info | skipped
	NamedModel      string   `json:"named_model,omitempty"`
	SplitModels     []string `json:"split_models,omitempty"`
	Strength        string   `json:"strength,omitempty"` // named | pattern | cap | profile | active | signature
	Candidates      []string `json:"candidates,omitempty"`
	Sanitized       bool     `json:"sanitized,omitempty"`
	Swallowed       bool     `json:"swallowed,omitempty"`
	OutputCap       int      `json:"output_cap,omitempty"`
	SigModels       []string `json:"sig_models,omitempty"`
	SigCompactCount int      `json:"sig_compact_count,omitempty"`
	ShortTokens     *int     `json:"short_tokens,omitempty"`
	Checks          []Check  `json:"checks"`
	Reason          string   `json:"reason"`
	Note            string   `json:"note"`
}

const defaultIdentityNote = "基于上游 API 参数校验报错、输出上限、思考签名明文头与推理消耗画像采集物理身份信号，不受中转隐藏系统提示词影响；暂不计分仅作防伪佐证。"

var (
	dateSuffixRe      = regexp.MustCompile(`-\d{8}$`)
	canonicalClaudeRe = regexp.MustCompile(`^(claude-[a-z]+)-(\d{1,2})(?:[-.](\d{1,2}))?(?:$|[^0-9])`)
	strictClaudeHdrRe = regexp.MustCompile(`^(claude-[a-z]+)-(\d+)(?:-(\d+))?$`)
	policyTypeRe      = regexp.MustCompile(`(?i)policy|safety|content_filter|moderation|refus|violation`)
	exactRefusalRes   = []*regexp.Regexp{
		regexp.MustCompile(`(?i)unable to respond to this request, which appears to violate our usage polic`),
		regexp.MustCompile(`(?i)your prompt was flagged as potentially violating our usage polic`),
		regexp.MustCompile(`(?i)content management polic|content filtering polic`),
		regexp.MustCompile(`(?i)requires moderation and your input was flagged`),
	}
	strongPolicyRe = regexp.MustCompile(`(?i)terms of service|usage polic|content polic`)
)

// NormalizeClaimedModel strips relay prefixes, provider prefixes, -latest/-YYYYMMDD
// suffixes, and converts dots to dashes ("anthropic/claude-opus-5.5" -> "claude-opus-5-5").
func NormalizeClaimedModel(model string) string {
	s := strings.TrimSpace(model)
	for strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end <= 0 || end+1 >= len(s) {
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	s = strings.ToLower(s)
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	for _, suf := range []string{"-nothinking", "-thinking"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	s = strings.TrimSuffix(s, "-latest")
	s = dateSuffixRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, ".", "-")
	return strings.TrimSpace(s)
}

// CanonicalClaudeID converts any Claude model name to "anthropic/claude-<line>-<maj>[.<min>]".
func CanonicalClaudeID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	for strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end <= 0 || end+1 >= len(s) {
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	m := canonicalClaudeRe.FindStringSubmatch(s)
	if len(m) < 3 {
		return ""
	}
	if m[3] != "" {
		return "anthropic/" + m[1] + "-" + m[2] + "." + m[3]
	}
	return "anthropic/" + m[1] + "-" + m[2]
}

// HeaderModelToCanonical strictly converts a standalone header/error Claude ID to canonical form.
func HeaderModelToCanonical(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	s = strings.ReplaceAll(s, ".", "-")
	s = dateSuffixRe.ReplaceAllString(s, "")
	m := strictClaudeHdrRe.FindStringSubmatch(s)
	if len(m) < 3 {
		return ""
	}
	if m[3] != "" {
		return "anthropic/" + m[1] + "-" + m[2] + "." + m[3]
	}
	return "anthropic/" + m[1] + "-" + m[2]
}

// IsSupportedModel reports whether model belongs to a family with physical identity probes.
func IsSupportedModel(model string) string {
	norm := NormalizeClaimedModel(model)
	switch {
	case strings.HasPrefix(norm, "claude-"):
		return "claude"
	case strings.HasPrefix(norm, "gpt-5") || strings.HasPrefix(norm, "gpt-6"):
		return "gpt"
	case strings.HasPrefix(norm, "gemini-3") || strings.HasPrefix(norm, "gemini-4"):
		return "gemini"
	default:
		return ""
	}
}

// Run dispatches the appropriate prompt-proof physical identity suite for model.
func Run(ctx context.Context, client Client, model string, opts Options) Verdict {
	switch IsSupportedModel(model) {
	case "claude":
		return runClaude(ctx, client, model, opts)
	case "gpt":
		return runOpenAI(ctx, client, model, opts)
	case "gemini":
		return runGemini(ctx, client, model, opts)
	default:
		return Verdict{
			Status: "skipped",
			Reason: "当前型号暂无对应的 API 物理身份信号探针。",
			Note:   defaultIdentityNote,
		}
	}
}

func parseJSONMap(body []byte) map[string]any {
	if len(body) == 0 {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		return m
	}
	var list []map[string]any
	if json.Unmarshal(body, &list) != nil || len(list) != 1 {
		return nil
	}
	if _, ok := list[0]["error"].(map[string]any); !ok {
		return nil
	}
	return list[0]
}

func errorTexts(body []byte, errFallback string) []string {
	m := parseJSONMap(body)
	var out []string
	if m != nil {
		if eObj, ok := m["error"].(map[string]any); ok {
			if msg, ok := eObj["message"].(string); ok && strings.TrimSpace(msg) != "" {
				out = append(out, msg)
			}
			if meta, ok := eObj["metadata"].(map[string]any); ok {
				if raw, ok := meta["raw"].(string); ok && strings.TrimSpace(raw) != "" {
					out = append(out, raw)
				}
			}
		} else if msg, ok := m["message"].(string); ok && strings.TrimSpace(msg) != "" {
			out = append(out, msg)
		}
	}
	if len(out) == 0 && strings.TrimSpace(errFallback) != "" {
		out = append(out, errFallback)
	}
	return out
}

func isPolicyRefusal(res RawResponse) bool {
	m := parseJSONMap(res.Body)
	if m != nil {
		if sr, _ := m["stop_reason"].(string); sr == "refusal" {
			return true
		}
		if choices, ok := m["choices"].([]any); ok && len(choices) > 0 {
			if ch, ok := choices[0].(map[string]any); ok {
				if fr, _ := ch["finish_reason"].(string); fr == "content_filter" {
					return true
				}
			}
		}
	}
	if res.Status < 400 || res.Status >= 500 || m == nil {
		return false
	}
	eObj, ok := m["error"].(map[string]any)
	if !ok {
		return false
	}
	tStr, _ := eObj["type"].(string)
	if tStr == "" {
		tStr, _ = eObj["code"].(string)
	}
	if tStr != "" && policyTypeRe.MatchString(tStr) {
		return true
	}
	msg, _ := eObj["message"].(string)
	if msg == "" {
		return false
	}
	for _, re := range exactRefusalRes {
		if re.MatchString(msg) {
			return true
		}
	}
	return strongPolicyRe.MatchString(msg)
}

func jsonInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n >= 0 && n == float64(int(n)) {
			return int(n), true
		}
	case int:
		if n >= 0 {
			return n, true
		}
	}
	return 0, false
}

func readUsageTokens(body []byte) (prompt, completion, reasoning *int) {
	m := parseJSONMap(body)
	if m == nil {
		return nil, nil, nil
	}
	// Check Gemini usageMetadata first if present.
	if um, ok := m["usageMetadata"].(map[string]any); ok {
		if v, ok := jsonInt(um, "promptTokenCount"); ok {
			p := v
			prompt = &p
		}
		if v, ok := jsonInt(um, "candidatesTokenCount"); ok {
			c := v
			completion = &c
		}
		return prompt, completion, nil
	}
	u, ok := m["usage"].(map[string]any)
	if !ok {
		return nil, nil, nil
	}
	if v, ok := jsonInt(u, "prompt_tokens"); ok {
		p := v
		prompt = &p
	} else if v, ok := jsonInt(u, "input_tokens"); ok {
		p := v
		prompt = &p
	}
	if v, ok := jsonInt(u, "completion_tokens"); ok {
		c := v
		completion = &c
	} else if v, ok := jsonInt(u, "output_tokens"); ok {
		c := v
		completion = &c
	}
	if det, ok := u["completion_tokens_details"].(map[string]any); ok {
		if v, ok := jsonInt(det, "reasoning_tokens"); ok {
			r := v
			reasoning = &r
		}
	}
	return prompt, completion, reasoning
}

func stageTimeout(timeoutSeconds, capSec int) int {
	if timeoutSeconds <= 0 || timeoutSeconds > capSec {
		return capSec
	}
	return timeoutSeconds
}
