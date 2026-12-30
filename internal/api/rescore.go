package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/pelican"
	"github.com/kiss-kedaya/chanshui/internal/stealthsession"
	"github.com/kiss-kedaya/chanshui/internal/thinking"
)

const (
	// RescoreVersion identifies this historical rescore pass. It is recorded
	// in verdict_json.rescore.version because scoring_version strings were
	// reused across several releases.
	RescoreVersion   = "2026-12-15-r1"
	rescoreMarkerKey = "rescore_2026_12_15_r1"

	RescoreModeAntiCheat = "anticheat"
	RescoreModeFull      = "full"
)

var (
	// DeepSeek numeric probes before v0.1.116 forced reasoning_effort=none,
	// which made honest models fall into runaway repeating loops. Those
	// loops are indistinguishable from static-array replay by structure
	// alone, so these codes need independent corroboration for that era.
	deepseekLoopEraCutoff      = "2026-12-14T14:10:00Z"
	deepseekLoopEraUnreliable  = []string{"fp_cyclic_wrap", "fp_static_replay", "fp_block_rotation_replay", "fp_fixed_count"}
	deepseekLoopEraCorroborate = []string{"fp_impossible_speed", "fp_replay_error", "fingerprint_replay_pool"}
	// Reports produced before v0.1.122 went live never fired a confirmation
	// trap when trap-1 merely contained the anchor.
	legacySingleTrapCutoff = "2026-12-14T21:30:00Z"
	// Reports produced before v0.1.172 went live truncated verbose upstream
	// errors at 280 runes in safeDetail without preserving "(request id: ...)".
	legacySafeDetailCutoff = "2026-12-23T01:40:00Z"
)

var pelicanBindingFlagCodes = map[string]bool{
	"missing_kline_binding":   true,
	"missing_dynamic_code":    true,
	"caption_only_binding":    true,
	"cross_turn_number_drift": true,
}

// RescoreOptions controls one historical rescore pass.
type RescoreOptions struct {
	Mode             string
	Apply            bool
	Statuses         []string
	Limit            int
	ReportID         string
	SinceID          int64
	UntilID          int64
	Chunk            int
	LegacySingleTrap bool
	Out              io.Writer
	Now              time.Time
}

// RescoreDiff is one row's before/after record written to the JSONL report.
type RescoreDiff struct {
	ID            int64             `json:"id"`
	ReportID      string            `json:"report_id"`
	Model         string            `json:"model"`
	CreatedAt     string            `json:"created_at"`
	Source        string            `json:"source"`
	Status        string            `json:"status"`
	Decision      string            `json:"decision"`
	SkipReason    string            `json:"skip_reason,omitempty"`
	OldScore      *int              `json:"old_score,omitempty"`
	ReplayScore   *int              `json:"replay_score,omitempty"`
	NewScore      *int              `json:"new_score,omitempty"`
	Drift         bool              `json:"drift,omitempty"`
	OldSignals    []string          `json:"old_signals,omitempty"`
	Added         []string          `json:"added,omitempty"`
	Removed       []string          `json:"removed,omitempty"`
	AddedSignals  []AntiCheatSignal `json:"added_signals,omitempty"`
	EraSuppressed []string          `json:"era_suppressed,omitempty"`
	TrapBefore    string            `json:"trap_before,omitempty"`
	TrapAfter     string            `json:"trap_after,omitempty"`
	PelicanChange []string          `json:"pelican_change,omitempty"`
}

// RescoreStats summarizes a pass.
type RescoreStats struct {
	Mode           string         `json:"mode"`
	Apply          bool           `json:"apply"`
	Scanned        int            `json:"scanned"`
	Skipped        map[string]int `json:"skipped"`
	Unchanged      int            `json:"unchanged"`
	Changed        int            `json:"changed"`
	Applied        int            `json:"applied"`
	Drift          int            `json:"drift_rows"`
	DriftWritten   int            `json:"drift_written"`
	ScoreDown      int            `json:"score_down"`
	ScoreUp        int            `json:"score_up"`
	NewlyFlagged   int            `json:"newly_flagged"`
	Rehabilitated  int            `json:"rehabilitated"`
	PelicanTouched int            `json:"pelican_touched"`
	TrapRebuilt    int            `json:"trap_rebuilt"`
	AddedByCode    map[string]int `json:"added_by_code"`
	RemovedByCode  map[string]int `json:"removed_by_code"`
	DeltaHistogram map[string]int `json:"delta_histogram"`
	TopDown        []RescoreDiff  `json:"top_down"`
	TopUp          []RescoreDiff  `json:"top_up"`
}

type rescoreBlock struct {
	Version            string   `json:"version"`
	At                 string   `json:"at"`
	Mode               string   `json:"mode"`
	FromScore          *int     `json:"from_score,omitempty"`
	FromScoringVersion string   `json:"from_scoring_version"`
	FromSignals        []string `json:"from_signals"`
	ToScore            *int     `json:"to_score,omitempty"`
	Added              []string `json:"added"`
	Removed            []string `json:"removed"`
}

