package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"
)

const (
	fpIndexWindow          = 32
	fpIndexStride          = 100
	fpIndexMaxNums         = 512
	fpReplayMinPrefixLen   = 120
	fpReplayMinRunLen      = 150
	fpReplayMinDistinct    = 15
	fpAnchorQueryBatchSize = 200
)

// FingerprintSample is one parsed numeric 1..355 fingerprint sequence belonging
// to a detection report.
type FingerprintSample struct {
	SampleID string
	Nums     []int
}

// FingerprintReplayHit describes a confirmed cross-report match against an
// earlier stored numeric fingerprint sequence.
type FingerprintReplayHit struct {
	QuerySampleID   string `json:"query_sample_id"`
	MatchedReportID string `json:"matched_report_id"`
	MatchedModel    string `json:"matched_model"`
	MatchedSampleID string `json:"matched_sample_id"`
	MatchKind       string `json:"match_kind"` // "full_prefix" | "consecutive_run"
	MatchLen        int    `json:"match_len"`
	Distinct        int    `json:"distinct"`
	QueryLen        int    `json:"query_len"`
	MatchedLen      int    `json:"matched_len"`
}

func hashIntWindow(nums []int) string {
	h := fnv.New64a()
	var buf [4]byte
	for _, v := range nums {
		buf[0] = byte(v)
		buf[1] = byte(v >> 8)
		buf[2] = byte(v >> 16)
		buf[3] = byte(v >> 24)
		_, _ = h.Write(buf[:])
	}
	return fmt.Sprintf("%016x", h.Sum64())
}

func encodeNumsCSV(nums []int) string {
	var b strings.Builder
	b.Grow(len(nums) * 4)
	for i, v := range nums {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(v))
	}
	return b.String()
}

func decodeNumsCSV(raw string) []int {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if v, err := strconv.Atoi(p); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func countDistinctInts(seq []int) int {
	seen := make(map[int]struct{}, len(seq))
	for _, v := range seq {
		seen[v] = struct{}{}
	}
	return len(seen)
}

func isTrivialArithmeticSeq(seq []int) bool {
	if len(seq) < 20 {
		return false
	}
	counts := make(map[int]int, 16)
	maxFreq := 0
	for i := 1; i < len(seq); i++ {
		d := seq[i] - seq[i-1]
		counts[d]++
		if counts[d] > maxFreq {
			maxFreq = counts[d]
		}
	}
	return maxFreq*100/(len(seq)-1) >= 85
}

func commonPrefixInts(a, b []int) (prefixLen, distinct int) {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for prefixLen < n && a[prefixLen] == b[prefixLen] {
		prefixLen++
	}
	if prefixLen == 0 {
		return 0, 0
	}
	seen := make(map[int]struct{}, prefixLen)
	for _, v := range a[:prefixLen] {
		seen[v] = struct{}{}
	}
	return prefixLen, len(seen)
}

func longestCommonRunInts(a, b []int) (bestLen, bestDistinct, startA int) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0, 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	bestEndA := 0
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > bestLen {
					bestLen = cur[j]
					bestEndA = i
				}
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
	}
	if bestLen == 0 {
		return 0, 0, 0
	}
	startA = bestEndA - bestLen
	seen := make(map[int]struct{}, bestLen)
	for _, v := range a[startA:bestEndA] {
		seen[v] = struct{}{}
	}
	return bestLen, len(seen), startA
}

