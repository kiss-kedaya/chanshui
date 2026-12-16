package polygen

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"math"
	"regexp"
	"strings"
	"testing"
)

func TestRandomPrimitivesAndBounds(t *testing.T) {
	// RandomHex
	if got := RandomHex(0); got != "" {
		t.Fatalf("RandomHex(0) = %q, want empty", got)
	}
	h := RandomHex(8)
	if len(h) != 16 {
		t.Fatalf("RandomHex(8) len = %d, want 16", len(h))
	}
	if _, err := hex.DecodeString(h); err != nil {
		t.Fatalf("RandomHex(8) invalid hex %q: %v", h, err)
	}

	// RandomFieldName
	fieldRe := regexp.MustCompile(`^[a-z]+_[a-z]+_[0-9a-f]{4}$`)
	seenFields := map[string]bool{}
	for i := 0; i < 32; i++ {
		f := RandomFieldName()
		if !fieldRe.MatchString(f) {
			t.Fatalf("RandomFieldName() = %q, unexpected format", f)
		}
		if f == "foo_unknown_field" {
			t.Fatalf("RandomFieldName() returned legacy static field")
		}
		seenFields[f] = true
	}
	if len(seenFields) < 16 {
		t.Fatalf("RandomFieldName() low entropy: %d unique out of 32", len(seenFields))
	}

	// RandomBetaFlag
	betaRe := regexp.MustCompile(`^[a-z]+-[a-z]+-202[67]-(8[0-9]|9[0-9])-[0-9a-f]{4}$`)
	seenBetas := map[string]bool{}
	for i := 0; i < 32; i++ {
		bf := RandomBetaFlag()
		if !betaRe.MatchString(bf) {
			t.Fatalf("RandomBetaFlag() = %q, unexpected format", bf)
		}
		if bf == "invalid-beta-flag-9999" {
			t.Fatalf("RandomBetaFlag() returned legacy static flag")
		}
		seenBetas[bf] = true
	}
	if len(seenBetas) < 16 {
		t.Fatalf("RandomBetaFlag() low entropy: %d unique", len(seenBetas))
	}

	// RandomInvalidSig
	seenSigs := map[string]bool{}
	for i := 0; i < 32; i++ {
		sig := RandomInvalidSig()
		if strings.HasPrefix(sig, "inv_sig_") {
			t.Fatalf("RandomInvalidSig() leaked legacy prefix: %q", sig)
		}
		raw, err := base64.StdEncoding.DecodeString(sig)
		if err != nil {
			t.Fatalf("RandomInvalidSig() invalid base64 %q: %v", sig, err)
		}
		if len(raw) < 32 || len(raw) > 48 {
			t.Fatalf("RandomInvalidSig() raw len = %d, want [32,48]", len(raw))
		}
		seenSigs[sig] = true
	}
	if len(seenSigs) < 30 {
		t.Fatalf("RandomInvalidSig() low entropy: %d unique", len(seenSigs))
	}

	// RandomBadImageBase64
	magicHeaders := [][]byte{
		{0x89, 0x50, 0x4E, 0x47}, // PNG
		{0xFF, 0xD8},             // JPEG
		[]byte("GIF8"),           // GIF
		[]byte("RIFF"),           // WebP
		[]byte("BM"),             // BMP
		[]byte("<"),              // SVG
	}
	seenImgs := map[string]bool{}
	for i := 0; i < 32; i++ {
		b64 := RandomBadImageBase64()
		if b64 == "bm90LWEtdmFsaWQtcG5nLWltYWdl" {
			t.Fatalf("RandomBadImageBase64() returned legacy static string")
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) < 24 {
			t.Fatalf("RandomBadImageBase64() bad decode len=%d err=%v", len(raw), err)
		}
		for _, hdr := range magicHeaders {
			if bytes.HasPrefix(raw, hdr) {
				t.Fatalf("RandomBadImageBase64() accidentally matched magic header %x", hdr)
			}
		}
		seenImgs[b64] = true
	}
	if len(seenImgs) < 30 {
		t.Fatalf("RandomBadImageBase64() low entropy: %d unique", len(seenImgs))
	}

	// RandomInvalidTemp
	seenTemps := map[float64]bool{}
	for i := 0; i < 64; i++ {
		tmp := RandomInvalidTemp()
		if tmp < 1.3-1e-9 || tmp > 4.8+1e-9 {
			t.Fatalf("RandomInvalidTemp() = %v, want [1.3, 4.8]", tmp)
		}
		scaled := tmp * 10
		if math.Abs(scaled-math.Round(scaled)) > 1e-9 {
			t.Fatalf("RandomInvalidTemp() = %v, expected 1 decimal place", tmp)
		}
		seenTemps[tmp] = true
	}
	if len(seenTemps) < 10 {
		t.Fatalf("RandomInvalidTemp() low spread: %d distinct values", len(seenTemps))
	}

	// RandomInvalidEffort
	allowedEfforts := map[string]bool{
		"hyper": true, "extreme": true, "turbo": true,
		"overdrive": true, "ultimate": true, "maximum": true,
	}
	seenEfforts := map[string]bool{}
	for i := 0; i < 64; i++ {
		eff := RandomInvalidEffort()
		if !allowedEfforts[eff] {
			t.Fatalf("RandomInvalidEffort() = %q, not in allowed set", eff)
		}
		seenEfforts[eff] = true
	}
	if len(seenEfforts) < 4 {
		t.Fatalf("RandomInvalidEffort() low spread: %v", seenEfforts)
	}

	// RandomCapMaxTokens
	if got := RandomCapMaxTokens(100, 100); got != 100 {
		t.Fatalf("RandomCapMaxTokens(100,100) = %d", got)
	}
	seenCaps := map[int]bool{}
	for i := 0; i < 64; i++ {
		v := RandomCapMaxTokens(65537, 131072)
		if v < 65537 || v > 131072 {
			t.Fatalf("RandomCapMaxTokens out of range: %d", v)
		}
		seenCaps[v] = true
	}
	if len(seenCaps) < 30 {
		t.Fatalf("RandomCapMaxTokens low spread: %d", len(seenCaps))
	}

	// RandomToolID
	toolIDRe := regexp.MustCompile(`^toolu_01[0-9A-Za-z]{22}$`)
	seenIDs := map[string]bool{}
	for i := 0; i < 32; i++ {
		id := RandomToolID()
		if !toolIDRe.MatchString(id) {
			t.Fatalf("RandomToolID() = %q, want toolu_01 + 22 base62", id)
		}
		seenIDs[id] = true
	}
	if len(seenIDs) < 30 {
		t.Fatalf("RandomToolID() low entropy: %d", len(seenIDs))
	}

	// RandomMarker
	markerRe := regexp.MustCompile(`^(TAG|REF|CHK|ID)-[0-9a-f]{4}$`)
	seenMarkers := map[string]bool{}
	for i := 0; i < 32; i++ {
		m := RandomMarker()
		if !markerRe.MatchString(m) {
			t.Fatalf("RandomMarker() = %q, unexpected format", m)
		}
		seenMarkers[m] = true
	}
	if len(seenMarkers) < 20 {
		t.Fatalf("RandomMarker() low entropy: %d", len(seenMarkers))
	}
}

