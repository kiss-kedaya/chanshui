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
