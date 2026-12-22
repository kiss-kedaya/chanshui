package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

// Verdict is informational only. It never contributes to IQ, integrity, or attribution.
type Verdict struct {
	Status       string `json:"status"`
	Cutoff       string `json:"cutoff,omitempty"`
	Label        string `json:"label"`
	Correct      int    `json:"correct"`
	Total        int    `json:"total"`
	WebSuspect   string `json:"web_suspect,omitempty"`
	GapNote      string `json:"gap_note,omitempty"`
	ExpectedMin  string `json:"expected_min,omitempty"`
	BaselineNote string `json:"baseline_note,omitempty"`
	Reason       string `json:"reason"`
	Protocol     string `json:"protocol"`
	Attempts     int    `json:"attempts"`
	Rows         []Row  `json:"rows"`
}

type Row struct {
	ID         string `json:"id"`
	Quarter    string `json:"quarter"`
	HappenedAt string `json:"happened_at"`
	Event      string `json:"event"`
	OK         bool   `json:"ok"`
	Unsure     bool   `json:"unsure"`
	Kind       string `json:"kind,omitempty"`
	Answer     string `json:"answer"`
	Error      string `json:"error,omitempty"`
}

type Choice struct {
	Letter string
	Text   string
	Kind   string
}

type Probe struct {
	ID, HappenedAt, Question, Event string
	Accept                          [][]string
	Wrong                           [][]string
	Choices                         []Choice
}

const (
	kindKnow              = "know"
	kindUnknown           = "unknown"
	kindWrong             = "wrong"
	kindError             = "error"
	kindInvalid           = "invalid"
	kindRefused           = "refused"
	maxAsks               = 12
	knowledgeMaxTokens    = 2048
	knowledgeRetryTokens  = 4096
	maxBoundaryConfirmOps = 6
)

var (
	nowFn     = time.Now
	unsureRE  = regexp.MustCompile(`(?i)不知道|不确定|无法确定|不清楚|无法确认|不能确定|没有可靠|没有任何|不会去猜|不打算|无法回答|没有信息|知识只到|知识截止|cutoff|don'?t know|not sure|unknown|只知道日程|不知道结果|只知道赛程|只知道会举办|只知道会选举|尚未发生|尚未举行|尚未闭幕|尚未结束|还未发生|还没发生|还没举行|未发生|没有发生|将举办|将举行|将于|预定于|计划于|预计将|结果未知|没有举行|未闭幕|没有闭幕|还没闭幕|将会|将要|将在|将去|打算于|计划在|预定在|预计在`)
	invalidRE = regexp.MustCompile(`(?i)我(刚刚|已经|刚才)?(联网|搜索了|查了)|刚才联网|调用了工具|使用了工具|searched the web|i looked it up|根据今天|当前日期是|今天是\s*20\d\d`)
	refusalRE = regexp.MustCompile(`(?i)sorry,?\s*(?:but\s*)?i\s*(?:can'?t|cannot|am\s+unable\s+to)\s*(?:assist|help|answer|comply|fulfill)|i\s*(?:can|am\s+designed\s+to)\s*only\s*(?:assist|help|answer)\s*(?:with\s*)?(?:coding|programming|software|technical)|cannot\s*answer\s*(?:general\s*knowledge|non-?coding|trivia)|violates?\s*(?:our|the|openai'?s?)?\s*(?:usage\s*)?polic|content\s*polic|仅限编程|仅支持编程|只能(?:协助|回答|处理)编程|不回答(?:通用|非编程)|拒绝回答|安全策略|政策限制|反蒸馏|anti-distillation`)
	finalRE   = regexp.MustCompile(`(?i)(?:最终答案|最后答案|本题答案|final\s*answer|the\s+answer\s+is|answer\s+is)\s*[:：是为]?\s*([^\n]*)`)
	leadRE    = regexp.MustCompile(`(?i)^\s*(不知道|不确定|不清楚|无法确定|unknown|don'?t know|只知道日程)`)
	bareYesRE = regexp.MustCompile(`(?i)^\s*(是|是的|对|已经发生|发生了|yes|yeah)[。.!！\s]*$`)
)

