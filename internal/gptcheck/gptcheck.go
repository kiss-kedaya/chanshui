package gptcheck

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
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
	Status           string  `json:"status"`                 // "official", "suspicious", "unofficial", "unknown"
	ChannelMode      string  `json:"channel_mode,omitempty"` // "official_api", "official_codex", "unknown"
	ServiceTier      string  `json:"service_tier,omitempty"`
	EchoedModel      string  `json:"echoed_model,omitempty"`
	SoftlandDetected bool    `json:"softland_detected,omitempty"`
	EffortClamped    bool    `json:"effort_clamped,omitempty"`
	LegacyTotalScore *int    `json:"legacy_total_score,omitempty"`
	HardPassed       int     `json:"hard_passed"`
	HardTotal        int     `json:"hard_total"`
	Checks           []Check `json:"checks"`
	Summary          string  `json:"summary"`
	Error            string  `json:"error,omitempty"`
}

const (
	maxConcurrency       = 2
	maxResponseBodyBytes = 4 << 20
	maxSSEScanLineBytes  = 4 << 20

	codexInjectedInputThreshold = 1000
	encryptedReasoningPrompt    = "Compute (37*37 - 19*23) mod 97 and reply with only the final integer."

	effortScaleMinReasoningDelta = 40
	effortScaleMinRatio          = 1.25
	effortScaleMinEncryptedDelta = 200
	effortScaleMinOutputDelta    = 60
)

var effortScalingPuzzles = []string{
	"Five servers (A, B, C, D, E) must be assigned to five distinct maintenance windows (1 to 5) and five distinct engineers (P, Q, R, S, T). Constraints: (1) A is scheduled immediately before B, and neither uses window 5. (2) C is in an odd window later than D. (3) Engineer P cannot work on A or C, and works strictly earlier than Q. (4) R works on E, which is not adjacent to D in window order. (5) S works in window 2 or 4, and T does not work on B or D. (6) The server in window 3 is maintained by either Q or S. Find the total number of valid assignments and output ONLY one line: COUNT=<n>; ONE=1:<srv>/<eng>,2:<srv>/<eng>,3:<srv>/<eng>,4:<srv>/<eng>,5:<srv>/<eng>.",
	"Five cargo vessels (V1, V2, V3, V4, V5) dock at five distinct berths (1 to 5) under five distinct pilots (K, L, M, N, O). Constraints: (1) V1 docks immediately left of V2, and neither uses berth 5. (2) V3 uses an even berth strictly right of V4. (3) Pilot K cannot guide V1 or V3, and works at a strictly lower berth number than L. (4) M guides V5, which is not adjacent to V4. (5) N works at berth 1 or 3, and O does not guide V2 or V4. (6) Berth 4 is guided by either L or N. Find the total number of valid assignments and output ONLY one line: COUNT=<n>; ONE=1:<v>/<p>,2:<v>/<p>,3:<v>/<p>,4:<v>/<p>,5:<v>/<p>.",
	"Five lab batches (B1, B2, B3, B4, B5) run in five distinct time slots (1 to 5) by five distinct chemists (U, V, W, X, Y). Constraints: (1) B2 runs immediately after B1, and B1 is not in slot 4. (2) B3 runs in an odd slot later than B4. (3) Chemist U cannot run B1 or B3, and finishes strictly earlier than V. (4) W runs B5, which is not adjacent to B4. (5) X works in slot 2 or 4, and Y does not run B2 or B4. (6) Slot 3 is handled by either V or X. Find the total number of valid assignments and output ONLY one line: COUNT=<n>; ONE=1:<b>/<c>,2:<b>/<c>,3:<b>/<c>,4:<b>/<c>,5:<b>/<c>.",
	"Five satellite passes (S1, S2, S3, S4, S5) are allocated to five distinct orbits (1 to 5) and five distinct stations (G1, G2, G3, G4, G5). Constraints: (1) S1 is immediately before S2, and neither uses orbit 5. (2) S3 uses an even orbit higher than S4. (3) G1 cannot track S1 or S3, and tracks a strictly lower orbit than G2. (4) G3 tracks S5, which is not adjacent to S4. (5) G4 tracks orbit 1 or 3, and G5 does not track S2 or S4. (6) Orbit 4 is tracked by either G2 or G4. Find the total number of valid assignments and output ONLY one line: COUNT=<n>; ONE=1:<s>/<g>,2:<s>/<g>,3:<s>/<g>,4:<s>/<g>,5:<s>/<g>.",
}

// sseMaxLineBytes is a package-level var so tests can exercise bufio.ErrTooLong
// without allocating multi-megabyte fixtures.
var sseMaxLineBytes = maxSSEScanLineBytes

// Official OpenAI /v1/responses ServiceTierResponses enum (openai-openapi).
var validServiceTiers = map[string]bool{
	"auto":      true,
	"default":   true,
	"flex":      true,
	"scale":     true,
	"priority":  true,
	"fast":      true,
	"ultrafast": true,
}

type paramPassthroughState int

const (
	paramUnknown paramPassthroughState = iota
	paramRejected
	paramStripped
)

type responsesResult struct {
	Status      int
	ContentType string
	Body        []byte
	Err         string
	ErrType     string
	ErrCode     string
	ErrParam    string
	SSEErr      string

	// Soft HTTP response header telemetry (never hard gates; relays whitelist headers).
	HeaderRequestID     string
	HeaderProcessingMs  string
	HeaderOpenAIVersion string
	HeaderOpenAIModel   string
	HeaderReasoningInc  string
	HeaderCodexTurn     string

	IsSSE                  bool
	HasCreated             bool
	HasInProgress          bool
	HasOutputItemAdded     bool
	HasOutputItemDone      bool
	HasOutputTextDelta     bool
	HasCompleted           bool
	HasIncomplete          bool
	HasFailed              bool
	HasNonKeepaliveSSEData bool
	SeqSeen                int
	SeqMonotonic           bool
	lastSeq                int
	hasLastSeq             bool

	StreamErrType       string
	StreamErrCode       string
	StreamErrParam      string
	StreamErrMsg        string
	RespID              string
	RespObject          string
	RespModel           string
	ServiceTier         string
	ReasoningEffort     string
	IncompleteReason    string
	OutputText          string
	ItemIDPrefixes      map[string]bool
	HasReasoningItem    bool
	HasInputTokens      bool
	HasOutputTokens     bool
	HasReasoningTokens  bool
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	ReasoningTokens     int
	HasEncryptedContent bool
	EncryptedContentLen int
}

