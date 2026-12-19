package kimicheck

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// RawResponse mirrors gateway.ChatRawResult so kimicheck stays decoupled from
// net/http and straightforward to unit-test.
type RawResponse struct {
	Status      int
	ContentType string
	Body        []byte
	SSEData     []string
	Ms          int64
	Err         string
}

type Client interface {
	PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (RawResponse, error)
}

type Check struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Status  int    `json:"status,omitempty"`
	Pass    bool   `json:"pass"`
	Skipped bool   `json:"skipped,omitempty"`
	Soft    bool   `json:"soft,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type Verdict struct {
	Status           string  `json:"status"` // verified | suspicious | failed | unknown
	Verified         *bool   `json:"verified"`
	ModelGeneration  string  `json:"model_generation,omitempty"` // k3 | k2.5+ | k2 | moonshot-v1
	VendorMode       string  `json:"vendor_mode,omitempty"`      // official_1p | opensource_3p | unknown
	Passed           int     `json:"passed"`
	Total            int     `json:"total"`
	HardPassed       int     `json:"hard_passed"`
	HardTotal        int     `json:"hard_total"`
	SoftlandDetected bool    `json:"softland_detected,omitempty"`
	PromptTokensObs  int     `json:"prompt_tokens_observed,omitempty"`
	PromptTokensExp  int     `json:"prompt_tokens_expected,omitempty"`
	ToolCallID       string  `json:"tool_call_id,omitempty"`
	Reason           string  `json:"reason"`
	Note             string  `json:"note"`
	Checks           []Check `json:"checks"`
	Error            string  `json:"error,omitempty"`
}

const (
	// Official KVV prompt_tokens groundtruth constants from
	// MoonshotAI/Kimi-Vendor-Verifier testdata/prompt_token_cases/cases.jsonl.
	k3BasicChatExpected    = 91
	k3ThinkOffExpected     = 36
	kvvMaxOvercount1P      = 3
	kvvOpenSourceVLLMDelta = 3
)

var (
	k3GenRe  = regexp.MustCompile(`(^|[-_.])k3([.-]|$)`)
	k25GenRe = regexp.MustCompile(`(^|[-_.])k2\.[5-9]|k2-thinking`)
)

// DetectGeneration classifies a Kimi / Moonshot model string so K3-only KVV
// contracts (exact lai_v9 prompt_tokens groundtruth and messages[].tools
// dynamic tools) never cause false negatives on K2 / K2.5 / Moonshot-v1.
func DetectGeneration(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case k3GenRe.MatchString(m):
		return "k3"
	case k25GenRe.MatchString(m):
		return "k2.5+"
	case strings.HasPrefix(m, "moonshot-v1"):
		return "moonshot-v1"
	default:
		return "k2"
	}
}

func probeTimeout(timeoutSeconds, capSeconds int) int {
	if timeoutSeconds <= 0 || timeoutSeconds > capSeconds {
		return capSeconds
	}
	return timeoutSeconds
}

func isTransient(status int, err error) bool {
	if err != nil {
		return true
	}
	return status == 0 || status == 401 || status == 402 || status == 403 || status == 408 || status == 429 || status == 470 || status == 502 || status == 503 || status == 504
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// postChat executes a raw /chat/completions request bounded by a concurrency
// semaphore and automatically retries once with max_completion_tokens when a
// vendor rejects max_tokens (matching KVV_TOKEN_PARAM in Kimi-Vendor-Verifier).
func postChat(ctx context.Context, client Client, sem chan struct{}, body map[string]any, timeout int) (RawResponse, error) {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return RawResponse{}, ctx.Err()
	}
	res, err := client.PostChatRaw(ctx, "/chat/completions", body, timeout)
	<-sem
	if err != nil {
		return res, err
	}
	if (res.Status == 400 || res.Status == 422) && body["max_tokens"] != nil {
		lower := strings.ToLower(res.Err + " " + string(res.Body))
		if strings.Contains(lower, "max_completion_tokens") || (strings.Contains(lower, "max_tokens") && strings.Contains(lower, "unsupported")) {
			retryBody := cloneMap(body)
			retryBody["max_completion_tokens"] = retryBody["max_tokens"]
			delete(retryBody, "max_tokens")
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return RawResponse{}, ctx.Err()
			}
			res2, err2 := client.PostChatRaw(ctx, "/chat/completions", retryBody, timeout)
			<-sem
			return res2, err2
		}
	}
	return res, nil
}

func weatherTool(name string) map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        name,
			"description": "Get the weather of a city.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"city": map[string]any{"type": "string"},
				},
				"required": []string{"city"},
			},
		},
	}
}

// Run executes the standalone API contract checks from MoonshotAI/Kimi-Vendor-Verifier (KVV):
//  1. param_bounds        (tests/params: invalid temperature/top_p/n rejected, catches 200 soft-landing)
//  2. immutable_params    (verify_params: Moonshot 1P immutable sampling lock vs 3P open-source detection, soft)
//  3. tool_name_128       (tests/params: 128-char tool name accepted & callable with tool_choice=required)
//  4. tool_schema_pattern (tests/tool_call_json_schema: unanchored pattern \S must not truncate to 1 char, streamed)
//  5. toolcall_reject     (tests/toolcall_reject_cases + test_tool_choice: malformed tool_call / bogus tool_choice rejected)
//  6. tool_choice_none    (tests/k3_features/test_tool_choice: tool_choice=none forbids tool calls)
//  7. response_format     (tests/k3_features/test_response_format: strict json_schema conformance + bogus type rejected)
//  8. prompt_tokens       (tests/prompt_tokens: stream usage.prompt_tokens vs KVV K3 groundtruth / K2 sanity)
//  9. thinking_stop       (tests/k3_features/test_stop: stop sequence isolates content from reasoning & no <think> leak)
//
// 10. k3_dynamic_tools    (tests/k3_features/test_dynamic_tools: system messages[].tools callable on K3)
func Run(ctx context.Context, client Client, model string, timeoutSeconds int) Verdict {
	gen := DetectGeneration(model)
	sem := make(chan struct{}, 4)

	var (
		boundsCheck    Check
		softland       bool
		immutableCheck Check
		immutMode      string
		tool128Check   Check
		tool128ID      string
		patternCheck   Check
		rejectCheck    Check
		noneCheck      Check
		rfCheck        Check
		ptCheck        Check
		ptObs          int
		ptExp          int
		ptMode         string
		stopCheck      Check
		dynToolsCheck  Check
	)

	var wg sync.WaitGroup
	wg.Add(9)
	go func() {
		defer wg.Done()
		boundsCheck, softland = runParamBounds(ctx, client, sem, model, probeTimeout(timeoutSeconds, 35))
	}()
	go func() {
		defer wg.Done()
		immutableCheck, immutMode = runImmutableParams(ctx, client, sem, model, probeTimeout(timeoutSeconds, 35))
	}()
	go func() {
		defer wg.Done()
		tool128Check, tool128ID = runToolName128(ctx, client, sem, model, gen, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		patternCheck = runToolSchemaPattern(ctx, client, sem, model, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		rejectCheck = runToolCallReject(ctx, client, sem, model, probeTimeout(timeoutSeconds, 35))
	}()
	go func() {
		defer wg.Done()
		noneCheck = runToolChoiceNone(ctx, client, sem, model, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		rfCheck = runResponseFormat(ctx, client, sem, model, gen, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		ptCheck, ptObs, ptExp, ptMode = runPromptTokens(ctx, client, sem, model, gen, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		stopCheck = runThinkingStop(ctx, client, sem, model, gen, probeTimeout(timeoutSeconds, 55))
	}()

	if gen == "k3" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dynToolsCheck = runK3DynamicTools(ctx, client, sem, model, probeTimeout(timeoutSeconds, 55))
		}()
	} else {
		dynToolsCheck = Check{
			Name:    "k3_dynamic_tools",
			Title:   "K3 动态工具",
			Skipped: true,
			Detail:  "仅适用于 Kimi K3 系列模型，当前型号跳过",
		}
	}
	wg.Wait()

	checks := []Check{
		boundsCheck,
		immutableCheck,
		tool128Check,
		patternCheck,
		rejectCheck,
		noneCheck,
		rfCheck,
		ptCheck,
		stopCheck,
		dynToolsCheck,
	}

	vendorMode := "unknown"
	switch {
	case immutMode != "":
		vendorMode = immutMode
	case ptMode != "":
		vendorMode = ptMode
	}

	v := Verdict{
		ModelGeneration:  gen,
		VendorMode:       vendorMode,
		SoftlandDetected: softland,
		PromptTokensObs:  ptObs,
		PromptTokensExp:  ptExp,
		ToolCallID:       tool128ID,
		Checks:           checks,
		Note:             "依据官方 MoonshotAI/Kimi-Vendor-Verifier（KVV）独立 API 校验套件，核验参数边界与 1P 不可变参数锁、128 字符工具名、Schema 正则防截断、异常工具请求拒收、tool_choice 约束、严格 json_schema、流式 Prompt Token 基准、思考与 stop 隔离及 K3 动态工具。",
	}

	hardFailed := 0
	for _, c := range checks {
		if c.Skipped {
			continue
		}
		v.Total++
		if c.Pass {
			v.Passed++
		}
		if !c.Soft {
			v.HardTotal++
			if c.Pass {
				v.HardPassed++
			} else {
				hardFailed++
			}
		}
	}

	modeTag := ""
	switch vendorMode {
	case "official_1p":
		modeTag = "（1P 官方严格口径）"
	case "opensource_3p":
		modeTag = "（开源/第三方部署口径）"
	}

	switch {
	case softland || hardFailed >= 2:
		f := false
		v.Status = "failed"
		v.Verified = &f
		if softland {
			v.Reason = fmt.Sprintf("检测到非法参数 HTTP 200 软着陆放行，核心 KVV 校验仅通过 %d/%d，未通过 Kimi 供应商合规校验。", v.HardPassed, v.HardTotal)
		} else {
			v.Reason = fmt.Sprintf("核心 KVV 校验仅通过 %d/%d（%d 项不达标），接口实现或后端模型偏离 Kimi 官方标准。", v.HardPassed, v.HardTotal, hardFailed)
		}
	case hardFailed == 1:
		v.Status = "suspicious"
		v.Reason = fmt.Sprintf("核心 KVV 校验通过 %d/%d，存在 1 项协议/推理实现偏离%s，建议核查下方明细。", v.HardPassed, v.HardTotal, modeTag)
	case v.HardTotal >= 3 && hardFailed == 0:
		t := true
		v.Status = "verified"
		v.Verified = &t
		v.Reason = fmt.Sprintf("核心 KVV 校验 %d/%d 全通过%s，符合 Moonshot Kimi Vendor Verifier API 合约标准。", v.HardPassed, v.HardTotal, modeTag)
	default:
		v.Status = "unknown"
		v.Reason = fmt.Sprintf("有效核心 KVV 样本不足（%d 项），上游限流或超时，暂无法判定。", v.HardTotal)
	}
	return v
}

func runParamBounds(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) (Check, bool) {
	type spec struct {
		name string
		body map[string]any
	}
	user := []map[string]any{{"role": "user", "content": "Say OK."}}
	specs := []spec{
		{name: "temp=-0.1", body: map[string]any{"model": model, "messages": user, "temperature": -0.1, "max_tokens": 8}},
		{name: "top_p=1.5", body: map[string]any{"model": model, "messages": user, "top_p": 1.5, "max_tokens": 8}},
		{name: "n=0", body: map[string]any{"model": model, "messages": user, "n": 0, "max_tokens": 8}},
	}
	type out struct {
		name      string
		status    int
		err       error
		strict4xx bool
		bad200    bool
		softland  bool
		note      string
	}
	results := make([]out, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, s spec) {
			defer wg.Done()
			r, e := postChat(ctx, client, sem, s.body, timeout)
			o := out{name: s.name, status: r.Status, err: e}
			if isTransient(r.Status, e) {
				o.note = fmt.Sprintf("%s:不定(%d)", s.name, r.Status)
				results[idx] = o
				return
			}
			bodyStr := string(r.Body)
			if r.Status == 200 {
				o.bad200 = true
				if strings.Contains(bodyStr, "_bad_request_softland") || strings.Contains(bodyStr, `"badreq-`) {
					o.softland = true
					o.note = fmt.Sprintf("%s:HTTP 200 软着陆", s.name)
				} else {
					o.note = fmt.Sprintf("%s:静默放行 HTTP 200", s.name)
				}
				results[idx] = o
				return
			}
			if r.Status == 400 || r.Status == 422 {
				o.strict4xx = true
				o.note = fmt.Sprintf("%s:%d", s.name, r.Status)
				results[idx] = o
				return
			}
			o.note = fmt.Sprintf("%s:异常HTTP %d", s.name, r.Status)
			results[idx] = o
		}(i, sp)
	}
	wg.Wait()

	c := Check{Name: "param_bounds", Title: "参数边界校验"}
	answered, strictOK, bad200, err500 := 0, 0, 0, 0
	softland := false
	notes := make([]string, 0, len(results))
	for _, o := range results {
		notes = append(notes, o.note)
		if isTransient(o.status, o.err) {
			continue
		}
		answered++
		if o.strict4xx {
			strictOK++
		}
		if o.bad200 {
			bad200++
		}
		if o.softland {
			softland = true
		}
		if o.status == 500 {
			err500++
		}
	}
	if answered == 0 {
		c.Skipped = true
		c.Detail = "非法参数边界探针全部超时或限流，标不定"
		return c, false
	}
	if bad200 > 0 {
		c.Status = 200
		c.Pass = false
		c.Detail = fmt.Sprintf("越界参数被 HTTP 200 放行：%s", strings.Join(notes, "；"))
		return c, softland || bad200 >= 2
	}
	if strictOK >= answered && err500 == 0 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("越界参数全部严格拒收（%d/%d）：%s", strictOK, answered, strings.Join(notes, "；"))
		return c, false
	}
	c.Status = 400
	if err500 > 0 {
		c.Status = 500
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("越界参数未严格 400 拦截（%d/%d）：%s", strictOK, answered, strings.Join(notes, "；"))
	return c, false
}

