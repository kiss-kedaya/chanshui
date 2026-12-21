package inject

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
	"math"
	"sort"
	"strings"
	"time"
)

type Point struct {
	N     int `json:"n"`
	Input int `json:"input"`
	Total int `json:"total"`
	Write int `json:"write,omitempty"`
	Read  int `json:"read,omitempty"`
}

type ProbeDiag struct {
	SSEOK     bool   `json:"sse_ok"`
	SSEFrames int    `json:"sse_frames"`
	StreamErr string `json:"stream_error,omitempty"`
}

type Result struct {
	Inj         int        `json:"inj"`
	Slope       float64    `json:"slope"`
	Points      []Point    `json:"points"`
	CacheHeader string     `json:"cache_header"`
	Via         string     `json:"via"`
	Probe       *ProbeDiag `json:"probe,omitempty"`
	R2          *float64   `json:"r2"`
	MaxResidual *float64   `json:"max_residual"`
	Reliable    bool       `json:"reliable"`
	Score       *int       `json:"score"`
	MaxScore    int        `json:"max_score"`
	Note        string     `json:"note"`
	Mode        string     `json:"mode,omitempty"`
	Threshold   int        `json:"threshold,omitempty"`
	Nominal     int        `json:"nominal,omitempty"`
}

const (
	gptNominal       = 1024
	gptCleanDeadzone = 24
)

var BackoffDelay = 2 * time.Second
var retryDelay = time.Millisecond
var gptWarmDelay = 1200 * time.Millisecond

func InjectionScore(n int) int {
	switch {
	case n < 50:
		return 10
	case n <= 1000:
		return 8
	case n <= 3000:
		return 6
	case n <= 6000:
		return 4
	case n <= 10000:
		return 2
	default:
		return 0
	}
}

// Measure deliberately does not use cachecheck. Injection is two independent
// prompts so cache reads/writes cannot distort the offset estimate. Cache
// validation is a separate three-turn probe in internal/cachecheck.
func Measure(ctx context.Context, gw gateway.Client, model string, timeout ...int) (Result, error) {
	seconds := 0
	if len(timeout) > 0 {
		seconds = timeout[0]
	}
	if gateway.IsClaude(model) {
		return measureClaudeThreshold(ctx, gw, model, seconds)
	}
	if gateway.IsGPTCacheModel(model) {
		return measureGPTThreshold(ctx, gw, model, seconds)
	}
	points := make([]Point, 0, 2)
	var lastErr error
	for _, units := range []int{1, 800} {
		// A separated corpus keeps the two samples on a stable tokenizer path.
		// Repeating "A" without separators is often merged into a few BPE tokens.
		prompt := strings.TrimSpace(strings.Repeat("x ", units))
		m, err := gw.CallMessages(ctx, gateway.CallRequest{
			Model: model, Prompt: prompt,
			MaxTokens: 64, TimeoutSeconds: seconds, Validate: func(m gateway.Metrics) error {
				total := m.InputTokens + m.CacheCreation5m + m.CacheCreation1h + m.CacheRead
				if !m.UsagePresent || m.InputTokens < 0 || total <= 0 {
					return fmt.Errorf("missing token usage")
				}
				return nil
			},
		})
		if err != nil {
			lastErr = fmt.Errorf("units=%d: %w", units, err)
			break
		}
		if m.Err != "" {
			lastErr = fmt.Errorf("units=%d: %s", units, m.Err)
			break
		}
		points = append(points, Point{N: len(prompt), Input: m.InputTokens, Total: m.InputTokens + m.CacheCreation5m + m.CacheCreation1h + m.CacheRead, Write: m.CacheCreation5m + m.CacheCreation1h})
		gw.PinProtocol(m.Protocol)
	}
	r := Result{Points: points, MaxScore: 10, Note: "两次独立采样估计固定开销。"}
	if len(points) != 2 {
		return r, fmt.Errorf("注入采样不足：%d/2 有效；%v", len(points), lastErr)
	}
	if points[0].Input+points[0].Write == 0 && points[1].Input+points[1].Write == 0 {
		r.Reliable = false
		r.Note += " 输入全部计为缓存，无法拟合。"
		return r, nil
	}
	var raw int
	r.Slope, raw = fit(points)
	r.Reliable = r.Slope > 0 && r.Slope <= 4 && raw >= 0 && raw <= 100000
	if r.Reliable {
		r.Inj = raw
		score := InjectionScore(r.Inj)
		r.Score = &score
	} else {
		r.Note += " 样本异常，不计分。"
	}
	return r, nil
}

