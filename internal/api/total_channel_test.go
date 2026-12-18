package api

import (
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/integrity"
)

// checks builds the JSON shape sanitize() hands back: a list of maps.
func checks(pass, fail, skip int) []any {
	out := []any{}
	for i := 0; i < pass; i++ {
		out = append(out, map[string]any{"name": "p", "pass": true})
	}
	for i := 0; i < fail; i++ {
		out = append(out, map[string]any{"name": "f", "pass": false})
	}
	for i := 0; i < skip; i++ {
		out = append(out, map[string]any{"name": "s", "pass": false, "skipped": true})
	}
	return out
}

func claudeVerdict() Verdict {
	return Verdict{
		Fingerprint: map[string]any{"family": "claude", "top_model": "claude-opus-5-5", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:    map[string]any{"score": 10, "max_score": 10, "strictness": checks(10, 0, 0)},
	}
}

func findPart(parts []integrity.Part, key string) (integrity.Part, bool) {
	for _, p := range parts {
		if p.Key == key {
			return p, true
		}
	}
	return integrity.Part{}, false
}

func TestChannelSectionsFullPassStill100(t *testing.T) {
	v := claudeVerdict()
	v.ClaudeDeep = map[string]any{"checks": checks(6, 0, 0)}
	v.ForceCache = map[string]any{"forced": false, "tier_5m": true, "tier_1h": true}
	total := buildTotal(v, "claude-opus-5-5")
	if total.Score != 100 {
		t.Fatalf("score %d %+v", total.Score, total.Parts)
	}
	sum := 0
	for _, key := range []string{"strictness", "deep", "forcecache"} {
		part, ok := findPart(total.Parts, key)
		if !ok || !part.Applicable || part.Coefficient == 0 {
			t.Fatalf("%s missing or unweighted: %+v", key, part)
		}
		if part.Contribution != part.Coefficient {
			t.Fatalf("%s full pass lost points: %+v", key, part)
		}
	}
	for _, part := range total.Parts {
		sum += part.Coefficient
	}
	if sum != 100 {
		t.Fatalf("coefficients sum %d", sum)
	}
}

func TestStrictnessCountsOnlyAnswersAndCostsPoints(t *testing.T) {
	v := claudeVerdict()
	baseline := buildTotal(v, "claude-opus-5-5").Score
	v.Thinking = map[string]any{"score": 10, "max_score": 10, "strictness": checks(2, 5, 3)}
	total := buildTotal(v, "claude-opus-5-5")
	part, ok := findPart(total.Parts, "strictness")
	if !ok || part.Points != 2 || part.MaxPoints != 7 {
		t.Fatalf("strictness part %+v", part)
	}
	if total.Score >= baseline {
		t.Fatalf("a lenient channel must score lower: %d vs %d", total.Score, baseline)
	}
}

func TestSkippedEverywhereLeavesTheSectionOut(t *testing.T) {
	plain := claudeVerdict()
	plain.Thinking = map[string]any{"score": 10, "max_score": 10}
	want := buildTotal(plain, "claude-opus-5-5")
	v := claudeVerdict()
	v.Thinking = map[string]any{"score": 10, "max_score": 10, "strictness": checks(0, 0, 10)}
	v.ClaudeDeep = map[string]any{"checks": checks(0, 0, 6)}
	v.ForceCache = map[string]any{"conclusion": "HTTP 503，样本不定"}
	got := buildTotal(v, "claude-opus-5-5")
	for _, key := range []string{"strictness", "deep", "forcecache"} {
		if _, ok := findPart(got.Parts, key); ok {
			t.Fatalf("%s should be left out when nothing could be measured", key)
		}
	}
	if got.Score != want.Score || len(got.Parts) != len(want.Parts) {
		t.Fatalf("an outage changed the score: %d vs %d", got.Score, want.Score)
	}
}

func TestDeepAndForcedCacheNeedOptIn(t *testing.T) {
	total := buildTotal(claudeVerdict(), "claude-opus-5-5")
	for _, key := range []string{"deep", "forcecache"} {
		if _, ok := findPart(total.Parts, key); ok {
			t.Fatalf("%s scored without being run", key)
		}
	}
	if _, ok := findPart(total.Parts, "strictness"); !ok {
		t.Fatal("strictness always rides along with the thinking probe")
	}
}

func TestForceCachePoints(t *testing.T) {
	cases := []struct {
		name       string
		in         map[string]any
		points     int
		max        int
		measurable bool
	}{
		{"forced", map[string]any{"forced": true}, 0, 3, true},
		{"passthrough both tiers", map[string]any{"forced": false, "tier_5m": true, "tier_1h": true}, 3, 3, true},
		{"passthrough five minutes only", map[string]any{"forced": false, "tier_5m": true, "tier_1h": false}, 2, 3, true},
		{"passthrough no tiers", map[string]any{"forced": false, "tier_5m": false, "tier_1h": false}, 1, 3, true},
		{"no verdict", map[string]any{"conclusion": "样本不定"}, 0, 0, false},
	}
	for _, tc := range cases {
		points, max, ok := forceCachePoints(tc.in)
		if points != tc.points || max != tc.max || ok != tc.measurable {
			t.Fatalf("%s: got %d/%d %v", tc.name, points, max, ok)
		}
	}
	if _, _, ok := forceCachePoints(nil); ok {
		t.Fatal("nil must not score")
	}
}

func TestChannelSectionsAreClaudeOnly(t *testing.T) {
	v := claudeVerdict()
	v.ClaudeDeep = map[string]any{"checks": checks(6, 0, 0)}
	v.ForceCache = map[string]any{"forced": true}
	for _, part := range buildTotal(v, "gpt-6-astra").Parts {
		switch part.Key {
		case "strictness", "deep", "forcecache":
			t.Fatalf("%s applied to a GPT model", part.Key)
		}
	}
}

func TestSelectedSectionsDecideWhetherStrictnessCounts(t *testing.T) {
	v := claudeVerdict()
	v.ClaudeDeep = map[string]any{"checks": checks(5, 1, 0)}
	total := buildTotalFor(v, "claude-opus-5-5", map[string]bool{"iq": true})
	if _, ok := findPart(total.Parts, "strictness"); ok {
		t.Fatal("strictness belongs to the thinking section, which was not selected")
	}
	part, ok := findPart(total.Parts, "deep")
	if !ok || part.Points != 5 || part.MaxPoints != 6 {
		t.Fatalf("the opt-in deep audit scores whatever sections were chosen: %+v", part)
	}
}

// The fingerprint is the one section that can prove a substitution, so a
// confirmed swap must not read as a decent score even when every other section
// passes. This guards the weight, not a cap: the scale stays plain percent.
func TestConfirmedSwapCannotLookDecent(t *testing.T) {
	v := claudeVerdict()
	v.Fingerprint = map[string]any{"basis": "numeric", "top_prob": 1.0, "family": "claude", "top_model": "claude-haiku-4-5", "used_outputs": 3}
	v.Vision = map[string]any{"score": 100}
	if got := buildTotal(v, "claude-opus-5-5").Score; got > 75 {
		t.Fatalf("swapped Claude run with everything else perfect scored %d, want at most 75", got)
	}
	g := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "top_prob": 1.0, "family": "gpt", "top_model": "gpt-5.6-luna", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Vision:      map[string]any{"score": 100},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
	}
	if got := buildTotal(g, "gpt-6.1-sol").Score; got > 70 {
		t.Fatalf("swapped GPT run with everything else perfect scored %d, want at most 70", got)
	}
	// Matching the merged gpt-6-astra/6.1-sol baseline is still a full 100.
	g.Fingerprint = map[string]any{"basis": "numeric", "top_prob": 1.0, "family": "gpt", "top_model": "gpt-6-astra", "used_outputs": 3}
	if got := buildTotal(g, "gpt-6.1-sol").Score; got != 100 {
		t.Fatalf("clean GPT run on merged baseline scored %d, want 100", got)
	}
}

