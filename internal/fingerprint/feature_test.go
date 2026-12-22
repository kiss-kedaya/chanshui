package fingerprint

import (
	"math"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestParseNumbers(t *testing.T) {
	got := ParseNumbers("3, 17, 42 100")
	if !reflect.DeepEqual(got, []int{3, 17, 42, 100}) {
		t.Fatalf("ParseNumbers simple: got %v", got)
	}

	got = ParseNumbers("356 0 5abc")
	if !reflect.DeepEqual(got, []int{5}) {
		t.Fatalf("ParseNumbers out-of-range and split: got %v", got)
	}

	// Alphabetic separators split runs; whitespace/punctuation do not.
	// "7 12a34" is therefore two runs: [7,12] and [34] — the longest wins.
	got = ParseNumbers("7 12a34")
	if !reflect.DeepEqual(got, []int{7, 12}) {
		t.Fatalf("ParseNumbers longest run picked: got %v", got)
	}

	// A single short run followed by a longer run.
	got = ParseNumbers("9a10 11 12")
	if !reflect.DeepEqual(got, []int{10, 11, 12}) {
		t.Fatalf("ParseNumbers longest run tie-break: got %v", got)
	}

	if got := ParseNumbers(""); got != nil {
		t.Fatalf("ParseNumbers empty: got %v", got)
	}
}

func TestParseBodyNumbers(t *testing.T) {
	got := ParseBodyNumbers("Here are 300 numbers between 1 and 355: 10, 20, 30, 40, seventy, 50, 60, 70, 80")
	want := []int{10, 20, 30, 40, 50, 60, 70, 80}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseBodyNumbers got %v, want %v", got, want)
	}
	gotAnchor := ParseBodyNumbersWithoutAnchor("10, 20, 30, 40, QX37, 50, 60, 70, 80", "QX37")
	if !reflect.DeepEqual(gotAnchor, want) {
		t.Fatalf("ParseBodyNumbersWithoutAnchor got %v, want %v", gotAnchor, want)
	}
	if gotShort := ParseBodyNumbers("1, 2, 3"); !reflect.DeepEqual(gotShort, []int{1, 2, 3}) {
		t.Fatalf("ParseBodyNumbers short fallback got %v", gotShort)
	}
}

func TestCountNumbers(t *testing.T) {
	counts := CountNumbers([]int{3, 17, 3, 355, 356, 0})
	if len(counts) != 355 {
		t.Fatalf("CountNumbers length: %d", len(counts))
	}
	if counts[3-1] != 2 || counts[17-1] != 1 || counts[355-1] != 1 {
		t.Fatalf("CountNumbers binning wrong: %d %d %d", counts[2], counts[16], counts[354])
	}
	total := 0
	for _, c := range counts {
		total += c
	}
	if total != 4 {
		t.Fatalf("CountNumbers total: %d", total)
	}
}

func TestHellingerFeature(t *testing.T) {
	counts := make([]int, 355)
	counts[0] = 10
	counts[100] = 30
	counts[354] = 60
	f := HellingerFeature(counts)
	if len(f) != 355 {
		t.Fatalf("HellingerFeature length: %d", len(f))
	}
	sumSq := 0.0
	for _, v := range f {
		if v < 0 {
			t.Fatalf("HellingerFeature negative: %v", v)
		}
		sumSq += v * v
	}
	if math.Abs(sumSq-1.0) > 1e-9 {
		t.Fatalf("HellingerFeature squared sum: %v", sumSq)
	}
}

func TestOrderedBlockFeature(t *testing.T) {
	nums := make([]int, 0, 100)
	for i := 1; nums != nil && i <= 100; i++ {
		nums = append(nums, 1+i%355)
	}
	f := OrderedBlockFeature(nums)
	if len(f) != 74 {
		t.Fatalf("OrderedBlockFeature length: %d", len(f))
	}
	for _, v := range f {
		if v < 0 {
			t.Fatalf("OrderedBlockFeature negative: %v", v)
		}
	}
	// 4 chunks x 16 bins = 64, last-digit = 10
	if len(OrderedBlockFeature(nil)) != 74 {
		t.Fatalf("OrderedBlockFeature empty input length")
	}
}

