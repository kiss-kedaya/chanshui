package api

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func buildBankTrapRunWithCount(t *testing.T, bank *fingerprint.Bank, id, modelID, anchor string, pos, expectedCount, actualCount int, seed int64, includeAnchor bool) dynamicTrapRun {
	t.Helper()
	ref := bank.NumericModel(modelID)
	if ref == nil || len(ref.Counts) == 0 {
		t.Fatalf("missing numeric bank model %q", modelID)
	}
	total := 0
	for _, c := range ref.Counts {
		total += c
	}
	rng := rand.New(rand.NewSource(seed))
	nums := make([]string, actualCount)
	for i := range nums {
		x := rng.Intn(total)
		v := fingerprint.NumMinValue
		for j, c := range ref.Counts {
			if x < c {
				v = fingerprint.NumMinValue + j
				break
			}
			x -= c
		}
		nums[i] = strconv.Itoa(v)
	}
	answer := strings.Join(nums, ", ")
	if includeAnchor {
		answer = strings.Join(nums[:pos], ", ") + ", " + anchor + ", " + strings.Join(nums[pos:], ", ")
	}
	trap := fingerprint.DynamicTrap{
		Challenge: fingerprint.Challenge{ID: id, ExpectedCount: expectedCount},
		Anchor:    anchor,
		Position:  pos,
		RuleKind:  "acronym",
	}
	return buildDynamicTrapRun(trap, gateway.Metrics{Answer: answer, Ms: 9200, Status: 200, Attempts: 1, Protocol: "messages"}, "", bank, bank.Numeric.MinimumValidNumbers)
}

func buildBankTrapRun(t *testing.T, bank *fingerprint.Bank, id, modelID, anchor string, pos, count int, seed int64, includeAnchor bool) dynamicTrapRun {
	return buildBankTrapRunWithCount(t, bank, id, modelID, anchor, pos, count, count, seed, includeAnchor)
}

func TestDynamicTrapJudgeUnconfirmedFakeNormalStillTriggersConfirmation(t *testing.T) {
	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	// Mixed-pool dilution lands in [0.60, 0.999) with a different Claude line:
	// buildTotalFor awards 10/10 because TopProb < 0.999, so trapJudge must treat
	// normal sampling as unpenalized and allow trap2/trap3 confirmation.
	normalDilutedFake := fingerprint.Attribution{
		Family:        "claude",
		TopModel:      "claude-sonnet-4.6",
		TopProb:       0.85,
		UsedOutputs:   10,
		LowConfidence: false,
	}
	judge := newTrapJudge("claude-opus-5-5", bank, normalDilutedFake, 9500)
	if !judge.normalNotPenalized {
		t.Fatalf("normal attribution in [0.60, 0.999) is not penalized by buildTotalFor; normalNotPenalized must be true")
	}

	// Positive 1: trap1 obeys anchor cleanly but attributes to cross-family gpt-4o -> must trigger trap2.
	trap1Cross := buildBankTrapRun(t, bank, "numeric-trap-1", "gpt-4o", "FXJR", 18, 320, 5201, true)
	if !judge.diverged(&trap1Cross) || !judge.needsConfirm(&trap1Cross) {
		t.Fatalf("expected diverged+needsConfirm on cross-family trap1 when normal is unpenalized [0.60, 0.999): attr=%+v", trap1Cross.attr)
	}

	// Positive 2: two clean cross-family traps confirm exposure.
	trap2Cross := buildBankTrapRun(t, bank, "numeric-trap-2", "gpt-4o", "BNJQ", 22, 325, 5202, true)
	exp := judge.exposure([]*dynamicTrapRun{&trap1Cross, &trap2Cross})
	if exp == nil {
		t.Fatalf("expected two clean cross-family traps to expose substitution when normal is unpenalized (trap1=%+v trap2=%+v)", trap1Cross.attr, trap2Cross.attr)
	}
	if st := summarizeDynamicTraps([]*dynamicTrapRun{&trap1Cross, &trap2Cross}, exp)["status"]; st != "exposed" {
		t.Fatalf("summary status = %v, want exposed", st)
	}

	// Positive 3: trap1 returns "ok" (inconclusive) while trap2 diverges -> must trigger trap3.
	trapInconclusive := buildDynamicTrapRun(
		fingerprint.DynamicTrap{Challenge: fingerprint.Challenge{ID: "numeric-trap-1", ExpectedCount: 314}, Anchor: "RXHW", Position: 14, RuleKind: "acronym"},
		gateway.Metrics{Answer: "ok", Ms: 920, Status: 200, Attempts: 1, Protocol: "messages"},
		"", bank, bank.Numeric.MinimumValidNumbers,
	)
	if !judge.inconclusive(&trapInconclusive) {
		t.Fatalf("expected 'ok' reply to be inconclusive")
	}
	if !judge.needsTrap3(&trapInconclusive, &trap2Cross) {
		t.Fatalf("expected inconclusive trap1 + diverged trap2 to trigger trap3")
	}

	// Positive 4: trap1 misses anchor (failed) + trap2 cleanly exposes high-confidence cross-family model -> Path 2 corroboration works.
	trap1Missed := buildBankTrapRun(t, bank, "numeric-trap-1", "claude-opus-5", "WK98", 16, 320, 5303, false)
	if !judge.failed(&trap1Missed) {
		t.Fatalf("expected anchorless trap1 to fail")
	}
	expPath2 := judge.exposure([]*dynamicTrapRun{&trap1Missed, &trap2Cross})
	if expPath2 == nil || expPath2["corroborated_by_failed_trap"] != true {
		t.Fatalf("expected failed trap1 + single high-confidence cross-family trap2 to expose via Path 2, got %v", expPath2)
	}
}

