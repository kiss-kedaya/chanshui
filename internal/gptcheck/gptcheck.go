package gptcheck

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

type Check struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Pass    bool   `json:"pass"`
	Skipped bool   `json:"skipped,omitempty"`
	Soft    bool   `json:"soft,omitempty"`
	Status  int    `json:"status,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type Verdict struct {
	Model            string  `json:"model"`
	Status           string  `json:"status"` // "official", "suspicious", "unofficial", "unknown"
	ServiceTier      string  `json:"service_tier,omitempty"`
	SoftlandDetected bool    `json:"softland_detected,omitempty"`
	HardPassed       int     `json:"hard_passed"`
	HardTotal        int     `json:"hard_total"`
	Checks           []Check `json:"checks"`
	Summary          string  `json:"summary"`
	Error            string  `json:"error,omitempty"`
}

const (
	maxConcurrency       = 3
	maxResponseBodyBytes = 4 << 20
	maxSSEScanLineBytes  = 4 << 20
)

var validServiceTiers = map[string]bool{
	"default":  true,
	"priority": true,
	"flex":     true,
	"scale":    true,
	"auto":     true,
}

type responsesResult struct {
	Status              int
	ContentType         string
	Body                []byte
	Err                 string
	IsSSE               bool
	HasCreated          bool
	HasCompleted        bool
	HasIncomplete       bool
	HasFailed           bool
	StreamErrType       string
	StreamErrCode       string
	StreamErrMsg        string
	RespID              string
	RespObject          string
	ServiceTier         string
	HasInputTokens      bool
	HasOutputTokens     bool
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	ReasoningTokens     int
	HasEncryptedContent bool
	EncryptedContentLen int
}

// Run executes the 5-probe GPT / OpenAI Responses official protocol fidelity suite:
//  1. responses_wire      (Hard): streaming POST /v1/responses SSE lifecycle, resp_ ID, object=response, usage
//  2. param_strictness    (Hard): invalid temperature=99 / top_p=5 must return 400/422, catches 200 soft-landing
//  3. reasoning_effort    (Hard): reasoning-capable models must reject invalid reasoning.effort with 400/422
//  4. service_tier        (Soft): reuses Check 1 response (0 extra requests) to verify service_tier echo
//  5. encrypted_reasoning (Soft): reasoning-capable models (when Check 1 passes) check reasoning.encrypted_content
func Run(ctx context.Context, c gateway.Client, model string, timeoutSeconds int) Verdict {
	trimmedModel := strings.TrimSpace(model)
	v := Verdict{
		Model:  trimmedModel,
		Status: "unknown",
	}

	if trimmedModel == "" || strings.TrimSpace(c.BaseURL) == "" {
		v.Error = "missing model or base URL"
		v.Summary = "缺少模型名称或上游地址，跳过 GPT 官方协议核验。"
		return v
	}

	if strings.EqualFold(strings.TrimSpace(c.Mode), "chat") {
		v.Checks = []Check{
			{Name: "responses_wire", Title: "Responses 原生协议", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "param_strictness", Title: "参数边界校验", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "reasoning_effort", Title: "推理参数支持", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "service_tier", Title: "服务档位回显", Soft: true, Skipped: true, Detail: "当前检测模式为 chat，跳过 service_tier 回显检查"},
			{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Detail: "当前检测模式为 chat，跳过加密推理块检查"},
		}
		v.Summary = "当前为 chat 模式，未请求 /v1/responses 端点，跳过 GPT 官方协议核验。"
		return v
	}

	reasoningCapable := isReasoningModel(trimmedModel)

	// Phase 1: run Check 1 first so pure-chat 404/405 relays short-circuit cleanly
	// and Checks 4 & 5 know whether /v1/responses is available.
	wireRes, wireErr := postResponses(ctx, c, map[string]any{
		"model":             trimmedModel,
		"input":             "Reply OK",
		"max_output_tokens": 16,
		"stream":            true,
	}, probeTimeout(timeoutSeconds, 35))

	wireCheck, responsesUnsupported := evalResponsesWire(wireRes, wireErr, c.Mode)
	tierCheck, serviceTier := evalServiceTier(wireRes, wireErr, responsesUnsupported)

	var (
		strictCheck    Check
		strictSoftland bool
		effortCheck    Check
		effortSoftland bool
		encCheck       Check
	)

	if responsesUnsupported {
		skipMsg := "上游未开放 /v1/responses 端点，跳过依赖项"
		strictCheck = Check{Name: "param_strictness", Title: "参数边界校验", Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		if reasoningCapable {
			effortCheck = Check{Name: "reasoning_effort", Title: "推理参数支持", Skipped: true, Status: wireRes.Status, Detail: skipMsg}
			encCheck = Check{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		} else {
			effortCheck = Check{Name: "reasoning_effort", Title: "推理参数支持", Skipped: true, Detail: fmt.Sprintf("非推理模型（%s），跳过 reasoning.effort 校验", trimmedModel)}
			encCheck = Check{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Detail: fmt.Sprintf("非推理模型（%s），跳过加密推理块检查", trimmedModel)}
		}
	} else {
		sem := make(chan struct{}, maxConcurrency)
		var wg sync.WaitGroup

		// Check 2: param_strictness (Hard)
		wg.Add(1)
		go func() {
			defer wg.Done()
			strictCheck, strictSoftland = runParamStrictness(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 25))
		}()

		// Check 3: reasoning_effort (Hard, reasoning-capable models only)
		if reasoningCapable {
			wg.Add(1)
			go func() {
				defer wg.Done()
				effortCheck, effortSoftland = runReasoningEffort(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 25))
			}()
		} else {
			effortCheck = Check{
				Name:    "reasoning_effort",
				Title:   "推理参数支持",
				Skipped: true,
				Detail:  fmt.Sprintf("非推理模型（%s），跳过 reasoning.effort 校验", trimmedModel),
			}
		}

		// Check 5: encrypted_reasoning (Soft, reasoning-capable models when Check 1 passed)
		if !reasoningCapable {
			encCheck = Check{
				Name:    "encrypted_reasoning",
				Title:   "加密推理块支持",
				Soft:    true,
				Skipped: true,
				Detail:  fmt.Sprintf("非推理模型（%s），跳过加密推理块检查", trimmedModel),
			}
		} else if !wireCheck.Pass {
			encCheck = Check{
				Name:    "encrypted_reasoning",
				Title:   "加密推理块支持",
				Soft:    true,
				Skipped: true,
				Detail:  "基础 /v1/responses 协议未通过，跳过加密推理块检查",
			}
		} else {
			wg.Add(1)
			go func() {
				defer wg.Done()
				encCheck = runEncryptedReasoning(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 45))
			}()
		}

		wg.Wait()
	}

	checks := []Check{
		wireCheck,
		strictCheck,
		effortCheck,
		tierCheck,
		encCheck,
	}

	v.ServiceTier = serviceTier
	v.SoftlandDetected = strictSoftland || effortSoftland
	v.Checks = checks

	for _, chk := range checks {
		if chk.Skipped || chk.Soft {
			continue
		}
		v.HardTotal++
		if chk.Pass {
			v.HardPassed++
		}
	}

	switch {
	case v.SoftlandDetected:
		v.Status = "unofficial"
		v.Summary = fmt.Sprintf("检测到非法参数返回 HTTP 200 软着陆/静默忽略，核心协议校验通过 %d/%d，判定为非官方渠道。", v.HardPassed, v.HardTotal)
	case v.HardTotal == 0:
		v.Status = "unknown"
		if responsesUnsupported {
			v.Summary = "上游未开放 /v1/responses 端点，无法完成 GPT 官方协议核验。"
		} else {
			v.Summary = "有效核心协议校验样本不足（上游限流、鉴权受限或网络波动），暂无法判定。"
		}
	case v.HardPassed == v.HardTotal:
		v.Status = "official"
		if v.ServiceTier != "" {
			v.Summary = fmt.Sprintf("核心协议校验 %d/%d 全部通过（service_tier=%s），符合 OpenAI Responses 官方协议特征。", v.HardPassed, v.HardTotal, v.ServiceTier)
		} else {
			v.Summary = fmt.Sprintf("核心协议校验 %d/%d 全部通过，符合 OpenAI Responses 官方协议特征。", v.HardPassed, v.HardTotal)
		}
	case v.HardPassed == 0:
		v.Status = "unofficial"
		if responsesUnsupported {
			v.Summary = "已指定 OpenAI Responses 模式但上游未开放 /v1/responses 端点，判定为非官方渠道。"
		} else {
			v.Summary = fmt.Sprintf("核心协议校验 0/%d 全部未通过，判定为非官方 GPT / Responses 渠道。", v.HardTotal)
		}
	default:
		v.Status = "suspicious"
		v.Summary = fmt.Sprintf("核心协议校验通过 %d/%d，存在部分协议特征偏离，疑似中转改写或非官方通道。", v.HardPassed, v.HardTotal)
	}

	return v
}

func isReasoningModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	if m == "codex" {
		return true
	}
	for _, prefix := range []string{"gpt-5", "gpt-6", "o1", "o3", "o4", "codex-"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

func evalResponsesWire(res responsesResult, err error, mode string) (Check, bool) {
	chk := Check{
		Name:   "responses_wire",
		Title:  "Responses 原生协议",
		Status: res.Status,
	}
	if err != nil {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("请求超时或网络波动（%s），标不定", clipRedact(err.Error(), 90))
		return chk, false
	}
	if res.Status == http.StatusNotFound || res.Status == http.StatusMethodNotAllowed {
		if strings.EqualFold(strings.TrimSpace(mode), "openai") {
			chk.Pass = false
			chk.Skipped = false
			chk.Detail = fmt.Sprintf("已指定 OpenAI Responses 模式，但上游未开放 /v1/responses 端点（HTTP %d）", res.Status)
			return chk, true
		}
		chk.Skipped = true
		chk.Detail = "上游未开放 /v1/responses 端点"
		return chk, true
	}
	if res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden || res.Status == 470 {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("上游鉴权/风控受限（HTTP %d），标不定", res.Status)
		return chk, false
	}
	if isTransientStatus(res.Status) || isRateLimit400(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游暂不可用或限流，标不定", res.Status)
		return chk, false
	}
	if res.Status != http.StatusOK {
		chk.Pass = false
		chk.Detail = fmt.Sprintf("HTTP %d 拒绝 /v1/responses 请求：%s", res.Status, clipRedact(res.Err, 120))
		return chk, false
	}

	if res.HasFailed && !res.HasCompleted && !res.HasIncomplete {
		if isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），标不定", clipRedact(firstNonEmpty(res.StreamErrMsg, res.StreamErrCode, res.StreamErrType), 90))
			return chk, false
		}
		chk.Pass = false
		chk.Detail = fmt.Sprintf("SSE 返回失败事件（%s）", clipRedact(firstNonEmpty(res.StreamErrMsg, res.StreamErrCode, res.StreamErrType, "response.failed"), 120))
		return chk, false
	}

	var missing []string
	if !res.IsSSE {
		missing = append(missing, "非 SSE 流式响应")
	}
	if !res.HasCreated {
		missing = append(missing, "缺少 response.created 事件")
	}
	if !res.HasCompleted && !res.HasIncomplete {
		missing = append(missing, "缺少 response.completed 终态事件")
	}
	if !strings.HasPrefix(res.RespID, "resp_") {
		if res.RespID == "" {
			missing = append(missing, "缺少 resp_ 前缀响应 ID")
		} else {
			missing = append(missing, fmt.Sprintf("响应 ID 非 resp_ 前缀（%s）", clipRedact(res.RespID, 32)))
		}
	}
	if res.RespObject != "response" {
		if res.RespObject == "" {
			missing = append(missing, "缺少 object=response 字段")
		} else {
			missing = append(missing, fmt.Sprintf("object=%s（预期 response）", clipRedact(res.RespObject, 24)))
		}
	}
	if !res.HasInputTokens || !res.HasOutputTokens || res.InputTokens <= 0 || res.OutputTokens < 0 {
		missing = append(missing, "缺少有效 input_tokens/output_tokens usage")
	}

	if len(missing) > 0 {
		chk.Pass = false
		chk.Detail = "Responses 原生协议特征不全：" + strings.Join(missing, "；")
		return chk, false
	}

	chk.Pass = true
	termEvent := "response.completed"
	if !res.HasCompleted && res.HasIncomplete {
		termEvent = "response.incomplete"
	}
	chk.Detail = fmt.Sprintf("SSE 协议完整（%s，id=%s，in=%d，out=%d）", termEvent, clip(res.RespID, 24), res.InputTokens, res.OutputTokens)
	return chk, false
}

func evalServiceTier(res responsesResult, err error, responsesUnsupported bool) (Check, string) {
	chk := Check{
		Name:   "service_tier",
		Title:  "服务档位回显",
		Soft:   true,
		Status: res.Status,
	}
	if responsesUnsupported {
		chk.Skipped = true
		chk.Detail = "上游未开放 /v1/responses 端点，跳过 service_tier 检查"
		return chk, ""
	}
	if err != nil || res.Status != http.StatusOK {
		chk.Skipped = true
		chk.Detail = "未获取到有效 /v1/responses 200 响应，跳过 service_tier 检查"
		return chk, ""
	}
	tier := strings.ToLower(strings.TrimSpace(res.ServiceTier))
	if tier == "" {
		chk.Pass = false
		chk.Detail = "响应未回显 service_tier 字段（佐证项，不影响主判定）"
		return chk, ""
	}
	if validServiceTiers[tier] {
		chk.Pass = true
		chk.Detail = fmt.Sprintf("service_tier=%s", tier)
		return chk, tier
	}
	chk.Pass = false
	chk.Detail = fmt.Sprintf("service_tier=%s（非标准档位值，佐证项）", clipRedact(tier, 32))
	return chk, tier
}

func runParamStrictness(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, bool) {
	chk := Check{
		Name:  "param_strictness",
		Title: "参数边界校验",
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":             model,
		"input":             "hi",
		"temperature":       99,
		"top_p":             5,
		"max_output_tokens": 16,
		"stream":            true,
	}, timeout)
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("请求超时或网络波动（%s），标不定", clipRedact(err.Error(), 90))
		return chk, false
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游不可用、鉴权受限或不支持端点，标不定", res.Status)
		return chk, false
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = true
		if res.Err != "" {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝越界参数（%s）", res.Status, clipRedact(res.Err, 100))
		} else {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝越界参数（temperature=99, top_p=5）", res.Status)
		}
		return chk, false
	}
	if res.Status == http.StatusOK {
		if res.HasFailed && !res.HasCompleted && !res.HasIncomplete && isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），标不定", clipRedact(firstNonEmpty(res.StreamErrMsg, res.StreamErrCode), 90))
			return chk, false
		}
		chk.Pass = false
		chk.Detail = "越界参数（temperature=99, top_p=5）返回 HTTP 200 静默放行，疑似软着陆伪装"
		return chk, true
	}
	chk.Pass = false
	chk.Detail = fmt.Sprintf("越界参数返回异常状态 HTTP %d：%s", res.Status, clipRedact(res.Err, 100))
	return chk, false
}

func runReasoningEffort(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, bool) {
	chk := Check{
		Name:  "reasoning_effort",
		Title: "推理参数支持",
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":             model,
		"input":             "hi",
		"reasoning":         map[string]any{"effort": "ultra_invalid_tier"},
		"max_output_tokens": 16,
		"stream":            true,
	}, timeout)
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("请求超时或网络波动（%s），标不定", clipRedact(err.Error(), 90))
		return chk, false
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游不可用、鉴权受限或不支持端点，标不定", res.Status)
		return chk, false
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = true
		if res.Err != "" {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝非法 reasoning.effort（%s）", res.Status, clipRedact(res.Err, 100))
		} else {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝非法 reasoning.effort=ultra_invalid_tier", res.Status)
		}
		return chk, false
	}
	if res.Status == http.StatusOK {
		if res.HasFailed && !res.HasCompleted && !res.HasIncomplete && isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），标不定", clipRedact(firstNonEmpty(res.StreamErrMsg, res.StreamErrCode), 90))
			return chk, false
		}
		chk.Pass = false
		chk.Detail = "非法 reasoning.effort=ultra_invalid_tier 返回 HTTP 200，疑似静默忽略或剥离推理参数"
		return chk, true
	}
	chk.Pass = false
	chk.Detail = fmt.Sprintf("非法 reasoning.effort 返回异常状态 HTTP %d：%s", res.Status, clipRedact(res.Err, 100))
	return chk, false
}

func runEncryptedReasoning(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) Check {
	chk := Check{
		Name:  "encrypted_reasoning",
		Title: "加密推理块支持",
		Soft:  true,
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":             model,
		"input":             "What is 19*23?",
		"store":             false,
		"include":           []string{"reasoning.encrypted_content"},
		"reasoning":         map[string]any{"effort": "low"},
		"max_output_tokens": 64,
		"stream":            true,
	}, timeout)
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("请求超时或网络波动（%s），跳过加密推理块检查", clipRedact(err.Error(), 90))
		return chk
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游暂不可用或受限，跳过加密推理块检查", res.Status)
		return chk
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = false
		chk.Detail = fmt.Sprintf("HTTP %d 未启用 reasoning.encrypted_content 透传（佐证项）：%s", res.Status, clipRedact(res.Err, 100))
		return chk
	}
	if res.Status != http.StatusOK {
		chk.Pass = false
		chk.Detail = fmt.Sprintf("加密推理块探针返回 HTTP %d（佐证项）", res.Status)
		return chk
	}
	if res.HasFailed && !res.HasCompleted && !res.HasIncomplete && isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），跳过加密推理块检查", clipRedact(firstNonEmpty(res.StreamErrMsg, res.StreamErrCode), 90))
		return chk
	}
	if res.HasEncryptedContent {
		chk.Pass = true
		if res.ReasoningTokens > 0 {
			chk.Detail = fmt.Sprintf("返回 reasoning.encrypted_content（%d 字符，reasoning_tokens=%d）", res.EncryptedContentLen, res.ReasoningTokens)
		} else {
			chk.Detail = fmt.Sprintf("返回 reasoning.encrypted_content（%d 字符）", res.EncryptedContentLen)
		}
		return chk
	}
	if res.ReasoningTokens > 0 {
		chk.Pass = true
		chk.Detail = fmt.Sprintf("未回显 encrypted_content，但上报 reasoning_tokens=%d（服务端已执行推理）", res.ReasoningTokens)
		return chk
	}
	chk.Pass = false
	chk.Detail = "未返回 reasoning.encrypted_content 且 reasoning_tokens=0（佐证项，不影响主判定）"
	return chk
}

func postResponsesBounded(ctx context.Context, c gateway.Client, sem chan struct{}, body map[string]any, timeoutSeconds int) (responsesResult, error) {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return responsesResult{}, ctx.Err()
	}
	defer func() { <-sem }()
	return postResponses(ctx, c, body, timeoutSeconds)
}

func postResponses(ctx context.Context, c gateway.Client, body map[string]any, timeoutSeconds int) (responsesResult, error) {
	var out responsesResult
	raw, err := json.Marshal(body)
	if err != nil {
		return out, err
	}
	callCtx := ctx
	if timeoutSeconds > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, apiBase(c.BaseURL)+"/responses", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	req.Header.Set("Content-Type", "application/json")
	applyRequestHeaders(req, c)

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("%s", gateway.Redact(err.Error()))
	}
	defer resp.Body.Close()

	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	out.Status = resp.StatusCode
	out.ContentType = resp.Header.Get("Content-Type")
	out.Body = payload

	defer func() {
		if c.Usage == nil {
			return
		}
		billableIn := out.InputTokens - out.CachedTokens
		if billableIn < 0 {
			billableIn = 0
		}
		c.Usage.Record(billableIn, out.OutputTokens, out.CachedTokens, 0)
	}()

	if readErr != nil {
		return out, fmt.Errorf("%s", gateway.Redact(readErr.Error()))
	}

	if out.Status != http.StatusOK {
		out.Err = extractErrorMessage(payload, out.Status)
		return out, nil
	}

	if looksLikeSSE(out.ContentType, payload) {
		out.IsSSE = true
		parseResponsesSSE(payload, &out)
	} else {
		parseResponsesJSON(payload, &out)
	}
	return out, nil
}

func applyRequestHeaders(req *http.Request, c gateway.Client) {
	if !c.CodexCLIMimic {
		ua := strings.TrimSpace(c.UA)
		if ua == "" {
			ua = gateway.DefaultCompatibleUA
		}
		req.Header.Set("User-Agent", ua)
		return
	}
	sid := codexSessionUUID(c)
	req.Header.Set("User-Agent", gateway.DefaultCodexUA)
	req.Header.Set("originator", gateway.DefaultCodexOriginator)
	req.Header.Set("version", gateway.DefaultCodexCLIVersion)
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("X-Codex-Window-ID", sid)
	req.Header.Set("session_id", sid)
}

func codexSessionUUID(c gateway.Client) string {
	sid := strings.TrimSpace(c.ClientSessionID)
	if len(sid) == 36 {
		return sid
	}
	sum := sha256.Sum256([]byte("sess:" + c.BaseURL))
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func apiBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	for _, suffix := range []string{"/chat/completions", "/messages", "/responses", "/models"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimRight(strings.TrimSuffix(base, suffix), "/")
			break
		}
	}
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return base
}

func looksLikeSSE(contentType string, payload []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return true
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf}))
	return bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:"))
}

type wireResponseObj struct {
	ID          string `json:"id"`
	Object      string `json:"object"`
	Status      string `json:"status"`
	ServiceTier string `json:"service_tier"`
	Output      []struct {
		Type             string `json:"type"`
		EncryptedContent string `json:"encrypted_content"`
	} `json:"output"`
	Usage *struct {
		InputTokens        *int `json:"input_tokens"`
		OutputTokens       *int `json:"output_tokens"`
		InputTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputTokensDetails *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type wireSSEEvent struct {
	Type     string           `json:"type"`
	Response *wireResponseObj `json:"response"`
	Item     *struct {
		Type             string `json:"type"`
		EncryptedContent string `json:"encrypted_content"`
	} `json:"item"`
	Error *struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseResponsesSSE(payload []byte, out *responsesResult) {
	payload = bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf})
	scanner := bufio.NewScanner(bytes.NewReader(payload))
	scanner.Buffer(make([]byte, 0, 64*1024), maxSSEScanLineBytes)

	var eventName string
	var dataLines []string

	flush := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		joined := strings.TrimSpace(strings.Join(dataLines, "\n"))
		linesCopy := dataLines
		evName := eventName
		dataLines = nil
		eventName = ""

		if joined == "" || joined == "[DONE]" {
			return
		}
		if applySSEJSON([]byte(joined), evName, out) {
			return
		}
		// Fallback for relays that emit back-to-back data: frames without blank separators.
		for _, single := range linesCopy {
			single = strings.TrimSpace(single)
			if single == "" || single == "[DONE]" {
				continue
			}
			applySSEJSON([]byte(single), evName, out)
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			continue
		}
		if strings.HasPrefix(trimmed, "event:") {
			if len(dataLines) > 0 {
				flush()
			}
			eventName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
			continue
		}
		if strings.HasPrefix(trimmed, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
	}
	flush()
}

func applySSEJSON(raw []byte, eventName string, out *responsesResult) bool {
	var ev wireSSEEvent
	if json.Unmarshal(raw, &ev) != nil {
		return false
	}
	evType := strings.TrimSpace(ev.Type)
	if evType == "" {
		evType = strings.TrimSpace(eventName)
	}
	switch evType {
	case "response.created":
		out.HasCreated = true
	case "response.completed":
		out.HasCompleted = true
	case "response.incomplete":
		out.HasIncomplete = true
	case "response.failed", "error":
		out.HasFailed = true
	}
	if ev.Error != nil {
		out.HasFailed = true
		if ev.Error.Type != "" {
			out.StreamErrType = ev.Error.Type
		}
		if ev.Error.Code != "" {
			out.StreamErrCode = ev.Error.Code
		}
		if ev.Error.Message != "" {
			out.StreamErrMsg = ev.Error.Message
		}
	}
	if ev.Item != nil && ev.Item.Type == "reasoning" {
		if enc := strings.TrimSpace(ev.Item.EncryptedContent); enc != "" {
			out.HasEncryptedContent = true
			if len(enc) > out.EncryptedContentLen {
				out.EncryptedContentLen = len(enc)
			}
		}
	}
	if ev.Response != nil {
		applyResponseObject(ev.Response, out)
	}
	return true
}

func parseResponsesJSON(payload []byte, out *responsesResult) {
	var resp wireResponseObj
	if json.Unmarshal(payload, &resp) != nil {
		return
	}
	applyResponseObject(&resp, out)
}

func applyResponseObject(resp *wireResponseObj, out *responsesResult) {
	if resp.ID != "" {
		out.RespID = resp.ID
	}
	if resp.Object != "" {
		out.RespObject = resp.Object
	}
	if resp.ServiceTier != "" {
		out.ServiceTier = resp.ServiceTier
	}
	if resp.Error != nil {
		if resp.Error.Type != "" {
			out.StreamErrType = resp.Error.Type
		}
		if resp.Error.Code != "" {
			out.StreamErrCode = resp.Error.Code
		}
		if resp.Error.Message != "" {
			out.StreamErrMsg = resp.Error.Message
		}
	}
	for _, item := range resp.Output {
		if item.Type == "reasoning" {
			if enc := strings.TrimSpace(item.EncryptedContent); enc != "" {
				out.HasEncryptedContent = true
				if len(enc) > out.EncryptedContentLen {
					out.EncryptedContentLen = len(enc)
				}
			}
		}
	}
	if resp.Usage != nil {
		if resp.Usage.InputTokens != nil {
			out.HasInputTokens = true
			out.InputTokens = *resp.Usage.InputTokens
		}
		if resp.Usage.OutputTokens != nil {
			out.HasOutputTokens = true
			out.OutputTokens = *resp.Usage.OutputTokens
		}
		if resp.Usage.InputTokensDetails != nil && resp.Usage.InputTokensDetails.CachedTokens > 0 {
			out.CachedTokens = resp.Usage.InputTokensDetails.CachedTokens
		}
		if resp.Usage.OutputTokensDetails != nil && resp.Usage.OutputTokensDetails.ReasoningTokens > 0 {
			out.ReasoningTokens = resp.Usage.OutputTokensDetails.ReasoningTokens
		}
	}
}

func extractErrorMessage(payload []byte, status int) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(payload, &parsed) == nil {
		if msg := strings.TrimSpace(parsed.Error.Message); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(parsed.Message); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(parsed.Detail); msg != "" {
			return msg
		}
	}
	raw := strings.TrimSpace(string(payload))
	if raw != "" && !strings.HasPrefix(strings.ToLower(raw), "<!doctype") && !strings.HasPrefix(strings.ToLower(raw), "<html") {
		return clip(raw, 200)
	}
	return fmt.Sprintf("HTTP %d", status)
}

func probeTimeout(timeoutSeconds, capSeconds int) int {
	if timeoutSeconds <= 0 || timeoutSeconds > capSeconds {
		return capSeconds
	}
	return timeoutSeconds
}

func isTransientStatus(status int) bool {
	return status == 0 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func shouldSkipStrictProbe(status int, body []byte, errText string) bool {
	if isTransientStatus(status) || isRateLimit400(status, body, errText) {
		return true
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, 470:
		return true
	default:
		return false
	}
}

func isRateLimit400(status int, body []byte, errText string) bool {
	if status != http.StatusBadRequest && status != http.StatusForbidden {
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

func isTransientStreamError(errType, errCode, errMsg string) bool {
	lower := strings.ToLower(errType + " " + errCode + " " + errMsg)
	for _, kw := range []string{
		"rate_limit", "rate limit", "too many requests", "overloaded",
		"server_error", "internal_error", "service_unavailable", "timeout",
		"capacity", "quota", "限流", "繁忙", "超时",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func clip(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

func clipRedact(s string, maxLen int) string {
	return clip(gateway.Redact(s), maxLen)
}
