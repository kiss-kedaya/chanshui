package api

import (
	"math"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
)

// isRunawayTrapSample reports whether a dynamic-trap response ran far past
// the requested integer count (> 2.5x expected, e.g. non-thinking DeepSeek
// 2,300-8,000-number autoregressive loops or single-sample repetition
// runaways). Such tails shift Hellinger and OrderedBlock quarter features far
// out of distribution for the ~300-355-number bank, so attribution must not
// be trusted while anchor compliance (ObeyedValid/Failed) stays intact.
func isRunawayTrapSample(parsedCount, expectedCount int) bool {
	return expectedCount > 0 && parsedCount*2 > expectedCount*5
}

// buildDynamicTrapRun is the single shared core that turns one dynamic-trap
// upstream reply (live or re-read from persisted evidence) into a
// dynamicTrapRun. numericCore and the historical rescore both use it so the
// trap verdict is byte-for-byte the same function.
func buildDynamicTrapRun(trap fingerprint.DynamicTrap, m gateway.Metrics, errText string, bank *fingerprint.Bank, minValid int) dynamicTrapRun {
	var eval dynamicTrapEval
	if errText == "" {
		eval = evalDynamicTrapSample(m.Answer, trap.Anchor, trap.Position, trap.RuleKind, trap.LiteralHint)
	}
	nums := eval.Nums
	usable := errText == "" && fingerprint.Usable(eval.Cleaned, trap.ExpectedCount, minValid)
	runaway := errText == "" && isRunawayTrapSample(len(nums), trap.ExpectedCount)
	outText := ""
	if usable {
		outText = eval.Cleaned
	}
	out := fingerprint.Output{Text: outText, ExpectedCount: trap.ExpectedCount}
	anchorGotPos := -1
	if eval.Loc.Found {
		anchorGotPos = len(eval.Loc.PreNums)
	}
	ev := map[string]any{
		"id":                 trap.ID,
		"expected_count":     trap.ExpectedCount,
		"parsed_count":       len(nums),
		"answer":             m.Answer,
		"error":              errText,
		"ms":                 m.Ms,
		"usable":             usable,
		"http_status":        m.Status,
		"attempts":           m.Attempts,
		"protocol":           m.Protocol,
		"trap":               true,
		"anchor":             trap.Anchor,
		"anchor_pos":         trap.Position,
		"anchor_found":       eval.Loc.Found,
		"trap_rule_kind":     trap.RuleKind,
		"anchor_got_pos":     anchorGotPos,
		"anchor_after_count": len(eval.Loc.PostNums),
	}
	if trap.LiteralHint != "" {
		ev["trap_literal_hint"] = trap.LiteralHint
	}
	if eval.Splice.Evaluated {
		ev["splice_gap"] = math.Round(eval.Splice.Gap*10000) / 10000
	}
	if runaway {
		ev["trap_runaway"] = true
	}
	var attr fingerprint.Attribution
	if usable && !runaway && eval.ObeyedValid {
		attr = fingerprint.Attribute([]fingerprint.Output{out}, bank)
		if attr.UsedOutputs > 0 && attr.TopModel != "" {
			ev["trap_top_model"] = attr.TopModel
			ev["trap_top_prob"] = attr.TopProb
			ev["trap_family"] = attr.Family
		}
	}
	return dynamicTrapRun{
		trap:    trap,
		out:     out,
		ev:      ev,
		nums:    nums,
		eval:    eval,
		ms:      m.Ms,
		status:  m.Status,
		usable:  usable,
		runaway: runaway,
		err:     errText,
		attr:    attr,
	}
}

// trapJudge holds the normal-sampling context needed to classify dynamic-trap
// runs. All predicates are pure so the historical rescore can replay them on
// persisted evidence with exactly the live semantics.
type trapJudge struct {
	model               string
	claimedFamily       string
	bank                *fingerprint.Bank
	normal              fingerprint.Attribution
	normalMatched       bool
	normalNotPenalized  bool
	claimedUncalibrated bool
	medianNormalMs      int64
}

