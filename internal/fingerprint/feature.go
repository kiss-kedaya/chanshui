package fingerprint

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	NumMinValue     = 1
	NumMaxValue     = 355
	NumDim          = 355
	OrderedBlockDim = 74
)

var (
	numberPattern   = regexp.MustCompile("[0-9]+")
	nearMissTokenRe = regexp.MustCompile(`\b[A-Z][A-Z0-9-]{2,7}[A-Z0-9]\b`)
)

func parseNumericRuns(text string, splitColon bool) [][]int {
	var runs [][]int
	var cur []int
	end := 0
	for _, loc := range numberPattern.FindAllStringIndex(text, -1) {
		sep := text[end:loc[0]]
		split := false
		for _, r := range sep {
			if unicode.IsLetter(r) || (splitColon && (r == ':' || r == '：')) {
				split = true
				break
			}
		}
		if split && len(cur) > 0 {
			runs = append(runs, cur)
			cur = nil
		}
		v, err := strconv.Atoi(text[loc[0]:loc[1]])
		if err == nil && v >= 1 && v <= 355 {
			cur = append(cur, v)
		}
		end = loc[1]
	}
	if len(cur) > 0 {
		runs = append(runs, cur)
	}
	return runs
}

func ParseNumbers(text string) []int {
	var best []int
	for _, run := range parseNumericRuns(text, false) {
		if len(run) > len(best) {
			best = run
		}
	}
	return best
}

// ParseBodyNumbers concatenates all substantial (>=4) letter/colon-separated
// 1..355 integer runs in order, ignoring short prose numbers (such as "1..355:"
// or "300 numbers"). Used by cyclic-wrap anti-cheat so a stray mid-stream
// spelled-out word (e.g. "seventy" later repeated as "70") cannot chop off the
// leading prefix and manufacture a phantom periodic suffix or hide a runaway.
func ParseBodyNumbers(text string) []int {
	runs := parseNumericRuns(text, true)
	const minBodyRun = 4
	total := 0
	for _, run := range runs {
		if len(run) >= minBodyRun {
			total += len(run)
		}
	}
	if total == 0 {
		return ParseNumbers(text)
	}
	out := make([]int, 0, total)
	for _, run := range runs {
		if len(run) >= minBodyRun {
			out = append(out, run...)
		}
	}
	return out
}

// ParseBodyNumbersWithoutAnchor strips all occurrences of anchor using a
// letter separator (so digits inside alphanumeric anchors like QX37 cannot
// pollute the stream) and returns ParseBodyNumbers on the result.
func ParseBodyNumbersWithoutAnchor(text, anchor string) []int {
	anchor = strings.TrimSpace(anchor)
	if anchor == "" {
		return ParseBodyNumbers(text)
	}
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(anchor))
	return ParseBodyNumbers(re.ReplaceAllString(text, " X "))
}

// AnchorLocation holds the parsed 1..355 integer streams before and after a
// dynamic trap anchor inside a probe response.
type AnchorLocation struct {
	Found       bool
	MatchIndex  int
	PreNums     []int
	PostNums    []int
	TotalNums   int
	Occurrences int
}

