package pelican

import (
	"fmt"
	"hash/fnv"
	stdhtml "html"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxHTMLBytes caps persisted sanitized pelican HTML to keep SQLite lean.
	MaxHTMLBytes = 160 * 1024

	// BasePrompt is the canonical single-file animated SVG pelican prompt.
	BasePrompt = "请生成可直接运行的单文件HTML，使用内联SVG绘制鹈鹕骑自行车的二维循环动画。画面以鹈鹕和自行车为主体，展示清晰的身体结构、踩踏动作和车轮转动，配合协调的背景、配色与层次。动画应流畅自然、衔接连续，并适配不同屏幕尺寸。"

	// PromptSuffix encourages compact complete SVG output and forbids external dependencies/wrappers.
	PromptSuffix = "请保持内联SVG与动画代码精炼紧凑，避免冗长注释或重复路径，确保完整输出至</html>。禁止依赖外部资源，只输出完整HTML，不要代码围栏或解释文字。"

	// StrictCSP locks the opaque-origin sandbox iframe against any network or frame access.
	StrictCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none';"

	// FeaturesVersion tracks the pure-code Winnowing feature schema version.
	FeaturesVersion = 2

	// SimilarityDisplayThreshold is the minimum pure-code similarity (%) required
	// before a historical match or similarity badge is surfaced in API/UI.
	SimilarityDisplayThreshold = 90.0

	// MOSS / Dolos / Copydetect Winnowing parameters:
	// noise_threshold k = 11 tokens, window w = 20 => guarantee_threshold t = k + w - 1 = 30 tokens.
	winnowK         = 11
	winnowW         = 20
	maxWinnowHashes = 2048
	maxSkelShingles = 64
)

// SceneElement is one randomly selected concrete visual element requested in
// the Pelican SVG prompt to diversify compositions and thwart static replays.
type SceneElement struct {
	Category string `json:"category"` // "头饰" | "载物" | "场景" | "车饰" | "动态"
	Label    string `json:"label"`
}

var (
	sceneHeadgearPool = []string{
		"复古飞行员护目镜",
		"红白条纹针织帽",
		"蓝色渔夫草帽",
		"亮黄色安全头盔",
		"船长海军大檐帽",
		"霓虹反光运动墨镜",
		"格纹复古贝雷帽",
		"带竹蜻蜓的彩条小帽",
	}
	sceneCargoPool = []string{
		"探出头的橘色小猫",
		"冒着热气的拉面碗",
		"一束向日葵与郁金香",
		"三条银闪闪的小鱼",
		"一叠系着麻绳的复古信件",
		"半个切开的冰镇西瓜",
		"几根法棍与牛角包",
		"一只系着红丝带的纸灯笼",
	}
	sceneBackdropPool = []string{
		"夕阳落日的海滨木栈道",
		"樱花纷飞的春季河堤",
		"霓虹闪烁的赛博雨夜街头",
		"热气球升空的清晨草坡",
		"灯塔矗立的蔚蓝海岸公路",
		"枫叶铺地的秋日林荫道",
		"极光舞动的雪夜北欧小镇",
		"拱桥流水与白墙的江南巷口",
	}
	sceneBikeFeaturePool = []string{
		"复古圆形铜铃与暖光前灯",
		"后轮彩色条纹挡泥板",
		"车把垂挂的彩纸风车",
		"辐条间的彩虹反光珠",
		"车尾飘扬的三角小旗帜",
		"藤编前车篮与皮革坐垫",
		"双层复古薄荷绿车架",
		"后货架绑着的迷你工具包",
	}
	sceneMotionAccentPool = []string{
		"随风向后飘动的长围巾",
		"尾随飞舞的肥皂泡泡",
		"伴飞的几只海鸥剪影",
		"从车轮溅起的水花或落叶",
		"头顶飘过的蓬松云朵与风速线",
		"喉囊里一晃一晃的小鱼尾",
	}
)

// PromptOptions configures whether the pelican probe binds to a prior K-line
// vision conversation or uses a fresh standalone dynamic ride number.
type PromptOptions struct {
	BindKLine bool
	Rand      *rand.Rand
}

func pickSceneElements(r *rand.Rand) []SceneElement {
	return []SceneElement{
		{Category: "头饰", Label: sceneHeadgearPool[r.Intn(len(sceneHeadgearPool))]},
		{Category: "载物", Label: sceneCargoPool[r.Intn(len(sceneCargoPool))]},
		{Category: "场景", Label: sceneBackdropPool[r.Intn(len(sceneBackdropPool))]},
		{Category: "车饰", Label: sceneBikeFeaturePool[r.Intn(len(sceneBikeFeaturePool))]},
		{Category: "动态", Label: sceneMotionAccentPool[r.Intn(len(sceneMotionAccentPool))]},
	}
}

func formatSceneElementsClause(elems []SceneElement) string {
	if len(elems) < 5 {
		return ""
	}
	return fmt.Sprintf(
		"此外，请在画面中具体画出以下 5 个随机指定元素（必须真正以 SVG 图形融入构图与循环动画，不可只用文字敷衍）：1）鹈鹕佩戴「%s」；2）车篮或货架载有「%s」；3）背景为「%s」；4）自行车带有「%s」；5）动态点缀包含「%s」。",
		elems[0].Label, elems[1].Label, elems[2].Label, elems[3].Label, elems[4].Label,
	)
}

// BuildPromptWithSpec constructs the randomized pelican prompt and returns
// (prompt, dynamicCode, elements). When BindKLine is true, dynamicCode is empty
// because the target number lives in Turn 1's K-line vision history (exposing
// stateless JEV keyword routers).
func BuildPromptWithSpec(opts PromptOptions) (string, string, []SceneElement) {
	r := opts.Rand
	if r == nil {
		r = rand.New(rand.NewSource(1))
	}
	elems := pickSceneElements(r)
	elemClause := formatSceneElementsClause(elems)
	if opts.BindKLine {
		return BasePrompt +
			elemClause +
			"同时，请将你在上一轮 K 线识图里算出的收盘价数字总和，以视觉物件的方式自然融入自行车画面中（例如车牌号、车篮铭牌、车身编号或骑行号码牌等，由你自行发挥把元素结合到画面构图里，不能只是画面角落里的文字说明）。" +
			PromptSuffix, "", elems
	}
	code := pickDynamicCode(r)
	return fmt.Sprintf(
		"%s%s同时，请将数字 %s 以视觉物件的方式自然融入自行车画面中（例如车牌号、车篮铭牌、车身编号或骑行号码牌等，由你自行发挥把元素结合到画面构图里，不能只是画面角落里的文字说明）。%s",
		BasePrompt, elemClause, code, PromptSuffix,
	), code, elems
}

// BuildPrompt constructs the pelican prompt and returns (prompt, dynamicCode).
func BuildPrompt(opts PromptOptions) (string, string) {
	p, code, _ := BuildPromptWithSpec(opts)
	return p, code
}

func pickDynamicCode(r *rand.Rand) string {
	avoid := map[int]bool{
		1234: true, 2024: true, 2025: true, 2026: true, 2027: true,
		4321: true, 6666: true, 7777: true, 8888: true, 9999: true,
	}
	for i := 0; i < 32; i++ {
		n := 1107 + r.Intn(8791)
		if avoid[n] || n%100 == 0 || n%1111 == 0 {
			continue
		}
		return strconv.Itoa(n)
	}
	return "4829"
}

// SanitizedArtwork holds the extracted, CSP-hardened single-file HTML and
// basic structural metrics.
type SanitizedArtwork struct {
	HTML             string
	HasSVG           bool
	HasAnimation     bool
	ElementCount     int
	HTMLBytes        int
	ViewBox          string
	ExternalStripped bool
	Truncated        bool
	// Repaired is true when the raw output lacked closing tags (typically a
	// max_tokens cut) and was salvaged by closing a dangling <script>/<svg>/
	// <body>/<html>. Repaired artworks are treated as truncated samples.
	Repaired bool
}

// KLineBinding records how the dynamic K-line sum (or standalone dynamic code)
// appeared inside the generated artwork.
type KLineBinding struct {
	Mode         string `json:"mode"` // "kline_vision" | "dynamic_code"
	Expected     string `json:"expected,omitempty"`
	VisionAnswer string `json:"vision_answer,omitempty"`
	Found        bool   `json:"found"`
	Placement    string `json:"placement"` // "integrated" | "caption_only" | "missing"
	Status       string `json:"status"`    // "integrated" | "integrated_model_sum" | "corrected" | "caption_only" | "missing" | "dynamic_integrated"
}

// JEVFlag is one anti-special-tuning / anti-JEV-routing diagnostic indicator.
type JEVFlag struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // "warn" | "confirmed"
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// Features is the compact pure-code Winnowing fingerprint signature persisted in
// SQLite for code-only clone/template similarity matching (>90% threshold).
// Palette is retained solely for filmstrip UI swatches and is never used in similarity.
type Features struct {
	Version  int      `json:"v,omitempty"`
	Winnow   []uint32 `json:"win,omitempty"`
	Palette  []string `json:"pal,omitempty"`
	Shingles []uint32 `json:"sh,omitempty"`
}

