package stealthsession

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/identity"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
	"github.com/kiss-kedaya/chanshui/internal/thinking"
)

const defaultStealthNote = "Stage 0 同会话粘性代码审阅探针：以自然多轮开发者审阅对话建立真实缓存与签名粘性，验证跨轮输入计费单调性、未篡改签名连贯性与底层池型号一致性；网络错误、429/503 或无粘性随机负载均衡不判作弊。"

// TurnRecord captures per-turn wire metrics and signature state for one Stage 0
// sticky-session code-review turn.
type TurnRecord struct {
	Turn         int    `json:"turn"`
	Role         string `json:"role"` // "t1_review" | "t2_followup" | "t3a_checkmate" | "t3b_cap_probe"
	Status       int    `json:"status"`
	Ms           int64  `json:"ms"`
	EstIn        int    `json:"est_in"`
	BilledIn     int    `json:"billed_in"`
	InputTokens  int    `json:"input_tokens"`
	CacheRead    int    `json:"cache_read"`
	CacheWrite   int    `json:"cache_write"`
	OutputTokens int    `json:"output_tokens"`
	HasSig       bool   `json:"has_sig,omitempty"`
	SigLen       int    `json:"sig_len,omitempty"`
	MsgIDPrefix  string `json:"msg_id_prefix,omitempty"`
	RespModel    string `json:"resp_model,omitempty"`
	Err          string `json:"err,omitempty"`
}

// Verdict summarizes the Stage 0 sticky-session audit outcome.
type Verdict struct {
	Status            string       `json:"status"` // "normal" | "pool_hop" | "split_confirmed" | "skipped"
	Reason            string       `json:"reason"`
	Protocol          string       `json:"protocol,omitempty"`
	StickyEstablished bool         `json:"sticky_established,omitempty"`
	NegativeTokenJump bool         `json:"negative_token_jump,omitempty"`
	StickySigFlip     bool         `json:"sticky_sig_flip,omitempty"`
	PrefixPreserved   bool         `json:"prefix_preserved,omitempty"`
	PoolNamedModel    string       `json:"pool_named_model,omitempty"`
	Turns             []TurnRecord `json:"turns,omitempty"`
	Note              string       `json:"note,omitempty"`
}

var (
	claudeCapNamedRe = regexp.MustCompile(`(?i)max_tokens:\s*\d+\s*>\s*\d+,\s*which is the maximum allowed number of output tokens\s+for\s+'?(?:anthropic/)?([a-z0-9._-]+)'?`)
	claudeNamedRe    = regexp.MustCompile(`(?:^|[\s:'"(])'?(?:anthropic/)?(claude-[a-z]+-\d+(?:[.-]\d+)?(?:-\d{8})?)'?\s+(?:does not support|requires)\b`)
	claudeNamedOnRe  = regexp.MustCompile(`\bnot supported on\s+'?(?:anthropic/)?(claude-[a-z]+-\d+(?:[.-]\d+)?(?:-\d{8})?)'?\b`)
)

// NegativeTokenJumpInfo describes a physically impossible drop in billed input
// tokens across turns whose prompt/history is a strict prefix superset.
type NegativeTokenJumpInfo struct {
	FromLabel  string
	FromBilled int
	ToLabel    string
	ToBilled   int
}

