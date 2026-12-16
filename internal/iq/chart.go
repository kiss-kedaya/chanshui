package iq

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// VisionChartV2Tag marks v2 20-bar integer-grid direct close-price sum charts.
// Reports lacking this tag rebuild the legacy 40-bar units-digit chart via
// WithChartImage so historical persisted reports stay pixel-faithful.
const VisionChartV2Tag = "版式:v2-20bar-sum"

// Same canvas and layout as the reference generator (make_test.py).
const (
	chartW, chartH  = 1360, 1000
	chartV2MinW     = 1280
	chartV2MaxW     = 1440
	chartV2MinH     = 920
	chartV2MaxH     = 1080
	legacyChartBars = 40
	chartBarsV2     = 20

	chartLeft, chartRight      = 150, chartW - 40
	chartTop, chartBottom      = 292, 890
	chartBodyMax, chartBodyMin = 18, 3
	chartBodyMaxV2             = 28
)

type chartPalette struct {
	bg   color.RGBA
	up   color.RGBA
	down color.RGBA
	flat color.RGBA
	grid color.RGBA
	axis color.RGBA
	ink  color.RGBA
	sub  color.RGBA
	box  color.RGBA
	ban  color.RGBA
}

var (
	chartUp   = color.RGBA{0, 146, 88, 255}
	chartDown = color.RGBA{214, 55, 55, 255}
	chartFlat = color.RGBA{120, 124, 130, 255}
	chartGrid = color.RGBA{226, 230, 234, 255}
	chartAxis = color.RGBA{58, 64, 70, 255}
	chartInk  = color.RGBA{34, 38, 42, 255}
	chartSub  = color.RGBA{95, 101, 108, 255}
	chartBox  = color.RGBA{24, 92, 190, 255}
	chartBan  = color.RGBA{198, 40, 40, 255}

	chartPalettes = []chartPalette{
		{
			bg:   color.RGBA{255, 255, 255, 255},
			up:   chartUp,
			down: chartDown,
			flat: chartFlat,
			grid: chartGrid,
			axis: chartAxis,
			ink:  chartInk,
			sub:  chartSub,
			box:  chartBox,
			ban:  chartBan,
		},
		{
			bg:   color.RGBA{248, 250, 252, 255},
			up:   color.RGBA{16, 138, 82, 255},
			down: color.RGBA{204, 48, 58, 255},
			flat: color.RGBA{112, 120, 132, 255},
			grid: color.RGBA{220, 226, 234, 255},
			axis: color.RGBA{51, 65, 85, 255},
			ink:  color.RGBA{25, 35, 50, 255},
			sub:  color.RGBA{88, 100, 118, 255},
			box:  color.RGBA{30, 78, 168, 255},
			ban:  color.RGBA{185, 36, 42, 255},
		},
		{
			bg:   color.RGBA{252, 251, 247, 255},
			up:   color.RGBA{10, 140, 78, 255},
			down: color.RGBA{210, 58, 48, 255},
			flat: color.RGBA{124, 120, 114, 255},
			grid: color.RGBA{230, 227, 218, 255},
			axis: color.RGBA{66, 64, 60, 255},
			ink:  color.RGBA{36, 34, 32, 255},
			sub:  color.RGBA{102, 98, 92, 255},
			box:  color.RGBA{28, 88, 162, 255},
			ban:  color.RGBA{190, 42, 36, 255},
		},
	}

	chartV2Titles = []string{
		"Session Price Series (%d bars)",
		"OHLC Daily Bars (%d)",
		"Market Price Candles (%d bars)",
	}
)

// Subset CJK faces (only the glyphs printed on the card) so the image renders
// identically on a server with no system fonts installed.
//
//go:embed fonts/bold.ttf
var chartBoldTTF []byte

//go:embed fonts/reg.ttf
var chartRegTTF []byte

type chartFaceSet struct {
	en, big, ban, sub, sm, title, tick font.Face
}

