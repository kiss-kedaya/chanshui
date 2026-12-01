package claudecheck

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	pdfMinPageTokens    = 800
	effortMinTokenDelta = 20
	effortMinRatio      = 1.15
)

// structuredOutput verifies Anthropic JSON-schema structured output support
// (structured-outputs-2025-11-13). Tries output_config.format first and falls
// back once to top-level output_format for older beta implementations.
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
	msgs := []any{map[string]any{"role": "user", "content": "Compute 17 + 25 and respond strictly matching the JSON schema."}}
	res, err := c.PostMessagesRaw(ctx, map[string]any{
		"model": model, "max_tokens": 64,
		"output_config": map[string]any{"format": schema},
		"messages":      msgs,
	}, structuredBeta, timeoutSeconds)
	if err != nil {
		check.Skipped = true
		check.Detail = err.Error()
		return check
	}
	if res.Status == 400 {
		lower := strings.ToLower(res.Err)
		if strings.Contains(lower, "output_config") || strings.Contains(lower, "extra inputs") || strings.Contains(lower, "format") {
			res2, err2 := c.PostMessagesRaw(ctx, map[string]any{
				"model": model, "max_tokens": 64,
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
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
		return check
	}
	raw := strings.TrimSpace(res.Answer)
	var out struct {
		Status string `json:"status"`
		Sum    int    `json:"sum"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		check.Detail = "返回非严格 JSON：" + clip(raw, 100)
		return check
	}
	if out.Status != "ok" || out.Sum != 42 {
		check.Detail = "JSON 内容不符合 schema：" + clip(raw, 100)
		return check
	}
	check.Pass = true
	check.Detail = "严格 JSON 解析通过：" + clip(raw, 80)
	return check
}

// effortScaling compares output_tokens under effort=low vs effort=high on the
// same reasoning prompt to verify output_config.effort is honored rather than
// silently stripped by a relay.
func effortScaling(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "effort_scaling", Title: "effort 实效校验"}
	prompt := "Explain step by step why there are infinitely many prime numbers, include Euclid's proof and two worked examples."
	ask := func(level string) (Result, error) {
		return c.PostMessagesRaw(ctx, map[string]any{
			"model": model, "max_tokens": 1536,
			"thinking":      map[string]any{"type": "adaptive"},
			"output_config": map[string]string{"effort": level},
			"messages":      []any{map[string]any{"role": "user", "content": prompt}},
		}, effortBeta, timeoutSeconds)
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
		if effortUnsupported(low.Status, low.Err) {
			check.Skipped = true
			check.Detail = "该型号不支持 effort 参数，跳过"
			return check
		}
		check.Detail = "HTTP " + fmt.Sprint(low.Status) + " " + clip(low.Err, 160)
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
		if effortUnsupported(high.Status, high.Err) {
			check.Skipped = true
			check.Detail = "该型号不支持 effort 参数，跳过"
			return check
		}
		check.Detail = "HTTP " + fmt.Sprint(high.Status) + " " + clip(high.Err, 160)
		return check
	}
	if low.OutputTokens <= 0 || high.OutputTokens <= 0 {
		check.Skipped = true
		check.Detail = "缺少有效 output_tokens，按不定处理"
		return check
	}
	delta := high.OutputTokens - low.OutputTokens
	ratio := float64(high.OutputTokens) / float64(low.OutputTokens)
	if delta >= effortMinTokenDelta || (delta > 0 && ratio >= effortMinRatio) {
		check.Pass = true
		check.Detail = fmt.Sprintf("low=%d high=%d tokens，effort 档位生效", low.OutputTokens, high.OutputTokens)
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
	return strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "effort") ||
		strings.Contains(lower, "output_config") ||
		strings.Contains(lower, "adaptive")
}

// contextManagement verifies server-side context-management-2025-06-27
// (clear_tool_uses_20250919) actually runs and reports applied_edits >= 1
// instead of silently returning 200 with empty applied_edits.
func contextManagement(ctx context.Context, c Caller, model string, timeoutSeconds int) Check {
	check := Check{Name: "context_management", Title: "上下文清理"}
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
			map[string]any{"role": "user", "content": "Fetch log segment seg-1."},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "toolu_01ChanshuiCtxMgmt01", "name": "fetch_log", "input": map[string]string{"id": "seg-1"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_01ChanshuiCtxMgmt01", "content": compactCorpus(3600)},
			}},
			map[string]any{"role": "assistant", "content": "Fetched log seg-1."},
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
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case res.AppliedEdits >= 1:
		check.Pass = true
		if res.ClearedInputTokens > 0 {
			check.Detail = fmt.Sprintf("applied_edits=%d，清理 %d tokens（输入 %d）", res.AppliedEdits, res.ClearedInputTokens, res.InputTokens)
		} else {
			check.Detail = fmt.Sprintf("applied_edits=%d（输入 %d tokens）", res.AppliedEdits, res.InputTokens)
		}
	default:
		check.Detail = fmt.Sprintf("HTTP 200 但 applied_edits=0（输入 %d tokens），疑似静默失效", res.InputTokens)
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
	switch {
	case res.Status != 200 && unstable(res.Status):
		check.Skipped = true
		check.Detail = "上游不可用/限流（HTTP " + fmt.Sprint(res.Status) + "），按不定处理"
	case res.Status != 200:
		check.Detail = "HTTP " + fmt.Sprint(res.Status) + " " + clip(res.Err, 160)
	case res.InputTokens <= 0:
		check.Skipped = true
		check.Detail = "缺少 input_tokens，按不定处理"
	case res.InputTokens >= pdfMinPageTokens:
		check.Pass = true
		check.Detail = fmt.Sprintf("input_tokens=%d（按页计费，符合官方基线）", res.InputTokens)
	default:
		check.Detail = fmt.Sprintf("input_tokens=%d 远低于单页基线，疑似 PDF 被抽成纯文本", res.InputTokens)
	}
	return check
}

// minimalSinglePagePDF generates a valid 1-page PDF 1.4 with exact xref offsets.
func minimalSinglePagePDF() []byte {
	stream := "BT /F1 18 Tf 72 720 Td (Chanshui PDF page billing probe.) Tj ET\n"
	objects := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>\nendobj\n",
		"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		fmt.Sprintf("5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(stream), stream),
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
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
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart)
	return buf.Bytes()
}

func minimalSinglePagePDFBase64() string {
	return base64.StdEncoding.EncodeToString(minimalSinglePagePDF())
}
