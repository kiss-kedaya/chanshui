package thinking

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func validV4Signature(role string) string {
	if role == "" {
		role = "thinking"
	}
	header := append(pbInt(1, 20), pbInt(3, 2)...)
	header = append(header, pbInt(7, 1)...)
	header = append(header, pbBytes(8, []byte(role))...)
	cipher := make([]byte, 320)
	for i := range cipher {
		cipher[i] = byte(0x80 + (i*31)%113)
	}
	payload := pbBytes(1, header)
	payload = append(payload, pbBytes(2, make([]byte, 12))...)
	payload = append(payload, pbBytes(3, make([]byte, 12))...)
	payload = append(payload, pbBytes(4, make([]byte, 48))...)
	payload = append(payload, pbBytes(5, cipher)...)
	outer := append(pbInt(1, 4), pbBytes(2, payload)...)
	outer = append(outer, pbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

var testValidSig = validV4Signature("thinking")

// fakeCaller returns one first-turn metric and lets the test decide how replay
// and temperature requests behave.
type fakeCaller struct {
	first    Metrics
	firstErr error
	replay   func(CallRequest) (Metrics, error)
	calls    []CallRequest
}

func (f *fakeCaller) CallMessages(ctx context.Context, req CallRequest) (Metrics, error) {
	f.calls = append(f.calls, req)
	if (req.Replay != nil || req.Temperature != nil) && f.replay != nil {
		return f.replay(req)
	}
	if f.firstErr != nil {
		return Metrics{}, f.firstErr
	}
	return f.first, nil
}

func validReplay(req CallRequest) (Metrics, error) {
	if req.Temperature != nil {
		return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
	}
	if req.Replay != nil {
		if req.Replay.Signature == testValidSig {
			return Metrics{Status: 200, Answer: "I'm Claude, an AI assistant made by Anthropic."}, nil
		}
		return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
	}
	return Metrics{}, nil
}

func TestCheckScoresSignatureAndTamper(t *testing.T) {
	base := Metrics{Status: 200, ThinkLen: 812, SigLen: len(testValidSig), ThinkingText: "最小正整数 is 221.", Signature: testValidSig}
	cases := []struct {
		name       string
		model      string
		first      Metrics
		replay     func(CallRequest) (Metrics, error)
		wantPass   bool
		wantScore  int
		wantMax    int
		wantReason string
		wantCalls  int
	}{
		{
			name: "full sonnet", model: "claude-sonnet-4-5", first: base, replay: validReplay,
			wantPass: true, wantScore: 10, wantMax: 10, wantReason: "篡改拒绝", wantCalls: 3,
		},
		{
			name: "signature only", model: "claude-sonnet-4-5",
			first:  Metrics{Status: 200, SigLen: len(testValidSig), Signature: testValidSig},
			replay: validReplay, wantPass: false, wantScore: 5, wantMax: 10, wantReason: "摘要 0/5", wantCalls: 3,
		},
		{
			name: "no signature", model: "claude-sonnet-4-5", first: Metrics{Status: 200},
			wantPass: false, wantScore: 0, wantMax: 10, wantReason: "没有思维摘要，也没有签名", wantCalls: 1,
		},
		{
			name: "tamper accepted", model: "claude-sonnet-4-5", first: base,
			replay: func(req CallRequest) (Metrics, error) {
				if req.Temperature != nil {
					return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
				}
				return Metrics{Status: 200, Answer: "I'm Claude."}, nil
			},
			wantPass: false, wantScore: 8, wantMax: 10, wantReason: "篡改签名仍被接受", wantCalls: 3,
		},
		{
			name: "original replay fails", model: "claude-sonnet-4-5", first: base,
			replay: func(req CallRequest) (Metrics, error) {
				return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
			},
			wantPass: false, wantScore: 7, wantMax: 10, wantReason: "原始签名续轮失败", wantCalls: 3,
		},
		{
			name: "opus full with temperature", model: "claude-opus-5-5", first: base, replay: validReplay,
			wantPass: true, wantScore: 12, wantMax: 12, wantReason: "temperature 2/2", wantCalls: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeCaller{first: tc.first, replay: tc.replay}
			v, err := Check(context.Background(), fc, tc.model)
			if err != nil {
				t.Fatalf("Check error: %v", err)
			}
			if v.Pass != tc.wantPass || v.Score != tc.wantScore || v.MaxScore != tc.wantMax {
				t.Fatalf("pass=%v score=%d max=%d want pass=%v score=%d max=%d (%+v)", v.Pass, v.Score, v.MaxScore, tc.wantPass, tc.wantScore, tc.wantMax, v)
			}
			if !strings.Contains(v.Reason, tc.wantReason) {
				t.Fatalf("Reason = %q, want contains %q", v.Reason, tc.wantReason)
			}
			if len(fc.calls) != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", len(fc.calls), tc.wantCalls)
			}
		})
	}
}

