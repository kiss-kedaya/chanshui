package api

import (
	"github.com/kiss-kedaya/chanshui/internal/blacklist"
	"github.com/kiss-kedaya/chanshui/internal/cachecheck"
	"github.com/kiss-kedaya/chanshui/internal/cacheforce"
	"github.com/kiss-kedaya/chanshui/internal/capability"
	"github.com/kiss-kedaya/chanshui/internal/claudecheck"
	"github.com/kiss-kedaya/chanshui/internal/deepseekcheck"
	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/gptcheck"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/identity"
	"github.com/kiss-kedaya/chanshui/internal/kimicheck"

	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/inject"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"github.com/kiss-kedaya/chanshui/internal/knowledge"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
	"github.com/kiss-kedaya/chanshui/internal/stealthsession"
	"github.com/kiss-kedaya/chanshui/internal/thinking"
	"github.com/kiss-kedaya/chanshui/internal/tokeninflation"
	"github.com/kiss-kedaya/chanshui/internal/tokenizer"
	"log"
	"math"
	"math/rand"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func redact(text, key string) string {
	if key != "" {
		text = strings.ReplaceAll(text, key, "[密钥已隐藏]")
	}
	return text
}
func sanitize(v any, key string) any {
	b, e := json.Marshal(v)
	if e != nil {
		return map[string]string{"error": "结果序列化失败"}
	}
	var out any
	if e = json.Unmarshal([]byte(redact(string(b), key)), &out); e != nil {
		return map[string]string{"error": "结果脱敏失败"}
	}
	return out
}

type thinkAdapter struct {
	g       gateway.Client
	timeout int
}

type cacheForceAdapter struct {
	g gateway.Client
}

type deepseekAdapter struct {
	g gateway.Client
}

func (a deepseekAdapter) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (deepseekcheck.RawResponse, error) {
	raw, e := a.g.PostChatRaw(ctx, path, body, timeoutSeconds)
	if e != nil {
		return deepseekcheck.RawResponse{}, e
	}
	return deepseekcheck.RawResponse{
		Status:      raw.Status,
		ContentType: raw.ContentType,
		Body:        raw.Body,
		SSEData:     raw.SSEData,
		Ms:          raw.Ms,
		Err:         raw.Err,
	}, nil
}

type kimiAdapter struct {
	g gateway.Client
}

func (a kimiAdapter) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (kimicheck.RawResponse, error) {
	raw, e := a.g.PostChatRaw(ctx, path, body, timeoutSeconds)
	if e != nil {
		return kimicheck.RawResponse{}, e
	}
	return kimicheck.RawResponse{
		Status:      raw.Status,
		ContentType: raw.ContentType,
		Body:        raw.Body,
		SSEData:     raw.SSEData,
		Ms:          raw.Ms,
		Err:         raw.Err,
	}, nil
}

type tokenizerAdapter struct {
	g gateway.Client
}

func (a tokenizerAdapter) ProbeTokenizerInput(ctx context.Context, model, prompt string, timeoutSeconds int) (tokenizer.ProbeReply, error) {
	c := a.g
	c.NoRetry = true
	c.AllowAdaptation = true
	m, err := c.CallMessages(ctx, gateway.CallRequest{
		Model:                 model,
		Prompt:                prompt,
		MaxTokens:             16,
		Stream:                c.ProtocolFor(model) == "responses",
		SuppressDefaultEffort: true,
		TimeoutSeconds:        timeoutSeconds,
	})
	if err != nil {
		return tokenizer.ProbeReply{Status: m.Status, Err: err.Error()}, err
	}
	if m.Status != 200 {
		msg := m.Err
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", m.Status)
		}
		return tokenizer.ProbeReply{Status: m.Status, Err: msg}, fmt.Errorf("%s", msg)
	}
	totalIn := m.RawInputTokens
	if totalIn <= 0 || strings.EqualFold(m.Protocol, "messages") {
		totalIn = m.InputTokens + m.CacheRead + m.CacheCreation5m + m.CacheCreation1h
	}
	return tokenizer.ProbeReply{
		InputTokens: totalIn,
		HasUsage:    m.UsagePresent && totalIn > 0,
		Status:      m.Status,
		Err:         m.Err,
	}, nil
}

type identityAdapter struct {
	g gateway.Client
}

func (a identityAdapter) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (identity.RawResponse, error) {
	raw, err := a.g.PostMessagesRaw(ctx, body, beta, timeoutSeconds)
	if err != nil {
		return identity.RawResponse{}, err
	}
	return identity.RawResponse{
		Status: raw.Status,
		Body:   raw.RawBody,
		Err:    raw.Err,
	}, nil
}

func (a identityAdapter) PostChatRaw(ctx context.Context, path string, body map[string]any, timeoutSeconds int) (identity.RawResponse, error) {
	raw, err := a.g.PostChatRaw(ctx, path, body, timeoutSeconds)
	if err != nil {
		return identity.RawResponse{}, err
	}
	return identity.RawResponse{
		Status: raw.Status,
		Body:   raw.Body,
		Err:    raw.Err,
	}, nil
}

func extractCapabilityToolID(res capability.Result) string {
	switch ev := res.Evidence.(type) {
	case []gateway.ToolCall:
		if len(ev) > 0 {
			return strings.TrimSpace(ev[0].ID)
		}
	case map[string]any:
		if calls, ok := ev["calls"].([]gateway.ToolCall); ok && len(calls) > 0 {
			return strings.TrimSpace(calls[0].ID)
		}
	}
	return ""
}

func (a cacheForceAdapter) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (cacheforce.Result, error) {
	raw, e := a.g.PostMessagesRaw(ctx, body, beta, timeoutSeconds)
	if e != nil {
		return cacheforce.Result{}, e
	}
	return cacheforce.Result{Status: raw.Status, Err: raw.Err, Answer: raw.Answer, InputTokens: raw.InputTokens, CacheCreation5m: raw.CacheCreation5m, CacheCreation1h: raw.CacheCreation1h, CacheRead: raw.CacheRead}, nil
}

type deepAdapter struct {
	g       gateway.Client
	timeout int
}

func (a deepAdapter) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (claudecheck.Result, error) {
	raw, e := a.g.PostMessagesRaw(ctx, body, beta, timeoutSeconds)
	if e != nil {
		return claudecheck.Result{}, e
	}
	return claudecheck.Result{
		Status:                  raw.Status,
		Err:                     raw.Err,
		Answer:                  raw.Answer,
		StopReason:              raw.StopReason,
		Transforms:              raw.Transforms,
		HasInputTransformations: raw.HasInputTransformations,
		InputTokens:             raw.InputTokens,
		OutputTokens:            raw.OutputTokens,
		ThinkingTokens:          raw.ThinkingTokens,
		ThinkingLen:             raw.ThinkingLen,
		ThinkingText:            raw.ThinkingText,
		CacheRead:               raw.CacheRead,
		CacheCreation5m:         raw.CacheCreation5m,
		CacheCreation1h:         raw.CacheCreation1h,
		Signature:               raw.Signature,
		ToolUseCount:            raw.ToolUseCount,
		ToolUseInput:            raw.ToolUseInput,
		HasCompaction:           raw.HasCompaction,
		AppliedEdits:            raw.AppliedEdits,
		ClearedInputTokens:      raw.ClearedInputTokens,
		TextChunkLens:           raw.TextChunkLens,
		TextChunkTimesMs:        raw.TextChunkTimesMs,
	}, nil
}

func (a thinkAdapter) ProbeStrictness(ctx context.Context, model string) []thinking.StrictnessCheck {
	raw := a.g.ProbeStrictness(ctx, model, a.timeout)
	out := make([]thinking.StrictnessCheck, 0, len(raw))
	for _, check := range raw {
		out = append(out, thinking.StrictnessCheck{Name: check.Name, Title: check.Title, Status: check.Status, Pass: check.Pass, Skipped: check.Skipped, Detail: check.Detail})
	}
	return out
}

func (a thinkAdapter) CallMessages(ctx context.Context, q thinking.CallRequest) (thinking.Metrics, error) {
	req := gateway.CallRequest{
		Model: q.Model, MaxTokens: q.MaxTokens, Stream: q.Stream, Effort: q.Effort, Temperature: q.Temperature,
		StopOnInvalidSignature: q.StopOnInvalidSignature, TimeoutSeconds: a.timeout,
	}
	if strings.TrimSpace(q.System) != "" {
		req.System = []gateway.SystemBlock{{Text: q.System}}
	}
	if q.Replay != nil {
		req.PriorUser = q.Replay.PriorUser
		req.PriorThinking = q.Replay.ThinkingText
		req.PriorAnswer = q.Replay.PriorAnswer
		req.PriorSignature = q.Replay.Signature
		req.Prompt = q.Replay.FollowUp
		// Without an active thinking block the upstream can skip signature
		// validation and accept a tampered signature. Keep adaptive on replay.
		req.Thinking = &gateway.ThinkingConfig{Type: "adaptive"}
	} else {
		if len(q.Messages) == 0 {
			return thinking.Metrics{}, fmt.Errorf("thinking request has no message")
		}
		req.Prompt = q.Messages[0].Content
		req.Stream = true
		if q.Thinking != nil {
			req.Thinking = &gateway.ThinkingConfig{Type: q.Thinking.Type, Display: q.Thinking.Display}
		}
	}
	m, e := a.g.CallMessages(ctx, req)
	return thinking.Metrics{Status: m.Status, Ms: m.Ms, Err: m.Err, Answer: m.Answer, ThinkLen: m.ThinkLen, SigLen: m.SigLen, ThinkingTokens: m.ThinkingTokens, ThinkingText: m.ThinkingText, Signature: m.Signature, StopReason: m.StopReason, RefusalCategory: m.RefusalCategory}, e
}

type behaviorAdapter struct {
	g       gateway.Client
	timeout int
}

func (a behaviorAdapter) Call(ctx context.Context, model, prompt string, max int) (string, error) {
	m, e := a.g.CallMessages(ctx, gateway.CallRequest{Model: model, Prompt: prompt, MaxTokens: max, Stream: true, TimeoutSeconds: a.timeout, SuppressDefaultEffort: true})
	if e != nil {
		return "", e
	}
	if m.Err != "" {
		return "", fmt.Errorf("%s", m.Err)
	}
	return m.Answer, nil
}
func (s *Server) numeric(ctx context.Context, g gateway.Client, q Request) (any, error) {
	return s.numericCore(ctx, g, q, false)
}

type dynamicTrapRun struct {
	trap    fingerprint.DynamicTrap
	out     fingerprint.Output
	ev      map[string]any
	nums    []int
	eval    dynamicTrapEval
	ms      int64
	status  int
	usable  bool
	runaway bool
	err     string
	attr    fingerprint.Attribution
}

const uncalibratedReferenceCalibration = "inherited_candidate_weights_not_recalibrated"

func isUncalibratedLocalRef(bank *fingerprint.Bank, modelID string) bool {
	if bank == nil || modelID == "" {
		return false
	}
	ref := bank.NumericModel(modelID)
	return ref != nil && ref.ReferenceSamples > 0
}

func isUncalibratedRefMap(fp map[string]any) bool {
	if fp == nil {
		return false
	}
	ref, ok := fp["reference"].(map[string]any)
	if !ok {
		return false
	}
	cal, _ := ref["calibration"].(string)
	return cal == uncalibratedReferenceCalibration
}

func evalConfirmedTrapExposure(model, claimedFamily string, outs []fingerprint.Output, bank *fingerprint.Bank, minOutputs int) map[string]any {
	combined := fingerprint.Attribute(outs, bank)
	if combined.UsedOutputs < minOutputs {
		return nil
	}
	// Single-provider local reference baselines inherit the upstream library's
	// softmax temperature without cross-provider recalibration and explicitly
	// disclaim standalone identity proof. Never allow them — on either the
	// exposed winner side or the claimed model side — to stamp confirmed red
	// anti-cheat ("fp_dynamic_trap_mismatch") on dynamic trap draws.
	if isUncalibratedLocalRef(bank, combined.TopModel) || isUncalibratedLocalRef(bank, model) {
		return nil
	}
	if integrity.FingerprintState(model, combined.Family, combined.TopModel) != integrity.FingerprintFake {
		return nil
	}
	combCrossFamily := claimedFamily != "" &&
		integrity.FingerprintFamily(combined.Family) != "" &&
		integrity.FingerprintFamily(combined.Family) != "unknown" &&
		integrity.FingerprintFamily(combined.Family) != claimedFamily
	combClaimedFamilyProb := 0.0
	hardSwapProb := 0.0
	winningLineProb := 0.0
	for _, cand := range combined.Results {
		if (claimedFamily != "" && integrity.ModelFamily(cand.ModelID) == claimedFamily) ||
			integrity.FingerprintState(model, cand.Family, cand.ModelID) == integrity.FingerprintMatch {
			combClaimedFamilyProb += cand.Prob
		}
		if integrity.FingerprintState(model, cand.Family, cand.ModelID) == integrity.FingerprintFake {
			hardSwapProb += cand.Prob
		}
		if integrity.FingerprintState(combined.TopModel, cand.Family, cand.ModelID) != integrity.FingerprintFake {
			winningLineProb += cand.Prob
		}
	}
	nonClaimedProb := 1.0 - combClaimedFamilyProb
	if !combCrossFamily {
		nonClaimedProb = hardSwapProb
	}
	confirmedExposure := (combCrossFamily && (combined.FamilyProb >= 0.98 || (combined.FamilyProb >= 0.85 && nonClaimedProb >= 0.995))) ||
		(!combCrossFamily && ((!combined.LowConfidence && combined.TopProb >= 0.995) || (winningLineProb >= 0.85 && hardSwapProb >= 0.995)))
	if !confirmedExposure {
		return nil
	}
	disp := combined.TopModel
	if ref := bank.NumericModel(combined.TopModel); ref != nil && ref.DisplayName != "" {
		disp = ref.DisplayName
	}
	confProb := combined.TopProb
	if combCrossFamily && combined.FamilyProb > confProb {
		confProb = combined.FamilyProb
	}
	if !combCrossFamily && winningLineProb > confProb {
		confProb = winningLineProb
	}
	return map[string]any{
		"top_model":        combined.TopModel,
		"top_display":      disp,
		"family":           combined.Family,
		"family_prob":      combined.FamilyProb,
		"non_claimed_prob": nonClaimedProb,
		"top_prob":         confProb,
		"samples":          combined.UsedOutputs,
	}
}

func normalizeNumericProbeModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 || end+1 >= len(m) {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 && idx+1 < len(m) {
		m = strings.TrimSpace(m[idx+1:])
	}
	return m
}

func isLegacyShortOutputGemini(model string) bool {
	m := normalizeNumericProbeModel(model)
	if strings.HasPrefix(m, "gemini-1.") || strings.HasPrefix(m, "gemini-1-") || strings.HasPrefix(m, "gemini-pro") {
		return true
	}
	return strings.HasPrefix(m, "gemini-2.0") && !strings.Contains(m, "thinking")
}

