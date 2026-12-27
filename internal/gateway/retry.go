package gateway

import (
	"context"
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"time"
)

const RetryCount = 3

// IsClaude gates Anthropic-only configuration and visible reasoning evidence.
func modelWithoutProvider(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	// 剥离中转渠道方括号前缀（如 [kiro]claude-haiku-5-5-thinking、[ent-0.1]gemini-4-argon）。
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 || end+1 >= len(m) {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	// 供应商前缀（deepseek-ai/、openai/、anthropic/、Pro/moonshotai/）不参与协议判断。
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	return m
}

func IsClaude(model string) bool {
	return strings.HasPrefix(modelWithoutProvider(model), "claude-")
}

// ClaudeMinCacheTokens returns the official Anthropic minimum prompt-caching
// token threshold for a Claude model:
//   - 4096: Opus 4.6, Opus 4.5, Haiku 4.5
//   - 2048: Opus 4.7, Mythos Preview, legacy 3.5/3 Haiku
//   - 1024: Opus 4.8, Sonnet 5 (exact, not 5.5), Sonnet 4.6/4.5/4, Opus 4.1/4, legacy 3.*
//   - 512:  Fable 5*, Mythos 5*, Opus 5/5.5, Sonnet 5.5, Haiku 5.5 (default for 5+)
func ClaudeMinCacheTokens(model string) int {
	m := strings.ReplaceAll(modelWithoutProvider(model), ".", "-")
	switch {
	case strings.Contains(m, "opus-4-6"), strings.Contains(m, "4-6-opus"),
		strings.Contains(m, "opus-4-5"), strings.Contains(m, "4-5-opus"),
		strings.Contains(m, "haiku-4-5"), strings.Contains(m, "4-5-haiku"):
		return 4096
	case strings.Contains(m, "opus-4-7"), strings.Contains(m, "4-7-opus"),
		strings.Contains(m, "mythos-preview"),
		strings.Contains(m, "3-5-haiku"), strings.Contains(m, "3-haiku"),
		strings.Contains(m, "haiku-3-5"), strings.Contains(m, "haiku-3"):
		return 2048
	case strings.Contains(m, "opus-4-8"), strings.Contains(m, "4-8-opus"),
		isExactSonnet5(m),
		strings.Contains(m, "sonnet-4"), strings.Contains(m, "4-6-sonnet"), strings.Contains(m, "4-5-sonnet"),
		strings.Contains(m, "opus-4"),
		strings.Contains(m, "claude-3-"), strings.HasPrefix(m, "3-"):
		return 1024
	default:
		return 512
	}
}

func isExactSonnet5(m string) bool {
	idx := strings.Index(m, "sonnet-5")
	if idx < 0 {
		return false
	}
	rest := m[idx+len("sonnet-5"):]
	if rest == "" || rest[0] == '@' || rest[0] == ':' {
		return true
	}
	if rest[0] != '-' {
		return false
	}
	tail := rest[1:]
	if tail == "" {
		return true
	}
	// Minor version suffix such as "-5" ("sonnet-5-5") or "-1" ("sonnet-5-1")
	// is a 5.x model (512 threshold), whereas a date/variant suffix such as
	// "-20260701" or "-thinking" is still exact sonnet-5 (1024 threshold).
	if tail[0] >= '0' && tail[0] <= '9' && (len(tail) == 1 || tail[1] == '-' || tail[1] == '@' || tail[1] == ':') {
		return false
	}
	return true
}

// ClaudeRejectsForcedTool reports whether a Claude model natively rejects
// forced tool_choice ("tool"/"any") on official Anthropic 1P /v1/messages
// (only accepting "auto" or "none").
func ClaudeRejectsForcedTool(model string) bool {
	if !IsClaude(model) {
		return false
	}
	m := strings.ReplaceAll(modelWithoutProvider(model), ".", "-")
	for _, tok := range []string{
		"opus-5-6", "5-6-opus",
		"sonnet-5-6", "5-6-sonnet",
		"opus-5-5", "5-5-opus",
		"sonnet-5-5", "5-5-sonnet",
		"fable-5-1", "5-1-fable",
		"fable-5-2", "5-2-fable",
	} {
		if containsModelToken(m, tok) {
			return true
		}
	}
	return false
}

func containsModelToken(m, tok string) bool {
	for off := 0; off < len(m); {
		i := strings.Index(m[off:], tok)
		if i < 0 {
			return false
		}
		end := off + i + len(tok)
		if end == len(m) || m[end] < '0' || m[end] > '9' {
			return true
		}
		off += i + 1
	}
	return false
}

// IsDeepSeek gates DeepSeek's default-on thinking. reasoning_effort=none is
// the one value that produced an answer without burning max_tokens.
func IsDeepSeek(model string) bool {
	return strings.HasPrefix(modelWithoutProvider(model), "deepseek")
}

// IsKimi matches Kimi / Moonshot model names (including multi-segment provider
// prefixes such as Pro/moonshotai/Kimi-K2.5 or accounts/fireworks/models/kimi-k3).
func IsKimi(model string) bool {
	m := modelWithoutProvider(model)
	return strings.HasPrefix(m, "kimi") || strings.HasPrefix(m, "moonshot-") || strings.HasPrefix(m, "moonshot.")
}

// IsGPTCacheModel reports whether model belongs to the OpenAI/Codex families
// that support the 1,024-token prompt-caching threshold.
func IsGPTCacheModel(model string) bool {
	m := modelWithoutProvider(model)
	for _, prefix := range []string{"gpt-4o", "gpt-4.1", "gpt-4.5", "gpt-5", "gpt-6", "o1", "o3", "o4", "codex-"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

func Protocol(model string) string {
	m := modelWithoutProvider(model)
	if IsClaude(m) {
		return "messages"
	}
	if strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "codex-") || m == "codex" {
		return "responses"
	}
	if strings.HasPrefix(m, "gemini-") || strings.HasPrefix(m, "deepseek-") || strings.HasPrefix(m, "grok-") || strings.HasPrefix(m, "glm-") || IsKimi(model) {
		return "chat"
	}
	return "messages"
}
func (c *Client) CallMessages(ctx context.Context, q CallRequest) (Metrics, error) {
	start := time.Now()
	var m Metrics
	var err error
	// 检测默认用 high 思考程度；上游不认这个参数时，下一次请求退回到
	// 不指定，而不是把整条探针判成失败。
	effortUsed := ""
	effortFallback := false
	triedEnabledThinking := false
	triedNoneEffort := false
	autoEffort := q.Effort == "" && !q.SuppressDefaultEffort && c.DefaultEffort != ""
	if autoEffort {
		q.Effort = c.DefaultEffort
	}
	done := func(v Metrics) Metrics {
		v.Effort = effortUsed
		v.EffortFallback = effortFallback
		return v
	}
	const maxAdaptations = 6
	adaptations := 0
	transientAttempt := 0
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return done(m), ctx.Err()
		}
		protocol := c.ProtocolFor(q.Model)
		if q.protocolOverride != "" {
			protocol = q.protocolOverride
		}
		if protocol == "messages" {
			m, err = c.callMessagesOnce(ctx, q)
		} else {
			q.Thinking = nil
			m, err = c.callCompatibleOnce(ctx, q)
		}
		m.Attempts = attempt + 1
		effortUsed = q.Effort
		if err == nil && m.Err == "" && q.Validate != nil {
			if validationErr := q.Validate(m); validationErr != nil {
				m.Err = validationErr.Error()
			}
		}
		if err == nil && m.Err == "" {
			m.Ms = time.Since(start).Milliseconds()
			return done(m), nil
		}
		if ctx.Err() != nil {
			return done(m), ctx.Err()
		}
		if q.StopOnInvalidSignature && m.Status == 400 && strings.Contains(strings.ToLower(m.Err), "signature") {
			break
		}
		if (m.Status == 400 || m.Status == 403) && (IsClaudeCodeClientGateText(m.Err) || IsCodexClientGateText(m.Err)) {
			break
		}
		if isStreamSizeLimitError(m.Err) {
			break
		}
		if m.Status == 0 && (isNonRetryableTransportError(m.Err) || (err != nil && isNonRetryableTransportError(err.Error()))) {
			break
		}
		adapted := false
		lowerErr := strings.ToLower(m.Err)
		isParamErr := m.Status == 400 || m.Status == 422
		// Correct a stream-only endpoint on the same path before considering
		// parameter or protocol fallbacks. This also applies to explicitly selected protocols.
		if isParamErr && !q.Stream && requiresStream(m.Err) {
			q.Stream = true
			adapted = true
		}
		// Same-protocol parameter-specific recoveries must run before dropping
		// ForceTool or falling back to /v1/chat/completions so models that
		// natively support /v1/messages (or /v1/responses) tools/web_search
		// recover on the current protocol when 400/422 explicitly rejects
		// thinking, prompt_cache_key, or effort/output_config.
		//
		// 老 Claude（如 4.5 系列）不接受 adaptive thinking：先回退一次到
		// enabled（budget_tokens=1024, max_tokens>=2048），仍被拒再丢掉 thinking。
		if !adapted && isParamErr && q.Thinking != nil &&
			(strings.Contains(lowerErr, "thinking") || (q.Thinking.Type == "adaptive" && strings.Contains(lowerErr, "adaptive"))) {
			if q.Thinking.Type == "adaptive" && !triedEnabledThinking && strings.Contains(lowerErr, "adaptive") {
				triedEnabledThinking = true
				q.Thinking = &ThinkingConfig{Type: "enabled", BudgetTokens: 1024}
				if q.MaxTokens < 2048 {
					q.MaxTokens = 2048
				}
				adapted = true
			} else {
				q.Thinking = nil
				adapted = true
			}
		}
		// OpenAI /v1/chat/completions rejects legacy max_tokens on reasoning and
		// GPT-5/6 models with HTTP 400 ("Unsupported parameter: 'max_tokens' is
		// not supported with this model. Use 'max_completion_tokens' instead.").
		// Switch to max_completion_tokens on the same chat path before dropping
		// ForceTool or Effort.
		if !adapted && isParamErr && protocol == "chat" && q.MaxTokens > 0 && !q.useMaxCompletionTokens && isMaxTokensToCompletionRejectionError(lowerErr) {
			q.useMaxCompletionTokens = true
			adapted = true
		}
		// Drop prompt_cache_key once if an OpenAI-compatible proxy rejects
		// prompt_cache_key (or unknown/unrecognized non-tool/effort fields) on
		// /v1/responses.
		if !adapted && isParamErr && q.PromptCacheKey != "" && isPromptCacheKeyRejectionError(lowerErr) {
			q.PromptCacheKey = ""
			adapted = true
		}
		// Drop include=["web_search_call.action.sources"] on /v1/responses if a
		// proxy or restricted endpoint explicitly rejects the include parameter,
		// keeping the probe on native /v1/responses instead of downgrading to chat.
		if !adapted && isParamErr && protocol == "responses" && q.WebSearch && !q.suppressWebSearchInclude && isWebSearchIncludeRejectionError(lowerErr) {
			q.suppressWebSearchInclude = true
			adapted = true
		}
		// OpenAI /v1/chat/completions rejects function tools on reasoning models
		// (e.g. gpt-6.2-astra / gpt-6.3-astra) unless reasoning_effort is
		// explicitly set to "none" ("Function tools with reasoning_effort are
		// not supported ... set reasoning_effort to 'none'"). Dropping the
		// parameter leaves the model's non-none default active and keeps
		// returning HTTP 400, so retry once with reasoning_effort="none" while
		// preserving ForceTool.
		if !adapted && isParamErr && protocol == "chat" && len(q.Tools) > 0 && !triedNoneEffort && q.Effort != "none" && isChatToolsReasoningEffortNoneRequiredError(lowerErr) {
			triedNoneEffort = true
			q.Effort = "none"
			effortFallback = true
			adapted = true
		}
		// Drop Effort on the current protocol when the 400/422 explicitly
		// rejects effort/reasoning/output_config, preserving ForceTool and
		// keeping /v1/messages or /v1/responses models on their native path.
		if !adapted && isParamErr && q.Effort != "" &&
			(autoEffort || q.Effort == "none" || q.Effort == "high" || q.Effort == "low" || q.Effort == "minimal") &&
			isEffortRejectionError(lowerErr, q.Effort) {
			q.Effort = ""
			effortFallback = true
			adapted = true
		}
		// On /v1/responses, some Codex/Astra relays reject stream:false with a
		// redacted generic 400 (e.g. "请求被拒绝" / "Upstream rejected the request").
		// When a tool/web probe would otherwise downgrade to chat (or the redacted
		// relay sentinel matches), retry once with Stream:true first while keeping
		// ordinary permanent 400/422 errors single-shot.
		if !adapted && isParamErr && !q.Stream && protocol == "responses" &&
			(len(q.Tools) > 0 || q.WebSearch || strings.Contains(m.Err, "请求被拒绝") || strings.Contains(lowerErr, "upstream rejected the request")) &&
			!strings.Contains(lowerErr, "tool_choice") && !strings.Contains(lowerErr, "tools") {
			q.Stream = true
			adapted = true
		}
		// Some gateways and newer Claude models (Opus 5.5 / Sonnet 5.5 / Fable 5.1+)
		// reject forced tool selection even though they accept the declared tool.
		// Drop ForceTool on the current protocol BEFORE falling back to chat so
		// /v1/messages models stay on /v1/messages.
		forceWasSet := q.ForceTool != ""
		if !adapted && isParamErr && forceWasSet {
			q.ForceTool = ""
			adapted = true
		}
		// If a /v1/responses proxy rejects a streaming web_search probe with a
		// generic/redacted 400 (without explicitly rejecting tools/web_search),
		// drop optional include=["web_search_call.action.sources"] once before
		// downgrading to chat.
		if !adapted && isParamErr && protocol == "responses" && q.Stream && q.WebSearch && !q.suppressWebSearchInclude &&
			!strings.Contains(lowerErr, "tools") && !strings.Contains(lowerErr, "tool_choice") &&
			(!strings.Contains(lowerErr, "web_search") || strings.Contains(lowerErr, "web_search_call")) {
			q.suppressWebSearchInclude = true
			adapted = true
		}
		if !adapted && (c.Mode == "" || c.Mode == "auto") && q.protocolOverride == "" {
			baseProtocol := c.ProtocolFor(q.Model)
			unsupportedPath := m.Status == 404 || m.Status == 405
			toolCompatibility := m.Status == 400 && (len(q.Tools) > 0 || q.WebSearch)
			if (baseProtocol == "responses" && unsupportedPath) || ((baseProtocol == "responses" || baseProtocol == "messages") && toolCompatibility) {
				q.protocolOverride = "chat"
				if len(q.Tools) > 0 {
					// Chat streaming parser does not assemble delta.tool_calls; keep JSON for chat tool fallback.
					q.Stream = false
				}
				adapted = true
			}
		}
		// Generic fallback when an upstream rejects the site-default / "none" /
		// "high" effort with a non-descriptive 400/422. Placed after ForceTool
		// and toolCompatibility so unrelated tool rejections (e.g. "tools are
		// not supported on messages") still fall back cleanly to chat without
		// wasting a retry attempt.
		if !adapted && isParamErr && q.Effort != "" &&
			(autoEffort || q.Effort == "none" || q.Effort == "high") {
			q.Effort = ""
			effortFallback = true
			adapted = true
		}
		// Always execute a deterministic parameter/protocol adaptation (within a
		// strict cap) rather than discarding it when transient retries already
		// reached c.retries().
		if adapted {
			if (c.NoRetry && !c.AllowAdaptation) || adaptations >= maxAdaptations {
				break
			}
			adaptations++
			continue
		}
		// Retrying authentication, billing or unchanged parameter/path errors
		// only adds latency. Transient statuses retain their independent budget.
		if PermanentRequestError(m.Status) || attempt >= c.retries() {
			break
		}
		select {
		case <-ctx.Done():
			return done(m), ctx.Err()
		case <-time.After(c.backoff(transientAttempt, m.Status)):
		}
		transientAttempt++
	}
	m.Ms = time.Since(start).Milliseconds()
	m.Effort = effortUsed
	m.EffortFallback = effortFallback
	message := m.Err
	if err != nil {
		message = err.Error()
	}
	m.Err = FriendlyError(m.Status, message, m.Attempts)
	return m, nil
}