// IndexFingerprintSamples inserts or updates one report's numeric 1..355
// sequences (>= 120 integers) and their strided 32-integer anchor hashes in
// SQLite. Stride 100 with window 32 mathematically guarantees at least one
// anchor falls completely inside any >= 150-integer consecutive run and inside
// any >= 120-integer prefix starting at index 0.
func (s *Store) IndexFingerprintSamples(ctx context.Context, reportID, model string, expiresAt int64, samples []FingerprintSample) error {
	if s == nil || s.db == nil || reportID == "" || len(samples) == 0 {
		return nil
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if expiresAt <= 0 {
		expiresAt = now + int64(JobTTL.Seconds())
	}
	tx, err := s.db.BeginTx(opCtx, nil)
	if err != nil {
		return fmt.Errorf("history: fp index tx: %w", err)
	}
	defer tx.Rollback()
	if err := indexFingerprintSamplesTx(opCtx, tx, reportID, model, now, expiresAt, samples); err != nil {
		return err
	}
	return tx.Commit()
}

func indexFingerprintSamplesTx(ctx context.Context, tx *sql.Tx, reportID, model string, createdAt, expiresAt int64, samples []FingerprintSample) error {
	for _, sample := range samples {
		nums := sample.Nums
		if len(nums) > fpIndexMaxNums {
			nums = nums[:fpIndexMaxNums]
		}
		if len(nums) < fpReplayMinPrefixLen || countDistinctInts(nums) < fpReplayMinDistinct || isTrivialArithmeticSeq(nums) {
			continue
		}
		sampleID := sample.SampleID
		if sampleID == "" {
			sampleID = "sample"
		}
		csv := encodeNumsCSV(nums)
		var existingPK int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM fingerprint_samples WHERE report_id=? AND sample_id=?`,
			reportID, sampleID,
		).Scan(&existingPK)
		if err == nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE fingerprint_samples SET model=?, num_count=?, nums_csv=?, expires_at=? WHERE id=?`,
				model, len(nums), csv, expiresAt, existingPK,
			); err != nil {
				return fmt.Errorf("history: fp index update: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM fingerprint_sample_anchors WHERE sample_pk=?`, existingPK); err != nil {
				return fmt.Errorf("history: fp index clear anchors: %w", err)
			}
		} else if err == sql.ErrNoRows {
			res, err := tx.ExecContext(ctx,
				`INSERT INTO fingerprint_samples(report_id, model, sample_id, num_count, nums_csv, created_at, expires_at)
				 VALUES(?,?,?,?,?,?,?)`,
				reportID, model, sampleID, len(nums), csv, createdAt, expiresAt,
			)
			if err != nil {
				return fmt.Errorf("history: fp index insert: %w", err)
			}
			existingPK, err = res.LastInsertId()
			if err != nil {
				return err
			}
		} else {
			return fmt.Errorf("history: fp index lookup: %w", err)
		}

		for off := 0; off+fpIndexWindow <= len(nums); off += fpIndexStride {
			h := hashIntWindow(nums[off : off+fpIndexWindow])
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO fingerprint_sample_anchors(anchor_hash, sample_pk, offset_idx) VALUES(?,?,?)`,
				h, existingPK, off,
			); err != nil {
				return fmt.Errorf("history: fp index anchor: %w", err)
			}
		}
	}
	return nil
}

// FindFingerprintReplayMatch searches earlier indexed reports (excluding
// excludeReportID) for any sequence matching >= 150 consecutive integers OR
// 100% prefix of the shorter sequence (length >= 120) with >= 15 distinct
// non-trivial values.
func (s *Store) FindFingerprintReplayMatch(ctx context.Context, excludeReportID string, samples []FingerprintSample) (*FingerprintReplayHit, error) {
	return s.findFingerprintReplayMatch(ctx, excludeReportID, 0, samples)
}

// FindFingerprintReplayMatchBefore is the historical-rescore variant: it only
// matches samples whose parent detection row id is strictly smaller than
// beforeRowID, reproducing the live "earlier reports only" semantics so an
// honest original report can never be flagged by a later replay of its data.
func (s *Store) FindFingerprintReplayMatchBefore(ctx context.Context, excludeReportID string, beforeRowID int64, samples []FingerprintSample) (*FingerprintReplayHit, error) {
	if beforeRowID <= 0 {
		return nil, nil
	}
	return s.findFingerprintReplayMatch(ctx, excludeReportID, beforeRowID, samples)
}

func (s *Store) findFingerprintReplayMatch(ctx context.Context, excludeReportID string, beforeRowID int64, samples []FingerprintSample) (*FingerprintReplayHit, error) {
	if s == nil || s.db == nil || len(samples) == 0 {
		return nil, nil
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()

	type candidateRow struct {
		pk       int64
		reportID string
		model    string
		sampleID string
		nums     []int
	}

	var bestHit *FingerprintReplayHit
	betterHit := func(a, b *FingerprintReplayHit) bool {
		if b == nil {
			return true
		}
		if a.MatchLen != b.MatchLen {
			return a.MatchLen > b.MatchLen
		}
		return a.MatchKind == "full_prefix" && b.MatchKind != "full_prefix"
	}

	for _, q := range samples {
		nums := q.Nums
		if len(nums) > fpIndexMaxNums {
			nums = nums[:fpIndexMaxNums]
		}
		if len(nums) < fpReplayMinPrefixLen || countDistinctInts(nums) < fpReplayMinDistinct || isTrivialArithmeticSeq(nums) {
			continue
		}
		seenHashes := make(map[string]struct{}, len(nums))
		hashes := make([]string, 0, len(nums))
		for i := 0; i+fpIndexWindow <= len(nums); i++ {
			h := hashIntWindow(nums[i : i+fpIndexWindow])
			if _, ok := seenHashes[h]; !ok {
				seenHashes[h] = struct{}{}
				hashes = append(hashes, h)
			}
		}
		if len(hashes) == 0 {
			continue
		}

		// Collect candidate rows across batches and close every cursor before
		// running any further DB calls.
		candByPK := map[int64]candidateRow{}
		for start := 0; start < len(hashes); start += fpAnchorQueryBatchSize {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			end := start + fpAnchorQueryBatchSize
			if end > len(hashes) {
				end = len(hashes)
			}
			batch := hashes[start:end]
			placeholders := strings.Repeat("?,", len(batch))
			placeholders = placeholders[:len(placeholders)-1]
			args := make([]any, 0, len(batch)+3)
			for _, h := range batch {
				args = append(args, h)
			}
			args = append(args, excludeReportID, now)
			beforeClause := ""
			if beforeRowID > 0 {
				beforeClause = " AND EXISTS (SELECT 1 FROM detections d WHERE d.report_id = s.report_id AND d.id < ?)"
				args = append(args, beforeRowID)
			}
			query := `SELECT DISTINCT s.id, s.report_id, s.model, s.sample_id, s.nums_csv
				FROM fingerprint_sample_anchors a
				JOIN fingerprint_samples s ON s.id = a.sample_pk
				WHERE a.anchor_hash IN (` + placeholders + `)
				  AND s.report_id != ?
				  AND s.expires_at > ?` + beforeClause + `
				LIMIT 128`
			rows, err := s.db.QueryContext(opCtx, query, args...)
			if err != nil {
				return nil, fmt.Errorf("history: fp replay lookup: %w", err)
			}
			for rows.Next() {
				var c candidateRow
				var csv string
				if err := rows.Scan(&c.pk, &c.reportID, &c.model, &c.sampleID, &csv); err != nil {
					rows.Close()
					return nil, fmt.Errorf("history: fp replay scan: %w", err)
				}
				if _, ok := candByPK[c.pk]; !ok {
					c.nums = decodeNumsCSV(csv)
					candByPK[c.pk] = c
				}
			}
			rowsErr := rows.Err()
			rows.Close()
			if rowsErr != nil {
				return nil, fmt.Errorf("history: fp replay rows: %w", rowsErr)
			}
		}

		for _, c := range candByPK {
			if len(c.nums) < fpReplayMinPrefixLen || isTrivialArithmeticSeq(c.nums) {
				continue
			}
			minLen := len(nums)
			if len(c.nums) < minLen {
				minLen = len(c.nums)
			}
			// Criterion 1: 100% prefix match of the shorter sequence (length >= 120).
			if pLen, pDist := commonPrefixInts(nums, c.nums); pLen >= fpReplayMinPrefixLen && pLen == minLen && pDist >= fpReplayMinDistinct && !isTrivialArithmeticSeq(nums[:pLen]) {
				hit := &FingerprintReplayHit{
					QuerySampleID:   q.SampleID,
					MatchedReportID: c.reportID,
					MatchedModel:    c.model,
					MatchedSampleID: c.sampleID,
					MatchKind:       "full_prefix",
					MatchLen:        pLen,
					Distinct:        pDist,
					QueryLen:        len(nums),
					MatchedLen:      len(c.nums),
				}
				if betterHit(hit, bestHit) {
					bestHit = hit
				}
				continue
			}
			// Criterion 2: >= 150 consecutive identical integers anywhere in the sequence.
			if run, dist, startA := longestCommonRunInts(nums, c.nums); run >= fpReplayMinRunLen && dist >= fpReplayMinDistinct && !isTrivialArithmeticSeq(nums[startA:startA+run]) {
				hit := &FingerprintReplayHit{
					QuerySampleID:   q.SampleID,
					MatchedReportID: c.reportID,
					MatchedModel:    c.model,
					MatchedSampleID: c.sampleID,
					MatchKind:       "consecutive_run",
					MatchLen:        run,
					Distinct:        dist,
					QueryLen:        len(nums),
					MatchedLen:      len(c.nums),
				}
				if betterHit(hit, bestHit) {
					bestHit = hit
				}
			}
		}
	}
	return bestHit, nil
}

// BackfillFingerprintIndexOnce indexes non-expired persisted detections into
// fingerprint_samples once per runtime_state marker using small keyset batches
// so startup stays non-blocking and SQLite write locks remain short.
func (s *Store) BackfillFingerprintIndexOnce(
	ctx context.Context,
	stateKey string,
	extract func(verdict json.RawMessage) []FingerprintSample,
) (reportsIndexed int, samplesIndexed int, alreadyDone bool, err error) {
	if s == nil || s.db == nil || stateKey == "" || extract == nil {
		return 0, 0, false, nil
	}
	if ctx.Err() != nil {
		return 0, 0, false, ctx.Err()
	}
	// Run each individual short SQLite statement with a non-cancelled context and
	// check ctx.Err() between batches so cancelling shutdown never triggers
	// database/sql's async awaitDone connection teardown (which leaves SQLite WAL
	// handles momentarily open on Windows after Server.Close() returns).
	opCtx := context.WithoutCancel(ctx)
	if raw, loadErr := s.LoadRuntimeState(opCtx, stateKey); loadErr == nil && len(raw) > 0 {
		return 0, 0, true, nil
	}
	const batchLimit = 200
	const maxBackfillReports = 10000
	now := time.Now().Unix()

	type pendingReport struct {
		rowID     int64
		reportID  string
		model     string
		expiresAt int64
		samples   []FingerprintSample
	}

	var lastID int64
	scanned := 0
	for scanned < maxBackfillReports {
		if ctx.Err() != nil {
			return reportsIndexed, samplesIndexed, false, ctx.Err()
		}
		rows, queryErr := s.db.QueryContext(opCtx, `
			SELECT id, COALESCE(report_id, ''), model, expires_at, verdict_json
			FROM detections
			WHERE id > ?
			  AND expires_at > ?
			  AND verdict_json LIKE '%"fingerprint"%'
			  AND verdict_json LIKE '%"evidence"%'
			ORDER BY id ASC
			LIMIT ?`, lastID, now, batchLimit)
		if queryErr != nil {
			return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill query: %w", queryErr)
		}
		var pending []pendingReport
		rowCount := 0
		for rows.Next() {
			rowCount++
			var rowID int64
			var reportID, model string
			var expiresAt int64
			var verdict sql.NullString
			if scanErr := rows.Scan(&rowID, &reportID, &model, &expiresAt, &verdict); scanErr != nil {
				rows.Close()
				return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill scan: %w", scanErr)
			}
			if rowID > lastID {
				lastID = rowID
			}
			if reportID == "" || !verdict.Valid || verdict.String == "" {
				continue
			}
			samples := extract(json.RawMessage(verdict.String))
			if len(samples) == 0 {
				continue
			}
			pending = append(pending, pendingReport{
				rowID:     rowID,
				reportID:  reportID,
				model:     model,
				expiresAt: expiresAt,
				samples:   samples,
			})
		}
		rowsErr := rows.Err()
		rows.Close()
		if rowsErr != nil {
			return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill rows: %w", rowsErr)
		}
		scanned += rowCount
		if len(pending) > 0 {
			if ctx.Err() != nil {
				return reportsIndexed, samplesIndexed, false, ctx.Err()
			}
			tx, txErr := s.db.BeginTx(opCtx, nil)
			if txErr != nil {
				return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill tx: %w", txErr)
			}
			for _, item := range pending {
				if idxErr := indexFingerprintSamplesTx(opCtx, tx, item.reportID, item.model, now, item.expiresAt, item.samples); idxErr != nil {
					_ = tx.Rollback()
					return reportsIndexed, samplesIndexed, false, idxErr
				}
				reportsIndexed++
				samplesIndexed += len(item.samples)
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill commit: %w", commitErr)
			}
		}
		if rowCount < batchLimit {
			break
		}
	}

	if ctx.Err() != nil {
		return reportsIndexed, samplesIndexed, false, ctx.Err()
	}
	meta, _ := json.Marshal(map[string]any{
		"reports": reportsIndexed,
		"samples": samplesIndexed,
		"at":      time.Now().UTC().Format(time.RFC3339),
	})
	if _, err := s.db.ExecContext(opCtx,
		`INSERT INTO runtime_state(name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`,
		stateKey, meta,
	); err != nil {
		return reportsIndexed, samplesIndexed, false, fmt.Errorf("history: fp backfill marker: %w", err)
	}
	return reportsIndexed, samplesIndexed, false, nil
}
