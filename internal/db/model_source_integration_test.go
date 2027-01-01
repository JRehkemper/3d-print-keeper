//go:build integration

package db

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestUpdateModelSource covers the model source-reference write
// (issue 017): setting URL, site, and note and reading them back,
// clearing them (all NULL again), the updated_at bump the write
// carries, and the missing-model error.
func TestUpdateModelSource(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	id := d.SeedModel(ctx, t, "Bracket")

	before, err := GetModel(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if before.SourceURL != nil || before.SourceSite != nil || before.SourceNote != nil {
		t.Errorf("fresh model carries source metadata: %+v", before)
	}

	sourceURL := "https://www.thingiverse.com/thing:12345"
	site := "thingiverse"
	note := "printed twice, shelf copy"
	if err := UpdateModelSource(ctx, d.Pool, id, &sourceURL, &site, &note); err != nil {
		t.Fatalf("UpdateModelSource: %v", err)
	}

	m, err := GetModel(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if m.SourceURL == nil || *m.SourceURL != sourceURL {
		t.Errorf("source_url = %v, want %q", m.SourceURL, sourceURL)
	}
	if m.SourceSite == nil || *m.SourceSite != site {
		t.Errorf("source_site = %v, want %q", m.SourceSite, site)
	}
	if m.SourceNote == nil || *m.SourceNote != note {
		t.Errorf("source_note = %v, want %q", m.SourceNote, note)
	}
	if !m.UpdatedAt.After(before.UpdatedAt) {
		t.Errorf("updated_at = %v, want later than %v (the write moves it)", m.UpdatedAt, before.UpdatedAt)
	}

	// Clearing: all three go NULL again — that is how a source is
	// removed (issue 017's edit form posts empty fields for it).
	if err := UpdateModelSource(ctx, d.Pool, id, nil, nil, nil); err != nil {
		t.Fatalf("UpdateModelSource(clear): %v", err)
	}
	m, err = GetModel(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if m.SourceURL != nil || m.SourceSite != nil || m.SourceNote != nil {
		t.Errorf("cleared model still carries source metadata: %+v", m)
	}

	// A missing model is an error the caller can spot (errors.Is
	// sees through the wrapping, the reads' convention).
	if err := UpdateModelSource(ctx, d.Pool, 999999, nil, nil, nil); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("UpdateModelSource(999999) error = %v, want pgx.ErrNoRows", err)
	}
}
