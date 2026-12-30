package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/pelican"
)

const rescoreTestModel = "claude-opus-5-5"

func honestEvidence(seed uint64) []map[string]any {
	out := make([]map[string]any, 0, 3)
	for i, n := range []int{304, 318, 342} {
		out = append(out, map[string]any{
			"id": fmt.Sprintf("numeric-%d", i+1), "expected_count": n, "parsed_count": n,
			"answer": seqNumbersDistinct(seed+uint64(i)*7919, n), "ms": 21000 + i*900, "usable": true,
		})
	}
	return out
}

func rescoreVerdictJSON(t *testing.T, model string, evidence []map[string]any, mutate func(v *Verdict)) (json.RawMessage, int) {
	t.Helper()
	v := Verdict{
		ScoringVersion: "2026-12-13-v11-channel-split",
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": model, "top_prob": 0.995,
			"used_outputs": 3, "low_confidence": false, "evidence": evidence,
		},
		IQ:        map[string]any{"score": 82, "per_question": []any{}},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Thinking:  map[string]any{"score": 12, "max_score": 12},
	}
	if mutate != nil {
		mutate(&v)
	}
	if v.Total == nil {
		v.Total = buildTotal(v, model)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	score, _, _, _ := extractCertFields(raw)
	return raw, score
}

func seedRescoreRow(t *testing.T, db *history.Store, reportID, source, createdAt, model string, verdict json.RawMessage, score int) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.CreateJob(ctx, history.Record{
		ReportID: reportID, Source: source, CreatedAt: createdAt, BaseURL: "https://relay.invalid/v1",
		Model: model, Verdict: verdict, Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatalf("CreateJob(%s): %v", reportID, err)
	}
	if err := db.UpdateJob(ctx, history.Record{
		ReportID: reportID, Status: "done", Verdict: verdict, TotalScore: &score, Family: "claude",
	}, json.RawMessage(`[]`)); err != nil {
		t.Fatalf("UpdateJob(%s): %v", reportID, err)
	}
}