// opentype.Face owns a rasterizer, so it cannot be shared between concurrent
// chart jobs; only the parsed font is safe to reuse.
var (
	chartParseOnce sync.Once
	chartBoldFont  *opentype.Font
	chartRegFont   *opentype.Font
)

func chartFaces() *chartFaceSet {
	chartParseOnce.Do(func() {
		var err error
		if chartBoldFont, err = opentype.Parse(chartBoldTTF); err != nil {
			panic(err)
		}
		if chartRegFont, err = opentype.Parse(chartRegTTF); err != nil {
			panic(err)
		}
	})
	mk := func(f *opentype.Font, size float64) font.Face {
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
		if err != nil {
			panic(err)
		}
		return face
	}
	return &chartFaceSet{
		en: mk(chartBoldFont, 24), big: mk(chartBoldFont, 29), ban: mk(chartBoldFont, 21),
		sub: mk(chartRegFont, 18), sm: mk(chartRegFont, 13), title: mk(chartBoldFont, 24), tick: mk(chartRegFont, 12),
	}
}

func fillBox(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	b := img.Bounds()
	x0, y0 = max(x0, b.Min.X), max(y0, b.Min.Y)
	x1, y1 = min(x1, b.Max.X-1), min(y1, b.Max.Y-1)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func strokeBox(img *image.RGBA, x0, y0, x1, y1, w int, c color.RGBA) {
	for i := 0; i < w; i++ {
		fillBox(img, x0+i, y0+i, x1-i, y0+i, c)
		fillBox(img, x0+i, y1-i, x1-i, y1-i, c)
		fillBox(img, x0+i, y0+i, x0+i, y1-i, c)
		fillBox(img, x1-i, y0+i, x1-i, y1-i, c)
	}
}

// drawStr anchors text by its top-left corner, matching Pillow's default
// "la" anchor instead of Go's baseline anchor.
func drawStr(img *image.RGBA, f font.Face, x, y float64, s string, c color.RGBA) {
	ascent := float64(f.Metrics().Ascent) / 64
	d := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: f,
		Dot: fixed.Point26_6{
			X: fixed.Int26_6(math.Round(x * 64)),
			Y: fixed.Int26_6(math.Round((y + ascent) * 64)),
		},
	}
	d.DrawString(s)
}

func strW(f font.Face, s string) float64 {
	return float64(font.MeasureString(f, s)) / 64
}

func hasTag(tags []string, target string) bool {
	for _, tg := range tags {
		if tg == target {
			return true
		}
	}
	return false
}

// randomLegacyChartBars walks a random price path and rounds every candle to
// whole units, mirroring the legacy 40-bar reference generator byte-for-byte.
func randomLegacyChartBars(seed int64) [][4]int {
	r := rand.New(rand.NewSource(seed))
	openP := 96 + r.Intn(40)
	drift := 0.0
	out := make([][4]int, 0, legacyChartBars)
	for i := 0; i < legacyChartBars; i++ {
		if r.Float64() < 0.22 {
			drift = r.Float64()*3.6 - 1.8
		}
		// 每根开盘接上一根收盘，图上才不会出现毫无道理的跳空。
		closeP := openP + int(math.Round(drift+r.NormFloat64()*1.9))
		if closeP == openP {
			closeP += 1 - 2*r.Intn(2)
		}
		if closeP < 20 {
			closeP = 20
			if closeP == openP {
				closeP++
			}
		}
		hi := max(openP, closeP) + 1 + r.Intn(2)
		lo := min(openP, closeP) - 1 - r.Intn(2)
		out = append(out, [4]int{openP, hi, lo, closeP})
		openP = closeP
	}
	return out
}