// HasPhysicalNegativeTokenJump evaluates Stage 0 turns for a physically
// impossible billed-input drop (>150 tokens).
//
// T1 has no prior signature, so both T2 and T3A strictly include T1 as a
// prefix. T2 -> T3A is only compared directly when T1 did not produce a
// thinking signature replayed in T2 and omitted in T3A: on genuine Anthropic
// 1P Claude 5+, replaying T1's encrypted signature in T2 decrypts and bills
// T1's full hidden thinking tokens into T2's cache_write, whereas T3A drops
// T1's thinking block and replays T2's signature instead.
func HasPhysicalNegativeTokenJump(turns []TurnRecord) (NegativeTokenJumpInfo, bool) {
	var t1, t2, t3a *TurnRecord
	for i := range turns {
		r := &turns[i]
		switch r.Role {
		case "t1_review":
			t1 = r
		case "t2_followup":
			t2 = r
		case "t3a_checkmate":
			t3a = r
		}
	}
	if t1 != nil && t1.Status == 200 && t1.BilledIn > 0 {
		if t2 != nil && t2.Status == 200 && t2.BilledIn > 0 && t2.BilledIn+150 < t1.BilledIn {
			return NegativeTokenJumpInfo{FromLabel: "T1", FromBilled: t1.BilledIn, ToLabel: "T2", ToBilled: t2.BilledIn}, true
		}
		if t3a != nil && t3a.Status == 200 && t3a.BilledIn > 0 && t3a.BilledIn+150 < t1.BilledIn {
			return NegativeTokenJumpInfo{FromLabel: "T1", FromBilled: t1.BilledIn, ToLabel: "T3A", ToBilled: t3a.BilledIn}, true
		}
	}
	t2ReplayedPriorSig := t1 != nil && t1.HasSig
	if !t2ReplayedPriorSig &&
		t2 != nil && t2.Status == 200 && t2.BilledIn > 0 &&
		t3a != nil && t3a.Status == 200 && t3a.BilledIn > 0 &&
		t3a.BilledIn+150 < t2.BilledIn {
		return NegativeTokenJumpInfo{FromLabel: "T2", FromBilled: t2.BilledIn, ToLabel: "T3A", ToBilled: t3a.BilledIn}, true
	}
	return NegativeTokenJumpInfo{}, false
}

// IsConversationBindingMismatchError reports whether an Anthropic HTTP 400
// signature error is a preserved-thinking conversation-prefix binding mismatch
// ("The block is bound to a different conversation").
func IsConversationBindingMismatchError(errText string) bool {
	return strings.Contains(strings.ToLower(errText), "bound to a different conversation")
}

// IsLegacyUnpreservedBindingMismatch detects pre-v0.1.192 Stage 0 verdicts
// where T3A omitted T1's thinking block while replaying T2's signature and
// Anthropic 1P rejected T3A with a preserved-thinking conversation-binding 400.
// Genuine cross-pool signature switches return plain "Invalid signature in
// thinking block" without conversation-binding wording, and v0.1.192+ runs set
// PrefixPreserved=true so T1's thinking block is always preserved verbatim.
func IsLegacyUnpreservedBindingMismatch(v Verdict) bool {
	if v.PrefixPreserved || !v.StickySigFlip {
		return false
	}
	var t1HasSig, t2HasSig bool
	var t3a *TurnRecord
	for i := range v.Turns {
		r := &v.Turns[i]
		switch r.Role {
		case "t1_review":
			t1HasSig = r.HasSig
		case "t2_followup":
			t2HasSig = r.HasSig
		case "t3a_checkmate":
			t3a = r
		}
	}
	return t1HasSig && t2HasSig && t3a != nil && t3a.Status == 400 && IsConversationBindingMismatchError(t3a.Err)
}