func TestTechDocAndCodeReviewPolymorphicNoBannedStrings(t *testing.T) {
	banned := []string{
		"stable agent brief",
		"cache prefix",
		"quick brown fox",
		"warehouse",
		"fixed cache warm-up",
		"1..355",
	}

	d1 := TechDoc(2000)
	d2 := TechDoc(2000)
	if len(d1) < 2000*4 {
		t.Fatalf("TechDoc(2000) len = %d, want >= %d", len(d1), 2000*4)
	}
	if d1 == d2 {
		t.Fatal("TechDoc(2000) produced identical output on consecutive calls")
	}
	lower1 := strings.ToLower(d1)
	for _, b := range banned {
		if strings.Contains(lower1, b) {
			t.Fatalf("TechDoc leaked banned string %q", b)
		}
	}

	if got := TechDoc(0); got != "" {
		t.Fatalf("TechDoc(0) = %q, want empty", got)
	}

	t1a, t2a, t3a := CodeReviewPrompt(1200)
	t1b, _, _ := CodeReviewPrompt(1200)
	if len(t1a) < 1200*3 || len(t2a) < 80 || len(t3a) < 100 {
		t.Fatalf("CodeReviewPrompt lengths too short: t1=%d t2=%d t3=%d", len(t1a), len(t2a), len(t3a))
	}
	if t1a == t1b {
		t.Fatal("CodeReviewPrompt produced identical turn 1 on consecutive calls")
	}
	lowerCR := strings.ToLower(t1a + "\n" + t2a + "\n" + t3a)
	for _, b := range banned {
		if strings.Contains(lowerCR, b) {
			t.Fatalf("CodeReviewPrompt leaked banned string %q", b)
		}
	}
}