// PermanentRequestError identifies HTTP errors that need a changed request
// or credentials. Callers must apply supported compatibility changes first.
func PermanentRequestError(status int) bool {
	return status >= 400 && status < 500 && status != 408 && status != 409 && status != 425 && status != 429
}

// isNonRetryableTransportError identifies deterministic local outbound security
// blocks (SSRF guard / redirect block) that fail at transport layer (status 0)
// and must never sleep-retry or amplify DNS lookups.
func isNonRetryableTransportError(errText string) bool {
	lower := strings.ToLower(errText)
	return strings.Contains(lower, "不允许访问本地、内网或保留地址") ||
		strings.Contains(lower, "目标地址不可用于公网检测") ||
		strings.Contains(lower, "redirect blocked")
}

func requiresStream(reason string) bool {
	lower := strings.ToLower(reason)
	if strings.Contains(reason, "只支持流式") || strings.Contains(reason, "仅支持流式") ||
		strings.Contains(reason, "只接受流式") || strings.Contains(reason, "仅接受流式") ||
		strings.Contains(reason, "开启流式") {
		return true
	}
	return strings.Contains(lower, "stream") && (strings.Contains(lower, "streaming is required") ||
		strings.Contains(lower, "stream must be true") || strings.Contains(lower, "stream must be set to true") ||
		strings.Contains(lower, "stream=true") || strings.Contains(lower, `set "stream": true`) ||
		strings.Contains(lower, `only accepts "stream": true`) || strings.Contains(lower, "only accepts streaming") ||
		strings.Contains(lower, "only supports streaming"))
}