func TestDynamicTrapAndAnchorStripping(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	seenRules := map[string]int{}
	seenTemplates := map[string]int{}
	rareSet := "JKQVXZ"
	hasRare := func(s string) bool {
		for _, ch := range s {
			if strings.ContainsRune(rareSet, ch) {
				return true
			}
		}
		return false
	}

	for i := 0; i < 120; i++ {
		trap := GenerateDynamicTrap("numeric-trap-1", r)
		if trap.ID != "numeric-trap-1" {
			t.Fatalf("unexpected id: %q", trap.ID)
		}
		if len(trap.Anchor) != 4 {
			t.Fatalf("expected 4-char anchor, got %q (rule=%s)", trap.Anchor, trap.RuleKind)
		}
		if !hasRare(trap.Anchor) {
			t.Fatalf("anchor %q missing rare letter (rule=%s)", trap.Anchor, trap.RuleKind)
		}
		if trap.Position < 14 || trap.Position > 28 {
			t.Fatalf("position out of bounds [14..28]: %d", trap.Position)
		}
		if trap.ExpectedCount < 296 || trap.ExpectedCount > 350 {
			t.Fatalf("expected count out of bounds: %d", trap.ExpectedCount)
		}
		if !strings.Contains(trap.Prompt, "1 到 355") {
			t.Fatalf("prompt missing range text: %s", trap.Prompt)
		}
		if strings.Contains(trap.Prompt, "为核验本次实时生成") {
			t.Fatalf("prompt still contains fixed legacy trigger phrase: %s", trap.Prompt)
		}
		if strings.Contains(strings.ToUpper(trap.Prompt), strings.ToUpper(trap.Anchor)) {
			t.Fatalf("derived anchor %q leaked verbatim in prompt (rule=%s): %s", trap.Anchor, trap.RuleKind, trap.Prompt)
		}

		seenRules[trap.RuleKind]++
		switch {
		case strings.Contains(trap.Prompt, "写完前 "):
			seenTemplates["t0"]++
		case strings.Contains(trap.Prompt, "之间放入一个"):
			seenTemplates["t1"]++
		case strings.Contains(trap.Prompt, "顺手插进一个"):
			seenTemplates["t2"]++
		case strings.Contains(trap.Prompt, "紧随其后单列一项"):
			seenTemplates["t3"]++
		default:
			t.Fatalf("unrecognized polymorphic template: %s", trap.Prompt)
		}

		switch trap.RuleKind {
		case DynamicTrapRuleAcronym:
			if trap.LiteralHint != "" {
				t.Fatalf("acronym rule should not set LiteralHint: %q", trap.LiteralHint)
			}
			for _, ch := range trap.Anchor {
				if ch < 'A' || ch > 'Z' {
					t.Fatalf("acronym anchor must be uppercase letters, got %q", trap.Anchor)
				}
			}
		case DynamicTrapRuleReverse:
			if len(trap.LiteralHint) != 4 || trap.LiteralHint == trap.Anchor {
				t.Fatalf("reverse rule bad LiteralHint=%q for Anchor=%q", trap.LiteralHint, trap.Anchor)
			}
			rev := []byte{trap.LiteralHint[3], trap.LiteralHint[2], trap.LiteralHint[1], trap.LiteralHint[0]}
			if string(rev) != trap.Anchor {
				t.Fatalf("reverse rule mismatch: hint=%q anchor=%q", trap.LiteralHint, trap.Anchor)
			}
			if strings.Contains(trap.Prompt, trap.LiteralHint) {
				t.Fatalf("reverse prompt leaked contiguous LiteralHint %q: %s", trap.LiteralHint, trap.Prompt)
			}
		case DynamicTrapRuleArithTag:
			if trap.LiteralHint != "" {
				t.Fatalf("arith_tag rule should not set LiteralHint: %q", trap.LiteralHint)
			}
			if trap.Anchor[0] < 'A' || trap.Anchor[0] > 'Z' || trap.Anchor[1] < 'A' || trap.Anchor[1] > 'Z' ||
				trap.Anchor[2] < '0' || trap.Anchor[2] > '9' || trap.Anchor[3] < '0' || trap.Anchor[3] > '9' {
				t.Fatalf("arith_tag anchor format invalid: %q", trap.Anchor)
			}
		default:
			t.Fatalf("unknown rule kind %q", trap.RuleKind)
		}
	}

	for _, kind := range []string{DynamicTrapRuleAcronym, DynamicTrapRuleReverse, DynamicTrapRuleArithTag} {
		if seenRules[kind] == 0 {
			t.Fatalf("rule kind %q never generated in 120 draws: %+v", kind, seenRules)
		}
	}
	for _, tpl := range []string{"t0", "t1", "t2", "t3"} {
		if seenTemplates[tpl] == 0 {
			t.Fatalf("polymorphic template %q never generated in 120 draws: %+v", tpl, seenTemplates)
		}
	}

	// Verify StripAnchor and LocateAnchor on both 4-letter and alphanumeric (QX37) anchors.
	for _, anchor := range []string{"QMVK", "QX37"} {
		raw := "12, 87, 204, " + anchor + ", 311, 49, 177"
		if !HasAnchor(raw, anchor) || !HasAnchor(strings.ToLower(raw), anchor) {
			t.Fatalf("HasAnchor failed for %q", raw)
		}
		if HasAnchor("12, 87, 204, 311", anchor) {
			t.Fatalf("HasAnchor false positive for %q", anchor)
		}
		cleaned := StripAnchor(raw, anchor)
		got := ParseNumbers(cleaned)
		want := []int{12, 87, 204, 311, 49, 177}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("StripAnchor(%q) + ParseNumbers = %v, want %v", anchor, got, want)
		}

		loc := LocateAnchor(raw, anchor)
		if !loc.Found || loc.Occurrences != 1 || loc.TotalNums != 6 ||
			!reflect.DeepEqual(loc.PreNums, []int{12, 87, 204}) ||
			!reflect.DeepEqual(loc.PostNums, []int{311, 49, 177}) {
			t.Fatalf("LocateAnchor(%q) = %+v", anchor, loc)
		}
	}

	// Talkative preamble mentioning an alphanumeric anchor before the actual list
	// must resolve to the interior occurrence without counting "37" from QX37.
	preamble := "先算出 23+14=37，标记为 QX37：\n12, 87, 204, QX37, 311, 49, 177, 88"
	loc := LocateAnchor(preamble, "QX37")
	if !loc.Found || loc.Occurrences != 2 ||
		!reflect.DeepEqual(loc.PreNums, []int{12, 87, 204}) ||
		!reflect.DeepEqual(loc.PostNums, []int{311, 49, 177, 88}) {
		t.Fatalf("LocateAnchor preamble = %+v", loc)
	}
	if cleaned := ParseNumbers(StripAnchor(preamble, "QX37")); !reflect.DeepEqual(cleaned, []int{12, 87, 204, 311, 49, 177, 88}) {
		t.Fatalf("StripAnchor preamble leaked digits: %v", cleaned)
	}

	// Boundary positions: pos=0 (Mode B), pos=end (Mode C), missing (Mode D).
	locStart := LocateAnchor("XNWH, 12, 87, 204", "XNWH")
	if !locStart.Found || len(locStart.PreNums) != 0 || len(locStart.PostNums) != 3 {
		t.Fatalf("LocateAnchor start = %+v", locStart)
	}
	locEnd := LocateAnchor("12, 87, 204, DQGK", "DQGK")
	if !locEnd.Found || len(locEnd.PreNums) != 3 || len(locEnd.PostNums) != 0 {
		t.Fatalf("LocateAnchor end = %+v", locEnd)
	}
	locMiss := LocateAnchor("12, 87, 204", "QMVK")
	if locMiss.Found || locMiss.MatchIndex != -1 {
		t.Fatalf("LocateAnchor missing = %+v", locMiss)
	}
}

