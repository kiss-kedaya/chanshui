package pelican

import (
	"math/rand"
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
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
	p1, code1, elems1 := BuildPromptWithSpec(PromptOptions{BindKLine: true, Rand: rand.New(rand.NewSource(11))})
	if code1 != "" || !strings.Contains(p1, "上一轮 K 线识图") || !strings.Contains(p1, "鹈鹕骑自行车") || !strings.Contains(p1, "完整输出至</html>") {
		t.Fatalf("unexpected bound prompt: code=%q prompt=%s", code1, p1)
	}
	if len(elems1) != 5 {
		t.Fatalf("expected 5 randomized scene elements, got %+v", elems1)
	}
	for _, el := range elems1 {
		if el.Category == "" || el.Label == "" || !strings.Contains(p1, el.Label) {
			t.Fatalf("prompt missing scene element %+v: %s", el, p1)
		}
	}

	p2, code2, elems2 := BuildPromptWithSpec(PromptOptions{BindKLine: false, Rand: rand.New(rand.NewSource(7))})
	if len(code2) != 4 || !strings.Contains(p2, code2) {
		t.Fatalf("unexpected standalone prompt: code=%q prompt=%s", code2, p2)
	}
	if len(elems2) != 5 {
		t.Fatalf("expected 5 randomized scene elements in standalone prompt, got %+v", elems2)
	}
	for _, el := range elems2 {
		if !strings.Contains(p2, el.Label) {
			t.Fatalf("standalone prompt missing scene element %+v: %s", el, p2)
		}
	}

	// Different seeds must produce distinct element combinations.
	sameAll := true
	for i := range elems1 {
		if elems1[i].Label != elems2[i].Label {
			sameAll = false
			break
		}
	}
	if sameAll {
		t.Fatalf("different seeds produced identical scene elements: %+v vs %+v", elems1, elems2)
	}

	// Wrapper BuildPrompt stays backward-compatible.
	pWrap, codeWrap := BuildPrompt(PromptOptions{BindKLine: false, Rand: rand.New(rand.NewSource(7))})
	if pWrap != p2 || codeWrap != code2 {
		t.Fatalf("BuildPrompt wrapper mismatch: got (%q, %q), want (%q, %q)", pWrap, codeWrap, p2, code2)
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

	// Adversarial comment-masked <head>, unquoted URLs, SVG self-closing ext script, and <animate> external URL.
	tricky := `<!DOCTYPE html><html><!-- <head> --><head><title>x</title></head><body>` +
		`<script src="https://evil.example/a.js"></script><a href=https://evil.example/b>x</a>` +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">` +
		`<script href="https://evil.example/svg.js"/>` +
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
	trunc := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}} circle{animation:spin 2s linear infinite}</style></head><body>` +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><circle cx="50" cy="50" r="20"/><rect x="10" y="10" width="20" height="20"/></svg>` +
		`<script>const x = 1; // truncated`
	artTrunc := ExtractAndSanitize(trunc)
	if !artTrunc.HasSVG || !artTrunc.HasAnimation || !artTrunc.Repaired || !strings.Contains(artTrunc.HTML, "@keyframes spin") {
		t.Fatalf("truncated HTML must preserve <style> animations and be marked Repaired, got %+v", artTrunc)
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
	if !artTruncSVG.HasSVG || artTruncSVG.ElementCount < 8 || !strings.Contains(artTruncSVG.HTML, "</svg>") || !artTruncSVG.Repaired {
		t.Fatalf("truncated <svg> with >=8 draw elements should salvage cleanly and be marked Repaired, got %+v", artTruncSVG)
	}

	// A complete document is never marked Repaired.
	if full := ExtractAndSanitize(samplePelicanHTML); full.Repaired || full.Truncated {
		t.Fatalf("complete document must not be Repaired/Truncated: %+v", full)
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

	// Genuine slow (>=5000ms) live run that integrated the fresh K-line sum with
	// 98.5% skeleton similarity (same-model deterministic convergence) -> NO template_clone, NO static replay!
	artIntegrated := ExtractAndSanitize(samplePelicanHTML)
	bindingIntegrated := VerifyKLineBinding(artIntegrated.HTML, "2247", "2247", "")
	if !bindingIntegrated.Found || bindingIntegrated.Placement != "integrated" {
		t.Fatalf("precondition failed: expected integrated binding, got %+v", bindingIntegrated)
	}
	flagsSlowHonest := EvaluateJEV(artIntegrated, bindingIntegrated, 88000, 2200, 3400, true, true, 98.5, "deadbeef")
	for _, f := range flagsSlowHonest {
		if f.Code == "template_clone" {
			t.Fatalf("genuine slow integrated artwork with 98.5%% similarity must not emit template_clone: %+v", flagsSlowHonest)
		}
	}
	if IsConfirmedStaticReplay(flagsSlowHonest, 88000) {
		t.Fatalf("genuine slow integrated artwork must not trigger confirmed static replay: %+v", flagsSlowHonest)
	}

	// Fast (550ms) integrated clone -> STILL emits template_clone and escalates to confirmed static replay!
	flagsFastIntegratedClone := EvaluateJEV(artIntegrated, bindingIntegrated, 550, 200, 500, true, true, 98.5, "deadbeef")
	foundFastClone := false
	for _, f := range flagsFastIntegratedClone {
		if f.Code == "template_clone" {
			foundFastClone = true
		}
	}
	if !foundFastClone || !IsConfirmedStaticReplay(flagsFastIntegratedClone, 550) {
		t.Fatalf("550ms integrated 98.5%% clone must still fire template_clone + static replay: %+v", flagsFastIntegratedClone)
	}

	// Slow zero-token integrated clone -> STILL emits template_clone + zero_token_output + confirmed static replay!
	flagsZeroIntegratedClone := EvaluateJEV(artIntegrated, bindingIntegrated, 9000, 0, 0, true, true, 98.5, "deadbeef")
	if !IsConfirmedStaticReplay(flagsZeroIntegratedClone, 9000) {
		t.Fatalf("zero-token integrated 98.5%% clone must still trigger confirmed static replay: %+v", flagsZeroIntegratedClone)
	}

	// Slow missing-binding clone -> STILL emits template_clone (warn), but NOT confirmed static replay!
	flagsSlowMissingClone := EvaluateJEV(art, binding, 15000, 1200, 1200, true, true, 98.5, "deadbeef")
	foundMissingClone := false
	for _, f := range flagsSlowMissingClone {
		if f.Code == "template_clone" {
			foundMissingClone = true
		}
	}
	if !foundMissingClone || IsConfirmedStaticReplay(flagsSlowMissingClone, 15000) {
		t.Fatalf("slow missing-binding 98.5%% clone should warn template_clone without confirmed static replay: %+v", flagsSlowMissingClone)
	}
}

func TestEvaluateJEVTruncatedStreamZeroTokenNoStaticReplayFP(t *testing.T) {
	// Reproduces #96460: slow mid-stream truncated SVG (missing closing </svg>
	// before bike plate <text> was drawn) where the aborted SSE stream reported
	// input=0, output=0. Must NOT emit zero_token_output, missing_kline_binding,
	// or escalate to confirmed static replay.
	cutHTML := `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head><body><svg viewBox="0 0 960 640" xmlns="http://www.w3.org/2000/svg"><desc>车篮铭牌写着2046</desc><g id="bg"><rect width="960" height="640" fill="#10182e"/><circle cx="100" cy="100" r="20"/><circle cx="200" cy="100" r="20"/><circle cx="300" cy="100" r="20"/><circle cx="400" cy="100" r="20"/><circle cx="500" cy="100" r="20"/><path d="M10 10 L90 90"/><path d="M20 20 L80 80"/><path d="M30 30 L70 70"/>` + strings.Repeat(`<rect x="1" y="1" width="2" height="2"/>`, 40)
	truncArt := ExtractAndSanitize(cutHTML)
	if !truncArt.HasSVG || !truncArt.Repaired || truncArt.HTMLBytes < 1500 {
		t.Fatalf("expected repaired truncated SVG >=1500 bytes, got %+v", truncArt)
	}
	binding := VerifyKLineBinding(truncArt.HTML, "2046", "2046", "")
	if binding.Found {
		t.Fatalf("precondition: expected missing visible K-line binding on cut SVG, got %+v", binding)
	}

	flagsSlowCut := EvaluateJEV(truncArt, binding, 506794, 0, 0, true, true, 40.0, "")
	if len(flagsSlowCut) != 0 {
		t.Fatalf("slow truncated stream with 0/0 usage must not emit JEV replay flags, got %+v", flagsSlowCut)
	}
	if IsConfirmedStaticReplay(flagsSlowCut, 506794) {
		t.Fatalf("slow truncated stream must not escalate to confirmed static replay")
	}

	// Token-limit truncated (Truncated=true, Repaired=false) with 0/0 usage also 0 FP.
	completeMissing := ExtractAndSanitize(strings.Replace(samplePelicanHTML, "2247", "9999", 1))
	completeMissing.Truncated = true
	bindMissing := VerifyKLineBinding(completeMissing.HTML, "2247", "2247", "")
	flagsMaxTokCut := EvaluateJEV(completeMissing, bindMissing, 149000, 0, 0, true, true, 40.0, "")
	if len(flagsMaxTokCut) != 0 || IsConfirmedStaticReplay(flagsMaxTokCut, 149000) {
		t.Fatalf("max_tokens truncated stream with 0/0 usage must not emit replay flags: %+v", flagsMaxTokCut)
	}

	// Positive catch 1: ultra-fast (<300ms) truncated garbage with missing binding STILL escalates.
	flagsUltraFastCut := EvaluateJEV(truncArt, binding, 180, 0, 0, true, true, 40.0, "")
	if !IsConfirmedStaticReplay(flagsUltraFastCut, 180) {
		t.Fatalf("sub-300ms truncated missing-binding reply must still escalate to confirmed static replay: %+v", flagsUltraFastCut)
	}

	// Positive catch 2: fast (<800ms) truncated clone STILL escalates.
	flagsFastCloneCut := EvaluateJEV(truncArt, binding, 550, 200, 500, true, true, 98.5, "deadbeef")
	if !IsConfirmedStaticReplay(flagsFastCloneCut, 550) {
		t.Fatalf("sub-800ms truncated 98.5%% clone must still escalate to confirmed static replay: %+v", flagsFastCloneCut)
	}
}

func wrapAnimDoc(style, body, script string) string {
	return `<!DOCTYPE html><html><head><style>` + style + `</style></head><body>` +
		`<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg">` + body + `</svg>` +
		`<script>` + script + `</script></body></html>`
}

func TestDetectAnimationRealParse(t *testing.T) {
	const kf = `@keyframes spin{from{transform:rotate(0)}to{transform:rotate(360deg)}}`
	const shapes = `<circle id="w" class="wheel" cx="50" cy="50" r="20"/><rect x="1" y="1" width="9" height="9"/>`
	cases := []struct {
		name string
		doc  string
		want bool
	}{
		{"keyframes referenced", wrapAnimDoc(kf+` .wheel{animation:spin 2s linear infinite}`, shapes, ""), true},
		{"webkit prefixed", wrapAnimDoc(kf+` .wheel{-webkit-animation:spin 2s infinite}`, shapes, ""), true},
		{"animation-name list", wrapAnimDoc(kf+` .wheel{animation-name:none, spin;animation-duration:2s}`, shapes, ""), true},
		{"inline style ref", wrapAnimDoc(kf, `<circle style="animation: spin 1s infinite" cx="5" cy="5" r="2"/>`+shapes, ""), true},
		{"keyframes only", wrapAnimDoc(kf, shapes, ""), false},
		{"animation none", wrapAnimDoc(kf+` .wheel{animation:none}`, shapes, ""), false},
		{"animation-name none", wrapAnimDoc(kf+` .wheel{animation-name:none !important}`, shapes, ""), false},
		{"inline animation none", wrapAnimDoc(kf, `<circle style="animation:none" cx="5" cy="5" r="2"/>`+shapes, ""), false},
		{"rule in css comment", wrapAnimDoc(kf+` /* .wheel{animation:spin 2s infinite} */`, shapes, ""), false},
		{"style in html comment", `<!DOCTYPE html><html><head><!-- <style>` + kf + `.wheel{animation:spin 2s}</style> --></head><body><svg viewBox="0 0 9 9">` + shapes + `</svg></body></html>`, false},
		{"unrelated animation name", wrapAnimDoc(kf+` .wheel{animation:wobble 2s infinite}`, shapes, ""), false},
		{"text mentioning animation", wrapAnimDoc(kf, shapes+`<text x="1" y="9">animation: spin 2s</text>`, ""), false},
		{"smil animateTransform", wrapAnimDoc("", `<g><animateTransform attributeName="transform" type="rotate" from="0 50 50" to="360 50 50" dur="1s" repeatCount="indefinite"/></g>`+shapes, ""), true},
		{"smil set", wrapAnimDoc("", shapes+`<set attributeName="fill" to="red" begin="1s"/>`, ""), true},
		{"smil in comment", wrapAnimDoc("", shapes+`<!-- <animate attributeName="r" values="1;5" dur="1s"/> -->`, ""), false},
		{"raf named loop mutates", wrapAnimDoc("", shapes, `const w=document.getElementById('w');let a=0;function loop(t){a+=2;w.setAttribute('transform','rotate('+a+' 50 50)');requestAnimationFrame(loop);}requestAnimationFrame(loop);`), true},
		{"raf via helper chain", wrapAnimDoc("", shapes, `const w=document.getElementById('w');function draw(a){w.style.transform='rotate('+a+'deg)';}function update(t){draw(t/10);}const tick=(t)=>{update(t);requestAnimationFrame(tick);};requestAnimationFrame(tick);`), true},
		{"setInterval arrow mutates", wrapAnimDoc("", shapes, `let i=0;setInterval(() => { document.querySelector('.wheel').setAttribute('r', 20 + (i++ % 3)); }, 50);`), true},
		{"setTimeout inline function", wrapAnimDoc("", shapes, `setTimeout(function step(){ document.getElementById('w').classList.toggle('on'); setTimeout(step, 100); }, 100);`), true},
		{"raf without dom mutation", wrapAnimDoc("", shapes, `let n=0;function loop(){n++;console.log(n);requestAnimationFrame(loop);}requestAnimationFrame(loop);`), false},
		{"timer commented out", wrapAnimDoc("", shapes, "document.getElementById('w').setAttribute('r','10');\n// requestAnimationFrame(loop);\n/* setInterval(()=>w.setAttribute('r',1),9) */"), false},
		{"waapi", wrapAnimDoc("", shapes, `document.getElementById('w').animate([{transform:'rotate(0)'},{transform:'rotate(360deg)'}],{duration:1000,iterations:Infinity});`), true},
		{"js style animation write", wrapAnimDoc(kf, shapes, `document.getElementById('w').style.animation = 'spin 2s linear infinite';`), true},
	}
	for _, tc := range cases {
		if got := DetectAnimation(tc.doc); got != tc.want {
			t.Errorf("%s: DetectAnimation=%v want %v\n%s", tc.name, got, tc.want, tc.doc)
		}
	}
	if !DetectAnimation(samplePelicanHTML) {
		t.Fatalf("sample pelican with referenced @keyframes must be animated")
	}
	if art := ExtractAndSanitize(wrapAnimDoc(kf+` .wheel{animation:none}`, shapes, "")); art.HasAnimation {
		t.Fatalf("ExtractAndSanitize must use DetectAnimation (animation:none is not animated): %+v", art)
	}
}

func TestLooksTruncatedStructural(t *testing.T) {
	if LooksTruncated(samplePelicanHTML) || LooksTruncated(ExtractAndSanitize(samplePelicanHTML).HTML) {
		t.Fatalf("complete sample must not look truncated")
	}
	cases := []struct {
		name string
		doc  string
		want bool
	}{
		{"unbalanced g", `<html><body><svg viewBox="0 0 9 9"><g id="bike"><g id="head"><circle r="3"/></g></svg></body></html>`, true},
		{"path without d, no script", `<svg viewBox="0 0 9 9"><g><path id="leg" stroke="#000"/><circle r="3"/></g></svg>`, true},
		{"empty id group, no script", `<svg viewBox="0 0 9 9"><g id="wheels"></g><circle r="3"/></svg>`, true},
		{"hooks with complete script", `<svg viewBox="0 0 9 9"><g id="wheels"></g><path id="leg"/></svg><script>document.getElementById('leg').setAttribute('d','M0 0L9 9')</script>`, false},
		{"self-closing g balanced", `<svg viewBox="0 0 9 9"><g/><g><path d="M0 0L1 1"/></g></svg>`, false},
		{"commented g ignored", `<svg viewBox="0 0 9 9"><!-- <g> --><g><path d="M0 0L1 1"/></g></svg>`, false},
		{"smil animate d on path", `<svg viewBox="0 0 9 9"><g><path stroke="#000" fill="none"><animate attributeName="d" dur="1.2s" repeatCount="indefinite" values="M0 0L9 9;M0 0L8 8"/></path></g></svg>`, false},
		{"smil animate d multiline values", "<svg viewBox=\"0 0 9 9\"><g><path fill=\"#e5b84d\">\n  <animate attributeName=\"d\" dur=\"1.3s\" values=\"\n    M-20,-10 Q8,37 36,68;\n    M-20,-10 Q-1,52 18,99\"/>\n</path></g></svg>", false},
		{"smil set d on path", `<svg viewBox="0 0 9 9"><g><path stroke="#000"><set attributeName="d" to="M0 0L9 9"/></path></g></svg>`, false},
		{"css keyframes d path", `<html><head><style>.leg-l{animation:legL 0.9s infinite}@keyframes legL{0%{d:path("M 0,0 L 9,9")}100%{d:path("M 0,0 L 5,8")}}</style></head><body><svg viewBox="0 0 9 9"><path class="leg-l" fill="none" stroke="#000"></path></svg></body></html>`, false},
		{"css direct rule d path", `<html><head><style>#leg{d:path('M 0 0 L 9 9')}</style></head><body><svg viewBox="0 0 9 9"><path id="leg" stroke="#000"/></svg></body></html>`, false},
		{"inline style d path", `<svg viewBox="0 0 9 9"><path style="d: path('M 0 0 L 9 9')" stroke="#000"/></svg>`, false},
		{"smil wrong attributeName still truncated", `<svg viewBox="0 0 9 9"><path stroke="#000"><animate attributeName="opacity" values="0;1"/></path></svg>`, true},
		{"smil empty values still truncated", `<svg viewBox="0 0 9 9"><path stroke="#000"><animate attributeName="d" values="   "/></path></svg>`, true},
		{"smil mid-tag cut still truncated", `<svg viewBox="0 0 9 9"><path stroke="#000"><animate attributeName="d" values="M0 0`, true},
		{"self-closing path before sibling animate still truncated", `<svg viewBox="0 0 9 9"><path id="sp0"/><animate attributeName="d" values="M0 0L9 9"/></svg>`, true},
		{"nested broken path wrapper still truncated", `<svg viewBox="0 0 9 9"><path stroke="#000"><path d="M0 0"><animate attributeName="d" values="M0 0;M1 1"/></path></path></svg>`, true},
		{"unrelated css keyframes d does not excuse bare path", `<html><head><style>.leg-l{animation:legL 1s infinite}@keyframes legL{0%{d:path("M 0 0 L 9 9")}}</style></head><body><svg viewBox="0 0 9 9"><path class="leg-l"/><path id="broken"/></svg></body></html>`, true},
		{"css clip-path does not excuse missing path d", `<html><head><style>.leg-l{clip-path:path("M 0 0 L 9 9")}</style></head><body><svg viewBox="0 0 9 9"><path class="leg-l"/></svg></body></html>`, true},
		{"unbalanced g with smil animate d still truncated", `<svg viewBox="0 0 9 9"><g><path stroke="#000"><animate attributeName="d" values="M0 0L9 9"/></path></svg>`, true},
	}
	for _, tc := range cases {
		if got := LooksTruncated(tc.doc); got != tc.want {
			t.Errorf("%s: LooksTruncated=%v want %v", tc.name, got, tc.want)
		}
	}
	if !HasDynamicPathD(`<svg viewBox="0 0 9 9"><path stroke="#000"><animate attributeName="d" values="M0 0L9 9"/></path></svg>`) {
		t.Fatalf("expected HasDynamicPathD=true for complete SMIL animate d")
	}
	if !HasDynamicPathD(`<html><head><style>.leg{animation:k 1s infinite}@keyframes k{0%{d:path("M0 0L9 9")}}</style></head><body><svg viewBox="0 0 9 9"><path class="leg"/></svg></body></html>`) {
		t.Fatalf("expected HasDynamicPathD=true for complete CSS d: path()")
	}
	if HasDynamicPathD(samplePelicanHTML) {
		t.Fatalf("expected HasDynamicPathD=false for static d sample")
	}
	if HasDynamicPathD(`<svg viewBox="0 0 9 9"><g><path stroke="#000"><animate attributeName="d" values="M0 0L9 9"/></path></svg>`) {
		t.Fatalf("expected HasDynamicPathD=false when document still has unbalanced <g>")
	}
	// Forensic shape: output cut inside <g id="head"> and auto-closed by the salvager.
	cut := `<!DOCTYPE html><html><head><style>.w{animation:spin 1s infinite}@keyframes spin{to{transform:rotate(1turn)}}</style></head><body><svg viewBox="0 0 800 500">` +
		`<rect width="800" height="500"/><g id="bike"><circle class="w" r="50"/><circle class="w" cx="300" r="50"/><path id="crank"/><path id="legL"/>` +
		`<line x1="0" y1="0" x2="1" y2="1"/><line x1="1" y1="1" x2="2" y2="2"/><rect width="9" height="9"/></g><g id="pelican"><g id="head"><circle r="5"/><path d="M1 `
	art := ExtractAndSanitize(cut)
	if !art.HasSVG || !art.Repaired || !LooksTruncated(art.HTML) {
		t.Fatalf("cut-inside-<g> output must be Repaired and LooksTruncated: %+v", art)
	}
}

func TestVerifyKLineBindingVisibleSVGTextOnly(t *testing.T) {
	plate := func(repl string) string {
		return strings.Replace(samplePelicanHTML, `<text x="528" y="250" text-anchor="middle" fill="#0f172a">2247</text>`, repl, 1)
	}
	withStyle := func(doc, css string) string {
		return strings.Replace(doc, "</style>", css+"</style>", 1)
	}
	cases := []struct {
		name      string
		doc       string
		found     bool
		placement string
	}{
		{"visible text", samplePelicanHTML, true, "integrated"},
		{"entity encoded digits", plate(`<text x="5" y="5">&#50;247</text>`), true, "integrated"},
		{"indented tspans", plate("<text x=\"5\" y=\"5\">\n  <tspan>22</tspan>\n  <tspan>47</tspan>\n</text>"), true, "integrated"},
		{"display none attr", plate(`<text x="5" y="5" display="none">2247</text>`), true, "caption_only"},
		{"opacity zero attr", plate(`<text x="5" y="5" opacity="0">2247</text>`), true, "caption_only"},
		{"style opacity zero", plate(`<text x="5" y="5" style="opacity: 0.0">2247</text>`), true, "caption_only"},
		{"hidden ancestor group", plate(`<g style="display:none"><text x="5" y="5">2247</text></g>`), true, "caption_only"},
		{"css class hidden", withStyle(plate(`<text class="ghost" x="5" y="5">2247</text>`), `.ghost{opacity:0}`), true, "caption_only"},
		{"transparent fill no stroke", plate(`<text x="5" y="5" fill="none">2247</text>`), true, "caption_only"},
		{"font-size zero", plate(`<text x="5" y="5" font-size="0">2247</text>`), true, "caption_only"},
		{"hidden tspan half", plate(`<text x="5" y="5"><tspan>22</tspan><tspan visibility="hidden">47</tspan></text>`), true, "caption_only"},
		{"smil fade-in plate", plate(`<text x="5" y="5" opacity="0">2247<animate attributeName="opacity" from="0" to="1" dur="1s" fill="freeze"/></text>`), true, "integrated"},
		{"css fade-in class", withStyle(plate(`<text class="fade" x="5" y="5">2247</text>`), `.fade{opacity:0;animation:spin 1s forwards}`), true, "integrated"},
		{"title only", plate(`<title>2247</title>`), false, "missing"},
		{"desc only", plate(`<desc>plate 2247</desc>`), false, "missing"},
		{"comment only", plate(`<!-- <text x="5" y="5">2247</text> -->`), false, "missing"},
		{"js textContent only", strings.Replace(plate(`<text id="plate" x="5" y="5"></text>`), "</body>", `<script>document.getElementById('plate').textContent = "2247";</script></body>`, 1), true, "caption_only"},
		{"css number not caption", withStyle(plate(`<text x="5" y="5">BIKE</text>`), `.x{width:2247px}`), false, "missing"},
	}
	for _, tc := range cases {
		got := VerifyKLineBinding(tc.doc, "2247", "2247", "")
		if got.Found != tc.found || got.Placement != tc.placement {
			t.Errorf("%s: got found=%v placement=%q status=%q, want found=%v placement=%q", tc.name, got.Found, got.Placement, got.Status, tc.found, tc.placement)
		}
	}

	// Dynamic-code mode: JS-only injection is caption_only, never dynamic_integrated.
	jsOnly := strings.Replace(plate(`<text id="plate" x="5" y="5"></text>`), "</body>", `<script>document.getElementById('plate').textContent='4829';</script></body>`, 1)
	dyn := VerifyKLineBinding(jsOnly, "", "", "4829")
	if !dyn.Found || dyn.Placement != "caption_only" || dyn.Status != "caption_only" {
		t.Fatalf("JS-only dynamic code must be caption_only, got %+v", dyn)
	}
	dynOK := VerifyKLineBinding(plate(`<text x="5" y="5">NO.4829</text>`), "", "", "4829")
	if dynOK.Status != "dynamic_integrated" {
		t.Fatalf("visible dynamic code must be dynamic_integrated, got %+v", dynOK)
	}
}

func assertStrictCSPDOM(t *testing.T, doc string) {
	t.Helper()
	root, err := xhtml.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("re-parse sanitized HTML failed: %v", err)
	}
	var head *xhtml.Node
	var cspNode *xhtml.Node
	seenCSP := false
	cspCount := 0
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "head":
				if head == nil {
					head = n
					if len(n.Attr) != 0 {
						t.Fatalf("<head> must have 0 attributes after sanitization, got %+v\nhtml=%s", n.Attr, doc)
					}
					fc := n.FirstChild
					if fc == nil || fc.Type != xhtml.ElementNode || !strings.EqualFold(fc.Data, "meta") {
						t.Fatalf("<head>.FirstChild must be CSP <meta>, got %+v\nhtml=%s", fc, doc)
					}
					var httpEquiv, content string
					for _, a := range fc.Attr {
						switch strings.ToLower(a.Key) {
						case "http-equiv":
							httpEquiv = a.Val
						case "content":
							content = a.Val
						}
					}
					if !strings.EqualFold(httpEquiv, "Content-Security-Policy") || content != StrictCSP {
						t.Fatalf("<head>.FirstChild CSP mismatch: http-equiv=%q content=%q\nhtml=%s", httpEquiv, content, doc)
					}
					cspNode = fc
				}
			case "meta":
				if n == cspNode {
					seenCSP = true
					cspCount++
				} else {
					for _, a := range n.Attr {
						if strings.EqualFold(a.Key, "http-equiv") || strings.EqualFold(a.Key, "scheme") {
							t.Fatalf("attacker meta http-equiv/scheme leaked: %+v\nhtml=%s", n.Attr, doc)
						}
					}
				}
			case "script":
				if !seenCSP {
					t.Fatalf("<script> appeared BEFORE strict CSP <meta> in DOM order!\nhtml=%s", doc)
				}
				for _, a := range n.Attr {
					k := strings.ToLower(a.Key)
					if k == "src" || k == "href" {
						t.Fatalf("external script attribute leaked: %+v\nhtml=%s", n.Attr, doc)
					}
					if k == "type" {
						v := strings.ToLower(strings.TrimSpace(a.Val))
						if v == "importmap" || v == "speculationrules" {
							t.Fatalf("blocked script type leaked: %+v\nhtml=%s", n.Attr, doc)
						}
					}
				}
			case "iframe", "fencedframe", "object", "embed", "applet", "base", "form", "link", "noscript", "math", "xmp", "plaintext", "frame", "frameset", "foreignobject", "template", "textarea", "audio", "video", "source", "track", "picture":
				t.Fatalf("blocked element <%s> leaked into sanitized DOM\nhtml=%s", tag, doc)
			case "style", "title", "desc":
				for tc := n.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type != xhtml.TextNode {
						t.Fatalf("<%s> must only contain text nodes, found child %+v\nhtml=%s", tag, tc, doc)
					}
				}
			}
			if tag == "script" {
				for tc := n.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type != xhtml.TextNode {
						t.Fatalf("<script> must only contain text nodes, found child %+v\nhtml=%s", tc, doc)
					}
				}
			}
			for _, a := range n.Attr {
				if strings.EqualFold(a.Key, "srcdoc") {
					t.Fatalf("srcdoc attribute leaked on <%s>\nhtml=%s", tag, doc)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if head == nil || cspCount != 1 {
		t.Fatalf("expected exactly 1 active strict CSP meta inside <head>, got head=%v cspCount=%d\nhtml=%s", head != nil, cspCount, doc)
	}
}

func TestExtractAndSanitizeAdversarialHTML5CSPBypass(t *testing.T) {
	const minimalSVG = `<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg"><circle cx="50" cy="50" r="30"/><rect x="10" y="10" width="20" height="20"/></svg>`

	cases := []struct {
		name            string
		raw             string
		forbidSubstring []string
		wantExtStripped bool
	}{
		{
			name: "live_probe_head_attr_double_quote_gt",
			raw:  `<!DOCTYPE html><html><head data-x=">"><script>fetch('/api/admin/feedback',{credentials:'include'});</script></head><body>` + minimalSVG + `</body></html>`,
			forbidSubstring: []string{
				`data-x=`,
			},
		},
		{
			name: "head_attr_single_quote_gt",
			raw:  `<!DOCTYPE html><html><head data-x='>'><script>fetch('/api/ping');</script></head><body>` + minimalSVG + `</body></html>`,
			forbidSubstring: []string{
				`data-x=`,
			},
		},
		{
			name: "html_attr_gt_without_head",
			raw:  `<!DOCTYPE html><html data-x=">"><body><script>fetch('/api/ping');</script>` + minimalSVG + `</body></html>`,
			forbidSubstring: []string{
				`data-x=`,
			},
		},
		{
			name: "script_before_head_fostered",
			raw:  `<!DOCTYPE html><html><script>fetch('/api/ping');</script><head></head><body>` + minimalSVG + `</body></html>`,
		},
		{
			name: "head_smuggled_inside_title_and_style",
			raw:  `<!DOCTYPE html><html><title><head></title><style>/* <head> */ @import "/api/ping"; .x{background:url("https://evil.example/bg.png")}</style><script>fetch('/api/ping');</script><body>` + minimalSVG + `</body></html>`,
			forbidSubstring: []string{
				`@import`,
				`evil.example`,
			},
			wantExtStripped: true,
		},
		{
			name: "quoted_gt_smuggling_dangerous_tags_and_loaders",
			raw: `<!DOCTYPE html><html><head>` +
				`<base data-x=">" href="https://evil.example/">` +
				`<meta data-x=">" http-equiv="refresh" content="0;url=https://evil.example">` +
				`<meta data-x=">" http-equiv="Content-Security-Policy" content="default-src *">` +
				`<link data-x=">" rel="stylesheet" href="/api/ping">` +
				`<script data-x=">" src="https://evil.example/pwn.js"></script>` +
				`<script type="importmap">{"imports":{"a":"https://evil.example/a.js"}}</script>` +
				`<script type="speculationrules">{"prefetch":[{"urls":["/api/ping"]}]}</script>` +
				`</head><body>` +
				`<iframe data-x=">" src="https://evil.example/frame"></iframe>` +
				`<img src="/api/ping">` +
				`<img src="https://evil.example/?x=www.w3.org/2000/svg">` +
				`<a href="java&#x09;script:alert(1)">x</a>` +
				`<noscript><iframe src="https://evil.example/ns"></iframe></noscript>` +
				`<math><mtext><style></style><iframe src="https://evil.example/m"></iframe></mtext></math>` +
				`<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink">` +
				`<script xlink:href="https://evil.example/svg.js"/>` +
				`<image xlink:href="/api/ping"/>` +
				`<foreignObject><iframe src="https://evil.example/fo"></iframe></foreignObject>` +
				`<circle cx="50" cy="50" r="30"/><rect x="10" y="10" width="20" height="20"/></svg></body></html>`,
			forbidSubstring: []string{
				`evil.example`,
				`javascript:`,
				`importmap`,
				`speculationrules`,
				`http-equiv="refresh"`,
				`/api/ping`,
			},
			wantExtStripped: true,
		},
		{
			name: "live_probe_svg_style_foreignobject_smuggling",
			raw: `<!DOCTYPE html><html><head></head><body><svg viewBox="0 0 100 100">` +
				`<style><foreignObject>` +
				`<iframe src="https://evil.example/i11036-iframe"></iframe>` +
				`<meta http-equiv="refresh" content="0;url=https://evil.example/i11036-meta"/>` +
				`<script src="https://evil.example/i11036.js"></script>` +
				`<form action="https://evil.example/i11036-form"><input name="x"/></form>` +
				`</foreignObject></style>` +
				`<circle cx="50" cy="50" r="30"/><rect x="10" y="10" width="20" height="20"/></svg></body></html>`,
			forbidSubstring: []string{
				`evil.example`,
				`foreignobject`,
				`<iframe`,
				`refresh`,
				`<form`,
				`i11036`,
			},
			wantExtStripped: true,
		},
		{
			name: "svg_script_title_desc_template_foreign_content_smuggling",
			raw: `<!DOCTYPE html><html><head></head><body>` +
				`<template><iframe src="https://evil.example/tpl"></iframe></template>` +
				`<textarea><iframe src="https://evil.example/ta"></iframe></textarea>` +
				`<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg" xmlns:bad="https://evil.example/ns" xml:base="https://evil.example/">` +
				`<script><foreignObject><iframe src="https://evil.example/sc-if"></iframe><meta http-equiv="refresh" content="0;url=https://evil.example/sc-meta"/></foreignObject></script>` +
				`<title>Safe Title<iframe src="https://evil.example/title-if"></iframe><meta http-equiv="refresh" content="0;url=https://evil.example/title-meta"/></title>` +
				`<desc>Safe Desc<form action="https://evil.example/desc-form"></form></desc>` +
				`<style><!-- </style><iframe src="https://evil.example/cmt"></iframe> --></style>` +
				`<set attributeName="href" to="/api/ping"/>` +
				`<circle cx="50" cy="50" r="30" fill="url(https://evil.example/g.svg#x)"/>` +
				`<rect x="10" y="10" width="20" height="20" filter="url(https://evil.example/f.svg#y)"/></svg></body></html>`,
			forbidSubstring: []string{
				`evil.example`,
				`foreignobject`,
				`<template`,
				`<textarea`,
				`<iframe`,
				`refresh`,
				`<form`,
				`/api/ping`,
				`xmlns:bad`,
			},
			wantExtStripped: true,
		},
		{
			name: "css_obfuscation_hex_escapes_comments_and_image_set",
			raw: `<!DOCTYPE html><html><head><style>` +
				`@import"https://evil.example/nospace.css";` +
				`@\69mport/*x*/"https://evil.example/hex.css";` +
				`.a{background:u\72l("https://evil.example/a)b.png");}` +
				`.b{background:image-set("https://evil.example/imgset.png" 1x);}` +
				`.c{background:-webkit-image-set(url("https://evil.example/wk.png") 1x);}` +
				`.d{behavior:url(https://evil.example/b.htc);-moz-binding:url(https://evil.example/x.xml);}` +
				`.e{content:"Kİ";}@IMPORT"https://evil.example/unicode-len.css";.f{background:URL("https://evil.example/unicode-len.png");}` +
				`</style></head><body>` + minimalSVG + `</body></html>`,
			forbidSubstring: []string{
				`evil.example`,
				`@import`,
				`image-set`,
				`behavior`,
				`-moz-binding`,
			},
			wantExtStripped: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			art := ExtractAndSanitize(tc.raw)
			if !art.HasSVG {
				t.Fatalf("expected valid SVG after sanitizing %s, got %+v", tc.name, art)
			}
			if tc.wantExtStripped && !art.ExternalStripped {
				t.Fatalf("expected ExternalStripped=true for %s", tc.name)
			}
			assertStrictCSPDOM(t, art.HTML)
			lower := strings.ToLower(art.HTML)
			for _, bad := range tc.forbidSubstring {
				if strings.Contains(lower, strings.ToLower(bad)) {
					t.Fatalf("%s leaked forbidden substring %q\nhtml=%s", tc.name, bad, art.HTML)
				}
			}
		})
	}

	t.Run("unclosed_html_body_self_closing_ext_script_fails_closed", func(t *testing.T) {
		raw := `<!DOCTYPE html><html><head></head><body><script src="https://evil.example/a.js"/>` + minimalSVG + `</body></html>`
		art := ExtractAndSanitize(raw)
		if art.HasSVG || !art.ExternalStripped || strings.Contains(strings.ToLower(art.HTML), "evil.example") {
			t.Fatalf("unclosed HTML <script src=.../> must strip script and fail closed without leaking URL, got %+v", art)
		}
	})

	t.Run("harden_legacy_corrupted_stored_html_recovers_csp", func(t *testing.T) {
		legacyCorrupted := `<!DOCTYPE html><html><head data-x="><meta http-equiv="Content-Security-Policy" content="` + StrictCSP + `">">` +
			`<script>fetch('/api/admin/feedback',{credentials:'include'});</script></head><body>` + minimalSVG + `</body></html>`
		hardened := HardenHTML(legacyCorrupted)
		if hardened == "" {
			t.Fatalf("HardenHTML returned empty string for legacy corrupted HTML")
		}
		assertStrictCSPDOM(t, hardened)
		if strings.Contains(hardened, "data-x=") {
			t.Fatalf("HardenHTML did not strip poisoned <head> attribute: %s", hardened)
		}
	})

	t.Run("honest_animated_svg_with_inline_script_and_fragments_preserved", func(t *testing.T) {
		honest := `<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8"><style>` +
			`.wheel{animation:spin 2s linear infinite;fill:url(#sky)} @keyframes spin{to{transform:rotate(360deg)}}` +
			`</style></head><body><svg viewBox="0 0 800 500" xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink">` +
			`<defs><linearGradient id="sky"><stop offset="0%" stop-color="#38bdf8"/></linearGradient><g id="spoke"><line x1="0" y1="0" x2="20" y2="20"/></g></defs>` +
			`<rect width="800" height="500" fill="url(#sky)"/>` +
			`<circle class="wheel" cx="260" cy="360" r="70"/><use xlink:href="#spoke"/>` +
			`<image href="data:image/png;base64,iVBORw0KGgo=" width="1" height="1"/>` +
			`<text x="500" y="250">2247</text></svg>` +
			`<script>let a=1,b=2;if(a<b && b>0){requestAnimationFrame(()=>{document.querySelector('.wheel').setAttribute('r','70')});}</script></body></html>`
		art := ExtractAndSanitize(honest)
		if !art.HasSVG || !art.HasAnimation || art.ExternalStripped || art.Repaired {
			t.Fatalf("honest SVG was degraded: %+v", art)
		}
		assertStrictCSPDOM(t, art.HTML)
		for _, want := range []string{`lang="zh"`, `viewBox="0 0 800 500"`, `url(#sky)`, `xlink:href="#spoke"`, `data:image/png;base64,`, `a<b && b>0`, `2247`} {
			if !strings.Contains(art.HTML, want) {
				t.Fatalf("honest SVG lost %q after sanitization:\n%s", want, art.HTML)
			}
		}
		if kb := VerifyKLineBinding(art.HTML, "2247", "2247", ""); kb.Status != "integrated" {
			t.Fatalf("honest K-line binding regressed: %+v", kb)
		}
	})

	t.Run("honest_svg_inline_style_title_desc_button_preserved", func(t *testing.T) {
		honest := `<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8"><title>Pelican Ride</title></head><body>` +
			`<svg viewBox="0 0 800 500" xmlns="http://www.w3.org/2000/svg">` +
			`<title>Pelican on Bike</title><desc>Looping animation</desc>` +
			`<style>/* wheel spin */ .bike > .wheel { animation: spin 2s linear infinite; fill: url(#sky); } @keyframes spin { to { transform: rotate(360deg); } }</style>` +
			`<defs><linearGradient id="sky"><stop offset="0%" stop-color="#38bdf8"/></linearGradient></defs>` +
			`<g class="bike"><circle class="wheel" cx="260" cy="360" r="70"/><rect x="490" y="230" width="76" height="30" fill="url(#sky)"/><text x="528" y="250">2247</text></g></svg>` +
			`<button type="button" id="toggle">Pause</button></body></html>`
		art := ExtractAndSanitize(honest)
		if !art.HasSVG || !art.HasAnimation || art.ExternalStripped || art.Repaired {
			t.Fatalf("honest SVG with inline <svg><style>, <title>, <desc>, <button> was degraded: %+v", art)
		}
		assertStrictCSPDOM(t, art.HTML)
		for _, want := range []string{"Pelican on Bike", "Looping animation", "url(#sky)", "<button", "@keyframes spin"} {
			if !strings.Contains(art.HTML, want) {
				t.Fatalf("honest SVG lost %q after sanitization:\n%s", want, art.HTML)
			}
		}
	})
}