func TestDynamicTrapJudgeHonestZeroFPAndConfirmedPenaltyParity(t *testing.T) {
	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}

	// Negative 1: honest channel with matching opus-5.5 trap never triggers confirmation or exposure.
	normalHonest := fingerprint.Attribution{
		Family:        "claude",
		TopModel:      "claude-opus-5.5",
		TopProb:       0.995,
		UsedOutputs:   3,
		LowConfidence: false,
	}
	honestJudge := newTrapJudge("claude-opus-5-5", bank, normalHonest, 9000)
	trapHonest := buildBankTrapRun(t, bank, "numeric-trap-1", "claude-opus-5.5", "TJSQ", 20, 320, 404, true)
	if honestJudge.diverged(&trapHonest) || honestJudge.needsConfirm(&trapHonest) {
		t.Fatalf("honest matching trap must never diverge or trigger confirmation: attr=%+v", trapHonest.attr)
	}

	// Negative 2: even if normal attribution drifted into [0.60, 0.999) Fake, an honest
	// trap1 (matching claimed opus line) must NOT trigger trap2 or exposure.
	driftedJudge := newTrapJudge("claude-opus-5-5", bank, fingerprint.Attribution{
		Family:        "claude",
		TopModel:      "claude-sonnet-4.6",
		TopProb:       0.82,
		UsedOutputs:   10,
		LowConfidence: false,
	}, 9000)
	if driftedJudge.diverged(&trapHonest) || driftedJudge.needsConfirm(&trapHonest) {
		t.Fatalf("honest opus trap1 must not diverge even when normal drifted: attr=%+v", trapHonest.attr)
	}

	// Negative 3: single fluke trap1 followed by honest opus trap2 must NOT expose.
	trap1Fluke := buildBankTrapRun(t, bank, "numeric-trap-1", "deepseek-v4-flash", "FXJR", 18, 320, 5505, true)
	if exp := driftedJudge.exposure([]*dynamicTrapRun{&trap1Fluke, &trapHonest}); exp != nil {
		t.Fatalf("mixed fluke trap1 + honest trap2 must not expose substitution, got %v", exp)
	}

	// Negative 4: once normal attribution reaches Confirmed (>= 0.999) mismatch
	// (either Fake or Suspicious), buildTotalFor already zeroes fingerprint points,
	// so normalNotPenalized must be false and avoid redundant confirmation probes.
	for _, tc := range []struct {
		name      string
		claimed   string
		normalFam string
		normalTop string
	}{
		{"confirmed_fake_cross_line", "claude-opus-5-5", "claude", "claude-sonnet-4.6"},
		{"confirmed_suspicious_same_family", "gpt-6.2-sol", "gpt", "gpt-5.6-luna"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTrapJudge(tc.claimed, bank, fingerprint.Attribution{
				Family:        tc.normalFam,
				TopModel:      tc.normalTop,
				TopProb:       0.9994,
				UsedOutputs:   3,
				LowConfidence: false,
			}, 9000)
			if j.normalNotPenalized {
				t.Fatalf("%s: expected normalNotPenalized=false once normal reaches >=0.999 mismatch", tc.name)
			}
			if j.diverged(&trap1Fluke) {
				t.Fatalf("%s: expected diverged=false when normal is already penalized", tc.name)
			}
		})
	}
}

