package deepseekcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// RawResponse mirrors gateway.ChatRawResult so deepseekcheck stays decoupled
// from net/http and easy to test.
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

// Options lets the caller pass already-collected evidence from tools/web probes
// so a full audit avoids firing redundant upstream requests.
type Options struct {
	ToolCallID   string
	SearchPassed *bool
	SearchDetail string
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
	Status              string  `json:"status"` // official | suspicious | unofficial | unknown
	Official            *bool   `json:"official"`
	Passed              int     `json:"passed"`
	Total               int     `json:"total"`
	HardPassed          int     `json:"hard_passed"`
	HardTotal           int     `json:"hard_total"`
	SoftlandDetected    bool    `json:"softland_detected,omitempty"`
	SystemFingerprint   string  `json:"system_fingerprint,omitempty"`
	ExpectedFingerprint string  `json:"expected_fingerprint,omitempty"`
	ToolCallID          string  `json:"tool_call_id,omitempty"`
	Reason              string  `json:"reason"`
	Note                string  `json:"note"`
	Checks              []Check `json:"checks"`
	Error               string  `json:"error,omitempty"`
}

var (
	hex32Re      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	fpProdRe     = regexp.MustCompile(`^fp_[0-9a-f]{8,16}_prod[0-9a-z_]+$`)
	officialIDRe = regexp.MustCompile(`^call_\d{1,2}_[A-Za-z0-9_-]{8,}$`)
	requestIDRe  = regexp.MustCompile(`request_id:\s*[0-9a-fA-F-]{16,}`)
)

