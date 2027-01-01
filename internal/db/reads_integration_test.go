//go:build integration

package db

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedModel adds model name with versions versions, each carrying one
// file with placeholder content, and returns the model's id. It is the
// workhorse for the read tests below: one call builds a model the read
// queries can see.
func seedModel(ctx context.Context, t *testing.T, d *TestDB, name string, versions int) int64 {
	t.Helper()
	id := d.SeedModel(ctx, t, name)
	for i := 1; i <= versions; i++ {
		vid := d.SeedVersion(ctx, t, id, i, "")
		d.SeedFile(ctx, t, vid, name+"-v"+strconv.Itoa(i)+".gcode", "gcode", "content of v"+strconv.Itoa(i))
	}
	return id
}

// TestListModels covers the model list (issue 007): pagination, sorting,
// and the total.
func TestListModels(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	// Four models inserted in this order: delta, alpha, gamma, beta.
	// Their ids are 1..4 in insertion order and their updated_at
	// values are insertion-ordered (the inserts run back to back, so
	// equal timestamps are possible — the id tie-break then decides).
	for _, name := range []string{"delta", "alpha", "gamma", "beta"} {
		seedModel(ctx, t, d, name, 1)
	}

	t.Run("first page by name", func(t *testing.T) {
		models, total := mustListModels(ctx, t, d.Pool, 1, 3, "name")
		if total != 4 {
			t.Fatalf("total = %d, want 4", total)
		}
		if len(models) != 3 {
			t.Fatalf("page size = %d, want 3", len(models))
		}
		if got := names(models); strings.Join(got, ",") != "alpha,beta,delta" {
			t.Errorf("page = %v, want alpha, beta, delta", got)
		}
	})

	t.Run("second page", func(t *testing.T) {
		models, total := mustListModels(ctx, t, d.Pool, 2, 3, "name")
		if total != 4 {
			t.Fatalf("total = %d, want 4", total)
		}
		if len(models) != 1 || models[0].Name != "gamma" {
			t.Errorf("page 2 = %v, want gamma", names(models))
		}
	})

	t.Run("page beyond the last", func(t *testing.T) {
		models, total := mustListModels(ctx, t, d.Pool, 99, 3, "name")
		if len(models) != 0 {
			t.Errorf("page 99 = %v, want empty", names(models))
		}
		if total != 4 {
			t.Errorf("total = %d, want 4 (the count stays honest beyond the last page)", total)
		}
	})

	t.Run("sort by updated", func(t *testing.T) {
		// Updated-descending, id tie-break DESC: beta (4th), gamma
		// (3rd), alpha (2nd), delta (1st) — the same order whether the
		// timestamps differ or tie.
		models, _ := mustListModels(ctx, t, d.Pool, 1, 10, "updated")
		if got := names(models); strings.Join(got, ",") != "beta,gamma,alpha,delta" {
			t.Errorf("updated sort = %v, want beta, gamma, alpha, delta", got)
		}
	})

	t.Run("counts", func(t *testing.T) {
		// A model with 3 versions (one file each) reports its counts.
		id := seedModel(ctx, t, d, "epsilon", 3)
		m, err := GetModel(ctx, d.Pool, id)
		if err != nil {
			t.Fatalf("GetModel: %v", err)
		}
		if m.VersionCount != 3 || m.FileCount != 3 {
			t.Errorf("epsilon: versions=%d files=%d, want 3/3", m.VersionCount, m.FileCount)
		}
	})
}

// mustListModels runs ListModels and fails the test on error. The tag
// filter (issue 009) is exercised by tags_integration_test.go; these
// tests list unfiltered.
func mustListModels(ctx context.Context, t *testing.T, pool *pgxpool.Pool, page, size int, sort string) ([]Model, int) {
	t.Helper()
	models, total, err := ListModels(ctx, pool, page, size, sort, "")
	if err != nil {
		t.Fatalf("ListModels(page=%d, size=%d, sort=%s): %v", page, size, sort, err)
	}
	return models, total
}

