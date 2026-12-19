package tokenizer

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ProbeReply is the minimal token-count telemetry returned by one short probe.
type ProbeReply struct {
	InputTokens   int
	HasUsage      bool
	ResponseModel string
	Status        int
	Err           string
}

// Caller executes one short user prompt and returns the billed input token count
// (prompt_tokens for Chat, input_tokens for Responses, input+cache_create+cache_read
// for Anthropic Messages, promptTokenCount for Gemini).
type Caller interface {
	ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (ProbeReply, error)
}

// Options tunes adaptive probe concurrency, budget, and caps.
type Options struct {
	Concurrency    int
	MaxProbes      int
	TimeoutSeconds int
	StageBudget    time.Duration
}

// Verdict is the persisted report verdict for differential tokenizer detection.
type Verdict struct {
	Status           string       `json:"status"`         // consistent | inconsistent | uncertain | observed | skipped
	Kind             string       `json:"kind,omitempty"` // exact | related | unknown
	TopClass         string       `json:"top_class,omitempty"`
	TopLab           string       `json:"top_lab,omitempty"`
	TopLabName       string       `json:"top_lab_name,omitempty"`
	TopSeries        string       `json:"top_series,omitempty"`
	TopSeriesZh      string       `json:"top_series_zh,omitempty"`
	Confidence       float64      `json:"confidence,omitempty"`
	UnknownProb      float64      `json:"unknown_prob,omitempty"`
	Matched          int          `json:"matched,omitempty"`
	Compared         int          `json:"compared,omitempty"`
	Overhead         int          `json:"overhead,omitempty"`
	BaselineDrift    bool         `json:"baseline_drift,omitempty"`
	Answered         int          `json:"answered,omitempty"`
	BankClasses      int          `json:"bank_classes,omitempty"`
	ExpectedClasses  []string     `json:"expected_classes,omitempty"`
	ExpectedVendor   string       `json:"expected_vendor,omitempty"`
	FirstParty       bool         `json:"first_party,omitempty"`
	ClaimProbability float64      `json:"claim_probability,omitempty"`
	ClaimStatus      string       `json:"claim_status,omitempty"` // consistent | inconsistent | uncertain
	TopClasses       []ClassScore `json:"top_classes,omitempty"`
	TopLabs          []LabScore   `json:"top_labs,omitempty"`
	Reason           string       `json:"reason"`
	Note             string       `json:"note"`
	Error            string       `json:"error,omitempty"`
}

const defaultNote = "通过固定前后缀的短请求输入 Token 差分抵消隐藏系统提示词，在 62 类开源分词器与未公开分词器之间做贝叶斯开集识别；与模型回答文案无关，暂不计分仅作防伪佐证。"

