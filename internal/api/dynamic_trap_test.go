package api

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func buildBankTrapRun(t *testing.T, bank *fingerprint.Bank, id, modelID, anchor string, pos, count int, seed int64, includeAnchor bool) dynamicTrapRun {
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
	nums := make([]string, count)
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
		Challenge: fingerprint.Challenge{ID: id, ExpectedCount: count},
		Anchor:    anchor,
		Position:  pos,
		RuleKind:  "acronym",
	}
	return buildDynamicTrapRun(trap, gateway.Metrics{Answer: answer, Ms: 9200, Status: 200, Attempts: 1, Protocol: "messages"}, "", bank, bank.Numeric.MinimumValidNumbers)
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
