package history

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// PelicanArtwork represents one persisted animated pelican HTML/SVG drawing
// and its extracted feature metadata for similarity matching and peer galleries.
type PelicanArtwork struct {
	ReportID      string
	Model         string
	ModelCanon    string
	Family        string
	CreatedAt     string
	ExpiresAt     int64
	Source        string
	VerdictScore  *int
	HasSVG        bool
	HasAnimation  bool
	KLineStatus   string
	KLineExpected string
	ElementCount  int
	HTMLBytes     int
	PaletteJSON   string
	FeaturesJSON  string
	HTML          string
}

// SavePelicanArtwork upserts a report's sanitized pelican HTML and feature vector.
func (s *Store) SavePelicanArtwork(ctx context.Context, art PelicanArtwork) error {
	if s == nil || s.db == nil || art.ReportID == "" {
		return nil
	}
	now := time.Now().Unix()
	if art.ExpiresAt <= 0 {
		art.ExpiresAt = now + int64(JobTTL.Seconds())
	}
	if art.Source == "" {
		art.Source = "web"
	}
	if art.PaletteJSON == "" {
		art.PaletteJSON = "[]"
	}
	if art.FeaturesJSON == "" {
		art.FeaturesJSON = "{}"
	}
	hasSVG, hasAnim := 0, 0
	if art.HasSVG {
		hasSVG = 1
	}
	if art.HasAnimation {
		hasAnim = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO pelican_artworks(
			report_id, model, model_canon, family, created_at, expires_at,
			source, verdict_score, has_svg, has_animation, kline_status,
			kline_expected, element_count, html_bytes, palette_json, features_json, html
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(report_id) DO UPDATE SET
			model=excluded.model,
			model_canon=excluded.model_canon,
			family=excluded.family,
			expires_at=excluded.expires_at,
			verdict_score=COALESCE(excluded.verdict_score, pelican_artworks.verdict_score),
			has_svg=excluded.has_svg,
			has_animation=excluded.has_animation,
			kline_status=excluded.kline_status,
			kline_expected=excluded.kline_expected,
			element_count=excluded.element_count,
			html_bytes=excluded.html_bytes,
			palette_json=excluded.palette_json,
			features_json=excluded.features_json,
			html=excluded.html`,
		art.ReportID, art.Model, art.ModelCanon, art.Family, art.CreatedAt, art.ExpiresAt,
		art.Source, nullableInt(art.VerdictScore), hasSVG, hasAnim, art.KLineStatus,
		art.KLineExpected, art.ElementCount, art.HTMLBytes, art.PaletteJSON, art.FeaturesJSON, art.HTML,
	)
	if err != nil {
		return fmt.Errorf("history: save pelican: %w", err)
	}
	return nil
}

// UpdatePelicanScore stamps the finalized report total score onto a saved pelican artwork.
func (s *Store) UpdatePelicanScore(ctx context.Context, reportID string, score int) error {
	if s == nil || s.db == nil || reportID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE pelican_artworks SET verdict_score=? WHERE report_id=?`, score, reportID)
	return err
}

// GetPelicanArtwork loads the full saved artwork (including sanitized HTML) for reportID.
func (s *Store) GetPelicanArtwork(ctx context.Context, reportID string) (*PelicanArtwork, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("history: store closed")
	}
	if !ValidReportID(reportID) {
		return nil, fmt.Errorf("history: invalid report ID")
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT report_id, model, model_canon, family, created_at, expires_at,
		       source, verdict_score, has_svg, has_animation, kline_status,
		       kline_expected, element_count, html_bytes, palette_json, features_json, html
		FROM pelican_artworks
		WHERE report_id = ? AND expires_at > ?`,
		reportID, time.Now().Unix(),
	)
	var (
		art    PelicanArtwork
		score  sql.NullInt64
		hasSVG int
		hasAni int
	)
	if err := row.Scan(
		&art.ReportID, &art.Model, &art.ModelCanon, &art.Family, &art.CreatedAt, &art.ExpiresAt,
		&art.Source, &score, &hasSVG, &hasAni, &art.KLineStatus,
		&art.KLineExpected, &art.ElementCount, &art.HTMLBytes, &art.PaletteJSON, &art.FeaturesJSON, &art.HTML,
	); err != nil {
		return nil, err
	}
	if score.Valid {
		v := int(score.Int64)
		art.VerdictScore = &v
	}
	art.HasSVG = hasSVG != 0
	art.HasAnimation = hasAni != 0
	return &art, nil
}

// ListPelicanCandidates returns lightweight feature metadata (without HTML blobs)
// for public web pelican artworks so similarity matching stays fast and low-RAM.
func (s *Store) ListPelicanCandidates(ctx context.Context, excludeReportID, modelCanon string, limitAll, limitSameModel int) ([]PelicanArtwork, []PelicanArtwork, error) {
	if s == nil || s.db == nil {
		return nil, nil, nil
	}
	if limitAll <= 0 {
		limitAll = 200
	}
	if limitSameModel <= 0 {
		limitSameModel = 60
	}
	now := time.Now().Unix()

	queryMeta := func(sqlText string, args ...any) ([]PelicanArtwork, error) {
		rows, err := s.db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []PelicanArtwork
		for rows.Next() {
			var (
				art    PelicanArtwork
				score  sql.NullInt64
				hasSVG int
				hasAni int
			)
			if err := rows.Scan(
				&art.ReportID, &art.Model, &art.ModelCanon, &art.Family, &art.CreatedAt, &art.ExpiresAt,
				&art.Source, &score, &hasSVG, &hasAni, &art.KLineStatus,
				&art.KLineExpected, &art.ElementCount, &art.HTMLBytes, &art.PaletteJSON, &art.FeaturesJSON,
			); err != nil {
				return nil, err
			}
			if score.Valid {
				v := int(score.Int64)
				art.VerdictScore = &v
			}
			art.HasSVG = hasSVG != 0
			art.HasAnimation = hasAni != 0
			out = append(out, art)
		}
		return out, rows.Err()
	}

	all, err := queryMeta(`
		SELECT report_id, model, model_canon, family, created_at, expires_at,
		       source, verdict_score, has_svg, has_animation, kline_status,
		       kline_expected, element_count, html_bytes, palette_json, features_json
		FROM pelican_artworks
		WHERE source != 'api' AND has_svg = 1 AND expires_at > ? AND report_id != ?
		ORDER BY created_at DESC
		LIMIT ?`,
		now, excludeReportID, limitAll,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("history: list pelican all: %w", err)
	}

	var same []PelicanArtwork
	if strings.TrimSpace(modelCanon) != "" {
		same, err = queryMeta(`
			SELECT report_id, model, model_canon, family, created_at, expires_at,
			       source, verdict_score, has_svg, has_animation, kline_status,
			       kline_expected, element_count, html_bytes, palette_json, features_json
			FROM pelican_artworks
			WHERE source != 'api' AND has_svg = 1 AND expires_at > ? AND report_id != ? AND model_canon = ?
			ORDER BY created_at DESC
			LIMIT ?`,
			now, excludeReportID, modelCanon, limitSameModel,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("history: list pelican same model: %w", err)
		}
	}
	return all, same, nil
}

// GetPelicanHTMLBatch fetches sanitized HTML blobs only for the selected gallery report IDs.
func (s *Store) GetPelicanHTMLBatch(ctx context.Context, reportIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if s == nil || s.db == nil || len(reportIDs) == 0 {
		return out, nil
	}
	placeholders := strings.Repeat("?,", len(reportIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(reportIDs)+1)
	for _, id := range reportIDs {
		args = append(args, id)
	}
	args = append(args, time.Now().Unix())
	rows, err := s.db.QueryContext(ctx,
		`SELECT report_id, html FROM pelican_artworks WHERE report_id IN (`+placeholders+`) AND expires_at > ?`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("history: batch pelican html: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, html string
		if err := rows.Scan(&id, &html); err != nil {
			return nil, err
		}
		out[id] = html
	}
	return out, rows.Err()
}