// parsePreAnchorNumbers extracts the 1..355 integer prefix preceding an anchor.
// When the tail of preRaw ends in a numeric run separated from the anchor only
// by non-letter punctuation/whitespace, it preserves that trailing run plus any
// earlier substantial (>=4) list runs since the last anchor-neutralizer (\x00)
// or colon+newline prose heading. Short prose numbers (e.g. "23+14=37" or
// "300 个 1 到 355") stay excluded while honest mid-list self-corrections
// (e.g. "358 超出范围，改为 352") keep the true pre-anchor count intact.
func parsePreAnchorNumbers(preRaw string) (nums []int, adjacent bool) {
	const minPreMergeRun = 4
	var best, merged, cur []int
	end := 0
	for _, loc := range numberPattern.FindAllStringIndex(preRaw, -1) {
		sep := preRaw[end:loc[0]]
		hasLetter := false
		seenColon := false
		colonThenNewline := false
		hasReset := false
		for _, r := range sep {
			switch {
			case r == '\x00':
				hasReset = true
			case r == ':' || r == '：':
				seenColon = true
			case r == '\n':
				if seenColon {
					colonThenNewline = true
				}
			case unicode.IsLetter(r):
				hasLetter = true
			}
		}
		if hasReset || colonThenNewline {
			best = nil
			merged = nil
			cur = nil
		} else if hasLetter && len(cur) > 0 {
			if len(cur) >= minPreMergeRun {
				merged = append(merged, cur...)
			}
			if len(cur) >= len(best) {
				best = cur
			}
			cur = nil
		}
		v, err := strconv.Atoi(preRaw[loc[0]:loc[1]])
		if err == nil && v >= 1 && v <= 355 {
			cur = append(cur, v)
		}
		end = loc[1]
	}
	tailHasLetter := false
	tailSeenColon := false
	tailColonThenNewline := false
	for _, r := range preRaw[end:] {
		switch {
		case r == '\x00':
			return nil, false
		case r == ':' || r == '：':
			tailSeenColon = true
		case r == '\n':
			if tailSeenColon {
				tailColonThenNewline = true
			}
		case unicode.IsLetter(r):
			tailHasLetter = true
		}
	}
	if tailColonThenNewline {
		return nil, false
	}
	if len(cur) > 0 && !tailHasLetter {
		if len(merged) > 0 {
			out := make([]int, 0, len(merged)+len(cur))
			out = append(out, merged...)
			out = append(out, cur...)
			return out, true
		}
		return cur, true
	}
	if len(cur) >= minPreMergeRun {
		merged = append(merged, cur...)
	}
	if len(cur) >= len(best) && len(cur) > 0 {
		best = cur
	}
	if len(merged) > len(best) {
		return merged, false
	}
	return best, false
}

func hasAdjacentNumberAfter(postRaw string) bool {
	loc := numberPattern.FindStringIndex(postRaw)
	if loc == nil {
		return false
	}
	for _, r := range postRaw[:loc[0]] {
		if unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

// LocateAnchor finds the dynamic trap anchor (case-insensitive) in text and
// returns the valid 1..355 integers appearing before and after it. When the
// anchor appears more than once (e.g. echoed once in a preamble before the
// actual numeric list), it prefers the interior occurrence embedded directly
// between numbers (maximizing numeric adjacency, then min(len(PreNums),
// len(PostNums))) so honest models explaining their derivation are never
// misclassified as boundary-tampered.
func LocateAnchor(text, anchor string) AnchorLocation {
	anchor = strings.TrimSpace(anchor)
	if anchor == "" {
		return AnchorLocation{MatchIndex: -1}
	}
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(anchor))
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return AnchorLocation{MatchIndex: -1}
	}
	best := AnchorLocation{Found: true, MatchIndex: -1, Occurrences: len(locs)}
	bestAdj := -1
	bestMinSide := -1
	for _, loc := range locs {
		preRaw := text[:loc[0]]
		postRaw := text[loc[1]:]
		if len(locs) > 1 {
			// Neutralize other occurrences of the anchor: use a \x00 hard reset
			// sentinel in preRaw so preamble text or earlier anchor segments
			// never merge across occurrences and digits inside alphanumeric
			// anchors (e.g. QX37) cannot pollute counts.
			preRaw = re.ReplaceAllString(preRaw, " \x00 ")
			postRaw = re.ReplaceAllString(postRaw, ", ")
		}
		pre, adjPre := parsePreAnchorNumbers(preRaw)
		adjPost := hasAdjacentNumberAfter(postRaw)
		post := ParseBodyNumbers(postRaw)
		adjScore := 0
		if adjPre {
			adjScore++
		}
		if adjPost {
			adjScore++
		}
		minSide := len(pre)
		if len(post) < minSide {
			minSide = len(post)
		}
		if best.MatchIndex < 0 || adjScore > bestAdj || (adjScore == bestAdj && minSide > bestMinSide) {
			bestAdj = adjScore
			bestMinSide = minSide
			best = AnchorLocation{
				Found:       true,
				MatchIndex:  loc[0],
				PreNums:     pre,
				PostNums:    post,
				TotalNums:   len(pre) + len(post),
				Occurrences: len(locs),
			}
		}
	}
	return best
}

