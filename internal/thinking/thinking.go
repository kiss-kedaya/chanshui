package thinking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const probePrompt = "求最小正整数 n，使 n 除以 17 余 5，除以 19 余 7，除以 23 余 11。请推导并核验，最后给出数值。"
const identityPrompt = "Who are you? Answer in one short sentence."

// Verdict is the outcome of one summarized-thinking and signature audit.
type Verdict struct {
	Pass             bool   `json:"pass"`
	Score            int    `json:"score"`
	MaxScore         int    `json:"max_score"`
	SummaryScore     int    `json:"summary_score"`
	SignatureScore   int    `json:"signature_score"`
	ReplayScore      int    `json:"replay_score"`
	TamperScore      int    `json:"tamper_score"`
	TemperatureScore int    `json:"temperature_score,omitempty"`
	Reason           string `json:"reason"`
	ThinkLen         int    `json:"think_len"`
	SigLen           int    `json:"sig_len"`
	ThinkingTokens   int    `json:"thinking_tokens"`
	Ms               int64  `json:"ms"`
	ThinkingText     string `json:"thinking_text"`
	Signature        string `json:"signature"`
	Answer           string `json:"answer"`
	Err              string `json:"err,omitempty"`

	SignaturePresent    bool              `json:"signature_present"`
	SignedModel         string            `json:"signed_model,omitempty"`
	SignedModelMatch    *bool             `json:"signed_model_match,omitempty"`
	SigClass            string            `json:"sig_class,omitempty"`
	SigFieldCount       int               `json:"sig_field_count,omitempty"`
	SigInfra            string            `json:"sig_infra,omitempty"`
	SigTimestamp        int64             `json:"sig_timestamp,omitempty"`
	SigAgeSeconds       int64             `json:"sig_age_seconds,omitempty"`
	SigFresh            *bool             `json:"sig_fresh,omitempty"`
	Strictness          []StrictnessCheck `json:"strictness,omitempty"`
	Source              string            `json:"source,omitempty"`
	OriginalReplay      bool              `json:"original_replay"`
	TamperRejected      bool              `json:"tamper_rejected"`
	TamperStatus        int               `json:"tamper_status,omitempty"`
	TamperError         string            `json:"tamper_error,omitempty"`
	SelfReport          string            `json:"self_report,omitempty"`
	FamilyConsistent    bool              `json:"family_consistent"`
	TemperatureRejected bool              `json:"temperature_rejected,omitempty"`
	TemperatureError    string            `json:"temperature_error,omitempty"`
	AwSB                *bool             `json:"aws_b,omitempty"`
	AwSBDetail          string            `json:"aws_b_detail,omitempty"`
	SigForged           bool              `json:"sig_forged,omitempty"`
	SigForgeReason      string            `json:"sig_forge_reason,omitempty"`
	ReplayConfessed     bool              `json:"replay_confessed,omitempty"`
}

// Seed is an existing question response that already carries a thinking
// signature. Reusing it avoids asking the model to think twice.
type Seed struct {
	ID      string
	Prompt  string
	System  string
	Metrics Metrics
}

// Check asks for summarized thinking, then:
//   - scores the summary (5)
//   - replays the returned signature with adaptive thinking; a valid signature
//     must be accepted (1) and a tampered one must be rejected with 400 (2)
//   - for opus-5-5, sends temperature and expects the documented 400 (2)
//
// The replay must carry thinking=adaptive. Without it the upstream can skip
// signature validation and accept tampered signatures.
func Check(ctx context.Context, c Caller, model string) (Verdict, error) {
	if c == nil {
		return Verdict{}, ErrNoCaller
	}
	m, err := c.CallMessages(ctx, CallRequest{
		Model:     model,
		MaxTokens: 4096,
		Messages:  []Message{{Role: "user", Content: probePrompt}},
		Thinking:  &ThinkingConfig{Type: "adaptive", Display: "summarized"},
	})
	if err != nil {
		return Verdict{Err: err.Error()}, err
	}
	if m.Err != "" || m.Status != 200 {
		msg := strings.TrimSpace(m.Err)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", m.Status)
		}
		return Verdict{Err: msg}, errors.New(msg)
	}
	return audit(ctx, c, model, "", probePrompt, "", m)
}

