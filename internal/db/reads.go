package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// This file holds the read-path query helpers (issue 007): the model list,
// the model detail timeline, and the file rows behind downloads. They are
// the conventions the write issues (008, 009, …) follow: context first,
// wrapped errors, plain row structs. A missing row surfaces as a wrapped
// pgx.ErrNoRows, which HTTP handlers map to 404 (errors.Is sees through
// the wrapping).

// Model is a model row as the read paths need it. VersionCount and
// FileCount are computed (one subselect each): personal scale, no join
// bookkeeping needed. SourceSite/SourceURL/SourceNote back the "from
// Thingiverse" badge and its note (issue 017; the columns exist since
// issue 003).
type Model struct {
	ID           int64
	Name         string
	Description  *string
	SourceSite   *string
	SourceURL    *string
	SourceNote   *string
	UpdatedAt    time.Time
	VersionCount int
	FileCount    int
}

// ModelVersion is a model_version row. Label, Notes, and the preview are
// optional (NULL in the schema). PreviewSHA256 is the blob of the version's
// rendered preview image (issue 68): set when an STL import rendered a
// preview, NULL for versions without one.
type ModelVersion struct {
	ID            int64
	ModelID       int64
	VersionNo     int
	Label         *string
	Notes         *string
	PreviewSHA256 *string
	CreatedAt     time.Time
}

// File is a file row: which version holds it, the blob carrying its bytes,
// and how it was named and formatted at upload.
type File struct {
	ID           int64
	VersionID    int64
	BlobSHA256   string
	OriginalName string
	Format       string
	Size         int64
	CreatedAt    time.Time
}

// modelSelect is the shared SELECT list for model reads: the row columns
// plus the two counts, so list and detail agree on what a model is.
const modelSelect = `SELECT m.id, m.name, m.description, m.source_site, m.source_url, m.source_note, m.updated_at,
	(SELECT count(*) FROM model_version mv WHERE mv.model_id = m.id),
	(SELECT count(*) FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = m.id)
FROM model m`

// ListModels returns one page of models plus the total number of models,
// for pagination. page is 1-based and size the page size — callers clamp
// (the web layer normalizes ?page=/?size=). sort is "name" (A–Z, id as
// tie-break) or "updated" (most recently updated first, id as tie-break);
// anything else sorts by name. tag narrows the list to the models
// carrying the tag named tag (issue 009); tag names are stored lowercase,
// so callers pass the normalized name, and an empty tag means no filter.
// The total is a separate count query under the same filter: a page beyond
// the last still reports the true total, so "Page X of Y" stays honest.
func ListModels(ctx context.Context, pool *pgxpool.Pool, page, size int, sort string, tag string) ([]Model, int, error) {
	order := "m.name ASC, m.id ASC"
	if sort == "updated" {
		order = "m.updated_at DESC, m.id DESC"
	}

	// The tag filter (issue 009): an EXISTS subquery per model row — the
	// composite PK and the tag-name UNIQUE index serve it; personal scale
	// needs no join bookkeeping. The main query's LIMIT/OFFSET placeholders
	// ($1, $2) leave the tag as $3; the count query references only the tag
	// — as $1 — because PostgreSQL cannot infer the type of parameters a
	// statement never uses.
	query := modelSelect
	countQuery := `SELECT count(*) FROM model m`
	args := []any{size, (page - 1) * size}
	if tag != "" {
		query += ` WHERE EXISTS (
	SELECT 1 FROM model_tag mt JOIN tag t ON t.id = mt.tag_id
	WHERE mt.model_id = m.id AND t.name = $3)`
		countQuery += ` WHERE EXISTS (
	SELECT 1 FROM model_tag mt JOIN tag t ON t.id = mt.tag_id
	WHERE mt.model_id = m.id AND t.name = $1)`
		args = append(args, tag)
	}

	rows, err := pool.Query(ctx, query+`
	ORDER BY `+order+`
	LIMIT $1 OFFSET $2`, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("db: list models: %w", err)
	}
	defer rows.Close()

	var models []Model
	for rows.Next() {
		var m Model
		if err := rows.Scan(&m.ID, &m.Name, &m.Description, &m.SourceSite, &m.SourceURL, &m.SourceNote, &m.UpdatedAt, &m.VersionCount, &m.FileCount); err != nil {
			return nil, 0, fmt.Errorf("db: scan model: %w", err)
		}
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("db: list models: %w", err)
	}

	var total int
	countArgs := []any{}
	if tag != "" {
		countArgs = append(countArgs, tag)
	}
	if err := pool.QueryRow(ctx, countQuery, countArgs...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("db: count models: %w", err)
	}
	return models, total, nil
}