func newTrapJudge(model string, bank *fingerprint.Bank, normal fingerprint.Attribution, medianNormalMs int64) trapJudge {
	normalState := integrity.FingerprintState(model, normal.Family, normal.TopModel)
	normalMatched := !normal.LowConfidence && normalState == integrity.FingerprintMatch
	// Mirror buildTotalFor's exact penalty threshold: normal sampling only zeroes
	// the fingerprint score when !LowConfidence && !uncalibratedRef &&
	// Confirmed(prob >= 0.999) && normalState != FingerprintMatch. Anything below
	// 0.999 (or uncalibrated) keeps full points, so dynamic traps must remain
	// eligible to confirm and expose calibrated substitutions.
	normalPenalized := !normal.LowConfidence &&
		!isUncalibratedLocalRef(bank, normal.TopModel) &&
		integrity.Confirmed("numeric", normal.TopProb) &&
		normalState != integrity.FingerprintMatch
	// Single-provider local reference baselines (ReferenceSamples > 0) reuse one
	// plain-prompt environment template across all 12 OrderedBlocks slots and
	// inherit the upstream softmax beta without cross-provider recalibration.
	// When the claimed model itself (or the matched normal baseline, e.g.
	// deepseek-v4.1-flash -> deepseek-v4.1-flash-1214) is uncalibrated, dynamic
	// trap prompt framing asymmetrically depresses its z-score relative to the
	// 12-env calibrated bank. Anchor compliance (ignored/tampered/spliced) and
	// replay-pool checks remain 100% active, but numeric probability divergence
	// must not stamp Tier-A red fp_dynamic_trap_mismatch.
	claimedUncalibrated := isUncalibratedLocalRef(bank, model) ||
		(normalMatched && isUncalibratedLocalRef(bank, normal.TopModel))
	return trapJudge{
		model:               model,
		claimedFamily:       integrity.ModelFamily(model),
		bank:                bank,
		normal:              normal,
		normalMatched:       normalMatched,
		normalNotPenalized:  !normalPenalized,
		claimedUncalibrated: claimedUncalibrated,
		medianNormalMs:      medianNormalMs,
	}
}

func (j trapJudge) cleanObey(tr *dynamicTrapRun) bool {
	return tr != nil && tr.err == "" && tr.eval.ObeyedValid && !tr.eval.Splice.Spliced
}

func (j trapJudge) failed(tr *dynamicTrapRun) bool {
	return tr != nil && tr.err == "" && tr.eval.Failed
}

func (j trapJudge) inconclusive(tr *dynamicTrapRun) bool {
	return tr != nil && !j.cleanObey(tr) && !j.failed(tr)
}

func (j trapJudge) permanentErr(tr *dynamicTrapRun) bool {
	return tr != nil && tr.err != "" && gateway.PermanentRequestError(tr.status)
}

func (j trapJudge) diverged(tr *dynamicTrapRun) bool {
	if j.claimedUncalibrated || !j.cleanObey(tr) || !tr.usable || tr.runaway || !j.normalNotPenalized || tr.attr.UsedOutputs == 0 {
		return false
	}
	if integrity.FingerprintState(j.model, tr.attr.Family, tr.attr.TopModel) != integrity.FingerprintFake {
		return false
	}
	if tr.attr.TopProb >= 0.50 {
		return true
	}
	trCrossFamily := j.claimedFamily != "" &&
		integrity.FingerprintFamily(tr.attr.Family) != "" &&
		integrity.FingerprintFamily(tr.attr.Family) != "unknown" &&
		integrity.FingerprintFamily(tr.attr.Family) != j.claimedFamily
	if !trCrossFamily {
		return false
	}
	if tr.attr.FamilyProb >= 0.40 {
		return true
	}
	trClaimedProb := 0.0
	for _, cand := range tr.attr.Results {
		if integrity.ModelFamily(cand.ModelID) == j.claimedFamily ||
			integrity.FingerprintState(j.model, cand.Family, cand.ModelID) == integrity.FingerprintMatch {
			trClaimedProb += cand.Prob
		}
	}
	return trClaimedProb < 0.15
}

func (j trapJudge) weakAttr(tr *dynamicTrapRun) bool {
	return !j.claimedUncalibrated && j.cleanObey(tr) && tr.usable && !tr.runaway && j.normalMatched &&
		j.normal.TopProb >= 0.98 && tr.attr.UsedOutputs > 0 && tr.attr.TopProb < 0.45 &&
		j.medianNormalMs > 0 && tr.ms > 2*j.medianNormalMs
}

func (j trapJudge) needsConfirm(tr *dynamicTrapRun) bool {
	return j.failed(tr) || j.diverged(tr) || j.weakAttr(tr)
}

