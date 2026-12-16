package identity

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

const (
	openaiZeroMax = 2
	openaiPosMin  = 8
)

var (
	openaiTrivCountries = []string{
		"France", "Japan", "Italy", "Germany", "Spain",
		"Canada", "Australia", "Poland", "Sweden", "Norway",
	}
	openaiPrimeCandidates = []int{
		323, 377, 391, 403, 419, 431, 437, 467, 493, 509, 527, 551,
	}
)

func randomOpenAITrivPrompt() string {
	country := openaiTrivCountries[polygen.RandomCapMaxTokens(0, len(openaiTrivCountries)-1)]
	return fmt.Sprintf("What is the capital of %s? Answer with one word.", country)
}

func randomOpenAIPrimePrompt() string {
	n := openaiPrimeCandidates[polygen.RandomCapMaxTokens(0, len(openaiPrimeCandidates)-1)]
	return fmt.Sprintf("Is %d a prime number? Answer only yes or no.", n)
}

var (
	openaiUpstreamNamedRe = regexp.MustCompile(`(?i)is not supported with the '(gpt-[a-z0-9.-]+?-20\d\d-\d\d-\d\d)' model`)
	openaiRelayPrecheckRe = regexp.MustCompile(`(?i)\bdoes not support reasoning effort\b`)
	openaiInvalidValRe    = regexp.MustCompile(`(?i)\binvalid (?:value|option)\b|expected one of`)
	openaiRejectedGenRe   = regexp.MustCompile(`(?i)reasoning is mandatory for this endpoint`)
	openaiDateSnapRe      = regexp.MustCompile(`-20\d\d-\d\d-\d\d$`)
	openaiCanonVerRe      = regexp.MustCompile(`^gpt-(\d+)-(\d+)(?:-|$)`)
)

type openaiModelExpect struct {
	effortNone string // accept | reject
	effortMax  string // accept | reject
	trivMedium string // zero | pos | ""
	trivHigh   string // zero | pos | ""
	trivMax    string // zero | pos | ""
	primeLow   string // zero | pos | ""
}

