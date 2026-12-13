package gptcheck

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var (
	wireInTokensRe = regexp.MustCompile(`\bin=(\d+)`)
	serviceTierRe  = regexp.MustCompile(`(?i)\bservice_tier=([a-z0-9_-]+)`)
)

const (
	reconciledParamStrictness200Detail = "越界采样参数（temperature=99, top_p=5）已被网关剥离并返回 HTTP 200（常见于 Codex OAuth / 推理模型适配，已按新口径转为参考项不扣分）"
	reconciledReasoningEffort200Detail = "非法 reasoning.effort 经网关归一化并返回 HTTP 200（常见于 Codex OAuth / 跨模型网关适配，已按新口径转为参考项不扣分）"
)

// ReconcileLegacy upgrades a persisted legacy v0.1.110 Verdict to the current
// official protocol criteria in place and returns true iff any field changed.
//
// It triggers ONLY when:
//   - v.Checks contains legacy check names ("param_strictness" or "reasoning_effort")
//     and does NOT contain the new structural checks ("input_strictness" or
//     "protocol_strictness"), with at least one answered check (or SoftlandDetected), OR
//   - "service_tier" failed solely on the newly-recognized official "fast" / "ultrafast" tiers.
//
// ReconcileLegacy is strictly idempotent: calling it a second time on an
// already-reconciled Verdict returns false without mutating any field.
func ReconcileLegacy(v *Verdict) bool {
	if v == nil || len(v.Checks) == 0 {
		return false
	}

	hasNewStructural := false
	hasLegacyCheck := false
	hasAnswered := false
	hasLegacyTierFail := false

	for _, chk := range v.Checks {
		if !chk.Skipped {
			hasAnswered = true
		}
		switch chk.Name {
		case "input_strictness", "protocol_strictness":
			hasNewStructural = true
		case "param_strictness", "reasoning_effort":
			hasLegacyCheck = true
		case "service_tier":
			if !chk.Skipped && !chk.Pass {
				tier := resolveTierName(v.ServiceTier, chk.Detail)
				if tier == "fast" || tier == "ultrafast" {
					hasLegacyTierFail = true
				}
			}
		}
	}

	legacySuite := hasLegacyCheck && !hasNewStructural && (hasAnswered || v.SoftlandDetected)
	if !legacySuite && !hasLegacyTierFail {
		return false
	}

	changed := false

	// 1. Upgrade legacy service_tier failures for newly added official tiers.
	for i := range v.Checks {
		chk := &v.Checks[i]
		if chk.Name == "service_tier" && !chk.Skipped && !chk.Pass {
			tier := resolveTierName(v.ServiceTier, chk.Detail)
			if tier == "fast" || tier == "ultrafast" {
				chk.Pass = true
				chk.Detail = "service_tier=" + tier
				changed = true
				if strings.ToLower(strings.TrimSpace(v.ServiceTier)) != tier {
					v.ServiceTier = tier
					changed = true
				}
			}
		}
	}

	if !legacySuite {
		return changed
	}

	// 2. Downgrade legacy param_strictness & reasoning_effort to Soft reference checks
	// while preserving HTTP 400/422 passes so 1P direct API channels stay identifiable.
	var (
		wirePass             bool
		wireInTokens         int
		responsesUnsupported bool
		paramGot200          bool
		paramGot4xx          bool
		effortGot200         bool
	)

	for i := range v.Checks {
		chk := &v.Checks[i]
		switch chk.Name {
		case "responses_wire":
			if !chk.Skipped && chk.Pass {
				wirePass = true
				wireInTokens = extractWireInTokens(chk.Detail)
			}
			if strings.Contains(chk.Detail, "未开放 /v1/responses 端点") {
				responsesUnsupported = true
			}
		case "param_strictness":
			if !chk.Soft {
				chk.Soft = true
				changed = true
			}
			if !chk.Skipped {
				if !chk.Pass && isLegacyHTTP200(*chk) {
					paramGot200 = true
					if chk.Detail != reconciledParamStrictness200Detail {
						chk.Detail = reconciledParamStrictness200Detail
						changed = true
					}
				} else if chk.Pass && isLegacyHTTP4xx(*chk) {
					paramGot4xx = true
				}
			}
		case "reasoning_effort":
			if !chk.Soft {
				chk.Soft = true
				changed = true
			}
			if !chk.Skipped && !chk.Pass && isLegacyHTTP200(*chk) {
				effortGot200 = true
				if chk.Detail != reconciledReasoningEffort200Detail {
					chk.Detail = reconciledReasoningEffort200Detail
					changed = true
				}
			}
		}
	}

	// 3. Recompute HardPassed / HardTotal over remaining non-skipped, non-soft checks.
	hardPassed, hardTotal := 0, 0
	for _, chk := range v.Checks {
		if chk.Skipped || chk.Soft {
			continue
		}
		hardTotal++
		if chk.Pass {
			hardPassed++
		}
	}
	if v.HardPassed != hardPassed {
		v.HardPassed = hardPassed
		changed = true
	}
	if v.HardTotal != hardTotal {
		v.HardTotal = hardTotal
		changed = true
	}

	// 4. Clear SoftlandDetected (legacy checks cannot prove structural softland).
	if v.SoftlandDetected {
		v.SoftlandDetected = false
		changed = true
	}

	// 5. Infer ChannelMode from wire telemetry + legacy sampling/effort responses.
	newMode := "unknown"
	if wirePass {
		switch {
		case wireInTokens > codexInjectedInputThreshold || paramGot200 || effortGot200:
			newMode = "official_codex"
		case paramGot4xx && wireInTokens <= codexInjectedInputThreshold:
			newMode = "official_api"
		default:
			newMode = "unknown"
		}
	}
	if v.ChannelMode != newMode {
		v.ChannelMode = newMode
		changed = true
	}

	// 6. Recompute Status and Summary.
	var newStatus, newSummary string
	switch {
	case hardTotal == 0:
		newStatus = "unknown"
		if responsesUnsupported {
			newSummary = "上游未开放 /v1/responses 端点，无法完成 GPT 官方协议核验。"
		} else {
			newSummary = "有效核心协议校验样本不足（上游限流、鉴权受限或网络波动），暂无法判定。"
		}
	case hardPassed == hardTotal:
		newStatus = "official"
		modeTag := ""
		switch newMode {
		case "official_codex":
			modeTag = "（Codex OAuth / 官方网关适配）"
		case "official_api":
			modeTag = "（OpenAI 1P API 直连）"
		}
		if tier := strings.TrimSpace(v.ServiceTier); tier != "" {
			newSummary = fmt.Sprintf("核心协议校验 %d/%d 全部通过%s（service_tier=%s），符合 OpenAI Responses 官方协议特征。", hardPassed, hardTotal, modeTag, tier)
		} else {
			newSummary = fmt.Sprintf("核心协议校验 %d/%d 全部通过%s，符合 OpenAI Responses 官方协议特征。", hardPassed, hardTotal, modeTag)
		}
	case hardPassed == 0:
		newStatus = "unofficial"
		if responsesUnsupported {
			newSummary = "已指定 OpenAI Responses 模式但上游未开放 /v1/responses 端点，判定为非官方渠道。"
		} else {
			newSummary = fmt.Sprintf("核心协议校验 0/%d 全部未通过，判定为非官方 GPT / Responses 渠道。", hardTotal)
		}
	default:
		newStatus = "suspicious"
		newSummary = fmt.Sprintf("核心协议校验通过 %d/%d，存在部分协议特征偏离，疑似中转改写或非官方通道。", hardPassed, hardTotal)
	}

	if v.Status != newStatus {
		v.Status = newStatus
		changed = true
	}
	if v.Summary != newSummary {
		v.Summary = newSummary
		changed = true
	}

	return changed
}

func resolveTierName(verdictTier, detail string) string {
	if t := strings.ToLower(strings.TrimSpace(verdictTier)); t != "" {
		return t
	}
	if m := serviceTierRe.FindStringSubmatch(detail); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	return ""
}

func extractWireInTokens(detail string) int {
	m := wireInTokensRe.FindStringSubmatch(detail)
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func isLegacyHTTP200(chk Check) bool {
	return chk.Status == http.StatusOK || strings.Contains(chk.Detail, "HTTP 200")
}

func isLegacyHTTP4xx(chk Check) bool {
	return chk.Status == http.StatusBadRequest ||
		chk.Status == http.StatusUnprocessableEntity ||
		strings.Contains(chk.Detail, "HTTP 400") ||
		strings.Contains(chk.Detail, "HTTP 422")
}
