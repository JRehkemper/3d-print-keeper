package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file holds the tag query layer (issue 009): creation and listing
// of the global tags (ADR 0003 — no per-user scoping) and the model_tag
// assignments behind the model detail page and the ?tag= filter. Tag
// names are normalized to lowercase on write and lookup, so the UNIQUE
// constraint enforces case-insensitive uniqueness and the search join
// (issue 011) can match names as stored. Conventions follow people.go
// and reads.go: context first, wrapped errors — callers inspect
// constraint violations with errors.As on *pgconn.PgError, and missing
// rows surface as wrapped pgx.ErrNoRows.

// Tag is a tag row: the lowercase name (globally unique), the optional
// description, when it was created, and how many models carry it
// (UsageCount — computed like the model counts in reads.go).
type Tag struct {
	ID          int64
	Name        string
	Description *string
	CreatedAt   time.Time
	UsageCount  int
}

// tagSelect is the shared SELECT list for tag reads: the row columns plus
// the usage count (the models carrying the tag), so list and detail agree
// on what a tag is.
const tagSelect = `SELECT t.id, t.name, t.description, t.created_at,
	(SELECT count(*) FROM model_tag mt WHERE mt.tag_id = t.id)
FROM tag t`

// InsertTag inserts a tag named name with an optional description (nil ⇒
// NULL) and returns the new tag's id. The name is trimmed and lowercased
// before the insert: tag names are case-insensitive, so the UNIQUE
// constraint rejects a duplicate in any case ("Bracket" and "BRACKET"
// are the same tag). Inspect the wrapped error (*pgconn.PgError, code
// 23505) to tell a duplicate apart from other failures.
func InsertTag(ctx context.Context, pool *pgxpool.Pool, name string, description *string) (int64, error) {
	name = normalizeTagName(name)
	var id int64
	err := pool.QueryRow(ctx,
		`INSERT INTO tag (name, description) VALUES ($1, $2) RETURNING id`,
		name, description).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert tag %q: %w", name, err)
	}
	return id, nil
}

// normalizeTagName reduces a tag name to its stored form: trimmed and
// lowercased. It is the single source of the case-insensitive convention
// (issue 009 notes) — inserts and name lookups both pass through it.
func normalizeTagName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// ListTags returns all tags ordered by name (A-Z, id as tie-break) — the
// tags page's display order and stable across requests — each with its
// usage count.
func ListTags(ctx context.Context, pool *pgxpool.Pool) ([]Tag, error) {
	rows, err := pool.Query(ctx, tagSelect+` ORDER BY t.name, t.id`)
	if err != nil {
		return nil, fmt.Errorf("db: list tags: %w", err)
	}
	defer rows.Close()

	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.CreatedAt, &t.UsageCount); err != nil {
			return nil, fmt.Errorf("db: scan tag: %w", err)
		}
		tags = append(tags, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list tags: %w", err)
	}
	return tags, nil
}

// AssignTag links tagID to modelID. Assigning an existing pair is a
// no-op (ON CONFLICT DO NOTHING against the composite PK), so retries
// and double-submits are safe. A missing model or tag is rejected by the
// foreign keys — the wrapped error names the constraint (*pgconn.PgError,
// code 23503).
func AssignTag(ctx context.Context, pool *pgxpool.Pool, modelID, tagID int64) error {
	_, err := pool.Exec(ctx,
		`INSERT INTO model_tag (model_id, tag_id) VALUES ($1, $2)
		 ON CONFLICT DO NOTHING`,
		modelID, tagID)
	if err != nil {
		return fmt.Errorf("db: assign tag %d to model %d: %w", tagID, modelID, err)
	}
	return nil
}

// UnassignTag removes the link between modelID and tagID. A link that
// does not exist yields a wrapped pgx.ErrNoRows, which the web layer
// reports as a message.
func UnassignTag(ctx context.Context, pool *pgxpool.Pool, modelID, tagID int64) error {
	res, err := pool.Exec(ctx,
		`DELETE FROM model_tag WHERE model_id = $1 AND tag_id = $2`,
		modelID, tagID)
	if err != nil {
		return fmt.Errorf("db: unassign tag %d from model %d: %w", tagID, modelID, err)
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("db: unassign tag %d from model %d: %w", tagID, modelID, pgx.ErrNoRows)
	}
	return nil
}

// ListModelTags returns the tags of modelID ordered by name — the detail
// page's tag list, with usage counts like everywhere else.
func ListModelTags(ctx context.Context, pool *pgxpool.Pool, modelID int64) ([]Tag, error) {
	rows, err := pool.Query(ctx, tagSelect+`
	 JOIN model_tag mt ON mt.tag_id = t.id
	 WHERE mt.model_id = $1
	 ORDER BY t.name, t.id`, modelID)
	if err != nil {
		return nil, fmt.Errorf("db: list tags of model %d: %w", modelID, err)
	}
	defer rows.Close()

	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.CreatedAt, &t.UsageCount); err != nil {
			return nil, fmt.Errorf("db: scan tag: %w", err)
		}
		tags = append(tags, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list tags of model %d: %w", modelID, err)
	}
	return tags, nil
}
