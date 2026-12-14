package history

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func genPseudoSeq(seed uint64, n int) []int {
	out := make([]int, n)
	x := seed
	for i := 0; i < n; i++ {
		x = x*6364136223846793005 + 1442695040888963407
		out[i] = 1 + int((x>>33)%355)
	}
	return out
}

func TestFingerprintReplayIndexPrefixAndShiftedRunAndZeroFP(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	exp := time.Now().Add(24 * time.Hour).Unix()

	bankSeq := genPseudoSeq(0x11223344, 344)
	if err := store.IndexFingerprintSamples(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "claude-opus-5-5", exp, []FingerprintSample{
		{SampleID: "numeric-1", Nums: bankSeq},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 100% prefix of shorter sequence (length 120) -> HIT full_prefix.
	hit, err := store.FindFingerprintReplayMatch(ctx, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", []FingerprintSample{
		{SampleID: "numeric-1", Nums: bankSeq[:120]},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hit == nil || hit.MatchKind != "full_prefix" || hit.MatchLen != 120 || hit.MatchedReportID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("expected full_prefix hit len=120, got %+v", hit)
	}

	// 2. Shifted slice matching 160 consecutive integers starting at offset 73 -> HIT consecutive_run.
	shifted := append(genPseudoSeq(0x998877, 45), bankSeq[73:233]...)
	shifted = append(shifted, genPseudoSeq(0x554433, 40)...)
	hitShifted, err := store.FindFingerprintReplayMatch(ctx, "cccccccccccccccccccccccccccccccc", []FingerprintSample{
		{SampleID: "numeric-2", Nums: shifted},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hitShifted == nil || hitShifted.MatchKind != "consecutive_run" || hitShifted.MatchLen != 160 {
		t.Fatalf("expected consecutive_run hit len=160, got %+v", hitShifted)
	}

	// 3. Same report ID must never self-match (e.g. on retry).
	selfHit, err := store.FindFingerprintReplayMatch(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", []FingerprintSample{
		{SampleID: "numeric-1", Nums: bankSeq},
	})
	if err != nil {
		t.Fatal(err)
	}
	if selfHit != nil {
		t.Fatalf("expected self-report exclusion, got %+v", selfHit)
	}

	// 4. Natural short prefix overlap (<= 42 integers) must NOT trigger.
	natural := append(append([]int(nil), bankSeq[:42]...), genPseudoSeq(0xdeadbeef, 280)...)
	natHit, err := store.FindFingerprintReplayMatch(ctx, "dddddddddddddddddddddddddddddddd", []FingerprintSample{
		{SampleID: "numeric-1", Nums: natural},
	})
	if err != nil {
		t.Fatal(err)
	}
	if natHit != nil {
		t.Fatalf("natural 42-int prefix overlap must not trigger replay hit: %+v", natHit)
	}

	// 5. Trivial counting sequence 1,2,3... must NOT trigger false positive.
	counting := make([]int, 200)
	for i := range counting {
		counting[i] = 1 + i
	}
	if err := store.IndexFingerprintSamples(ctx, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "broken-model", exp, []FingerprintSample{
		{SampleID: "numeric-1", Nums: counting},
	}); err != nil {
		t.Fatal(err)
	}
	countHit, err := store.FindFingerprintReplayMatch(ctx, "ffffffffffffffffffffffffffffffff", []FingerprintSample{
		{SampleID: "numeric-1", Nums: counting},
	})
	if err != nil {
		t.Fatal(err)
	}
	if countHit != nil {
		t.Fatalf("trivial arithmetic sequence must not false-trigger: %+v", countHit)
	}

	// 5b. Oscillating low-distinct sequence (1,2,1,2...) must NOT be indexed or pollute anchor buckets.
	osc := make([]int, 220)
	for i := range osc {
		osc[i] = 1 + (i % 2)
	}
	if err := store.IndexFingerprintSamples(ctx, "01010101010101010101010101010101", "broken-osc", exp, []FingerprintSample{
		{SampleID: "numeric-1", Nums: osc},
	}); err != nil {
		t.Fatal(err)
	}
	var oscRows int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fingerprint_samples WHERE report_id='01010101010101010101010101010101'`).Scan(&oscRows); err != nil {
		t.Fatal(err)
	}
	if oscRows != 0 {
		t.Fatalf("low-distinct oscillating sequence should not be indexed, got %d rows", oscRows)
	}

	// 6. Expired samples are purged and no longer match.
	expiredAt := time.Now().Add(-time.Hour).Unix()
	if err := store.IndexFingerprintSamples(ctx, "11111111111111111111111111111111", "old-model", expiredAt, []FingerprintSample{
		{SampleID: "numeric-1", Nums: genPseudoSeq(0x777, 200)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PurgeExpired(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	expHit, err := store.FindFingerprintReplayMatch(ctx, "22222222222222222222222222222222", []FingerprintSample{
		{SampleID: "numeric-1", Nums: genPseudoSeq(0x777, 200)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if expHit != nil {
		t.Fatalf("expired sample must not match: %+v", expHit)
	}
}

func TestBackfillFingerprintIndexOnce(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	seq := genPseudoSeq(0x4242, 310)
	verdict, _ := json.Marshal(map[string]any{
		"fingerprint": map[string]any{
			"basis": "numeric",
			"evidence": []map[string]any{
				{"id": "numeric-1", "answer": encodeNumsCSV(seq)},
			},
		},
	})
	if _, err := store.CreateJob(ctx, Record{
		ReportID:  "1234567890abcdef1234567890abcdef",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		BaseURL:   "https://example.invalid",
		Model:     "claude-opus-5-5",
		Verdict:   verdict,
		Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}

	extract := func(raw json.RawMessage) []FingerprintSample {
		var doc struct {
			Fingerprint struct {
				Evidence []struct {
					ID     string `json:"id"`
					Answer string `json:"answer"`
				} `json:"evidence"`
			} `json:"fingerprint"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return nil
		}
		var out []FingerprintSample
		for _, ev := range doc.Fingerprint.Evidence {
			nums := decodeNumsCSV(ev.Answer)
			if len(nums) >= 120 {
				out = append(out, FingerprintSample{SampleID: ev.ID, Nums: nums})
			}
		}
		return out
	}

	repN, sampN, done, err := store.BackfillFingerprintIndexOnce(ctx, "test_fp_backfill_v1", extract)
	if err != nil || done || repN != 1 || sampN != 1 {
		t.Fatalf("first backfill got rep=%d samp=%d done=%v err=%v", repN, sampN, done, err)
	}
	// Second run is idempotent no-op.
	_, _, done2, err := store.BackfillFingerprintIndexOnce(ctx, "test_fp_backfill_v1", extract)
	if err != nil || !done2 {
		t.Fatalf("second backfill should report alreadyDone=true, got done=%v err=%v", done2, err)
	}

	// Lookup immediately hits the backfilled sample.
	hit, err := store.FindFingerprintReplayMatch(ctx, "fedcba0987654321fedcba0987654321", []FingerprintSample{
		{SampleID: "numeric-1", Nums: seq[:200]},
	})
	if err != nil || hit == nil || hit.MatchedReportID != "1234567890abcdef1234567890abcdef" {
		t.Fatalf("expected hit against backfilled report, got hit=%+v err=%v", hit, err)
	}
}

func TestBackfillFingerprintIndexChunkedMultiBatch(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	// Insert 235 reports (> batchLimit=200) to exercise multi-batch keyset pagination.
	const totalReports = 235
	var lastSeq []int
	var lastID string
	for i := 0; i < totalReports; i++ {
		seq := genPseudoSeq(uint64(1000+i), 150)
		rid := "aa000000000000000000000000000000"
		rid = rid[:24] + leftPadHex8(i+1)
		lastSeq = seq
		lastID = rid
		verdict, _ := json.Marshal(map[string]any{
			"fingerprint": map[string]any{
				"basis": "numeric",
				"evidence": []map[string]any{
					{"id": "numeric-1", "answer": encodeNumsCSV(seq)},
				},
			},
		})
		if _, err := store.CreateJob(ctx, Record{
			ReportID:  rid,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
			BaseURL:   "https://example.invalid",
			Model:     "claude-opus-5",
			Verdict:   verdict,
			Questions: json.RawMessage(`[]`),
		}, json.RawMessage(`[]`), "", ""); err != nil {
			t.Fatalf("seed report %d: %v", i, err)
		}
	}

	extract := func(raw json.RawMessage) []FingerprintSample {
		var doc struct {
			Fingerprint struct {
				Evidence []struct {
					ID     string `json:"id"`
					Answer string `json:"answer"`
				} `json:"evidence"`
			} `json:"fingerprint"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return nil
		}
		var out []FingerprintSample
		for _, ev := range doc.Fingerprint.Evidence {
			nums := decodeNumsCSV(ev.Answer)
			if len(nums) >= 120 {
				out = append(out, FingerprintSample{SampleID: ev.ID, Nums: nums})
			}
		}
		return out
	}

	repN, sampN, done, err := store.BackfillFingerprintIndexOnce(ctx, "test_chunked_v1", extract)
	if err != nil || done || repN != totalReports || sampN != totalReports {
		t.Fatalf("chunked backfill got rep=%d samp=%d done=%v err=%v", repN, sampN, done, err)
	}
	hit, err := store.FindFingerprintReplayMatch(ctx, "ffffffffffffffffffffffffffffffff", []FingerprintSample{
		{SampleID: "numeric-1", Nums: lastSeq},
	})
	if err != nil || hit == nil || hit.MatchedReportID != lastID {
		t.Fatalf("expected hit on report in 2nd batch (%s), got hit=%+v err=%v", lastID, hit, err)
	}
}

func leftPadHex8(n int) string {
	const digits = "0123456789abcdef"
	var buf [8]byte
	for i := 7; i >= 0; i-- {
		buf[i] = digits[n&0xf]
		n >>= 4
	}
	return string(buf[:])
}