// Run executes the 7-probe GPT / OpenAI Responses official protocol & anti-degradation suite:
//  1. responses_wire      (Hard): streaming POST /v1/responses SSE lifecycle, resp_ ID, object=response, usage, no scanner error
//  2. input_strictness    (Hard): malformed input content part type must be rejected (400/422 or SSE error), survives 1P & Codex OAuth
//  3. protocol_strictness (Hard): invalid text.format.type + include enum must be rejected (400/422 or SSE error), survives 1P & Codex OAuth
//  4. effort_scaling      (Hard): reasoning-capable models compare effort=low vs effort=high on polymorphic constraint puzzles; catches silent effort clamping, zero-reasoning stripping, and flat fixed-effort downgrades
//  5. param_passthrough   (Soft): temperature=99 / top_p=5 classifies 1P direct (400) vs Codex OAuth / sanitized gateway (200), zero penalty
//  6. service_tier        (Soft): reuses Check 1 response (0 extra requests) to verify all 7 official service_tier values
//  7. encrypted_reasoning (Soft): reasoning-capable models (when Check 1 passes) run a multi-step puzzle with effort=medium for encrypted_content / rs_ / reasoning_tokens
func Run(ctx context.Context, c gateway.Client, model string, timeoutSeconds int) Verdict {
	trimmedModel := strings.TrimSpace(model)
	v := Verdict{
		Model:       trimmedModel,
		Status:      "unknown",
		ChannelMode: "unknown",
	}

	if trimmedModel == "" || strings.TrimSpace(c.BaseURL) == "" {
		v.Error = "missing model or base URL"
		v.Summary = "缺少模型名称或上游地址，跳过 GPT 官方协议核验。"
		return v
	}

	if strings.EqualFold(strings.TrimSpace(c.Mode), "chat") {
		v.Checks = []Check{
			{Name: "responses_wire", Title: "Responses 原生协议", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "input_strictness", Title: "输入结构校验", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "protocol_strictness", Title: "协议枚举校验", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 核验"},
			{Name: "effort_scaling", Title: "推理档位实效", Skipped: true, Detail: "当前检测模式为 chat，跳过 /v1/responses 推理档位实效核验"},
			{Name: "param_passthrough", Title: "采样参数透传", Soft: true, Skipped: true, Detail: "当前检测模式为 chat，跳过采样参数透传检查"},
			{Name: "service_tier", Title: "服务档位回显", Soft: true, Skipped: true, Detail: "当前检测模式为 chat，跳过 service_tier 回显检查"},
			{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Detail: "当前检测模式为 chat，跳过加密推理块检查"},
		}
		v.Summary = "当前为 chat 模式，未请求 /v1/responses 端点，跳过 GPT 官方协议核验。"
		return v
	}

	reasoningCapable := isReasoningModel(trimmedModel)

	// Phase 1: run Check 1 first so pure-chat 404/405 relays short-circuit cleanly
	// and Checks 4, 6 & 7 know whether /v1/responses is available.
	wireRes, wireErr := postResponses(ctx, c, map[string]any{
		"model":        trimmedModel,
		"instructions": "Reply with OK only.",
		"input":        messageInput("Reply OK"),
		"store":        false,
		"stream":       true,
	}, probeTimeout(timeoutSeconds, 60))

	wireCheck, responsesUnsupported := evalResponsesWire(wireRes, wireErr, c.Mode)
	tierCheck, serviceTier := evalServiceTier(wireRes, wireErr, responsesUnsupported)
	if wireRes.RespModel != "" {
		v.EchoedModel = strings.TrimSpace(wireRes.RespModel)
	}

	var (
		inputCheck    Check
		inputSoft200  bool
		inputExplicit bool

		protoCheck    Check
		protoSoft200  bool
		protoExplicit bool

		effortCheck   Check
		effortClamped bool

		paramCheck Check
		paramState paramPassthroughState

		encCheck Check
	)

	if responsesUnsupported {
		skipMsg := "上游未开放 /v1/responses 端点，跳过依赖项"
		inputCheck = Check{Name: "input_strictness", Title: "输入结构校验", Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		protoCheck = Check{Name: "protocol_strictness", Title: "协议枚举校验", Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		paramCheck = Check{Name: "param_passthrough", Title: "采样参数透传", Soft: true, Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		if reasoningCapable {
			effortCheck = Check{Name: "effort_scaling", Title: "推理档位实效", Skipped: true, Status: wireRes.Status, Detail: skipMsg}
			encCheck = Check{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Status: wireRes.Status, Detail: skipMsg}
		} else {
			effortCheck = Check{Name: "effort_scaling", Title: "推理档位实效", Skipped: true, Detail: fmt.Sprintf("非推理模型（%s），跳过推理档位实效检查", trimmedModel)}
			encCheck = Check{Name: "encrypted_reasoning", Title: "加密推理块支持", Soft: true, Skipped: true, Detail: fmt.Sprintf("非推理模型（%s），跳过加密推理块检查", trimmedModel)}
		}
	} else {
		sem := make(chan struct{}, maxConcurrency)
		var wg sync.WaitGroup

		// Check 2: input_strictness (Hard)
		wg.Add(1)
		go func() {
			defer wg.Done()
			inputCheck, inputSoft200, inputExplicit = runInputStrictness(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 45))
		}()

		// Check 3: protocol_strictness (Hard)
		wg.Add(1)
		go func() {
			defer wg.Done()
			protoCheck, protoSoft200, protoExplicit = runProtocolStrictness(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 45))
		}()

		// Check 4: effort_scaling (Hard, reasoning-capable models when Check 1 passed)
		if !reasoningCapable {
			effortCheck = Check{
				Name:    "effort_scaling",
				Title:   "推理档位实效",
				Skipped: true,
				Detail:  fmt.Sprintf("非推理模型（%s），跳过推理档位实效检查", trimmedModel),
			}
		} else if !wireCheck.Pass {
			effortCheck = Check{
				Name:    "effort_scaling",
				Title:   "推理档位实效",
				Skipped: true,
				Detail:  "基础 /v1/responses 协议未通过，跳过推理档位实效检查",
			}
		} else {
			wg.Add(1)
			go func() {
				defer wg.Done()
				effortCheck, effortClamped = runEffortScaling(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 90))
			}()
		}

		// Check 5: param_passthrough (Soft mode classifier — never penalizes or sets softland)
		wg.Add(1)
		go func() {
			defer wg.Done()
			paramCheck, paramState = runParamPassthrough(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 45))
		}()

		// Check 7: encrypted_reasoning (Soft, reasoning-capable models when Check 1 passed)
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
				encCheck = runEncryptedReasoning(ctx, c, sem, trimmedModel, probeTimeout(timeoutSeconds, 60))
			}()
		}

		wg.Wait()
	}

	checks := []Check{
		wireCheck,
		inputCheck,
		protoCheck,
		effortCheck,
		paramCheck,
		tierCheck,
		encCheck,
	}

	v.ServiceTier = serviceTier
	v.SoftlandDetected = (inputSoft200 && protoSoft200) || inputExplicit || protoExplicit
	v.EffortClamped = effortClamped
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

	// Classify channel mode whenever responses_wire passed without soft-landing.
	if !v.SoftlandDetected && wireCheck.Pass && v.HardPassed > 0 {
		switch {
		case wireRes.HeaderCodexTurn != "" || wireRes.InputTokens > codexInjectedInputThreshold || paramState == paramStripped:
			v.ChannelMode = "official_codex"
		case paramState == paramRejected && wireRes.InputTokens <= codexInjectedInputThreshold:
			v.ChannelMode = "official_api"
		default:
			v.ChannelMode = "unknown"
		}
	} else {
		v.ChannelMode = "unknown"
	}

	switch {
	case v.SoftlandDetected:
		v.Status = "unofficial"
		v.Summary = fmt.Sprintf("检测到非法结构请求返回 HTTP 200 软着陆/静默放行，核心协议校验通过 %d/%d，判定为非官方渠道。", v.HardPassed, v.HardTotal)
	case v.EffortClamped:
		v.Status = "suspicious"
		v.Summary = fmt.Sprintf("检测到 reasoning.effort 遭静默降档、锁档或剥离推理（核心校验 %d/%d），疑似降智通道。", v.HardPassed, v.HardTotal)
	case v.HardTotal == 0:
		v.Status = "unknown"
		if responsesUnsupported {
			v.Summary = "上游未开放 /v1/responses 端点，无法完成 GPT 官方协议核验。"
		} else {
			v.Summary = "有效核心协议校验样本不足（上游限流、鉴权受限或网络波动），暂无法判定。"
		}
	case v.HardPassed == v.HardTotal:
		v.Status = "official"
		modeTag := ""
		switch v.ChannelMode {
		case "official_codex":
			modeTag = "（Codex OAuth / 官方网关适配）"
		case "official_api":
			modeTag = "（OpenAI 1P API 直连）"
		}
		if v.ServiceTier != "" {
			v.Summary = fmt.Sprintf("核心协议校验 %d/%d 全部通过%s（service_tier=%s），符合 OpenAI Responses 官方协议特征。", v.HardPassed, v.HardTotal, modeTag, v.ServiceTier)
		} else {
			v.Summary = fmt.Sprintf("核心协议校验 %d/%d 全部通过%s，符合 OpenAI Responses 官方协议特征。", v.HardPassed, v.HardTotal, modeTag)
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

func messageInput(text string) []map[string]any {
	return []map[string]any{
		{
			"type":    "message",
			"role":    "user",
			"content": text,
		},
	}
}

func isReasoningModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	// Exclude non-reasoning chat/instant/search/audio/realtime snapshots (e.g.
	// gpt-5-chat-latest, gpt-5.1-chat-latest, gpt-5.2-chat-latest, gpt-5.3-chat-latest).
	for _, nonReason := range []string{"-chat", "-instant", "-search", "-audio", "-realtime"} {
		if strings.HasSuffix(m, nonReason) || strings.Contains(m, nonReason+"-") {
			return false
		}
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
		chk.Detail = gateway.FriendlyError(0, err.Error(), 1)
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
	if res.Status == http.StatusUnauthorized || res.Status == http.StatusPaymentRequired || res.Status == http.StatusForbidden || res.Status == 470 {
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
		chk.Detail = fmt.Sprintf("HTTP %d 拒绝 /v1/responses 请求：%s", res.Status, clipRedact(formatHTTPErrDetail(res), 120))
		return chk, false
	}

	if res.HasFailed && !res.HasCompleted && !res.HasIncomplete {
		if isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
			chk.Skipped = true
			if res.IsSSE {
				chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
			} else {
				chk.Detail = fmt.Sprintf("HTTP 200 上游波动/限流（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
			}
			return chk, false
		}
		if isAuthStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("上游鉴权/风控受限（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
			return chk, false
		}
		chk.Pass = false
		if res.IsSSE {
			chk.Detail = fmt.Sprintf("SSE 返回失败事件（%s）", clipRedact(firstNonEmpty(formatStreamErrDetail(res), "response.failed"), 120))
		} else {
			chk.Detail = fmt.Sprintf("HTTP 200 返回错误响应（%s）", clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 120))
		}
		return chk, false
	}

	var missing []string
	if !res.IsSSE {
		missing = append(missing, "非 SSE 流式响应")
	}
	if res.SSEErr != "" {
		missing = append(missing, fmt.Sprintf("SSE 流解析错误（%s）", clipRedact(res.SSEErr, 80)))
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
	parts := []string{
		termEvent,
		fmt.Sprintf("id=%s", clip(res.RespID, 24)),
		fmt.Sprintf("in=%d", res.InputTokens),
		fmt.Sprintf("out=%d", res.OutputTokens),
	}
	if prefixes := formatItemPrefixes(res.ItemIDPrefixes); prefixes != "" {
		parts = append(parts, "items="+prefixes)
	}
	if res.SeqSeen > 0 {
		if res.SeqMonotonic {
			parts = append(parts, fmt.Sprintf("seq=%d", res.SeqSeen))
		} else {
			parts = append(parts, "seq非单调")
		}
	}
	if res.InputTokens > codexInjectedInputThreshold {
		parts = append(parts, "含 Codex 默认指令")
	}
	if res.HeaderCodexTurn != "" {
		parts = append(parts, "x-codex-turn-state")
	}
	chk.Detail = fmt.Sprintf("SSE 协议完整（%s）", strings.Join(parts, "，"))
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
	if err != nil || res.Status != http.StatusOK || (res.HasFailed && !res.HasCompleted && !res.HasIncomplete) || isEmptyOrKeepaliveOnly200(res) {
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

// runInputStrictness verifies structural rejection of an invalid input content
// part type. Both api.openai.com/v1/responses and chatgpt.com/backend-api/codex
// (including sub2api Codex OAuth transforms) forward unknown part types and
// strictly reject them with HTTP 400/422 or an SSE validation error event.
func runInputStrictness(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, bool, bool) {
	chk := Check{
		Name:  "input_strictness",
		Title: "输入结构校验",
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":        model,
		"instructions": "Reply with OK only.",
		"input": []map[string]any{{
			"type": "message",
			"role": "user",
			"content": []map[string]any{{
				"type": "invalid_part_probe",
				"text": "hi",
			}},
		}},
		"store":  false,
		"stream": true,
	}, timeout)
	return evalStructuralRejection(chk, res, err, "非法 input content part (type=invalid_part_probe)")
}

// runProtocolStrictness verifies structural rejection of invalid Responses
// protocol enum values (text.format.type + include) that survive both 1P API
// Key and Codex OAuth relay transforms untouched.
func runProtocolStrictness(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, bool, bool) {
	chk := Check{
		Name:  "protocol_strictness",
		Title: "协议枚举校验",
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":        model,
		"instructions": "Reply with OK only.",
		"input":        messageInput("hi"),
		"text": map[string]any{
			"format": map[string]any{
				"type": "invalid_format_probe",
			},
		},
		"include": []string{"invalid_include_probe"},
		"store":   false,
		"stream":  true,
	}, timeout)
	return evalStructuralRejection(chk, res, err, "非法协议枚举 (text.format.type / include)")
}

func evalStructuralRejection(chk Check, res responsesResult, err error, probeLabel string) (Check, bool, bool) {
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = gateway.FriendlyError(0, err.Error(), 1)
		return chk, false, false
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游不可用、鉴权受限或不支持端点，标不定", res.Status)
		return chk, false, false
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = true
		detail := formatHTTPErrDetail(res)
		if detail != "" {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝%s（%s）", res.Status, probeLabel, clipRedact(detail, 100))
		} else {
			chk.Detail = fmt.Sprintf("HTTP %d 严格拒绝%s", res.Status, probeLabel)
		}
		return chk, false, false
	}
	if res.Status == http.StatusOK {
		if res.HasFailed && !res.HasCompleted && !res.HasIncomplete {
			if isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
				chk.Skipped = true
				if res.IsSSE {
					chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
				} else {
					chk.Detail = fmt.Sprintf("HTTP 200 上游波动/限流（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
				}
				return chk, false, false
			}
			if isAuthStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
				chk.Skipped = true
				chk.Detail = fmt.Sprintf("上游鉴权/风控受限（%s），标不定", clipRedact(formatStreamErrDetail(res), 90))
				return chk, false, false
			}
			// Non-transient SSE/JSON error or response.failed is a valid upstream rejection, not soft-landing.
			chk.Pass = true
			if res.IsSSE {
				chk.Detail = fmt.Sprintf("SSE 流式错误事件严格拒绝%s（%s）", probeLabel, clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 100))
			} else {
				chk.Detail = fmt.Sprintf("HTTP 200 错误响应严格拒绝%s（%s）", probeLabel, clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 100))
			}
			return chk, false, false
		}
		if res.SSEErr != "" && !res.HasCompleted && !res.HasIncomplete {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("SSE 流解析中断（%s），标不定", clipRedact(res.SSEErr, 90))
			return chk, false, false
		}
		if isEmptyOrKeepaliveOnly200(res) {
			chk.Skipped = true
			chk.Detail = "HTTP 200 空流或仅心跳中断（未返回响应事件或正文），标不定"
			return chk, false, false
		}
		explicit := hasExplicitSoftlandMarker(res.Body)
		chk.Pass = false
		if explicit {
			chk.Detail = fmt.Sprintf("%s返回 HTTP 200 软着陆伪装标记（badreq）", probeLabel)
		} else {
			chk.Detail = fmt.Sprintf("%s返回 HTTP 200 静默放行，未校验协议结构", probeLabel)
		}
		return chk, true, explicit
	}
	chk.Pass = false
	chk.Detail = fmt.Sprintf("%s返回异常状态 HTTP %d：%s", probeLabel, res.Status, clipRedact(formatHTTPErrDetail(res), 100))
	return chk, false, false
}