func TestDeepSeekOfficialChannelScoring(t *testing.T) {
	base := Verdict{
		Fingerprint: map[string]any{"family": "deepseek", "top_model": "deepseek-v4-pro", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Vision:      map[string]any{"score": 100},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "deepseek_search"},
		DeepSeekOfficial: map[string]any{
			"status": "official",
			"checks": []any{
				map[string]any{"name": "logprobs", "pass": true},
				map[string]any{"name": "usage_cache_fields", "pass": true},
				map[string]any{"name": "tool_call_id", "pass": true},
				map[string]any{"name": "param_strictness", "pass": true},
				map[string]any{"name": "sse_wire", "pass": true},
				map[string]any{"name": "system_fingerprint", "pass": false, "soft": true},
				map[string]any{"name": "native_search", "pass": false, "soft": true},
			},
		},
	}
	full := buildTotal(base, "deepseek-v4-pro")
	if full.Score != 100 {
		t.Fatalf("official deepseek with soft-only misses must score 100, got %d %+v", full.Score, full.Parts)
	}
	part, ok := findPart(full.Parts, "deepseek_official")
	if !ok || !part.Applicable || part.Points != 5 || part.MaxPoints != 5 || part.Contribution != part.Coefficient {
		t.Fatalf("unexpected deepseek_official part: %+v", part)
	}

	// Soft-landing HTTP 200 on invalid params zeroes the entire section even if other checks pass.
	softland := base
	softland.DeepSeekOfficial = map[string]any{
		"status":            "unofficial",
		"softland_detected": true,
		"checks": []any{
			map[string]any{"name": "logprobs", "pass": true},
			map[string]any{"name": "param_strictness", "pass": false},
		},
	}
	penalized := buildTotal(softland, "deepseek-v4-pro")
	p2, ok := findPart(penalized.Parts, "deepseek_official")
	if !ok || p2.Points != 0 || p2.Contribution != 0 {
		t.Fatalf("softland should zero deepseek_official part: %+v", p2)
	}

	// Non-DeepSeek models must never receive deepseek_official part.
	for _, p := range buildTotal(base, "claude-sonnet-5").Parts {
		if p.Key == "deepseek_official" {
			t.Fatalf("deepseek_official applied to non-deepseek model: %+v", p)
		}
	}
}

