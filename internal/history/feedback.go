package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

const auxiliarySchema = `
CREATE TABLE IF NOT EXISTS runtime_state(name TEXT PRIMARY KEY,value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS feedback(id TEXT PRIMARY KEY,created_at INTEGER NOT NULL,kind TEXT NOT NULL,contact TEXT NOT NULL,message TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS feedback_created_at ON feedback(created_at);
CREATE TABLE IF NOT EXISTS public_audits(id INTEGER PRIMARY KEY CHECK (id=1), total INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS audit_daily_counts(day TEXT PRIMARY KEY, web_count INTEGER NOT NULL DEFAULT 0, api_count INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS fingerprint_samples(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  report_id TEXT NOT NULL,
  model TEXT NOT NULL,
  sample_id TEXT NOT NULL,
  num_count INTEGER NOT NULL,
  nums_csv TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  UNIQUE(report_id, sample_id)
);
CREATE INDEX IF NOT EXISTS fp_samples_expires ON fingerprint_samples(expires_at);
CREATE TABLE IF NOT EXISTS fingerprint_sample_anchors(
  anchor_hash TEXT NOT NULL,
  sample_pk INTEGER NOT NULL,
  offset_idx INTEGER NOT NULL,
  PRIMARY KEY(anchor_hash, sample_pk, offset_idx)
);
CREATE INDEX IF NOT EXISTS fp_anchors_sample ON fingerprint_sample_anchors(sample_pk);
CREATE TABLE IF NOT EXISTS pelican_artworks(
  report_id TEXT PRIMARY KEY,
  model TEXT NOT NULL,
  model_canon TEXT NOT NULL,
  family TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  source TEXT NOT NULL DEFAULT 'web',
  verdict_score INTEGER,
  has_svg INTEGER NOT NULL DEFAULT 0,
  has_animation INTEGER NOT NULL DEFAULT 0,
  kline_status TEXT NOT NULL DEFAULT '',
  kline_expected TEXT NOT NULL DEFAULT '',
  element_count INTEGER NOT NULL DEFAULT 0,
  html_bytes INTEGER NOT NULL DEFAULT 0,
  palette_json TEXT NOT NULL DEFAULT '[]',
  features_json TEXT NOT NULL DEFAULT '{}',
  html TEXT NOT NULL,
  flagged INTEGER NOT NULL DEFAULT 0,
  truncated INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS pelican_model_canon ON pelican_artworks(model_canon, expires_at);
CREATE INDEX IF NOT EXISTS pelican_expires_at ON pelican_artworks(expires_at);
`

// migratePelicanArtworks idempotently adds the gallery-exclusion columns
// (flagged: parent report carries a confirmed cheat signal; truncated: output
// was cut by max_tokens or auto-closed) to pre-existing pelican_artworks
// tables, then builds the display-filter index.
func migratePelicanArtworks(db *sql.DB) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	rows, e := tx.Query("PRAGMA table_info(pelican_artworks)")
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
		{"flagged", "INTEGER NOT NULL DEFAULT 0"},
		{"truncated", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if !cols[col.name] {
			if _, e = tx.Exec("ALTER TABLE pelican_artworks ADD COLUMN " + col.name + " " + col.kind); e != nil {
				return e
			}
		}
	}
	if _, e = tx.Exec("CREATE INDEX IF NOT EXISTS pelican_display ON pelican_artworks(has_svg, flagged, truncated, expires_at)"); e != nil {
		return e
	}
	return tx.Commit()
}

// Feedback contacts stay off public APIs. The admin token route and the local export are the only readers.
type Feedback struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"created_at"`
	Kind      string `json:"kind"`
	Contact   string `json:"contact"`
	Message   string `json:"message"`
}

func (s *Store) SaveFeedback(ctx context.Context, f Feedback) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("history: store closed")
	}
	if !ValidReportID(f.ID) {
		return fmt.Errorf("invalid feedback ID")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return e
	}
	_, e = s.db.ExecContext(opCtx, "INSERT INTO feedback(id,created_at,kind,contact,message) VALUES(?,?,?,?,?)", f.ID, time.Now().Unix(), f.Kind, f.Contact, f.Message)
	return e
}
func (s *Store) ListFeedback(ctx context.Context) ([]Feedback, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("history: store closed")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return nil, e
	}
	rows, e := s.db.QueryContext(opCtx, "SELECT id,created_at,kind,contact,message FROM feedback ORDER BY created_at DESC LIMIT 10000")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Feedback{}
	for rows.Next() {
		var f Feedback
		if e = rows.Scan(&f.ID, &f.CreatedAt, &f.Kind, &f.Contact, &f.Message); e != nil {
			return nil, e
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
func (s *Store) SaveRuntimeState(ctx context.Context, name string, raw json.RawMessage) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("history: store closed")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return e
	}
	_, e = s.db.ExecContext(opCtx, "INSERT INTO runtime_state(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", name, []byte(raw))
	return e
}
func (s *Store) LoadRuntimeState(ctx context.Context, name string) (json.RawMessage, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("history: store closed")
	}
	opCtx, e := detachCtx(ctx)
	if e != nil {
		return nil, e
	}
	var raw []byte
	e = s.db.QueryRowContext(opCtx, "SELECT value FROM runtime_state WHERE name=?", name).Scan(&raw)
	return raw, e
}
