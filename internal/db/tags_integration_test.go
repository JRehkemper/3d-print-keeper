//go:build integration

// This file holds the tag query-layer integration tests (issue 009):
// creation, the case-insensitive duplicate rejection, assignment and
// removal (including idempotency and the foreign-key paths), usage
// counts, and the ?tag= filter of ListModels, against a real scratch
// database (the createTestDatabase pattern of integration_test.go). Run
// them with `make test-integration`; when no server is reachable they
// skip with a clear message (docs/GUIDELINES.md, "Testing").
package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// tagsPool returns a pool on a fresh scratch database with the schema
// migrated, dropped with the test (the peoplePool pattern of
// people_integration_test.go).
func tagsPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := createTestDatabase(ctx, t, integrationURL())
	if _, err := db.MigrateUp(ctx, url); err != nil {
		t.Fatalf("integration: migrate up: %v", err)
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("integration: open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// TestTagCreateAndList covers creating tags (with and without a
// description) and listing them in name order with usage counts.
func TestTagCreateAndList(t *testing.T) {
	ctx := t.Context()
	pool := tagsPool(ctx, t)

	bareID, err := db.InsertTag(ctx, pool, "bracket", nil)
	if err != nil {
		t.Fatalf("InsertTag(bracket): %v", err)
	}
	describedID, err := db.InsertTag(ctx, pool, " shelf ", strPtr("for the garage shelf"))
	if err != nil {
		t.Fatalf("InsertTag(shelf): %v", err)
	}

	tags, err := db.ListTags(ctx, pool)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("ListTags returned %d tags, want 2", len(tags))
	}
	// Name order (A-Z): bracket before shelf; the padded name came back
	// trimmed and lowercased.
	if tags[0].Name != "bracket" || tags[0].ID != bareID || tags[0].Description != nil || tags[0].UsageCount != 0 {
		t.Errorf("first tag = %+v, want bareID bracket with no description", tags[0])
	}
	if tags[1].Name != "shelf" || tags[1].ID != describedID || tags[1].Description == nil || *tags[1].Description != "for the garage shelf" {
		t.Errorf("second tag = %+v, want describedID shelf with the description", tags[1])
	}
}

// TestInsertTagDuplicateName covers the acceptance criterion "creating a
// tag with a duplicate name (case-insensitive) is rejected": names are
// normalized (trimmed, lowercased) before the insert, so the UNIQUE
// constraint fires for any case or padding — the wrapped error is a
// *pgconn.PgError with code 23505, what the web layer keys its friendly
// message on, and the stored name is the lowercase form.
func TestInsertTagDuplicateName(t *testing.T) {
	ctx := t.Context()
	pool := tagsPool(ctx, t)

	if _, err := db.InsertTag(ctx, pool, "Bracket", nil); err != nil {
		t.Fatalf("first insert: %v", err)
	}

	for _, dup := range []string{"BRACKET", "bracket", " bracket ", "Bracket"} {
		_, err := db.InsertTag(ctx, pool, dup, nil)
		if err == nil {
			t.Fatalf("duplicate %q accepted, want an error", dup)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("duplicate %q error = %v, want a *pgconn.PgError", dup, err)
		}
		if pgErr.Code != "23505" {
			t.Errorf("duplicate %q: PgError code = %q, want 23505 (unique_violation)", dup, pgErr.Code)
		}
	}

	// Exactly one tag exists, stored in its lowercase form.
	tags, err := db.ListTags(ctx, pool)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 1 || tags[0].Name != "bracket" {
		t.Errorf("tags = %+v, want exactly one named bracket", tags)
	}
}

// TestTagAssignUnassign covers assigning and removing tags on a model:
// the link shows up in ListModelTags and the usage counts, re-assigning
// is a no-op (the composite PK's ON CONFLICT DO NOTHING), removing a
// link that does not exist reports pgx.ErrNoRows.
func TestTagAssignUnassign(t *testing.T) {
	ctx := t.Context()
	pool := tagsPool(ctx, t)

	modelID, err := db.InsertModel(ctx, pool, "bracket")
	if err != nil {
		t.Fatalf("InsertModel: %v", err)
	}
	tagID, err := db.InsertTag(ctx, pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}

	if err := db.AssignTag(ctx, pool, modelID, tagID); err != nil {
		t.Fatalf("AssignTag: %v", err)
	}
	// Re-assigning the same pair is safe (idempotent).
	if err := db.AssignTag(ctx, pool, modelID, tagID); err != nil {
		t.Fatalf("re-AssignTag: %v", err)
	}

	tags, err := db.ListModelTags(ctx, pool, modelID)
	if err != nil {
		t.Fatalf("ListModelTags: %v", err)
	}
	if len(tags) != 1 || tags[0].ID != tagID || tags[0].Name != "shelf" || tags[0].UsageCount != 1 {
		t.Errorf("model tags = %+v, want the shelf tag with usage 1", tags)
	}
	all, err := db.ListTags(ctx, pool)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(all) != 1 || all[0].UsageCount != 1 {
		t.Errorf("ListTags usage = %+v, want usage 1", all)
	}

	if err := db.UnassignTag(ctx, pool, modelID, tagID); err != nil {
		t.Fatalf("UnassignTag: %v", err)
	}
	// A second removal reports ErrNoRows; the usage count is back to 0.
	err = db.UnassignTag(ctx, pool, modelID, tagID)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("second UnassignTag error = %v, want pgx.ErrNoRows", err)
	}
	tags, err = db.ListModelTags(ctx, pool, modelID)
	if err != nil {
		t.Fatalf("ListModelTags after unassign: %v", err)
	}
	if len(tags) != 0 {
		t.Errorf("model tags after unassign = %+v, want none", tags)
	}
	all, err = db.ListTags(ctx, pool)
	if err != nil {
		t.Fatalf("ListTags after unassign: %v", err)
	}
	if len(all) != 1 || all[0].UsageCount != 0 {
		t.Errorf("ListTags usage after unassign = %+v, want usage 0", all)
	}
}

