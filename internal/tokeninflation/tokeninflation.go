package tokeninflation

import (
	"context"
	"fmt"
	"math"
	mathrand "math/rand"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

const (
	MethodName   = "multiturn_conservation_v2"
	MethodNameV1 = "deepseek_heuristic_v1"
	FormulaDoc   = "T1 极简锚点（Hi）分离固定开销；T2→T3 纯回声（OK）由上游分词器直测输出守恒；T4 族别标定语料校验输入倍率（含切号复核）"

	// Legacy exported thresholds retained for compatibility alongside explicit
	// v2 per-dimension thresholds.
	ElevatedPct        = 20.0
	InflatedPct        = 35.0
	PayloadElevatedPct = 20.0
	PayloadInflatedPct = 35.0
	EchoElevatedPct    = 25.0
	EchoInflatedPct    = 40.0

	// Empirically calibrated framing & safety constants.
	anchorUserTokens     = 1
	echoFramingTokens    = 6
	payloadFramingTokens = 8
	minEchoVisibleDelta  = 60
	poolHopCacheMargin   = 200
	generateEchoCapRunes = 8000
	payloadCycles        = 5
	confirmCycles        = 3

	// Calibrated tok/char rates on full 16-sentence englishCorpus cycles
	// (empirically derived from live probes and kedaya-112 SQLite medians).
	rateGPT          = 0.178
	rateDeepSeek     = 0.177
	rateClaudeLegacy = 0.200
	rateClaudeNew    = 0.331
	rateGenericBPE   = 0.190
)

// Natural plain-English prose sentences (16 sentences, 1,657 chars per full
// cycle). Full-cycle permutations keep exact character distribution constant
// across runs so tokenizer calibration variance collapses to ~0 while random
// ordering plus a neutral reference tag prevents static cache/hash cheating.
var englishCorpus = []string{
	"Harbor winds carried the scent of pine across the quiet pier while ferries waited for morning passengers.",
	"Engineers checked every pressure valve along the coastal pipeline before opening the main transfer gate.",
	"Fresh rain settled the dust along the mountain trail as hikers paused beside an old stone shelter.",
	"Automated weather buoys transmitted barometric readings every ten minutes to the regional research station.",
	"Small timber bridges linked the orchards to the valley road where market wagons gathered before sunrise.",
	"Signal lanterns flickered along the breakwater while distant cargo vessels adjusted course for deep water.",
	"Archive clerks cataloged ledger entries by season, noting rainfall totals and harvest dates in neat columns.",
	"Solar arrays on the western ridge generated steady output throughout the crisp afternoon sky.",
	"Botanists recorded blossom timing across twelve hillside plots to compare spring warming trends over decades.",
	"Railway crews inspected track joints and ballast drainage after the sudden overnight cloudburst passed.",
	"Local bakers stacked warm sourdough loaves on cedar shelves before unlocking the corner shop doors.",
	"Geologists mapped layered sandstone cliffs along the dry canyon floor using lightweight portable scanners.",
	"Migratory cranes circled slowly above the reed marsh before descending toward shallow silver pools.",
	"Dockworkers coiled heavy hemp ropes beside painted crates waiting for the afternoon coastal freighter.",
	"Librarians restored fragile coastal charts inside climate controlled rooms lit by soft indirect lamps.",
	"Astronomers aligned optical mirrors on the plateau as dry desert air cooled rapidly after sunset.",
}

var topicPrompts = []string{
	"a quiet coastal harbor waking up before sunrise",
	"a mountain valley railway station during early autumn",
	"a botanical garden conservatory after a brief afternoon rain",
	"a riverside market town preparing for its seasonal harvest",
	"an island lighthouse keeper logging changing ocean weather",
	"a hillside observatory watching clear winter skies",
}

// Round records one turn in the continuous multi-turn token conservation probe.
type Round struct {
	Index                  int      `json:"index"`
	Range                  string   `json:"range"`
	TargetInput            int      `json:"target_input"`
	TargetOutput           int      `json:"target_output"`
	InputChars             int      `json:"input_chars"`
	EstimatedInput         int      `json:"estimated_input"`
	ReportedInput          int      `json:"reported_input"`
	InputReported          bool     `json:"input_reported"`
	InputRatio             *float64 `json:"input_ratio"`
	InputInflationPct      *float64 `json:"input_inflation_pct"`
	DeltaEstimatedInput    int      `json:"delta_estimated_input,omitempty"`
	DeltaReportedInput     int      `json:"delta_reported_input,omitempty"`
	DeltaInputInflationPct *float64 `json:"delta_input_inflation_pct,omitempty"`
	OutputChars            int      `json:"output_chars"`
	EstimatedOutput        int      `json:"estimated_output"`
	ReportedOutput         int      `json:"reported_output"`
	OutputReported         bool     `json:"output_reported"`
	ThinkingTokens         int      `json:"thinking_tokens,omitempty"`
	HiddenReasoning        bool     `json:"hidden_reasoning,omitempty"`
	OutputRatio            *float64 `json:"output_ratio"`
	OutputInflationPct     *float64 `json:"output_inflation_pct"`
	CacheRead              int      `json:"cache_read,omitempty"`
	CacheWrite             int      `json:"cache_write,omitempty"`
	Ms                     int64    `json:"ms"`
	Error                  string   `json:"error,omitempty"`

	// v2 fields (omitempty so legacy v1 reports stay untouched).
	Role                   string `json:"role,omitempty"`
	ThinkingTokensReported bool   `json:"thinking_tokens_reported,omitempty"`
	HasReasoningBlock      bool   `json:"has_reasoning_block,omitempty"`
	ReasoningUnattributed  bool   `json:"reasoning_unattributed,omitempty"`
	PoolHop                bool   `json:"pool_hop,omitempty"`
	FirstByteMs            int64  `json:"first_byte_ms,omitempty"`
}

// Result is the verdict stored under verdict.token_inflation (non-scoring).
type Result struct {
	Status                 string   `json:"status"`
	Reason                 string   `json:"reason"`
	Method                 string   `json:"method"`
	Formula                string   `json:"formula"`
	Protocol               string   `json:"protocol,omitempty"`
	TotalEstimatedInput    int      `json:"total_estimated_input"`
	TotalReportedInput     int      `json:"total_reported_input"`
	InputInflationPct      *float64 `json:"input_inflation_pct"`
	DeltaInputInflationPct *float64 `json:"delta_input_inflation_pct,omitempty"`
	TotalEstimatedOutput   int      `json:"total_estimated_output"`
	TotalReportedOutput    int      `json:"total_reported_output"`
	OutputInflationPct     *float64 `json:"output_inflation_pct"`
	MaxInputInflationPct   *float64 `json:"max_input_inflation_pct,omitempty"`
	MaxOutputInflationPct  *float64 `json:"max_output_inflation_pct,omitempty"`
	Rounds                 []Round  `json:"rounds"`
	Note                   string   `json:"note"`
	Error                  string   `json:"error,omitempty"`

	// v2 structured multi-turn conservation fields.
	TokenizerFamily          string   `json:"tokenizer_family,omitempty"`
	CalibratedRate           float64  `json:"calibrated_rate,omitempty"`
	FixedOverhead            *int     `json:"fixed_overhead,omitempty"`
	EchoVisibleTokens        *int     `json:"echo_visible_tokens,omitempty"`
	EchoReportedOutput       *int     `json:"echo_reported_output,omitempty"`
	EchoThinkingTokens       *int     `json:"echo_thinking_tokens,omitempty"`
	EchoEffectiveOutput      *int     `json:"echo_effective_output,omitempty"`
	EchoOutputInflationPct   *float64 `json:"echo_output_inflation_pct,omitempty"`
	EchoStatus               string   `json:"echo_status,omitempty"`
	PayloadExpectedInput     *int     `json:"payload_expected_input,omitempty"`
	PayloadReportedDelta     *int     `json:"payload_reported_delta,omitempty"`
	PayloadInputInflationPct *float64 `json:"payload_input_inflation_pct,omitempty"`
	PayloadStatus            string   `json:"payload_status,omitempty"`
	PoolHopDetected          bool     `json:"pool_hop_detected,omitempty"`
	ConfirmTurnUsed          bool     `json:"confirm_turn_used,omitempty"`
	EffortUsed               string   `json:"effort_used,omitempty"`
}

// EstimateTokens estimates token count following DeepSeek's documented rule:
// 1 English/ASCII character ≈ 0.3 token, 1 Chinese/CJK character ≈ 0.6 token.
// Retained as a backwards-compatible helper and conservative short-text bound.
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	var total float64
	for _, r := range text {
		if isCJK(r) {
			total += 0.6
		} else {
			total += 0.3
		}
	}
	n := int(math.Round(total))
	if n < 1 {
		return 1
	}
	return n
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0x3040 && r <= 0x30FF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func stripProvider(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	return m
}

func hasPrefixBoundary(s, prefix string) bool {
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	if len(s) == len(prefix) {
		return true
	}
	next := s[len(prefix)]
	return next == '-' || next == '.' || next == '_'
}

func containsTokenBoundary(s, token string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		leftOK := pos == 0 || s[pos-1] == '-' || s[pos-1] == '_' || s[pos-1] == '/'
		end := pos + len(token)
		rightOK := end == len(s) || s[end] == '-' || s[end] == '_'
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isClaudeLegacy(m string) bool {
	norm := strings.ReplaceAll(m, ".", "-")
	if strings.HasPrefix(norm, "claude-2") ||
		strings.HasPrefix(norm, "claude-3") ||
		strings.HasPrefix(norm, "claude-instant") {
		return true
	}
	if norm == "claude-opus-4" || norm == "claude-sonnet-4" || norm == "claude-haiku-4" {
		return true
	}
	for _, prefix := range []string{
		"claude-opus-4-2025",
		"claude-sonnet-4-2025",
		"claude-haiku-4-2025",
	} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	for _, tok := range []string{
		"opus-4-0", "opus-4-1", "opus-4-5", "opus-4-6",
		"sonnet-4-0", "sonnet-4-1", "sonnet-4-5", "sonnet-4-6",
		"haiku-4-0", "haiku-4-5",
		"4-0-opus", "4-1-opus", "4-5-opus", "4-6-opus",
		"4-0-sonnet", "4-1-sonnet", "4-5-sonnet", "4-6-sonnet",
		"4-5-haiku",
	} {
		if containsTokenBoundary(norm, tok) {
			return true
		}
	}
	return false
}

func calibrateFamily(model string) (string, float64) {
	m := stripProvider(model)
	if strings.HasPrefix(m, "gpt-") ||
		strings.HasPrefix(m, "chatgpt-") ||
		strings.HasPrefix(m, "codex-") ||
		hasPrefixBoundary(m, "o1") ||
		hasPrefixBoundary(m, "o3") ||
		hasPrefixBoundary(m, "o4") {
		return "gpt", rateGPT
	}
	if gateway.IsDeepSeek(model) || strings.HasPrefix(m, "deepseek") {
		return "deepseek", rateDeepSeek
	}
	if gateway.IsClaude(model) || strings.HasPrefix(m, "claude") {
		if isClaudeLegacy(m) {
			return "claude_legacy", rateClaudeLegacy
		}
		return "claude_new", rateClaudeNew
	}
	return "generic_bpe", rateGenericBPE
}

func initialEffortForModel(model string) string {
	m := stripProvider(model)
	if gateway.IsDeepSeek(model) || strings.HasPrefix(m, "deepseek") {
		return "none"
	}
	if strings.HasPrefix(m, "gpt-6") ||
		strings.HasPrefix(m, "codex-") ||
		hasPrefixBoundary(m, "o1") ||
		hasPrefixBoundary(m, "o3") ||
		hasPrefixBoundary(m, "o4") {
		return "low"
	}
	if strings.HasPrefix(m, "gpt-5") {
		return "none"
	}
	return ""
}

func isReasoningCapableModel(model string) bool {
	m := stripProvider(model)
	norm := strings.ReplaceAll(m, ".", "-")
	if hasPrefixBoundary(norm, "o1") ||
		hasPrefixBoundary(norm, "o3") ||
		hasPrefixBoundary(norm, "o4") ||
		strings.HasPrefix(norm, "gpt-5") ||
		strings.HasPrefix(norm, "gpt-6") ||
		strings.HasPrefix(norm, "codex-") {
		return true
	}
	if strings.Contains(norm, "thinking") || strings.Contains(norm, "reasoner") || strings.Contains(norm, "deepseek-r1") {
		return true
	}
	if gateway.IsClaude(model) || strings.HasPrefix(norm, "claude") {
		if !isClaudeLegacy(m) {
			return true
		}
	}
	for _, prefix := range []string{"gemini-2-5", "gemini-3", "gemini-4", "grok-3-mini", "grok-4", "qwq", "kimi-k2-5"} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return false
}

func estimateWithRateFloat(text string, rate float64) float64 {
	if text == "" {
		return 0
	}
	cjkRate := rate * 2.0
	if cjkRate < 0.6 {
		cjkRate = 0.6
	}
	var total float64
	for _, r := range text {
		if isCJK(r) {
			total += cjkRate
		} else {
			total += rate
		}
	}
	return total
}

func estimateWithRate(text string, rate float64) int {
	if text == "" {
		return 0
	}
	n := int(math.Round(estimateWithRateFloat(text, rate)))
	if n < 1 {
		return 1
	}
	return n
}

func estimateMessagesDelta(msgs []gateway.ConversationMessage, rate float64, framingPerTurn int) int {
	var total float64
	for _, msg := range msgs {
		total += estimateWithRateFloat(msg.Content, rate)
	}
	turns := (len(msgs) + 1) / 2
	if turns < 1 {
		turns = 1
	}
	n := int(math.Round(total)) + turns*framingPerTurn
	if n < 1 {
		return 1
	}
	return n
}

func buildCalibratedPayload(cycles int, rng *mathrand.Rand) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Reference code: %08x.\n\n", rng.Uint32())
	n := len(englishCorpus)
	for c := 0; c < cycles; c++ {
		if c > 0 {
			b.WriteByte(' ')
		}
		perm := rng.Perm(n)
		for i, idx := range perm {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(englishCorpus[idx])
		}
	}
	b.WriteString("\n\nReply with one word: OK.")
	return b.String()
}

func trimRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Noted."
	}
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func intPtr(v int) *int {
	return &v
}