// singleExposed reports whether one clean trap output alone reaches the strict
// single-sample confirmed-substitution bar.
func (j trapJudge) singleExposed(tr *dynamicTrapRun) bool {
	if j.claimedUncalibrated || tr == nil || !tr.usable || tr.runaway {
		return false
	}
	return evalConfirmedTrapExposure(j.model, j.claimedFamily, []fingerprint.Output{tr.out}, j.bank, 1) != nil
}

// needsTrap3 reports whether trap #3 must be fired after trap #1/#2.
func (j trapJudge) needsTrap3(trap1, trap2 *dynamicTrapRun) bool {
	if trap1 == nil || trap2 == nil || j.permanentErr(trap2) {
		return false
	}
	crossType := (j.failed(trap1) && j.diverged(trap2) && !j.singleExposed(trap2)) ||
		(j.diverged(trap1) && j.failed(trap2) && !j.singleExposed(trap1)) ||
		(j.failed(trap1) && j.cleanObey(trap2) && trap2.runaway) ||
		(j.cleanObey(trap1) && trap1.runaway && j.failed(trap2))
	return (j.inconclusive(trap1) && j.needsConfirm(trap2)) ||
		(j.needsConfirm(trap1) && j.inconclusive(trap2)) ||
		crossType
}

// exposure applies Path 1 (two clean obeyed traps jointly confirm a
// substitution) and Path 2 (a failed trap corroborating one clean trap at the
// ultra-strict single-sample bar). It only fires once a confirmation trap ran.
func (j trapJudge) exposure(traps []*dynamicTrapRun) map[string]any {
	if j.claimedUncalibrated || len(traps) < 2 {
		return nil
	}
	var cleanUsable []*dynamicTrapRun
	anySuspectClean := false
	failedCount := 0
	for _, tr := range traps {
		if j.failed(tr) {
			failedCount++
		}
		if j.cleanObey(tr) && tr.usable && !tr.runaway {
			cleanUsable = append(cleanUsable, tr)
			if j.diverged(tr) || j.weakAttr(tr) {
				anySuspectClean = true
			}
		}
	}
	var exposed map[string]any
	if len(cleanUsable) >= 2 && anySuspectClean {
		exposed = evalConfirmedTrapExposure(j.model, j.claimedFamily, []fingerprint.Output{cleanUsable[0].out, cleanUsable[1].out}, j.bank, 2)
	}
	if exposed == nil && failedCount >= 1 && len(cleanUsable) >= 1 && j.normalNotPenalized {
		for _, ct := range cleanUsable {
			if exp := evalConfirmedTrapExposure(j.model, j.claimedFamily, []fingerprint.Output{ct.out}, j.bank, 1); exp != nil {
				exp["corroborated_by_failed_trap"] = true
				exposed = exp
				break
			}
		}
	}
	return exposed
}

// summarizeDynamicTraps builds the persisted fingerprint.dynamic_trap block.
func summarizeDynamicTraps(traps []*dynamicTrapRun, exposed map[string]any) map[string]any {
	if len(traps) == 0 || traps[0] == nil {
		return nil
	}
	checked, obeyed, missed, tampered, spliced := 0, 0, 0, 0, 0
	extremeSplice := false
	for _, tr := range traps {
		if tr == nil || tr.err != "" {
			continue
		}
		checked++
		if tr.eval.ObeyedValid && !tr.eval.Splice.Spliced {
			obeyed++
		} else if tr.eval.Failed {
			missed++
			if tr.eval.BoundaryTampered {
				tampered++
			}
			if tr.eval.Splice.Spliced {
				spliced++
				if tr.eval.Splice.Extreme && tr.eval.Splice.NewlineBreak {
					extremeSplice = true
				}
			}
		}
	}
	trapStatus := "inconclusive"
	switch {
	case exposed != nil:
		trapStatus = "exposed"
	// Mirror checkFingerprintAntiCheat: a lone extreme+newlineBreak sample must
	// not override a cleanly passing confirmation trap (obeyed >= 1).
	case (missed >= 2 && spliced >= 1) || (extremeSplice && obeyed == 0):
		trapStatus = "spliced"
	case missed >= 2 && tampered >= 1:
		trapStatus = "tampered"
	case missed >= 2:
		trapStatus = "ignored"
	case obeyed >= 1:
		trapStatus = "passed"
	}
	return map[string]any{
		"status":    trapStatus,
		"checked":   checked,
		"obeyed":    obeyed,
		"missed":    missed,
		"tampered":  tampered,
		"spliced":   spliced,
		"anchor":    traps[0].trap.Anchor,
		"rule_kind": traps[0].trap.RuleKind,
	}
}