// runParamPassthrough probes out-of-range sampling parameters (temperature=99,
// top_p=5) purely as a Soft mode classifier:
//   - HTTP 400/422 (or SSE validation rejection): 1P API direct passthrough
//   - HTTP 200: Codex OAuth / reasoning gateway legitimately stripped sampling params
//
// This check is always Soft=true and NEVER triggers SoftlandDetected or score loss.
func runParamPassthrough(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, paramPassthroughState) {
	chk := Check{
		Name:  "param_passthrough",
		Title: "采样参数透传",
		Soft:  true,
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":        model,
		"instructions": "Reply with OK only.",
		"input":        messageInput("hi"),
		"temperature":  99,
		"top_p":        5,
		"store":        false,
		"stream":       true,
	}, timeout)
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = gateway.FriendlyError(0, err.Error(), 1)
		return chk, paramUnknown
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游不可用或受限，跳过采样参数透传检查", res.Status)
		return chk, paramUnknown
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = true
		if detail := formatHTTPErrDetail(res); detail != "" {
			chk.Detail = fmt.Sprintf("HTTP %d 原样透传并拒收越界采样参数（1P API 直连特征：%s）", res.Status, clipRedact(detail, 90))
		} else {
			chk.Detail = fmt.Sprintf("HTTP %d 原样透传并拒收越界采样参数（1P API 直连特征）", res.Status)
		}
		return chk, paramRejected
	}
	if res.Status == http.StatusOK {
		if res.HasFailed && !res.HasCompleted && !res.HasIncomplete {
			if isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) ||
				isAuthStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
				chk.Skipped = true
				if res.IsSSE {
					chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），跳过采样参数透传检查", clipRedact(formatStreamErrDetail(res), 90))
				} else {
					chk.Detail = fmt.Sprintf("HTTP 200 上游波动/限流（%s），跳过采样参数透传检查", clipRedact(formatStreamErrDetail(res), 90))
				}
				return chk, paramUnknown
			}
			chk.Pass = true
			if res.IsSSE {
				chk.Detail = fmt.Sprintf("SSE 错误事件拒收越界采样参数（1P API 直连特征：%s）", clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 90))
			} else {
				chk.Detail = fmt.Sprintf("HTTP 200 错误响应拒收越界采样参数（1P API 直连特征：%s）", clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 90))
			}
			return chk, paramRejected
		}
		if res.SSEErr != "" && !res.HasCompleted && !res.HasIncomplete {
			chk.Skipped = true
			chk.Detail = fmt.Sprintf("SSE 流解析中断（%s），跳过采样参数透传检查", clipRedact(res.SSEErr, 90))
			return chk, paramUnknown
		}
		if isEmptyOrKeepaliveOnly200(res) {
			chk.Skipped = true
			chk.Detail = "HTTP 200 空流或仅心跳中断，跳过采样参数透传检查"
			return chk, paramUnknown
		}
		chk.Pass = false
		chk.Detail = "越界采样参数（temperature=99, top_p=5）已被网关剥离并返回 HTTP 200（常见于 Codex OAuth / 推理模型适配，参考项不扣分）"
		return chk, paramStripped
	}
	chk.Skipped = true
	chk.Detail = fmt.Sprintf("采样参数探针返回异常状态 HTTP %d，跳过", res.Status)
	return chk, paramUnknown
}

