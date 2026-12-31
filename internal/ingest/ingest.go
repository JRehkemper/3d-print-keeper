// Package ingest turns "a file + a target" into stored rows (issue 005,
// ADR 0002): stream the file's SHA-256 into the blob store, record the
// blob, resolve the target model — a new one, or the next version of an
// existing one — and insert the version and file rows in a single
// transaction, so a failed import leaves no partial rows.
//
// The pipeline is the one entry point every import path reuses: the CLI
// (keeper import) today, the web upload (issue 008) and the folder
// watcher (issue 021) later. Re-importing identical bytes is idempotent —
// one blob, one new file row per import — which is what makes watcher and
// upload retries safe.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/format"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// Sentinel errors the pipeline returns for misuse; callers inspect them
// with errors.Is (the CLI wraps them with command context).
var (
	// ErrNoTarget reports an import that names neither a target model nor
	// a new model name.
	ErrNoTarget = errors.New("ingest: exactly one target is required: --model <id> or --new <name>")

	// ErrBothTargets reports an import that names both an existing model
	// and a new model name.
	ErrBothTargets = errors.New("ingest: --model and --new are mutually exclusive")
)

// Target says where an imported file lands: either as the next version of
// the model ModelID, or as version 1 of a new model named NewName. Exactly
// one of the two must be set. Label optionally annotates the version
// (model_version.label; empty means none).
type Target struct {
	ModelID int64  // add a version to this model (0 = unset)
	NewName string // create this model ("" = unset)
	Label   string // version label (may be empty)
}

// Result reports what an import created: the blob's hash and size, the
// detected format, and the ids of the model, version, and file rows.
type Result struct {
	SHA256    string
	Size      int64
	Format    string
	ModelID   int64
	VersionID int64
	FileID    int64
}

// Pipeline imports files into the archive. It is safe for concurrent use:
// every import runs in its own transaction and the blob store dedupes by
// content hash.
type Pipeline struct {
	pool     *pgxpool.Pool
	store    *storage.Store
	maxBytes int64
}

// New returns a Pipeline writing to pool, storing blobs in store, and
// rejecting files larger than maxBytes (the UPLOAD_MAX_BYTES cap).
func New(pool *pgxpool.Pool, store *storage.Store, maxBytes int64) *Pipeline {
	return &Pipeline{pool: pool, store: store, maxBytes: maxBytes}
}

// Import streams the file at path into the blob store and records it
// against target: a new version of target.ModelID, or version 1 of a new
// model named target.NewName. The blob write and every row insert happen
// in one transaction — on any failure the import leaves no partial rows.
// (The blob file on disk is content-addressed and kept on failure; blobs
// are never garbage-collected, archive semantics.)
func (p *Pipeline) Import(ctx context.Context, path string, target Target) (Result, error) {
	if err := validateTarget(target); err != nil {
		return Result{}, err
	}

	info, err := os.Stat(path)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}
	if info.IsDir() {
		return Result{}, fmt.Errorf("ingest: import %s: is a directory", path)
	}
	if info.Size() > p.maxBytes {
		return Result{}, fmt.Errorf("ingest: import %s: %d bytes exceeds the %d-byte cap (UPLOAD_MAX_BYTES)",
			path, info.Size(), p.maxBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: open: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	// Stream through SHA-256 into the store: dedup and the atomic
	// temp-file rename happen inside Put; no full file is ever buffered.
	sha, size, err := p.store.Put(ctx, f)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: store blob: %w", path, err)
	}

	fileFormat := format.ForPath(path)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: begin transaction: %w", path, err)
	}
	// Rollback is a no-op once Commit succeeded; it guarantees no partial
	// transaction is left behind on any failure path below.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := db.PutBlob(ctx, tx, sha, size); err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}

	var modelID int64
	switch {
	case target.ModelID != 0:
		// The row lock serializes concurrent imports into the same
		// model, so their version numbers never collide.
		if _, err := db.LockModel(ctx, tx, target.ModelID); err != nil {
			return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
		}
		modelID = target.ModelID
	case target.NewName != "":
		var err error
		modelID, err = db.CreateModel(ctx, tx, target.NewName)
		if err != nil {
			return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
		}
	}

	versionNo, err := db.NextVersionNo(ctx, tx, modelID)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}

	versionID, err := db.CreateModelVersion(ctx, tx, modelID, versionNo, target.Label)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}

	fileID, err := db.InsertFileRow(ctx, tx, versionID, sha, filepath.Base(path), fileFormat, size)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: commit: %w", path, err)
	}

	// Extraction seam for issue 013 (see gcodeSeam).
	result := Result{SHA256: sha, Size: size, Format: fileFormat, ModelID: modelID, VersionID: versionID, FileID: fileID}
	gcodeSeam(ctx, result)

	return result, nil
}

// gcodeSeam is the clearly-marked seam issue 013 drops in: when an
// imported file is G-code, its header metadata gets extracted into a
// gcode_profile row (source=extracted; ADR 0005 — extraction never
// overwrites a manual row). It is intentionally a no-op until 013 lands;
// the import already records the format (Result.Format), so 013 can
// branch on it without restructuring the pipeline.
func gcodeSeam(_ context.Context, _ Result) {
	// TODO(013): gcode.Extract + gcode_profile upsert for G-code files.
}

// validateTarget reports whether target names exactly one import target.
func validateTarget(target Target) error {
	switch {
	case target.ModelID != 0 && target.NewName != "":
		return ErrBothTargets
	case target.ModelID == 0 && target.NewName == "":
		return ErrNoTarget
	default:
		return nil
	}
}