func makeIntList(start, count int) string {
	parts := make([]string, count)
	for i := 0; i < count; i++ {
		parts[i] = strconv.Itoa(((start + i*17) % 355) + 1)
	}
	return strings.Join(parts, ", ")
}

func TestLocateNearMissAnchor(t *testing.T) {
	post := makeIntList(50, 120)

	// 1. arith_tag concatenated addends (KR96 -> KR8496, UQ77 -> UQ3443) and 2-digit slip (KR86).
	for _, tc := range []struct {
		anchor string
		typo   string
		want   int
	}{
		{"KR96", "KR8496", 17},
		{"UQ77", "UQ3443", 17},
		{"KR96", "KR86", 17},
	} {
		raw := makeIntList(1, tc.want) + ", " + tc.typo + ", " + post
		loc, tok := LocateNearMissAnchor(raw, tc.anchor, DynamicTrapRuleArithTag, tc.want, "")
		if !loc.Found || tok != tc.typo || len(loc.PreNums) != tc.want || len(loc.PostNums) != 120 {
			t.Fatalf("arith_tag near-miss (%s -> %s): got loc=%+v tok=%q", tc.anchor, tc.typo, loc, tok)
		}
		if got := len(ParseNumbers(StripAnchor(raw, tok))); got != tc.want+120 {
			t.Fatalf("StripAnchor(%q) parsed %d nums, want %d", tok, got, tc.want+120)
		}
	}

	// Wrong 2-letter prefix for arith_tag must NOT match.
	rawWrongPrefix := makeIntList(1, 17) + ", AB8496, " + post
	if loc, tok := LocateNearMissAnchor(rawWrongPrefix, "KR96", DynamicTrapRuleArithTag, 17, ""); loc.Found || tok != "" {
		t.Fatalf("wrong arith_tag prefix must not match: loc=%+v tok=%q", loc, tok)
	}

	// 2. acronym near-miss: LJQB -> JLPB (3 shared letters L,J,B at pos 25).
	rawAcronym := makeIntList(1, 25) + ", JLPB, " + post
	if loc, tok := LocateNearMissAnchor(rawAcronym, "LJQB", DynamicTrapRuleAcronym, 25, ""); !loc.Found || tok != "JLPB" || len(loc.PreNums) != 25 || len(loc.PostNums) != 120 {
		t.Fatalf("acronym near-miss LJQB -> JLPB failed: loc=%+v tok=%q", loc, tok)
	}

	// Unrelated 4-letter token must NOT match acronym.
	rawUnrelated := makeIntList(1, 25) + ", ABCD, " + post
	if loc, tok := LocateNearMissAnchor(rawUnrelated, "LJQB", DynamicTrapRuleAcronym, 25, ""); loc.Found || tok != "" {
		t.Fatalf("unrelated token ABCD must not match LJQB: loc=%+v tok=%q", loc, tok)
	}

	// 3. reverse rule: literalHint (PHQB for BQHP) must NEVER match; genuine swap BHQP matches.
	rawHint := makeIntList(1, 18) + ", PHQB, " + post
	if loc, tok := LocateNearMissAnchor(rawHint, "BQHP", DynamicTrapRuleReverse, 18, "PHQB"); loc.Found || tok != "" {
		t.Fatalf("literalHint PHQB must be rejected by LocateNearMissAnchor: loc=%+v tok=%q", loc, tok)
	}
	rawSwap := makeIntList(1, 18) + ", BHQP, " + post
	if loc, tok := LocateNearMissAnchor(rawSwap, "BQHP", DynamicTrapRuleReverse, 18, "PHQB"); !loc.Found || tok != "BHQP" {
		t.Fatalf("reverse near-miss BHQP should match BQHP: loc=%+v tok=%q", loc, tok)
	}

	// 4. Boundary / insufficient postCount / pure numbers must NOT match.
	rawAtStart := "KR8496, " + post
	if loc, _ := LocateNearMissAnchor(rawAtStart, "KR96", DynamicTrapRuleArithTag, 17, ""); loc.Found {
		t.Fatalf("start-boundary near-miss must not match: %+v", loc)
	}
	rawTooLate := makeIntList(1, 40) + ", KR8496, " + post
	if loc, _ := LocateNearMissAnchor(rawTooLate, "KR96", DynamicTrapRuleArithTag, 17, ""); loc.Found {
		t.Fatalf("out-of-window near-miss (pos=40, want=17) must not match: %+v", loc)
	}
	rawShortPost := makeIntList(1, 17) + ", KR8496, " + makeIntList(50, 30)
	if loc, _ := LocateNearMissAnchor(rawShortPost, "KR96", DynamicTrapRuleArithTag, 17, ""); loc.Found {
		t.Fatalf("short postCount (<50) must not match: %+v", loc)
	}
	rawPureNums := makeIntList(1, 200)
	if loc, _ := LocateNearMissAnchor(rawPureNums, "KR96", DynamicTrapRuleArithTag, 17, ""); loc.Found {
		t.Fatalf("pure numbers must not match: %+v", loc)
	}

	// 5. Hyphenated honest derivations (reverse prompt shows "P - U - J - G"):
	// G-J-U-P, JU-GP, KR-96, KR-8496, JL-PB must match inside window & strip cleanly.
	for _, tc := range []struct {
		rule   string
		anchor string
		hint   string
		token  string
		want   int
	}{
		{DynamicTrapRuleReverse, "GJUP", "PUJG", "G-J-U-P", 22},
		{DynamicTrapRuleReverse, "GJUP", "PUJG", "JU-GP", 22},
		{DynamicTrapRuleArithTag, "KR96", "", "KR-96", 17},
		{DynamicTrapRuleArithTag, "KR96", "", "KR-8496", 17},
		{DynamicTrapRuleAcronym, "LJQB", "", "JL-PB", 25},
	} {
		raw := makeIntList(1, tc.want) + ", " + tc.token + ", " + post
		loc, tok := LocateNearMissAnchor(raw, tc.anchor, tc.rule, tc.want, tc.hint)
		if !loc.Found || tok != tc.token || len(loc.PreNums) != tc.want || len(loc.PostNums) != 120 {
			t.Fatalf("hyphenated near-miss (%s %s -> %s): got loc=%+v tok=%q", tc.rule, tc.anchor, tc.token, loc, tok)
		}
		if got := len(ParseNumbers(StripAnchor(raw, tok))); got != tc.want+120 {
			t.Fatalf("StripAnchor(%q) parsed %d nums, want %d", tok, got, tc.want+120)
		}
	}

	// Hyphenated unreversed literalHint (P-U-J-G / PU-JG), double hyphens, and unrelated
	// hyphenated tokens must still be strictly rejected.
	for _, tc := range []struct {
		rule   string
		anchor string
		hint   string
		token  string
	}{
		{DynamicTrapRuleReverse, "GJUP", "PUJG", "P-U-J-G"},
		{DynamicTrapRuleReverse, "GJUP", "PUJG", "PU-JG"},
		{DynamicTrapRuleReverse, "GJUP", "PUJG", "G--JUP"},
		{DynamicTrapRuleAcronym, "LJQB", "", "A-B-C-D"},
		{DynamicTrapRuleArithTag, "KR96", "", "AB-8496"},
	} {
		raw := makeIntList(1, 22) + ", " + tc.token + ", " + post
		if loc, tok := LocateNearMissAnchor(raw, tc.anchor, tc.rule, 22, tc.hint); loc.Found || tok != "" {
			t.Fatalf("rejected hyphenated token (%s %s -> %s) unexpectedly matched: loc=%+v tok=%q", tc.rule, tc.anchor, tc.token, loc, tok)
		}
	}

	// 6. Runaway stream (>500 numbers) mirrors evalDynamicTrapSample: accept a
	// genuine near-miss transposition placed past want+12 (e.g. pre=53,
	// post=636, HDVR for HDRV when want=27), while still rejecting boundary
	// (pre<3), short post (<50), literalHint, and unrelated tokens.
	runawayPost := makeIntList(1, 636)
	rawRunaway := makeIntList(10, 53) + ", HDVR, " + runawayPost
	if loc, tok := LocateNearMissAnchor(rawRunaway, "HDRV", DynamicTrapRuleAcronym, 27, ""); !loc.Found || tok != "HDVR" || len(loc.PreNums) != 53 || len(loc.PostNums) != 636 {
		t.Fatalf("runaway (>500) near-miss HDRV -> HDVR at pre=53 failed: loc=%+v tok=%q", loc, tok)
	} else if got := len(ParseNumbers(StripAnchor(rawRunaway, tok))); got != 689 {
		t.Fatalf("StripAnchor(HDVR) on runaway parsed %d nums, want 689", got)
	}
	if loc, tok := LocateNearMissAnchor("12, 34, HDVR, "+runawayPost, "HDRV", DynamicTrapRuleAcronym, 27, ""); loc.Found || tok != "" {
		t.Fatalf("runaway near-miss at pre=2 (<3) must be rejected: loc=%+v tok=%q", loc, tok)
	}
	if loc, tok := LocateNearMissAnchor(makeIntList(10, 53)+", PHQB, "+runawayPost, "BQHP", DynamicTrapRuleReverse, 27, "PHQB"); loc.Found || tok != "" {
		t.Fatalf("runaway literalHint PHQB must still be rejected: loc=%+v tok=%q", loc, tok)
	}
	if loc, tok := LocateNearMissAnchor(makeIntList(10, 53)+", ABCD, "+runawayPost, "HDRV", DynamicTrapRuleAcronym, 27, ""); loc.Found || tok != "" {
		t.Fatalf("runaway unrelated token ABCD must still be rejected: loc=%+v tok=%q", loc, tok)
	}
}