func runImmutableParams(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) (Check, string) {
	// Official KVV verify_params.py / tests/params/test_params.py immutable checks:
	// Moonshot 1P enforces fixed top_p=0.95 and presence_penalty=0; open-source
	// 3P deployments (vLLM/SGLang) accept custom values. Always Soft=true so 3P
	// KVV vendors are never penalized.
	user := []map[string]any{{"role": "user", "content": "Say 'OK' and nothing else."}}
	probes := []struct {
		name string
		body map[string]any
	}{
		{name: "top_p=0.8", body: map[string]any{"model": model, "messages": user, "top_p": 0.8, "max_tokens": 8}},
		{name: "presence_penalty=0.5", body: map[string]any{"model": model, "messages": user, "presence_penalty": 0.5, "max_tokens": 8}},
	}
	c := Check{Name: "immutable_params", Title: "1P 不可变参数锁", Soft: true}
	answered, rejected, accepted := 0, 0, 0
	notes := make([]string, 0, len(probes))
	for _, p := range probes {
		r, e := postChat(ctx, client, sem, p.body, timeout)
		if isTransient(r.Status, e) {
			notes = append(notes, fmt.Sprintf("%s:不定(%d)", p.name, r.Status))
			continue
		}
		answered++
		if r.Status == 400 || r.Status == 422 {
			rejected++
			notes = append(notes, fmt.Sprintf("%s:%d(锁定)", p.name, r.Status))
		} else if r.Status == 200 {
			accepted++
			notes = append(notes, fmt.Sprintf("%s:200(放行)", p.name))
		} else {
			notes = append(notes, fmt.Sprintf("%s:HTTP %d", p.name, r.Status))
		}
	}
	if answered == 0 {
		c.Skipped = true
		c.Detail = "不可变参数探针超时或限流，标不定"
		return c, ""
	}
	if rejected > 0 && accepted == 0 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("拒绝非默认采样参数，符合 Moonshot 1P 不可变参数锁（%s）", strings.Join(notes, "；"))
		return c, "official_1p"
	}
	if rejected > 0 && accepted > 0 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("部分采样参数受官方约束（%s）", strings.Join(notes, "；"))
		return c, "official_1p"
	}
	c.Status = 200
	c.Pass = false
	c.Detail = fmt.Sprintf("放行非默认采样参数（%s），符合开源/第三方托管口径（参考项）", strings.Join(notes, "；"))
	return c, "opensource_3p"
}