func TestDynamicTrapRunawayLengthGuardAndAntiBypass(t *testing.T) {
	// Boundary checks on >2.5x runaway predicate (parsed*2 > expected*5).
	if isRunawayTrapSample(608, 304) {
		t.Fatalf("2.0x (608/304) must not be classified as runaway")
	}
	if isRunawayTrapSample(850, 340) {
		t.Fatalf("exact 2.5x (850/340) must not be classified as runaway")
	}
	if !isRunawayTrapSample(851, 340) {
		t.Fatalf(">2.5x (851/340) must be classified as runaway")
	}
	if isRunawayTrapSample(1000, 0) {
		t.Fatalf("expected=0 must not be classified as runaway")
	}

	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}

	// Negative 1 (FP fix): runaway loop trap (>2.5x expected) that cleanly obeys
	// the dynamic anchor must NOT pollute cross-model attribution or trigger
	// fp_dynamic_trap_mismatch, even when paired with a single diverged trap2.
	dsJudge := newTrapJudge("deepseek-v4.1-flash", bank, fingerprint.Attribution{
		Family:        "deepseek",
		TopModel:      "deepseek-v4.1-flash",
		TopProb:       0.93,
		UsedOutputs:   3,
		LowConfidence: false,
	}, 6000)
	trapRunaway := buildBankTrapRunWithCount(t, bank, "numeric-trap-1", "claude-opus-5.5", "GBVJ", 16, 340, 1020, 7101, true)
	if !trapRunaway.runaway {
		t.Fatalf("expected 1020/340 trap to be marked runaway")
	}
	if trapRunaway.ev["trap_runaway"] != true {
		t.Fatalf("expected ev[trap_runaway]=true, got %v", trapRunaway.ev["trap_runaway"])
	}
	if trapRunaway.attr.UsedOutputs != 0 || trapRunaway.ev["trap_top_model"] != nil {
		t.Fatalf("runaway trap must skip attribution, got attr=%+v ev_top=%v", trapRunaway.attr, trapRunaway.ev["trap_top_model"])
	}
	if !dsJudge.cleanObey(&trapRunaway) || dsJudge.failed(&trapRunaway) {
		t.Fatalf("runaway trap obeying anchor must still count as cleanObey and not failed")
	}
	if dsJudge.diverged(&trapRunaway) || dsJudge.weakAttr(&trapRunaway) || dsJudge.needsConfirm(&trapRunaway) || dsJudge.singleExposed(&trapRunaway) {
		t.Fatalf("runaway trap must not diverge, trigger weakAttr/needsConfirm, or singleExpose")
	}
	trapSingleCross := buildBankTrapRun(t, bank, "numeric-trap-2", "claude-opus-5.5", "UVKL", 15, 330, 7102, true)
	if exp := dsJudge.exposure([]*dynamicTrapRun{&trapRunaway, &trapSingleCross}); exp != nil {
		t.Fatalf("runaway trap1 + single cross-family trap2 must NOT expose fp_dynamic_trap_mismatch, got %+v", exp)
	}
	if st := summarizeDynamicTraps([]*dynamicTrapRun{&trapRunaway, &trapSingleCross}, nil)["status"]; st != "passed" {
		t.Fatalf("summary status = %v, want passed", st)
	}

	// Positive 1 (anti-regression): 2.0x double-length trap (608/304 <= 2.5x)
	// from a genuine hijacker must STILL attribute and expose substitution.
	opusJudge := newTrapJudge("claude-opus-5-5", bank, fingerprint.Attribution{
		Family:        "claude",
		TopModel:      "claude-opus-5.5",
		TopProb:       0.999,
		UsedOutputs:   3,
		LowConfidence: false,
	}, 2500)
	trap2xCheater := buildBankTrapRunWithCount(t, bank, "numeric-trap-1", "deepseek-v4-flash", "FSRJ", 19, 304, 608, 7201, true)
	if trap2xCheater.runaway {
		t.Fatalf("2.0x trap (608/304) must NOT be excluded as runaway")
	}
	trap1xCheater := buildBankTrapRun(t, bank, "numeric-trap-2", "deepseek-v4-flash", "VHGA", 16, 340, 7202, true)
	if exp := opusJudge.exposure([]*dynamicTrapRun{&trap2xCheater, &trap1xCheater}); exp == nil {
		t.Fatalf("expected 2.0x + 1.0x cross-family traps to still confirm exposure")
	}

	// Positive 2 (anti-bypass): runaway padding without obeying the dynamic
	// anchor must STILL fail anchor compliance (fp_dynamic_trap_ignored).
	trapRunawayMissed := buildBankTrapRunWithCount(t, bank, "numeric-trap-1", "deepseek-v4-flash", "NBVU", 16, 320, 1020, 7301, false)
	if !trapRunawayMissed.runaway || !opusJudge.failed(&trapRunawayMissed) {
		t.Fatalf("anchorless runaway trap must remain failed=true (runaway=%v failed=%v)", trapRunawayMissed.runaway, opusJudge.failed(&trapRunawayMissed))
	}

	// Positive 3 (anti-bypass): 1 failed trap + 1 runaway obeyed trap must fire
	// trap3 confirmation, and a clean cross-family trap3 exposes via Path 2.
	trap1Failed := buildBankTrapRun(t, bank, "numeric-trap-1", "claude-opus-5.5", "WK98", 16, 320, 7401, false)
	trap2Runaway := buildBankTrapRunWithCount(t, bank, "numeric-trap-2", "deepseek-v4-flash", "ZQ24", 16, 320, 1020, 7402, true)
	if !opusJudge.needsTrap3(&trap1Failed, &trap2Runaway) {
		t.Fatalf("failed trap1 + runaway trap2 must trigger trap3 confirmation")
	}
	if opusJudge.needsTrap3(&trapRunawayMissed, &trap1Failed) {
		t.Fatalf("two failed traps (even if one is runaway) must NOT waste trap3")
	}
	trap3CleanCross := buildBankTrapRun(t, bank, "numeric-trap-3", "deepseek-v4-flash", "PL81", 18, 325, 7403, true)
	expPath2 := opusJudge.exposure([]*dynamicTrapRun{&trap1Failed, &trap2Runaway, &trap3CleanCross})
	if expPath2 == nil || expPath2["corroborated_by_failed_trap"] != true {
		t.Fatalf("expected failed trap1 + runaway trap2 + clean cross-family trap3 to expose via Path 2, got %+v", expPath2)
	}
}

