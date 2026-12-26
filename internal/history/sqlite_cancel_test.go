package history

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConcurrentContextCancelDoesNotPoisonSQLitePool reproduces the production
// incident where HTTP client disconnects (499) mid-QueryContext raced with
// modernc.org/sqlite's interruptOnDone hook and permanently poisoned the
// single-connection pool with SQLITE_INTERRUPT.
func TestConcurrentContextCancelDoesNotPoisonSQLitePool(t *testing.T) {
	s := tempDB(t)
	bg := context.Background()
	now := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)

	// Seed enough rows so AuditStatsAt / ListFeedback / CreateJob do real work.
	for i := 0; i < 60; i++ {
		id, err := NewReportID()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateJob(bg, Record{
			ReportID:  id,
			Source:    "web",
			CreatedAt: now.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			BaseURL:   "https://gw.example.com",
			Model:     "gpt-6.3-astra",
			Verdict:   json.RawMessage(`{}`),
			Questions: json.RawMessage(`[]`),
		}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
			t.Fatalf("seed CreateJob %d: %v", i, err)
		}
	}

	// Pre-cancelled context must fail fast without touching SQLite.
	preCanceled, cancelNow := context.WithCancel(bg)
	cancelNow()
	if _, err := s.AuditStatsAt(preCanceled, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("AuditStatsAt(preCanceled) err = %v, want context.Canceled", err)
	}
	if err := s.Ping(preCanceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ping(preCanceled) err = %v, want context.Canceled", err)
	}

	// Hammer the single-connection store with overlapping short-deadline cancels
	// that fire mid-query, mirroring real browser 499 disconnects.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				ctx, cancel := context.WithTimeout(bg, time.Duration((i%7)*50)*time.Microsecond)
				switch (worker + i) % 4 {
				case 0:
					_, _ = s.AuditStatsAt(ctx, now)
				case 1:
					_, _ = s.ListFeedback(ctx)
				case 2:
					_ = s.Ping(ctx)
				case 3:
					id, _ := NewReportID()
					_, _ = s.CreateJob(ctx, Record{
						ReportID:  id,
						Source:    "api",
						CreatedAt: now.Format(time.RFC3339),
						BaseURL:   "https://gw.example.com",
						Model:     "gpt-6.3-astra",
						Verdict:   json.RawMessage(`{}`),
						Questions: json.RawMessage(`[]`),
					}, json.RawMessage(`[]`), "", "")
				}
				cancel()
			}
		}(g)
	}
	wg.Wait()

	// After the cancellation storm, every read and write must remain 100% healthy.
	if err := s.Ping(bg); err != nil {
		t.Fatalf("Ping after cancel storm failed (connection poisoned): %v", err)
	}
	stats, err := s.AuditStatsAt(bg, now)
	if err != nil {
		t.Fatalf("AuditStatsAt after cancel storm failed: %v", err)
	}
	if stats.TodayWeb < 60 {
		t.Fatalf("TodayWeb = %d, want >= 60", stats.TodayWeb)
	}
	newID, _ := NewReportID()
	if _, err := s.CreateJob(bg, Record{
		ReportID:  newID,
		Source:    "web",
		CreatedAt: now.Format(time.RFC3339),
		BaseURL:   "https://gw.example.com",
		Model:     "gpt-6.3-astra",
		Verdict:   json.RawMessage(`{}`),
		Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
		t.Fatalf("CreateJob after cancel storm failed: %v", err)
	}
	if _, err := s.ListBefore(10, 0); err != nil {
		t.Fatalf("ListBefore after cancel storm failed: %v", err)
	}
	if _, err := s.PurgeExpired(bg, now); err != nil {
		t.Fatalf("PurgeExpired after cancel storm failed: %v", err)
	}
}

// TestAuditStatsUsesCoveringIndexAndHandlesTimezones verifies that AuditStatsAt
// uses the covering index detections_created_source (no full table scan) while
// preserving exact CST day boundaries across RFC3339, RFC3339Nano, and +/- offsets.
func TestAuditStatsUsesCoveringIndexAndHandlesTimezones(t *testing.T) {
	s := tempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC) // 2026-12-26 14:00 CST
	startUnix, endUnix := dayWindowUnix(now)
	loDay := time.Unix(startUnix, 0).UTC().Add(-24 * time.Hour).Format("2006-01-02")
	hiDay := time.Unix(endUnix, 0).UTC().Add(48 * time.Hour).Format("2006-01-02")

	// Verify SQLite chooses the covering index instead of scanning detections.
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN
		SELECT COUNT(*) FROM detections
		WHERE created_at >= ? AND created_at < ?
		  AND source != 'api'
		  AND unixepoch(created_at) >= ? AND unixepoch(created_at) < ?`,
		loDay, hiDay, startUnix, endUnix,
	)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, " | ")
	if !strings.Contains(joined, "COVERING INDEX detections_created_source") {
		t.Fatalf("expected COVERING INDEX detections_created_source in query plan, got: %s", joined)
	}

	// Insert rows directly into detections (bypassing audit_daily_counts) with
	// mixed ISO-8601 formats and timezone offsets around the CST midnight boundary.
	// CST day 2026-12-26 is [2026-12-25T16:00:00Z, 2026-12-26T16:00:00Z).
	cases := []struct {
		ts     string
		source string
		inDay  bool
	}{
		{"2026-12-25T15:59:59Z", "web", false},       // 2026-12-25 23:59:59 CST (yesterday)
		{"2026-12-25T16:00:00Z", "web", true},        // 2026-12-26 00:00:00 CST (inclusive start)
		{"2026-12-25T16:00:00.123456Z", "web", true}, // fractional seconds at start
		{"2026-12-26T00:05:00+08:00", "web", true},   // explicit +08:00 offset
		{"2026-12-25T11:30:00-05:00", "web", true},   // negative offset -> 16:30Z -> 00:30 CST
		{"2026-12-26T15:59:59.999Z", "web", true},    // 2026-12-26 23:59:59.999 CST
		{"2026-12-26T16:00:00Z", "web", false},       // 2026-12-27 00:00:00 CST (exclusive end)
		{"2026-12-26T05:00:00Z", "api", false},       // api source excluded from web count
	}
	exp := now.Add(JobTTL).Unix()
	wantInDay := int64(0)
	for _, tc := range cases {
		id, _ := NewReportID()
		if _, err := s.db.Exec(
			`INSERT INTO detections(report_id, created_at, base_url, model, status, expires_at, source) VALUES(?,?,?,?,?,?,?)`,
			id, tc.ts, "https://gw.example.com", "gpt-6.3-astra", "done", exp, tc.source,
		); err != nil {
			t.Fatalf("insert %s: %v", tc.ts, err)
		}
		if tc.inDay {
			wantInDay++
		}
	}

	got, err := s.AuditStatsAt(ctx, now)
	if err != nil {
		t.Fatalf("AuditStatsAt: %v", err)
	}
	if got.TodayWeb != wantInDay {
		t.Fatalf("TodayWeb = %d, want %d (stats=%+v)", got.TodayWeb, wantInDay, got)
	}
}
