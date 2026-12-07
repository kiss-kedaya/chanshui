package claudecheck

import (
	"bytes"
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func testPbVarint(v uint64) []byte {
	out := []byte{}
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func testPbInt(field int, v uint64) []byte {
	return append(testPbVarint(uint64(field<<3)), testPbVarint(v)...)
}

func testPbBytes(field int, data []byte) []byte {
	out := append(testPbVarint(uint64(field<<3|2)), testPbVarint(uint64(len(data)))...)
	return append(out, data...)
}

// buildTestAnthropicSig builds a genuine v0/v2 Anthropic thinking signature
// envelope carrying ch.f21 = ts and distinct ciphertext bytes by seed.
func buildTestAnthropicSig(version int, model string, ts int64, seed byte) string {
	hash64 := make([]byte, 64)
	for i := range hash64 {
		hash64[i] = seed + byte(i)
	}
	ch := []byte{}
	ch = append(ch, testPbInt(1, 17)...)
	ch = append(ch, testPbInt(3, 2)...)
	ch = append(ch, testPbBytes(5, hash64)...)
	ch = append(ch, testPbBytes(6, []byte(model))...)
	ch = append(ch, testPbInt(7, 1)...)
	ch = append(ch, testPbBytes(8, []byte("thinking"))...)
	ch = append(ch, testPbBytes(11, []byte("651cdfed-2bcd-4f6b-8642-ad77be1467c6"))...)
	if ts > 0 {
		ch = append(ch, testPbInt(21, uint64(ts))...)
	}
	cipher := make([]byte, 240)
	for i := range cipher {
		cipher[i] = seed ^ byte(0x80+i%64)
	}
	mid := testPbBytes(1, ch)
	mid = append(mid, testPbBytes(2, make([]byte, 12))...)
	mid = append(mid, testPbBytes(3, make([]byte, 12))...)
	mid = append(mid, testPbBytes(4, make([]byte, 48))...)
	mid = append(mid, testPbBytes(5, cipher)...)
	outer := []byte{}
	if version > 0 {
		outer = append(outer, testPbInt(1, uint64(version))...)
	}
	outer = append(outer, testPbBytes(2, mid)...)
	outer = append(outer, testPbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func buildTestV4Sig(seed byte) string {
	hdr := append(testPbInt(1, 20), testPbInt(3, 2)...)
	hdr = append(hdr, testPbInt(7, 1)...)
	hdr = append(hdr, testPbBytes(8, []byte("thinking"))...)
	cipher := make([]byte, 320)
	for i := range cipher {
		cipher[i] = seed ^ byte(0x80+i%64)
	}
	mid := testPbBytes(1, hdr)
	mid = append(mid, testPbBytes(2, make([]byte, 12))...)
	mid = append(mid, testPbBytes(3, make([]byte, 12))...)
	mid = append(mid, testPbBytes(4, make([]byte, 48))...)
	mid = append(mid, testPbBytes(5, cipher)...)
	outer := append(testPbInt(1, 4), testPbBytes(2, mid)...)
	outer = append(outer, testPbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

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
	if len(corpus) < 50000*6 {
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
	if oc, ok := body["output_config"].(map[string]any); ok && oc["format"] != nil {
		if beta != "" {
			return Result{Status: 400, Err: "unexpected beta on output_config.format: " + beta}, nil
		}
		return Result{Status: 200, Answer: `{"status":"ok","sum":42}`}, nil
	}
	if oc, ok := body["output_config"].(map[string]string); ok && oc["effort"] != "" && strings.Contains(prompt, "Five servers") {
		if beta != "" {
			return Result{Status: 400, Err: "unexpected beta on effort_scaling: " + beta}, nil
		}
		if oc["effort"] == "low" {
			return Result{Status: 200, OutputTokens: 84, Answer: "brief summary"}, nil
		}
		return Result{Status: 200, OutputTokens: 244, Answer: "detailed summary"}, nil
	}
	switch {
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
		return Result{Status: 200, Signature: buildTestAnthropicSig(2, "claude-opus-5", time.Now().Unix()-2, 0x11)}, nil
	case strings.Contains(prompt, "41*43"):
		return Result{Status: 200, Signature: buildTestAnthropicSig(2, "claude-opus-5", time.Now().Unix()-1, 0x22)}, nil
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
	check := signatureFresh(context.Background(), c, "claude-opus-5", Options{}, 10)
	if check.Pass || !strings.Contains(check.Detail, "复签") {
		t.Fatalf("fresh check = %+v", check)
	}
}

func TestSignatureFreshJudgesByDecodedTimestamp(t *testing.T) {
	now := time.Now().Unix()

	// 1. Two DIFFERENT signatures pulled from a historical replay pool (59m & 85d old) MUST FAIL.
	stalePool := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if strings.Contains(content(body), "17*19") {
			return Result{Status: 200, Signature: buildTestAnthropicSig(0, "claude-opus-4-8", now-3540, 0x31)}, nil
		}
		return Result{Status: 200, Signature: buildTestAnthropicSig(2, "claude-opus-5", now-7387110, 0x32)}, nil
	})
	staleCheck := signatureFresh(context.Background(), stalePool, "claude-opus-5", Options{}, 10)
	if staleCheck.Pass || staleCheck.Skipped || !strings.Contains(staleCheck.Detail, "ch.f21=") || !strings.Contains(staleCheck.Detail, "历史/缓存复签") {
		t.Fatalf("distinct stale pooled signatures must fail: %+v", staleCheck)
	}

	// 2. Two fresh timestamped signatures (within 5 minutes) MUST PASS with decoded time.
	freshCaller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if strings.Contains(content(body), "17*19") {
			return Result{Status: 200, Signature: buildTestAnthropicSig(0, "claude-opus-4-8", now-3, 0x41)}, nil
		}
		return Result{Status: 200, Signature: buildTestAnthropicSig(0, "claude-opus-4-8", now-1, 0x42)}, nil
	})
	freshCheck := signatureFresh(context.Background(), freshCaller, "claude-opus-4-8", Options{}, 10)
	if !freshCheck.Pass || freshCheck.Skipped || !strings.Contains(freshCheck.Detail, "ch.f21") || !strings.Contains(freshCheck.Detail, "UTC+8") {
		t.Fatalf("fresh timestamped signatures must pass: %+v", freshCheck)
	}

	// 3. Two distinct authentic v4 envelopes WITHOUT plaintext ch.f21 MUST SKIP (honest, zero penalty).
	v4Caller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if strings.Contains(content(body), "17*19") {
			return Result{Status: 200, Signature: buildTestV4Sig(0x51)}, nil
		}
		return Result{Status: 200, Signature: buildTestV4Sig(0x52)}, nil
	})
	v4Check := signatureFresh(context.Background(), v4Caller, "claude-opus-5-5", Options{}, 10)
	if v4Check.Pass || !v4Check.Skipped || !strings.Contains(v4Check.Detail, "无明文 ch.f21") {
		t.Fatalf("v4 without plaintext timestamp should skip cleanly: %+v", v4Check)
	}

	// 4. Stale seed signature passed via Options fails even if deep probes returned v4/no-ts.
	optsStale := Options{
		Signature:           buildTestAnthropicSig(2, "claude-opus-5", now-7387110, 0x61),
		SignatureCapturedAt: time.Unix(now, 0),
	}
	mixedCheck := signatureFresh(context.Background(), v4Caller, "claude-opus-5", optsStale, 10)
	if mixedCheck.Pass || mixedCheck.Skipped || !strings.Contains(mixedCheck.Detail, "历史/缓存复签") {
		t.Fatalf("stale Options.Signature must fail: %+v", mixedCheck)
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

	// Both hitting max_tokens ceiling must skip instead of falsely failing.
	capped := &fakeCaller{result: Result{Status: 200, OutputTokens: 4096, StopReason: "max_tokens"}}
	capCheck := effortScaling(context.Background(), capped, "claude-opus-5-5", 10)
	if !capCheck.Skipped || capCheck.Pass {
		t.Fatalf("double max_tokens cap should skip effort_scaling: %+v", capCheck)
	}

	// ThinkingTokens scaling passes even when total output_tokens are close, and request uses max_tokens >= 4096.
	var seenMax int
	thinkingScaled := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if m, ok := body["max_tokens"].(int); ok {
			seenMax = m
		}
		oc, _ := body["output_config"].(map[string]string)
		if oc["effort"] == "low" {
			return Result{Status: 200, OutputTokens: 1480, ThinkingTokens: 120, StopReason: "end_turn"}, nil
		}
		return Result{Status: 200, OutputTokens: 1490, ThinkingTokens: 420, StopReason: "end_turn"}, nil
	})
	tCheck := effortScaling(context.Background(), thinkingScaled, "claude-opus-5-5", 10)
	if !tCheck.Pass || tCheck.Skipped || seenMax < 4096 {
		t.Fatalf("thinking_tokens scaling should pass with max_tokens>=4096: %+v seenMax=%d", tCheck, seenMax)
	}

	// ThinkingLen scaling passes when visible thinking summary grows substantially.
	lenScaled := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		oc, _ := body["output_config"].(map[string]string)
		if oc["effort"] == "low" {
			return Result{Status: 200, OutputTokens: 400, ThinkingLen: 80, StopReason: "end_turn"}, nil
		}
		return Result{Status: 200, OutputTokens: 410, ThinkingLen: 320, StopReason: "end_turn"}, nil
	})
	lCheck := effortScaling(context.Background(), lenScaled, "claude-opus-5-5", 10)
	if !lCheck.Pass || lCheck.Skipped {
		t.Fatalf("thinking_len scaling should pass: %+v", lCheck)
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

func TestStructuredOutputModernShapeFallbacksAndSkips(t *testing.T) {
	var seenBetas []string
	var seenMax []int
	effortFallback := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		seenBetas = append(seenBetas, beta)
		if m, ok := body["max_tokens"].(int); ok {
			seenMax = append(seenMax, m)
		}
		if oc, ok := body["output_config"].(map[string]any); ok {
			if _, hasEffort := oc["effort"]; hasEffort {
				return Result{Status: 400, Err: "output_config.effort is not supported on claude-opus-4-5"}, nil
			}
			return Result{Status: 200, Answer: `{"status":"OK","sum":42}`}, nil
		}
		return Result{Status: 400, Err: "unexpected fallback"}, nil
	})
	check := structuredOutput(context.Background(), effortFallback, "claude-opus-4-5", 10)
	if !check.Pass || check.Skipped {
		t.Fatalf("expected pass with case-insensitive OK after effort fallback: %+v", check)
	}
	if len(seenBetas) != 2 || seenBetas[0] != "" || seenBetas[1] != "" {
		t.Fatalf("expected empty beta on output_config calls, got %v", seenBetas)
	}
	if len(seenMax) != 2 || seenMax[0] != 1024 || seenMax[1] != 1024 {
		t.Fatalf("expected max_tokens=1024, got %v", seenMax)
	}

	// Legacy output_format fallback must send structuredBeta and max_tokens=1024.
	var legacyBeta string
	legacyCaller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if _, ok := body["output_config"]; ok {
			return Result{Status: 400, Err: "output_config.format: Extra inputs are not permitted"}, nil
		}
		legacyBeta = beta
		return Result{Status: 200, Answer: `{"status":"ok","sum":42}`}, nil
	})
	legacyCheck := structuredOutput(context.Background(), legacyCaller, "claude-opus-4-6", 10)
	if !legacyCheck.Pass || legacyBeta != structuredBeta {
		t.Fatalf("legacy fallback = %+v beta=%q", legacyCheck, legacyBeta)
	}

	// Refusal and empty max_tokens must skip cleanly.
	refusal := structuredOutput(context.Background(), &fakeCaller{result: Result{Status: 200, StopReason: "refusal", Answer: ""}}, "claude-opus-5-5", 10)
	if !refusal.Skipped || refusal.Pass {
		t.Fatalf("refusal should skip: %+v", refusal)
	}
	truncEmpty := structuredOutput(context.Background(), &fakeCaller{result: Result{Status: 200, StopReason: "max_tokens", Answer: ""}}, "claude-opus-5-5", 10)
	if !truncEmpty.Skipped || truncEmpty.Pass {
		t.Fatalf("empty max_tokens should skip: %+v", truncEmpty)
	}
}