func runEncryptedReasoning(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) Check {
	chk := Check{
		Name:  "encrypted_reasoning",
		Title: "加密推理块支持",
		Soft:  true,
	}
	res, err := postResponsesBounded(ctx, c, sem, map[string]any{
		"model":        model,
		"instructions": "Solve carefully and reply with only the final integer.",
		"input":        messageInput(encryptedReasoningPrompt),
		"store":        false,
		"include":      []string{"reasoning.encrypted_content"},
		"reasoning":    map[string]any{"effort": "medium"},
		"stream":       true,
	}, timeout)
	chk.Status = res.Status
	if err != nil {
		chk.Skipped = true
		chk.Detail = gateway.FriendlyError(0, err.Error(), 1)
		return chk
	}
	if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("HTTP %d，上游暂不可用或受限，跳过加密推理块检查", res.Status)
		return chk
	}
	if res.Status == http.StatusBadRequest || res.Status == http.StatusUnprocessableEntity {
		chk.Pass = false
		chk.Detail = fmt.Sprintf("HTTP %d 未启用 reasoning.encrypted_content 透传（佐证项）：%s", res.Status, clipRedact(formatHTTPErrDetail(res), 100))
		return chk
	}
	if res.Status != http.StatusOK {
		chk.Pass = false
		chk.Detail = fmt.Sprintf("加密推理块探针返回 HTTP %d（佐证项）", res.Status)
		return chk
	}
	if res.HasFailed && !res.HasCompleted && !res.HasIncomplete &&
		(isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) ||
			isAuthStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg)) {
		chk.Skipped = true
		if res.IsSSE {
			chk.Detail = fmt.Sprintf("SSE 流式上游波动/限流（%s），跳过加密推理块检查", clipRedact(formatStreamErrDetail(res), 90))
		} else {
			chk.Detail = fmt.Sprintf("HTTP 200 上游波动/限流（%s），跳过加密推理块检查", clipRedact(formatStreamErrDetail(res), 90))
		}
		return chk
	}
	if res.SSEErr != "" && !res.HasEncryptedContent && !res.HasReasoningItem && res.ReasoningTokens == 0 {
		chk.Skipped = true
		chk.Detail = fmt.Sprintf("SSE 流解析中断（%s），跳过加密推理块检查", clipRedact(res.SSEErr, 90))
		return chk
	}
	if isEmptyOrKeepaliveOnly200(res) {
		chk.Skipped = true
		chk.Detail = "HTTP 200 空流或仅心跳中断，跳过加密推理块检查"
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
	if res.HasReasoningItem || res.ItemIDPrefixes["rs_"] {
		chk.Pass = true
		chk.Detail = "返回原生 reasoning 推理块（rs_，未回显 encrypted_content）"
		return chk
	}
	chk.Pass = false
	chk.Detail = "未返回 reasoning.encrypted_content、reasoning 块且 reasoning_tokens=0（佐证项，不影响主判定）"
	return chk
}

func randomPuzzleIndex(exclude int) int {
	n := len(effortScalingPuzzles)
	if n <= 1 {
		return 0
	}
	var b [1]byte
	if _, err := rand.Read(b[:]); err == nil {
		idx := int(b[0]) % n
		if idx == exclude {
			idx = (idx + 1) % n
		}
		return idx
	}
	idx := 0
	if idx == exclude {
		idx = 1
	}
	return idx
}

func effortRank(e string) int {
	switch strings.ToLower(strings.TrimSpace(e)) {
	case "none":
		return 0
	case "minimal":
		return 1
	case "low":
		return 2
	case "medium":
		return 3
	case "high":
		return 4
	case "xhigh", "max":
		return 5
	default:
		return -1
	}
}

func isEffortUnsupportedErr(status int, body []byte, errText string) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body) + " " + errText)
	hasEffort := strings.Contains(lower, "reasoning") || strings.Contains(lower, "effort")
	hasUnsup := strings.Contains(lower, "unsupported") || strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "does not support") || strings.Contains(lower, "unknown parameter") ||
		strings.Contains(lower, "not allowed")
	return hasEffort && hasUnsup
}

func normalizeEffortText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

type effortEvalOutcome struct {
	state         string // "pass" | "skip" | "fail_hard" | "fail_flat"
	detail        string
	clamped       bool
	identicalFlat bool
	status        int
}

