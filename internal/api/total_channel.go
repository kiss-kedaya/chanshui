package api

import (
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
)

// claudeChannelParts scores the Claude-only channel evidence: the protocol
// strictness probes that ride along with the thinking audit, the opt-in deep
// audit, and the opt-in forced-cache measurement.
//
// Each is a pass count over the checks that could actually answer. A check
// skipped for an outage, a rate limit or a missing reference says nothing about
// the channel, so a section with nothing left to count is left out and its
// weight goes back to the others, the same way an unreliable injection fit is.
func claudeChannelParts(v Verdict, model string, thinkingSelected bool, penalized map[string]bool) []integrity.Part {
	if !gateway.IsClaude(model) {
		return nil
	}
	var parts []integrity.Part
	add := func(key, label string, points, max int) {
		if penalized[key] {
			points = 0
		}
		parts = append(parts, integrity.Part{Key: key, Label: label, Applicable: true, Known: true, Points: points, MaxPoints: max})
	}
	if m, ok := v.Thinking.(map[string]any); ok && thinkingSelected {
		if points, max := countChecks(m["strictness"]); max > 0 {
			add("strictness", "协议校验", points, max)
		}
	}
	if m, ok := v.ClaudeDeep.(map[string]any); ok {
		if points, max := countHardChecks(m["checks"]); max > 0 {
			add("deep", "深度体检", points, max)
		}
	}
	if points, max, ok := forceCachePoints(v.ForceCache); ok {
		add("forcecache", "强制缓存", points, max)
	}
	return parts
}

// deepseekChannelParts scores the DeepSeek official-channel audit over answered
// non-soft protocol checks. Soft-landing HTTP 200 on invalid parameters zeroes
// the section outright.
func deepseekChannelParts(v Verdict, model string, selected map[string]bool) []integrity.Part {
	if !gateway.IsDeepSeek(model) {
		return nil
	}
	if selected != nil && !selected["deepseek_official"] {
		return nil
	}
	m, ok := v.DeepSeekOfficial.(map[string]any)
	if !ok {
		return nil
	}
	points, max := countHardChecks(m["checks"])
	if softland, _ := m["softland_detected"].(bool); softland {
		if max <= 0 {
			max = 1
		}
		points = 0
	}
	if max <= 0 {
		return nil
	}
	return []integrity.Part{{
		Key:        "deepseek_official",
		Label:      "DeepSeek 原厂鉴定",
		Applicable: true,
		Known:      true,
		Points:     points,
		MaxPoints:  max,
	}}
}

// kimiChannelParts scores the Kimi Vendor Verifier (KVV) audit over answered
// non-soft contract checks. Soft-landing HTTP 200 on invalid parameter bounds
// zeroes the section outright.
func kimiChannelParts(v Verdict, model string, selected map[string]bool) []integrity.Part {
	if !gateway.IsKimi(model) {
		return nil
	}
	if selected != nil && !selected["kimi_kvv"] {
		return nil
	}
	m, ok := v.KimiKVV.(map[string]any)
	if !ok {
		return nil
	}
	points, max := countHardChecks(m["checks"])
	if softland, _ := m["softland_detected"].(bool); softland {
		if max <= 0 {
			max = 1
		}
		points = 0
	}
	if max <= 0 {
		return nil
	}
	return []integrity.Part{{
		Key:        "kimi_kvv",
		Label:      "Kimi KVV 校验",
		Applicable: true,
		Known:      true,
		Points:     points,
		MaxPoints:  max,
	}}
}

// gptChannelParts scores the GPT/Codex official protocol audit over answered
// non-soft checks. Soft-landing HTTP 200 on invalid parameters or confirmed
// silent reasoning.effort clamping/stripping zeroes the section outright.
func gptChannelParts(v Verdict, model string, selected map[string]bool) []integrity.Part {
	if !gateway.IsGPTCacheModel(model) {
		return nil
	}
	if selected != nil && !selected["gpt_official"] {
		return nil
	}
	m, ok := v.GPTOfficial.(map[string]any)
	if !ok {
		return nil
	}
	points, max := countHardChecks(m["checks"])
	if softland, _ := m["softland_detected"].(bool); softland {
		if max <= 0 {
			max = 1
		}
		points = 0
	}
	if clamped, _ := m["effort_clamped"].(bool); clamped {
		if max <= 0 {
			max = 1
		}
		points = 0
	}
	if max <= 0 {
		return nil
	}
	return []integrity.Part{{
		Key:        "gpt_official",
		Label:      "GPT 官方协议",
		Applicable: true,
		Known:      true,
		Points:     points,
		MaxPoints:  max,
		Weight:     10,
	}}
}

// countHardChecks counts passes among non-skipped, non-soft checks. When a
// suite has at least 4 non-soft checks and more than half were skipped (e.g.
// via 429/470/5xx throttling), the section is treated as unmeasured (0, 0) so
// passing 2 trivial checks cannot score 100%.
func countHardChecks(list any) (points, max int) {
	items, _ := list.([]any)
	totalNonSoft := 0
	for _, item := range items {
		check, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if soft, _ := check["soft"].(bool); soft {
			continue
		}
		totalNonSoft++
		if skipped, _ := check["skipped"].(bool); skipped {
			continue
		}
		max++
		if pass, _ := check["pass"].(bool); pass {
			points++
		}
	}
	if totalNonSoft >= 4 && max*2 < totalNonSoft {
		return 0, 0
	}
	return points, max
}

// countChecks counts passes among the checks that were not skipped, applying
// the same >50%-skipped exclusion guard when total >= 4.
func countChecks(list any) (points, max int) {
	items, _ := list.([]any)
	total := 0
	for _, item := range items {
		check, ok := item.(map[string]any)
		if !ok {
			continue
		}
		total++
		if skipped, _ := check["skipped"].(bool); skipped {
			continue
		}
		max++
		if pass, _ := check["pass"].(bool); pass {
			points++
		}
	}
	if total >= 4 && max*2 < total {
		return 0, 0
	}
	return points, max
}

// forceCachePoints scores the forced-cache measurement out of 3: the upstream
// does not write cache on its own (1), an explicit 5-minute cache_control lands
// in the 5-minute tier (1) and an explicit 1-hour one lands in the 1-hour tier
// (1). A forced upstream scores 0. No verdict (outage, odd sample) is not scored.
func forceCachePoints(v any) (points, max int, ok bool) {
	m, isMap := v.(map[string]any)
	if !isMap {
		return 0, 0, false
	}
	forced, known := m["forced"].(bool)
	if !known {
		return 0, 0, false
	}
	if forced {
		return 0, 3, true
	}
	points = 1
	for _, key := range []string{"tier_5m", "tier_1h"} {
		if hit, _ := m[key].(bool); hit {
			points++
		}
	}
	return points, 3, true
}
