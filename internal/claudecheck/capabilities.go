package claudecheck

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

const (
	pdfMinPageTokens    = 800
	effortMinTokenDelta = 20
	effortMinRatio      = 1.15
)

// structuredOutput verifies Anthropic JSON-schema structured output support
// (GA via output_config.format without a beta header). Falls back without
// effort when a legacy model rejects output_config.effort, and falls back once
// to deprecated top-level output_format with structured-outputs-2025-11-13 for
// older beta implementations.
func structuredOutput(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "structured_output", Title: "结构化输出"}
	schema := map[string]any{
		"type": "json_schema",
		"schema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status": map[string]any{"type": "string", "enum": []string{"ok"}},
				"sum":    map[string]any{"type": "integer"},
			},
			"required":             []string{"status", "sum"},
			"additionalProperties": false,
		},
	}
	a := polygen.RandomCapMaxTokens(13, 67)
	b := polygen.RandomCapMaxTokens(14, 73)
	expectedSum := a + b
	msgs := []any{map[string]any{"role": "user", "content": fmt.Sprintf("Compute %d + %d and respond strictly matching the JSON schema.", a, b)}}
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model": model, "max_tokens": 1024,
		"output_config": map[string]any{"format": schema, "effort": "low"},
		"messages":      msgs,
	}, "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	if res.Status == 400 && !isPolicyOrSessionBlocked(res.Status, res.Err) && strings.Contains(strings.ToLower(res.Err), "effort") {
		resNoEffort, errNoEffort := c.PostMessagesRaw(ctx, map[string]any{
			"model": model, "max_tokens": 1024,
			"output_config": map[string]any{"format": schema},
			"messages":      msgs,
		}, "", timeoutSeconds)
		if errNoEffort == nil {
			res = resNoEffort
		}
	}
	if res.Status == 400 && !isPolicyOrSessionBlocked(res.Status, res.Err) {
		lower := strings.ToLower(res.Err)
		if strings.Contains(lower, "output_config") || strings.Contains(lower, "extra inputs") || strings.Contains(lower, "format") {
			res2, err2 := c.PostMessagesRaw(ctx, map[string]any{
				"model": model, "max_tokens": 1024,
				"output_format": schema,
				"messages":      msgs,
			}, structuredBeta, timeoutSeconds)
			if err2 == nil {
				res = res2
			}
		}
	}
	check.Status = res.Status
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
		return check
	case isPolicyOrSessionBlocked(res.Status, res.Err):
		check.Skipped = true
		check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
		return check
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
		return check
	}
	raw := strings.TrimSpace(res.Answer)
	if strings.EqualFold(res.StopReason, "refusal") {
		check.Skipped = true
		check.Detail = "上游触发内容拒绝（refusal），按不定处理"
		return check
	}
	if strings.EqualFold(res.StopReason, "max_tokens") && raw == "" {
		check.Skipped = true
		check.Detail = "触发 max_tokens 截断且无正文输出，按不定处理"
		return check
	}
	var out struct {
		Status string `json:"status"`
		Sum    int    `json:"sum"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		check.Detail = "返回非严格 JSON：" + clip(raw, 100)
		return check
	}
	if !strings.EqualFold(out.Status, "ok") || out.Sum != expectedSum {
		check.Detail = "JSON 内容不符合 schema：" + clip(raw, 100)
		return check
	}
	check.Pass = true
	check.Detail = "严格 JSON 解析通过：" + clip(raw, 80)
	return check
}

// effortScaling compares thinking/output volume under effort=low vs effort=high
// on a multi-constraint reasoning prompt (with a compact summary answer) to
// verify output_config.effort is honored rather than silently stripped by a
// relay.
//
// Using a multi-step constraint problem with a 4096-token budget avoids both
// 3-token non-thinking collapses (seen with trivial single-integer prompts) and
// double max_tokens saturation (seen with open-ended essay prompts).
func effortScaling(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "effort_scaling", Title: "effort 实效校验"}
	const (
		defaultEffortMaxTokens  = 12288
		fallbackEffortMaxTokens = 6144
	)
	budget := defaultEffortMaxTokens
	prompt := "Five servers (A, B, C, D, E) must be assigned to five distinct maintenance windows (1 to 5) and five distinct engineers (P, Q, R, S, T). Constraints: (1) A is scheduled immediately before B, and neither uses window 5. (2) C is in an odd window later than D. (3) Engineer P cannot work on A or C, and works strictly earlier than Q. (4) R works on E, which is not adjacent to D in window order. (5) S works in window 2 or 4, and T does not work on B or D. (6) The server in window 3 is maintained by either Q or S. Find all valid assignments of (window -> server, engineer) and verify every constraint; end with a compact summary stating the total count of valid assignments and one complete assignment."
	ask := func(level string) (Result, error) {
		post := func(maxTok int, withDisplay bool) (Result, error) {
			thinkingCfg := map[string]any{"type": "adaptive"}
			if withDisplay {
				thinkingCfg["display"] = "summarized"
			}
			return c.PostMessagesRaw(ctx, map[string]any{
				"model": model, "max_tokens": maxTok,
				"thinking":      thinkingCfg,
				"output_config": map[string]string{"effort": level},
				"messages":      []any{map[string]any{"role": "user", "content": prompt}},
			}, "", timeoutSeconds)
		}
		res, err := post(budget, true)
		if err == nil && res.Status == 400 && !isPolicyOrSessionBlocked(res.Status, res.Err) {
			lower := strings.ToLower(res.Err)
			if budget > fallbackEffortMaxTokens && (strings.Contains(lower, "max_tokens") || strings.Contains(lower, "max_output_tokens")) {
				budget = fallbackEffortMaxTokens
				if res2, err2 := post(budget, true); err2 == nil {
					res = res2
					lower = strings.ToLower(res.Err)
				}
			}
			if res.Status == 400 && !isPolicyOrSessionBlocked(res.Status, res.Err) && strings.Contains(lower, "display") && !strings.Contains(lower, "effort") && !strings.Contains(lower, "output_config") {
				if res2, err2 := post(budget, false); err2 == nil {
					return res2, nil
				}
			}
		}
		return res, err
	}
	low, err := ask("low")
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	if low.Status != 200 {
		check.Status = low.Status
		if unstable(low.Status) {
			check.Skipped = true
			check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(low.Status) + "），按不定处理"
			return check
		}
		if isPolicyOrSessionBlocked(low.Status, low.Err) {
			check.Skipped = true
			check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
			return check
		}
		if effortUnsupported(low.Status, low.Err) {
			check.Skipped = true
			check.Detail = "该型号不支持 effort 参数，跳过"
			return check
		}
		check.Detail = "HTTP " + fmt.Sprint(low.Status) + " " + clip(low.Err, 160)
		return check
	}
	if strings.EqualFold(low.StopReason, "refusal") {
		check.Status = low.Status
		check.Skipped = true
		check.Detail = "low 档触发内容拒绝（refusal），按不定处理"
		return check
	}
	high, err := ask("high")
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	check.Status = high.Status
	if high.Status != 200 {
		if unstable(high.Status) {
			check.Skipped = true
			check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(high.Status) + "），按不定处理"
			return check
		}
		if isPolicyOrSessionBlocked(high.Status, high.Err) {
			check.Skipped = true
			check.Detail = "上游触发安全策略/会话封锁（HTTP 400），按不定处理"
			return check
		}
		if effortUnsupported(high.Status, high.Err) {
			check.Skipped = true
			check.Detail = "该型号不支持 effort 参数，跳过"
			return check
		}
		check.Detail = "HTTP " + fmt.Sprint(high.Status) + " " + clip(high.Err, 160)
		return check
	}
	if strings.EqualFold(high.StopReason, "refusal") {
		check.Skipped = true
		check.Detail = "high 档触发内容拒绝（refusal），按不定处理"
		return check
	}
	if low.OutputTokens <= 0 || high.OutputTokens <= 0 {
		check.Skipped = true
		check.Detail = "缺少有效 output_tokens，按不定处理"
		return check
	}
	if low.OutputTokens <= 10 && high.OutputTokens <= 10 &&
		low.ThinkingTokens == 0 && high.ThinkingTokens == 0 &&
		low.ThinkingLen == 0 && high.ThinkingLen == 0 {
		check.Skipped = true
		check.Detail = fmt.Sprintf("low=%d high=%d tokens（均未触发思考），样本过短按不定处理", low.OutputTokens, high.OutputTokens)
		return check
	}
	// Check dedicated thinking_tokens first when reported by the upstream.
	if low.ThinkingTokens > 0 && high.ThinkingTokens > 0 {
		tDelta := high.ThinkingTokens - low.ThinkingTokens
		tRatio := float64(high.ThinkingTokens) / float64(low.ThinkingTokens)
		if tDelta >= effortMinTokenDelta || (tDelta > 0 && tRatio >= effortMinRatio) {
			check.Pass = true
			check.Detail = fmt.Sprintf("thinking low=%d high=%d（总输出 %d→%d）tokens，effort 档位生效", low.ThinkingTokens, high.ThinkingTokens, low.OutputTokens, high.OutputTokens)
			return check
		}
	}
	// Check visible thinking block length scaling (e.g., adaptive thinking summaries).
	if high.ThinkingLen > low.ThinkingLen {
		lenDelta := high.ThinkingLen - low.ThinkingLen
		lenScaled := (low.ThinkingLen == 0 && high.ThinkingLen >= 40) ||
			(low.ThinkingLen > 0 && (lenDelta >= 80 || float64(high.ThinkingLen)/float64(low.ThinkingLen) >= effortMinRatio))
		if lenScaled {
			check.Pass = true
			check.Detail = fmt.Sprintf("low=%d high=%d tokens（思考 %d→%d 字），effort 档位生效", low.OutputTokens, high.OutputTokens, low.ThinkingLen, high.ThinkingLen)
			return check
		}
	}
	delta := high.OutputTokens - low.OutputTokens
	ratio := float64(high.OutputTokens) / float64(low.OutputTokens)
	if delta >= effortMinTokenDelta || (delta > 0 && ratio >= effortMinRatio) || (high.StopReason == "max_tokens" && low.StopReason != "max_tokens" && delta > 0) {
		check.Pass = true
		check.Detail = fmt.Sprintf("low=%d high=%d tokens，effort 档位生效", low.OutputTokens, high.OutputTokens)
		return check
	}
	// If effort=low itself saturated or nearly saturated the max_tokens budget
	// (either via stop_reason=max_tokens or output_tokens >= budget-128), high
	// has no headroom to expand above low; skip honestly instead of false-failing.
	lowSaturated := strings.EqualFold(low.StopReason, "max_tokens") || low.OutputTokens >= budget-128
	highSaturated := strings.EqualFold(high.StopReason, "max_tokens") || high.OutputTokens >= budget-128
	if lowSaturated {
		check.Skipped = true
		if highSaturated {
			check.Detail = fmt.Sprintf("low=%d high=%d tokens，高低档均触发 max_tokens 截断，按不定处理", low.OutputTokens, high.OutputTokens)
		} else {
			check.Detail = fmt.Sprintf("low=%d high=%d tokens，low 档已触及 max_tokens(%d) 上限无扩张空间，按不定处理", low.OutputTokens, high.OutputTokens, budget)
		}
		return check
	}
	check.Detail = fmt.Sprintf("low=%d high=%d tokens，高档未显著增加思考/输出", low.OutputTokens, high.OutputTokens)
	return check
}

func effortUnsupported(status int, errText string) bool {
	if status != 400 {
		return false
	}
	lower := strings.ToLower(errText)
	return containsUnsupportedPhrase(lower) ||
		strings.Contains(lower, "effort") ||
		strings.Contains(lower, "output_config") ||
		strings.Contains(lower, "adaptive")
}

// contextManagement verifies server-side context-management-2025-06-27
// (clear_tool_uses_20250919) actually runs and reports applied_edits >= 1
// instead of silently returning 200 with empty applied_edits.
func contextManagement(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "context_management", Title: "上下文清理"}
	toolID := polygen.RandomToolID()
	segID := "seg-" + polygen.RandomHex(2)
	body := map[string]any{
		"model":      model,
		"max_tokens": 32,
		"tools": []any{map[string]any{
			"name":        "fetch_log",
			"description": "Fetch a server log segment by ID.",
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"id": map[string]string{"type": "string"}},
				"required":   []string{"id"},
			},
		}},
		"messages": []any{
			map[string]any{"role": "user", "content": "Fetch log segment " + segID + "."},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": toolID, "name": "fetch_log", "input": map[string]string{"id": segID}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": toolID, "content": polygen.TechDoc(5400)},
			}},
			map[string]any{"role": "assistant", "content": "Fetched log " + segID + "."},
			map[string]any{"role": "user", "content": "Reply OK."},
		},
		"context_management": map[string]any{
			"edits": []any{map[string]any{
				"type":           "clear_tool_uses_20250919",
				"trigger":        map[string]any{"type": "input_tokens", "value": 1000},
				"keep":           map[string]any{"type": "tool_uses", "value": 0},
				"clear_at_least": map[string]any{"type": "input_tokens", "value": 500},
			}},
		},
	}
	res, err := c.PostMessagesRaw(ctx, body, contextMgmtBeta, timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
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
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case res.AppliedEdits >= 1:
		check.Pass = true
		if res.ClearedInputTokens > 0 {
			check.Detail = fmt.Sprintf("applied_edits=%d，清理 %d tokens（输入 %d）", res.AppliedEdits, res.ClearedInputTokens, totalIn)
		} else {
			check.Detail = fmt.Sprintf("applied_edits=%d（输入 %d tokens）", res.AppliedEdits, totalIn)
		}
	default:
		check.Detail = fmt.Sprintf("HTTP 200 但 applied_edits=0（输入 %d tokens），疑似静默失效", totalIn)
	}
	return check
}

// pdfBilling sends a minimal spec-compliant 1-page PDF document block. Native
// Anthropic Claude bills PDF pages by page rendering (~1,350+ input tokens per
// page), whereas relays that extract PDFs to plain text bill <150 tokens.
func pdfBilling(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "pdf_billing", Title: "PDF 按页计费"}
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model": model, "max_tokens": 16,
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{
					"type": "document",
					"source": map[string]any{
						"type":       "base64",
						"media_type": "application/pdf",
						"data":       minimalSinglePagePDFBase64(),
					},
				},
				map[string]any{"type": "text", "text": "Reply OK."},
			},
		}},
	}, "", timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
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
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case totalIn <= 0:
		check.Skipped = true
		check.Detail = "缺少 input_tokens，按不定处理"
	case totalIn >= pdfMinPageTokens:
		check.Pass = true
		check.Detail = fmt.Sprintf("input_tokens=%d（按页计费，符合官方基线）", totalIn)
	default:
		check.Detail = fmt.Sprintf("input_tokens=%d 远低于单页基线，疑似 PDF 被抽成纯文本", totalIn)
	}
	return check
}

var pdfPageTitles = []string{
	"Quarterly Architecture Review Summary - Page 1",
	"Service Latency Audit Snapshot - Page 1",
	"Release Readiness Checklist Overview - Page 1",
	"Cluster Capacity Planning Brief - Page 1",
	"Distributed Ledger Reconciliation Note - Page 1",
}

// minimalSinglePagePDF generates a valid 1-page PDF 1.4 with exact xref offsets
// and randomized per-call title/metadata so identical PDF bytes are never reused.
func minimalSinglePagePDF() []byte {
	title := pdfPageTitles[polygen.RandomCapMaxTokens(0, len(pdfPageTitles)-1)]
	ref := polygen.RandomHex(4)
	stream := fmt.Sprintf("BT /F1 18 Tf 72 720 Td (%s [%s]) Tj ET\n", title, ref)
	objects := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>\nendobj\n",
		"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		fmt.Sprintf("5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(stream), stream),
		fmt.Sprintf("6 0 obj\n<< /Title (%s) /Producer (DocGen-%s) >>\nendobj\n", title, ref),
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%%PDF-1.4\n%% doc-ref-%s\n", ref)
	offsets := make([]int, len(objects))
	for i, obj := range objects {
		offsets[i] = buf.Len()
		buf.WriteString(obj)
	}
	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart)
	return buf.Bytes()
}

func minimalSinglePagePDFBase64() string {
	return base64.StdEncoding.EncodeToString(minimalSinglePagePDF())
}
