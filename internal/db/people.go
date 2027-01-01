package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file holds the person query layer (issue 010): CRUD for the person
// records ("who requested it / who it's for") and the "is this person
// referenced?" check the delete rule hangs on. Persons are metadata
// records, not accounts (ADR 0003); the user_id column arrives with
// multi-user (issue 019). Conventions follow queries.go and reads.go:
// context first, wrapped errors — callers inspect constraint violations
// with errors.As on *pgconn.PgError, and missing rows surface as wrapped
// pgx.ErrNoRows.

// Person is a person row: the name, the optional contact email, the
// optional notes, and when the record was created.
type Person struct {
	ID        int64
	Name      string
	Email     *string
	Notes     *string
	CreatedAt time.Time
}

// InsertPerson inserts a person with the given name; email and notes may
// be nil (NULL in the schema). It returns the new person's id. A
// duplicate name is rejected by the UNIQUE constraint — inspect the
// wrapped error (*pgconn.PgError, code 23505) to tell that apart from
// other failures.
func InsertPerson(ctx context.Context, pool *pgxpool.Pool, name string, email, notes *string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx,
		`INSERT INTO person (name, email, notes) VALUES ($1, $2, $3) RETURNING id`,
		name, email, notes).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert person %q: %w", name, err)
	}
	return id, nil
}

// UpdatePerson sets the name, email, and notes of person id (any of them
// may be nil). A missing id yields a wrapped pgx.ErrNoRows; a duplicate
// name is rejected by the UNIQUE constraint like on insert.
func UpdatePerson(ctx context.Context, pool *pgxpool.Pool, id int64, name string, email, notes *string) error {
	res, err := pool.Exec(ctx,
		`UPDATE person SET name = $2, email = $3, notes = $4 WHERE id = $1`,
		id, name, email, notes)
	if err != nil {
		return fmt.Errorf("db: update person %d: %w", id, err)
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("db: update person %d: %w", id, pgx.ErrNoRows)
	}
	return nil
}

// DeletePerson deletes person id. A missing id yields a wrapped
// pgx.ErrNoRows. Once the print_request table lands (roadmap 015) its
// foreign key backs this up: deleting a referenced person is refused by
// the constraint even if the PersonInUse check is bypassed.
func DeletePerson(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	res, err := pool.Exec(ctx, `DELETE FROM person WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("db: delete person %d: %w", id, err)
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("db: delete person %d: %w", id, pgx.ErrNoRows)
	}
	return nil
}

// GetPerson returns the person with the given id. A missing id yields a
// wrapped pgx.ErrNoRows.
func GetPerson(ctx context.Context, pool *pgxpool.Pool, id int64) (Person, error) {
	var p Person
	err := pool.QueryRow(ctx,
		`SELECT id, name, email, notes, created_at FROM person WHERE id = $1`, id).
		Scan(&p.ID, &p.Name, &p.Email, &p.Notes, &p.CreatedAt)
	if err != nil {
		return Person{}, fmt.Errorf("db: get person %d: %w", id, err)
	}
	return p, nil
}

// ListPeople returns all people ordered by name (A-Z, id as tie-break) —
// the list page's display order and stable across requests.
func ListPeople(ctx context.Context, pool *pgxpool.Pool) ([]Person, error) {
	rows, err := pool.Query(ctx,
		`SELECT id, name, email, notes, created_at FROM person ORDER BY name, id`)
	if err != nil {
		return nil, fmt.Errorf("db: list people: %w", err)
	}
	defer rows.Close()

	var people []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Email, &p.Notes, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan person: %w", err)
		}
		people = append(people, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list people: %w", err)
	}
	return people, nil
}

// PersonInUse reports whether the person with the given id is referenced
// by a print request — the delete rule of issue 010 ("delete only if
// unused by a print request"). Any reference counts, terminal statuses
// included: the print_request.person_id foreign key (migration 0007)
// blocks the delete anyway, so the check matches the constraint it
// backs. The queue UI (issue 016) is the first writer of those
// references.
func PersonInUse(ctx context.Context, pool *pgxpool.Pool, id int64) (bool, error) {
	var inUse bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM print_request WHERE person_id = $1)`, id).
		Scan(&inUse)
	if err != nil {
		return false, fmt.Errorf("db: check person %d in use: %w", id, err)
	}
	return inUse, nil
}