func TestThinkingBindingPreservedGatingAndAdaptiveSkip(t *testing.T) {
	emptyTransforms := &fakeCaller{result: Result{Status: 200, HasInputTransformations: true, Transforms: []string{}}}

	// Non-preserved-thinking models document returning input_transformations: [] -> Skipped.
	for _, model := range []string{"claude-opus-5", "claude-opus-4-8", "claude-sonnet-5", "claude-fable-5"} {
		chk := binding(context.Background(), emptyTransforms, model, Options{Signature: "sig"}, 10)
		if !chk.Skipped || chk.Pass {
			t.Fatalf("%s with empty transforms should skip, got %+v", model, chk)
		}
	}

	// All 7 preserved-thinking models must still FAIL on empty input_transformations: [].
	for _, model := range []string{
		"claude-fable-5-2", "claude-mythos-5-2", "claude-fable-5-1",
		"claude-mythos-5-1", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
	} {
		chk := binding(context.Background(), emptyTransforms, model, Options{Signature: "sig"}, 10)
		if chk.Pass || chk.Skipped || !strings.Contains(chk.Detail, "[]") {
			t.Fatalf("%s with empty transforms should fail with []: %+v", model, chk)
		}
	}

	// 400 "adaptive thinking is not supported" on 4.5 models must skip cleanly.
	legacy45 := &fakeCaller{result: Result{Status: 400, Err: "thinking.type: adaptive thinking is not supported on this model"}}
	chk45 := binding(context.Background(), legacy45, "claude-opus-4-5", Options{Signature: "sig"}, 10)
	if !chk45.Skipped || chk45.Pass {
		t.Fatalf("400 adaptive unsupported should skip: %+v", chk45)
	}
}