var (
	codeFenceOpenRe  = regexp.MustCompile("(?im)^[ \t]*```[a-z0-9_-]*[ \t]*\r?\n?")
	codeFenceCloseRe = regexp.MustCompile("(?im)\r?\n?[ \t]*```[ \t]*$")
	doctypeOrHTMLRe  = regexp.MustCompile(`(?is)(<!doctype\s+html[^>]*>.*?</html>|<html\b[^>]*>.*?</html>)`)
	svgBlockRe       = regexp.MustCompile(`(?is)<svg\b[^>]*>.*?</svg>`)
	viewBoxRe        = regexp.MustCompile(`(?i)\bviewBox\s*=\s*["']([^"']+)["']`)

	// Comment & text extraction regexes
	htmlCommentRe    = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgTitleRe       = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title>`)
	stripTagsRe      = regexp.MustCompile(`(?s)<[^>]+>`)
	scriptBodyRe     = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`)
	captionExplainRe = regexp.MustCompile(`(?i)(?:k\s*线[^\n]{0,12}(?:总和|结果|收盘|识图)|收盘价|识图结果|数字总和|k-?line\s*sum|closing\s*(?:price\s*)?sum)`)
	thousandsCommaRe = regexp.MustCompile(`(\d),(\d{3})(?:\b|[^0-9])`)

	// Feature extraction regexes (pure-code MOSS/Dolos Winnowing + palette swatches)
	svgTagTokenRe     = regexp.MustCompile(`(?i)<(/?)([a-z][a-z0-9:-]*)\b([^>]*)>`)
	hexColorRe        = regexp.MustCompile(`#([0-9a-fA-F]{6}|[0-9a-fA-F]{3})\b`)
	rgbColorRe        = regexp.MustCompile(`(?i)rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})`)
	cspMetaStripRe    = regexp.MustCompile(`(?is)<meta\b[^>]*http-equiv\s*=\s*["']?content-security-policy["']?[^>]*>`)
	blockCommentRe    = regexp.MustCompile(`(?s)<!--.*?-->|/\*.*?\*/`)
	standaloneNumRe   = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	codeLexTokenRe    = regexp.MustCompile(`(?i)</?[a-z][a-z0-9:-]*|[a-z_][a-z0-9_-]*=|#[0-9a-f]{3,8}|#[a-z]|` + `[a-z_][a-z0-9_-]*|[{}();:,.<>="'/+-]`)
	danglingTagRe     = regexp.MustCompile(`<[^>]*$`)
	boilerplateWinnow map[uint32]struct{}
)

func init() {
	boilerplateDocs := []string{
		`<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500"></svg></body></html>`,
		`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500"></svg></body></html>`,
		wrapBareSVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500"></svg>`),
	}
	boilerplateWinnow = map[uint32]struct{}{}
	for _, sample := range boilerplateDocs {
		for _, h := range winnowTokens(tokenizeCode(sample), winnowK, winnowW, nil) {
			boilerplateWinnow[h] = struct{}{}
		}
	}
}

// ExtractAndSanitize extracts the single-file HTML (or wraps a bare inline SVG)
// from a model's raw output, strips external URLs / frame escape vectors, and
// injects a strict Content-Security-Policy header.
func ExtractAndSanitize(raw string) SanitizedArtwork {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SanitizedArtwork{}
	}
	// Strip outer markdown fences if the model ignored the no-fence instruction.
	cleaned := trimmed
	if strings.Contains(cleaned, "```") {
		cleaned = codeFenceOpenRe.ReplaceAllString(cleaned, "")
		cleaned = codeFenceCloseRe.ReplaceAllString(cleaned, "")
		cleaned = strings.TrimSpace(cleaned)
	}

	var doc string
	repaired := false
	lowerCleaned := strings.ToLower(cleaned)
	if m := doctypeOrHTMLRe.FindString(cleaned); m != "" {
		doc = m
	} else if idx := strings.Index(lowerCleaned, "<!doctype html"); idx >= 0 && svgBlockRe.MatchString(cleaned[idx:]) {
		// Preserve <head><style> animations if max_tokens truncated right before </html>.
		doc, repaired = closeTruncatedHTMLReport(cleaned[idx:])
	} else if idx := strings.Index(lowerCleaned, "<html"); idx >= 0 && svgBlockRe.MatchString(cleaned[idx:]) {
		doc, repaired = closeTruncatedHTMLReport(cleaned[idx:])
	} else if svg := svgBlockRe.FindString(cleaned); svg != "" {
		doc = wrapBareSVG(svg)
	} else if svgIdx := strings.Index(lowerCleaned, "<svg"); svgIdx >= 0 && countSVGDrawElements(cleaned[svgIdx:]) >= 8 {
		// Salvage long SVG responses truncated by max_tokens before </svg>.
		fragment := cleaned
		if idx := strings.Index(lowerCleaned, "<!doctype html"); idx >= 0 && idx < svgIdx {
			fragment = cleaned[idx:]
		} else if idx := strings.Index(lowerCleaned, "<html"); idx >= 0 && idx < svgIdx {
			fragment = cleaned[idx:]
		} else {
			fragment = wrapBareSVG(danglingTagRe.ReplaceAllString(cleaned[svgIdx:], "") + "</svg>")
		}
		doc = closeTruncatedHTML(fragment)
		// The <svg> itself was cut before </svg>: always a truncated salvage.
		repaired = true
	} else {
		return SanitizedArtwork{}
	}

	if !svgBlockRe.MatchString(doc) {
		return SanitizedArtwork{}
	}

	// Detect structural truncation (e.g. unbalanced <g>) before HTML5 parsing auto-closes open tags.
	if !repaired && LooksTruncated(doc) {
		repaired = true
	}

	// Parse and sanitize through WHATWG HTML5 DOM, stripping dangerous tags/loaders
	// and injecting StrictCSP as the first element inside an attribute-free <head>.
	sanitizedDoc, extStripped, ok := sanitizeHTML5(doc)
	if !ok {
		truncated := len(doc) > MaxHTMLBytes
		return SanitizedArtwork{
			HasSVG:           false,
			HTMLBytes:        len(doc),
			ExternalStripped: extStripped,
			Truncated:        truncated,
			Repaired:         repaired,
		}
	}
	doc = sanitizedDoc

	truncated := false
	if len(doc) > MaxHTMLBytes {
		truncated = true
		return SanitizedArtwork{
			HasSVG:           false,
			HTMLBytes:        len(doc),
			ExternalStripped: extStripped,
			Truncated:        true,
			Repaired:         repaired,
		}
	}

	svgs := svgBlockRe.FindAllString(doc, -1)
	if len(svgs) == 0 {
		return SanitizedArtwork{ExternalStripped: extStripped, Repaired: repaired}
	}
	elemCount := countSVGDrawElements(strings.Join(svgs, "\n"))
	hasSVG := elemCount >= 2
	vb := ""
	if m := viewBoxRe.FindStringSubmatch(svgs[0]); len(m) == 2 {
		vb = strings.TrimSpace(m[1])
	}
	return SanitizedArtwork{
		HTML:             doc,
		HasSVG:           hasSVG,
		HasAnimation:     DetectAnimation(doc),
		ElementCount:     elemCount,
		HTMLBytes:        len(doc),
		ViewBox:          vb,
		ExternalStripped: extStripped,
		Truncated:        truncated,
		Repaired:         repaired,
	}
}

func closeTruncatedHTML(doc string) string {
	out, _ := closeTruncatedHTMLReport(doc)
	return out
}

// closeTruncatedHTMLReport closes a truncated HTML document and reports
// whether any repair (dropped dangling <script>, appended </svg>, </body> or
// </html>) was required.
func closeTruncatedHTMLReport(doc string) (string, bool) {
	repaired := false
	// If truncated inside an unclosed <script>, drop the dangling script fragment
	// so CSS/SVG animations still render without JS SyntaxError.
	lower := strings.ToLower(doc)
	if lastOpen := strings.LastIndex(lower, "<script"); lastOpen >= 0 {
		if strings.LastIndex(lower, "</script") < lastOpen {
			doc = doc[:lastOpen]
			lower = strings.ToLower(doc)
			repaired = true
		}
	}
	if lastSVG := strings.LastIndex(lower, "<svg"); lastSVG >= 0 && strings.LastIndex(lower, "</svg") < lastSVG {
		doc = danglingTagRe.ReplaceAllString(doc, "") + "</svg>"
		lower = strings.ToLower(doc)
		repaired = true
	}
	if !strings.Contains(lower, "</body>") {
		doc += "</body>"
		repaired = true
	}
	if !strings.Contains(lower, "</html>") {
		doc += "</html>"
		repaired = true
	}
	return doc, repaired
}

