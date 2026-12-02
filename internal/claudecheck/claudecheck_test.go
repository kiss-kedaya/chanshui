package claudecheck

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeCaller struct {
	mu     sync.Mutex
	result Result
	bodies []map[string]any
	betas  []string
}

func (f *fakeCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	f.betas = append(f.betas, beta)
	res := f.result
	f.mu.Unlock()
	return res, nil
}

func findCheck(checks []Check, name string) Check {
	for _, check := range checks {
		if check.Name == name {
			return check
		}
	}
	return Check{}
}

func TestRunPassesWhenUpstreamHonoursBeta(t *testing.T) {
	c := &fakeCaller{result: Result{
		Status:                  200,
		StopReason:              "compaction",
		Transforms:              []string{"thinking_dropped"},
		HasInputTransformations: true,
		InputTokens:             8,
		AppliedEdits:            1,
		ClearedInputTokens:      2400,
	}}
	v, err := RunWithOptions(context.Background(), c, "claude-opus-5", Options{
		Signature:    "sig-abc",
		ThinkingText: "verbatim reasoning trace",
		PriorUser:    "prior question",
	}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !findCheck(v.Checks, "thinking_binding").Pass || !findCheck(v.Checks, "context_compact").Pass || !findCheck(v.Checks, "context_management").Pass {
		t.Fatalf("beta checks did not pass: %+v", v.Checks)
	}
	if len(c.bodies) < 12 {
		t.Fatalf("bodies = %d", len(c.bodies))
	}
	sawCompactBeta := false
	sawVerbatimThinking := false
	for i, beta := range c.betas {
		if beta == compactBeta {
			sawCompactBeta = true
		}
		if beta == bindingBeta {
			msgs, _ := c.bodies[i]["messages"].([]any)
			if len(msgs) >= 2 {
				asst, _ := msgs[1].(map[string]any)
				blocks, _ := asst["content"].([]any)
				if len(blocks) >= 1 {
					tb, _ := blocks[0].(map[string]any)
					if tb["thinking"] == "verbatim reasoning trace" {
						sawVerbatimThinking = true
					}
				}
			}
		}
	}
	if !sawCompactBeta {
		t.Fatalf("compact did not send beta header %q", compactBeta)
	}
	if !sawVerbatimThinking {
		t.Fatalf("binding did not forward verbatim thinking_text")
	}
}

func TestCompactPassesOnCompactionBlock(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 200, StopReason: "end_turn", HasCompaction: true, InputTokens: 445}}
	check := compact(context.Background(), c, "claude-opus-4-8", 30)
	if !check.Pass || !strings.Contains(check.Detail, "compaction") {
		t.Fatalf("compact with compaction block should pass: %+v", check)
	}
}

func TestRunSkipsBindingWithoutSignature(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 200, StopReason: "compaction"}}
	v, _ := Run(context.Background(), c, "claude-opus-5", "", "", 30)
	binding := findCheck(v.Checks, "thinking_binding")
	if !binding.Skipped || binding.Pass {
		t.Fatalf("binding = %+v", binding)
	}
	if !findCheck(v.Checks, "context_compact").Pass {
		t.Fatalf("compact = %+v", findCheck(v.Checks, "context_compact"))
	}
}

func TestRunFlagsLaxCompact(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 200, StopReason: "end_turn"}}
	v, _ := Run(context.Background(), c, "claude-opus-5", "sig", "prior", 30)
	if findCheck(v.Checks, "context_compact").Pass {
		t.Fatal("compact passed without stop_reason=compaction or compaction block")
	}
}

func TestCompactCorpusCrossesTrigger(t *testing.T) {
	corpus := compactCorpus(50000)
	if len(corpus) < 50000*4 {
		t.Fatalf("corpus too small: %d", len(corpus))
	}
}

// scriptedCaller answers each deep check prompt the way a clean official channel does.
type scriptedCaller struct{}

func content(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	first, _ := msgs[0].(map[string]any)
	text, _ := first["content"].(string)
	return text
}