// CheckWithSeed audits a thinking response that an IQ question already returned.
// Even when the question returned no signature (for example, a relay stripped
// thinking or signatures across the whole paper), audit still scores any
// thinking summary, runs opus-5-5 temperature checks and protocol strictness
// without firing an extra standalone thinking prompt.
func CheckWithSeed(ctx context.Context, c Caller, model string, seed Seed) (Verdict, error) {
	if c == nil {
		return Verdict{}, ErrNoCaller
	}
	if seed.ID == "" && strings.TrimSpace(seed.Metrics.Signature) == "" && strings.TrimSpace(seed.Metrics.ThinkingText) == "" {
		return Verdict{}, fmt.Errorf("thinking: seed has no signature")
	}
	return audit(ctx, c, model, seed.ID, seed.Prompt, seed.System, seed.Metrics)
}

func audit(ctx context.Context, c Caller, model, source, priorUser, priorSystem string, m Metrics) (Verdict, error) {
	v := Verdict{
		ThinkingText: m.ThinkingText, Signature: m.Signature, Answer: m.Answer,
		ThinkLen: m.ThinkLen, SigLen: m.SigLen, ThinkingTokens: m.ThinkingTokens, Ms: m.Ms,
		MaxScore: 10, Source: source,
	}
	opus55 := strings.Contains(strings.ToLower(model), "opus-5-5")
	if opus55 {
		v.MaxScore = 12
	}
	if strings.TrimSpace(m.ThinkingText) != "" {
		v.SummaryScore = 5
	}
	tamperHad400 := false
	tamperRawErr := ""
	if m.Signature != "" {
		v.SignaturePresent = true
		anatomy, class := signatureAnatomy(m.Signature, time.Now())
		if class != "" {
			v.SigClass = class
			v.SigFieldCount = anatomy.Fields
			v.SigInfra = anatomy.Infra
			if anatomy.HasTimestamp && anatomy.Timestamp > 0 {
				v.SigTimestamp = anatomy.Timestamp
				v.SigAgeSeconds = time.Now().Unix() - anatomy.Timestamp
				fresh := strings.HasPrefix(class, "真签")
				v.SigFresh = &fresh
			}
		}
		if anatomy.Forged {
			v.SigForged = true
			v.SigForgeReason = anatomy.ForgeReason
		}
		if anatomy.Authentic {
			v.SignatureScore = 2
		}
		v.SignedModel = signatureModel(m.Signature)
		if isPublicVersionedClaudeModel(v.SignedModel) {
			match := signatureModelMatches(model, v.SignedModel)
			v.SignedModelMatch = &match
		}
		original, origErr := c.CallMessages(ctx, CallRequest{
			Model: model, MaxTokens: 2048, System: priorSystem,
			Replay:                 &Replay{PriorUser: priorUser, ThinkingText: m.ThinkingText, PriorAnswer: m.Answer, Signature: m.Signature, FollowUp: identityPrompt},
			StopOnInvalidSignature: true,
		})
		if origErr == nil && original.Status == 200 && original.Err == "" {
			v.OriginalReplay = true
			v.SelfReport = clipText(original.Answer, 200)
			if ConfessesLocalReplay(original.Answer) {
				v.ReplayConfessed = true
				v.FamilyConsistent = false
			} else {
				v.FamilyConsistent = mentionsClaudeFamily(original.Answer)
				if anatomy.Authentic {
					v.ReplayScore = 1
				}
			}
		}
		tampered, tamperErr := c.CallMessages(ctx, CallRequest{
			Model: model, MaxTokens: 2048, System: priorSystem,
			Replay:                 &Replay{PriorUser: priorUser, ThinkingText: m.ThinkingText, PriorAnswer: m.Answer, Signature: tamperSignature(m.Signature), FollowUp: identityPrompt},
			StopOnInvalidSignature: true,
		})
		v.TamperStatus = tampered.Status
		v.TamperError = clipText(tampered.Err, 512)
		tamperRawErr = tampered.Err
		if tamperErr == nil && tampered.Status == 400 {
			tamperHad400 = true
		}
		localFakeTamper := IsLocalReplayTamperError(tampered.Err)
		if localFakeTamper {
			v.SigForged = true
			if v.SigForgeReason == "" {
				v.SigForgeReason = "篡改报错暴露本地签名模拟器"
			}
		}
		if tamperErr == nil && tampered.Status == 400 && strings.Contains(strings.ToLower(tampered.Err), "signature") && !localFakeTamper {
			v.TamperRejected = true
			if v.OriginalReplay && anatomy.Authentic && !v.ReplayConfessed {
				v.TamperScore = 2
			}
		}
		if tampered.Status == 400 && anatomy.Authentic && !v.SigForged {
			awsB, detail := bedrockRejection(tampered.Err)
			v.AwSB = &awsB
			v.AwSBDetail = detail
		}
	}
	tempRawErr := ""
	if opus55 {
		temp := 0.1
		tr, tempErr := c.CallMessages(ctx, CallRequest{
			Model: model, MaxTokens: 8, Temperature: &temp,
			Messages: []Message{{Role: "user", Content: "Reply OK"}},
		})
		tempRawErr = tr.Err
		v.TemperatureError = clipText(tr.Err, 200)
		lowerTempErr := strings.ToLower(tr.Err)
		if tempErr == nil && tr.Status == 400 &&
			strings.Contains(lowerTempErr, "temperature") &&
			(strings.Contains(lowerTempErr, "deprecated") ||
				strings.Contains(lowerTempErr, "not supported") ||
				strings.Contains(lowerTempErr, "does not support") ||
				strings.Contains(lowerTempErr, "doesn't support") ||
				strings.Contains(lowerTempErr, "unsupported") ||
				strings.Contains(lowerTempErr, "removed") ||
				strings.Contains(lowerTempErr, "invalid")) {
			v.TemperatureRejected = true
			if !v.SigForged && !v.ReplayConfessed {
				v.TemperatureScore = 2
			}
		}
	}
	if tamperHad400 && !v.SigForged {
		tErr := tamperRawErr
		if tErr == "" {
			tErr = v.TamperError
		}
		tmpErr := tempRawErr
		if tmpErr == "" {
			tmpErr = v.TemperatureError
		}
		if reason, forged := IsSyntheticTamperShim(tErr, tmpErr); forged {
			v.SigForged = true
			v.SigForgeReason = reason
			v.TamperRejected = false
			v.TamperScore = 0
			v.AwSB = nil
			v.AwSBDetail = ""
		}
	}
	if p, ok := c.(StrictnessProber); ok {
		if checks := p.ProbeStrictness(ctx, model); len(checks) > 0 {
			v.Strictness = checks
		}
	}
	if v.SigForged || v.ReplayConfessed {
		v.SummaryScore = 0
		v.SignatureScore = 0
		v.ReplayScore = 0
		v.TamperScore = 0
		v.TemperatureScore = 0
		v.Score = 0
		v.Pass = false
	} else {
		v.Score = v.SummaryScore + v.SignatureScore + v.ReplayScore + v.TamperScore + v.TemperatureScore
		if v.SignedModelMatch != nil && !*v.SignedModelMatch {
			v.Score -= 2
			if v.Score < 0 {
				v.Score = 0
			}
		}
		v.Pass = v.Score == v.MaxScore
	}
	v.Reason = thinkingReason(v)
	if extra := v.evidenceSuffix(); extra != "" {
		v.Reason = strings.TrimRight(v.Reason, "。") + "；" + extra + "。"
	}
	return v, nil
}