// Run executes adaptive differential tokenizer probing against caller.
// It never fails the parent audit on upstream errors — instead returning Status="skipped".
func Run(ctx context.Context, caller Caller, bank *Bank, model string, opts Options) Verdict {
	v := Verdict{Status: "skipped", Note: defaultNote}
	if bank == nil {
		v.Reason = "分词器参考库未加载，跳过探测。"
		return v
	}
	v.BankClasses = len(bank.Classes)

	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > 6 {
		concurrency = 6
	}
	maxProbes := opts.MaxProbes
	if maxProbes <= 0 {
		maxProbes = 12
	}
	if maxProbes > len(bank.Probes) {
		maxProbes = len(bank.Probes)
	}
	perCallTimeout := opts.TimeoutSeconds
	if perCallTimeout <= 0 || perCallTimeout > 25 {
		perCallTimeout = 25
	}
	stageBudget := opts.StageBudget
	if stageBudget <= 0 {
		stageBudget = 40 * time.Second
	}
	stageCtx, cancel := context.WithTimeout(ctx, stageBudget)
	defer cancel()

	probeTexts := make(map[string]string, len(bank.Probes))
	for _, pr := range bank.Probes {
		probeTexts[pr.ID] = pr.Text
	}

	var (
		obs      []Observation
		asked    = map[string]bool{}
		post     *PosteriorResult
		firstErr string
	)

	runBatch := func(ids []string) bool {
		if len(ids) == 0 || stageCtx.Err() != nil {
			return false
		}
		type itemRes struct {
			id    string
			reply ProbeReply
			err   error
		}
		results := make([]itemRes, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			if id != "" {
				asked[id] = true
			}
			wg.Add(1)
			go func(idx int, pid string) {
				defer wg.Done()
				text := ""
				if pid != "" {
					text = probeTexts[pid]
				}
				prompt := bank.WrapProbe(text)
				rep, err := caller.ProbeTokenizerInput(stageCtx, model, prompt, perCallTimeout)
				results[idx] = itemRes{id: pid, reply: rep, err: err}
			}(i, id)
		}
		wg.Wait()

		failed := false
		for _, r := range results {
			if r.err != nil {
				if firstErr == "" {
					firstErr = r.err.Error()
				}
				failed = true
				continue
			}
			if !r.reply.HasUsage || r.reply.InputTokens < 0 {
				if firstErr == "" {
					if r.reply.Err != "" {
						firstErr = r.reply.Err
					} else {
						firstErr = "上游响应未返回输入 token 用量（usage），无法计算差分分词"
					}
				}
				failed = true
				continue
			}
			obs = append(obs, Observation{
				Probe:         r.id,
				Tokens:        r.reply.InputTokens,
				ResponseModel: r.reply.ResponseModel,
			})
		}
		if len(obs) > 0 {
			if p, err := ComputePosterior(bank, obs); err == nil {
				post = p
			}
		}
		return !failed && stageCtx.Err() == nil
	}

	// Round 1: baseline ("") + first (concurrency-1) highest-gain probes in parallel.
	initCount := concurrency - 1
	if initCount < 1 {
		initCount = 1
	}
	if initCount > maxProbes {
		initCount = maxProbes
	}
	firstBatch := append([]string{""}, NextProbes(bank, nil, asked, initCount)...)
	ok := runBatch(firstBatch)

	// Adaptive rounds until posterior settles or budget/cap reached.
	for ok && post != nil && !ProbingDone(post, maxProbes) {
		rem := maxProbes - post.Answered
		if rem <= 0 {
			break
		}
		batchSize := concurrency
		if batchSize > rem {
			batchSize = rem
		}
		next := NextProbes(bank, post, asked, batchSize)
		if len(next) == 0 {
			break
		}
		ok = runBatch(next)
	}

	// Closing baseline repeat to detect fluctuating hidden prompt overhead.
	if ok && post != nil && post.Answered >= DefaultMinProbes && stageCtx.Err() == nil {
		runBatch([]string{""})
	}

	if post == nil || post.Answered < 2 {
		v.Status = "skipped"
		v.Error = firstErr
		if firstErr != "" {
			v.Reason = fmt.Sprintf("未能采集足够的有效输入 token 差分样本，跳过分词器探测：%s", clipText(firstErr, 120))
		} else {
			v.Reason = "有效差分样本不足，跳过分词器探测。"
		}
		return v
	}

	// Detect baseline drift across repeated baselines or impossible negative probe
	// deltas (adding non-empty probe text inside <<<...>>> cannot shrink tokens by >5).
	firstBase := -1
	for _, o := range obs {
		if o.Probe == "" {
			if firstBase < 0 {
				firstBase = o.Tokens
			} else if o.Tokens != firstBase {
				v.BaselineDrift = true
			}
		}
	}
	if firstBase >= 0 && !v.BaselineDrift {
		for _, o := range obs {
			if o.Probe != "" && o.Tokens < firstBase-5 {
				v.BaselineDrift = true
				break
			}
		}
	}

	sum := SummarizeVerdict(bank, post, model)
	v.Kind = sum.Kind
	v.TopClass = sum.Top.ID
	v.TopLab = sum.Top.Lab
	v.TopLabName = sum.Top.LabName
	v.TopSeries = sum.Top.Series
	v.TopSeriesZh = sum.Top.SeriesZh
	v.Confidence = sum.Confidence
	v.UnknownProb = post.Unknown
	v.Matched = sum.Top.Matched
	v.Compared = sum.Top.Compared
	v.Overhead = sum.Top.Overhead
	v.Answered = post.Answered

	topN := 5
	if topN > len(post.Classes) {
		topN = len(post.Classes)
	}
	v.TopClasses = append([]ClassScore(nil), post.Classes[:topN]...)
	topLabs := 3
	if topLabs > len(post.Labs) {
		topLabs = len(post.Labs)
	}
	v.TopLabs = append([]LabScore(nil), post.Labs[:topLabs]...)

	if sum.Claim != nil {
		v.ExpectedClasses = sum.Claim.Expected
		v.ExpectedVendor = sum.Claim.Vendor
		v.FirstParty = sum.Claim.FirstParty
		v.ClaimProbability = sum.Claim.Probability
		v.ClaimStatus = sum.Claim.Status
		// If hidden overhead drifted mid-run or upstream errors cut probing short
		// before DefaultMinProbes, downgrade strong mismatch to uncertain so dynamic
		// prompt relays or thin aborted samples never cause false mismatch claims.
		if (v.BaselineDrift || post.Answered < DefaultMinProbes) && v.ClaimStatus == "inconsistent" {
			v.ClaimStatus = "uncertain"
		}
		v.Status = v.ClaimStatus
	} else {
		v.Status = "observed"
	}

	v.Reason = buildTokenizerReason(v)
	return v
}

