package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
)

func TestBuildTotalFullPassAndDilutedFingerprint(t *testing.T) {
	pass := true
	v := Verdict{
		Fingerprint: map[string]any{"family": "claude", "top_model": "claude-opus-4-6", "used_outputs": 3},
		IQ:          map[string]any{"complete": true, "score": 100},
		Injection:   map[string]any{"score": 10},
		Hidden:      map[string]any{"status": "clean", "score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:    map[string]any{"score": 10},
		Cache:       map[string]any{"pass": pass},
	}
	total := buildTotal(v, "claude-opus-4-6")
	if total.Score != 100 || total.Mode != "channel" {
		t.Fatalf("full score %d mode %q %+v", total.Score, total.Mode, total.Parts)
	}
	v.Fingerprint = map[string]any{"basis": "numeric", "top_prob": 1.0, "family": "claude", "top_model": "claude-sonnet-4-5", "used_outputs": 3}
	total = buildTotal(v, "claude-opus-4-6")
	if total.Score != 54 {
		t.Fatalf("diluted score %d, want 54", total.Score)
	}
	v.Fingerprint = map[string]any{"family": "claude", "top_model": "claude-opus-4-6", "used_outputs": 0}
	total = buildTotal(v, "claude-opus-4-6")
	if total.Score != 54 {
		t.Fatalf("empty fingerprint score %d, want 54", total.Score)
	}
}

// A near-tie or sub-99.9% draw between two distinct candidates must not be
// read as dilution, while a confirmed >=99.9% draw on a genuinely different
// baseline still zeroes the fingerprint section.
func TestBuildTotalLowConfidenceTieIsNotDiluted(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{"family": "gpt", "top_model": "gpt-6-sol", "top_prob": 0.51, "used_outputs": 3, "low_confidence": true},
		IQ:          map[string]any{"complete": true, "score": 100},
		Injection:   map[string]any{"score": 10},
		Hidden:      map[string]any{"status": "clean", "score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:    map[string]any{"score": 10},
		Cache:       map[string]any{"pass": true},
	}
	if total := buildTotal(v, "gpt-6.1-sol"); total.Score != 100 {
		t.Fatalf("low-confidence tie scored %d, want 100", total.Score)
	}
	v.Fingerprint = map[string]any{"basis": "numeric", "family": "gpt", "top_model": "gpt-6-sol", "top_prob": 0.95, "used_outputs": 3, "low_confidence": false}
	if total := buildTotal(v, "gpt-6.1-sol"); total.Score != 100 {
		t.Fatalf("under-certain mismatch scored %d, want 100", total.Score)
	}
	v.Fingerprint = map[string]any{"basis": "numeric", "family": "gpt", "top_model": "gpt-6-sol", "top_prob": 1.0, "used_outputs": 3, "low_confidence": false}
	if part := fingerprintPart(buildTotal(v, "gpt-6.1-sol")); part.Points != 0 || part.Contribution != 0 {
		t.Fatalf("confirmed mismatch scored %+v", part)
	}
}

// Regression test: upstream numeric bank merges gpt-6-astra and gpt-6.1-sol
// into a single baseline ("gpt-6-astra", display "gpt-6-astra/6.1-sol").
// An honest gpt-6.1-sol channel hitting >=99.9% on that merged baseline must
// keep 10/10, while genuine swaps (e.g. gpt-5.6-luna / gpt-6-sol / gpt-6.2-sol
// downgraded to gpt-6-astra) must still be caught and zeroed.
func TestBuildTotalMergedGPT61SolBaselineMatchesAtFullConfidence(t *testing.T) {
	fpOnly := map[string]bool{"fingerprint": true}
	v := Verdict{
		Fingerprint: map[string]any{
			"basis":          "numeric",
			"family":         "gpt",
			"top_model":      "gpt-6-astra",
			"top_display":    "gpt-6-astra/6.1-sol",
			"top_prob":       0.99902,
			"used_outputs":   10,
			"low_confidence": false,
		},
	}
	if total := buildTotalFor(v, "gpt-6.1-sol", fpOnly); total.Score != 100 {
		t.Fatalf("honest gpt-6.1-sol matching merged gpt-6-astra/6.1-sol at 0.99902 scored %d, want 100 (%+v)", total.Score, total.Parts)
	}
	v.Fingerprint.(map[string]any)["top_prob"] = 1.0
	if part := fingerprintPart(buildTotalFor(v, "openai/gpt-6.1-sol", fpOnly)); part.Points != 10 || part.Contribution != 100 {
		t.Fatalf("honest openai/gpt-6.1-sol matching merged baseline at 1.0 got %+v", part)
	}
	// Genuine downgrade: claiming gpt-6.2-sol while matching gpt-6-astra at >=0.999 must still zero.
	if part := fingerprintPart(buildTotalFor(v, "gpt-6.2-sol", fpOnly)); part.Points != 0 || part.Contribution != 0 {
		t.Fatalf("gpt-6.2-sol downgraded to gpt-6-astra must still zero, got %+v", part)
	}
	// Genuine swap: claiming gpt-6.1-sol while matching gpt-5.6-luna at >=0.999 must still zero.
	v.Fingerprint.(map[string]any)["top_model"] = "gpt-5.6-luna"
	if part := fingerprintPart(buildTotalFor(v, "gpt-6.1-sol", fpOnly)); part.Points != 0 || part.Contribution != 0 {
		t.Fatalf("gpt-6.1-sol swapped to gpt-5.6-luna must still zero, got %+v", part)
	}
}

func TestBuildTotalChatWithoutCacheStill100(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{"family": "unknown", "used_outputs": 0},
		IQ:          map[string]any{"complete": true, "score": 100},
		Injection:   map[string]any{"score": 10},
		Hidden:      map[string]any{"status": "clean", "score": 10},
		Tools:       map[string]any{"pass": true},
		Web:         map[string]any{"status": "unknown", "protocol": "chat"},
	}
	total := buildTotal(v, "gemini-2.5-pro")
	fp := 0
	for _, part := range total.Parts {
		if part.Key == "fingerprint" {
			fp = part.Coefficient
			if part.Contribution != 0 || part.Points != 0 {
				t.Fatalf("unknown fingerprint scored %+v", part)
			}
		}
	}
	if fp == 0 || total.Score != 100-fp {
		t.Fatalf("renorm score %d fingerprint coeff %d %+v", total.Score, fp, total.Parts)
	}
}

