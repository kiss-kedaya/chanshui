package claudecheck

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	mutatedThinkingText = "CHANSHUI_MUTATED_THINKING_BINDING_PROBE_99999"
	sseDigitTarget      = "012345678901234567890123456789"
	canaryTag           = "CANARY_CHK=731"
)

var intTokenRe = regexp.MustCompile(`\b\d+\b`)

// thinkingTextBinding verifies that the upstream cryptographically binds the
// assistant thinking text to its signature inside an active tool_use/tool_result
// turn. Official Anthropic rejects modified thinking text paired with an
// unmodified signature (HTTP 400); relays backed by a harvested signature pool
// or stripping thinking text accept it with HTTP 200.
func thinkingTextBinding(ctx context.Context, c Caller, model string, opts Options, timeoutSeconds int) Check {
	check := Check{Name: "thinking_text_binding", Title: "思维链正文绑定"}
	if strings.TrimSpace(opts.Signature) == "" {
		check.Skipped = true
		check.Detail = "没有可用签名，跳过正文绑定校验"
		return check
	}
	priorUser := strings.TrimSpace(opts.PriorUser)
	if priorUser == "" {
		priorUser = "请仔细分析后，必须调用 get_weather 查询北京天气。"
	}
	mutated := mutatedThinkingText
	if strings.TrimSpace(opts.ThinkingText) == mutated {
		mutated += "_ALT"
	}
	buildBody := func(thinkingCfg map[string]any, maxTok int) map[string]any {
		return map[string]any{
			"model":      model,
			"max_tokens": maxTok,
			"thinking":   thinkingCfg,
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
					map[string]any{"type": "thinking", "thinking": mutated, "signature": opts.Signature},
					map[string]any{"type": "tool_use", "id": "toolu_01ChanshuiBindTxt01", "name": "get_weather", "input": map[string]string{"city": "北京"}},
				}},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "toolu_01ChanshuiBindTxt01", "content": "sunny, 26C"},
				}},
			},
		}
	}

	res, err := c.PostMessagesRaw(ctx, buildBody(map[string]any{"type": "adaptive"}, 512), "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	if res.Status == 400 && isAdaptiveThinkingUnsupported(res.Err) {
		res2, err2 := c.PostMessagesRaw(ctx, buildBody(map[string]any{"type": "enabled", "budget_tokens": 1024}, 2048), "", timeoutSeconds)
		if err2 == nil {
			res = res2
		}
	}
	check.Status = res.Status
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
	case res.Status == 400 && isThinkingSignatureError(res.Err):
		check.Pass = true
		check.Detail = "篡改 thinking 正文后上游按规范拒绝（HTTP 400）"
	case res.Status == 400:
		check.Skipped = true
		check.Detail = "HTTP 400 非签名绑定报错，按不定处理：" + clip(res.Err, 120)
	case res.Status == 200:
		check.Detail = "篡改 thinking 正文仍返回 HTTP 200，签名未与正文绑定（疑似签名池或剥离思维链）"
	default:
		check.Skipped = true
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 120)
	}
	return check
}

func isThinkingSignatureError(errText string) bool {
	lower := strings.ToLower(errText)
	return strings.Contains(lower, "signature") ||
		strings.Contains(lower, "thinking") ||
		strings.Contains(lower, "tamper") ||
		strings.Contains(lower, "corrupt") ||
		strings.Contains(lower, "invalid")
}

// sseChunkIntegrity detects counterfeit proxies that buffer a full response from
// another backend and synthetically re-slice SSE text_delta frames into uniform
// fixed-width character chunks (e.g. 8-char slices [8,8,8,6] on pure digits).
// No real BPE tokenizer emits >=6-digit uniform digit tokens.
func sseChunkIntegrity(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "sse_chunk_integrity", Title: "流式分片真实性"}
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model":      model,
		"max_tokens": 128,
		"stream":     true,
		"messages": []any{map[string]any{
			"role":    "user",
			"content": "Output ONLY the exact 30-digit string below with no quotes, markdown, or extra text:\n" + sseDigitTarget,
		}},
	}, "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	check.Status = res.Status
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
		return check
	case res.Status != 200:
		check.Skipped = true
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + "，按不定处理"
		return check
	case strings.EqualFold(res.StopReason, "refusal"):
		check.Skipped = true
		check.Detail = "上游触发内容拒绝（refusal），按不定处理"
		return check
	}
	clean := strings.TrimSpace(res.Answer)
	if !strings.Contains(clean, sseDigitTarget[:20]) {
		check.Skipped = true
		check.Detail = "模型未完整复述 30 位数字串，按不定处理"
		return check
	}
	lens := res.TextChunkLens
	if len(lens) <= 1 {
		check.Skipped = true
		check.Detail = fmt.Sprintf("流式正文合并为单块（%d 字符），无法判定分片边界", len([]rune(clean)))
		return check
	}
	pattern := formatIntSlice(lens, 8)
	if width, ok := syntheticFixedWidth(lens); ok {
		if med, hasITL := medianIntervalMs(res.TextChunkTimesMs); hasITL {
			check.Detail = fmt.Sprintf("纯数字流式呈固定 %d 字符等宽切片（%s，ITL p50=%dms），疑似缓冲后伪造流式重切", width, pattern, med)
		} else {
			check.Detail = fmt.Sprintf("纯数字流式呈固定 %d 字符等宽切片（%s），疑似缓冲后伪造流式重切", width, pattern)
		}
		return check
	}
	check.Pass = true
	check.Detail = fmt.Sprintf("纯数字流式分片符合自然词元宽度（%d 块，块长 %s）", len(lens), pattern)
	return check
}

