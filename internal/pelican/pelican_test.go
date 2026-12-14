package pelican

import (
	"math/rand"
	"strings"
	"testing"
)

const samplePelicanHTML = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<style>
  body { margin: 0; background: #e0f2fe; }
  .wheel { animation: spin 2s linear infinite; transform-origin: center; }
  @keyframes spin { from { transform: rotate(0deg); } to { transform: rotate(360deg); } }
</style>
</head>
<body>
<svg viewBox="0 0 800 500" xmlns="http://www.w3.org/2000/svg">
  <defs><linearGradient id="sky"><stop offset="0%" stop-color="#38bdf8"/><stop offset="100%" stop-color="#fef3c7"/></linearGradient></defs>
  <rect x="0" y="0" width="800" height="500" fill="url(#sky)"/>
  <g class="bike">
    <circle class="wheel" cx="260" cy="360" r="70" fill="none" stroke="#1e293b" stroke-width="8"/>
    <circle class="wheel" cx="540" cy="360" r="70" fill="none" stroke="#1e293b" stroke-width="8"/>
    <path d="M260 360 L390 250 L540 360 Z" fill="none" stroke="#ef4444" stroke-width="7"/>
    <g class="plate">
      <rect x="490" y="230" width="76" height="30" rx="6" fill="#facc15" stroke="#1e293b"/>
      <text x="528" y="250" text-anchor="middle" fill="#0f172a">2247</text>
    </g>
  </g>
  <g class="pelican">
    <ellipse cx="380" cy="200" rx="55" ry="38" fill="#ffffff" stroke="#334155"/>
    <path d="M420 175 Q480 160 510 190 Q460 215 415 195 Z" fill="#f97316"/>
    <circle cx="410" cy="168" r="5" fill="#0f172a"/>
  </g>
</svg>
</body>
</html>`

func TestPromptModes(t *testing.T) {
	p1, code1 := BuildPrompt(PromptOptions{BindKLine: true})
	if code1 != "" || !strings.Contains(p1, "上一轮 K 线识图") || !strings.Contains(p1, "鹈鹕骑自行车") {
		t.Fatalf("unexpected bound prompt: code=%q prompt=%s", code1, p1)
	}
	p2, code2 := BuildPrompt(PromptOptions{BindKLine: false, Rand: rand.New(rand.NewSource(7))})
	if len(code2) != 4 || !strings.Contains(p2, code2) {
		t.Fatalf("unexpected standalone prompt: code=%q prompt=%s", code2, p2)
	}
}

func TestExtractAndSanitizeHardening(t *testing.T) {
	malicious := "```html\n" +
		strings.Replace(samplePelicanHTML, "</head>",
			`<link rel="stylesheet" href="https://evil.example/x.css"><script src="https://evil.example/pwn.js"></script><meta http-equiv="refresh" content="0;url=https://evil.example"></head>`, 1) +
		"\n```"
	malicious = strings.Replace(malicious, "</body>", `<iframe src="https://evil.example"></iframe><a href="javascript:alert(1)">x</a></body>`, 1)

	art := ExtractAndSanitize(malicious)
	if !art.HasSVG || !art.HasAnimation || art.ElementCount < 7 {
		t.Fatalf("expected valid animated SVG, got %+v", art)
	}
	if !art.ExternalStripped {
		t.Fatalf("expected ExternalStripped=true")
	}
	if !strings.Contains(art.HTML, `http-equiv="Content-Security-Policy"`) || !strings.Contains(art.HTML, "connect-src 'none'") {
		t.Fatalf("missing strict CSP injection: %s", art.HTML)
	}
	for _, forbidden := range []string{"evil.example", "<iframe", "javascript:", `http-equiv="refresh"`} {
		if strings.Contains(strings.ToLower(art.HTML), forbidden) {
			t.Fatalf("sanitized HTML still contains %q", forbidden)
		}
	}
	// Preserve standard SVG namespace URI.
	if !strings.Contains(art.HTML, "http://www.w3.org/2000/svg") {
		t.Fatalf("SVG xmlns was stripped accidentally")
	}

	// Adversarial comment-masked <head>, unquoted URLs, self-closing ext script, and <animate> external URL.
	tricky := `<!DOCTYPE html><html><!-- <head> --><head><title>x</title></head><body>` +
		`<script src="https://evil.example/a.js"/><a href=https://evil.example/b>x</a>` +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">` +
		`<circle cx="50" cy="50" r="20"><animate attributeName="href" to="https://evil.example/c"/></circle>` +
		`<rect x="1" y="1" width="10" height="10" srcdoc="<b>x</b>"/></svg></body></html>`
	artTricky := ExtractAndSanitize(tricky)
	if !artTricky.HasSVG || !artTricky.ExternalStripped {
		t.Fatalf("expected sanitized SVG with ExternalStripped=true, got %+v", artTricky)
	}
	if strings.Contains(strings.ToLower(artTricky.HTML), "evil.example") || strings.Contains(strings.ToLower(artTricky.HTML), "srcdoc") {
		t.Fatalf("tricky external URL or srcdoc leaked: %s", artTricky.HTML)
	}
	// CSP meta MUST appear after the real <head>, NOT inside <!-- <head> -->!
	commentIdx := strings.Index(artTricky.HTML, "<!-- <head> -->")
	cspIdx := strings.Index(artTricky.HTML, `http-equiv="Content-Security-Policy"`)
	if cspIdx < 0 || (commentIdx >= 0 && cspIdx < commentIdx+len("<!-- <head> -->")) {
		t.Fatalf("CSP meta was injected inside HTML comment! html=%s", artTricky.HTML)
	}

	// Truncated HTML (missing </html> and truncated inside trailing <script>) preserves <style> animation!
	trunc := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head><body>` +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><circle cx="50" cy="50" r="20"/><rect x="10" y="10" width="20" height="20"/></svg>` +
		`<script>const x = 1; // truncated`
	artTrunc := ExtractAndSanitize(trunc)
	if !artTrunc.HasSVG || !artTrunc.HasAnimation || !strings.Contains(artTrunc.HTML, "@keyframes spin") {
		t.Fatalf("truncated HTML must preserve <style> animations, got %+v", artTrunc)
	}
	if strings.Contains(artTrunc.HTML, "// truncated") {
		t.Fatalf("dangling unclosed <script> fragment should be stripped: %s", artTrunc.HTML)
	}

	// Truncated inside <svg> with >= 8 draw elements salvages cleanly by closing </svg></body></html>.
	truncSVG := `<!DOCTYPE html><html><body><svg viewBox="0 0 800 500">` +
		`<rect x="0" y="0" width="800" height="500" fill="#bae6fd"/>` +
		`<circle cx="200" cy="360" r="50"/><circle cx="520" cy="360" r="50"/>` +
		`<path d="M200 360 L360 250 L520 360 Z"/><ellipse cx="360" cy="210" rx="45" ry="28"/>` +
		`<line x1="200" y1="360" x2="200" y2="310"/><line x1="520" y1="360" x2="520" y2="310"/>` +
		`<rect x="460" y="210" width="60" height="30"/><text x="490" y="230">2247</text><path d="M10 10`
	artTruncSVG := ExtractAndSanitize(truncSVG)
	if !artTruncSVG.HasSVG || artTruncSVG.ElementCount < 8 || !strings.Contains(artTruncSVG.HTML, "</svg>") {
		t.Fatalf("truncated <svg> with >=8 draw elements should salvage cleanly, got %+v", artTruncSVG)
	}
}