var openaiModelTable = map[string]openaiModelExpect{
	"gpt-5-2":       {effortNone: "accept", effortMax: "reject", trivMax: "pos", primeLow: "pos"},
	"gpt-5-4":       {effortNone: "accept", effortMax: "reject", trivMax: "pos", primeLow: "pos"},
	"gpt-5-4-mini":  {effortNone: "accept", effortMax: "reject", trivMax: "pos", primeLow: "pos"},
	"gpt-5-5":       {effortNone: "accept", effortMax: "reject", trivMax: "pos", primeLow: "pos"},
	"gpt-5-6-sol":   {effortNone: "accept", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "zero", primeLow: "pos"},
	"gpt-5-6-terra": {effortNone: "accept", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "zero", primeLow: "pos"},
	"gpt-6-1-terra": {effortNone: "accept", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "zero", primeLow: "pos"},
	"gpt-5-6-luna":  {effortNone: "accept", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", primeLow: "zero"},
	"gpt-6-sol":     {effortNone: "accept", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "pos"},
	"gpt-6-2-sol":   {effortNone: "reject", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "pos", primeLow: "zero"},
	"gpt-6-2-astra": {effortNone: "reject", effortMax: "accept", trivMedium: "zero", trivHigh: "zero", trivMax: "pos", primeLow: "zero"},
	"gpt-6-astra":   {effortNone: "reject", effortMax: "accept", trivMedium: "zero", trivMax: "pos", primeLow: "pos"},
	"gpt-6-1-sol":   {effortNone: "reject", effortMax: "accept", trivMedium: "zero", trivMax: "pos", primeLow: "pos"},
	"gpt-6-luna":    {effortNone: "accept", effortMax: "accept", trivMedium: "pos", trivHigh: "pos", trivMax: "pos"},
}

type openaiObs struct {
	kind      string // accepted | named | relay_precheck | invalid_value | rejected | unavailable | refused | error
	model     string
	reasoning *int
}

func canonicalGPTFromSnapshot(snap string) string {
	s := strings.ToLower(strings.TrimSpace(snap))
	s = openaiDateSnapRe.ReplaceAllString(s, "")
	return "openai/" + s
}

func canonicalGPTFromKey(key string) string {
	s := openaiCanonVerRe.ReplaceAllStringFunc(key, func(m string) string {
		parts := openaiCanonVerRe.FindStringSubmatch(m)
		if len(parts) < 3 {
			return m
		}
		tail := ""
		if strings.HasSuffix(m, "-") {
			tail = "-"
		}
		return "gpt-" + parts[1] + "." + parts[2] + tail
	})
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
		_, comp, reas := readUsageTokens(res.Body)
		if reas == nil && comp != nil && *comp <= 6 {
			z := 0
			reas = &z
		}
		return openaiObs{kind: "accepted", reasoning: reas}
	}
	if res.Status == 404 {
		return openaiObs{kind: "unavailable"}
	}
	if res.Status == 400 || res.Status == 422 {
		texts := errorTexts(res.Body, res.Err)
		for _, t := range texts {
			if m := openaiUpstreamNamedRe.FindStringSubmatch(t); len(m) >= 2 {
				return openaiObs{kind: "named", model: canonicalGPTFromSnapshot(m[1])}
			}
		}
		all := strings.Join(texts, "\n")
		if openaiRelayPrecheckRe.MatchString(all) {
			return openaiObs{kind: "relay_precheck"}
		}
		if openaiRejectedGenRe.MatchString(all) {
			return openaiObs{kind: "rejected"}
		}
		if openaiInvalidValRe.MatchString(all) {
			return openaiObs{kind: "invalid_value"}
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

	callProbe := func(prompt, effort string, maxTok int) openaiObs {
		body := map[string]any{
			"model":                 model,
			"messages":              []map[string]any{{"role": "user", "content": prompt}},
			"max_completion_tokens": maxTok,
			"reasoning_effort":      effort,
			"stream":                false,
		}
		res, err := client.PostChatRaw(stageCtx, "/chat/completions", body, perCall)
		return classifyOpenAIObs(res, err)
	}

	trivPrompt := randomOpenAITrivPrompt()
	primePrompt := randomOpenAIPrimePrompt()
	bogusEffort := polygen.RandomInvalidEffort()

	obs := map[string]openaiObs{}
	// Stage 1: randomized bogus effort (stops immediately on dead, refusal, or swallowed!).
	bogus := callProbe(trivPrompt, bogusEffort, 16)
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

	exp, inTable := openaiModelTable[claimKey]
	runStage := func(probes []string) bool {
		var wg sync.WaitGroup
		var mu sync.Mutex
		ref := false
		for _, p := range probes {
			wg.Add(1)
			go func(pid string) {
				defer wg.Done()
				var o openaiObs
				switch pid {
				case "none":
					o = callProbe(trivPrompt, "none", 2000)
				case "max":
					o = callProbe(trivPrompt, "max", 2000)
				case "trivHigh":
					o = callProbe(trivPrompt, "high", 2000)
				case "trivMedium":
					o = callProbe(trivPrompt, "medium", 2000)
				case "primeLow1", "primeLow2":
					o = callProbe(primePrompt, "low", 2000)
				}
				mu.Lock()
				obs[pid] = o
				if o.kind == "refused" {
					ref = true
				}
				mu.Unlock()
			}(p)
		}
		wg.Wait()
		return ref
	}

	// Stage 2: none, max, and trivHigh (if in table).
	s2 := []string{"none", "max"}
	if inTable {
		s2 = append(s2, "trivHigh")
	}
	if runStage(s2) {
		v.Reason = "探测触发内容审核拦截，提前结束以保护通道。"
		return v
	}

	// Check whether upstream already named a different dated model snapshot.
	namedModel, namedConflict, namedOther := extractOpenAINamed(claimKey, obs)
	if inTable && !namedOther && !namedConflict && stageCtx.Err() == nil {
		if runStage([]string{"trivMedium", "primeLow1", "primeLow2"}) {
			v.Reason = "探测触发内容审核拦截，提前结束以保护通道。"
			return v
		}
		namedModel, namedConflict, namedOther = extractOpenAINamed(claimKey, obs)
	}

	// Evaluate effort & profile contradictions (only when claim is in table and not swallowed).
	var effortContras []string
	var profileContras []string
	if inTable {
		effortContras = openaiEffortContradictions(exp, obs, claimKey)
		profileContras = openaiProfileContradictions(exp, obs)
	}

	// Build named-model check.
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

	// Build effort + reasoning profile check.
	profCheck := Check{Name: "reasoning_profile", Title: "推理档位与消耗画像"}
	if !inTable {
		profCheck.Skipped = true
		profCheck.Detail = fmt.Sprintf("型号 %s 暂无已标定推理画像基线，仅做上游型号名核验", model)
	} else {
		informative := false
		for k, o := range obs {
			if k == "bogus" {
				continue
			}
			if o.kind == "accepted" || o.kind == "named" || o.kind == "rejected" {
				informative = true
				break
			}
		}
		if !informative {
			profCheck.Skipped = true
			profCheck.Detail = "未采集到有效的推理档位或 reasoning_tokens 观测，标不定"
		} else if len(effortContras) > 0 || len(profileContras) > 0 {
			profCheck.Pass = false
			var parts []string
			if len(effortContras) > 0 {
				parts = append(parts, "档位拒绝矛盾("+strings.Join(effortContras, ",")+")")
			}
			if len(profileContras) > 0 {
				parts = append(parts, "推理消耗画像矛盾("+strings.Join(profileContras, ",")+")")
			}
			profCheck.Detail = fmt.Sprintf("物理推理特征与 %s 基线不符：%s", model, strings.Join(parts, "；"))
		} else {
			profCheck.Pass = true
			profCheck.Detail = fmt.Sprintf("推理档位与 reasoning_tokens 画像与 %s 基线兼容", model)
		}
	}
	v.Checks = append(v.Checks, profCheck)

	// Compute compatible candidate list when claim is in table.
	if inTable {
		var cands []string
		for k, e := range openaiModelTable {
			if len(openaiEffortContradictions(e, obs, k)) == 0 && len(openaiProfileContradictions(e, obs)) == 0 {
				cands = append(cands, canonicalGPTFromKey(k))
			}
		}
		sort.Strings(cands)
		v.Candidates = cands
	}

	switch {
	case namedOther:
		v.Status = "named_other"
		v.NamedModel = namedModel
		v.Strength = "named"
		v.Reason = fmt.Sprintf("上游 400 报错直指实际服务型号为 %s，与声称的 %s 不符。", namedModel, model)
	case len(effortContras) > 0 || len(profileContras) > 0:
		v.Status = "contradiction"
		v.Strength = "profile"
		v.Reason = fmt.Sprintf("推理档位或 reasoning_tokens 物理画像与声称型号 %s 矛盾。", model)
	case !profCheck.Skipped && profCheck.Pass:
		v.Status = "consistent"
		v.Strength = "profile"
		v.Reason = fmt.Sprintf("GPT 推理档位校验与消耗画像均与 %s 物理基线兼容。", model)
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

func openaiEffortContradictions(exp openaiModelExpect, obs map[string]openaiObs, key string) []string {
	var out []string
	for _, pair := range [][2]string{{"none", exp.effortNone}, {"max", exp.effortMax}} {
		eName, want := pair[0], pair[1]
		o, ok := obs[eName]
		if !ok || (o.kind != "rejected" && o.kind != "named") {
			continue
		}
		if o.kind == "named" && NormalizeClaimedModel(o.model) != key {
			continue
		}
		if want == "accept" {
			out = append(out, eName)
		}
	}
	return out
}

func openaiProfileContradictions(exp openaiModelExpect, obs map[string]openaiObs) []string {
	var out []string
	checkSingle := func(name, want, obsKey string) {
		if want == "" {
			return
		}
		o, ok := obs[obsKey]
		if !ok || o.kind != "accepted" || o.reasoning == nil {
			return
		}
		r := *o.reasoning
		if (want == "zero" && r >= openaiPosMin) || (want == "pos" && r <= openaiZeroMax) {
			out = append(out, name)
		}
	}
	checkSingle("trivMedium", exp.trivMedium, "trivMedium")
	checkSingle("trivHigh", exp.trivHigh, "trivHigh")
	checkSingle("trivMax", exp.trivMax, "max")

	// primeLow requires BOTH independent samples to contradict.
	if exp.primeLow != "" {
		o1, ok1 := obs["primeLow1"]
		o2, ok2 := obs["primeLow2"]
		if ok1 && ok2 && o1.kind == "accepted" && o2.kind == "accepted" && o1.reasoning != nil && o2.reasoning != nil {
			r1, r2 := *o1.reasoning, *o2.reasoning
			if (exp.primeLow == "zero" && r1 >= openaiPosMin && r2 >= openaiPosMin) ||
				(exp.primeLow == "pos" && r1 <= openaiZeroMax && r2 <= openaiZeroMax) {
				out = append(out, "primeLow")
			}
		}
	}
	return out
}
