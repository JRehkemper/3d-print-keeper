package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file holds the minimal query helpers the core-schema integration
// tests insert and read rows with (issue 003). They are deliberately
// thin — the full query layer (ingest writes for issue 005, model and
// file reads for issue 007) grows in those issues, starting from these
// shapes. Every helper takes context first and wraps its errors, so
// callers can inspect constraint violations (errors.As on *pgconn.PgError).

// InsertBlob inserts blob metadata: the sha256 and size of a stored
// object. Inserting a sha that is already present is rejected by the
// primary key — deduplication falls out of the hash (ADR 0002).
func InsertBlob(ctx context.Context, pool *pgxpool.Pool, sha256 string, size int64) error {
	_, err := pool.Exec(ctx,
		`INSERT INTO blob (sha256, size) VALUES ($1, $2)`,
		sha256, size)
	if err != nil {
		return fmt.Errorf("db: insert blob: %w", err)
	}
	return nil
}

// InsertModel inserts a model with the given name; every other column
// stays NULL. It returns the new model's id.
func InsertModel(ctx context.Context, pool *pgxpool.Pool, name string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx,
		`INSERT INTO model (name) VALUES ($1) RETURNING id`,
		name).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert model: %w", err)
	}
	return id, nil
}

// UpdateModelSource sets a model's source reference (issue 017): the
// URL, the detected site, and the note — any of them may be nil (NULL),
// which is how a source gets cleared. updated_at moves with the write:
// the model changed, and the list's "updated" sort reflects that. A
// missing id yields a wrapped pgx.ErrNoRows.
func UpdateModelSource(ctx context.Context, pool *pgxpool.Pool, modelID int64, sourceURL, sourceSite, sourceNote *string) error {
	res, err := pool.Exec(ctx,
		`UPDATE model SET source_url = $2, source_site = $3, source_note = $4, updated_at = now()
		 WHERE id = $1`,
		modelID, sourceURL, sourceSite, sourceNote)
	if err != nil {
		return fmt.Errorf("db: update model source %d: %w", modelID, err)
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("db: update model source %d: %w", modelID, pgx.ErrNoRows)
	}
	return nil
}

// InsertModelVersion inserts version versionNo for model modelID; label
// and notes stay NULL. It returns the new version's id. A second
// version with the same (model_id, version_no) is rejected by the
// UNIQUE constraint.
func InsertModelVersion(ctx context.Context, pool *pgxpool.Pool, modelID int64, versionNo int) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx,
		`INSERT INTO model_version (model_id, version_no) VALUES ($1, $2) RETURNING id`,
		modelID, versionNo).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert model version: %w", err)
	}
	return id, nil
}

// InsertFile inserts a file row: the version it belongs to, the blob
// holding its bytes, its original filename, format, and size. The three
// foreign keys (version_id, blob_sha256, format) are enforced by the
// schema; the wrapped error lets callers inspect violations.
func InsertFile(ctx context.Context, pool *pgxpool.Pool, versionID int64, blobSHA256, originalName, format string, size int64) error {
	_, err := pool.Exec(ctx,
		`INSERT INTO file (version_id, blob_sha256, original_name, format, size)
		 VALUES ($1, $2, $3, $4, $5)`,
		versionID, blobSHA256, originalName, format, size)
	if err != nil {
		return fmt.Errorf("db: insert file: %w", err)
	}
	return nil
}

// ListFileFormats returns the seeded format names, sorted.
func ListFileFormats(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	rows, err := pool.Query(ctx, `SELECT name FROM file_format ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("db: list file formats: %w", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("db: scan file format: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list file formats: %w", err)
	}
	return names, nil
}
