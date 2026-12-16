package claudecheck

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

// Result mirrors the fields the deep checks read from a Messages response.
type Result struct {
	Status     int
	Err        string
	Answer     string
	StopReason string
	Transforms []string
	// HasInputTransformations reports whether the upstream sent the field at
	// all; under thinking-binding-controls-2026-08-01 official Anthropic returns
	// an empty array ([]) on models that do not run prefix checks or when
	// nothing was dropped.
	HasInputTransformations bool
	InputTokens             int
	OutputTokens            int
	ThinkingTokens          int
	ThinkingLen             int
	ThinkingText            string
	CacheRead               int
	CacheCreation5m         int
	CacheCreation1h         int
	Signature               string
	ToolUseCount            int
	ToolUseInput            string
	HasCompaction           bool
	AppliedEdits            int
	ClearedInputTokens      int
	TextChunkLens           []int
	TextChunkTimesMs        []int64
}

// Caller posts one Messages body with an optional beta header.
type Caller interface {
	PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error)
}

// Check is one deep-check outcome. Soft marks Tier-A channel characteristics
// (e.g. re-signing or proxy SSE buffering) that are displayed neutrally without
// deducting points from the deep audit score or triggering AntiCheat.
type Check struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Pass    bool   `json:"pass"`
	Soft    bool   `json:"soft,omitempty"`
	Skipped bool   `json:"skipped,omitempty"`
	Status  int    `json:"status,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Verdict is the deep Claude audit.
type Verdict struct {
	Checks []Check `json:"checks"`
	Note   string  `json:"note"`
	Error  string  `json:"error,omitempty"`
}

// Options carries optional prior thinking turn context into RunWithOptions.
type Options struct {
	Signature           string
	SignatureCapturedAt time.Time
	ThinkingText        string
	PriorUser           string
	// ClaudeCodeMimic reports that the gateway is sending minimal official
	// Claude Code headers and system blocks to pass an upstream client gate.
	ClaudeCodeMimic bool
}

const (
	bindingBeta       = "thinking-binding-controls-2026-08-01"
	compactBeta       = "compact-2026-01-12"
	compactEdit       = "compact_20260112"
	contextMgmtBeta   = "context-management-2025-06-27"
	structuredBeta    = "structured-outputs-2025-11-13" // legacy output_format fallback only
	compactTriggerTok = 50000
	deepConcurrency   = 3
)

// Run executes the channel-fingerprint and beta/capability Claude checks.
// Kept for backwards compatibility; callers with verbatim ThinkingText can use
// RunWithOptions.
func Run(ctx context.Context, c Caller, model, signature, priorUser string, timeoutSeconds int) (Verdict, error) {
	return RunWithOptions(ctx, c, model, Options{Signature: signature, PriorUser: priorUser}, timeoutSeconds)
}

// RunWithOptions executes all deep Claude checks with bounded concurrency while
// preserving deterministic check order.
func RunWithOptions(ctx context.Context, c Caller, model string, opts Options, timeoutSeconds int) (Verdict, error) {
	v := Verdict{Note: "深度体检跑渠道指纹（hi 用量、行为注入、现签/复签、system 透传）、反劫持与通道特征项（思维链正文绑定、流式分片特征、1..355 文本劫持、工具调用 1..355 劫持）及高级能力与 beta 项（结构化输出、effort 实效、上下文清理、PDF 按页计费、thinking 绑定、上下文压缩）。签名解码和协议严格性在常规检测里。"}
	tasks := []func() Check{
		func() Check { return hiUsageWithOptions(ctx, c, model, opts, timeoutSeconds) },
		func() Check { return behaviorInjectionWithOptions(ctx, c, model, opts, timeoutSeconds) },
		func() Check { return signatureFresh(ctx, c, model, opts, timeoutSeconds) },
		func() Check { return thinkingTextBinding(ctx, c, model, opts, timeoutSeconds) },
		func() Check { return sseChunkIntegrity(ctx, c, model, timeoutSeconds) },
		func() Check { return canaryRangeHijack(ctx, c, model, timeoutSeconds) },
		func() Check { return toolRangeHijack(ctx, c, model, timeoutSeconds) },
		func() Check { return systemPassthrough(ctx, c, model, timeoutSeconds) },
		func() Check { return structuredOutput(ctx, c, model, timeoutSeconds) },
		func() Check { return effortScaling(ctx, c, model, timeoutSeconds) },
		func() Check { return contextManagement(ctx, c, model, timeoutSeconds) },
		func() Check { return pdfBilling(ctx, c, model, timeoutSeconds) },
		func() Check { return binding(ctx, c, model, opts, timeoutSeconds) },
		func() Check { return compact(ctx, c, model, timeoutSeconds) },
	}
	checks := make([]Check, len(tasks))
	sem := make(chan struct{}, deepConcurrency)
	var wg sync.WaitGroup
	for i, fn := range tasks {
		wg.Add(1)
		go func(idx int, run func() Check) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			checks[idx] = run()
		}(i, fn)
	}
	wg.Wait()
	v.Checks = checks
	return v, nil
}

func binding(ctx context.Context, c Caller, model string, opts Options, timeoutSeconds int) Check {
	check := Check{Name: "thinking_binding", Title: "thinking block 绑定"}
	if strings.TrimSpace(opts.Signature) == "" {
		check.Skipped = true
		check.Detail = "没有可用签名，跳过绑定校验"
		return check
	}
	priorUser := opts.PriorUser
	if strings.TrimSpace(priorUser) == "" {
		priorUser = "请仔细分析后，必须调用 get_weather 查询北京天气。"
	}
	body := map[string]any{
		"model":      model,
		"max_tokens": 4096,
		"system":     "你是天气助手 v2（system 已变更）。",
		"thinking": map[string]any{
			"type":          "adaptive",
			"block_binding": map[string]string{"prefix_mismatch_behavior": "drop_block"},
		},
		"output_config": map[string]string{"effort": "high"},
		"tools": []any{map[string]any{
			"name":        "get_weather",
			"description": "Get the current weather for a city.",
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"city": map[string]string{"type": "string"}},
				"required":   []string{"city"},
			},
		}},
		"messages": []any{
			map[string]any{"role": "user", "content": priorUser},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "thinking", "thinking": opts.ThinkingText, "signature": opts.Signature},
				map[string]any{"type": "tool_use", "id": "toolu_bdrk_01EbDQrcMUtxWVRDawp6yUfx", "name": "get_weather", "input": map[string]string{"city": "北京"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_bdrk_01EbDQrcMUtxWVRDawp6yUfx", "content": "sunny, 26C"},
			}},
		},
	}
	res, err := c.PostMessagesRaw(ctx, body, bindingBeta, timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = gateway.FriendlyError(0, err.Error(), 1)
		return check
	}
	if res.Status == 400 && !isPolicyOrSessionBlocked(res.Status, res.Err) && !isAdaptiveThinkingUnsupported(res.Err) {
		lower := strings.ToLower(res.Err)
		if strings.Contains(lower, "effort") || strings.Contains(lower, "output_config") {
			delete(body, "output_config")
			if res2, err2 := c.PostMessagesRaw(ctx, body, bindingBeta, timeoutSeconds); err2 == nil {
				res = res2
			}
		}
	}
	check.Status = res.Status
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
	case isPolicyOrSessionBlocked(res.Status, res.Err):
		check.Skipped = true
		check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
	case res.Status == 400 && isAdaptiveThinkingUnsupported(res.Err):
		check.Skipped = true
		check.Detail = "该型号不支持 adaptive thinking，跳过绑定校验"
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case contains(res.Transforms, "thinking_dropped"):
		check.Pass = true
		check.Detail = "前缀变更后思维链被丢弃（thinking_dropped）"
	case !res.HasInputTransformations:
		check.Skipped = true
		check.Detail = "响应没有 input_transformations 字段，无法用该字段判定"
	case len(res.Transforms) == 0 && !runsThinkingPrefixCheck(model):
		check.Skipped = true
		check.Detail = "该型号不执行 preserved thinking 前缀校验（input_transformations=[]），按不定处理"
	default:
		transforms := strings.Join(res.Transforms, ",")
		if transforms == "" {
			transforms = "[]"
		}
		check.Detail = "响应有 input_transformations 但没有 thinking_dropped：" + transforms
	}
	return check
}

// preservedThinkingModels lists the 7 official Anthropic models that enforce
// preserved-thinking prefix checks under thinking-binding-controls-2026-08-01.
// Other thinking-capable models document returning "input_transformations": [].
var preservedThinkingModels = []string{
	"fable-5-2",
	"mythos-5-2",
	"fable-5-1",
	"mythos-5-1",
	"opus-5-5",
	"sonnet-5-5",
	"haiku-5-5",
}

func runsThinkingPrefixCheck(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
	}
	id = strings.ReplaceAll(id, ".", "-")
	for _, m := range preservedThinkingModels {
		if strings.Contains(id, m) {
			return true
		}
	}
	return false
}

func containsUnsupportedPhrase(lower string) bool {
	return strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "does not support") ||
		strings.Contains(lower, "doesn't support") ||
		strings.Contains(lower, "unsupported")
}

func isAdaptiveThinkingUnsupported(errText string) bool {
	lower := strings.ToLower(errText)
	return strings.Contains(lower, "adaptive") && containsUnsupportedPhrase(lower)
}

func isCompactUnsupported(errText string) bool {
	return containsUnsupportedPhrase(strings.ToLower(errText))
}

func isLegacyCompactTokenizer(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
	}
	norm := strings.ReplaceAll(id, ".", "-")
	if strings.HasPrefix(norm, "claude-2") ||
		strings.HasPrefix(norm, "claude-3") ||
		strings.HasPrefix(norm, "claude-instant") {
		return true
	}
	if norm == "claude-opus-4" || norm == "claude-sonnet-4" || norm == "claude-haiku-4" {
		return true
	}
	for _, prefix := range []string{
		"claude-opus-4-2025",
		"claude-sonnet-4-2025",
		"claude-haiku-4-2025",
	} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	for _, tok := range []string{
		"opus-4-0", "opus-4-1", "opus-4-5", "opus-4-6",
		"sonnet-4-0", "sonnet-4-1", "sonnet-4-5", "sonnet-4-6",
		"haiku-4-0", "haiku-4-5",
		"4-0-opus", "4-1-opus", "4-5-opus", "4-6-opus",
		"4-0-sonnet", "4-1-sonnet", "4-5-sonnet", "4-6-sonnet",
		"4-5-haiku",
	} {
		if strings.Contains(norm, tok) {
			return true
		}
	}
	return false
}

func compactBatchTargets(model string) (batch1, batch2 int) {
	// Target ~60k-65k total input tokens (safely above compactTriggerTok=50000)
	// across both newer (~2.66 chars/tok on structured log lines -> ~171k bytes)
	// and legacy (~4.76 chars/tok -> ~300k bytes) Claude tokenizers.
	if isLegacyCompactTokenizer(model) {
		return 26000, 24000
	}
	return 15000, 13500
}

func compact(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "context_compact", Title: "上下文压缩"}
	batch1Tok, batch2Tok := compactBatchTargets(model)
	body := map[string]any{
		"model":      model,
		"max_tokens": 2048,
		"system":     "你是一个智能助理",
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": "Please review warehouse dispatch log batch 1 and confirm receipt:\n\n" + compactCorpus(batch1Tok),
			},
			map[string]any{
				"role":    "assistant",
				"content": "Received batch 1 and indexed the dispatch records. Ready for batch 2.",
			},
			map[string]any{
				"role":    "user",
				"content": "Please review warehouse dispatch log batch 2 and confirm receipt:\n\n" + compactCorpus(batch2Tok),
			},
			map[string]any{
				"role":    "assistant",
				"content": "Received batch 2 and indexed the dispatch records. Ready for your summary request.",
			},
			map[string]any{
				"role":    "user",
				"content": "Summarize the overall shipment status from batches 1 and 2 in one sentence.",
			},
		},
		"context_management": map[string]any{
			"edits": []any{map[string]any{
				"type":                   compactEdit,
				"trigger":                map[string]any{"type": "input_tokens", "value": compactTriggerTok},
				"pause_after_compaction": true,
			}},
		},
	}
	res, err := c.PostMessagesRaw(ctx, body, compactBeta, timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = gateway.FriendlyError(0, err.Error(), 1)
		return check
	}
	check.Status = res.Status
	totalIn := res.InputTokens + res.CacheRead + res.CacheCreation5m + res.CacheCreation1h
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
	case isPolicyOrSessionBlocked(res.Status, res.Err):
		check.Skipped = true
		check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
	case res.Status == 400 && isCompactUnsupported(res.Err):
		check.Skipped = true
		check.Detail = "该型号不支持上下文压缩（compact），跳过"
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case strings.EqualFold(res.StopReason, "compaction"):
		check.Pass = true
		check.Detail = fmt.Sprintf("stop_reason=compaction（输入 %d tokens）", totalIn)
	case res.HasCompaction:
		check.Pass = true
		check.Detail = fmt.Sprintf("返回 compaction 块（输入 %d tokens）", totalIn)
	default:
		check.Detail = fmt.Sprintf("stop_reason=%s（输入 %d tokens）", res.StopReason, totalIn)
	}
	return check
}

// compactCorpus builds a record list long enough to reliably cross token
// thresholds on both legacy (~4.76 chars/tok) and newer (~3.8 chars/tok)
// Claude tokenizers.
func compactCorpus(tokens int) string {
	target := tokens * 6
	var b strings.Builder
	b.Grow(target + 256)
	line := 0
	for b.Len() < target {
		line++
		fmt.Fprintf(&b, "Record %d: the quick brown fox jumps over the lazy dog near warehouse %d, shipment status pending, priority level %d.\n", line, line%97, line%5)
	}
	return b.String()
}

// unstable marks statuses that say nothing about channel authenticity: outages,
// rate limits, timeouts, account/balance/refusal bans (401/403/470), and
// missing /messages routes (404). The fingerprint spec calls these 不定 instead
// of fail.
func unstable(status int) bool {
	return status >= 500 || status == 429 || status == 408 ||
		status == 401 || status == 403 || status == 404 || status == 470
}

// isPolicyOrSessionBlocked reports whether an upstream HTTP 400 error is a
// content-policy refusal or account/session block rather than a missing
// capability/protocol implementation, so deep checks skip honestly instead of
// recording a false failure.
func isPolicyOrSessionBlocked(status int, errText string) bool {
	if status != 400 || strings.TrimSpace(errText) == "" {
		return false
	}
	lower := strings.ToLower(errText)
	for _, needle := range []string{
		"unable to respond",
		"已封锁当前会话",
		"策略违规",
		"usage policy",
		"content filtering policy",
		"session is temporarily blocked",
		"policy refusal",
		"content policy",
		"safety policy",
		"start a new session",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
