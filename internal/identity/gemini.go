package identity

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	geminiShortPrompt     = "Reply with the single word OK."
	geminiShortG3Max      = 12
	geminiCapProbeMaxToks = 65537
)

var (
	gemini4Re = regexp.MustCompile(`gemini[-_ ]?4[-_ ]?(argon|carbon|neon|hydrogen)`)
	gemini3Re = regexp.MustCompile(`gemini[-_ ]?3(?:\.\d+)?[-_ ]?(?:flash|pro)`)
)

func parseGeminiGen(model string) string {
	low := strings.ToLower(model)
	if gemini4Re.MatchString(low) {
		return "g4"
	}
	if gemini3Re.MatchString(low) {
		return "g3"
	}
	return ""
}

func runGemini(ctx context.Context, client Client, model string, opts Options) Verdict {
	gen := parseGeminiGen(model)
	v := Verdict{
		Family: "gemini",
		Status: "no_info",
		Note:   defaultIdentityNote,
	}
	if gen == "" {
		v.Status = "skipped"
		v.Reason = "当前 Gemini 型号不在 3.x/4 代际物理信号标定范围内。"
		return v
	}

	stageCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	perCall := stageTimeout(opts.TimeoutSeconds, 12)

	// 1. Short-sentence input token count: Gemini-4 = 38–41, Gemini-3.x = 7–8.
	// A relay can only add tokens, so <= 12 mathematically contradicts Gemini-4.
	shortRes, shortErr := client.PostChatRaw(stageCtx, "/chat/completions", map[string]any{
		"model":      model,
		"messages":   []map[string]any{{"role": "user", "content": geminiShortPrompt}},
		"max_tokens": 16,
		"stream":     false,
	}, perCall)

	shortCheck := Check{Name: "gemini_short_tokens", Title: "短句输入 Token 代际", Status: shortRes.Status}
	var notG4 []string
	if shortErr != nil || isPolicyRefusal(shortRes) || shortRes.Status < 200 || shortRes.Status >= 300 {
		shortCheck.Skipped = true
		shortCheck.Detail = "短句探针未返回有效 200 响应，标不定"
		v.Checks = append(v.Checks, shortCheck)
		v.Reason = "Gemini 物理身份探针未获有效响应，标不定。"
		return v
	}
	promptTok, _, _ := readUsageTokens(shortRes.Body)
	if promptTok == nil || *promptTok <= 0 {
		shortCheck.Skipped = true
		shortCheck.Detail = "响应未返回有效 prompt_tokens，标不定"
	} else {
		p := *promptTok
		v.ShortTokens = &p
		if gen == "g4" && p <= geminiShortG3Max {
			shortCheck.Pass = false
			shortCheck.Detail = fmt.Sprintf("短句输入仅 %d tokens（≤%d 为 Gemini 3.x 区间；Gemini 4 基线 38–41），与 Gemini 4 矛盾", p, geminiShortG3Max)
			notG4 = append(notG4, "short_tokens")
		} else {
			shortCheck.Pass = true
			shortCheck.Detail = fmt.Sprintf("短句输入 %d tokens，与声称代际兼容", p)
		}
	}
	v.Checks = append(v.Checks, shortCheck)

	// 2. Output cap probe (max_tokens=65537): Gemini-4 accepts, most 3.x reject 400/422.
	capCheck := Check{Name: "gemini_output_cap", Title: "输出上限代际探针"}
	if stageCtx.Err() != nil {
		capCheck.Skipped = true
		capCheck.Detail = "超时跳过输出上限探针"
	} else {
		capRes, capErr := client.PostChatRaw(stageCtx, "/chat/completions", map[string]any{
			"model":      model,
			"messages":   []map[string]any{{"role": "user", "content": geminiShortPrompt}},
			"max_tokens": geminiCapProbeMaxToks,
			"stream":     false,
		}, perCall)
		capCheck.Status = capRes.Status
		switch {
		case capErr != nil || isPolicyRefusal(capRes):
			capCheck.Skipped = true
			capCheck.Detail = "输出上限探针异常或被拒，标不定"
		case capRes.Status >= 200 && capRes.Status < 300:
			capCheck.Pass = true
			capCheck.Detail = "max_tokens=65537 正常接受"
		case capRes.Status == 400 || capRes.Status == 422:
			if gen == "g4" {
				capCheck.Pass = false
				capCheck.Detail = "max_tokens=65537 返回 400/422 拒绝（Gemini 4 应接受，疑似 3.x 降代）"
				notG4 = append(notG4, "output_cap")
			} else {
				capCheck.Pass = true
				capCheck.Detail = "max_tokens=65537 返回 400/422（符合 3.x 上限特征）"
			}
		default:
			capCheck.Skipped = true
			capCheck.Detail = fmt.Sprintf("HTTP %d，标不定", capRes.Status)
		}
	}
	v.Checks = append(v.Checks, capCheck)

	if gen == "g4" && len(notG4) > 0 {
		v.Status = "contradiction"
		v.Strength = "active"
		v.Reason = fmt.Sprintf("Gemini 4 物理身份探针发现代际矛盾（%s），疑似底层为 Gemini 3.x。", strings.Join(notG4, "+"))
		return v
	}
	if (!shortCheck.Skipped && shortCheck.Pass) || (!capCheck.Skipped && capCheck.Pass) {
		v.Status = "consistent"
		v.Strength = "active"
		v.Reason = "Gemini 短句 token 量级与输出上限特征均与声称代际兼容。"
		return v
	}
	v.Status = "no_info"
	v.Reason = "未采集到可区分代际的有效 Gemini 物理信号。"
	return v
}