// names extracts the model names for readable failures.
func names(models []Model) []string {
	out := make([]string, len(models))
	for i := range models {
		out[i] = models[i].Name
	}
	return out
}

// TestGetModel covers the single-model read (issue 007), including the
// missing-row error and the counts.
func TestGetModel(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	id := seedModel(ctx, t, d, "bracket", 2)

	m, err := GetModel(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("GetModel(%d): %v", id, err)
	}
	if m.Name != "bracket" {
		t.Errorf("name = %q, want bracket", m.Name)
	}
	if m.VersionCount != 2 || m.FileCount != 2 {
		t.Errorf("counts = %d/%d, want 2/2", m.VersionCount, m.FileCount)
	}
	if m.Description != nil || m.SourceSite != nil || m.SourceURL != nil {
		t.Errorf("optional fields set for a plain model: %+v", m)
	}

	// A missing id yields a wrapped pgx.ErrNoRows — the web layer maps
	// that to 404.
	_, err = GetModel(ctx, d.Pool, 999999)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetModel(999999) error = %v, want pgx.ErrNoRows", err)
	}
}

// TestListVersions covers the timeline read (issue 007): newest first,
// labels carried through, empty models fine.
func TestListVersions(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	id := d.SeedModel(ctx, t, "spool")
	d.SeedVersion(ctx, t, id, 1, "first try")
	d.SeedVersion(ctx, t, id, 2, "")
	d.SeedVersion(ctx, t, id, 3, "final")

	versions, err := ListVersions(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("len = %d, want 3", len(versions))
	}
	// Newest first: 3, 2, 1.
	if versions[0].VersionNo != 3 || versions[1].VersionNo != 2 || versions[2].VersionNo != 1 {
		t.Errorf("order = %d,%d,%d, want 3,2,1", versions[0].VersionNo, versions[1].VersionNo, versions[2].VersionNo)
	}
	if versions[0].Label == nil || *versions[0].Label != "final" {
		t.Errorf("version 3 label = %v, want final", versions[0].Label)
	}
	if versions[1].Label != nil {
		t.Errorf("unlabeled version 2 label = %v, want nil", versions[1].Label)
	}

	// A model without versions yields no rows, no error.
	empty := d.SeedModel(ctx, t, "empty")
	none, err := ListVersions(ctx, d.Pool, empty)
	if err != nil {
		t.Fatalf("ListVersions(empty): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("empty model has %d versions, want 0", len(none))
	}
}

// TestListGcodeFilesOfModel covers the choose-file read (issue 016):
// the G-code files of a model's versions, across versions, in version
// order — and nothing else. Non-G-code files of the same model are
// excluded; a model without versions or without G-code files yields an
// empty list, not an error.
func TestListGcodeFilesOfModel(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	id := d.SeedModel(ctx, t, "bracket")
	v1 := d.SeedVersion(ctx, t, id, 1, "")
	d.SeedFile(ctx, t, v1, "bracket-v1.gcode", "gcode", "content of v1")
	d.SeedFile(ctx, t, v1, "bracket-v1.stl", "stl", "content of v1 stl")
	v2 := d.SeedVersion(ctx, t, id, 2, "")
	d.SeedFile(ctx, t, v2, "bracket-v2.gcode", "gcode", "content of v2")

	files, err := ListGcodeFilesOfModel(ctx, d.Pool, id)
	if err != nil {
		t.Fatalf("ListGcodeFilesOfModel: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("len = %d, want the 2 G-code files only", len(files))
	}
	// Version order, and the STL excluded.
	if files[0].OriginalName != "bracket-v1.gcode" || files[1].OriginalName != "bracket-v2.gcode" {
		t.Errorf("order = %q, %q; want bracket-v1.gcode, bracket-v2.gcode", files[0].OriginalName, files[1].OriginalName)
	}
	for _, f := range files {
		if f.Format != "gcode" {
			t.Errorf("file %q has format %q, want gcode", f.OriginalName, f.Format)
		}
	}

	// A model without versions, and one without G-code files: empty.
	empty := d.SeedModel(ctx, t, "empty")
	none, err := ListGcodeFilesOfModel(ctx, d.Pool, empty)
	if err != nil {
		t.Fatalf("ListGcodeFilesOfModel(empty): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("model without versions has %d files, want 0", len(none))
	}

	onlySTL := d.SeedModel(ctx, t, "stl-only")
	stlV := d.SeedVersion(ctx, t, onlySTL, 1, "")
	d.SeedFile(ctx, t, stlV, "thing.stl", "stl", "content")
	stlNone, err := ListGcodeFilesOfModel(ctx, d.Pool, onlySTL)
	if err != nil {
		t.Fatalf("ListGcodeFilesOfModel(stl-only): %v", err)
	}
	if len(stlNone) != 0 {
		t.Errorf("STL-only model has %d G-code files, want 0", len(stlNone))
	}
}

// TestListFilesAndDownloadRow covers the file reads (issue 007): the
// per-version listing and the download row (blob hash, name, format,
// size).
func TestListFilesAndDownloadRow(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	id := d.SeedModel(ctx, t, "gear")
	vid := d.SeedVersion(ctx, t, id, 1, "")

	fileID, sha := d.SeedFile(ctx, t, vid, "gear.gcode", "gcode", "G1 X10 Y10\n")

	files, err := ListFiles(ctx, d.Pool, vid)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("len = %d, want 1", len(files))
	}
	f := files[0]
	if f.ID != fileID || f.VersionID != vid || f.BlobSHA256 != sha {
		t.Errorf("file row = %+v, want id %d version %d sha %s", f, fileID, vid, sha)
	}
	if f.OriginalName != "gear.gcode" || f.Format != "gcode" || f.Size != int64(len("G1 X10 Y10\n")) {
		t.Errorf("file fields = %+v", f)
	}

	// The download row carries the same data; a missing id yields
	// pgx.ErrNoRows (→ 404).
	got, err := GetFile(ctx, d.Pool, fileID)
	if err != nil {
		t.Fatalf("GetFile(%d): %v", fileID, err)
	}
	if got != f {
		t.Errorf("GetFile = %+v, ListFiles row = %+v — the two reads disagree", got, f)
	}
	_, err = GetFile(ctx, d.Pool, 999999)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetFile(999999) error = %v, want pgx.ErrNoRows", err)
	}

	// A version without files lists none.
	emptyV := d.SeedVersion(ctx, t, id, 2, "")
	none, err := ListFiles(ctx, d.Pool, emptyV)
	if err != nil {
		t.Fatalf("ListFiles(empty version): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("empty version has %d files, want 0", len(none))
	}
}

// TestVersionPreviewReads covers the preview plumbing (issue 68).
// Two models pin both rules of the thumbnail source: on "bracket" the
// head version has a preview, so the newest version wins; on "gcode"
// the head has none (a G-code re-upload), so the newest version *with*
// a preview wins and the thumbnail does not go blank. Also covered:
// ListVersions carries each version's hash (nil where absent),
// GetVersionPreview distinguishes "no preview" (nil, nil) from "no
// such version" (pgx.ErrNoRows), SetVersionPreview rejects an unknown
// id, and an empty id slice yields an empty map.
func TestVersionPreviewReads(t *testing.T) {
	ctx := t.Context()
	d := NewTestDB(ctx, t, "")

	// "bracket": both versions have previews; the head wins.
	bracket := d.SeedModel(ctx, t, "bracket")
	b1 := d.SeedVersion(ctx, t, bracket, 1, "first")
	b2 := d.SeedVersion(ctx, t, bracket, 2, "")
	shaB1 := d.SeedPreview(ctx, t, b1, "bracket preview one")
	shaB2 := d.SeedPreview(ctx, t, b2, "bracket preview two")

	// "gcode": v1 has a preview, the head (v2) has none.
	gcode := d.SeedModel(ctx, t, "gcode")
	g1 := d.SeedVersion(ctx, t, gcode, 1, "")
	shaG1 := d.SeedPreview(ctx, t, g1, "gcode preview")
	g2 := d.SeedVersion(ctx, t, gcode, 2, "") // head: no preview

	// ListVersions carries the hashes, newest first, nil where absent.
	versions, err := ListVersions(ctx, d.Pool, bracket)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("len(versions) = %d, want 2", len(versions))
	}
	if versions[0].VersionNo != 2 || versions[0].PreviewSHA256 == nil || *versions[0].PreviewSHA256 != shaB2 {
		t.Errorf("head version = %+v, want version 2 with preview %s", versions[0], shaB2)
	}
	if versions[1].PreviewSHA256 == nil || *versions[1].PreviewSHA256 != shaB1 {
		t.Errorf("older version preview = %v, want %s", versions[1].PreviewSHA256, shaB1)
	}
	gcodeVersions, err := ListVersions(ctx, d.Pool, gcode)
	if err != nil {
		t.Fatalf("ListVersions(gcode): %v", err)
	}
	if gcodeVersions[0].PreviewSHA256 != nil {
		t.Errorf("preview-less head: preview = %v, want nil", gcodeVersions[0].PreviewSHA256)
	}
	if gcodeVersions[1].PreviewSHA256 == nil || *gcodeVersions[1].PreviewSHA256 != shaG1 {
		t.Errorf("older gcode version preview = %v, want %s", gcodeVersions[1].PreviewSHA256, shaG1)
	}

	// GetVersionPreview: present, absent, missing.
	got, err := GetVersionPreview(ctx, d.Pool, b1)
	if err != nil || got == nil || *got != shaB1 {
		t.Errorf("GetVersionPreview(b1) = (%v, %v), want (%s, nil)", got, err, shaB1)
	}
	// A version without a preview is (nil, nil), not an error.
	got, err = GetVersionPreview(ctx, d.Pool, g2) // the head of "gcode"
	if err != nil {
		t.Errorf("GetVersionPreview(no preview): %v, want nil error", err)
	}
	if got != nil {
		t.Errorf("GetVersionPreview(no preview) = %v, want nil", got)
	}
	_, err = GetVersionPreview(ctx, d.Pool, 999999)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetVersionPreview(999999) error = %v, want pgx.ErrNoRows", err)
	}

	// SetVersionPreview rejects an id that matches no row.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // nothing to commit on the error path
	if err := SetVersionPreview(ctx, tx, 999999, shaB1); err == nil {
		t.Error("SetVersionPreview(999999): want error, got none")
	}

	// ListLatestVersionPreviews: newest-with-a-preview per model, as
	// version ids (the endpoint is keyed by version id).
	previews, err := ListLatestVersionPreviews(ctx, d.Pool, []int64{bracket, gcode, 999999})
	if err != nil {
		t.Fatalf("ListLatestVersionPreviews: %v", err)
	}
	if len(previews) != 2 {
		t.Errorf("len(previews) = %d, want 2 (model 999999 has no versions)", len(previews))
	}
	if previews[bracket] != b2 {
		t.Errorf("bracket preview version = %d, want the head's %d", previews[bracket], b2)
	}
	if previews[gcode] != g1 {
		t.Errorf("gcode preview version = %d, want the older version's %d (preview-less head must not blank it)", previews[gcode], g1)
	}

	// Empty input: empty map, no query.
	empty, err := ListLatestVersionPreviews(ctx, d.Pool, nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("ListLatestVersionPreviews(nil) = (%v, %v), want (empty map, nil)", empty, err)
	}
}