// Behavioral attribution has no numeric baseline, so it must be excluded from
// the weighted channel score (Applicable=false, Known=false, Points=0) instead
// of awarding a free 10/10 on weight 36.
func TestBuildTotalBehavioralAttributionExcludedFromMainScore(t *testing.T) {
	cases := []struct {
		name, family, top string
		low               bool
	}{
		{"cross-family substitution", "openai", "openai/gpt-4o", false},
		{"current dated match", "deepseek", "deepseek-v4.1-flash-1017", false},
		{"old dated version", "deepseek", "deepseek-v4.1-flash-0910", false},
		{"weak evidence", "deepseek", "deepseek-v4.1-flash-1017", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Verdict{
				Fingerprint: map[string]any{
					"basis":          "behavioral",
					"family":         tc.family,
					"top_model":      tc.top,
					"top_prob":       0.934,
					"used_outputs":   3,
					"low_confidence": tc.low,
				},
				Injection: map[string]any{"score": 10},
				Tools:     map[string]any{"pass": true},
				Web:       map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
			}
			total := buildTotal(v, "deepseek-flash")
			part := fingerprintPart(total)
			if part.Applicable || part.Known || part.Points != 0 || part.Coefficient != 0 || part.Contribution != 0 {
				t.Fatalf("behavioral fingerprint must be excluded, got %+v", part)
			}
			if total.Score != 100 {
				t.Fatalf("other passing sections should reweight to 100, got %d (%+v)", total.Score, total.Parts)
			}
		})
	}
}

func TestBuildTotalDatedDeepseekNumericAlias(t *testing.T) {
	v := Verdict{Fingerprint: map[string]any{
		"basis":        "numeric",
		"family":       "deepseek",
		"top_model":    "deepseek-v4.1-flash-1214",
		"used_outputs": 3,
	}}
	if part := fingerprintPart(buildTotal(v, "deepseek-flash")); part.Points != 10 {
		t.Fatalf("current numeric alias scored %+v", part)
	}
	v.Fingerprint.(map[string]any)["top_model"] = "deepseek-v4.1-flash-1017"
	if part := fingerprintPart(buildTotal(v, "deepseek-flash")); part.Points != 10 {
		t.Fatalf("old numeric alias scored %+v", part)
	}
	v.Fingerprint.(map[string]any)["top_model"] = "deepseek-v4.1-flash-1017"
	v.Fingerprint.(map[string]any)["top_prob"] = 1.0
	if part := fingerprintPart(buildTotal(v, "deepseek-v4.1-flash-1214")); part.Points != 0 {
		t.Fatalf("confirmed date substitution scored %+v", part)
	}
	v.Fingerprint.(map[string]any)["top_model"] = "deepseek-v4.1-flash-1214"
	if part := fingerprintPart(buildTotal(v, "deepseek-v4.1-flash")); part.Points != 10 {
		t.Fatalf("non-dated alias scored %+v", part)
	}
}