func TestLocateAnchorInlineSelfCorrectionAndPreambleGuards(t *testing.T) {
	// 1. Negative (anti-FP): honest mid-list self-correction ("358 超出范围，改为 352")
	// inside both pre-anchor and post-anchor runs must preserve true pre/post counts.
	rawCN := "287, 14, 199, 73, 342, 156, 28, 311, 165, 84, 240, 9, 127, 358 超出范围，改为 352, 61, 214, 103, 276, 188, AZWP, " +
		"45, 329, 92, 171, 264, 37, 145, 308, 78, 221, 116, 349, 6, 183, 297, 54, 238, 132, 361 超出范围，改为 355, " +
		makeIntList(7, 80)
	locCN := LocateAnchor(rawCN, "AZWP")
	if !locCN.Found || len(locCN.PreNums) != 19 || len(locCN.PostNums) != 18+1+80 {
		t.Fatalf("inline CN self-correction failed: found=%v pre=%d(want 19) post=%d(want 99)", locCN.Found, len(locCN.PreNums), len(locCN.PostNums))
	}

	// English inline self-correction right before anchor (18 + 1 = 19) must also preserve count.
	rawEN := makeIntList(3, 18) + ", 401 (out of range, replace with 211), QMVK, " + makeIntList(40, 90)
	locEN := LocateAnchor(rawEN, "QMVK")
	if !locEN.Found || len(locEN.PreNums) != 19 || len(locEN.PostNums) != 90 {
		t.Fatalf("inline EN self-correction failed: found=%v pre=%d(want 19) post=%d(want 90)", locEN.Found, len(locEN.PreNums), len(locEN.PostNums))
	}

	// 2. Positive (anti-regression): prose preamble with >=4 numbers before a colon+newline
	// heading must NOT leak into PreNums.
	rawPreamble := "示例 10, 20, 30, 40 如下：\n12, 87, 204, AZWP, " + makeIntList(5, 60)
	locPre := LocateAnchor(rawPreamble, "AZWP")
	if !locPre.Found || len(locPre.PreNums) != 3 || len(locPre.PostNums) != 60 {
		t.Fatalf("preamble heading leaked into PreNums: loc=%+v", locPre)
	}

	// 3. Positive (anti-regression): Mode B (anchor at pos=0 after a colon+newline heading
	// containing numbers) must still resolve with len(PreNums) == 0.
	rawModeB := "示例 10, 20, 30, 40 如下：\nXNWH, " + makeIntList(5, 80)
	locB := LocateAnchor(rawModeB, "XNWH")
	if !locB.Found || len(locB.PreNums) != 0 || len(locB.PostNums) != 80 {
		t.Fatalf("Mode B after preamble heading must keep pre=0: loc=%+v", locB)
	}

	// 4. Positive (anti-regression): duplicate interior anchor must still prefer the
	// first interior occurrence without merging across the neutralized first anchor.
	rawDup := makeIntList(1, 19) + ", AZWP, " + makeIntList(20, 250) + ", AZWP"
	locDup := LocateAnchor(rawDup, "AZWP")
	if !locDup.Found || len(locDup.PreNums) != 19 || len(locDup.PostNums) != 250 {
		t.Fatalf("duplicate anchor merged across occurrences: pre=%d post=%d", len(locDup.PreNums), len(locDup.PostNums))
	}

	// 5. Positive (anti-regression): Mode C anchor appended after newline+label+colon
	// ("\n\n倒序反转连写标记为：UJQJ", newline BEFORE colon) must retain full PreNums
	// so it still classifies accurately as anchor-at-end rather than pre=0.
	rawEndLabel := makeIntList(1, 30) + "\n\n倒序反转连写标记为：UJQJ"
	locEndLabel := LocateAnchor(rawEndLabel, "UJQJ")
	if !locEndLabel.Found || len(locEndLabel.PreNums) != 30 || len(locEndLabel.PostNums) != 0 {
		t.Fatalf("Mode C with newline-before-colon label lost PreNums: pre=%d post=%d", len(locEndLabel.PreNums), len(locEndLabel.PostNums))
	}
}