func TestVerifyKLineBindingModes(t *testing.T) {
	ok := VerifyKLineBinding(samplePelicanHTML, "2247", "2247", "")
	if !ok.Found || ok.Placement != "integrated" || ok.Status != "integrated" {
		t.Fatalf("expected integrated binding, got %+v", ok)
	}

	// Caption-only outside SVG.
	outerOnly := strings.Replace(samplePelicanHTML, "2247", "BIKE", 1)
	outerOnly = strings.Replace(outerOnly, "</svg>", "</svg><p>K线总和: 2247</p>", 1)
	capOnly := VerifyKLineBinding(outerOnly, "2247", "2247", "")
	if !capOnly.Found || capOnly.Placement != "caption_only" || capOnly.Status != "caption_only" {
		t.Fatalf("expected caption_only, got %+v", capOnly)
	}

	// Missing altogether (pre-canned static pelican replay).
	missingHTML := strings.Replace(samplePelicanHTML, "2247", "0001", 1)
	miss := VerifyKLineBinding(missingHTML, "2247", "2247", "")
	if miss.Found || miss.Status != "missing" {
		t.Fatalf("expected missing, got %+v", miss)
	}

	// Cross-turn drift: Turn 1 got 2100 wrong, Turn 2 wrote ground-truth 2247.
	drift := VerifyKLineBinding(samplePelicanHTML, "2247", "2100", "")
	if !drift.Found || drift.Status != "corrected" {
		t.Fatalf("expected corrected drift status, got %+v", drift)
	}

	// Honest continuity: Turn 1 got 2100 wrong, Turn 2 carried 2100.
	carriedHTML := strings.Replace(samplePelicanHTML, "2247", "2100", 1)
	carried := VerifyKLineBinding(carriedHTML, "2247", "2100", "")
	if !carried.Found || carried.Status != "integrated_model_sum" {
		t.Fatalf("expected integrated_model_sum, got %+v", carried)
	}

	// Split digits across <tspan> elements inside a single <text> element.
	tspanHTML := strings.Replace(samplePelicanHTML, ">2247<", "><tspan>22</tspan><tspan>47</tspan><", 1)
	tspanRes := VerifyKLineBinding(tspanHTML, "2247", "2247", "")
	if !tspanRes.Found || tspanRes.Placement != "integrated" || tspanRes.Status != "integrated" {
		t.Fatalf("expected <tspan>-split digits to match integrated, got %+v", tspanRes)
	}

	// Thousands-comma formatting (e.g. "2,247") inside license plate.
	commaHTML := strings.Replace(samplePelicanHTML, ">2247<", ">NO. 2,247<", 1)
	commaRes := VerifyKLineBinding(commaHTML, "2247", "2247", "")
	if !commaRes.Found || commaRes.Placement != "integrated" || commaRes.Status != "integrated" {
		t.Fatalf("expected comma-formatted plate number to match integrated, got %+v", commaRes)
	}

	// Short inline plate text "K线 2247" stays integrated, whereas "K线总和: 2247" is caption_only.
	plateKL := strings.Replace(samplePelicanHTML, ">2247<", ">K线 2247<", 1)
	plateKLRes := VerifyKLineBinding(plateKL, "2247", "2247", "")
	if !plateKLRes.Found || plateKLRes.Placement != "integrated" {
		t.Fatalf("short plate label 'K线 2247' should stay integrated, got %+v", plateKLRes)
	}
	captionKL := strings.Replace(samplePelicanHTML, ">2247<", ">K线收盘价总和: 2247<", 1)
	captionKLRes := VerifyKLineBinding(captionKL, "2247", "2247", "")
	if !captionKLRes.Found || captionKLRes.Placement != "caption_only" {
		t.Fatalf("explanatory label 'K线收盘价总和: 2247' should be caption_only, got %+v", captionKLRes)
	}
}