func floatPtr(v float64) *float64 {
	return &v
}

func calcRatioAndPct(reported, estimated int) (*float64, *float64) {
	if estimated <= 0 {
		return nil, nil
	}
	ratio := round4(float64(reported) / float64(estimated))
	pct := round1((float64(reported) - float64(estimated)) / float64(estimated) * 100)
	return &ratio, &pct
}

func calcPct(reported, estimated int) *float64 {
	if estimated <= 0 {
		return nil
	}
	pct := round1((float64(reported) - float64(estimated)) / float64(estimated) * 100)
	return &pct
}

func formatSignedPct(p *float64) string {
	if p == nil {
		return "—"
	}
	if *p >= 0 {
		return fmt.Sprintf("+%.1f%%", *p)
	}
	return fmt.Sprintf("%.1f%%", *p)
}

func messagesStats(msgs []gateway.ConversationMessage, rate float64) (chars int, est int) {
	var total float64
	for _, msg := range msgs {
		chars += utf8.RuneCountInString(msg.Content)
		total += estimateWithRateFloat(msg.Content, rate)
	}
	est = int(math.Round(total))
	if chars > 0 && est < 1 {
		est = 1
	}
	return chars, est
}

type turnRecord struct {
	roundIdx   int
	answerText string
	sentCount  int
}