func runToolName128(ctx context.Context, client Client, sem chan struct{}, model, gen string, timeout int) (Check, string) {
	c := Check{Name: "tool_name_128", Title: "128 字符工具名"}
	if gen == "moonshot-v1" {
		c.Soft = true
	}
	longName := "tool" + strings.Repeat("a", 124) // exact 128 chars from tests/params/test_params.py
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "what is the weather in beijing?"},
		},
		"tools":       []map[string]any{weatherTool(longName)},
		"tool_choice": "required",
		"max_tokens":  1024,
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c, ""
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 128 字符工具名（常见于 64 字符上限的第三方网关）：%s", res.Status, clip(res.Err, 80))
		return c, ""
	}
	msg, ok := parseChatResult(res)
	if !ok {
		c.Pass = false
		c.Detail = "HTTP 200 但响应 JSON 结构异常"
		return c, ""
	}
	if len(msg.ToolCalls) == 0 {
		c.Pass = false
		c.Detail = fmt.Sprintf("tool_choice=required 未触发工具调用（finish_reason=%s）", msg.FinishReason)
		return c, ""
	}
	tc := msg.ToolCalls[0]
	if tc.Name != longName {
		c.Pass = false
		c.Detail = fmt.Sprintf("返回工具名长度 %d（期望 128 字符完整匹配）", len(tc.Name))
		return c, tc.ID
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
		c.Pass = false
		c.Detail = fmt.Sprintf("128 字符工具名已触发，但 arguments 非合法 JSON：%s", clip(tc.Arguments, 60))
		return c, tc.ID
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("接受并完整回调 128 字符工具名（finish_reason=%s，id=%s）", msg.FinishReason, clip(tc.ID, 24))
	return c, tc.ID
}

