package iq

import (
	"bytes"
	"fmt"
	"image/png"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/image/font/sfnt"
)

func TestGenChartMeta(t *testing.T) {
	q := GenChart(rand.New(rand.NewSource(7)))
	if q.ID != "vision" || q.Title != "K线读数" || q.MaxScore != 20 || q.LimitSec != 150 {
		t.Fatalf("vision meta: %+v", q)
	}
	if !hasTag(q.Tags, VisionChartV2Tag) {
		t.Fatalf("v2 vision missing tag %q: %v", VisionChartV2Tag, q.Tags)
	}
	if len(q.ImagePNG) == 0 {
		t.Fatal("vision has no image")
	}
	img, err := png.Decode(bytes.NewReader(q.ImagePNG))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() < chartV2MinW || b.Dx() > chartV2MaxW || b.Dy() < chartV2MinH || b.Dy() > chartV2MaxH {
		t.Fatalf("image %dx%d, want W in [%d,%d] H in [%d,%d]", b.Dx(), b.Dy(), chartV2MinW, chartV2MaxW, chartV2MinH, chartV2MaxH)
	}
	seenDims := map[string]bool{}
	for s := int64(1); s <= 12; s++ {
		qs := chartFromSeed(s)
		im, err := png.Decode(bytes.NewReader(qs.ImagePNG))
		if err != nil {
			t.Fatalf("seed %d decode: %v", s, err)
		}
		bd := im.Bounds()
		if bd.Dx() < chartV2MinW || bd.Dx() > chartV2MaxW || bd.Dy() < chartV2MinH || bd.Dy() > chartV2MaxH {
			t.Fatalf("seed %d bounds %dx%d out of range", s, bd.Dx(), bd.Dy())
		}
		seenDims[fmt.Sprintf("%dx%d", bd.Dx(), bd.Dy())] = true
	}
	if len(seenDims) < 4 {
		t.Fatalf("expected jittered canvas dimensions across seeds, got %v", seenDims)
	}
	if !strings.Contains(q.Prompt, "D01-D20") || !strings.Contains(q.Prompt, "最终答案: ") {
		t.Fatalf("v2 prompt missing expected instructions: %q", q.Prompt)
	}
	sum, err := strconv.Atoi(q.Answer)
	if err != nil || sum < chartBarsV2*80 || sum > chartBarsV2*150 {
		t.Fatalf("v2 answer %q out of plausible 20-bar sum range", q.Answer)
	}
}

func TestChartV2BarsInvariants(t *testing.T) {
	seeds := []int64{0, 1, 2, 7, 11, 42, 999, 123456789, 1 << 60}
	for s := int64(100); s < 600; s++ {
		seeds = append(seeds, s)
	}
	for _, seed := range seeds {
		bars := randomChartBarsV2(seed)
		if len(bars) != chartBarsV2 {
			t.Fatalf("seed %d: len(bars) = %d, want %d", seed, len(bars), chartBarsV2)
		}
		if bars[0][0] < 96 || bars[0][0] > 135 {
			t.Fatalf("seed %d: start openP = %d, want 96..135", seed, bars[0][0])
		}
		ymin, ymax := bars[0][2], bars[0][1]
		sum := 0
		for i, b := range bars {
			o, hi, lo, c := b[0], b[1], b[2], b[3]
			if c == o {
				t.Fatalf("seed %d bar %d is flat: %v", seed, i+1, b)
			}
			if hi <= max(o, c) || lo >= min(o, c) {
				t.Fatalf("seed %d bar %d invalid wicks: %v", seed, i+1, b)
			}
			if i > 0 && o != bars[i-1][3] {
				t.Fatalf("seed %d bar %d opens at %d, prev close %d", seed, i+1, o, bars[i-1][3])
			}
			ymin = min(ymin, lo)
			ymax = max(ymax, hi)
			sum += c
		}
		paddedSpan := (ymax + 2) - (ymin - 2)
		if paddedSpan > 22 {
			t.Fatalf("seed %d: padded span %d > 22 (ymin=%d ymax=%d)", seed, paddedSpan, ymin-2, ymax+2)
		}
		if seed == 7 || seed == 42 {
			q := chartFromSeed(seed)
			if q.Answer != strconv.Itoa(sum) {
				t.Fatalf("seed %d: chartFromSeed answer %q != direct close sum %d", seed, q.Answer, sum)
			}
		}
	}
}