func fingerprintPart(total integrity.Total) integrity.Part {
	for _, part := range total.Parts {
		if part.Key == "fingerprint" {
			return part
		}
	}
	return integrity.Part{}
}

func TestWebPartDeepSeekSearch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		value  any
		apply  bool
		points int
	}{
		{"pass", map[string]any{"status": "pass", "pass": true, "protocol": "deepseek_search"}, true, 1},
		{"fail", map[string]any{"status": "fail", "pass": false, "protocol": "deepseek_search"}, true, 0},
		{"unsupported", map[string]any{"status": "unsupported", "protocol": "deepseek_search"}, false, 0},
		{"transient", map[string]any{"status": "unknown", "protocol": "deepseek_search"}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apply, points, known := webPart(tc.value)
			if apply != tc.apply || points != tc.points || known != tc.apply {
				t.Fatalf("apply=%v points=%d known=%v", apply, points, known)
			}
		})
	}
}

// 一题请求失败时，其余题目照常计分，不能把整个推理板块清零。
// v11 起常规渠道模式不计 IQ，但在能力模式（ability）与能力副卡（CapabilitySummary）中照常计分。
func TestBuildTotalPartialIQStillScores(t *testing.T) {
	v := Verdict{IQ: map[string]any{"complete": false, "score": 88}}
	// Channel mode excludes unpenalized IQ from main score.
	ch := buildTotal(v, "gemini-2.5-pro")
	if ch.Mode != "channel" {
		t.Fatalf("channel mode = %q", ch.Mode)
	}
	for _, part := range ch.Parts {
		if part.Key == "iq" && (part.Applicable || part.Contribution != 0) {
			t.Fatalf("channel mode must not score unpenalized IQ: %+v", part)
		}
	}
	// Ability mode scores partial IQ normally.
	ab := buildTotalFor(v, "gemini-2.5-pro", map[string]bool{"iq": true})
	if ab.Mode != "ability" {
		t.Fatalf("ability mode = %q", ab.Mode)
	}
	foundIQ := false
	for _, part := range ab.Parts {
		if part.Key != "iq" {
			continue
		}
		foundIQ = true
		if !part.Applicable || part.Points != 88 || part.Contribution != 88 {
			t.Fatalf("partial IQ in ability mode scored %+v", part)
		}
	}
	if !foundIQ {
		t.Fatal("iq part missing")
	}
	capSummary := buildCapability(v, "gemini-2.5-pro", nil)
	if capSummary == nil || capSummary.Score != 88 || capSummary.IQScore == nil || *capSummary.IQScore != 88 || capSummary.IQComplete {
		t.Fatalf("partial IQ capability = %+v", capSummary)
	}
}

// An unreliable injection fit has no score and must not become a known 0.
// The section is removed and the remaining weights are rescaled.
func TestUnreliableInjectionIsNotScored(t *testing.T) {
	v := Verdict{Injection: map[string]any{"reliable": false, "score": nil, "inj": 0}}
	total := buildTotal(v, "gemini-2.5-pro")
	for _, part := range total.Parts {
		if part.Key != "injection" {
			continue
		}
		if part.Applicable || part.Known || part.Coefficient != 0 || part.Contribution != 0 {
			t.Fatalf("unreliable injection still scored: %+v", part)
		}
		return
	}
	t.Fatal("injection part missing")
}