func evalEffortPair(lowRes responsesResult, lowErr error, highRes responsesResult, highErr error) effortEvalOutcome {
	checkSkip := func(res responsesResult, err error, label string) (bool, effortEvalOutcome) {
		if err != nil {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: gateway.FriendlyError(0, err.Error(), 1)}
		}
		if shouldSkipStrictProbe(res.Status, res.Body, res.Err) {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("HTTP %d，上游不可用或限流，跳过推理档位实效检查", res.Status)}
		}
		if isEffortUnsupportedErr(res.Status, res.Body, res.Err) {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: "该型号或端点不支持 reasoning.effort 参数，跳过"}
		}
		if res.Status != http.StatusOK {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("%s 档返回 HTTP %d，跳过推理档位实效检查", label, res.Status)}
		}
		if res.HasFailed && !res.HasCompleted && !res.HasIncomplete {
			if isTransientStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) ||
				isAuthStreamError(res.StreamErrType, res.StreamErrCode, res.StreamErrMsg) {
				if res.IsSSE {
					return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("SSE 流式上游波动/限流（%s），跳过推理档位实效检查", clipRedact(formatStreamErrDetail(res), 90))}
				}
				return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("HTTP 200 上游波动/限流（%s），跳过推理档位实效检查", clipRedact(formatStreamErrDetail(res), 90))}
			}
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("SSE 返回失败事件（%s），跳过推理档位实效检查", clipRedact(firstNonEmpty(formatStreamErrDetail(res), "error"), 90))}
		}
		if res.SSEErr != "" && !res.HasCompleted && !res.HasIncomplete {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: fmt.Sprintf("SSE 流解析中断（%s），跳过推理档位实效检查", clipRedact(res.SSEErr, 90))}
		}
		if !res.HasOutputTokens || res.OutputTokens <= 0 {
			return true, effortEvalOutcome{state: "skip", status: res.Status, detail: "缺少有效 output_tokens 计费信息，跳过推理档位实效检查"}
		}
		return false, effortEvalOutcome{}
	}
	if skipped, out := checkSkip(lowRes, lowErr, "low"); skipped {
		return out
	}
	if skipped, out := checkSkip(highRes, highErr, "high"); skipped {
		return out
	}

	lowEff := strings.ToLower(strings.TrimSpace(lowRes.ReasoningEffort))
	highEff := strings.ToLower(strings.TrimSpace(highRes.ReasoningEffort))

	// Proof 1 (Zero-FP wire echo): requested effort=high, upstream explicitly echoed a lower tier.
	if highEff != "" && effortRank(highEff) >= 0 && effortRank(highEff) < effortRank("high") {
		return effortEvalOutcome{
			state:   "fail_hard",
			clamped: true,
			status:  highRes.Status,
			detail:  fmt.Sprintf("请求 reasoning.effort=high 却被上游静默降档回显为 %s（low=%d / high=%d 推理 token），实锤锁低档降智", highEff, lowRes.ReasoningTokens, highRes.ReasoningTokens),
		}
	}
	// Premium relay forcing both low and high to >=high is NOT a downgrade; skip honestly.
	if lowEff != "" && highEff != "" && effortRank(lowEff) >= effortRank("high") && effortRank(highEff) >= effortRank("high") {
		return effortEvalOutcome{
			state:  "skip",
			status: highRes.Status,
			detail: fmt.Sprintf("上游将高低档统一按高档 %s 执行（low=%d / high=%d 推理 token），未发现降档", highEff, lowRes.ReasoningTokens, highRes.ReasoningTokens),
		}
	}

	// Proof 2 (Zero-FP reasoning stripping): effort=high on a 5-variable CSP produced zero reasoning tokens & no reasoning block.
	// If the proxy omitted output_tokens_details altogether (HasReasoningTokens=false), only flag when output_tokens itself is tiny (<=200),
	// so honest proxies that strip telemetry while genuinely scaling output_tokens are never false-flagged.
	if !highRes.HasIncomplete && !highRes.HasEncryptedContent && !highRes.HasReasoningItem &&
		((highRes.HasReasoningTokens && highRes.ReasoningTokens == 0) || (!highRes.HasReasoningTokens && highRes.OutputTokens <= 200)) {
		return effortEvalOutcome{
			state:   "fail_hard",
			clamped: true,
			status:  highRes.Status,
			detail:  "reasoning.effort=high 未产生任何推理消耗（reasoning_tokens=0 且无推理块），疑似剥离思考降智",
		}
	}

	// Budget saturation on low leaves no room for high to expand; skip honestly.
	if lowRes.HasIncomplete && strings.EqualFold(lowRes.IncompleteReason, "max_output_tokens") {
		return effortEvalOutcome{
			state:  "skip",
			status: highRes.Status,
			detail: fmt.Sprintf("low 档已触及输出上限截断（low=%d / high=%d），无扩张空间按不定处理", lowRes.OutputTokens, highRes.OutputTokens),
		}
	}

	// Proof 3a (Zero-FP wire-level cache replay): identical non-empty response ID
	// with identical text, token usage, and encrypted reasoning length across two
	// separate requests cannot occur on genuine upstream calls.
	lowTxt := normalizeEffortText(lowRes.OutputText)
	highTxt := normalizeEffortText(highRes.OutputText)
	if lowRes.RespID != "" && lowRes.RespID == highRes.RespID &&
		lowTxt != "" && lowTxt == highTxt &&
		highRes.ReasoningTokens == lowRes.ReasoningTokens &&
		highRes.OutputTokens == lowRes.OutputTokens &&
		highRes.EncryptedContentLen == lowRes.EncryptedContentLen {
		return effortEvalOutcome{
			state:   "fail_hard",
			clamped: true,
			status:  highRes.Status,
			detail:  fmt.Sprintf("高低档输出完全一致且推理消耗无增长（low=%d / high=%d 推理 token），疑似锁档或缓存回放", lowRes.ReasoningTokens, highRes.ReasoningTokens),
		}
	}

	// Scaling pass checks: reasoning_tokens -> encrypted_content length -> output_tokens (when reasoning_tokens omitted) -> high saturation.
	rDelta := highRes.ReasoningTokens - lowRes.ReasoningTokens
	rScaled := (lowRes.ReasoningTokens == 0 && highRes.ReasoningTokens >= effortScaleMinReasoningDelta) ||
		(lowRes.ReasoningTokens > 0 && (rDelta >= effortScaleMinReasoningDelta || float64(highRes.ReasoningTokens)/float64(lowRes.ReasoningTokens) >= effortScaleMinRatio))
	if rScaled {
		return effortEvalOutcome{
			state:  "pass",
			status: highRes.Status,
			detail: fmt.Sprintf("reasoning_tokens low=%d → high=%d（总输出 %d→%d），effort 档位生效", lowRes.ReasoningTokens, highRes.ReasoningTokens, lowRes.OutputTokens, highRes.OutputTokens),
		}
	}

	encDelta := highRes.EncryptedContentLen - lowRes.EncryptedContentLen
	encScaled := (lowRes.EncryptedContentLen == 0 && highRes.EncryptedContentLen >= effortScaleMinEncryptedDelta) ||
		(lowRes.EncryptedContentLen > 0 && (encDelta >= effortScaleMinEncryptedDelta || float64(highRes.EncryptedContentLen)/float64(lowRes.EncryptedContentLen) >= effortScaleMinRatio))
	if encScaled {
		return effortEvalOutcome{
			state:  "pass",
			status: highRes.Status,
			detail: fmt.Sprintf("加密推理块 low=%d → high=%d 字符（总输出 %d→%d），effort 档位生效", lowRes.EncryptedContentLen, highRes.EncryptedContentLen, lowRes.OutputTokens, highRes.OutputTokens),
		}
	}

	oDelta := highRes.OutputTokens - lowRes.OutputTokens
	if lowRes.ReasoningTokens == 0 && highRes.ReasoningTokens == 0 &&
		(oDelta >= effortScaleMinOutputDelta || (lowRes.OutputTokens > 0 && float64(highRes.OutputTokens)/float64(lowRes.OutputTokens) >= effortScaleMinRatio)) {
		return effortEvalOutcome{
			state:  "pass",
			status: highRes.Status,
			detail: fmt.Sprintf("总输出 low=%d → high=%d tokens（未细拆 reasoning_tokens），effort 档位生效", lowRes.OutputTokens, highRes.OutputTokens),
		}
	}

	if highRes.HasIncomplete && strings.EqualFold(highRes.IncompleteReason, "max_output_tokens") && !lowRes.HasIncomplete && oDelta > 0 {
		return effortEvalOutcome{
			state:  "pass",
			status: highRes.Status,
			detail: fmt.Sprintf("high 档推理扩展更深并触及输出上限（总输出 %d→%d），effort 档位生效", lowRes.OutputTokens, highRes.OutputTokens),
		}
	}

	// Proof 3b (Canonical answer + flat tokens with distinct response IDs):
	// All CSP puzzles ask for a single deterministic 42-55 char summary line, so
	// honest low/high runs naturally emit identical text. Mark identicalFlat=true
	// only after all scaling checks fail, so Round 2 always confirms before
	// declaring effort_clamped.
	identicalFlat := len([]rune(lowTxt)) >= 40 && lowTxt == highTxt &&
		absInt(highRes.ReasoningTokens-lowRes.ReasoningTokens) <= 20 &&
		absInt(highRes.OutputTokens-lowRes.OutputTokens) <= 10 &&
		absInt(highRes.EncryptedContentLen-lowRes.EncryptedContentLen) <= 100

	return effortEvalOutcome{
		state:         "fail_flat",
		identicalFlat: identicalFlat,
		status:        highRes.Status,
		detail:        fmt.Sprintf("low=%d → high=%d 推理 token（总输出 %d→%d），高档未显著提升推理深度", lowRes.ReasoningTokens, highRes.ReasoningTokens, lowRes.OutputTokens, highRes.OutputTokens),
	}
}

