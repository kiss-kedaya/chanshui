package history

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestFindFingerprintReplayMatchBeforeStrictlyEarlier(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	seq := genPseudoSeq(9001, 160)
	id1 := "11111111111111111111111111111111"
	id2 := "22222222222222222222222222222222"
	row1, err := store.CreateJob(ctx, Record{
		ReportID: id1, CreatedAt: "2026-12-15T00:00:00Z", BaseURL: "https://a.invalid",
		Model: "gpt-6-astra", Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", "")
	if err != nil {
		t.Fatal(err)
	}
	row2, err := store.CreateJob(ctx, Record{
		ReportID: id2, CreatedAt: "2026-12-15T00:07:00Z", BaseURL: "https://b.invalid",
		Model: "gpt-6-astra", Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", "")
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).Unix()
	samples := []FingerprintSample{{SampleID: "numeric-1", Nums: seq}}
	if err := store.IndexFingerprintSamples(ctx, id1, "gpt-6-astra", exp, samples); err != nil {
		t.Fatal(err)
	}
	if err := store.IndexFingerprintSamples(ctx, id2, "gpt-6-astra", exp, samples); err != nil {
		t.Fatal(err)
	}

	// Earlier row1 must NOT match later row2.
	hit, err := store.FindFingerprintReplayMatchBefore(ctx, id1, row1, samples)
	if err != nil {
		t.Fatal(err)
	}
	if hit != nil {
		t.Fatalf("earlier report matched later report: %+v", hit)
	}
	// Later row2 MUST match earlier row1.
	hit, err = store.FindFingerprintReplayMatchBefore(ctx, id2, row2, samples)
	if err != nil {
		t.Fatal(err)
	}
	if hit == nil || hit.MatchedReportID != id1 {
		t.Fatalf("later report did not match earlier report: %+v", hit)
	}
}

func TestApplyRescoreBatchOptimisticCASAndPelicanSync(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	id := "33333333333333333333333333333333"
	orig := `{"total":{"score":98}}`
	rowID, err := store.CreateJob(ctx, Record{
		ReportID: id, CreatedAt: "2026-12-14T18:41:00Z", BaseURL: "https://a.invalid",
		Model: "claude-opus-5-5", Verdict: json.RawMessage(orig), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", "")
	if err != nil {
		t.Fatal(err)
	}
	s98 := 98
	if err := store.UpdateJob(ctx, Record{ReportID: id, Status: "done", Verdict: json.RawMessage(orig), TotalScore: &s98}, json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePelicanArtwork(ctx, PelicanArtwork{
		ReportID: id, Model: "claude-opus-5-5", ModelCanon: "claude-opus-5-5", Family: "claude",
		CreatedAt: "2026-12-14T18:41:00Z", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		VerdictScore: &s98, HasSVG: true, HasAnimation: true, KLineStatus: "integrated", HTML: "<svg></svg>",
	}); err != nil {
		t.Fatal(err)
	}

	// Wrong OldVerdict -> CAS skips update (0 applied), pelican untouched.
	s67 := 67
	tr := true
	n, err := store.ApplyRescoreBatch(ctx, []RescoreUpdate{{
		ID: rowID, ReportID: id, OldVerdict: `{"stale":true}`, NewVerdict: `{"total":{"score":67}}`,
		TotalScore: &s67, PelicanTouch: true, PelicanFlagged: true, PelicanTrunc: &tr,
	}})
	if err != nil || n != 0 {
		t.Fatalf("stale CAS expected 0 applied, got n=%d err=%v", n, err)
	}
	art, err := store.GetPelicanArtwork(ctx, id)
	if err != nil || art.Flagged || art.Truncated {
		t.Fatalf("pelican must not mutate on CAS miss: %+v err=%v", art, err)
	}

	// Matching OldVerdict -> applies atomically to both detections and pelican_artworks.
	f := false
	ks := "missing"
	n, err = store.ApplyRescoreBatch(ctx, []RescoreUpdate{{
		ID: rowID, ReportID: id, OldVerdict: orig, NewVerdict: `{"total":{"score":67}}`,
		TotalScore: &s67, PelicanTouch: true, PelicanFlagged: true, PelicanTrunc: &tr,
		PelicanAnim: &f, PelicanKLine: &ks,
	}})
	if err != nil || n != 1 {
		t.Fatalf("expected 1 applied, got n=%d err=%v", n, err)
	}
	art, err = store.GetPelicanArtwork(ctx, id)
	if err != nil || !art.Flagged || !art.Truncated || art.HasAnimation || art.KLineStatus != "missing" || art.VerdictScore == nil || *art.VerdictScore != 67 {
		t.Fatalf("pelican mismatch after apply: %+v err=%v", art, err)
	}
}