// Claude routes can add a hidden system prefix and deduct it from usage, so
// the old two-sample intercept sees zero. The cache write threshold is the
// billable prefix needed to reach the provider minimum: 0.8/5m first writes at
// 512; 1.2/1h first writes near 368 because about 144 hidden tokens are not
// billed. Measure the first writing prefix and subtract it from the nominal.
func measureClaudeThreshold(ctx context.Context, gw gateway.Client, model string, seconds int) (Result, error) {
	nominal := claudeNominal(model)
	r := Result{MaxScore: 10, Mode: "cache_threshold", Nominal: nominal, Note: "Claude 按缓存首写阈值反推隐藏前缀。"}
	lo, hi, maxHi := 0, 200, 2400
	if nominal >= 4096 {
		hi, maxHi = 1500, 4800
	} else if nominal >= 2048 {
		hi = 600
	}
	// Pre-generate one polymorphic architecture RFC per run so binary-search
	// probes scale monotonically (~22 bytes per rep) without static phrase repetition.
	baseDoc := polygen.TechDoc((maxHi * 22 / 4) + 128)
	points := []Point{}
	probe := func(reps int) (int, error) {
		nonce := polygen.RandomHex(8)
		text := claudeProbeText(baseDoc, nonce, reps)
		m, err := gw.CallMessages(ctx, gateway.CallRequest{
			Model: model, Prompt: "Reply OK", MaxTokens: 4, TimeoutSeconds: seconds,
			System: []gateway.SystemBlock{{Text: text, CacheControl: &gateway.CacheControl{}}},
		})
		if err != nil {
			return 0, err
		}
		if m.Err != "" {
			return 0, fmt.Errorf("%s", m.Err)
		}
		write := m.CacheCreation5m + m.CacheCreation1h
		points = append(points, Point{N: len(text), Input: m.InputTokens, Total: m.InputTokens + write + m.CacheRead, Write: write})
		return write, nil
	}
	wrote, err := probe(hi)
	if err != nil {
		return r, err
	}
	for wrote == 0 && hi < maxHi {
		lo, hi = hi, hi*2
		if hi > maxHi {
			hi = maxHi
		}
		wrote, err = probe(hi)
		if err != nil {
			return r, err
		}
	}
	if wrote == 0 {
		sort.Slice(points, func(i, j int) bool { return points[i].N < points[j].N })
		if len(points) >= 2 && points[len(points)-1].N > points[0].N {
			fallbackPts := []Point{points[0], points[len(points)-1]}
			fb := Result{
				Points:   fallbackPts,
				MaxScore: 10,
				Nominal:  nominal,
				Note:     fmt.Sprintf("两次独立采样估计固定开销（Claude 上游未建立 %d 缓存首写，已自动回退线性拟合）。", nominal),
			}
			if fallbackPts[0].Input+fallbackPts[0].Write == 0 && fallbackPts[1].Input+fallbackPts[1].Write == 0 {
				fb.Reliable = false
				fb.Note += " 输入全部计为缓存，无法拟合。"
				return fb, nil
			}
			var raw int
			fb.Slope, raw = fit(fallbackPts)
			fb.Reliable = fb.Slope > 0 && fb.Slope <= 4 && raw >= 0 && raw <= 100000
			if fb.Reliable {
				if gw.ClaudeCodeMimic {
					raw -= gateway.DefaultClaudeMimicSystemTokens
					if raw < 0 {
						raw = 0
					}
					fb.Note += " 已扣除兼容模拟固定系统提示开销。"
				}
				fb.Inj = raw
				score := InjectionScore(fb.Inj)
				fb.Score = &score
			} else {
				fb.Note += " 样本异常，不计分。"
			}
			return fb, nil
		}
		r.Points = points
		return r, fmt.Errorf("Claude 缓存首写未建立：前缀已到 %d 字符", hi)
	}
	threshold := wrote
	for lo+1 < hi {
		mid := (lo + hi) / 2
		w, e := probe(mid)
		if e != nil {
			return r, e
		}
		if w > 0 {
			hi, threshold = mid, w
		} else {
			lo = mid
		}
	}
	sort.Slice(points, func(i, j int) bool { return points[i].N < points[j].N })
	r.Points = points
	r.Threshold = threshold
	hidden := nominal - threshold
	if hidden < 8 {
		hidden = 0
	}
	mimicOffset := 0
	if gw.ClaudeCodeMimic {
		mimicOffset = gateway.DefaultClaudeMimicSystemTokens
	}
	if visible, ok := estimateVisibleInjection(points, nominal, lo == 0, mimicOffset, 0.27); ok && visible > hidden {
		r.Mode = "visible_injection"
		r.Inj = visible
		score := InjectionScore(visible)
		r.Score = &score
		r.Reliable = true
		pMin := points[0]
		r.Note = fmt.Sprintf("Claude 探针最短请求（%d 字符）总输入已达 %d token（首写 %d），实测注入约 %d token。", pMin.N, pMin.Total, threshold, visible)
		if mimicOffset > 0 {
			r.Note += " 已扣除兼容模拟固定系统提示开销。"
		}
		return r, nil
	}
	r.Inj = hidden
	score := InjectionScore(hidden)
	r.Score = &score
	r.Reliable = true
	r.Note = fmt.Sprintf("Claude 按缓存首写阈值反推：首写 %d token，名义门槛 %d，隐藏 %d。", threshold, nominal, hidden)
	return r, nil
}