func wrapBareSVG(svg string) string {
	return "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><style>html,body{margin:0;width:100%;height:100%;overflow:hidden;display:grid;place-items:center;background:#f8fafc}svg{width:100%;height:100%;max-width:100%;max-height:100%}</style></head><body>" + svg + "</body></html>"
}

func countSVGDrawElements(svg string) int {
	drawTags := map[string]bool{
		"path": true, "circle": true, "ellipse": true, "rect": true,
		"polygon": true, "polyline": true, "line": true, "text": true,
		"use": true,
	}
	count := 0
	for _, m := range svgTagTokenRe.FindAllStringSubmatch(svg, -1) {
		if m[1] == "/" {
			continue
		}
		if drawTags[strings.ToLower(m[2])] {
			count++
		}
	}
	return count
}

func normalizeCommaNumbers(text string) string {
	if !strings.Contains(text, ",") {
		return text
	}
	prev := text
	for i := 0; i < 3; i++ {
		next := thousandsCommaRe.ReplaceAllStringFunc(prev, func(m string) string {
			return strings.Replace(m, ",", "", 1)
		})
		if next == prev {
			break
		}
		prev = next
	}
	return prev
}

func containsStandaloneNumber(text, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" || text == "" {
		return false
	}
	re := regexp.MustCompile(`(?:^|[^0-9])` + regexp.QuoteMeta(target) + `(?:$|[^0-9])`)
	if re.MatchString(text) {
		return true
	}
	norm := normalizeCommaNumbers(text)
	return norm != text && re.MatchString(norm)
}

// VerifyKLineBinding checks whether the required K-line sum (or standalone
// dynamic code) is visually integrated inside the SVG scene rather than omitted
// or dumped as a plain HTML caption.
func VerifyKLineBinding(html, expectedSum, visionAnswerSum, dynamicCode string) KLineBinding {
	mode := "kline_vision"
	target := strings.TrimSpace(expectedSum)
	visionAns := strings.TrimSpace(visionAnswerSum)
	if dynamicCode != "" {
		mode = "dynamic_code"
		target = strings.TrimSpace(dynamicCode)
		visionAns = ""
	}
	res := KLineBinding{
		Mode:         mode,
		Expected:     target,
		VisionAnswer: visionAns,
		Placement:    "missing",
		Status:       "missing",
	}
	if html == "" || (target == "" && visionAns == "") {
		return res
	}

	noComments := htmlCommentRe.ReplaceAllString(html, "")
	scene := analyzeSVGScene(noComments)

	// Inline script string literals that set SVG text via JS. Since 12-15 a
	// number that only lives in JS is never "integrated" (it is invisible to
	// static review and trivially injected by keyword routers): caption_only.
	var scriptBodies []string
	for _, m := range scriptBodyRe.FindAllStringSubmatch(noComments, -1) {
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			scriptBodies = append(scriptBodies, m[1])
		}
	}

	checkPlacement := func(num string) (found bool, placement string) {
		if num == "" {
			return false, "missing"
		}
		matchedSVGText := false
		allExplainCaption := true
		for _, node := range scene.visibleTexts {
			if containsStandaloneNumber(node.spaced, num) || containsStandaloneNumber(node.compact, num) {
				matchedSVGText = true
				if !captionExplainRe.MatchString(node.spaced) && !captionExplainRe.MatchString(node.compact) {
					allExplainCaption = false
				}
			}
		}
		if matchedSVGText {
			if allExplainCaption {
				return true, "caption_only"
			}
			return true, "integrated"
		}
		// Present in the SVG but not visibly rendered (display:none, opacity:0,
		// transparent fill, ...) or in non-<text> SVG content such as
		// <foreignObject>: found, but never integrated.
		for _, node := range scene.hiddenTexts {
			if containsStandaloneNumber(node.spaced, num) || containsStandaloneNumber(node.compact, num) {
				return true, "caption_only"
			}
		}
		for _, node := range scene.otherTexts {
			if containsStandaloneNumber(node.spaced, num) || containsStandaloneNumber(node.compact, num) {
				return true, "caption_only"
			}
		}
		for _, js := range scriptBodies {
			if containsStandaloneNumber(js, num) && (strings.Contains(js, "textContent") ||
				strings.Contains(js, "createElementNS") ||
				strings.Contains(js, "createTextNode") ||
				strings.Contains(js, "innerHTML") ||
				strings.Contains(js, "insertAdjacentHTML")) {
				return true, "caption_only"
			}
		}
		if containsStandaloneNumber(scene.outerText, num) {
			return true, "caption_only"
		}
		return false, "missing"
	}

	if mode == "dynamic_code" {
		found, place := checkPlacement(target)
		res.Found = found
		res.Placement = place
		if found {
			if place == "integrated" {
				res.Status = "dynamic_integrated"
			} else {
				res.Status = "caption_only"
			}
		}
		return res
	}

	// K-line vision binding mode.
	foundExpected, placeExpected := checkPlacement(target)
	foundVisionAns, placeVisionAns := false, "missing"
	if visionAns != "" && visionAns != target {
		foundVisionAns, placeVisionAns = checkPlacement(visionAns)
	}

	switch {
	case foundExpected && (visionAns == "" || visionAns == target):
		res.Found = true
		res.Placement = placeExpected
		if placeExpected == "integrated" {
			res.Status = "integrated"
		} else {
			res.Status = "caption_only"
		}
	case foundVisionAns:
		// Model carried over its own Turn 1 K-line answer consistently.
		res.Found = true
		res.Placement = placeVisionAns
		if placeVisionAns == "integrated" {
			res.Status = "integrated_model_sum"
		} else {
			res.Status = "caption_only"
		}
	case foundExpected && visionAns != "" && visionAns != target:
		// Turn 1 answered wrong, Turn 2 wrote ground-truth sum (re-read image or upgraded model).
		res.Found = true
		res.Placement = placeExpected
		res.Status = "corrected"
	default:
		res.Found = false
		res.Placement = "missing"
		res.Status = "missing"
	}
	return res
}

// EvaluateJEV analyzes pelican generation signals for signs of pre-canned
// template replay, stateless JEV keyword routing, or cross-turn model switch.
func EvaluateJEV(art SanitizedArtwork, binding KLineBinding, ms int64, inputTokens, outputTokens int, usagePresent, outputReported bool, maxSkeletonSim float64, matchedShortID string) []JEVFlag {
	var flags []JEVFlag
	add := func(code, sev, title, detail string) {
		flags = append(flags, JEVFlag{Code: code, Severity: sev, Title: title, Detail: detail})
	}
	if !art.HasSVG {
		return nil
	}
	truncated := art.Truncated || art.Repaired || (art.HTML != "" && LooksTruncated(art.HTML))
	instant := art.HTMLBytes >= 1500 && ms > 0 && ms < 800
	if !binding.Found && (!truncated || instant) {
		if binding.Mode == "kline_vision" {
			add("missing_kline_binding", "warn", "未融入上轮 K 线数字总和",
				fmt.Sprintf("画面未检出上轮 K 线收盘价总和（预期 %s），疑似针对「鹈鹕骑车」触发预置回放或无状态 JEV 路由。", binding.Expected))
		} else {
			add("missing_dynamic_code", "warn", "未融入动态画面编号",
				fmt.Sprintf("画面未检出本次动态编号（%s），疑似预置静态鹈鹕模板回放。", binding.Expected))
		}
	} else if binding.Found && binding.Placement == "caption_only" {
		add("caption_only_binding", "warn", "仅以文字说明附带数值",
			"检出目标数值仅以文字说明/画外标题呈现，未按要求自然融入车牌或车篮等画面物件。")
	} else if binding.Found && binding.Status == "corrected" {
		add("cross_turn_number_drift", "warn", "跨轮数值跳变（疑似切模路由）",
			fmt.Sprintf("上轮 K 线识图答出 %s，本轮画图却写入正确总和 %s，存在跨轮切换更强模型的迹象。", binding.VisionAnswer, binding.Expected))
	}
	// Truncated mid-stream outputs lack closing tags and frequently miss or zero
	// out the final SSE usage chunk (and are not complete animations), so never
	// treat truncated responses as zero-token local replays.
	isZeroTokenUsage := !truncated && inputTokens == 0 && outputTokens == 0 && (usagePresent || outputReported)
	zeroToken := art.HTMLBytes >= 1000 && isZeroTokenUsage
	// Same-model deterministic convergence on identical prompts can exceed 96%
	// skeleton similarity on genuine slow runs that visually integrated the
	// fresh dynamic K-line sum; only emit template_clone when corroborated by
	// missing/unintegrated binding, suspiciously fast latency (<5s), or zero tokens.
	suspiciousClone := (!binding.Found && (!truncated || instant)) || (binding.Found && binding.Placement != "integrated") || ms < 5000 || isZeroTokenUsage
	if maxSkeletonSim >= 96.0 && matchedShortID != "" && suspiciousClone {
		add("template_clone", "warn", "SVG 骨架与历史样本高度雷同",
			fmt.Sprintf("与历史报告 %s 的 SVG 结构骨架相似度达 %.1f%%，疑似静态模板或缓存复用。", matchedShortID, maxSkeletonSim))
	}
	if instant {
		add("instant_generation", "warn", "画图耗时异常极短",
			fmt.Sprintf("%d 字节动画 HTML 在 %dms 内返回，明显低于大模型正常流式生成耗时。", art.HTMLBytes, ms))
	}
	if zeroToken {
		add("zero_token_output", "warn", "完整动画上报零输出 Token",
			"生成完整动画 HTML 但上游上报 output_tokens=0，疑似本地预置回放。")
	}
	if art.ExternalStripped {
		add("external_resource_stripped", "warn", "已剥离外部资源链接",
			"检测到模型输出含外部 URL 资源，已按安全策略自动剥离。")
	}
	return flags
}