// Run executes the multi-turn conservation token inflation check (4 standard
// turns: anchor, generate, echo, payload, plus a conditional confirm turn when
// the payload delta looks anomalous or hopped across pool accounts).
func Run(ctx context.Context, gw gateway.Client, model string, timeout ...int) (Result, error) {
	rng := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	seconds := 0
	if len(timeout) > 0 {
		seconds = timeout[0]
	}
	return RunWithRand(ctx, gw, model, seconds, rng)
}

// RunWithRand is the deterministic entry point used by tests.
func RunWithRand(ctx context.Context, gw gateway.Client, model string, timeoutSeconds int, rng *mathrand.Rand) (Result, error) {
	if rng == nil {
		rng = mathrand.New(mathrand.NewSource(1))
	}
	family, rate := calibrateFamily(model)
	res := Result{
		Status:          "unknown",
		Method:          MethodName,
		Formula:         FormulaDoc,
		TokenizerFamily: family,
		CalibratedRate:  rate,
		Rounds:          make([]Round, 0, 5),
		Note:            "采用多轮守恒校验：T1 极简锚点（Hi）分离固定系统开销，T2→T3 纯回声（OK）由上游分词器直测输出守恒，T4 按族别标定语料检测输入倍率（疑似异常自动补发 T5 复核），暂不计入总分。",
	}

	topic := topicPrompts[rng.Intn(len(topicPrompts))]
	var history []gateway.ConversationMessage
	var records []turnRecord
	var prevValid *Round
	prevSentCount := 0
	pinnedEffort := initialEffortForModel(model)
	effortPinned := false
	var lastErr error

	runTurn := func(index int, role string, prompt string, maxTokens int, targetOut int, fallbackAssistant string, echoCap int, framing int) (roundIdx int, permanentErr bool) {
		sentMsgs := make([]gateway.ConversationMessage, 0, len(history)+1)
		sentMsgs = append(sentMsgs, history...)
		sentMsgs = append(sentMsgs, gateway.ConversationMessage{Role: "user", Content: prompt})

		inChars, estIn := messagesStats(sentMsgs, rate)
		targetIn := estIn
		if role == "anchor" {
			targetIn = anchorUserTokens
		}

		reqEffort := pinnedEffort
		req := gateway.CallRequest{
			Model:                 model,
			Prompt:                prompt,
			History:               append([]gateway.ConversationMessage(nil), history...),
			MaxTokens:             maxTokens,
			Stream:                true,
			TimeoutSeconds:        timeoutSeconds,
			Effort:                reqEffort,
			SuppressDefaultEffort: true,
		}

		start := time.Now()
		m, err := gw.CallMessages(gateway.WithProbeTag(ctx, "token_inflation:"+role), req)
		elapsed := time.Since(start).Milliseconds()

		round := Round{
			Index:          index,
			Range:          role,
			Role:           role,
			TargetInput:    targetIn,
			TargetOutput:   targetOut,
			InputChars:     inChars,
			EstimatedInput: estIn,
			Ms:             elapsed,
			FirstByteMs:    m.FirstByteMs,
		}

		if m.Protocol != "" {
			res.Protocol = m.Protocol
			gw.PinProtocol(m.Protocol)
		}

		errText := m.Err
		if err != nil {
			errText = err.Error()
		}
		if errText != "" {
			round.Error = errText
			lastErr = fmt.Errorf("第 %d 轮（%s）：%s", index, role, errText)
			res.Rounds = append(res.Rounds, round)
			idx := len(res.Rounds) - 1
			records = append(records, turnRecord{roundIdx: idx, sentCount: len(sentMsgs)})
			if gateway.PermanentRequestError(m.Status) {
				return idx, true
			}
			history = append(history,
				gateway.ConversationMessage{Role: "user", Content: prompt},
				gateway.ConversationMessage{Role: "assistant", Content: fallbackAssistant},
			)
			return idx, false
		}

		if !effortPinned {
			pinnedEffort = m.Effort
			effortPinned = true
			res.EffortUsed = pinnedEffort
		}

		repIn := m.InputTokens + m.CacheRead + m.CacheCreation5m + m.CacheCreation1h
		inReported := m.UsagePresent || repIn > 0
		outReported := m.OutputReported || m.OutputTokens > 0

		// Visible assistant text only (thinking is never re-sent in plain history).
		visibleAns := m.Answer
		outChars := utf8.RuneCountInString(visibleAns)
		estOut := estimateWithRate(visibleAns, rate)

		round.ReportedInput = repIn
		round.InputReported = inReported
		round.CacheRead = m.CacheRead
		round.CacheWrite = m.CacheCreation5m + m.CacheCreation1h
		round.OutputChars = outChars
		round.EstimatedOutput = estOut
		round.ReportedOutput = m.OutputTokens
		round.OutputReported = outReported
		round.ThinkingTokens = m.ThinkingTokens
		round.ThinkingTokensReported = m.ThinkingTokensReported
		round.HasReasoningBlock = m.HasReasoningBlock || m.ThinkLen > 0 || m.SigLen > 0 || m.ThinkingText != ""
		if m.ThinkingText == "" && m.ThinkingTokens > 0 {
			round.HiddenReasoning = true
		}

		if inReported && estIn > 0 {
			round.InputRatio, round.InputInflationPct = calcRatioAndPct(repIn, estIn)
		}
		if inReported && prevValid != nil && prevValid.InputReported {
			dRep := repIn - prevValid.ReportedInput
			round.DeltaReportedInput = dRep
			addedMsgs := sentMsgs
			if prevSentCount >= 0 && prevSentCount < len(sentMsgs) {
				addedMsgs = sentMsgs[prevSentCount:]
			}
			dEst := estimateMessagesDelta(addedMsgs, rate, framing)
			round.DeltaEstimatedInput = dEst
			if dRep <= 0 ||
				m.CacheRead > prevValid.ReportedInput+poolHopCacheMargin ||
				(role == "echo" && dEst > 0 && float64(dRep) < 0.65*float64(dEst)) {
				round.PoolHop = true
			}
			if dEst > 0 {
				round.DeltaInputInflationPct = calcPct(dRep, dEst)
			}
		}
		if outReported && estOut > 0 {
			round.OutputRatio, round.OutputInflationPct = calcRatioAndPct(m.OutputTokens, estOut)
		}

		res.Rounds = append(res.Rounds, round)
		idx := len(res.Rounds) - 1
		records = append(records, turnRecord{
			roundIdx:   idx,
			answerText: visibleAns,
			sentCount:  len(sentMsgs),
		})
		if inReported {
			rCopy := round
			prevValid = &rCopy
			prevSentCount = len(sentMsgs)
		}

		echoAns := strings.TrimSpace(visibleAns)
		if echoAns == "" {
			echoAns = fallbackAssistant
		} else {
			echoAns = trimRunes(echoAns, echoCap)
		}
		history = append(history,
			gateway.ConversationMessage{Role: "user", Content: prompt},
			gateway.ConversationMessage{Role: "assistant", Content: echoAns},
		)
		return idx, false
	}

	// Turn 1: Minimal anchor ("Hi") -> isolate fixed system/framing overhead & pin effort.
	if ctx.Err() == nil {
		if _, perm := runTurn(1, "anchor", "Hi", 64, 8, "Hello.", 320, payloadFramingTokens); perm {
			summarizeV2(&res, records, model, rate, gw.ClaudeCodeMimic)
			if lastErr != nil {
				return res, lastErr
			}
			return res, nil
		}
	}

	// Turn 2: Substantive plain prose generation (never truncated up to 8000 runes).
	if ctx.Err() == nil {
		genPrompt := fmt.Sprintf("Write roughly 240 English words in plain prose about %s. Use plain paragraphs only with no title or list.", topic)
		if _, perm := runTurn(2, "generate", genPrompt, 1600, 320, "Noted.", generateEchoCapRunes, payloadFramingTokens); perm {
			summarizeV2(&res, records, model, rate, gw.ClaudeCodeMimic)
			if lastErr != nil && res.Status == "unknown" {
				return res, lastErr
			}
			return res, nil
		}
	}

	// Turn 3: Pure echo ("OK") -> measure Turn 2's visible output with upstream's own tokenizer.
	if ctx.Err() == nil {
		if _, perm := runTurn(3, "echo", "OK", 64, 4, "OK", 160, echoFramingTokens); perm {
			summarizeV2(&res, records, model, rate, gw.ClaudeCodeMimic)
			if lastErr != nil && res.Status == "unknown" {
				return res, lastErr
			}
			return res, nil
		}
	}

	// Turn 4: Calibrated full-cycle English payload (5 cycles = 80 sentences).
	t4Idx := -1
	if ctx.Err() == nil {
		payloadPrompt := buildCalibratedPayload(payloadCycles, rng)
		idx, perm := runTurn(4, "payload", payloadPrompt, 64, 4, "OK", 160, payloadFramingTokens)
		t4Idx = idx
		if perm {
			summarizeV2(&res, records, model, rate, gw.ClaudeCodeMimic)
			if lastErr != nil && res.Status == "unknown" {
				return res, lastErr
			}
			return res, nil
		}
	}

	// Conditional Turn 5: Confirm when Turn 4 looks elevated/inflated or triggered a pool hop.
	if ctx.Err() == nil && t4Idx >= 0 && t4Idx < len(res.Rounds) {
		t4 := res.Rounds[t4Idx]
		needConfirm := t4.Error == "" && t4.InputReported &&
			(t4.PoolHop || (t4.DeltaInputInflationPct != nil && *t4.DeltaInputInflationPct >= PayloadElevatedPct))
		if needConfirm {
			res.ConfirmTurnUsed = true
			confirmPrompt := buildCalibratedPayload(confirmCycles, rng)
			_, _ = runTurn(5, "confirm", confirmPrompt, 64, 4, "OK", 160, payloadFramingTokens)
		}
	}

	summarizeV2(&res, records, model, rate, gw.ClaudeCodeMimic)

	if len(res.Rounds) > 0 && res.Status == "unknown" && lastErr != nil {
		return res, lastErr
	}
	if ctx.Err() != nil && res.Status == "unknown" {
		return res, ctx.Err()
	}
	return res, nil
}

