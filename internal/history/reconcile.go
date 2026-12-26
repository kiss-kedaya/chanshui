package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// LegacyGPTCandidate is one persisted detections row inspected during startup
// historical GPT reconciliation.
type LegacyGPTCandidate struct {
	ID         int64
	ReportID   string
	Model      string
	TotalScore *int
	Verdict    json.RawMessage
}

type reconcileStateMeta struct {
	Scanned int    `json:"scanned"`
	Updated int    `json:"updated"`
	At      string `json:"at"`
}

// ReconcileDetectionsOnce runs an idempotent, runtime_state-guarded backfill
// over detections rows matching likePattern without altering the SQLite schema.
// All candidate rows are read and closed before opening the write transaction
// so modernc sqlite's single-connection pool never deadlocks.
func (s *Store) ReconcileDetectionsOnce(
	ctx context.Context,
	stateKey string,
	likePattern string,
	transform func(LegacyGPTCandidate) (json.RawMessage, *int, bool),
) (scanned int, updated int, alreadyDone bool, err error) {
	if s == nil || s.db == nil || stateKey == "" || transform == nil {
		return 0, 0, false, nil
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return 0, 0, false, err
	}
	if raw, loadErr := s.LoadRuntimeState(opCtx, stateKey); loadErr == nil && len(raw) > 0 {
		return 0, 0, true, nil
	}

	rows, err := s.db.QueryContext(opCtx, `
		SELECT id, COALESCE(report_id, ''), model, total_score, verdict_json
		FROM detections
		WHERE verdict_json LIKE ?
		  AND (
		    verdict_json LIKE '%"param_strictness"%'
		    OR verdict_json LIKE '%"reasoning_effort"%'
		    OR verdict_json LIKE '%"fast"%'
		    OR verdict_json LIKE '%"ultrafast"%'
		  )
		ORDER BY id ASC`, likePattern)
	if err != nil {
		return 0, 0, false, fmt.Errorf("history: query legacy gpt rows: %w", err)
	}

	var candidates []LegacyGPTCandidate
	for rows.Next() {
		var (
			c       LegacyGPTCandidate
			score   sql.NullInt64
			verdict sql.NullString
		)
		if scanErr := rows.Scan(&c.ID, &c.ReportID, &c.Model, &score, &verdict); scanErr != nil {
			rows.Close()
			return 0, 0, false, fmt.Errorf("history: scan legacy gpt row: %w", scanErr)
		}
		if score.Valid {
			v := int(score.Int64)
			c.TotalScore = &v
		}
		if verdict.Valid {
			c.Verdict = json.RawMessage(verdict.String)
		}
		candidates = append(candidates, c)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		rows.Close()
		return 0, 0, false, fmt.Errorf("history: iterate legacy gpt rows: %w", rowsErr)
	}
	rows.Close()

	scanned = len(candidates)

	type pendingUpdate struct {
		id         int64
		verdict    string
		totalScore *int
	}
	var updates []pendingUpdate
	for _, cand := range candidates {
		newVerdict, newScore, changed := transform(cand)
		if !changed {
			continue
		}
		updates = append(updates, pendingUpdate{
			id:         cand.ID,
			verdict:    string(newVerdict),
			totalScore: newScore,
		})
	}

	if ctx != nil && ctx.Err() != nil {
		return scanned, 0, false, ctx.Err()
	}
	tx, err := s.db.BeginTx(opCtx, nil)
	if err != nil {
		return scanned, 0, false, fmt.Errorf("history: reconcile begin tx: %w", err)
	}
	defer tx.Rollback()

	for _, u := range updates {
		if u.totalScore != nil {
			if _, execErr := tx.ExecContext(opCtx,
				`UPDATE detections SET verdict_json = ?, total_score = ? WHERE id = ?`,
				u.verdict, *u.totalScore, u.id,
			); execErr != nil {
				return scanned, 0, false, fmt.Errorf("history: reconcile update row %d: %w", u.id, execErr)
			}
		} else {
			if _, execErr := tx.ExecContext(opCtx,
				`UPDATE detections SET verdict_json = ? WHERE id = ?`,
				u.verdict, u.id,
			); execErr != nil {
				return scanned, 0, false, fmt.Errorf("history: reconcile update row %d: %w", u.id, execErr)
			}
		}
		updated++
	}

	meta, err := json.Marshal(reconcileStateMeta{
		Scanned: scanned,
		Updated: updated,
		At:      time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return scanned, 0, false, err
	}
	if _, err := tx.ExecContext(opCtx,
		`INSERT INTO runtime_state(name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`,
		stateKey, meta,
	); err != nil {
		return scanned, 0, false, fmt.Errorf("history: save reconcile marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return scanned, 0, false, fmt.Errorf("history: commit reconcile tx: %w", err)
	}
	return scanned, updated, false, nil
}