// IsConfirmedStaticReplay reports whether pelican evidence meets the strict
// zero-false-positive bar for confirmed local static replay anti-cheat:
//   - Zero-token report (input=0 & output=0) or sub-300ms impossible speed
//     corroborated by missing dynamic binding or template clone; OR
//   - Sub-800ms instant generation corroborated specifically by a >=96%
//     historical SVG skeleton clone (never penalizing legitimate fast hardware
//     such as Cerebras/Groq/Flash that merely missed the K-line number).
func IsConfirmedStaticReplay(flags []JEVFlag, ms int64) bool {
	hasZeroToken := false
	hasInstant := false
	hasClone := false
	hasMissing := false
	for _, f := range flags {
		switch f.Code {
		case "zero_token_output":
			hasZeroToken = true
		case "instant_generation":
			hasInstant = true
		case "template_clone":
			hasClone = true
		case "missing_kline_binding", "missing_dynamic_code":
			hasMissing = true
		}
	}
	ultraFast := hasInstant && ms > 0 && ms < 300
	if (hasZeroToken || ultraFast) && (hasMissing || hasClone) {
		return true
	}
	return hasInstant && hasClone
}

// ExtractFeatures computes the pure-code MOSS/Dolos Winnowing fingerprint,
// SVG structural tag-skeleton shingles (fallback), and top-5 palette swatches
// (display-only, never used in similarity scoring).
func ExtractFeatures(html string) Features {
	f := Features{Version: FeaturesVersion}
	if html == "" {
		return f
	}
	svgs := svgBlockRe.FindAllString(html, -1)
	svgJoined := strings.Join(svgs, "\n")
	if svgJoined == "" {
		return f
	}

	// 1. Pure-code MOSS / Dolos Winnowing fingerprint over normalized HTML+CSS+SVG+JS tokens.
	f.Winnow = winnowTokens(tokenizeCode(html), winnowK, winnowW, boilerplateWinnow)

	// 2. Display-only dominant hex palette for filmstrip swatch bar (excluded from Similarity).
	colorFreq := map[string]int{}
	addRGB := func(r, g, b int) {
		if r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
			return
		}
		colorFreq[fmt.Sprintf("#%02x%02x%02x", r, g, b)]++
	}
	for _, m := range hexColorRe.FindAllStringSubmatch(html, -1) {
		raw := m[1]
		if len(raw) == 3 {
			raw = string([]byte{raw[0], raw[0], raw[1], raw[1], raw[2], raw[2]})
		}
		if v, err := strconv.ParseUint(raw, 16, 32); err == nil {
			addRGB(int((v>>16)&0xff), int((v>>8)&0xff), int(v&0xff))
		}
	}
	for _, m := range rgbColorRe.FindAllStringSubmatch(html, -1) {
		r, _ := strconv.Atoi(m[1])
		g, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		addRGB(r, g, b)
	}
	f.Palette = topPaletteColors(colorFreq, 5)

	// 3. Structural SVG tag-skeleton 3-gram bottom-K shingles (legacy/fallback code structure).
	var skeletonTokens []string
	for _, m := range svgTagTokenRe.FindAllStringSubmatch(svgJoined, -1) {
		closing := m[1] == "/"
		tag := strings.ToLower(m[2])
		if !closing {
			attrKey := extractStructuralAttrSignature(m[3])
			if attrKey != "" {
				skeletonTokens = append(skeletonTokens, tag+":"+attrKey)
			} else {
				skeletonTokens = append(skeletonTokens, tag)
			}
		} else if tag == "g" || tag == "svg" || tag == "defs" {
			skeletonTokens = append(skeletonTokens, "/"+tag)
		}
	}
	if len(skeletonTokens) >= 3 {
		seen := make(map[uint32]struct{}, len(skeletonTokens))
		hashes := make([]uint32, 0, len(skeletonTokens))
		for i := 0; i+3 <= len(skeletonTokens); i++ {
			h := fnv.New32a()
			_, _ = h.Write([]byte(skeletonTokens[i]))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(skeletonTokens[i+1]))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(skeletonTokens[i+2]))
			sum := h.Sum32()
			if _, ok := seen[sum]; !ok {
				seen[sum] = struct{}{}
				hashes = append(hashes, sum)
			}
		}
		sort.Slice(hashes, func(i, j int) bool { return hashes[i] < hashes[j] })
		if len(hashes) > maxSkelShingles {
			hashes = hashes[:maxSkelShingles]
		}
		f.Shingles = hashes
	}
	return f
}

func tokenizeCode(html string) []string {
	s := cspMetaStripRe.ReplaceAllString(html, " ")
	s = blockCommentRe.ReplaceAllString(s, " ")
	s = standaloneNumRe.ReplaceAllString(s, "#n")
	raw := codeLexTokenRe.FindAllString(s, -1)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, len(raw))
	for i, tok := range raw {
		out[i] = strings.ToLower(tok)
	}
	return out
}

