package tokenizer

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
)

type stubCaller struct {
	mu            sync.Mutex
	overhead      int
	drift         int
	counts        map[string]int
	err           error
	baselineCalls int
}

func (s *stubCaller) ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (ProbeReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return ProbeReply{Status: 500, Err: s.err.Error()}, s.err
	}
	// Strip wrapper to recover probe text.
	inner := strings.TrimPrefix(prompt, "Reply with OK.\n<<<\n")
	inner = strings.TrimSuffix(inner, "\n>>>")
	if inner == "" {
		s.baselineCalls++
		tok := s.overhead
		if s.baselineCalls > 1 && s.drift != 0 {
			tok += s.drift
		}
		return ProbeReply{InputTokens: tok, HasUsage: true, Status: 200}, nil
	}
	delta, ok := s.counts[inner]
	if !ok {
		return ProbeReply{InputTokens: s.overhead + 42, HasUsage: true, Status: 200}, nil
	}
	return ProbeReply{InputTokens: s.overhead + delta, HasUsage: true, Status: 200}, nil
}

func classTextCounts(b *Bank, classID string) map[string]int {
	out := map[string]int{}
	for _, cls := range b.Classes {
		if cls.ID != classID {
			continue
		}
		for j, pr := range b.Probes {
			out[pr.Text] = cls.Counts[j]
		}
	}
	return out
}

func TestLoadAndValidateBank(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatalf("LoadBank failed: %v", err)
	}
	if len(b.Classes) != 62 || len(b.Probes) != 72 {
		t.Fatalf("unexpected bank dimensions: classes=%d probes=%d", len(b.Classes), len(b.Probes))
	}
	if len(b.APIModels) < 5 {
		t.Fatalf("expected api_models populated, got %d", len(b.APIModels))
	}
}

