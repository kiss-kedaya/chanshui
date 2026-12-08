package tokeninflation

import (
	"context"
	"fmt"
	"math"
	mathrand "math/rand"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

const (
	MethodName = "deepseek_heuristic_v1"
	FormulaDoc = "英文字符 ≈ 0.3 token，中文字符 ≈ 0.6 token（参考 DeepSeek 官方换算，不同分词器存在约 ±15% 正常误差）"

	// Thresholds for status classification (applied to >=100-token tiers and
	// aggregates so ~10-token chat-template framing on tier 1 never triggers
	// false positives on honest upstreams).
	ElevatedPct = 20.0
	InflatedPct = 35.0
)

type tierSpec struct {
	Label       string
	RangeMin    int
	RangeMax    int
	TargetInLo  int
	TargetInHi  int
	TargetOutLo int
	TargetOutHi int
	MaxTokens   int
	EchoCapRune int
}

var defaultTiers = []tierSpec{
	{
		Label:       "10-100",
		RangeMin:    10,
		RangeMax:    100,
		TargetInLo:  35,
		TargetInHi:  80,
		TargetOutLo: 35,
		TargetOutHi: 80,
		MaxTokens:   256,
		EchoCapRune: 320,
	},
	{
		Label:       "100-1000",
		RangeMin:    100,
		RangeMax:    1000,
		TargetInLo:  300,
		TargetInHi:  760,
		TargetOutLo: 220,
		TargetOutHi: 620,
		MaxTokens:   1600,
		EchoCapRune: 2200,
	},
	{
		Label:       "1000-10000",
		RangeMin:    1000,
		RangeMax:    10000,
		TargetInLo:  1800,
		TargetInHi:  4800,
		TargetOutLo: 1200,
		TargetOutHi: 2200,
		MaxTokens:   4096,
		EchoCapRune: 4000,
	},
}

// Natural plain-English prose sentences so all major BPE tokenizers (Claude,
// GPT, DeepSeek, Gemini, Grok, GLM) stay tightly aligned with DeepSeek's
// 0.3 token/English-char heuristic without bracket/number tokenization spikes.
var englishCorpus = []string{
	"Harbor winds carried the scent of pine across the quiet pier while ferries waited for morning passengers.",
	"Engineers checked every pressure valve along the coastal pipeline before opening the main transfer gate.",
	"Fresh rain settled the dust along the mountain trail as hikers paused beside an old stone shelter.",
	"Automated weather buoys transmitted barometric readings every ten minutes to the regional research station.",
	"Small timber bridges linked the orchards to the valley road where market wagons gathered before sunrise.",
	"Signal lanterns flickered along the breakwater while distant cargo vessels adjusted course for deep water.",
	"Archive clerks cataloged ledger entries by season, noting rainfall totals and harvest dates in neat columns.",
	"Solar arrays on the western ridge generated steady output throughout the crisp afternoon sky.",
	"Botanists recorded blossom timing across twelve hillside plots to compare spring warming trends over decades.",
	"Railway crews inspected track joints and ballast drainage after the sudden overnight cloudburst passed.",
	"Local bakers stacked warm sourdough loaves on cedar shelves before unlocking the corner shop doors.",
	"Geologists mapped layered sandstone cliffs along the dry canyon floor using lightweight portable scanners.",
	"Migratory cranes circled slowly above the reed marsh before descending toward shallow silver pools.",
	"Dockworkers coiled heavy hemp ropes beside painted crates waiting for the afternoon coastal freighter.",
	"Librarians restored fragile coastal charts inside climate controlled rooms lit by soft indirect lamps.",
	"Astronomers aligned optical mirrors on the plateau as dry desert air cooled rapidly after sunset.",
}

var topicPrompts = []string{
	"a quiet coastal harbor waking up before sunrise",
	"a mountain valley railway station during early autumn",
	"a botanical garden conservatory after a brief afternoon rain",
	"a riverside market town preparing for its seasonal harvest",
	"an island lighthouse keeper logging changing ocean weather",
	"a hillside observatory watching clear winter skies",
}

// Round records one turn in the continuous 3-request token inflation probe.
type Round struct {
	Index                  int      `json:"index"`
	Range                  string   `json:"range"`
	TargetInput            int      `json:"target_input"`
	TargetOutput           int      `json:"target_output"`
	InputChars             int      `json:"input_chars"`
	EstimatedInput         int      `json:"estimated_input"`
	ReportedInput          int      `json:"reported_input"`
	InputReported          bool     `json:"input_reported"`
	InputRatio             *float64 `json:"input_ratio"`
	InputInflationPct      *float64 `json:"input_inflation_pct"`
	DeltaEstimatedInput    int      `json:"delta_estimated_input,omitempty"`
	DeltaReportedInput     int      `json:"delta_reported_input,omitempty"`
	DeltaInputInflationPct *float64 `json:"delta_input_inflation_pct,omitempty"`
	OutputChars            int      `json:"output_chars"`
	EstimatedOutput        int      `json:"estimated_output"`
	ReportedOutput         int      `json:"reported_output"`
	OutputReported         bool     `json:"output_reported"`
	ThinkingTokens         int      `json:"thinking_tokens,omitempty"`
	HiddenReasoning        bool     `json:"hidden_reasoning,omitempty"`
	OutputRatio            *float64 `json:"output_ratio"`
	OutputInflationPct     *float64 `json:"output_inflation_pct"`
	CacheRead              int      `json:"cache_read,omitempty"`
	CacheWrite             int      `json:"cache_write,omitempty"`
	Ms                     int64    `json:"ms"`
	Error                  string   `json:"error,omitempty"`
}

// Result is the verdict stored under verdict.token_inflation (non-scoring).
type Result struct {
	Status                 string   `json:"status"`
	Reason                 string   `json:"reason"`
	Method                 string   `json:"method"`
	Formula                string   `json:"formula"`
	Protocol               string   `json:"protocol,omitempty"`
	TotalEstimatedInput    int      `json:"total_estimated_input"`
	TotalReportedInput     int      `json:"total_reported_input"`
	InputInflationPct      *float64 `json:"input_inflation_pct"`
	DeltaInputInflationPct *float64 `json:"delta_input_inflation_pct,omitempty"`
	TotalEstimatedOutput   int      `json:"total_estimated_output"`
	TotalReportedOutput    int      `json:"total_reported_output"`
	OutputInflationPct     *float64 `json:"output_inflation_pct"`
	MaxInputInflationPct   *float64 `json:"max_input_inflation_pct,omitempty"`
	MaxOutputInflationPct  *float64 `json:"max_output_inflation_pct,omitempty"`
	Rounds                 []Round  `json:"rounds"`
	Note                   string   `json:"note"`
	Error                  string   `json:"error,omitempty"`
}

// EstimateTokens estimates token count following DeepSeek's documented rule:
// 1 English/ASCII character ≈ 0.3 token, 1 Chinese/CJK character ≈ 0.6 token.
// Ref: https://api-docs.deepseek.com/zh-cn/quick_start/token_usage/
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	var total float64
	for _, r := range text {
		if isCJK(r) {
			total += 0.6
		} else {
			total += 0.3
		}
	}
	n := int(math.Round(total))
	if n < 1 {
		return 1
	}
	return n
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0x3040 && r <= 0x30FF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func randBetween(rng *mathrand.Rand, lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + rng.Intn(hi-lo+1)
}

func buildEnglishPadding(targetTokens int, rng *mathrand.Rand) string {
	if targetTokens <= 0 {
		return ""
	}
	var b strings.Builder
	est := 0
	n := len(englishCorpus)
	start := rng.Intn(n)
	for step := 0; est < targetTokens; step++ {
		idx := (start + step + rng.Intn(3)) % n
		sentence := englishCorpus[idx]
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(sentence)
		est = EstimateTokens(b.String())
		if step > 2000 {
			break
		}
	}
	// Trim trailing sentences if we overshot significantly.
	out := b.String()
	if EstimateTokens(out) > targetTokens+40 {
		// Trim to approximate rune count matching targetTokens (~targetTokens / 0.3).
		wantRunes := int(math.Round(float64(targetTokens) / 0.3))
		runes := []rune(out)
		if wantRunes > 0 && wantRunes < len(runes) {
			cut := string(runes[:wantRunes])
			if sp := strings.LastIndexByte(cut, ' '); sp > wantRunes/2 {
				cut = cut[:sp]
			}
			out = strings.TrimSpace(cut)
		}
	}
	return out
}

func trimRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Noted."
	}
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func calcRatioAndPct(reported, estimated int) (*float64, *float64) {
	if estimated <= 0 {
		return nil, nil
	}
	ratio := round4(float64(reported) / float64(estimated))
	pct := round1((float64(reported) - float64(estimated)) / float64(estimated) * 100)
	return &ratio, &pct
}

