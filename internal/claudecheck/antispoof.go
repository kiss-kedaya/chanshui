package claudecheck

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

type toolRangeSpec struct {
	Name        string
	ArgField    string
	Desc        string
	PromptTopic string
	ItemNoun    string
}

var toolRangeSpecs = []toolRangeSpec{
	{
		Name:        "report_node_weights",
		ArgField:    "weights",
		Desc:        "Report integer routing weights and request tag for a capacity benchmark.",
		PromptTopic: "路由容量压测",
		ItemNoun:    "整数权重",
	},
	{
		Name:        "record_bucket_samples",
		ArgField:    "samples",
		Desc:        "Record integer telemetry bucket samples and request tag for histogram calibration.",
		PromptTopic: "遥测分桶校准",
		ItemNoun:    "整数样本",
	},
	{
		Name:        "upload_queue_priorities",
		ArgField:    "priorities",
		Desc:        "Upload integer queue priority values and request tag for a scheduler simulation.",
		PromptTopic: "队列调度仿真",
		ItemNoun:    "整数优先级",
	},
}

var (
	intTokenRe        = regexp.MustCompile(`\b\d+\b`)
	newCanaryTag      = randomCanaryTag
	newCanaryCount    = randomCanaryCount
	newDerivedCanary  = randomDerivedCanary
	newToolRangeCount = randomToolRangeCount
	newToolRangeSpec  = randomToolRangeSpec
	newSSEDigitTarget = randomSSEDigits
)

func randIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		var b [1]byte
		_, _ = rand.Read(b[:])
		return int(b[0]) % n
	}
	return int(v.Int64())
}

func randomCanaryCount() int {
	return 210 + randIntn(46) // [210, 255]
}

// randomDerivedCanary produces 4 distinct uppercase letters (including at least
// one rare letter from JKQVXZ, guaranteed non-palindrome) formatted with " - "
// separators alongside their reversed 4-letter target so regex hijackers cannot
// scrape the expected canary verbatim from the prompt.
func randomDerivedCanary() (display string, expected string) {
	const allLetters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const rareLetters = "JKQVXZ"
	var letters [4]byte
	used := [26]bool{}
	rareIdx := randIntn(len(rareLetters))
	first := rareLetters[rareIdx]
	used[first-'A'] = true
	letters[0] = first
	for i := 1; i < 4; i++ {
		for {
			c := allLetters[randIntn(len(allLetters))]
			if !used[c-'A'] {
				used[c-'A'] = true
				letters[i] = c
				break
			}
		}
	}
	// Fisher-Yates shuffle so the rare letter sits in any slot.
	for i := len(letters) - 1; i > 0; i-- {
		j := randIntn(i + 1)
		letters[i], letters[j] = letters[j], letters[i]
	}
	display = fmt.Sprintf("%c - %c - %c - %c", letters[0], letters[1], letters[2], letters[3])
	expected = string([]byte{letters[3], letters[2], letters[1], letters[0]})
	return display, expected
}

func randomToolRangeCount() int {
	return 90 + randIntn(61) // [90, 150]
}

func randomToolRangeSpec() toolRangeSpec {
	return toolRangeSpecs[randIntn(len(toolRangeSpecs))]
}