func TestTokenizerIdentifiesOpenAIAndCatchesSpoof(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	// Genuine GPT-6 (o200k) behind a 512-token hidden system prompt must pass as consistent!
	callerO200k := &stubCaller{overhead: 512, counts: classTextCounts(b, "o200k")}
	vGPT := Run(context.Background(), callerO200k, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vGPT.Status != "consistent" || vGPT.TopClass != "o200k" || vGPT.Confidence < 0.95 {
		t.Fatalf("expected consistent o200k for gpt-6.3-astra, got %+v", vGPT)
	}
	if vGPT.Overhead != 512 {
		t.Fatalf("expected overhead=512, got %d", vGPT.Overhead)
	}

	// Spoofed Claude running DeepSeek-V3 tokenizer must be caught as inconsistent!
	callerDS := &stubCaller{overhead: 128, counts: classTextCounts(b, "deepseek-v3")}
	vFakeClaude := Run(context.Background(), callerDS, b, "claude-opus-5-5", Options{Concurrency: 4, MaxProbes: 12})
	if vFakeClaude.Status != "inconsistent" || vFakeClaude.TopClass != "deepseek-v3" || vFakeClaude.Confidence < 0.95 {
		t.Fatalf("expected inconsistent deepseek-v3 for spoofed claude-opus-5-5, got %+v", vFakeClaude)
	}

	// Genuine DeepSeek running deepseek-v3 tokenizer must pass as consistent!
	vDS := Run(context.Background(), callerDS, b, "deepseek-v4.1-flash-1214", Options{Concurrency: 4, MaxProbes: 12})
	if vDS.Status != "consistent" || vDS.TopClass != "deepseek-v3" {
		t.Fatalf("expected consistent deepseek-v3 for deepseek-v4.1-flash-1214, got %+v", vDS)
	}

	// Genuine Claude with unpublished proprietary tokenizer (deviating from all 62 classes)
	// must be classified as unlisted (unknown/related, never exact) & consistent with Anthropic!
	alienCounts := map[string]int{}
	for j, pr := range b.Probes {
		alienCounts[pr.Text] = 197 + (j*13)%47
	}
	callerClaude := &stubCaller{overhead: 25, counts: alienCounts}
	vRealClaude := Run(context.Background(), callerClaude, b, "claude-opus-5-5", Options{Concurrency: 4, MaxProbes: 12})
	if vRealClaude.Kind == "exact" || vRealClaude.Status != "consistent" || vRealClaude.UnknownProb < 0.9 {
		t.Fatalf("expected consistent unpublished tokenizer for genuine claude, got %+v", vRealClaude)
	}

	// Verify JS negative lookahead alias handling: deepseek-r1 matches deepseek-v3,
	// whereas deepseek-r1-distill-qwen-32b must NOT match deepseek-v3.
	if c := ExpectedClasses(b, "deepseek-r1"); c == nil || len(c.Expected) == 0 || c.Expected[0] != "deepseek-v3" {
		t.Fatalf("expected deepseek-r1 -> deepseek-v3, got %+v", c)
	}
	if c := ExpectedClasses(b, "deepseek-r1-distill-qwen-32b"); c != nil {
		for _, id := range c.Expected {
			if id == "deepseek-v3" {
				t.Fatalf("deepseek-r1-distill must not match deepseek-v3 via negative lookahead: %+v", c)
			}
		}
	}
}

func TestTokenizerBaselineDriftDowngradesInconsistentToUncertain(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	// If baseline drifts mid-run, even an apparent mismatch must downgrade to uncertain (zero FP!).
	drifting := &stubCaller{overhead: 100, drift: 45, counts: classTextCounts(b, "deepseek-v3")}
	v := Run(context.Background(), drifting, b, "claude-opus-5-5", Options{Concurrency: 4, MaxProbes: 12})
	if !v.BaselineDrift {
		t.Fatalf("expected BaselineDrift=true, got %+v", v)
	}
	if v.Status == "inconsistent" {
		t.Fatalf("baseline drift must prevent inconsistent status, got %+v", v)
	}
}

func TestTokenizerHandlesMissingUsageGracefully(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	noUsage := &stubCaller{err: nil}
	// Override by wrapping a custom caller returning HasUsage=false.
	v := Run(context.Background(), noUsageCaller{}, b, "gpt-6.3-astra", Options{Concurrency: 2, MaxProbes: 6})
	_ = noUsage
	if v.Status != "skipped" {
		t.Fatalf("expected skipped when usage missing, got %+v", v)
	}
	if math.IsNaN(v.Confidence) || math.IsInf(v.Confidence, 0) {
		t.Fatalf("invalid confidence: %v", v.Confidence)
	}
}

type noUsageCaller struct{}

func (noUsageCaller) ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (ProbeReply, error) {
	return ProbeReply{Status: 200, HasUsage: false}, nil
}

type splitOverheadCaller struct {
	baseOverhead  int
	probeOverhead int
	counts        map[string]int
}

func (s splitOverheadCaller) ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (ProbeReply, error) {
	inner := strings.TrimPrefix(prompt, "Reply with OK.\n<<<\n")
	inner = strings.TrimSuffix(inner, "\n>>>")
	if inner == "" {
		return ProbeReply{InputTokens: s.baseOverhead, HasUsage: true, Status: 200}, nil
	}
	return ProbeReply{InputTokens: s.probeOverhead + s.counts[inner], HasUsage: true, Status: 200}, nil
}

func TestTokenizerUniformPriorCollapseDoesNotFalseAlarm(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	o200k := classTextCounts(b, "o200k")

	// Direction 1: baselines hit 3469-token Codex prompt account while probes hit
	// 57-token account (identical start/end baselines -> negative delta & uniform prior).
	vNeg := Run(context.Background(), splitOverheadCaller{
		baseOverhead:  3469,
		probeOverhead: 57,
		counts:        o200k,
	}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vNeg.Status != "uncertain" {
		t.Fatalf("negative-delta uniform-prior collapse must be uncertain, got %+v", vNeg)
	}
	if !vNeg.BaselineDrift {
		t.Fatalf("expected BaselineDrift=true on impossible negative delta, got %+v", vNeg)
	}
	if strings.Contains(vNeg.Reason, "baichuan") || strings.Contains(vNeg.Reason, "百川") {
		t.Fatalf("collapsed unknown reason must not blame alphabetical class 0: %q", vNeg.Reason)
	}

	// Direction 2: baselines hit 57-token account while probes hit 3469-token account
	// (+3400 jump -> every class hits residualFloor -> exact uniform prior 0.8/62, unknown=0.20).
	vPos := Run(context.Background(), splitOverheadCaller{
		baseOverhead:  57,
		probeOverhead: 3469,
		counts:        o200k,
	}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vPos.Status != "uncertain" {
		t.Fatalf("positive-jump uniform-prior collapse must be uncertain, got %+v", vPos)
	}
	if vPos.Kind != "unknown" || vPos.UnknownProb >= 0.5 {
		t.Fatalf("expected collapsed unknown posterior (<0.5), got kind=%s unk=%.4f", vPos.Kind, vPos.UnknownProb)
	}
	if strings.Contains(vPos.Reason, "baichuan") || strings.Contains(vPos.Reason, "百川") {
		t.Fatalf("collapsed unknown reason must not blame alphabetical class 0: %q", vPos.Reason)
	}
}

type failingAfterCaller struct {
	mu           sync.Mutex
	overhead     int
	counts       map[string]int
	maxProbesOK  int
	nonBaseCalls int
}

func (f *failingAfterCaller) ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (ProbeReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	inner := strings.TrimPrefix(prompt, "Reply with OK.\n<<<\n")
	inner = strings.TrimSuffix(inner, "\n>>>")
	if inner == "" {
		return ProbeReply{InputTokens: f.overhead, HasUsage: true, Status: 200}, nil
	}
	f.nonBaseCalls++
	if f.nonBaseCalls > f.maxProbesOK {
		return ProbeReply{Status: 503, Err: "HTTP 503"}, context.DeadlineExceeded
	}
	return ProbeReply{InputTokens: f.overhead + f.counts[inner], HasUsage: true, Status: 200}, nil
}

func TestTokenizerThinAbortedSampleDoesNotFalseAlarm(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	// Only 2 probes succeed with mismatched counts before 503 aborts probing:
	// must downgrade to uncertain instead of firing inconsistent on < DefaultMinProbes.
	vThinMismatch := Run(context.Background(), &failingAfterCaller{
		overhead:    14,
		counts:      classTextCounts(b, "deepseek-v3"),
		maxProbesOK: 2,
	}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vThinMismatch.Answered != 2 || vThinMismatch.Status != "uncertain" {
		t.Fatalf("2-probe aborted mismatch must be uncertain, got answered=%d status=%s reason=%q", vThinMismatch.Answered, vThinMismatch.Status, vThinMismatch.Reason)
	}
	if !strings.Contains(vThinMismatch.Reason, "不足 4 题") {
		t.Fatalf("expected thin-sample note in reason, got %q", vThinMismatch.Reason)
	}

	// Genuine 2-probe o200k match that still exceeds 0.90 posterior remains consistent.
	vThinMatch := Run(context.Background(), &failingAfterCaller{
		overhead:    14,
		counts:      classTextCounts(b, "o200k"),
		maxProbesOK: 2,
	}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vThinMatch.Status == "inconsistent" {
		t.Fatalf("genuine 2-probe o200k match must never be inconsistent, got %+v", vThinMatch)
	}
}

func TestTokenizerUnknownAndRelatedMismatchReasons(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Alien/proprietary counts returned for GPT (expects o200k): must remain
	// inconsistent with high UnknownProb, and reason must NOT falsely claim
	// "实测命中 <arbitrary TopClass>".
	alienCounts := map[string]int{}
	for j, pr := range b.Probes {
		alienCounts[pr.Text] = 197 + (j*13)%47
	}
	vAlienGPT := Run(context.Background(), &stubCaller{overhead: 14, counts: alienCounts}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vAlienGPT.Status != "inconsistent" || vAlienGPT.Kind != "unknown" || vAlienGPT.UnknownProb < 0.9 {
		t.Fatalf("expected inconsistent unknown for alien GPT usage, got %+v", vAlienGPT)
	}
	if strings.Contains(vAlienGPT.Reason, "实测命中") || !strings.Contains(vAlienGPT.Reason, "未命中 62 类开源分词器") {
		t.Fatalf("unknown mismatch reason must not claim matching a bank class: %q", vAlienGPT.Reason)
	}

	// 2. Local heuristic utf8/3 estimator (resembles rwkv-world as related/exact):
	// must still be caught as inconsistent for GPT (expects o200k).
	heurCounts := map[string]int{}
	for _, pr := range b.Probes {
		heurCounts[pr.Text] = len(pr.Text) / 3
	}
	vHeurGPT := Run(context.Background(), &stubCaller{overhead: 4219, counts: heurCounts}, b, "gpt-6.2-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vHeurGPT.Status != "inconsistent" {
		t.Fatalf("local heuristic estimator for GPT must still be caught as inconsistent, got %+v", vHeurGPT)
	}

	// 3. Exact cross-tokenizer spoof (GPT running deepseek-v3): must remain
	// inconsistent exact match naming deepseek-v3.
	vSpoofGPT := Run(context.Background(), &stubCaller{overhead: 14, counts: classTextCounts(b, "deepseek-v3")}, b, "gpt-6.3-astra", Options{Concurrency: 4, MaxProbes: 12})
	if vSpoofGPT.Status != "inconsistent" || vSpoofGPT.Kind != "exact" || vSpoofGPT.TopClass != "deepseek-v3" {
		t.Fatalf("expected inconsistent exact deepseek-v3 for spoofed GPT, got %+v", vSpoofGPT)
	}
	if !strings.Contains(vSpoofGPT.Reason, "实测命中") || !strings.Contains(vSpoofGPT.Reason, "deepseek-v3") {
		t.Fatalf("exact mismatch reason should cite matched class: %q", vSpoofGPT.Reason)
	}
}