func TestKimiKVVChannelScoring(t *testing.T) {
	base := Verdict{
		Fingerprint: map[string]any{"family": "kimi", "top_model": "kimi-k3", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Vision:      map[string]any{"score": 100},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "unsupported", "pass": nil, "protocol": "chat"},
		KimiKVV: map[string]any{
			"status": "verified",
			"checks": []any{
				map[string]any{"name": "param_bounds", "pass": true},
				map[string]any{"name": "immutable_params", "pass": false, "soft": true},
				map[string]any{"name": "tool_name_128", "pass": true},
				map[string]any{"name": "tool_schema_pattern", "pass": true},
				map[string]any{"name": "toolcall_reject", "pass": true},
				map[string]any{"name": "tool_choice_none", "pass": true},
				map[string]any{"name": "response_format", "pass": true},
				map[string]any{"name": "prompt_tokens", "pass": true},
				map[string]any{"name": "thinking_stop", "pass": true},
				map[string]any{"name": "k3_dynamic_tools", "pass": true},
			},
		},
	}
	full := buildTotal(base, "kimi-k3")
	if full.Score != 100 {
		t.Fatalf("verified kimi_kvv with soft-only miss must score 100, got %d %+v", full.Score, full.Parts)
	}
	part, ok := findPart(full.Parts, "kimi_kvv")
	if !ok || !part.Applicable || part.Points != 9 || part.MaxPoints != 9 || part.Contribution != part.Coefficient {
		t.Fatalf("unexpected kimi_kvv part: %+v", part)
	}

	softland := base
	softland.KimiKVV = map[string]any{
		"status":            "failed",
		"softland_detected": true,
		"checks": []any{
			map[string]any{"name": "param_bounds", "pass": false},
			map[string]any{"name": "tool_name_128", "pass": true},
		},
	}
	penalized := buildTotal(softland, "kimi-k3")
	p2, ok := findPart(penalized.Parts, "kimi_kvv")
	if !ok || p2.Points != 0 || p2.Contribution != 0 {
		t.Fatalf("softland should zero kimi_kvv part: %+v", p2)
	}

	for _, p := range buildTotal(base, "claude-sonnet-5").Parts {
		if p.Key == "kimi_kvv" {
			t.Fatalf("kimi_kvv applied to non-kimi model: %+v", p)
		}
	}
}

