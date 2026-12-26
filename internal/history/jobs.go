package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

const JobTTL = 30 * 24 * time.Hour

func migrateJobs(db *sql.DB) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	rows, e := tx.Query("PRAGMA table_info(detections)")
	if e != nil {
		return e
	}
	cols := map[string]bool{}
	for rows.Next() {
		var a, c, d int
		var name, kind string
		var val any
		if e := rows.Scan(&a, &name, &kind, &c, &val, &d); e != nil {
			rows.Close()
			return e
		}
		cols[name] = true
	}
	rows.Close()
	for _, col := range []struct{ name, kind string }{
		{"status", "TEXT NOT NULL DEFAULT 'done'"},
		{"expires_at", "INTEGER NOT NULL DEFAULT 0"},
		{"progress_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"control_hash", "TEXT NOT NULL DEFAULT ''"},
		{"visitor_hash", "TEXT NOT NULL DEFAULT ''"},
		{"questions_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"total_score", "INTEGER"},
		{"source", "TEXT NOT NULL DEFAULT 'web'"},
	} {
		if !cols[col.name] {
			if _, e = tx.Exec("ALTER TABLE detections ADD COLUMN " + col.name + " " + col.kind); e != nil {
				return e
			}
		}
	}
	paRows, e := tx.Query("PRAGMA table_info(public_audits)")
	if e != nil {
		return e
	}
	hasPersisted := false
	for paRows.Next() {
		var a, c, d int
		var name, kind string
		var val any
		if e := paRows.Scan(&a, &name, &kind, &c, &val, &d); e != nil {
			paRows.Close()
			return e
		}
		if name == "persisted" {
			hasPersisted = true
		}
	}
	paRows.Close()
	if !hasPersisted {
		if _, e = tx.Exec("ALTER TABLE public_audits ADD COLUMN persisted INTEGER NOT NULL DEFAULT 0"); e != nil {
			return e
		}
	}
	// Existing reports inherit 30 days from their creation, not from each restart.
	if _, e = tx.Exec("UPDATE detections SET expires_at=COALESCE(unixepoch(created_at),unixepoch())+2592000 WHERE expires_at=0"); e != nil {
		return e
	}
	if _, e = tx.Exec("CREATE INDEX IF NOT EXISTS detections_expiry ON detections(expires_at)"); e != nil {
		return e
	}
	if _, e = tx.Exec("CREATE INDEX IF NOT EXISTS detections_created_source ON detections(created_at, source)"); e != nil {
		return e
	}
	return tx.Commit()
}

// CreateJob commits the public job ID before it is admitted to a worker.
// input is the visitor identifier of the submitting browser (may be empty when
// the client does not send one); it is hashed before storage, never kept raw.
func (s *Store) CreateJob(ctx context.Context, r Record, progress json.RawMessage, controlHash, visitorHash string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("history: store closed")
	}
	if !ValidReportID(r.ReportID) {
		return 0, fmt.Errorf("invalid job ID")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return 0, e
	}
	source := r.Source
	if source == "" {
		source = "web"
	}
	now := time.Now()
	expires := now.Add(JobTTL).Unix()
	tx, e := s.db.BeginTx(opCtx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	res, e := tx.ExecContext(opCtx, "INSERT INTO detections(report_id,created_at,base_url,model,status,expires_at,progress_json,control_hash,visitor_hash,verdict_json,questions_json,iq_max,source) VALUES(?,?,?,?,?,?,?,?,?,?,?,100,?)", r.ReportID, r.CreatedAt, r.BaseURL, r.Model, "queued", expires, string(progress), controlHash, visitorHash, string(r.Verdict), string(r.Questions), source)
	if e != nil {
		return 0, e
	}
	id, e := res.LastInsertId()
	if e != nil {
		return 0, e
	}
	if source == "api" {
		resPA, err := tx.ExecContext(opCtx, `UPDATE public_audits SET total = total + 1, persisted = persisted + 1 WHERE id = 1`)
		if err != nil {
			return 0, fmt.Errorf("history: public audit count: %w", err)
		}
		n, err := resPA.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, fmt.Errorf("history: public audit counter missing")
		}
		if _, err := tx.ExecContext(
			opCtx,
			`INSERT INTO audit_daily_counts(day, web_count, api_count) VALUES (?, 0, 1)
			 ON CONFLICT(day) DO UPDATE SET api_count = api_count + 1`,
			dayKeyFromCreatedAt(r.CreatedAt, now),
		); err != nil {
			return 0, fmt.Errorf("history: daily public audit count: %w", err)
		}
	} else {
		if e := bumpDailyWebTx(opCtx, tx, r.CreatedAt, now); e != nil {
			return 0, e
		}
	}
	if e := tx.Commit(); e != nil {
		return 0, e
	}
	return id, nil
}
func (s *Store) UpdateJob(ctx context.Context, r Record, progress json.RawMessage) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("history: store closed")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return e
	}
	res, e := s.db.ExecContext(opCtx, "UPDATE detections SET status=?,progress_json=?,verdict_json=?,iq_score=?,total_score=?,thinking_pass=?,family=?,control_hash=CASE WHEN ?='done' THEN '' ELSE control_hash END WHERE report_id=? AND expires_at>?", r.Status, string(progress), string(r.Verdict), nullableInt(r.IQScore), nullableInt(r.TotalScore), nullableBool(r.ThinkingPass), r.Family, r.Status, r.ReportID, time.Now().Unix())
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e == nil && n == 0 {
		return fmt.Errorf("job expired or missing")
	}
	return e
}
func (s *Store) PurgeExpired(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("history: store closed")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return 0, e
	}
	cutoff := now.Unix()
	res, e := s.db.ExecContext(opCtx, "DELETE FROM detections WHERE id IN (SELECT id FROM detections WHERE expires_at<=? ORDER BY expires_at LIMIT 500)", cutoff)
	if e != nil {
		return 0, e
	}
	_, _ = s.db.ExecContext(opCtx, "DELETE FROM fingerprint_sample_anchors WHERE sample_pk IN (SELECT id FROM fingerprint_samples WHERE expires_at<=? LIMIT 1000)", cutoff)
	_, _ = s.db.ExecContext(opCtx, "DELETE FROM fingerprint_samples WHERE id IN (SELECT id FROM fingerprint_samples WHERE expires_at<=? LIMIT 1000)", cutoff)
	_, _ = s.db.ExecContext(opCtx, "DELETE FROM pelican_artworks WHERE report_id IN (SELECT report_id FROM pelican_artworks WHERE expires_at<=? LIMIT 500)", cutoff)
	return res.RowsAffected()
}

// RecoverInterrupted never replays billed requests or persists keys after restart.
func (s *Store) RecoverInterrupted() error {
	_, e := s.db.Exec("UPDATE detections SET status='interrupted' WHERE status IN ('queued','running')")
	return e
}
func (s *Store) ControlHash(id string) (string, error) {
	var h string
	e := s.db.QueryRow("SELECT control_hash FROM detections WHERE report_id=? AND expires_at>?", id, time.Now().Unix()).Scan(&h)
	return h, e
}

// VisitorHash returns the hashed browser identifier bound to this report.
func (s *Store) VisitorHash(id string) (string, error) {
	var h string
	e := s.db.QueryRow("SELECT visitor_hash FROM detections WHERE report_id=? AND expires_at>?", id, time.Now().Unix()).Scan(&h)
	return h, e
}