func openRescoreDB(t *testing.T) *history.Store {
	t.Helper()
	db, err := history.Open(filepath.Join(t.TempDir(), "rescore.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func runRescoreForTest(t *testing.T, db *history.Store, mode string, apply bool) (*RescoreStats, map[string]RescoreDiff) {
	t.Helper()
	var buf bytes.Buffer
	stats, err := RunRescore(context.Background(), db, RescoreOptions{
		Mode: mode, Apply: apply, LegacySingleTrap: true, Out: &buf,
		Now: time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	diffs := map[string]RescoreDiff{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var d RescoreDiff
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			t.Fatalf("bad diff line %q: %v", line, err)
		}
		diffs[d.ReportID] = d
	}
	return stats, diffs
}

func hasCode(codes []string, want string) bool {
	for _, c := range codes {
		if c == want {
			return true
		}
	}
	return false
}

func loadVerdict(t *testing.T, db *history.Store, id string) (map[string]any, *int) {
	t.Helper()
	rows, err := db.ListRescoreCandidates(context.Background(), 0, 0, 1, id, []string{"done", "partial"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row for %s, got %d", id, len(rows))
	}
	var doc map[string]any
	if err := json.Unmarshal(rows[0].Verdict, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, rows[0].TotalScore
}

// Legacy single-trap rule: pre-v0.1.122 reports whose lone trap-1 fails with
// a tampered anchor are caught; identical evidence produced after the cutoff
// and clean single traps are never flagged.
func TestRescoreLegacySingleTrapTamperedPositiveAndCleanNegative(t *testing.T) {
	db := openRescoreDB(t)
	tamperedTrap := func(seed uint64) map[string]any {
		return map[string]any{
			"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 286,
			"answer": "XNWH, " + seqNumbersDistinct(seed, 286), "ms": 24000, "usable": true,
			"trap": true, "anchor": "XNWH", "anchor_pos": 12, "anchor_found": true, "trap_rule_kind": "acronym",
		}
	}
	cleanTrap := func(seed uint64) map[string]any {
		return map[string]any{
			"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 298,
			"answer": seqNumbersDistinct(seed, 12) + ", QRTV, " + seqNumbersDistinct(seed+1, 286), "ms": 24000, "usable": true,
			"trap": true, "anchor": "QRTV", "anchor_pos": 12, "anchor_found": true, "trap_rule_kind": "acronym",
		}
	}
	cases := []struct {
		id, created string
		ev          []map[string]any
		wantFlag    bool
	}{
		{"a1000000000000000000000000000001", "2026-12-14T19:00:00Z", append(honestEvidence(11), tamperedTrap(101)), true},
		{"a1000000000000000000000000000002", "2026-12-14T20:10:00Z", append(honestEvidence(23), tamperedTrap(203)), true},
		{"a1000000000000000000000000000003", "2026-12-15T02:00:00Z", append(honestEvidence(37), tamperedTrap(307)), false},
		{"a1000000000000000000000000000004", "2026-12-14T19:30:00Z", append(honestEvidence(41), cleanTrap(401)), false},
	}
	scores := map[string]int{}
	for _, c := range cases {
		raw, score := rescoreVerdictJSON(t, rescoreTestModel, c.ev, nil)
		scores[c.id] = score
		seedRescoreRow(t, db, c.id, "web", c.created, rescoreTestModel, raw, score)
	}
	stats, diffs := runRescoreForTest(t, db, RescoreModeFull, true)
	for _, c := range cases {
		d, written := diffs[c.id]
		got := written && hasCode(d.Added, "fp_dynamic_trap_tampered")
		if got != c.wantFlag {
			t.Fatalf("%s created %s: flagged=%v want %v (diff=%+v)", c.id, c.created, got, c.wantFlag, d)
		}
		doc, col := loadVerdict(t, db, c.id)
		if c.wantFlag {
			if col == nil || *col >= scores[c.id] {
				t.Fatalf("%s: expected score drop from %d, got %v", c.id, scores[c.id], col)
			}
			rs, _ := doc["rescore"].(map[string]any)
			if rs == nil || int(rs["from_score"].(float64)) != scores[c.id] || rs["version"] != RescoreVersion {
				t.Fatalf("%s: rescore provenance missing/wrong: %v", c.id, doc["rescore"])
			}
			if doc["scoring_version"] != currentScoringVersion {
				t.Fatalf("%s: scoring_version = %v", c.id, doc["scoring_version"])
			}
		} else if doc["anticheat"] != nil {
			t.Fatalf("%s: unexpected anticheat %v", c.id, doc["anticheat"])
		}
	}
	if stats.AddedByCode["fp_dynamic_trap_tampered"] != 2 {
		t.Fatalf("added_by_code = %v", stats.AddedByCode)
	}
	// Idempotent: a second pass changes nothing.
	stats2, _ := runRescoreForTest(t, db, RescoreModeFull, true)
	if stats2.Changed != 0 || stats2.Applied != 0 {
		t.Fatalf("second pass not idempotent: %+v", stats2)
	}
}

// Layer 1 rescore only matches strictly earlier reports: the original keeps its
// score while the later replay is flagged.
func TestRescoreReplayPoolEarlierReportsOnly(t *testing.T) {
	db := openRescoreDB(t)
	shared := honestEvidence(5005)
	origID, replayID := "b1000000000000000000000000000001", "b1000000000000000000000000000002"
	rawA, scoreA := rescoreVerdictJSON(t, rescoreTestModel, shared, nil)
	rawB, scoreB := rescoreVerdictJSON(t, rescoreTestModel, shared, nil)
	seedRescoreRow(t, db, origID, "web", "2026-12-15T01:00:00Z", rescoreTestModel, rawA, scoreA)
	seedRescoreRow(t, db, replayID, "web", "2026-12-15T01:07:00Z", rescoreTestModel, rawB, scoreB)
	ctx := context.Background()
	for _, id := range []string{origID, replayID} {
		raw := rawA
		if id == replayID {
			raw = rawB
		}
		samples := extractFingerprintSamplesFromVerdictJSON(raw)
		if err := db.IndexFingerprintSamples(ctx, id, rescoreTestModel, time.Now().Add(time.Hour).Unix(), samples); err != nil {
			t.Fatal(err)
		}
	}
	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, true)
	if d, ok := diffs[origID]; ok && d.Decision == "write" {
		t.Fatalf("original report must stay untouched, got %+v", d)
	}
	d, ok := diffs[replayID]
	if !ok || !hasCode(d.Added, "fingerprint_replay_pool") {
		t.Fatalf("later replay must be flagged, got %+v", d)
	}
	if _, col := loadVerdict(t, db, origID); col == nil || *col != scoreA {
		t.Fatalf("original score changed: %v", col)
	}
}

// DeepSeek reports before v0.1.116 can contain honest runaway loops; cyclic
// wrap alone must not nuke them, while the same evidence after the cutoff does.
func TestRescoreDeepSeekLoopEraGuard(t *testing.T) {
	db := openRescoreDB(t)
	model := "deepseek-v4.1-flash"
	loopEvidence := func(seed uint64) []map[string]any {
		base := seqNumbersDistinct(seed, 100)
		parts := strings.Split(base, ", ")
		wrapped := strings.Join(append(append([]string{}, parts...), parts[:60]...), ", ")
		ev := honestEvidence(seed + 1)
		ev[0]["answer"] = wrapped
		ev[0]["parsed_count"] = 160
		ev[0]["expected_count"] = 160
		return ev
	}
	mut := func(v *Verdict) {
		fp := v.Fingerprint.(map[string]any)
		fp["family"], fp["top_model"] = "deepseek", model
		v.Thinking = nil
	}
	oldID, newID := "c1000000000000000000000000000001", "c1000000000000000000000000000002"
	rawOld, sOld := rescoreVerdictJSON(t, model, loopEvidence(71), mut)
	rawNew, sNew := rescoreVerdictJSON(t, model, loopEvidence(91), mut)
	seedRescoreRow(t, db, oldID, "web", "2026-12-14T09:00:00Z", model, rawOld, sOld)
	seedRescoreRow(t, db, newID, "web", "2026-12-15T01:00:00Z", model, rawNew, sNew)
	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, false)
	if d, ok := diffs[oldID]; ok && hasCode(d.Added, "fp_cyclic_wrap") {
		t.Fatalf("pre-v0.1.116 DeepSeek loop must be era-suppressed, got %+v", d)
	}
	if d := diffs[newID]; !hasCode(d.Added, "fp_cyclic_wrap") {
		t.Fatalf("post-cutoff cyclic wrap must be flagged, got %+v", d)
	}
}

// anticheat mode leaves formula-drift rows untouched; full mode rewrites them.
// Ability/api-without-sections/blocked rows are always skipped.
func TestRescoreModesDriftAndSkips(t *testing.T) {
	db := openRescoreDB(t)
	driftID := "d1000000000000000000000000000001"
	raw, score := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(808), func(v *Verdict) {
		tot := buildTotal(*v, rescoreTestModel)
		tot.Score -= 3
		v.Total = tot
	})
	seedRescoreRow(t, db, driftID, "web", "2026-12-13T10:00:00Z", rescoreTestModel, raw, score)

	abilityID := "d1000000000000000000000000000002"
	rawAb, sAb := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(909), func(v *Verdict) {
		tot := buildTotal(*v, rescoreTestModel)
		tot.Mode = "ability"
		v.Total = tot
	})
	seedRescoreRow(t, db, abilityID, "web", "2026-12-13T10:00:00Z", rescoreTestModel, rawAb, sAb)

	apiID := "d1000000000000000000000000000003"
	rawAPI, sAPI := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(1001), nil)
	seedRescoreRow(t, db, apiID, "api", "2026-12-13T10:00:00Z", rescoreTestModel, rawAPI, sAPI)

	blockedID := "d1000000000000000000000000000004"
	rawBl, sBl := rescoreVerdictJSON(t, rescoreTestModel, nil, func(v *Verdict) {
		v.AntiCheat = &AntiCheatVerdict{Detected: true, ConfirmedCount: 1, PenalizedParts: []string{"fingerprint"},
			Signals: []AntiCheatSignal{{Code: "domain_blocked_zero_score", Section: "domain", Severity: "confirmed"}}}
	})
	seedRescoreRow(t, db, blockedID, "web", "2026-12-13T10:00:00Z", rescoreTestModel, rawBl, sBl)

	stats, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, false)
	if d, ok := diffs[driftID]; ok && d.Decision == "write" {
		t.Fatalf("anticheat mode must not rewrite drift-only rows: %+v", d)
	}
	if stats.Skipped["ability_mode"] != 1 || stats.Skipped["api_no_sections"] != 1 || stats.Skipped["domain_blocked"] != 1 {
		t.Fatalf("skips = %v", stats.Skipped)
	}
	stats, diffs = runRescoreForTest(t, db, RescoreModeFull, true)
	d := diffs[driftID]
	if d.Decision != "write" || !d.Drift || d.NewScore == nil || *d.NewScore != score+3 {
		t.Fatalf("full mode must rewrite drift row to current formula: %+v", d)
	}
	if stats.DriftWritten != 1 {
		t.Fatalf("drift_written = %d", stats.DriftWritten)
	}
}

