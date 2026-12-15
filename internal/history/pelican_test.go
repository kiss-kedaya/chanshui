package history

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestPelicanArtworkCRUDAndPrivacyIsolation(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	exp := time.Now().Add(24 * time.Hour).Unix()
	score95 := 95

	if err := store.SavePelicanArtwork(ctx, PelicanArtwork{
		ReportID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Model:         "claude-opus-5-5",
		ModelCanon:    "claudeopus55",
		Family:        "claude",
		CreatedAt:     "2026-12-14T10:00:00Z",
		ExpiresAt:     exp,
		Source:        "web",
		VerdictScore:  &score95,
		HasSVG:        true,
		HasAnimation:  true,
		KLineStatus:   "integrated",
		KLineExpected: "2247",
		ElementCount:  42,
		HTMLBytes:     2400,
		PaletteJSON:   `["#38bdf8","#f97316"]`,
		FeaturesJSON:  `{"g":[1]}`,
		HTML:          "<html><body><svg></svg></body></html>",
	}); err != nil {
		t.Fatal(err)
	}

	// Private API report must NEVER leak into public gallery candidates.
	if err := store.SavePelicanArtwork(ctx, PelicanArtwork{
		ReportID:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Model:        "claude-opus-5-5",
		ModelCanon:   "claudeopus55",
		Family:       "claude",
		CreatedAt:    "2026-12-14T11:00:00Z",
		ExpiresAt:    exp,
		Source:       "api",
		HasSVG:       true,
		HasAnimation: true,
		HTML:         "<html><body><svg>private</svg></body></html>",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := store.GetPelicanArtwork(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || got == nil || got.VerdictScore == nil || *got.VerdictScore != 95 {
		t.Fatalf("GetPelicanArtwork got %+v err=%v", got, err)
	}

	all, same, err := store.ListPelicanCandidates(ctx, "cccccccccccccccccccccccccccccccc", "claudeopus55", 50, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ReportID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || all[0].HTML != "" {
		t.Fatalf("ListPelicanCandidates all unexpected: %+v", all)
	}
	if len(same) != 1 || same[0].ReportID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("ListPelicanCandidates same unexpected: %+v", same)
	}

	batch, err := store.GetPelicanHTMLBatch(ctx, []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	if err != nil || batch["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] == "" {
		t.Fatalf("GetPelicanHTMLBatch failed: %+v err=%v", batch, err)
	}

	if err := store.UpdatePelicanScore(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 88); err != nil {
		t.Fatal(err)
	}
	got2, err := store.GetPelicanArtwork(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || got2.VerdictScore == nil || *got2.VerdictScore != 88 {
		t.Fatalf("UpdatePelicanScore did not persist: %+v", got2)
	}
}

func savePelicanFixture(t *testing.T, store *Store, id string, mut func(*PelicanArtwork)) {
	t.Helper()
	art := PelicanArtwork{
		ReportID:     id,
		Model:        "claude-opus-5-5",
		ModelCanon:   "claudeopus55",
		Family:       "claude",
		CreatedAt:    "2026-12-14T10:00:00Z",
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
		Source:       "web",
		HasSVG:       true,
		HasAnimation: true,
		ElementCount: 30,
		FeaturesJSON: `{"v":2}`,
		HTML:         "<html><body><svg></svg></body></html>",
	}
	if mut != nil {
		mut(&art)
	}
	if err := store.SavePelicanArtwork(context.Background(), art); err != nil {
		t.Fatal(err)
	}
}

func pelicanIDs(list []PelicanArtwork) map[string]bool {
	out := map[string]bool{}
	for _, a := range list {
		out[a.ReportID] = true
	}
	return out
}

func TestPelicanGalleryFiltersFlaggedTruncatedButClonePoolKeepsThem(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	const (
		clean     = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
		flagged   = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
		truncated = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
		noSVG     = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
		apiRow    = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
		self      = "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6"
	)
	savePelicanFixture(t, store, clean, nil)
	savePelicanFixture(t, store, flagged, func(a *PelicanArtwork) { a.Flagged = true })
	savePelicanFixture(t, store, truncated, func(a *PelicanArtwork) { a.Truncated = true })
	savePelicanFixture(t, store, noSVG, func(a *PelicanArtwork) { a.HasSVG = false })
	savePelicanFixture(t, store, apiRow, func(a *PelicanArtwork) { a.Source = "api"; a.Flagged = true })
	savePelicanFixture(t, store, self, nil)

	all, same, err := store.ListPelicanCandidates(ctx, self, "claudeopus55", 50, 20)
	if err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string][]PelicanArtwork{"all": all, "same": same} {
		ids := pelicanIDs(list)
		if len(ids) != 1 || !ids[clean] {
			t.Fatalf("display %s pool must only contain the clean artwork, got %v", name, ids)
		}
	}

	pool, err := store.ListPelicanCloneCandidates(ctx, self, 50)
	if err != nil {
		t.Fatal(err)
	}
	ids := pelicanIDs(pool)
	if len(ids) != 3 || !ids[clean] || !ids[flagged] || !ids[truncated] {
		t.Fatalf("clone pool must include clean+flagged+truncated (no api/no-svg/self), got %v", ids)
	}
	for _, a := range pool {
		if a.ReportID == flagged && !a.Flagged {
			t.Fatalf("clone pool row lost Flagged: %+v", a)
		}
		if a.ReportID == truncated && !a.Truncated {
			t.Fatalf("clone pool row lost Truncated: %+v", a)
		}
		if a.HTML != "" {
			t.Fatalf("clone pool must not load HTML blobs")
		}
	}

	// UpdatePelicanVerdict flags the clean artwork -> leaves display pool, keeps clone pool.
	if err := store.UpdatePelicanVerdict(ctx, clean, 12, true); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPelicanArtwork(ctx, clean)
	if err != nil || !got.Flagged || got.VerdictScore == nil || *got.VerdictScore != 12 {
		t.Fatalf("UpdatePelicanVerdict did not persist: %+v err=%v", got, err)
	}
	all, _, _ = store.ListPelicanCandidates(ctx, self, "claudeopus55", 50, 20)
	if len(all) != 0 {
		t.Fatalf("flagged artwork must leave display pool, got %v", pelicanIDs(all))
	}
	if pool, _ = store.ListPelicanCloneCandidates(ctx, self, 50); !pelicanIDs(pool)[clean] {
		t.Fatalf("flagged artwork must stay in clone pool")
	}

	// Re-saving (retry upsert) must never clear flagged; truncated follows the latest save.
	savePelicanFixture(t, store, clean, func(a *PelicanArtwork) { a.Flagged = false; a.Truncated = true })
	got, _ = store.GetPelicanArtwork(ctx, clean)
	if !got.Flagged || !got.Truncated || got.VerdictScore == nil || *got.VerdictScore != 12 {
		t.Fatalf("upsert must keep flagged=1 and verdict_score, set truncated: %+v", got)
	}
	// Rescore may rehabilitate explicitly.
	if err := store.UpdatePelicanVerdict(ctx, clean, 90, false); err != nil {
		t.Fatal(err)
	}
	if got, _ = store.GetPelicanArtwork(ctx, clean); got.Flagged {
		t.Fatalf("UpdatePelicanVerdict(flagged=false) must clear the flag: %+v", got)
	}
}

func TestMigratePelicanArtworksAddsColumnsIdempotently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE pelican_artworks(
		report_id TEXT PRIMARY KEY, model TEXT NOT NULL, model_canon TEXT NOT NULL, family TEXT NOT NULL,
		created_at TEXT NOT NULL, expires_at INTEGER NOT NULL, source TEXT NOT NULL DEFAULT 'web',
		verdict_score INTEGER, has_svg INTEGER NOT NULL DEFAULT 0, has_animation INTEGER NOT NULL DEFAULT 0,
		kline_status TEXT NOT NULL DEFAULT '', kline_expected TEXT NOT NULL DEFAULT '',
		element_count INTEGER NOT NULL DEFAULT 0, html_bytes INTEGER NOT NULL DEFAULT 0,
		palette_json TEXT NOT NULL DEFAULT '[]', features_json TEXT NOT NULL DEFAULT '{}', html TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO pelican_artworks(report_id, model, model_canon, family, created_at, expires_at, has_svg, html)
		VALUES ('a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7', 'm', 'm', 'f', '2026-12-01T00:00:00Z', ?, 1, '<svg></svg>')`,
		time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	for i := 0; i < 2; i++ { // second Open must be a no-op migration
		store, err := Open(path)
		if err != nil {
			t.Fatalf("open #%d: %v", i+1, err)
		}
		got, err := store.GetPelicanArtwork(context.Background(), "a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7")
		if err != nil || got.Flagged || got.Truncated {
			t.Fatalf("legacy row after migration #%d: %+v err=%v", i+1, got, err)
		}
		all, _, err := store.ListPelicanCandidates(context.Background(), "", "", 10, 10)
		if err != nil || len(all) != 1 {
			t.Fatalf("legacy row must stay listable after migration #%d: %v err=%v", i+1, pelicanIDs(all), err)
		}
		var idx int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='pelican_display'`).Scan(&idx); err != nil || idx != 1 {
			t.Fatalf("pelican_display index missing: %d err=%v", idx, err)
		}
		store.Close()
	}
}
