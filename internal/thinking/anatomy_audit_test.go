package thinking

import (
	"context"
	"strings"
	"testing"
	"time"
)

type proberCaller struct {
	*fakeCaller
	checks []StrictnessCheck
}

func (p proberCaller) ProbeStrictness(ctx context.Context, model string) []StrictnessCheck {
	return p.checks
}

func TestAuditRecordsSignatureAnatomyAndStrictness(t *testing.T) {
	sig := buildSignature(time.Now().Unix(), []int{1, 3, 5, 6, 7, 8, 11, 14, 17, 19, 21, 22, 24, 27})
	first := Metrics{Status: 200, ThinkLen: 10, SigLen: len(sig), ThinkingText: "reasoning", Signature: sig}
	base := &fakeCaller{first: first, replay: func(req CallRequest) (Metrics, error) {
		if req.Replay != nil && req.Replay.Signature == sig {
			return Metrics{Status: 200, Answer: "I am Claude, made by Anthropic."}, nil
		}
		return Metrics{Status: 400, Err: "messages.1.content.0: Invalid \u0060signature\u0060 in \u0060thinking\u0060 block"}, nil
	}}
	checks := []StrictnessCheck{
		{Name: "missing_max_tokens", Status: 400, Pass: true},
		{Name: "system_role", Status: 200, Pass: false, Detail: "system role accepted"},
	}
	v, err := Check(context.Background(), proberCaller{fakeCaller: base, checks: checks}, "claude-sonnet-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SigClass != "真签(现生成)" || v.SigFresh == nil || !*v.SigFresh || v.SigFieldCount != 14 {
		t.Fatalf("anatomy not recorded: %+v", v)
	}
	if len(v.Strictness) != 2 || v.Strictness[1].Pass {
		t.Fatalf("strictness = %+v", v.Strictness)
	}
	if !strings.Contains(v.Reason, "签名结构 真签(现生成)") || !strings.Contains(v.Reason, "协议严格性 1/2（未拒绝：system_role）") {
		t.Fatalf("reason = %q", v.Reason)
	}
}

func TestEvidenceSuffixExcludesSkippedStrictness(t *testing.T) {
	// 2 passed + 15 skipped -> 2/2 with no 未拒绝.
	checks := []StrictnessCheck{
		{Name: "a", Pass: true},
		{Name: "b", Pass: true},
	}
	for i := 0; i < 15; i++ {
		checks = append(checks, StrictnessCheck{Name: "skip", Skipped: true})
	}
	got := (Verdict{Strictness: checks}).evidenceSuffix()
	if got != "协议严格性 2/2" {
		t.Fatalf("2 pass + 15 skip suffix = %q, want %q", got, "协议严格性 2/2")
	}

	// 2 passed + 1 failed + 14 skipped -> 2/3（未拒绝：bad_check）.
	checks[2] = StrictnessCheck{Name: "bad_check", Pass: false}
	got2 := (Verdict{Strictness: checks}).evidenceSuffix()
	if got2 != "协议严格性 2/3（未拒绝：bad_check）" {
		t.Fatalf("2 pass + 1 fail + 14 skip suffix = %q", got2)
	}

	// All skipped -> empty strictness suffix.
	allSkipped := []StrictnessCheck{{Name: "s1", Skipped: true}, {Name: "s2", Skipped: true}}
	if got3 := (Verdict{Strictness: allSkipped}).evidenceSuffix(); got3 != "" {
		t.Fatalf("all-skipped suffix = %q, want empty", got3)
	}
}

func TestTemperatureRejectionVariantsAndBedrockMarkers(t *testing.T) {
	for _, errMsg := range []string{
		"`temperature` is deprecated for this model.",
		"temperature is not supported on claude-opus-5-5",
		"This model does not support the temperature parameter.",
		"'claude-opus-5-5' does not support temperature.",
		"temperature is unsupported on claude-opus-5-5",
		"parameter `temperature` has been removed",
		"invalid temperature value for adaptive thinking",
	} {
		fc := &fakeCaller{
			first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(testValidSig), ThinkingText: "ok", Signature: testValidSig},
			replay: func(req CallRequest) (Metrics, error) {
				if req.Temperature != nil {
					return Metrics{Status: 400, Err: errMsg}, nil
				}
				if req.Replay != nil && req.Replay.Signature == testValidSig {
					return Metrics{Status: 200, Answer: "I am Claude."}, nil
				}
				return Metrics{Status: 400, Err: "Invalid `signature` in `thinking` block (request id: req_011Ch123)"}, nil
			},
		}
		v, err := Check(context.Background(), fc, "claude-opus-5-5")
		if err != nil {
			t.Fatal(err)
		}
		if !v.TemperatureRejected || v.TemperatureScore != 2 || v.Score != 12 {
			t.Fatalf("err=%q should pass temperature rejection: %+v", errMsg, v)
		}
		// Official Anthropic error containing "request id" must NOT trigger AwSB=true.
		if v.AwSB == nil || *v.AwSB {
			t.Fatalf("generic 'request id' must not be classified as Bedrock: AwSB=%v detail=%q", v.AwSB, v.AwSBDetail)
		}
	}

	for _, bedrockErr := range []string{
		"ValidationException: Invalid signature in thinking block",
		"Bedrock Runtime rejected malformed signature",
		"Invalid signature (x-amzn-requestid: abc-123)",
	} {
		if hit, _ := bedrockRejection(bedrockErr); !hit {
			t.Fatalf("expected Bedrock hit for %q", bedrockErr)
		}
	}
	if hit, _ := bedrockRejection("Invalid signature (request id: req_011ChmeJqZV3w4y9gWWi9wbW)"); hit {
		t.Fatalf("official Anthropic request id must not match bedrockRejection")
	}
}