// measureGPTThreshold locates the 1,024-token prompt-caching activation point
// for OpenAI/Codex models. It supports both single-shot cache reporting (write
// or immediate read) and two-shot warm-read confirmation, short-circuits large
// visible billed injections in 2 requests, and gracefully falls back to
// two-sample linear regression when an upstream never activates caching.
func measureGPTThreshold(ctx context.Context, gw gateway.Client, model string, seconds int) (Result, error) {
	r := Result{MaxScore: 10, Mode: "cache_threshold", Nominal: gptNominal, Note: "GPT 按缓存首写/首读阈值反推隐藏前缀。"}
	promptCacheKey := randomCacheKey()
	// Pre-generate one polymorphic architecture RFC per run (covering up to 840 reps * 12 bytes = 10,080 bytes).
	baseDoc := polygen.TechDoc(840*3 + 128)
	effort := gptProbeEffort(model)
	points := make([]Point, 0, 12)
	recordPoint := func(pt Point) {
		for i := len(points) - 1; i >= 0; i-- {
			if points[i].N == pt.N {
				points[i] = pt
				return
			}
		}
		points = append(points, pt)
	}
	probeWithTag := func(reps int, warm bool, nonce, warmPrompt string) (Point, bool, error) {
		text := gptProbeText(baseDoc, nonce, reps)
		prompt := "Reply OK-1"
		if warm {
			prompt = warmPrompt
		}
		m, err := gw.CallMessages(ctx, gateway.CallRequest{
			Model:                 model,
			Prompt:                prompt,
			MaxTokens:             16,
			Stream:                true,
			Effort:                effort,
			SuppressDefaultEffort: true,
			PromptCacheKey:        promptCacheKey,
			TimeoutSeconds:        seconds,
			System:                []gateway.SystemBlock{{Text: text, CacheControl: &gateway.CacheControl{}}},
			Validate: func(m gateway.Metrics) error {
				total := gptPointTotal(m)
				if !m.UsagePresent || m.InputTokens < 0 || total <= 0 {
					return fmt.Errorf("missing token usage")
				}
				return nil
			},
		})
		if err != nil {
			return Point{}, false, err
		}
		if m.Err != "" {
			return Point{}, false, fmt.Errorf("%s", m.Err)
		}
		gw.PinProtocol(m.Protocol)
		write := m.CacheCreation5m + m.CacheCreation1h
		pt := Point{
			N:     len(text),
			Input: m.InputTokens,
			Total: gptPointTotal(m),
			Write: write,
			Read:  m.CacheRead,
		}
		triggered := write > 0 || m.CacheRead > 0
		return pt, triggered, nil
	}
	probe := func(reps int, warm bool, nonce string) (Point, bool, error) {
		return probeWithTag(reps, warm, nonce, "Reply OK-2")
	}

	// Stage 1: short baseline (p0) + initial high probe (reps=420, ~1,270 tokens).
	nonce0 := randomHex()
	p0, p0Trig, err := probe(0, false, nonce0)
	if err != nil {
		return r, err
	}
	recordPoint(p0)

	nonceHi := randomHex()
	pHiCold, pHiColdTrig, err := probe(420, false, nonceHi)
	if err != nil {
		r.Points = points
		return r, err
	}
	recordPoint(pHiCold)

	// Pool-hop guard: if p0 and pHiCold landed on heterogeneous accounts,
	// re-probe p0 once with the same prompt_cache_key to realign baseline.
	slope, intercept := fit([]Point{p0, pHiCold})
	if slope <= 0 || slope > 1.8 {
		retryNonce := randomHex()
		if p0Retry, p0RetryTrig, retryErr := probe(0, false, retryNonce); retryErr == nil {
			if s2, i2 := fit([]Point{p0Retry, pHiCold}); s2 > 0 && s2 <= 1.8 {
				p0, p0Trig, nonce0 = p0Retry, p0RetryTrig, retryNonce
				slope, intercept = s2, i2
				recordPoint(p0)
			}
		}
	}

	// Fast-path 1: large visible billed injection (>= 1,024 tokens) stops in 2 requests.
	if p0.Total >= gptNominal && slope > 0 && slope <= 1.8 && intercept >= 200 {
		sort.Slice(points, func(i, j int) bool { return points[i].N < points[j].N })
		score := InjectionScore(intercept)
		return Result{
			Inj:       intercept,
			Slope:     slope,
			Points:    points,
			Reliable:  true,
			Score:     &score,
			MaxScore:  10,
			Mode:      "visible_injection",
			Threshold: p0.Total,
			Nominal:   gptNominal,
			Note:      fmt.Sprintf("GPT 探针最短请求（%d 字符）总输入已达 %d token，实测可见注入约 %d token。", p0.N, p0.Total, intercept),
		}, nil
	}

	// Detect cache activation mode: floor hit, single-shot, two-shot warm read,
	// or non-caching fallback.
	twoShot := false
	activeHi := 420
	hitFloor := p0Trig
	bestPt := pHiCold
	hiBoundTotal := pHiCold.Total

	switch {
	case p0Trig:
		activeHi = 0
		bestPt = p0
	case pHiColdTrig:
		twoShot = false
		activeHi = 420
		bestPt = pHiCold
	default:
		triggered := false
		if pHiCold.Total >= gptNominal+64 {
			if err := waitContext(ctx, gptWarmDelay); err != nil {
				r.Points = points
				return r, err
			}
			pHiWarm, pHiWarmTrig, err := probe(420, true, nonceHi)
			if err != nil {
				r.Points = points
				return r, err
			}
			if pHiWarmTrig {
				recordPoint(pHiWarm)
				twoShot = true
				activeHi = 420
				bestPt = pHiWarm
				if pHiWarm.Total > hiBoundTotal {
					hiBoundTotal = pHiWarm.Total
				}
				triggered = true
			}
		} else {
			// Tokenizer compressed reps=420 below ~1,088 tokens; expand to reps=840
			// once before concluding caching is inactive.
			nonceHi2 := randomHex()
			pHi2Cold, pHi2ColdTrig, err := probe(840, false, nonceHi2)
			if err != nil {
				r.Points = points
				return r, err
			}
			if pHi2ColdTrig {
				recordPoint(pHi2Cold)
				twoShot = false
				activeHi = 840
				bestPt = pHi2Cold
				if pHi2Cold.Total > hiBoundTotal {
					hiBoundTotal = pHi2Cold.Total
				}
				triggered = true
			} else {
				if err := waitContext(ctx, gptWarmDelay); err != nil {
					r.Points = points
					return r, err
				}
				pHi2Warm, pHi2WarmTrig, err := probe(840, true, nonceHi2)
				if err != nil {
					r.Points = points
					return r, err
				}
				if pHi2WarmTrig {
					recordPoint(pHi2Warm)
					twoShot = true
					activeHi = 840
					bestPt = pHi2Warm
					if pHi2Warm.Total > hiBoundTotal {
						hiBoundTotal = pHi2Warm.Total
					}
					triggered = true
				}
			}
		}
		if !triggered {
			// Fast-path 2: non-caching relay gracefully falls back to two-sample linear fit.
			fallbackPts := []Point{p0, pHiCold}
			fb := Result{
				Points:   fallbackPts,
				MaxScore: 10,
				Note:     "两次独立采样估计固定开销（上游未触发 1,024 缓存门槛，已自动回退线性拟合）。",
			}
			if fallbackPts[0].Input+fallbackPts[0].Write == 0 && fallbackPts[1].Input+fallbackPts[1].Write == 0 {
				fb.Reliable = false
				fb.Note += " 输入全部计为缓存，无法拟合。"
				return fb, nil
			}
			var raw int
			fb.Slope, raw = fit(fallbackPts)
			fb.Reliable = fb.Slope > 0 && fb.Slope <= 4 && raw >= 0 && raw <= 100000
			if fb.Reliable {
				fb.Inj = raw
				score := InjectionScore(fb.Inj)
				fb.Score = &score
			} else {
				fb.Note += " 样本异常，不计分。"
			}
			return fb, nil
		}
	}

	// Stage 2: binary search for the earliest cache-triggering prefix.
	lo, hi := 0, activeHi
	gap := 4
	if twoShot {
		gap = 8
	}
	for hi-lo > gap {
		mid := (lo + hi) / 2
		midNonce := randomHex()
		pMid, trig, err := probe(mid, false, midNonce)
		if err != nil {
			r.Points = points
			return r, err
		}
		if twoShot && !trig {
			if err := waitContext(ctx, gptWarmDelay); err != nil {
				r.Points = points
				return r, err
			}
			pMidWarm, trigWarm, err := probe(mid, true, midNonce)
			if err != nil {
				r.Points = points
				return r, err
			}
			if !trigWarm && pMidWarm.Total >= gptNominal {
				if err := waitContext(ctx, gptWarmDelay); err != nil {
					r.Points = points
					return r, err
				}
				if pMidWarm2, trigWarm2, err2 := probeWithTag(mid, true, midNonce, "Reply OK-3"); err2 == nil && trigWarm2 {
					pMidWarm, trigWarm = pMidWarm2, trigWarm2
				}
			}
			pMid, trig = pMidWarm, trigWarm
		}
		// Pool-hop guard: skip anomalous mid-search points and converge early
		// rather than letting heterogeneous upstream accounts poison the bounds.
		if pMid.Total+16 < p0.Total || pMid.Total > hiBoundTotal+500 {
			break
		}
		recordPoint(pMid)
		if trig {
			hi = mid
			bestPt = pMid
		} else {
			lo = mid
		}
	}

	// If every positive probe triggered and the threshold sits near zero, recheck
	// reps=0 once to confirm a >=1,024 hidden prefix on fresh warm caches.
	if !hitFloor && lo == 0 && hi > 0 && bestPt.Total < 200 {
		if p0Recheck, p0RecheckTrig, err := probe(0, twoShot, nonce0); err == nil && p0RecheckTrig {
			recordPoint(p0Recheck)
			hi = 0
			bestPt = p0Recheck
			hitFloor = true
		}
	}

	// Stage 3: merge hidden-prefix inference with moderate visible-injection check.
	sort.Slice(points, func(i, j int) bool { return points[i].N < points[j].N })
	r.Points = points
	threshold := bestPt.Total
	r.Threshold = threshold
	hidden := gptNominal - threshold
	if hidden < gptCleanDeadzone {
		hidden = 0
	}
	floorSuffix := ""
	if (hitFloor || lo == 0) && threshold < 200 {
		if bestPt.Read > gptNominal && bestPt.Read-threshold > hidden {
			hidden = bestPt.Read - threshold
		}
		floorSuffix = " 隐藏前缀已达或超过 1,024 token。"
	}
	if visible, ok := estimateVisibleInjection(points, gptNominal, hitFloor || lo == 0, 0, 0.25); ok && visible > hidden {
		r.Mode = "visible_injection"
		r.Inj = visible
		score := InjectionScore(visible)
		r.Score = &score
		r.Reliable = true
		pMin := points[0]
		r.Note = fmt.Sprintf("GPT 探针最短请求（%d 字符）总输入已达 %d token（首触 %d），实测可见注入约 %d token。", pMin.N, pMin.Total, threshold, visible)
		return r, nil
	}
	r.Inj = hidden
	score := InjectionScore(hidden)
	r.Score = &score
	r.Reliable = true
	r.Note = fmt.Sprintf("GPT 按缓存首写/首读阈值反推：首触 %d token，名义门槛 %d，隐藏 %d。", threshold, gptNominal, hidden) + floorSuffix
	return r, nil
}

func randomCacheKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	}
	return randomHex() + randomHex()
}

func sliceDocByBytes(doc string, targetBytes int) string {
	if targetBytes <= 0 || doc == "" {
		return ""
	}
	if targetBytes >= len(doc) {
		return doc
	}
	cut := targetBytes
	limit := cut + 24
	if limit > len(doc) {
		limit = len(doc)
	}
	for cut < limit && doc[cut] != ' ' && doc[cut] != '\n' {
		cut++
	}
	return strings.TrimRight(doc[:cut], " \t")
}

func claudeProbeText(baseDoc, nonce string, reps int) string {
	header := "Ref: " + nonce
	if reps <= 0 {
		return header
	}
	return header + "\n\n" + sliceDocByBytes(baseDoc, reps*22)
}

func gptProbeText(baseDoc, nonce string, reps int) string {
	header := "Ref: " + nonce
	if reps <= 0 {
		return header
	}
	return header + "\n\n" + sliceDocByBytes(baseDoc, reps*12)
}

func gptPointTotal(m gateway.Metrics) int {
	write := m.CacheCreation5m + m.CacheCreation1h
	// Compatible APIs normally count cached_tokens inside input_tokens. If a
	// relay deducts a hidden prefix from input_tokens while still leaking the
	// full cached_tokens read count, RawInputTokens preserves the billed input.
	if m.RawInputTokens > 0 && m.CacheRead > m.RawInputTokens && write == 0 {
		return m.RawInputTokens
	}
	return m.InputTokens + write + m.CacheRead
}