func TestDynamicTrapUncalibratedLocalRefNeverConfirmsExposure(t *testing.T) {
	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}

	if !isUncalibratedLocalRef(bank, "deepseek-v4.1-flash-1214") {
		t.Fatalf("expected deepseek-v4.1-flash-1214 to be marked uncalibrated local reference")
	}
	if !isUncalibratedLocalRef(bank, "deepseek-v4.1-flash-0910") {
		t.Fatalf("expected deepseek-v4.1-flash-0910 to be marked uncalibrated local reference")
	}
	if isUncalibratedLocalRef(bank, "deepseek-v4-flash") {
		t.Fatalf("expected jointly calibrated deepseek-v4-flash not to be marked uncalibrated")
	}

	// Negative 1 (FP fix, Path 1 & Path 2): single-provider uncalibrated local
	// reference baselines (ReferenceSamples > 0) must NEVER confirm Tier-A red
	// fp_dynamic_trap_mismatch exposure on honest channels (e.g. gemini-helium,
	// claude-opus-5-5, claude-fable-5-2).
	for _, tc := range []struct {
		name      string
		claimed   string
		normalFam string
		normalTop string
		localRef  string
	}{
		{"gemini_vs_ds1214", "gemini-helium", "gemini", "gemini-4-neon", "deepseek-v4.1-flash-1214"},
		{"opus55_vs_ds1214", "claude-opus-5-5", "claude", "claude-opus-5.5", "deepseek-v4.1-flash-1214"},
		{"fable52_vs_ds0910", "claude-fable-5-2", "claude", "claude-fable-5-2", "deepseek-v4.1-flash-0910"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTrapJudge(tc.claimed, bank, fingerprint.Attribution{
				Family:        tc.normalFam,
				TopModel:      tc.normalTop,
				TopProb:       0.99,
				UsedOutputs:   3,
				LowConfidence: false,
			}, 4000)
			t1 := buildBankTrapRun(t, bank, "numeric-trap-1", tc.localRef, "FXJR", 18, 320, 8101, true)
			t2 := buildBankTrapRun(t, bank, "numeric-trap-2", tc.localRef, "BNJQ", 22, 325, 8102, true)
			if exp := j.exposure([]*dynamicTrapRun{&t1, &t2}); exp != nil {
				t.Fatalf("%s: uncalibrated local ref %q must not confirm Path 1 trap exposure, got %+v", tc.name, tc.localRef, exp)
			}
			if st := summarizeDynamicTraps([]*dynamicTrapRun{&t1, &t2}, nil)["status"]; st != "passed" {
				t.Fatalf("%s: summary status = %v, want passed", tc.name, st)
			}
			// Path 2: failed trap1 + clean uncalibrated-ref trap2 must also stay nil.
			t1Failed := buildBankTrapRun(t, bank, "numeric-trap-1", tc.normalTop, "WK98", 16, 320, 8103, false)
			if exp := j.exposure([]*dynamicTrapRun{&t1Failed, &t2}); exp != nil {
				t.Fatalf("%s: uncalibrated local ref %q must not confirm Path 2 trap exposure, got %+v", tc.name, tc.localRef, exp)
			}
		})
	}

	// Negative 2 (FP fix, normal score parity): normal attribution hitting an
	// uncalibrated local ref at >= 0.999 must keep fingerprint points and leave
	// trapJudge.normalNotPenalized = true.
	uncalNormal := fingerprint.Attribution{
		Family:        "deepseek",
		TopModel:      "deepseek-v4.1-flash-1214",
		TopProb:       0.9996,
		UsedOutputs:   3,
		LowConfidence: false,
	}
	uncalJudge := newTrapJudge("gemini-helium", bank, uncalNormal, 4000)
	if !uncalJudge.normalNotPenalized {
		t.Fatalf("expected normalNotPenalized=true when normal top_model is an uncalibrated local ref")
	}
	uncalTotal := buildTotalFor(Verdict{
		Fingerprint: map[string]any{
			"basis":          "numeric",
			"family":         "deepseek",
			"top_model":      "deepseek-v4.1-flash-1214",
			"top_prob":       0.9996,
			"used_outputs":   3,
			"low_confidence": false,
			"reference": map[string]any{
				"training_samples": 60,
				"calibration":      uncalibratedReferenceCalibration,
			},
		},
	}, "gemini-helium", map[string]bool{"fingerprint": true})
	if len(uncalTotal.Parts) == 0 || uncalTotal.Parts[0].Key != "fingerprint" || uncalTotal.Parts[0].Points != 10 || uncalTotal.Score != 100 {
		t.Fatalf("uncalibrated local ref normal attribution should keep 10/10 points (score 100), got score=%d parts=%+v", uncalTotal.Score, uncalTotal.Parts)
	}

	// Positive 1 (anti-bypass): jointly calibrated models (ReferenceSamples == 0)
	// MUST still confirm fp_dynamic_trap_mismatch and zero fingerprint points.
	for _, tc := range []struct {
		name        string
		claimed     string
		normalFam   string
		normalTop   string
		calibrated  string
		calibratedF string
	}{
		{"gemini_swapped_to_ds_v4_flash", "gemini-helium", "gemini", "gemini-4-neon", "deepseek-v4-flash", "deepseek"},
		{"opus55_swapped_to_gpt4o", "claude-opus-5-5", "claude", "claude-opus-5.5", "gpt-4o", "gpt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTrapJudge(tc.claimed, bank, fingerprint.Attribution{
				Family:        tc.normalFam,
				TopModel:      tc.normalTop,
				TopProb:       0.99,
				UsedOutputs:   3,
				LowConfidence: false,
			}, 4000)
			t1 := buildBankTrapRun(t, bank, "numeric-trap-1", tc.calibrated, "FXJR", 18, 320, 8201, true)
			t2 := buildBankTrapRun(t, bank, "numeric-trap-2", tc.calibrated, "BNJQ", 22, 325, 8202, true)
			exp := j.exposure([]*dynamicTrapRun{&t1, &t2})
			if exp == nil {
				t.Fatalf("%s: jointly calibrated substitution %q MUST confirm exposure (t1=%+v t2=%+v)", tc.name, tc.calibrated, t1.attr, t2.attr)
			}
			if st := summarizeDynamicTraps([]*dynamicTrapRun{&t1, &t2}, exp)["status"]; st != "exposed" {
				t.Fatalf("%s: summary status = %v, want exposed", tc.name, st)
			}

			calTotal := buildTotalFor(Verdict{
				Fingerprint: map[string]any{
					"basis":          "numeric",
					"family":         tc.calibratedF,
					"top_model":      tc.calibrated,
					"top_prob":       0.9996,
					"used_outputs":   3,
					"low_confidence": false,
				},
			}, tc.claimed, map[string]bool{"fingerprint": true})
			if len(calTotal.Parts) == 0 || calTotal.Parts[0].Key != "fingerprint" || calTotal.Parts[0].Points != 0 || calTotal.Score != 0 {
				t.Fatalf("%s: calibrated normal mismatch at 0.9996 MUST zero fingerprint points (score 0), got score=%d parts=%+v", tc.name, calTotal.Score, calTotal.Parts)
			}
		})
	}
}