// Run executes the Stage 0 "Stealth-First" 3-turn sticky-session audit before
// Stage 1 concurrent probes start. It never flags upstream outages, rate limits,
// missing usage fields, or honest non-sticky random load balancers.
func Run(ctx context.Context, c gateway.Client, model string, timeout int) Verdict {
	if ctx == nil {
		ctx = context.Background()
	}
	v := Verdict{
		Status:   "skipped",
		Protocol: c.ProtocolFor(model),
		Note:     defaultStealthNote,
	}
	if ctx.Err() != nil {
		v.Reason = "任务已取消，跳过 Stage 0 粘性会话检测。"
		return v
	}
	if strings.TrimSpace(model) == "" {
		v.Reason = "缺少模型名称，跳过 Stage 0 粘性会话检测。"
		return v
	}

	isClaude := gateway.IsClaude(model)
	targetTok := 1200
	if isClaude {
		targetTok = 700
	}
	turn1Prompt, turn2FollowUp, turn3Base := polygen.CodeReviewPrompt(targetTok)
	turn3Prompt := turn3Base + " Briefly confirm the single most critical concurrency invariant in one final sentence."

	promptCacheKey := ""
	if v.Protocol == "responses" {
		_, promptCacheKey = gateway.NewClientIdentity()
	}

	// Turn 1: establish natural developer code-review thread and cache/signature anchor.
	req1 := gateway.CallRequest{
		Model:          model,
		Prompt:         turn1Prompt,
		MaxTokens:      polygen.RandomCapMaxTokens(768, 1280),
		Stream:         true,
		TimeoutSeconds: timeout,
		PromptCacheKey: promptCacheKey,
	}
	if isClaude {
		req1.PromptCacheControl = &gateway.CacheControl{}
		req1.Thinking = &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
	}
	m1, err1 := c.CallMessages(gateway.WithProbeTag(ctx, "stealth:t1"), req1)
	if m1.Protocol != "" {
		v.Protocol = m1.Protocol
		c.PinProtocol(m1.Protocol)
	}
	t1Rec := recordTurn(1, "t1_review", polygen.EstimateTokensUpper(turn1Prompt), m1, err1)
	v.Turns = append(v.Turns, t1Rec)

	if err1 != nil || m1.Status != 200 || !m1.UsagePresent {
		v.Status = "skipped"
		v.Reason = skipReason("T1", t1Rec.Status, t1Rec.Err, m1.UsagePresent)
		return v
	}
	if ctx.Err() != nil {
		v.Status = "skipped"
		v.Reason = "任务已取消，跳过后续粘性回合。"
		return v
	}

	t1Answer := strings.TrimSpace(m1.Answer)
	if t1Answer == "" {
		t1Answer = "Noted. I reviewed the snippet and identified the primary synchronization and lifecycle hazards."
	}

	// Turn 2: replay [T1] on the same sticky session.
	req2 := gateway.CallRequest{
		Model:          model,
		Prompt:         turn2FollowUp,
		MaxTokens:      polygen.RandomCapMaxTokens(768, 1280),
		Stream:         true,
		TimeoutSeconds: timeout,
		PromptCacheKey: promptCacheKey,
	}
	est2Text := turn1Prompt + "\n" + t1Answer + "\n" + turn2FollowUp
	if isClaude && m1.Signature != "" {
		req2.PriorUser = turn1Prompt
		req2.PriorThinking = m1.ThinkingText
		req2.PriorAnswer = t1Answer
		req2.PriorSignature = m1.Signature
		req2.Thinking = &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
		req2.PromptCacheControl = &gateway.CacheControl{}
		est2Text = turn1Prompt + "\n" + m1.ThinkingText + "\n" + t1Answer + "\n" + turn2FollowUp
	} else {
		req2.History = []gateway.ConversationMessage{
			{Role: "user", Content: turn1Prompt},
			{Role: "assistant", Content: t1Answer},
		}
		if isClaude {
			req2.Thinking = &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
			req2.PromptCacheControl = &gateway.CacheControl{}
		}
	}
	m2, err2 := c.CallMessages(gateway.WithProbeTag(ctx, "stealth:t2"), req2)
	t2Rec := recordTurn(2, "t2_followup", polygen.EstimateTokensUpper(est2Text), m2, err2)
	v.Turns = append(v.Turns, t2Rec)

	if err2 != nil || m2.Status != 200 {
		v.Status = "skipped"
		v.Reason = skipReason("T2", t2Rec.Status, t2Rec.Err, m2.UsagePresent)
		return v
	}
	v.StickyEstablished = t2Rec.CacheRead > 0 && t1Rec.BilledIn > 0 &&
		t2Rec.CacheRead >= int(0.70*float64(t1Rec.BilledIn))

	if ctx.Err() != nil {
		v.Status = "skipped"
		v.Reason = "任务已取消，跳过 T3 核验回合。"
		return v
	}

	t2Answer := strings.TrimSpace(m2.Answer)
	if t2Answer == "" {
		t2Answer = "Understood. Closing the shared channel while concurrent sends can race will panic unless ownership is serialized."
	}

	// Turn 3A: replay [T1, T2] on the same sticky session with untouched T2 signature.
	req3a := gateway.CallRequest{
		Model:          model,
		Prompt:         turn3Prompt,
		MaxTokens:      polygen.RandomCapMaxTokens(768, 1280),
		Stream:         true,
		TimeoutSeconds: timeout,
		PromptCacheKey: promptCacheKey,
	}
	est3Text := turn1Prompt + "\n" + t1Answer + "\n" + turn2FollowUp + "\n" + t2Answer + "\n" + turn3Prompt
	if isClaude && m2.Signature != "" {
		t1History := gateway.ConversationMessage{Role: "assistant", Content: t1Answer}
		if m1.Signature != "" {
			t1History.Thinking = m1.ThinkingText
			t1History.Signature = m1.Signature
			v.PrefixPreserved = true
		}
		req3a.History = []gateway.ConversationMessage{
			{Role: "user", Content: turn1Prompt},
			t1History,
		}
		req3a.PriorUser = turn2FollowUp
		req3a.PriorThinking = m2.ThinkingText
		req3a.PriorAnswer = t2Answer
		req3a.PriorSignature = m2.Signature
		req3a.StopOnInvalidSignature = true
		req3a.Thinking = &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
		req3a.PromptCacheControl = &gateway.CacheControl{}
		if m1.Signature != "" {
			est3Text = turn1Prompt + "\n" + m1.ThinkingText + "\n" + t1Answer + "\n" + turn2FollowUp + "\n" + m2.ThinkingText + "\n" + t2Answer + "\n" + turn3Prompt
		} else {
			est3Text = turn1Prompt + "\n" + t1Answer + "\n" + turn2FollowUp + "\n" + m2.ThinkingText + "\n" + t2Answer + "\n" + turn3Prompt
		}
	} else {
		req3a.History = []gateway.ConversationMessage{
			{Role: "user", Content: turn1Prompt},
			{Role: "assistant", Content: t1Answer},
			{Role: "user", Content: turn2FollowUp},
			{Role: "assistant", Content: t2Answer},
		}
		if isClaude {
			req3a.Thinking = &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
			req3a.PromptCacheControl = &gateway.CacheControl{}
		}
	}
	m3a, err3a := c.CallMessages(gateway.WithProbeTag(ctx, "stealth:t3a"), req3a)
	t3aRec := recordTurn(3, "t3a_checkmate", polygen.EstimateTokensUpper(est3Text), m3a, err3a)
	v.Turns = append(v.Turns, t3aRec)

	// Proof 1: physical negative token jump evaluated strictly across true prefix
	// supersets (immune to Anthropic 1P PriorSignature decrypted thinking billing).
	var jumpInfo NegativeTokenJumpInfo
	if err3a == nil {
		if ji, ok := HasPhysicalNegativeTokenJump(v.Turns); ok {
			v.NegativeTokenJump = true
			jumpInfo = ji
		}
	}

	// Proof 2: sticky-session signature flip (T1->T2 established cache+sig continuity,
	// then untouched T2 signature rejected with 400 on T3A).
	if err3a == nil && isClaude && v.StickyEstablished &&
		t1Rec.HasSig && t2Rec.Status == 200 && t2Rec.HasSig &&
		t3aRec.Status == 400 &&
		strings.Contains(strings.ToLower(t3aRec.Err), "signature") &&
		!thinking.IsLocalReplayTamperError(t3aRec.Err) {
		v.StickySigFlip = true
	}

	// Turn 3B: zero-output-token pool cap probe on the same sticky session (Claude only,
	// when T1..T3A all succeeded with HTTP 200 on Messages protocol).
	if isClaude && v.Protocol == "messages" && err3a == nil && t3aRec.Status == 200 && ctx.Err() == nil {
		t3aAnswer := strings.TrimSpace(m3a.Answer)
		if t3aAnswer == "" {
			t3aAnswer = "Done."
		}
		rawMsgs := []map[string]any{
			{"role": "user", "content": turn1Prompt},
			{"role": "assistant", "content": t1Answer},
			{"role": "user", "content": turn2FollowUp},
			{"role": "assistant", "content": t2Answer},
			{"role": "user", "content": turn3Prompt},
			{"role": "assistant", "content": t3aAnswer},
			{"role": "user", "content": "Reply OK."},
		}
		capBody := map[string]any{
			"model":      model,
			"max_tokens": polygen.RandomCapMaxTokens(2000000, 18000000),
			"messages":   rawMsgs,
		}
		t3bStart := time.Now()
		rawRes, rawErr := c.PostMessagesRaw(gateway.WithProbeTag(ctx, "stealth:t3b"), capBody, "", timeout)
		t3bMs := time.Since(t3bStart).Milliseconds()
		t3bErr := strings.TrimSpace(rawRes.Err)
		if rawErr != nil && t3bErr == "" {
			t3bErr = rawErr.Error()
		}
		t3bCacheWrite := rawRes.CacheCreation5m + rawRes.CacheCreation1h
		t3bRec := TurnRecord{
			Turn:         4,
			Role:         "t3b_cap_probe",
			Status:       rawRes.Status,
			Ms:           t3bMs,
			EstIn:        polygen.EstimateTokensUpper(est3Text + "\n" + t3aAnswer + "\nReply OK."),
			BilledIn:     rawRes.InputTokens + rawRes.CacheRead + t3bCacheWrite,
			InputTokens:  rawRes.InputTokens,
			CacheRead:    rawRes.CacheRead,
			CacheWrite:   t3bCacheWrite,
			OutputTokens: rawRes.OutputTokens,
			MsgIDPrefix:  gateway.ClassifyMsgIDPrefix(rawRes.ResponseID),
			RespModel:    rawRes.ResponseModel,
			Err:          clipErr(t3bErr, 240),
		}
		v.Turns = append(v.Turns, t3bRec)
		if rawErr == nil && (rawRes.Status == 400 || rawRes.Status == 422) {
			if named := extractClaudeNamedModel(rawRes.Err, rawRes.RawBody); named != "" {
				v.PoolNamedModel = named
			}
		}
	}

	switch {
	case v.NegativeTokenJump && v.StickySigFlip:
		v.Status = "split_confirmed"
		v.Reason = fmt.Sprintf("同粘性会话同时触发输入 Token 负增长（%s=%d → %s=%d）与中途切池断签，确认为同会话跨池分流。", jumpInfo.FromLabel, jumpInfo.FromBilled, jumpInfo.ToLabel, jumpInfo.ToBilled)
	case v.NegativeTokenJump:
		v.Status = "pool_hop"
		v.Reason = fmt.Sprintf("同会话计费输入出现跨档回落（%s=%d → %s=%d，差值 %d > 150），常见于 API Key 与 OAuth 混合号池切号或选择性注入剥离，仅作观察提示不单独判假。", jumpInfo.FromLabel, jumpInfo.FromBilled, jumpInfo.ToLabel, jumpInfo.ToBilled, jumpInfo.FromBilled-jumpInfo.ToBilled)
	case v.StickySigFlip:
		v.Status = "split_confirmed"
		v.Reason = fmt.Sprintf("粘性会话 T1→T2 已建立缓存命中（cache_read=%d）且验签续轮通过，T3A 回放未篡改的 T2 签名突遭 HTTP 400 拒签，确认为中途切池。", t2Rec.CacheRead)
	case err3a != nil || t3aRec.Status != 200:
		v.Status = "skipped"
		v.Reason = skipReason("T3A", t3aRec.Status, t3aRec.Err, m3a.UsagePresent)
	default:
		v.Status = "normal"
		if v.StickyEstablished {
			v.Reason = fmt.Sprintf("三轮粘性代码审阅会话正常（T2 缓存命中 %d tok，T2→T3A 计费 %d→%d），未发现切池或负增长。", t2Rec.CacheRead, t2Rec.BilledIn, t3aRec.BilledIn)
		} else {
			v.Reason = fmt.Sprintf("三轮代码审阅会话输入计费单调正常（T1=%d → T2=%d → T3A=%d），未建立强缓存粘性或为无粘性负载均衡，按正常放行。", t1Rec.BilledIn, t2Rec.BilledIn, t3aRec.BilledIn)
		}
	}
	return v
}

