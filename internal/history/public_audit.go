package history

import (
	"context"
	"fmt"
	"time"
)

func (s *Store) AddPublicAudit(ctx context.Context) error {
	return s.AddPublicAuditAt(ctx, time.Now())
}

func (s *Store) AddPublicAuditAt(ctx context.Context, now time.Time) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("history: store closed")
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(opCtx, nil)
	if err != nil {
		return fmt.Errorf("history: public audit tx: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(opCtx, `UPDATE public_audits SET total = total + 1 WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("history: public audit count: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("history: public audit counter missing")
	}
	if _, err := tx.ExecContext(
		opCtx,
		`INSERT INTO audit_daily_counts(day, web_count, api_count) VALUES (?, 0, 1)
		 ON CONFLICT(day) DO UPDATE SET api_count = api_count + 1`,
		DayKey(now),
	); err != nil {
		return fmt.Errorf("history: daily public audit count: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("history: public audit commit: %w", err)
	}
	return nil
}

func (s *Store) PublicAuditCount(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("history: store closed")
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	err = s.db.QueryRowContext(opCtx, `SELECT total FROM public_audits WHERE id = 1`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("history: public audit count: %w", err)
	}
	return n, nil
}
