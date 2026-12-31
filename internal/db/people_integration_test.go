//go:build integration

// This file holds the person query-layer integration tests (issue 010):
// CRUD, the duplicate-name rejection, and the PersonInUse seam, against a
// real scratch database (the createTestDatabase pattern of
// integration_test.go). Run them with `make test-integration`; when no
// server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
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

// peoplePool returns a pool on a fresh scratch database with the schema
// migrated, dropped with the test (createTestDatabase only creates the
// database — the migration tests call MigrateUp themselves, and so does
// this helper).
func peoplePool(ctx context.Context, t *testing.T) *pgxpool.Pool {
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

// TestPersonCRUD covers the person query layer (issue 010) end to end:
// insert with and without optional fields, read back, update, delete.
func TestPersonCRUD(t *testing.T) {
	ctx := t.Context()
	pool := peoplePool(ctx, t)

	// A person with email and notes.
	id, err := db.InsertPerson(ctx, pool, "Ada", strPtr("ada@example.com"), strPtr("likes brackets"))
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	p, err := db.GetPerson(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetPerson(%d): %v", id, err)
	}
	if p.Name != "Ada" || p.Email == nil || *p.Email != "ada@example.com" || p.Notes == nil || *p.Notes != "likes brackets" {
		t.Errorf("person = %+v", p)
	}

	// A person without optional fields: NULL comes back as nil.
	bareID, err := db.InsertPerson(ctx, pool, "Bob", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson(Bob): %v", err)
	}
	bare, err := db.GetPerson(ctx, pool, bareID)
	if err != nil {
		t.Fatalf("GetPerson(%d): %v", bareID, err)
	}
	if bare.Email != nil || bare.Notes != nil {
		t.Errorf("bare person has optional fields set: %+v", bare)
	}

	// Update changes name, email, and notes.
	if err := db.UpdatePerson(ctx, pool, id, "Ada L.", strPtr("l@example.com"), nil); err != nil {
		t.Fatalf("UpdatePerson: %v", err)
	}
	updated, err := db.GetPerson(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetPerson after update: %v", err)
	}
	if updated.Name != "Ada L." || updated.Email == nil || *updated.Email != "l@example.com" || updated.Notes != nil {
		t.Errorf("updated person = %+v", updated)
	}

	// Delete removes the row; a second delete reports ErrNoRows.
	if err := db.DeletePerson(ctx, pool, id); err != nil {
		t.Fatalf("DeletePerson: %v", err)
	}
	err = db.DeletePerson(ctx, pool, id)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("second DeletePerson error = %v, want pgx.ErrNoRows", err)
	}
	_, err = db.GetPerson(ctx, pool, id)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetPerson after delete error = %v, want pgx.ErrNoRows", err)
	}
}

// TestInsertPersonDuplicateName covers the acceptance criterion "creating
// a person with a duplicate name is rejected clearly": the UNIQUE
// constraint fires and the wrapped error is a *pgconn.PgError with code
// 23505 — what the web layer keys its friendly message on.
func TestInsertPersonDuplicateName(t *testing.T) {
	ctx := t.Context()
	pool := peoplePool(ctx, t)

	if _, err := db.InsertPerson(ctx, pool, "Ada", nil, nil); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	_, err := db.InsertPerson(ctx, pool, "Ada", nil, nil)
	if err == nil {
		t.Fatal("duplicate name accepted, want an error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error = %v, want a *pgconn.PgError", err)
	}
	if pgErr.Code != "23505" {
		t.Errorf("PgError code = %q, want 23505 (unique_violation)", pgErr.Code)
	}
}

// TestUpdatePersonMissing covers the missing-id path of update (and the
// duplicate-name path of update): both are error paths the web layer
// turns into redirect messages.
func TestUpdatePersonMissing(t *testing.T) {
	ctx := t.Context()
	pool := peoplePool(ctx, t)

	err := db.UpdatePerson(ctx, pool, 999999, "Ghost", nil, nil)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("UpdatePerson(missing) error = %v, want pgx.ErrNoRows", err)
	}

	// Update onto another person's name is rejected like an insert.
	bobID, err := db.InsertPerson(ctx, pool, "Bob", nil, nil)
	if err != nil {
		t.Fatalf("insert Bob: %v", err)
	}
	if _, err := db.InsertPerson(ctx, pool, "Carol", nil, nil); err != nil {
		t.Fatalf("insert Carol: %v", err)
	}
	err = db.UpdatePerson(ctx, pool, bobID, "Carol", nil, nil)
	if err == nil {
		t.Fatal("update onto a duplicate name accepted, want an error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Errorf("update error = %v, want a 23505 unique violation", err)
	}
}

// TestListPeople covers the list query: name order (A-Z, id tie-break)
// and the empty case.
func TestListPeople(t *testing.T) {
	ctx := t.Context()
	pool := peoplePool(ctx, t)

	people, err := db.ListPeople(ctx, pool)
	if err != nil {
		t.Fatalf("ListPeople(empty): %v", err)
	}
	if len(people) != 0 {
		t.Errorf("empty database listed %d people, want 0", len(people))
	}

	// Insert out of name order; the list must come back A-Z.
	for _, name := range []string{"carol", "alice", "bob"} {
		if _, err := db.InsertPerson(ctx, pool, name, nil, nil); err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}
	}
	people, err = db.ListPeople(ctx, pool)
	if err != nil {
		t.Fatalf("ListPeople: %v", err)
	}
	want := []string{"alice", "bob", "carol"}
	for i := range want {
		if people[i].Name != want[i] {
			t.Errorf("position %d = %q, want %q", i, people[i].Name, want[i])
		}
	}
}

// TestPersonInUseSeam documents the seam's current behaviour (issue 010):
// until the print_request table lands (roadmap 015) nothing references
// persons, so the check always reports false — and the delete rule hangs
// on it.
func TestPersonInUseSeam(t *testing.T) {
	ctx := t.Context()
	pool := peoplePool(ctx, t)

	id, err := db.InsertPerson(ctx, pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	inUse, err := db.PersonInUse(ctx, pool, id)
	if err != nil {
		t.Fatalf("PersonInUse: %v", err)
	}
	if inUse {
		t.Error("PersonInUse = true for an unreferenced person; the seam should report false until roadmap 015 lands")
	}
}

// strPtr is a shorthand for the *string optional-field arguments.
func strPtr(s string) *string {
	return &s
}