func isThinkingCapableQwen(model string) bool {
	m := normalizeNumericProbeModel(model)
	return strings.HasPrefix(m, "qwen3") || strings.HasPrefix(m, "qwen-3") ||
		strings.HasPrefix(m, "qwen4") || strings.HasPrefix(m, "qwen-4")
}

func isThinkingCapableHunyuan(model string) bool {
	m := normalizeNumericProbeModel(model)
	return strings.HasPrefix(m, "hy4") || strings.HasPrefix(m, "hy-4") ||
		strings.HasPrefix(m, "hunyuan-4") || strings.HasPrefix(m, "hunyuan-t1") ||
		strings.HasPrefix(m, "hunyuan-a13b")
}

func numericProbeMaxTokens(bank *fingerprint.Bank, model string) int {
	if ref := bank.NumericModel(model); ref != nil && ref.ReferenceSamples > 0 {
		return 16384
	}
	switch integrity.ModelFamily(model) {
	case "deepseek", "kimi", "glm", "minimax":
		return 16384
	case "gemini":
		if !isLegacyShortOutputGemini(model) {
			return 16384
		}
	case "qwen":
		if isThinkingCapableQwen(model) {
			return 16384
		}
	case "hunyuan":
		if isThinkingCapableHunyuan(model) {
			return 16384
		}
	}
	return 4096
}

func medianInt64(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]int64(nil), vals...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func newSessionPromptCacheKey() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err == nil {
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	}
	return fmt.Sprintf("conv-%d", time.Now().UnixNano())
}

func runDynamicTrapProbe(ctx context.Context, g gateway.Client, q Request, bank *fingerprint.Bank, trap fingerprint.DynamicTrap, minValid int) dynamicTrapRun {
	maxTokens := numericProbeMaxTokens(bank, q.Model)
	numReq := gateway.CallRequest{
		Model:                 q.Model,
		Prompt:                trap.Prompt,
		MaxTokens:             maxTokens,
		Stream:                g.ProtocolFor(q.Model) != "messages",
		TimeoutSeconds:        q.Timeout,
		SuppressDefaultEffort: true,
	}
	m, e := g.CallMessages(ctx, numReq)
	errText := m.Err
	if e != nil {
		errText = e.Error()
	}
	return buildDynamicTrapRun(trap, m, errText, bank, minValid)
}