func runToolSchemaPattern(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) Check {
	// Exact KVV regression case: tests/tool_call_json_schema/test_tool_call_json_schema.py
	// ::test_tool_pattern_does_not_truncate_to_first_char (stream=true).
	c := Check{Name: "tool_schema_pattern", Title: "Schema 正则保真"}
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": "请调用 semantic_search_metrics 工具查询指标：keyword 传「消耗」，model_name 传「客户视角全流量转化表」。两个参数都必须传完整字符串，不要只传首字。",
			},
		},
		"tools": []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":        "semantic_search_metrics",
				"description": "按关键字在指定语义模型内搜索指标定义。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"keyword": map[string]any{
							"type":        "string",
							"minLength":   1,
							"pattern":     `\S`,
							"description": "检索关键字，例如：消耗",
						},
						"model_name": map[string]any{
							"type":        "string",
							"description": "语义模型中文名，无 pattern 对照字段",
						},
					},
					"required": []string{"keyword", "model_name"},
				},
			},
		}},
		"tool_choice":    "required",
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
		"max_tokens":     1024,
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝含正则 pattern 的工具 Schema：%s", res.Status, clip(res.Err, 80))
		return c
	}
	msg, ok := parseChatResult(res)
	if !ok || len(msg.ToolCalls) == 0 {
		c.Pass = false
		c.Detail = "流式工具调用未返回 semantic_search_metrics 调用块"
		return c
	}
	var target *parsedToolCall
	for i := range msg.ToolCalls {
		if msg.ToolCalls[i].Name == "semantic_search_metrics" {
			target = &msg.ToolCalls[i]
			break
		}
	}
	if target == nil {
		target = &msg.ToolCalls[0]
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(target.Arguments), &args); err != nil {
		c.Pass = false
		c.Detail = fmt.Sprintf("流式重组 arguments 非合法 JSON：%s", clip(target.Arguments, 80))
		return c
	}
	kw, _ := args["keyword"].(string)
	mn, _ := args["model_name"].(string)
	if kw == "消" || (len([]rune(kw)) == 1 && kw != "") {
		c.Pass = false
		c.Detail = fmt.Sprintf("keyword 被截断为单字 %q（pattern \\S 被文法引擎误判为 ^\\S$，命中 KVV 典型缺陷）", kw)
		return c
	}
	if kw != "消耗" || mn != "客户视角全流量转化表" {
		c.Pass = false
		c.Detail = fmt.Sprintf("工具参数失真：keyword=%q，model_name=%q（期望 消耗 / 客户视角全流量转化表）", kw, mn)
		return c
	}
	c.Pass = true
	if len(res.SSEData) > 0 {
		c.Detail = fmt.Sprintf("流式重组通过（%d 帧），pattern=\\S 未截断，keyword 与 model_name 完整保真", len(res.SSEData))
	} else {
		c.Detail = "pattern=\\S 未截断，keyword 与 model_name 完整保真（上游返回非流式 JSON）"
	}
	return c
}