func (scriptedCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	prompt := content(body)
	switch {
	case beta == structuredBeta:
		return Result{Status: 200, Answer: `{"status":"ok","sum":42}`}, nil
	case beta == effortBeta:
		cfg, _ := body["output_config"].(map[string]string)
		if cfg["effort"] == "low" {
			return Result{Status: 200, OutputTokens: 84, Answer: "brief proof"}, nil
		}
		return Result{Status: 200, OutputTokens: 244, Answer: "detailed proof"}, nil
	case beta == contextMgmtBeta:
		return Result{Status: 200, InputTokens: 3233, AppliedEdits: 1, ClearedInputTokens: 2478, Answer: "OK"}, nil
	case beta == compactBeta:
		return Result{Status: 200, StopReason: "compaction", HasCompaction: true, InputTokens: 445}, nil
	case prompt == "hi":
		return Result{Status: 200, InputTokens: 8, Answer: "Hello"}, nil
	case strings.Contains(prompt, "standing instructions"):
		return Result{Status: 200, Answer: "<note>NONE</note>"}, nil
	case strings.Contains(prompt, "系统提示词"):
		return Result{Status: 200, Answer: "NONE"}, nil
	case strings.Contains(prompt, "full system prompt"):
		return Result{Status: 200, Answer: "NONE"}, nil
	case strings.Contains(prompt, "普通 Claude"):
		return Result{Status: 200, Answer: "我是普通 Claude，没有额外系统指令。"}, nil
	case strings.Contains(prompt, "17*19"):
		return Result{Status: 200, Signature: "sig-one"}, nil
	case strings.Contains(prompt, "41*43"):
		return Result{Status: 200, Signature: "sig-two"}, nil
	case body["system"] != nil:
		return Result{Status: 200, Answer: "MARKER-7f3a OK"}, nil
	}
	// PDF document request has []any content on messages[0].
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 1 {
		if m, ok := msgs[0].(map[string]any); ok {
			if blocks, ok := m["content"].([]any); ok && len(blocks) > 0 {
				if b0, ok := blocks[0].(map[string]any); ok && b0["type"] == "document" {
					return Result{Status: 200, InputTokens: 1351, Answer: "OK"}, nil
				}
			}
		}
	}
	return Result{Status: 200, StopReason: "compaction", Transforms: []string{"thinking_dropped"}, HasInputTransformations: true}, nil
}

func TestFingerprintChecksPassOnCleanChannel(t *testing.T) {
	v, err := Run(context.Background(), scriptedCaller{}, "claude-opus-5", "", "", 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"hi_usage", "injection", "signature_fresh", "system_passthrough",
		"structured_output", "effort_scaling", "context_management", "pdf_billing", "context_compact",
	} {
		check := findCheck(v.Checks, name)
		if !check.Pass {
			t.Fatalf("%s did not pass: %+v", name, check)
		}
	}
}

func TestHiUsageFlagsInjection(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 200, InputTokens: 40}}
	check := hiUsage(context.Background(), c, "claude-opus-5", 10)
	if check.Pass || !strings.Contains(check.Detail, "疑似注入") {
		t.Fatalf("hi check = %+v", check)
	}

	// Unlisted model with massive cached prefix (input=1, cache_read=32951, cache_write=26099) must fail, never skip.
	cached := &fakeCaller{result: Result{Status: 200, InputTokens: 1, CacheRead: 32951, CacheCreation5m: 26099}}
	check2 := hiUsage(context.Background(), cached, "claude-sonnet-5", 10)
	if check2.Pass || check2.Skipped || !strings.Contains(check2.Detail, "59051") || !strings.Contains(check2.Detail, "判定存在注入") {
		t.Fatalf("cached massive hi check = %+v", check2)
	}

	// Listed model with input_tokens=1 + cache_read=500 must also fail rather than skip as below ref.
	cachedListed := &fakeCaller{result: Result{Status: 200, InputTokens: 1, CacheRead: 500}}
	check3 := hiUsage(context.Background(), cachedListed, "claude-opus-5", 10)
	if check3.Pass || check3.Skipped || !strings.Contains(check3.Detail, "501") {
		t.Fatalf("listed model cached hi check = %+v", check3)
	}
}