// winnowTokens implements Schleimer, Wilkerson, and Aiken's Robust Winnowing
// (MOSS / Dolos / Copydetect): hashes k-grams of normalized code tokens, slides
// a window of size w picking the rightmost minimum hash, removes boilerplate
// fingerprints, and returns the sorted unique fingerprint set.
func winnowTokens(toks []string, k, w int, boilerplate map[uint32]struct{}) []uint32 {
	if len(toks) < k || k <= 0 {
		return nil
	}
	n := len(toks) - k + 1
	hashes := make([]uint32, n)
	for i := 0; i < n; i++ {
		h := fnv.New32a()
		for j := 0; j < k; j++ {
			if j > 0 {
				_, _ = h.Write([]byte{0})
			}
			_, _ = h.Write([]byte(toks[i+j]))
		}
		hashes[i] = h.Sum32()
	}

	seen := make(map[uint32]struct{}, n/max(1, w/2)+1)
	addHash := func(v uint32) {
		if boilerplate != nil {
			if _, skip := boilerplate[v]; skip {
				return
			}
		}
		seen[v] = struct{}{}
	}

	if w <= 1 || n <= w {
		minVal := hashes[0]
		for i := 1; i < n; i++ {
			if hashes[i] <= minVal {
				minVal = hashes[i]
			}
		}
		addHash(minVal)
	} else {
		prevMinIdx := -1
		for i := 0; i+w <= n; i++ {
			minVal := hashes[i]
			minIdx := i
			for j := i + 1; j < i+w; j++ {
				if hashes[j] <= minVal {
					minVal = hashes[j]
					minIdx = j
				}
			}
			if minIdx != prevMinIdx {
				addHash(minVal)
				prevMinIdx = minIdx
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]uint32, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) > maxWinnowHashes {
		out = out[:maxWinnowHashes]
	}
	return out
}

var attrNameRe = regexp.MustCompile(`(?i)\b([a-z][a-z0-9:-]*)\s*=`)

func extractStructuralAttrSignature(attrs string) string {
	keep := map[string]bool{
		"fill": true, "stroke": true, "transform": true, "class": true,
		"clip-path": true, "filter": true, "opacity": true, "stroke-dasharray": true,
		"attributename": true, "type": true,
	}
	found := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, m := range attrNameRe.FindAllStringSubmatch(attrs, -1) {
		name := strings.ToLower(m[1])
		if keep[name] && !seen[name] {
			seen[name] = true
			found = append(found, name)
		}
	}
	sort.Strings(found)
	return strings.Join(found, ",")
}

func topPaletteColors(freq map[string]int, limit int) []string {
	type pair struct {
		hex   string
		count int
		sat   float64
	}
	list := make([]pair, 0, len(freq))
	for hexStr, cnt := range freq {
		v, err := strconv.ParseUint(strings.TrimPrefix(hexStr, "#"), 16, 32)
		if err != nil {
			continue
		}
		_, s, val := rgbToHSV(float64((v>>16)&0xff)/255, float64((v>>8)&0xff)/255, float64(v&0xff)/255)
		// Slightly deprioritize pure white/black background defaults so palette chips look vivid.
		score := cnt
		if s < 0.08 && (val > 0.96 || val < 0.05) {
			score = max(1, cnt/3)
		}
		list = append(list, pair{hex: hexStr, count: score, sat: s})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		if list[i].sat != list[j].sat {
			return list[i].sat > list[j].sat
		}
		return list[i].hex < list[j].hex
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.hex
	}
	return out
}

func rgbToHSV(r, g, b float64) (h, s, v float64) {
	mx := math.Max(r, math.Max(g, b))
	mn := math.Min(r, math.Min(g, b))
	d := mx - mn
	v = mx
	if mx > 0 {
		s = d / mx
	}
	if d == 0 {
		return 0, s, v
	}
	switch mx {
	case r:
		h = 60 * math.Mod((g-b)/d, 6)
	case g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	return h, s, v
}

func winnowDice(a, b []uint32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	i, j, inter := 0, 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			inter++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return 2.0 * float64(inter) / float64(len(a)+len(b))
}

func shingleJaccard(a, b []uint32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	i, j, inter := 0, 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			inter++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// Similarity returns pure-code (codeSimilarityPct, skeletonSimilarityPct) in [0, 100].
// It uses MOSS/Dolos Winnowing Dice over normalized HTML+CSS+SVG+JS tokens (never
// visual color/image heuristics), falling back to SVG structural shingles only
// for legacy v1 records that predate Winnowing extraction.
func Similarity(a, b Features) (float64, float64) {
	skel := shingleJaccard(a.Shingles, b.Shingles)
	code := skel
	if len(a.Winnow) > 0 && len(b.Winnow) > 0 {
		code = winnowDice(a.Winnow, b.Winnow)
	}
	return math.Round(code*1000) / 10, math.Round(skel*1000) / 10
}

// ---------------------------------------------------------------------------
// Animation detection, structural truncation and SVG text visibility (12-15).
// ---------------------------------------------------------------------------

var (
	cssBlockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	jsLineCommentRe   = regexp.MustCompile(`(?m)(^|[\s;{}(),])//[^\n]*`)
	styleBodyRe       = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style\s*>`)
	styleBlockRe      = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	scriptBlockRe     = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	styleAttrRe       = regexp.MustCompile(`(?is)\sstyle\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	keyframesNameRe   = regexp.MustCompile(`(?i)@(?:-webkit-|-moz-|-o-)?keyframes\s+("[^"]+"|'[^']+'|-?[a-zA-Z_][\w-]*)`)
	animationDeclRe   = regexp.MustCompile(`(?i)(?:^|[^\w-])(?:-webkit-|-moz-|-o-)?animation(-name)?\s*:\s*([^;{}]+)`)
	smilAnimRe        = regexp.MustCompile(`(?i)<(?:animate|animateTransform|animateMotion|animateColor|set)\b`)
	jsTimerRe         = regexp.MustCompile(`\b(?:requestAnimationFrame|setInterval|setTimeout)\s*\(`)
	jsStyleAnimRe     = regexp.MustCompile("(?i)\\.style\\.(?:animation|animationName|webkitAnimation)\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)'|`([^`]*)`)")
	jsWAAPIRe         = regexp.MustCompile(`\.animate\s*\(\s*[\[{]`)
	jsDOMMutationRe   = regexp.MustCompile(
		`\.(?:set|remove)Attribute(?:NS)?\s*\(` +
			`|\.style\s*(?:\.\s*[A-Za-z_$][\w$]*|\[[^\]]+\])\s*[-+*/]?=[^=]` +
			`|\.style\.(?:setProperty|removeProperty)\s*\(` +
			`|\.(?:textContent|innerHTML|innerText|outerHTML|className|nodeValue)\s*\+?=[^=]` +
			`|\.classList\.(?:add|remove|toggle|replace)\s*\(` +
			`|\.baseVal(?:\.(?:value|valueAsString|valueInSpecifiedUnits))?\s*[-+*/]?=[^=]` +
			`|\.(?:setRotate|setTranslate|setScale|setMatrix|setSkewX|setSkewY|newValueSpecifiedUnits|convertToSpecifiedUnits)\s*\(` +
			`|\.(?:appendChild|removeChild|replaceChildren|replaceChild|insertBefore|insertAdjacentHTML|insertAdjacentElement|replaceWith)\s*\(` +
			`|Object\.assign\s*\(\s*[\w$.\[\]]*\.style\b`)
	jsFuncDeclRe   = regexp.MustCompile(`\bfunction\s*\*?\s*([A-Za-z_$][\w$]*)\s*\(`)
	jsFuncAssignRe = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*[:=]\s*`)
	jsMethodRe     = regexp.MustCompile(`(?:^|[\s;{},])(?:async\s+)?([A-Za-z_$][\w$]*)\s*\(`)
	jsCallRe       = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*\(`)
	jsIdentPathRe  = regexp.MustCompile(`^[A-Za-z_$][\w$]*(?:\s*\.\s*[A-Za-z_$][\w$]*)*`)

	svgOpenCloseRe = regexp.MustCompile(`(?i)<(/?)svg\b(?:[^>"']|"[^"]*"|'[^']*')*>`)
	markupTagRe    = regexp.MustCompile(`<(/?)([a-zA-Z][a-zA-Z0-9:_.-]*)((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	markupAttrRe   = regexp.MustCompile(`([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>/]+)))?`)
	cdataRe        = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	markupDeclRe   = regexp.MustCompile(`(?s)<[!?][^>]*>`)
	cssRuleRe      = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	cssClassRe     = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
	cssIDRe        = regexp.MustCompile(`#([A-Za-z_][\w-]*)`)
	cssTagRe       = regexp.MustCompile(`^([A-Za-z][\w-]*)$`)
	scaleZeroRe    = regexp.MustCompile(`(?i)scale(?:x)?\(\s*-?0*\.?0+\s*(?:[,\s)]|$)`)

	gOpenRe           = regexp.MustCompile(`(?i)<g\b((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	gCloseRe          = regexp.MustCompile(`(?i)</g\s*>`)
	emptyIDGroupRe    = regexp.MustCompile(`(?is)<g\b[^>]*\bid\s*=[^>]*?(?:/>|>\s*</g\s*>)`)
	pathTagRe         = regexp.MustCompile(`(?i)<path\b((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	pathCloseRe       = regexp.MustCompile(`(?i)</path\s*>`)
	pathOpenNextRe    = regexp.MustCompile(`(?i)<path\b`)
	pathDAttrRe       = regexp.MustCompile(`(?i)(?:^|\s)d\s*=`)
	smilPathAnimTagRe = regexp.MustCompile(`(?is)<(?:animate|set)\b((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	cssPathDDeclRe    = regexp.MustCompile(`(?i)(?:^|[;{\s])d\s*:\s*path\s*\(\s*(?:"[^"]*\S[^"]*"|'[^']*\S[^']*')\s*\)`)
	cssPathDValRe     = regexp.MustCompile(`(?i)^path\s*\(\s*(?:"[^"]*\S[^"]*"|'[^']*\S[^']*')\s*\)$`)
	scriptCloseRe     = regexp.MustCompile(`(?i)</script\s*>`)
)

// DetectAnimation reports whether a sanitized pelican document contains a real,
// effective animation. HTML/CSS/JS comments are ignored and inert values such
// as `animation: none` never count. Accepted evidence:
//   - an @keyframes block referenced by at least one non-none animation /
//     animation-name declaration (stylesheet, inline style or JS style write);
//   - SMIL <animate>, <animateTransform>, <animateMotion>, <animateColor>, <set>;
//   - a requestAnimationFrame / setInterval / setTimeout callback (resolved
//     through named functions up to a few call levels) that mutates the DOM,
//     or a Web Animations API element.animate([...]) call.
func DetectAnimation(doc string) bool {
	if strings.TrimSpace(doc) == "" {
		return false
	}
	clean := htmlCommentRe.ReplaceAllString(doc, " ")
	clean = cssBlockCommentRe.ReplaceAllString(clean, " ")

	var scripts []string
	for _, m := range scriptBodyRe.FindAllStringSubmatch(clean, -1) {
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			scripts = append(scripts, jsLineCommentRe.ReplaceAllString(m[1], "$1"))
		}
	}
	markup := scriptBlockRe.ReplaceAllString(clean, " ")
	if smilAnimRe.MatchString(markup) {
		return true
	}

	var css strings.Builder
	for _, m := range styleBodyRe.FindAllStringSubmatch(markup, -1) {
		css.WriteString(m[1])
		css.WriteByte('\n')
	}
	sources := []string{css.String()}
	for _, m := range styleAttrRe.FindAllStringSubmatch(styleBlockRe.ReplaceAllString(markup, " "), -1) {
		sources = append(sources, m[1]+m[2])
	}
	names := map[string]bool{}
	for _, m := range keyframesNameRe.FindAllStringSubmatch(css.String(), -1) {
		if name := strings.Trim(m[1], `"'`); name != "" {
			names[name] = true
		}
	}
	if len(names) > 0 {
		for _, src := range sources {
			for _, m := range animationDeclRe.FindAllStringSubmatch(src, -1) {
				if animationValueRefs(m[2], names) {
					return true
				}
			}
		}
		for _, js := range scripts {
			for _, m := range jsStyleAnimRe.FindAllStringSubmatch(js, -1) {
				if animationValueRefs(m[1]+m[2]+m[3], names) {
					return true
				}
			}
		}
	}
	for _, js := range scripts {
		if jsWAAPIRe.MatchString(js) || jsTimerMutatesDOM(js) {
			return true
		}
	}
	return false
}

// LooksTruncated structurally detects a sanitized artwork that was cut by
// max_tokens and auto-closed (used to backfill legacy rows that predate
// stop_reason persistence): unbalanced <g> open/close tags, or JS hook
// placeholders (empty id groups / <path> without static, SMIL, or CSS d) while
// the document has no complete </script> to ever populate them.
func LooksTruncated(doc string) bool {
	truncated, _ := analyzeTruncation(doc)
	return truncated
}

// HasDynamicPathD reports whether a complete, scriptless SVG supplies at least
// one <path>'s geometry dynamically via SMIL <animate|set attributeName="d"> or
// CSS d: path(...), without triggering any structural truncation signal.
func HasDynamicPathD(doc string) bool {
	truncated, dynamicPathD := analyzeTruncation(doc)
	return !truncated && dynamicPathD
}

func analyzeTruncation(doc string) (truncated bool, dynamicPathD bool) {
	if strings.TrimSpace(doc) == "" {
		return false, false
	}
	clean := htmlCommentRe.ReplaceAllString(doc, " ")
	hasScript := scriptCloseRe.MatchString(clean)
	noScript := scriptBlockRe.ReplaceAllString(clean, " ")
	markup := styleBlockRe.ReplaceAllString(noScript, " ")

	opens := 0
	for _, m := range gOpenRe.FindAllStringSubmatch(markup, -1) {
		if !strings.HasSuffix(strings.TrimSpace(m[1]), "/") {
			opens++
		}
	}
	if opens != len(gCloseRe.FindAllStringIndex(markup, -1)) {
		return true, false
	}
	if hasScript {
		return false, false
	}
	if emptyIDGroupRe.MatchString(markup) {
		return true, false
	}

	var cssParsed bool
	var cssTargets, kfWithPathD map[string]bool
	for _, m := range pathTagRe.FindAllStringSubmatchIndex(markup, -1) {
		rawAttrs := markup[m[2]:m[3]]
		if pathDAttrRe.MatchString(rawAttrs) {
			continue
		}
		isSelfClosing := strings.HasSuffix(strings.TrimSpace(rawAttrs), "/")
		if !isSelfClosing && hasSMILPathD(markup[m[1]:]) {
			dynamicPathD = true
			continue
		}
		if !cssParsed {
			var css strings.Builder
			for _, sm := range styleBodyRe.FindAllStringSubmatch(noScript, -1) {
				css.WriteString(sm[1])
				css.WriteByte('\n')
			}
			cssTargets, kfWithPathD = extractCSSPathDTargets(css.String())
			cssParsed = true
		}
		if hasCSSPathD(rawAttrs, cssTargets, kfWithPathD) {
			dynamicPathD = true
			continue
		}
		return true, false
	}
	return false, dynamicPathD
}

func hasSMILPathD(rest string) bool {
	closeLoc := pathCloseRe.FindStringIndex(rest)
	if closeLoc == nil {
		return false
	}
	inner := rest[:closeLoc[0]]
	if nextOpen := pathOpenNextRe.FindStringIndex(inner); nextOpen != nil {
		inner = inner[:nextOpen[0]]
	}
	for _, m := range smilPathAnimTagRe.FindAllStringSubmatch(inner, -1) {
		attrs := parseMarkupAttrs(m[1])
		if !strings.EqualFold(strings.TrimSpace(attrs["attributename"]), "d") {
			continue
		}
		if strings.TrimSpace(attrs["values"]) != "" ||
			strings.TrimSpace(attrs["to"]) != "" ||
			strings.TrimSpace(attrs["from"]) != "" {
			return true
		}
	}
	return false
}

func extractCSSPathDTargets(css string) (map[string]bool, map[string]bool) {
	css = cssBlockCommentRe.ReplaceAllString(css, " ")
	kfWithPathD := map[string]bool{}
	var stripped strings.Builder
	pos := 0
	for _, m := range keyframesNameRe.FindAllStringSubmatchIndex(css, -1) {
		if m[0] < pos {
			continue
		}
		openRel := strings.IndexByte(css[m[1]:], '{')
		if openRel < 0 {
			continue
		}
		openIdx := m[1] + openRel
		depth := 0
		endIdx := -1
		for i := openIdx; i < len(css); i++ {
			switch css[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					endIdx = i
				}
			}
			if endIdx >= 0 {
				break
			}
		}
		if endIdx < 0 {
			continue
		}
		stripped.WriteString(css[pos:m[0]])
		stripped.WriteByte(' ')
		name := strings.Trim(css[m[2]:m[3]], `"'`)
		if name != "" && cssPathDDeclRe.MatchString(css[openIdx+1:endIdx]) {
			kfWithPathD[strings.ToLower(name)] = true
		}
		pos = endIdx + 1
	}
	stripped.WriteString(css[pos:])

	targets := map[string]bool{}
	for _, m := range cssRuleRe.FindAllStringSubmatch(stripped.String(), -1) {
		decls := parseCSSDecls(m[2])
		hasPathD := cssPathDValRe.MatchString(decls["d"])
		if !hasPathD && len(kfWithPathD) > 0 {
			hasPathD = animationValueRefs(decls["animation"], kfWithPathD) ||
				animationValueRefs(decls["animation-name"], kfWithPathD)
		}
		if !hasPathD {
			continue
		}
		for _, sel := range strings.Split(m[1], ",") {
			sel = strings.TrimSpace(sel)
			if sel == "" || strings.HasPrefix(sel, "@") {
				continue
			}
			lowerSel := strings.ToLower(sel)
			if strings.Contains(lowerSel, ":hover") || strings.Contains(lowerSel, ":active") || strings.Contains(lowerSel, ":focus") {
				continue
			}
			fields := strings.FieldsFunc(sel, func(r rune) bool {
				return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '>' || r == '+' || r == '~'
			})
			if len(fields) == 0 {
				continue
			}
			compound := fields[len(fields)-1]
			if colon := strings.IndexByte(compound, ':'); colon >= 0 {
				compound = compound[:colon]
			}
			if compound == "" {
				continue
			}
			matchedSpecific := false
			for _, cm := range cssClassRe.FindAllStringSubmatch(compound, -1) {
				targets["."+cm[1]] = true
				matchedSpecific = true
			}
			for _, im := range cssIDRe.FindAllStringSubmatch(compound, -1) {
				targets["#"+im[1]] = true
				matchedSpecific = true
			}
			if !matchedSpecific {
				if tm := cssTagRe.FindStringSubmatch(compound); tm != nil && strings.EqualFold(tm[1], "path") {
					targets["path"] = true
				}
			}
		}
	}
	return targets, kfWithPathD
}

func hasCSSPathD(rawAttrs string, targets, kfWithPathD map[string]bool) bool {
	attrs := parseMarkupAttrs(rawAttrs)
	if style := attrs["style"]; style != "" {
		decls := parseCSSDecls(style)
		if cssPathDValRe.MatchString(decls["d"]) {
			return true
		}
		if len(kfWithPathD) > 0 && (animationValueRefs(decls["animation"], kfWithPathD) || animationValueRefs(decls["animation-name"], kfWithPathD)) {
			return true
		}
	}
	if targets["path"] {
		return true
	}
	if id := strings.TrimSpace(attrs["id"]); id != "" && targets["#"+id] {
		return true
	}
	for _, cls := range strings.Fields(attrs["class"]) {
		if targets["."+cls] {
			return true
		}
	}
	return false
}

func animationValueRefs(val string, names map[string]bool) bool {
	val = strings.ReplaceAll(val, "!important", " ")
	for _, item := range strings.Split(val, ",") {
		for _, tok := range strings.Fields(item) {
			tok = strings.Trim(tok, `"'`)
			if tok == "" || strings.EqualFold(tok, "none") {
				continue
			}
			if names[tok] {
				return true
			}
		}
	}
	return false
}

func isJSIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isJSIdentStart(c byte) bool {
	return isJSIdentByte(c) && !(c >= '0' && c <= '9')
}

// skipJSString returns the index just past the string literal starting at i.
func skipJSString(s string, i int) int {
	q := s[i]
	i++
	for i < len(s) {
		c := s[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == q || (q != '`' && c == '\n') {
			return i + 1
		}
		i++
	}
	return len(s)
}

// matchJSBracket returns the index of the bracket closing s[i], or -1.
func matchJSBracket(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 {
				return i
			}
		case '"', '\'', '`':
			i = skipJSString(s, i)
			continue
		}
		i++
	}
	return -1
}

// jsBodyAfter extracts a function body starting at i, accepting
// `function name?(...) {...}`, `(...) => ...`, `x => ...` and `(...) {...}`.
func jsBodyAfter(js string, i int) (string, bool) {
	n := len(js)
	skipWS := func() {
		for i < n && (js[i] == ' ' || js[i] == '\t' || js[i] == '\n' || js[i] == '\r') {
			i++
		}
	}
	keyword := func(kw string) bool {
		if strings.HasPrefix(js[i:], kw) && (i+len(kw) >= n || !isJSIdentByte(js[i+len(kw)])) {
			i += len(kw)
			skipWS()
			return true
		}
		return false
	}
	braced := func() (string, bool) {
		end := matchJSBracket(js, i)
		if end < 0 {
			return js[i+1:], true
		}
		return js[i+1 : end], true
	}
	skipWS()
	keyword("async")
	if keyword("function") {
		if i < n && js[i] == '*' {
			i++
			skipWS()
		}
		for i < n && isJSIdentByte(js[i]) {
			i++
		}
		skipWS()
		if i >= n || js[i] != '(' {
			return "", false
		}
		end := matchJSBracket(js, i)
		if end < 0 {
			return "", false
		}
		i = end + 1
		skipWS()
		if i >= n || js[i] != '{' {
			return "", false
		}
		return braced()
	}
	switch {
	case i < n && js[i] == '(':
		end := matchJSBracket(js, i)
		if end < 0 {
			return "", false
		}
		i = end + 1
	case i < n && isJSIdentStart(js[i]):
		for i < n && isJSIdentByte(js[i]) {
			i++
		}
	default:
		return "", false
	}
	skipWS()
	arrow := false
	if strings.HasPrefix(js[i:], "=>") {
		arrow = true
		i += 2
		skipWS()
	}
	if i < n && js[i] == '{' {
		return braced()
	}
	if !arrow {
		return "", false
	}
	start, depth := i, 0
	for i < n {
		switch js[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return js[start:i], true
			}
			depth--
		case ',', ';', '\n':
			if depth == 0 {
				return js[start:i], true
			}
		case '"', '\'', '`':
			i = skipJSString(js, i)
			continue
		}
		i++
	}
	return js[start:], true
}

var jsNonFuncKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true, "with": true,
	"return": true, "function": true, "typeof": true, "new": true, "do": true, "else": true,
}

func indexJSFunctions(js string) map[string][]string {
	funcs := map[string][]string{}
	add := func(name, body string) {
		if name != "" && !jsNonFuncKeywords[name] {
			funcs[name] = append(funcs[name], body)
		}
	}
	for _, m := range jsFuncDeclRe.FindAllStringSubmatchIndex(js, -1) {
		if body, ok := jsBodyAfter(js, m[1]-1); ok {
			add(js[m[2]:m[3]], body)
		}
	}
	for _, m := range jsFuncAssignRe.FindAllStringSubmatchIndex(js, -1) {
		if m[1] < len(js) && js[m[1]] == '=' { // `==` comparison
			continue
		}
		if body, ok := jsBodyAfter(js, m[1]); ok {
			add(js[m[2]:m[3]], body)
		}
	}
	for _, m := range jsMethodRe.FindAllStringSubmatchIndex(js, -1) {
		name := js[m[2]:m[3]]
		if jsNonFuncKeywords[name] {
			continue
		}
		open := m[1] - 1
		end := matchJSBracket(js, open)
		if end < 0 {
			continue
		}
		j := end + 1
		for j < len(js) && (js[j] == ' ' || js[j] == '\t' || js[j] == '\n' || js[j] == '\r') {
			j++
		}
		if j < len(js) && js[j] == '{' {
			if body, ok := jsBodyAfter(js, open); ok {
				add(name, body)
			}
		}
	}
	return funcs
}

func jsBodyMutatesDOM(body string, funcs map[string][]string, depth int, seen map[string]bool) bool {
	if jsDOMMutationRe.MatchString(body) {
		return true
	}
	if depth <= 0 {
		return false
	}
	for _, m := range jsCallRe.FindAllStringSubmatch(body, -1) {
		name := m[1]
		bodies, ok := funcs[name]
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range bodies {
			if jsBodyMutatesDOM(b, funcs, depth-1, seen) {
				return true
			}
		}
	}
	return false
}

// jsTimerMutatesDOM reports whether any rAF/setInterval/setTimeout callback in
// js mutates DOM attributes/styles/text. Unresolvable callbacks fall back to a
// whole-script mutation check.
func jsTimerMutatesDOM(js string) bool {
	locs := jsTimerRe.FindAllStringIndex(js, -1)
	if len(locs) == 0 {
		return false
	}
	funcs := indexJSFunctions(js)
	wholeScript := jsDOMMutationRe.MatchString(js)
	for _, loc := range locs {
		i := loc[1]
		for i < len(js) && (js[i] == ' ' || js[i] == '\t' || js[i] == '\n' || js[i] == '\r') {
			i++
		}
		if i >= len(js) {
			continue
		}
		var body string
		resolved := false
		switch c := js[i]; {
		case c == '"' || c == '\'' || c == '`':
			end := skipJSString(js, i)
			if end-1 > i+1 {
				body, resolved = js[i+1:end-1], true
			}
		default:
			if b, ok := jsBodyAfter(js, i); ok {
				body, resolved = b, true
			} else if p := jsIdentPathRe.FindString(js[i:]); p != "" {
				parts := strings.Split(p, ".")
				name := strings.TrimSpace(parts[len(parts)-1])
				if name == "bind" && len(parts) >= 2 {
					name = strings.TrimSpace(parts[len(parts)-2])
				}
				if bodies, ok := funcs[name]; ok {
					seen := map[string]bool{name: true}
					for _, b := range bodies {
						if jsBodyMutatesDOM(b, funcs, 4, seen) {
							return true
						}
					}
					continue
				}
			}
		}
		if resolved {
			if jsBodyMutatesDOM(body, funcs, 4, map[string]bool{}) {
				return true
			}
			continue
		}
		if wholeScript {
			return true
		}
	}
	return false
}

// --- SVG scene text visibility ---------------------------------------------

type markupNode struct {
	tag      string
	attrs    map[string]string
	text     string
	children []*markupNode
	parent   *markupNode
}

type sceneText struct {
	spaced  string
	compact string
}

type svgScene struct {
	visibleTexts []sceneText // visibly rendered <text>/<tspan> content inside <svg>
	hiddenTexts  []sceneText // <svg> text present but not visibly rendered
	otherTexts   []sceneText // visible <svg> character data outside <text> (e.g. foreignObject)
	outerText    string      // HTML text outside <svg>, <script>, <style>, <title>
}

type cssVisibility struct {
	hidden   map[string]bool
	animated map[string]bool
}

var htmlVoidTags = map[string]bool{
	"br": true, "img": true, "hr": true, "input": true, "meta": true, "link": true,
	"area": true, "col": true, "source": true, "wbr": true, "embed": true, "param": true, "track": true,
}

// Elements whose character data is never rendered and is ignored entirely.
var sceneSkipTags = map[string]bool{
	"title": true, "desc": true, "metadata": true, "script": true, "style": true,
}

// Elements that never render their content directly.
var sceneNonRenderedTags = map[string]bool{
	"clippath": true, "mask": true, "filter": true, "lineargradient": true, "radialgradient": true,
}

func analyzeSVGScene(doc string) svgScene {
	var css strings.Builder
	for _, m := range styleBodyRe.FindAllStringSubmatch(doc, -1) {
		css.WriteString(cssBlockCommentRe.ReplaceAllString(m[1], " "))
		css.WriteByte('\n')
	}
	rules := parseCSSVisibility(css.String())

	src := scriptBlockRe.ReplaceAllString(doc, " ")
	src = styleBlockRe.ReplaceAllString(src, " ")

	var sc svgScene
	var outer strings.Builder
	depth, start, last := 0, -1, 0
	for _, m := range svgOpenCloseRe.FindAllStringSubmatchIndex(src, -1) {
		closing := src[m[2]:m[3]] == "/"
		if !closing {
			if strings.HasSuffix(src[m[0]:m[1]], "/>") {
				continue
			}
			if depth == 0 {
				start = m[0]
				outer.WriteString(src[last:m[0]])
				outer.WriteByte(' ')
			}
			depth++
			continue
		}
		if depth == 0 {
			continue
		}
		depth--
		if depth == 0 {
			walkSceneNode(parseMarkupTree(src[start:m[1]]), rules, false, &sc)
			last = m[1]
			start = -1
		}
	}
	if depth > 0 && start >= 0 {
		walkSceneNode(parseMarkupTree(src[start:]), rules, false, &sc)
	} else {
		outer.WriteString(src[last:])
	}
	outerHTML := svgTitleRe.ReplaceAllString(outer.String(), " ")
	sc.outerText = stdhtml.UnescapeString(stripTagsRe.ReplaceAllString(outerHTML, " "))
	return sc
}

func parseMarkupAttrs(raw string) map[string]string {
	attrs := map[string]string{}
	for _, m := range markupAttrRe.FindAllStringSubmatch(raw, -1) {
		name := strings.ToLower(m[1])
		if _, dup := attrs[name]; dup {
			continue
		}
		attrs[name] = stdhtml.UnescapeString(m[2] + m[3] + m[4])
	}
	return attrs
}

func parseMarkupTree(region string) *markupNode {
	region = cdataRe.ReplaceAllString(region, "$1")
	region = markupDeclRe.ReplaceAllString(region, " ")
	root := &markupNode{tag: "#root"}
	cur := root
	addText := func(raw string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		cur.children = append(cur.children, &markupNode{tag: "#text", text: stdhtml.UnescapeString(raw), parent: cur})
	}
	pos := 0
	for _, m := range markupTagRe.FindAllStringSubmatchIndex(region, -1) {
		if m[0] > pos {
			addText(region[pos:m[0]])
		}
		pos = m[1]
		tag := strings.ToLower(region[m[4]:m[5]])
		if region[m[2]:m[3]] == "/" {
			for n := cur; n != nil && n != root; n = n.parent {
				if n.tag == tag {
					cur = n.parent
					break
				}
			}
			continue
		}
		raw := region[m[6]:m[7]]
		node := &markupNode{tag: tag, attrs: parseMarkupAttrs(raw), parent: cur}
		cur.children = append(cur.children, node)
		if !strings.HasSuffix(strings.TrimSpace(raw), "/") && !htmlVoidTags[tag] {
			cur = node
		}
	}
	if pos < len(region) {
		addText(region[pos:])
	}
	return root
}

func parseCSSDecls(s string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(v, "!important", "")))
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func cssNumberNearZero(v string) bool {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return false
	}
	pct := strings.HasSuffix(v, "%")
	for _, unit := range []string{"%", "px", "rem", "em", "pt", "vw", "vh"} {
		v = strings.TrimSuffix(v, unit)
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return false
	}
	if pct {
		f /= 100
	}
	return f <= 0.01
}

