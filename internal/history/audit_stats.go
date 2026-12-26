package history

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// StatsLocation fixes the calendar day boundary for "today" counts to CST (UTC+8)
// without depending on OS timezone files.
var StatsLocation = time.FixedZone("CST", 8*3600)

const (
	statsTimezoneLabel = "UTC+8"
	auditSeedStateKey  = "audit-daily-counts-seeded-v1"
)

// AuditStats summarizes site-wide detection counts across both web jobs and
// public API audits.
type AuditStats struct {
	Today    int64  `json:"today"`
	Total    int64  `json:"total"`
	TodayWeb int64  `json:"today_web"`
	TodayAPI int64  `json:"today_api"`
	TotalWeb int64  `json:"total_web"`
	TotalAPI int64  `json:"total_api"`
	Day      string `json:"day"`
	Timezone string `json:"timezone"`
}

// DayKey formats t as YYYY-MM-DD in StatsLocation (UTC+8).
func DayKey(t time.Time) string {
	return t.In(StatsLocation).Format("2006-01-02")
}

func dayKeyFromCreatedAt(raw string, fallback time.Time) string {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return DayKey(parsed)
		}
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return DayKey(parsed)
		}
	}
	return DayKey(fallback)
}

func dayWindowUnix(now time.Time) (int64, int64) {
	loc := now.In(StatsLocation)
	start := time.Date(loc.Year(), loc.Month(), loc.Day(), 0, 0, 0, 0, StatsLocation)
	end := start.AddDate(0, 0, 1)
	return start.Unix(), end.Unix()
}

func migrateAuditCounts(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("history: audit counts tx: %w", err)
	}
	defer tx.Rollback()

	var seeded []byte
	err = tx.QueryRow(`SELECT value FROM runtime_state WHERE name = ?`, auditSeedStateKey).Scan(&seeded)
	if err == nil {
		return tx.Commit()
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("history: audit seed state: %w", err)
	}

	rows, err := tx.Query(`SELECT created_at FROM detections WHERE source != 'api'`)
	if err != nil {
		return fmt.Errorf("history: audit seed scan: %w", err)
	}
	byDay := map[string]int64{}
	now := time.Now()
	for rows.Next() {
		var createdAt string
		if err := rows.Scan(&createdAt); err != nil {
			rows.Close()
			return fmt.Errorf("history: audit seed row: %w", err)
		}
		day := dayKeyFromCreatedAt(createdAt, now)
		byDay[day]++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("history: audit seed rows: %w", err)
	}
	rows.Close()

	for day, count := range byDay {
		if _, err := tx.Exec(
			`INSERT INTO audit_daily_counts(day, web_count, api_count) VALUES (?, ?, 0)
			 ON CONFLICT(day) DO UPDATE SET web_count = MAX(web_count, excluded.web_count)`,
			day, count,
		); err != nil {
			return fmt.Errorf("history: audit seed upsert %s: %w", day, err)
		}
	}
	if _, err := tx.Exec(
		`INSERT INTO runtime_state(name, value) VALUES (?, ?)
		 ON CONFLICT(name) DO UPDATE SET value = excluded.value`,
		auditSeedStateKey, []byte("1"),
	); err != nil {
		return fmt.Errorf("history: audit seed marker: %w", err)
	}
	return tx.Commit()
}

func bumpDailyWebTx(ctx context.Context, tx *sql.Tx, createdAt string, now time.Time) error {
	day := dayKeyFromCreatedAt(createdAt, now)
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO audit_daily_counts(day, web_count, api_count) VALUES (?, 1, 0)
		 ON CONFLICT(day) DO UPDATE SET web_count = web_count + 1`,
		day,
	)
	return err
}

// AuditStats returns today's and all-time detection totals including public API calls.
func (s *Store) AuditStats(ctx context.Context) (AuditStats, error) {
	return s.AuditStatsAt(ctx, time.Now())
}

// AuditStatsAt computes AuditStats for the UTC+8 calendar day containing now.
func (s *Store) AuditStatsAt(ctx context.Context, now time.Time) (AuditStats, error) {
	if s == nil || s.db == nil {
		return AuditStats{}, fmt.Errorf("history: store closed")
	}
	opCtx, err := detachCtx(ctx)
	if err != nil {
		return AuditStats{}, err
	}
	day := DayKey(now)
	startUnix, endUnix := dayWindowUnix(now)
	loDay := time.Unix(startUnix, 0).UTC().Add(-24 * time.Hour).Format("2006-01-02")
	hiDay := time.Unix(endUnix, 0).UTC().Add(48 * time.Hour).Format("2006-01-02")

	var totalWebSeq int64
	if err := s.db.QueryRowContext(
		opCtx,
		`SELECT COALESCE(MAX(seq), 0) FROM sqlite_sequence WHERE name = 'detections'`,
	).Scan(&totalWebSeq); err != nil {
		totalWebSeq = 0
	}
	var totalWebMaxID int64
	if err := s.db.QueryRowContext(
		opCtx,
		`SELECT COALESCE(MAX(id), 0) FROM detections`,
	).Scan(&totalWebMaxID); err != nil {
		return AuditStats{}, fmt.Errorf("history: total web max id: %w", err)
	}
	totalWeb := totalWebSeq
	if totalWebMaxID > totalWeb {
		totalWeb = totalWebMaxID
	}

	var totalAPI, persistedAPI int64
	if err := s.db.QueryRowContext(
		opCtx,
		`SELECT COALESCE(total, 0), COALESCE(persisted, 0) FROM public_audits WHERE id = 1`,
	).Scan(&totalAPI, &persistedAPI); err != nil {
		return AuditStats{}, fmt.Errorf("history: total api count: %w", err)
	}
	if totalWeb >= persistedAPI {
		totalWeb -= persistedAPI
	} else {
		totalWeb = 0
	}

	var todayWeb, todayAPI int64
	err = s.db.QueryRowContext(
		opCtx,
		`SELECT web_count, api_count FROM audit_daily_counts WHERE day = ?`,
		day,
	).Scan(&todayWeb, &todayAPI)
	if err != nil && err != sql.ErrNoRows {
		return AuditStats{}, fmt.Errorf("history: daily audit counts: %w", err)
	}

	var liveTodayWeb int64
	if err := s.db.QueryRowContext(
		opCtx,
		`SELECT COUNT(*) FROM detections
		 WHERE created_at >= ? AND created_at < ?
		   AND source != 'api'
		   AND unixepoch(created_at) >= ? AND unixepoch(created_at) < ?`,
		loDay, hiDay, startUnix, endUnix,
	).Scan(&liveTodayWeb); err != nil {
		return AuditStats{}, fmt.Errorf("history: live today web count: %w", err)
	}
	if liveTodayWeb > todayWeb {
		todayWeb = liveTodayWeb
	}

	if todayWeb > totalWeb {
		totalWeb = todayWeb
	}
	if todayAPI > totalAPI {
		totalAPI = todayAPI
	}

	return AuditStats{
		Today:    todayWeb + todayAPI,
		Total:    totalWeb + totalAPI,
		TodayWeb: todayWeb,
		TodayAPI: todayAPI,
		TotalWeb: totalWeb,
		TotalAPI: totalAPI,
		Day:      day,
		Timezone: statsTimezoneLabel,
	}, nil
}
