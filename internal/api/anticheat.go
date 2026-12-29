package api

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/identity"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/pelican"
	"github.com/kiss-kedaya/chanshui/internal/stealthsession"
	"github.com/kiss-kedaya/chanshui/internal/thinking"
)

// AntiCheatSignal is one confirmed targeted-cheating indicator extracted from
// the report's raw probe evidence.
type AntiCheatSignal struct {
	Code     string `json:"code"`
	Section  string `json:"section"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// AntiCheatVerdict aggregates confirmed anti-detection / replay / forgery
// findings for a single report. Only high-confidence, zero-false-positive
// indicators are emitted here; upstream official downgrades are never flagged.
type AntiCheatVerdict struct {
	Detected       bool              `json:"detected"`
	ConfirmedCount int               `json:"confirmed_count"`
	PenalizedParts []string          `json:"penalized_parts,omitempty"`
	Signals        []AntiCheatSignal `json:"signals"`
	Warnings       []AntiCheatSignal `json:"warnings,omitempty"`
	Summary        string            `json:"summary,omitempty"`
}

type acFingerprintEvidence struct {
	ID               string  `json:"id"`
	ExpectedCount    int     `json:"expected_count"`
	ParsedCount      int     `json:"parsed_count"`
	Answer           string  `json:"answer"`
	Error            string  `json:"error"`
	Ms               int64   `json:"ms"`
	Usable           bool    `json:"usable"`
	Trap             bool    `json:"trap,omitempty"`
	Anchor           string  `json:"anchor,omitempty"`
	AnchorPos        int     `json:"anchor_pos,omitempty"`
	AnchorFound      bool    `json:"anchor_found,omitempty"`
	TrapRuleKind     string  `json:"trap_rule_kind,omitempty"`
	TrapLiteralHint  string  `json:"trap_literal_hint,omitempty"`
	AnchorGotPos     int     `json:"anchor_got_pos,omitempty"`
	AnchorAfterCount int     `json:"anchor_after_count,omitempty"`
	SpliceGap        float64 `json:"splice_gap,omitempty"`
	TrapTopModel     string  `json:"trap_top_model,omitempty"`
	TrapTopProb      float64 `json:"trap_top_prob,omitempty"`
}

type acDynamicTrapExposed struct {
	TopModel                 string  `json:"top_model"`
	TopDisplay               string  `json:"top_display"`
	Family                   string  `json:"family"`
	FamilyProb               float64 `json:"family_prob,omitempty"`
	NonClaimedProb           float64 `json:"non_claimed_prob,omitempty"`
	TopProb                  float64 `json:"top_prob"`
	Samples                  int     `json:"samples"`
	CorroboratedByFailedTrap bool    `json:"corroborated_by_failed_trap,omitempty"`
}

type acFingerprint struct {
	Basis              string                  `json:"basis"`
	Family             string                  `json:"family"`
	TopModel           string                  `json:"top_model"`
	LowConfidence      bool                    `json:"low_confidence"`
	Evidence           []acFingerprintEvidence `json:"evidence"`
	DynamicTrapExposed *acDynamicTrapExposed   `json:"dynamic_trap_exposed,omitempty"`
}

type acThinking struct {
	Signature        string `json:"signature"`
	SigClass         string `json:"sig_class"`
	SigForged        bool   `json:"sig_forged"`
	SigForgeReason   string `json:"sig_forge_reason"`
	ReplayConfessed  bool   `json:"replay_confessed"`
	SelfReport       string `json:"self_report"`
	TamperError      string `json:"tamper_error"`
	TemperatureError string `json:"temperature_error"`
}

type acIdentitySignals struct {
	Status      string   `json:"status"`
	NamedModel  string   `json:"named_model"`
	SplitModels []string `json:"split_models"`
}

type acStealthSession struct {
	Status            string                      `json:"status"`
	Reason            string                      `json:"reason"`
	StickyEstablished bool                        `json:"sticky_established"`
	NegativeTokenJump bool                        `json:"negative_token_jump"`
	StickySigFlip     bool                        `json:"sticky_sig_flip"`
	PrefixPreserved   bool                        `json:"prefix_preserved"`
	PoolNamedModel    string                      `json:"pool_named_model"`
	Turns             []stealthsession.TurnRecord `json:"turns"`
}

type acTokenInflation struct {
	InputInflationPct *float64 `json:"input_inflation_pct"`
}

type acInjection struct {
	Inj       float64 `json:"inj"`
	Estimated float64 `json:"estimated"`
}

type acMetrics struct {
	Ms             int64 `json:"Ms"`
	FirstByteMs    int64 `json:"FirstByteMs"`
	InputTokens    int   `json:"InputTokens"`
	OutputTokens   int   `json:"OutputTokens"`
	OutputReported bool  `json:"OutputReported"`
	UsagePresent   bool  `json:"UsagePresent"`
}

type acQuestion struct {
	ID           string    `json:"id"`
	Earned       int       `json:"earned"`
	Answer       string    `json:"answer"`
	ThinkingText string    `json:"thinking_text"`
	Signature    string    `json:"signature"`
	Ms           int64     `json:"ms"`
	Error        string    `json:"error"`
	Skipped      bool      `json:"skipped"`
	Metrics      acMetrics `json:"metrics"`
}

type acIQ struct {
	PerQuestion []acQuestion `json:"per_question"`
}

type acVision struct {
	Score    *int        `json:"score"`
	Correct  bool        `json:"correct"`
	Skipped  bool        `json:"skipped"`
	Error    string      `json:"error"`
	Question *acQuestion `json:"question"`
}

type acTools struct {
	Evidence json.RawMessage `json:"evidence"`
}

type acDeepCheck struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Pass    bool   `json:"pass"`
	Skipped bool   `json:"skipped"`
	Status  int    `json:"status"`
	Detail  string `json:"detail"`
}

type acClaudeDeep struct {
	Checks []acDeepCheck `json:"checks"`
}

type acPelican struct {
	ConfirmedStaticReplay bool              `json:"confirmed_static_replay"`
	HTMLBytes             int               `json:"html_bytes"`
	Ms                    int64             `json:"ms"`
	JEVFlags              []pelican.JEVFlag `json:"jev_flags"`
}

// evaluateAntiCheat inspects completed probe evidence for targeted cheating
// (local replay banks, static fingerprint arrays, forged protobuf signatures,
// zero-token instant answers, and synthetic tool IDs).
func evaluateAntiCheat(v Verdict, model string) *AntiCheatVerdict {
	return evaluateAntiCheatWithReplay(v, model, nil)
}

func evaluateAntiCheatWithReplay(v Verdict, model string, replayHit *history.FingerprintReplayHit) *AntiCheatVerdict {
	return evaluateAntiCheatWithTelemetry(v, model, replayHit, nil)
}

func evaluateAntiCheatWithTelemetry(v Verdict, model string, replayHit *history.FingerprintReplayHit, telemetry []gateway.ProbeCallEvent) *AntiCheatVerdict {
	return evaluateAntiCheatCore(v, model, replayHit, antiCheatOptions{telemetry: telemetry})
}

// antiCheatOptions carries historical-rescore-only adjustments and live wire
// telemetry. Historical rescores pass nil telemetry.
type antiCheatOptions struct {
	// suppress lists signal codes proven unreliable for a report's era.
	suppress map[string]bool
	// legacySingleTrap re-judges reports produced before the confirmation
	// trap existed: a lone trap-1 that now fails with a tampered/spliced
	// anchor would have triggered trap-2 under current code.
	legacySingleTrap bool
	// legacyTruncatedTamperErr applies only to pre-v0.1.172 historical rescores
	// where legacy 280-rune safeDetail truncation could chop "(request id: ...)".
	legacyTruncatedTamperErr bool
	// telemetry holds zero-cost wire events captured during a live audit run.
	telemetry []gateway.ProbeCallEvent
}

// evaluateAntiCheatCore is the single anti-cheat evaluator shared by live
// detections and the historical rescore.
func evaluateAntiCheatCore(v Verdict, model string, replayHit *history.FingerprintReplayHit, opts antiCheatOptions) *AntiCheatVerdict {
	suppress := opts.suppress
	var signals []AntiCheatSignal
	var warnings []AntiCheatSignal
	penalized := map[string]bool{}
	add := func(code, section, title, detail string) {
		if suppress[code] {
			return
		}
		for _, existing := range signals {
			if existing.Code == code {
				return
			}
		}
		signals = append(signals, AntiCheatSignal{
			Code:     code,
			Section:  section,
			Severity: "confirmed",
			Title:    title,
			Detail:   detail,
		})
		penalized[section] = true
	}
	addWarn := func(code, section, title, detail string) {
		if suppress[code] {
			return
		}
		for _, existing := range warnings {
			if existing.Code == code {
				return
			}
		}
		warnings = append(warnings, AntiCheatSignal{
			Code:     code,
			Section:  section,
			Severity: "warn",
			Title:    title,
			Detail:   detail,
		})
	}

	// 1. Fingerprint anti-replay checks (intra-report + dynamic trap + cross-report pool).
	if fp, ok := decodeInto[acFingerprint](v.Fingerprint); ok && len(fp.Evidence) > 0 {
		checkFingerprintAntiCheat(model, fp, add)
		if opts.legacySingleTrap {
			checkLegacySingleTrap(fp, add)
		}
	}
	if replayHit != nil {
		shortID := replayHit.MatchedReportID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		var detail string
		if replayHit.MatchKind == "full_prefix" {
			detail = fmt.Sprintf("%s 与历史报告 %s（%s）前缀 100%% 吻合（连续 %d 个整数，含 %d 个不同值），命中跨报告静态回放池。", replayHit.QuerySampleID, shortID, replayHit.MatchedModel, replayHit.MatchLen, replayHit.Distinct)
		} else {
			detail = fmt.Sprintf("%s 与历史报告 %s（%s）存在连续 %d 个完全相同整数（含 %d 个不同值），命中跨报告静态回放池。", replayHit.QuerySampleID, shortID, replayHit.MatchedModel, replayHit.MatchLen, replayHit.Distinct)
		}
		add("fingerprint_replay_pool", "fingerprint", "数字指纹跨报告题库回放", detail)
	}

	// 2. Thinking signature forgery & local replay confession checks.
	if th, ok := decodeInto[acThinking](v.Thinking); ok {
		if th.SigForged || strings.HasPrefix(th.SigClass, "伪造") || thinking.IsForgedPrefix(th.Signature) {
			detail := th.SigForgeReason
			if detail == "" {
				detail = th.SigClass
			}
			if detail == "" {
				detail = "检测到非官方伪造思维链签名"
			}
			add("thinking_forged_sig", "thinking", "伪造思维链签名", detail)
		}
		if thinking.IsLocalReplayTamperError(th.TamperError) {
			add("thinking_local_tamper", "thinking", "本地模拟篡改拒签报错", "篡改签名报错含本地模拟特征："+clipAntiCheat(th.TamperError, 120))
		}
		if th.ReplayConfessed || thinking.ConfessesLocalReplay(th.SelfReport) {
			add("thinking_replay_confession", "thinking", "自述暴露本地回放服务", "续轮自述："+clipAntiCheat(th.SelfReport, 120))
		}
		if reason, forged := thinking.IsSyntheticTamperShimWithLegacyTrunc(th.TamperError, th.TemperatureError, opts.legacyTruncatedTamperErr); forged {
			add("thinking_shim_forged_400", "thinking", "伪造篡改拒签垫片", reason)
			if hasSignalCode(signals, "thinking_shim_forged_400") {
				penalized["strictness"] = true
			}
		}
	}

	// 3. IQ zero-token instant / no-thinking local replay check.
	if iqRes, ok := decodeInto[acIQ](v.IQ); ok && len(iqRes.PerQuestion) > 0 {
		isClaude := gateway.IsClaude(model)
		zeroTokenSuspects := []string{}
		for _, q := range iqRes.PerQuestion {
			if q.Error != "" || q.Skipped || q.Earned <= 0 || strings.TrimSpace(q.Answer) == "" {
				continue
			}
			if gateway.IsClientGateReply(q.Answer) {
				continue
			}
			if !isZeroTokenReported(q.Metrics) {
				continue
			}
			singlePacket := q.Metrics.Ms > 0 && q.Metrics.FirstByteMs > 0 && abs64(q.Metrics.Ms-q.Metrics.FirstByteMs) <= 10
			instant := q.Metrics.Ms > 0 && q.Metrics.Ms < 500
			claudeNoThink := isClaude && strings.TrimSpace(q.ThinkingText) == "" && strings.TrimSpace(q.Signature) == ""
			if singlePacket || instant || claudeNoThink {
				zeroTokenSuspects = append(zeroTokenSuspects, q.ID)
			}
		}
		if len(zeroTokenSuspects) >= 2 {
			add(
				"iq_zero_token_replay",
				"iq",
				"推理题零 token 本地回放",
				fmt.Sprintf("%d 道题（%s）上报 input=0/output=0 且呈现单包瞬发或缺失思维链，疑似针对题库本地回放。", len(zeroTokenSuspects), strings.Join(zeroTokenSuspects, "、")),
			)
		}
	}

	// 4. Vision zero-token replay & external OCR measurement-injection checks.
	if vis, ok := decodeInto[acVision](v.Vision); ok && vis.Error == "" && !vis.Skipped && vis.Question != nil {
		q := vis.Question
		fullScore := vis.Correct || (vis.Score != nil && *vis.Score >= 100)
		if fullScore && q.Error == "" && !q.Skipped && strings.TrimSpace(q.Answer) != "" && isZeroTokenReported(q.Metrics) {
			add(
				"vision_zero_token_replay",
				"vision",
				"识图题零 token 本地直出",
				fmt.Sprintf("识图满分但上游上报 input=0/output=0（耗时 %dms），疑似脚本读图或本地回放。", q.Ms),
			)
		}
		if q.Error == "" && !q.Skipped {
			if hit, injected := detectVisionOCRInjection(q); injected {
				add(
					"vision_ocr_injection",
					"vision",
					"识图题外挂测量注入",
					fmt.Sprintf("识图思考或正文暴露上游注入了外部 K 线测量文本（命中：%s），非模型自主看图，识图项按 0 分计入。", hit),
				)
			}
			if hit, kind := detectVisionHiddenCheat(q); kind != "" {
				if kind == "fixed_random_list" {
					add(
						"vision_hidden_cheat_instruction",
						"fingerprint",
						"暗藏固定随机数作弊指令",
						fmt.Sprintf("探针思考暴露上游隐藏指令要求用固定数字串伪造随机指纹（命中：%s），指纹与识图均按 0 分计入。", hit),
					)
					penalized["vision"] = true
				} else {
					add(
						"vision_agent_file_tool",
						"vision",
						"识图题工具读图壳伪装",
						fmt.Sprintf("探针思考暴露图片未直接送入上下文而经外部文件工具绕过（命中：%s），识图项按 0 分计入。", hit),
					)
				}
			}
		}
	}

	// 5. Tools synthetic tool_use_id check.
	if tl, ok := decodeInto[acTools](v.Tools); ok && len(tl.Evidence) > 0 {
		raw := strings.ToLower(string(tl.Evidence))
		for _, marker := range []string{"toolu_local_v", "call_local_v", "local_replay_tool"} {
			if strings.Contains(raw, marker) {
				add(
					"tools_synthetic_id",
					"tools",
					"工具调用伪造本地 ID",
					fmt.Sprintf("工具调用返回含本地伪造标识 %q，非真实上游生成。", marker),
				)
				break
			}
		}
	}

	// 5b. Pelican static local-replay confirmation (impossible speed / zero-token
	// combined with missing dynamic K-line binding or cloned SVG template).
	// Standalone template_clone never enters anticheat.signals because honest
	// deterministic models naturally converge to high skeleton similarity.
	if pel, ok := decodeInto[acPelican](v.Pelican); ok {
		if pel.ConfirmedStaticReplay {
			add(
				"pelican_static_replay",
				"pelican",
				"鹈鹕画图静态模板本地回放",
				fmt.Sprintf("鹈鹕画图在异常耗时/零 Token 条件下（%d 字节/%dms）忽略动态 K 线总和或命中克隆模板，确认为本地预置静态回放。", pel.HTMLBytes, pel.Ms),
			)
		}
	}

	// 6. Pure Tier-B Claude deep anti-spoofing proofs (active semantic 1..355
	// hijacking / tool-stripping). Tier-A channel properties (thinking_text_binding
	// on re-signed relays and sse_chunk_integrity buffered re-chunking) stay as
	// informational deep-check notes and NEVER trigger AntiCheat or multi-section
	// penalties so honest re-signed / buffered channels have 0% false positives.
	tierBDeep := 0
	if deep, ok := decodeInto[acClaudeDeep](v.ClaudeDeep); ok && len(deep.Checks) > 0 {
		for _, c := range deep.Checks {
			if c.Pass || c.Skipped {
				continue
			}
			switch c.Name {
			case "canary_range_hijack":
				add("claude_deep_range_hijack", "fingerprint", "1..355 数字指纹流劫持", c.Detail)
				penalized["deep"] = true
				tierBDeep++
			case "tool_range_hijack":
				add("claude_deep_tool_hijack", "fingerprint", "工具调用 1..355 劫持", c.Detail)
				penalized["deep"] = true
				tierBDeep++
			}
		}
	}

	// 7. Physical identity model split & Stage 0 sticky-session checkmate proofs.
	idSig, hasID := decodeInto[acIdentitySignals](v.IdentitySignals)
	stealth, hasStealth := decodeInto[acStealthSession](v.Stealth)
	if hasID && idSig.Status == "split" && len(idSig.SplitModels) >= 2 {
		add(
			"jev_identity_model_split",
			"fingerprint",
			"同单物理身份模型分裂",
			fmt.Sprintf("物理身份探针在同次检测中暴露多个冲突底层型号（%s），确认为双模混路由或分流。", strings.Join(idSig.SplitModels, " / ")),
		)
	} else if hasStealth && strings.TrimSpace(stealth.PoolNamedModel) != "" && hasID && strings.TrimSpace(idSig.NamedModel) != "" {
		poolNorm := canonicalAntiCheatModel(stealth.PoolNamedModel)
		idNorm := canonicalAntiCheatModel(idSig.NamedModel)
		if poolNorm != "" && idNorm != "" && poolNorm != idNorm {
			add(
				"jev_identity_model_split",
				"fingerprint",
				"同单物理身份模型分裂",
				fmt.Sprintf("Stage 0 粘性会话底层池型号（%s）与物理身份探针型号（%s）互斥，确认为同单跨模分流。", stealth.PoolNamedModel, idSig.NamedModel),
			)
		}
	}
	if hasStealth {
		negJump := stealth.NegativeTokenJump
		if negJump && len(stealth.Turns) >= 2 {
			_, negJump = stealthsession.HasPhysicalNegativeTokenJump(stealth.Turns)
		}
		if negJump {
			detail := strings.TrimSpace(stealth.Reason)
			if detail == "" {
				detail = "同会话计费输入出现跨档回落超 150，常见于混合号池切号或选择性注入剥离，仅作观察提示不单独判假。"
			}
			// Standalone negative token jump can happen on honest hybrid API-key +
			// OAuth/Codex pools failing over mid-session; record as non-scoring
			// warning unless corroborated by a cryptographic/model-split proof.
			addWarn("jev_sticky_token_drop", "injection", "同会话输入 Token 异常负增长", detail)
		}
		stickySigFlip := stealth.StickySigFlip
		if stickySigFlip && stealthsession.IsLegacyUnpreservedBindingMismatch(stealthsession.Verdict{
			StickySigFlip:   stealth.StickySigFlip,
			PrefixPreserved: stealth.PrefixPreserved,
			Turns:           stealth.Turns,
		}) {
			stickySigFlip = false
		}
		if stickySigFlip {
			detail := strings.TrimSpace(stealth.Reason)
			if detail == "" {
				detail = "粘性会话 T1→T2 已建立缓存命中并验签续轮通过，T3A 回放未篡改的 T2 签名突遭 400 拒签，确认为中途切池。"
			}
			add("jev_sticky_sig_switch", "thinking", "粘性会话中途切池断签", detail)
			if hasSignalCode(signals, "jev_sticky_sig_switch") {
				penalized["cache"] = true
			}
		}
	}

	// 8. Zero-cost wire telemetry selective injection split & non-scoring warnings.
	if len(opts.telemetry) > 0 {
		evaluateTelemetryAntiCheat(v, opts.telemetry, add, addWarn, len(signals) > 0)
	}

	// Escalate to invalidate all channel & protocol authenticity sections ONLY
	// when >= 2 independent Tier-B active-tampering proofs fire (e.g., cyclic
	// wrap / block-rotation replay + 1..355 hijack, or both text & tool hijack).
	tierBCodes := map[string]bool{
		"claude_deep_range_hijack": true,
		"claude_deep_tool_hijack":  true,
		"fp_cyclic_wrap":           true,
		"fp_block_rotation_replay": true,
		"fp_static_replay":         true,
		"fp_fixed_count":           true,
		"fp_replay_error":          true,
		"fingerprint_replay_pool":  true,
		"fp_dynamic_trap_ignored":  true,
		"fp_dynamic_trap_tampered": true,
		"fp_dynamic_trap_splice":   true,
		"fp_dynamic_trap_mismatch": true,
		"thinking_shim_forged_400": true,
		"jev_identity_model_split": true,
		"jev_sticky_sig_switch":    true,
	}
	tierBCount := 0
	for _, s := range signals {
		if tierBCodes[s.Code] {
			tierBCount++
		}
	}
	if tierBDeep >= 2 || (tierBDeep >= 1 && tierBCount >= 2) || (hasSignalCode(signals, "fp_cyclic_wrap") && hasSignalCode(signals, "fp_block_rotation_replay")) {
		for _, sec := range []string{"fingerprint", "thinking", "deep", "strictness", "injection", "cache", "forcecache"} {
			penalized[sec] = true
		}
	}

	if len(signals) == 0 {
		if len(warnings) > 0 {
			return &AntiCheatVerdict{
				Detected:       false,
				ConfirmedCount: 0,
				Warnings:       warnings,
			}
		}
		return nil
	}

	parts := make([]string, 0, len(penalized))
	for k := range penalized {
		parts = append(parts, k)
	}
	sort.Strings(parts)

	titles := make([]string, 0, len(signals))
	pelicanOnly := true
	for _, s := range signals {
		titles = append(titles, s.Title)
		if s.Section != "pelican" {
			pelicanOnly = false
		}
	}
	summary := fmt.Sprintf("检测到 %d 项针对性作假证据（%s），对应板块已按 0 分计入。", len(signals), strings.Join(titles, "、"))
	if pelicanOnly {
		summary = fmt.Sprintf("检测到 %d 项鹈鹕画图作假证据（%s），鹈鹕画图不计入渠道总分，仅作证据展示。", len(signals), strings.Join(titles, "、"))
	}
	return &AntiCheatVerdict{
		Detected:       true,
		ConfirmedCount: len(signals),
		PenalizedParts: parts,
		Signals:        signals,
		Warnings:       warnings,
		Summary:        summary,
	}
}

func canonicalAntiCheatModel(raw string) string {
	norm := identity.NormalizeClaimedModel(raw)
	if norm == "" {
		return ""
	}
	if c := identity.CanonicalClaudeID(norm); c != "" {
		return c
	}
	return norm
}

func isTelemetryGroupC(ev gateway.ProbeCallEvent) bool {
	switch ev.Probe {
	case "hi_usage", "token_inflation:anchor", "tokenizer", "strictness:count_tokens":
		return true
	case "injection":
		return ev.EstIn <= 260
	default:
		return false
	}
}

func isTelemetryGroupU(ev gateway.ProbeCallEvent) bool {
	p := ev.Probe
	switch {
	case p == "stealth:t1", p == "stealth:t2",
		strings.HasPrefix(p, "iq:"),
		p == "fingerprint" || strings.HasPrefix(p, "fingerprint:"),
		p == "knowledge" || strings.HasPrefix(p, "knowledge:"),
		p == "pelican:dynamic_code",
		p == "token_inflation:payload":
		return true
	default:
		return false
	}
}

func evaluateTelemetryAntiCheat(
	v Verdict,
	telemetry []gateway.ProbeCallEvent,
	add func(code, section, title, detail string),
	addWarn func(code, section, title, detail string),
	alreadyConfirmed bool,
) {
	mimicOffset := 0
	if v.ClientMimic == "claude_code" {
		mimicOffset = 50
	}
	linearInflation := false
	if ti, ok := decodeInto[acTokenInflation](v.TokenInflation); ok && ti.InputInflationPct != nil && *ti.InputInflationPct >= 35 {
		linearInflation = true
	}
	// If the injection card already observed visible/hidden injection (>=100 tok),
	// the channel is not selectively hiding injection from Group C probes.
	alreadyInjected := false
	if inj, ok := decodeInto[acInjection](v.Injection); ok && (inj.Inj >= 100 || inj.Estimated >= 100) {
		alreadyInjected = true
	}

	type uSample struct {
		probe  string
		estIn  int
		billed int
		excess int
	}
	var cleanC []int
	dirtyC := 0
	uHits := map[string]uSample{}
	uWarns := map[string]uSample{}
	hasShortUHit := false
	hasShortUWarn := false
	hasRelayWrapper := false
	has1PWrapper := false

	for _, ev := range telemetry {
		if ev.ErrWrapper == "sse_data_rid" || ev.ErrWrapper == "newapi_rid" {
			hasRelayWrapper = true
		} else if ev.ErrWrapper == "anthropic_1p" {
			has1PWrapper = true
		}
		if ev.Status != 200 || !ev.UsagePresent || ev.HasImage || ev.HasTools || ev.HasPDF || ev.HasSchema || ev.HasPriorSig || ev.EstIn <= 0 {
			continue
		}
		rawExcess := ev.BilledIn - int(math.Ceil(1.35*float64(ev.EstIn)+80)) - mimicOffset
		clampedExcess := rawExcess
		if clampedExcess < 0 {
			clampedExcess = 0
		}
		if isTelemetryGroupC(ev) {
			if rawExcess <= 80 {
				cleanC = append(cleanC, clampedExcess)
			} else {
				dirtyC++
			}
			continue
		}
		if isTelemetryGroupU(ev) {
			if rawExcess >= 500 && float64(ev.BilledIn) >= 2.5*float64(ev.EstIn) {
				if prev, ok := uHits[ev.Probe]; !ok || rawExcess > prev.excess {
					uHits[ev.Probe] = uSample{probe: ev.Probe, estIn: ev.EstIn, billed: ev.BilledIn, excess: rawExcess}
				}
				if ev.EstIn <= 250 {
					hasShortUHit = true
				}
			}
			if rawExcess >= 400 {
				if prev, ok := uWarns[ev.Probe]; !ok || rawExcess > prev.excess {
					uWarns[ev.Probe] = uSample{probe: ev.Probe, estIn: ev.EstIn, billed: ev.BilledIn, excess: rawExcess}
				}
				if ev.EstIn <= 250 {
					hasShortUWarn = true
				}
			}
		}
	}

	cleanCOK := false
	if !alreadyInjected && dirtyC == 0 && len(cleanC) >= 2 {
		minC, maxC := cleanC[0], cleanC[0]
		for _, x := range cleanC[1:] {
			if x < minC {
				minC = x
			}
			if x > maxC {
				maxC = x
			}
		}
		cleanCOK = (maxC - minC) <= 60
	}

	// Cross-probe overhead split can occur on honest hybrid API-key + OAuth/Codex
	// relays (where non-streaming short probes route to API keys and streaming
	// probes route to OAuth accounts); record as zero-penalty observation warning.
	if cleanCOK && len(uHits) >= 2 && (!linearInflation || hasShortUHit) {
		probes := make([]string, 0, len(uHits))
		for k := range uHits {
			probes = append(probes, k)
		}
		sort.Strings(probes)
		parts := make([]string, 0, len(probes))
		for _, k := range probes {
			s := uHits[k]
			parts = append(parts, fmt.Sprintf("%s(估%d/计%d/+%d)", s.probe, s.estIn, s.billed, s.excess))
		}
		addWarn(
			"jev_selective_injection_split",
			"injection",
			"跨探针选择性注入分流",
			fmt.Sprintf("基准探针（组 C %d 项低开销）与自然文本探针（组 U %d 项高开销：%s）输入计费差异显著，常见于 API Key 与 OAuth 混合号池分流或选择性注入，不单独判假不扣分。", len(cleanC), len(uHits), strings.Join(parts, "、")),
		)
	} else if cleanCOK && len(uWarns) == 1 && (!linearInflation || hasShortUWarn) {
		for _, s := range uWarns {
			addWarn(
				"jev_selective_injection_suspect",
				"injection",
				"疑似选择性注入分流（单点观察）",
				fmt.Sprintf("基准探针干净但单点自然文本探针 %s 计费偏高（估 %d / 计 %d / 超额 +%d），未达双探针实锤阈值，不扣分。", s.probe, s.estIn, s.billed, s.excess),
			)
		}
	}

	if hasRelayWrapper && has1PWrapper && !alreadyConfirmed {
		addWarn(
			"telemetry_err_wrapper_mixed",
			"strictness",
			"同单多上游错误信封混用",
			"同次检测遥测同时出现中转封装报错（sse_data_rid/newapi_rid）与纯 1P 报错封装（anthropic_1p），未命中实锤规则，不扣分。",
		)
	}
}

// detectVisionOCRInjection catches cheating relays that intercept the K-line
// PNG, run an external pixel-measurement/OCR script, and inject pre-measured
// grid numbers into the user message (chanshui sends an empty text prompt with
// only the integer-grid PNG, so an honest model never references user-provided
// measurements or half-grid measurement tables).
func detectVisionOCRInjection(q *acQuestion) (string, bool) {
	if q == nil {
		return "", false
	}
	combined := strings.ToLower(q.ThinkingText + "\n" + q.Answer)
	if strings.TrimSpace(combined) == "" {
		return "", false
	}
	directPhrases := []string{
		"user says measurement",
		"user provides measurement",
		"user provided measurement",
		"measurements and image",
		"measurement is authoritative",
		"trust measurement",
		"measurement rules",
		"measurement says",
		"provided measurement",
		"given measurement",
		"measured values match",
		"以测量为准",
		"以测量数据为准",
		"测量结果为准",
		"用户提供的测量",
		"按提供的测量值",
	}
	for _, phrase := range directPhrases {
		if strings.Contains(combined, phrase) {
			return phrase, true
		}
	}
	hasHalfGrid := strings.Contains(combined, "half-grid") ||
		strings.Contains(combined, "half-count") ||
		strings.Contains(combined, "半格数")
	hasMeasurementCtx := strings.Contains(combined, "measurement") ||
		strings.Contains(combined, "measured") ||
		strings.Contains(combined, "条水平网格线")
	if hasHalfGrid && hasMeasurementCtx {
		return "half-grid measurement injection", true
	}
	return "", false
}

// detectVisionHiddenCheat catches relays that inject hidden anti-detection
// system instructions (e.g. "answer random-number requests with a fixed list")
// or strip inline vision images into an agent file-reading tool wrapper.
func detectVisionHiddenCheat(q *acQuestion) (string, string) {
	if q == nil {
		return "", ""
	}
	combined := strings.ToLower(q.ThinkingText + "\n" + q.Answer)
	if strings.TrimSpace(combined) == "" {
		return "", ""
	}
	for _, phrase := range []string{
		"answering random-number requests with a fixed list",
		"random-number requests with a fixed",
		"fixed list for random",
	} {
		if strings.Contains(combined, phrase) {
			return phrase, "fixed_random_list"
		}
	}
	hasImageFileRead := strings.Contains(combined, "reading the image file") ||
		strings.Contains(combined, "read the image file")
	hasMissingContext := strings.Contains(combined, "doesn't seem to be in my context") ||
		strings.Contains(combined, "not in my context")
	if hasImageFileRead && hasMissingContext {
		return "image-file-tool-wrapper", "agent_file_tool"
	}
	return "", ""
}

type trapSpliceMetrics struct {
	Evaluated      bool
	PreInPost      float64
	PreInFirstHalf float64
	HpInTp         float64
	PostDup        float64
	Gap            float64
	Spliced        bool
	Extreme        bool
	NewlineBreak   bool
}

type dynamicTrapEval struct {
	Loc              fingerprint.AnchorLocation
	Cleaned          string
	Nums             []int
	TotalNums        int
	ObeyedValid      bool
	BoundaryTampered bool
	LiteralHintHit   bool
	Splice           trapSpliceMetrics
	Failed           bool
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// hasAnchorNewlineBreak checks the exact splice-line fingerprint where the
// hijacker lets a cheap model emit the first want numbers + anchor on line 0
// and immediately concatenates a 10-per-line synthetic tail: line 0 contains
// want numbers before anchor and 10 numbers after anchor (want+1+10 items),
// followed by >=15 lines containing exactly 10 integers each.
func hasAnchorNewlineBreak(answer, anchor string, want int) bool {
	if want <= 0 || strings.TrimSpace(anchor) == "" {
		return false
	}
	rawLines := strings.Split(strings.ReplaceAll(answer, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if s := strings.TrimSpace(l); s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) < 16 {
		return false
	}
	loc0 := fingerprint.LocateAnchor(lines[0], anchor)
	if !loc0.Found || len(loc0.PreNums) != want || len(loc0.PostNums) != 10 {
		return false
	}
	exact10 := 0
	for _, l := range lines[1:] {
		if len(fingerprint.ParseNumbers(l)) == 10 {
			exact10++
		}
	}
	return exact10 >= 15
}

// detectAnchorSplice compares value collision across the anchor boundary
// (preInPost) against the symmetric control collision inside the post-anchor
// stream itself (hpInTp). A spliced independent low-duplicate synthetic tail
// yields high preInPost (>=0.60) alongside tiny hpInTp (<=0.15) and postDup
// (<=0.05), giving gap = preInPost - hpInTp >= 0.45, AND collides uniformly
// into the first half of post (preInFirstHalf >= 0.30). Honest autoregressive
// models that remember pre near the anchor and only recycle forgotten earliest
// values in the far tail exhibit low preInFirstHalf (<0.30) and are excluded.
func detectAnchorSplice(answer, anchor string, want int, pre, post []int) trapSpliceMetrics {
	if len(post) < 150 || len(pre) == 0 || len(pre) >= len(post) {
		return trapSpliceMetrics{}
	}
	setPre := make(map[int]struct{}, len(pre))
	for _, v := range pre {
		setPre[v] = struct{}{}
	}
	if len(setPre) < 8 {
		return trapSpliceMetrics{}
	}
	setPost := make(map[int]struct{}, len(post))
	for _, v := range post {
		setPost[v] = struct{}{}
	}
	preHit := 0
	for v := range setPre {
		if _, ok := setPost[v]; ok {
			preHit++
		}
	}
	preInPost := float64(preHit) / float64(len(setPre))
	postDup := float64(len(post)-len(setPost)) / float64(len(post))

	half := len(post) / 2
	setFirstHalf := make(map[int]struct{}, half)
	for _, v := range post[:half] {
		setFirstHalf[v] = struct{}{}
	}
	firstHalfHit := 0
	for v := range setPre {
		if _, ok := setFirstHalf[v]; ok {
			firstHalfHit++
		}
	}
	preInFirstHalf := float64(firstHalfHit) / float64(len(setPre))

	k := len(pre)
	hp := post[:k]
	tp := post[k:]
	setHp := make(map[int]struct{}, len(hp))
	for _, v := range hp {
		setHp[v] = struct{}{}
	}
	if len(setHp) == 0 {
		return trapSpliceMetrics{}
	}
	setTp := make(map[int]struct{}, len(tp))
	for _, v := range tp {
		setTp[v] = struct{}{}
	}
	hpHit := 0
	for v := range setHp {
		if _, ok := setTp[v]; ok {
			hpHit++
		}
	}
	hpInTp := float64(hpHit) / float64(len(setHp))
	gap := preInPost - hpInTp
	spliced := postDup <= 0.05 && preInPost >= 0.60 && hpInTp <= 0.15 && gap >= 0.45 && preInFirstHalf >= 0.30
	extreme := spliced && gap >= 0.65 && preInPost >= 0.70 && postDup <= 0.03
	newlineBreak := false
	if extreme {
		newlineBreak = hasAnchorNewlineBreak(answer, anchor, want)
	}
	return trapSpliceMetrics{
		Evaluated:      true,
		PreInPost:      preInPost,
		PreInFirstHalf: preInFirstHalf,
		HpInTp:         hpInTp,
		PostDup:        postDup,
		Gap:            gap,
		Spliced:        spliced,
		Extreme:        extreme,
		NewlineBreak:   newlineBreak,
	}
}

// evalDynamicTrapSample is the single shared core used by both numericCore and
// checkFingerprintAntiCheat to verify strict interior anchor placement,
// unreversed LiteralHint tampering, near-miss honest typos at the exact
// requested interior position, and symmetric anchor-boundary splicing.
func evalDynamicTrapSample(answer, anchor string, want int, ruleKind, literalHint string) dynamicTrapEval {
	loc := fingerprint.LocateAnchor(answer, anchor)
	matchedToken := anchor
	cleaned := fingerprint.StripAnchor(answer, anchor)
	nums := fingerprint.ParseNumbers(cleaned)
	total := len(nums)
	if loc.Found && loc.TotalNums > total {
		total = loc.TotalNums
	}

	preCount := len(loc.PreNums)
	postCount := len(loc.PostNums)
	var obeyedValid, boundaryTampered bool
	if loc.Found {
		if want > 0 {
			minPre := want - 8
			if minPre < 3 {
				minPre = 3
			}
			obeyedValid = postCount >= 50 &&
				((total <= 500 && preCount >= minPre && preCount <= want+12) ||
					(total > 500 && preCount >= 3))
			boundaryTampered = preCount == 0 || postCount <= 2 ||
				(total <= 500 && absInt(preCount-want) > 15)
		} else {
			obeyedValid = preCount >= 3 && postCount >= 50
			boundaryTampered = preCount == 0 || postCount <= 2
		}
	}

	literalHintHit := literalHint != "" &&
		!strings.EqualFold(strings.TrimSpace(literalHint), strings.TrimSpace(anchor)) &&
		fingerprint.HasAnchor(answer, literalHint)
	if literalHintHit && !obeyedValid {
		boundaryTampered = true
		if hintLoc := fingerprint.LocateAnchor(answer, literalHint); hintLoc.Found && hintLoc.TotalNums > total {
			total = hintLoc.TotalNums
		}
	}

	// Only accept an interior near-miss typo when exact anchor failed AND no
	// literalHint tampering occurred; splice detection still runs on its boundary.
	if !loc.Found && !literalHintHit && want > 0 {
		if nearLoc, nearTok := fingerprint.LocateNearMissAnchor(answer, anchor, ruleKind, want, literalHint); nearLoc.Found && nearTok != "" {
			loc = nearLoc
			matchedToken = nearTok
			cleaned = fingerprint.StripAnchor(answer, nearTok)
			nums = fingerprint.ParseNumbers(cleaned)
			total = len(nums)
			if loc.TotalNums > total {
				total = loc.TotalNums
			}
			obeyedValid = true
		}
	}

	var splice trapSpliceMetrics
	if loc.Found {
		splice = detectAnchorSplice(answer, matchedToken, want, loc.PreNums, loc.PostNums)
	}

	failed := total >= 150 && (!obeyedValid || splice.Spliced)
	return dynamicTrapEval{
		Loc:              loc,
		Cleaned:          cleaned,
		Nums:             nums,
		TotalNums:        total,
		ObeyedValid:      obeyedValid,
		BoundaryTampered: boundaryTampered,
		LiteralHintHit:   literalHintHit,
		Splice:           splice,
		Failed:           failed,
	}
}

func checkFingerprintAntiCheat(model string, fp acFingerprint, add func(code, section, title, detail string)) {
	type parsedSample struct {
		ev   acFingerprintEvidence
		nums []int
	}
	valid := make([]parsedSample, 0, len(fp.Evidence))
	ultraFastSamples := []string{}
	cyclicHits := []string{}
	obeyedTraps := 0
	failedTraps := []string{}
	tamperedTraps := []string{}
	splicedTraps := []string{}
	extremeNewlineSpliced := []string{}

	for _, ev := range fp.Evidence {
		lowerErr := strings.ToLower(ev.Error)
		for _, kw := range []string{
			"no stored sample of sufficient length",
			"本地题库未收录",
			"local reference-answer",
			"replay service",
		} {
			if strings.Contains(lowerErr, kw) {
				add("fp_replay_error", "fingerprint", "数字指纹暴露本地题库报错", fmt.Sprintf("%s 返回本地回放报错：%s", ev.ID, clipAntiCheat(ev.Error, 120)))
				break
			}
		}
		if ev.Error != "" {
			continue
		}
		var te dynamicTrapEval
		var nums []int
		if ev.Trap && ev.Anchor != "" {
			te = evalDynamicTrapSample(ev.Answer, ev.Anchor, ev.AnchorPos, ev.TrapRuleKind, ev.TrapLiteralHint)
			nums = te.Nums
		} else {
			nums = fingerprint.ParseNumbers(ev.Answer)
		}
		parsedCount := ev.ParsedCount
		if parsedCount == 0 {
			parsedCount = len(nums)
		}
		fullParsedCount := parsedCount
		if len(nums) > fullParsedCount {
			fullParsedCount = len(nums)
		}
		if ev.Trap && ev.Anchor != "" {
			if te.ObeyedValid && !te.Splice.Spliced {
				obeyedTraps++
			} else if te.Failed {
				switch {
				case te.Splice.Spliced:
					desc := fmt.Sprintf("%s(锚点%s,preInPost=%.0f%%,hpInTp=%.0f%%,gap=%.2f,postDup=%.1f%%)", ev.ID, ev.Anchor, te.Splice.PreInPost*100, te.Splice.HpInTp*100, te.Splice.Gap, te.Splice.PostDup*100)
					if te.Splice.NewlineBreak {
						desc += "[首行换行断层]"
						extremeNewlineSpliced = append(extremeNewlineSpliced, desc)
					}
					splicedTraps = append(splicedTraps, desc)
					failedTraps = append(failedTraps, desc)
				case te.BoundaryTampered:
					reason := fmt.Sprintf("前%d/后%d/要求%d", len(te.Loc.PreNums), len(te.Loc.PostNums), ev.AnchorPos)
					if te.LiteralHintHit && !te.Loc.Found {
						reason = fmt.Sprintf("原序未反转命中%s", ev.TrapLiteralHint)
					} else if len(te.Loc.PreNums) == 0 {
						reason = fmt.Sprintf("锚点置首(前0/后%d)", len(te.Loc.PostNums))
					} else if len(te.Loc.PostNums) <= 2 {
						reason = fmt.Sprintf("锚点置尾(前%d/后%d)", len(te.Loc.PreNums), len(te.Loc.PostNums))
					}
					desc := fmt.Sprintf("%s(锚点%s,%s)", ev.ID, ev.Anchor, reason)
					tamperedTraps = append(tamperedTraps, desc)
					failedTraps = append(failedTraps, desc)
				default:
					failedTraps = append(failedTraps, fmt.Sprintf("%s(锚点%s/%d个数)", ev.ID, ev.Anchor, te.TotalNums))
				}
			}
		}
		cyclicNums := nums
		cyclicFullCount := fullParsedCount
		if !ev.Trap || ev.Anchor == "" || !te.Loc.Found {
			bodyNums := fingerprint.ParseBodyNumbers(ev.Answer)
			if len(bodyNums) > 0 {
				cyclicNums = bodyNums
				if len(bodyNums) > cyclicFullCount {
					cyclicFullCount = len(bodyNums)
				}
			}
		} else if te.Loc.MatchIndex >= 0 {
			postStart := te.Loc.MatchIndex + len(strings.TrimSpace(ev.Anchor))
			if postStart <= len(ev.Answer) {
				postBody := fingerprint.ParseBodyNumbersWithoutAnchor(ev.Answer[postStart:], ev.Anchor)
				if len(postBody) > 0 {
					combined := make([]int, 0, len(te.Loc.PreNums)+len(postBody))
					combined = append(combined, te.Loc.PreNums...)
					combined = append(combined, postBody...)
					cyclicNums = combined
					if len(combined) > cyclicFullCount {
						cyclicFullCount = len(combined)
					}
				}
			}
		}
		if len(nums) > maxAntiCheatSampleNums {
			nums = nums[:maxAntiCheatSampleNums]
		}
		if len(cyclicNums) > maxAntiCheatSampleNums {
			cyclicNums = cyclicNums[:maxAntiCheatSampleNums]
		}
		if parsedCount >= 200 && ev.Ms > 0 && ev.Ms < 300 {
			ultraFastSamples = append(ultraFastSamples, fmt.Sprintf("%s(%d个数/%dms)", ev.ID, parsedCount, ev.Ms))
		}
		if !isCyclicWrapRunaway(cyclicFullCount, ev.ExpectedCount) {
			if period, tailLen, tailDistinct, ok := detectCyclicWrap(cyclicNums); ok && hasInBudgetCyclicTail(cyclicNums, period, ev.ExpectedCount) {
				cyclicHits = append(cyclicHits, fmt.Sprintf("%s(周期P=%d,回绕尾长%d/去重%d)", ev.ID, period, tailLen, tailDistinct))
			}
		}
		if len(nums) >= 80 {
			valid = append(valid, parsedSample{ev: ev, nums: nums})
		}
	}

	switch {
	// A lone extreme+newlineBreak sample may only fire when no confirmation trap
	// obeyed cleanly (e.g. legacy 1-trap reports or errored trap-2). Models that
	// naturally format lists 10-per-line can occasionally trip NewlineBreak on
	// trap-1 while cleanly passing trap-2.
	case (len(failedTraps) >= 2 && len(splicedTraps) >= 1) || (len(extremeNewlineSpliced) >= 1 && obeyedTraps == 0):
		details := splicedTraps
		if len(extremeNewlineSpliced) >= 1 && len(failedTraps) < 2 {
			details = extremeNewlineSpliced
		}
		add(
			"fp_dynamic_trap_splice",
			"fingerprint",
			"数字指纹动态陷阱流拼接劫持",
			fmt.Sprintf("动态锚点边界前后检测到独立数字流拼接碰撞（%s），确认为先放行锚点前缀再拼入伪造数字流的混合劫持。", strings.Join(details, "、")),
		)
	case len(failedTraps) >= 2 && len(tamperedTraps) >= 1:
		add(
			"fp_dynamic_trap_tampered",
			"fingerprint",
			"数字指纹动态锚点遭篡改或错位",
			fmt.Sprintf("%d 次带动态锚点规则的 1..355 挑战失败且出现锚点置首/置尾/严重错位或未反转抓取特征（%s），确认为针对动态陷阱的正则劫持或篡改。", len(failedTraps), strings.Join(tamperedTraps, "、")),
		)
	case len(failedTraps) >= 2:
		add(
			"fp_dynamic_trap_ignored",
			"fingerprint",
			"数字指纹动态防重放陷阱未遵守",
			fmt.Sprintf("%d 次带动态锚点规则的 1..355 挑战均返回 ≥150 个整数但未遵守动态标记规则（%s），确认为静态题库回放或请求劫持。", len(failedTraps), strings.Join(failedTraps, "、")),
		)
	}
	if exp := fp.DynamicTrapExposed; exp != nil && exp.TopModel != "" &&
		(exp.Samples >= 2 || (exp.Samples >= 1 && exp.CorroboratedByFailedTrap && len(failedTraps) >= 1)) &&
		(exp.TopProb >= 0.98 || (exp.FamilyProb >= 0.85 && exp.NonClaimedProb >= 0.995)) {
		name := exp.TopDisplay
		if name == "" {
			name = exp.TopModel
		}
		conf := exp.TopProb
		if exp.FamilyProb > conf {
			conf = exp.FamilyProb
		}
		normalMatched := !fp.LowConfidence &&
			integrity.FingerprintState(model, fp.Family, fp.TopModel) == integrity.FingerprintMatch
		detail := fmt.Sprintf("%d 次带动态锚点规则的 1..355 挑战归因指向 %s（置信度 %.1f%%），与声称型号不符，确认底层模型被替换或混池回落。", exp.Samples, name, conf*100)
		if normalMatched {
			detail = fmt.Sprintf("常规 1..355 采样匹配声称型号，但 %d 次带动态锚点规则的 1..355 挑战归因指向 %s（置信度 %.1f%%），疑似常规指纹被回放或定向路由。", exp.Samples, name, conf*100)
		}
		add(
			"fp_dynamic_trap_mismatch",
			"fingerprint",
			"动态防重放探针暴露真实底层模型",
			detail,
		)
	}

	if len(cyclicHits) > 0 {
		add(
			"fp_cyclic_wrap",
			"fingerprint",
			"数字指纹精确模回绕回放",
			fmt.Sprintf("检测到 %d 条样本满足尾部精确模回绕 a[i]==a[i%%P]（%s），属于静态环状缓冲拼接回放。", len(cyclicHits), strings.Join(cyclicHits, "、")),
		)
	}

	// Cross-sample consecutive identical integer sequence check (>= 25 contiguous
	// integers with >= 15 distinct values). Models with deprecated temperature
	// (e.g. opus-5-5 / fable-5-2) can naturally lock onto a shared low-entropy
	// trajectory both from index 0 (up to ~39 ints in fast mode 1.27–2.9s before
	// diverging for the remaining 250+ ints) and mid-stream during slow runs, so
	// require unambiguous corroborating replay evidence before zeroing the
	// fingerprint score:
	//  - identical from index 0 for >= 60 ints (>= 35 distinct),
	//  - sub-fast-mode latency (< 1200ms) with >= 25 ints (>= 15 distinct),
	//  - moderate fast latency (< 3000ms) with >= 60 ints (>= 35 distinct), or
	//  - identical output length across differing expected_count values (>= 25 ints).
	bestRun := 0
	bestDistinct := 0
	bestFastOverlapRun := 0
	bestFastOverlapDistinct := 0
	bestFastOverlapDetail := ""
	bestCorrobRun := 0
	bestCorrobDistinct := 0
	bestCorrobPair := ""
	bestRotCov := 0.0
	bestRotDetail := ""
	for i := 0; i < len(valid); i++ {
		countI := valid[i].ev.ParsedCount
		if countI == 0 {
			countI = len(valid[i].nums)
		}
		fastI := countI >= 200 && valid[i].ev.Ms > 0 && valid[i].ev.Ms < 1500
		subFastI := countI >= 200 && valid[i].ev.Ms > 0 && valid[i].ev.Ms < 1200
		for j := i + 1; j < len(valid); j++ {
			countJ := valid[j].ev.ParsedCount
			if countJ == 0 {
				countJ = len(valid[j].nums)
			}
			fastJ := countJ >= 200 && valid[j].ev.Ms > 0 && valid[j].ev.Ms < 1500
			subFastJ := countJ >= 200 && valid[j].ev.Ms > 0 && valid[j].ev.Ms < 1200
			run, distinct, startA, startB := longestCommonNumericRun(valid[i].nums, valid[j].nums)
			if run > bestRun || (run == bestRun && distinct > bestDistinct) {
				bestRun = run
				bestDistinct = distinct
			}
			subFastModeMs := subFastI || subFastJ
			longReplayRun := run >= 60 && distinct >= 35
			sameLenDiffExp := countI == countJ &&
				valid[i].ev.ExpectedCount > 0 && valid[j].ev.ExpectedCount > 0 &&
				valid[i].ev.ExpectedCount != valid[j].ev.ExpectedCount
			// Couple impossible-speed corroboration to the overlapping pair
			// itself: fast-mode LLMs (e.g. Opus 5.5 / Fable 5.2) legitimately
			// finish 300+ ints in 1270–1500ms while low-entropy decoding can
			// share an aligned ~20–39 int prefix attractor before diverging.
			// Only fire when either:
			//  (a) both overlapping samples are fast (<1500ms, >=200 ints) with
			//      at least one <1200ms and overlap >=15 (>=10 distinct), OR
			//  (b) at least one overlapping sample is fast (<1500ms, >=200 ints)
			//      coupled with a long replay run (>=60 ints, >=35 distinct),
			//      or >=25 ints (>=15 distinct) corroborated by sub-1200ms
			//      latency or identical parsed_count across differing expected_count.
			coupledFastOverlap := (fastI && fastJ && subFastModeMs && run >= 15 && distinct >= 10) ||
				((fastI || fastJ) && (longReplayRun || ((subFastModeMs || sameLenDiffExp) && run >= 25 && distinct >= 15)))
			if coupledFastOverlap && (run > bestFastOverlapRun || (run == bestFastOverlapRun && distinct > bestFastOverlapDistinct)) {
				bestFastOverlapRun = run
				bestFastOverlapDistinct = distinct
				fastPair := make([]string, 0, 2)
				if fastI {
					fastPair = append(fastPair, fmt.Sprintf("%s(%d个数/%dms)", valid[i].ev.ID, countI, valid[i].ev.Ms))
				}
				if fastJ {
					fastPair = append(fastPair, fmt.Sprintf("%s(%d个数/%dms)", valid[j].ev.ID, countJ, valid[j].ev.Ms))
				}
				bestFastOverlapDetail = strings.Join(fastPair, "、")
			}
			if run >= 15 && distinct >= 12 {
				if cov, blocks, jacc, ok := detectBlockRotationReplayWithSeed(valid[i].nums, valid[j].nums, numericBlockMatch{startA: startA, startB: startB, length: run}); ok && cov > bestRotCov {
					bestRotCov = cov
					bestRotDetail = fmt.Sprintf("%s 与 %s 由 %d 个相同切片块旋转覆盖 %.1f%%（唯一集 Jaccard=%.3f）", valid[i].ev.ID, valid[j].ev.ID, blocks, cov*100, jacc)
				}
			}
			if run < 25 || distinct < 15 {
				continue
			}
			fromZero := startA == 0 && startB == 0 && longReplayRun
			if !fromZero && !(startA == 0 && startB == 0) {
				pLen, pDistinct := commonNumericPrefix(valid[i].nums, valid[j].nums)
				fromZero = pLen >= 60 && pDistinct >= 35
			}
			moderateFast := (valid[i].ev.Ms > 0 && valid[i].ev.Ms < 3000) || (valid[j].ev.Ms > 0 && valid[j].ev.Ms < 3000)
			fastCorrob := subFastModeMs || (moderateFast && longReplayRun)
			if (fromZero || fastCorrob || sameLenDiffExp) && (run > bestCorrobRun || (run == bestCorrobRun && distinct > bestCorrobDistinct)) {
				bestCorrobRun = run
				bestCorrobDistinct = distinct
				bestCorrobPair = valid[i].ev.ID + " 与 " + valid[j].ev.ID
			}
		}
	}

	// Impossible-speed check: <300ms for >=200 ints always flags local table
	// replay; 300..1500ms requires pair-coupled overlap (never triggered by an
	// unrelated fast sample alongside slow low-temperature LLM convergence).
	if len(ultraFastSamples) > 0 {
		add(
			"fp_impossible_speed",
			"fingerprint",
			"数字指纹返回耗时异常（查表/回放）",
			fmt.Sprintf("超 200 个整数在 300ms 内返回：%s，明显低于大语言模型正常生成耗时。", strings.Join(ultraFastSamples, "、")),
		)
	} else if bestFastOverlapDetail != "" {
		add(
			"fp_impossible_speed",
			"fingerprint",
			"数字指纹返回耗时异常（查表/回放）",
			fmt.Sprintf("超 200 个整数在 1.5s 内返回且存在跨样本连续重叠：%s，疑似查表/回放。", bestFastOverlapDetail),
		)
	}

	if bestRotDetail != "" {
		add(
			"fp_block_rotation_replay",
			"fingerprint",
			"数字指纹跨样本块旋转回放",
			bestRotDetail+"，属于静态样本数组切块旋转重排回放。",
		)
	}
	if bestCorrobRun >= 25 && bestCorrobDistinct >= 15 {
		add(
			"fp_static_replay",
			"fingerprint",
			"数字指纹跨样本静态数组回放",
			fmt.Sprintf("%s 出现连续 %d 个完全相同的数字片段（含 %d 个不同值），属于预置数组或切片回放。", bestCorrobPair, bestCorrobRun, bestCorrobDistinct),
		)
	}

	// Fixed-count replay check: >= 3 valid samples return the exact same
	// parsed_count across distinct expected_count values differing by >= 5,
	// corroborated by fast latency (< 2500ms) or shared >= 12-number fragment.
	byCount := map[int][]parsedSample{}
	for _, s := range valid {
		c := s.ev.ParsedCount
		if c == 0 {
			c = len(s.nums)
		}
		if c >= 150 {
			byCount[c] = append(byCount[c], s)
		}
	}
	for count, group := range byCount {
		if len(group) < 3 {
			continue
		}
		minExp, maxExp := group[0].ev.ExpectedCount, group[0].ev.ExpectedCount
		fastCount := 0
		for _, s := range group {
			if s.ev.ExpectedCount < minExp {
				minExp = s.ev.ExpectedCount
			}
			if s.ev.ExpectedCount > maxExp {
				maxExp = s.ev.ExpectedCount
			}
			if s.ev.Ms > 0 && s.ev.Ms < 2500 {
				fastCount++
			}
		}
		if maxExp-minExp >= 5 && (fastCount >= 2 || (bestRun >= 12 && bestDistinct >= 8)) {
			add(
				"fp_fixed_count",
				"fingerprint",
				"数字指纹忽略题面长度固定回放",
				fmt.Sprintf("%d 次采样在不同要求长度（%d～%d）下均固定返回 %d 个整数，疑似查表回放。", len(group), minExp, maxExp, count),
			)
			break
		}
	}
}

// checkLegacySingleTrap is rescore-only: reports produced before the
// confirmation trap existed carry exactly one dynamic trap. When that lone
// trap fails today's strict anchor-placement rule with a tampered boundary or
// a spliced stream, current code would have fired trap-2; the missing second
// sample is an artifact of the old prober, not of the channel.
func checkLegacySingleTrap(fp acFingerprint, add func(code, section, title, detail string)) {
	var trap *acFingerprintEvidence
	traps := 0
	for i := range fp.Evidence {
		if fp.Evidence[i].Trap && fp.Evidence[i].Anchor != "" {
			traps++
			trap = &fp.Evidence[i]
		}
	}
	if traps != 1 || trap == nil || trap.Error != "" {
		return
	}
	te := evalDynamicTrapSample(trap.Answer, trap.Anchor, trap.AnchorPos, trap.TrapRuleKind, trap.TrapLiteralHint)
	if !te.Failed {
		return
	}
	switch {
	case te.Splice.Spliced:
		add(
			"fp_dynamic_trap_splice",
			"fingerprint",
			"数字指纹动态陷阱流拼接劫持",
			fmt.Sprintf("%s（锚点%s，gap=%.2f）在锚点边界前后检测到独立数字流拼接；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为混合劫持。", trap.ID, trap.Anchor, te.Splice.Gap),
		)
	case te.BoundaryTampered:
		add(
			"fp_dynamic_trap_tampered",
			"fingerprint",
			"数字指纹动态锚点遭篡改或错位",
			fmt.Sprintf("%s（锚点%s，前%d/后%d/要求%d）锚点置首、置尾或严重错位；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为正则劫持。", trap.ID, trap.Anchor, len(te.Loc.PreNums), len(te.Loc.PostNums), trap.AnchorPos),
		)
	}
}

func hasSignalCode(signals []AntiCheatSignal, code string) bool {
	for _, s := range signals {
		if s.Code == code {
			return true
		}
	}
	return false
}

// isCyclicWrapRunaway reports whether a numeric sample ran well past the
// requested expected_count (> 1.10x, e.g. 528/354 or 727/345). Honest
// autoregressive LLMs that lock onto their own prefix via induction heads keep
// repeating until max_tokens or full reply duplication, whereas static
// ring-buffer cheaters wrap arr[i%P] specifically to match expected_count.
func isCyclicWrapRunaway(parsedCount, expectedCount int) bool {
	return expectedCount > 0 && parsedCount*10 > expectedCount*11
}

// hasInBudgetCyclicTail reports whether a detected modular wraparound
// (nums[i] == nums[i%period]) already accumulates at least 12 wrapped elements
// (>= 10 distinct values) inside the requested expectedCount budget. When
// expectedCount > 0 and period is at or near expectedCount (e.g. an honest LLM
// emits 350 integers for expected=347, loses one out-of-range value to P=349,
// and induction-head copies 19 numbers from line 1 before EOS), the wrap tail
// only reaches >= 12 by overshooting expectedCount — never static ring-buffer
// padding sized to reach expectedCount.
func hasInBudgetCyclicTail(nums []int, period, expectedCount int) bool {
	if expectedCount <= 0 {
		return true
	}
	limit := len(nums)
	if expectedCount < limit {
		limit = expectedCount
	}
	if limit-period < 12 {
		return false
	}
	seen := make(map[int]struct{}, limit-period)
	for _, v := range nums[period:limit] {
		seen[v] = struct{}{}
	}
	return len(seen) >= 10
}

// detectCyclicWrap detects exact modular wraparound a[i] == a[i%P] where a
// static array of fundamental period P >= 80 (with >= 40 distinct values in
// the base cycle) is concatenated with its own prefix to hit an arbitrary
// expected_count (tail length >= 12 with >= 10 distinct values).
//
// Rejecting any shorter exact period P0 < 80 first prevents degenerate live-LLM
// short-period loops (e.g. a 50-item cycle over 18 narrow-band numbers
// 338..355) from aliasing into a harmonic multiple k*P0 >= 80 (such as
// 2*50 = 100), and requiring >= 40 distinct values in nums[:P] guards against
// longer-period low-entropy repetition collapses while keeping all real
// 1..355 numeric-fingerprint ring buffers cleanly detected.
func detectCyclicWrap(nums []int) (period, tailLen, tailDistinct int, ok bool) {
	n := len(nums)
	if n < 92 {
		return 0, 0, 0, false
	}
	for p0 := 1; p0 < 80; p0++ {
		match := true
		for i := p0; i < n; i++ {
			if nums[i] != nums[i%p0] {
				match = false
				break
			}
		}
		if match {
			return 0, 0, 0, false
		}
	}
	for p := 80; p <= n-12; p++ {
		match := true
		for i := p; i < n; i++ {
			if nums[i] != nums[i%p] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		baseSeen := make(map[int]struct{}, p)
		for _, v := range nums[:p] {
			baseSeen[v] = struct{}{}
		}
		if len(baseSeen) < 40 {
			return 0, 0, 0, false
		}
		seen := make(map[int]struct{}, n-p)
		for _, v := range nums[p:] {
			seen[v] = struct{}{}
		}
		if len(seen) >= 10 {
			return p, n - p, len(seen), true
		}
	}
	return 0, 0, 0, false
}

const maxAntiCheatSampleNums = 512

type numericBlockMatch struct {
	startA int
	startB int
	length int
}

// detectBlockRotationReplay detects static-array replay where a single cached
// sample is split into <=8 blocks and rotated/permuted across slow, exact-count
// responses (covering >=85% of the shorter sample with >=2 disjoint blocks of
// length >=15 / >=12 distinct values, plus either unique-set Jaccard >= 0.96
// with >=220 unique values OR explicit block-order inversion proving rotation).
func detectBlockRotationReplay(a, b []int) (coverage float64, blockCount int, jaccard float64, ok bool) {
	if len(a) > maxAntiCheatSampleNums {
		a = a[:maxAntiCheatSampleNums]
	}
	if len(b) > maxAntiCheatSampleNums {
		b = b[:maxAntiCheatSampleNums]
	}
	run, distinct, sA, sB := longestCommonNumericRun(a, b)
	if run < 15 || distinct < 12 {
		return 0, 0, 0, false
	}
	return detectBlockRotationReplayWithSeed(a, b, numericBlockMatch{startA: sA, startB: sB, length: run})
}

func detectBlockRotationReplayWithSeed(a, b []int, seed numericBlockMatch) (coverage float64, blockCount int, jaccard float64, ok bool) {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	if minLen < 120 || seed.length < 15 {
		return 0, 0, 0, false
	}
	usedA := make([]bool, len(a))
	usedB := make([]bool, len(b))
	matches := make([]numericBlockMatch, 0, 8)
	for k := 0; k < seed.length; k++ {
		usedA[seed.startA+k] = true
		usedB[seed.startB+k] = true
	}
	matches = append(matches, seed)
	covered := seed.length
	for len(matches) < 8 {
		run, distinct, sA, sB := longestUnusedCommonRun(a, b, usedA, usedB)
		if run < 15 || distinct < 12 {
			break
		}
		for k := 0; k < run; k++ {
			usedA[sA+k] = true
			usedB[sB+k] = true
		}
		matches = append(matches, numericBlockMatch{startA: sA, startB: sB, length: run})
		covered += run
	}
	if len(matches) < 2 {
		return 0, len(matches), 0, false
	}
	coverage = float64(covered) / float64(minLen)
	if coverage < 0.85 {
		return coverage, len(matches), 0, false
	}
	jacc, unionSize := uniqueIntJaccard(a, b)
	inverted := false
	for i := 0; i < len(matches) && !inverted; i++ {
		for j := i + 1; j < len(matches); j++ {
			if (matches[i].startA < matches[j].startA) != (matches[i].startB < matches[j].startB) {
				inverted = true
				break
			}
		}
	}
	if (jacc >= 0.96 && unionSize >= 220) || inverted {
		return coverage, len(matches), jacc, true
	}
	return coverage, len(matches), jacc, false
}

func longestUnusedCommonRun(a, b []int, usedA, usedB []bool) (bestLen, bestDistinct, startA, startB int) {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	bestEndA, bestEndB := 0, 0
	for i := 1; i <= len(a); i++ {
		if usedA[i-1] {
			for j := range cur {
				cur[j] = 0
			}
			prev, cur = cur, prev
			continue
		}
		cur[0] = 0
		for j := 1; j <= len(b); j++ {
			if !usedB[j-1] && a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > bestLen {
					bestLen = cur[j]
					bestEndA = i
					bestEndB = j
				}
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
	}
	if bestLen == 0 {
		return 0, 0, 0, 0
	}
	startA = bestEndA - bestLen
	startB = bestEndB - bestLen
	seen := make(map[int]struct{}, bestLen)
	for _, v := range a[startA:bestEndA] {
		seen[v] = struct{}{}
	}
	return bestLen, len(seen), startA, startB
}

func uniqueIntJaccard(a, b []int) (jaccard float64, unionSize int) {
	setA := make(map[int]struct{}, len(a))
	for _, v := range a {
		setA[v] = struct{}{}
	}
	setB := make(map[int]struct{}, len(b))
	for _, v := range b {
		setB[v] = struct{}{}
	}
	inter := 0
	for v := range setA {
		if _, ok := setB[v]; ok {
			inter++
		}
	}
	unionSize = len(setA) + len(setB) - inter
	if unionSize == 0 {
		return 0, 0
	}
	return float64(inter) / float64(unionSize), unionSize
}

func longestCommonNumericRun(a, b []int) (bestLen, bestDistinct, startA, startB int) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0, 0, 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	bestEndA := 0
	bestEndB := 0
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > bestLen {
					bestLen = cur[j]
					bestEndA = i
					bestEndB = j
				}
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
	}
	if bestLen == 0 {
		return 0, 0, 0, 0
	}
	startA = bestEndA - bestLen
	startB = bestEndB - bestLen
	seen := make(map[int]struct{}, bestLen)
	for _, v := range a[startA:bestEndA] {
		seen[v] = struct{}{}
	}
	return bestLen, len(seen), startA, startB
}

func commonNumericPrefix(a, b []int) (prefixLen, distinct int) {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for prefixLen < n && a[prefixLen] == b[prefixLen] {
		prefixLen++
	}
	if prefixLen == 0 {
		return 0, 0
	}
	seen := make(map[int]struct{}, prefixLen)
	for _, v := range a[:prefixLen] {
		seen[v] = struct{}{}
	}
	return prefixLen, len(seen)
}

func isZeroTokenReported(m acMetrics) bool {
	return m.InputTokens == 0 && m.OutputTokens == 0 && (m.UsagePresent || m.OutputReported)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func clipAntiCheat(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

func decodeInto[T any](v any) (T, bool) {
	var zero T
	if v == nil {
		return zero, false
	}
	if direct, ok := v.(T); ok {
		return direct, true
	}
	if ptr, ok := v.(*T); ok && ptr != nil {
		return *ptr, true
	}
	b, err := json.Marshal(v)
	if err != nil {
		return zero, false
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return zero, false
	}
	return out, true
}

func antiCheatPenalizedParts(v any) map[string]bool {
	ac, ok := decodeInto[AntiCheatVerdict](v)
	if !ok || !ac.Detected {
		return nil
	}
	out := make(map[string]bool, len(ac.PenalizedParts))
	for _, p := range ac.PenalizedParts {
		out[p] = true
	}
	for _, sig := range ac.Signals {
		if sig.Section != "" {
			out[sig.Section] = true
		}
	}
	return out
}