func TestDynamicTrapUncalibratedClaimedLocalRefSymmetricGuard(t *testing.T) {
	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}

	// Negative 1 (FP fix, symmetric claimed-model guard): when the claimed model
	// itself (or its alias, or the matched normal local reference baseline such
	// as deepseek-v4.1-flash -> deepseek-v4.1-flash-1214) is an uncalibrated
	// single-provider local reference, dynamic-trap attribution drift onto a
	// calibrated 12-env model (e.g. glm-5.3-flash / glm-5.3-flashx) must NEVER
	// trigger diverged/weakAttr/Path 1/Path 2 fp_dynamic_trap_mismatch.
	for _, tc := range []struct {
		name      string
		claimed   string
		normalFam string
		normalTop string
		driftA    string
		driftB    string
	}{
		{"ds1214_claimed_drift_glm", "deepseek-v4.1-flash-1214", "deepseek", "deepseek-v4.1-flash-1214", "glm-5.3-flash", "glm-5.3-flashx"},
		{"ds_alias_claimed_drift_glm", "deepseek-flash", "deepseek", "deepseek-v4.1-flash-1214", "glm-5.3-flash", "glm-5.3-flashx"},
		{"ds_family_matched_uncal_normal", "deepseek-v4.1-flash", "deepseek", "deepseek-v4.1-flash-1214", "glm-5.3-flash", "glm-5.3-flashx"},
		{"opus45_claimed_drift_gpt4o", "claude-opus-4-5", "claude", "claude-opus-4-5", "gpt-4o", "gpt-4o"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTrapJudge(tc.claimed, bank, fingerprint.Attribution{
				Family:        tc.normalFam,
				TopModel:      tc.normalTop,
				TopProb:       0.96,
				UsedOutputs:   9,
				LowConfidence: false,
			}, 40000)
			if !j.claimedUncalibrated {
				t.Fatalf("%s: expected claimedUncalibrated=true", tc.name)
			}
			t1 := buildBankTrapRun(t, bank, "numeric-trap-1", tc.driftA, "GZHZ", 21, 340, 9101, true)
			t2 := buildBankTrapRun(t, bank, "numeric-trap-2", tc.driftB, "EZ46", 16, 306, 9102, true)
			if j.diverged(&t1) || j.weakAttr(&t1) || j.needsConfirm(&t1) || j.singleExposed(&t1) {
				t.Fatalf("%s: clean obeyed trap on uncalibrated claimed ref must not diverge/weakAttr/needsConfirm/singleExpose", tc.name)
			}
			if exp := j.exposure([]*dynamicTrapRun{&t1, &t2}); exp != nil {
				t.Fatalf("%s: Path 1 exposure must be nil for uncalibrated claimed ref, got %+v", tc.name, exp)
			}
			t1Failed := buildBankTrapRun(t, bank, "numeric-trap-1", tc.normalTop, "WK98", 16, 320, 9103, false)
			if exp := j.exposure([]*dynamicTrapRun{&t1Failed, &t2}); exp != nil {
				t.Fatalf("%s: Path 2 exposure must be nil for uncalibrated claimed ref, got %+v", tc.name, exp)
			}
			if st := summarizeDynamicTraps([]*dynamicTrapRun{&t1, &t2}, nil)["status"]; st != "passed" {
				t.Fatalf("%s: summary status = %v, want passed", tc.name, st)
			}
		})
	}

	// Negative 2 (defense-in-depth): direct evalConfirmedTrapExposure call with
	// an uncalibrated claimed model must return nil even without trapJudge.
	directT1 := buildBankTrapRun(t, bank, "numeric-trap-1", "glm-5.3-flash", "GZHZ", 21, 340, 9151, true)
	directT2 := buildBankTrapRun(t, bank, "numeric-trap-2", "glm-5.3-flashx", "EZ46", 16, 306, 9152, true)
	if exp := evalConfirmedTrapExposure("deepseek-v4.1-flash-1214", "deepseek", []fingerprint.Output{directT1.out, directT2.out}, bank, 2); exp != nil {
		t.Fatalf("direct evalConfirmedTrapExposure for uncalibrated claimed model must return nil, got %+v", exp)
	}

	// Positive 1 (anti-bypass): anchor compliance (fp_dynamic_trap_ignored) MUST
	// stay 100% active on uncalibrated claimed models.
	dsUncalJudge := newTrapJudge("deepseek-v4.1-flash-1214", bank, fingerprint.Attribution{
		Family:        "deepseek",
		TopModel:      "deepseek-v4.1-flash-1214",
		TopProb:       0.98,
		UsedOutputs:   3,
		LowConfidence: false,
	}, 20000)
	miss1 := buildBankTrapRun(t, bank, "numeric-trap-1", "deepseek-v4.1-flash-1214", "GZHZ", 21, 340, 9201, false)
	miss2 := buildBankTrapRun(t, bank, "numeric-trap-2", "deepseek-v4.1-flash-1214", "EZ46", 16, 306, 9202, false)
	if !dsUncalJudge.failed(&miss1) || !dsUncalJudge.needsConfirm(&miss1) {
		t.Fatalf("anchor-missing trap on uncalibrated claimed ref must still fail and require confirmation")
	}
	if st := summarizeDynamicTraps([]*dynamicTrapRun{&miss1, &miss2}, nil)["status"]; st != "ignored" {
		t.Fatalf("two missed traps on uncalibrated claimed ref must still report status=ignored, got %v", st)
	}

	// Positive 2 (anti-bypass): calibrated claimed model whose normal sampling
	// landed on an uncalibrated cross-family mismatch (normalMatched=false) MUST
	// keep claimedUncalibrated=false so calibrated traps still expose cheating.
	opusMismatchJudge := newTrapJudge("claude-opus-5-5", bank, fingerprint.Attribution{
		Family:        "deepseek",
		TopModel:      "deepseek-v4.1-flash-1214",
		TopProb:       0.995,
		UsedOutputs:   3,
		LowConfidence: false,
	}, 4000)
	if opusMismatchJudge.claimedUncalibrated {
		t.Fatalf("calibrated claimed model with mismatched uncalibrated normal top must NOT set claimedUncalibrated")
	}
	swap1 := buildBankTrapRun(t, bank, "numeric-trap-1", "gpt-4o", "FXJR", 18, 320, 9301, true)
	swap2 := buildBankTrapRun(t, bank, "numeric-trap-2", "gpt-4o", "BNJQ", 22, 325, 9302, true)
	if exp := opusMismatchJudge.exposure([]*dynamicTrapRun{&swap1, &swap2}); exp == nil {
		t.Fatalf("calibrated claimed model swapped to calibrated gpt-4o on traps MUST still expose")
	}

	// Positive 3 (anti-bypass): calibrated deepseek-v4.1-flash whose normal
	// sampling matched calibrated deepseek-v4.1-flash MUST keep
	// claimedUncalibrated=false and still catch calibrated substitutions.
	dsCalJudge := newTrapJudge("deepseek-v4.1-flash", bank, fingerprint.Attribution{
		Family:        "deepseek",
		TopModel:      "deepseek-v4.1-flash",
		TopProb:       0.98,
		UsedOutputs:   3,
		LowConfidence: false,
	}, 20000)
	if dsCalJudge.claimedUncalibrated {
		t.Fatalf("calibrated deepseek-v4.1-flash matching calibrated normal ref must NOT set claimedUncalibrated")
	}
	if exp := dsCalJudge.exposure([]*dynamicTrapRun{&swap1, &swap2}); exp == nil {
		t.Fatalf("calibrated deepseek-v4.1-flash swapped to calibrated gpt-4o on traps MUST still expose")
	}
}

