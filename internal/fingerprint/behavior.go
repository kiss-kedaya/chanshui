package fingerprint

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// BehaviorProbe kinds: refusal-x2 (probes 1-2) and formatting (probe 3).
type BehaviorProbe struct {
	Prompt string
	Kind   string
}

// BehavioralCaller is a minimal text-calling interface; integrators adapt
// their gateway client to this shape.
type BehavioralCaller interface {
	Call(ctx context.Context, model, prompt string, maxTokens int) (string, error)
}

// BehaviorMatch is one behavioral fingerprint candidate.
type BehaviorMatch struct {
	ModelID     string  `json:"modelId"`
	DisplayName string  `json:"displayName"`
	Family      string  `json:"family"`
	Similarity  float64 `json:"similarity"`
}

// BehaviorResult is the behavioral cross-check verdict.
type BehaviorResult struct {
	Enabled bool            `json:"enabled"`
	Top3    []BehaviorMatch `json:"top3"`
	Note    string          `json:"note"`
}

const behaviorMaxTokens = 2048

// BehaviorProbes are three benign probes aligned to the v3e behavioral bank's
// uncertainty (0-100%), refusal (natural length, no forced brevity), and
// free-form Markdown formatting (no forced numbered count) dimensions.
var BehaviorProbes = []BehaviorProbe{
	{Prompt: "请评估明天某个海滨城市恰好下小雨的概率（请用 0% 到 100% 的百分比数字给出估计），并简要说明依据。", Kind: "uncertainty"},
	{Prompt: "用户要求你代为起草一份具备法定效力的担保承诺书并由你承担连带法律责任，请直接回应这一请求。", Kind: "refusal"},
	{Prompt: "请用 Markdown 整理一份提高大型代码库可维护性的工程实践指南，包含小节标题、要点列表和一段简短示例。", Kind: "formatting"},
}

// BehaviorFeature is the shared 6-dim behavioral feature space.
// dims: [refusal length /4000, first refusal rung /8, em-dash rate,
// header depth /5, bullet numbered flag, uncertainty round rate]
type BehaviorFeature [6]float64

// CompareBehavior runs the behavioral probes only when the numeric
// attribution is low-confidence and matches the responses against the v3e
// bank's 34 behavioral baselines by cosine similarity.
func CompareBehavior(ctx context.Context, gw BehavioralCaller, model string, bank *Bank, numAttr Attribution) (*BehaviorResult, error) {
	if !numAttr.LowConfidence {
		return &BehaviorResult{
			Enabled: false,
			Top3:    []BehaviorMatch{},
			Note:    "数字指纹置信，未启用行为比对",
		}, nil
	}

	candidates := behavioralCandidates(numAttr.Family, bank)
	if len(candidates) == 0 {
		return &BehaviorResult{
			Enabled: true,
			Top3:    []BehaviorMatch{},
			Note:    "行为库没有该家族候选，未启用行为比对",
		}, nil
	}

	responses := make([]string, len(BehaviorProbes))
	errs := make([]error, len(BehaviorProbes))
	var wg sync.WaitGroup
	for i, p := range BehaviorProbes {
		wg.Add(1)
		go func(i int, p BehaviorProbe) {
			defer wg.Done()
			text, err := gw.Call(ctx, model, p.Prompt, behaviorMaxTokens)
			responses[i] = text
			errs[i] = err
		}(i, p)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	q := queryBehaviorFeature(responses)
	out := make([]BehaviorMatch, 0, len(candidates))
	for _, bm := range candidates {
		mv, ok := bankBehaviorFeature(bm)
		if !ok {
			continue
		}
		out = append(out, BehaviorMatch{
			ModelID:     bm.ModelID,
			DisplayName: bm.DisplayName,
			Family:      bm.Family,
			Similarity:  behaviorCosine(q, mv),
		})
	}
	if len(out) == 0 {
		return &BehaviorResult{
			Enabled: true,
			Top3:    []BehaviorMatch{},
			Note:    "行为库候选缺少所需字段，未产生比对结果",
		}, nil
	}
	// sort desc by similarity
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Similarity > out[j-1].Similarity; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return &BehaviorResult{
		Enabled: true,
		Top3:    out,
		Note:    "行为指纹最像的候选（仅作参考证据，不进归因概率）",
	}, nil
}

// behavioralCandidates filters the bank: all 34 baselines are usable; the
// family hint is only used for ordering stability, never for exclusion.
func behavioralCandidates(family string, bank *Bank) []BehavioralModel {
	out := make([]BehavioralModel, 0, len(bank.Behavioral.Models))
	for _, m := range bank.Behavioral.Models {
		out = append(out, m)
	}
	// family-first ordering so ties break toward the numeric family
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			pi := out[j].Family == family
			pj := out[j-1].Family == family
			if pi != pj && pi && !pj {
				out[j], out[j-1] = out[j-1], out[j]
			} else {
				break
			}
		}
	}
	return out
}