func cssPropsHide(p map[string]string) bool {
	if p["display"] == "none" {
		return true
	}
	if v := p["visibility"]; v == "hidden" || v == "collapse" {
		return true
	}
	if v, ok := p["opacity"]; ok && cssNumberNearZero(v) {
		return true
	}
	if v, ok := p["font-size"]; ok && cssNumberNearZero(v) {
		return true
	}
	if v, ok := p["transform"]; ok && scaleZeroRe.MatchString(v) {
		return true
	}
	return false
}

func cssPropsAnimated(p map[string]string) bool {
	for _, k := range []string{"animation", "animation-name", "-webkit-animation", "-webkit-animation-name"} {
		if v, ok := p[k]; ok && v != "" && v != "none" {
			return true
		}
	}
	return false
}

func parseCSSVisibility(css string) cssVisibility {
	vis := cssVisibility{hidden: map[string]bool{}, animated: map[string]bool{}}
	for _, m := range cssRuleRe.FindAllStringSubmatch(css, -1) {
		decls := parseCSSDecls(m[2])
		hide, anim := cssPropsHide(decls), cssPropsAnimated(decls)
		if !hide && !anim {
			continue
		}
		for _, sel := range strings.Split(m[1], ",") {
			sel = strings.TrimSpace(sel)
			if sel == "" || strings.ContainsAny(sel, "@:") {
				continue
			}
			fields := strings.FieldsFunc(sel, func(r rune) bool {
				return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '>' || r == '+' || r == '~'
			})
			if len(fields) == 0 {
				continue
			}
			compound := fields[len(fields)-1]
			var keys []string
			for _, cm := range cssClassRe.FindAllStringSubmatch(compound, -1) {
				keys = append(keys, "."+cm[1])
			}
			for _, im := range cssIDRe.FindAllStringSubmatch(compound, -1) {
				keys = append(keys, "#"+im[1])
			}
			if len(keys) == 0 {
				if tm := cssTagRe.FindStringSubmatch(compound); tm != nil {
					keys = append(keys, strings.ToLower(tm[1]))
				}
			}
			for _, k := range keys {
				if hide {
					vis.hidden[k] = true
				}
				if anim {
					vis.animated[k] = true
				}
			}
		}
	}
	return vis
}