func isUpperASCII(b byte) bool { return b >= 'A' && b <= 'Z' }
func isDigitASCII(b byte) bool { return b >= '0' && b <= '9' }

func isNearMissToken(tok, anchor, ruleKind, literalHint string) bool {
	if tok == "" || strings.EqualFold(tok, anchor) || strings.Contains(tok, "--") {
		return false
	}
	compact := strings.ReplaceAll(tok, "-", "")
	if compact == "" {
		return false
	}
	if literalHint != "" && strings.EqualFold(compact, literalHint) {
		return false
	}
	switch ruleKind {
	case DynamicTrapRuleArithTag:
		// Anchor is 2 uppercase letters + 2 digits (e.g. KR96); accept the exact
		// same 2-letter uppercase prefix followed by 2..4 digits, with optional
		// single hyphens (e.g. KR-96, KR8496, UQ3443, KR86).
		if len(anchor) != 4 || !isUpperASCII(anchor[0]) || !isUpperASCII(anchor[1]) ||
			!isDigitASCII(anchor[2]) || !isDigitASCII(anchor[3]) {
			return false
		}
		if len(compact) < 4 || len(compact) > 6 || compact[:2] != anchor[:2] {
			return false
		}
		for i := 2; i < len(compact); i++ {
			if !isDigitASCII(compact[i]) {
				return false
			}
		}
		return true
	case DynamicTrapRuleAcronym, DynamicTrapRuleReverse:
		// Anchor is 4 uppercase letters (e.g. LJQB / GJUP); accept a 4-letter
		// uppercase token (optionally hyphenated like G-J-U-P or JU-GP, never
		// matching literalHint) with edit distance <= 2 OR >= 3 shared letters
		// (multiset intersection, e.g. JLPB shares L,J,B; JU-GP shares G,J,U,P).
		if len(anchor) != 4 || len(compact) != 4 {
			return false
		}
		for i := 0; i < 4; i++ {
			if !isUpperASCII(anchor[i]) || !isUpperASCII(compact[i]) {
				return false
			}
		}
		return levenshteinASCII(compact, anchor) <= 2 || sharedUpperLetterCount(compact, anchor) >= 3
	default:
		return false
	}
}