func buildTokenizerReason(v Verdict) string {
	label := v.TopSeriesZh
	if label == "" {
		label = v.TopSeries
	}
	if label == "" {
		label = v.TopClass
	}
	var notes []string
	if v.BaselineDrift {
		notes = append(notes, "基线输入 token 存在漂移，置信度按保守处理")
	}
	if v.Status == "uncertain" && v.Answered > 0 && v.Answered < DefaultMinProbes {
		notes = append(notes, fmt.Sprintf("有效探针不足 %d 题，按保守处理", DefaultMinProbes))
	}
	extraNote := ""
	if len(notes) > 0 {
		extraNote = "（" + strings.Join(notes, "；") + "）"
	}
	bankClasses := v.BankClasses
	if bankClasses <= 0 {
		bankClasses = 62
	}
	switch v.Status {
	case "consistent":
		if len(v.ExpectedClasses) == 0 && v.ExpectedVendor != "" {
			return fmt.Sprintf("实测分词器为未公开专有分词器（P=%.1f%%），与 %s 闭源分词器特征一致（已测 %d 题，固定开销 %d tok）%s。", v.UnknownProb*100, v.ExpectedVendor, v.Answered, v.Overhead, extraNote)
		}
		return fmt.Sprintf("实测分词器命中 %s（%s，置信度 %.1f%%，%d/%d 精确对齐），与声称型号预期一致%s。", label, v.TopClass, v.Confidence*100, v.Matched, v.Compared, extraNote)
	case "inconsistent":
		if len(v.ExpectedClasses) == 0 && v.ExpectedVendor != "" {
			return fmt.Sprintf("声称 %s 闭源分词器模型，但实测输入 token 差分精确命中开源分词器 %s（%s，置信度 %.1f%%，%d/%d 对齐），疑似跨家族换壳或本地估算 usage。", v.ExpectedVendor, label, v.TopClass, v.Confidence*100, v.Matched, v.Compared)
		}
		switch v.Kind {
		case "unknown":
			return fmt.Sprintf("声称型号预期分词器为 %s，但实测未命中 %d 类开源分词器（未收录概率 %.1f%%，预期兼容概率 %.1f%%），存在明显分词器差异（疑似本地估算 usage 或跨家族换壳）。", strings.Join(v.ExpectedClasses, "/"), bankClasses, v.UnknownProb*100, v.ClaimProbability*100)
		case "related":
			return fmt.Sprintf("声称型号预期分词器为 %s，但实测差分偏离预期（最接近 %s/%s，相关概率 %.1f%%，%d/%d 对齐，预期兼容概率 %.1f%%），疑似本地估算 usage 或非预期分词器。", strings.Join(v.ExpectedClasses, "/"), label, v.TopClass, v.Confidence*100, v.Matched, v.Compared, v.ClaimProbability*100)
		default:
			return fmt.Sprintf("声称型号预期分词器为 %s，但实测命中 %s（%s，置信度 %.1f%%，兼容概率 %.1f%%），存在明显分词器差异。", strings.Join(v.ExpectedClasses, "/"), label, v.TopClass, v.Confidence*100, v.ClaimProbability*100)
		}
	case "uncertain":
		if v.Kind == "unknown" {
			return fmt.Sprintf("已测 %d 题差分样本，但输入 token 差分未收敛到已知分词器（未收录概率 %.1f%%，预期兼容概率 %.1f%%），暂不足以确证是否一致%s。", v.Answered, v.UnknownProb*100, v.ClaimProbability*100, extraNote)
		}
		return fmt.Sprintf("已测 %d 题差分样本（最接近 %s，兼容概率 %.1f%%），暂不足以确证是否一致%s。", v.Answered, label, v.ClaimProbability*100, extraNote)
	default:
		if v.Kind == "unknown" {
			return fmt.Sprintf("已测 %d 题，未命中 %d 类开源分词器（未收录概率 %.1f%%），推测为闭源或新型专有分词器%s。", v.Answered, bankClasses, v.UnknownProb*100, extraNote)
		}
		return fmt.Sprintf("已测 %d 题，最接近开源分词器 %s（%s，置信度 %.1f%%，%d/%d 对齐）%s。", v.Answered, label, v.TopClass, v.Confidence*100, v.Matched, v.Compared, extraNote)
	}
}

func clipText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}
