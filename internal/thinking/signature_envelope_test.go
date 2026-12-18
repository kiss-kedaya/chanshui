package thinking

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestStandardEnvelopeWithoutTimestamp(t *testing.T) {
	header := append(pbInt(1, 20), pbInt(3, 2)...)
	header = append(header, pbInt(7, 1)...)
	header = append(header, pbBytes(8, []byte("thinking"))...)
	cipher := make([]byte, 600)
	for i := range cipher {
		cipher[i] = byte(0x80 + i%64)
	}
	payload := pbBytes(1, header)
	payload = append(payload, pbBytes(2, make([]byte, 12))...)
	payload = append(payload, pbBytes(3, make([]byte, 12))...)
	payload = append(payload, pbBytes(4, make([]byte, 48))...)
	payload = append(payload, pbBytes(5, cipher)...)
	outer := append(pbInt(1, 4), pbBytes(2, payload)...)
	outer = append(outer, pbInt(3, 1)...)
	sig := base64.StdEncoding.EncodeToString(outer)

	a, class := signatureAnatomy(sig, time.Now())
	if !strings.HasPrefix(class, "标准信封") {
		t.Fatalf("class = %q", class)
	}
	if a.Version != 4 || a.Fields != 5 || a.CipherLen != 600 || a.HasTimestamp {
		t.Fatalf("anatomy = %+v", a)
	}
}

func TestOpaqueSignatureIsNotParseFailure(t *testing.T) {
	sig := base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0x02, 0xff, 0x7e, 0x55})
	if _, class := signatureAnatomy(sig, time.Now()); !strings.HasPrefix(class, "未识别格式") {
		t.Fatalf("class = %q", class)
	}
}