func TestJudgeChartV2AndLegacy(t *testing.T) {
	// v2 20-bar smooth scoring: 0->20, <=2->16, <=5->10, >5->0
	qV2 := GenChart(rand.New(rand.NewSource(11)))
	wantV2, err := strconv.Atoi(qV2.Answer)
	if err != nil {
		t.Fatalf("v2 answer %q: %v", qV2.Answer, err)
	}
	v2Cases := []struct {
		text string
		earn int
		half bool
		tag  string
	}{
		{"最终答案: " + qV2.Answer, 20, false, ""},
		{qV2.Answer, 20, false, ""},
		{"最终答案: " + strconv.Itoa(wantV2+2), 16, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantV2-2), 16, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantV2+3), 10, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantV2+5), 10, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantV2-5), 10, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantV2+6), 0, false, ""},
		{"最终答案: " + strconv.Itoa(wantV2-6), 0, false, ""},
		{"", 0, false, ""},
	}
	for _, c := range v2Cases {
		earned, half, tags := Judge(qV2, c.text)
		if earned != c.earn || half != c.half {
			t.Fatalf("v2 %q -> (%d,%v,%v), want (%d,%v)", c.text, earned, half, tags, c.earn, c.half)
		}
		if c.tag != "" && (len(tags) == 0 || tags[0] != c.tag) {
			t.Fatalf("v2 %q tags=%v, want %q", c.text, tags, c.tag)
		}
	}

	// Legacy 40-bar scoring (no VisionChartV2Tag): 0->20, <=2->10, >2->0
	qLegacy := legacyChartFromSeed(11)
	if hasTag(qLegacy.Tags, VisionChartV2Tag) {
		t.Fatalf("legacy chart unexpectedly carries v2 tag: %v", qLegacy.Tags)
	}
	wantLegacy, err := strconv.Atoi(qLegacy.Answer)
	if err != nil {
		t.Fatalf("legacy answer %q: %v", qLegacy.Answer, err)
	}
	legacyCases := []struct {
		text string
		earn int
		half bool
		tag  string
	}{
		{"最终答案: " + qLegacy.Answer, 20, false, ""},
		{"最终答案: " + strconv.Itoa(wantLegacy+2), 10, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantLegacy-2), 10, true, "读数误差"},
		{"最终答案: " + strconv.Itoa(wantLegacy+3), 0, false, ""},
		{"最终答案: " + strconv.Itoa(wantLegacy+5), 0, false, ""},
	}
	for _, c := range legacyCases {
		earned, half, tags := Judge(qLegacy, c.text)
		if earned != c.earn || half != c.half {
			t.Fatalf("legacy %q -> (%d,%v,%v), want (%d,%v)", c.text, earned, half, tags, c.earn, c.half)
		}
		if c.tag != "" && (len(tags) == 0 || tags[0] != c.tag) {
			t.Fatalf("legacy %q tags=%v, want %q", c.text, tags, c.tag)
		}
	}
}

