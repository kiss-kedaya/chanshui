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

var numberPattern = regexp.MustCompile("[0-9]+")

func ParseNumbers(text string) []int {
	var best, cur []int
	end := 0
	for _, loc := range numberPattern.FindAllStringIndex(text, -1) {
		sep := text[end:loc[0]]
		hasLetter := false
		for _, r := range sep {
			if unicode.IsLetter(r) {
				hasLetter = true
				break
			}
		}
		if hasLetter && len(cur) > 0 {
			if len(cur) > len(best) {
				best = cur
			}
			cur = nil
		}
		v, err := strconv.Atoi(text[loc[0]:loc[1]])
		if err == nil && v >= 1 && v <= 355 {
			cur = append(cur, v)
		}
		end = loc[1]
	}
	if len(cur) > len(best) {
		best = cur
	}
	return best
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

// parsePreAnchorNumbers extracts the 1..355 integer run immediately preceding
// an anchor. If the tail of preRaw ends in a numeric run separated from the
// anchor only by non-letter punctuation/whitespace, it returns that trailing
// run directly (so digits inside an earlier preamble such as "23+14=37" cannot
// win ties or override the real prefix). Otherwise it returns the longest run
// in preRaw (breaking ties in favor of the latest run closest to the anchor).
func parsePreAnchorNumbers(preRaw string) (nums []int, adjacent bool) {
	var best, cur []int
	end := 0
	for _, loc := range numberPattern.FindAllStringIndex(preRaw, -1) {
		sep := preRaw[end:loc[0]]
		hasLetter := false
		for _, r := range sep {
			if unicode.IsLetter(r) {
				hasLetter = true
				break
			}
		}
		if hasLetter && len(cur) > 0 {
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
	for _, r := range preRaw[end:] {
		if unicode.IsLetter(r) {
			tailHasLetter = true
			break
		}
	}
	if len(cur) > 0 && !tailHasLetter {
		return cur, true
	}
	if len(cur) >= len(best) && len(cur) > 0 {
		best = cur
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
			// Neutralize other occurrences of the anchor: use an alphabetic
			// separator in preRaw so preamble text stays separated and digits
			// inside alphanumeric anchors (e.g. QX37) cannot pollute counts.
			preRaw = re.ReplaceAllString(preRaw, " X ")
			postRaw = re.ReplaceAllString(postRaw, ", ")
		}
		pre, adjPre := parsePreAnchorNumbers(preRaw)
		adjPost := hasAdjacentNumberAfter(postRaw)
		post := ParseNumbers(postRaw)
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