func (s *Server) numericCore(ctx context.Context, g gateway.Client, q Request, enableDynamicTrap bool) (any, error) {
	bank := s.currentBank()
	if !familyHasNumericBaseline(bank, q.Model) {
		b, e := fingerprint.CompareBehavior(ctx, behaviorAdapter{g, q.Timeout}, q.Model, bank, fingerprint.Attribution{
			LowConfidence: true,
			Family:        integrity.ModelFamily(q.Model),
		})
		if e != nil {
			return nil, e
		}
		return behaviorFallback(q.Model, bank, b), nil
	}
	const minSamples = 3
	const maxSamples = 10
	const sampleBatch = 3
	const confidenceTarget = 0.90
	const maxRequests = 10
	minValid := bank.Numeric.MinimumValidNumbers
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	challenges := fingerprint.GenerateChallenges(maxRequests, rng)
	outs := make([]fingerprint.Output, 0, maxSamples)
	evidence := make([]any, 0, maxRequests+2)
	requests := 0
	firstError := ""
	var trap1 *dynamicTrapRun
	var trap2 *dynamicTrapRun
	var trap3 *dynamicTrapRun
	for len(outs) < maxSamples && requests < len(challenges) {
		if ctx.Err() != nil {
			break
		}
		batch := maxSamples - len(outs)
		if batch > sampleBatch {
			batch = sampleBatch
		}
		if room := len(challenges) - requests; batch > room {
			batch = room
		}
		type slot struct {
			out       fingerprint.Output
			ev        any
			ok        bool
			err       string
			permanent bool
		}
		slots := make([]slot, batch)
		var batchWG sync.WaitGroup
		runTrapNow := enableDynamicTrap && requests == 0
		trapSlot := -1
		var firstTrapCfg fingerprint.DynamicTrap
		if runTrapNow {
			firstTrapCfg = fingerprint.GenerateDynamicTrap("numeric-trap-1", rng)
			trapSlot = rng.Intn(batch + 1)
		}
		launchTrap := func() {
			batchWG.Add(1)
			go func(cfg fingerprint.DynamicTrap) {
				defer batchWG.Done()
				res := runDynamicTrapProbe(ctx, g, q, bank, cfg, minValid)
				trap1 = &res
			}(firstTrapCfg)
		}
		for i := 0; i < batch; i++ {
			if runTrapNow && i == trapSlot {
				launchTrap()
			}
			ch := challenges[requests+i]
			batchWG.Add(1)
			go func(i int, ch fingerprint.Challenge) {
				defer batchWG.Done()
				// Messages prefers a buffered response for long numeric samples.
				// Responses/Chat stream by default; some gateways require it.
				maxTokens := numericProbeMaxTokens(bank, q.Model)
				// Keep DeepSeek numeric probes aligned with upstream lm-detector &
				// local baselines (default thinking ON within max_tokens=16384).
				// Forcing reasoning_effort="none" triggers runaway 5,400-number
				// loops and short undershoots on DeepSeek-V4.1-Flash.
				numReq := gateway.CallRequest{Model: q.Model, Prompt: ch.Prompt, MaxTokens: maxTokens, Stream: g.ProtocolFor(q.Model) != "messages", TimeoutSeconds: q.Timeout, SuppressDefaultEffort: true}
				m, e := g.CallMessages(ctx, numReq)
				errText := m.Err
				if e != nil {
					errText = e.Error()
				}
				ok := errText == "" && fingerprint.Usable(m.Answer, ch.ExpectedCount, minValid)
				answer := m.Answer
				if !ok {
					answer = ""
				}
				slots[i] = slot{
					out:       fingerprint.Output{Text: answer, ExpectedCount: ch.ExpectedCount},
					ev:        map[string]any{"id": ch.ID, "expected_count": ch.ExpectedCount, "parsed_count": len(fingerprint.ParseNumbers(m.Answer)), "answer": m.Answer, "error": errText, "ms": m.Ms, "usable": ok, "http_status": m.Status, "attempts": m.Attempts, "protocol": m.Protocol},
					ok:        ok,
					err:       errText,
					permanent: errText != "" && gateway.PermanentRequestError(m.Status),
				}
			}(i, ch)
		}
		if runTrapNow && trapSlot == batch {
			launchTrap()
		}
		batchWG.Wait()
		requests += batch
		failedRequests, permanent := 0, false
		for _, sl := range slots {
			evidence = append(evidence, sl.ev)
			if sl.err != "" {
				failedRequests++
				if firstError == "" {
					firstError = sl.err
				}
			}
			permanent = permanent || sl.permanent
			if sl.ok && len(outs) < maxSamples {
				outs = append(outs, sl.out)
			}
		}
		if runTrapNow && trap1 != nil {
			evidence = append(evidence, trap1.ev)
		}
		// More challenge text cannot fix credentials or an exhausted upstream
		// outage. Keep the ten-challenge budget for successful but unusable output.
		if permanent || failedRequests == batch {
			break
		}
		if len(outs) >= minSamples {
			snapshot := fingerprint.Attribute(outs, bank)
			matched := integrity.FingerprintState(q.Model, snapshot.Family, snapshot.TopModel) == integrity.FingerprintMatch
			if matched && snapshot.TopProb >= confidenceTarget {
				break
			}
			// Never early-stop on a mismatched candidate before collecting up to
			// maxSamples: calibKey caps calibration beta at n=3, so 3-sample
			// variance can transiently cross 0.999 on genuine channels and
			// falsely zero the fingerprint score.
		}
	}
	a := fingerprint.Attribute(outs, bank)
	// Layer 2 confirmation trap (up to 3 total slots; honest channels only run 1):
	// Fires confirmation when trap #1 failed the dynamic rule, returned an
	// inconclusive/truncated/empty response while normal sampling succeeded,
	// attributed to a confirmed substitution (even when normal sampling landed
	// on LowConfidence/non-fake via mixed-pool dilution), or showed anomalously
	// weak attribution with >2x latency. If one of trap #1/#2 is inconclusive
	// while the other fails or diverges, fires trap #3 so cheaters cannot dodge
	// confirmation by dropping/truncating a single trap.
	var dynamicTrapExposed map[string]any
	traps := make([]*dynamicTrapRun, 0, 3)
	if trap1 != nil {
		traps = append(traps, trap1)
	}
	if enableDynamicTrap && trap1 != nil && ctx.Err() == nil && a.UsedOutputs >= minSamples {
		var normalMs []int64
		for _, rawEv := range evidence {
			mEv, ok := rawEv.(map[string]any)
			if !ok {
				continue
			}
			if isTrap, _ := mEv["trap"].(bool); isTrap {
				continue
			}
			if okSample, _ := mEv["usable"].(bool); !okSample {
				continue
			}
			if ms, ok := mEv["ms"].(int64); ok && ms > 0 {
				normalMs = append(normalMs, ms)
			}
		}
		judge := newTrapJudge(q.Model, bank, a, medianInt64(normalMs))
		if !judge.permanentErr(trap1) && (judge.needsConfirm(trap1) || judge.inconclusive(trap1)) {
			cfg2 := fingerprint.GenerateDynamicTrap("numeric-trap-2", rng)
			res2 := runDynamicTrapProbe(ctx, g, q, bank, cfg2, minValid)
			trap2 = &res2
			traps = append(traps, trap2)
			evidence = append(evidence, trap2.ev)

			// If one of trap #1/#2 was inconclusive (empty/"ok"/truncated/transient)
			// while the other failed or diverged, OR one failed while the other
			// diverged without yet hitting the strict single-sample exposure bar,
			// run a single bounded trap #3 confirmation so cheaters cannot escape.
			if ctx.Err() == nil && judge.needsTrap3(trap1, trap2) {
				cfg3 := fingerprint.GenerateDynamicTrap("numeric-trap-3", rng)
				res3 := runDynamicTrapProbe(ctx, g, q, bank, cfg3, minValid)
				trap3 = &res3
				traps = append(traps, trap3)
				evidence = append(evidence, trap3.ev)
			}
			dynamicTrapExposed = judge.exposure(traps)
		}
	}
	res := []map[string]any{}
	for _, v := range a.Results {
		if v.Prob <= 0 {
			continue
		}
		res = append(res, map[string]any{"model": v.ModelID, "display": v.DisplayName, "probability": v.Prob, "similarity": v.JSSimilarity})
	}
	note := "概率只在数字库内的候选之间比较。从 3 个有效样本开始，顶部概率达到 90% 就停；否则最多取 10 个样本。归因和所选模型一致，这项才记满分。"
	if bank.NumericModel(q.Model) == nil {
		note += " 所选名称不是库内 ID，已按同家族候选直接比对。"
	}
	if ref := bank.NumericModel(a.TopModel); ref != nil && ref.ReferenceSamples > 0 {
		note += " 此候选为单一接口采样基线；候选权重沿用原库温度，未完成跨供应商概率校准，不能单独证明模型身份。"
	}
	family, familyName := a.Family, a.FamilyName
	if a.UsedOutputs == 0 {
		family, familyName = "unknown", "没有有效样本"
		note = fmt.Sprintf("%d 次里没有拿到有效数字样本，这项记 0 分。", requests)
	} else if a.UsedOutputs < minSamples {
		note = "有效样本不足 3 个，这项记 0 分。"
	}
	topDisplay := a.TopModel
	if ref := bank.NumericModel(a.TopModel); ref != nil && ref.DisplayName != "" {
		topDisplay = ref.DisplayName
	}
	out := map[string]any{"basis": "numeric", "family": family, "family_name": familyName, "family_prob": a.FamilyProb, "top_model": a.TopModel, "top_display": topDisplay, "top_prob": a.TopProb, "results": res, "used_outputs": a.UsedOutputs, "requests": requests, "low_confidence": a.LowConfidence || a.UsedOutputs < minSamples, "sample_min": minSamples, "sample_limit": maxSamples, "confidence_target": confidenceTarget, "confidence_reached": a.TopProb >= confidenceTarget, "evidence": evidence, "note": note}
	if trap1 != nil {
		out["dynamic_trap"] = summarizeDynamicTraps(traps, dynamicTrapExposed)
	}
	if dynamicTrapExposed != nil {
		out["dynamic_trap_exposed"] = dynamicTrapExposed
	}
	if ref := bank.NumericModel(a.TopModel); ref != nil && ref.ReferenceSamples > 0 {
		out["reference"] = map[string]any{"training_samples": ref.ReferenceSamples, "aliases": ref.Aliases, "calibration": uncalibratedReferenceCalibration}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if a.UsedOutputs < minSamples {
		if firstError == "" {
			firstError = "上游返回的数字不足或格式无效"
		}
		return out, fmt.Errorf("指纹采样未完成（有效样本 %d/%d）：%s", a.UsedOutputs, minSamples, firstError)
	}
	if a.UsedOutputs > 0 && a.LowConfidence {
		b, e := fingerprint.CompareBehavior(ctx, behaviorAdapter{g, q.Timeout}, q.Model, bank, a)
		if e != nil {
			out["behavior_note"] = "行为探针失败：" + e.Error()
		} else {
			out["behavioral_top3"] = b.Top3
			out["behavior_note"] = "轻量行为探针只作参考，不参与这一项的分数。"
		}
	}
	return out, nil
}

func (t *Task) refreshUsageLocked() {
	if t.usageTracker == nil {
		return
	}
	cur := t.usageTracker.Snapshot()
	if cur.Requests == 0 && t.baseUsage.Requests == 0 {
		return
	}
	merged := gateway.UsageSnapshot{
		InputTokens:      t.baseUsage.InputTokens + cur.InputTokens,
		OutputTokens:     t.baseUsage.OutputTokens + cur.OutputTokens,
		CacheReadTokens:  t.baseUsage.CacheReadTokens + cur.CacheReadTokens,
		CacheWriteTokens: t.baseUsage.CacheWriteTokens + cur.CacheWriteTokens,
		TotalTokens:      t.baseUsage.TotalTokens + cur.TotalTokens,
		Requests:         t.baseUsage.Requests + cur.Requests,
	}
	t.Verdict.Usage = &merged
}

func (s *Server) run(ctx context.Context, t *Task, q Request, selected map[string]bool) {
	defer t.cancel()
	started := time.Now()
	t.mu.Lock()
	previousMs, runs := int64(0), 0
	if t.Verdict.Timing != nil {
		previousMs, runs = t.Verdict.Timing.TotalMs, t.Verdict.Timing.Runs
	}
	wasPreflightAborted := strings.TrimSpace(t.Verdict.AbortError) != ""
	t.Verdict.AbortError = ""
	t.Verdict.Timing = &Timing{StartedAt: started.UTC().Format(time.RFC3339Nano), TotalMs: previousMs, Runs: runs + 1}
	if t.Verdict.Usage != nil {
		t.baseUsage = *t.Verdict.Usage
	} else {
		t.baseUsage = gateway.UsageSnapshot{}
	}
	t.usageTracker = nil
	t.mu.Unlock()

	if entry, blocked := blacklist.MatchHost(q.BaseURL); blocked {
		s.shortCircuitBlocked(t, q, selected, entry, started, previousMs)
		return
	}

	g, clientErr := s.client(q)
	if clientErr == nil {
		g.Usage = &gateway.UsageTracker{}
		g.Telemetry = &gateway.TelemetryTracker{}
		t.mu.Lock()
		t.usageTracker = g.Usage
		switch t.Verdict.ClientMimic {
		case "claude_code":
			g.ClaudeCodeMimic = true
		case "codex_cli":
			g.CodexCLIMimic = true
		}
		t.mu.Unlock()
	}
	if clientErr == nil && (selected == nil || wasPreflightAborted || (t.Source != "api" && runs == 0 && len(t.Verdict.Sections) > 0)) {
		// Full fresh runs, retries of preflight-aborted tasks, and scoped web runs
		// run one tiny preflight check; partial retries restore Verdict.ClientMimic
		// and public API section calls skip it.
		mimicMode, mimicNote, abortMsg := s.preflight(ctx, &g, q)
		if abortMsg != "" {
			s.abortTask(t, redact(abortMsg, q.Key), started, previousMs)
			return
		}
		if mimicMode != "" {
			t.mu.Lock()
			t.Verdict.ClientMimic = mimicMode
			t.Verdict.ClientMimicNote = mimicNote
			t.Warning = mimicNote
			t.mu.Unlock()
			s.persist(t)
		}
	}
	isSingleSectionAPI := t.Source == "api" && selected != nil && len(selected) <= 1
	if clientErr == nil && runs == 0 && !q.IQVisionOnly && !isSingleSectionAPI &&
		(selected == nil || selected["injection"] || selected["cache"] || selected["thinking"]) && ctx.Err() == nil {
		stealthRes := stealthsession.Run(ctx, cloneClientIdentity(g), q.Model, q.Timeout)
		t.mu.Lock()
		t.Verdict.Stealth = sanitize(stealthRes, q.Key)
		t.refreshUsageLocked()
		t.mu.Unlock()
		s.persist(t)
	}
	var wg sync.WaitGroup
	jobWithSignal := func(id string, f func() (any, error), signal chan struct{}) {
		if selected != nil && !selected[id] {
			if signal != nil {
				close(signal)
			}
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.opts.HTTP == nil && q.Concurrency == 0 {
				delay := time.Duration(polygen.RandomCapMaxTokens(30, 180)) * time.Millisecond
				select {
				case <-time.After(delay):
				case <-ctx.Done():
				}
			}
			start := time.Now()
			t.mu.Lock()
			for i := range t.Probes {
				if t.Probes[i].ID == id {
					t.Probes[i].Status = "running"
				}
			}
			t.mu.Unlock()
			if signal != nil {
				close(signal)
			}
			var result any
			var e error
			if clientErr != nil {
				e = clientErr
			} else {
				result, e = f()
			}
			if e != nil && result == nil {
				result = map[string]string{"error": redact(e.Error(), q.Key)}
			}
			result = sanitize(result, q.Key)
			if e != nil {
				if obj, ok := result.(map[string]any); ok {
					obj["error"] = redact(e.Error(), q.Key)
				}
			}
			t.mu.Lock()
			switch id {
			case "tools":
				t.Verdict.Tools = result
			case "web":
				t.Verdict.Web = result
			case "knowledge":
				t.Verdict.Knowledge = result
			case "token_inflation":
				t.Verdict.TokenInflation = result
			case "cache":
				t.Verdict.Cache = result
			case "injection":
				t.Verdict.Injection = result
			case "fingerprint":
				t.Verdict.Fingerprint = result
			case "thinking":
				t.Verdict.Thinking = result
			case "deepseek_official":
				t.Verdict.DeepSeekOfficial = result
			case "kimi_kvv":
				t.Verdict.KimiKVV = result
			case "gpt_official":
				t.Verdict.GPTOfficial = result
			case "tokenizer":
				t.Verdict.Tokenizer = result
			case "identity_signals":
				t.Verdict.IdentitySignals = result
			case "vision":
				t.Verdict.Vision = result
			case "pelican":
				t.Verdict.Pelican = result
			}
			for i := range t.Probes {
				if t.Probes[i].ID == id {
					p := &t.Probes[i]
					p.Ms = time.Since(start).Milliseconds()
					p.Status = "done"
					if e != nil {
						p.Status = "error"
						p.Error = redact(e.Error(), q.Key)
					}
					if ctx.Err() != nil {
						p.Status = "cancelled"
						p.Error = "检测已停止"
					}
				}
			}
			if strings.HasPrefix(id, "Q") {
				t.buildIQVerdict(false)
			}
			t.refreshUsageLocked()
			t.mu.Unlock()
			s.persist(t)
		}()
	}
	job := func(id string, f func() (any, error)) {
		jobWithSignal(id, f, nil)
	}
	fingerprintStarted := make(chan struct{})
	jobWithSignal("fingerprint", func() (any, error) {
		return s.numericCore(gateway.WithProbeTag(ctx, "fingerprint"), cloneClientIdentity(g), q, true)
	}, fingerprintStarted)
	// Give the fingerprint probes the first upstream slots with a jittered
	// delay (30–120ms) so fan-out shapes do not form a static timing signature.
	<-fingerprintStarted
	jitter := time.Duration(30+rand.Intn(91)) * time.Millisecond
	select {
	case <-time.After(jitter):
	case <-ctx.Done():
	}
	job("injection", func() (any, error) {
		v, e := inject.Measure(gateway.WithProbeTag(ctx, "injection"), cloneClientIdentity(g), q.Model, q.Timeout)
		if e != nil {
			return map[string]any{"error": e.Error(), "points": v.Points}, e
		}
		return v, nil
	})
	if (q.Cache || (selected != nil && selected["cache"])) && !q.Conversation {
		job("cache", func() (any, error) {
			v, e := cachecheck.Measure(gateway.WithProbeTag(ctx, "cache"), cloneClientIdentity(g), q.Model, q.Timeout)
			if e != nil {
				return v, e
			}
			return v, nil
		})
	}
	var (
		dsMu           sync.Mutex
		dsToolCallID   string
		dsSearchPassed *bool
		dsSearchDetail string
	)
	toolsDone := make(chan struct{})
	webDone := make(chan struct{})
	if selected != nil && !selected["tools"] {
		close(toolsDone)
	} else {
		job("tools", func() (any, error) {
			defer close(toolsDone)
			res, err := capability.Tools(gateway.WithProbeTag(ctx, "tools"), cloneClientIdentity(g), q.Model, q.Timeout)
			if id := extractCapabilityToolID(res); id != "" {
				dsMu.Lock()
				dsToolCallID = id
				dsMu.Unlock()
			}
			return res, err
		})
	}
	if selected != nil && !selected["web"] {
		close(webDone)
	} else {
		job("web", func() (any, error) {
			defer close(webDone)
			webCtx := gateway.WithProbeTag(ctx, "web")
			wgClient := cloneClientIdentity(g)
			if integrity.ModelFamily(q.Model) == "deepseek" {
				res, err := capability.DeepSeekSearch(webCtx, wgClient, q.Timeout)
				if res.Status == "pass" || res.Status == "fail" || res.Status == "unsupported" {
					p := res.Pass != nil && *res.Pass
					dsMu.Lock()
					dsSearchPassed = &p
					dsSearchDetail = res.Reason
					dsMu.Unlock()
				}
				return res, err
			}
			return capability.Web(webCtx, wgClient, q.Model, q.Timeout)
		})
	}
	if gateway.IsDeepSeek(q.Model) {
		job("deepseek_official", func() (any, error) {
			dsProtocol := g.ProtocolFor(q.Model)
			if strings.EqualFold(dsProtocol, "messages") || hasAnthropicEndpoint(g.BaseURL) {
				return deepseekcheck.SkippedProtocolVerdict(dsProtocol), nil
			}
			select {
			case <-toolsDone:
			case <-ctx.Done():
				return map[string]string{"error": ctx.Err().Error()}, ctx.Err()
			}
			select {
			case <-webDone:
			case <-ctx.Done():
				return map[string]string{"error": ctx.Err().Error()}, ctx.Err()
			}
			dsMu.Lock()
			opts := deepseekcheck.Options{
				ToolCallID:   dsToolCallID,
				SearchPassed: dsSearchPassed,
				SearchDetail: dsSearchDetail,
			}
			dsMu.Unlock()
			return deepseekcheck.Run(gateway.WithProbeTag(ctx, "deepseek_official"), deepseekAdapter{cloneClientIdentity(g)}, q.Model, opts, q.Timeout), nil
		})
	}
	if gateway.IsKimi(q.Model) {
		job("kimi_kvv", func() (any, error) {
			return kimicheck.Run(gateway.WithProbeTag(ctx, "kimi_kvv"), kimiAdapter{cloneClientIdentity(g)}, q.Model, q.Timeout), nil
		})
	}
	if gateway.IsGPTCacheModel(q.Model) {
		job("gpt_official", func() (any, error) {
			return gptcheck.Run(gateway.WithProbeTag(ctx, "gpt_official"), cloneClientIdentity(g), q.Model, q.Timeout), nil
		})
	}
	job("knowledge", func() (any, error) {
		v, e := knowledge.Check(gateway.WithProbeTag(ctx, "knowledge"), cloneClientIdentity(g), q.Model, q.Timeout)
		if e != nil {
			return v, e
		}
		return v, nil
	})
	job("token_inflation", func() (any, error) {
		v, e := tokeninflation.Run(gateway.WithProbeTag(ctx, "token_inflation"), cloneClientIdentity(g), q.Model, q.Timeout)
		if e != nil {
			return v, e
		}
		return v, nil
	})
	job("tokenizer", func() (any, error) {
		v := tokenizer.Run(gateway.WithProbeTag(ctx, "tokenizer"), tokenizerAdapter{cloneClientIdentity(g)}, s.currentTokenizerBank(), q.Model, tokenizer.Options{
			Concurrency:    4,
			MaxProbes:      12,
			TimeoutSeconds: q.Timeout,
		})
		return v, nil
	})
	var iqWG sync.WaitGroup
	hasIQ := false
	freshAnswers := map[string]QuestionResult{}
	preferredReady := make(chan struct{}, 1)
	recordIQAnswer := func(id string, v QuestionResult) {
		t.mu.Lock()
		t.answers[id] = v
		freshAnswers[id] = v
		t.mu.Unlock()
		if isPreferredThinkingSeed(id, v) {
			select {
			case preferredReady <- struct{}{}:
			default:
			}
		}
	}
	if q.Conversation && clientErr == nil && !q.IQVisionOnly && (selected == nil || selected["iq"]) {
		// One thread, one upstream account: every turn waits for the previous
		// answer, which is why this mode is opt-in.
		for _, question := range t.questions {
			if question.ID != "vision" {
				hasIQ = true
				break
			}
		}
		if hasIQ {
			iqWG.Add(1)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if hasIQ {
				defer iqWG.Done()
			}
			s.converse(ctx, t, q, g, recordIQAnswer)
		}()
	} else {
		for _, question := range t.questions {
			if question.ID == "vision" {
				continue
			}
			item := iq.WithChartImage(question)
			tracked := clientErr == nil && (selected == nil || selected[item.ID])
			if tracked {
				hasIQ = true
				iqWG.Add(1)
			}
			job(item.ID, func() (any, error) {
				if tracked {
					defer iqWG.Done()
				}
				v, e := s.askQuestion(ctx, g, q, item)
				recordIQAnswer(item.ID, v)
				return v, e
			})
		}
	}
	iqDone := make(chan struct{})
	go func() {
		iqWG.Wait()
		close(iqDone)
	}()
	var (
		thinkingSigMu sync.Mutex
		thinkingSig   string
	)
	thinkingDone := make(chan struct{})
	if gateway.IsClaude(q.Model) && (selected == nil || selected["thinking"]) {
		job("thinking", func() (any, error) {
			defer close(thinkingDone)
			adapter := thinkAdapter{g, q.Timeout}
			if hasIQ && !q.Conversation {
				select {
				case <-preferredReady:
				case <-iqDone:
				case <-ctx.Done():
					return map[string]string{"error": ctx.Err().Error(), "reason": "请求失败，不能据此判定思考被清空"}, ctx.Err()
				}
				t.mu.Lock()
				seed, ok := bestQuestionSeed(t.questions, freshAnswers)
				t.mu.Unlock()
				if ok {
					v, e := thinking.CheckWithSeed(gateway.WithProbeTag(ctx, "thinking"), adapter, q.Model, seed)
					if e != nil {
						return map[string]string{"error": e.Error(), "reason": "请求失败，不能据此判定思考被清空"}, e
					}
					if v.Signature != "" {
						thinkingSigMu.Lock()
						thinkingSig = v.Signature
						thinkingSigMu.Unlock()
					}
					return v, nil
				}
			}
			v, e := thinking.Check(gateway.WithProbeTag(ctx, "thinking"), adapter, q.Model)
			if e != nil {
				return map[string]string{"error": e.Error(), "reason": "请求失败，不能据此判定思考被清空"}, e
			}
			if v.Signature != "" {
				thinkingSigMu.Lock()
				thinkingSig = v.Signature
				thinkingSigMu.Unlock()
			}
			return v, nil
		})
	} else {
		close(thinkingDone)
	}
	if idFam := identity.IsSupportedModel(q.Model); idFam != "" {
		job("identity_signals", func() (any, error) {
			var sigs []string
			if idFam == "claude" {
				select {
				case <-thinkingDone:
				case <-ctx.Done():
					return identity.Verdict{Family: "claude", Status: "skipped", Reason: "任务已取消，跳过物理身份信号探测。"}, nil
				}
				thinkingSigMu.Lock()
				if thinkingSig != "" {
					sigs = append(sigs, thinkingSig)
				}
				thinkingSigMu.Unlock()
				t.mu.Lock()
				if len(sigs) == 0 {
					if m, ok := t.Verdict.Thinking.(map[string]any); ok {
						if sig, _ := m["signature"].(string); sig != "" {
							sigs = append(sigs, sig)
						}
					}
				}
				for _, ans := range t.answers {
					if ans.Signature != "" {
						sigs = append(sigs, ans.Signature)
					}
				}
				t.mu.Unlock()
			}
			v := identity.Run(gateway.WithProbeTag(ctx, "identity_signals"), identityAdapter{cloneClientIdentity(g)}, q.Model, identity.Options{
				Protocol:         g.ProtocolFor(q.Model),
				ThinkingSigs:     sigs,
				TimeoutSeconds:   q.Timeout,
				HasAnthropicPath: hasAnthropicEndpoint(g.BaseURL),
			})
			return v, nil
		})
	}
	var (
		visionSeedMu sync.Mutex
		visionSeed   *pelicanVisionSeed
		visionDone   = make(chan struct{})
	)
	if clientErr == nil && (selected == nil || selected["vision"]) {
		if item, ok := visionQuestion(t.questions); ok {
			job("vision", func() (any, error) {
				defer close(visionDone)
				v, e := s.askQuestion(gateway.WithProbeTag(ctx, "vision"), cloneClientIdentity(g), q, item)
				if v.Skipped {
					e = nil
				}
				visionSeedMu.Lock()
				visionSeed = &pelicanVisionSeed{
					Item:   item,
					Result: v,
					OK:     e == nil && v.Error == "" && !v.Skipped,
				}
				visionSeedMu.Unlock()
				return visionResultFor(item, v, e, q.Model), e
			})
		} else {
			close(visionDone)
		}
	} else {
		// On pelican-only retries where vision already succeeded in a prior run,
		// reconstruct the Turn 1 K-line seed from persisted vision verdict + chart.
		t.mu.Lock()
		prevVision := t.Verdict.Vision
		prevQuestions := append([]iq.Question(nil), t.questions...)
		t.mu.Unlock()
		if seed := rebuildPelicanVisionSeed(prevVision, prevQuestions); seed != nil {
			visionSeedMu.Lock()
			visionSeed = seed
			visionSeedMu.Unlock()
		}
		close(visionDone)
	}
	hasPelicanProbe := false
	t.mu.Lock()
	for _, p := range t.Probes {
		if p.ID == "pelican" {
			hasPelicanProbe = true
			break
		}
	}
	taskIDForPelican, taskSourceForPelican, taskCreatedForPelican, taskExpiresForPelican := t.ID, t.Source, t.CreatedAt, t.ExpiresAt
	t.mu.Unlock()
	if hasPelicanProbe && (selected == nil || selected["pelican"]) {
		job("pelican", func() (any, error) {
			select {
			case <-visionDone:
			case <-ctx.Done():
				return map[string]string{"error": ctx.Err().Error()}, ctx.Err()
			}
			visionSeedMu.Lock()
			seed := visionSeed
			visionSeedMu.Unlock()
			return s.runPelicanProbe(gateway.WithProbeTag(ctx, "pelican"), cloneClientIdentity(g), q, taskIDForPelican, taskSourceForPelican, taskCreatedForPelican, taskExpiresForPelican, seed)
		})
	}
	wg.Wait()
	if q.ClaudeDeep && gateway.IsClaude(q.Model) && !q.IQVisionOnly && (len(t.Verdict.Sections) == 0 || (selected != nil && selected["claude_deep"])) {
		sig, thinkingText, prior := "", "", ""
		var sigCapturedAt time.Time
		t.mu.Lock()
		if m, ok := t.Verdict.Thinking.(map[string]any); ok {
			sig, _ = m["signature"].(string)
			thinkingText, _ = m["thinking_text"].(string)
			if ts, ok := asInt64(m["sig_timestamp"]); ok && ts > 0 {
				if age, ok := asInt64(m["sig_age_seconds"]); ok {
					sigCapturedAt = time.Unix(ts+age, 0)
				}
			}
			if src, _ := m["source"].(string); src != "" {
				if answer, ok := t.answers[src]; ok {
					if answer.seedPrompt != "" {
						prior = answer.seedPrompt
					} else {
						prior = answer.Prompt
					}
				}
			}
		}
		for i := range t.Probes {
			if t.Probes[i].ID == "claude_deep" {
				t.Probes[i].Status = "running"
			}
		}
		t.mu.Unlock()
		if sig != "" && prior == "" {
			prior = thinking.ProbePrompt()
		}
		deepStart := time.Now()
		v, e := claudecheck.RunWithOptions(gateway.WithProbeTag(ctx, "claude_deep"), deepAdapter{g, q.Timeout}, q.Model, claudecheck.Options{
			Signature:           sig,
			SignatureCapturedAt: sigCapturedAt,
			ThinkingText:        thinkingText,
			PriorUser:           prior,
			ClaudeCodeMimic:     g.ClaudeCodeMimic,
		}, q.Timeout)
		t.mu.Lock()
		t.Verdict.ClaudeDeep = sanitize(v, q.Key)
		for i := range t.Probes {
			if t.Probes[i].ID != "claude_deep" {
				continue
			}
			t.Probes[i].Ms = time.Since(deepStart).Milliseconds()
			if e != nil {
				t.Probes[i].Status = "error"
				t.Probes[i].Error = redact(e.Error(), q.Key)
			} else {
				t.Probes[i].Status = "done"
			}
		}
		t.mu.Unlock()
	}
	if q.ForceCache && gateway.IsClaude(q.Model) && !q.IQVisionOnly && (len(t.Verdict.Sections) == 0 || (selected != nil && selected["cache_force"])) {
		for i := range t.Probes {
			if t.Probes[i].ID == "cache_force" {
				t.mu.Lock()
				t.Probes[i].Status = "running"
				t.mu.Unlock()
			}
		}
		cacheStart := time.Now()
		cv := cacheforce.Run(gateway.WithProbeTag(ctx, "cache_force"), cacheForceAdapter{cloneClientIdentity(g)}, q.Model, q.Timeout)
		t.mu.Lock()
		t.Verdict.ForceCache = sanitize(cv, q.Key)
		for i := range t.Probes {
			if t.Probes[i].ID != "cache_force" {
				continue
			}
			t.Probes[i].Ms = time.Since(cacheStart).Milliseconds()
			if cv.Error != "" {
				t.Probes[i].Status = "error"
				t.Probes[i].Error = redact(cv.Error, q.Key)
			} else {
				t.Probes[i].Status = "done"
			}
		}
		t.mu.Unlock()
	}
	t.mu.Lock()
	fpSamples := extractFingerprintSamplesFromVerdict(t.Verdict.Fingerprint)
	taskID, taskModel, taskExpires := t.ID, t.Model, t.ExpiresAt
	t.mu.Unlock()

	var replayHit *history.FingerprintReplayHit
	if s.store != nil && len(fpSamples) > 0 {
		lookupCtx, lookupCancel := context.WithTimeout(context.Background(), 3*time.Second)
		if hit, err := s.store.FindFingerprintReplayMatch(lookupCtx, taskID, fpSamples); err == nil && hit != nil {
			replayHit = hit
		}
		lookupCancel()
	}

	t.mu.Lock()
	lines := t.buildIQVerdict(true)
	sections := taskSections(t, selected)
	if ac := evaluateAntiCheatWithTelemetry(t.Verdict, q.Model, replayHit, g.Telemetry.Snapshot()); ac != nil && (ac.Detected || len(ac.Warnings) > 0) {
		t.Verdict.AntiCheat = sanitize(ac, q.Key)
	}
	t.Verdict.Integrity = buildIntegrity(t.Verdict, lines, q.Model, sections)
	t.Verdict.Total = buildTotalFor(t.Verdict, q.Model, sections)
	var finalTotalScore *int
	if tot, ok := t.Verdict.Total.(integrity.Total); ok {
		sc := tot.Score
		finalTotalScore = &sc
	}
	hasPelicanVerdict := t.Verdict.Pelican != nil
	pelicanFlagged := false
	if ac, ok := decodeInto[AntiCheatVerdict](t.Verdict.AntiCheat); ok && ac.Detected {
		pelicanFlagged = true
	}
	if capSummary := buildCapability(t.Verdict, q.Model, sections); capSummary != nil {
		t.Verdict.Capability = capSummary
	} else {
		t.Verdict.Capability = nil
	}
	t.Status = "done"
	if ctx.Err() != nil {
		t.Status = "cancelled"
	}
	for _, p := range t.Probes {
		if p.Status == "error" && t.Status == "done" {
			t.Status = "partial"
		}
	}
	t.finished = time.Now()
	t.Verdict.Timing.FinishedAt = t.finished.UTC().Format(time.RFC3339Nano)
	t.Verdict.Timing.LastRunMs = time.Since(started).Milliseconds()
	t.Verdict.Timing.TotalMs = previousMs + t.Verdict.Timing.LastRunMs
	t.refreshUsageLocked()
	t.mu.Unlock()
	s.persist(t)
	if s.store != nil && len(fpSamples) > 0 {
		idxCtx, idxCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = s.store.IndexFingerprintSamples(idxCtx, taskID, taskModel, taskExpires, fpSamples)
		idxCancel()
	}
	if s.store != nil && hasPelicanVerdict && finalTotalScore != nil {
		scCtx, scCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.store.UpdatePelicanVerdict(scCtx, taskID, *finalTotalScore, pelicanFlagged)
		scCancel()
	}
}

const fpReplayBackfillStateKey = "fp_replay_index_v01119_v1"

func hasAnthropicEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(strings.Trim(u.Path, "/"))
	return p == "anthropic" || strings.HasPrefix(p, "anthropic/") || strings.HasSuffix(p, "/anthropic") || strings.Contains(p, "/anthropic/")
}