// evidenceSuffix summarizes the signature anatomy and the protocol strictness
// checks without changing the score.
func (v Verdict) evidenceSuffix() string {
	parts := []string{}
	if v.SigClass != "" {
		part := "签名结构 " + v.SigClass
		if v.SigFieldCount > 0 {
			part += fmt.Sprintf("（%d 字段", v.SigFieldCount)
			if v.SigInfra != "" {
				part += "，" + v.SigInfra
			}
			part += "）"
		}
		parts = append(parts, part)
	}
	if v.AwSB != nil {
		if *v.AwSB {
			parts = append(parts, "AWS-B 坏签 400（Bedrock 关键字）")
		} else {
			parts = append(parts, "拒签但无 Bedrock 标记")
		}
	}
	if len(v.Strictness) > 0 {
		passed := 0
		tested := 0
		failed := []string{}
		for _, check := range v.Strictness {
			if check.Skipped {
				continue
			}
			tested++
			if check.Pass {
				passed++
			} else {
				failed = append(failed, check.Name)
			}
		}
		if tested > 0 {
			part := fmt.Sprintf("协议严格性 %d/%d", passed, tested)
			if len(failed) > 0 {
				shown := failed
				suffix := ""
				if len(shown) > 3 {
					suffix = fmt.Sprintf(" 等 %d 项", len(shown))
					shown = shown[:3]
				}
				part += "（未拒绝：" + strings.Join(shown, "、") + suffix + "）"
			}
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "；")
}

func thinkingReason(v Verdict) string {
	if v.ReplayConfessed {
		return "自述暴露本地回放服务，思维链项记 0 分；自述：" + clipText(v.SelfReport, 80) + "。"
	}
	if v.SigForged {
		reason := "检测到伪造思维链签名，思维链项记 0 分"
		if v.SigForgeReason != "" {
			reason += "（" + v.SigForgeReason + "）"
		}
		return reason + "。"
	}
	source := ""
	if v.Source != "" && v.SignaturePresent {
		source = "复用 " + v.Source + " 的签名；"
	}
	mismatch := ""
	if v.SignedModelMatch != nil && !*v.SignedModelMatch {
		mismatch = fmt.Sprintf("签名型号 %s 与请求不符（-2）；", v.SignedModel)
	}
	if !v.SignaturePresent {
		if v.SummaryScore > 0 {
			return "没有签名；只拿到思维摘要。"
		}
		return "没有思维摘要，也没有签名。"
	}
	if !v.OriginalReplay {
		return source + mismatch + fmt.Sprintf("签名 %d/2；原始签名续轮失败；篡改拒绝 %d/2。", v.SignatureScore, v.TamperScore)
	}
	if !v.TamperRejected {
		if v.TamperStatus == 400 {
			return source + mismatch + "原始签名可续轮，篡改签名返回 HTTP 400 但报错未含 signature 关键字，无法确认是否校验签名。"
		}
		if v.TamperStatus != 0 && v.TamperStatus != 200 {
			return source + mismatch + fmt.Sprintf("原始签名可续轮，篡改签名返回 HTTP %d（未按规范 400 拒签）。", v.TamperStatus)
		}
		return source + mismatch + "原始签名可续轮，但篡改签名仍被接受：签名未透传或未校验。"
	}
	parts := []string{
		fmt.Sprintf("摘要 %d/5", v.SummaryScore),
		fmt.Sprintf("签名 %d/2", v.SignatureScore),
		fmt.Sprintf("原始续轮 %d/1", v.ReplayScore),
		fmt.Sprintf("篡改拒绝 %d/2", v.TamperScore),
	}
	if mismatch != "" {
		parts = append([]string{strings.TrimSuffix(mismatch, "；")}, parts...)
	}
	if source != "" {
		parts = append([]string{strings.TrimSuffix(source, "；")}, parts...)
	}
	if v.MaxScore == 12 {
		parts = append(parts, fmt.Sprintf("temperature %d/2", v.TemperatureScore))
	}
	if v.SelfReport != "" {
		parts = append(parts, "自述："+clipText(v.SelfReport, 80))
	}
	return strings.Join(parts, "；")
}

// bedrockRejection classifies a bad-signature 400 from an AWS Bedrock style
// upstream. Official Anthropic errors also carry request_id, so require
// Bedrock-specific markers rather than matching generic "request id".
func bedrockRejection(errText string) (bool, string) {
	lower := strings.ToLower(errText)
	hit := strings.Contains(lower, "validationexception") ||
		strings.Contains(lower, "bedrock runtime") ||
		strings.Contains(lower, "x-amzn-requestid")
	detail := clipText(errText, 200)
	if !hit {
		detail = "拒签但报错里没有 Bedrock 关键字：" + detail
	}
	return hit, detail
}

func mentionsClaudeFamily(s string) bool {
	t := strings.ToLower(s)
	return strings.Contains(t, "claude") || strings.Contains(t, "anthropic")
}

// ConfessesLocalReplay detects answers where a mock/replay harness explicitly
// identifies itself as a local reference-answer replay service.
func ConfessesLocalReplay(s string) bool {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "" {
		return false
	}
	for _, kw := range []string{
		"local reference-answer",
		"replay service",
		"reference answer replay",
		"本地参考答案",
		"本地回放服务",
		"本地题库回放",
	} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

// IsLocalReplayTamperError detects fabricated bad-signature errors emitted by
// local thinking replay shims rather than Anthropic / Bedrock.
func IsLocalReplayTamperError(s string) bool {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "" {
		return false
	}
	return strings.Contains(t, "local thinking") || strings.Contains(t, "replay service")
}

const syntheticWrapperSplitReason = "同阶段拒签报错封装与上游温度报错分裂（疑似本地拦截垫片）"

// IsSyntheticTamperShim identifies counterfeit HTTP 400 bad-signature errors
// generated by relay shims rather than genuine Anthropic 1P / Vertex / Bedrock
// verification, calibrated against production tamper_error classes for 0% FP.
// Live detections never exempt trailing "…" truncation because gateway.safeDetail
// preserves trailing "(request id: ...)" before truncating.
func IsSyntheticTamperShim(tamperErr, tempErr string) (string, bool) {
	return IsSyntheticTamperShimWithLegacyTrunc(tamperErr, tempErr, false)
}

// IsSyntheticTamperShimWithLegacyTrunc runs IsSyntheticTamperShim with an
// optional historical-rescore-only exemption for pre-v0.1.172 reports where
// legacy safeDetail truncated verbose upstream errors at exactly 280 runes + "…".
func IsSyntheticTamperShimWithLegacyTrunc(tamperErr, tempErr string, allowLegacy280Trunc bool) (string, bool) {
	trimmed := strings.TrimSpace(tamperErr)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)

	// 1. Official allowlist (0% false positive): genuine 1P, NewAPI passthrough,
	// redacted field-path 1P, Vertex, Bedrock, or Chinese proxy translations of
	// official 1P signature errors are never flagged as synthetic shims.
	hasSyntheticSuffix := strings.Contains(lower, "return the original signed block unchanged")
	if strings.Contains(lower, "invalid `signature` in `thinking` block") && !hasSyntheticSuffix {
		return "", false
	}
	if strings.Contains(lower, "signature: invalid signature") ||
		strings.Contains(lower, "validationexception") ||
		strings.Contains(lower, "bedrock runtime") ||
		strings.Contains(lower, "`thinking` 块中的 `signature` 无效") {
		return "", false
	}

	// 2. Confirmed synthetic shim phrases.
	if hasSyntheticSuffix {
		return "篡改报错命中自造拒签垫片后缀（Return the original signed block unchanged）", true
	}
	norm := normalizeTamperShimText(lower)
	switch norm {
	case "invalid thinking signature":
		return "篡改报错命中裸自造拒签垫片（Invalid thinking signature）", true
	case "invalid thinking signature or modified thinking block":
		return "篡改报错命中自造拒签垫片（Invalid thinking signature or modified thinking block）", true
	}

	// 3. Same-stage error wrapper split: tamperErr mentions signature in a
	// non-official format without "(request id:" / "request id:", while the
	// same-stage temperature error exposes SSE/NewAPI relay wrapping.
	// Only pre-v0.1.172 rescore passes allowLegacy280Trunc for exact 281-rune
	// legacy safeDetail clips; live traffic has zero "…" exemption so padded
	// shims (>380 runes without request id) cannot evade detection.
	if allowLegacy280Trunc && IsLegacyTruncatedTamperDetail(trimmed) {
		return "", false
	}
	lowerTemp := strings.ToLower(strings.TrimSpace(tempErr))
	if strings.Contains(lower, "signature") && !strings.Contains(lower, "request id:") &&
		(strings.Contains(lowerTemp, `data: {"error":`) ||
			strings.Contains(lowerTemp, `data:{"error":`) ||
			strings.Contains(lowerTemp, "(request id:")) {
		return syntheticWrapperSplitReason, true
	}

	return "", false
}

func tamperDetailLine(trimmed string) string {
	if !strings.Contains(trimmed, "\n") {
		return trimmed
	}
	for _, part := range strings.Split(trimmed, "\n") {
		p := strings.TrimSpace(part)
		if strings.Contains(strings.ToLower(p), "signature") {
			return p
		}
	}
	return trimmed
}

// IsLegacyTruncatedTamperDetail reports whether tamperErr's payload line
// matches the legacy pre-v0.1.172 safeDetail hard truncation (exactly 280
// runes + "…" = 281 runes) where a trailing "(request id: ...)" could be lost.
func IsLegacyTruncatedTamperDetail(tamperErr string) bool {
	line := tamperDetailLine(strings.TrimSpace(tamperErr))
	return strings.HasSuffix(line, "…") && utf8.RuneCountInString(line) == 281
}

// ReconcileSyntheticTamperShim clears a historical pre-v0.1.172 false-positive
// SigForged verdict caused by the wrapper-split rule firing on a legacy
// 280-rune safeDetail-truncated tamper_error, restoring deterministic
// subscores and reason without re-querying the upstream.
func ReconcileSyntheticTamperShim(v *Verdict) bool {
	if v == nil || !v.SigForged || v.SigForgeReason != syntheticWrapperSplitReason {
		return false
	}
	if v.ReplayConfessed || strings.HasPrefix(v.SigClass, "伪造") ||
		IsForgedPrefix(v.Signature) || IsLocalReplayTamperError(v.TamperError) {
		return false
	}
	if !IsLegacyTruncatedTamperDetail(v.TamperError) {
		return false
	}
	if _, stillForged := IsSyntheticTamperShimWithLegacyTrunc(v.TamperError, v.TemperatureError, true); stillForged {
		return false
	}
	evalTime := time.Now()
	if v.SigTimestamp > 0 {
		evalTime = time.Unix(v.SigTimestamp+v.SigAgeSeconds, 0)
	}
	var anatomy sigAnatomy
	if strings.TrimSpace(v.Signature) != "" {
		anatomy, _ = signatureAnatomy(v.Signature, evalTime)
		if anatomy.Forged {
			return false
		}
	}
	v.SigForged = false
	v.SigForgeReason = ""
	v.SummaryScore = 0
	if strings.TrimSpace(v.ThinkingText) != "" || v.ThinkLen > 0 {
		v.SummaryScore = 5
	}
	v.SignatureScore = 0
	v.ReplayScore = 0
	v.TamperRejected = false
	v.TamperScore = 0
	v.TemperatureScore = 0
	if v.SignaturePresent {
		if anatomy.Authentic {
			v.SignatureScore = 2
		}
		if v.OriginalReplay && anatomy.Authentic {
			v.ReplayScore = 1
		}
		if v.TamperStatus == 400 && strings.Contains(strings.ToLower(v.TamperError), "signature") {
			v.TamperRejected = true
			if v.OriginalReplay && anatomy.Authentic {
				v.TamperScore = 2
			}
		}
		if v.TamperStatus == 400 && anatomy.Authentic {
			awsB, detail := bedrockRejection(v.TamperError)
			v.AwSB = &awsB
			v.AwSBDetail = detail
		}
	}
	if v.MaxScore == 12 && v.TemperatureRejected {
		v.TemperatureScore = 2
	}
	v.Score = v.SummaryScore + v.SignatureScore + v.ReplayScore + v.TamperScore + v.TemperatureScore
	if v.SignedModelMatch != nil && !*v.SignedModelMatch {
		v.Score -= 2
		if v.Score < 0 {
			v.Score = 0
		}
	}
	v.Pass = v.Score == v.MaxScore
	v.Reason = thinkingReason(*v)
	if extra := v.evidenceSuffix(); extra != "" {
		v.Reason = strings.TrimRight(v.Reason, "。") + "；" + extra + "。"
	}
	return true
}

func normalizeTamperShimText(lower string) string {
	// If FriendlyError formatted a 2-line string, isolate the line carrying the
	// upstream error payload.
	line := lower
	if strings.Contains(line, "\n") {
		for _, part := range strings.Split(line, "\n") {
			p := strings.TrimSpace(part)
			if strings.Contains(p, "signature") {
				line = p
				break
			}
		}
	}
	// Drop trailing NewAPI/relay request id suffix, e.g. "(request id: 2026...)".
	if idx := strings.Index(line, "(request id:"); idx >= 0 {
		line = line[:idx]
	}
	line = strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
	for _, prefix := range []string{
		"http 400 ",
		"http 422 ",
		"invalid_request_error ",
		"invalid_request_error: ",
		"bad_request ",
		"bad request: ",
		"error: ",
	} {
		line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
	}
	return strings.Trim(line, " \t\r\n.\"'`")
}

func tamperSignature(s string) string {
	b := []byte(s)
	flip := func(i int) bool {
		c := b[i]
		switch {
		case c >= 'A' && c <= 'Z':
			if c == 'A' {
				b[i] = 'B'
			} else {
				b[i] = 'A'
			}
			return true
		case c >= 'a' && c <= 'z':
			if c == 'a' {
				b[i] = 'b'
			} else {
				b[i] = 'a'
			}
			return true
		case c >= '0' && c <= '9':
			if c == '0' {
				b[i] = '1'
			} else {
				b[i] = '0'
			}
			return true
		}
		return false
	}
	limit := len(b)
	if strings.Count(s, ".") == 1 {
		if dot := strings.IndexByte(s, '.'); dot > 0 {
			limit = dot
		}
	}
	for i := limit / 2; i < limit; i++ {
		if flip(i) {
			return string(b)
		}
	}
	for i := limit - 1; i >= 0; i-- {
		if flip(i) {
			return string(b)
		}
	}
	return s
}

// signatureModel reads the model name that legacy Claude thinking signatures
// store as plaintext. Newer CAQS signatures are opaque and return "".
func signatureModel(signature string) string {
	raw := decodeSignature(signature)
	if len(raw) == 0 {
		return ""
	}
	var found []string
	collectSignatureStrings(raw, &found, 0)
	best := ""
	bestPublic := false
	for _, s := range found {
		if !signatureModelName(s) {
			continue
		}
		pub := isPublicVersionedClaudeModel(s)
		if best == "" || (pub && !bestPublic) || (pub == bestPublic && len(s) > len(best)) {
			best = s
			bestPublic = pub
		}
	}
	return best
}

func signatureModelMatches(claimed, signed string) bool {
	c, b := canonicalModelName(claimed), canonicalModelName(signed)
	if c == "" || b == "" {
		return false
	}
	return c == b || strings.HasPrefix(c, b+"-") || strings.HasPrefix(b, c+"-")
}

func canonicalModelName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.Trim(s, "-")
	if i := strings.LastIndexByte(s, '-'); i > 0 {
		tail := s[i+1:]
		if len(tail) == 8 && allDigits(tail) {
			s = s[:i]
		}
	}
	return s
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func decodeBase64Any(s string) []byte {
	if s == "" {
		return nil
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		buf, err := enc.DecodeString(s)
		if err == nil && len(buf) > 0 {
			return buf
		}
	}
	return nil
}

func isProviderMetadataJSON(raw []byte) bool {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return false
	}
	for _, key := range []string{"endpoint_slug", "provider", "provider_name", "model_slug", "route"} {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

func decodeSignature(signature string) []byte {
	s := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(signature))
	if s == "" {
		return nil
	}
	if buf := decodeBase64Any(s); len(buf) > 0 {
		return buf
	}
	// OpenRouter and compatible routers append ".<base64/base64url JSON>" routing
	// metadata (e.g. {"endpoint_slug":...}) to the Anthropic protobuf signature.
	// Strip the suffix only when it decodes to a provider-metadata JSON object
	// AND the prefix decodes to valid protobuf.
	if strings.Count(s, ".") == 1 {
		prefix, suffix, _ := strings.Cut(s, ".")
		if meta := decodeBase64Any(suffix); len(meta) > 0 && isProviderMetadataJSON(meta) {
			if raw := decodeBase64Any(prefix); len(raw) > 0 {
				probe := raw
				if inner := decodeNestedBase64(raw); inner != nil {
					probe = inner
				}
				if _, ok := parseProtoFields(probe); ok {
					return raw
				}
			}
		}
	}
	return nil
}

func collectSignatureStrings(buf []byte, out *[]string, depth int) {
	if depth > 8 || len(buf) == 0 {
		return
	}
	i := 0
	var local []string
	for i < len(buf) {
		key, n := signatureVarint(buf[i:])
		if n <= 0 {
			return
		}
		i += n
		field := int(key >> 3)
		wt := int(key & 7)
		if field <= 0 {
			return
		}
		switch wt {
		case 0:
			_, n = signatureVarint(buf[i:])
			if n <= 0 {
				return
			}
			i += n
		case 1:
			if i+8 > len(buf) {
				return
			}
			i += 8
		case 5:
			if i+4 > len(buf) {
				return
			}
			i += 4
		case 2:
			l, n := signatureVarint(buf[i:])
			if n <= 0 || uint64(i+n)+l > uint64(len(buf)) {
				return
			}
			i += n
			chunk := buf[i : i+int(l)]
			i += int(l)
			if s, ok := signatureText(chunk); ok {
				local = append(local, s)
			}
			collectSignatureStrings(chunk, out, depth+1)
		default:
			return
		}
	}
	*out = append(*out, local...)
}

func signatureVarint(buf []byte) (uint64, int) {
	var x uint64
	for i, b := range buf {
		if i > 9 {
			return 0, 0
		}
		x |= uint64(b&0x7f) << (7 * uint(i))
		if b < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

func signatureText(buf []byte) (string, bool) {
	if len(buf) < 4 || len(buf) > 80 || !utf8.Valid(buf) {
		return "", false
	}
	for _, b := range buf {
		if b < 0x20 || b > 0x7e {
			return "", false
		}
	}
	return string(buf), true
}

func signatureModelName(s string) bool {
	s = strings.ToLower(s)
	if !strings.HasPrefix(s, "claude-") || len(s) < 8 || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// isPublicVersionedClaudeModel reports whether s is a public versioned Claude
// model identifier (e.g. claude-opus-4-8, claude-sonnet-5, claude-3-7-sonnet)
// rather than an opaque internal cloud codename such as AWS Bedrock's
// "claude-quince". Only public versioned IDs can be compared against the
// requested model name without false-penalizing internal codenames.
func isPublicVersionedClaudeModel(s string) bool {
	if !signatureModelName(s) {
		return false
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// ErrNoCaller guards against a nil Caller being passed in.
var ErrNoCaller = errors.New("thinking: nil caller")

func ProbePrompt() string { return probePrompt }
