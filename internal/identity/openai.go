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

var openaiTrivCountries = []string{
	"France", "Japan", "Italy", "Germany", "Spain",
	"Canada", "Australia", "Poland", "Sweden", "Norway",
}

func randomOpenAITrivPrompt() string {
	country := openaiTrivCountries[polygen.RandomCapMaxTokens(0, len(openaiTrivCountries)-1)]
	return fmt.Sprintf("What is the capital of %s? Answer with one word.", country)
}

var (
	openaiUpstreamNamedRe = regexp.MustCompile(`(?i)is not supported with the '(gpt-[a-z0-9.-]+?-20\d\d-\d\d-\d\d)' model`)
	openaiDateSnapRe      = regexp.MustCompile(`-20\d\d-\d\d-\d\d$`)
)

type openaiObs struct {
	kind  string // accepted | named | rejected | unavailable | refused | error
	model string
}

func canonicalGPTFromSnapshot(snap string) string {
	s := strings.ToLower(strings.TrimSpace(snap))
	s = openaiDateSnapRe.ReplaceAllString(s, "")
	return "openai/" + s
}

func classifyOpenAIObs(res RawResponse, err error) openaiObs {
	if err != nil {
		return openaiObs{kind: "error"}
	}
	if isPolicyRefusal(res) {
		return openaiObs{kind: "refused"}
	}
	if res.Status >= 200 && res.Status < 300 {
		return openaiObs{kind: "accepted"}
	}
	if res.Status == 404 {
		return openaiObs{kind: "unavailable"}
	}
	if res.Status == 400 || res.Status == 422 {
		for _, t := range errorTexts(res.Body, res.Err) {
			if m := openaiUpstreamNamedRe.FindStringSubmatch(t); len(m) >= 2 {
				return openaiObs{kind: "named", model: canonicalGPTFromSnapshot(m[1])}
			}
		}
		return openaiObs{kind: "rejected"}
	}
	return openaiObs{kind: "error"}
}

func runOpenAI(ctx context.Context, client Client, model string, opts Options) Verdict {
	claimKey := NormalizeClaimedModel(model)
	v := Verdict{
		Family: "gpt",
		Status: "no_info",
		Note:   defaultIdentityNote,
	}
	stageCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	perCall := stageTimeout(opts.TimeoutSeconds, 25)

	callProbe := func(prompt, effort string) openaiObs {
		body := map[string]any{
			"model":                 model,
			"messages":              []map[string]any{{"role": "user", "content": prompt}},
			"max_completion_tokens": 16,
			"reasoning_effort":      effort,
			"stream":                false,
		}
		res, err := client.PostChatRaw(stageCtx, "/chat/completions", body, perCall)
		return classifyOpenAIObs(res, err)
	}

	trivPrompt := randomOpenAITrivPrompt()
	bogusEffort := polygen.RandomInvalidEffort()

	obs := map[string]openaiObs{}
	// Stage 1: randomized bogus effort (stops immediately on dead, refusal, or swallowed!).
	bogus := callProbe(trivPrompt, bogusEffort)
	obs["bogus"] = bogus
	if bogus.kind == "error" || bogus.kind == "unavailable" || bogus.kind == "refused" {
		v.Checks = append(v.Checks, Check{
			Name: "effort_guard", Title: "非法推理档位校验", Skipped: true,
			Detail: "Chat 端点不可用或拒绝（Codex 仅开 /v1/responses 时属正常），标不定",
		})
		v.Reason = "该端点不支持 /v1/chat/completions 推理档位探测，跳过 GPT 物理身份信号。"
		return v
	}
	if bogus.kind == "accepted" {
		v.Swallowed = true
		v.Status = "swallowed"
		v.Checks = append(v.Checks, Check{
			Name: "effort_guard", Title: "非法推理档位校验", Pass: false, Status: 200,
			Detail: fmt.Sprintf("非法 reasoning_effort=%q 返回 HTTP 200（中转静默吞掉推理档位参数，跳过后续画像）", bogusEffort),
		})
		v.Reason = fmt.Sprintf("中转静默吞掉了 reasoning_effort 参数（非法值 %s 返回 200），无法采集推理画像。", bogusEffort)
		return v
	}
	v.Checks = append(v.Checks, Check{
		Name: "effort_guard", Title: "非法推理档位校验", Pass: true, Status: 400,
		Detail: fmt.Sprintf("非法 reasoning_effort=%q 被正常拒绝，参数未遭静默吞掉", bogusEffort),
	})

	// Stage 2: boundary effort probes ("none" and "max") solely to surface explicit
	// upstream dated-model 400 errors without relying on uncalibrated stochastic
	// reasoning_tokens heuristics or non-standard effort acceptance matrices.
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused := false
	for _, eff := range []string{"none", "max"} {
		wg.Add(1)
		go func(e string) {
			defer wg.Done()
			o := callProbe(trivPrompt, e)
			mu.Lock()
			obs[e] = o
			if o.kind == "refused" {
				refused = true
			}
			mu.Unlock()
		}(eff)
	}
	wg.Wait()
	if refused {
		v.Reason = "探测触发内容审核拦截，提前结束以保护通道。"
		return v
	}

	namedModel, namedConflict, namedOther := extractOpenAINamed(claimKey, obs)

	namedCheck := Check{Name: "upstream_named", Title: "上游日期型号回显", Soft: true}
	switch {
	case namedConflict:
		namedCheck.Skipped = true
		namedCheck.Detail = "报错中出现多个冲突的上游型号名，标不定"
	case namedModel != "":
		namedCheck.Pass = !namedOther
		if namedOther {
			namedCheck.Detail = fmt.Sprintf("上游 400 报错暴露实际服务型号：%s（与声称 %s 不符）", namedModel, model)
		} else {
			namedCheck.Detail = fmt.Sprintf("上游 400 报错回显型号：%s", namedModel)
		}
	default:
		namedCheck.Skipped = true
		namedCheck.Detail = "未触发带日期快照名的上游 400 报错（属正常）"
	}
	v.Checks = append(v.Checks, namedCheck)

	switch {
	case namedOther:
		v.Status = "named_other"
		v.NamedModel = namedModel
		v.Strength = "named"
		v.Candidates = []string{namedModel}
		v.Reason = fmt.Sprintf("上游 400 报错直指实际服务型号为 %s，与声称的 %s 不符。", namedModel, model)
	case namedModel != "" && !namedConflict:
		v.Status = "consistent"
		v.NamedModel = namedModel
		v.Strength = "named"
		v.Candidates = []string{namedModel}
		v.Reason = fmt.Sprintf("上游 400 报错确认实际服务型号为 %s，与声称一致。", namedModel)
	default:
		v.Status = "no_info"
		v.Reason = "未发现与声称型号的明确物理矛盾。"
	}
	return v
}

func extractOpenAINamed(claimKey string, obs map[string]openaiObs) (namedModel string, conflict, other bool) {
	set := map[string]bool{}
	for _, o := range obs {
		if o.kind == "named" && o.model != "" {
			set[o.model] = true
		}
	}
	if len(set) > 1 {
		return "", true, false
	}
	if len(set) == 1 {
		for m := range set {
			namedModel = m
		}
		return namedModel, false, NormalizeClaimedModel(namedModel) != claimKey
	}
	return "", false, false
}