func TestFeaturesSimilarityAndCloneDetection(t *testing.T) {
	art1 := ExtractAndSanitize(samplePelicanHTML)
	// Same template with only the K-line number swapped + minified whitespace + comments -> pure-code Winnowing near 100%.
	mutClone := "<!-- comment -->\n" + strings.Join(strings.Fields(strings.Replace(samplePelicanHTML, "2247", "3019", 1)), " ")
	artClone := ExtractAndSanitize(mutClone)
	// Different code sharing the SAME visual palette colors (#38bdf8, #fef3c7, #ef4444, #f97316, #1e293b) -> MUST score low (pure code, NOT image/color!).
	samePaletteDiffCode := `<!DOCTYPE html><html><head><style>.stage{display:flex;background:#38bdf8}</style></head><body>` +
		`<div class="stage"><svg viewBox="0 0 900 600" xmlns="http://www.w3.org/2000/svg">` +
		`<polygon points="10,20 300,40 280,220" fill="#fef3c7" stroke="#1e293b"/>` +
		`<polyline points="40,400 180,350 390,410 600,340" stroke="#ef4444" fill="none"/>` +
		`<line x1="50" y1="50" x2="750" y2="50" stroke="#f97316"/>` +
		`<g data-part="rider"><rect x="120" y="120" width="90" height="45" fill="#1e293b"/><text x="165" y="148" fill="#fef3c7">9182</text></g>` +
		`<script>const tick=(t)=>{requestAnimationFrame(tick)};tick(0);</script></svg></div></body></html>`
	artOther := ExtractAndSanitize(samePaletteDiffCode)

	f1 := ExtractFeatures(art1.HTML)
	fClone := ExtractFeatures(artClone.HTML)
	fOther := ExtractFeatures(artOther.HTML)

	if f1.Version != FeaturesVersion || len(f1.Winnow) == 0 {
		t.Fatalf("expected v%d features with Winnow hashes, got %+v", FeaturesVersion, f1)
	}
	simClone, skelClone := Similarity(f1, fClone)
	if simClone < 98.0 || skelClone < 98.0 {
		t.Fatalf("expected near-100%% pure-code clone similarity, got code=%.1f skel=%.1f", simClone, skelClone)
	}
	simOther, skelOther := Similarity(f1, fOther)
	if simOther > 20.0 || skelOther >= 50.0 {
		t.Fatalf("independently written code (even sharing palette colors) must have low pure-code similarity: code=%.1f skel=%.1f", simOther, skelOther)
	}
	if len(f1.Palette) == 0 {
		t.Fatalf("expected extracted display palette colors")
	}
}