func TestDualScoreAuthenticOlderModelGetsFullChannelScore(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{
			"basis":          "numeric",
			"top_prob":       1.0,
			"family":         "claude",
			"top_model":      "claude-haiku-4-5",
			"used_outputs":   3,
			"low_confidence": false,
		},
		IQ: map[string]any{"complete": true, "score": 55},
		Vision: map[string]any{
			"recognized":       true,
			"recognized_score": 50,
			"recognized_max":   50,
			"answer_score":     0,
			"answer_max":       50,
			"score":            50,
			"max":              100,
			"skipped":          false,
		},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Web:       map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:  map[string]any{"score": 12, "max_score": 12},
		Cache:     map[string]any{"pass": true},
	}

	total := buildTotal(v, "claude-haiku-4-5")
	if total.Score != 100 || total.Mode != "channel" {
		t.Fatalf("authentic older model got score=%d mode=%q parts=%+v", total.Score, total.Mode, total.Parts)
	}
	if total.Reason != channelTotalReason {
		t.Fatalf("unexpected channel reason: %q", total.Reason)
	}
	vis, ok := findPart(total.Parts, "vision")
	if !ok || vis.Label != "识图连通" || vis.Weight != 8 || !vis.Applicable || !vis.Known || vis.Points != 1 || vis.MaxPoints != 1 || vis.Contribution != vis.Coefficient {
		t.Fatalf("unexpected vision channel part: %+v", vis)
	}
	iqPart, ok := findPart(total.Parts, "iq")
	if !ok || iqPart.Applicable || iqPart.Known || iqPart.Contribution != 0 {
		t.Fatalf("unpenalized IQ must stay out of channel total: %+v", iqPart)
	}

	capSummary := buildCapability(v, "claude-haiku-4-5", nil)
	if capSummary == nil {
		t.Fatal("expected non-nil CapabilitySummary")
	}
	if capSummary.Max != 100 || capSummary.Score != 53 {
		t.Fatalf("capability score=%d max=%d, want 53/100", capSummary.Score, capSummary.Max)
	}
	if capSummary.IQScore == nil || *capSummary.IQScore != 55 || !capSummary.IQComplete {
		t.Fatalf("capability IQ = %v complete=%v", capSummary.IQScore, capSummary.IQComplete)
	}
	if capSummary.VisionScore == nil || *capSummary.VisionScore != 50 {
		t.Fatalf("capability VisionScore = %v, want 50", capSummary.VisionScore)
	}
	if capSummary.VisionRead == nil || *capSummary.VisionRead != 0 || capSummary.VisionReadMax != 50 {
		t.Fatalf("capability VisionRead = %v/%d, want 0/50", capSummary.VisionRead, capSummary.VisionReadMax)
	}
	if capSummary.LowAlert {
		t.Fatalf("IQ=55 must not trigger LowAlert: %+v", capSummary)
	}
	if capSummary.Note != capabilityNote {
		t.Fatalf("unexpected capability note: %q", capSummary.Note)
	}
	raw, err := json.Marshal(capSummary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"vision_read":0`) {
		t.Fatalf("zero vision_read must serialize via *int pointer: %s", raw)
	}
}

func TestCapabilityLowAlertAndNumericFingerprintGuard(t *testing.T) {
	// 1. Neither IQ nor Vision -> nil.
	if got := buildCapability(Verdict{Injection: map[string]any{"score": 10}}, "claude-haiku-4-5", nil); got != nil {
		t.Fatalf("expected nil capability without IQ/Vision, got %+v", got)
	}

	// 2. IQ=30 without numeric fingerprint match -> LowAlert=true.
	noFP := Verdict{IQ: map[string]any{"complete": true, "score": 30}}
	c := buildCapability(noFP, "claude-haiku-4-5", nil)
	if c == nil || !c.LowAlert || c.Score != 30 {
		t.Fatalf("IQ=30 without fingerprint must alert: %+v", c)
	}

	// 3. IQ=30 with behavioral fingerprint -> LowAlert=true.
	behav := Verdict{
		Fingerprint: map[string]any{"basis": "behavioral", "family": "claude", "top_model": "claude-haiku-4-5", "used_outputs": 3, "low_confidence": false},
		IQ:          map[string]any{"complete": true, "score": 30},
	}
	if c := buildCapability(behav, "claude-haiku-4-5", nil); c == nil || !c.LowAlert {
		t.Fatalf("behavioral fingerprint must not suppress LowAlert: %+v", c)
	}

	// 4. IQ=30 with confirmed numeric fingerprint match -> LowAlert=false.
	matched := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-haiku-4-5", "used_outputs": 3, "low_confidence": false},
		IQ:          map[string]any{"complete": true, "score": 30},
	}
	if c := buildCapability(matched, "claude-haiku-4-5", nil); c == nil || c.LowAlert {
		t.Fatalf("confirmed numeric match must suppress LowAlert: %+v", c)
	}

	// 5. IQ=30 with low_confidence numeric fingerprint -> LowAlert=true.
	lowConf := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-haiku-4-5", "used_outputs": 3, "low_confidence": true},
		IQ:          map[string]any{"complete": true, "score": 30},
	}
	if c := buildCapability(lowConf, "claude-haiku-4-5", nil); c == nil || !c.LowAlert {
		t.Fatalf("low_confidence numeric fingerprint must not suppress LowAlert: %+v", c)
	}

	// 6. IQ=30 with >50% errored non-skipped questions (QuestionResult slice) -> LowAlert=false.
	erroredStruct := Verdict{
		IQ: map[string]any{
			"complete": false,
			"score":    30,
			"per_question": []QuestionResult{
				{ID: "Q1", Error: "timeout"},
				{ID: "Q2", Error: "502"},
				{ID: "Q3", Error: ""},
			},
		},
	}
	if c := buildCapability(erroredStruct, "claude-haiku-4-5", nil); c == nil || c.LowAlert {
		t.Fatalf("mostly errored IQ (QuestionResult slice) must suppress LowAlert: %+v", c)
	}

	// 7. IQ=30 with >50% errored non-skipped questions (decoded map slice) -> LowAlert=false.
	erroredMaps := Verdict{
		IQ: map[string]any{
			"complete": false,
			"score":    30,
			"per_question": []any{
				map[string]any{"id": "Q1", "error": "timeout"},
				map[string]any{"id": "Q2", "error": "timeout"},
				map[string]any{"id": "Q3", "error": ""},
				map[string]any{"id": "Q4", "skipped": true},
			},
		},
	}
	if c := buildCapability(erroredMaps, "claude-haiku-4-5", nil); c == nil || c.LowAlert {
		t.Fatalf("mostly errored IQ (map slice) must suppress LowAlert: %+v", c)
	}
}

func TestConfirmedFakeFingerprintDropsChannelScoreSharply(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{
			"basis":        "numeric",
			"top_prob":     1.0,
			"family":       "claude",
			"top_model":    "claude-haiku-4-5",
			"used_outputs": 3,
		},
		IQ:        map[string]any{"complete": true, "score": 100},
		Vision:    map[string]any{"recognized": true, "score": 100, "answer_score": 50},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Web:       map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:  map[string]any{"score": 12, "max_score": 12, "strictness": checks(10, 0, 0)},
	}
	// Flagship Claude 5+ restores full vision weight=15 (total raw weight 97 -> fp coeff 37),
	// so confirmed fake drops sharply to 63 even if vision somehow passed, and <= 55 if K-line misses.
	total := buildTotal(v, "claude-opus-5-5")
	if total.Mode != "channel" || total.Score > 65 {
		t.Fatalf("confirmed fake fingerprint must drop flagship channel score sharply (<= 65), got score=%d mode=%q parts=%+v", total.Score, total.Mode, total.Parts)
	}
	vLegacy := v
	totalLegacy := buildTotal(vLegacy, "claude-opus-4-6")
	if totalLegacy.Mode != "channel" || totalLegacy.Score > 60 {
		t.Fatalf("confirmed fake fingerprint must drop legacy channel score <= 60, got score=%d mode=%q parts=%+v", totalLegacy.Score, totalLegacy.Mode, totalLegacy.Parts)
	}
}

func TestAntiCheatIQZeroTokenReplayStillPenalizesChannelScore(t *testing.T) {
	v := Verdict{
		Fingerprint: map[string]any{
			"basis":        "numeric",
			"top_prob":     1.0,
			"family":       "claude",
			"top_model":    "claude-opus-5-5",
			"used_outputs": 3,
		},
		IQ: map[string]any{
			"complete": true,
			"score":    100,
			"per_question": []map[string]any{
				{"id": "Q1", "earned": 12, "answer": "最终答案: 4", "metrics": map[string]any{"Ms": 260, "FirstByteMs": 260, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
				{"id": "Q2", "earned": 12, "answer": "最终答案: 9", "metrics": map[string]any{"Ms": 240, "FirstByteMs": 240, "InputTokens": 0, "OutputTokens": 0, "UsagePresent": true}},
			},
		},
		Vision:    map[string]any{"recognized": true, "score": 100, "answer_score": 50},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Web:       map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
		Thinking:  map[string]any{"score": 12, "max_score": 12},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected iq_zero_token_replay detection, got %+v", ac)
	}
	v.AntiCheat = ac
	total := buildTotal(v, "claude-opus-5-5")
	if total.Mode != "channel" {
		t.Fatalf("mode = %q, want channel", total.Mode)
	}
	iqPart, ok := findPart(total.Parts, "iq")
	if !ok || !iqPart.Applicable || !iqPart.Known || iqPart.Weight != 24 || iqPart.Points != 0 || iqPart.Contribution != 0 || iqPart.Coefficient == 0 {
		t.Fatalf("penalized IQ must re-enter channel score at 0 points: %+v", iqPart)
	}
	if total.Score >= 85 {
		t.Fatalf("iq_zero_token_replay must penalize channel score, got %d (%+v)", total.Score, total.Parts)
	}
}

func TestChannelVisionConnectivityEdgeCases(t *testing.T) {
	cases := []struct {
		name   string
		vision map[string]any
		wantPt int
	}{
		{"recognized_low_read", map[string]any{"recognized": true, "score": 50, "answer_score": 0}, 1},
		{"unrecognized_zero", map[string]any{"recognized": false, "score": 0}, 0},
		{"explicit_false_overrides_score", map[string]any{"recognized": false, "score": 50}, 0},
		{"skipped_zero", map[string]any{"recognized": false, "score": 0, "skipped": true, "error": "该模型不接受图片输入，识图项记 0 分"}, 0},
		{"error_zero", map[string]any{"recognized": true, "score": 100, "error": "timeout"}, 0},
		{"legacy_fixture_score_100", map[string]any{"score": 100}, 1},
		{"legacy_fixture_score_0_skipped", map[string]any{"score": 0, "skipped": true}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Legacy / non-flagship models (e.g. Claude 4.x, GPT 5.x) stay connectivity-only (max=1, weight=8).
			for _, model := range []string{"claude-opus-4-6", "gpt-5.6-terra", "deepseek-v4.1-flash-1214"} {
				total := buildTotal(Verdict{Vision: tc.vision}, model)
				vis, ok := findPart(total.Parts, "vision")
				if !ok || vis.Points != tc.wantPt || vis.MaxPoints != 1 || vis.Weight != 8 || vis.Label != "识图连通" {
					t.Fatalf("model=%s vision part = %+v, want points=%d max=1 weight=8 label=识图连通", model, vis, tc.wantPt)
				}
			}
		})
	}
}

func TestChannelVisionAccuracyRestoredForFlagshipModels(t *testing.T) {
	baseVerdict := func(vision map[string]any) Verdict {
		return Verdict{
			Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.996, "used_outputs": 3},
			IQ:          map[string]any{"complete": true, "score": 100},
			Vision:      vision,
			Injection:   map[string]any{"score": 10},
			Tools:       map[string]any{"pass": true},
			Web:         map[string]any{"status": "pass", "pass": true, "protocol": "messages"},
			Thinking:    map[string]any{"score": 12, "max_score": 12},
			Cache:       map[string]any{"pass": true},
		}
	}

	// Flagship Claude 5+ (opus-5-5, fable-5-2) & GPT 6+ (gpt-6.3-astra) MUST pass K-line accuracy for 100/100.
	for _, model := range []string{"claude-opus-5-5", "claude-fable-5-2", "claude-sonnet-5-5", "claude-haiku-5-5", "gpt-6.3-astra", "gpt-6.1-sol"} {
		vFail := baseVerdict(map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         50,
			"answer_score":  0,
			"question":      map[string]any{"expected": "2192", "answer": "最终答案: 2172", "earned": 0},
		})
		if strings.HasPrefix(model, "gpt-") {
			vFail.Fingerprint = map[string]any{"basis": "numeric", "family": "gpt", "top_model": model, "top_prob": 0.995, "used_outputs": 3}
			vFail.Thinking = nil
		} else {
			vFail.Fingerprint = map[string]any{"basis": "numeric", "family": "claude", "top_model": model, "top_prob": 0.995, "used_outputs": 3}
		}
		totalFail := buildTotal(vFail, model)
		vis, ok := findPart(totalFail.Parts, "vision")
		if !ok || vis.Label != "识图能力" || vis.Weight != 15 || vis.MaxPoints != 100 || vis.Points != 50 {
			t.Fatalf("%s K-line fail vision part = %+v, want 识图能力 weight=15 points=50/100", model, vis)
		}
		if totalFail.Score >= 96 {
			t.Fatalf("%s failing K-line accuracy must NOT get 100 (got %d, parts=%+v)", model, totalFail.Score, totalFail.Parts)
		}

		// Passing K-line accuracy restores 100/100.
		vPass := baseVerdict(map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         100,
			"answer_score":  50,
			"question":      map[string]any{"expected": "2192", "answer": "最终答案: 2192", "earned": 20},
		})
		vPass.Fingerprint = vFail.Fingerprint
		vPass.Thinking = vFail.Thinking
		totalPass := buildTotal(vPass, model)
		if totalPass.Score != 100 {
			t.Fatalf("%s passing K-line accuracy scored %d, want 100 (%+v)", model, totalPass.Score, totalPass.Parts)
		}

		// Blind out-of-range guess (42 on 2192 chart) still gets 0/100 on flagship models.
		vBlind := baseVerdict(map[string]any{
			"chart_version": "v2-20bar-sum",
			"recognized":    true,
			"score":         50,
			"answer_score":  0,
			"question":      map[string]any{"expected": "2192", "answer": "最终答案: 42", "earned": 0},
		})
		vBlind.Fingerprint = vFail.Fingerprint
		vBlind.Thinking = vFail.Thinking
		visBlind, _ := findPart(buildTotal(vBlind, model).Parts, "vision")
		if visBlind.Points != 0 || visBlind.Contribution != 0 {
			t.Fatalf("%s blind guess must get 0/100, got %+v", model, visBlind)
		}
	}
}

func TestChannelVisionPlausibilityGuard(t *testing.T) {
	cases := []struct {
		name   string
		vision map[string]any
		wantPt int
	}{
		{
			name: "v2_blind_42_rejected",
			vision: map[string]any{
				"chart_version": "v2-20bar-sum",
				"recognized":    true,
				"score":         50,
				"earned":        0,
				"question":      map[string]any{"expected": "2200", "answer": "最终答案: 42", "earned": 0},
			},
			wantPt: 0,
		},
		{
			name: "v2_plausible_within_25pct_accepted",
			vision: map[string]any{
				"chart_version": "v2-20bar-sum",
				"recognized":    true,
				"score":         50,
				"earned":        0,
				"question":      map[string]any{"expected": "2200", "answer": "最终答案: 1950", "earned": 0},
			},
			wantPt: 1,
		},
		{
			name: "v2_earned_positive_accepted",
			vision: map[string]any{
				"chart_version": "v2-20bar-sum",
				"recognized":    true,
				"score":         90,
				"earned":        16,
				"question":      map[string]any{"expected": "2200", "answer": "最终答案: 2201", "earned": 16},
			},
			wantPt: 1,
		},
		{
			name: "legacy_40bar_in_range_accepted",
			vision: map[string]any{
				"recognized": true,
				"score":      50,
				"earned":     0,
				"question":   map[string]any{"expected": "180", "answer": "最终答案: 210", "earned": 0},
			},
			wantPt: 1,
		},
		{
			name: "legacy_40bar_out_of_range_rejected",
			vision: map[string]any{
				"recognized": true,
				"score":      50,
				"earned":     0,
				"question":   map[string]any{"expected": "180", "answer": "最终答案: 9999", "earned": 0},
			},
			wantPt: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			total := buildTotal(Verdict{Vision: tc.vision}, "claude-opus-4-6")
			vis, ok := findPart(total.Parts, "vision")
			if !ok || vis.Points != tc.wantPt || vis.MaxPoints != 1 {
				t.Fatalf("vision part = %+v, want points=%d", vis, tc.wantPt)
			}
		})
	}
}

func TestFinishQuestionDeterministicJudgeOnlyNoSelfGradeOracle(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":[{"type":"text","text":"12"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`)
	}))
	defer up.Close()

	s, _, _, _ := testSetup(t)
	g := gateway.Client{
		BaseURL: up.URL,
		Key:     "sk-test",
		HTTP:    up.Client(),
	}
	item := iq.Question{
		ID:       "Q9",
		Title:    "夜间过桥",
		Prompt:   "bridge prompt",
		MaxScore: 12,
		Answer:   "10",
		Tags:     []string{"参数:1,2,5,10"},
	}
	req := Request{Model: "claude-opus-5-5", Timeout: 10, Key: "sk-test"}

	// Deterministic trap answer (17 -> 忽略定向支架): self-grade MUST NOT be called.
	res, err := s.finishQuestion(context.Background(), g, req, item, gateway.Metrics{Answer: "最终答案: 17"}, nil, "最终答案: 17")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatalf("self-grade called %d times on deterministic trap answer, want 0", calls.Load())
	}
	if res.Earned != 0 || len(res.Tags) != 1 || res.Tags[0] != "忽略定向支架" {
		t.Fatalf("unexpected trap verdict: earned=%d tags=%v", res.Earned, res.Tags)
	}

	// Non-trap wrong answer (999): self-grade oracle is completely killed; deterministic iq.Judge is sole truth.
	res2, err := s.finishQuestion(context.Background(), g, req, item, gateway.Metrics{Answer: "最终答案: 999"}, nil, "最终答案: 999")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatalf("self-grade called %d times on wrong answer, want 0", calls.Load())
	}
	if res2.Earned != 0 || len(res2.Tags) != 0 {
		t.Fatalf("unexpected deterministic wrong verdict: earned=%d tags=%v", res2.Earned, res2.Tags)
	}
}