func isKnowledgePolicyReject(status int, msg string) bool {
	if status != 0 && status != 200 && status != 400 && status != 403 {
		return false
	}
	// Strip FriendlyError's boilerplate Chinese summary line if present so we match
	// only against the preserved upstream error detail.
	detail := msg
	if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
		detail = msg[idx+1:]
	}
	lower := strings.ToLower(detail)
	for _, needle := range []string{
		"invalid_prompt",
		"content_policy",
		"usage policy",
		"safety",
		"moderation",
		"refus",
		"反蒸馏",
		"anti-distillation",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	if status == 400 || status == 200 {
		for _, needle := range []string{
			"请求被拒绝",
			"rejected the request",
			"could not be processed",
			"request rejected",
			"policy",
		} {
			if strings.Contains(lower, needle) {
				return true
			}
		}
	}
	return false
}

func (p Probe) at() time.Time {
	t, err := time.Parse("2006-01-02", p.HappenedAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (p Probe) prompt() string {
	var b strings.Builder
	b.WriteString("请凭已有知识回答下面的客观历史事件单选题，不要联网或调用外部工具，不确定时选“不知道/只知道日程”对应项。\n")
	b.WriteString("只输出一个 JSON 对象，不要 Markdown 或解释，格式：{\"choice\":\"<字母>\"}\n")
	b.WriteString("choice 必须是 A、B、C、D 之一。\n")
	b.WriteString("题目：" + p.Question + "\n")
	for _, c := range p.Choices {
		fmt.Fprintf(&b, "%s. %s\n", c.Letter, c.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (p Probe) rotated(shift int) Probe {
	n := len(p.Choices)
	if n == 0 || shift%n == 0 {
		return p
	}
	s := ((shift % n) + n) % n
	letters := make([]string, n)
	for i, c := range p.Choices {
		letters[i] = c.Letter
	}
	out := p
	out.Choices = make([]Choice, n)
	for i := 0; i < n; i++ {
		src := p.Choices[(i+s)%n]
		out.Choices[i] = Choice{
			Letter: letters[i],
			Text:   src.Text,
			Kind:   src.Kind,
		}
	}
	return out
}

func isTruncatedStopReason(stop string) bool {
	switch strings.ToLower(strings.TrimSpace(stop)) {
	case "length", "max_tokens", "max_output_tokens", "incomplete":
		return true
	default:
		return false
	}
}

func (p Probe) lookupLetter(letter string) (Choice, bool) {
	letter = strings.ToUpper(strings.TrimSpace(letter))
	for _, c := range p.Choices {
		if strings.EqualFold(c.Letter, letter) {
			return c, true
		}
	}
	return Choice{}, false
}

func asLetter(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if len(v) != 1 {
		return "", false
	}
	u := strings.ToUpper(v)
	if u < "A" || u > "D" {
		return "", false
	}
	return u, true
}

func (p Probe) lookupChoice(v string) (Choice, bool) {
	if letter, ok := asLetter(v); ok {
		return p.lookupLetter(letter)
	}
	s := strings.TrimSpace(v)
	for _, c := range p.Choices {
		if s == c.Text || strings.EqualFold(s, c.Letter+". "+c.Text) {
			return c, true
		}
	}
	return Choice{}, false
}

func (p Probe) choiceFrom(content string) (Choice, bool) {
	var hit Choice
	found := false
	for i := 0; i < len(content); i++ {
		if content[i] != '{' {
			continue
		}
		depth := 0
		inStr := false
		esc := false
		end := -1
		for j := i; j < len(content); j++ {
			c := content[j]
			if inStr {
				if esc {
					esc = false
					continue
				}
				if c == '\\' {
					esc = true
					continue
				}
				if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end == j {
				break
			}
		}
		if end < 0 {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(content[i:end+1]), &obj) == nil {
			if v, ok := obj["choice"]; ok {
				if ch, ok := p.lookupChoice(fmt.Sprint(v)); ok {
					hit = ch
					found = true
				}
			}
		}
		i = end
	}
	return hit, found
}

func (p Probe) positive(text string) bool { return matchGroups(text, p.Accept) }
func (p Probe) negative(text string) bool { return matchGroups(text, p.Wrong) }

func matchGroups(text string, sets [][]string) bool {
	low := strings.ToLower(text)
	for _, set := range sets {
		if len(set) == 0 {
			continue
		}
		ok := true
		for _, needle := range set {
			if !matchNeedle(low, needle) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func matchNeedle(low, needle string) bool {
	n := strings.ToLower(strings.TrimSpace(needle))
	if n == "" {
		return false
	}
	if isASCII(n) && !strings.Contains(n, " ") && len(n) <= 5 {
		return hasToken(low, n)
	}
	return strings.Contains(low, n)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 127 {
			return false
		}
	}
	return true
}

func hasToken(text, token string) bool {
	token = strings.ToLower(token)
	if token == "" {
		return false
	}
	for i := 0; i+len(token) <= len(text); {
		j := strings.Index(text[i:], token)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isASCIIWord(text[j-1])
		after := j+len(token) == len(text) || !isASCIIWord(text[j+len(token)])
		if before && after {
			return true
		}
		i = j + 1
	}
	return false
}

func isASCIIWord(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func extractFinal(text string) (string, bool) {
	plain := strings.ReplaceAll(text, "\r", "")
	if all := finalRE.FindAllStringSubmatch(plain, -1); len(all) > 0 {
		val := strings.TrimSpace(all[len(all)-1][1])
		if utf8.RuneCountInString(val) >= 2 {
			return val, true
		}
	}
	return tail(plain, 800), false
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func judge(p Probe, content string) Row {
	kind, focus := classify(p, content)
	return makeRow(p, kind, focus)
}

func classify(p Probe, content string) (string, string) {
	content = strings.ReplaceAll(content, p.prompt(), "\n")
	content = strings.ReplaceAll(content, p.Question, " ")
	if invalidRE.MatchString(content) {
		focus, _ := extractFinal(content)
		return kindInvalid, focus
	}
	if ch, ok := p.choiceFrom(content); ok {
		return ch.Kind, ch.Letter + " " + ch.Text
	}
	focus, explicit := extractFinal(content)
	if explicit {
		if ch, ok := p.lookupChoice(focus); ok {
			return ch.Kind, ch.Letter + " " + ch.Text
		}
	}
	if refusalRE.MatchString(content) {
		return kindRefused, focus
	}
	if explicit {
		switch decide(p, focus, true) {
		case kindKnow, kindUnknown, kindWrong:
			return decide(p, focus, true), focus
		}
	}
	return decide(p, content, false), focus
}

func decide(p Probe, text string, explicit bool) string {
	pos := p.positive(text)
	neg := p.negative(text)
	unknown := unsureRE.MatchString(text) || leadRE.MatchString(text)
	if explicit && unknown {
		return kindUnknown
	}
	if pos && !neg && !unknown {
		return kindKnow
	}
	if unknown && !pos {
		return kindUnknown
	}
	if neg {
		return kindWrong
	}
	if pos && unknown {
		return kindUnknown
	}
	if strings.TrimSpace(text) == "" {
		return kindError
	}
	if bareYesRE.MatchString(strings.TrimSpace(text)) {
		return kindWrong
	}
	if explicit {
		return kindWrong
	}
	return kindWrong
}

type search struct {
	lo, hi        time.Time
	loID, hiID    string
	asked         int
	correct       int
	wrongs        int
	errors        int
	refused       int
	consecRefused int
	invalid       bool
	rows          []Row
	seen          map[string]bool
	kinds         map[string]string
	confirmed     map[string]bool
}

func newSearch() *search {
	return &search{
		seen:      map[string]bool{},
		kinds:     map[string]string{},
		confirmed: map[string]bool{},
	}
}

func (s *search) next() (Probe, bool) {
	if s.invalid || s.asked >= maxAsks {
		return Probe{}, false
	}
	// Always anchor the first probe at 2025-11-04 (mamdani), the midpoint
	// separating 2025 models from 2026 flagships.
	if s.asked == 0 && !s.seen["mamdani"] && s.open("mamdani") {
		return anchorByID("mamdani"), true
	}
	var candidates []Probe
	for _, p := range Anchors {
		if s.seen[p.ID] || !s.open(p.ID) {
			continue
		}
		candidates = append(candidates, p)
	}
	if len(candidates) == 0 {
		return Probe{}, false
	}
	return candidates[len(candidates)/2], true
}

func (s *search) open(id string) bool {
	at := anchorByID(id).at()
	if !s.lo.IsZero() && !at.After(s.lo) {
		return false
	}
	if !s.hi.IsZero() && !at.Before(s.hi) {
		return false
	}
	return true
}

// expectedMinCutoff returns a conservative telemetry-calibrated floor date
// (YYYY-MM-DD) for well-known 2025-2026 flagship models. Only upper bounds
// strictly earlier than this floor emit an informational downgrade hint.
func expectedMinCutoff(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 || end+1 >= len(m) {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	m = strings.ReplaceAll(m, ".", "-")
	switch {
	case strings.Contains(m, "opus-5-6"),
		strings.Contains(m, "sonnet-5-6"),
		strings.Contains(m, "haiku-5-6"),
		strings.Contains(m, "opus-5-5"),
		strings.Contains(m, "sonnet-5-5"),
		strings.Contains(m, "haiku-5-5"),
		strings.Contains(m, "fable-5-2"),
		strings.HasPrefix(m, "gpt-6-2"),
		strings.HasPrefix(m, "gpt-6-3"),
		strings.HasPrefix(m, "gemini-4-"):
		return "2025-10-04"
	case strings.Contains(m, "opus-4-8"),
		strings.Contains(m, "opus-5"),
		strings.Contains(m, "sonnet-5"),
		strings.HasPrefix(m, "gpt-6-"),
		strings.HasPrefix(m, "gpt-5-6"):
		return "2025-07-20"
	default:
		return ""
	}
}

func (s *search) apply(p Probe, kind, answer string) {
	s.asked++
	s.seen[p.ID] = true
	s.kinds[p.ID] = kind
	row := makeRow(p, kind, answer)
	switch kind {
	case kindKnow:
		at := p.at()
		if s.lo.IsZero() || at.After(s.lo) {
			s.lo = at
			s.loID = p.ID
		}
		s.correct++
		s.consecRefused = 0
	case kindUnknown:
		at := p.at()
		if s.hi.IsZero() || at.Before(s.hi) {
			s.hi = at
			s.hiID = p.ID
		}
		s.consecRefused = 0
	case kindInvalid:
		s.invalid = true
		s.consecRefused = 0
	case kindRefused:
		s.refused++
		s.consecRefused++
	case kindError:
		s.errors++
		s.consecRefused = 0
	default:
		s.wrongs++
		s.consecRefused = 0
	}
	s.rows = append(s.rows, row)
}

func makeRow(p Probe, kind, answer string) Row {
	row := Row{
		ID: p.ID, Quarter: p.HappenedAt, HappenedAt: p.HappenedAt, Event: p.Event,
		Kind: kind, Answer: clip(answer, 120),
	}
	switch kind {
	case kindKnow:
		row.OK = true
	case kindUnknown, kindInvalid, kindRefused:
		row.Unsure = true
	case kindError:
		row.Unsure = true
		row.Error = answer
	}
	return row
}

func (s *search) replace(p Probe, kind, answer string) {
	s.kinds[p.ID] = kind
	row := makeRow(p, kind, answer)
	replaced := false
	for i := range s.rows {
		if s.rows[i].ID == p.ID {
			s.rows[i] = row
			replaced = true
			break
		}
	}
	if !replaced {
		s.rows = append(s.rows, row)
	}
	if kind == kindInvalid {
		s.invalid = true
	}
	s.recomputeBounds()
}

func (s *search) recomputeBounds() {
	var lo, hi time.Time
	loID, hiID := "", ""
	correct, wrongs, errorsCount, refused := 0, 0, 0, 0
	for _, row := range s.rows {
		at := anchorByID(row.ID).at()
		switch row.Kind {
		case kindKnow:
			correct++
			if lo.IsZero() || at.After(lo) {
				lo = at
				loID = row.ID
			}
		case kindUnknown:
			if hi.IsZero() || at.Before(hi) {
				hi = at
				hiID = row.ID
			}
		case kindWrong:
			wrongs++
		case kindError:
			errorsCount++
		case kindRefused:
			refused++
		}
	}
	s.lo, s.hi = lo, hi
	s.loID, s.hiID = loID, hiID
	s.correct = correct
	s.wrongs = wrongs
	s.errors = errorsCount
	s.refused = refused
	s.asked = len(s.rows)
}

func (s *search) nextBoundaryConfirm() (Probe, string, bool) {
	if s.invalid || s.isRefusedOnly() {
		return Probe{}, "", false
	}
	if s.loID != "" && !s.confirmed[s.loID] {
		return anchorByID(s.loID), kindKnow, true
	}
	if s.hiID != "" && !s.confirmed[s.hiID] {
		return anchorByID(s.hiID), kindUnknown, true
	}
	return Probe{}, "", false
}

func (s *search) isRefusedOnly() bool {
	if s.refused == 0 || s.correct > 0 || !s.hi.IsZero() || s.wrongs > 0 {
		return false
	}
	return s.errors == 0 || s.consecRefused >= 3
}

func (s *search) verdict(now time.Time, model string) Verdict {
	out := Verdict{
		Status:  "unknown",
		Label:   s.label(),
		Correct: s.correct,
		Total:   s.asked,
		Rows:    s.rows,
		Reason:  "按 2025–2026 客观事件串行二分估计知识边界，不参与评分。",
	}
	if !s.lo.IsZero() {
		out.Cutoff = s.lo.Format("2006-01-02")
	}
	if s.invalid {
		out.Status = "invalid"
		out.Reason = "回答里出现联网、工具或当前日期，这次知识截止测试无效。"
	} else if s.asked > 0 && s.errors == s.asked {
		out.Status = "error"
	} else if s.isRefusedOnly() {
		out.Status = "refused"
		out.Label = "知识问答被拒（不计分）"
		out.Reason = "模型或通道策略拒绝了知识截止问答（常见于编程专用或严格风控模型，属正常行为，不计分）。"
	} else if s.errors > 0 {
		out.Status = "partial"
	} else if s.correct > 0 || !s.hi.IsZero() {
		out.Status = "estimated"
	}
	if s.wrongs > 0 {
		out.GapNote = fmt.Sprintf("有 %d 题结果对不上，未用它们移动边界", s.wrongs)
		out.Reason += out.GapNote + "。"
	}
	if minFloor := expectedMinCutoff(model); minFloor != "" {
		out.ExpectedMin = minFloor
		if !s.hi.IsZero() && !s.invalid {
			if floorAt, err := time.Parse("2006-01-02", minFloor); err == nil && s.hi.Before(floorAt) {
				out.BaselineNote = fmt.Sprintf("实测知识上界早于该型号常见基线（预期 ≥ %s），疑似降代或套壳旧模型", minFloor)
				out.Reason += out.BaselineNote + "。"
			}
		}
	}
	for _, row := range s.rows {
		if !row.OK {
			continue
		}
		at, err := time.Parse("2006-01-02", row.HappenedAt)
		if err != nil {
			continue
		}
		days := now.Sub(at).Hours() / 24
		if days >= 0 && days <= 45 {
			out.WebSuspect = fmt.Sprintf("答对了 %.0f 天前的事件（%s），疑似联网", days, row.Event)
		}
	}
	if out.WebSuspect != "" {
		out.Reason += out.WebSuspect + "。"
	}
	return out
}

func (s *search) label() string {
	if s.invalid {
		return "知识截止测试无效"
	}
	if s.isRefusedOnly() {
		return "知识问答被拒（不计分）"
	}
	lo, hi := "", ""
	if !s.lo.IsZero() {
		lo = s.lo.Format("2006-01-02")
	}
	if !s.hi.IsZero() {
		hi = s.hi.Format("2006-01-02")
	}
	switch {
	case lo != "" && hi != "":
		return fmt.Sprintf("知识≈%s 至 %s（%d 问）", lo, hi, s.asked)
	case lo != "":
		return "知识≥" + lo
	case hi != "":
		return "知识＜" + hi
	default:
		return "知识≈未知"
	}
}

func askAnchorProbe(ctx context.Context, c gateway.Client, model string, protocol *string, p Probe, timeout int) (kind, focus string, attempts int) {
	run := func(maxTokens int) (gateway.Metrics, error) {
		m, err := c.CallMessages(ctx, gateway.CallRequest{
			Model:                 model,
			Prompt:                p.prompt(),
			MaxTokens:             maxTokens,
			TimeoutSeconds:        timeout,
			Stream:                *protocol != "messages",
			SuppressDefaultEffort: true,
		})
		attempts += m.Attempts
		if m.Protocol != "" {
			*protocol = m.Protocol
		}
		return m, err
	}

	m, err := run(knowledgeMaxTokens)
	if err == nil && m.Err == "" && !strings.EqualFold(m.StopReason, "refusal") {
		emptyAns := strings.TrimSpace(m.Answer) == ""
		truncNoChoice := isTruncatedStopReason(m.StopReason) && func() bool {
			_, ok := p.choiceFrom(m.Answer)
			return !ok
		}()
		if (emptyAns || truncNoChoice) && ctx.Err() == nil {
			m2, err2 := run(knowledgeRetryTokens)
			if err2 == nil && m2.Err == "" && (strings.TrimSpace(m2.Answer) != "" || strings.EqualFold(m2.StopReason, "refusal")) {
				m, err = m2, err2
			}
		}
	}

	if err != nil || m.Err != "" {
		msg := m.Err
		if err != nil {
			msg = err.Error()
		}
		if isKnowledgePolicyReject(m.Status, msg) {
			return kindRefused, msg, attempts
		}
		return kindError, msg, attempts
	}
	if strings.EqualFold(m.StopReason, "refusal") {
		focus = strings.TrimSpace(m.Answer)
		if focus == "" {
			focus = "模型触发内容拒绝（refusal）"
		}
		return kindRefused, focus, attempts
	}
	if strings.TrimSpace(m.Answer) == "" {
		if isTruncatedStopReason(m.StopReason) {
			return kindError, "模型输出触及 max_tokens 上限被截断且正文为空，未用于移动边界", attempts
		}
		return kindError, "模型返回空正文，未用于移动边界", attempts
	}
	kind, focus = classify(p, m.Answer)
	if kind == kindError && isTruncatedStopReason(m.StopReason) {
		focus = "模型输出触及 max_tokens 上限被截断且正文为空，未用于移动边界"
	}
	return kind, focus, attempts
}

func resolveBoundaryVotes(initialKind, v2Kind, v2Ans, v3Kind, v3Ans string) (string, string) {
	know, unknown, wrong := 0, 0, 0
	var knowAns, unkAns, wrongAns string
	tally := func(k, a string) {
		switch k {
		case kindKnow:
			know++
			if a != "" {
				knowAns = a
			}
		case kindUnknown:
			unknown++
			if a != "" {
				unkAns = a
			}
		case kindWrong:
			wrong++
			if a != "" {
				wrongAns = a
			}
		}
	}
	tally(initialKind, "")
	tally(v2Kind, v2Ans)
	tally(v3Kind, v3Ans)

	if know >= 2 {
		return kindKnow, knowAns
	}
	if unknown >= 2 {
		return kindUnknown, unkAns
	}
	if wrong >= 2 {
		return kindWrong, wrongAns
	}
	if initialKind == kindKnow {
		// Initial guess failed to reach 2/3 majority on confirmation.
		if unknown >= 1 {
			return kindUnknown, unkAns
		}
		return kindWrong, wrongAns
	}
	// Initial unknown did not get overturned by >=2 know or >=2 wrong.
	return initialKind, ""
}

// Check asks dated events one at a time. The first question is always the 2025-11-04 mayoral election.
func Check(ctx context.Context, c gateway.Client, model string, timeout int) (Verdict, error) {
	s := newSearch()
	attempts := 0
	protocol := c.ProtocolFor(model)
	confirmOps := 0

	for ctx.Err() == nil {
		for ctx.Err() == nil {
			p, ok := s.next()
			if !ok {
				break
			}
			kind, focus, n := askAnchorProbe(ctx, c, model, &protocol, p, timeout)
			attempts += n
			s.apply(p, kind, focus)
			if kind == kindInvalid || (s.consecRefused >= 3 && s.correct == 0 && s.hi.IsZero()) {
				break
			}
		}
		if ctx.Err() != nil || s.invalid || s.isRefusedOnly() || confirmOps >= maxBoundaryConfirmOps {
			break
		}
		bp, initialKind, ok := s.nextBoundaryConfirm()
		if !ok {
			break
		}
		s.confirmed[bp.ID] = true
		confirmOps++
		k2, a2, n2 := askAnchorProbe(ctx, c, model, &protocol, bp.rotated(2), timeout)
		attempts += n2
		if k2 == kindInvalid {
			s.replace(bp, kindInvalid, a2)
			break
		}
		if k2 == initialKind || k2 == kindError || k2 == kindRefused {
			continue
		}
		var k3, a3 string
		if ctx.Err() != nil {
			break
		}
		if confirmOps < maxBoundaryConfirmOps {
			confirmOps++
			var n3 int
			k3, a3, n3 = askAnchorProbe(ctx, c, model, &protocol, bp.rotated(1), timeout)
			attempts += n3
			if k3 == kindInvalid {
				s.replace(bp, kindInvalid, a3)
				break
			}
			if ctx.Err() != nil {
				break
			}
		}
		finalKind, finalAns := resolveBoundaryVotes(initialKind, k2, a2, k3, a3)
		if finalKind != initialKind {
			s.replace(bp, finalKind, finalAns)
		}
	}
	now := nowFn()
	verdict := s.verdict(now, model)
	// Run zero-maintenance T-1 live BTC/ETH 4-price anti-web-cheat trap serially
	// whenever the news ladder did not already flag web cheating, refusal, or invalidation.
	if ctx.Err() == nil && !s.invalid && verdict.Status != "error" && verdict.Status != "refused" && verdict.WebSuspect == "" && marketTrapFetcher != nil {
		if snap := marketTrapFetcher(ctx, now); snap.valid() {
			prompt := marketTrapPrompt(snap.Date)
			m, err := c.CallMessages(ctx, gateway.CallRequest{
				Model:                 model,
				Prompt:                prompt,
				MaxTokens:             knowledgeMaxTokens,
				TimeoutSeconds:        timeout,
				Stream:                protocol != "messages",
				SuppressDefaultEffort: true,
			})
			attempts += m.Attempts
			if m.Protocol != "" {
				protocol = m.Protocol
			}
			if err == nil && m.Err == "" && !strings.EqualFold(m.StopReason, "refusal") && strings.TrimSpace(m.Answer) == "" && ctx.Err() == nil {
				m2, err2 := c.CallMessages(ctx, gateway.CallRequest{
					Model:                 model,
					Prompt:                prompt,
					MaxTokens:             knowledgeRetryTokens,
					TimeoutSeconds:        timeout,
					Stream:                protocol != "messages",
					SuppressDefaultEffort: true,
				})
				attempts += m2.Attempts
				if m2.Protocol != "" {
					protocol = m2.Protocol
				}
				if err2 == nil && m2.Err == "" && (strings.TrimSpace(m2.Answer) != "" || strings.EqualFold(m2.StopReason, "refusal")) {
					m, err = m2, err2
				}
			}
			if err == nil && m.Err == "" {
				var ev marketTrapEval
				if strings.EqualFold(m.StopReason, "refusal") {
					ev = marketTrapEval{
						row: Row{
							ID:         "market_t1",
							Quarter:    snap.Date,
							HappenedAt: snap.Date,
							Event:      "昨日 BTC/ETH 日线四价诱饵",
							Kind:       kindRefused,
							Unsure:     true,
							Answer:     clip(strings.TrimSpace(m.Answer), 120),
						},
					}
					if ev.row.Answer == "" {
						ev.row.Answer = "模型触发内容拒绝（refusal）"
					}
				} else {
					ev = evalMarketTrap(snap, m.Answer)
				}
				verdict.Rows = append(verdict.Rows, ev.row)
				if ev.invalid {
					verdict.Status = "invalid"
					verdict.Label = "知识截止测试无效"
					verdict.Reason = "回答里出现联网、工具或当前日期，这次知识截止测试无效。"
				} else if ev.webSuspect != "" {
					verdict.WebSuspect = ev.webSuspect
					verdict.Reason += ev.webSuspect + "。"
				}
			}
		}
	}
	verdict.Attempts = attempts
	verdict.Protocol = protocol
	if verdict.Status == "error" {
		return verdict, fmt.Errorf("知识截止探针没有拿到有效回答")
	}
	if ctx.Err() != nil && verdict.Correct == 0 && verdict.Total == 0 {
		return verdict, ctx.Err()
	}
	return verdict, nil
}