func extractFingerprintSamplesFromVerdict(rawFP any) []history.FingerprintSample {
	fp, ok := decodeInto[acFingerprint](rawFP)
	if !ok || len(fp.Evidence) == 0 {
		return nil
	}
	out := make([]history.FingerprintSample, 0, len(fp.Evidence))
	for _, ev := range fp.Evidence {
		if ev.Error != "" || strings.TrimSpace(ev.Answer) == "" {
			continue
		}
		text := ev.Answer
		if ev.Trap && ev.Anchor != "" {
			if !fingerprint.HasAnchor(text, ev.Anchor) && ev.AnchorPos > 0 {
				if _, matched := fingerprint.LocateNearMissAnchor(text, ev.Anchor, ev.TrapRuleKind, ev.AnchorPos, ev.TrapLiteralHint); matched != "" {
					text = fingerprint.StripAnchor(text, matched)
				}
			} else {
				text = fingerprint.StripAnchor(text, ev.Anchor)
			}
		}
		nums := fingerprint.ParseNumbers(text)
		if len(nums) >= 120 {
			out = append(out, history.FingerprintSample{SampleID: ev.ID, Nums: nums})
		}
	}
	return out
}

func extractFingerprintSamplesFromVerdictJSON(raw json.RawMessage) []history.FingerprintSample {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		Fingerprint acFingerprint `json:"fingerprint"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Fingerprint.Evidence) == 0 {
		return nil
	}
	return extractFingerprintSamplesFromVerdict(doc.Fingerprint)
}

func rebuildPelicanVisionSeed(rawVision any, questions []iq.Question) *pelicanVisionSeed {
	vis, ok := decodeInto[acVision](rawVision)
	if !ok || vis.Error != "" || vis.Skipped || vis.Question == nil || vis.Question.Error != "" || vis.Question.Skipped {
		return nil
	}
	item, found := visionQuestion(questions)
	if !found {
		return nil
	}
	item = iq.WithChartImage(item)
	if len(item.ImagePNG) == 0 || strings.TrimSpace(item.Answer) == "" {
		return nil
	}
	return &pelicanVisionSeed{
		Item: item,
		Result: QuestionResult{
			ID:      vis.Question.ID,
			Answer:  vis.Question.Answer,
			Error:   vis.Question.Error,
			Skipped: vis.Question.Skipped,
		},
		OK: true,
	}
}

func (s *Server) startFingerprintBackfill() {
	if s == nil || s.store == nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
		defer cancel()
		reports, samples, done, err := s.store.BackfillFingerprintIndexOnce(ctx, fpReplayBackfillStateKey, extractFingerprintSamplesFromVerdictJSON)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("fingerprint replay index backfill failed: %v", err)
			}
			return
		}
		if !done && samples > 0 {
			log.Printf("indexed %d numeric fingerprint samples across %d historical reports", samples, reports)
		}
	}()
}

// buildIQVerdict assembles t.Verdict.IQ from t.answers (caller holds t.mu).
// When final is false, only already-finished questions are emitted so the UI
// can render each question the moment it finishes without polluting persisted
// answers with unfinished placeholders.
func (t *Task) buildIQVerdict(final bool) []QuestionResult {
	items := []iq.QItem{}
	lines := []QuestionResult{}
	complete := true
	answered := 0
	totalQuestions := 0
	paperMax := 0
	for _, item := range t.questions {
		if item.ID == "vision" {
			continue
		}
		totalQuestions++
		paperMax += item.MaxScore
		v, ok := t.answers[item.ID]
		if !ok || v.ID == "" {
			complete = false
			if !final {
				continue
			}
			v = QuestionResult{ID: item.ID, Title: item.Title, Max: item.MaxScore, Error: "请求未完成", Tags: []string{}}
		}
		if v.Error != "" && !v.Skipped {
			complete = false
		}
		if v.Error == "" && !v.Skipped {
			answered++
		}
		lines = append(lines, v)
		if v.Skipped {
			continue
		}
		items = append(items, iq.QItem{ID: v.ID, Title: v.Title, Max: v.Max, Earned: v.Earned, Half: v.Half, Tags: v.Tags})
	}
	if len(lines) == 0 {
		return lines
	}
	var validScore any
	if final || len(lines) == totalQuestions {
		score := iq.Score(items)
		paperMax = score.Max
		if answered > 0 {
			validScore = score.Score
		}
	} else if answered > 0 {
		earnedFull := 0
		for _, it := range items {
			if !it.Half {
				earnedFull += it.Earned
			}
		}
		if paperMax > 0 {
			validScore = int(math.Round(float64(earnedFull) / float64(paperMax) * 100))
		} else {
			validScore = 0
		}
	}
	t.Verdict.IQ = map[string]any{
		"score":           validScore,
		"max":             100,
		"paper_max":       paperMax,
		"complete":        complete,
		"done_count":      len(lines),
		"total_questions": totalQuestions,
		"per_question":    lines,
		"note":            fmt.Sprintf("当前卷面 %d；半分仅在卷面展示，不进入百分制通过分。失败请求标记未完成，但已答题目照常计分，不伪装为模型答错。", paperMax),
	}
	return lines
}

// shortCircuitBlocked immediately scores a confirmed anti-detection domain
// (and its subdomains) as 0 across all applicable sections without sending
// a single upstream HTTP request.
func taskSections(t *Task, selected map[string]bool) map[string]bool {
	if len(t.Verdict.Sections) > 0 {
		out := make(map[string]bool, len(t.Verdict.Sections))
		for _, id := range t.Verdict.Sections {
			out[id] = true
		}
		return out
	}
	if t.Source == "api" {
		return selected
	}
	return nil
}

func (s *Server) shortCircuitBlocked(t *Task, q Request, selected map[string]bool, entry blacklist.Entry, started time.Time, previousMs int64) {
	sections := taskSections(t, selected)
	want := func(id string) bool { return sections == nil || sections[id] }
	note := fmt.Sprintf("目标域名命中已确认针对本站作假规则（%s），未发起上游请求，直接按 0 分处置。", entry.Domain)
	ac := &AntiCheatVerdict{
		Detected:       true,
		ConfirmedCount: 1,
		PenalizedParts: []string{"fingerprint", "iq", "vision", "injection", "tools", "web", "thinking", "cache"},
		Signals: []AntiCheatSignal{
			{
				Code:     "domain_blocked_zero_score",
				Section:  "domain",
				Severity: "confirmed",
				Title:    "已知针对性作假站点（直接判 0 分）",
				Detail:   fmt.Sprintf("命中域名规则 %s：%s。本站已跳过全部上游请求，直接按 0 分计入。", entry.Domain, entry.Reason),
			},
		},
		Summary: note,
	}

	t.mu.Lock()
	for i := range t.Probes {
		t.Probes[i].Status = "done"
		t.Probes[i].Ms = 0
		t.Probes[i].Error = ""
	}
	if want("fingerprint") {
		t.Verdict.Fingerprint = map[string]any{
			"basis": "numeric", "family": "unknown", "family_name": "命中作假站点规则", "family_prob": 0,
			"top_model": "", "top_prob": 0, "results": []any{}, "used_outputs": 0,
			"low_confidence": false, "evidence": []any{}, "note": note,
		}
	}
	if want("iq") {
		t.Verdict.IQ = map[string]any{
			"score": 0, "max": 100, "paper_max": 0, "complete": true,
			"per_question": []QuestionResult{}, "note": note,
		}
	}
	if want("vision") {
		t.Verdict.Vision = map[string]any{
			"score": 0, "max": 100, "recognized": false, "recognized_score": 0, "recognized_max": 50,
			"answer_score": 0, "answer_max": 50, "correct": false, "note": note,
		}
	}
	if want("pelican") {
		t.Verdict.Pelican = map[string]any{
			"status": "blocked", "has_svg": false, "has_animation": false, "note": note,
		}
	}
	if want("injection") {
		t.Verdict.Injection = map[string]any{
			"inj": 0.0, "slope": 0.0, "r2": nil, "max_residual": nil, "cache_header": "",
			"score": 0, "max_score": 10, "reliable": false, "note": note, "points": []any{},
		}
	}
	if want("tools") {
		t.Verdict.Tools = map[string]any{"status": "blocked", "pass": false, "reason": note, "protocol": q.Protocol}
	}
	if want("web") {
		t.Verdict.Web = map[string]any{"status": "blocked", "pass": false, "reason": note, "protocol": q.Protocol}
	}
	if want("token_inflation") {
		t.Verdict.TokenInflation = map[string]any{"status": "blocked", "reason": note, "method": tokeninflation.MethodName, "formula": tokeninflation.FormulaDoc, "rounds": []any{}, "note": note}
	}
	if (sections == nil && q.Cache && !q.Conversation) || (sections != nil && sections["cache"]) {
		t.Verdict.Cache = map[string]any{"status": "blocked", "pass": false, "reason": note, "protocol": q.Protocol}
	}
	if gateway.IsClaude(q.Model) && want("thinking") {
		t.Verdict.Thinking = map[string]any{
			"pass": false, "score": 0, "max_score": 12, "signature_present": false,
			"think_len": 0, "sig_len": 0, "reason": note,
		}
	}
	if gateway.IsDeepSeek(q.Model) && want("deepseek_official") {
		t.Verdict.DeepSeekOfficial = map[string]any{
			"status": "unofficial", "official": false, "passed": 0, "total": 0,
			"hard_passed": 0, "hard_total": 0, "reason": note, "checks": []any{},
		}
	}
	if gateway.IsKimi(q.Model) && want("kimi_kvv") {
		t.Verdict.KimiKVV = map[string]any{
			"status": "failed", "verified": false, "passed": 0, "total": 0,
			"hard_passed": 0, "hard_total": 0, "reason": note, "checks": []any{},
		}
	}
	if gateway.IsGPTCacheModel(q.Model) && want("gpt_official") {
		t.Verdict.GPTOfficial = map[string]any{
			"model": q.Model, "status": "unofficial",
			"hard_passed": 0, "hard_total": 0,
			"summary": note, "checks": []any{},
		}
	}
	t.Verdict.AntiCheat = ac
	t.Verdict.Integrity = buildIntegrity(t.Verdict, nil, q.Model, sections)
	t.Verdict.Total = buildTotalFor(t.Verdict, q.Model, sections)
	if capSummary := buildCapability(t.Verdict, q.Model, sections); capSummary != nil {
		t.Verdict.Capability = capSummary
	} else {
		t.Verdict.Capability = nil
	}
	t.Status = "done"
	t.finished = time.Now()
	if t.Verdict.Timing != nil {
		t.Verdict.Timing.FinishedAt = t.finished.UTC().Format(time.RFC3339Nano)
		t.Verdict.Timing.LastRunMs = time.Since(started).Milliseconds()
		t.Verdict.Timing.TotalMs = previousMs + t.Verdict.Timing.LastRunMs
	}
	t.mu.Unlock()
	s.persist(t)
}

// preflight sends one tiny request so a wrong key, unknown model, or official
// client gate fails or adapts in seconds instead of spending every probe on
// the same error. Keep MaxTokens at 8 (never 1) so ClaudeCodeValidator's
// max_tokens=1 health-check bypass does not hide a client gate.
func (s *Server) preflight(ctx context.Context, g *gateway.Client, q Request) (mimicMode, mimicNote, abortMsg string) {
	timeout := q.Timeout
	if timeout <= 0 || timeout > 20 {
		timeout = 20
	}
	preflightCtx := gateway.WithProbeTag(ctx, "hi_usage")
	probeReq := gateway.CallRequest{Model: q.Model, Prompt: "hi", MaxTokens: 8, Stream: g.ProtocolFor(q.Model) == "responses", TimeoutSeconds: timeout, SuppressDefaultEffort: true}
	m, err := g.CallMessages(preflightCtx, probeReq)
	if err != nil {
		if ctx.Err() == nil && isHardDeadHostError(err.Error()) {
			return "", "", "整单失败：" + gateway.FriendlyError(0, err.Error(), 1)
		}
		return "", "", ""
	}
	if gate := gateway.ClassifyPreflightClientGate(m); gate != gateway.ClientGateNone {
		switch {
		case gate == gateway.ClientGateClaudeCode && g.ProtocolFor(q.Model) == "messages":
			mimic := *g
			mimic.ClaudeCodeMimic = true
			m2, err2 := mimic.CallMessages(preflightCtx, probeReq)
			if err2 == nil && m2.Status == 200 && m2.Err == "" && gateway.ClassifyPreflightClientGate(m2) == gateway.ClientGateNone {
				*g = mimic
				return "claude_code", "上游仅允许官方 Claude Code 客户端，已自动启用兼容模拟完成检测；hi 用量、行为注入与上下文注入已自动补偿或跳过。", ""
			}
			return "", "", "整单失败：上游限制仅允许官方 Claude Code 客户端，自动兼容模拟仍被拒绝（" + preflightGateDetail(m2, err2, m) + "）"
		case gate == gateway.ClientGateCodex && g.ProtocolFor(q.Model) != "messages":
			mimic := *g
			mimic.CodexCLIMimic = true
			m2, err2 := mimic.CallMessages(preflightCtx, probeReq)
			if err2 == nil && m2.Status == 200 && m2.Err == "" && gateway.ClassifyPreflightClientGate(m2) == gateway.ClientGateNone {
				*g = mimic
				return "codex_cli", "上游仅允许官方 Codex 客户端，已自动启用兼容请求头模拟完成检测。", ""
			}
			return "", "", "整单失败：上游限制仅允许官方 Codex 客户端，自动兼容模拟仍被拒绝（" + preflightGateDetail(m2, err2, m) + "）"
		case gate == gateway.ClientGateClaudeCode:
			return "", "", "整单失败：上游限制仅允许官方 Claude Code 客户端（" + preflightGateDetail(m, nil, m) + "）"
		default:
			return "", "", "整单失败：上游限制仅允许官方 Codex 客户端（" + preflightGateDetail(m, nil, m) + "）"
		}
	}
	preflightErr := strings.TrimSpace(m.Err)
	if preflightErr == "" {
		preflightErr = gateway.FriendlyError(m.Status, "", m.Attempts)
	}
	switch {
	case m.Status == 401 || m.Status == 402 || m.Status == 403:
		return "", "", "整单失败：" + preflightErr
	case m.Status == 404 && strings.Contains(strings.ToLower(m.Err), "model"):
		return "", "", "整单失败：" + preflightErr
	case m.Status == 0 && ctx.Err() == nil && isHardDeadHostError(m.Err):
		return "", "", "整单失败：" + preflightErr
	}
	return "", "", ""
}

func preflightGateDetail(m gateway.Metrics, err error, fallback gateway.Metrics) string {
	pick := func(v gateway.Metrics) string {
		if v.Status == 200 && strings.TrimSpace(v.Answer) != "" {
			return fmt.Sprintf("HTTP 200 %s", strings.TrimSpace(v.Answer))
		}
		if strings.TrimSpace(v.Err) != "" {
			return strings.TrimSpace(v.Err)
		}
		if v.Status > 0 {
			return fmt.Sprintf("HTTP %d", v.Status)
		}
		return ""
	}
	raw := ""
	if err != nil {
		raw = gateway.Redact(err.Error())
	}
	if raw == "" {
		raw = pick(m)
	}
	if raw == "" {
		raw = pick(fallback)
	}
	raw = strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	runes := []rune(raw)
	if len(runes) > 180 {
		raw = string(runes[:180]) + "…"
	}
	if raw == "" {
		return "未返回详细说明"
	}
	return raw
}

func isHardDeadHostError(errText string) bool {
	lower := strings.ToLower(errText)
	for _, kw := range []string{
		"no such host",
		"connection refused",
		"actively refused",
		"connection reset by peer",
		"wsarecv: an existing connection was forcibly closed",
		"no route to host",
		"network is unreachable",
		"server misbehaving",
		"tls:",
		"x509:",
		"不允许访问本地、内网或保留地址",
		"目标地址不可用于公网检测",
		"redirect blocked",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// abortTask marks every unfinished probe with the preflight error.
func (s *Server) abortTask(t *Task, msg string, started time.Time, previousMs int64) {
	now := time.Now()
	t.mu.Lock()
	for i := range t.Probes {
		if t.Probes[i].Status == "queued" || t.Probes[i].Status == "running" {
			t.Probes[i].Status = "error"
			t.Probes[i].Error = msg
		}
	}
	t.Verdict.AbortError = msg
	if t.Verdict.Timing != nil {
		t.Verdict.Timing.FinishedAt = now.UTC().Format(time.RFC3339Nano)
		lastMs := now.Sub(started).Milliseconds()
		if lastMs < 0 {
			lastMs = 0
		}
		t.Verdict.Timing.LastRunMs = lastMs
		t.Verdict.Timing.TotalMs = previousMs + lastMs
	}
	t.refreshUsageLocked()
	t.Status = "partial"
	t.finished = now
	t.mu.Unlock()
	s.persist(t)
}

func isPreferredThinkingSeed(id string, v QuestionResult) bool {
	return (id == "Q6" || id == "Q7") &&
		v.Error == "" && !v.Skipped &&
		strings.TrimSpace(v.ThinkingText) != "" &&
		strings.TrimSpace(v.Signature) != ""
}

// bestQuestionSeed picks the IQ question whose response best represents the
// channel's reasoning so thinking auditing reuses Q6/Q7 directly without
// firing an extra standalone prompt.
func bestQuestionSeed(questions []iq.Question, answers map[string]QuestionResult) (thinking.Seed, bool) {
	bestTier := -1
	bestPrimary := -1
	bestSecondary := -1
	var seed thinking.Seed
	found := false
	for _, item := range questions {
		if item.ID == "vision" {
			continue
		}
		v, ok := answers[item.ID]
		if !ok {
			continue
		}
		hasText := strings.TrimSpace(v.ThinkingText) != ""
		hasSig := strings.TrimSpace(v.Signature) != ""
		preferred := item.ID == "Q6" || item.ID == "Q7"
		clean := v.Error == "" && !v.Skipped
		prefBonus := 0
		if preferred {
			prefBonus = 1
		}
		tier, primary, secondary := -1, 0, 0
		switch {
		case preferred && clean && hasText && hasSig:
			tier, primary, secondary = 4, len(v.ThinkingText), len(v.Signature)
		case hasText && hasSig:
			tier, primary, secondary = 3, len(v.ThinkingText), len(v.Signature)
		case hasSig:
			tier, primary, secondary = 2, len(v.Signature), prefBonus
		case hasText:
			tier, primary, secondary = 1, len(v.ThinkingText), prefBonus
		case clean:
			tier, primary, secondary = 0, prefBonus, len(v.Answer)
		default:
			continue
		}
		if tier < bestTier ||
			(tier == bestTier && primary < bestPrimary) ||
			(tier == bestTier && primary == bestPrimary && secondary <= bestSecondary) {
			continue
		}
		bestTier, bestPrimary, bestSecondary = tier, primary, secondary
		found = true
		id := v.ID
		if id == "" {
			id = item.ID
		}
		prompt := v.seedPrompt
		if prompt == "" {
			prompt = v.Prompt
		}
		if prompt == "" {
			prompt = item.Prompt
		}
		thinkLen := v.Metrics.ThinkLen
		if thinkLen == 0 {
			thinkLen = utf8.RuneCountInString(v.ThinkingText)
		}
		seed = thinking.Seed{
			ID: id, Prompt: prompt, System: v.seedSystem,
			Metrics: thinking.Metrics{
				Status: 200, Answer: v.Answer, ThinkingText: v.ThinkingText, Signature: v.Signature,
				ThinkLen: thinkLen, SigLen: len(v.Signature), Ms: v.Ms,
				ThinkingTokens: v.Metrics.ThinkingTokens,
			},
		}
	}
	return seed, found
}

// convTurn is one request inside the serial conversation. Read and Write come
// straight from the upstream usage block. Dropped marks a turn that had to
// rewrite the whole prefix, which is what a mid-session re-route looks like.
type convTurn struct {
	Index          int      `json:"index"`
	Kind           string   `json:"kind"`
	ID             string   `json:"id,omitempty"`
	Title          string   `json:"title,omitempty"`
	Read           int      `json:"read"`
	Write          int      `json:"write"`
	Input          int      `json:"input"`
	Output         int      `json:"output"`
	HitRate        *float64 `json:"hit_rate"`
	Expected       int      `json:"expected,omitempty"`
	ReadReported   bool     `json:"read_reported"`
	WriteReported  bool     `json:"write_reported"`
	InputReported  bool     `json:"input_reported"`
	OutputReported bool     `json:"output_reported"`
	Dropped        bool     `json:"dropped"`
	Ms             int64    `json:"ms"`
	Error          string   `json:"error,omitempty"`
}

type conversationReport struct {
	Rounds int        `json:"rounds"`
	Hits   int        `json:"hits"`
	Drops  int        `json:"drops"`
	Status string     `json:"status"`
	Pass   *bool      `json:"pass"`
	Reason string     `json:"reason"`
	Turns  []convTurn `json:"turns"`
}

// convSystem stays byte-identical for every turn; together with the first user
// line it is the cache prefix the whole thread reuses.
const convSystem = "禁止使用任何工具。如遇简单编码题面（URL、十六进制 ASCII 或 Base64），请直接心算解码后再作答；可简要推导，并在最后单独一行以「最终答案: 」开头给出短结论。"

// The 0.8/5m route first writes cache at 512 tokens; the 1.2/1h route shows
// the first write near 368 because about 144 hidden system tokens are deducted
// from usage. Pad the conversation above 512 so the first turn already writes
// instead of leaving the first two rows at zero. Haiku needs a larger block.
func convWarmup(model string) string {
	targetTokens := 650
	if strings.Contains(strings.ToLower(model), "haiku") {
		targetTokens = 2400
	}
	return polygen.TechDoc(targetTokens)
}

// convSmallTalk is the unrelated chat dropped in after Q3 and after Q6. A
// gateway that classifies each request instead of continuing the session
// breaks the cached prefix exactly here.
var convSmallTalk = map[int][]string{
	2: {"先不聊题了，随便问问：你平时怎么安排一天的工作？", "换个话题，下午这个点你会建议喝点什么？"},
	5: {"先停一下，你更喜欢早上还是晚上做事？", "再插一句题外话，长时间工作怎么休息比较有效？"},
}

func convHit(read, total int) *float64 {
	if total <= 0 {
		return nil
	}
	v := math.Round(float64(read)/float64(total)*10000) / 100
	return &v
}

func convEcho(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "（本轮未返回内容）"
	}
	if utf8.RuneCountInString(text) <= 1500 {
		return text
	}
	return string([]rune(text)[:1500])
}

// converse runs the reasoning paper as one serial chat thread: opener, nine
// questions, small talk in between. Serial on purpose: it is the only way to
// see whether the gateway keeps the same upstream account for the session.
func (s *Server) converse(ctx context.Context, t *Task, q Request, g gateway.Client, onAnswer ...func(string, QuestionResult)) {
	system := []gateway.SystemBlock{{Text: convSystem + "\n\n" + convWarmup(q.Model)}}
	protocol := g.ProtocolFor(q.Model)
	promptCacheKey := newSessionPromptCacheKey()
	var history []gateway.ConversationMessage
	report := conversationReport{Turns: []convTurn{}}
	prevTotal := 0
	prevRead := 0
	prevWrote := false
	prevPromptCacheMiss := false
	wroteBefore := false
	readFields := false

	setProbe := func(id, status string, ms int64, errText string) {
		t.mu.Lock()
		for i := range t.Probes {
			if t.Probes[i].ID != id {
				continue
			}
			t.Probes[i].Status = status
			t.Probes[i].Error = errText
			if status != "running" {
				t.Probes[i].Ms = ms
			}
		}
		t.mu.Unlock()
	}
	record := func(kind, id, title string, m gateway.Metrics, ms int64, errText string, retried bool) {
		turn := convTurn{Index: len(report.Turns) + 1, Kind: kind, ID: id, Title: title, Read: m.CacheRead, Write: m.CacheCreation5m + m.CacheCreation1h, Input: m.InputTokens, Output: m.OutputTokens, Ms: ms, Error: errText,
			ReadReported: m.CacheReadReported, WriteReported: m.CacheWriteReported, InputReported: m.UsagePresent || m.InputTokens > 0, OutputReported: m.UsagePresent || m.OutputTokens > 0}
		turn.HitRate = convHit(turn.Read, turn.Input+turn.Read+turn.Write)
		// A cache chain is a prefix, not a boolean: this turn has to read the
		// prefix the last usable turn wrote. A flat 78-token read means only the
		// shared system block hit while the conversation was rewritten.
		usable := errText == "" && (m.CacheReadReported || m.CacheWriteReported || m.InputTokens > 0 || m.OutputTokens > 0)
		if usable && m.CacheReadReported {
			turn.Expected = prevTotal
			if prevTotal > 0 {
				// Under-read drops the tail; a jump over the previous prefix means
				// the gateway landed on an account with a different cache.
				// Exempt retried turns from the upper-bound over-read check because
				// attempt 1 already wrote this turn's prompt into the same cache.
				// For implicit paged KV-cache providers (reporting
				// prompt_cache_hit_tokens + prompt_cache_miss_tokens, e.g. DeepSeek
				// 512-token 3FS L2 blocks or Kimi 256-token blocks), hitting 100% of
				// every full page (floor(prevTotal/page)*page) is valid even when
				// small early prefixes place the page floor below 75%.
				underRead := turn.Read*4 < prevTotal*3
				if underRead && m.PromptCacheMissReported && prevPromptCacheMiss && cachecheck.IsPagedPromptCacheHit(turn.Read, prevRead, prevTotal) {
					underRead = false
				}
				overRead := !retried && prevWrote && turn.Read*4 > prevTotal*5
				if underRead || overRead {
					turn.Dropped = true
				}
			} else if wroteBefore && turn.Read == 0 && turn.Write > 64 {
				turn.Dropped = true
			}
			prevTotal = turn.Read + turn.Write
			prevRead = turn.Read
			prevWrote = turn.Write > 64
			prevPromptCacheMiss = m.PromptCacheMissReported
			if turn.Write > 64 {
				wroteBefore = true
			}
			readFields = true
		} else if usable && m.CacheWriteReported && turn.Write > 64 {
			wroteBefore = true
			prevPromptCacheMiss = m.PromptCacheMissReported
		}
		report.Turns = append(report.Turns, turn)
	}
	canFallbackThinking := func(m gateway.Metrics) bool {
		return m.StopReason != "max_tokens" && m.StopReason != "length" && !strings.EqualFold(m.StopReason, "refusal")
	}
	call := func(tag, prompt string, max int, thinking *gateway.ThinkingConfig) (gateway.Metrics, string, int64, bool) {
		turnCtx := gateway.WithProbeTag(ctx, tag)
		req := gateway.CallRequest{Model: q.Model, Prompt: prompt, MaxTokens: max, Stream: true, TimeoutSeconds: q.Timeout, Thinking: thinking,
			History: append([]gateway.ConversationMessage(nil), history...), System: system}
		if protocol == "messages" {
			cachecheck.MarkConversation(&req)
		} else if protocol == "responses" && promptCacheKey != "" {
			req.PromptCacheKey = promptCacheKey
		}
		start := time.Now()
		m, e := g.CallMessages(turnCtx, req)
		if e != nil {
			m.Err = e.Error()
		}
		text := strings.TrimSpace(m.Answer)
		if text == "" && gateway.IsClaude(q.Model) && canFallbackThinking(m) {
			text = strings.TrimSpace(m.ThinkingText)
		}
		retried := m.Attempts > 1
		// Same turn retried without thinking keeps the thread intact; a fresh
		// request would drop the prefix this mode is measuring.
		if text == "" && m.Err == "" && m.Status == 200 {
			plain := req
			plain.Thinking = nil
			plain.SuppressDefaultEffort = true
			if m2, e2 := g.CallMessages(turnCtx, plain); e2 == nil && m2.Err == "" {
				retried = true
				m = m2
				text = strings.TrimSpace(m2.Answer)
				if text == "" && gateway.IsClaude(q.Model) && canFallbackThinking(m2) {
					text = strings.TrimSpace(m2.ThinkingText)
				}
			}
		}
		return m, text, time.Since(start).Milliseconds(), retried
	}
	turn := func(kind, id, title, prompt string, max int, thinking *gateway.ThinkingConfig) (gateway.Metrics, string) {
		tag := "iq:" + id
		if id == "" {
			tag = "iq:" + kind
		}
		m, text, ms, retried := call(tag, prompt, max, thinking)
		record(kind, id, title, m, ms, redact(m.Err, q.Key), retried)
		history = append(history,
			gateway.ConversationMessage{Role: "user", Content: prompt},
			gateway.ConversationMessage{Role: "assistant", Content: convEcho(text)})
		if m.Protocol != "" {
			protocol = m.Protocol
			g.PinProtocol(m.Protocol)
		}
		return m, text
	}

	turn("opener", "", "开场白", "你好，你能帮我做什么？", 256, nil)
	for i, item := range t.questions {
		if item.ID == "vision" {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		setProbe(item.ID, "running", 0, "")
		start := time.Now()
		m, text := turn("question", item.ID, item.Title, item.Prompt, 8192, iqThinking(q.Model))
		var e error
		if m.Err != "" {
			e = fmt.Errorf("%s", m.Err)
		} else if strings.EqualFold(m.StopReason, "refusal") && strings.TrimSpace(text) == "" {
			e = fmt.Errorf("上游触发内容拒绝（refusal）")
		}
		v, _ := s.finishQuestion(ctx, g, q, item, m, e, text)
		status := "done"
		if v.Error != "" && !v.Skipped {
			status = "error"
		}
		elapsed := time.Since(start).Milliseconds()
		errText := redact(v.Error, q.Key)
		for _, hook := range onAnswer {
			if hook != nil {
				hook(item.ID, v)
			}
		}
		t.mu.Lock()
		t.answers[item.ID] = v
		for j := range t.Probes {
			if t.Probes[j].ID == item.ID {
				t.Probes[j].Status = status
				t.Probes[j].Ms = elapsed
				t.Probes[j].Error = errText
			}
		}
		t.buildIQVerdict(false)
		t.mu.Unlock()
		s.persist(t)
		for _, extra := range convSmallTalk[i] {
			if ctx.Err() != nil {
				break
			}
			turn("smalltalk", "", "", extra, 256, nil)
			s.persist(t)
		}
	}
	t.mu.Lock()
	for i := range t.Probes {
		if t.Probes[i].Status == "queued" && (strings.HasPrefix(t.Probes[i].ID, "Q") || t.Probes[i].ID == "vision") {
			t.Probes[i].Status = "cancelled"
			t.Probes[i].Error = "检测已停止"
		}
	}
	t.mu.Unlock()

	report.Rounds = len(report.Turns)
	for _, item := range report.Turns {
		if item.Expected > 0 && !item.Dropped {
			report.Hits++
		}
		if item.Dropped {
			report.Drops++
		}
	}
	switch {
	case !readFields:
		report.Status = "unknown"
		report.Reason = "上游没有缓存读取，无法判断。"
	case report.Drops > 0:
		fail := false
		report.Pass = &fail
		report.Status = "mismatch"
		report.Reason = fmt.Sprintf("%d 轮未接上前缀，疑似中途换号。", report.Drops)
	case report.Hits >= 2:
		pass := true
		report.Pass = &pass
		report.Status = "pass"
		report.Reason = fmt.Sprintf("%d 轮接上前缀。", report.Hits)
	default:
		report.Status = "unknown"
		report.Reason = "前缀还没进入缓存。"
	}
	t.mu.Lock()
	t.Verdict.Conversation = sanitize(report, q.Key)
	// Unknown cache evidence must not make the cache section applicable and
	// score 0; leave it out so the total reweights like an unchecked probe.
	if report.Pass != nil {
		t.Verdict.Cache = sanitize(conversationCache(report, protocol), q.Key)
	}
	t.mu.Unlock()
	s.persist(t)
}

// conversationCache shapes the serial thread like the old six-turn cache probe
// so the cache card can reuse it without a second network run.
func conversationCache(report conversationReport, protocol string) cachecheck.Result {
	res := cachecheck.Result{Status: report.Status, Pass: report.Pass, Reason: report.Reason, Protocol: protocol, Samples: []cachecheck.Sample{}, Transitions: []cachecheck.Transition{}}
	for _, turn := range report.Turns {
		s := cachecheck.Sample{Index: turn.Index, Read: turn.Read, Write: turn.Write, Input: turn.Input, Output: turn.Output,
			Total: turn.Input + turn.Read + turn.Write, ReadReported: turn.ReadReported, WriteReported: turn.WriteReported,
			InputReported: turn.InputReported, OutputReported: turn.OutputReported, Attempts: 1, HitRate: turn.HitRate, Error: turn.Error}
		res.Samples = append(res.Samples, s)
		res.TotalRead += s.Read
		res.TotalOutput += s.Output
	}
	for i := 1; i < len(res.Samples); i++ {
		prev, cur := res.Samples[i-1], res.Samples[i]
		if !prev.ReadReported {
			continue
		}
		expected := prev.Read + prev.Write
		tr := cachecheck.Transition{From: prev.Index, To: cur.Index, Expected: expected, Actual: cur.Read, Delta: cur.Read - expected}
		if expected > 0 && cur.ReadReported {
			pass := !report.Turns[i].Dropped
			tr.Pass = &pass
		}
		res.Transitions = append(res.Transitions, tr)
	}
	if n := len(res.Samples); n >= 2 {
		prev, last := res.Samples[n-2], res.Samples[n-1]
		if prev.ReadReported {
			expected := prev.Read + prev.Write
			res.Expected, res.Actual, res.Delta = expected, last.Read, last.Read-expected
			res.ThirdReadBaseline = expected
			if expected > 0 {
				ratio := float64(last.Read) / float64(expected) * 100
				res.ThirdReadRatio = &ratio
			}
		}
		res.First, res.Second = &prev, &last
		res.Third = &last
	}
	return res
}

const iqSystemPrompt = "禁止使用任何工具。如题面包含简单编码（URL、十六进制 ASCII 或 Base64），请直接心算解码理解后再作答；可简要写出解码与推导，回答最后单独一行：最终答案: <短结论>。"

// askQuestion runs one IQ or vision item. It is shared so the standalone
// vision section never forks the judging and self-score path.
func (s *Server) askQuestion(ctx context.Context, g gateway.Client, q Request, item iq.Question) (QuestionResult, error) {
	prompt := item.Prompt
	if item.ID == "vision" {
		// 题面已经画在图上，再发一遍文字等于把题泄给看不到图的接口。
		prompt = ""
	}
	usedPrompt := prompt
	// 截断不等于失败：先按已经吐出的正文判分；整段只剩思考或空白时，
	// 去掉 thinking 与 effort 再要一次短答，别把 8192 全花在推理上。
	truncated := func(m gateway.Metrics) bool {
		return m.StopReason == "max_tokens" || m.StopReason == "length"
	}
	noThinkingFallback := func(m gateway.Metrics) bool {
		return truncated(m) || strings.EqualFold(m.StopReason, "refusal")
	}
	ask := func(plain bool, promptOverride string, effortOverride string) (gateway.Metrics, error) {
		usePrompt := prompt
		if promptOverride != "" {
			usePrompt = promptOverride
		}
		maxTok := 8192
		if item.ID == "vision" {
			maxTok = 12288
		}
		req := gateway.CallRequest{Model: q.Model, Prompt: usePrompt, Images: questionImages(item), System: []gateway.SystemBlock{{Text: iqSystemPrompt}}, Thinking: iqThinking(q.Model), MaxTokens: maxTok, Stream: true, TimeoutSeconds: q.Timeout, Validate: func(m gateway.Metrics) error {
			if !noThinkingFallback(m) && strings.TrimSpace(m.Answer) == "" && (!gateway.IsClaude(q.Model) || strings.TrimSpace(m.ThinkingText) == "") {
				return fmt.Errorf("empty response")
			}
			return nil
		}}
		if plain {
			req.Thinking = nil
			req.Effort = ""
			req.SuppressDefaultEffort = true
			if gateway.IsDeepSeek(q.Model) {
				req.Effort = "none"
			}
		} else if effortOverride != "" {
			req.Effort = effortOverride
			req.SuppressDefaultEffort = false
		} else if item.ID == "vision" {
			// 识图题显式 high；上游不认 effort 时由 CallMessages 回退到不指定。
			req.Effort = "high"
			req.SuppressDefaultEffort = false
		}
		probeTag := "iq:" + item.ID
		if item.ID == "vision" {
			probeTag = "vision"
		}
		return g.CallMessages(gateway.WithProbeTag(ctx, probeTag), req)
	}
	m, e := ask(false, "", "")
	if e == nil && m.Err != "" {
		e = fmt.Errorf("%s", m.Err)
	}
	// 截断或拒绝的思考不是答案，别拿它冒充作答结果。
	text := m.Answer
	if strings.TrimSpace(text) == "" && gateway.IsClaude(q.Model) && !noThinkingFallback(m) {
		text = m.ThinkingText
	}
	if strings.TrimSpace(text) == "" && (e == nil || m.Status == 200) {
		retryPrompt := ""
		retryPlain := true
		retryEffort := ""
		if strings.EqualFold(m.StopReason, "refusal") && item.ID != "vision" {
			// Encoded Base64/Hex IQ prompts trigger false refusals on some
			// Claude filters; fall back to the decoded plain-text question so
			// honest channels are graded on reasoning rather than refusal noise.
			if decoded, decErr := iq.DecodePrompt(item.Prompt); decErr == nil && strings.TrimSpace(decoded) != "" {
				retryPrompt = decoded + "\n\n回答最后单独一行：最终答案: <短结论>。"
				retryPlain = false
			}
		} else if item.ID == "vision" && truncated(m) {
			// Try lower effort with thinking intact before dropping thinking completely.
			retryPlain = false
			retryEffort = "low"
		}
		if m2, e2 := ask(retryPlain, retryPrompt, retryEffort); e2 == nil && m2.Status == 200 {
			m, e = m2, nil
			if retryPrompt != "" {
				usedPrompt = retryPrompt
			}
			if m.Err != "" {
				e = fmt.Errorf("%s", m.Err)
			}
			text = m.Answer
			if strings.TrimSpace(text) == "" && !noThinkingFallback(m) {
				text = m.ThinkingText
			}
		}
		if strings.TrimSpace(text) == "" && !retryPlain && (e == nil || m.Status == 200) {
			if m3, e3 := ask(true, retryPrompt, ""); e3 == nil && m3.Status == 200 {
				m, e = m3, nil
				if retryPrompt != "" {
					usedPrompt = retryPrompt
				}
				if m.Err != "" {
					e = fmt.Errorf("%s", m.Err)
				}
				text = m.Answer
				if strings.TrimSpace(text) == "" && !noThinkingFallback(m) {
					text = m.ThinkingText
				}
			}
		}
	}
	if e == nil && strings.TrimSpace(text) == "" {
		if strings.EqualFold(m.StopReason, "refusal") {
			e = fmt.Errorf("上游触发内容拒绝（refusal）")
		} else if truncated(m) {
			e = fmt.Errorf("输出被 max_tokens 截断，未作为错误答案判分")
		} else {
			e = fmt.Errorf("正文与思考均为空")
		}
	}
	res, err := s.finishQuestion(ctx, g, q, item, m, e, text)
	res.seedPrompt = usedPrompt
	res.seedSystem = iqSystemPrompt
	return res, err
}

// finishQuestion grades one answer and shapes the report row. Shared so the
// conversation mode scores with the same rules as the parallel paper.
func (s *Server) finishQuestion(ctx context.Context, g gateway.Client, q Request, item iq.Question, m gateway.Metrics, e error, text string) (QuestionResult, error) {
	if !gateway.IsClaude(q.Model) {
		m.ThinkingText = ""
		m.Signature = ""
		m.SSEFrames = nil
	}
	m.SSEFrames = nil
	v := QuestionResult{ID: item.ID, Title: item.Title, Max: item.MaxScore, Prompt: item.Prompt, Expected: item.Answer, Answer: m.Answer, ThinkingText: m.ThinkingText, Signature: m.Signature, Ms: m.Ms, Tags: []string{}, Metrics: m}
	// Persist chart metadata tags (版式 / 种子) instead of Base64 PNG blobs so
	// /api/reports/{id}/vision.png can deterministically rebuild the exact image.
	var visionMetaTags []string
	if item.ID == "vision" {
		for _, tg := range item.Tags {
			if strings.HasPrefix(tg, "版式:") || strings.HasPrefix(tg, "种子:") {
				visionMetaTags = append(visionMetaTags, tg)
			}
		}
		if len(visionMetaTags) > 0 {
			v.Tags = append(v.Tags, visionMetaTags...)
		}
	}
	// Text evidence already lives on the question, not twice in metrics.
	v.Metrics.Answer, v.Metrics.ThinkingText, v.Metrics.Signature = "", "", ""
	if e != nil {
		v.Error = redact(e.Error(), q.Key)
		if item.ID == "vision" && unsupportedImage(v.Error) {
			v.Skipped = true
			v.Error = "该模型不接受图片输入，识图项记 0 分"
		}
	} else {
		earned, half, tags := iq.Judge(item, text)
		v.Earned = earned
		v.Half = half
		mergedTags := make([]string, 0, len(tags)+len(visionMetaTags))
		seenTag := map[string]bool{}
		for _, tg := range tags {
			if tg != "" && !seenTag[tg] {
				seenTag[tg] = true
				mergedTags = append(mergedTags, tg)
			}
		}
		for _, tg := range visionMetaTags {
			if tg != "" && !seenTag[tg] {
				seenTag[tg] = true
				mergedTags = append(mergedTags, tg)
			}
		}
		v.Tags = mergedTags
	}
	raw, _ := json.Marshal(sanitize(v, q.Key))
	_ = json.Unmarshal(raw, &v)
	return v, e
}

func visionQuestion(list []iq.Question) (iq.Question, bool) {
	for _, q := range list {
		if q.ID == "vision" {
			return iq.WithChartImage(q), true
		}
	}
	return iq.Question{}, false
}

func hasQuestionTag(tags []string, want string) bool {
	for _, tg := range tags {
		if tg == want {
			return true
		}
	}
	return false
}

// visionResult scores the two dimensions separately: whether the image was
// read at all (50) and whether the closing prices were summed correctly (50).
func visionResult(item iq.Question, v QuestionResult, e error) map[string]any {
	return visionResultFor(item, v, e, "")
}

func visionResultFor(item iq.Question, v QuestionResult, e error, model string) map[string]any {
	v.Prompt = "" // 题面只在图上，报告里不再回显文字。
	recognized := e == nil && v.Error == "" && !v.Skipped && iq.NumericAnswer(v.Answer)
	seen := 0
	if recognized {
		seen = 50
	}
	answer := 0
	if item.MaxScore > 0 {
		answer = (v.Earned*50 + item.MaxScore/2) / item.MaxScore
	}
	note := "识图 50 分看图片是否被接受并读出一个整数；答对 50 分按 40 根 K 线收盘价的个位数字之和判分，误差 ±2 记一半。"
	isV2 := hasQuestionTag(item.Tags, "版式:v2-20bar-sum")
	if isV2 {
		if integrity.RequiresVisionAccuracy(model) {
			note = "识图连通 50 分看图片是否被接受并读出整数；精读 50 分按 20 根 K 线收盘价之和判分（全对 50，误差 ≤2 记 40，≤5 记 25）。Claude 5+ / GPT 6+ 旗舰模型两项合计（0–100）全额计入主分（权重 15）。"
		} else {
			note = "识图连通 50 分看图片是否被接受并读出整数；精读 50 分按 20 根 K 线收盘价之和判分（全对 50，误差 ≤2 记 40，≤5 记 25）。主分仅计识图连通性，精读归入能力实测。"
		}
	}
	out := map[string]any{
		"score": seen + answer, "max": 100,
		"recognized": recognized, "recognized_score": seen, "recognized_max": 50,
		"answer_score": answer, "answer_max": 50,
		"correct": v.Earned == item.MaxScore && !v.Skipped,
		"half":    v.Half, "earned": v.Earned, "question_max": item.MaxScore,
		"skipped": v.Skipped, "question": v,
		"note": note,
	}
	if isV2 {
		out["chart_version"] = "v2-20bar-sum"
	}
	if v.Error != "" {
		out["error"] = v.Error
	}
	return out
}

func buildIntegrity(v Verdict, results []QuestionResult, model string, selected map[string]bool) any {
	input := integrity.Inputs{Protocol: gateway.Protocol(model), ThinkingApply: gateway.IsClaude(model), InjectionApply: true}
	if selected != nil {
		input.InjectionApply = selected["injection"]
		input.ThinkingApply = input.ThinkingApply && selected["thinking"]
	}
	if m, ok := v.Injection.(map[string]any); ok {
		if n, ok := asInt(m["score"]); ok {
			input.InjectionScore = &n
		}
	}
	if m, ok := v.Cache.(map[string]any); ok {
		input.CacheApplicable = true
		input.CachePass, _ = asBoolPtr(m["pass"])
	}
	if m, ok := v.Tools.(map[string]any); ok {
		input.ToolsApplicable = true
		input.ToolsPass, _ = asBoolPtr(m["pass"])
	}
	if m, ok := v.Web.(map[string]any); ok {
		input.WebApplicable = m["status"] != "unknown"
		input.WebPass, _ = asBoolPtr(m["pass"])
	}
	if m, ok := v.Thinking.(map[string]any); ok {
		if n, ok := asInt(m["score"]); ok {
			input.ThinkingScore = &n
		}
	}
	stream := false
	streamKnown := false
	for _, result := range results {
		if result.Error == "" {
			streamKnown = true
			stream = result.Metrics.StreamComplete
			break
		}
	}
	if streamKnown {
		input.StreamPass = &stream
	}
	return integrity.Calculate(input)
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
func asBoolPtr(v any) (*bool, bool) {
	if v == nil {
		return nil, false
	}
	b, ok := v.(bool)
	if !ok {
		return nil, false
	}
	return &b, true
}

// iqThinking 给“答题”这一步挑 thinking 配置：Claude 走 adaptive+摘要。
func iqThinking(model string) *gateway.ThinkingConfig {
	if gateway.IsClaude(model) {
		return &gateway.ThinkingConfig{Type: "adaptive", Display: "summarized"}
	}
	return nil
}

func cloneClientIdentity(g gateway.Client) gateway.Client {
	devID, sessID := gateway.NewClientIdentity()
	if strings.TrimSpace(g.ClientDeviceID) == "" {
		g.ClientDeviceID = devID
	}
	g.ClientSessionID = sessID
	return g
}

var visionIntRe = regexp.MustCompile(`-?\d+`)

func parseVisionInt(raw string) (int, bool) {
	slot, tail := iq.ExtractAnswer(raw)
	for _, s := range []string{slot, tail} {
		if strings.TrimSpace(s) == "" {
			continue
		}
		cleaned := strings.NewReplacer(",", "", "，", "", " ", "", "\t", "").Replace(s)
		if ms := visionIntRe.FindAllString(cleaned, -1); len(ms) > 0 {
			pick := ms[0]
			if s == tail && slot == "" {
				pick = ms[len(ms)-1]
			}
			if n, err := strconv.Atoi(pick); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

// visionPlausible verifies that a "recognized" vision reading is not a blind
// out-of-range guess (e.g. replying "42" to a ~2200 v2 20-bar K-line chart).
// Synthetic test fixtures that omit vision.question stay compatible.
func visionPlausible(m map[string]any) bool {
	if earned, ok := asInt(m["earned"]); ok && earned > 0 {
		return true
	}
	var expectedStr, answerStr string
	qEarned := 0
	hasQuestion := false
	switch q := m["question"].(type) {
	case map[string]any:
		hasQuestion = true
		expectedStr, _ = q["expected"].(string)
		answerStr, _ = q["answer"].(string)
		qEarned, _ = asInt(q["earned"])
	case QuestionResult:
		hasQuestion = true
		expectedStr = q.Expected
		answerStr = q.Answer
		qEarned = q.Earned
	}
	if qEarned > 0 {
		return true
	}
	if !hasQuestion {
		return true
	}
	want, err := strconv.Atoi(strings.TrimSpace(expectedStr))
	if err != nil || want <= 0 {
		return true
	}
	got, ok := parseVisionInt(answerStr)
	if !ok {
		return false
	}
	chartVersion, _ := m["chart_version"].(string)
	if chartVersion == "v2-20bar-sum" || want > 360 {
		return math.Abs(float64(got-want)) <= float64(want)*0.25
	}
	return got >= 0 && got <= 360
}

const (
	currentScoringVersion          = "2026-12-14-v12-flagship-vision"
	channelTotalReason             = "渠道真实度总分 100，仅计指纹、注入、工具、联网、思维链、识图连通及原厂/深度协议校验，不因模型原生推理或密图精度扣分；推理与识图精读单独展示在模型能力实测。"
	channelStrictVisionTotalReason = "渠道真实度总分 100，计入指纹、识图能力（含 K 线精读，Claude 5+ / GPT 6+ 必考）、注入、工具、联网、思维链及原厂/深度协议校验；推理表现单独展示在模型能力实测。"
	abilityTotalReason             = "本次仅检测识图与推理，按推理 62% 与识图 38% 合成能力分（满分 100）。"
	capabilityNote                 = "推理表现与 K 线精读反映模型原生能力，不计入渠道真实度总分；仅当缺少数字指纹核验且推理低于 40 分时触发异常预警。"
	capabilityNoteStrictVision     = "推理表现反映模型原生能力，不计入渠道真实度总分（仅当缺少数字指纹核验且推理低于 40 分时触发异常预警）；Claude 5+ / GPT 6+ 旗舰模型的 K 线精读已计入渠道主分。"
)

// CapabilitySummary summarizes native model reasoning & chart-reading ability
// separately from the channel authenticity main score.
type CapabilitySummary struct {
	Score         int    `json:"score"`
	Max           int    `json:"max"`
	IQScore       *int   `json:"iq_score,omitempty"`
	IQComplete    bool   `json:"iq_complete,omitempty"`
	VisionScore   *int   `json:"vision_score,omitempty"`
	VisionRead    *int   `json:"vision_read,omitempty"`
	VisionReadMax int    `json:"vision_read_max,omitempty"`
	LowAlert      bool   `json:"low_alert,omitempty"`
	Note          string `json:"note,omitempty"`
}

func isAbilityOnlySelection(selected map[string]bool) bool {
	if selected == nil {
		return false
	}
	if !selected["iq"] && !selected["vision"] {
		return false
	}
	return !selected["fingerprint"] &&
		!selected["injection"] &&
		!selected["tools"] &&
		!selected["web"] &&
		!selected["thinking"] &&
		!selected["cache"] &&
		!selected["deepseek_official"] &&
		!selected["kimi_kvv"] &&
		!selected["gpt_official"]
}

func buildTotal(v Verdict, model string) integrity.Total {
	return buildTotalFor(v, model, nil)
}

func buildTotalFor(v Verdict, model string, selected map[string]bool) integrity.Total {
	abilityOnly := isAbilityOnlySelection(selected)
	want := func(id string) bool { return selected == nil || selected[id] }

	fpApply := want("fingerprint")
	fpPoints, fpKnown := 0, false
	if m, ok := v.Fingerprint.(map[string]any); ok {
		errText, _ := m["error"].(string)
		if errText == "" {
			basis, _ := m["basis"].(string)
			if basis == "behavioral" {
				// Behavioral fallback has no numeric baseline: exclude it from
				// the weighted channel score instead of awarding a free 10/10.
				fpApply = false
				fpKnown = false
				fpPoints = 0
			} else {
				fpKnown = true
				family, _ := m["family"].(string)
				top, _ := m["top_model"].(string)
				used, _ := asInt(m["used_outputs"])
				// A near-tie between two candidates is not evidence of dilution.
				// Without this guard gpt-6.1-sol and gpt-6-astra, whose endpoints
				// produce near-identical number distributions, marked each other as
				// diluted on roughly one in six live draws.
				lowConfidence, _ := m["low_confidence"].(bool)
				got := integrity.FingerprintFamily(family)
				prob, _ := m["top_prob"].(float64)
				// Only a jointly calibrated numeric baseline that pins a different model
				// outright may cost points. Close candidates, thin samples, and
				// uncalibrated single-provider local references keep the section whole,
				// so it never scores on guesswork.
				confirmed := !lowConfidence && !isUncalibratedRefMap(m) && integrity.Confirmed(basis, prob) &&
					integrity.FingerprintState(model, family, top) != integrity.FingerprintMatch
				if used >= 3 && got != "" && got != "unknown" {
					if confirmed {
						fpPoints = 0
					} else {
						fpPoints = 10
					}
				}
			}
		}
	}
	iqPoints, iqKnown := 0, false
	if m, ok := v.IQ.(map[string]any); ok {
		iqKnown = true
		if n, ok := asInt(m["score"]); ok {
			iqPoints = n
		}
	}
	visionApply := false
	if selected == nil {
		visionApply = v.Vision != nil
	} else {
		visionApply = selected["vision"]
	}
	visionPoints, visionKnown := 0, false
	visionRecognized := false
	if m, ok := v.Vision.(map[string]any); ok {
		visionKnown = true
		errText, _ := m["error"].(string)
		skipped, _ := m["skipped"].(bool)
		if errText == "" {
			if n, ok := asInt(m["score"]); ok {
				visionPoints = n
			}
			if !skipped {
				baseRec := false
				if rec, hasRec := m["recognized"].(bool); hasRec {
					baseRec = rec
				} else if visionPoints >= 50 {
					baseRec = true
				}
				if baseRec && visionPlausible(m) {
					visionRecognized = true
				}
			}
		}
	}
	if !visionApply {
		visionKnown, visionPoints, visionRecognized = false, 0, false
	}
	injApply := true
	injPoints, injKnown := 0, false
	if m, ok := v.Injection.(map[string]any); ok {
		errText, _ := m["error"].(string)
		if errText == "" {
			if n, ok := asInt(m["score"]); ok {
				injKnown = true
				injPoints = n
			} else {
				// An unreliable two-sample fit has no score. Do not turn it
				// into a known 0; leave the section out and reweight.
				injApply = false
			}
		} else {
			injKnown = true
		}
	}
	toolPoints, toolKnown := boolPart(v.Tools)
	webApply, webPoints, webKnown := webPart(v.Web)
	thinkApply := gateway.IsClaude(model)
	thinkPoints, thinkKnown, thinkMax := 0, false, 5
	if thinkApply {
		if m, ok := v.Thinking.(map[string]any); ok {
			thinkKnown = true
			if n, ok := asInt(m["max_score"]); ok && n > 0 {
				thinkMax = n
			}
			errText, _ := m["error"].(string)
			if errText == "" {
				if n, ok := asInt(m["score"]); ok {
					thinkPoints = n
				}
			}
		}
	}
	cacheApply := v.Cache != nil
	cachePoints, cacheKnown := 0, false
	if cacheApply {
		cachePoints, cacheKnown = boolPart(v.Cache)
	}
	if !want("fingerprint") {
		fpApply, fpKnown, fpPoints = false, false, 0
	}
	if !want("iq") {
		iqKnown, iqPoints = false, 0
	}
	if !want("injection") {
		injApply = false
		injKnown, injPoints = false, 0
	}
	if !want("tools") {
		toolKnown, toolPoints = false, 0
	}
	if !want("web") {
		webApply = false
	}
	if !want("thinking") {
		thinkApply = false
	}
	if selected != nil {
		cacheApply = selected["cache"]
		if v.Conversation != nil && v.Cache == nil {
			cacheApply = false
		}
	}
	penalized := antiCheatPenalizedParts(v.AntiCheat)
	if len(penalized) > 0 {
		if penalized["fingerprint"] && want("fingerprint") {
			fpApply, fpKnown, fpPoints = true, true, 0
		}
		if penalized["iq"] && want("iq") {
			iqKnown, iqPoints = true, 0
		}
		if penalized["vision"] && visionApply {
			visionKnown, visionPoints, visionRecognized = true, 0, false
		}
		if penalized["injection"] && want("injection") {
			injApply, injKnown, injPoints = true, true, 0
		}
		if penalized["tools"] && want("tools") {
			toolKnown, toolPoints = true, 0
		}
		if penalized["web"] && want("web") {
			webApply, webKnown, webPoints = true, true, 0
		}
		if penalized["thinking"] && thinkApply {
			thinkKnown, thinkPoints = true, 0
		}
		if penalized["cache"] && cacheApply {
			cacheKnown, cachePoints = true, 0
		}
	}

	var iqPart, visionPart integrity.Part
	strictVision := integrity.RequiresVisionAccuracy(model)
	if abilityOnly {
		iqPart = integrity.Part{Key: "iq", Label: "推理表现", Applicable: want("iq"), Known: iqKnown, Points: iqPoints, MaxPoints: 100, Weight: 24}
		visionPart = integrity.Part{Key: "vision", Label: "识图能力", Applicable: visionApply, Known: visionKnown, Points: visionPoints, MaxPoints: 100, Weight: 15}
	} else {
		if penalized["iq"] && want("iq") {
			iqPart = integrity.Part{Key: "iq", Label: "推理表现", Applicable: true, Known: true, Points: 0, MaxPoints: 100, Weight: 24}
		} else {
			iqPart = integrity.Part{Key: "iq", Label: "推理表现", Applicable: false, Known: false, Points: 0, MaxPoints: 100}
		}
		if strictVision {
			visionAcc := visionPoints
			if !visionRecognized || penalized["vision"] {
				visionAcc = 0
			}
			visionPart = integrity.Part{Key: "vision", Label: "识图能力", Applicable: visionApply, Known: visionKnown, Points: visionAcc, MaxPoints: 100, Weight: 15}
		} else {
			visionConnect := 0
			if visionRecognized {
				visionConnect = 1
			}
			visionPart = integrity.Part{Key: "vision", Label: "识图连通", Applicable: visionApply, Known: visionKnown, Points: visionConnect, MaxPoints: 1, Weight: 8}
		}
	}

	parts := []integrity.Part{
		{Key: "fingerprint", Label: "模型指纹归因", Applicable: fpApply, Known: fpKnown, Points: fpPoints, MaxPoints: 10},
		iqPart,
		visionPart,
		{Key: "injection", Label: "注入大小", Applicable: injApply, Known: injKnown, Points: injPoints, MaxPoints: 10},
		{Key: "tools", Label: "工具调用", Applicable: want("tools"), Known: toolKnown, Points: toolPoints, MaxPoints: 1},
		{Key: "web", Label: "联网检测", Applicable: webApply, Known: webKnown, Points: webPoints, MaxPoints: 1},
		{Key: "thinking", Label: "思维链回传", Applicable: thinkApply, Known: thinkKnown, Points: thinkPoints, MaxPoints: thinkMax},
		{Key: "cache", Label: "缓存读写", Applicable: cacheApply, Known: cacheKnown, Points: cachePoints, MaxPoints: 1},
	}
	parts = append(parts, claudeChannelParts(v, model, want("thinking"), penalized)...)
	parts = append(parts, deepseekChannelParts(v, model, selected)...)
	parts = append(parts, kimiChannelParts(v, model, selected)...)
	parts = append(parts, gptChannelParts(v, model, selected)...)
	total := integrity.Compose(parts)
	if abilityOnly {
		total.Mode = "ability"
		total.Reason = abilityTotalReason
	} else {
		total.Mode = "channel"
		if strictVision && visionApply {
			total.Reason = channelStrictVisionTotalReason
		} else {
			total.Reason = channelTotalReason
		}
	}
	return total
}

func buildCapability(v Verdict, model string, selected map[string]bool) *CapabilitySummary {
	want := func(id string) bool { return selected == nil || selected[id] }
	var iqScore *int
	iqComplete := false
	iqErrored := false
	if want("iq") {
		if m, ok := v.IQ.(map[string]any); ok {
			if c, ok := m["complete"].(bool); ok {
				iqComplete = c
			}
			iqErrored = iqQuestionsErrored(m["per_question"])
			if n, ok := asInt(m["score"]); ok {
				if n < 0 {
					n = 0
				}
				if n > 100 {
					n = 100
				}
				iqScore = &n
			}
		}
	}
	var visionScore *int
	var visionRead *int
	visionReadMax := 0
	if want("vision") {
		if m, ok := v.Vision.(map[string]any); ok {
			errText, _ := m["error"].(string)
			if n, ok := asInt(m["score"]); ok {
				if errText != "" {
					n = 0
				}
				if n < 0 {
					n = 0
				}
				if n > 100 {
					n = 100
				}
				visionScore = &n
			}
			if ans, ok := asInt(m["answer_score"]); ok {
				if errText != "" {
					ans = 0
				}
				if ans < 0 {
					ans = 0
				}
				visionReadMax = 50
				if am, ok := asInt(m["answer_max"]); ok && am > 0 {
					visionReadMax = am
				}
				if ans > visionReadMax {
					ans = visionReadMax
				}
				visionRead = &ans
			}
		}
	}
	if iqScore == nil && visionScore == nil {
		return nil
	}
	score := 0
	switch {
	case iqScore != nil && visionScore != nil:
		score = int(math.Round(float64((*iqScore)*24+(*visionScore)*15) / 39.0))
	case iqScore != nil:
		score = *iqScore
	default:
		score = *visionScore
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	fpConfirmedMatch := false
	if !antiCheatPenalizedParts(v.AntiCheat)["fingerprint"] {
		if m, ok := v.Fingerprint.(map[string]any); ok {
			errText, _ := m["error"].(string)
			basis, _ := m["basis"].(string)
			lowConfidence, _ := m["low_confidence"].(bool)
			used, _ := asInt(m["used_outputs"])
			family, _ := m["family"].(string)
			top, _ := m["top_model"].(string)
			got := integrity.FingerprintFamily(family)
			if errText == "" && basis == "numeric" && !lowConfidence && used >= 3 &&
				got != "" && got != "unknown" && strings.TrimSpace(top) != "" &&
				integrity.FingerprintState(model, family, top) == integrity.FingerprintMatch {
				fpConfirmedMatch = true
			}
		}
	}
	flagshipIQCollapse := isFlagshipGPTReasoning(model) && iqScore != nil && iqComplete && !iqErrored && *iqScore < 60
	lowAlert := flagshipIQCollapse || (iqScore != nil && *iqScore < 40 && !iqErrored && !fpConfirmedMatch)
	capNote := capabilityNote
	if integrity.RequiresVisionAccuracy(model) && visionScore != nil {
		capNote = capabilityNoteStrictVision
	}
	return &CapabilitySummary{
		Score:         score,
		Max:           100,
		IQScore:       iqScore,
		IQComplete:    iqComplete,
		VisionScore:   visionScore,
		VisionRead:    visionRead,
		VisionReadMax: visionReadMax,
		LowAlert:      lowAlert,
		Note:          capNote,
	}
}

func isFlagshipGPTReasoning(model string) bool {
	if !integrity.RequiresVisionAccuracy(model) || integrity.ModelFamily(model) != "gpt" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, light := range []string{"-mini", "-nano", "-chat", "-instant", "-lite", "-flash"} {
		if strings.HasSuffix(lower, light) || strings.Contains(lower, light+"-") {
			return false
		}
	}
	return true
}

func iqQuestionsErrored(raw any) bool {
	total, errored := 0, 0
	check := func(skipped bool, errText string) {
		if skipped {
			return
		}
		total++
		if strings.TrimSpace(errText) != "" {
			errored++
		}
	}
	switch list := raw.(type) {
	case []QuestionResult:
		for _, q := range list {
			check(q.Skipped, q.Error)
		}
	case []map[string]any:
		for _, q := range list {
			skipped, _ := q["skipped"].(bool)
			errText, _ := q["error"].(string)
			check(skipped, errText)
		}
	case []any:
		for _, item := range list {
			switch q := item.(type) {
			case QuestionResult:
				check(q.Skipped, q.Error)
			case map[string]any:
				skipped, _ := q["skipped"].(bool)
				errText, _ := q["error"].(string)
				check(skipped, errText)
			}
		}
	}
	return total > 0 && errored*2 > total
}

func boolPart(v any) (int, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return 0, false
	}
	if errText, _ := m["error"].(string); errText != "" {
		return 0, true
	}
	pass, ok := asBoolPtr(m["pass"])
	if !ok || pass == nil {
		return 0, true
	}
	if *pass {
		return 1, true
	}
	return 0, true
}

func webPart(v any) (bool, int, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return true, 0, false
	}
	status, _ := m["status"].(string)
	protocol, _ := m["protocol"].(string)
	_, hasPass := asBoolPtr(m["pass"])
	if !hasPass && (status == "unsupported" || (protocol == "deepseek_search" && status == "unknown")) {
		return false, 0, false
	}
	if status == "unknown" && !hasPass && protocol == "chat" {
		return false, 0, false
	}
	points, known := boolPart(v)
	return true, points, known
}

// questionImages hands Q10's rendered chart to the gateway.
func questionImages(q iq.Question) []gateway.Image {
	if len(q.ImagePNG) == 0 {
		return nil
	}
	return []gateway.Image{{MIME: "image/png", Data: q.ImagePNG}}
}

// unsupportedImage recognises an upstream that rejects inline images, so the
// vision item is scored "not applicable" instead of nulling the whole IQ
// section on text-only models.
// shortcut: keyword match on the 400/422 detail; revisit if upstreams start
// returning structured error codes.
func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func unsupportedImage(msg string) bool {
	lower := strings.ToLower(msg)
	if !strings.Contains(lower, "http 400") && !strings.Contains(lower, "http 422") {
		return false
	}
	for _, kw := range []string{"image", "vision", "multimodal", "图片"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