func isPromptCacheKeyRejectionError(lower string) bool {
	if strings.Contains(lower, "prompt_cache_key") {
		return true
	}
	if strings.Contains(lower, "unknown") || strings.Contains(lower, "unrecognized") {
		return !strings.Contains(lower, "tool") &&
			!strings.Contains(lower, "effort") &&
			!strings.Contains(lower, "reasoning") &&
			!strings.Contains(lower, "output_config") &&
			!strings.Contains(lower, "thinking") &&
			!strings.Contains(lower, "include") &&
			!strings.Contains(lower, "action.sources")
	}
	return false
}

// isMaxTokensToCompletionRejectionError reports whether a 400/422 error on
// /v1/chat/completions explicitly rejects max_tokens in favor of
// max_completion_tokens (official OpenAI o-series and GPT-5/6 behavior).
// Numeric range rejections (e.g. "max_tokens must be <= 8192") return false
// so callers that shrink budgets (like pelican) handle them without wasting a retry.
func isMaxTokensToCompletionRejectionError(lower string) bool {
	if strings.Contains(lower, "max_completion_tokens") {
		return strings.Contains(lower, "max_tokens") ||
			strings.Contains(lower, "use 'max_completion_tokens'") ||
			strings.Contains(lower, `use "max_completion_tokens"`) ||
			strings.Contains(lower, "use max_completion_tokens") ||
			strings.Contains(lower, "instead")
	}
	if !strings.Contains(lower, "max_tokens") {
		return false
	}
	for _, kw := range []string{
		"unsupported parameter",
		"not supported",
		"does not support",
		"unsupported",
		"unrecognized",
		"unknown parameter",
		"unknown field",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// isWebSearchIncludeRejectionError reports whether a 400/422 error explicitly
// rejects include=["web_search_call.action.sources"] on /v1/responses.
func isWebSearchIncludeRejectionError(lower string) bool {
	if strings.Contains(lower, "web_search_call.action.sources") || strings.Contains(lower, "action.sources") {
		return true
	}
	if strings.Contains(lower, "include") {
		for _, kw := range []string{
			"invalid", "unsupported", "not supported", "does not support",
			"unknown", "unrecognized", "not allowed", "disallowed",
			"forbidden", "unexpected", "additional",
		} {
			if strings.Contains(lower, kw) {
				return true
			}
		}
	}
	return false
}

// isChatToolsReasoningEffortNoneRequiredError reports whether a 400/422 error
// on /v1/chat/completions with function tools explicitly instructs setting
// reasoning_effort to "none" (official OpenAI GPT-5/6 chat completions rule).
func isChatToolsReasoningEffortNoneRequiredError(lower string) bool {
	if !strings.Contains(lower, "reasoning_effort") {
		return false
	}
	return strings.Contains(lower, "reasoning_effort to 'none'") ||
		strings.Contains(lower, `reasoning_effort to "none"`) ||
		strings.Contains(lower, "reasoning_effort='none'") ||
		strings.Contains(lower, `reasoning_effort="none"`) ||
		strings.Contains(lower, "reasoning_effort=none") ||
		(strings.Contains(lower, "function tools") && strings.Contains(lower, "none"))
}

// isEffortRejectionError reports whether a 400/422 error explicitly rejects
// effort/reasoning/output_config parameters. Generic "not supported"/
// "unsupported" phrases are excluded so unrelated rejections (such as
// "tools are not supported on messages") never preempt tool or chat fallback.
func isEffortRejectionError(lower, effort string) bool {
	for _, kw := range []string{"effort", "reasoning", "output_config"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return effort == "minimal" && strings.Contains(lower, "minimal")
}

// Upstream5xxBackoff is the first wait after a 5xx or a 429. Some gateways
// answer an over-concurrency burst with 500 new_api_error, and rate limits need
// room to reset; retrying 250ms later lands in the same burst, so both wait
// longer: 2s, 4s, 8s.
var Upstream5xxBackoff = 2 * time.Second

// backoff returns the wait before the next attempt. RetryDelay, when set,
// replaces both bases (tests use it to stay fast).
func (c *Client) backoff(attempt, status int) time.Duration {
	base := 250 * time.Millisecond
	if status >= 500 || status == 429 {
		base = Upstream5xxBackoff
	}
	if c.RetryDelay > 0 {
		base = c.RetryDelay
	}
	d := base * time.Duration(1<<attempt)
	// Up to 25% jitter so parallel probes that failed together do not retry
	// in lockstep and re-create the same burst.
	if j := int64(d / 4); j > 0 {
		d += time.Duration(rand.Int63n(j))
	}
	return d
}

func (c *Client) retries() int {
	if c.NoRetry {
		return 0
	}
	return RetryCount
}

// FriendlyError never includes upstream raw payloads, addresses or credentials.
func FriendlyError(status int, reason string, attempts int) string {
	message := "上游请求未完成，请稍后重试"
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "context canceled"):
		message = "检测已取消"
	case strings.Contains(lower, "cloudflare") || strings.Contains(lower, "waf"):
		message = "上游安全策略拦截了当前出口地址（Cloudflare/WAF），不是 API Key 鉴权失败"
	case strings.Contains(lower, "sse stream ended") || strings.Contains(lower, "without message_stop"):
		// 上游把 HTTP 头先回了 200，随后把流掐断。这不是上游 5xx 故障，
		// 而是响应体没读完，重试通常能拿到完整结果，所以单独分类。
		message = "上游响应流被提前中断（连接在传输中途结束），可重试"
	case strings.Contains(lower, "不允许访问"):
		message = "目标地址不可用于公网检测"
	case (status == 400 || status == 403) && IsClaudeCodeClientGateText(reason):
		message = "上游限制仅允许官方 Claude Code 客户端访问"
	case (status == 400 || status == 403) && IsCodexClientGateText(reason):
		message = "上游限制仅允许官方 Codex 客户端访问"
	case status == 401 || status == 403:
		message = "上游拒绝鉴权，请检查密钥与模型权限"
	case status == 429:
		message = "上游请求频率或额度受限"
	case status == 402:
		message = "上游余额不足或账户计费不可用"
	case status == 404 || status == 405:
		message = "上游不支持此模型的 API 路径"
	case status == 400 || status == 422:
		switch {
		case strings.Contains(lower, "tool_choice"), strings.Contains(lower, "tool choice"), strings.Contains(lower, "tools"):
			message = "上游不接受当前工具调用参数，已停止重复发送相同参数"
		case strings.Contains(lower, "model"), strings.Contains(lower, "not found"):
			message = "上游不接受当前模型或接口路径"
		default:
			message = "上游拒绝请求参数，请核对模型及接口兼容性"
		}
	case status >= 500:
		// 5xx 是上游自己的故障，不是本站或请求参数的问题。明确写出来，
		// 免得用户把它当成检测站坏了。重试次数由下面的统一后缀补充。
		message = "上游服务异常，属上游侧故障，非本站问题"
	case strings.Contains(lower, "deadline") || strings.Contains(lower, "timeout"):
		message = "上游响应超时"
	case strings.Contains(lower, "empty response"):
		message = "上游返回空响应"
	case strings.Contains(lower, "max_tokens"):
		message = "上游输出被长度限制截断"
	case strings.Contains(lower, "json") || strings.Contains(lower, "stream"):
		message = "上游响应格式异常或流式响应中断"
	}
	suffix := ""
	if status > 0 {
		suffix = fmt.Sprintf("（HTTP %d）", status)
	}
	summary := message + suffix
	if status != 400 && status != 422 {
		summary = fmt.Sprintf("%s%s；已尝试 %d 次", message, suffix, attempts)
	}
	detail := safeDetail(reason)
	if detail == "" || detail == summary {
		return summary
	}
	return summary + "\n" + detail
}

var secretDetail = regexp.MustCompile(`(?i)sk-[A-Za-z0-9_-]{8,}|bearer\s+\S+|api[_-]?key["'\s:=]+\S+`)

const safeDetailMaxRunes = 380

func safeDetail(reason string) string {
	text := strings.Join(strings.Fields(strings.TrimSpace(reason)), " ")
	if text == "" {
		return ""
	}
	text = Redact(secretDetail.ReplaceAllString(text, "[已隐藏]"))
	runes := []rune(text)
	if len(runes) <= safeDetailMaxRunes {
		return text
	}
	// Preserve a trailing relay "(request id: ...)" suffix when truncating
	// verbose upstream errors so downstream wrapper-split checks and operators
	// do not lose the request ID.
	if suffix := trailingRequestIDSuffix(text); suffix != "" {
		sRunes := []rune(suffix)
		prefixMax := safeDetailMaxRunes - len(sRunes) - 2
		if prefixMax > 0 && prefixMax < len(runes)-len(sRunes) {
			return strings.TrimRight(string(runes[:prefixMax]), " ") + "… " + suffix
		}
	}
	return string(runes[:safeDetailMaxRunes]) + "…"
}

func trailingRequestIDSuffix(text string) string {
	lower := strings.ToLower(text)
	idx := strings.LastIndex(lower, "(request id:")
	if idx < 0 {
		return ""
	}
	tail := strings.TrimSpace(text[idx:])
	closeIdx := strings.IndexByte(tail, ')')
	if closeIdx < 0 || len([]rune(tail[closeIdx+1:])) > 48 {
		return ""
	}
	suffix := tail[:closeIdx+1]
	if len([]rune(suffix)) > 80 {
		return ""
	}
	return suffix
}