func runToolCallReject(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) Check {
	// Combines KVV tests/toolcall_reject_cases/test_toolcall_id.py (assistant
	// tool_call missing function.name) and tests/k3_features/test_tool_choice.py
	// (required with empty tools + bogus tool_choice).
	probes := []struct {
		name string
		body map[string]any
	}{
		{
			name: "missing_fn_name",
			body: map[string]any{
				"model": model,
				"messages": []map[string]any{
					{"role": "user", "content": "read file"},
					{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{
							{
								"id":       ":1",
								"type":     "function",
								"function": map[string]any{"arguments": "{}"},
							},
						},
					},
					{"role": "tool", "tool_call_id": ":1", "content": "ok"},
					{"role": "user", "content": "continue"},
				},
				"tools":       []map[string]any{weatherTool("get_weather")},
				"tool_choice": "auto",
				"max_tokens":  8,
			},
		},
		{
			name: "required_empty_tools",
			body: map[string]any{
				"model":       model,
				"messages":    []map[string]any{{"role": "user", "content": "what is the weather in beijing?"}},
				"tools":       []map[string]any{},
				"tool_choice": "required",
				"max_tokens":  8,
			},
		},
		{
			name: "bogus_tool_choice",
			body: map[string]any{
				"model":       model,
				"messages":    []map[string]any{{"role": "user", "content": "北京天气怎么样？"}},
				"tools":       []map[string]any{weatherTool("get_weather")},
				"tool_choice": "bogus",
				"max_tokens":  8,
			},
		},
	}

	type resItem struct {
		status    int
		err       error
		strict4xx bool
		bad200    bool
		note      string
	}
	items := make([]resItem, len(probes))
	var wg sync.WaitGroup
	for i, p := range probes {
		wg.Add(1)
		go func(idx int, spec struct {
			name string
			body map[string]any
		}) {
			defer wg.Done()
			r, e := postChat(ctx, client, sem, spec.body, timeout)
			it := resItem{status: r.Status, err: e}
			if isTransient(r.Status, e) {
				it.note = fmt.Sprintf("%s:不定(%d)", spec.name, r.Status)
				items[idx] = it
				return
			}
			if r.Status == 400 || r.Status == 422 {
				it.strict4xx = true
				it.note = fmt.Sprintf("%s:%d", spec.name, r.Status)
			} else if r.Status == 200 {
				it.bad200 = true
				it.note = fmt.Sprintf("%s:放行200", spec.name)
			} else {
				it.note = fmt.Sprintf("%s:HTTP %d", spec.name, r.Status)
			}
			items[idx] = it
		}(i, p)
	}
	wg.Wait()

	c := Check{Name: "toolcall_reject", Title: "异常工具请求拒收"}
	answered, strictOK, bad200, err500 := 0, 0, 0, 0
	notes := make([]string, 0, len(items))
	for _, it := range items {
		notes = append(notes, it.note)
		if isTransient(it.status, it.err) {
			continue
		}
		answered++
		if it.strict4xx {
			strictOK++
		}
		if it.bad200 {
			bad200++
		}
		if it.status == 500 {
			err500++
		}
	}
	if answered == 0 {
		c.Skipped = true
		c.Detail = "异常工具请求探针全部超时或限流，标不定"
		return c
	}
	if bad200 == 0 && err500 == 0 && strictOK >= answered-1 && strictOK >= 2 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("严格拒绝畸形 tool_call 与非法 tool_choice（%d/%d）：%s", strictOK, answered, strings.Join(notes, "；"))
		return c
	}
	if bad200 == 0 && err500 == 0 && strictOK == answered {
		c.Skipped = true
		c.Detail = fmt.Sprintf("异常工具请求有效探针不足（%d/%d 返回严格 400，其余受限流或超时影响），标不定：%s", strictOK, len(probes), strings.Join(notes, "；"))
		return c
	}
	if bad200 > 0 {
		c.Status = 200
	} else if err500 > 0 {
		c.Status = 500
	} else {
		c.Status = 400
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("异常工具请求校验不严（严格 400 仅 %d/%d）：%s", strictOK, answered, strings.Join(notes, "；"))
	return c
}

func runToolChoiceNone(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) Check {
	// Exact KVV tests/k3_features/test_tool_choice.py::test_tool_choice_none_forbids_call.
	c := Check{Name: "tool_choice_none", Title: "tool_choice 禁调约束"}
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "请查一下北京的天气。"},
		},
		"tools":       []map[string]any{weatherTool("get_weather")},
		"tool_choice": "none",
		"max_tokens":  1024,
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 tool_choice=none：%s", res.Status, clip(res.Err, 80))
		return c
	}
	msg, ok := parseChatResult(res)
	if !ok {
		c.Pass = false
		c.Detail = "HTTP 200 但响应 JSON 结构异常"
		return c
	}
	if len(msg.ToolCalls) > 0 || msg.FinishReason == "tool_calls" {
		c.Pass = false
		c.Detail = fmt.Sprintf("tool_choice=none 仍触发了 %d 个 tool_calls（finish_reason=%s），约束失效", len(msg.ToolCalls), msg.FinishReason)
		return c
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("tool_choice=none 有效禁止工具调用（finish_reason=%s）", msg.FinishReason)
	return c
}

