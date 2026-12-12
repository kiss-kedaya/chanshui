package history

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestTTLExpiryAndPhysicalCleanup(t *testing.T) {
	s := tempDB(t)
	id, _ := NewReportID()
	numeric, e := s.CreateJob(context.Background(), Record{ReportID: id, CreatedAt: time.Now().UTC().Format(time.RFC3339), BaseURL: "https://fixture.invalid", Model: "model", Verdict: json.RawMessage("{}")}, json.RawMessage("[]"), "hash", "")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Get(numeric)
	wantTTL := int64(JobTTL / time.Second)
	if e != nil || r.ExpiresAt-time.Now().Unix() < wantTTL-5 || r.Status != "queued" {
		t.Fatal(r, e)
	}
	if _, e = s.db.Exec("UPDATE detections SET expires_at=? WHERE id=?", time.Now().Unix()-1, numeric); e != nil {
		t.Fatal(e)
	}
	if _, e = s.GetByReportID(id); e == nil {
		t.Fatal("expired report readable")
	}
	if l, _ := s.List(50); len(l) != 0 {
		t.Fatal("expired listed")
	}
	n, e := s.PurgeExpired(context.Background(), time.Now())
	if n != 1 || e != nil {
		t.Fatal(n, e)
	}
	var count int
	s.db.QueryRow("SELECT count(*) FROM detections WHERE report_id=?", id).Scan(&count)
	if count != 0 {
		t.Fatal("expiry not physically deleted")
	}
}
func TestRestartMarksJobInterrupted(t *testing.T) {
	s := tempDB(t)
	id, _ := NewReportID()
	n, e := s.CreateJob(context.Background(), Record{ReportID: id, CreatedAt: time.Now().Format(time.RFC3339), Verdict: json.RawMessage("{}")}, json.RawMessage("[]"), "hash", "")
	if e != nil {
		t.Fatal(e)
	}
	s.RecoverInterrupted()
	r, e := s.Get(n)
	if e != nil || r.Status != "interrupted" {
		t.Fatal(r, e)
	}
}

func TestPersistedAPIJobExcludedFromGlobalHistoryAndNotDoubleCounted(t *testing.T) {
	s := tempDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	webID, _ := NewReportID()
	if _, err := s.CreateJob(ctx, Record{
		ReportID: webID, Source: "web", CreatedAt: now.Format(time.RFC3339),
		BaseURL: "https://gw.example", Model: "claude-opus-5",
		Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
		t.Fatal(err)
	}
	apiID, _ := NewReportID()
	if _, err := s.CreateJob(ctx, Record{
		ReportID: apiID, Source: "api", CreatedAt: now.Format(time.RFC3339),
		BaseURL: "https://gw.example", Model: "gpt-6.1-sol",
		Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
	}, json.RawMessage(`[]`), "", ""); err != nil {
		t.Fatal(err)
	}

	// API job is readable directly by report_id with Source="api".
	rec, err := s.GetByReportID(apiID)
	if err != nil || rec.Source != "api" || rec.Model != "gpt-6.1-sol" {
		t.Fatalf("GetByReportID(api) = %+v err=%v", rec, err)
	}

	// Global history list only includes non-api jobs.
	list, err := s.List(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ReportID != webID {
		t.Fatalf("List() leaked api job or missed web job: %+v", list)
	}

	// AuditStats counts web=1, api=1, total=2 without double-counting.
	stats, err := s.AuditStatsAt(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalWeb != 1 || stats.TotalAPI != 1 || stats.Total != 2 || stats.TodayWeb != 1 || stats.TodayAPI != 1 || stats.Today != 2 {
		t.Fatalf("AuditStats double-counted or missed: %+v", stats)
	}
}