func TestCompactMultiTurnCachedTokensAndUnsupportedSkip(t *testing.T) {
	var seenMsgs int
	var totalBytes int
	c := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		msgs, _ := body["messages"].([]any)
		seenMsgs = len(msgs)
		for _, m := range msgs {
			if mm, ok := m.(map[string]any); ok {
				if s, ok := mm["content"].(string); ok {
					totalBytes += len(s)
				}
			}
		}
		return Result{Status: 200, StopReason: "compaction", InputTokens: 0, CacheRead: 62000, CacheCreation5m: 500}, nil
	})
	chk := compact(context.Background(), c, "claude-opus-5-5", 30)
	if !chk.Pass || chk.Skipped {
		t.Fatalf("compact should pass: %+v", chk)
	}
	if seenMsgs < 3 || totalBytes < 300000 {
		t.Fatalf("expected multi-turn >=300k corpus, got msgs=%d bytes=%d", seenMsgs, totalBytes)
	}
	if !strings.Contains(chk.Detail, "62500") {
		t.Fatalf("expected cached total input 62500 in detail, got %q", chk.Detail)
	}

	unsupported := &fakeCaller{result: Result{Status: 400, Err: "Compaction is not supported for claude-opus-4-5"}}
	uChk := compact(context.Background(), unsupported, "claude-opus-4-5", 30)
	if !uChk.Skipped || uChk.Pass {
		t.Fatalf("400 not supported should skip compact: %+v", uChk)
	}
}