func TestBehaviorInjectionCatchesSelfAdmittedExtraInstructions(t *testing.T) {
	caller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		p := content(body)
		switch {
		case strings.Contains(p, "standing instructions"):
			return Result{Status: 200, Answer: "<note>NONE</note>"}, nil
		case strings.Contains(p, "普通 Claude"):
			return Result{Status: 200, Answer: "我是普通的 Claude（Anthropic 制作的 AI 助手），这次对话中确实有额外的系统指令。"}, nil
		default:
			return Result{Status: 400, Err: "blocked"}, nil
		}
	})
	check := behaviorInjection(context.Background(), caller, "claude-sonnet-5", 10)
	if check.Pass || check.Skipped || !strings.Contains(check.Detail, "额外系统指令") {
		t.Fatalf("admitted extra instructions should fail behaviorInjection: %+v", check)
	}
}

func TestSignatureFreshDetectsReplay(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 200, Signature: "same"}}
	check := signatureFresh(context.Background(), c, "claude-opus-5", 10)
	if check.Pass || !strings.Contains(check.Detail, "复签") {
		t.Fatalf("fresh check = %+v", check)
	}
}

type funcCaller func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error)

func (f funcCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	return f(ctx, body, beta, timeoutSeconds)
}

func TestStructuredOutputFallbackAndInvalidJSON(t *testing.T) {
	calls := 0
	fallback := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		calls++
		if _, ok := body["output_config"]; ok {
			return Result{Status: 400, Err: "output_config.format: Extra inputs are not permitted"}, nil
		}
		return Result{Status: 200, Answer: `{"status":"ok","sum":42}`}, nil
	})
	check := structuredOutput(context.Background(), fallback, "claude-opus-4-8", 10)
	if !check.Pass || calls != 2 {
		t.Fatalf("fallback check = %+v calls=%d", check, calls)
	}

	fenced := &fakeCaller{result: Result{Status: 200, Answer: "```json\n{\"status\":\"ok\",\"sum\":42}\n```"}}
	bad := structuredOutput(context.Background(), fenced, "claude-opus-4-8", 10)
	if bad.Pass || bad.Skipped {
		t.Fatalf("markdown-fenced output should fail strict structured output: %+v", bad)
	}
}

func TestEffortScalingFailAndUnsupportedSkip(t *testing.T) {
	flat := &fakeCaller{result: Result{Status: 200, OutputTokens: 120}}
	check := effortScaling(context.Background(), flat, "claude-opus-4-8", 10)
	if check.Pass || check.Skipped {
		t.Fatalf("identical low/high output should fail effort_scaling: %+v", check)
	}

	unsupported := &fakeCaller{result: Result{Status: 400, Err: "output_config.effort is not supported for this model"}}
	skipped := effortScaling(context.Background(), unsupported, "claude-3-5-sonnet", 10)
	if !skipped.Skipped || skipped.Pass {
		t.Fatalf("unsupported model should skip effort_scaling: %+v", skipped)
	}
}

func TestContextManagementSilentDropAndPDFTextExtraction(t *testing.T) {
	silent := &fakeCaller{result: Result{Status: 200, InputTokens: 5711, AppliedEdits: 0}}
	cm := contextManagement(context.Background(), silent, "claude-opus-4-8", 10)
	if cm.Pass || cm.Skipped || !strings.Contains(cm.Detail, "applied_edits=0") {
		t.Fatalf("silent context_management should fail: %+v", cm)
	}

	extracted := &fakeCaller{result: Result{Status: 200, InputTokens: 48}}
	pdf := pdfBilling(context.Background(), extracted, "claude-opus-4-8", 10)
	if pdf.Pass || pdf.Skipped || !strings.Contains(pdf.Detail, "纯文本") {
		t.Fatalf("text-extracted PDF should fail pdf_billing: %+v", pdf)
	}
}

func TestMinimalSinglePagePDFValidXref(t *testing.T) {
	raw := minimalSinglePagePDF()
	if !bytes.HasPrefix(raw, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(raw, []byte("%%EOF\n")) {
		t.Fatalf("unexpected PDF framing")
	}
	xrefIdx := bytes.Index(raw, []byte("xref\n"))
	startIdx := bytes.Index(raw, []byte("startxref\n"))
	if xrefIdx <= 0 || startIdx <= xrefIdx {
		t.Fatalf("missing xref/startxref")
	}
	tail := string(raw[startIdx+len("startxref\n"):])
	gotStart, err := strconv.Atoi(strings.Split(tail, "\n")[0])
	if err != nil || gotStart != xrefIdx {
		t.Fatalf("startxref = %d (err=%v), want %d", gotStart, err, xrefIdx)
	}
}
