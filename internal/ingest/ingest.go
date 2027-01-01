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
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
	"github.com/jrehkemper/3d-print-keeper/internal/format"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
	"github.com/jrehkemper/3d-print-keeper/internal/preview"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// Target says where an imported file lands: either as the next version of
// the model ModelID, or as version 1 of a new model named NewName. Exactly
// one of the two must be set. Label and Notes optionally annotate the
// version (model_version.label / notes; empty means none). Description
// optionally describes a new model (model.description); it is only used
// when NewName creates the model and ignored for existing ones.
type Target struct {
	ModelID     int64  // add a version to this model (0 = unset)
	NewName     string // create this model ("" = unset)
	Label       string // version label (may be empty)
	Notes       string // version notes (may be empty)
	Description string // new-model description (may be empty)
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

	f, err := os.Open(path) // #nosec G304 -- path comes from the caller: the operator's CLI argument or a sanitized upload temp path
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
		modelID, err = db.CreateModel(ctx, tx, target.NewName, target.Description)
		if err != nil {
			return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
		}
	}

	versionNo, err := db.NextVersionNo(ctx, tx, modelID)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: import %s: %w", path, err)
	}

	versionID, err := db.CreateModelVersion(ctx, tx, modelID, versionNo, target.Label, target.Notes)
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

	// G-code extraction (issue 013, ADR 0005): when the imported file is
	// G-code, its header metadata is extracted into a gcode_profile row.
	// Best-effort by design: the file rows are already committed and are
	// the source of truth, so a failed extraction or profile write is
	// logged, never fatal — and the UI (issue 014) lets the user fill or
	// correct the profile by hand.
	//
	// STL preview rendering (issue 68) follows the same contract: the mesh
	// becomes a preview image on the version, best-effort — the archived
	// STL is the source of truth, and a failed render only means the
	// version has no preview.
	result := Result{SHA256: sha, Size: size, Format: fileFormat, ModelID: modelID, VersionID: versionID, FileID: fileID}
	switch result.Format {
	case "gcode":
		p.recordGcodeProfile(ctx, result)
	case "stl":
		p.recordPreview(ctx, result)
	}

	return result, nil
}

// recordGcodeProfile extracts the header metadata of an imported
// G-code file and stores it as an 'extracted' gcode_profile row
// (issue 013, ADR 0005). It reads the blob back from the store — the
// canonical content, not the caller's copy — so what lands in the
// profile is exactly what was archived. It runs after the import
// transaction: extraction is derived metadata, and holding the row
// locks through a blob read would slow every concurrent import. Every
// failure path is a warning and a return — the import itself has
// already succeeded — and a 'manual' profile is never overwritten (the
// upsert's ON CONFLICT WHERE clause enforces that, ADR 0005).
func (p *Pipeline) recordGcodeProfile(ctx context.Context, result Result) {
	rc, err := p.store.Open(ctx, result.SHA256)
	if err != nil {
		slog.Warn("ingest: open blob for gcode extraction", "file", result.FileID, "error", err)
		return
	}
	defer func() { _ = rc.Close() }()

	profile, err := gcode.Extract(ctx, rc)
	if err != nil {
		slog.Warn("ingest: extract gcode profile", "file", result.FileID, "error", err)
		return
	}

	if err := db.UpsertExtractedProfile(ctx, p.pool, result.FileID, profile); err != nil {
		slog.Warn("ingest: store gcode profile", "file", result.FileID, "error", err)
	}
}

// recordPreview renders the imported mesh to a preview image and points
// the version at it (issue 68). Like recordGcodeProfile it runs after
// the import transaction and is best-effort: it reads the blob back from
// the store — the canonical content, not the caller's copy — renders it
// with the standard-library-only renderer, stores the PNG through the
// blob store (identical STLs dedup to one preview blob, ADR 0002), and
// records blob row + version pointer in one small transaction. Every
// failure path is a warning and a return — the import has already
// succeeded, and the archived STL is the source of truth; a version
// whose render failed simply has no preview.
func (p *Pipeline) recordPreview(ctx context.Context, result Result) {
	rc, err := p.store.Open(ctx, result.SHA256)
	if err != nil {
		slog.Warn("ingest: open blob for preview render", "file", result.FileID, "error", err)
		return
	}
	defer func() { _ = rc.Close() }()

	png, err := preview.Render(rc)
	if err != nil {
		slog.Warn("ingest: render STL preview", "file", result.FileID, "error", err)
		return
	}

	sha, size, err := p.store.Put(ctx, bytes.NewReader(png))
	if err != nil {
		slog.Warn("ingest: store preview blob", "file", result.FileID, "error", err)
		return
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		slog.Warn("ingest: begin preview transaction", "file", result.FileID, "error", err)
		return
	}
	// Rollback is a no-op once Commit succeeded; it guarantees no partial
	// transaction is left behind on any failure path below.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := db.PutBlob(ctx, tx, sha, size); err != nil {
		slog.Warn("ingest: insert preview blob row", "file", result.FileID, "error", err)
		return
	}
	if err := db.SetVersionPreview(ctx, tx, result.VersionID, sha); err != nil {
		slog.Warn("ingest: set version preview", "file", result.FileID, "error", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("ingest: commit preview", "file", result.FileID, "error", err)
	}
}

// validateTarget reports whether target names exactly one import target.
func validateTarget(target Target) error {
	switch {
	case target.ModelID != 0 && target.NewName != "":
		return errs.ErrBothTargets
	case target.ModelID == 0 && target.NewName == "":
		return errs.ErrNoTarget
	default:
		return nil
	}
}