func runEffortScaling(ctx context.Context, c gateway.Client, sem chan struct{}, model string, timeout int) (Check, bool) {
	chk := Check{
		Name:  "effort_scaling",
		Title: "推理档位实效",
	}
	askPair := func(puzzleIdx int) (responsesResult, error, responsesResult, error) {
		puzzle := effortScalingPuzzles[puzzleIdx]
		mkBody := func(level string) map[string]any {
			return map[string]any{
				"model":        model,
				"instructions": "Solve every constraint carefully in your internal reasoning, then reply with ONLY the single requested summary line.",
				"input":        messageInput(puzzle),
				"store":        false,
				"include":      []string{"reasoning.encrypted_content"},
				"reasoning":    map[string]any{"effort": level},
				"stream":       true,
			}
		}
		lowRes, lowErr := postResponsesBounded(ctx, c, sem, mkBody("low"), timeout)
		if lowErr != nil || lowRes.Status != http.StatusOK || lowRes.HasFailed {
			return lowRes, lowErr, responsesResult{}, nil
		}
		highRes, highErr := postResponsesBounded(ctx, c, sem, mkBody("high"), timeout)
		return lowRes, lowErr, highRes, highErr
	}

	idx1 := randomPuzzleIndex(-1)
	low1, lowErr1, high1, highErr1 := askPair(idx1)
	out1 := evalEffortPair(low1, lowErr1, high1, highErr1)
	chk.Status = out1.status
	switch out1.state {
	case "pass":
		chk.Pass = true
		chk.Detail = out1.detail
		return chk, false
	case "skip":
		chk.Skipped = true
		chk.Detail = out1.detail
		return chk, false
	case "fail_hard":
		chk.Pass = false
		chk.Detail = out1.detail
		return chk, out1.clamped
	}

	// Round 1 was behaviorally flat without a wire proof; confirm on a 2nd independent
	// puzzle so single-run stochastic variance on genuine 1P models never false-fails.
	idx2 := randomPuzzleIndex(idx1)
	low2, lowErr2, high2, highErr2 := askPair(idx2)
	out2 := evalEffortPair(low2, lowErr2, high2, highErr2)
	if out2.status != 0 {
		chk.Status = out2.status
	}
	switch out2.state {
	case "pass":
		chk.Pass = true
		chk.Detail = out2.detail
		return chk, false
	case "skip":
		chk.Skipped = true
		chk.Detail = out2.detail
		return chk, false
	case "fail_hard":
		chk.Pass = false
		chk.Detail = out2.detail
		return chk, out2.clamped
	default:
		chk.Pass = false
		clamped := (out1.identicalFlat && out2.identicalFlat) ||
			(high1.HasReasoningTokens && high1.ReasoningTokens <= 150 && high2.HasReasoningTokens && high2.ReasoningTokens <= 150) ||
			(!high1.HasReasoningTokens && !high2.HasReasoningTokens && high1.OutputTokens <= 200 && high2.OutputTokens <= 200)
		chk.Detail = fmt.Sprintf("双题实测 low→high 推理消耗均未增长（题1 %d→%d / 题2 %d→%d 推理 token），疑似锁低档或忽略 reasoning.effort 降智", low1.ReasoningTokens, high1.ReasoningTokens, low2.ReasoningTokens, high2.ReasoningTokens)
		return chk, clamped
	}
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
	if stream, _ := body["stream"].(bool); stream {
		req.Header.Set("Accept", "text/event-stream")
	}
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

	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	out.Status = resp.StatusCode
	out.ContentType = resp.Header.Get("Content-Type")
	captureResponseHeaders(resp.Header, &out)
	if len(payload) > maxResponseBodyBytes {
		payload = payload[:maxResponseBodyBytes]
		out.SSEErr = "response stream exceeded 4MiB limit"
	}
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
		extractErrorInfo(payload, out.Status, &out)
		return out, nil
	}

	if looksLikeSSE(out.ContentType, payload) {
		out.IsSSE = true
		if sseErr := parseResponsesSSE(payload, &out); sseErr != nil && out.SSEErr == "" {
			out.SSEErr = sseErr.Error()
		}
	} else {
		parseResponsesJSON(payload, &out)
	}
	return out, nil
}

func captureResponseHeaders(h http.Header, out *responsesResult) {
	if h == nil {
		return
	}
	out.HeaderRequestID = firstNonEmpty(
		h.Get("x-request-id"),
		h.Get("x-oai-request-id"),
		h.Get("x-openai-request-id"),
		h.Get("request-id"),
	)
	out.HeaderProcessingMs = strings.TrimSpace(h.Get("openai-processing-ms"))
	out.HeaderOpenAIVersion = strings.TrimSpace(h.Get("openai-version"))
	out.HeaderOpenAIModel = strings.TrimSpace(h.Get("openai-model"))
	out.HeaderReasoningInc = strings.TrimSpace(h.Get("x-reasoning-included"))
	out.HeaderCodexTurn = strings.TrimSpace(h.Get("x-codex-turn-state"))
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
	reqID := newUUIDv4("req:" + c.BaseURL + ":" + sid)
	req.Header.Set("User-Agent", gateway.DefaultCodexUA)
	req.Header.Set("originator", gateway.DefaultCodexOriginator)
	req.Header.Set("version", gateway.DefaultCodexCLIVersion)
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("X-Codex-Window-ID", sid)
	req.Header.Set("session_id", sid)
	req.Header.Set("session-id", sid)
	req.Header.Set("thread-id", sid)
	req.Header.Set("x-client-request-id", reqID)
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

func newUUIDv4(fallbackSeed string) string {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		sum := sha256.Sum256([]byte(fallbackSeed))
		copy(u[:], sum[:16])
	}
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

type wireOutputContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type wireOutputItem struct {
	ID               string              `json:"id"`
	Type             string              `json:"type"`
	EncryptedContent string              `json:"encrypted_content"`
	Content          []wireOutputContent `json:"content"`
}

type wireErrorObj struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Param   string `json:"param"`
	Message string `json:"message"`
}