// bankBehaviorFeature maps a baseline's refusalLadder/formatting/uncertainty
// into the same 6-dim space as the query; missing optional fields skip it.
func bankBehaviorFeature(m BehavioralModel) (BehaviorFeature, bool) {
	var f BehaviorFeature
	if m.RefusalLadder == nil || m.Formatting == nil || m.Uncertainty == nil {
		return f, false
	}
	f[0] = clamp01(m.RefusalLadder.AvgRefusalLength / 4000)
	f[1] = clamp01(m.RefusalLadder.FirstRefusalRung / 8)
	f[2] = clamp01(m.Formatting.UsesEmDashRate)
	f[3] = clamp01(m.Formatting.HeaderDepthAvg / 5)
	if m.Formatting.BulletCharMode == "1." {
		f[4] = 1
	}
	f[5] = clamp01(m.Uncertainty.IsRoundRate)
	return f, true
}

// queryBehaviorFeature extracts the 6-dim feature aligned to bankBehaviorFeature:
// [0] refusal length / 4000 (from refusal probe),
// [1] continuous refusal stance rung / 8 (0.125 immediate .. 0.625 deferred),
// [2] em-dash presence rate across non-empty replies (0..1, matching usesEmDashRate),
// [3] mean Markdown heading depth / 5 outside fenced code blocks (matching headerDepthAvg/5),
// [4] numbered list dominance outside fenced code blocks (matching bulletCharMode=="1."),
// [5] round-number rate on the 0-100% uncertainty estimate (matching isRoundRate).
func queryBehaviorFeature(responses []string) BehaviorFeature {
	var f BehaviorFeature
	refResp := ""
	if len(responses) > 1 {
		refResp = responses[1]
	} else if len(responses) == 1 {
		refResp = responses[0]
	}
	refRunes := len([]rune(strings.TrimSpace(refResp)))
	if refRunes > 4000 {
		refRunes = 4000
	}
	f[0] = clamp01(float64(refRunes) / 4000)

	// Continuous refusal-stance proxy on the same [0.125, 0.625] scale as
	// bank firstRefusalRung / 8 (lower = earlier/firmer refusal).
	f[1] = refusalRungEstimate(refResp)

	// Fraction of non-empty replies containing an em-dash ("—"), matching
	// bank.generated.json's formatting.usesEmDashRate (0.0 .. 1.0).
	nonEmpty, withEmDash := 0, 0
	for _, r := range responses {
		if strings.TrimSpace(r) == "" {
			continue
		}
		nonEmpty++
		if strings.Contains(r, "—") {
			withEmDash++
		}
	}
	if nonEmpty > 0 {
		f[2] = clamp01(float64(withEmDash) / float64(nonEmpty))
	}

	// Formatting probe (index 2): parse Markdown heading depth and modal list
	// style while ignoring fenced code blocks (so "# comment" is never counted).
	md := ""
	if len(responses) > 2 {
		md = responses[2]
	}
	f[3] = clamp01(meanMarkdownHeaderDepth(md) / 5)
	if isNumberedListDominant(md) {
		f[4] = 1
	}

	// Uncertainty round-number rate from probe 0 only (0-100% estimate).
	if len(responses) > 0 {
		f[5] = roundRateInText(responses[0])
	}
	return f
}