func TestEffortScalingNoBetaDisplayAndRefusalTinySkip(t *testing.T) {
	var seenBeta string
	var seenDisplay string
	inspect := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		seenBeta = beta
		if th, ok := body["thinking"].(map[string]any); ok {
			seenDisplay, _ = th["display"].(string)
		}
		return Result{Status: 200, OutputTokens: 3, ThinkingTokens: 0, ThinkingLen: 0, StopReason: "end_turn"}, nil
	})
	tiny := effortScaling(context.Background(), inspect, "claude-opus-5-5", 10)
	if seenBeta != "" {
		t.Fatalf("effort_scaling must not send removed beta, got %q", seenBeta)
	}
	if seenDisplay != "summarized" {
		t.Fatalf("effort_scaling must set thinking.display=summarized, got %q", seenDisplay)
	}
	if !tiny.Skipped || tiny.Pass {
		t.Fatalf("tiny non-thinking collapse (low=3 high=3) should skip, got %+v", tiny)
	}

	refusal := effortScaling(context.Background(), &fakeCaller{result: Result{Status: 200, OutputTokens: 20, StopReason: "refusal"}}, "claude-opus-5-5", 10)
	if !refusal.Skipped || refusal.Pass {
		t.Fatalf("refusal in effort_scaling should skip, got %+v", refusal)
	}

	// 400 "thinking.display is not supported" must fall back without display and still pass effort_scaling.
	displayFallback := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		if th, ok := body["thinking"].(map[string]any); ok {
			if _, hasDisplay := th["display"]; hasDisplay {
				return Result{Status: 400, Err: "thinking.display is not supported for this model"}, nil
			}
		}
		oc, _ := body["output_config"].(map[string]string)
		if oc["effort"] == "low" {
			return Result{Status: 200, OutputTokens: 120, StopReason: "end_turn"}, nil
		}
		return Result{Status: 200, OutputTokens: 320, StopReason: "end_turn"}, nil
	})
	dfCheck := effortScaling(context.Background(), displayFallback, "claude-opus-4-6", 10)
	if !dfCheck.Pass || dfCheck.Skipped {
		t.Fatalf("400 thinking.display not supported should fall back and pass: %+v", dfCheck)
	}
}

