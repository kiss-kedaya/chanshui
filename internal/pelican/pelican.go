package pelican

import (
	"fmt"
	"hash/fnv"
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

	// PromptSuffix forbids external dependencies and prose/markdown wrappers.
	PromptSuffix = "禁止依赖外部资源，只输出完整HTML，不要代码围栏或解释文字。"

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

// PromptOptions configures whether the pelican probe binds to a prior K-line
// vision conversation or uses a fresh standalone dynamic ride number.
type PromptOptions struct {
	BindKLine bool
	Rand      *rand.Rand
}

// BuildPrompt constructs the pelican prompt and returns (prompt, dynamicCode).
// When BindKLine is true, dynamicCode is empty because the target number lives
// in Turn 1's K-line vision history (exposing stateless JEV keyword routers).
func BuildPrompt(opts PromptOptions) (string, string) {
	if opts.BindKLine {
		return BasePrompt +
			"同时，请将你在上一轮 K 线识图里算出的收盘价数字总和，以视觉物件的方式自然融入自行车画面中（例如车牌号、车篮铭牌、车身编号或骑行号码牌等，由你自行发挥把元素结合到画面构图里，不能只是画面角落里的文字说明）。" +
			PromptSuffix, ""
	}
	r := opts.Rand
	if r == nil {
		r = rand.New(rand.NewSource(1))
	}
	code := pickDynamicCode(r)
	return fmt.Sprintf(
		"%s同时，请将数字 %s 以视觉物件的方式自然融入自行车画面中（例如车牌号、车篮铭牌、车身编号或骑行号码牌等，由你自行发挥把元素结合到画面构图里，不能只是画面角落里的文字说明）。%s",
		BasePrompt, code, PromptSuffix,
	), code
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

	// Sanitizer regexes
	dangerousPairRe = regexp.MustCompile(`(?is)<(iframe|object|embed|applet|form)\b[^>]*>.*?</(iframe|object|embed|applet|form)\s*>`)
	dangerousSelfRe = regexp.MustCompile(`(?is)<(iframe|object|embed|applet|base|form)\b[^>]*/?>`)
	metaCSPOrRefRe  = regexp.MustCompile(`(?is)<meta\b[^>]*http-equiv\s*=\s*["']?(?:content-security-policy|refresh)["']?[^>]*>`)
	extScriptTagRe  = regexp.MustCompile(`(?is)<script\b[^>]*\bsrc\s*=\s*[^>]*>(?:.*?</script\s*>)?`)
	extScriptSelfRe = regexp.MustCompile(`(?is)<script\b[^>]*\bsrc\s*=\s*[^>]*/\s*>`)
	extLinkTagRe    = regexp.MustCompile(`(?is)<link\b[^>]*\bhref\s*=\s*["']?(?:https?:|//|ftp:|javascript:)[^>]*>`)
	cssImportRe     = regexp.MustCompile(`(?i)@import\s+[^;]+;?`)
	extURLAttrRe    = regexp.MustCompile(`(?i)\b(?:xlink:href|href|src|action|formaction|poster)\s*=\s*(?:"\s*(?:https?:|//|ftp:|javascript:|vbscript:)[^"]*"|'\s*(?:https?:|//|ftp:|javascript:|vbscript:)[^']*'|(?-i:)(?:https?:|//|ftp:|javascript:|vbscript:)[^\s>]+)`)
	srcdocAttrRe    = regexp.MustCompile(`(?is)\bsrcdoc\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
	animExtURLRe    = regexp.MustCompile(`(?is)(<(?:animate|set)\b[^>]*?\b(?:to|from|values)\s*=\s*)(?:"[^"]*(?:https?:|//|javascript:)[^"]*"|'[^']*(?:https?:|//|javascript:)[^']*')`)
	extCSSURLRe     = regexp.MustCompile(`(?i)url\(\s*["']?\s*(?:https?:|//|ftp:|javascript:)[^)]*\)`)
	headOpenRe      = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	htmlOpenRe      = regexp.MustCompile(`(?i)<html\b[^>]*>`)

	// Comment & text extraction regexes
	htmlCommentRe    = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgTitleRe       = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title>`)
	svgTextElemRe    = regexp.MustCompile(`(?is)<text\b[^>]*>.*?</text>`)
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
	lowerCleaned := strings.ToLower(cleaned)
	if m := doctypeOrHTMLRe.FindString(cleaned); m != "" {
		doc = m
	} else if idx := strings.Index(lowerCleaned, "<!doctype html"); idx >= 0 && svgBlockRe.MatchString(cleaned[idx:]) {
		// Preserve <head><style> animations if max_tokens truncated right before </html>.
		doc = closeTruncatedHTML(cleaned[idx:])
	} else if idx := strings.Index(lowerCleaned, "<html"); idx >= 0 && svgBlockRe.MatchString(cleaned[idx:]) {
		doc = closeTruncatedHTML(cleaned[idx:])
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
	} else {
		return SanitizedArtwork{}
	}

	if !svgBlockRe.MatchString(doc) {
		return SanitizedArtwork{}
	}

	extStripped := false
	// Strip dangerous tags and external loaders.
	doc = dangerousPairRe.ReplaceAllString(doc, "")
	doc = dangerousSelfRe.ReplaceAllString(doc, "")
	doc = metaCSPOrRefRe.ReplaceAllString(doc, "")
	if extScriptSelfRe.MatchString(doc) {
		extStripped = true
		doc = extScriptSelfRe.ReplaceAllString(doc, "")
	}
	if extScriptTagRe.MatchString(doc) {
		extStripped = true
		doc = extScriptTagRe.ReplaceAllString(doc, "")
	}
	if extLinkTagRe.MatchString(doc) {
		extStripped = true
		doc = extLinkTagRe.ReplaceAllString(doc, "")
	}
	if cssImportRe.MatchString(doc) {
		extStripped = true
		doc = cssImportRe.ReplaceAllString(doc, "")
	}
	if srcdocAttrRe.MatchString(doc) {
		extStripped = true
		doc = srcdocAttrRe.ReplaceAllString(doc, "")
	}
	if animExtURLRe.MatchString(doc) {
		extStripped = true
		doc = animExtURLRe.ReplaceAllString(doc, `${1}""`)
	}
	doc = extURLAttrRe.ReplaceAllStringFunc(doc, func(m string) string {
		lower := strings.ToLower(m)
		if strings.Contains(lower, "www.w3.org/2000/svg") || strings.Contains(lower, "www.w3.org/1999/xlink") {
			return m
		}
		extStripped = true
		return ""
	})
	if extCSSURLRe.MatchString(doc) {
		extStripped = true
		doc = extCSSURLRe.ReplaceAllString(doc, "none")
	}

	// Inject strict CSP meta tag inside the first active (non-comment) <head>.
	cspMeta := `<meta http-equiv="Content-Security-Policy" content="` + StrictCSP + `">`
	masked := maskHTMLComments(doc)
	if loc := headOpenRe.FindStringIndex(masked); loc != nil {
		doc = doc[:loc[1]] + cspMeta + doc[loc[1]:]
	} else if loc := htmlOpenRe.FindStringIndex(masked); loc != nil {
		doc = doc[:loc[1]] + "<head>" + cspMeta + "</head>" + doc[loc[1]:]
	} else {
		doc = "<!DOCTYPE html><html><head>" + cspMeta + "</head><body>" + doc + "</body></html>"
	}

	truncated := false
	if len(doc) > MaxHTMLBytes {
		truncated = true
		return SanitizedArtwork{
			HasSVG:           false,
			HTMLBytes:        len(doc),
			ExternalStripped: extStripped,
			Truncated:        true,
		}
	}

	svgs := svgBlockRe.FindAllString(doc, -1)
	if len(svgs) == 0 {
		return SanitizedArtwork{ExternalStripped: extStripped}
	}
	elemCount := countSVGDrawElements(strings.Join(svgs, "\n"))
	hasSVG := elemCount >= 2
	vb := ""
	if m := viewBoxRe.FindStringSubmatch(svgs[0]); len(m) == 2 {
		vb = strings.TrimSpace(m[1])
	}
	lowerDoc := strings.ToLower(doc)
	hasAnim := strings.Contains(lowerDoc, "@keyframes") ||
		strings.Contains(lowerDoc, "<animate") ||
		strings.Contains(lowerDoc, "requestanimationframe") ||
		strings.Contains(lowerDoc, "setinterval(") ||
		strings.Contains(lowerDoc, "animation:") ||
		strings.Contains(lowerDoc, "animation-name")

	return SanitizedArtwork{
		HTML:             doc,
		HasSVG:           hasSVG,
		HasAnimation:     hasAnim,
		ElementCount:     elemCount,
		HTMLBytes:        len(doc),
		ViewBox:          vb,
		ExternalStripped: extStripped,
		Truncated:        truncated,
	}
}

func closeTruncatedHTML(doc string) string {
	// If truncated inside an unclosed <script>, drop the dangling script fragment
	// so CSS/SVG animations still render without JS SyntaxError.
	lower := strings.ToLower(doc)
	if lastOpen := strings.LastIndex(lower, "<script"); lastOpen >= 0 {
		if strings.LastIndex(lower, "</script") < lastOpen {
			doc = doc[:lastOpen]
			lower = strings.ToLower(doc)
		}
	}
	if lastSVG := strings.LastIndex(lower, "<svg"); lastSVG >= 0 && strings.LastIndex(lower, "</svg") < lastSVG {
		doc = danglingTagRe.ReplaceAllString(doc, "") + "</svg>"
		lower = strings.ToLower(doc)
	}
	if !strings.Contains(lower, "</body>") {
		doc += "</body>"
	}
	if !strings.Contains(lower, "</html>") {
		doc += "</html>"
	}
	return doc
}

func maskHTMLComments(doc string) string {
	return htmlCommentRe.ReplaceAllStringFunc(doc, func(m string) string {
		return strings.Repeat(" ", len(m))
	})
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
	svgs := svgBlockRe.FindAllString(noComments, -1)
	svgJoined := svgTitleRe.ReplaceAllString(strings.Join(svgs, "\n"), "")

	type svgTextNode struct {
		spaced  string
		compact string
	}
	var svgTexts []svgTextNode
	for _, m := range svgTextElemRe.FindAllString(svgJoined, -1) {
		spaced := strings.TrimSpace(stripTagsRe.ReplaceAllString(m, " "))
		compact := strings.TrimSpace(stripTagsRe.ReplaceAllString(m, ""))
		if spaced != "" || compact != "" {
			svgTexts = append(svgTexts, svgTextNode{spaced: spaced, compact: compact})
		}
	}
	// Also inspect inline script string literals if the model sets SVG textContent via JS.
	var scriptBodies []string
	for _, m := range scriptBodyRe.FindAllStringSubmatch(noComments, -1) {
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			scriptBodies = append(scriptBodies, m[1])
		}
	}
	outerHTML := svgBlockRe.ReplaceAllString(noComments, " ")
	outerHTML = scriptBodyRe.ReplaceAllString(outerHTML, " ")
	outerHTML = svgTitleRe.ReplaceAllString(outerHTML, " ")
	outerText := stripTagsRe.ReplaceAllString(outerHTML, " ")

	checkPlacement := func(num string) (found bool, placement string) {
		if num == "" {
			return false, "missing"
		}
		matchedSVGText := false
		allExplainCaption := true
		for _, node := range svgTexts {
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
		for _, js := range scriptBodies {
			if containsStandaloneNumber(js, num) && (strings.Contains(js, "textContent") ||
				strings.Contains(js, "createElementNS") ||
				strings.Contains(js, "createTextNode") ||
				strings.Contains(js, "innerHTML") ||
				strings.Contains(js, "insertAdjacentHTML")) {
				return true, "integrated"
			}
		}
		if containsStandaloneNumber(outerText, num) {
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
	if !binding.Found {
		if binding.Mode == "kline_vision" {
			add("missing_kline_binding", "warn", "未融入上轮 K 线数字总和",
				fmt.Sprintf("画面未检出上轮 K 线收盘价总和（预期 %s），疑似针对「鹈鹕骑车」触发预置回放或无状态 JEV 路由。", binding.Expected))
		} else {
			add("missing_dynamic_code", "warn", "未融入动态画面编号",
				fmt.Sprintf("画面未检出本次动态编号（%s），疑似预置静态鹈鹕模板回放。", binding.Expected))
		}
	} else if binding.Placement == "caption_only" {
		add("caption_only_binding", "warn", "仅以文字说明附带数值",
			"检出目标数值仅以文字说明/画外标题呈现，未按要求自然融入车牌或车篮等画面物件。")
	} else if binding.Status == "corrected" {
		add("cross_turn_number_drift", "warn", "跨轮数值跳变（疑似切模路由）",
			fmt.Sprintf("上轮 K 线识图答出 %s，本轮画图却写入正确总和 %s，存在跨轮切换更强模型的迹象。", binding.VisionAnswer, binding.Expected))
	}
	if maxSkeletonSim >= 96.0 && matchedShortID != "" {
		add("template_clone", "warn", "SVG 骨架与历史样本高度雷同",
			fmt.Sprintf("与历史报告 %s 的 SVG 结构骨架相似度达 %.1f%%，疑似静态模板或缓存复用。", matchedShortID, maxSkeletonSim))
	}
	if art.HTMLBytes >= 1500 && ms > 0 && ms < 800 {
		add("instant_generation", "warn", "画图耗时异常极短",
			fmt.Sprintf("%d 字节动画 HTML 在 %dms 内返回，明显低于大模型正常流式生成耗时。", art.HTMLBytes, ms))
	}
	if art.HTMLBytes >= 1000 && inputTokens == 0 && outputTokens == 0 && (usagePresent || outputReported) {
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