func buildLegacyNoTimestampSig(version int, keyVer uint64, model string) string {
	ch := []byte{}
	ch = append(ch, pbInt(1, keyVer)...)
	ch = append(ch, pbInt(3, 2)...)
	ch = append(ch, pbBytes(5, make([]byte, 64))...)
	ch = append(ch, pbBytes(6, []byte(model))...)
	ch = append(ch, pbInt(7, 0)...)
	ch = append(ch, pbBytes(8, []byte("thinking"))...)
	ch = append(ch, pbBytes(11, []byte("afc703df-16ec-49f1-821c-3f02a3b4c5d6"))...)
	container := pbBytes(1, ch)
	container = append(container, pbBytes(2, make([]byte, 12))...)
	container = append(container, pbBytes(3, make([]byte, 12))...)
	container = append(container, pbBytes(4, make([]byte, 48))...)
	container = append(container, pbBytes(5, make([]byte, 240))...)
	var outer []byte
	if version > 0 {
		outer = append(outer, pbInt(1, uint64(version))...)
	}
	outer = append(outer, pbBytes(2, container)...)
	outer = append(outer, pbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestLegacyEnvelopeWithoutTimestampIsAuthentic(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		ver    int
		keyVer uint64
		model  string
	}{
		{0, 15, "claude-opus-4-8"},
		{2, 16, "claude-opus-5"},
	} {
		sig := buildLegacyNoTimestampSig(tc.ver, tc.keyVer, tc.model)
		info := InspectSignature(sig, now)
		if info.Forged || !info.Authentic || info.HasTimestamp {
			t.Fatalf("v%d keyVer=%d pre-Aug-2026 envelope should be authentic without forgery: %+v", tc.ver, tc.keyVer, info)
		}
		if !strings.HasPrefix(info.Class, "标准信封") {
			t.Fatalf("v%d class = %q, want 标准信封...", tc.ver, info.Class)
		}
	}
}

func TestLegacyV0CompactEnvelopesWithoutF11AreAuthentic(t *testing.T) {
	now := time.Now()
	highEntropy := make([]byte, 320)
	for i := range highEntropy {
		highEntropy[i] = byte((i*73 + 19) & 0xff)
	}
	buildCompactV0 := func(keyVer uint64, model string, withRole bool, cipher []byte) string {
		ch := []byte{}
		ch = append(ch, pbInt(1, keyVer)...)
		ch = append(ch, pbInt(3, 2)...)
		ch = append(ch, pbBytes(5, make([]byte, 64))...)
		ch = append(ch, pbBytes(6, []byte(model))...)
		ch = append(ch, pbInt(7, 0)...)
		if withRole {
			ch = append(ch, pbBytes(8, []byte("thinking"))...)
		}
		container := pbBytes(1, ch)
		container = append(container, pbBytes(2, make([]byte, 12))...)
		container = append(container, pbBytes(3, make([]byte, 12))...)
		container = append(container, pbBytes(4, make([]byte, 48))...)
		container = append(container, pbBytes(5, cipher)...)
		outer := append(pbBytes(2, container), pbInt(3, 1)...)
		return base64.StdEncoding.EncodeToString(outer)
	}

	for _, tc := range []struct {
		name     string
		keyVer   uint64
		model    string
		withRole bool
	}{
		{"v0_k12_no_f8_no_f11", 12, "claude-opus-4-6", false},
		{"v0_k13_no_f8_no_f11", 13, "claude-sonnet-4-6", false},
		{"v0_k14_no_f11", 14, "claude-opus-4-6", true},
		{"v0_k15_no_f11", 15, "claude-opus-4-6", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sig := buildCompactV0(tc.keyVer, tc.model, tc.withRole, highEntropy)
			info := InspectSignature(sig, now)
			if info.Forged || !info.Authentic || info.HasTimestamp {
				t.Fatalf("%s must be authentic without forgery: %+v", tc.name, info)
			}
			if !strings.HasPrefix(info.Class, "标准信封") {
				t.Fatalf("%s class = %q, want 标准信封...", tc.name, info.Class)
			}
		})
	}

	// Negative guards: v0 #14 without role f8, v0 #16 without f11, or all-zero ciphertext must still be rejected as forged.
	for _, tc := range []struct {
		name string
		sig  string
	}{
		{"v0_k14_missing_role", buildCompactV0(14, "claude-opus-4-6", false, highEntropy)},
		{"v0_k16_missing_f11", buildCompactV0(16, "claude-opus-4-6", true, highEntropy)},
		{"v0_k14_all_zero_cipher", buildCompactV0(14, "claude-opus-4-6", true, make([]byte, 320))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := InspectSignature(tc.sig, now)
			if !info.Forged || info.Authentic {
				t.Fatalf("%s must remain rejected as forged: %+v", tc.name, info)
			}
		})
	}
}

func TestBedrockMidF1ThreeEnvelopeIsAuthentic(t *testing.T) {
	mid := pbInt(1, 3)
	for f := 2; f <= 6; f++ {
		mid = append(mid, pbBytes(f, make([]byte, 16))...)
	}
	mid = append(mid, pbBytes(7, make([]byte, 8668))...)
	outer := pbBytes(2, mid)
	sig := base64.StdEncoding.EncodeToString(outer)

	info := InspectSignature(sig, time.Now())
	if info.Forged || !info.Authentic || info.HasTimestamp {
		t.Fatalf("Bedrock mid.f1=3 envelope must be authentic and not forged: %+v", info)
	}
	if info.Infra != "infra_aws" || info.CipherLen != 8668 || !strings.Contains(info.Class, "Bedrock") {
		t.Fatalf("unexpected Bedrock info: %+v", info)
	}
}