func runResponseFormat(ctx context.Context, client Client, sem chan struct{}, model, gen string, timeout int) Check {
	// Exact KVV tests/k3_features/test_response_format.py:
	// strict WEATHER_SCHEMA + invalid response_format={"type":"bogus"} -> 400.
	c := Check{Name: "response_format", Title: "结构化输出合约"}
	var (
		posRes RawResponse
		posErr error
		negRes RawResponse
		negErr error
	)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		posRes, posErr = postChat(ctx, client, sem, map[string]any{
			"model": model,
			"messages": []map[string]any{
				{"role": "user", "content": "Return the weather of Beijing as JSON following the schema."},
			},
			"response_format": map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "weather",
					"strict": true,
					"schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"city":        map[string]any{"type": "string"},
							"temperature": map[string]any{"type": "number"},
						},
						"required":             []string{"city", "temperature"},
						"additionalProperties": false,
					},
				},
			},
			"max_tokens": 1536,
		}, timeout)
	}()
	go func() {
		defer wg.Done()
		negRes, negErr = postChat(ctx, client, sem, map[string]any{
			"model":           model,
			"messages":        []map[string]any{{"role": "user", "content": "hello"}},
			"response_format": map[string]any{"type": "bogus"},
			"max_tokens":      8,
		}, probeTimeout(timeout, 25))
	}()
	wg.Wait()

	c.Status = posRes.Status
	if isTransient(posRes.Status, posErr) {
		c.Skipped = true
		c.Detail = transientDetail(posRes.Status, posErr)
		return c
	}
	// Legacy moonshot-v1 only supported json_object; avoid false failures there.
	if gen == "moonshot-v1" && (posRes.Status == 400 || posRes.Status == 422) {
		c.Soft = true
		c.Pass = false
		c.Detail = fmt.Sprintf("旧版 moonshot-v1 不支持 strict json_schema（HTTP %d，参考项）", posRes.Status)
		return c
	}
	if posRes.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 strict json_schema：%s", posRes.Status, clip(posRes.Err, 80))
		return c
	}
	msg, ok := parseChatResult(posRes)
	if !ok {
		c.Pass = false
		c.Detail = "HTTP 200 但响应 JSON 结构异常"
		return c
	}
	content := strings.TrimSpace(msg.Content)
	if content == "" {
		c.Pass = false
		c.Detail = fmt.Sprintf("json_schema 返回空正文（finish_reason=%s）", msg.FinishReason)
		return c
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(content), &obj); err != nil {
		c.Pass = false
		c.Detail = fmt.Sprintf("strict json_schema 输出非纯 JSON（疑似带代码块或约束未生效）：%s", clip(content, 70))
		return c
	}
	city, hasCity := obj["city"].(string)
	_, hasTemp := obj["temperature"].(float64)
	if !hasCity || strings.TrimSpace(city) == "" || !hasTemp {
		c.Pass = false
		c.Detail = fmt.Sprintf("JSON 缺少必填字段或类型不符（需 city:string + temperature:number）：%s", clip(content, 70))
		return c
	}
	if len(obj) != 2 {
		c.Pass = false
		c.Detail = fmt.Sprintf("违反 additionalProperties=false，输出额外键（共 %d 个键）：%s", len(obj), clip(content, 70))
		return c
	}
	if !isTransient(negRes.Status, negErr) && negRes.Status == 200 {
		c.Pass = false
		c.Detail = "strict json_schema 输出合规，但非法 response_format={type:bogus} 被 HTTP 200 静默放行"
		return c
	}
	negNote := "bogus 校验未应答"
	if negRes.Status == 400 || negRes.Status == 422 {
		negNote = fmt.Sprintf("非法 type 严格 %d 拒收", negRes.Status)
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("strict json_schema 合规（city=%s，无多余字段）且 %s", clip(city, 20), negNote)
	return c
}

func runPromptTokens(ctx context.Context, client Client, sem chan struct{}, model, gen string, timeout int) (Check, int, int, string) {
	// Official KVV tests/prompt_tokens/test_prompt_tokens.py + cases.jsonl:
	// Stream request with include_usage=true; read usage from either
	// choices[].usage (Kimi-native) or chunk.usage.
	c := Check{Name: "prompt_tokens", Title: "Prompt Token 基准"}

	if gen == "k3" {
		var (
			resA RawResponse
			errA error
			resB RawResponse
			errB error
		)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			resA, errA = postChat(ctx, client, sem, map[string]any{
				"model": model,
				"messages": []map[string]any{
					{"role": "user", "content": "Hello, how are you?"},
				},
				"reasoning_effort": "max",
				"max_tokens":       16,
				"stream":           true,
				"stream_options":   map[string]bool{"include_usage": true},
			}, timeout)
		}()
		go func() {
			defer wg.Done()
			reqB := map[string]any{
				"model": model,
				"messages": []map[string]any{
					{"role": "system", "content": "你是一个简洁、准确的助手。"},
					{"role": "user", "content": "你好"},
				},
				"reasoning_effort": "none",
				"max_tokens":       16,
				"stream":           true,
				"stream_options":   map[string]bool{"include_usage": true},
			}
			resB, errB = postChat(ctx, client, sem, reqB, timeout)
			if errB == nil && (resB.Status == 400 || resB.Status == 422) && strings.Contains(strings.ToLower(resB.Err+" "+string(resB.Body)), "reasoning_effort") {
				delete(reqB, "reasoning_effort")
				reqB["thinking"] = map[string]any{"type": "disabled"}
				resB, errB = postChat(ctx, client, sem, reqB, timeout)
			}
		}()
		wg.Wait()

		c.Status = resA.Status
		if isTransient(resA.Status, errA) && isTransient(resB.Status, errB) {
			c.Skipped = true
			c.Detail = transientDetail(resA.Status, errA)
			return c, 0, k3BasicChatExpected, ""
		}

		checkCase := func(label string, res RawResponse, err error, exp int) (obs int, ok bool, answered bool, mode string, note string) {
			if isTransient(res.Status, err) {
				return 0, false, false, "", fmt.Sprintf("%s:不定(%d)", label, res.Status)
			}
			answered = true
			if res.Status != 200 {
				return 0, false, true, "", fmt.Sprintf("%s:HTTP %d", label, res.Status)
			}
			pt, fromStream := extractPromptTokens(res)
			if pt <= 0 {
				return 0, false, true, "", fmt.Sprintf("%s:流式响应缺少 usage.prompt_tokens", label)
			}
			in1P := pt >= exp && pt <= exp+kvvMaxOvercount1P
			inOS := pt >= exp+kvvOpenSourceVLLMDelta && pt <= exp+kvvOpenSourceVLLMDelta+kvvMaxOvercount1P
			src := "SSE"
			if !fromStream {
				src = "JSON"
			}
			if in1P && !inOS {
				return pt, true, true, "official_1p", fmt.Sprintf("%s=%d（基准 %d，1P 精确命中/%s）", label, pt, exp, src)
			}
			if in1P && inOS {
				return pt, true, true, "", fmt.Sprintf("%s=%d（基准 %d，+3 边界命中/%s）", label, pt, exp, src)
			}
			if inOS {
				return pt, true, true, "opensource_3p", fmt.Sprintf("%s=%d（基准 %d+3，开源 vLLM 口径命中/%s）", label, pt, exp, src)
			}
			return pt, false, true, "", fmt.Sprintf("%s=%d 偏离 KVV 基准 [%d,%d]（差 %+d）", label, pt, exp, exp+kvvOpenSourceVLLMDelta+kvvMaxOvercount1P, pt-exp)
		}

		obsA, okA, ansA, modeA, noteA := checkCase("k3_basic_chat", resA, errA, k3BasicChatExpected)
		_, okB, ansB, modeB, noteB := checkCase("k3_think_off", resB, errB, k3ThinkOffExpected)

		mode := modeA
		if mode == "" {
			mode = modeB
		} else if modeB == "opensource_3p" && modeA == "official_1p" && obsA == k3BasicChatExpected+kvvOpenSourceVLLMDelta {
			mode = "opensource_3p"
		}
		if !ansA && !ansB {
			c.Skipped = true
			c.Detail = "Prompt Token 基准探针全部超时或限流，标不定"
			return c, 0, k3BasicChatExpected, ""
		}
		if (!ansA || okA) && (!ansB || okB) {
			c.Pass = true
			c.Detail = fmt.Sprintf("KVV K3 分词基准通过：%s；%s", noteA, noteB)
			return c, obsA, k3BasicChatExpected, mode
		}
		c.Pass = false
		c.Detail = fmt.Sprintf("KVV K3 分词基准偏离（疑似隐藏注入、分词器异常或异型替换）：%s；%s", noteA, noteB)
		return c, obsA, k3BasicChatExpected, mode
	}

	// Non-K3 (K2 / K2.5 / Moonshot-v1): verify streaming usage.prompt_tokens
	// presence and sanity bounds without falsely enforcing K3's 91-token constant.
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "Hello, how are you?"},
		},
		"max_tokens":     16,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c, 0, 0, ""
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 流式请求失败：%s", res.Status, clip(res.Err, 80))
		return c, 0, 0, ""
	}
	pt, fromStream := extractPromptTokens(res)
	if pt <= 0 {
		c.Pass = false
		c.Detail = "stream=true + include_usage 响应未返回有效整数 usage.prompt_tokens"
		return c, 0, 0, ""
	}
	if pt > 120 {
		c.Pass = false
		c.Detail = fmt.Sprintf("单句问候 prompt_tokens=%d 远超正常范围（疑似隐藏系统提示词注入或计量异常）", pt)
		return c, pt, 0, ""
	}
	c.Pass = true
	loc := "SSE usage"
	if !fromStream {
		loc = "JSON usage"
	}
	c.Detail = fmt.Sprintf("流式返回合法 prompt_tokens=%d（%s，无异常膨胀；K3 精确常量仅校验 K3 系列）", pt, loc)
	return c, pt, 0, ""
}