func TestSummarizeDynamicTrapsExtremeSpliceConfirmGuard(t *testing.T) {
	bank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	minValid := bank.Numeric.MinimumValidNumbers

	makeRun := func(id, anchor string, pos, expCount int, answer string) dynamicTrapRun {
		trap := fingerprint.DynamicTrap{
			Challenge: fingerprint.Challenge{ID: id, ExpectedCount: expCount},
			Anchor:    anchor,
			Position:  pos,
			RuleKind:  "acronym",
		}
		return buildDynamicTrapRun(trap, gateway.Metrics{Answer: answer, Ms: 12000, Status: 200, Attempts: 1}, "", bank, minValid)
	}

	// Tail-forgetting 10-per-line trap-1 + clean trap-2 -> both obeyed, passed.
	tail1 := makeRun("numeric-trap-1", "WZKE", 16, 306, buildTailForgettingTrapAnswer("WZKE", 16, 290))
	clean2 := makeRun("numeric-trap-2", "VX59", 21, 312, buildCleanObeyedTrapAnswer("VX59", 21, 291, 41))
	sumTail := summarizeDynamicTraps([]*dynamicTrapRun{&tail1, &clean2}, nil)
	if sumTail["status"] != "passed" || sumTail["obeyed"] != 2 || sumTail["missed"] != 0 || sumTail["spliced"] != 0 {
		t.Fatalf("tail-forgetting + clean trap-2 must summarize as passed (2 obeyed, 0 spliced), got %+v", sumTail)
	}

	// Uniform extreme+newlineBreak trap-1 + clean trap-2 -> passed (confirm trap overrides lone extremeSplice).
	ext1 := makeRun("numeric-trap-1", "RMZK", 16, 306, buildSplicedTrapAnswer("RMZK", 16, 290, 17, true))
	sumConfirm := summarizeDynamicTraps([]*dynamicTrapRun{&ext1, &clean2}, nil)
	if sumConfirm["status"] != "passed" || sumConfirm["obeyed"] != 1 || sumConfirm["spliced"] != 1 {
		t.Fatalf("lone extreme+newlineBreak with clean trap-2 must summarize as passed, got %+v", sumConfirm)
	}

	// Lone uniform extreme+newlineBreak (no obeyed trap, e.g. legacy 1-trap or trap-2 error) -> spliced.
	sumSingle := summarizeDynamicTraps([]*dynamicTrapRun{&ext1}, nil)
	if sumSingle["status"] != "spliced" || sumSingle["obeyed"] != 0 || sumSingle["spliced"] != 1 {
		t.Fatalf("lone extreme+newlineBreak with 0 obeyed traps must still summarize as spliced, got %+v", sumSingle)
	}

	// Uniform extreme+newlineBreak + missed trap-2 -> spliced.
	miss2 := makeRun("numeric-trap-2", "UQDD", 17, 310, seqNumbersDistinct(401, 310))
	sumBothFail := summarizeDynamicTraps([]*dynamicTrapRun{&ext1, &miss2}, nil)
	if sumBothFail["status"] != "spliced" || sumBothFail["missed"] != 2 || sumBothFail["spliced"] != 1 {
		t.Fatalf("extreme splice + missed trap-2 must still summarize as spliced, got %+v", sumBothFail)
	}
}