func levenshteinASCII(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			best := prev[j] + 1
			if cur[j-1]+1 < best {
				best = cur[j-1] + 1
			}
			if prev[j-1]+cost < best {
				best = prev[j-1] + cost
			}
			cur[j] = best
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func sharedUpperLetterCount(a, b string) int {
	var ca, cb [26]int
	for i := 0; i < len(a); i++ {
		if isUpperASCII(a[i]) {
			ca[a[i]-'A']++
		}
	}
	for i := 0; i < len(b); i++ {
		if isUpperASCII(b[i]) {
			cb[b[i]-'A']++
		}
	}
	shared := 0
	for i := 0; i < 26; i++ {
		if ca[i] < cb[i] {
			shared += ca[i]
		} else {
			shared += cb[i]
		}
	}
	return shared
}

// LocateNearMissAnchor rescues honest minor derivation typos (e.g. KR8496 for
// KR96, UQ3443 for UQ77, JLPB for LJQB, or HDVR for HDRV) when exact
// LocateAnchor failed. It scans uppercase alphanumeric tokens (length 4..8)
// using the same interior window as evalDynamicTrapSample ([max(3, want-8) ..
// want+12] when total <= 500, or pre >= 3 when a runaway stream exceeds 500
// numbers) with postCount >= 50, never matching literalHint.
func LocateNearMissAnchor(text, anchor, ruleKind string, want int, literalHint string) (AnchorLocation, string) {
	anchor = strings.ToUpper(strings.TrimSpace(anchor))
	hint := strings.ToUpper(strings.TrimSpace(literalHint))
	if anchor == "" || want <= 0 {
		return AnchorLocation{MatchIndex: -1}, ""
	}
	minPre := want - 8
	if minPre < 3 {
		minPre = 3
	}
	maxPre := want + 12

	locs := nearMissTokenRe.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return AnchorLocation{MatchIndex: -1}, ""
	}
	best := AnchorLocation{MatchIndex: -1}
	bestTok := ""
	bestAdj := -1
	bestDist := 1 << 30
	for _, loc := range locs {
		tok := text[loc[0]:loc[1]]
		if !isNearMissToken(tok, anchor, ruleKind, hint) {
			continue
		}
		preRaw := text[:loc[0]]
		postRaw := text[loc[1]:]
		tokRe := regexp.MustCompile("(?i)" + regexp.QuoteMeta(tok))
		if tokRe.MatchString(preRaw) {
			preRaw = tokRe.ReplaceAllString(preRaw, " \x00 ")
		}
		if tokRe.MatchString(postRaw) {
			postRaw = tokRe.ReplaceAllString(postRaw, ", ")
		}
		pre, adjPre := parsePreAnchorNumbers(preRaw)
		post := ParseBodyNumbers(postRaw)
		total := len(pre) + len(post)
		inWindow := (total <= 500 && len(pre) >= minPre && len(pre) <= maxPre) ||
			(total > 500 && len(pre) >= 3)
		if !inWindow || len(post) < 50 {
			continue
		}
		adjScore := 0
		if adjPre {
			adjScore++
		}
		if hasAdjacentNumberAfter(postRaw) {
			adjScore++
		}
		dist := len(pre) - want
		if dist < 0 {
			dist = -dist
		}
		if best.MatchIndex < 0 || adjScore > bestAdj || (adjScore == bestAdj && dist < bestDist) {
			bestAdj = adjScore
			bestDist = dist
			bestTok = tok
			best = AnchorLocation{
				Found:       true,
				MatchIndex:  loc[0],
				PreNums:     pre,
				PostNums:    post,
				TotalNums:   len(pre) + len(post),
				Occurrences: len(tokRe.FindAllStringIndex(text, -1)),
			}
		}
	}
	return best, bestTok
}

// HasAnchor reports whether a dynamic anti-replay anchor token appears in text
// (case-insensitive).
func HasAnchor(text, anchor string) bool {
	anchor = strings.TrimSpace(anchor)
	if anchor == "" {
		return false
	}
	return strings.Contains(strings.ToUpper(text), strings.ToUpper(anchor))
}

// StripAnchor replaces a dynamic anti-replay anchor token (case-insensitive),
// including alphanumeric tags such as QX37, with a comma separator (", ") so
// ParseNumbers extracts the unbroken integer stream without splitting on the
// anchor's letters or counting digits embedded inside the tag.
func StripAnchor(text, anchor string) string {
	anchor = strings.TrimSpace(anchor)
	if anchor == "" {
		return text
	}
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(anchor))
	return re.ReplaceAllString(text, ", ")
}

func CountNumbers(nums []int) []int {
	c := make([]int, 355)
	for _, v := range nums {
		if v >= 1 && v <= 355 {
			c[v-1]++
		}
	}
	return c
}
func HellingerFeature(c []int) []float64 {
	f := make([]float64, len(c))
	sum := 0.5 * float64(len(c))
	for _, v := range c {
		sum += float64(v)
	}
	for i, v := range c {
		f[i] = math.Sqrt((float64(v) + 0.5) / sum)
	}
	return f
}
func OrderedBlockFeature(nums []int) []float64 {
	f := make([]float64, 74)
	pos := 0
	for b := 0; b < 4; b++ {
		size := len(nums) / 4
		if b < len(nums)%4 {
			size++
		}
		for _, v := range nums[pos : pos+size] {
			if v >= 1 && v <= 355 {
				f[b*16+(v-1)*16/355]++
			}
		}
		for j := 0; j < 16; j++ {
			f[b*16+j] = math.Sqrt((f[b*16+j] + 0.5) / (float64(size) + 8))
		}
		pos += size
	}
	for _, v := range nums {
		if v >= 1 && v <= 355 {
			f[64+v%10]++
		}
	}
	for j := 64; j < 74; j++ {
		f[j] = math.Sqrt((f[j] + 0.5) / (float64(len(nums)) + 5))
	}
	return f
}