func gptProbeEffort(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	for _, prefix := range []string{"gpt-6", "o1", "o3", "o4"} {
		if strings.HasPrefix(m, prefix) {
			return "low"
		}
	}
	return ""
}

func randomHex() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

func waitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// estimateVisibleInjection detects relays that prepend a large billed
// system/context prefix (counted inside input + cache_read + cache_write),
// where cache_threshold alone would compute nominal - threshold < 0 and clamp
// to 0. Clean routes have ~15-50 tokens of protocol overhead, so a 200-token
// threshold avoids false positives while reliably catching visible injection.
func estimateVisibleInjection(points []Point, nominal int, hitFloor bool, mimicOffset int, fallbackSlope float64) (int, bool) {
	if len(points) == 0 {
		return 0, false
	}
	pMin := points[0]
	pMax := points[len(points)-1]
	visible := 0
	fitted := false
	if len(points) >= 2 && pMax.N > pMin.N {
		slope, intercept := fit([]Point{pMin, pMax})
		if slope > 0 && slope <= 1.2 {
			if intercept > 0 {
				visible = intercept
			}
			fitted = true
		}
	}
	if !fitted {
		minEst := -1
		for _, p := range points {
			expected := int(math.Round(float64(p.N)*fallbackSlope)) + 20
			est := p.Total - expected
			if minEst < 0 || est < minEst {
				minEst = est
			}
		}
		if minEst > 0 {
			visible = minEst
		}
	}
	if mimicOffset > 0 {
		visible -= mimicOffset
		if visible < 0 {
			visible = 0
		}
	}
	if visible >= 200 || (hitFloor && pMin.Total >= nominal+mimicOffset && visible >= 50) {
		return visible, true
	}
	return 0, false
}

func claudeNominal(model string) int {
	return gateway.ClaudeMinCacheTokens(model)
}

func fit(points []Point) (float64, int) {
	if len(points) != 2 || points[1].N == points[0].N {
		return 0, 0
	}
	x1, x2 := float64(points[0].N), float64(points[1].N)
	y1, y2 := float64(points[0].Total), float64(points[1].Total)
	slope := (y2 - y1) / (x2 - x1)
	intercept := y1 - slope*x1
	return slope, int(math.Round(intercept))
}