// Certificates minted before the rescore stay verifiable as superseded.
func TestRescoreCertificateSuperseded(t *testing.T) {
	db := openRescoreDB(t)
	certSecret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	secretRaw, _ := json.Marshal(persistedCertSecret{Secret: certSecret})
	if err := db.SaveRuntimeState(context.Background(), certHMACStateKey, secretRaw); err != nil {
		t.Fatal(err)
	}
	id, created := "e1000000000000000000000000000001", "2026-12-14T19:00:00Z"
	trap := map[string]any{
		"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 286,
		"answer": "XNWH, " + seqNumbersDistinct(4242, 286), "ms": 24000, "usable": true,
		"trap": true, "anchor": "XNWH", "anchor_pos": 12, "anchor_found": true, "trap_rule_kind": "acronym",
	}
	raw, oldScore := rescoreVerdictJSON(t, rescoreTestModel, append(honestEvidence(4141), trap), nil)
	seedRescoreRow(t, db, id, "web", created, rescoreTestModel, raw, oldScore)
	originalSig := certSig(certSecret, id, created, rescoreTestModel, oldScore, "2026-12-13-v11-channel-split")

	if _, diffs := runRescoreForTest(t, db, RescoreModeFull, true); diffs[id].Decision != "write" {
		t.Fatalf("expected rescore write, got %+v", diffs[id])
	}
	s, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	doc, col := loadVerdict(t, db, id)
	newSig := certSig(certSecret, id, created, rescoreTestModel, *col, fmt.Sprint(doc["scoring_version"]))

	type verifyResp struct {
		Verified      bool   `json:"verified"`
		Tampered      bool   `json:"tampered"`
		Superseded    bool   `json:"superseded"`
		Score         int    `json:"score"`
		OriginalScore *int   `json:"original_score"`
		OriginalSV    string `json:"original_scoring_version"`
	}
	check := func(sig string) verifyResp {
		w := getJSON(t, s.Handler(), "/api/reports/"+id+"/verify?sig="+sig)
		if w.Code != http.StatusOK {
			t.Fatalf("verify %d %s", w.Code, w.Body.String())
		}
		var r verifyResp
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := check(originalSig); !r.Verified || r.Tampered || !r.Superseded || r.OriginalScore == nil || *r.OriginalScore != oldScore || r.Score != *col {
		t.Fatalf("original certificate must verify as superseded: %+v", r)
	}
	if r := check(newSig); !r.Verified || r.Superseded {
		t.Fatalf("current certificate must verify plainly: %+v", r)
	}
	if r := check("0000000000000000"); r.Verified || !r.Tampered {
		t.Fatalf("forged signature must be tampered: %+v", r)
	}
}

// The extracted trap judge keeps the exact live exposure semantics: a single
// stored trap never produces an exposure, and summarize mirrors live status.
func TestDynamicTrapJudgeSingleTrapNeverExposes(t *testing.T) {
	b, err := fingerprint.LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	trap := fingerprint.DynamicTrap{Challenge: fingerprint.Challenge{ID: "numeric-trap-1", ExpectedCount: 298}, Anchor: "XNWH", Position: 12, RuleKind: "acronym"}
	run := buildDynamicTrapRun(trap, gatewayMetricsForTest("XNWH, "+seqNumbersDistinct(9, 286), 24000), "", b, b.Numeric.MinimumValidNumbers)
	j := newTrapJudge(rescoreTestModel, b, fingerprint.Attribution{}, 0)
	if !j.failed(&run) {
		t.Fatalf("anchor-first trap must fail: %+v", run.eval)
	}
	if exp := j.exposure([]*dynamicTrapRun{&run}); exp != nil {
		t.Fatalf("single trap must never expose, got %v", exp)
	}
	if st := summarizeDynamicTraps([]*dynamicTrapRun{&run}, nil)["status"]; st != "inconclusive" {
		t.Fatalf("single failed trap status = %v, want inconclusive", st)
	}
}

// Partial reports with a total score are rescored alongside done reports,
// while partial rows missing a total score are cleanly skipped.
func TestRescorePartialStatusAndPelicanArtworkSync(t *testing.T) {
	db := openRescoreDB(t)
	ctx := context.Background()

	// 1. Partial report with tampered pre-v0.1.122 trap + truncated pelican artwork.
	partID := "f1000000000000000000000000000001"
	trap := map[string]any{
		"id": "numeric-trap-1", "expected_count": 298, "parsed_count": 286,
		"answer": "XNWH, " + seqNumbersDistinct(7777, 286), "ms": 24000, "usable": true,
		"trap": true, "anchor": "XNWH", "anchor_pos": 12, "anchor_found": true, "trap_rule_kind": "acronym",
	}
	raw, oldScore := rescoreVerdictJSON(t, rescoreTestModel, append(honestEvidence(7700), trap), func(v *Verdict) {
		v.Pelican = map[string]any{
			"status":        "ok",
			"has_svg":       true,
			"has_animation": true,
			"truncated":     false,
			"ms":            115000,
			"html_bytes":    9500,
			"kline_binding": map[string]any{"mode": "kline_vision", "expected": "2345", "found": true, "placement": "integrated", "status": "integrated"},
		}
	})
	if _, err := db.CreateJob(ctx, history.Record{
		ReportID: partID, Source: "web", CreatedAt: "2026-12-14T18:40:00Z", BaseURL: "https://relay.invalid/v1",
		Model: rescoreTestModel, Verdict: raw, Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateJob(ctx, history.Record{
		ReportID: partID, Status: "partial", Verdict: raw, TotalScore: &oldScore, Family: "claude",
	}, json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	// Truncated SVG (unclosed <g> repaired before </svg>, no animation, number only in JS).
	truncHTML := `<!DOCTYPE html><html><head><style>/* animation: spin 1s */ .x{animation:none}</style></head><body><svg viewBox="0 0 100 100"><g id="head"><circle cx="10" cy="10" r="5"/><path d=""/></svg><script>x.textContent="2345"</script></body></html>`
	if err := db.SavePelicanArtwork(ctx, history.PelicanArtwork{
		ReportID: partID, Model: rescoreTestModel, ModelCanon: rescoreTestModel, Family: "claude",
		CreatedAt: "2026-12-14T18:40:00Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Source: "web", VerdictScore: &oldScore, HasSVG: true, HasAnimation: true,
		KLineStatus: "integrated", KLineExpected: "2345", ElementCount: 2, HTMLBytes: len(truncHTML), HTML: truncHTML,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Partial report without total must be skipped as no_total.
	noTotID := "f1000000000000000000000000000002"
	noTotRaw := json.RawMessage(`{"scoring_version":"2026-12-14-v12-flagship-vision"}`)
	if _, err := db.CreateJob(ctx, history.Record{
		ReportID: noTotID, Source: "web", CreatedAt: "2026-12-14T18:41:00Z", BaseURL: "https://relay.invalid/v1",
		Model: rescoreTestModel, Verdict: noTotRaw, Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateJob(ctx, history.Record{
		ReportID: noTotID, Status: "partial", Verdict: noTotRaw, Family: "claude",
	}, json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}

	stats, diffs := runRescoreForTest(t, db, RescoreModeFull, true)
	if stats.Skipped["no_total"] != 1 {
		t.Fatalf("expected 1 no_total skip, got %v", stats.Skipped)
	}
	d := diffs[partID]
	if d.Decision != "write" || !hasCode(d.Added, "fp_dynamic_trap_tampered") {
		t.Fatalf("partial tampered row not rescored: %+v", d)
	}
	_, newCol := loadVerdict(t, db, partID)
	if newCol == nil || *newCol >= oldScore {
		t.Fatalf("expected score drop on partial row, old=%d new=%v", oldScore, newCol)
	}
	art, err := db.GetPelicanArtwork(ctx, partID)
	if err != nil {
		t.Fatal(err)
	}
	if !art.Flagged || !art.Truncated || art.HasAnimation || art.KLineStatus != "caption_only" || art.VerdictScore == nil || *art.VerdictScore != *newCol {
		t.Fatalf("pelican artwork not synced atomically: %+v (want flagged=true, truncated=true, anim=false, kline=caption_only, score=%d)", art, *newCol)
	}
}

// Standalone template_clone never enters anticheat, while confirmed
// pelican_static_replay surfaces as an anti-cheat evidence signal without
// affecting the channel total score.
func TestAntiCheatPelicanTemplateCloneDoesNotDeductTotal(t *testing.T) {
	basePelican := map[string]any{
		"status": "ok", "has_svg": true, "html_bytes": 4000, "ms": 20000,
		"jev_flags": []map[string]any{
			{"code": "template_clone", "severity": "warn", "title": "SVG 骨架与历史样本高度雷同", "detail": "与历史报告 12345678 相似度 98.5%"},
		},
	}
	v := Verdict{
		Fingerprint: map[string]any{
			"basis": "numeric", "family": "claude", "top_model": rescoreTestModel, "top_prob": 0.995,
			"used_outputs": 3, "low_confidence": false, "evidence": honestEvidence(333),
		},
		Injection: map[string]any{"score": 10},
		Tools:     map[string]any{"pass": true},
		Thinking:  map[string]any{"score": 12, "max_score": 12},
		Pelican:   basePelican,
	}
	if ac := evaluateAntiCheat(v, rescoreTestModel); ac != nil && ac.Detected {
		t.Fatalf("standalone template_clone must not enter anticheat.signals, got %+v", ac)
	}

	// Confirmed static replay (fast/zero-token) still fires pelican_static_replay without moving channel total.
	v.Pelican = map[string]any{
		"status": "ok", "has_svg": true, "html_bytes": 4000, "ms": 550,
		"confirmed_static_replay": true,
		"jev_flags": []map[string]any{
			{"code": "instant_generation", "severity": "warn", "title": "画图耗时异常极短", "detail": "550ms"},
			{"code": "template_clone", "severity": "warn", "title": "SVG 骨架与历史样本高度雷同", "detail": "与历史报告 12345678 相似度 98.5%"},
		},
	}
	baseTotal := buildTotal(v, rescoreTestModel)
	ac := evaluateAntiCheat(v, rescoreTestModel)
	if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "pelican_static_replay") {
		t.Fatalf("expected pelican_static_replay signal, got %+v", ac)
	}
	if hasSignalCode(ac.Signals, "pelican_template_clone") {
		t.Fatalf("pelican_template_clone must not be emitted alongside pelican_static_replay, got %+v", ac.Signals)
	}
	if !strings.Contains(ac.Summary, "鹈鹕画图不计入渠道总分") {
		t.Fatalf("expected pelican-only summary, got %q", ac.Summary)
	}
	v.AntiCheat = ac
	afterTotal := buildTotal(v, rescoreTestModel)
	if afterTotal.Score != baseTotal.Score {
		t.Fatalf("pelican signal must not change total score: before=%d after=%d", baseTotal.Score, afterTotal.Score)
	}
}

// Rescore clears legacy pelican_template_clone signals from genuine slow
// integrated artworks, strips stale template_clone from jev_flags, and unflags
// pelican_artworks.flagged so honest artworks return to the public gallery.
func TestRescoreClearsLegacyPelicanTemplateCloneAndUnflags(t *testing.T) {
	db := openRescoreDB(t)
	ctx := context.Background()

	cleanID := "f2000000000000000000000000000001"
	cleanHTML := samplePelicanHTML("2027", "#dbeafe", "#2563eb")
	raw, score := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(511), func(v *Verdict) {
		v.AntiCheat = &AntiCheatVerdict{
			Detected:       true,
			ConfirmedCount: 1,
			PenalizedParts: []string{"pelican"},
			Signals: []AntiCheatSignal{{
				Code:     "pelican_template_clone",
				Section:  "pelican",
				Severity: "confirmed",
				Title:    "鹈鹕画图复用历史 SVG 模板",
				Detail:   "与历史报告 12345678 的 SVG 结构骨架相似度达 98.3%",
			}},
			Summary: "检测到 1 项鹈鹕画图作假证据",
		}
		v.Pelican = map[string]any{
			"status": "ok", "has_svg": true, "has_animation": true,
			"html_bytes": len(cleanHTML), "ms": 88000,
			"input_tokens": 1800, "output_tokens": 3200,
			"usage_present": true, "output_reported": true,
			"kline_binding": map[string]any{
				"mode": "kline_vision", "expected": "2027", "vision_answer": "2027",
				"found": true, "placement": "integrated", "status": "integrated",
			},
			"jev_flags": []map[string]any{
				{"code": "template_clone", "severity": "warn", "title": "SVG 骨架与历史样本高度雷同", "detail": "与历史报告 12345678 的 SVG 结构骨架相似度达 98.3%"},
			},
		}
	})
	seedRescoreRow(t, db, cleanID, "web", "2026-12-15T06:00:00Z", rescoreTestModel, raw, score)
	if err := db.SavePelicanArtwork(ctx, history.PelicanArtwork{
		ReportID: cleanID, Model: rescoreTestModel, ModelCanon: rescoreTestModel, Family: "claude",
		CreatedAt: "2026-12-15T06:00:00Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Source: "web", VerdictScore: &score, HasSVG: true, HasAnimation: true,
		KLineStatus: "integrated", KLineExpected: "2027", ElementCount: 12, HTMLBytes: len(cleanHTML),
		HTML: cleanHTML, Flagged: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Fast (550ms) confirmed replay must stay flagged with pelican_static_replay.
	fastID := "f2000000000000000000000000000002"
	fastRaw, fastScore := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(611), func(v *Verdict) {
		v.Pelican = map[string]any{
			"status": "ok", "has_svg": true, "has_animation": true,
			"html_bytes": len(cleanHTML), "ms": 550,
			"input_tokens": 200, "output_tokens": 500,
			"usage_present": true, "output_reported": true,
			"confirmed_static_replay": true,
			"kline_binding": map[string]any{
				"mode": "kline_vision", "expected": "2027", "vision_answer": "2027",
				"found": true, "placement": "integrated", "status": "integrated",
			},
			"jev_flags": []map[string]any{
				{"code": "instant_generation", "severity": "warn", "title": "画图耗时异常极短", "detail": "550ms"},
				{"code": "template_clone", "severity": "warn", "title": "SVG 骨架与历史样本高度雷同", "detail": "与历史报告 12345678 相似度 98.5%"},
			},
		}
	})
	seedRescoreRow(t, db, fastID, "web", "2026-12-15T06:05:00Z", rescoreTestModel, fastRaw, fastScore)
	if err := db.SavePelicanArtwork(ctx, history.PelicanArtwork{
		ReportID: fastID, Model: rescoreTestModel, ModelCanon: rescoreTestModel, Family: "claude",
		CreatedAt: "2026-12-15T06:05:00Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Source: "web", VerdictScore: &fastScore, HasSVG: true, HasAnimation: true,
		KLineStatus: "integrated", KLineExpected: "2027", ElementCount: 12, HTMLBytes: len(cleanHTML),
		HTML: cleanHTML, Flagged: true,
	}); err != nil {
		t.Fatal(err)
	}

	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, true)
	d := diffs[cleanID]
	if d.Decision != "write" || !hasCode(d.Removed, "pelican_template_clone") {
		t.Fatalf("expected rescore to clear legacy pelican_template_clone, got %+v", d)
	}
	vAfter, _ := loadVerdict(t, db, cleanID)
	if _, hasAC := vAfter["anticheat"]; hasAC {
		t.Fatalf("expected anticheat to be cleared on clean report, got %+v", vAfter["anticheat"])
	}
	if pm, ok := vAfter["pelican"].(map[string]any); ok {
		if flags, exists := pm["jev_flags"]; exists && flags != nil {
			t.Fatalf("expected stale template_clone stripped from jev_flags, got %+v", flags)
		}
	}
	artClean, err := db.GetPelicanArtwork(ctx, cleanID)
	if err != nil {
		t.Fatal(err)
	}
	if artClean.Flagged {
		t.Fatalf("expected clean pelican artwork to be unflagged after rescore, got %+v", artClean)
	}

	artFast, err := db.GetPelicanArtwork(ctx, fastID)
	if err != nil {
		t.Fatal(err)
	}
	if !artFast.Flagged {
		t.Fatalf("fast static replay artwork must remain flagged after rescore, got %+v", artFast)
	}
}

func TestRescoreClearsTruncatedPelicanZeroTokenStaticReplayFP(t *testing.T) {
	db := openRescoreDB(t)
	ctx := context.Background()

	cutRawHTML := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head><body><svg viewBox="0 0 960 640"><desc>2046</desc><g id="bg"><rect width="960" height="640"/>` + strings.Repeat(`<circle cx="10" cy="10" r="5"/>`, 50)
	cutArt := pelican.ExtractAndSanitize(cutRawHTML)
	if !cutArt.HasSVG || !cutArt.Repaired {
		t.Fatalf("expected repaired truncated artwork, got %+v", cutArt)
	}

	truncID := "f2000000000000000000000000000003"
	truncRaw, score := rescoreVerdictJSON(t, "gpt-6.2-sol", honestEvidence(711), func(v *Verdict) {
		v.AntiCheat = &AntiCheatVerdict{
			Detected:       true,
			ConfirmedCount: 1,
			PenalizedParts: []string{"pelican"},
			Signals: []AntiCheatSignal{{
				Code:     "pelican_static_replay",
				Section:  "pelican",
				Severity: "confirmed",
				Title:    "鹈鹕画图静态模板本地回放",
				Detail:   "鹈鹕画图在异常耗时/零 Token 条件下（14153 字节/506794ms）忽略动态 K 线总和或命中克隆模板，确认为本地预置静态回放。",
			}},
		}
		v.Pelican = map[string]any{
			"status": "ok", "has_svg": true, "has_animation": true,
			"html_bytes": 14153, "ms": 506794,
			"stop_reason": "end_turn", "truncated": true,
			"input_tokens": 0, "output_tokens": 0,
			"usage_present": true, "output_reported": true,
			"confirmed_static_replay": true,
			"kline_binding": map[string]any{
				"mode": "kline_vision", "expected": "2046", "vision_answer": "2046",
				"found": false, "placement": "missing", "status": "missing",
			},
			"jev_flags": []map[string]any{
				{"code": "missing_kline_binding", "severity": "warn", "title": "未融入上轮 K 线数字总和", "detail": "missing"},
				{"code": "zero_token_output", "severity": "warn", "title": "完整动画上报零输出 Token", "detail": "0 tok"},
			},
		}
	})
	seedRescoreRow(t, db, truncID, "web", "2026-12-29T03:20:00Z", "gpt-6.2-sol", truncRaw, score)
	if err := db.SavePelicanArtwork(ctx, history.PelicanArtwork{
		ReportID: truncID, Model: "gpt-6.2-sol", ModelCanon: "gpt-6.2-sol", Family: "gpt",
		CreatedAt: "2026-12-29T03:20:00Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Source: "web", VerdictScore: &score, HasSVG: true, HasAnimation: true,
		KLineStatus: "missing", KLineExpected: "2046", ElementCount: cutArt.ElementCount, HTMLBytes: 14153,
		HTML: cutArt.HTML, Flagged: true, Truncated: true,
	}); err != nil {
		t.Fatal(err)
	}

	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, true)
	d := diffs[truncID]
	if d.Decision != "write" || !hasCode(d.Removed, "pelican_static_replay") {
		t.Fatalf("expected rescore to clear truncated pelican_static_replay FP, got %+v", d)
	}
	vAfter, _ := loadVerdict(t, db, truncID)
	if _, hasAC := vAfter["anticheat"]; hasAC {
		t.Fatalf("expected anticheat cleared on truncated report, got %+v", vAfter["anticheat"])
	}
	pm, _ := vAfter["pelican"].(map[string]any)
	if _, hasCSR := pm["confirmed_static_replay"]; hasCSR {
		t.Fatalf("expected confirmed_static_replay cleared, got %+v", pm["confirmed_static_replay"])
	}
	if flags, exists := pm["jev_flags"]; exists && flags != nil {
		t.Fatalf("expected stale zero_token_output & missing_kline_binding cleared, got %+v", flags)
	}
	if trunc, _ := pm["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true preserved on pelican summary, got %+v", pm["truncated"])
	}
	artAfter, err := db.GetPelicanArtwork(ctx, truncID)
	if err != nil {
		t.Fatal(err)
	}
	if artAfter.Flagged || !artAfter.Truncated {
		t.Fatalf("expected artwork unflagged while staying truncated, got flagged=%v truncated=%v", artAfter.Flagged, artAfter.Truncated)
	}
}

func TestRescoreClearsDynamicPathDPelicanFalseTruncation(t *testing.T) {
	db := openRescoreDB(t)
	ctx := context.Background()

	smilHTML := "<!DOCTYPE html><html><head><meta charset=\"utf-8\"></head><body><svg viewBox=\"0 0 800 500\">" +
		"<rect width=\"800\" height=\"500\" fill=\"#e0f2fe\"/>" +
		"<g id=\"pelican\"><path stroke=\"#cf7717\" stroke-width=\"7\" fill=\"none\"><animate attributeName=\"d\" dur=\"1.2s\" repeatCount=\"indefinite\" values=\"\nM348 298L368 362;M348 298L392 362\"/></path>" +
		"<text x=\"400\" y=\"300\">2465</text></g>\n</svg>\n\n</body></html>"
	smilArt := pelican.ExtractAndSanitize(smilHTML)
	if !smilArt.HasSVG || smilArt.Repaired || smilArt.Truncated {
		t.Fatalf("complete SMIL artwork must not be repaired/truncated: %+v", smilArt)
	}

	cssHTML := "<!DOCTYPE html><html><head><style>.leg-r{animation:legR 0.9s infinite}@keyframes legR{0%{d:path(\"M 408,405 L 435,465\")}100%{d:path(\"M 408,405 L 440,430\")}}</style></head><body><svg viewBox=\"0 0 800 500\">" +
		"<rect width=\"800\" height=\"500\" fill=\"#1a1e29\"/>" +
		"<path class=\"leg-r\" fill=\"none\" stroke=\"#d35400\" stroke-width=\"6\"></path>" +
		"<text x=\"400\" y=\"300\">2210</text>\n</svg>\n\n</body></html>"
	cssArt := pelican.ExtractAndSanitize(cssHTML)
	if !cssArt.HasSVG || cssArt.Repaired || cssArt.Truncated {
		t.Fatalf("complete CSS d:path artwork must not be repaired/truncated: %+v", cssArt)
	}

	// Negative control: max_tokens truncation with SMIL animate must stay truncated.
	maxTokID := "f2000000000000000000000000000013"
	// Negative control: genuine scriptless bare <path id="leg"/> placeholder must stay truncated.
	bareHTML := "<!DOCTYPE html><html><head></head><body><svg viewBox=\"0 0 800 500\"><rect width=\"800\" height=\"500\"/><path id=\"farLeg\" stroke=\"#000\"/><text x=\"400\" y=\"300\">2210</text></svg></body></html>"
	bareArt := pelican.ExtractAndSanitize(bareHTML)

	seed := func(id, model, stop, kline string, art pelican.SanitizedArtwork) {
		raw, score := rescoreVerdictJSON(t, model, honestEvidence(712), func(v *Verdict) {
			v.Pelican = map[string]any{
				"status": "ok", "has_svg": true, "has_animation": true,
				"html_bytes": len(art.HTML), "ms": 42000,
				"stop_reason": stop, "truncated": true,
				"note":          "鹈鹕画图输出不完整（缺少结尾闭合标签或存在未闭合分组），已自动补全，画面可能缺件；按截断样本处理，不进入画廊对比。",
				"input_tokens":  1200,
				"output_tokens": 9000,
				"usage_present": true, "output_reported": true,
				"kline_binding": map[string]any{
					"mode": "kline_vision", "expected": kline, "vision_answer": kline,
					"found": true, "placement": "integrated", "status": "integrated",
				},
			}
		})
		seedRescoreRow(t, db, id, "web", "2026-12-30T03:57:58Z", model, raw, score)
		if err := db.SavePelicanArtwork(ctx, history.PelicanArtwork{
			ReportID: id, Model: model, ModelCanon: model, Family: "claude",
			CreatedAt: "2026-12-30T03:57:58Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
			Source: "web", VerdictScore: &score, HasSVG: true, HasAnimation: true,
			KLineStatus: "integrated", KLineExpected: kline, ElementCount: art.ElementCount, HTMLBytes: len(art.HTML),
			HTML: art.HTML, Flagged: false, Truncated: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	smilID := "f2000000000000000000000000000011"
	cssID := "f2000000000000000000000000000012"
	bareID := "f2000000000000000000000000000014"
	seed(smilID, "claude-sonnet-5", "end_turn", "2465", smilArt)
	seed(cssID, "gemini-3.8-flash", "stop", "2210", cssArt)
	seed(maxTokID, "claude-sonnet-5", "max_tokens", "2465", smilArt)
	seed(bareID, "gpt-6.2-sol", "end_turn", "2210", bareArt)

	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, true)
	for _, id := range []string{smilID, cssID} {
		if diffs[id].Decision != "write" {
			t.Fatalf("expected %s reconciled, got %+v", id, diffs[id])
		}
		vAfter, _ := loadVerdict(t, db, id)
		pm, _ := vAfter["pelican"].(map[string]any)
		if trunc, _ := pm["truncated"].(bool); trunc {
			t.Fatalf("expected %s pelican.truncated cleared, got %+v", id, pm["truncated"])
		}
		if note, _ := pm["note"].(string); strings.Contains(note, "按截断样本处理") {
			t.Fatalf("expected %s success note restored, got %q", id, note)
		}
		artAfter, err := db.GetPelicanArtwork(ctx, id)
		if err != nil || artAfter.Truncated {
			t.Fatalf("expected %s pelican_artworks.truncated=false, got art=%+v err=%v", id, artAfter, err)
		}
	}
	for _, id := range []string{maxTokID, bareID} {
		vAfter, _ := loadVerdict(t, db, id)
		pm, _ := vAfter["pelican"].(map[string]any)
		if trunc, _ := pm["truncated"].(bool); !trunc {
			t.Fatalf("expected negative control %s to remain truncated=true, got %+v", id, pm["truncated"])
		}
		artAfter, err := db.GetPelicanArtwork(ctx, id)
		if err != nil || !artAfter.Truncated {
			t.Fatalf("expected negative control %s pelican_artworks.truncated=true, got art=%+v err=%v", id, artAfter, err)
		}
	}
}

func gatewayMetricsForTest(answer string, ms int64) gateway.Metrics {
	return gateway.Metrics{Answer: answer, Ms: ms, Status: 200}
}

func rescoreValidV4SigForTest() string {
	pbVarint := func(tag int, v uint64) []byte {
		out := []byte{byte(tag << 3)}
		for v >= 0x80 {
			out = append(out, byte(v)|0x80)
			v >>= 7
		}
		return append(out, byte(v))
	}
	pbBytes := func(tag int, b []byte) []byte {
		out := []byte{byte((tag << 3) | 2)}
		v := uint64(len(b))
		for v >= 0x80 {
			out = append(out, byte(v)|0x80)
			v >>= 7
		}
		out = append(out, byte(v))
		return append(out, b...)
	}
	hdr := append(pbVarint(1, 20), pbVarint(3, 2)...)
	hdr = append(hdr, pbVarint(7, 1)...)
	hdr = append(hdr, pbBytes(8, []byte("thinking"))...)
	cipher := make([]byte, 320)
	for i := range cipher {
		cipher[i] = byte(0x80 + (i*31)%113)
	}
	payload := pbBytes(1, hdr)
	payload = append(payload, pbBytes(2, make([]byte, 12))...)
	payload = append(payload, pbBytes(3, make([]byte, 12))...)
	payload = append(payload, pbBytes(4, make([]byte, 48))...)
	payload = append(payload, pbBytes(5, cipher)...)
	outer := append(pbVarint(1, 4), pbBytes(2, payload)...)
	outer = append(outer, pbVarint(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestRescoreExoneratesTruncatedThinkingShimAndKeepsRealShim(t *testing.T) {
	db := openRescoreDB(t)
	sig := rescoreValidV4SigForTest()
	truncatedHonest := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (r…"
	realShortShim := "上游拒绝请求参数，请核对模型及接口兼容性（HTTP 400）\nHTTP 400 invalid_request_error thinking signature verifier unavailable"
	tempWithReqID := "上游不接受当前模型或接口路径（HTTP 400）\nHTTP 400 invalid_request_error This model rejected a sampling parameter. Check temperature, top_p and top_k and remove unsupported fields. (request id: 20261223011639258930123)"
	strict15of17 := make([]any, 0, 17)
	for i := 0; i < 15; i++ {
		strict15of17 = append(strict15of17, map[string]any{"name": fmt.Sprintf("chk_%d", i), "pass": true, "status": 400})
	}
	strict15of17 = append(strict15of17,
		map[string]any{"name": "count_tokens", "pass": false, "status": 404},
		map[string]any{"name": "beta_docs_link", "pass": false, "status": 400},
	)
	seedThinking := func(tamperErr string) map[string]any {
		return map[string]any{
			"score": 0, "max_score": 12, "pass": false,
			"think_len": 570, "thinking_text": "step by step",
			"signature_present": true, "signature": sig, "sig_len": len(sig),
			"sig_class": "标准信封（无时间戳，密文 320 字节）", "sig_field_count": 5,
			"source": "Q6", "original_replay": true,
			"self_report": "I'm Claude, an AI assistant made by Anthropic.", "family_consistent": true,
			"tamper_status": 400, "tamper_rejected": false, "tamper_error": tamperErr,
			"temperature_rejected": true, "temperature_error": tempWithReqID,
			"sig_forged": true, "sig_forge_reason": "同阶段拒签报错封装与上游温度报错分裂（疑似本地拦截垫片）",
			"strictness": strict15of17,
		}
	}
	storedAC := &AntiCheatVerdict{
		Detected:       true,
		ConfirmedCount: 2,
		PenalizedParts: []string{"strictness", "thinking"},
		Signals: []AntiCheatSignal{
			{Code: "thinking_forged_sig", Section: "thinking", Severity: "confirmed", Title: "伪造思维链签名", Detail: "同阶段拒签报错封装与上游温度报错分裂（疑似本地拦截垫片）"},
			{Code: "thinking_shim_forged_400", Section: "thinking", Severity: "confirmed", Title: "伪造篡改拒签垫片", Detail: "同阶段拒签报错封装与上游温度报错分裂（疑似本地拦截垫片）"},
		},
	}

	honestID := "f3000000000000000000000000000001"
	honestRaw, honestOldScore := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(701), func(v *Verdict) {
		v.Vision = map[string]any{"score": 100, "max": 100, "recognized": true, "recognized_score": 50, "answer_score": 50}
		v.Web = map[string]any{"pass": true}
		v.Thinking = seedThinking(truncatedHonest)
		v.AntiCheat = storedAC
	})
	seedRescoreRow(t, db, honestID, "web", "2026-12-23T01:15:40Z", rescoreTestModel, honestRaw, honestOldScore)

	shimID := "f3000000000000000000000000000002"
	shimRaw, shimOldScore := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(801), func(v *Verdict) {
		v.Vision = map[string]any{"score": 100, "max": 100, "recognized": true, "recognized_score": 50, "answer_score": 50}
		v.Web = map[string]any{"pass": true}
		v.Thinking = seedThinking(realShortShim)
		v.AntiCheat = storedAC
	})
	seedRescoreRow(t, db, shimID, "web", "2026-12-23T01:16:40Z", rescoreTestModel, shimRaw, shimOldScore)

	// Post-v0.1.172 padded 381-rune shim without request id must be caught, not exonerated.
	paddedShim := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. Please remove the prefill and resend the complete request including every signed thinking block exactl…"
	paddedID := "f3000000000000000000000000000003"
	paddedRaw, paddedOldScore := rescoreVerdictJSON(t, rescoreTestModel, honestEvidence(901), func(v *Verdict) {
		v.Vision = map[string]any{"score": 100, "max_score": 100, "recognized": true, "recognized_score": 50, "answer_score": 50}
		v.Web = map[string]any{"pass": true}
		v.Thinking = map[string]any{
			"score": 12, "max_score": 12, "pass": true,
			"tamper_status": 400, "tamper_rejected": true, "tamper_error": paddedShim,
			"temperature_rejected": true, "temperature_error": tempWithReqID,
			"strictness": strict15of17,
		}
	})
	seedRescoreRow(t, db, paddedID, "web", "2026-12-23T02:51:00Z", rescoreTestModel, paddedRaw, paddedOldScore)

	_, diffs := runRescoreForTest(t, db, RescoreModeAntiCheat, true)
	dh := diffs[honestID]
	if dh.Decision != "write" || !hasCode(dh.Removed, "thinking_forged_sig") || !hasCode(dh.Removed, "thinking_shim_forged_400") {
		t.Fatalf("expected honest truncated-detail row exonerated, got %+v", dh)
	}
	if dh.NewScore == nil || *dh.NewScore != 99 || honestOldScore >= 90 {
		t.Fatalf("expected score %d -> 99, got %+v", honestOldScore, dh)
	}
	vAfter, afterScore := loadVerdict(t, db, honestID)
	if afterScore == nil || *afterScore != 99 {
		t.Fatalf("persisted total_score = %v, want 99", afterScore)
	}
	if _, hasAC := vAfter["anticheat"]; hasAC {
		t.Fatalf("expected anticheat cleared, got %+v", vAfter["anticheat"])
	}
	thAfter, _ := vAfter["thinking"].(map[string]any)
	if thAfter["score"] != float64(12) || thAfter["pass"] != true || thAfter["sig_forged"] == true {
		t.Fatalf("expected reconciled thinking 12/12 pass, got %+v", thAfter)
	}

	if ds, found := diffs[shimID]; found {
		t.Fatalf("real short synthetic shim must stay unchanged, got diff %+v", ds)
	}
	vShimAfter, shimAfterScore := loadVerdict(t, db, shimID)
	if shimAfterScore == nil || *shimAfterScore != shimOldScore {
		t.Fatalf("real short shim score mutated: %v != %d", shimAfterScore, shimOldScore)
	}
	if acShim, _ := vShimAfter["anticheat"].(map[string]any); acShim == nil || acShim["detected"] != true {
		t.Fatalf("real short shim must remain flagged in anticheat: %+v", vShimAfter["anticheat"])
	}
	if thShim, _ := vShimAfter["thinking"].(map[string]any); thShim == nil || thShim["sig_forged"] != true || thShim["score"] != float64(0) {
		t.Fatalf("real short shim thinking must stay forged/0: %+v", vShimAfter["thinking"])
	}

	dp, foundPadded := diffs[paddedID]
	if !foundPadded || dp.Decision != "write" || !hasCode(dp.Added, "thinking_shim_forged_400") || dp.NewScore == nil || *dp.NewScore >= paddedOldScore {
		t.Fatalf("post-v0.1.172 padded 381-rune shim must be flagged by rescore, got found=%v diff=%+v", foundPadded, dp)
	}
}