// hasRevealAnimation reports a direct SMIL child that animates visibility-like
// attributes (fade-in / pop-in plates must not be treated as hidden).
func hasRevealAnimation(n *markupNode) bool {
	for _, c := range n.children {
		switch c.tag {
		case "animate", "set", "animatetransform":
		default:
			continue
		}
		switch strings.ToLower(strings.TrimSpace(c.attrs["attributename"])) {
		case "opacity", "display", "visibility", "fill-opacity", "font-size", "fill", "stroke":
			return true
		}
		if c.tag == "animatetransform" && strings.EqualFold(strings.TrimSpace(c.attrs["type"]), "scale") {
			return true
		}
	}
	return false
}

func sceneNodeHidden(n *markupNode, rules cssVisibility) bool {
	if sceneNonRenderedTags[n.tag] {
		return true
	}
	p := map[string]string{}
	for _, k := range []string{"display", "visibility", "opacity", "font-size", "transform", "fill", "stroke", "fill-opacity"} {
		if v, ok := n.attrs[k]; ok {
			p[k] = strings.ToLower(strings.TrimSpace(v))
		}
	}
	styleProps := parseCSSDecls(n.attrs["style"])
	for k, v := range styleProps {
		p[k] = v
	}
	animated := cssPropsAnimated(styleProps) || hasRevealAnimation(n)
	hidden := cssPropsHide(p)
	keys := []string{n.tag}
	for _, cls := range strings.Fields(n.attrs["class"]) {
		keys = append(keys, "."+cls)
	}
	if id := strings.TrimSpace(n.attrs["id"]); id != "" {
		keys = append(keys, "#"+id)
	}
	for _, k := range keys {
		if rules.animated[k] {
			animated = true
		}
		if rules.hidden[k] {
			hidden = true
		}
	}
	if !hidden && (n.tag == "text" || n.tag == "tspan" || n.tag == "textpath") {
		stroke := p["stroke"]
		noStroke := stroke == "" || stroke == "none" || stroke == "transparent"
		fill := p["fill"]
		if noStroke && (fill == "none" || fill == "transparent" || (p["fill-opacity"] != "" && cssNumberNearZero(p["fill-opacity"]))) {
			hidden = true
		}
	}
	return hidden && !animated
}