func TestOpenRouterDotMetadataSuffixSupportedAndStrict(t *testing.T) {
	v4 := validV4Signature("thinking")
	meta := base64.RawURLEncoding.EncodeToString([]byte(`{"endpoint_slug":"anthropic/claude-opus-5-5"}`))
	openRouterSig := v4 + "." + meta

	info := InspectSignature(openRouterSig, time.Now())
	if info.Forged || !info.Authentic || !strings.HasPrefix(info.Class, "标准信封") {
		t.Fatalf("OpenRouter .endpoint_slug signature should inspect cleanly: %+v", info)
	}

	tampered := tamperSignature(openRouterSig)
	tPrefix, tSuffix, ok := strings.Cut(tampered, ".")
	if !ok || tSuffix != meta || tPrefix == v4 {
		t.Fatalf("tamperSignature must tamper protobuf prefix while preserving metadata suffix: got suffixMatch=%v prefixChanged=%v", tSuffix == meta, tPrefix != v4)
	}

	// Non-protobuf prefix with valid metadata suffix must still be rejected.
	badPrefix := base64.StdEncoding.EncodeToString([]byte{0x00, 0x00, 0xff}) + "." + meta
	if badInfo := InspectSignature(badPrefix, time.Now()); badInfo.Authentic {
		t.Fatalf("non-protobuf prefix with metadata suffix must not be authentic: %+v", badInfo)
	}

	// Arbitrary JSON without provider metadata keys must not be stripped.
	nonMeta := v4 + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"foo":"bar"}`))
	if nonMetaInfo := InspectSignature(nonMeta, time.Now()); nonMetaInfo.Authentic {
		t.Fatalf("non-metadata JSON suffix must not be accepted: %+v", nonMetaInfo)
	}

	// Multi-dot JWT-style tokens must not be accepted.
	if jwtInfo := InspectSignature(v4+"."+meta+".extra", time.Now()); jwtInfo.Authentic {
		t.Fatalf("multi-dot signature must not be accepted: %+v", jwtInfo)
	}
}

func TestV4WithTimestampStillForgedAndStaleF21StillNotFresh(t *testing.T) {
	now := time.Now()
	// Exact hybrid structure of real-world proxy forger (ab477389 / cf762e72): v4 + ch.f21.
	ch := []byte{}
	ch = append(ch, pbInt(1, 20)...)
	ch = append(ch, pbInt(3, 2)...)
	ch = append(ch, pbInt(7, 1)...)
	ch = append(ch, pbBytes(6, []byte("claude-opus-5-5"))...)
	ch = append(ch, pbBytes(8, []byte("thinking"))...)
	ch = append(ch, pbBytes(11, []byte("msg_011ChkjuAZHd4ssZdtKhNmSW"))...)
	ch = append(ch, pbInt(21, uint64(now.Unix()-2))...)
	mid := pbBytes(1, ch)
	mid = append(mid, pbBytes(2, make([]byte, 12))...)
	mid = append(mid, pbBytes(3, make([]byte, 12))...)
	mid = append(mid, pbBytes(4, make([]byte, 48))...)
	mid = append(mid, pbBytes(5, make([]byte, 765))...)
	outer := append(pbInt(1, 4), pbBytes(2, mid)...)
	outer = append(outer, pbInt(3, 1)...)
	forgedV4 := base64.StdEncoding.EncodeToString(outer)

	fInfo := InspectSignature(forgedV4, now)
	if !fInfo.Forged || fInfo.Authentic || fInfo.Fresh {
		t.Fatalf("v4+f21 hybrid envelope MUST stay Forged=true: %+v", fInfo)
	}

	// Stale legacy v0/v2 envelope with ch.f21 > 300s old MUST stay Fresh=false, Stale=true, Authentic=false.
	staleLegacy := validLegacyAnthropicSignature(0, "claude-opus-4-8", now.Unix()-3600)
	sInfo := InspectSignature(staleLegacy, now)
	if sInfo.Fresh || !sInfo.Stale || sInfo.Authentic || sInfo.Forged {
		t.Fatalf("stale ch.f21 (>300s) MUST stay Fresh=false Stale=true Authentic=false: %+v", sInfo)
	}
}

func TestNaiveForgedV4GarbageRejected(t *testing.T) {
	now := time.Now()
	highEntropy := make([]byte, 240)
	for i := range highEntropy {
		highEntropy[i] = byte((i*73 + 19) & 0xff)
	}
	zeroBytes := make([]byte, 240)

	validHdr := append(pbInt(1, 20), pbInt(3, 2)...)
	validHdr = append(validHdr, pbInt(7, 1)...)
	validHdr = append(validHdr, pbBytes(8, []byte("thinking"))...)

	cases := []struct {
		name string
		sig  string
	}{
		{
			name: "raw_random_240B_in_outer_f2",
			sig:  base64.StdEncoding.EncodeToString(append(pbInt(1, 4), pbBytes(2, highEntropy)...)),
		},
		{
			name: "naive_f1_240B_no_aead_no_header",
			sig:  base64.StdEncoding.EncodeToString(append(pbInt(1, 4), pbBytes(2, pbBytes(1, highEntropy))...)),
		},
		{
			name: "naive_f5_240B_no_aead_no_header",
			sig:  base64.StdEncoding.EncodeToString(append(pbInt(1, 4), pbBytes(2, pbBytes(5, highEntropy))...)),
		},
		{
			name: "valid_aead_sizes_but_all_zero_ciphertext",
			sig: func() string {
				mid := pbBytes(1, validHdr)
				mid = append(mid, pbBytes(2, make([]byte, 12))...)
				mid = append(mid, pbBytes(3, make([]byte, 12))...)
				mid = append(mid, pbBytes(4, make([]byte, 48))...)
				mid = append(mid, pbBytes(5, zeroBytes)...)
				outer := append(pbInt(1, 4), pbBytes(2, mid)...)
				outer = append(outer, pbInt(3, 1)...)
				return base64.StdEncoding.EncodeToString(outer)
			}(),
		},
		{
			name: "valid_aead_sizes_but_raw_nonproto_header",
			sig: func() string {
				mid := pbBytes(1, []byte("thinking"))
				mid = append(mid, pbBytes(2, make([]byte, 12))...)
				mid = append(mid, pbBytes(3, make([]byte, 12))...)
				mid = append(mid, pbBytes(4, make([]byte, 48))...)
				mid = append(mid, pbBytes(5, highEntropy)...)
				outer := append(pbInt(1, 4), pbBytes(2, mid)...)
				return base64.StdEncoding.EncodeToString(outer)
			}(),
		},
		{
			name: "valid_aead_sizes_but_header_missing_metadata",
			sig: func() string {
				mid := pbBytes(1, pbBytes(8, []byte("thinking")))
				mid = append(mid, pbBytes(2, make([]byte, 12))...)
				mid = append(mid, pbBytes(3, make([]byte, 12))...)
				mid = append(mid, pbBytes(4, make([]byte, 48))...)
				mid = append(mid, pbBytes(5, highEntropy)...)
				outer := append(pbInt(1, 4), pbBytes(2, mid)...)
				return base64.StdEncoding.EncodeToString(outer)
			}(),
		},
		{
			name: "v4_wrong_mac_length",
			sig: func() string {
				mid := pbBytes(1, validHdr)
				mid = append(mid, pbBytes(2, make([]byte, 12))...)
				mid = append(mid, pbBytes(3, make([]byte, 12))...)
				mid = append(mid, pbBytes(4, make([]byte, 16))...)
				mid = append(mid, pbBytes(5, highEntropy)...)
				outer := append(pbInt(1, 4), pbBytes(2, mid)...)
				return base64.StdEncoding.EncodeToString(outer)
			}(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := InspectSignature(tc.sig, now)
			if !info.Forged || info.Authentic {
				t.Fatalf("%s must be rejected as forged (Forged=true, Authentic=false), got %+v", tc.name, info)
			}
		})
	}

	// Genuine short v4 envelope (48B high-entropy ciphertext + valid AEAD + header) must still pass.
	shortCipher := highEntropy[:48]
	mid := pbBytes(1, validHdr)
	mid = append(mid, pbBytes(2, make([]byte, 12))...)
	mid = append(mid, pbBytes(3, make([]byte, 12))...)
	mid = append(mid, pbBytes(4, make([]byte, 48))...)
	mid = append(mid, pbBytes(5, shortCipher)...)
	outer := append(pbInt(1, 4), pbBytes(2, mid)...)
	outer = append(outer, pbInt(3, 1)...)
	shortV4 := base64.StdEncoding.EncodeToString(outer)
	if info := InspectSignature(shortV4, now); info.Forged || !info.Authentic {
		t.Fatalf("genuine short v4 envelope must remain authentic: %+v", info)
	}
}