func tinyTurnHasHiddenThinking(r *Round, ansText string, rate float64) bool {
	if r == nil || r.Error != "" || !r.OutputReported {
		return false
	}
	if r.ThinkingTokens > 0 {
		return false
	}
	if r.OutputChars > 120 {
		return false
	}
	est := EstimateTokens(ansText)
	if cal := estimateWithRate(ansText, rate); cal > est {
		est = cal
	}
	if est < 1 {
		est = 1
	}
	return r.ReportedOutput >= 20 && r.ReportedOutput-est >= 15 && r.ReportedOutput >= 2*est
}

func classifyPayloadPct(pct float64) string {
	switch {
	case pct >= PayloadInflatedPct:
		return "inflated"
	case pct >= PayloadElevatedPct:
		return "elevated"
	default:
		return "normal"
	}
}

func classifyEchoPct(pct float64) string {
	switch {
	case pct >= EchoInflatedPct:
		return "inflated"
	case pct >= EchoElevatedPct:
		return "elevated"
	default:
		return "normal"
	}
}

func statusSeverity(status string) int {
	switch status {
	case "inflated":
		return 3
	case "elevated":
		return 2
	case "normal":
		return 1
	default:
		return 0
	}
}

func summarizeV2(res *Result, records []turnRecord, model string, rate float64, claudeCodeMimic bool) {
	byRole := make(map[string]*Round, len(res.Rounds))
	ansByRole := make(map[string]string, len(records))
	var sumEstIn, sumRepIn, sumEstOut, sumRepOut int
	var inUsable, outUsable int

	for i := range res.Rounds {
		r := &res.Rounds[i]
		byRole[r.Role] = r
		if r.PoolHop {
			res.PoolHopDetected = true
		}
		if r.Error != "" {
			continue
		}
		if r.InputReported {
			inUsable++
			sumEstIn += r.EstimatedInput
			sumRepIn += r.ReportedInput
		}
		if r.OutputReported {
			outUsable++
			sumEstOut += r.EstimatedOutput
			sumRepOut += r.ReportedOutput
		}
	}
	for _, rec := range records {
		if rec.roundIdx >= 0 && rec.roundIdx < len(res.Rounds) {
			ansByRole[res.Rounds[rec.roundIdx].Role] = rec.answerText
		}
	}

	// Dimension C: Fixed overhead isolated from Turn 1 ("Hi").
	if t1 := byRole["anchor"]; t1 != nil && t1.Error == "" && t1.InputReported {
		overhead := t1.ReportedInput - anchorUserTokens
		if overhead < 0 {
			overhead = 0
		}
		res.FixedOverhead = intPtr(overhead)
	}

	var extraNotes []string
	if claudeCodeMimic {
		extraNotes = append(extraNotes, fmt.Sprintf(
			"当前启用了官方 Claude Code 兼容模拟，T1 固定开销已包含约 %d token 模拟系统头（不影响多轮增量与回声守恒判定）。",
			gateway.DefaultClaudeMimicSystemTokens,
		))
	}

	// Dimension A: Input multiplier via calibrated Turn 4 payload (+ optional Turn 5 confirmation).
	res.PayloadStatus = "unknown"
	t4 := byRole["payload"]
	t5 := byRole["confirm"]
	if t4 != nil && t4.Error == "" && t4.InputReported && t4.DeltaEstimatedInput > 0 {
		switch {
		case t4.PoolHop:
			res.PoolHopDetected = true
			res.PayloadStatus = "pool_hop"
		case t4.DeltaInputInflationPct != nil && *t4.DeltaInputInflationPct < PayloadElevatedPct:
			res.PayloadExpectedInput = intPtr(t4.DeltaEstimatedInput)
			res.PayloadReportedDelta = intPtr(t4.DeltaReportedInput)
			res.PayloadInputInflationPct = floatPtr(*t4.DeltaInputInflationPct)
			res.PayloadStatus = "normal"
		case t4.DeltaInputInflationPct != nil && *t4.DeltaInputInflationPct >= PayloadElevatedPct:
			if t5 != nil && t5.Error == "" && t5.InputReported && t5.DeltaEstimatedInput > 0 {
				if t5.PoolHop || t5.DeltaInputInflationPct == nil || *t5.DeltaInputInflationPct < PayloadElevatedPct {
					t4.PoolHop = true
					res.PoolHopDetected = true
					res.PayloadStatus = "pool_hop"
				} else {
					chosen := t4
					if *t5.DeltaInputInflationPct < *t4.DeltaInputInflationPct {
						chosen = t5
					}
					confirmed := round1(*chosen.DeltaInputInflationPct)
					res.PayloadExpectedInput = intPtr(chosen.DeltaEstimatedInput)
					res.PayloadReportedDelta = intPtr(chosen.DeltaReportedInput)
					res.PayloadInputInflationPct = &confirmed
					res.PayloadStatus = classifyPayloadPct(confirmed)
				}
			} else {
				// Turn 5 failed transiently; avoid confirming "inflated" from a single unverified turn.
				pct := round1(*t4.DeltaInputInflationPct)
				res.PayloadExpectedInput = intPtr(t4.DeltaEstimatedInput)
				res.PayloadReportedDelta = intPtr(t4.DeltaReportedInput)
				res.PayloadInputInflationPct = &pct
				res.PayloadStatus = "elevated"
				extraNotes = append(extraNotes, "T5 复核请求失败，输入增量暂保守记为偏高。")
			}
		}
	}

	// Detect hidden unattributed reasoning on tiny turns (State 2b).
	tinyExcessCount := 0
	echoOrPayloadExcess := false
	for _, role := range []string{"anchor", "echo", "payload", "confirm"} {
		r := byRole[role]
		if tinyTurnHasHiddenThinking(r, ansByRole[role], rate) {
			r.ReasoningUnattributed = true
			tinyExcessCount++
			if role == "echo" || role == "payload" {
				echoOrPayloadExcess = true
			}
		}
	}
	tinyHiddenThinking := echoOrPayloadExcess || tinyExcessCount >= 2

	// Dimension B: Output-vs-Echo conservation (Turn 2 output vs Turn 2->3 input delta).
	res.EchoStatus = "unknown"
	t2 := byRole["generate"]
	t3 := byRole["echo"]
	if t2 != nil && t2.Error == "" && t2.OutputReported && t3 != nil && t3.Error == "" && t3.InputReported {
		t2Spike := t2.PoolHop || (t2.DeltaEstimatedInput > 0 && t2.DeltaReportedInput > t2.DeltaEstimatedInput+50 && float64(t2.DeltaReportedInput) > 1.5*float64(t2.DeltaEstimatedInput))
		visCandidate := t3.DeltaReportedInput - echoFramingTokens
		if !t3.PoolHop && ((t3.DeltaEstimatedInput > 0 && float64(t3.DeltaReportedInput) < 0.65*float64(t3.DeltaEstimatedInput)) ||
			(t2Spike && t2.EstimatedOutput > 0 && float64(visCandidate) < 0.60*float64(t2.EstimatedOutput))) {
			t3.PoolHop = true
		}
		if t3.PoolHop {
			res.PoolHopDetected = true
			res.EchoStatus = "pool_hop"
			t2.OutputInflationPct = nil
			t2.OutputRatio = nil
		} else if t3.DeltaReportedInput < minEchoVisibleDelta {
			if t2.ThinkingTokens == 0 && (t2.HasReasoningBlock || tinyHiddenThinking) {
				res.EchoStatus = "unattributed_reasoning"
				res.EchoReportedOutput = intPtr(t2.ReportedOutput)
				t2.ReasoningUnattributed = true
				t3.ReasoningUnattributed = true
			}
			t2.OutputInflationPct = nil
			t2.OutputRatio = nil
		} else {
			vis := t3.DeltaReportedInput - echoFramingTokens
			if vis < 1 {
				vis = 1
			}
			res.EchoVisibleTokens = intPtr(vis)
			res.EchoReportedOutput = intPtr(t2.ReportedOutput)
			res.EchoThinkingTokens = intPtr(t2.ThinkingTokens)

			switch {
			case t2.ThinkingTokens > 0 && t2.ReportedOutput > t2.ThinkingTokens:
				// State 1a: Explicit positive thinking_tokens billed inside output_tokens.
				eff := t2.ReportedOutput - t2.ThinkingTokens
				pct := calcPct(eff, vis)
				if pct != nil && classifyEchoPct(*pct) != "normal" &&
					res.PayloadStatus == "normal" &&
					(t2.HasReasoningBlock || tinyHiddenThinking) {
					// Partial/summarized thinking_tokens reported alongside full billed
					// output_tokens on an otherwise normal-input reasoning channel.
					res.EchoStatus = "unattributed_reasoning"
					t2.ReasoningUnattributed = true
					t3.ReasoningUnattributed = true
					t2.OutputInflationPct = nil
					t2.OutputRatio = nil
				} else {
					if float64(eff) < 0.70*float64(vis) {
						extraNotes = append(extraNotes, "上游拆分后的思考 token 偏高（扣除后低于回声可见正文），已按保守口径校验。")
					}
					res.EchoEffectiveOutput = intPtr(eff)
					res.EchoOutputInflationPct = pct
					if pct != nil {
						res.EchoStatus = classifyEchoPct(*pct)
					}
					t2.EstimatedOutput = vis
					t2.OutputRatio, t2.OutputInflationPct = calcRatioAndPct(eff, vis)
				}

			case t2.ThinkingTokens > 0 && t2.ReportedOutput <= t2.ThinkingTokens:
				// Some providers report thinking_tokens separately from visible output_tokens.
				if float64(t2.ReportedOutput) >= 0.70*float64(vis) && float64(t2.ReportedOutput) <= 1.25*float64(vis) {
					eff := t2.ReportedOutput
					pct := calcPct(eff, vis)
					res.EchoEffectiveOutput = intPtr(eff)
					res.EchoOutputInflationPct = pct
					if pct != nil {
						res.EchoStatus = classifyEchoPct(*pct)
					}
					t2.EstimatedOutput = vis
					t2.OutputRatio, t2.OutputInflationPct = calcRatioAndPct(eff, vis)
				} else {
					res.EchoStatus = "unattributed_reasoning"
					t2.ReasoningUnattributed = true
					t3.ReasoningUnattributed = true
					t2.OutputInflationPct = nil
					t2.OutputRatio = nil
				}

			case t2.ThinkingTokensReported && t2.ThinkingTokens == 0 && !t2.HasReasoningBlock && !tinyHiddenThinking:
				// State 1b: Upstream explicitly reported 0 thinking tokens and emitted no reasoning block.
				eff := t2.ReportedOutput
				pct := calcPct(eff, vis)
				res.EchoEffectiveOutput = intPtr(eff)
				res.EchoOutputInflationPct = pct
				if pct != nil {
					res.EchoStatus = classifyEchoPct(*pct)
				}
				t2.EstimatedOutput = vis
				t2.OutputRatio, t2.OutputInflationPct = calcRatioAndPct(eff, vis)

			case t2.ThinkingTokens == 0 && (t2.HasReasoningBlock || tinyHiddenThinking):
				// State 2: Unattributed summarized/hidden reasoning -> zero false positives.
				res.EchoStatus = "unattributed_reasoning"
				t2.ReasoningUnattributed = true
				t3.ReasoningUnattributed = true
				t2.OutputInflationPct = nil
				t2.OutputRatio = nil

			default:
				// State 3: Silent non-split endpoint without reasoning indicators.
				eff := t2.ReportedOutput
				pct := calcPct(eff, vis)
				res.EchoEffectiveOutput = intPtr(eff)
				res.EchoOutputInflationPct = pct
				if pct != nil {
					status := classifyEchoPct(*pct)
					if status == "inflated" &&
						isReasoningCapableModel(model) &&
						res.PayloadStatus != "inflated" &&
						res.PayloadStatus != "elevated" &&
						t2.FirstByteMs >= 2500 {
						status = "elevated"
						extraNotes = append(extraNotes, "未见思考拆分字段，疑似隐藏思考计入输出或输出偏高，已保守降档提示。")
					}
					res.EchoStatus = status
				}
				t2.EstimatedOutput = vis
				t2.OutputRatio, t2.OutputInflationPct = calcRatioAndPct(eff, vis)
			}
		}
	} else if t2 != nil {
		t2.OutputInflationPct = nil
		t2.OutputRatio = nil
	}

	// Map v2 primary signals onto v1 aggregate fields for backward compatibility.
	res.InputInflationPct = res.PayloadInputInflationPct
	res.DeltaInputInflationPct = res.PayloadInputInflationPct
	res.MaxInputInflationPct = res.PayloadInputInflationPct
	res.OutputInflationPct = res.EchoOutputInflationPct
	res.MaxOutputInflationPct = res.EchoOutputInflationPct

	if res.PayloadExpectedInput != nil && res.PayloadReportedDelta != nil {
		res.TotalEstimatedInput = *res.PayloadExpectedInput
		res.TotalReportedInput = *res.PayloadReportedDelta
	} else {
		res.TotalEstimatedInput = sumEstIn
		res.TotalReportedInput = sumRepIn
	}
	if res.EchoVisibleTokens != nil {
		res.TotalEstimatedOutput = *res.EchoVisibleTokens
	} else {
		res.TotalEstimatedOutput = sumEstOut
	}
	if res.EchoEffectiveOutput != nil {
		res.TotalReportedOutput = *res.EchoEffectiveOutput
	} else if res.EchoReportedOutput != nil {
		res.TotalReportedOutput = *res.EchoReportedOutput
	} else {
		res.TotalReportedOutput = sumRepOut
	}

	if res.EchoStatus == "unattributed_reasoning" {
		extraNotes = append(extraNotes, "该接口未拆分隐藏思考 token，回声差额已自动归因于思考消耗以免误报。")
	}
	if res.PoolHopDetected {
		extraNotes = append(extraNotes, "检测到跨轮路由切号（上游号池前缀不一致），已通过相邻轮增量与复核机制隔离以免误报。")
	}
	if len(extraNotes) > 0 {
		res.Note += " " + strings.Join(extraNotes, " ")
	}

	// Overall verdict status = max severity across valid dimensions.
	maxSev := statusSeverity(res.PayloadStatus)
	if echoSev := statusSeverity(res.EchoStatus); echoSev > maxSev {
		maxSev = echoSev
	}

	inStr := formatSignedPct(res.PayloadInputInflationPct)
	if res.PayloadStatus == "pool_hop" {
		inStr = "号池切号"
	}
	outStr := formatSignedPct(res.EchoOutputInflationPct)
	switch res.EchoStatus {
	case "unattributed_reasoning":
		outStr = "含未拆分思考"
	case "pool_hop":
		outStr = "号池切号"
	}

	switch maxSev {
	case 3:
		res.Status = "inflated"
		res.Reason = fmt.Sprintf("输入标定增量 %s，输出回声守恒 %s；存在明显 token 膨胀（暂不计分）。", inStr, outStr)
	case 2:
		res.Status = "elevated"
		res.Reason = fmt.Sprintf("输入标定增量 %s，输出回声守恒 %s；部分维度高于参考范围（暂不计分）。", inStr, outStr)
	case 1:
		res.Status = "normal"
		res.Reason = fmt.Sprintf("输入标定增量 %s，输出回声守恒 %s；多轮守恒校验在正常范围内（暂不计分）。", inStr, outStr)
	default:
		res.Status = "unknown"
		if inUsable == 0 && outUsable == 0 {
			res.Reason = "上游未返回有效 token 用量，无法判断。"
		} else if res.PayloadStatus == "pool_hop" || res.EchoStatus == "pool_hop" {
			res.Reason = "多轮期间发生多次跨号切号，未能稳定测出膨胀倍率（暂不计分）。"
		} else {
			res.Reason = "上游未返回有效 token 用量，无法判断。"
		}
	}
}