// TestAssignTagMissingModelOrTag covers the error paths: a missing model
// or tag is rejected by the foreign keys — the wrapped error is a
// *pgconn.PgError with code 23503 (foreign_key_violation), which the web
// layer turns into "that does not exist" messages.
func TestAssignTagMissingModelOrTag(t *testing.T) {
	ctx := t.Context()
	pool := tagsPool(ctx, t)

	tagID, err := db.InsertTag(ctx, pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}
	modelID, err := db.InsertModel(ctx, pool, "bracket")
	if err != nil {
		t.Fatalf("InsertModel: %v", err)
	}

	err = db.AssignTag(ctx, pool, 999999, tagID)
	if err == nil {
		t.Fatal("assign to missing model accepted, want an error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Errorf("missing-model error = %v, want a *pgconn.PgError with code 23503", err)
	}

	err = db.AssignTag(ctx, pool, modelID, 999999)
	if err == nil {
		t.Fatal("assign missing tag accepted, want an error")
	}
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Errorf("missing-tag error = %v, want a *pgconn.PgError with code 23503", err)
	}
}

// TestListModelsTagFilter covers the ?tag= filter (issue 009): only the
// models carrying the tag come back, the total counts the filtered set
// (so pagination stays honest), and an empty tag lists everything.
func TestListModelsTagFilter(t *testing.T) {
	ctx := t.Context()
	pool := tagsPool(ctx, t)

	tagID, err := db.InsertTag(ctx, pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}

	// Three models, two of them tagged "shelf" (names chosen so the
	// name-sorted order is predictable: a-bracket, b-bracket, c-other).
	aID, err := db.InsertModel(ctx, pool, "a-bracket")
	if err != nil {
		t.Fatalf("InsertModel: %v", err)
	}
	bID, err := db.InsertModel(ctx, pool, "b-bracket")
	if err != nil {
		t.Fatalf("InsertModel: %v", err)
	}
	if _, err := db.InsertModel(ctx, pool, "c-other"); err != nil {
		t.Fatalf("InsertModel: %v", err)
	}
	for _, id := range []int64{aID, bID} {
		if err := db.AssignTag(ctx, pool, id, tagID); err != nil {
			t.Fatalf("AssignTag: %v", err)
		}
	}

	// Filtered: the two tagged models, total 2 — page 2 is beyond the
	// last page but still reports the true total.
	models, total := mustListModelsTagged(ctx, t, pool, 1, 2, "name", "shelf")
	if len(models) != 2 || total != 2 {
		t.Errorf("filtered page 1 = %d models, total %d, want 2 and 2", len(models), total)
	}
	if models[0].Name != "a-bracket" || models[1].Name != "b-bracket" {
		t.Errorf("filtered names = %q, %q, want a-bracket, b-bracket", models[0].Name, models[1].Name)
	}
	models, total = mustListModelsTagged(ctx, t, pool, 2, 2, "name", "shelf")
	if len(models) != 0 || total != 2 {
		t.Errorf("filtered page 2 = %d models, total %d, want 0 and 2", len(models), total)
	}

	// Unfiltered: all three models.
	models, total = mustListModelsTagged(ctx, t, pool, 1, 10, "name", "")
	if len(models) != 3 || total != 3 {
		t.Errorf("unfiltered = %d models, total %d, want 3 and 3", len(models), total)
	}

	// A tag nobody carries: empty list, total 0.
	models, total = mustListModelsTagged(ctx, t, pool, 1, 10, "name", "nothing")
	if len(models) != 0 || total != 0 {
		t.Errorf("empty filter = %d models, total %d, want 0 and 0", len(models), total)
	}
}

// mustListModelsTagged runs ListModels with the tag filter and fails the
// test on error.
func mustListModelsTagged(ctx context.Context, t *testing.T, pool *pgxpool.Pool, page, size int, sort, tag string) ([]db.Model, int) {
	t.Helper()
	models, total, err := db.ListModels(ctx, pool, page, size, sort, tag)
	if err != nil {
		t.Fatalf("ListModels(page=%d, size=%d, sort=%s, tag=%s): %v", page, size, sort, tag, err)
	}
	return models, total
}
