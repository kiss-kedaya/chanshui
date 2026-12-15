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

	// Positive 1: trap1 obeys anchor cleanly but attributes to cross-family deepseek-v4-flash -> must trigger trap2.
	trap1Cross := buildBankTrapRun(t, bank, "numeric-trap-1", "deepseek-v4-flash", "FXJR", 18, 320, 5201, true)
	if !judge.diverged(&trap1Cross) || !judge.needsConfirm(&trap1Cross) {
		t.Fatalf("expected diverged+needsConfirm on cross-family trap1 when normal is unpenalized [0.60, 0.999): attr=%+v", trap1Cross.attr)
	}

	// Positive 2: two clean cross-family traps confirm exposure.
	trap2Cross := buildBankTrapRun(t, bank, "numeric-trap-2", "deepseek-v4-flash", "BNJQ", 22, 325, 5202, true)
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