func TestGPTOfficialChannelScoring(t *testing.T) {
	base := Verdict{
		Fingerprint: map[string]any{"family": "gpt", "top_model": "gpt-6.1-sol", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Vision:      map[string]any{"score": 100},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "responses"},
		GPTOfficial: map[string]any{
			"status":       "official",
			"channel_mode": "official_codex",
			"service_tier": "default",
			"checks": []any{
				map[string]any{"name": "responses_wire", "pass": true},
				map[string]any{"name": "input_strictness", "pass": true},
				map[string]any{"name": "protocol_strictness", "pass": true},
				map[string]any{"name": "param_passthrough", "pass": false, "soft": true},
				map[string]any{"name": "service_tier", "pass": false, "soft": true},
				map[string]any{"name": "encrypted_reasoning", "pass": false, "soft": true},
			},
		},
	}
	full := buildTotal(base, "gpt-6.1-sol")
	if full.Score != 100 {
		t.Fatalf("official gpt with soft-only misses must score 100, got %d %+v", full.Score, full.Parts)
	}
	part, ok := findPart(full.Parts, "gpt_official")
	if !ok || !part.Applicable || part.Weight != 10 || part.Points != 3 || part.MaxPoints != 3 || part.Contribution != part.Coefficient {
		t.Fatalf("unexpected gpt_official part: %+v", part)
	}

	suspicious := base
	suspicious.GPTOfficial = map[string]any{
		"status":            "suspicious",
		"softland_detected": false,
		"checks": []any{
			map[string]any{"name": "responses_wire", "pass": true},
			map[string]any{"name": "input_strictness", "pass": true},
			map[string]any{"name": "protocol_strictness", "pass": false},
			map[string]any{"name": "param_passthrough", "pass": false, "soft": true},
		},
	}
	partial := buildTotal(suspicious, "gpt-6.1-sol")
	pSus, ok := findPart(partial.Parts, "gpt_official")
	if !ok || pSus.Points != 2 || pSus.MaxPoints != 3 || pSus.Contribution <= 0 || pSus.Contribution >= pSus.Coefficient {
		t.Fatalf("suspicious 2/3 without softland should score proportionally, got: %+v", pSus)
	}

	softland := base
	softland.GPTOfficial = map[string]any{
		"status":            "unofficial",
		"softland_detected": true,
		"checks": []any{
			map[string]any{"name": "responses_wire", "pass": true},
			map[string]any{"name": "input_strictness", "pass": false},
			map[string]any{"name": "protocol_strictness", "pass": false},
		},
	}
	penalized := buildTotal(softland, "gpt-6.1-sol")
	p2, ok := findPart(penalized.Parts, "gpt_official")
	if !ok || p2.Points != 0 || p2.Contribution != 0 {
		t.Fatalf("softland should zero gpt_official part: %+v", p2)
	}
	if penalized.Score >= 100 {
		t.Fatalf("softland gpt must drop total score, got %d", penalized.Score)
	}

	for _, p := range buildTotal(base, "claude-sonnet-5").Parts {
		if p.Key == "gpt_official" {
			t.Fatalf("gpt_official applied to non-gpt model: %+v", p)
		}
	}
}

func TestAntiSkippedTo100DenominatorGuard(t *testing.T) {
	// >50% skipped out of >=4 checks must exclude the section instead of scoring 2/2 = 100%.
	v := claudeVerdict()
	v.Thinking = map[string]any{"score": 10, "max_score": 10, "strictness": checks(2, 0, 15)}
	v.ClaudeDeep = map[string]any{"checks": checks(2, 0, 10)}
	total := buildTotal(v, "claude-opus-5-5")
	if _, ok := findPart(total.Parts, "strictness"); ok {
		t.Fatalf("strictness with 2/17 answered must be excluded, got %+v", total.Parts)
	}
	if _, ok := findPart(total.Parts, "deep"); ok {
		t.Fatalf("deep with 2/12 answered must be excluded, got %+v", total.Parts)
	}

	// Exactly 50% answered (5/10) is still scored.
	v.Thinking = map[string]any{"score": 10, "max_score": 10, "strictness": checks(5, 0, 5)}
	totalHalf := buildTotal(v, "claude-opus-5-5")
	if part, ok := findPart(totalHalf.Parts, "strictness"); !ok || part.Points != 5 || part.MaxPoints != 5 {
		t.Fatalf("strictness at 50%% answered should still score, got ok=%v %+v", ok, part)
	}

	// Soft-landing HTTP 200 cannot escape penalty by skipping >50% of other checks.
	ds := Verdict{
		Fingerprint: map[string]any{"family": "deepseek", "top_model": "deepseek-v4-pro", "used_outputs": 3},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
		DeepSeekOfficial: map[string]any{
			"status":            "unofficial",
			"softland_detected": true,
			"checks": []any{
				map[string]any{"name": "param_strictness", "pass": false},
				map[string]any{"name": "logprobs", "skipped": true},
				map[string]any{"name": "usage_cache_fields", "skipped": true},
				map[string]any{"name": "sse_wire", "skipped": true},
			},
		},
	}
	dsTotal := buildTotal(ds, "deepseek-v4-pro")
	if part, ok := findPart(dsTotal.Parts, "deepseek_official"); !ok || part.Points != 0 || part.Contribution != 0 {
		t.Fatalf("softland with >50%% skips must still penalize 0: ok=%v %+v", ok, part)
	}
}
