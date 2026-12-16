package identity

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

const (
	geminiShortPrompt = "Reply with the single word OK."
	geminiShortG3Max  = 12
)

var (
	gemini4Re         = regexp.MustCompile(`gemini[-_ ]?4[-_ ]?(argon|carbon|neon|hydrogen)`)
	gemini3Re         = regexp.MustCompile(`gemini[-_ ]?3(?:\.\d+)?[-_ ]?(?:flash|pro)`)
	geminiCapRejectRe = regexp.MustCompile(`(?i)max_tokens|max_output_tokens|max_completion_tokens|65536|65,536|output[_ ]?tokens|exceeds?|maximum|out of range|too large|must be <=|less than or equal|between 1 and`)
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

func isGeminiCapRejection(res RawResponse) bool {
	for _, txt := range errorTexts(res.Body, res.Err) {
		if geminiCapRejectRe.MatchString(txt) {
			return true
		}
	}
	return false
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

	// Thinking Gemini 4 models frequently take 10-25s per request; run both
	// stateless probes concurrently with a 45s stage budget so the cap probe is
	// never starved by the short-prompt probe.
	stageCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	perCall := stageTimeout(opts.TimeoutSeconds, 35)

	capMaxToks := polygen.RandomCapMaxTokens(65537, 131072)
	var (
		shortRes RawResponse
		shortErr error
		capRes   RawResponse
		capErr   error
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		shortRes, shortErr = client.PostChatRaw(stageCtx, "/chat/completions", map[string]any{
			"model":      model,
			"messages":   []map[string]any{{"role": "user", "content": geminiShortPrompt}},
			"max_tokens": 16,
			"stream":     false,
		}, perCall)
	}()
	go func() {
		defer wg.Done()
		capRes, capErr = client.PostChatRaw(stageCtx, "/chat/completions", map[string]any{
			"model":      model,
			"messages":   []map[string]any{{"role": "user", "content": geminiShortPrompt}},
			"max_tokens": capMaxToks,
			"stream":     false,
		}, perCall)
	}()
	wg.Wait()

	// 1. Short-sentence input token count:
	// First-party Vertex/AI Studio Gemini 4 adds ~34 template tokens (38-41 total),
	// whereas reverse-proxy / OpenAI-compat relays often recompute usage locally
	// without that wrapper (7-12 tokens even on genuine Gemini 4). Treat <= 12 as
	// a soft signal rather than a standalone Gemini 3.x contradiction.
	shortCheck := Check{Name: "gemini_short_tokens", Title: "短句输入 Token 代际", Status: shortRes.Status}
	shortLow := false
	if shortErr != nil || isPolicyRefusal(shortRes) || shortRes.Status < 200 || shortRes.Status >= 300 {
		shortCheck.Skipped = true
		shortCheck.Detail = "短句探针未返回有效 200 响应，标不定"
	} else {
		promptTok, _, _ := readUsageTokens(shortRes.Body)
		if promptTok == nil || *promptTok <= 0 {
			shortCheck.Skipped = true
			shortCheck.Detail = "响应未返回有效 prompt_tokens，标不定"
		} else {
			p := *promptTok
			v.ShortTokens = &p
			if gen == "g4" && p <= geminiShortG3Max {
				shortLow = true
				shortCheck.Pass = false
				shortCheck.Soft = true
				shortCheck.Detail = fmt.Sprintf("短句输入仅 %d tokens（未含 Gemini 4 官方 ~34 tok 模板开销，常见于反代/中转本地重算 usage，也可能为 3.x；单凭此项不判降代）", p)
			} else {
				shortCheck.Pass = true
				shortCheck.Detail = fmt.Sprintf("短句输入 %d tokens，与声称代际兼容", p)
			}
		}
	}
	v.Checks = append(v.Checks, shortCheck)

	// 2. Output cap probe (max_tokens in [65537, 131072]): Gemini-4 accepts, most 3.x reject 400/422
	// with an explicit max_tokens / 65536 limit error.
	capCheck := Check{Name: "gemini_output_cap", Title: "输出上限代际探针", Status: capRes.Status}
	capContradiction := false
	switch {
	case capErr != nil || isPolicyRefusal(capRes):
		capCheck.Skipped = true
		capCheck.Detail = "输出上限探针异常或被拒，标不定"
	case capRes.Status >= 200 && capRes.Status < 300:
		capCheck.Pass = true
		capCheck.Detail = fmt.Sprintf("max_tokens=%d 正常接受", capMaxToks)
	case capRes.Status == 400 || capRes.Status == 422:
		if !isGeminiCapRejection(capRes) {
			capCheck.Skipped = true
			capCheck.Detail = fmt.Sprintf("max_tokens=%d 返回 400/422 但非输出上限报错，标不定", capMaxToks)
		} else if gen == "g4" {
			capCheck.Pass = false
			capCheck.Detail = fmt.Sprintf("max_tokens=%d 返回输出上限 400/422 拒绝（Gemini 4 应接受，疑似 3.x 降代）", capMaxToks)
			capContradiction = true
		} else {
			capCheck.Pass = true
			capCheck.Detail = fmt.Sprintf("max_tokens=%d 返回输出上限 400/422（符合 3.x 上限特征）", capMaxToks)
		}
	default:
		capCheck.Skipped = true
		capCheck.Detail = fmt.Sprintf("HTTP %d，标不定", capRes.Status)
	}
	v.Checks = append(v.Checks, capCheck)

	if gen == "g4" && capContradiction {
		v.Status = "contradiction"
		v.Strength = "active"
		if shortLow && v.ShortTokens != nil {
			v.Reason = fmt.Sprintf("Gemini 4 物理身份探针发现输出上限拒绝（max_tokens=%d）且短句输入仅 %d tok，疑似底层为 Gemini 3.x。", capMaxToks, *v.ShortTokens)
		} else {
			v.Reason = fmt.Sprintf("Gemini 4 物理身份探针发现输出上限拒绝（max_tokens=%d 返回 400/422），疑似底层为 Gemini 3.x。", capMaxToks)
		}
		return v
	}
	if (!shortCheck.Skipped && shortCheck.Pass) || (!capCheck.Skipped && capCheck.Pass) {
		v.Status = "consistent"
		v.Strength = "active"
		if gen == "g4" && shortLow && v.ShortTokens != nil {
			v.Reason = fmt.Sprintf("输出上限探针（max_tokens=%d）正常接受；短句输入仅 %d tok（未含官方 ~34 tok 模板开销，常见于反代或本地重算 usage），不单独判定降代。", capMaxToks, *v.ShortTokens)
		} else {
			v.Reason = "Gemini 短句 token 量级与输出上限特征均与声称代际兼容。"
		}
		return v
	}
	if gen == "g4" && shortLow && v.ShortTokens != nil {
		v.Status = "no_info"
		v.Reason = fmt.Sprintf("短句输入仅 %d tok（未含 Gemini 4 官方 ~34 tok 模板开销，常见于反代/中转本地重算 usage，也可能为 3.x），但输出上限探针未获硬信号，标不定以免误判。", *v.ShortTokens)
		return v
	}
	v.Status = "no_info"
	v.Reason = "未采集到可区分代际的有效 Gemini 物理信号。"
	return v
}
