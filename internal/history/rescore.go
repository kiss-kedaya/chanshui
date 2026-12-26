package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// RescoreRow is one completed detection loaded for the historical rescore.
type RescoreRow struct {
	ID         int64
	ReportID   string
	CreatedAt  string
	Status     string
	Model      string
	Source     string
	ExpiresAt  int64
	TotalScore *int
	Verdict    json.RawMessage
}

// RescoreUpdate is one rewritten detection plus its denormalized pelican row.
type RescoreUpdate struct {
	ID              int64
	ReportID        string
	OldVerdict      string
	NewVerdict      string
	TotalScore      *int
	PelicanFlagged  bool
	PelicanTouch    bool
	PelicanTrunc    *bool
	PelicanAnim     *bool
	PelicanKLine    *string
	PelicanExpected *string
}

// ListRescoreCandidates returns up to limit non-expired detections in statuses with
// id > afterID (and id <= untilID when untilID > 0), ordered by id. All rows
// are read and the cursor closed before returning so callers may write next.
func (s *Store) ListRescoreCandidates(ctx context.Context, afterID, untilID int64, limit int, reportID string, statuses []string) ([]RescoreRow, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("history: store closed")
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	if len(statuses) == 0 {
		statuses = []string{"done"}
	}
	query := `SELECT id, COALESCE(report_id, ''), created_at, status, model, source, expires_at, total_score, verdict_json
		FROM detections
		WHERE status IN (` + strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",") + `) AND expires_at > ? AND id > ?`
	args := make([]any, 0, len(statuses)+5)
	for _, st := range statuses {
		args = append(args, st)
	}
	args = append(args, time.Now().Unix(), afterID)
	if untilID > 0 {
		query += ` AND id <= ?`
		args = append(args, untilID)
	}
	if reportID != "" {
		query += ` AND report_id = ?`
		args = append(args, reportID)
	}
	query += ` ORDER BY id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(opCtx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("history: rescore query: %w", err)
	}
	var out []RescoreRow
	for rows.Next() {
		var (
			r       RescoreRow
			score   sql.NullInt64
			verdict sql.NullString
		)
		if err := rows.Scan(&r.ID, &r.ReportID, &r.CreatedAt, &r.Status, &r.Model, &r.Source, &r.ExpiresAt, &score, &verdict); err != nil {
			rows.Close()
			return nil, fmt.Errorf("history: rescore scan: %w", err)
		}
		if score.Valid {
			v := int(score.Int64)
			r.TotalScore = &v
		}
		if verdict.Valid {
			r.Verdict = json.RawMessage(verdict.String)
		}
		out = append(out, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("history: rescore rows: %w", err)
	}
	return out, nil
}

// ApplyRescoreBatch writes one chunk of rescored detections and their pelican
// rows in a single short transaction. Each detection update is guarded by an
// optimistic compare on the verdict JSON that was read, so a row rewritten by
// a concurrent retry is skipped instead of clobbered. It returns the number of
// detection rows actually updated.
func (s *Store) ApplyRescoreBatch(ctx context.Context, updates []RescoreUpdate) (int, error) {
	if s == nil || s.db == nil || len(updates) == 0 {
		return 0, nil
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(opCtx, nil)
	if err != nil {
		return 0, fmt.Errorf("history: rescore tx: %w", err)
	}
	defer tx.Rollback()
	applied := 0
	for _, u := range updates {
		res, err := tx.ExecContext(opCtx,
			`UPDATE detections SET verdict_json = ?, total_score = ? WHERE id = ? AND verdict_json = ?`,
			u.NewVerdict, nullableInt(u.TotalScore), u.ID, u.OldVerdict,
		)
		if err != nil {
			return 0, fmt.Errorf("history: rescore update %d: %w", u.ID, err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		applied++
		if !u.PelicanTouch || u.ReportID == "" {
			continue
		}
		flagged := 0
		if u.PelicanFlagged {
			flagged = 1
		}
		set := `verdict_score = COALESCE(?, verdict_score), flagged = ?`
		args := []any{nullableInt(u.TotalScore), flagged}
		if u.PelicanTrunc != nil {
			set += `, truncated = ?`
			args = append(args, rescoreBoolInt(*u.PelicanTrunc))
		}
		if u.PelicanAnim != nil {
			set += `, has_animation = ?`
			args = append(args, rescoreBoolInt(*u.PelicanAnim))
		}
		if u.PelicanKLine != nil {
			set += `, kline_status = ?`
			args = append(args, *u.PelicanKLine)
		}
		if u.PelicanExpected != nil {
			set += `, kline_expected = ?`
			args = append(args, *u.PelicanExpected)
		}
		args = append(args, u.ReportID)
		if _, err := tx.ExecContext(opCtx, `UPDATE pelican_artworks SET `+set+` WHERE report_id = ?`, args...); err != nil {
			return 0, fmt.Errorf("history: rescore pelican %s: %w", u.ReportID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("history: rescore commit: %w", err)
	}
	return applied, nil
}

// SaveRescoreMarker records a completed (non dry-run) rescore pass.
func (s *Store) SaveRescoreMarker(ctx context.Context, key string, meta any) error {
	if s == nil || s.db == nil || key == "" {
		return nil
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO runtime_state(name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`,
		key, raw,
	)
	return err
}

func rescoreBoolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