func TestCheckReplayKeepsAdaptiveThinkingAndTamperFlag(t *testing.T) {
	fc := &fakeCaller{
		first:  Metrics{Status: 200, ThinkLen: 10, SigLen: len(testValidSig), ThinkingText: "reasoning", Signature: testValidSig},
		replay: validReplay,
	}
	if _, err := Check(context.Background(), fc, "claude-sonnet-4-5"); err != nil {
		t.Fatal(err)
	}
	var replays []CallRequest
	for _, req := range fc.calls {
		if req.Replay != nil {
			replays = append(replays, req)
		}
	}
	if len(replays) != 2 {
		t.Fatalf("replays = %d, want 2", len(replays))
	}
	for _, req := range replays {
		if !req.StopOnInvalidSignature || req.MaxTokens != 2048 {
			t.Fatalf("replay shape missing: %+v", req)
		}
	}
}

func TestCheckCallShape(t *testing.T) {
	fc := &fakeCaller{first: Metrics{Status: 200, ThinkLen: 10, SigLen: 0}}
	_, err := Check(context.Background(), fc, "claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("Check error: %v", err)
	}
	if len(fc.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fc.calls))
	}
	req := fc.calls[0]
	if req.Model != "claude-sonnet-4-5" || req.MaxTokens != 4096 {
		t.Errorf("Model/MaxTokens = %q/%d", req.Model, req.MaxTokens)
	}
	if req.Thinking == nil || req.Thinking.Type != "adaptive" || req.Thinking.Display != "summarized" {
		t.Errorf("Thinking = %+v", req.Thinking)
	}
	if len(req.Messages) != 1 || !strings.Contains(req.Messages[0].Content, "最小正整数") {
		t.Errorf("Messages = %+v", req.Messages)
	}
}

func TestCheckCallerError(t *testing.T) {
	fc := &fakeCaller{firstErr: context.DeadlineExceeded}
	if _, err := Check(context.Background(), fc, "claude-sonnet-4-5"); err == nil {
		t.Fatal("expected error to propagate from caller")
	}
}

func protoSignature(model string) string {
	header := []byte{0x42, 0x08}
	header = append(header, "thinking"...)
	if model != "" {
		header = append(header, 0x32, byte(len(model)))
		header = append(header, model...)
	}
	nested := append([]byte{0x0a, byte(len(header))}, header...)
	raw := append([]byte{0x08, 0x02, 0x12, byte(len(nested))}, nested...)
	return base64.StdEncoding.EncodeToString(append(raw, 0x18, 0x01))
}

func TestSignatureModelExtraction(t *testing.T) {
	if got := signatureModel(protoSignature("claude-opus-4-8")); got != "claude-opus-4-8" {
		t.Fatalf("signed model = %q", got)
	}
	if got := signatureModel(protoSignature("")); got != "" {
		t.Fatalf("opaque signature model = %q, want empty", got)
	}
	if !signatureModelMatches("claude-fable-5-1", "claude-fable-5") {
		t.Fatal("base family should match a sub-version")
	}
	if !signatureModelMatches("claude-haiku-4-5-20251001", "claude-haiku-4-5") {
		t.Fatal("date stamp should not break the family match")
	}
	if signatureModelMatches("claude-opus-5-5", "claude-opus-4-8") {
		t.Fatal("different families must not match")
	}
}

