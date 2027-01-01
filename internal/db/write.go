package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
)

// This file holds the write-path query helpers the ingest pipeline
// (issue 005) uses: every import runs all of its statements inside one
// transaction, so each helper takes a pgx.Tx and a failed import leaves
// no partial rows. The shapes follow queries.go; wrapped errors let
// callers inspect constraint violations (errors.As on *pgconn.PgError).

// PutBlob inserts blob metadata for sha256/size, skipping the insert when
// a row with the same sha256 already exists (dedup, ADR 0002). The stored
// size must match the streamed size: identical content always hashes to
// identical bytes, so a mismatch means corrupt data and is rejected.
func PutBlob(ctx context.Context, tx pgx.Tx, sha256 string, size int64) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO blob (sha256, size) VALUES ($1, $2)
		 ON CONFLICT (sha256) DO NOTHING`,
		sha256, size)
	if err != nil {
		return fmt.Errorf("db: insert blob %s: %w", sha256, err)
	}

	var stored int64
	if err := tx.QueryRow(ctx, `SELECT size FROM blob WHERE sha256 = $1`, sha256).Scan(&stored); err != nil {
		return fmt.Errorf("db: verify blob %s: %w", sha256, err)
	}
	if stored != size {
		return fmt.Errorf("db: blob %s: stored size %d but streamed size %d — the content does not match its hash", sha256, stored, size)
	}
	return nil
}

// LockModel locks the row of model id (FOR UPDATE) and returns its name.
// A missing id yields errs.ErrModelNotFound (wrapped). The row lock serializes
// concurrent imports into the same model, so their version numbers never
// collide (the UNIQUE (model_id, version_no) constraint is the backstop).
func LockModel(ctx context.Context, tx pgx.Tx, id int64) (string, error) {
	var name string
	err := tx.QueryRow(ctx, `SELECT name FROM model WHERE id = $1 FOR UPDATE`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("db: lock model %d: %w", id, errs.ErrModelNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("db: lock model %d: %w", id, err)
	}
	return name, nil
}

// CreateModel inserts a model named name with an optional description
// (empty ⇒ NULL) and returns its id.
func CreateModel(ctx context.Context, tx pgx.Tx, name, description string) (int64, error) {
	var id int64
	var descArg any // NULL when the description is empty
	if description != "" {
		descArg = description
	}
	err := tx.QueryRow(ctx, `INSERT INTO model (name, description) VALUES ($1, $2) RETURNING id`,
		name, descArg).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: create model %q: %w", name, err)
	}
	return id, nil
}

// NextVersionNo returns the version number after the highest one already
// stored for model modelID — 1 for a model without versions. Callers hold
// the model's row lock (LockModel) so concurrent imports do not pick the
// same number.
func NextVersionNo(ctx context.Context, tx pgx.Tx, modelID int64) (int, error) {
	var next int
	err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(version_no), 0) + 1 FROM model_version WHERE model_id = $1`,
		modelID).Scan(&next)
	if err != nil {
		return 0, fmt.Errorf("db: next version of model %d: %w", modelID, err)
	}
	return next, nil
}

// CreateModelVersion inserts version versionNo for model modelID with an
// optional label and notes (model_version.label / notes; empty ⇒ NULL for
// each) and returns its id. A version_no the model already uses is
// rejected by the UNIQUE constraint.
func CreateModelVersion(ctx context.Context, tx pgx.Tx, modelID int64, versionNo int, label, notes string) (int64, error) {
	var id int64
	var labelArg any // NULL when the label is empty
	if label != "" {
		labelArg = label
	}
	var notesArg any // NULL when the notes are empty
	if notes != "" {
		notesArg = notes
	}
	err := tx.QueryRow(ctx,
		`INSERT INTO model_version (model_id, version_no, label, notes) VALUES ($1, $2, $3, $4) RETURNING id`,
		modelID, versionNo, labelArg, notesArg).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert version %d of model %d: %w", versionNo, modelID, err)
	}
	return id, nil
}

// InsertFileRow inserts a file row — version versionID holds the blob
// blobSHA256 under originalName in format — and returns its id.
func InsertFileRow(ctx context.Context, tx pgx.Tx, versionID int64, blobSHA256, originalName, format string, size int64) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`INSERT INTO file (version_id, blob_sha256, original_name, format, size)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		versionID, blobSHA256, originalName, format, size).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: insert file %q: %w", originalName, err)
	}
	return id, nil
}

// SetVersionPreview points version versionID's preview at blob sha256
// (issue 68). The blob's row must already exist — the ingest pipeline
// inserts it with PutBlob in the same transaction before this call, and
// the column's foreign key enforces that. A version id that matches no
// row is an error: the caller took the id from this same transaction.
func SetVersionPreview(ctx context.Context, tx pgx.Tx, versionID int64, blobSHA256 string) error {
	tag, err := tx.Exec(ctx,
		`UPDATE model_version SET preview_sha256 = $1 WHERE id = $2`,
		blobSHA256, versionID)
	if err != nil {
		return fmt.Errorf("db: set version %d preview: %w", versionID, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("db: set version %d preview: no such version", versionID)
	}
	return nil
}