func newSceneText(segs []string) sceneText {
	return sceneText{
		spaced:  strings.TrimSpace(strings.Join(segs, " ")),
		compact: strings.TrimSpace(strings.Join(segs, "")),
	}
}

func collectTextSegments(n *markupNode, rules cssVisibility, hidden bool, vis, all *[]string, anyHidden *bool) {
	for _, c := range n.children {
		if c.tag == "#text" {
			t := strings.TrimSpace(c.text)
			if t == "" {
				continue
			}
			*all = append(*all, t)
			if hidden {
				*anyHidden = true
			} else {
				*vis = append(*vis, t)
			}
			continue
		}
		if sceneSkipTags[c.tag] {
			continue
		}
		collectTextSegments(c, rules, hidden || sceneNodeHidden(c, rules), vis, all, anyHidden)
	}
}

func walkSceneNode(n *markupNode, rules cssVisibility, hidden bool, sc *svgScene) {
	for _, c := range n.children {
		if c.tag == "#text" {
			t := strings.TrimSpace(c.text)
			if t == "" {
				continue
			}
			if hidden {
				sc.hiddenTexts = append(sc.hiddenTexts, sceneText{spaced: t, compact: t})
			} else {
				sc.otherTexts = append(sc.otherTexts, sceneText{spaced: t, compact: t})
			}
			continue
		}
		if sceneSkipTags[c.tag] {
			continue
		}
		h := hidden || sceneNodeHidden(c, rules)
		if c.tag == "text" {
			var vis, all []string
			anyHidden := false
			collectTextSegments(c, rules, h, &vis, &all, &anyHidden)
			if len(vis) > 0 {
				sc.visibleTexts = append(sc.visibleTexts, newSceneText(vis))
			}
			if anyHidden {
				sc.hiddenTexts = append(sc.hiddenTexts, newSceneText(all))
			}
			continue
		}
		walkSceneNode(c, rules, h, sc)
	}
}
