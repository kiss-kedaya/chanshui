package cachecheck

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	cacheSlack                = 64
	implicitBlockJitterSlack  = 128
	promptCacheMissBlockSlack = 256 + cacheSlack
	cacheTurns                = 6
	longReadOnlyMinTurns      = 10
	longReadOnlyMinHitRate    = 0.85
)

type Sample struct {
	Index          int      `json:"index"`
	PrefixHash     string   `json:"prefix_sha256,omitempty"`
	Read           int      `json:"read"`
	Write          int      `json:"write"`
	Input          int      `json:"input"`
	Output         int      `json:"output"`
	Total          int      `json:"total"`
	ReadReported   bool     `json:"read_reported"`
	WriteReported  bool     `json:"write_reported"`
	InputReported  bool     `json:"input_reported"`
	OutputReported bool     `json:"output_reported"`
	Attempts       int      `json:"attempts"`
	HitRate        *float64 `json:"hit_rate"`
	PromptChars    int      `json:"prompt_chars"`
	Messages       int      `json:"messages"`
	RequestHash    string   `json:"request_sha256,omitempty"`
	Error          string   `json:"error,omitempty"`
}
type Transition struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Expected int   `json:"expected_read"`
	Actual   int   `json:"actual_read"`
	Delta    int   `json:"delta"`
	Pass     *bool `json:"pass"`
}
type Result struct {
	Status            string       `json:"status"`
	Pass              *bool        `json:"pass"`
	Reason            string       `json:"reason"`
	First             *Sample      `json:"first"`
	Second            *Sample      `json:"second"`
	Third             *Sample      `json:"third"`
	Samples           []Sample     `json:"samples"`
	Transitions       []Transition `json:"transitions"`
	Expected          int          `json:"expected_read"`
	Actual            int          `json:"actual_read"`
	Delta             int          `json:"delta"`
	Protocol          string       `json:"protocol"`
	ThirdReadRatio    *float64     `json:"third_read_ratio"`
	ThirdReadBaseline int          `json:"third_read_baseline"`
	TotalRead         int          `json:"total_read"`
	TotalOutput       int          `json:"total_output"`
	PrefixHash        string       `json:"prefix_sha256"`
	RetriesObserved   bool         `json:"retries_observed"`
}