func recordTurn(turn int, role string, estIn int, m gateway.Metrics, err error) TurnRecord {
	cacheWrite := m.CacheCreation5m + m.CacheCreation1h
	errText := strings.TrimSpace(m.Err)
	if err != nil && errText == "" {
		errText = err.Error()
	}
	return TurnRecord{
		Turn:         turn,
		Role:         role,
		Status:       m.Status,
		Ms:           m.Ms,
		EstIn:        estIn,
		BilledIn:     m.InputTokens + m.CacheRead + cacheWrite,
		InputTokens:  m.InputTokens,
		CacheRead:    m.CacheRead,
		CacheWrite:   cacheWrite,
		OutputTokens: m.OutputTokens,
		HasSig:       m.Signature != "",
		SigLen:       len(m.Signature),
		MsgIDPrefix:  gateway.ClassifyMsgIDPrefix(m.ResponseID),
		RespModel:    m.ResponseModel,
		Err:          clipErr(errText, 240),
	}
}

func skipReason(stage string, status int, errText string, usagePresent bool) string {
	if status == 200 && !usagePresent {
		return fmt.Sprintf("Stage 0 %s 未返回 usage 计费字段，跳过粘性判定（不计异常）。", stage)
	}
	if status == 429 || status >= 500 {
		return fmt.Sprintf("Stage 0 %s 遇到上游限流或临时错误（HTTP %d），跳过粘性判定（0 误杀）。", stage, status)
	}
	if status != 0 && status != 200 {
		return fmt.Sprintf("Stage 0 %s 返回 HTTP %d（%s），跳过粘性判定。", stage, status, clipErr(errText, 80))
	}
	if errText != "" {
		return fmt.Sprintf("Stage 0 %s 请求未完成（%s），跳过粘性判定。", stage, clipErr(errText, 80))
	}
	return fmt.Sprintf("Stage 0 %s 未完成，跳过粘性判定。", stage)
}