// GetModel returns the model with the given id. A missing id yields a
// wrapped pgx.ErrNoRows.
func GetModel(ctx context.Context, pool *pgxpool.Pool, id int64) (Model, error) {
	var m Model
	err := pool.QueryRow(ctx, modelSelect+` WHERE m.id = $1`, id).Scan(
		&m.ID, &m.Name, &m.Description, &m.SourceSite, &m.SourceURL, &m.SourceNote, &m.UpdatedAt, &m.VersionCount, &m.FileCount)
	if err != nil {
		return Model{}, fmt.Errorf("db: get model %d: %w", id, err)
	}
	return m, nil
}

// LookupModelByName returns the id of the model named name. model.name
// is not unique, so when several models share a name the oldest one
// (smallest id) wins — deterministically, which is what issue 42's
// slice automation needs. A missing name yields a wrapped
// pgx.ErrNoRows.
func LookupModelByName(ctx context.Context, pool *pgxpool.Pool, name string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `SELECT id FROM model WHERE name = $1 ORDER BY id ASC LIMIT 1`, name).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("db: look up model %q: %w", name, err)
	}
	return id, nil
}

// ListVersions returns the versions of model modelID, newest first
// (version_no DESC — the UNIQUE (model_id, version_no) index serves the
// sort, ARCHITECTURE §4), each with its preview blob hash (issue 68) —
// nil where the version has no preview. A model without versions yields
// no rows and no error.
func ListVersions(ctx context.Context, pool *pgxpool.Pool, modelID int64) ([]ModelVersion, error) {
	rows, err := pool.Query(ctx,
		`SELECT id, model_id, version_no, label, notes, preview_sha256, created_at
		 FROM model_version WHERE model_id = $1 ORDER BY version_no DESC`,
		modelID)
	if err != nil {
		return nil, fmt.Errorf("db: list versions of model %d: %w", modelID, err)
	}
	defer rows.Close()

	var versions []ModelVersion
	for rows.Next() {
		var v ModelVersion
		if err := rows.Scan(&v.ID, &v.ModelID, &v.VersionNo, &v.Label, &v.Notes, &v.PreviewSHA256, &v.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan version: %w", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list versions of model %d: %w", modelID, err)
	}
	return versions, nil
}

// ListFiles returns the files of version versionID in id order (stable
// display order; the file_version_id_idx index serves the lookup).
func ListFiles(ctx context.Context, pool *pgxpool.Pool, versionID int64) ([]File, error) {
	rows, err := pool.Query(ctx,
		`SELECT id, version_id, blob_sha256, original_name, format, size, created_at
		 FROM file WHERE version_id = $1 ORDER BY id`,
		versionID)
	if err != nil {
		return nil, fmt.Errorf("db: list files of version %d: %w", versionID, err)
	}
	defer rows.Close()

	var files []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.VersionID, &f.BlobSHA256, &f.OriginalName, &f.Format, &f.Size, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan file: %w", err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list files of version %d: %w", versionID, err)
	}
	return files, nil
}

// ListGcodeFilesOfModel returns the G-code files of a model's versions
// (issue 016's choose-file dropdowns): the files joined through their
// version to the model, filtered to format 'gcode', ordered by version
// number then id — the order the dropdown shows. A model without G-code
// files (or without any versions) yields an empty list, not an error.
func ListGcodeFilesOfModel(ctx context.Context, pool *pgxpool.Pool, modelID int64) ([]File, error) {
	rows, err := pool.Query(ctx,
		`SELECT f.id, f.version_id, f.blob_sha256, f.original_name, f.format, f.size, f.created_at
		 FROM file f
		 JOIN model_version v ON v.id = f.version_id
		 WHERE v.model_id = $1 AND f.format = 'gcode'
		 ORDER BY v.version_no ASC, f.id ASC`,
		modelID)
	if err != nil {
		return nil, fmt.Errorf("db: list gcode files of model %d: %w", modelID, err)
	}
	defer rows.Close()

	var files []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.VersionID, &f.BlobSHA256, &f.OriginalName, &f.Format, &f.Size, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan file: %w", err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list gcode files of model %d: %w", modelID, err)
	}
	return files, nil
}