func chainRate(read, baseline int) *float64 {
	if baseline <= 0 || read < 0 {
		return nil
	}
	v := math.Round(float64(read)/float64(baseline)*10000) / 100
	return &v
}
func sample(m gateway.Metrics, index int) Sample {
	total := m.InputTokens + m.CacheRead + m.CacheCreation5m + m.CacheCreation1h
	s := Sample{Index: index, Read: m.CacheRead, Write: m.CacheCreation5m + m.CacheCreation1h, Input: m.InputTokens, Output: m.OutputTokens, Total: total, ReadReported: m.CacheReadReported, WriteReported: m.CacheWriteReported, InputReported: m.UsagePresent, Attempts: m.Attempts}
	s.OutputReported = m.OutputReported
	return s
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// IsPagedPromptCacheHit reports whether read is a monotonic exact page-floor
// hit for an implicit paged KV cache (256-token or 512-token KV pages, such as
// Moonshot/Kimi 256-token blocks or DeepSeek shared 3FS 512-token L2 blocks).
// Callers MUST gate this strictly to prompt_cache_miss_tokens providers so
// explicit cache-breakpoint providers (Anthropic) and non-paged gateways never
// bypass under-read checks.
func IsPagedPromptCacheHit(read, prevRead, expected int) bool {
	if read <= 0 || expected <= 0 || read < prevRead || read > expected {
		return false
	}
	for _, page := range [...]int{256, 512} {
		if read%page == 0 && read == (expected/page)*page {
			return true
		}
	}
	return false
}

// FromMetrics checks a serial conversation. When every sample reports cache
// read and none reports cache write, the last-round rate is read divided by
// that round's total input. A positive last read passes. A zero last read is
// 0% and does not pass. Missing write is never treated as zero in a mixed
// chain. When writes are reported, the pass condition stays the last read
// versus the previous read+write, within 64 tokens, and that ratio is 100%
// only when the two sides match.
func FromMetrics(metrics []gateway.Metrics, prefixHash, protocol string, retriesObserved bool) Result {
	r := Result{Status: "unknown", Protocol: protocol, PrefixHash: prefixHash, RetriesObserved: retriesObserved, Samples: []Sample{}, Transitions: []Transition{}}
	for i, m := range metrics {
		s := sample(m, i+1)
		if m.Err != "" {
			s.Error = m.Err
		}
		r.Samples = append(r.Samples, s)
	}
	if len(r.Samples) == 0 {
		r.Reason = "没有完成缓存请求。"
		return r
	}
	for i := 1; i < len(r.Samples); i++ {
		prev := r.Samples[i-1]
		if prev.Error != "" || r.Samples[i].Error != "" || !prev.ReadReported || !prev.WriteReported || !r.Samples[i].ReadReported {
			continue
		}
		r.Samples[i].HitRate = chainRate(r.Samples[i].Read, prev.Read+prev.Write)
	}
	r.First = &r.Samples[0]
	if len(r.Samples) > 1 {
		r.Second = &r.Samples[1]
	}
	if len(r.Samples) > 2 {
		r.Third = &r.Samples[2]
	}
	for _, s := range r.Samples {
		r.TotalRead += s.Read
		r.TotalOutput += s.Output
	}
	if len(r.Samples) < 2 {
		r.Reason = "缓存对话不足两轮，无法验证衔接。"
		return r
	}
	if readOnlySamples(r.Samples) {
		return finishReadOnly(r)
	}
	prev := r.Samples[len(r.Samples)-2]
	last := r.Samples[len(r.Samples)-1]
	if prev.ReadReported && prev.WriteReported {
		r.ThirdReadBaseline = prev.Read + prev.Write
	}
	if last.Error == "" && last.ReadReported && prev.ReadReported && prev.WriteReported {
		r.ThirdReadRatio = chainRate(last.Read, prev.Read+prev.Write)
	}
	implicitZeroWrite := true
	for _, s := range r.Samples {
		if s.Write > 0 {
			implicitZeroWrite = false
			break
		}
	}
	promptCacheMissChain := false
	sawPromptCacheMiss := false
	sawExplicitWrite := false
	for _, m := range metrics {
		if m.Err != "" {
			continue
		}
		if m.PromptCacheMissReported {
			sawPromptCacheMiss = true
		} else if m.CacheWriteReported {
			sawExplicitWrite = true
		}
	}
	if sawPromptCacheMiss && !sawExplicitWrite {
		promptCacheMissChain = true
	}
	var link *Transition
	peakWarmRead := 0
	for i := 0; i+1 < len(r.Samples); i++ {
		a, b := r.Samples[i], r.Samples[i+1]
		if a.Error == "" && a.ReadReported && a.Read > peakWarmRead {
			peakWarmRead = a.Read
		}
		tr := Transition{From: i + 1, To: i + 2, Expected: a.Read + a.Write, Actual: b.Read, Delta: b.Read - a.Read - a.Write}
		if a.Error == "" && b.Error == "" && a.ReadReported && a.WriteReported && b.ReadReported && tr.Expected > 0 {
			pass := absInt(tr.Delta) <= cacheSlack
			// Implicit-caching providers (e.g. OpenAI Responses reporting
			// cache_write_tokens: 0) step cached_tokens in 128-token
			// increments as turns accumulate, without reporting cache writes.
			// Forward growth within the prior turn's total prompt is valid cache
			// progression; on Responses, a single-block (-128) tail-boundary
			// jitter that stays within one block of peak warm read and retains
			// >=90% of the cached prefix is also valid, while larger drops,
			// multi-block erosion, or fabricated reads above prior total still fail.
			if !pass && implicitZeroWrite && tr.Delta > 0 && a.Total > 0 && b.Read <= a.Total+cacheSlack && (b.Total == 0 || b.Read <= b.Total+cacheSlack) {
				pass = true
			}
			if !pass && implicitZeroWrite && protocol == "responses" &&
				tr.Delta < 0 && tr.Delta >= -implicitBlockJitterSlack &&
				b.Read > 0 && b.Read*10 >= tr.Expected*9 &&
				(peakWarmRead == 0 || (b.Read >= peakWarmRead-implicitBlockJitterSlack && b.Read*10 >= peakWarmRead*9)) &&
				(b.Total == 0 || b.Read <= b.Total+cacheSlack) {
				pass = true
			}
			// DeepSeek-style implicit block-paged KV caches report uncached tail
			// tokens via prompt_cache_miss_tokens (not explicit cache_write
			// breakpoints) and advance prompt_cache_hit_tokens in 64/128/256/512-token
			// KV pages. A monotonic hit chain whose uncached tail stays within one
			// KV page (+64 slack, or exact 256/512-token page floor) without
			// over-reading or dropping is valid.
			if !pass && promptCacheMissChain &&
				b.Read > 0 &&
				tr.Delta <= cacheSlack &&
				(b.Total == 0 || b.Read <= b.Total+cacheSlack) {
				if (b.Read >= a.Read-cacheSlack && tr.Delta >= -promptCacheMissBlockSlack) ||
					IsPagedPromptCacheHit(b.Read, a.Read, tr.Expected) {
					pass = true
				}
			}
			tr.Pass = &pass
		}
		r.Transitions = append(r.Transitions, tr)
		link = &r.Transitions[len(r.Transitions)-1]
	}
	if link != nil {
		r.Expected = link.Expected
		r.Actual = link.Actual
		r.Delta = link.Delta
	}
	fieldsOK := prev.Error == "" && last.Error == "" && r.Samples[0].ReadReported && prev.ReadReported && prev.WriteReported && last.ReadReported
	if !fieldsOK || link == nil || link.Pass == nil {
		if prev.Error == "" && last.Error == "" && prev.ReadReported && prev.WriteReported && last.ReadReported && prev.Read+prev.Write == 0 {
			r.Reason = "上一轮缓存读和写都是 0，前缀没有进缓存。常见原因是前缀低于缓存门槛，或接口没有接住缓存断点。"
			return r
		}
		r.Reason = "读写字段不齐或上一轮缓存量为 0，无法验证衔接；缺失字段不按 0。"
		return r
	}
	// Some Responses gateways do not report the first cache read until the
	// third turn, and warm implicit-cache chains can cross the next 128-token
	// bucket on the final turn. Find growth across the chain rather than
	// requiring it specifically on turn two.
	grew := false
	initial := r.Samples[0].Read
	grewEnd := len(r.Samples) - 1
	if implicitZeroWrite || promptCacheMissChain {
		grewEnd = len(r.Samples)
	}
	for _, s := range r.Samples[1:grewEnd] {
		if s.Error == "" && s.ReadReported && s.WriteReported && s.Read+s.Write > initial+cacheSlack {
			grew = true
			break
		}
	}
	if !grew {
		fail := false
		r.Pass = &fail
		r.Status = "mismatch"
		r.Reason = "缓存链没有建立：后续轮次没有比首轮多出一段可复用缓存。"
		return r
	}
	evicted := false
	for i := 1; i < len(r.Samples)-1; i++ {
		s := r.Samples[i]
		if s.Error != "" || !s.ReadReported || !s.WriteReported {
			continue
		}
		if s.Read == 0 && s.Write > cacheSlack {
			evicted = true
			break
		}
	}
	if evicted {
		fail := false
		r.Pass = &fail
		r.Status = "mismatch"
		r.Reason = "缓存链在中间轮次整段丢失：该轮读取为 0，缓存被当成新前缀重新写入。末轮命中不能掩盖中途换路或换号。"
		return r
	}
	if promptCacheMissChain {
		for i := 0; i < len(r.Transitions)-1; i++ {
			if r.Transitions[i].Pass != nil && !*r.Transitions[i].Pass {
				fail := false
				r.Pass = &fail
				r.Status = "mismatch"
				r.Reason = "缓存链在中间轮次出现读取回退或未接续，疑似中途换路或换号。"
				if r.RetriesObserved {
					r.Reason += " 本组发生重试，首次成功样本可能不是冷缓存；重试用量未计入样本命中率。"
				}
				return r
			}
		}
	}
	r.Pass = link.Pass
	r.Status = "mismatch"
	r.Reason = "上一轮读加写与末轮读相差超过 64 token。末轮缓存率是末轮读取除以上一轮读加写。"
	if *link.Pass {
		r.Status = "pass"
		if implicitZeroWrite && link.Delta > cacheSlack {
			r.Reason = "上游未报缓存写入（隐式缓存）；末轮缓存读取向前增长且未超前轮总输入，验证通过。"
		} else if implicitZeroWrite && protocol == "responses" && link.Delta < -cacheSlack {
			r.Reason = "上游未报缓存写入（隐式缓存）；末轮缓存读取在单块（128 token）粒度内轻微回落且保留率 ≥90%，验证通过。"
		} else if promptCacheMissChain && link.Delta < -cacheSlack {
			r.Reason = "上游按块对齐隐式缓存（prompt_cache_miss_tokens）；末轮缓存读取单调衔接且未命中尾块在单块粒度内，验证通过。"
		} else {
			r.Reason = "上一轮读加写与末轮读相差不超过 64 token。末轮缓存率是末轮读取除以上一轮读加写，相等为 100%。"
		}
	}
	if r.RetriesObserved {
		r.Reason += " 本组发生重试，首次成功样本可能不是冷缓存；重试用量未计入样本命中率。"
	}
	return r
}

func readOnlySamples(samples []Sample) bool {
	if len(samples) < 2 {
		return false
	}
	reportedReads := 0
	for _, s := range samples {
		if s.Error != "" || s.WriteReported {
			return false
		}
		if s.ReadReported {
			reportedReads++
			if s.Read < 0 {
				return false
			}
		} else if s.Read != 0 {
			return false
		}
	}
	return reportedReads >= 2
}

func finishReadOnly(r Result) Result {
	for i := range r.Samples {
		s := &r.Samples[i]
		if !s.ReadReported {
			s.HitRate = nil
			continue
		}
		if s.Total > 0 {
			s.HitRate = chainRate(s.Read, s.Total)
			continue
		}
		zero := 0.0
		s.HitRate = &zero
	}
	r.First = &r.Samples[0]
	if len(r.Samples) > 1 {
		r.Second = &r.Samples[1]
	}
	if len(r.Samples) > 2 {
		r.Third = &r.Samples[2]
	}
	last := r.Samples[len(r.Samples)-1]
	baseline := 0
	for i := len(r.Samples) - 2; i >= 0; i-- {
		if r.Samples[i].ReadReported {
			baseline = r.Samples[i].Read
			break
		}
	}
	r.ThirdReadBaseline = baseline
	r.Expected = baseline
	r.Actual = last.Read
	r.Delta = last.Read - baseline
	r.Transitions = r.Transitions[:0]
	for i := 0; i+1 < len(r.Samples); i++ {
		a, b := r.Samples[i], r.Samples[i+1]
		tr := Transition{From: i + 1, To: i + 2, Actual: b.Read}
		if a.ReadReported {
			tr.Expected = a.Read
		}
		tr.Delta = b.Read - tr.Expected
		if a.Error == "" && b.Error == "" && b.ReadReported && !a.WriteReported && !b.WriteReported {
			pass := b.Read > 0 && (tr.Expected == 0 || absInt(tr.Delta) <= cacheSlack)
			tr.Pass = &pass
		}
		r.Transitions = append(r.Transitions, tr)
	}
	if last.Total > 0 {
		r.ThirdReadRatio = chainRate(last.Read, last.Total)
	} else {
		zero := 0.0
		r.ThirdReadRatio = &zero
	}
	type readOnlyDrop struct {
		index    int
		prevWarm int
	}
	firstWarm := -1
	prevWarm := 0
	var drops []readOnlyDrop
	var warmRead, warmTotal int
	for i, s := range r.Samples {
		if !s.ReadReported {
			continue
		}
		if firstWarm < 0 {
			if s.Read > 0 {
				firstWarm = i
				prevWarm = s.Read
				warmRead += s.Read
				warmTotal += s.Total
			}
			continue
		}
		warmRead += s.Read
		warmTotal += s.Total
		if s.Read == 0 || (prevWarm > 0 && s.Read*4 < prevWarm*3) {
			drops = append(drops, readOnlyDrop{index: i, prevWarm: prevWarm})
		} else {
			prevWarm = s.Read
		}
	}
	pass := false
	switch {
	case firstWarm < 0 || last.Read <= 0:
		r.Status = "mismatch"
		r.Reason = "上游没有回传缓存写入，末轮读取为 0，缓存率按 0% 记，未通过。"
	case len(drops) == 0:
		pass = true
		r.Status = "pass"
		r.Reason = "上游没有回传缓存写入；按读取链验证，后续轮次稳定读到缓存。末轮缓存率 = 末轮读取 ÷ 末轮总输入，缺写字段不按 0。"
	case len(drops) == 1 && len(r.Samples) >= longReadOnlyMinTurns:
		d := drops[0]
		nextIdx := d.index + 1
		nextRehit := nextIdx < len(r.Samples) &&
			r.Samples[nextIdx].ReadReported &&
			r.Samples[nextIdx].Read > 0 &&
			r.Samples[nextIdx].Read*4 >= d.prevWarm*3
		overallHitRate := 0.0
		if warmTotal > 0 {
			overallHitRate = float64(warmRead) / float64(warmTotal)
		}
		if nextRehit && overallHitRate >= longReadOnlyMinHitRate {
			pass = true
			r.Status = "pass"
			r.Reason = fmt.Sprintf("上游没有回传缓存写入；长对话（%d 轮）整体缓存命中率 %.1f%%（≥85%%），第 %d 轮单次分片抖动后下一轮立即重新命中，按通过处理。", len(r.Samples), overallHitRate*100, d.index+1)
		} else {
			r.Status = "mismatch"
			r.Reason = "上游没有回传缓存写入，缓存链中途掉片且未满足长对话单次抖动容忍条件，未通过。"
		}
	default:
		r.Status = "mismatch"
		r.Reason = fmt.Sprintf("上游没有回传缓存写入，缓存链中途出现 %d 次读取骤降或归零，未通过。", len(drops))
	}
	r.Pass = &pass
	if r.RetriesObserved {
		r.Reason += " 检测发生过重试，首次成功回包可能不再进缓存；缓存率未因重试被改写。"
	}
	return r
}

type Collection struct {
	Result  Result
	Metrics []gateway.Metrics
	Units   []int
}

var gemini3PointReleaseRe = regexp.MustCompile(`(?i)(?:^|[/\]])gemini-3\.\d+(?:-|$)`)

func prefixSentences(model string) int {
	// Opus 4.6 / Opus 4.5 / Haiku 4.5 require 4,096 tokens to activate prompt
	// caching; 360 sentences (~4,600+ tokens on older tokenizers) clears 4,096.
	// Models with <=2,048 minimum clear their threshold with 170 sentences.
	if gateway.IsClaude(model) && gateway.ClaudeMinCacheTokens(model) >= 4096 {
		return 360
	}
	if gemini3PointReleaseRe.MatchString(model) {
		return 530
	}
	return 170
}

func cacheSystemText(n int) string {
	return polygen.TechDoc(n * 14)
}

func cacheTurnPrompt(i int) string {
	return fmt.Sprintf("Continue the same document. Do not rewrite earlier turns. Reply with only noted-%d.", i+1)
}

func replayAnswer(answer string) string {
	answer = strings.TrimSpace(answer)
	if i := strings.IndexByte(answer, '\n'); i >= 0 {
		answer = strings.TrimSpace(answer[:i])
	}
	if answer == "" {
		return "noted"
	}
	if utf8.RuneCountInString(answer) <= 80 {
		return answer
	}
	runes := []rune(answer)
	return string(runes[:80])
}

// MarkConversation pins the gateway's sticky-session hash to the first user
// turn while letting the cached prefix grow: the permanent anchor must stay on
// the same text every turn, otherwise the routing key follows the sliding
// breakpoint and the gateway re-selects an account mid-chain.
func MarkConversation(q *gateway.CallRequest) {
	mark := &gateway.CacheControl{}
	if len(q.System) > 0 {
		q.System[0].CacheControl = mark
	}
	q.PromptCacheControl = mark
	for i := range q.History {
		if q.History[i].Role == "user" {
			q.History[i].CacheControl = mark
			break
		}
	}
	for i := len(q.History) - 1; i >= 0; i-- {
		if q.History[i].Role == "user" {
			q.History[i].CacheControl = mark
			break
		}
	}
}

func newPromptCacheKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// Collect runs six serial chat turns. The system document stays byte-identical.
// Each later turn replays the earlier user and assistant lines, the same way an
// agent continues a thread. Anthropic breakpoints sit on the system block, the
// previous user line, and the new user line. No one-hour TTL is sent.
func Collect(ctx context.Context, c gateway.Client, model string, timeout int) (Collection, error) {
	col := Collection{Metrics: make([]gateway.Metrics, 0, cacheTurns), Units: make([]int, 0, cacheTurns)}
	systemText := cacheSystemText(prefixSentences(model))
	sum := sha256.Sum256([]byte(systemText))
	prefixHash := hex.EncodeToString(sum[:])
	protocol := c.ProtocolFor(model)
	promptCacheKey := newPromptCacheKey()
	var shapes []Sample
	var history []gateway.ConversationMessage
	finish := func() {
		col.Result = FromMetrics(col.Metrics, prefixHash, protocol, hasRetry(col.Metrics))
		for i, shape := range shapes {
			if i >= len(col.Result.Samples) {
				break
			}
			col.Result.Samples[i].PromptChars = shape.PromptChars
			col.Result.Samples[i].Messages = shape.Messages
			col.Result.Samples[i].RequestHash = shape.RequestHash
			col.Result.Samples[i].PrefixHash = shape.PrefixHash
		}
		if len(col.Result.Samples) > 0 {
			col.Result.First = &col.Result.Samples[0]
		}
		if len(col.Result.Samples) > 1 {
			col.Result.Second = &col.Result.Samples[1]
		}
		if len(col.Result.Samples) > 2 {
			col.Result.Third = &col.Result.Samples[2]
		}
	}
	for i := 0; i < cacheTurns; i++ {
		prompt := cacheTurnPrompt(i)
		hist := append([]gateway.ConversationMessage(nil), history...)
		q := gateway.CallRequest{
			Model:          model,
			Prompt:         prompt,
			MaxTokens:      512,
			Stream:         protocol == "responses",
			TimeoutSeconds: timeout,
			Validate:       validateSample,
			System:         []gateway.SystemBlock{{Text: systemText}},
			History:        hist,
		}
		if protocol == "messages" {
			MarkConversation(&q)
		} else if protocol == "responses" {
			q.PromptCacheKey = promptCacheKey
		}
		m, e := c.CallMessages(ctx, q)
		if e != nil {
			m.Err = e.Error()
		}
		if m.Err == "" {
			if e = validateSample(m); e != nil {
				m.Err = e.Error()
			}
		}
		col.Metrics = append(col.Metrics, m)
		visible := systemText + "\n" + prompt
		for _, item := range hist {
			visible += "\n" + item.Content
		}
		hash := sha256.Sum256([]byte(visible))
		prefix := systemText
		if len(hist) > 0 {
			prefix = systemText + "\n" + strings.Join(historyTexts(hist), "\n")
		}
		ph := sha256.Sum256([]byte(prefix))
		shapes = append(shapes, Sample{PromptChars: len(visible), Messages: len(hist) + 1, RequestHash: hex.EncodeToString(hash[:]), PrefixHash: hex.EncodeToString(ph[:])})
		col.Units = append(col.Units, len(visible))
		if m.Err != "" {
			finish()
			col.Result.Reason = "缓存请求未完成，保留已完成样本；不把缺失样本当成0。"
			return col, fmt.Errorf("第%d次缓存请求：%s", i+1, m.Err)
		}
		if i == 0 {
			protocol = m.Protocol
			c.PinProtocol(m.Protocol)
		}
		history = append(history, gateway.ConversationMessage{Role: "user", Content: prompt}, gateway.ConversationMessage{Role: "assistant", Content: replayAnswer(m.Answer)})
	}
	finish()
	return col, nil
}

func historyTexts(history []gateway.ConversationMessage) []string {
	out := make([]string, 0, len(history))
	for _, item := range history {
		out = append(out, item.Content)
	}
	return out
}

func Measure(ctx context.Context, c gateway.Client, model string, timeout int) (Result, error) {
	collection, err := Collect(ctx, c, model, timeout)
	return collection.Result, err
}

func validateSample(m gateway.Metrics) error {
	if !m.UsagePresent || m.InputTokens < 0 || m.CacheRead < 0 || m.CacheCreation5m < 0 || m.CacheCreation1h < 0 || m.OutputTokens < 0 {
		return fmt.Errorf("上游缺少有效 token 用量")
	}
	if strings.TrimSpace(m.Answer) == "" || m.StopReason == "max_tokens" {
		return fmt.Errorf("上游确认文本为空或被截断")
	}
	return nil
}

func hasRetry(metrics []gateway.Metrics) bool {
	for _, m := range metrics {
		if m.Attempts > 1 {
			return true
		}
	}
	return false
}