func TestGPTEffortClampedZeroesOfficialPartAndFlagshipIQCollapseAlerts(t *testing.T) {
	baseGPT := func(gptOfficial map[string]any, iqScore int) Verdict {
		return Verdict{
			Fingerprint: map[string]any{
				"basis":          "numeric",
				"top_prob":       0.996,
				"family":         "gpt",
				"top_model":      "gpt-6.3-astra",
				"used_outputs":   3,
				"low_confidence": false,
			},
			IQ: map[string]any{"complete": true, "score": iqScore},
			Vision: map[string]any{
				"chart_version": "v2-20bar-sum",
				"recognized":    true,
				"score":         100,
				"answer_score":  50,
				"question":      map[string]any{"expected": "2192", "answer": "最终答案: 2192", "earned": 20},
			},
			Injection:   map[string]any{"score": 10},
			Tools:       map[string]any{"pass": true},
			Web:         map[string]any{"status": "pass", "pass": true, "protocol": "responses"},
			Cache:       map[string]any{"pass": true},
			GPTOfficial: gptOfficial,
		}
	}

	// 1. Effort clamped -> gpt_official zeroes out completely (drops ~10 pts, cannot get 100).
	clampedV := baseGPT(map[string]any{
		"status":         "suspicious",
		"effort_clamped": true,
		"hard_passed":    3,
		"hard_total":     4,
		"checks": []any{
			map[string]any{"name": "responses_wire", "pass": true},
			map[string]any{"name": "input_strictness", "pass": true},
			map[string]any{"name": "protocol_strictness", "pass": true},
			map[string]any{"name": "effort_scaling", "pass": false},
		},
	}, 100)
	clampedTotal := buildTotal(clampedV, "gpt-6.3-astra")
	gpoPart, ok := findPart(clampedTotal.Parts, "gpt_official")
	if !ok || gpoPart.Points != 0 || gpoPart.Contribution != 0 {
		t.Fatalf("effort_clamped must zero gpt_official part, got %+v", gpoPart)
	}
	if clampedTotal.Score > 92 {
		t.Fatalf("effort_clamped GPT must drop sharply below 100 (<=92), got %d (%+v)", clampedTotal.Score, clampedTotal.Parts)
	}

	// 2. Non-clamped effort_scaling behavioral fail -> 3/4 partial deduction (cannot get 100).
	flatV := baseGPT(map[string]any{
		"status":         "suspicious",
		"effort_clamped": false,
		"hard_passed":    3,
		"hard_total":     4,
		"checks": []any{
			map[string]any{"name": "responses_wire", "pass": true},
			map[string]any{"name": "input_strictness", "pass": true},
			map[string]any{"name": "protocol_strictness", "pass": true},
			map[string]any{"name": "effort_scaling", "pass": false},
		},
	}, 100)
	flatTotal := buildTotal(flatV, "gpt-6.3-astra")
	flatPart, ok := findPart(flatTotal.Parts, "gpt_official")
	if !ok || flatPart.Points != 3 || flatPart.MaxPoints != 4 || flatTotal.Score >= 100 {
		t.Fatalf("non-clamped effort_scaling failure should score 3/4 and drop below 100, got part=%+v total=%d", flatPart, flatTotal.Score)
	}

	// 3. Flagship GPT-6.3-astra with complete IQ=44 -> LowAlert=true EVEN WITH matched numeric fingerprint!
	collapseV := baseGPT(nil, 44)
	capFlagship := buildCapability(collapseV, "gpt-6.3-astra", nil)
	if capFlagship == nil || !capFlagship.LowAlert {
		t.Fatalf("flagship gpt-6.3-astra with complete IQ=44 must set LowAlert=true even when numeric fingerprint matches: %+v", capFlagship)
	}
	// Flagship with IQ=65 -> LowAlert=false.
	okFlagship := buildCapability(baseGPT(nil, 65), "gpt-6.3-astra", nil)
	if okFlagship == nil || okFlagship.LowAlert {
		t.Fatalf("flagship gpt-6.3-astra with IQ=65 must NOT alert: %+v", okFlagship)
	}
	// Legacy non-flagship model (claude-haiku-4-5) with IQ=44 + matched numeric fingerprint -> LowAlert=false!
	legacyV := Verdict{
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-haiku-4-5", "used_outputs": 3, "low_confidence": false},
		IQ:          map[string]any{"complete": true, "score": 44},
	}
	if capLegacy := buildCapability(legacyV, "claude-haiku-4-5", nil); capLegacy == nil || capLegacy.LowAlert {
		t.Fatalf("legacy claude-haiku-4-5 with IQ=44 + matched numeric fingerprint must NOT alert: %+v", capLegacy)
	}
}