// GetFile returns the file with the given id — the download path needs its
// blob hash, original name, format, and size. A missing id yields a
// wrapped pgx.ErrNoRows.
func GetFile(ctx context.Context, pool *pgxpool.Pool, id int64) (File, error) {
	var f File
	err := pool.QueryRow(ctx,
		`SELECT id, version_id, blob_sha256, original_name, format, size, created_at
		 FROM file WHERE id = $1`, id).
		Scan(&f.ID, &f.VersionID, &f.BlobSHA256, &f.OriginalName, &f.Format, &f.Size, &f.CreatedAt)
	if err != nil {
		return File{}, fmt.Errorf("db: get file %d: %w", id, err)
	}
	return f, nil
}

// GetFileOfModel returns the file with the given id only when it belongs
// to modelID (file → version → model). It backs the model detail page's
// per-file forms (issue 014's profile edit), whose route encodes the
// relationship: a missing file, or a file that belongs to another model,
// yields a wrapped pgx.ErrNoRows — the caller's "not found" — rather than
// silently writing across models.
func GetFileOfModel(ctx context.Context, pool *pgxpool.Pool, modelID, fileID int64) (File, error) {
	var f File
	err := pool.QueryRow(ctx,
		`SELECT f.id, f.version_id, f.blob_sha256, f.original_name, f.format, f.size, f.created_at
		 FROM file f JOIN model_version v ON v.id = f.version_id
		 WHERE f.id = $1 AND v.model_id = $2`, fileID, modelID).
		Scan(&f.ID, &f.VersionID, &f.BlobSHA256, &f.OriginalName, &f.Format, &f.Size, &f.CreatedAt)
	if err != nil {
		return File{}, fmt.Errorf("db: get file %d of model %d: %w", fileID, modelID, err)
	}
	return f, nil
}

// GetVersionPreview returns version versionID's preview blob hash
// (issue 68). A version without a preview (NULL in the schema) yields
// (nil, nil) — a state the caller handles, not an error; a missing id
// yields a wrapped pgx.ErrNoRows.
func GetVersionPreview(ctx context.Context, pool *pgxpool.Pool, versionID int64) (*string, error) {
	var preview *string
	err := pool.QueryRow(ctx,
		`SELECT preview_sha256 FROM model_version WHERE id = $1`, versionID).
		Scan(&preview)
	if err != nil {
		return nil, fmt.Errorf("db: get version %d preview: %w", versionID, err)
	}
	return preview, nil
}

// ListLatestVersionPreviews returns, for each model in modelIDs, the id
// of that model's newest version that has a preview — the thumbnail
// source of the search page (issue 68), whose endpoint is keyed by
// version id. A newer version without a preview (e.g. a G-code
// re-upload) does not blank the thumbnail: the newest version with a
// preview wins. Models where no version has a preview are absent from
// the map. An empty id slice yields an empty map and no query.
func ListLatestVersionPreviews(ctx context.Context, pool *pgxpool.Pool, modelIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(modelIDs))
	if len(modelIDs) == 0 {
		return out, nil
	}
	rows, err := pool.Query(ctx,
		`SELECT DISTINCT ON (mv.model_id) mv.model_id, mv.id
		 FROM model_version mv
		 WHERE mv.model_id = ANY($1) AND mv.preview_sha256 IS NOT NULL
		 ORDER BY mv.model_id, mv.version_no DESC`,
		modelIDs)
	if err != nil {
		return nil, fmt.Errorf("db: list latest version previews: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var modelID, versionID int64
		if err := rows.Scan(&modelID, &versionID); err != nil {
			return nil, fmt.Errorf("db: scan latest preview: %w", err)
		}
		out[modelID] = versionID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list latest version previews: %w", err)
	}
	return out, nil
}