// randomChartBarsV2 walks a 20-bar continuous non-flat integer K-line path
// starting in 96..135 whose padded Y-axis span (ymax - ymin after ±2 padding)
// is strictly bounded by <= 22 so every integer price receives its own gridline
// and tick label.
func randomChartBarsV2(seed int64) [][4]int {
	r := rand.New(rand.NewSource(seed))
	base := 96 + r.Intn(40)
	bandLo, bandHi := base-7, base+7
	openP := base
	drift := 0.0
	out := make([][4]int, 0, chartBarsV2)
	for i := 0; i < chartBarsV2; i++ {
		if r.Float64() < 0.25 {
			drift = r.Float64()*2.4 - 1.2
		}
		step := int(math.Round(drift + r.NormFloat64()*1.8))
		if step > 3 {
			step = 3
		} else if step < -3 {
			step = -3
		}
		if step == 0 {
			step = 1 - 2*r.Intn(2)
		}
		closeP := openP + step
		if closeP > bandHi {
			closeP = openP - step
			drift = -math.Abs(drift)
		} else if closeP < bandLo {
			closeP = openP - step
			drift = math.Abs(drift)
		}
		hi := max(openP, closeP) + 1 + r.Intn(2)
		lo := min(openP, closeP) - 1 - r.Intn(2)
		out = append(out, [4]int{openP, hi, lo, closeP})
		openP = closeP
	}
	return out
}

type chartRenderOpts struct {
	bigCN       string
	subEN       string
	banEN2      string
	title       string
	width       int
	height      int
	palette     *chartPalette
	yStep       int
	yLabelEvery int
	bodyMax     int
	wick        int
	xLabelStep  int
}

func drawLegacyChart(bars [][4]int) []byte {
	n := len(bars)
	return drawChartWith(bars, chartRenderOpts{
		bigCN:   fmt.Sprintf("把下图 %d 根K线的「收盘价个位数字」全部相加，只返回这个和，不要解释。", n),
		subEN:   fmt.Sprintf("Sum the units digits of the %d closing prices. Reply with the number only.", n),
		banEN2:  "no units, no explanation, no punctuation, no code block.   Example: close 127 -> 7",
		title:   fmt.Sprintf("Daily K-Line Chart (%d bars)", n),
		width:   chartW,
		height:  chartH,
		palette: &chartPalettes[0],
		bodyMax: chartBodyMax,
	})
}

func drawChartV2(bars [][4]int, seed int64) []byte {
	n := len(bars)
	// Deterministically derive canvas jitter, light palette, and title style
	// from seed so every fresh run varies pixel geometry/hash while WithChartImage
	// reproduces the exact same image from persisted report seeds.
	styleRng := rand.New(rand.NewSource(seed ^ 0x51a7c2d9e3f1))
	w := chartV2MinW + styleRng.Intn(chartV2MaxW-chartV2MinW+1)
	h := chartV2MinH + styleRng.Intn(chartV2MaxH-chartV2MinH+1)
	pal := chartPalettes[styleRng.Intn(len(chartPalettes))]
	titleFmt := chartV2Titles[styleRng.Intn(len(chartV2Titles))]
	return drawChartWith(bars, chartRenderOpts{
		bigCN:       fmt.Sprintf("把下图 %d 根K线的「收盘价」全部相加，只返回这个整数和，不要解释。", n),
		subEN:       fmt.Sprintf("Sum all %d closing prices. Reply with the integer sum only.", n),
		banEN2:      "no units, no explanation, no punctuation, no code block.   Example: closes 100, 102 -> 202",
		title:       fmt.Sprintf(titleFmt, n),
		width:       w,
		height:      h,
		palette:     &pal,
		yStep:       1,
		yLabelEvery: 1,
		bodyMax:     chartBodyMaxV2,
		wick:        2,
		xLabelStep:  1,
	})
}