type rescorer struct {
	srv   *Server
	store *history.Store
	bank  *fingerprint.Bank
	opts  RescoreOptions
	now   time.Time
}

// newRescoreServer builds a worker-less Server that only carries the store and
// the exact fingerprint bank (embedded + cached sync + custom references) the
// live service would use.
func newRescoreServer(store *history.Store) (*Server, error) {
	b, err := fingerprint.LoadBank()
	if err != nil {
		return nil, err
	}
	s := &Server{store: store, bank: b, ctx: context.Background()}
	s.loadCachedBank()
	return s, nil
}

// RunRescore re-evaluates historical completed reports against the current
// anti-cheat and scoring code. Without opts.Apply nothing is written.
func RunRescore(ctx context.Context, store *history.Store, opts RescoreOptions) (*RescoreStats, error) {
	if store == nil {
		return nil, fmt.Errorf("rescore: nil store")
	}
	if opts.Mode != RescoreModeFull {
		opts.Mode = RescoreModeAntiCheat
	}
	if opts.Chunk <= 0 {
		opts.Chunk = 100
	}
	if len(opts.Statuses) == 0 {
		opts.Statuses = []string{"done", "partial"}
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	srv, err := newRescoreServer(store)
	if err != nil {
		return nil, err
	}
	r := &rescorer{srv: srv, store: store, bank: srv.currentBank(), opts: opts, now: opts.Now}
	stats := &RescoreStats{
		Mode:           opts.Mode,
		Apply:          opts.Apply,
		Skipped:        map[string]int{},
		AddedByCode:    map[string]int{},
		RemovedByCode:  map[string]int{},
		DeltaHistogram: map[string]int{},
	}
	var enc *json.Encoder
	if opts.Out != nil {
		enc = json.NewEncoder(opts.Out)
		enc.SetEscapeHTML(false)
	}
	var downs, ups []RescoreDiff
	afterID := opts.SinceID
	for {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		batchLimit := opts.Chunk
		if opts.Limit > 0 && opts.Limit-stats.Scanned < batchLimit {
			batchLimit = opts.Limit - stats.Scanned
		}
		if batchLimit <= 0 {
			break
		}
		rows, err := store.ListRescoreCandidates(ctx, afterID, opts.UntilID, batchLimit, opts.ReportID, opts.Statuses)
		if err != nil {
			return stats, err
		}
		if len(rows) == 0 {
			break
		}
		var updates []history.RescoreUpdate
		for _, row := range rows {
			afterID = row.ID
			stats.Scanned++
			upd, diff := r.rescoreRow(ctx, row)
			switch diff.Decision {
			case "skip":
				stats.Skipped[diff.SkipReason]++
			case "unchanged":
				stats.Unchanged++
			default:
				stats.Changed++
			}
			if diff.Drift {
				stats.Drift++
				if diff.Decision == "write" {
					stats.DriftWritten++
				}
			}
			if diff.Decision == "write" {
				if upd.PelicanTouch {
					stats.PelicanTouched++
				}
				if diff.TrapBefore != diff.TrapAfter {
					stats.TrapRebuilt++
				}
				for _, c := range diff.Added {
					stats.AddedByCode[c]++
				}
				for _, c := range diff.Removed {
					stats.RemovedByCode[c]++
				}
				if len(diff.Removed) > 0 {
					stats.Rehabilitated++
				}
				if len(diff.OldSignals) == 0 && len(diff.Added) > 0 {
					stats.NewlyFlagged++
				}
				if diff.OldScore != nil && diff.NewScore != nil {
					delta := *diff.NewScore - *diff.OldScore
					stats.DeltaHistogram[deltaBucket(delta)]++
					if delta < 0 {
						stats.ScoreDown++
						downs = append(downs, diff)
					} else if delta > 0 {
						stats.ScoreUp++
						ups = append(ups, diff)
					}
				}
				updates = append(updates, upd)
			}
			if enc != nil && diff.Decision != "unchanged" {
				_ = enc.Encode(diff)
			}
		}
		if opts.Apply && len(updates) > 0 {
			n, err := store.ApplyRescoreBatch(context.WithoutCancel(ctx), updates)
			if err != nil {
				return stats, err
			}
			stats.Applied += n
		}
		if len(rows) < batchLimit {
			break
		}
	}
	sort.SliceStable(downs, func(i, j int) bool { return scoreDelta(downs[i]) < scoreDelta(downs[j]) })
	sort.SliceStable(ups, func(i, j int) bool { return scoreDelta(ups[i]) > scoreDelta(ups[j]) })
	stats.TopDown = trimDiffs(downs, 20)
	stats.TopUp = trimDiffs(ups, 20)
	if opts.Apply && opts.ReportID == "" && opts.Limit <= 0 && opts.SinceID <= 0 && opts.UntilID <= 0 {
		_ = store.SaveRescoreMarker(context.WithoutCancel(ctx), rescoreMarkerKey+"_"+opts.Mode, map[string]any{
			"version": RescoreVersion, "at": r.now.Format(time.RFC3339),
			"scanned": stats.Scanned, "changed": stats.Changed, "applied": stats.Applied,
		})
	}
	return stats, nil
}

func scoreDelta(d RescoreDiff) int {
	if d.OldScore == nil || d.NewScore == nil {
		return 0
	}
	return *d.NewScore - *d.OldScore
}

func trimDiffs(in []RescoreDiff, n int) []RescoreDiff {
	if len(in) > n {
		in = in[:n]
	}
	out := make([]RescoreDiff, len(in))
	for i, d := range in {
		d.AddedSignals = nil
		out[i] = d
	}
	return out
}

func deltaBucket(d int) string {
	switch {
	case d <= -50:
		return "<=-50"
	case d <= -20:
		return "-49..-20"
	case d <= -10:
		return "-19..-10"
	case d <= -5:
		return "-9..-5"
	case d < 0:
		return "-4..-1"
	case d == 0:
		return "0"
	case d < 5:
		return "+1..+4"
	case d < 10:
		return "+5..+9"
	default:
		return ">=+10"
	}
}

func signalCodes(ac *AntiCheatVerdict) []string {
	if ac == nil {
		return []string{}
	}
	out := make([]string, 0, len(ac.Signals))
	for _, s := range ac.Signals {
		out = append(out, s.Code)
	}
	sort.Strings(out)
	return out
}

func diffCodes(a, b []string) (added, removed []string) {
	inA := map[string]bool{}
	for _, c := range a {
		inA[c] = true
	}
	inB := map[string]bool{}
	for _, c := range b {
		inB[c] = true
		if !inA[c] {
			added = append(added, c)
		}
	}
	for _, c := range a {
		if !inB[c] {
			removed = append(removed, c)
		}
	}
	return added, removed
}

func penalizedKey(ac *AntiCheatVerdict) string {
	if ac == nil {
		return ""
	}
	parts := append([]string(nil), ac.PenalizedParts...)
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func jsonEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

func intPtr(v int) *int { return &v }

// rescoreRow is the pure per-row core: it never writes, it returns the update
// to apply (when Decision == "write") and the diff record.
func (r *rescorer) rescoreRow(ctx context.Context, row history.RescoreRow) (history.RescoreUpdate, RescoreDiff) {
	diff := RescoreDiff{ID: row.ID, ReportID: row.ReportID, Model: row.Model, CreatedAt: row.CreatedAt, Source: row.Source, Status: row.Status, OldScore: row.TotalScore}
	skip := func(reason string) (history.RescoreUpdate, RescoreDiff) {
		diff.Decision, diff.SkipReason = "skip", reason
		return history.RescoreUpdate{}, diff
	}
	if row.ReportID == "" || len(row.Verdict) == 0 {
		return skip("empty")
	}
	raw := row.Verdict
	if reconciled, _, changed := reconcileGPTVerdictJSON(row.Model, raw); changed {
		raw = reconciled
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return skip("bad_json")
	}
	var v Verdict
	if err := json.Unmarshal(raw, &v); err != nil {
		return skip("bad_json")
	}
	oldScore, mode, oldScoringVersion, hasScore := extractCertFields(raw)
	if !hasScore {
		return skip("no_total")
	}
	diff.OldScore = intPtr(oldScore)
	if mode == "ability" {
		return skip("ability_mode")
	}
	oldAC, _ := decodeInto[AntiCheatVerdict](v.AntiCheat)
	var oldACPtr *AntiCheatVerdict
	if v.AntiCheat != nil && oldAC.Detected {
		oldACPtr = &oldAC
	}
	for _, s := range oldAC.Signals {
		if s.Code == "domain_blocked_zero_score" {
			return skip("domain_blocked")
		}
	}
	var sections map[string]bool
	if len(v.Sections) > 0 {
		sections = make(map[string]bool, len(v.Sections))
		for _, id := range v.Sections {
			sections[id] = true
		}
	} else if row.Source == "api" {
		return skip("api_no_sections")
	}

	// Reproducibility gate: today's formula on the stored anti-cheat verdict.
	replay := buildTotalFor(v, row.Model, sections)
	diff.ReplayScore = intPtr(replay.Score)
	diff.Drift = replay.Score != oldScore

	// L2: rebuild dynamic-trap outcome from persisted trap replies.
	fpChanged := false
	if fpMap, ok := v.Fingerprint.(map[string]any); ok {
		diff.TrapBefore = trapStatusOf(fpMap)
		if r.rebuildDynamicTrap(row.Model, fpMap) {
			fpChanged = true
		}
		diff.TrapAfter = trapStatusOf(fpMap)
	}

	// Pelican: recompute HTML-derived facts and the static-replay verdict.
	pelUpd, pelChanges := r.rebuildPelican(ctx, row.ReportID, &v)
	diff.PelicanChange = pelChanges

	// Stealth session: reconcile legacy v0.1.137 negative_token_jump false
	// positives on Anthropic 1P PriorSignature turns where T2 billed T1's
	// decrypted thinking tokens and T3A dropped T1's thinking block.
	stealthChanged := reconcileStealthVerdict(&v)

	// Thinking: reconcile pre-v0.1.172 wrapper-split false-positive sig_forged
	// rows where legacy 280-rune safeDetail chopped trailing "(request id: ...)".
	legacySafeDetailEra := row.CreatedAt != "" && row.CreatedAt < legacySafeDetailCutoff
	thinkingChanged := legacySafeDetailEra && reconcileThinkingVerdict(&v)

	// L1: cross-report replay pool, earlier reports only.
	var replayHit *history.FingerprintReplayHit
	if samples := extractFingerprintSamplesFromVerdict(v.Fingerprint); len(samples) > 0 {
		if hit, err := r.store.FindFingerprintReplayMatchBefore(ctx, row.ReportID, row.ID, samples); err == nil {
			replayHit = hit
		}
	}

	acOpts := antiCheatOptions{
		legacyTruncatedTamperErr: legacySafeDetailEra,
	}
	if r.opts.LegacySingleTrap && row.CreatedAt != "" && row.CreatedAt < legacySingleTrapCutoff {
		acOpts.legacySingleTrap = true
	}
	newAC := evaluateAntiCheatCore(v, row.Model, replayHit, acOpts)
	if gateway.IsDeepSeek(row.Model) && row.CreatedAt != "" && row.CreatedAt < deepseekLoopEraCutoff && newAC != nil {
		corroborated := false
		for _, c := range deepseekLoopEraCorroborate {
			if hasSignalCode(newAC.Signals, c) {
				corroborated = true
				break
			}
		}
		if !corroborated {
			suppress := map[string]bool{}
			for _, c := range deepseekLoopEraUnreliable {
				if hasSignalCode(newAC.Signals, c) {
					suppress[c] = true
					diff.EraSuppressed = append(diff.EraSuppressed, c)
				}
			}
			if len(suppress) > 0 {
				acOpts.suppress = suppress
				newAC = evaluateAntiCheatCore(v, row.Model, replayHit, acOpts)
			}
		}
	}

	oldCodes, newCodes := signalCodes(oldACPtr), signalCodes(newAC)
	diff.OldSignals = oldCodes
	diff.Added, diff.Removed = diffCodes(oldCodes, newCodes)
	if newAC != nil {
		for _, s := range newAC.Signals {
			for _, c := range diff.Added {
				if s.Code == c {
					diff.AddedSignals = append(diff.AddedSignals, s)
				}
			}
		}
	}
	// Keep the Fingerprint card's dynamic_trap.status consistent when the
	// legacy single-trap rescore rule elevates a lone tampered/spliced trap.
	if acOpts.legacySingleTrap && newAC != nil {
		if fpMap, ok := v.Fingerprint.(map[string]any); ok {
			if dt, ok := fpMap["dynamic_trap"].(map[string]any); ok && evString(dt, "status") == "inconclusive" {
				switch {
				case hasSignalCode(newAC.Signals, "fp_dynamic_trap_splice"):
					dt["status"] = "spliced"
					fpChanged = true
					diff.TrapAfter = trapStatusOf(fpMap)
				case hasSignalCode(newAC.Signals, "fp_dynamic_trap_tampered"):
					dt["status"] = "tampered"
					fpChanged = true
					diff.TrapAfter = trapStatusOf(fpMap)
				}
			}
		}
	}

	acChanged := len(diff.Added) > 0 || len(diff.Removed) > 0 || penalizedKey(oldACPtr) != penalizedKey(newAC)

	// Recompute the scored blocks with the new anti-cheat verdict.
	nv := v
	if newAC != nil {
		nv.AntiCheat = newAC
	} else {
		nv.AntiCheat = nil
	}
	lines := iqLinesFromVerdict(nv.IQ)
	newIntegrity := buildIntegrity(nv, lines, row.Model, sections)
	newTotal := buildTotalFor(nv, row.Model, sections)
	newCap := buildCapability(nv, row.Model, sections)
	diff.NewScore = intPtr(newTotal.Score)

	writeScore := false
	switch r.opts.Mode {
	case RescoreModeFull:
		writeScore = acChanged || thinkingChanged || newTotal.Score != oldScore
	default:
		writeScore = acChanged || thinkingChanged
	}
	flaggedAC := oldACPtr
	if writeScore {
		flaggedAC = newAC
	}
	finalScore := oldScore
	if writeScore {
		finalScore = newTotal.Score
	}
	wantPelFlagged := flaggedAC != nil && flaggedAC.Detected
	pelSyncNeeded := pelUpd.needsArtworkSync(finalScore, wantPelFlagged)
	if pelSyncNeeded && len(pelChanges) == 0 {
		diff.PelicanChange = append(diff.PelicanChange, "artwork_sync")
	}

	if !writeScore && !fpChanged && !stealthChanged && !thinkingChanged && len(pelChanges) == 0 && !pelSyncNeeded {
		diff.Decision = "unchanged"
		diff.NewScore = diff.OldScore
		return history.RescoreUpdate{}, diff
	}

	setKey := func(key string, val any) {
		if val == nil {
			delete(doc, key)
			return
		}
		if b, err := json.Marshal(val); err == nil {
			doc[key] = b
		}
	}
	if fpChanged {
		setKey("fingerprint", v.Fingerprint)
	}
	if stealthChanged {
		setKey("stealth_session", v.Stealth)
	}
	if thinkingChanged {
		setKey("thinking", v.Thinking)
	}
	if len(pelChanges) > 0 {
		setKey("pelican", v.Pelican)
	}
	if writeScore {
		if newAC != nil {
			setKey("anticheat", newAC)
		} else {
			delete(doc, "anticheat")
		}
		setKey("integrity", newIntegrity)
		setKey("total", newTotal)
		if newCap != nil {
			setKey("capability", newCap)
		} else {
			delete(doc, "capability")
		}
		setKey("scoring_version", currentScoringVersion)

		blk := rescoreBlock{
			Version:            RescoreVersion,
			At:                 r.now.Format(time.RFC3339),
			Mode:               r.opts.Mode,
			FromScore:          intPtr(oldScore),
			FromScoringVersion: oldScoringVersion,
			FromSignals:        oldCodes,
			ToScore:            intPtr(newTotal.Score),
			Added:              nonNil(diff.Added),
			Removed:            nonNil(diff.Removed),
		}
		// Keep the very first origin across repeated passes so the original
		// certificate signature stays verifiable.
		if prevRaw, ok := doc["rescore"]; ok {
			var prev rescoreBlock
			if json.Unmarshal(prevRaw, &prev) == nil && prev.FromScore != nil {
				blk.FromScore = prev.FromScore
				blk.FromScoringVersion = prev.FromScoringVersion
				blk.FromSignals = prev.FromSignals
				allOld := append([]string(nil), prev.FromSignals...)
				blk.Added, blk.Removed = diffCodes(allOld, newCodes)
				blk.Added, blk.Removed = nonNil(blk.Added), nonNil(blk.Removed)
			}
		}
		if blk.FromScore != nil && *blk.FromScore == newTotal.Score && len(blk.Added) == 0 && len(blk.Removed) == 0 && blk.FromScoringVersion == currentScoringVersion {
			delete(doc, "rescore")
		} else {
			setKey("rescore", blk)
		}
	}
	diff.NewScore = intPtr(finalScore)
	newRaw, err := json.Marshal(doc)
	if err != nil {
		return skip("marshal")
	}
	if bytes.Equal(newRaw, row.Verdict) && !pelSyncNeeded {
		diff.Decision = "unchanged"
		return history.RescoreUpdate{}, diff
	}
	diff.Decision = "write"
	upd := history.RescoreUpdate{
		ID:         row.ID,
		ReportID:   row.ReportID,
		OldVerdict: string(row.Verdict),
		NewVerdict: string(newRaw),
		TotalScore: intPtr(finalScore),
	}
	if pelUpd != nil || v.Pelican != nil {
		upd.PelicanTouch = true
		upd.PelicanFlagged = wantPelFlagged
		if pelUpd != nil {
			upd.PelicanTrunc = pelUpd.truncated
			upd.PelicanAnim = pelUpd.anim
			upd.PelicanKLine = pelUpd.kline
			upd.PelicanExpected = pelUpd.expected
		}
	}
	return upd, diff
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func trapStatusOf(fp map[string]any) string {
	dt, _ := fp["dynamic_trap"].(map[string]any)
	st, _ := dt["status"].(string)
	if _, ok := fp["dynamic_trap_exposed"]; ok && st != "" {
		return st + "+exposed"
	}
	return st
}

func iqLinesFromVerdict(raw any) []QuestionResult {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	lines, _ := decodeInto[[]QuestionResult](m["per_question"])
	return lines
}

func evString(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func evInt(m map[string]any, k string) int {
	n, _ := asInt(m[k])
	return n
}

func evBool(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

// rebuildDynamicTrap replays the live Layer-2 trap judgement on persisted
// trap replies with the current bank and shared pure functions. It mutates
// fp in place and reports whether dynamic_trap / dynamic_trap_exposed or the
// per-trap evidence changed.
func (r *rescorer) rebuildDynamicTrap(model string, fp map[string]any) bool {
	if basis, _ := fp["basis"].(string); basis != "numeric" {
		return false
	}
	evidence, ok := fp["evidence"].([]any)
	if !ok || len(evidence) == 0 {
		return false
	}
	minValid := r.bank.Numeric.MinimumValidNumbers
	var outs []fingerprint.Output
	var normalMs []int64
	var runs []*dynamicTrapRun
	trapIdx := []int{}
	for i, raw := range evidence {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if evBool(m, "trap") {
			if evString(m, "anchor") == "" {
				continue
			}
			trap := fingerprint.DynamicTrap{
				Challenge:   fingerprint.Challenge{ID: evString(m, "id"), ExpectedCount: evInt(m, "expected_count")},
				Anchor:      evString(m, "anchor"),
				Position:    evInt(m, "anchor_pos"),
				RuleKind:    evString(m, "trap_rule_kind"),
				LiteralHint: evString(m, "trap_literal_hint"),
			}
			ms, _ := asInt64(m["ms"])
			metrics := gateway.Metrics{Answer: evString(m, "answer"), Ms: ms, Status: evInt(m, "http_status"), Attempts: evInt(m, "attempts"), Protocol: evString(m, "protocol")}
			run := buildDynamicTrapRun(trap, metrics, evString(m, "error"), r.bank, minValid)
			runs = append(runs, &run)
			trapIdx = append(trapIdx, i)
			continue
		}
		if evBool(m, "usable") && evString(m, "error") == "" && len(outs) < 10 {
			outs = append(outs, fingerprint.Output{Text: evString(m, "answer"), ExpectedCount: evInt(m, "expected_count")})
			if ms, ok := asInt64(m["ms"]); ok && ms > 0 {
				normalMs = append(normalMs, ms)
			}
		}
	}
	if len(runs) == 0 {
		return false
	}
	var exposed map[string]any
	a := fingerprint.Attribute(outs, r.bank)
	if a.UsedOutputs >= 3 {
		judge := newTrapJudge(model, r.bank, a, medianInt64(normalMs))
		trap1 := runs[0]
		if !judge.permanentErr(trap1) && (judge.needsConfirm(trap1) || judge.inconclusive(trap1)) && len(runs) >= 2 {
			considered := []*dynamicTrapRun{trap1, runs[1]}
			if len(runs) >= 3 && judge.needsTrap3(trap1, runs[1]) {
				considered = append(considered, runs[2])
			}
			exposed = judge.exposure(considered)
		}
	}
	newSummary := summarizeDynamicTraps(runs, exposed)
	if sameDynamicTrapOutcome(fp["dynamic_trap"], fp["dynamic_trap_exposed"], newSummary, exposed) {
		return false
	}
	// Only a changed trap verdict rewrites the block; evidence of untouched
	// reports is never reformatted.
	for k, idx := range trapIdx {
		evidence[idx] = runs[k].ev
	}
	fp["evidence"] = evidence
	fp["dynamic_trap"] = newSummary
	if exposed != nil {
		fp["dynamic_trap_exposed"] = exposed
	} else {
		delete(fp, "dynamic_trap_exposed")
	}
	return true
}

// sameDynamicTrapOutcome compares semantic trap results so older rows that
// omitted zero-valued keys (e.g. tampered=0, spliced=0, rule_kind="") are not
// rewritten when their verdict did not change.
func sameDynamicTrapOutcome(oldSummaryAny, oldExposed, newSummary, newExposed any) bool {
	oldM, ok1 := oldSummaryAny.(map[string]any)
	newM, ok2 := newSummary.(map[string]any)
	if !ok1 || !ok2 {
		return false
	}
	if evString(oldM, "status") != evString(newM, "status") ||
		evInt(oldM, "checked") != evInt(newM, "checked") ||
		evInt(oldM, "obeyed") != evInt(newM, "obeyed") ||
		evInt(oldM, "missed") != evInt(newM, "missed") ||
		evInt(oldM, "tampered") != evInt(newM, "tampered") ||
		evInt(oldM, "spliced") != evInt(newM, "spliced") {
		return false
	}
	return jsonEqual(oldExposed, newExposed)
}

// normalizeEvidence round-trips through JSON so int64/float64 and map key
// order differences between live maps and decoded JSON never count as change.
func normalizeEvidence(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

func normalizeJSON(b []byte) []byte {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	out, err := json.Marshal(v)
	if err != nil {
		return b
	}
	return out
}

type pelicanRowUpdate struct {
	art       *history.PelicanArtwork
	truncated *bool
	anim      *bool
	kline     *string
	expected  *string
}

func (p *pelicanRowUpdate) needsArtworkSync(finalScore int, wantFlagged bool) bool {
	if p == nil || p.art == nil {
		return false
	}
	if p.art.Flagged != wantFlagged {
		return true
	}
	if p.art.VerdictScore == nil || *p.art.VerdictScore != finalScore {
		return true
	}
	if p.truncated != nil && p.art.Truncated != *p.truncated {
		return true
	}
	if p.anim != nil && p.art.HasAnimation != *p.anim {
		return true
	}
	if p.kline != nil && p.art.KLineStatus != *p.kline {
		return true
	}
	return false
}

// rebuildPelican recomputes HTML-derived pelican facts (animation, truncation,
// visible K-line/dynamic-code binding, binding JEV flags and the confirmed
// static-replay verdict) from the stored artwork. Token/latency-derived flags
// are kept as originally measured.
func (r *rescorer) rebuildPelican(ctx context.Context, reportID string, v *Verdict) (*pelicanRowUpdate, []string) {
	pm, ok := v.Pelican.(map[string]any)
	if !ok || len(pm) == 0 {
		return nil, nil
	}
	if st, _ := pm["status"].(string); st == "blocked" || st == "error" {
		return nil, nil
	}
	before := normalizeEvidence(pm)
	upd := &pelicanRowUpdate{}
	stop := strings.ToLower(evString(pm, "stop_reason"))
	truncated := evBool(pm, "truncated") || stop == "max_tokens" || stop == "length"

	var art *history.PelicanArtwork
	if r.store != nil {
		if a, err := r.store.GetPelicanArtwork(ctx, reportID); err == nil {
			art = a
		}
	}
	var flags []pelican.JEVFlag
	if raw, ok := pm["jev_flags"]; ok {
		flags, _ = decodeInto[[]pelican.JEVFlag](raw)
	}
	ms, _ := asInt64(pm["ms"])
	curBinding, _ := decodeInto[pelican.KLineBinding](pm["kline_binding"])
	if art != nil && art.HTML != "" {
		upd.art = art
		if pelican.LooksTruncated(art.HTML) {
			truncated = true
		} else if truncated && (stop == "end_turn" || stop == "stop") && pelican.HasDynamicPathD(art.HTML) && !strings.HasSuffix(strings.ToLower(strings.TrimSpace(art.HTML)), "</svg></body></html>") {
			// Reconcile historical rows wrongly flagged by pre-v0.1.199 LooksTruncated
			// solely because a complete scriptless SVG supplied <path> geometry via
			// SMIL <animate attributeName="d"> or CSS d: path(...).
			truncated = false
		}
		anim := pelican.DetectAnimation(art.HTML)
		pm["has_animation"] = anim
		upd.anim = &anim

		expected, visionAns, dyn := curBinding.Expected, curBinding.VisionAnswer, ""
		if curBinding.Mode == "dynamic_code" {
			expected, visionAns, dyn = "", "", curBinding.Expected
		}
		if curBinding.Mode != "" {
			nb := pelican.VerifyKLineBinding(art.HTML, expected, visionAns, dyn)
			pm["kline_binding"] = nb
			curBinding = nb
			status, exp := nb.Status, nb.Expected
			upd.kline, upd.expected = &status, &exp
			kept := make([]pelican.JEVFlag, 0, len(flags))
			for _, f := range flags {
				if !pelicanBindingFlagCodes[f.Code] {
					kept = append(kept, f)
				}
			}
			bindingFlags := pelican.EvaluateJEV(pelican.SanitizedArtwork{
				HasSVG:    true,
				Truncated: truncated,
				HTMLBytes: evInt(pm, "html_bytes"),
			}, nb, ms, 1, 1, false, false, 0, "")
			onlyBinding := make([]pelican.JEVFlag, 0, len(bindingFlags))
			for _, f := range bindingFlags {
				if pelicanBindingFlagCodes[f.Code] {
					onlyBinding = append(onlyBinding, f)
				}
			}
			flags = append(onlyBinding, kept...)
		}
	}
	if truncated {
		instant := evInt(pm, "html_bytes") >= 1500 && ms > 0 && ms < 800
		filtered := make([]pelican.JEVFlag, 0, len(flags))
		for _, f := range flags {
			if f.Code == "zero_token_output" {
				continue
			}
			if !instant && (f.Code == "missing_kline_binding" || f.Code == "missing_dynamic_code") {
				continue
			}
			filtered = append(filtered, f)
		}
		flags = filtered
	}
	hasZeroToken := false
	if !truncated {
		for _, f := range flags {
			if f.Code == "zero_token_output" {
				hasZeroToken = true
				break
			}
		}
		if !hasZeroToken && evInt(pm, "input_tokens") == 0 && evInt(pm, "output_tokens") == 0 && (evBool(pm, "usage_present") || evBool(pm, "output_reported")) {
			hasZeroToken = true
		}
	}
	// Drop legacy template_clone on genuine slow artworks that visibly
	// integrated the dynamic K-line sum without zero-token signals.
	if curBinding.Found && curBinding.Placement == "integrated" && ms >= 5000 && !hasZeroToken {
		filtered := make([]pelican.JEVFlag, 0, len(flags))
		for _, f := range flags {
			if f.Code != "template_clone" {
				filtered = append(filtered, f)
			}
		}
		flags = filtered
	}
	if truncated {
		pm["truncated"] = true
	} else {
		delete(pm, "truncated")
	}
	upd.truncated = &truncated
	if evBool(pm, "has_svg") {
		if truncated {
			if stop == "max_tokens" || stop == "length" {
				pm["note"] = fmt.Sprintf("鹈鹕画图输出触及 max_tokens 上限被截断（stop_reason=%s），已自动补全结尾标签，画面可能缺件；按截断样本处理，不进入画廊对比。", evString(pm, "stop_reason"))
			} else {
				pm["note"] = "鹈鹕画图输出不完整（缺少结尾闭合标签或存在未闭合分组），已自动补全，画面可能缺件；按截断样本处理，不进入画廊对比。"
			}
		} else if !evBool(pm, "has_animation") {
			pm["note"] = "单文件内联 SVG 鹈鹕画图已生成，但未检出有效动画（静态画面），已在隔离沙箱中完成 K 线融合核验与全站相似度匹配。"
		} else if strings.Contains(evString(pm, "note"), "按截断样本处理") {
			pm["note"] = "单文件内联 SVG 鹈鹕骑车二维循环动画生成成功，已在隔离沙箱中完成 K 线融合核验与全站相似度匹配。"
		}
	}
	if len(flags) > 0 {
		pm["jev_flags"] = flags
	} else {
		delete(pm, "jev_flags")
	}
	if pelican.IsConfirmedStaticReplay(flags, ms) {
		pm["confirmed_static_replay"] = true
	} else {
		delete(pm, "confirmed_static_replay")
	}
	v.Pelican = pm
	after := normalizeEvidence(pm)
	var changes []string
	bm, _ := before.(map[string]any)
	am, _ := after.(map[string]any)
	for _, k := range []string{"has_animation", "truncated", "kline_binding", "jev_flags", "confirmed_static_replay", "note"} {
		if !jsonEqual(bm[k], am[k]) {
			changes = append(changes, k)
		}
	}
	return upd, changes
}

// reconcileStealthVerdict reconciles legacy v0.1.137 stealth_session verdicts:
//   - Clears Anthropic 1P PriorSignature false-positive negative_token_jump rows
//     back to "normal".
//   - Downgrades standalone negative_token_jump (without StickySigFlip) from
//     red "split_confirmed" to observational "pool_hop".
//   - Clears pre-v0.1.192 StickySigFlip false positives where T3A omitted T1's
//     thinking block and triggered Anthropic 1P's preserved-thinking
//     conversation-binding error ("The block is bound to a different conversation").
func reconcileStealthVerdict(v *Verdict) bool {
	if v == nil || v.Stealth == nil {
		return false
	}
	st, ok := decodeInto[stealthsession.Verdict](v.Stealth)
	if !ok || len(st.Turns) < 2 {
		return false
	}
	changed := false
	clearedBindingMismatch := false
	if stealthsession.IsLegacyUnpreservedBindingMismatch(st) {
		st.StickySigFlip = false
		clearedBindingMismatch = true
		changed = true
	}
	if st.NegativeTokenJump {
		jumpInfo, stillJump := stealthsession.HasPhysicalNegativeTokenJump(st.Turns)
		if stillJump {
			if !st.StickySigFlip && st.Status == "split_confirmed" {
				st.Status = "pool_hop"
				st.Reason = fmt.Sprintf("同会话计费输入出现跨档回落（%s=%d → %s=%d，差值 %d > 150），常见于 API Key 与 OAuth 混合号池切号或选择性注入剥离，仅作观察提示不单独判假。", jumpInfo.FromLabel, jumpInfo.FromBilled, jumpInfo.ToLabel, jumpInfo.ToBilled, jumpInfo.FromBilled-jumpInfo.ToBilled)
				changed = true
			}
		} else {
			st.NegativeTokenJump = false
			changed = true
			if !st.StickySigFlip && st.Status == "split_confirmed" {
				if clearedBindingMismatch {
					st.Status = "skipped"
					st.Reason = "Stage 0 T3A 历史版本未保留 T1 思维链块触发 Anthropic 原厂前缀绑定校验（HTTP 400），已按非切池跳过（0 误杀）。"
				} else {
					st.Status = "normal"
					var t1, t2, t3a *stealthsession.TurnRecord
					for i := range st.Turns {
						switch st.Turns[i].Role {
						case "t1_review":
							t1 = &st.Turns[i]
						case "t2_followup":
							t2 = &st.Turns[i]
						case "t3a_checkmate":
							t3a = &st.Turns[i]
						}
					}
					if t1 != nil && t2 != nil && t3a != nil {
						if st.StickyEstablished {
							st.Reason = fmt.Sprintf("三轮粘性代码审阅会话正常（T2 缓存命中 %d tok，T2→T3A 计费 %d→%d），未发现切池或负增长。", t2.CacheRead, t2.BilledIn, t3a.BilledIn)
						} else {
							st.Reason = fmt.Sprintf("三轮代码审阅会话输入计费单调正常（T1=%d → T2=%d → T3A=%d），未建立强缓存粘性或为无粘性负载均衡，按正常放行。", t1.BilledIn, t2.BilledIn, t3a.BilledIn)
						}
					}
				}
			}
		}
	} else if clearedBindingMismatch && !st.StickySigFlip && st.Status == "split_confirmed" {
		st.Status = "skipped"
		st.Reason = "Stage 0 T3A 历史版本未保留 T1 思维链块触发 Anthropic 原厂前缀绑定校验（HTTP 400），已按非切池跳过（0 误杀）。"
	}
	if !changed {
		return false
	}
	v.Stealth = st
	return true
}

func reconcileThinkingVerdict(v *Verdict) bool {
	if v == nil || v.Thinking == nil {
		return false
	}
	th, ok := decodeInto[thinking.Verdict](v.Thinking)
	if !ok || !thinking.ReconcileSyntheticTamperShim(&th) {
		return false
	}
	raw, err := json.Marshal(th)
	if err != nil {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	v.Thinking = m
	return true
}