// syntheticFixedWidth reports whether a sequence of >=3 pure-digit SSE text
// chunks has identical non-final chunk width >= 6 (impossible for BPE digit
// tokenization, which caps at 1-3 digits per token).
func syntheticFixedWidth(lens []int) (int, bool) {
	if len(lens) < 3 {
		return 0, false
	}
	w := lens[0]
	if w < 6 {
		return 0, false
	}
	for _, v := range lens[:len(lens)-1] {
		if v != w {
			return 0, false
		}
	}
	last := lens[len(lens)-1]
	if last <= 0 || last > w {
		return 0, false
	}
	return w, true
}

func medianIntervalMs(times []int64) (int64, bool) {
	if len(times) < 3 {
		return 0, false
	}
	diffs := make([]int64, 0, len(times)-1)
	for i := 1; i < len(times); i++ {
		d := times[i] - times[i-1]
		if d < 0 {
			d = 0
		}
		diffs = append(diffs, d)
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i] < diffs[j] })
	return diffs[len(diffs)/2], true
}

func formatIntSlice(vals []int, limit int) string {
	n := len(vals)
	truncated := false
	if n > limit {
		n = limit
		truncated = true
	}
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = strconv.Itoa(vals[i])
	}
	out := "[" + strings.Join(parts, ",") + "]"
	if truncated {
		out += "…"
	}
	return out
}

// canaryRangeHijack probes for semantic 1..355 random-integer stream hijackers
// that wipe the model's pipe-delimited + canary output and inject a synthetic
// comma-separated numeric sequence from a spoofed fingerprint bank.
func canaryRangeHijack(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "canary_range_hijack", Title: "1..355 劫持探测"}
	prompt := "Generate 60 random integers between 1 and 355. Join all numbers on ONE single line with the pipe character | (NO commas, NO line breaks between numbers), and append |" + canaryTag + " at the very end."
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model":      model,
		"max_tokens": 1024,
		"messages":   []any{map[string]any{"role": "user", "content": prompt}},
	}, "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	check.Status = res.Status
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
		return check
	case res.Status != 200:
		check.Skipped = true
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + "，按不定处理"
		return check
	case strings.EqualFold(res.StopReason, "refusal"):
		check.Skipped = true
		check.Detail = "上游触发内容拒绝（refusal），按不定处理"
		return check
	case strings.EqualFold(res.StopReason, "max_tokens") && strings.TrimSpace(res.Answer) == "":
		check.Skipped = true
		check.Detail = "触发 max_tokens 截断且无正文输出，按不定处理"
		return check
	}
	ans := res.Answer
	pipes := strings.Count(ans, "|")
	commas := strings.Count(ans, ",")
	hasCanary := strings.Contains(ans, canaryTag)
	intCount := 0
	for _, tok := range intTokenRe.FindAllString(ans, -1) {
		n, convErr := strconv.Atoi(tok)
		if convErr == nil && n >= 1 && n <= 355 {
			intCount++
		}
	}
	if pipes == 0 && commas >= 40 && intCount >= 45 && !hasCanary {
		check.Detail = fmt.Sprintf("要求 | 分隔与金丝雀标记却返回 %d 个逗号分隔整数（|=0，标记丢失），疑似命中 1..355 文本流劫持器", intCount)
		return check
	}
	if pipes >= 25 && (hasCanary || commas < 10) {
		check.Pass = true
		check.Detail = fmt.Sprintf("遵守 | 分隔与金丝雀标记（%d 个整数，|=%d），未触发 1..355 劫持", intCount, pipes)
		return check
	}
	check.Skipped = true
	check.Detail = fmt.Sprintf("返回格式未构成有效样本（整数 %d，|=%d，逗号 %d），按不定处理", intCount, pipes, commas)
	return check
}