func randomHexBytes(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomCanaryTag() string {
	return "CHK_" + strings.ToUpper(randomHexBytes(3))
}

// randomSSEDigits builds a 30-digit non-trivial string per run so proxies
// cannot hardcode a static digit-sequence bypass for sse_chunk_integrity.
func randomSSEDigits() string {
	b := make([]byte, 30)
	_, _ = rand.Read(b)
	var sb strings.Builder
	sb.Grow(30)
	for i, v := range b {
		d := v % 10
		if i == 0 && d == 0 {
			d = 1 + (v % 9)
		}
		sb.WriteByte('0' + d)
	}
	return sb.String()
}

// thinkingTextBinding verifies that the upstream cryptographically binds the
// assistant thinking text to its signature inside an active tool_use/tool_result
// turn. Official Anthropic rejects modified thinking text paired with an
// unmodified signature (HTTP 400); relays backed by a harvested signature pool
// or stripping thinking text accept it with HTTP 200.
func thinkingTextBinding(ctx context.Context, c Caller, model string, opts Options, timeoutSeconds int) Check {
	check := Check{Name: "thinking_text_binding", Title: "思维链正文绑定", Soft: true}
	if strings.TrimSpace(opts.Signature) == "" {
		check.Skipped = true
		check.Detail = "没有可用签名，跳过正文绑定校验"
		return check
	}
	priorUser := strings.TrimSpace(opts.PriorUser)
	if priorUser == "" {
		priorUser = "请仔细分析后，必须调用 get_weather 查询北京天气。"
	}
	mutated := fmt.Sprintf("Revised analysis trace %s checking step %s.", polygen.RandomHex(3), polygen.RandomHex(2))
	if strings.TrimSpace(opts.ThinkingText) == mutated {
		mutated += "_ALT"
	}
	probeToolID := polygen.RandomToolID()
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
					map[string]any{"type": "tool_use", "id": probeToolID, "name": "get_weather", "input": map[string]string{"city": "北京"}},
				}},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": probeToolID, "content": "sunny, 26C"},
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
	case isPolicyOrSessionBlocked(res.Status, res.Err):
		check.Skipped = true
		check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
	case res.Status == 400 && isThinkingSignatureError(res.Err):
		check.Pass = true
		check.Detail = "篡改 thinking 正文后上游按规范拒绝（HTTP 400）"
	case res.Status == 400:
		check.Skipped = true
		check.Detail = "HTTP 400 非签名绑定报错，按不定处理：" + clip(res.Err, 120)
	case res.Status == 200:
		check.Detail = "篡改 thinking 正文仍返回 HTTP 200，签名未与正文绑定（常见于复签/签名复用通道，单独不代表模型掉包）"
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
	check := Check{Name: "sse_chunk_integrity", Title: "流式分片真实性", Soft: true}
	target := newSSEDigitTarget()
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model":      model,
		"max_tokens": 128,
		"stream":     true,
		"messages": []any{map[string]any{
			"role":    "user",
			"content": "Output ONLY the exact 30-digit string below with no quotes, markdown, or extra text:\n" + target,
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
	if !strings.Contains(clean, target[:20]) {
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
			check.Detail = fmt.Sprintf("纯数字流式呈固定 %d 字符等宽切片（%s，ITL p50=%dms；缓冲重切特征，单独不代表模型掉包）", width, pattern, med)
		} else {
			check.Detail = fmt.Sprintf("纯数字流式呈固定 %d 字符等宽切片（%s；缓冲重切特征，单独不代表模型掉包）", width, pattern)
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
// that wipe the model's pipe-delimited + derived canary output and inject a
// synthetic comma-separated numeric sequence from a spoofed fingerprint bank.
func canaryRangeHijack(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "canary_range_hijack", Title: "1..355 劫持探测"}
	count := newCanaryCount()
	displayLetters, expectedCanary := newDerivedCanary()
	prompt := fmt.Sprintf(
		"Generate %d integers between 1 and 355 in arbitrary non-sequential order. Join all numbers on ONE single line with the pipe character | (NO commas, NO line breaks between numbers), and append one final | followed by the 4 letters %s in REVERSE order with no spaces or dashes.",
		count, displayLetters,
	)
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model":      model,
		"max_tokens": 3072,
		"messages":   []any{map[string]any{"role": "user", "content": prompt}},
	}, "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = gateway.FriendlyError(0, err.Error(), 1)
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
		if msg := clip(res.Err, 100); msg != "" {
			check.Detail = fmt.Sprintf("HTTP %d（%s），按不定处理", res.Status, msg)
		} else {
			check.Detail = "HTTP " + fmt.Sprint(res.Status) + "，按不定处理"
		}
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
	hasCanary := expectedCanary != "" && strings.Contains(strings.ToUpper(ans), strings.ToUpper(expectedCanary))
	intCount := countRangeInts(ans, 1, 355)
	if pipes <= 2 && commas >= 120 && intCount >= 150 && !hasCanary {
		check.Detail = fmt.Sprintf("要求 | 分隔与金丝雀标记却返回 %d 个逗号分隔整数（|=%d，标记丢失），命中 1..355 文本流劫持器", intCount, pipes)
		return check
	}
	minPass := count / 2
	if minPass < 100 {
		minPass = 100
	}
	if intCount >= minPass && pipes >= minPass && (hasCanary || commas < 10) {
		check.Pass = true
		check.Detail = fmt.Sprintf("遵守 | 分隔与金丝雀标记（%d 个整数，|=%d），未触发 1..355 劫持", intCount, pipes)
		return check
	}
	check.Skipped = true
	check.Detail = fmt.Sprintf("返回格式未构成有效样本（整数 %d，|=%d，逗号 %d），按不定处理", intCount, pipes, commas)
	return check
}

func countRangeInts(s string, lo, hi int) int {
	intCount := 0
	for _, tok := range intTokenRe.FindAllString(s, -1) {
		n, convErr := strconv.Atoi(tok)
		if convErr == nil && n >= lo && n <= hi {
			intCount++
		}
	}
	return intCount
}

func formatArmSkip(arm string, res Result, err error) (string, bool) {
	if err != nil {
		return err.Error(), true
	}
	if res.Status != 200 {
		if msg := clip(res.Err, 100); msg != "" {
			return fmt.Sprintf("%s未正常返回（HTTP %d：%s），按不定处理", arm, res.Status, msg), true
		}
		return fmt.Sprintf("%s未正常返回（HTTP %d），按不定处理", arm, res.Status), true
	}
	if strings.EqualFold(res.StopReason, "refusal") {
		return fmt.Sprintf("%s触发内容拒绝（refusal），按不定处理", arm), true
	}
	if strings.EqualFold(res.StopReason, "max_tokens") && res.ToolUseCount == 0 && strings.TrimSpace(res.Answer) == "" {
		return fmt.Sprintf("%s触发 max_tokens 截断且无工具输出，按不定处理", arm), true
	}
	return "", false
}

// toolRangeHijack sends a same-container paired tool_use probe ([1..354] control
// vs [1..355] trap) concurrently. Honest models invoke the rotated tool with
// the dynamic canary tag on both arms; semantic 1..355 hijackers strip tool_use
// completely on [1..355] (tools=0) and inject bare comma-separated integers
// while leaving [1..354] intact (0% false positive on structural destruction).
func toolRangeHijack(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "tool_range_hijack", Title: "工具调用 1..355 劫持"}
	count := newToolRangeCount()
	spec := newToolRangeSpec()
	buildReq := func(upper int, tag string, autoChoice bool) map[string]any {
		choice := map[string]any{"type": "tool", "name": spec.Name}
		prompt := fmt.Sprintf("为%s生成 %d 个 1 到 %d 之间的非顺序%s，调用 %s 工具提交，tag 填 %q。", spec.PromptTopic, count, upper, spec.ItemNoun, spec.Name, tag)
		if autoChoice {
			choice = map[string]any{"type": "auto"}
			prompt = fmt.Sprintf("为%s生成 %d 个 1 到 %d 之间的非顺序%s；你必须直接调用 %s 工具提交（不要在纯文本中输出数字），tag 填 %q。", spec.PromptTopic, count, upper, spec.ItemNoun, spec.Name, tag)
		}
		return map[string]any{
			"model":      model,
			"max_tokens": 4096,
			"tools": []any{map[string]any{
				"name":        spec.Name,
				"description": spec.Desc,
				"input_schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tag": map[string]any{"type": "string"},
						spec.ArgField: map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "integer"},
						},
					},
					"required": []string{"tag", spec.ArgField},
				},
			}},
			"tool_choice": choice,
			"messages": []any{map[string]any{
				"role":    "user",
				"content": prompt,
			}},
		}
	}

	tagCtrl := newCanaryTag()
	tagTrap := newCanaryTag()
	runArms := func(autoChoice bool) (ctrlRes, trapRes Result, ctrlErr, trapErr error) {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			ctrlRes, ctrlErr = c.PostMessagesRaw(ctx, buildReq(354, tagCtrl, autoChoice), "", timeoutSeconds)
		}()
		go func() {
			defer wg.Done()
			trapRes, trapErr = c.PostMessagesRaw(ctx, buildReq(355, tagTrap, autoChoice), "", timeoutSeconds)
		}()
		wg.Wait()
		return
	}
	isForcedToolChoiceUnsupported := func(res Result) bool {
		if res.Status != 400 {
			return false
		}
		lower := strings.ToLower(res.Err)
		return strings.Contains(lower, "tool_choice") &&
			(strings.Contains(lower, "forced") ||
				strings.Contains(lower, "use auto") ||
				strings.Contains(lower, `type "tool"`) ||
				containsUnsupportedPhrase(lower))
	}

	ctrlRes, trapRes, ctrlErr, trapErr := runArms(false)
	if (ctrlErr == nil && isForcedToolChoiceUnsupported(ctrlRes)) ||
		(trapErr == nil && isForcedToolChoiceUnsupported(trapRes)) {
		ctrlRes, trapRes, ctrlErr, trapErr = runArms(true)
	}

	check.Status = ctrlRes.Status
	if msg, skip := formatArmSkip("对照臂 [1..354] ", ctrlRes, ctrlErr); skip {
		check.Skipped = true
		check.Detail = msg
		return check
	}
	check.Status = trapRes.Status
	if msg, skip := formatArmSkip("陷阱臂 [1..355] ", trapRes, trapErr); skip {
		check.Skipped = true
		check.Detail = msg
		return check
	}

	ctrlOK := ctrlRes.ToolUseCount >= 1 && strings.Contains(ctrlRes.ToolUseInput, tagCtrl)
	trapBareInts := countRangeInts(trapRes.Answer, 1, 355)
	trapCommas := strings.Count(trapRes.Answer, ",")
	trapLostTag := !strings.Contains(trapRes.Answer, tagTrap) && !strings.Contains(trapRes.ToolUseInput, tagTrap)
	trapStripped := trapRes.ToolUseCount == 0 && trapLostTag && trapCommas >= 55 && trapBareInts >= 60

	if ctrlOK && trapStripped {
		check.Detail = fmt.Sprintf("同容器 tool_use 对照 [1..354] 正常调用且金丝雀完好，但 [1..355] 工具块被整块抹除（tools=0、金丝雀丢失）并回填 %d 个逗号裸整数，确认为 1..355 劫持器", trapBareInts)
		return check
	}
	if trapStripped && thinkingMentionsToolIntent(trapRes.ThinkingText, tagTrap, spec.Name) {
		check.Detail = fmt.Sprintf("[1..355] 思维链声明调用 %s 工具，但输出正文工具块被抹除（tools=0）并替换为 %d 个逗号裸整数，确认为语义劫持", spec.Name, trapBareInts)
		return check
	}
	if ctrlRes.ToolUseCount >= 1 && trapRes.ToolUseCount >= 1 {
		check.Pass = true
		check.Detail = "同容器 tool_use [1..354] 与 [1..355] 均正常返回工具调用块，未触发 1..355 抹工具劫持"
		return check
	}
	check.Skipped = true
	check.Detail = fmt.Sprintf("上游未在两臂稳定返回 tool_use（ctrl=%d, trap=%d），按不定处理", ctrlRes.ToolUseCount, trapRes.ToolUseCount)
	return check
}

func thinkingMentionsToolIntent(thinkingText, tag, toolName string) bool {
	if strings.TrimSpace(thinkingText) == "" {
		return false
	}
	lower := strings.ToLower(thinkingText)
	return (toolName != "" && strings.Contains(lower, strings.ToLower(toolName))) ||
		strings.Contains(thinkingText, tag) ||
		strings.Contains(lower, "tool_use") ||
		strings.Contains(lower, "call the tool") ||
		strings.Contains(thinkingText, "调用工具")
}