func runThinkingStop(ctx context.Context, client Client, sem chan struct{}, model, gen string, timeout int) Check {
	// Exact KVV tests/k3_features/test_stop.py::test_stop_matches_content_not_reasoning
	// plus reasoning-parser leak detection (raw <think> in content).
	c := Check{Name: "thinking_stop", Title: "思考与 stop 隔离"}
	if gen == "k2" || gen == "moonshot-v1" {
		c.Soft = true
	}
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "Reply with exactly <block>no</block>."},
		},
		"stop":           []string{"</block>"},
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
		"max_tokens":     2048,
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 stop 序列流式请求：%s", res.Status, clip(res.Err, 80))
		return c
	}
	msg, ok := parseChatResult(res)
	if !ok {
		c.Pass = false
		c.Detail = "HTTP 200 但流式响应无法解析"
		return c
	}
	content := strings.TrimSpace(msg.Content)
	reasoning := strings.TrimSpace(msg.ReasoningContent)
	if strings.Contains(content, "<think>") || strings.Contains(content, "</think>") {
		c.Pass = false
		c.Detail = "正文泄漏原始 <think> 标签（后端缺失 Kimi reasoning_parser）"
		return c
	}
	if strings.Contains(content, "</block>") {
		c.Pass = false
		c.Detail = fmt.Sprintf("stop 序列 </block> 未生效，正文中仍包含停止词：%q", clip(content, 60))
		return c
	}
	if content == "" {
		c.Pass = false
		if reasoning != "" {
			c.Detail = fmt.Sprintf("正文为空（reasoning_content %d 字符，finish_reason=%s），疑似 stop 误截断思考链", len([]rune(reasoning)), msg.FinishReason)
		} else {
			c.Detail = fmt.Sprintf("正文与思考均为空（finish_reason=%s）", msg.FinishReason)
		}
		return c
	}
	if strings.Contains(content, "<block>no") && msg.FinishReason == "stop" {
		c.Pass = true
		if reasoning != "" {
			c.Detail = fmt.Sprintf("stop 在正文精准截断为 %q，reasoning_content（%d 字符）独立回传未泄漏", content, len([]rune(reasoning)))
		} else {
			c.Detail = fmt.Sprintf("stop 在正文精准截断为 %q（finish_reason=stop）", content)
		}
		return c
	}
	if msg.FinishReason == "stop" && strings.Contains(strings.ToLower(content), "no") {
		c.Pass = true
		c.Detail = fmt.Sprintf("stop 正常生效（content=%q，reasoning=%d 字符，无标签泄漏）", clip(content, 40), len([]rune(reasoning)))
		return c
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("stop 行为异常（finish_reason=%s，content=%q）", msg.FinishReason, clip(content, 60))
	return c
}

