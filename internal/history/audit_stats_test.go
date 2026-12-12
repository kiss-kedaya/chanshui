package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditStatsCombinesWebAndAPIAcrossCSTDayAndPurge(t *testing.T) {
	s := tempDB(t)
	ctx := context.Background()

	// Empty DB starts at zero.
	now := time.Date(2026, 12, 3, 13, 30, 0, 0, time.UTC) // 2026-12-03 21:30 CST
	empty, err := s.AuditStatsAt(ctx, now)
	if err != nil {
		t.Fatalf("AuditStatsAt empty: %v", err)
	}
	if empty.Today != 0 || empty.Total != 0 || empty.Day != "2026-12-03" || empty.Timezone != "UTC+8" {
		t.Fatalf("empty stats = %+v", empty)
	}

	// Yesterday in CST: 2026-12-02T15:59:59Z -> 2026-12-02 23:59:59 CST.
	yesterdayUTC := time.Date(2026, 12, 2, 15, 59, 59, 0, time.UTC)
	yID, _ := NewReportID()
	if _, err := s.CreateJob(ctx, Record{
		ReportID:  yID,
		CreatedAt: yesterdayUTC.Format(time.RFC3339),
		BaseURL:   "https://gw.example.com",
		Model:     "claude-opus-5",
		Verdict:   json.RawMessage(`{}`),
		Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
		t.Fatalf("CreateJob yesterday: %v", err)
	}
	if err := s.AddPublicAuditAt(ctx, yesterdayUTC); err != nil {
		t.Fatalf("AddPublicAuditAt yesterday: %v", err)
	}

	// Today in CST: 2026-12-02T16:00:00Z -> 2026-12-03 00:00:00 CST, plus another later today.
	todayStartUTC := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	for i, ts := range []time.Time{todayStartUTC, now} {
		id, _ := NewReportID()
		if _, err := s.CreateJob(ctx, Record{
			ReportID:  id,
			CreatedAt: ts.Format(time.RFC3339),
			BaseURL:   "https://gw.example.com",
			Model:     "deepseek-v4-pro",
			Verdict:   json.RawMessage(`{}`),
			Questions: json.RawMessage(`[]`),
		}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
			t.Fatalf("CreateJob today %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if err := s.AddPublicAuditAt(ctx, now); err != nil {
			t.Fatalf("AddPublicAuditAt today %d: %v", i, err)
		}
	}

	got, err := s.AuditStatsAt(ctx, now)
	if err != nil {
		t.Fatalf("AuditStatsAt: %v", err)
	}
	if got.TodayWeb != 2 || got.TodayAPI != 3 || got.Today != 5 {
		t.Fatalf("today = %+v, want web=2 api=3 total=5", got)
	}
	if got.TotalWeb != 3 || got.TotalAPI != 4 || got.Total != 7 {
		t.Fatalf("total = %+v, want web=3 api=4 total=7", got)
	}

	// Purge all detections rows (simulating 30d expiry); totals & today must survive.
	if _, err := s.PurgeExpired(ctx, time.Now().Add(JobTTL+24*time.Hour)); err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	afterPurge, err := s.AuditStatsAt(ctx, now)
	if err != nil {
		t.Fatalf("AuditStatsAt after purge: %v", err)
	}
	if afterPurge.TodayWeb != 2 || afterPurge.TodayAPI != 3 || afterPurge.Today != 5 ||
		afterPurge.TotalWeb != 3 || afterPurge.TotalAPI != 4 || afterPurge.Total != 7 {
		t.Fatalf("after purge = %+v, want unchanged counts", afterPurge)
	}
}

func TestAuditStatsBackfillsLegacyDBWithoutDoubleCounting(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// Simulate an existing production database before audit_daily_counts existed.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`
		CREATE TABLE runtime_state(name TEXT PRIMARY KEY,value BLOB NOT NULL);
		CREATE TABLE feedback(id TEXT PRIMARY KEY,created_at INTEGER NOT NULL,kind TEXT NOT NULL,contact TEXT NOT NULL,message TEXT NOT NULL);
		CREATE TABLE public_audits(id INTEGER PRIMARY KEY CHECK (id=1), total INTEGER NOT NULL DEFAULT 0);
		INSERT INTO public_audits(id, total) VALUES (1, 50760);
	`); err != nil {
		t.Fatal(err)
	}
	todayUTC := time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if _, err := rawDB.Exec(`INSERT INTO detections(id, created_at, base_url, model) VALUES (14616, ?, 'https://a.test', 'm1'), (14617, ?, 'https://a.test', 'm2')`, todayUTC, todayUTC); err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for reopen := 0; reopen < 2; reopen++ {
		s, err := Open(dbPath)
		if err != nil {
			t.Fatalf("Open #%d: %v", reopen, err)
		}
		got, err := s.AuditStatsAt(context.Background(), now)
		s.Close()
		if err != nil {
			t.Fatalf("AuditStatsAt #%d: %v", reopen, err)
		}
		if got.TodayWeb != 2 || got.TodayAPI != 0 || got.Today != 2 {
			t.Fatalf("reopen #%d today = %+v, want 2/0/2", reopen, got)
		}
		if got.TotalWeb != 14617 || got.TotalAPI != 50760 || got.Total != 65377 {
			t.Fatalf("reopen #%d total = %+v, want 14617/50760/65377", reopen, got)
		}
	}
}