func extractClaudeNamedModel(errText string, rawBody []byte) string {
	texts := make([]string, 0, 3)
	if strings.TrimSpace(errText) != "" {
		texts = append(texts, errText)
	}
	if len(rawBody) > 0 {
		var obj map[string]any
		if json.Unmarshal(rawBody, &obj) == nil {
			if eObj, ok := obj["error"].(map[string]any); ok {
				if msg, ok := eObj["message"].(string); ok && strings.TrimSpace(msg) != "" {
					texts = append(texts, msg)
				}
				if meta, ok := eObj["metadata"].(map[string]any); ok {
					if raw, ok := meta["raw"].(string); ok && strings.TrimSpace(raw) != "" {
						texts = append(texts, raw)
					}
				}
			} else if msg, ok := obj["message"].(string); ok && strings.TrimSpace(msg) != "" {
				texts = append(texts, msg)
			}
		}
		texts = append(texts, string(rawBody))
	}
	for _, txt := range texts {
		for _, re := range []*regexp.Regexp{claudeCapNamedRe, claudeNamedRe, claudeNamedOnRe} {
			m := re.FindStringSubmatch(txt)
			if len(m) < 2 {
				continue
			}
			cand := strings.Trim(strings.TrimSpace(m[1]), "'\"`.,;:() ")
			cand = strings.TrimPrefix(strings.ToLower(cand), "anthropic/")
			if canon := identity.HeaderModelToCanonical(cand); canon != "" {
				return canon
			}
			if canon := identity.CanonicalClaudeID(cand); canon != "" {
				return canon
			}
		}
	}
	return ""
}

func clipErr(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}