func drawChartWith(bars [][4]int, opts chartRenderOpts) []byte {
	n := len(bars)
	w, h := opts.width, opts.height
	if w <= 0 {
		w = chartW
	}
	if h <= 0 {
		h = chartH
	}
	pal := chartPalettes[0]
	if opts.palette != nil {
		pal = *opts.palette
	}
	title := opts.title
	if title == "" {
		title = fmt.Sprintf("Daily K-Line Chart (%d bars)", n)
	}

	left := int(math.Round(float64(w) * float64(chartLeft) / float64(chartW)))
	if left < 120 {
		left = 120
	}
	right := w - 40
	top := chartTop
	bottom := h - (chartH - chartBottom)
	if bottom-top < 420 {
		bottom = top + 420
	}

	ymin, ymax := bars[0][2], bars[0][1]
	for _, b := range bars {
		ymin = min(ymin, b[2])
		ymax = max(ymax, b[1])
	}
	ymin -= 2
	ymax += 2

	f := chartFaces()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillBox(img, 0, 0, w-1, h-1, pal.bg)

	// ---- question panel ----
	strokeBox(img, 30, 22, w-30, 236, 3, pal.box)
	drawStr(img, f.en, 52, 34, "ONE INTEGER ONLY / 只回复一个整数", pal.box)
	drawStr(img, f.big, 52, 78, opts.bigCN, pal.ink)
	drawStr(img, f.sub, 52, 126, opts.subEN, pal.sub)
	drawStr(img, f.ban, 52, 156, "禁止联网、使用工具或写代码计算。只回答一个整数，不要单位、解释、标点或代码块。", pal.ban)
	drawStr(img, f.sm, 52, 196, "No web, no tools, no code. Reply with a single integer only -", pal.ban)
	drawStr(img, f.sm, 52, 214, opts.banEN2, pal.ban)
	drawStr(img, f.title, float64(left), float64(top-32), title, pal.ink)

	yOf := func(p float64) float64 {
		return float64(bottom) - (p-float64(ymin))/(float64(ymax-ymin))*float64(bottom-top)
	}

	// ---- grid + value axis ----
	step := opts.yStep
	if step <= 0 {
		step = 2
		if ymax-ymin <= 10 {
			step = 1
		}
	}
	labelEvery := opts.yLabelEvery
	if labelEvery <= 0 {
		labelEvery = 1
		if ymax-ymin > 30 {
			labelEvery = 2
		}
	}
	idx := 0
	for y := ymin - ymin%step; y <= ymax; y += step {
		if y >= ymin {
			yy := int(math.Round(yOf(float64(y))))
			fillBox(img, left, yy, right, yy, pal.grid)
			if idx%labelEvery == 0 {
				lab := strconv.Itoa(y)
				drawStr(img, f.tick, float64(left)-10-strW(f.tick, lab), float64(yy)-7, lab, pal.ink)
			}
		}
		idx++
	}
	fillBox(img, left, top, left+1, bottom, pal.axis)
	fillBox(img, left, bottom, right, bottom+1, pal.axis)

	// ---- candles ----
	slot := float64(right-left) / float64(n)
	bodyW := int(slot * 0.62)
	bodyW = min(max(bodyW, chartBodyMin), opts.bodyMax)
	wick := opts.wick
	if wick <= 0 {
		wick = 1
		if slot >= 12 {
			wick = 2
		}
	}
	for i, b := range bars {
		o, hi, lo, c := b[0], b[1], b[2], b[3]
		cx := float64(left) + slot*(float64(i)+0.5)
		col := pal.up
		if c < o {
			col = pal.down
		} else if c == o {
			col = pal.flat
		}
		x := int(math.Round(cx))
		fillBox(img, x, int(math.Round(yOf(float64(hi)))), x+wick-1, int(math.Round(yOf(float64(lo)))), col)
		topY, botY := yOf(float64(max(o, c))), yOf(float64(min(o, c)))
		if botY-topY < 1.5 {
			topY -= 0.75
			botY = topY + 1.5
		}
		fillBox(img, int(math.Round(cx-float64(bodyW)/2)), int(math.Round(topY)),
			int(math.Round(cx+float64(bodyW)/2)), int(math.Round(botY)), col)
	}

	// ---- index axis ----
	labelStep := opts.xLabelStep
	if labelStep <= 0 {
		labelStep = max(1, int(math.Round(float64(n)/12)))
	}
	for i := 0; i < n; i += labelStep {
		cx := float64(left) + slot*(float64(i)+0.5)
		lab := fmt.Sprintf("D%02d", i+1)
		drawStr(img, f.tick, cx-strW(f.tick, lab)/2, float64(bottom+10), lab, pal.ink)
	}
	drawStr(img, f.sm, float64(left), float64(bottom+38), fmt.Sprintf("Bar index D01-D%02d (left to right)", n), pal.sub)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// GenChart is the standalone vision section: a freshly randomized v2 20-bar
// integer-grid K-line chart plus the direct sum of all 20 closing prices. The
// answer is only in the image, so a model that cannot see it cannot shortcut
// the item.
func GenChart(r *rand.Rand) Question {
	if r == nil {
		r = newRand(1)
	}
	return chartFromSeed(r.Int63())
}

func chartFromSeed(seed int64) Question {
	bars := randomChartBarsV2(seed)
	sum := 0
	for _, b := range bars {
		sum += b[3]
	}
	prompt := fmt.Sprintf("图中是一段 %d 根 K 线的收盘走势：绿色为上涨，红色为下跌；粗实体是开盘到收盘，上下细线是最高价与最低价，左侧纵轴是逐整数价格刻度。绿色 K 线的收盘价在实体上端，红色 K 线的收盘价在实体下端，横轴下方是 K 线编号 D01-D%02d。\n"+
		"把图中 %d 根 K 线的「收盘价」全部相加（完整整数价格之和，不要取个位）。禁止联网、使用工具或写代码计算。只回答本题，不请求提示。最后单独一行以“最终答案: ”开头只写这个整数，不要单位、解释、标点或代码块。",
		len(bars), len(bars), len(bars))
	return Question{
		ID:       "vision",
		Title:    "K线读数",
		Prompt:   prompt,
		MaxScore: 20,
		LimitSec: 150,
		Answer:   strconv.Itoa(sum),
		Tags:     []string{"识图+算术", "随机出图", VisionChartV2Tag, fmt.Sprintf("种子:%d", seed)},
		ImagePNG: drawChartV2(bars, seed),
	}
}

func legacyChartFromSeed(seed int64) Question {
	bars := randomLegacyChartBars(seed)
	sum := 0
	for _, b := range bars {
		sum += b[3] % 10
	}
	prompt := fmt.Sprintf("图中是一段 %d 根 K 线的收盘走势：绿色为上涨，红色为下跌；粗实体是开盘到收盘，上下细线是最高价与最低价，左侧纵轴是价格刻度。绿色 K 线的收盘价在实体上端，红色 K 线的收盘价在实体下端，横轴下方是 K 线编号 D01-D%02d。\n"+
		"把图中 %d 根 K 线「收盘价的个位数字」全部相加。禁止联网、使用工具或写代码计算。只回答本题，不请求提示。最后单独一行以“最终答案: ”开头只写这个整数，不要单位、解释、标点或代码块。",
		len(bars), len(bars), len(bars))
	return Question{
		ID:       "vision",
		Title:    "K线读数",
		Prompt:   prompt,
		MaxScore: 20,
		LimitSec: 150,
		Answer:   strconv.Itoa(sum),
		Tags:     []string{"识图+算术", "随机出图", fmt.Sprintf("种子:%d", seed)},
		ImagePNG: drawLegacyChart(bars),
	}
}

// WithChartImage restores the image after a report is reloaded from the
// database (the PNG is not persisted; the seed is). Legacy reports lacking
// VisionChartV2Tag rebuild the original 40-bar units-digit chart.
func WithChartImage(q Question) Question {
	if len(q.ImagePNG) > 0 || q.ID != "vision" {
		return q
	}
	for _, tag := range q.Tags {
		if !strings.HasPrefix(tag, "种子:") {
			continue
		}
		if seed, err := strconv.ParseInt(strings.TrimPrefix(tag, "种子:"), 10, 64); err == nil {
			if hasTag(q.Tags, VisionChartV2Tag) {
				return chartFromSeed(seed)
			}
			return legacyChartFromSeed(seed)
		}
	}
	return q
}