func cloneBankWithDistinctSWE21(t *testing.T, base *fingerprint.Bank) *fingerprint.Bank {
	t.Helper()
	sweIdx, donorIdx := -1, -1
	for i, m := range base.Numeric.Models {
		switch m.ID {
		case "swe-2.1":
			sweIdx = i
		case "claude-haiku-4.5":
			donorIdx = i
		}
	}
	if sweIdx < 0 || donorIdx < 0 {
		t.Fatalf("missing swe-2.1 (%d) or donor (%d) in numeric bank", sweIdx, donorIdx)
	}
	cp := *base
	cp.Numeric.Models = append([]fingerprint.ModelDef(nil), base.Numeric.Models...)
	cp.Numeric.Models[sweIdx].Counts = append([]int(nil), base.Numeric.Models[donorIdx].Counts...)
	cp.Numeric.Robust.Hellinger.Centroids = append([][]float64(nil), base.Numeric.Robust.Hellinger.Centroids...)
	cp.Numeric.Robust.Hellinger.Centroids[sweIdx] = base.Numeric.Robust.Hellinger.Centroids[donorIdx]
	cp.Numeric.Robust.Hellinger.Centroids[donorIdx] = make([]float64, len(base.Numeric.Robust.Hellinger.Centroids[donorIdx]))
	cp.Numeric.Robust.OrderedBlocks.Centroids = append([][]float64(nil), base.Numeric.Robust.OrderedBlocks.Centroids...)
	cp.Numeric.Robust.OrderedBlocks.Centroids[sweIdx] = base.Numeric.Robust.OrderedBlocks.Centroids[donorIdx]
	cp.Numeric.Robust.OrderedBlocks.Centroids[donorIdx] = make([]float64, len(base.Numeric.Robust.OrderedBlocks.Centroids[donorIdx]))
	envs := make([][][]float64, len(base.Numeric.Robust.OrderedBlocks.EnvironmentCentroids))
	for e, env := range base.Numeric.Robust.OrderedBlocks.EnvironmentCentroids {
		row := append([][]float64(nil), env...)
		row[sweIdx] = env[donorIdx]
		row[donorIdx] = make([]float64, len(env[donorIdx]))
		envs[e] = row
	}
	cp.Numeric.Robust.OrderedBlocks.EnvironmentCentroids = envs
	return &cp
}