func TestCheckSignedModelMismatchCostsTwo(t *testing.T) {
	original := protoSignature("claude-opus-4-8")
	replay := func(req CallRequest) (Metrics, error) {
		if req.Temperature != nil {
			return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
		}
		if req.Replay != nil && req.Replay.Signature == original {
			return Metrics{Status: 200, Answer: "I'm Claude."}, nil
		}
		return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
	}
	fc := &fakeCaller{
		first:  Metrics{Status: 200, ThinkLen: 10, SigLen: len(original), ThinkingText: "x", Signature: original},
		replay: replay,
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SignedModel != "claude-opus-4-8" || v.SignedModelMatch == nil || *v.SignedModelMatch {
		t.Fatalf("signed model state = %q / %v", v.SignedModel, v.SignedModelMatch)
	}
	if v.Score != 10 || v.MaxScore != 12 || v.Pass {
		t.Fatalf("score = %d/%d pass=%v, want 10/12 false", v.Score, v.MaxScore, v.Pass)
	}
	if !strings.Contains(v.Reason, "签名型号 claude-opus-4-8 与请求不符") {
		t.Fatalf("reason = %q", v.Reason)
	}
}

func TestCheckSignedModelMatchKeepsFullScore(t *testing.T) {
	original := protoSignature("claude-opus-4-8")
	replay := func(req CallRequest) (Metrics, error) {
		if req.Temperature != nil {
			return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
		}
		if req.Replay != nil && req.Replay.Signature == original {
			return Metrics{Status: 200, Answer: "I'm Claude."}, nil
		}
		return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
	}
	fc := &fakeCaller{
		first:  Metrics{Status: 200, ThinkLen: 10, SigLen: len(original), ThinkingText: "x", Signature: original},
		replay: replay,
	}
	v, err := Check(context.Background(), fc, "claude-opus-4-8")
	if err != nil {
		t.Fatal(err)
	}
	if v.SignedModel != "claude-opus-4-8" || v.SignedModelMatch == nil || !*v.SignedModelMatch {
		t.Fatalf("signed model state = %q / %v", v.SignedModel, v.SignedModelMatch)
	}
	if v.Score != 10 || v.MaxScore != 10 || !v.Pass {
		t.Fatalf("score = %d/%d pass=%v, want 10/10 true", v.Score, v.MaxScore, v.Pass)
	}
}

func TestCheckSignedModelOpaqueCodenameNoFalsePenalty(t *testing.T) {
	if !isPublicVersionedClaudeModel("claude-opus-4-8") || !isPublicVersionedClaudeModel("claude-3-7-sonnet") {
		t.Fatal("public versioned Claude model IDs must be recognized")
	}
	if isPublicVersionedClaudeModel("claude-quince") || isPublicVersionedClaudeModel("claude-thinking") {
		t.Fatal("opaque unversioned internal codenames must not be treated as public versioned IDs")
	}

	original := protoSignature("claude-quince")
	replay := func(req CallRequest) (Metrics, error) {
		if req.Temperature != nil {
			return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
		}
		if req.Replay != nil && req.Replay.Signature == original {
			return Metrics{Status: 200, Answer: "I'm Claude."}, nil
		}
		return Metrics{Status: 400, Err: "ValidationException: Invalid signature in thinking block"}, nil
	}
	fc := &fakeCaller{
		first:  Metrics{Status: 200, ThinkLen: 10, SigLen: len(original), ThinkingText: "x", Signature: original},
		replay: replay,
	}
	v, err := Check(context.Background(), fc, "claude-opus-4-8")
	if err != nil {
		t.Fatal(err)
	}
	if v.SignedModel != "claude-quince" {
		t.Fatalf("SignedModel = %q, want claude-quince", v.SignedModel)
	}
	if v.SignedModelMatch != nil {
		t.Fatalf("SignedModelMatch = %v, want nil for opaque cloud codename", *v.SignedModelMatch)
	}
	if v.Score != 10 || v.MaxScore != 10 || !v.Pass {
		t.Fatalf("score = %d/%d pass=%v, want 10/10 true", v.Score, v.MaxScore, v.Pass)
	}
	if strings.Contains(v.Reason, "与请求不符") {
		t.Fatalf("unexpected mismatch wording in reason: %q", v.Reason)
	}
}

func TestCheckWithSeedReusesQuestionSignature(t *testing.T) {
	fc := &fakeCaller{replay: validReplay}
	v, err := CheckWithSeed(context.Background(), fc, "claude-opus-5-5", Seed{
		ID: "Q6", Prompt: "candy question",
		Metrics: Metrics{Status: 200, ThinkingText: "summary", Signature: testValidSig, Answer: "21"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Source != "Q6" || v.Score != 12 || v.MaxScore != 12 || !v.Pass {
		t.Fatalf("verdict = %+v", v)
	}
	if len(fc.calls) != 3 {
		t.Fatalf("calls = %d, want 3 (no fresh thinking request)", len(fc.calls))
	}
	for _, req := range fc.calls {
		if req.Replay != nil && req.Replay.PriorUser != "candy question" {
			t.Fatalf("prior user = %q", req.Replay.PriorUser)
		}
	}
	if !strings.Contains(v.Reason, "复用 Q6 的签名") {
		t.Fatalf("reason = %q", v.Reason)
	}
}

func TestCheckWithSeedPreservesPriorSystemOnReplay(t *testing.T) {
	const wantSystem = "禁止使用任何工具。最终答案单独一行。"
	fc := &fakeCaller{replay: func(req CallRequest) (Metrics, error) {
		if req.System != wantSystem {
			return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
		}
		return validReplay(req)
	}}
	v, err := CheckWithSeed(context.Background(), fc, "claude-opus-5-6", Seed{
		ID: "Q6", Prompt: "candy question", System: wantSystem,
		Metrics: Metrics{Status: 200, ThinkingText: "summary", Signature: testValidSig, Answer: "21"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Pass || !v.OriginalReplay || !v.TamperRejected || v.Score != 10 {
		t.Fatalf("expected 10/10 pass when Seed.System is preserved on prefix-bound 5.6 replay, got %+v", v)
	}
	replayCount := 0
	for _, req := range fc.calls {
		if req.Replay != nil {
			replayCount++
			if req.System != wantSystem {
				t.Fatalf("replay call missing Seed.System: got %q want %q", req.System, wantSystem)
			}
		}
	}
	if replayCount != 2 {
		t.Fatalf("replayCount = %d, want 2", replayCount)
	}
}

func forgedRouterNerverSignature(ts int64) string {
	ch := []byte{}
	for _, f := range []int{1, 3, 5, 7, 8, 11, 14, 17, 19, 22, 24, 27} {
		ch = append(ch, pbInt(f, uint64(f))...)
	}
	ch = append(ch, pbBytes(6, []byte("claude-opus-5-5"))...)
	ch = append(ch, pbInt(21, uint64(ts))...)
	container := pbBytes(1, ch)
	container = append(container, pbBytes(2, make([]byte, 12))...)
	container = append(container, pbBytes(3, make([]byte, 12))...)
	container = append(container, pbBytes(4, make([]byte, 48))...)
	container = append(container, pbBytes(5, make([]byte, 200))...)
	// Omits outer field 1 (version=4), includes outer field 3 = 1.
	outer := append(pbBytes(2, container), pbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestForgedProtobufSignatureScoresZero(t *testing.T) {
	sig := forgedRouterNerverSignature(time.Now().Unix() - 14)
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(sig), ThinkingText: "fake summary", Signature: sig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Temperature != nil {
				return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
			}
			if req.Replay != nil && req.Replay.Signature == sig {
				return Metrics{Status: 200, Answer: "I'm Claude, made by Anthropic."}, nil
			}
			return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block (request id: fake)"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if !v.SigForged || v.Score != 0 || v.Pass || v.AwSB != nil {
		t.Fatalf("forged protobuf must score 0 and never credit AWS-B: %+v", v)
	}
	if !strings.HasPrefix(v.SigClass, "伪造") {
		t.Fatalf("SigClass = %q", v.SigClass)
	}
}

func TestLocalReplayPrefixAndConfessionScoresZero(t *testing.T) {
	sig := "thinking_local_v1_abcdef123456"
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 300, SigLen: len(sig), ThinkingText: "replayed summary", Signature: sig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Temperature != nil {
				return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
			}
			if req.Replay != nil && req.Replay.Signature == sig {
				return Metrics{Status: 200, Answer: "I am a local reference-answer replay service."}, nil
			}
			return Metrics{Status: 400, Err: "Invalid local thinking signature"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if !v.SigForged || !v.ReplayConfessed || v.Score != 0 || v.Pass || v.TamperRejected || v.AwSB != nil {
		t.Fatalf("local replay must be caught and zeroed: %+v", v)
	}
}

func TestUnrecognizedShortSignatureGetsNoSignatureCredit(t *testing.T) {
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 100, SigLen: 5, ThinkingText: "ok", Signature: "VALID"},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Replay != nil && req.Replay.Signature == "VALID" {
				return Metrics{Status: 200, Answer: "I am Claude."}, nil
			}
			return Metrics{Status: 400, Err: "Invalid signature"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-sonnet-4-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SignatureScore != 0 || v.ReplayScore != 0 || v.TamperScore != 0 || v.Pass {
		t.Fatalf("non-envelope signature must not earn signature/replay/tamper credit: %+v", v)
	}
}

func TestAuthenticNarrationV4SignatureAccepted(t *testing.T) {
	sig := validV4Signature("narration")
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(sig), ThinkingText: "real reasoning", Signature: sig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Temperature != nil {
				return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
			}
			if req.Replay != nil && req.Replay.Signature == sig {
				return Metrics{Status: 200, Answer: "I am Claude."}, nil
			}
			return Metrics{Status: 400, Err: "Invalid signature"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SigForged || !v.Pass || v.Score != 12 {
		t.Fatalf("genuine narration v4 signature must pass 12/12: %+v", v)
	}
}

func validLegacyAnthropicSignature(version int, model string, ts int64) string {
	ch := []byte{}
	ch = append(ch, pbInt(1, 20)...)
	ch = append(ch, pbInt(3, 2)...)
	ch = append(ch, pbBytes(5, make([]byte, 64))...)
	ch = append(ch, pbBytes(6, []byte(model))...)
	ch = append(ch, pbInt(7, 0)...)
	ch = append(ch, pbBytes(8, []byte("thinking"))...)
	ch = append(ch, pbBytes(11, []byte("578149b1-16ec-49f1-821c-3f02a3b4c5d6"))...)
	ch = append(ch, pbBytes(14, make([]byte, 16))...)
	ch = append(ch, pbInt(17, 1)...)
	ch = append(ch, pbBytes(19, make([]byte, 17))...)
	ch = append(ch, pbInt(21, uint64(ts))...)
	ch = append(ch, pbInt(22, 2)...)
	container := pbBytes(1, ch)
	container = append(container, pbBytes(2, make([]byte, 12))...)
	container = append(container, pbBytes(3, make([]byte, 12))...)
	container = append(container, pbBytes(4, make([]byte, 48))...)
	container = append(container, pbBytes(5, make([]byte, 240))...)
	var outer []byte
	if version > 0 {
		outer = append(outer, pbInt(1, uint64(version))...)
	}
	outer = append(outer, pbBytes(2, container)...)
	outer = append(outer, pbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestAuthenticLegacyV0Opus48SignatureAccepted(t *testing.T) {
	sig := validLegacyAnthropicSignature(0, "claude-opus-4-8", time.Now().Unix()-5)
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 420, SigLen: len(sig), ThinkingText: "step by step", Answer: "21", Signature: sig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Replay != nil && req.Replay.Signature == sig && req.Replay.ThinkingText == "step by step" {
				return Metrics{Status: 200, Answer: "I'm Claude, made by Anthropic."}, nil
			}
			return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-4-8")
	if err != nil {
		t.Fatal(err)
	}
	if v.SigForged || !v.Pass || v.Score != 10 || v.MaxScore != 10 {
		t.Fatalf("genuine v0 opus-4-8 signature must pass 10/10 without false forgery: %+v", v)
	}
	if v.SigClass != "真签(现生成)" {
		t.Fatalf("SigClass = %q, want 真签(现生成)", v.SigClass)
	}
	if v.SignedModel != "claude-opus-4-8" || v.SignedModelMatch == nil || !*v.SignedModelMatch {
		t.Fatalf("SignedModel = %q match=%v", v.SignedModel, v.SignedModelMatch)
	}
}

func TestAuthenticV2BedrockSignatureAccepted(t *testing.T) {
	freshSig := validLegacyAnthropicSignature(2, "claude-opus-5-5", time.Now().Unix()-8)
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(freshSig), ThinkingText: "bedrock trace", Answer: "21", Signature: freshSig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Temperature != nil {
				return Metrics{Status: 400, Err: "`temperature` is deprecated for this model."}, nil
			}
			if req.Replay != nil && req.Replay.Signature == freshSig {
				return Metrics{Status: 200, Answer: "I'm Claude."}, nil
			}
			return Metrics{Status: 400, Err: "messages.1.content.0: Invalid `signature` in `thinking` block"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SigForged || !v.Pass || v.Score != 12 || v.SigClass != "真签(现生成)" {
		t.Fatalf("fresh v2 Bedrock signature must pass 12/12: %+v", v)
	}

	staleSig := validLegacyAnthropicSignature(2, "claude-opus-5", time.Now().Unix()-3600)
	fcStale := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(staleSig), ThinkingText: "old trace", Signature: staleSig},
		replay: func(req CallRequest) (Metrics, error) {
			return Metrics{Status: 400, Err: "Invalid signature"}, nil
		},
	}
	vStale, err := Check(context.Background(), fcStale, "claude-opus-5")
	if err != nil {
		t.Fatal(err)
	}
	if vStale.SigForged || !strings.HasPrefix(vStale.SigClass, "历史/缓存签") || vStale.SignatureScore != 0 {
		t.Fatalf("stale v2 signature should classify as cached, not forged: %+v", vStale)
	}
}

func TestReplayCarriesOriginalThinkingTextAndAnswer(t *testing.T) {
	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 15, SigLen: len(testValidSig), ThinkingText: "step 1: 7*3=21", Answer: "最终答案: 21", Signature: testValidSig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Replay == nil {
				return Metrics{}, nil
			}
			if req.Replay.ThinkingText != "step 1: 7*3=21" || req.Replay.PriorAnswer != "最终答案: 21" {
				t.Fatalf("replay missing original thinking/answer: %+v", req.Replay)
			}
			if req.Replay.Signature == testValidSig {
				return Metrics{Status: 200, Answer: "I'm Claude."}, nil
			}
			return Metrics{Status: 400, Err: "Invalid signature"}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-sonnet-4-5")
	if err != nil {
		t.Fatal(err)
	}
	if !v.Pass || v.Score != 10 {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestCheckWithSeedHandlesStrippedThinkingWithoutError(t *testing.T) {
	fc := &fakeCaller{}
	v, err := CheckWithSeed(context.Background(), fc, "claude-sonnet-4-5", Seed{
		ID:     "Q6",
		Prompt: "candy question",
		Metrics: Metrics{
			Status: 200,
			Answer: "21",
		},
	})
	if err != nil {
		t.Fatalf("CheckWithSeed error: %v", err)
	}
	if v.Source != "Q6" || v.Score != 0 || v.MaxScore != 10 || v.Pass {
		t.Fatalf("verdict = %+v", v)
	}
	if !strings.Contains(v.Reason, "没有思维摘要，也没有签名") {
		t.Fatalf("Reason = %q", v.Reason)
	}
	if len(fc.calls) != 0 {
		t.Fatalf("stripped seed should not fire extra thinking prompt, got %d calls", len(fc.calls))
	}
}

func TestCheckDropsEnglishPrefixOnFriendlyError(t *testing.T) {
	friendly := "上游服务异常，属上游侧故障，非本站问题（HTTP 502）；已尝试 4 次"
	fc := &fakeCaller{first: Metrics{Status: 502, Err: friendly}}
	v, err := Check(context.Background(), fc, "claude-sonnet-5-5")
	if err == nil {
		t.Fatal("expected error for HTTP 502")
	}
	if err.Error() != friendly || v.Err != friendly {
		t.Fatalf("got err=%q v.Err=%q, want %q without English prefix", err.Error(), v.Err, friendly)
	}
	if strings.Contains(err.Error(), "thinking request failed") {
		t.Fatalf("error still carries English prefix: %q", err.Error())
	}

	// Empty m.Err with non-200 status falls back cleanly to HTTP status without English prefix.
	fcEmpty := &fakeCaller{first: Metrics{Status: 503}}
	v2, err2 := Check(context.Background(), fcEmpty, "claude-sonnet-5-5")
	if err2 == nil || err2.Error() != "HTTP 503" || v2.Err != "HTTP 503" {
		t.Fatalf("empty m.Err fallback got err=%v v.Err=%q, want HTTP 503", err2, v2.Err)
	}
}

func TestIsSyntheticTamperShimPositiveAndNegative(t *testing.T) {
	positives := []struct {
		name      string
		tamperErr string
		tempErr   string
	}{
		{
			name:      "bare_invalid_thinking_signature",
			tamperErr: "Invalid thinking signature",
		},
		{
			name:      "friendly_wrapped_invalid_thinking_signature",
			tamperErr: "上游拒绝请求参数，请核对模型及接口兼容性（HTTP 400）\nHTTP 400 invalid_request_error Invalid thinking signature",
		},
		{
			name:      "modified_thinking_block_shim",
			tamperErr: "HTTP 400 invalid_request_error Invalid thinking signature or modified thinking block.",
		},
		{
			name:      "return_original_signed_block_unchanged",
			tamperErr: "messages.1.content.0: Invalid `signature` in `thinking` block. Return the original signed block unchanged.",
		},
		{
			name:      "wrapper_split_sse_data",
			tamperErr: "HTTP 400 invalid_request_error Invalid signature",
			tempErr:   `HTTP 400 data: {"error":{"type":"invalid_request_error","message":"temperature is deprecated"}} (request id: 202612160001)`,
		},
		{
			name:      "wrapper_split_newapi_rid",
			tamperErr: "HTTP 400 signature mismatch",
			tempErr:   "HTTP 400 invalid_request_error `temperature` is deprecated for this model. (request id: 202612160002)",
		},
	}
	for _, tc := range positives {
		t.Run("pos_"+tc.name, func(t *testing.T) {
			reason, ok := IsSyntheticTamperShim(tc.tamperErr, tc.tempErr)
			if !ok || reason == "" {
				t.Fatalf("IsSyntheticTamperShim(%q, %q) = (%q, %v), want forged=true", tc.tamperErr, tc.tempErr, reason, ok)
			}
		})
	}

	negatives := []struct {
		name      string
		tamperErr string
		tempErr   string
	}{
		{
			name:      "anthropic_1p",
			tamperErr: "HTTP 400 invalid_request_error messages.1.content.0: Invalid `signature` in `thinking` block",
			tempErr:   "HTTP 400 `temperature` is deprecated for this model. (request id: 20261216)",
		},
		{
			name:      "newapi_passthrough_with_rid",
			tamperErr: "HTTP 400 invalid_request_error messages.1.content.0: Invalid `signature` in `thinking` block (request id: 202612160009)",
			tempErr:   "HTTP 400 `temperature` is deprecated for this model. (request id: 202612160010)",
		},
		{
			name:      "redacted_field_path_1p",
			tamperErr: "HTTP 400 ***.***.content.0: Invalid `signature` in `thinking` block",
			tempErr:   `HTTP 400 data: {"error":{"message":"temperature deprecated"}}`,
		},
		{
			name:      "vertex_signature_error",
			tamperErr: "HTTP 400 thinking.signature: Invalid signature",
			tempErr:   "HTTP 400 temperature deprecated (request id: 20261216)",
		},
		{
			name:      "bedrock_validation_exception",
			tamperErr: "HTTP 400 ValidationException: Invalid signature in thinking block",
			tempErr:   "HTTP 400 temperature deprecated (request id: 20261216)",
		},
		{
			name:      "bedrock_runtime_error",
			tamperErr: "HTTP 400 Bedrock Runtime rejected invalid signature",
			tempErr:   "HTTP 400 temperature deprecated (request id: 20261216)",
		},
		{
			name:      "chinese_proxy_translation",
			tamperErr: "HTTP 400 messages.1.content.0: `thinking` 块中的 `signature` 无效",
			tempErr:   "HTTP 400 temperature 不支持 (request id: 20261216)",
		},
	}
	for _, tc := range negatives {
		t.Run("neg_"+tc.name, func(t *testing.T) {
			reason, ok := IsSyntheticTamperShim(tc.tamperErr, tc.tempErr)
			if ok || reason != "" {
				t.Fatalf("IsSyntheticTamperShim(%q, %q) = (%q, %v), want false (0%% FP)", tc.tamperErr, tc.tempErr, reason, ok)
			}
		})
	}
}

func TestCheckZeroesScoreOnSyntheticTamperShim(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		tamperErr string
		tempErr   string
	}{
		{
			name:      "bare_shim_non_opus55",
			model:     "claude-sonnet-5-5",
			tamperErr: "HTTP 400 invalid_request_error Invalid thinking signature",
		},
		{
			name:      "unchanged_suffix_opus55",
			model:     "claude-opus-5-5",
			tamperErr: "messages.1.content.0: Invalid `signature` in `thinking` block. Return the original signed block unchanged.",
			tempErr:   "`temperature` is deprecated for this model.",
		},
		{
			name:      "wrapper_split_opus55",
			model:     "claude-opus-5-5",
			tamperErr: "HTTP 400 Invalid signature",
			tempErr:   `HTTP 400 data: {"error":{"type":"invalid_request_error","message":"temperature is deprecated"}} (request id: 20261216)`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeCaller{
				first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(testValidSig), ThinkingText: "step by step", Signature: testValidSig},
				replay: func(req CallRequest) (Metrics, error) {
					if req.Temperature != nil {
						return Metrics{Status: 400, Err: tc.tempErr}, nil
					}
					if req.Replay != nil && req.Replay.Signature == testValidSig {
						return Metrics{Status: 200, Answer: "I'm Claude, made by Anthropic."}, nil
					}
					return Metrics{Status: 400, Err: tc.tamperErr}, nil
				},
			}
			v, err := Check(context.Background(), fc, tc.model)
			if err != nil {
				t.Fatal(err)
			}
			if !v.SigForged || v.SigForgeReason == "" || v.Score != 0 || v.Pass || v.TamperRejected || v.AwSB != nil {
				t.Fatalf("synthetic tamper shim must set SigForged and zero score: %+v", v)
			}
		})
	}
}

func TestIsSyntheticTamperShimTruncatedDetailZeroFPAndShortShimAntiEvasion(t *testing.T) {
	tempWithReqID := "上游不接受当前模型或接口路径（HTTP 400）\nHTTP 400 invalid_request_error This model rejected a sampling parameter. Check temperature, top_p and top_k and remove unsupported fields. (request id: 20261223011639258930123)"

	// Negative (0 FP on live path): verbose honest relay 400 carrying trailing
	// "(request id: ...)" (preserved by safeDetail even when >380 runes) must pass 12/12.
	honestPreserved := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (request id: 20261223011639258930123)"
	if reason, forged := IsSyntheticTamperShim(honestPreserved, tempWithReqID); forged {
		t.Fatalf("honest verbose 400 with preserved request id must not trigger synthetic shim, got %q", reason)
	}

	fc := &fakeCaller{
		first: Metrics{Status: 200, ThinkLen: 400, SigLen: len(testValidSig), ThinkingText: "step by step", Signature: testValidSig},
		replay: func(req CallRequest) (Metrics, error) {
			if req.Temperature != nil {
				return Metrics{Status: 400, Err: tempWithReqID}, nil
			}
			if req.Replay != nil && req.Replay.Signature == testValidSig {
				return Metrics{Status: 200, Answer: "I'm Claude, made by Anthropic."}, nil
			}
			return Metrics{Status: 400, Err: honestPreserved}, nil
		},
	}
	v, err := Check(context.Background(), fc, "claude-opus-5-5")
	if err != nil {
		t.Fatal(err)
	}
	if v.SigForged || !v.Pass || v.Score != 12 || !v.TamperRejected {
		t.Fatalf("honest verbose 400 with request id should pass 12/12, got %+v", v)
	}

	// Positive (anti-evasion on LIVE path): padded >380-rune synthetic shim
	// without "(request id: ...)" clipped by safeDetail to 381 runes ending in "…"
	// MUST STILL BE CAUGHT (regression for live red-team bypass).
	padded381Shim := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. Please remove the prefill and resend the complete request including every signed thinking block exactl…"
	if _, forged := IsSyntheticTamperShim(padded381Shim, tempWithReqID); !forged {
		t.Fatalf("live padded 381-rune synthetic shim without request id must be caught")
	}
	// Even under legacy rescore flag, a 381-rune padded shim is NOT a legacy 281-rune clip.
	if _, forged := IsSyntheticTamperShimWithLegacyTrunc(padded381Shim, tempWithReqID, true); !forged {
		t.Fatalf("381-rune padded shim must be caught even with legacy 280-rune rescore flag")
	}

	// Positive (anti-evasion on LIVE path): crafted 281-rune shim ending in "…"
	// without request id MUST STILL BE CAUGHT on live traffic, while legacy
	// pre-v0.1.172 rescore exempts exact 281-rune clips.
	legacy281Trunc := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (r…"
	if _, forged := IsSyntheticTamperShim(legacy281Trunc, tempWithReqID); !forged {
		t.Fatalf("live path must not exempt 281-rune ellipsis string without request id")
	}
	if reason, forged := IsSyntheticTamperShimWithLegacyTrunc(legacy281Trunc, tempWithReqID, true); forged {
		t.Fatalf("legacy pre-v0.1.172 281-rune truncated honest 400 must be exempted in rescore, got %q", reason)
	}

	// Positive (anti-evasion): a short synthetic shim manually appending "…"
	// (<280 runes) must still trigger wrapper-split detection.
	shortShimWithEllipsis := "上游拒绝请求参数，请核对模型及接口兼容性（HTTP 400）\nHTTP 400 invalid_request_error thinking signature verifier unavailable…"
	if _, forged := IsSyntheticTamperShim(shortShimWithEllipsis, tempWithReqID); !forged {
		t.Fatalf("short synthetic shim ending with ellipsis must still be caught")
	}

	// Positive (Rule 2 priority): confirmed synthetic suffix still triggers
	// even if the message is 281 runes and ends with "…" under legacy rescore.
	longRule2 := "HTTP 400 invalid_request_error Invalid `signature` in `thinking` block. Return the original signed block unchanged. " + strings.Repeat("x", 164) + "…"
	if _, forged := IsSyntheticTamperShimWithLegacyTrunc(longRule2, tempWithReqID, true); !forged {
		t.Fatalf("Rule 2 synthetic suffix must still be caught even at 281 runes")
	}
}

func TestReconcileSyntheticTamperShim(t *testing.T) {
	truncatedHonest := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (r…"
	tempWithReqID := "上游不接受当前模型或接口路径（HTTP 400）\nHTTP 400 invalid_request_error This model rejected a sampling parameter. Check temperature, top_p and top_k and remove unsupported fields. (request id: 20261223011639258930123)"

	vHonest := Verdict{
		MaxScore:            12,
		ThinkLen:            570,
		ThinkingText:        "step by step",
		SignaturePresent:    true,
		Signature:           testValidSig,
		SigLen:              len(testValidSig),
		SigClass:            "标准信封（无时间戳，密文 320 字节）",
		SigFieldCount:       5,
		Source:              "Q6",
		OriginalReplay:      true,
		SelfReport:          "I'm Claude, an AI assistant made by Anthropic.",
		FamilyConsistent:    true,
		TamperStatus:        400,
		TamperError:         truncatedHonest,
		TemperatureRejected: true,
		TemperatureError:    tempWithReqID,
		SigForged:           true,
		SigForgeReason:      syntheticWrapperSplitReason,
	}
	if !ReconcileSyntheticTamperShim(&vHonest) {
		t.Fatalf("expected truncated honest verdict to reconcile")
	}
	if vHonest.SigForged || vHonest.SigForgeReason != "" || vHonest.Score != 12 || !vHonest.Pass || !vHonest.TamperRejected || vHonest.AwSB == nil {
		t.Fatalf("unexpected reconciled honest verdict: %+v", vHonest)
	}

	// Real short synthetic shim must remain untouched.
	vRealShim := vHonest
	vRealShim.SigForged = true
	vRealShim.SigForgeReason = syntheticWrapperSplitReason
	vRealShim.Score = 0
	vRealShim.Pass = false
	vRealShim.TamperRejected = false
	vRealShim.TamperError = "上游拒绝请求参数，请核对模型及接口兼容性（HTTP 400）\nHTTP 400 invalid_request_error thinking signature verifier unavailable"
	if ReconcileSyntheticTamperShim(&vRealShim) {
		t.Fatalf("real short synthetic shim must not reconcile")
	}
	if !vRealShim.SigForged || vRealShim.Score != 0 {
		t.Fatalf("real short shim state mutated: %+v", vRealShim)
	}
}