func TestEvaluateJEVAndStaticReplayEscalation(t *testing.T) {
	art := ExtractAndSanitize(strings.Replace(samplePelicanHTML, "2247", "9999", 1))
	binding := VerifyKLineBinding(art.HTML, "2247", "2247", "")

	// Slow model missing K-line binding -> warn flag only, NOT hard confirmed static replay.
	flagsWarn := EvaluateJEV(art, binding, 9500, 1200, 1200, true, true, 40.0, "")
	if len(flagsWarn) != 1 || flagsWarn[0].Code != "missing_kline_binding" {
		t.Fatalf("unexpected warn flags: %+v", flagsWarn)
	}
	if IsConfirmedStaticReplay(flagsWarn, 9500) {
		t.Fatalf("slow missing binding alone must not escalate to confirmed static replay")
	}

	// Honest SSE proxy reporting input_tokens=1800, output_tokens=0 (dropped message_delta.usage) -> NO zero_token_output FP!
	flagsDroppedDelta := EvaluateJEV(art, binding, 6500, 1800, 0, true, true, 40.0, "")
	for _, f := range flagsDroppedDelta {
		if f.Code == "zero_token_output" {
			t.Fatalf("non-zero input_tokens with dropped output_tokens must not fire zero_token_output: %+v", flagsDroppedDelta)
		}
	}
	if IsConfirmedStaticReplay(flagsDroppedDelta, 6500) {
		t.Fatalf("dropped streaming output_tokens with non-zero input must not trigger hard static replay")
	}

	// Fast hardware (550ms, 300..800ms) + missing binding WITHOUT clone -> warn only, NO hard anti-cheat FP!
	flagsFastHW := EvaluateJEV(art, binding, 550, 200, 500, true, true, 40.0, "")
	if IsConfirmedStaticReplay(flagsFastHW, 550) {
		t.Fatalf("550ms fast hardware without clone must not trigger hard anti-cheat: %+v", flagsFastHW)
	}

	// Fast (550ms) + >=96% skeleton clone -> confirmed static replay!
	flagsFastClone := EvaluateJEV(art, binding, 550, 200, 500, true, true, 98.5, "deadbeef")
	if !IsConfirmedStaticReplay(flagsFastClone, 550) {
		t.Fatalf("550ms + template_clone must escalate to confirmed static replay: %+v", flagsFastClone)
	}

	// Ultra-fast <300ms + missing K-line binding -> confirmed static replay!
	flagsUltraFast := EvaluateJEV(art, binding, 180, 200, 500, true, true, 40.0, "")
	if !IsConfirmedStaticReplay(flagsUltraFast, 180) {
		t.Fatalf("sub-300ms + missing binding must escalate to confirmed static replay: %+v", flagsUltraFast)
	}

	// Zero input + zero output + missing K-line binding -> confirmed static replay!
	flagsZeroBoth := EvaluateJEV(art, binding, 5200, 0, 0, true, true, 40.0, "")
	if !IsConfirmedStaticReplay(flagsZeroBoth, 5200) {
		t.Fatalf("input=0 & output=0 + missing binding must escalate to confirmed static replay: %+v", flagsZeroBoth)
	}
}