func TestChartRebuildsFromSeedV2AndLegacy(t *testing.T) {
	// v2 rebuild
	q := GenChart(rand.New(rand.NewSource(3)))
	origPNG := append([]byte(nil), q.ImagePNG...)
	q.ImagePNG = nil
	again := WithChartImage(q)
	if len(again.ImagePNG) == 0 {
		t.Fatal("v2 image not rebuilt")
	}
	if again.Answer != q.Answer || !hasTag(again.Tags, VisionChartV2Tag) {
		t.Fatalf("v2 rebuild mismatch: answer=%q tags=%v", again.Answer, again.Tags)
	}
	if !bytes.Equal(again.ImagePNG, origPNG) {
		t.Fatal("v2 rebuild is not deterministic")
	}

	// Legacy persisted report rebuild (lacks VisionChartV2Tag)
	const seed int64 = 42
	wantLegacy := legacyChartFromSeed(seed)
	persistedLegacy := Question{
		ID:       "vision",
		Title:    "K线读数",
		MaxScore: 20,
		LimitSec: 150,
		Answer:   wantLegacy.Answer,
		Tags:     []string{"识图+算术", "随机出图", fmt.Sprintf("种子:%d", seed)},
	}
	rebuiltLegacy := WithChartImage(persistedLegacy)
	if len(rebuiltLegacy.ImagePNG) == 0 {
		t.Fatal("legacy image not rebuilt")
	}
	if hasTag(rebuiltLegacy.Tags, VisionChartV2Tag) {
		t.Fatalf("legacy rebuild must not add v2 tag: %v", rebuiltLegacy.Tags)
	}
	if rebuiltLegacy.Answer != wantLegacy.Answer {
		t.Fatalf("legacy rebuild answer %q != %q", rebuiltLegacy.Answer, wantLegacy.Answer)
	}
	if !bytes.Equal(rebuiltLegacy.ImagePNG, wantLegacy.ImagePNG) {
		t.Fatal("legacy rebuild PNG mismatch")
	}
	if bytes.Equal(rebuiltLegacy.ImagePNG, chartFromSeed(seed).ImagePNG) {
		t.Fatal("legacy 40-bar PNG unexpectedly equals v2 20-bar PNG")
	}
}

func TestChartBarsAreContinuous(t *testing.T) {
	v2Bars := randomChartBarsV2(42)
	if len(v2Bars) != chartBarsV2 {
		t.Fatalf("v2 bars=%d, want %d", len(v2Bars), chartBarsV2)
	}
	for i := 1; i < len(v2Bars); i++ {
		if v2Bars[i][0] != v2Bars[i-1][3] {
			t.Fatalf("v2 bar %d opens at %d, previous close %d", i+1, v2Bars[i][0], v2Bars[i-1][3])
		}
	}

	legacyBars := randomLegacyChartBars(42)
	if len(legacyBars) != legacyChartBars {
		t.Fatalf("legacy bars=%d, want %d", len(legacyBars), legacyChartBars)
	}
	for i := 1; i < len(legacyBars); i++ {
		if legacyBars[i][0] != legacyBars[i-1][3] {
			t.Fatalf("legacy bar %d opens at %d, previous close %d", i+1, legacyBars[i][0], legacyBars[i-1][3])
		}
	}
}

func TestChartV2FontGlyphCoverage(t *testing.T) {
	_ = chartFaces()
	boldTexts := []string{
		"ONE INTEGER ONLY / 只回复一个整数",
		fmt.Sprintf("把下图 %d 根K线的「收盘价」全部相加，只返回这个整数和，不要解释。", chartBarsV2),
		"禁止联网、使用工具或写代码计算。只回答一个整数，不要单位、解释、标点或代码块。",
		fmt.Sprintf("Daily K-Line Chart (%d bars)", chartBarsV2),
		fmt.Sprintf("Session Price Series (%d bars)", chartBarsV2),
		fmt.Sprintf("OHLC Daily Bars (%d)", chartBarsV2),
		fmt.Sprintf("Market Price Candles (%d bars)", chartBarsV2),
	}
	regTexts := []string{
		fmt.Sprintf("Sum all %d closing prices. Reply with the integer sum only.", chartBarsV2),
		"No web, no tools, no code. Reply with a single integer only -",
		"no units, no explanation, no punctuation, no code block.   Example: closes 100, 102 -> 202",
		fmt.Sprintf("Bar index D01-D%02d (left to right)", chartBarsV2),
		"0123456789",
	}
	var buf sfnt.Buffer
	check := func(name string, f *sfnt.Font, texts []string) {
		for _, s := range texts {
			for _, r := range s {
				idx, err := f.GlyphIndex(&buf, r)
				if err != nil || idx == 0 {
					t.Fatalf("%s font missing glyph for %q (U+%04X) in %q (err=%v)", name, r, r, s, err)
				}
			}
		}
	}
	check("bold", chartBoldFont, boldTexts)
	check("reg", chartRegFont, regTexts)
}