func calcPct(reported, estimated int) *float64 {
	if estimated <= 0 {
		return nil
	}
	pct := round1((float64(reported) - float64(estimated)) / float64(estimated) * 100)
	return &pct
}

func formatSignedPct(p *float64) string {
	if p == nil {
		return "—"
	}
	if *p >= 0 {
		return fmt.Sprintf("+%.1f%%", *p)
	}
	return fmt.Sprintf("%.1f%%", *p)
}

func historyStats(history []gateway.ConversationMessage, prompt string) (chars int, est int) {
	for _, msg := range history {
		chars += utf8.RuneCountInString(msg.Content)
		est += EstimateTokens(msg.Content)
	}
	chars += utf8.RuneCountInString(prompt)
	est += EstimateTokens(prompt)
	return chars, est
}

// Run executes the 3-turn continuous multi-turn token inflation check across
// 10-100, 100-1000, and 1000-10000 token ranges with randomized targets.
func Run(ctx context.Context, gw gateway.Client, model string, timeout ...int) (Result, error) {
	rng := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	seconds := 0
	if len(timeout) > 0 {
		seconds = timeout[0]
	}
	return RunWithRand(ctx, gw, model, seconds, rng)
}

// RunWithRand is the deterministic entry point used by tests.
func RunWithRand(ctx context.Context, gw gateway.Client, model string, timeoutSeconds int, rng *mathrand.Rand) (Result, error) {
	if rng == nil {
		rng = mathrand.New(mathrand.NewSource(1))
	}
	res := Result{
		Status:  "unknown",
		Method:  MethodName,
		Formula: FormulaDoc,
		Rounds:  make([]Round, 0, len(defaultTiers)),
		Note:    "采用连续 3 轮多轮对话随机覆盖 10–100、100–1000、1000–10000 区间；按 DeepSeek 字符换算规则估算并与上游 usage 对比，暂不计入总分。",
	}

	topic := topicPrompts[rng.Intn(len(topicPrompts))]
	var history []gateway.ConversationMessage
	var prevValid *Round
	var firstValid *Round
	var lastValid *Round
	var lastErr error
	hiddenReasoningSeen := false

	for idx, tier := range defaultTiers {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		targetIn := randBetween(rng, tier.TargetInLo, tier.TargetInHi)
		targetOut := randBetween(rng, tier.TargetOutLo, tier.TargetOutHi)
		words := int(math.Round(float64(targetOut) / 1.55))
		if words < 15 {
			words = 15
		}

		var inst string
		if idx == 0 {
			inst = fmt.Sprintf("Write roughly %d English words in plain prose about %s. Use plain paragraphs only with no title or list.", words, topic)
		} else {
			inst = fmt.Sprintf("Continue the plain English passage above. Write roughly %d English words in natural paragraphs with no title or list.", words)
		}

		histChars, histEst := historyStats(history, inst)
		_ = histChars
		needPad := targetIn - histEst
		prompt := inst
		if needPad > 15 {
			pad := buildEnglishPadding(needPad, rng)
			if pad != "" {
				prompt = "Context notes: " + pad + "\n\n" + inst
			}
		}

		inChars, estIn := historyStats(history, prompt)
		req := gateway.CallRequest{
			Model:                 model,
			Prompt:                prompt,
			History:               append([]gateway.ConversationMessage(nil), history...),
			MaxTokens:             tier.MaxTokens,
			Stream:                true,
			TimeoutSeconds:        timeoutSeconds,
			SuppressDefaultEffort: true,
		}
		if gateway.IsDeepSeek(model) {
			req.Effort = "none"
		}

		start := time.Now()
		m, err := gw.CallMessages(ctx, req)
		elapsed := time.Since(start).Milliseconds()

		round := Round{
			Index:          idx + 1,
			Range:          tier.Label,
			TargetInput:    targetIn,
			TargetOutput:   targetOut,
			InputChars:     inChars,
			EstimatedInput: estIn,
			Ms:             elapsed,
		}

		if m.Protocol != "" {
			res.Protocol = m.Protocol
			gw.PinProtocol(m.Protocol)
		}

		errText := m.Err
		if err != nil {
			errText = err.Error()
		}
		if errText != "" {
			round.Error = errText
			lastErr = fmt.Errorf("第 %d 轮（%s）：%s", idx+1, tier.Label, errText)
			res.Rounds = append(res.Rounds, round)
			if gateway.PermanentRequestError(m.Status) {
				break
			}
			history = append(history,
				gateway.ConversationMessage{Role: "user", Content: prompt},
				gateway.ConversationMessage{Role: "assistant", Content: "Noted."},
			)
			continue
		}

		repIn := m.InputTokens + m.CacheRead + m.CacheCreation5m + m.CacheCreation1h
		inReported := m.UsagePresent || repIn > 0
		outReported := m.OutputReported || m.OutputTokens > 0

		visibleOut := m.Answer
		if m.ThinkingText != "" {
			visibleOut = m.ThinkingText + "\n" + m.Answer
		}
		outChars := utf8.RuneCountInString(visibleOut)
		estOut := EstimateTokens(visibleOut)

		round.ReportedInput = repIn
		round.InputReported = inReported
		round.CacheRead = m.CacheRead
		round.CacheWrite = m.CacheCreation5m + m.CacheCreation1h
		round.OutputChars = outChars
		round.EstimatedOutput = estOut
		round.ReportedOutput = m.OutputTokens
		round.OutputReported = outReported
		round.ThinkingTokens = m.ThinkingTokens
		if m.ThinkingText == "" && m.ThinkingTokens > 0 {
			round.HiddenReasoning = true
			hiddenReasoningSeen = true
		}

		if inReported && estIn > 0 {
			round.InputRatio, round.InputInflationPct = calcRatioAndPct(repIn, estIn)
			if prevValid != nil && prevValid.InputReported {
				dEst := estIn - prevValid.EstimatedInput
				dRep := repIn - prevValid.ReportedInput
				if dEst > 0 {
					round.DeltaEstimatedInput = dEst
					round.DeltaReportedInput = dRep
					round.DeltaInputInflationPct = calcPct(dRep, dEst)
				}
			}
		}
		if outReported && estOut > 0 {
			round.OutputRatio, round.OutputInflationPct = calcRatioAndPct(m.OutputTokens, estOut)
		}

		res.Rounds = append(res.Rounds, round)
		if inReported {
			rCopy := round
			if firstValid == nil {
				firstValid = &rCopy
			}
			lastValid = &rCopy
			prevValid = &rCopy
		}

		echoText := m.Answer
		if strings.TrimSpace(echoText) == "" {
			echoText = m.ThinkingText
		}
		history = append(history,
			gateway.ConversationMessage{Role: "user", Content: prompt},
			gateway.ConversationMessage{Role: "assistant", Content: trimRunes(echoText, tier.EchoCapRune)},
		)
	}

	summarize(&res, firstValid, lastValid, hiddenReasoningSeen)

	if len(res.Rounds) > 0 && res.Status == "unknown" && lastErr != nil {
		return res, lastErr
	}
	if ctx.Err() != nil && res.Status == "unknown" {
		return res, ctx.Err()
	}
	return res, nil
}