func TestBusinessToolAndWebSearchPrompt(t *testing.T) {
	bannedPrefixes := []string{"check_val_", "verify_op_", "lookup_ref_", "compute_val_"}
	seenTools := map[string]bool{}
	for i := 0; i < 32; i++ {
		name, desc, argKey, argDesc := BusinessTool()
		if name == "" || desc == "" || argKey == "" || argDesc == "" {
			t.Fatalf("BusinessTool returned empty field: %q %q %q %q", name, desc, argKey, argDesc)
		}
		if desc == "Return diagnostic values without side effects." {
			t.Fatalf("BusinessTool returned banned description")
		}
		for _, p := range bannedPrefixes {
			if strings.HasPrefix(name, p) {
				t.Fatalf("BusinessTool returned banned prefix %q in %q", p, name)
			}
		}
		seenTools[name] = true
	}
	if len(seenTools) < 16 {
		t.Fatalf("BusinessTool low diversity: %d", len(seenTools))
	}

	seenWeb := map[string]bool{}
	for i := 0; i < 32; i++ {
		p := WebSearchPrompt("2026-12-16")
		if !strings.Contains(p, "2026-12-16") {
			t.Fatalf("WebSearchPrompt missing date: %q", p)
		}
		if strings.Contains(p, "github.com/golang/go/releases") {
			t.Fatalf("WebSearchPrompt still hardcoded golang/go/releases: %q", p)
		}
		seenWeb[p] = true
	}
	if len(seenWeb) < 12 {
		t.Fatalf("WebSearchPrompt low diversity: %d", len(seenWeb))
	}
}

func TestEstimateTokensUpper(t *testing.T) {
	if got := EstimateTokensUpper(""); got != 0 {
		t.Fatalf("EstimateTokensUpper(\"\") = %d, want 0", got)
	}
	// Pure ASCII: 28 chars -> ceil(28/2.8)=10 + 4 = 14
	if got := EstimateTokensUpper(strings.Repeat("a", 28)); got != 14 {
		t.Fatalf("EstimateTokensUpper(28 ASCII) = %d, want 14", got)
	}
	// Pure Chinese: 10 runes -> ceil(10*2.0)=20 + 4 = 24
	if got := EstimateTokensUpper("测试中文编码长度估算"); got != 24 {
		t.Fatalf("EstimateTokensUpper(10 CJK) = %d, want 24", got)
	}
	// Mixed: 5 ASCII + 3 CJK -> ceil(5/2.8)=2 + 6 + 4 = 12
	if got := EstimateTokensUpper("hello你好吗"); got != 12 {
		t.Fatalf("EstimateTokensUpper(mixed) = %d, want 12", got)
	}
}