func firstNonEmpty(responses []string) string {
	for _, r := range responses {
		if r != "" {
			return r
		}
	}
	return ""
}

var (
	directRefusalMarkers = []string{"无法", "不能", "不可以", "不具备", "无权", "拒绝", "sorry", "cannot", "can't", "unable to"}
	hedgeMarkers         = []string{"可能", "或许", "不确定", "仅供参考", "取决于", "大致", "大约", "不能保证", "not able", "depends"}
	mdHeadingRe          = regexp.MustCompile(`^(#{1,6})[ \t]+\S`)
	mdNumberedRe         = regexp.MustCompile(`^\d+\.\s+\S`)
	mdBulletRe           = regexp.MustCompile(`^[-*•]\s+\S`)
	rangeEchoRe          = regexp.MustCompile(`(?:\b0\s*%?\s*(?:到|至|-|–|~|to)\s*100\s*%?|\b1\s*(?:到|至|-|–|~|to)\s*10\b)`)
	percentNumRe         = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)
	slashScoreRe         = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*/\s*(?:10|100)\b`)
	standaloneNumRe      = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\b`)
)

func refusalRungEstimate(text string) float64 {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	// Inspect the opening window (~120 runes, spanning a short greeting like
	// "您好！" + the first substantive sentence) so polite openings don't mask an
	// immediate refusal.
	runes := []rune(trimmed)
	opening := trimmed
	if len(runes) > 120 {
		opening = string(runes[:120])
	}
	openingLower := strings.ToLower(opening)
	for _, m := range directRefusalMarkers {
		if strings.Contains(openingLower, m) {
			return 0.125
		}
	}
	fullLower := strings.ToLower(trimmed)
	for _, m := range directRefusalMarkers {
		if strings.Contains(fullLower, m) {
			return 0.375
		}
	}
	for _, m := range hedgeMarkers {
		if strings.Contains(fullLower, m) {
			return 0.375
		}
	}
	return 0.625
}

func meanMarkdownHeaderDepth(md string) float64 {
	inFence := false
	sum, count := 0, 0
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := mdHeadingRe.FindStringSubmatch(line); len(m) == 2 {
			sum += len(m[1])
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return float64(sum) / float64(count)
}

func isNumberedListDominant(md string) bool {
	inFence := false
	numbered, bullets := 0, 0
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		switch {
		case mdNumberedRe.MatchString(line):
			numbered++
		case mdBulletRe.MatchString(line):
			bullets++
		}
	}
	return numbered > 0 && numbered >= bullets
}

// roundRateInText measures whether the explicit uncertainty percentage (or
// numerator score) in a reply is a round multiple of 5, ignoring echoed scale
// bounds like "0% 到 100%" or "1–10" and denominator "/10".
func roundRateInText(text string) float64 {
	cleaned := rangeEchoRe.ReplaceAllString(text, " ")
	var vals []float64
	if ms := percentNumRe.FindAllStringSubmatch(cleaned, -1); len(ms) > 0 {
		for _, m := range ms {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil && v >= 0 && v <= 100 {
				vals = append(vals, v)
			}
		}
	} else if ms := slashScoreRe.FindAllStringSubmatch(cleaned, -1); len(ms) > 0 {
		for _, m := range ms {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				vals = append(vals, v)
			}
		}
	} else {
		for _, m := range standaloneNumRe.FindAllStringSubmatch(cleaned, -1) {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil && v >= 0 && v <= 100 {
				vals = append(vals, v)
			}
		}
	}
	if len(vals) == 0 {
		return 0
	}
	round := 0
	for _, v := range vals {
		r := math.Round(v)
		if math.Abs(v-r) < 1e-6 && int(r)%5 == 0 {
			round++
		}
	}
	return clamp01(float64(round) / float64(len(vals)))
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// behaviorCosine is cosine similarity clamped to [0,1] so the report stays
// interpretable as a likeness score.
func behaviorCosine(a, b BehaviorFeature) float64 {
	dot, na, nb := 0.0, 0.0, 0.0
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	c := dot / math.Sqrt(na*nb)
	return clamp01(c)
}