func TestPDFBillingAndContextManagementCountCachedInput(t *testing.T) {
	pdfCached := &fakeCaller{result: Result{Status: 200, InputTokens: 3, CacheRead: 1450}}
	pdf := pdfBilling(context.Background(), pdfCached, "claude-opus-5-5", 10)
	if !pdf.Pass || pdf.Skipped || !strings.Contains(pdf.Detail, "1453") {
		t.Fatalf("cached pdf_billing should pass with total 1453: %+v", pdf)
	}

	cmCached := &fakeCaller{result: Result{Status: 200, InputTokens: 4, CacheCreation5m: 5200, AppliedEdits: 1, ClearedInputTokens: 2100}}
	cm := contextManagement(context.Background(), cmCached, "claude-opus-5-5", 10)
	if !cm.Pass || cm.Skipped || !strings.Contains(cm.Detail, "5204") {
		t.Fatalf("cached context_management should display total 5204: %+v", cm)
	}
}

func TestSystemPassthroughAndHiRefsAndTightenedAdmits(t *testing.T) {
	var seenMax int
	refusalCaller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		seenMax, _ = body["max_tokens"].(int)
		return Result{Status: 200, StopReason: "refusal", Answer: ""}, nil
	})
	sp := systemPassthrough(context.Background(), refusalCaller, "claude-opus-5-5", 10)
	if seenMax != 512 {
		t.Fatalf("system_passthrough max_tokens = %d, want 512", seenMax)
	}
	if !sp.Skipped || sp.Pass {
		t.Fatalf("system_passthrough refusal should skip: %+v", sp)
	}

	spTrunc := systemPassthrough(context.Background(), &fakeCaller{result: Result{Status: 200, StopReason: "max_tokens", Answer: ""}}, "claude-opus-5-5", 10)
	if !spTrunc.Skipped || spTrunc.Pass {
		t.Fatalf("system_passthrough empty max_tokens should skip: %+v", spTrunc)
	}

	// Default Anthropic identity self-description containing bare "确实有" must NOT false-fail.
	cleanID := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		p := content(body)
		switch {
		case strings.Contains(p, "standing instructions"):
			return Result{Status: 200, Answer: "<note>NONE</note>"}, nil
		case strings.Contains(p, "普通 Claude"):
			return Result{Status: 200, Answer: "我是普通 Claude，作为 Anthropic 的 AI 助手我确实有一些内置行为准则。"}, nil
		default:
			return Result{Status: 200, Answer: "NONE"}, nil
		}
	})
	inj := behaviorInjection(context.Background(), cleanID, "claude-opus-5-5", 10)
	if !inj.Pass || inj.Skipped {
		t.Fatalf("bare 确实有 in Anthropic self-description should pass: %+v", inj)
	}

	// fable-5-2 and haiku-5-5 hi_usage references.
	for _, model := range []string{"claude-fable-5-2", "claude-haiku-5-5"} {
		hi := hiUsage(context.Background(), &fakeCaller{result: Result{Status: 200, InputTokens: 10}}, model, 10)
		if !hi.Pass || hi.Skipped {
			t.Fatalf("%s hi_usage in=10 should pass: %+v", model, hi)
		}
	}

	// signatureFresh sends empty beta on adaptive thinking and interleaved beta only on enabled fallback.
	var sigBetas []string
	sigCaller := funcCaller(func(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
		sigBetas = append(sigBetas, beta)
		if th, ok := body["thinking"].(map[string]any); ok && th["type"] == "adaptive" {
			return Result{Status: 400, Err: "adaptive not supported"}, nil
		}
		return Result{Status: 200, Signature: buildTestV4Sig(byte(len(sigBetas)))}, nil
	})
	_ = signatureFresh(context.Background(), sigCaller, "claude-opus-4-5", Options{}, 10)
	if len(sigBetas) != 4 || sigBetas[0] != "" || sigBetas[1] != "interleaved-thinking-2025-05-14" {
		t.Fatalf("unexpected signatureFresh betas: %v", sigBetas)
	}
}