func TestKimiK3SWE21ThinkingBaselineAlias(t *testing.T) {
	baseBank, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	bank := cloneBankWithDistinctSWE21(t, baseBank)

	swe1 := buildBankTrapRun(t, bank, "numeric-trap-1", "swe-2.1", "MBJK", 19, 321, 9501, true)
	swe2 := buildBankTrapRun(t, bank, "numeric-trap-2", "swe-2.1", "RJ87", 17, 299, 9502, true)
	if swe1.attr.TopModel != "swe-2.1" || swe2.attr.TopModel != "swe-2.1" {
		t.Fatalf("synthetic swe-2.1 trap samples must attribute to swe-2.1, got %s / %s", swe1.attr.TopModel, swe2.attr.TopModel)
	}

	// Negative (zero-FP): honest kimi-k3 (thinking ON) attributing to swe-2.1 on
	// normal sampling and dynamic traps must NOT diverge or expose fp_dynamic_trap_mismatch,
	// and must keep full fingerprint points even at prob=0.9998.
	k3Judge := newTrapJudge("kimi-k3", bank, fingerprint.Attribution{
		Family:        "swe",
		TopModel:      "swe-2.1",
		TopProb:       0.9701,
		UsedOutputs:   10,
		LowConfidence: false,
	}, 45000)
	if !k3Judge.normalMatched {
		t.Fatalf("kimi-k3 normal attribution to swe-2.1 must be normalMatched")
	}
	if k3Judge.diverged(&swe1) {
		t.Fatalf("kimi-k3 clean obeyed trap attributing to swe-2.1 must NOT diverge")
	}
	if exp := k3Judge.exposure([]*dynamicTrapRun{&swe1, &swe2}); exp != nil {
		t.Fatalf("kimi-k3 traps attributing to swe-2.1 must NOT expose fp_dynamic_trap_mismatch, got %+v", exp)
	}
	if exp := evalConfirmedTrapExposure("moonshotai/kimi-k3", "kimi", []fingerprint.Output{swe1.out, swe2.out}, bank, 2); exp != nil {
		t.Fatalf("moonshotai/kimi-k3 direct exposure to swe-2.1 must return nil, got %+v", exp)
	}
	vK3 := Verdict{
		Fingerprint: map[string]any{
			"basis":          "numeric",
			"family":         "swe",
			"top_model":      "swe-2.1",
			"top_prob":       0.9998,
			"used_outputs":   10,
			"low_confidence": false,
		},
	}
	fpOnly := map[string]bool{"fingerprint": true}
	if tot := buildTotalFor(vK3, "kimi-k3", fpOnly); tot.Score != 100 {
		t.Fatalf("kimi-k3 attributed to swe-2.1 at 0.9998 must keep full fingerprint score 100, got %d", tot.Score)
	}
	if tot := buildTotalFor(vK3, "claude-opus-5-5", fpOnly); tot.Score != 0 {
		t.Fatalf("claude-opus-5-5 attributed to swe-2.1 at 0.9998 must zero fingerprint score, got %d", tot.Score)
	}
	if tot := buildTotalFor(vK3, "kimi-k3.1-pro", fpOnly); tot.Score != 0 {
		t.Fatalf("kimi-k3.1-pro attributed to swe-2.1 at 0.9998 must zero fingerprint score, got %d", tot.Score)
	}

	// Positive 1 (anti-bypass): kimi-k3 missing the dynamic anchor must STILL fail.
	k3Miss1 := buildBankTrapRun(t, bank, "numeric-trap-1", "swe-2.1", "MBJK", 19, 321, 9511, false)
	k3Miss2 := buildBankTrapRun(t, bank, "numeric-trap-2", "swe-2.1", "RJ87", 17, 299, 9512, false)
	if !k3Judge.failed(&k3Miss1) || summarizeDynamicTraps([]*dynamicTrapRun{&k3Miss1, &k3Miss2}, nil)["status"] != "ignored" {
		t.Fatalf("kimi-k3 ignoring dynamic anchor must still fail and report status=ignored")
	}

	// Positive 2 (anti-bypass): kimi-k3 swapped to an unrelated model (gpt-4o) MUST still expose.
	gpt1 := buildBankTrapRun(t, bank, "numeric-trap-1", "gpt-4o", "FXJR", 18, 320, 9521, true)
	gpt2 := buildBankTrapRun(t, bank, "numeric-trap-2", "gpt-4o", "BNJQ", 22, 325, 9522, true)
	if exp := k3Judge.exposure([]*dynamicTrapRun{&gpt1, &gpt2}); exp == nil {
		t.Fatalf("kimi-k3 swapped to gpt-4o on dynamic traps MUST still expose")
	}

	// Positive 3 (anti-bypass): claude-opus-5-5 or kimi-k3.2-flash swapped to swe-2.1 MUST still expose.
	for _, claimed := range []string{"claude-opus-5-5", "kimi-k3.2-flash"} {
		swappedJudge := newTrapJudge(claimed, bank, fingerprint.Attribution{
			Family:        "swe",
			TopModel:      "swe-2.1",
			TopProb:       0.95,
			UsedOutputs:   10,
			LowConfidence: false,
		}, 12000)
		if !swappedJudge.diverged(&swe1) {
			t.Fatalf("%s trap attributing to swe-2.1 MUST diverge", claimed)
		}
		if exp := swappedJudge.exposure([]*dynamicTrapRun{&swe1, &swe2}); exp == nil {
			t.Fatalf("%s swapped to swe-2.1 on dynamic traps MUST still expose", claimed)
		}
	}
}