func summarize(res *Result, firstValid, lastValid *Round, hiddenReasoningSeen bool) {
	var sumEstIn, sumRepIn int
	var sumEstOut, sumRepOut, sumEffRepOut int
	var inUsable, outUsable int
	var maxInPct, maxOutPct *float64
	var statusSignal float64
	hasSignal := false

	consider := func(v float64) {
		if !hasSignal || v > statusSignal {
			statusSignal = v
			hasSignal = true
		}
	}

	// Compute multi-round input slope first: when available, gating input
	// inflation on delta_input_inflation_pct cancels fixed system-prompt /
	// framing overhead so honest routes with negative or near-zero slope never
	// false-trigger "inflated" from a small round's absolute ratio.
	if firstValid != nil && lastValid != nil && lastValid.Index > firstValid.Index {
		dEst := lastValid.EstimatedInput - firstValid.EstimatedInput
		dRep := lastValid.ReportedInput - firstValid.ReportedInput
		if dEst >= 100 {
			res.DeltaInputInflationPct = calcPct(dRep, dEst)
			if res.DeltaInputInflationPct != nil {
				consider(*res.DeltaInputInflationPct)
			}
		}
	}

	for _, r := range res.Rounds {
		if r.Error != "" {
			continue
		}
		if r.InputReported && r.EstimatedInput > 0 {
			inUsable++
			sumEstIn += r.EstimatedInput
			sumRepIn += r.ReportedInput
			if r.InputInflationPct != nil && r.EstimatedInput >= 100 {
				v := *r.InputInflationPct
				if maxInPct == nil || v > *maxInPct {
					cp := v
					maxInPct = &cp
				}
				if res.DeltaInputInflationPct == nil {
					consider(v)
				}
			}
			if res.DeltaInputInflationPct == nil && r.DeltaInputInflationPct != nil && r.DeltaEstimatedInput >= 100 {
				consider(*r.DeltaInputInflationPct)
			}
		}
		if r.OutputReported && r.EstimatedOutput > 0 {
			outUsable++
			sumEstOut += r.EstimatedOutput
			sumRepOut += r.ReportedOutput
			// When an upstream bills invisible reasoning tokens without returning
			// thinking text, exclude those hidden tokens from the alert threshold
			// while still displaying raw upstream usage in the table.
			effRepOut := r.ReportedOutput
			if r.HiddenReasoning && r.ThinkingTokens > 0 && effRepOut > r.ThinkingTokens {
				effRepOut -= r.ThinkingTokens
			}
			sumEffRepOut += effRepOut
			effPct := round1((float64(effRepOut) - float64(r.EstimatedOutput)) / float64(r.EstimatedOutput) * 100)
			if r.EstimatedOutput >= 100 {
				if maxOutPct == nil || effPct > *maxOutPct {
					cp := effPct
					maxOutPct = &cp
				}
				consider(effPct)
			}
		}
	}

	res.TotalEstimatedInput = sumEstIn
	res.TotalReportedInput = sumRepIn
	res.TotalEstimatedOutput = sumEstOut
	res.TotalReportedOutput = sumRepOut
	res.MaxInputInflationPct = maxInPct
	res.MaxOutputInflationPct = maxOutPct

	if inUsable > 0 && sumEstIn > 0 {
		res.InputInflationPct = calcPct(sumRepIn, sumEstIn)
		if res.DeltaInputInflationPct == nil && res.InputInflationPct != nil && sumEstIn >= 100 {
			consider(*res.InputInflationPct)
		}
	}
	if outUsable > 0 && sumEstOut > 0 {
		res.OutputInflationPct = calcPct(sumRepOut, sumEstOut)
		if !hiddenReasoningSeen && res.OutputInflationPct != nil && sumEstOut >= 100 {
			consider(*res.OutputInflationPct)
		}
	}

	if inUsable == 0 && outUsable == 0 {
		res.Status = "unknown"
		res.Reason = "上游未返回有效 token 用量，无法判断。"
		return
	}

	if !hasSignal {
		// Only tiny (<100 est) round succeeded; fall back to aggregate pct.
		if res.InputInflationPct != nil {
			consider(*res.InputInflationPct)
		}
		if res.OutputInflationPct != nil {
			consider(*res.OutputInflationPct)
		}
	}

	inStr := formatSignedPct(res.InputInflationPct)
	outDisplayPct := res.OutputInflationPct
	if hiddenReasoningSeen && outUsable > 0 && sumEstOut > 0 {
		outDisplayPct = calcPct(sumEffRepOut, sumEstOut)
	}
	outStr := formatSignedPct(outDisplayPct)

	switch {
	case hasSignal && statusSignal >= InflatedPct:
		res.Status = "inflated"
		res.Reason = fmt.Sprintf("总输入 %s，总输出 %s；存在明显 token 膨胀（暂不计分）。", inStr, outStr)
	case hasSignal && statusSignal >= ElevatedPct:
		res.Status = "elevated"
		res.Reason = fmt.Sprintf("总输入 %s，总输出 %s；部分区间高于估算参考（暂不计分）。", inStr, outStr)
	default:
		res.Status = "normal"
		res.Reason = fmt.Sprintf("总输入 %s，总输出 %s；三档区间均在正常分词误差范围内（暂不计分）。", inStr, outStr)
	}

	if hiddenReasoningSeen {
		res.Note += " 部分轮次上游计入了未展示的隐藏思考 token，已在状态判定中剔除以免误报。"
	}
}