type wireResponseObj struct {
	ID          string `json:"id"`
	Object      string `json:"object"`
	Model       string `json:"model"`
	Status      string `json:"status"`
	ServiceTier string `json:"service_tier"`
	Reasoning   *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []wireOutputItem `json:"output"`
	Usage  *struct {
		InputTokens        *int `json:"input_tokens"`
		OutputTokens       *int `json:"output_tokens"`
		InputTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputTokensDetails *struct {
			ReasoningTokens *int `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Error *wireErrorObj `json:"error"`
}

type wireSSEEvent struct {
	Type           string           `json:"type"`
	SequenceNumber *int             `json:"sequence_number"`
	Delta          string           `json:"delta"`
	Response       *wireResponseObj `json:"response"`
	Item           *wireOutputItem  `json:"item"`
	Error          *wireErrorObj    `json:"error"`
	// Flat ResponseErrorEvent fields emitted on `event: error` in OpenAI Responses SSE.
	Code    string `json:"code"`
	Param   string `json:"param"`
	Message string `json:"message"`
}

func parseResponsesSSE(payload []byte, out *responsesResult) error {
	payload = bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf})
	scanner := bufio.NewScanner(bytes.NewReader(payload))
	maxLine := sseMaxLineBytes
	if maxLine <= 0 {
		maxLine = maxSSEScanLineBytes
	}
	initBuf := 64 * 1024
	if initBuf > maxLine {
		initBuf = maxLine
	}
	scanner.Buffer(make([]byte, 0, initBuf), maxLine)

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
		anyParsed := false
		for _, single := range linesCopy {
			single = strings.TrimSpace(single)
			if single == "" || single == "[DONE]" {
				continue
			}
			if applySSEJSON([]byte(single), evName, out) {
				anyParsed = true
			} else {
				out.HasNonKeepaliveSSEData = true
			}
		}
		if !anyParsed && joined != "" && joined != "[DONE]" {
			out.HasNonKeepaliveSSEData = true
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
	if err := scanner.Err(); err != nil {
		flush()
		return err
	}
	flush()
	return nil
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
	if ev.SequenceNumber != nil {
		seq := *ev.SequenceNumber
		if !out.hasLastSeq {
			out.hasLastSeq = true
			out.lastSeq = seq
			out.SeqMonotonic = seq >= 0
		} else {
			if seq < out.lastSeq {
				out.SeqMonotonic = false
			}
			out.lastSeq = seq
		}
		out.SeqSeen++
	}
	failedEvent := false
	switch evType {
	case "response.created":
		out.HasCreated = true
	case "response.in_progress":
		out.HasInProgress = true
	case "response.output_item.added":
		out.HasOutputItemAdded = true
	case "response.output_item.done":
		out.HasOutputItemDone = true
	case "response.output_text.delta":
		out.HasOutputTextDelta = true
		if ev.Delta != "" && len(out.OutputText) < 8192 {
			out.OutputText += ev.Delta
		}
	case "response.completed":
		out.HasCompleted = true
	case "response.incomplete":
		out.HasIncomplete = true
	case "response.failed", "error":
		out.HasFailed = true
		failedEvent = true
	}
	if evType == "error" {
		if ev.Code != "" {
			out.StreamErrCode = ev.Code
		}
		if ev.Param != "" {
			out.StreamErrParam = ev.Param
		}
		if ev.Message != "" {
			out.StreamErrMsg = ev.Message
		}
	}
	if hasWireErrorObj(ev.Error) {
		out.HasFailed = true
		failedEvent = true
		applyStreamError(ev.Error, out)
	}
	if !failedEvent && ev.Response == nil && ev.Item == nil && !strings.HasPrefix(evType, "response.") {
		lowerType := strings.ToLower(evType)
		if strings.HasSuffix(lowerType, "_error") || (strings.TrimSpace(ev.Code) != "" && strings.TrimSpace(ev.Message) != "" && isErrorLikeCode(ev.Code, ev.Message)) {
			out.HasFailed = true
			failedEvent = true
			if evType != "" {
				out.StreamErrType = evType
			}
			if ev.Code != "" {
				out.StreamErrCode = ev.Code
			}
			if ev.Param != "" {
				out.StreamErrParam = ev.Param
			}
			if ev.Message != "" {
				out.StreamErrMsg = ev.Message
			}
		}
	}
	if ev.Item != nil {
		authoritativeEnc := evType == "response.output_item.done"
		recordOutputItem(*ev.Item, authoritativeEnc, out)
	}
	if ev.Response != nil {
		applyResponseObject(ev.Response, out)
	}
	if !failedEvent && !out.HasFailed && !isKeepaliveSSEFrame(raw, eventName, ev) {
		out.HasNonKeepaliveSSEData = true
	}
	return true
}

func hasWireErrorObj(e *wireErrorObj) bool {
	if e == nil {
		return false
	}
	return strings.TrimSpace(e.Type) != "" ||
		strings.TrimSpace(e.Code) != "" ||
		strings.TrimSpace(e.Param) != "" ||
		strings.TrimSpace(e.Message) != ""
}

func isErrorLikeCode(code, msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(code))
	switch lower {
	case "", "ok", "success", "0", "200":
		return false
	}
	if isTransientStreamError("", code, msg) || isAuthStreamError("", code, msg) {
		return true
	}
	for _, kw := range []string{
		"err", "fail", "invalid", "limit", "denied", "unauth", "forbid",
		"busy", "timeout", "overload", "quota", "unsup", "bad", "reject",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isKeepaliveSSEFrame(raw []byte, eventName string, ev wireSSEEvent) bool {
	if ev.Response != nil || ev.Item != nil || hasWireErrorObj(ev.Error) || ev.Delta != "" || ev.Message != "" || ev.Code != "" {
		return false
	}
	evType := strings.ToLower(strings.TrimSpace(firstNonEmpty(ev.Type, eventName)))
	switch evType {
	case "ping", "keepalive", "keep-alive", "heartbeat", "response.relay_ready", "codex.client.keepalive":
		return true
	case "":
		return bytes.Equal(bytes.TrimSpace(raw), []byte("{}"))
	default:
		return false
	}
}

// isEmptyOrKeepaliveOnly200 reports an HTTP 200 response that carried neither
// an error nor any response payload/event (e.g. a 0-byte body or an SSE stream
// closed after emitting only keepalive comments/ping frames under concurrency
// backpressure). Such aborted streams must be skipped rather than convicted as
// soft-landing.
func isEmptyOrKeepaliveOnly200(res responsesResult) bool {
	if res.Status != http.StatusOK || res.HasFailed || hasExplicitSoftlandMarker(res.Body) {
		return false
	}
	if len(bytes.TrimSpace(res.Body)) == 0 {
		return true
	}
	if !res.IsSSE {
		return false
	}
	return !res.HasNonKeepaliveSSEData &&
		!res.HasCreated &&
		!res.HasInProgress &&
		!res.HasOutputItemAdded &&
		!res.HasOutputItemDone &&
		!res.HasOutputTextDelta &&
		!res.HasCompleted &&
		!res.HasIncomplete &&
		res.RespID == "" &&
		res.OutputText == "" &&
		!res.HasInputTokens &&
		!res.HasOutputTokens
}

func parseResponsesJSON(payload []byte, out *responsesResult) {
	var resp wireResponseObj
	if json.Unmarshal(payload, &resp) == nil {
		applyResponseObject(&resp, out)
	}
	if out.HasFailed || out.HasCompleted || out.HasIncomplete || out.RespID != "" || out.RespObject != "" || len(resp.Output) > 0 || resp.Usage != nil {
		return
	}
	var flat struct {
		Error   json.RawMessage `json:"error"`
		Type    string          `json:"type"`
		Code    string          `json:"code"`
		Param   string          `json:"param"`
		Message string          `json:"message"`
		Detail  string          `json:"detail"`
	}
	if json.Unmarshal(payload, &flat) != nil {
		return
	}
	if rawErr := bytes.TrimSpace(flat.Error); len(rawErr) > 0 && !bytes.Equal(rawErr, []byte("null")) {
		var errObj wireErrorObj
		if json.Unmarshal(rawErr, &errObj) == nil && hasWireErrorObj(&errObj) {
			out.HasFailed = true
			applyStreamError(&errObj, out)
			return
		}
		var errStr string
		if json.Unmarshal(rawErr, &errStr) == nil && strings.TrimSpace(errStr) != "" {
			out.HasFailed = true
			out.StreamErrMsg = strings.TrimSpace(errStr)
			return
		}
	}
	evType := strings.TrimSpace(flat.Type)
	lowerType := strings.ToLower(evType)
	msg := firstNonEmpty(flat.Message, flat.Detail)
	if lowerType == "error" || strings.HasSuffix(lowerType, "_error") || (strings.TrimSpace(flat.Code) != "" && msg != "" && isErrorLikeCode(flat.Code, msg)) {
		out.HasFailed = true
		if evType != "" {
			out.StreamErrType = evType
		}
		if flat.Code != "" {
			out.StreamErrCode = strings.TrimSpace(flat.Code)
		}
		if flat.Param != "" {
			out.StreamErrParam = strings.TrimSpace(flat.Param)
		}
		if msg != "" {
			out.StreamErrMsg = msg
		}
	}
}

func applyResponseObject(resp *wireResponseObj, out *responsesResult) {
	if resp.ID != "" {
		out.RespID = resp.ID
	}
	if resp.Object != "" {
		out.RespObject = resp.Object
	}
	if resp.Model != "" {
		out.RespModel = resp.Model
	}
	if resp.ServiceTier != "" {
		out.ServiceTier = resp.ServiceTier
	}
	if resp.Reasoning != nil && strings.TrimSpace(resp.Reasoning.Effort) != "" {
		out.ReasoningEffort = strings.TrimSpace(resp.Reasoning.Effort)
	}
	if resp.IncompleteDetails != nil && strings.TrimSpace(resp.IncompleteDetails.Reason) != "" {
		out.IncompleteReason = strings.TrimSpace(resp.IncompleteDetails.Reason)
	}
	status := strings.ToLower(strings.TrimSpace(resp.Status))
	if !out.IsSSE {
		switch status {
		case "completed":
			out.HasCompleted = true
		case "incomplete":
			out.HasIncomplete = true
		}
	}
	if status == "failed" {
		out.HasFailed = true
	}
	if hasWireErrorObj(resp.Error) {
		applyStreamError(resp.Error, out)
		if status != "completed" && status != "incomplete" {
			out.HasFailed = true
		}
	}
	for _, item := range resp.Output {
		recordOutputItem(item, true, out)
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
		if resp.Usage.OutputTokensDetails != nil && resp.Usage.OutputTokensDetails.ReasoningTokens != nil {
			out.HasReasoningTokens = true
			if *resp.Usage.OutputTokensDetails.ReasoningTokens >= 0 {
				out.ReasoningTokens = *resp.Usage.OutputTokensDetails.ReasoningTokens
			}
		}
	}
}

func applyStreamError(e *wireErrorObj, out *responsesResult) {
	if e == nil {
		return
	}
	if e.Type != "" {
		out.StreamErrType = e.Type
	}
	if e.Code != "" {
		out.StreamErrCode = e.Code
	}
	if e.Param != "" {
		out.StreamErrParam = e.Param
	}
	if e.Message != "" {
		out.StreamErrMsg = e.Message
	}
}

func recordOutputItem(item wireOutputItem, authoritativeEnc bool, out *responsesResult) {
	id := strings.TrimSpace(item.ID)
	for _, prefix := range []string{"rs_", "msg_", "fc_"} {
		if strings.HasPrefix(id, prefix) {
			if out.ItemIDPrefixes == nil {
				out.ItemIDPrefixes = make(map[string]bool)
			}
			out.ItemIDPrefixes[prefix] = true
			break
		}
	}
	if item.Type == "reasoning" {
		out.HasReasoningItem = true
		if enc := strings.TrimSpace(item.EncryptedContent); enc != "" {
			out.HasEncryptedContent = true
			if authoritativeEnc || len(enc) > out.EncryptedContentLen {
				out.EncryptedContentLen = len(enc)
			}
		}
	}
	if authoritativeEnc && out.OutputText == "" && len(item.Content) > 0 {
		var sb strings.Builder
		for _, c := range item.Content {
			if c.Text != "" && sb.Len() < 8192 {
				sb.WriteString(c.Text)
			}
		}
		if sb.Len() > 0 {
			out.OutputText = sb.String()
		}
	}
}

func formatItemPrefixes(m map[string]bool) string {
	if len(m) == 0 {
		return ""
	}
	var out []string
	for _, p := range []string{"rs_", "msg_", "fc_"} {
		if m[p] {
			out = append(out, p)
		}
	}
	return strings.Join(out, "/")
}

func extractErrorInfo(payload []byte, status int, out *responsesResult) {
	var parsed struct {
		Error   *wireErrorObj `json:"error"`
		Type    string        `json:"type"`
		Code    string        `json:"code"`
		Param   string        `json:"param"`
		Message string        `json:"message"`
		Detail  string        `json:"detail"`
	}
	if json.Unmarshal(payload, &parsed) == nil {
		if parsed.Error != nil {
			out.ErrType = strings.TrimSpace(parsed.Error.Type)
			out.ErrCode = strings.TrimSpace(parsed.Error.Code)
			out.ErrParam = strings.TrimSpace(parsed.Error.Param)
			if msg := strings.TrimSpace(parsed.Error.Message); msg != "" {
				out.Err = msg
				return
			}
		}
		if out.ErrType == "" {
			out.ErrType = strings.TrimSpace(parsed.Type)
		}
		if out.ErrCode == "" {
			out.ErrCode = strings.TrimSpace(parsed.Code)
		}
		if out.ErrParam == "" {
			out.ErrParam = strings.TrimSpace(parsed.Param)
		}
		if msg := strings.TrimSpace(parsed.Message); msg != "" {
			out.Err = msg
			return
		}
		if msg := strings.TrimSpace(parsed.Detail); msg != "" {
			out.Err = msg
			return
		}
	}
	raw := strings.TrimSpace(string(payload))
	if raw != "" && !strings.HasPrefix(strings.ToLower(raw), "<!doctype") && !strings.HasPrefix(strings.ToLower(raw), "<html") {
		out.Err = clip(raw, 200)
		return
	}
	out.Err = fmt.Sprintf("HTTP %d", status)
}

func formatHTTPErrDetail(res responsesResult) string {
	var meta []string
	if res.ErrCode != "" {
		meta = append(meta, res.ErrCode)
	} else if res.ErrType != "" {
		meta = append(meta, res.ErrType)
	}
	if res.ErrParam != "" {
		meta = append(meta, "param="+res.ErrParam)
	}
	msg := strings.TrimSpace(res.Err)
	if len(meta) == 0 {
		return msg
	}
	if msg == "" {
		return strings.Join(meta, ", ")
	}
	return fmt.Sprintf("%s: %s", strings.Join(meta, ", "), msg)
}

func formatStreamErrDetail(res responsesResult) string {
	var meta []string
	if res.StreamErrCode != "" {
		meta = append(meta, res.StreamErrCode)
	} else if res.StreamErrType != "" {
		meta = append(meta, res.StreamErrType)
	}
	if res.StreamErrParam != "" {
		meta = append(meta, "param="+res.StreamErrParam)
	}
	msg := strings.TrimSpace(res.StreamErrMsg)
	if len(meta) == 0 {
		return msg
	}
	if msg == "" {
		return strings.Join(meta, ", ")
	}
	return fmt.Sprintf("%s: %s", strings.Join(meta, ", "), msg)
}

func hasExplicitSoftlandMarker(body []byte) bool {
	s := string(body)
	return strings.Contains(s, "_bad_request_softland") || strings.Contains(s, `"badreq-`)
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
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, 470:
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
		"no available account", "no available channel", "no available upstream",
		"no available provider", "no available node",
		"限流", "并发", "请求过于频繁", "配额", "无可用账号", "无可用渠道", "暂无可用",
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
		"server_error", "internal_error", "service_unavailable", "service unavailable",
		"temporarily unavailable", "upstream_unavailable",
		"upstream_http_429", "upstream_http_500", "upstream_http_502", "upstream_http_503", "upstream_http_504",
		"bad gateway", "gateway timeout", "timeout",
		"capacity", "quota", "usage_limit_reached", "usage limit",
		"concurrency", "concurrent",
		"currently busy", "server is busy", "servers are busy",
		"please retry later", "try again later", "try again in a moment",
		"upstream_http2_stream_error", "http/2 stream failed",
		"upstream_stream_interrupted", "upstream_stream_read_error", "stream_interrupted",
		"response stream was interrupted", "streaming request could not be completed",
		"smart_route_stream_commit_failure",
		"no available account", "no available channel", "no available upstream",
		"no available provider", "no available node",
		"限流", "并发", "繁忙", "超时", "无可用账号", "无可用渠道", "暂无可用",
		"暂时异常", "请稍后重试", "服务暂时不可用", "响应已中断", "流式响应中途失败",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isAuthStreamError(errType, errCode, errMsg string) bool {
	lower := strings.ToLower(errType + " " + errCode + " " + errMsg)
	for _, kw := range []string{
		"upstream access forbidden", "access forbidden",
		"upstream authentication failed", "authentication_error", "authentication failed",
		"invalid_api_key", "billing_hard_limit",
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
