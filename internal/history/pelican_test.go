package history

import (
	"context"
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