// Known live official api.deepseek.com system_fingerprint snapshots (updated 2026-12-14).
// A 32-hex value that differs from the snapshot is flagged as a soft reference
// deviation rather than a hard failure so future official rollouts never cause
// false negatives on genuine keys.
func expectedFingerprint(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.Index(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case m == "deepseek-v4-pro" || strings.HasPrefix(m, "deepseek-v4-pro-"):
		return "d400d062347a13495558bb956f2a0a0c"
	case m == "deepseek-v4.1-flash-1017":
		return "bc19ba97cbe016479903222bb1578db6"
	case m == "deepseek-flash" || m == "deepseek-v4.1-flash" || strings.HasPrefix(m, "deepseek-v4.1-flash-"):
		return "73542ed2c8053d571c85d712aa4ac397"
	default:
		return ""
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
	return status == 0 || status == 408 || status == 429 || status >= 500
}

func isUnavailableOrAuth(status int) bool {
	return status == 401 || status == 402 || status == 403 || status == 404
}

func isBaselineNonParam400(status int, body []byte, errText string) bool {
	if status != 400 {
		return false
	}
	lower := strings.ToLower(string(body) + " " + errText)
	for _, kw := range []string{
		"missingsessionid", "missing session", "session_id", "session id",
		"supported api model", "model not exist", "model_not_found", "model not found",
		"unknown model", "invalid model", "no such model", "unsupported model",
		"unavailable", "暂不可用", "维护中", "not available",
		"insufficient", "balance", "余额", "欠费", "credit",
		"unable to respond", "已封锁当前会话", "策略违规", "usage policy", "content filtering policy",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isBaselineDead(res RawResponse, err error) bool {
	return isTransient(res.Status, err) ||
		isRateLimit400(res.Status, res.Body, res.Err) ||
		isUnavailableOrAuth(res.Status) ||
		isBaselineNonParam400(res.Status, res.Body, res.Err)
}

func isBaselineNon200(res RawResponse, err error) bool {
	return err != nil || res.Status != 200
}

// SkippedProtocolVerdict returns an inconclusive DeepSeek verdict when the
// target endpoint uses the Anthropic Messages protocol (/anthropic) rather than
// OpenAI-compatible /v1/chat/completions, preventing false unofficial penalties.
func SkippedProtocolVerdict(protocol string) Verdict {
	detail := "当前检测走 Anthropic Messages 协议，未请求 /v1/chat/completions 端点，跳过该项核验"
	if p := strings.TrimSpace(protocol); p != "" && !strings.EqualFold(p, "messages") {
		detail = fmt.Sprintf("当前检测端点为 Anthropic 兼容路径（protocol=%s），未请求 /v1/chat/completions，跳过该项核验", p)
	}
	checks := []Check{
		{Name: "logprobs", Title: "Logprobs 透传", Skipped: true, Detail: detail},
		{Name: "usage_cache_fields", Title: "原生缓存计费字段", Skipped: true, Detail: detail},
		{Name: "tool_call_id", Title: "工具调用 ID 规范", Skipped: true, Detail: detail},
		{Name: "param_strictness", Title: "非法参数校验", Skipped: true, Detail: detail},
		{Name: "sse_wire", Title: "SSE 原生流式帧", Skipped: true, Detail: detail},
		{Name: "system_fingerprint", Title: "系统指纹基线", Skipped: true, Detail: detail},
		{Name: "native_search", Title: "原生搜索端点", Soft: true, Skipped: true, Detail: detail},
	}
	return Verdict{
		Status: "unknown",
		Reason: "当前检测走 Anthropic Messages 兼容端点，跳过 OpenAI /v1/chat/completions 原厂鉴定（不扣分）。",
		Note:   "通过 Logprobs 透传、官方缓存计费字段、工具调用 ID 规范、非法参数严格性、SSE 原生帧格式及指纹/搜索佐证，鉴别通道是否为 DeepSeek 官方原厂 API Key。",
		Checks: checks,
	}
}

// Run executes the DeepSeek Official Channel audit:
//  1. logprobs (including DeepSeek-unique logprobs.reasoning_content / bytes)
//  2. usage_cache_fields (prompt_cache_hit_tokens + prompt_cache_miss_tokens)
//  3. tool_call_id (official call_00_<base62> format; reuses tools probe when present)
//  4. param_strictness (temp=99, top_p=5, n=2, max_tokens=0; catches 200 soft-landing)
//  5. sse_wire (native chunk logprobs:null, hit/miss usage, key order)
//  6. system_fingerprint (32-hex format + snapshot baseline reference)
//  7. native_search (/v1/tools/search; soft corroborating check, reuses web probe)
func Run(ctx context.Context, client Client, model string, opts Options, timeoutSeconds int) Verdict {
	var (
		lpRes       RawResponse
		lpErr       error
		sseRes      RawResponse
		sseErr      error
		toolRes     RawResponse
		toolErr     error
		searchRes   RawResponse
		searchErr   error
		strictCheck Check
		softland    bool
	)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		lpRes, lpErr = client.PostChatRaw(ctx, "/chat/completions", map[string]any{
			"model": model,
			"messages": []map[string]any{
				{"role": "user", "content": "Complete with one word only: The capital of France is"},
			},
			"temperature":  0,
			"max_tokens":   24,
			"logprobs":     true,
			"top_logprobs": 5,
		}, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		sseRes, sseErr = client.PostChatRaw(ctx, "/chat/completions", map[string]any{
			"model": model,
			"messages": []map[string]any{
				{"role": "user", "content": "17 * 19 = ? Reply with the number only."},
			},
			"temperature":    0,
			"max_tokens":     32,
			"stream":         true,
			"stream_options": map[string]bool{"include_usage": true},
		}, probeTimeout(timeoutSeconds, 55))
	}()
	go func() {
		defer wg.Done()
		strictCheck, softland = runParamStrictness(ctx, client, model, probeTimeout(timeoutSeconds, 35))
	}()

	needTool := strings.TrimSpace(opts.ToolCallID) == ""
	if needTool {
		wg.Add(1)
		go func() {
			defer wg.Done()
			toolRes, toolErr = client.PostChatRaw(ctx, "/chat/completions", map[string]any{
				"model": model,
				"messages": []map[string]any{
					{"role": "user", "content": "Call get_weather for Tokyo now."},
				},
				"temperature": 0,
				"max_tokens":  192,
				"tools": []map[string]any{{
					"type": "function",
					"function": map[string]any{
						"name":        "get_weather",
						"description": "Get current weather for a city",
						"parameters": map[string]any{
							"type":       "object",
							"properties": map[string]any{"city": map[string]any{"type": "string"}},
							"required":   []string{"city"},
						},
					},
				}},
				"tool_choice": "auto",
			}, probeTimeout(timeoutSeconds, 35))
		}()
	}

	needSearch := opts.SearchPassed == nil
	if needSearch {
		wg.Add(1)
		go func() {
			defer wg.Done()
			searchRes, searchErr = client.PostChatRaw(ctx, "/tools/search", map[string]any{
				"query":        "DeepSeek",
				"count":        1,
				"need_content": false,
			}, probeTimeout(timeoutSeconds, 20))
		}()
	}
	wg.Wait()

	lpCheck := evalLogprobs(lpRes, lpErr)
	usageCheck := evalUsageCacheFields(lpRes, lpErr, sseRes, sseErr)
	toolID := strings.TrimSpace(opts.ToolCallID)
	if toolID == "" {
		toolID = extractToolCallID(toolRes.Body)
	}
	toolCheck := evalToolCallID(toolID, needTool, toolRes, toolErr)
	sseCheck := evalSSEWire(sseRes, sseErr)

	// When BOTH baseline valid probes (logprobs + SSE) failed to return HTTP 200
	// (e.g. 400 invalid model / MissingSessionID, 401/403/404 dead endpoint), an
	// HTTP 400 on invalid-param probes proves nothing about strictness and must
	// not falsely pass param_strictness or brand a dead endpoint as unofficial.
	if !softland && isBaselineNon200(lpRes, lpErr) && isBaselineNon200(sseRes, sseErr) {
		strictCheck = Check{
			Name:    "param_strictness",
			Title:   "非法参数校验",
			Skipped: true,
			Detail:  fmt.Sprintf("基线正常探针均未返回 HTTP 200（logprobs=%d, sse=%d），非法参数校验标不定", lpRes.Status, sseRes.Status),
		}
	}

	observedFP := extractFingerprint(lpRes.Body)
	if observedFP == "" {
		observedFP = extractFingerprintFromSSE(sseRes.SSEData)
	}
	if observedFP == "" && needTool {
		observedFP = extractFingerprint(toolRes.Body)
	}
	expectedFP := expectedFingerprint(model)
	fpCheck := evalSystemFingerprint(observedFP, expectedFP, lpRes, lpErr, sseRes, sseErr, needTool && !isBaselineNon200(toolRes, toolErr))

	var searchCheck Check
	if opts.SearchPassed != nil {
		detail := strings.TrimSpace(opts.SearchDetail)
		if *opts.SearchPassed {
			if detail == "" {
				detail = "复用联网检测结果：/v1/tools/search 返回有效官方结构"
			}
			searchCheck = Check{Name: "native_search", Title: "原生搜索端点", Status: 200, Pass: true, Soft: true, Detail: detail}
		} else {
			if detail == "" {
				detail = "上游未提供或未通过 /v1/tools/search（佐证项）"
			}
			searchCheck = Check{Name: "native_search", Title: "原生搜索端点", Pass: false, Soft: true, Detail: detail}
		}
	} else {
		searchCheck = evalNativeSearch(searchRes, searchErr)
	}

	checks := []Check{
		lpCheck,
		usageCheck,
		toolCheck,
		strictCheck,
		sseCheck,
		fpCheck,
		searchCheck,
	}

	v := Verdict{
		SoftlandDetected:    softland,
		SystemFingerprint:   observedFP,
		ExpectedFingerprint: expectedFP,
		ToolCallID:          toolID,
		Checks:              checks,
		Note:                "通过 Logprobs 透传、官方缓存计费字段、工具调用 ID 规范、非法参数严格性、SSE 原生帧格式及指纹/搜索佐证，鉴别通道是否为 DeepSeek 官方原厂 API Key。",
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

	switch {
	case softland || hardFailed >= 2:
		f := false
		v.Status = "unofficial"
		v.Official = &f
		if softland {
			v.Reason = fmt.Sprintf("检测到非法参数 HTTP 200 软着陆伪装，且核心原厂校验仅通过 %d/%d，确认为非官方 DeepSeek API 渠道。", v.HardPassed, v.HardTotal)
		} else {
			v.Reason = fmt.Sprintf("核心原厂校验仅通过 %d/%d（%d 项不符），判定为非官方 DeepSeek API 渠道（逆向池或第三方托管）。", v.HardPassed, v.HardTotal, hardFailed)
		}
	case hardFailed == 1:
		v.Status = "suspicious"
		v.Reason = fmt.Sprintf("核心原厂校验通过 %d/%d，存在 1 项协议特征偏离，疑似中转层改写或非官方通道。", v.HardPassed, v.HardTotal)
	case v.HardTotal >= 3 && hardFailed == 0:
		t := true
		v.Status = "official"
		v.Official = &t
		if fpCheck.Soft && !fpCheck.Pass {
			v.Reason = fmt.Sprintf("核心原厂校验 %d/%d 全通过，符合 DeepSeek 官方 API 特征（系统指纹已更新，与历史快照不同）。", v.HardPassed, v.HardTotal)
		} else if !searchCheck.Pass && !searchCheck.Skipped {
			v.Reason = fmt.Sprintf("核心原厂校验 %d/%d 全通过，确认为 DeepSeek 官方 API Key（中转未透传 /v1/tools/search）。", v.HardPassed, v.HardTotal)
		} else {
			v.Reason = fmt.Sprintf("核心原厂校验 %d/%d 全通过，各项协议指纹与官方 api.deepseek.com 一致。", v.HardPassed, v.HardTotal)
		}
	default:
		v.Status = "unknown"
		v.Reason = fmt.Sprintf("有效核心校验样本不足（%d 项），上游超时或波动，暂无法判定是否原厂。", v.HardTotal)
	}
	return v
}

func isRateLimit400(status int, body []byte, errText string) bool {
	if status != 400 && status != 403 {
		return false
	}
	lower := strings.ToLower(string(body) + " " + errText)
	for _, kw := range []string{
		"rate limit", "rate_limit", "too many requests", "concurrency",
		"concurrent", "quota", "overloaded", "server is busy",
		"限流", "并发", "请求过于频繁", "配额",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func evalLogprobs(res RawResponse, err error) Check {
	c := Check{Name: "logprobs", Title: "Logprobs 透传", Status: res.Status}
	if isBaselineDead(res, err) {
		c.Skipped = true
		switch {
		case err != nil:
			c.Detail = fmt.Sprintf("请求超时或网络波动（%s），标不定", clip(err.Error(), 80))
		case res.Status == 402:
			c.Detail = "HTTP 402（余额不足/计费受限），标不定"
		case isUnavailableOrAuth(res.Status):
			c.Detail = fmt.Sprintf("HTTP %d（鉴权/路由不可用），标不定", res.Status)
		case isBaselineNonParam400(res.Status, res.Body, res.Err):
			c.Detail = fmt.Sprintf("HTTP 400（非 logprobs 参数报错：%s），标不定", clip(firstNonEmpty(res.Err, string(res.Body)), 80))
		default:
			c.Detail = fmt.Sprintf("HTTP %d，上游暂不可用或限流，标不定", res.Status)
		}
		return c
	}
	if res.Status != 200 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 拒绝 logprobs 请求：%s", res.Status, clip(res.Err, 80))
		return c
	}
	var parsed struct {
		Choices []struct {
			Logprobs *struct {
				Content          []logprobToken `json:"content"`
				ReasoningContent []logprobToken `json:"reasoning_content"`
			} `json:"logprobs"`
		} `json:"choices"`
	}
	if json.Unmarshal(res.Body, &parsed) != nil || len(parsed.Choices) == 0 {
		c.Pass = false
		c.Detail = "HTTP 200 但响应 JSON 结构异常"
		return c
	}
	lp := parsed.Choices[0].Logprobs
	if lp == nil || (len(lp.Content) == 0 && len(lp.ReasoningContent) == 0) {
		c.Pass = false
		c.Detail = "HTTP 200 但 logprobs 为 null/空，不支持原生对数概率（典型逆向/第三方特征）"
		return c
	}
	sample := lp.Content
	kind := "content"
	if len(sample) == 0 {
		sample = lp.ReasoningContent
		kind = "reasoning_content"
	}
	topCount := len(sample[0].TopLogprobs)
	hasBytes := len(sample[0].Bytes) > 0
	if topCount > 0 && hasBytes {
		c.Pass = true
		c.Detail = fmt.Sprintf("返回完整 %s logprobs（%d tokens，top_%d，含 UTF-8 bytes）", kind, len(sample), topCount)
	} else {
		c.Pass = true
		c.Detail = fmt.Sprintf("返回 %s logprobs（%d tokens，top_%d）", kind, len(sample), topCount)
	}
	return c
}

type logprobToken struct {
	Token       string         `json:"token"`
	Logprob     float64        `json:"logprob"`
	Bytes       []int          `json:"bytes"`
	TopLogprobs []logprobToken `json:"top_logprobs"`
}

func evalUsageCacheFields(lpRes RawResponse, lpErr error, sseRes RawResponse, sseErr error) Check {
	c := Check{Name: "usage_cache_fields", Title: "原生缓存计费字段"}
	usage := extractUsageMap(lpRes.Body)
	if len(usage) == 0 && sseErr == nil && sseRes.Status == 200 {
		usage = extractUsageMapFromSSE(sseRes.SSEData)
		c.Status = sseRes.Status
	} else {
		c.Status = lpRes.Status
	}
	if len(usage) == 0 {
		c.Skipped = true
		c.Detail = "未采集到有效 usage 对象，标不定"
		return c
	}
	hit, hasHit := readIntField(usage, "prompt_cache_hit_tokens")
	miss, hasMiss := readIntField(usage, "prompt_cache_miss_tokens")
	prompt, hasPrompt := readIntField(usage, "prompt_tokens")
	if !hasHit || !hasMiss {
		c.Pass = false
		c.Detail = "usage 缺少官方专有字段 prompt_cache_hit_tokens / prompt_cache_miss_tokens"
		return c
	}
	if hasPrompt && prompt > 0 && hit+miss != prompt {
		c.Pass = false
		c.Detail = fmt.Sprintf("缓存字段异常：hit(%d)+miss(%d) ≠ prompt_tokens(%d)", hit, miss, prompt)
		return c
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("含原生 prompt_cache_hit_tokens=%d + prompt_cache_miss_tokens=%d（合计 %d）", hit, miss, prompt)
	return c
}

func evalToolCallID(toolID string, probed bool, res RawResponse, err error) Check {
	c := Check{Name: "tool_call_id", Title: "工具调用 ID 规范", Status: res.Status}
	if toolID == "" {
		if probed && isTransient(res.Status, err) {
			c.Skipped = true
			c.Detail = "工具探针超时或上游波动，标不定"
			return c
		}
		c.Skipped = true
		c.Detail = "未触发工具调用 ID，无法核验"
		return c
	}
	if officialIDRe.MatchString(toolID) {
		c.Pass = true
		c.Detail = fmt.Sprintf("符合官方 call_00_ 规范：%s", toolID)
		return c
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("工具调用 ID 异构（非官方 call_00_ 前缀）：%s", toolID)
	return c
}

func runParamStrictness(ctx context.Context, client Client, model string, timeout int) (Check, bool) {
	type spec struct {
		name string
		body map[string]any
		want []string
	}
	user := []map[string]any{{"role": "user", "content": "hi"}}
	specs := []spec{
		{
			name: "temp=99",
			body: map[string]any{"model": model, "messages": user, "temperature": 99, "max_tokens": 8},
			want: []string{"temperature", "[0, 2]", "range"},
		},
		{
			name: "top_p=5",
			body: map[string]any{"model": model, "messages": user, "top_p": 5, "max_tokens": 8},
			want: []string{"top_p", "(0, 1.0]", "range"},
		},
		{
			name: "n=2",
			body: map[string]any{"model": model, "messages": user, "n": 2, "max_tokens": 8},
			want: []string{"only n = 1", "invalid n"},
		},
		{
			name: "max_tokens=0",
			body: map[string]any{"model": model, "messages": user, "max_tokens": 0},
			want: []string{"max_tokens", "range"},
		},
	}

	type outcome struct {
		name        string
		status      int
		err         error
		softland    bool
		bad200      bool
		strict400   bool
		officialMsg bool
		note        string
	}
	outs := make([]outcome, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, s spec) {
			defer wg.Done()
			r, e := client.PostChatRaw(ctx, "/chat/completions", s.body, timeout)
			o := outcome{name: s.name, status: r.Status, err: e}
			if e != nil || r.Status == 0 || r.Status == 408 || r.Status == 429 || r.Status == 502 || r.Status == 503 || r.Status == 504 || isUnavailableOrAuth(r.Status) || isRateLimit400(r.Status, r.Body, r.Err) {
				o.note = fmt.Sprintf("%s:不定(%d)", s.name, r.Status)
				o.status = 429
				outs[idx] = o
				return
			}
			bodyStr := string(r.Body)
			lower := strings.ToLower(bodyStr)
			if r.Status == 200 {
				if strings.Contains(bodyStr, "_bad_request_softland") || strings.Contains(bodyStr, `"badreq-`) {
					o.softland = true
					o.bad200 = true
					o.note = fmt.Sprintf("%s:HTTP 200 软着陆伪装(badreq)", s.name)
				} else {
					o.bad200 = true
					o.note = fmt.Sprintf("%s:静默放行 HTTP 200", s.name)
				}
				outs[idx] = o
				return
			}
			if r.Status == 400 || r.Status == 422 {
				o.strict400 = true
				hasReqID := requestIDRe.MatchString(bodyStr)
				hasWord := false
				for _, w := range s.want {
					if strings.Contains(lower, w) {
						hasWord = true
						break
					}
				}
				o.officialMsg = hasReqID || hasWord
				if hasReqID {
					o.note = fmt.Sprintf("%s:400(含官方request_id)", s.name)
				} else {
					o.note = fmt.Sprintf("%s:%d", s.name, r.Status)
				}
				outs[idx] = o
				return
			}
			o.note = fmt.Sprintf("%s:异常HTTP %d", s.name, r.Status)
			outs[idx] = o
		}(i, sp)
	}
	wg.Wait()

	c := Check{Name: "param_strictness", Title: "非法参数校验"}
	answered, strictOK, officialHits, bad200Count, err500Count := 0, 0, 0, 0, 0
	softland := false
	notes := make([]string, 0, len(outs))
	for _, o := range outs {
		notes = append(notes, o.note)
		if o.err != nil || o.status == 0 || o.status == 408 || o.status == 429 || o.status == 502 || o.status == 503 || o.status == 504 {
			continue
		}
		answered++
		if o.softland {
			softland = true
		}
		if o.bad200 {
			bad200Count++
		}
		if o.status == 500 {
			err500Count++
		}
		if o.strict400 {
			strictOK++
			if o.officialMsg {
				officialHits++
			}
		}
	}
	if answered == 0 {
		c.Skipped = true
		c.Detail = "非法参数探针全部超时或波动，标不定"
		return c, false
	}
	if softland || bad200Count > 0 {
		c.Status = 200
		c.Pass = false
		c.Detail = fmt.Sprintf("非法参数被 HTTP 200 放行/软着陆：%s", strings.Join(notes, "；"))
		return c, softland || bad200Count >= 2
	}
	if strictOK >= answered-1 && strictOK >= 2 && officialHits >= 2 && err500Count == 0 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("严格拒绝非法参数（%d/%d 命中官方 400 口径）：%s", strictOK, answered, strings.Join(notes, "；"))
		return c, false
	}
	if strictOK == answered && answered >= 3 && err500Count == 0 {
		c.Status = 400
		c.Pass = true
		c.Detail = fmt.Sprintf("严格拒绝非法参数（%d/%d 返回 400，报错文本经网关改写）：%s", strictOK, answered, strings.Join(notes, "；"))
		return c, false
	}
	c.Status = 400
	if err500Count > 0 {
		c.Status = 500
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("非法参数校验未达官方口径（严格 400 仅 %d/%d）：%s", strictOK, answered, strings.Join(notes, "；"))
	return c, false
}

func evalSSEWire(res RawResponse, err error) Check {
	c := Check{Name: "sse_wire", Title: "SSE 原生流式帧", Status: res.Status}
	if isBaselineDead(res, err) {
		c.Skipped = true
		switch {
		case err != nil:
			c.Detail = "流式探针超时或上游波动，标不定"
		case res.Status == 402:
			c.Detail = "HTTP 402（余额不足/计费受限），标不定"
		case isUnavailableOrAuth(res.Status):
			c.Detail = fmt.Sprintf("HTTP %d（鉴权/路由不可用），标不定", res.Status)
		case isBaselineNonParam400(res.Status, res.Body, res.Err):
			c.Detail = fmt.Sprintf("HTTP 400（%s），标不定", clip(firstNonEmpty(res.Err, string(res.Body)), 80))
		default:
			c.Detail = "流式探针超时或上游波动，标不定"
		}
		return c
	}
	if res.Status != 200 || len(res.SSEData) == 0 {
		c.Pass = false
		c.Detail = fmt.Sprintf("HTTP %d 未返回有效 SSE 事件流", res.Status)
		return c
	}
	hasDone := false
	hasLogprobsKey := false
	hasHitMiss := false
	reorderedFinal := false
	chunkCount := 0
	for _, line := range res.SSEData {
		if line == "[DONE]" {
			hasDone = true
			continue
		}
		chunkCount++
		if strings.Contains(line, `"logprobs":`) {
			hasLogprobsKey = true
		}
		if strings.Contains(line, `"prompt_cache_hit_tokens"`) && strings.Contains(line, `"prompt_cache_miss_tokens"`) {
			hasHitMiss = true
		}
		if strings.Contains(line, `"usage":`) && strings.HasPrefix(strings.TrimSpace(line), `{"choices":`) {
			reorderedFinal = true
		}
	}
	if !hasDone {
		c.Pass = false
		c.Detail = fmt.Sprintf("SSE 流未以 [DONE] 正常结束（%d 帧）", chunkCount)
		return c
	}
	if hasLogprobsKey && hasHitMiss && !reorderedFinal {
		c.Pass = true
		c.Detail = fmt.Sprintf("SSE %d 帧保留官方原样结构（含 logprobs 键、hit/miss 缓存字段与原字段序）", chunkCount)
		return c
	}
	if !hasLogprobsKey && !hasHitMiss {
		c.Pass = false
		extra := ""
		if reorderedFinal {
			extra = "，末块键序重排"
		}
		c.Detail = fmt.Sprintf("SSE %d 帧缺失原生 logprobs 键与缓存 hit/miss 字段%s（疑似非官方重打包）", chunkCount, extra)
		return c
	}
	if !hasHitMiss {
		c.Pass = false
		c.Detail = fmt.Sprintf("SSE %d 帧末块缺少 prompt_cache_hit/miss_tokens 字段", chunkCount)
		return c
	}
	c.Pass = true
	c.Detail = fmt.Sprintf("SSE %d 帧含官方缓存字段（部分网关剥离了空 logprobs 键）", chunkCount)
	return c
}

func evalSystemFingerprint(observed, expected string, lpRes RawResponse, lpErr error, sseRes RawResponse, sseErr error, extra200 ...bool) Check {
	c := Check{Name: "system_fingerprint", Title: "系统指纹基线"}
	if observed == "" {
		has200 := !isBaselineNon200(lpRes, lpErr) || !isBaselineNon200(sseRes, sseErr)
		if len(extra200) > 0 && extra200[0] {
			has200 = true
		}
		if !has200 {
			c.Skipped = true
			c.Detail = "无有效响应提取 system_fingerprint，标不定"
			return c
		}
		c.Pass = false
		c.Detail = "响应缺失 system_fingerprint（官方固定返回 32 位十六进制哈希）"
		return c
	}
	isHex32 := hex32Re.MatchString(observed)
	isFPProd := fpProdRe.MatchString(observed)
	if !isHex32 && !isFPProd {
		c.Pass = false
		c.Detail = fmt.Sprintf("system_fingerprint 格式非官方 32 位 hex 或 fp_*_prod*：%s", observed)
		return c
	}
	if expected == "" {
		c.Pass = true
		c.Soft = true
		if isFPProd {
			c.Detail = fmt.Sprintf("符合官方 fp_*_prod* 格式（%s，该型号暂无静态快照）", observed)
		} else {
			c.Detail = fmt.Sprintf("符合官方 32 位 hex 格式（%s，该型号暂无静态快照）", observed)
		}
		return c
	}
	if observed == expected {
		c.Pass = true
		c.Detail = fmt.Sprintf("命中官方现网指纹基线：%s", observed)
		return c
	}
	// 32-hex mismatch against static snapshot is kept Soft=true so official
	// backend rollouts won't falsely accuse real keys when all hard checks pass.
	c.Pass = false
	c.Soft = true
	c.Detail = fmt.Sprintf("偏离官方快照基线（实测 %s ≠ 快照 %s，作佐证参考）", observed, expected)
	return c
}

func evalNativeSearch(res RawResponse, err error) Check {
	c := Check{Name: "native_search", Title: "原生搜索端点", Status: res.Status, Soft: true}
	if err != nil || res.Status == 0 || res.Status == 402 || res.Status == 408 || res.Status == 429 || res.Status >= 500 {
		c.Skipped = true
		c.Detail = "原生搜索探针超时或波动，标不定"
		return c
	}
	if res.Status == 200 && strings.Contains(string(res.Body), `"results"`) {
		c.Pass = true
		if strings.Contains(string(res.Body), "cdn.deepseek.com") {
			c.Detail = "/v1/tools/search 200 返回官方搜索结构（含 cdn.deepseek.com 图标）"
		} else {
			c.Detail = "/v1/tools/search 200 返回有效搜索结果"
		}
		return c
	}
	c.Pass = false
	c.Detail = fmt.Sprintf("/v1/tools/search 返回 HTTP %d（未暴露官方搜索接口，佐证项）", res.Status)
	return c
}

func extractUsageMap(body []byte) map[string]json.RawMessage {
	if len(body) == 0 {
		return nil
	}
	var parsed struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return nil
	}
	return parsed.Usage
}

func extractUsageMapFromSSE(lines []string) map[string]json.RawMessage {
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] == "[DONE]" {
			continue
		}
		if u := extractUsageMap([]byte(lines[i])); len(u) > 0 {
			return u
		}
	}
	return nil
}

func extractFingerprint(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var parsed struct {
		FP string `json:"system_fingerprint"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.FP)
}

func extractFingerprintFromSSE(lines []string) string {
	for _, line := range lines {
		if line == "[DONE]" {
			continue
		}
		if fp := extractFingerprint([]byte(line)); fp != "" {
			return fp
		}
	}
	return ""
}

func extractToolCallID(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID string `json:"id"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &parsed) != nil || len(parsed.Choices) == 0 || len(parsed.Choices[0].Message.ToolCalls) == 0 {
		return ""
	}
	return strings.TrimSpace(parsed.Choices[0].Message.ToolCalls[0].ID)
}

func readIntField(m map[string]json.RawMessage, key string) (int, bool) {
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