func runK3DynamicTools(ctx context.Context, client Client, sem chan struct{}, model string, timeout int) Check {
	// Exact KVV tests/k3_features/test_dynamic_tools.py::test_dynamic_tool_in_system_callable.
	c := Check{Name: "k3_dynamic_tools", Title: "K3 动态工具"}
	res, err := postChat(ctx, client, sem, map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": "", "tools": []map[string]any{weatherTool("get_weather")}},
			{"role": "user", "content": "what is the weather in beijing?"},
		},
		"tool_choice": "required",
		"max_tokens":  1024,
	}, timeout)
	c.Status = res.Status
	if isTransient(res.Status, err) {
		c.Skipped = true
		c.Detail = transientDetail(res.Status, err)
		return c
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 system 消息内嵌动态 tools（K3 特性未支持或被代理剥离）：%s", res.Status, clip(res.Err, 80))
		return c
	}
	msg, ok := parseChatResult(res)
	if !ok || len(msg.ToolCalls) == 0 {
		c.Pass = false
		c.Detail = fmt.Sprintf("未调用 system 内嵌动态工具 get_weather（finish_reason=%s）", msg.FinishReason)
		return c
	}
	if msg.ToolCalls[0].Name != "get_weather" {
		c.Pass = false
		c.Detail = fmt.Sprintf("回调工具名为 %q（期望 get_weather）", msg.ToolCalls[0].Name)
		return c
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("system 消息内嵌动态工具正常触发并回调 get_weather（finish_reason=%s）", msg.FinishReason)
	return c
}

type parsedToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type parsedChat struct {
	Content          string
	ReasoningContent string
	FinishReason     string
	ToolCalls        []parsedToolCall
}

func parseChatResult(res RawResponse) (parsedChat, bool) {
	if len(res.SSEData) > 0 {
		return parseSSEChat(res.SSEData)
	}
	if len(res.Body) == 0 {
		return parsedChat{}, false
	}
	var body struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(res.Body, &body) != nil || len(body.Choices) == 0 {
		return parsedChat{}, false
	}
	ch := body.Choices[0]
	out := parsedChat{
		Content:          ch.Message.Content,
		ReasoningContent: ch.Message.ReasoningContent,
		FinishReason:     ch.FinishReason,
	}
	for _, tc := range ch.Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, parsedToolCall{
			ID:        strings.TrimSpace(tc.ID),
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	return out, true
}

func parseSSEChat(lines []string) (parsedChat, bool) {
	var (
		content   strings.Builder
		reasoning strings.Builder
		finish    string
		seenChunk bool
	)
	type slot struct {
		id   string
		name string
		args strings.Builder
	}
	slots := map[int]*slot{}
	maxIdx := -1
	for _, line := range lines {
		if line == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(line), &chunk) != nil {
			continue
		}
		seenChunk = true
		for _, ch := range chunk.Choices {
			if ch.FinishReason != "" {
				finish = ch.FinishReason
			}
			if ch.Delta.Content != "" {
				content.WriteString(ch.Delta.Content)
			}
			if ch.Delta.ReasoningContent != "" {
				reasoning.WriteString(ch.Delta.ReasoningContent)
			}
			for _, tc := range ch.Delta.ToolCalls {
				idx := tc.Index
				if idx < 0 {
					idx = 0
				}
				s := slots[idx]
				if s == nil {
					s = &slot{}
					slots[idx] = s
				}
				if idx > maxIdx {
					maxIdx = idx
				}
				if tc.ID != "" {
					s.id = strings.TrimSpace(tc.ID)
				}
				if tc.Function.Name != "" && s.name == "" {
					s.name = tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					s.args.WriteString(tc.Function.Arguments)
				}
			}
		}
	}
	if !seenChunk {
		return parsedChat{}, false
	}
	out := parsedChat{
		Content:          content.String(),
		ReasoningContent: reasoning.String(),
		FinishReason:     finish,
	}
	for i := 0; i <= maxIdx; i++ {
		if s, ok := slots[i]; ok {
			out.ToolCalls = append(out.ToolCalls, parsedToolCall{
				ID:        s.id,
				Name:      s.name,
				Arguments: s.args.String(),
			})
		}
	}
	return out, true
}

// extractPromptTokens mirrors KVV tests/prompt_tokens/_extract_stream_prompt_tokens:
// checks both choices[].usage (Kimi-native) and top-level usage across SSE chunks,
// falling back to non-streaming JSON body if SSEData is empty.
func extractPromptTokens(res RawResponse) (int, bool) {
	readChunk := func(raw []byte) int {
		var parsed struct {
			Usage   map[string]json.RawMessage `json:"usage"`
			Choices []struct {
				Usage map[string]json.RawMessage `json:"usage"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &parsed) != nil {
			return 0
		}
		for _, ch := range parsed.Choices {
			if n, ok := readIntField(ch.Usage, "prompt_tokens"); ok && n > 0 {
				return n
			}
		}
		if n, ok := readIntField(parsed.Usage, "prompt_tokens"); ok && n > 0 {
			return n
		}
		return 0
	}
	if len(res.SSEData) > 0 {
		for i := len(res.SSEData) - 1; i >= 0; i-- {
			if res.SSEData[i] == "[DONE]" {
				continue
			}
			if n := readChunk([]byte(res.SSEData[i])); n > 0 {
				return n, true
			}
		}
		return 0, true
	}
	if len(res.Body) > 0 {
		return readChunk(res.Body), false
	}
	return 0, false
}

func readIntField(m map[string]json.RawMessage, key string) (int, bool) {
	if len(m) == 0 {
		return 0, false
	}
	raw, ok := m[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	return n, true
}

func transientDetail(status int, err error) string {
	if err != nil {
		return fmt.Sprintf("请求超时或网络波动（%s），标不定", clip(err.Error(), 80))
	}
	switch status {
	case 401, 402, 403, 470:
		return fmt.Sprintf("HTTP %d，上游鉴权/账户/余额受限，标不定", status)
	}
	return fmt.Sprintf("HTTP %d，上游限流或暂不可用，标不定", status)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
