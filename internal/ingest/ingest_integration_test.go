//go:build integration

// This file holds the ingest pipeline integration tests (issue 005): they
// run against a real PostgreSQL — the scratch-database helpers mirror the
// ones in internal/db's integration tests — with a temp blob dir, and
// prove the acceptance criteria: new-model and existing-model imports,
// dedup on re-import, unknown extensions, the size cap, and the error
// paths (missing file, missing model, oversize file, no partial rows).
// Run them with `make test-integration`; when no server is reachable they
// skip with a clear message instead of failing or passing silently
// (docs/GUIDELINES.md, "Testing").
package ingest_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// defaultIntegrationURL matches the local compose stack (docker-compose.yml).
const defaultIntegrationURL = "postgres://keeper:keeper@localhost:5432/keeper?sslmode=disable"

// sqlStateCheckViolation is the SQLSTATE of a check_violation — the blob
// table's size > 0 constraint produces it for empty files.
const sqlStateCheckViolation = "23514"

// integrationURL returns the connection string under test: DATABASE_URL
// when it is set, the compose stack URL otherwise.
func integrationURL() string {
	if u := os.Getenv("DATABASE_URL"); u != "" {
		return u
	}
	return defaultIntegrationURL
}

// createTestDatabase creates a fresh, uniquely named database on the server
// behind url and returns a connection string for it. The database is
// dropped when the test finishes, so every case starts from a clean state
// and leaves nothing behind. When no server is reachable the test skips
// with a clear message (GUIDELINES: Testing).
func createTestDatabase(ctx context.Context, t *testing.T, rawURL string) string {
	t.Helper()

	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("integration: parse DATABASE_URL %q: %v", rawURL, err)
	}

	// Connect to the server's maintenance database to create the scratch
	// database.
	maintenance := *u
	maintenance.Path = "/postgres"
	conn, err := pgx.Connect(ctx, maintenance.String())
	if err != nil {
		t.Skipf("integration: no reachable PostgreSQL at %q (%v); skipping — see docs/GUIDELINES.md (Testing)", rawURL, err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	name := fmt.Sprintf("keeper_ingest_test_%d", time.Now().UnixNano())
	quoted := pgx.Identifier{name}.Sanitize()

	if _, err := conn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("integration: create test database %s: %v", name, err)
	}

	t.Cleanup(func() {
		// Cleanups run last-in-first-out and every test connection is
		// closed by then, so the drop cannot be blocked by an open
		// connection.
		if _, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted); err != nil {
			t.Errorf("integration: drop test database %s: %v", name, err)
		}
	})

	testURL := *u
	testURL.Path = "/" + name
	return testURL.String()
}

// fixture returns the pipeline under test with everything it needs: a
// fresh migrated scratch database (open pool), a blob store rooted in a
// temp directory, and a pipeline capped at maxBytes. It also returns the
// blob root so tests can count stored objects.
func fixture(t *testing.T, maxBytes int64) (context.Context, *pgxpool.Pool, *storage.Store, string, *ingest.Pipeline) {
	t.Helper()
	ctx := t.Context()
	url := createTestDatabase(ctx, t, integrationURL())

	if _, err := db.MigrateUp(ctx, url); err != nil {
		t.Fatalf("integration: migrate up: %v", err)
	}

	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("integration: open pool: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	blobDir := t.TempDir()
	store, err := storage.New(blobDir)
	if err != nil {
		t.Fatalf("integration: new blob store: %v", err)
	}

	return ctx, pool, store, blobDir, ingest.New(pool, store, maxBytes)
}

// writeFile writes content to a new file named name and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("integration: write %s: %v", name, err)
	}
	return path
}

// countRows returns the number of rows in table (test-local literal names).
func countRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("integration: count %s: %v", table, err)
	}
	return int(n)
}

// countBlobFiles counts the objects physically stored under the blob root.
func countBlobFiles(t *testing.T, blobDir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(filepath.Join(blobDir, "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("integration: walk blob dir: %v", err)
	}
	return n
}

// importChain reads back what an import created: the model name, the file
// row's format and size, the version number, and the version label.
func importChain(ctx context.Context, t *testing.T, pool *pgxpool.Pool, fileID int64) (name, format string, size int64, versionNo int, label *string) {
	t.Helper()
	err := pool.QueryRow(ctx,
		`SELECT m.name, f.format, f.size, mv.version_no, mv.label
		 FROM file f
		 JOIN model_version mv ON mv.id = f.version_id
		 JOIN model m ON m.id = mv.model_id
		 WHERE f.id = $1`,
		fileID).Scan(&name, &format, &size, &versionNo, &label)
	if err != nil {
		t.Fatalf("integration: read import chain for file %d: %v", fileID, err)
	}
	return name, format, size, versionNo, label
}

// TestPipelineImport covers the happy paths of the import contract: new
// model, existing model (with label), dedup on re-import, and unknown
// extensions (issue 005 acceptance criteria).
func TestPipelineImport(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "new model creates model, version 1, and file",
			run: func(t *testing.T) {
				ctx, pool, store, _, p := fixture(t, 1<<20)
				content := "solid cube bytes"
				path := writeFile(t, "bracket.stl", content)

				res, err := p.Import(ctx, path, ingest.Target{NewName: "Bracket"})
				if err != nil {
					t.Fatalf("Import: %v", err)
				}
				if res.ModelID == 0 || res.VersionID == 0 || res.FileID == 0 {
					t.Errorf("Import result ids = %+v, want all non-zero", res)
				}
				if res.Format != "stl" || res.Size != int64(len(content)) {
					t.Errorf("Import format/size = (%q, %d), want (stl, %d)", res.Format, res.Size, len(content))
				}

				name, format, size, versionNo, label := importChain(ctx, t, pool, res.FileID)
				if name != "Bracket" || format != "stl" || size != int64(len(content)) || versionNo != 1 || label != nil {
					t.Errorf("import chain = (%q, %q, %d, %d, %v), want (Bracket, stl, %d, 1, nil)",
						name, format, size, versionNo, label, len(content))
				}

				// The blob is stored and its bytes round-trip.
				if !store.Exists(ctx, res.SHA256) {
					t.Error("blob missing from the store after import")
				}
				rc, err := store.Open(ctx, res.SHA256)
				if err != nil {
					t.Fatalf("open blob: %v", err)
				}
				defer func() { _ = rc.Close() }()
				got, err := io.ReadAll(rc)
				if err != nil {
					t.Fatalf("read blob: %v", err)
				}
				if string(got) != content {
					t.Errorf("stored blob = %q, want %q", got, content)
				}
			},
		},
		{
			name: "existing model gets the next version, with label",
			run: func(t *testing.T) {
				ctx, pool, _, _, p := fixture(t, 1<<20)

				modelID, err := db.InsertModel(ctx, pool, "Bracket")
				if err != nil {
					t.Fatalf("seed model: %v", err)
				}
				if _, err := db.InsertModelVersion(ctx, pool, modelID, 1); err != nil {
					t.Fatalf("seed version 1: %v", err)
				}
				path := writeFile(t, "bracket_v2.stl", "fixed overhang bytes")

				res, err := p.Import(ctx, path, ingest.Target{ModelID: modelID, Label: "v2 — fixed overhang"})
				if err != nil {
					t.Fatalf("Import: %v", err)
				}
				if res.ModelID != modelID {
					t.Errorf("Import model = %d, want seeded %d", res.ModelID, modelID)
				}

				name, _, _, versionNo, label := importChain(ctx, t, pool, res.FileID)
				if name != "Bracket" || versionNo != 2 {
					t.Errorf("import chain = (%q, version %d), want (Bracket, version 2)", name, versionNo)
				}
				if label == nil || *label != "v2 — fixed overhang" {
					t.Errorf("version label = %v, want %q", label, "v2 — fixed overhang")
				}
			},
		},
		{
			name: "description and notes are stored",
			run: func(t *testing.T) {
				ctx, pool, _, _, p := fixture(t, 1<<20)
				path := writeFile(t, "bracket.stl", "solid cube bytes")

				res, err := p.Import(ctx, path, ingest.Target{
					NewName:     "Bracket",
					Description: "A printed bracket for the shelf.",
					Label:       "v1 — first pass",
					Notes:       "Printed with a 0.2 mm layer height.",
				})
				if err != nil {
					t.Fatalf("Import: %v", err)
				}

				var desc, label, notes *string
				if err := pool.QueryRow(ctx,
					`SELECT m.description, mv.label, mv.notes
					 FROM file f
					 JOIN model_version mv ON mv.id = f.version_id
					 JOIN model m ON m.id = mv.model_id
					 WHERE f.id = $1`,
					res.FileID).Scan(&desc, &label, &notes); err != nil {
					t.Fatalf("read description/label/notes: %v", err)
				}
				if desc == nil || *desc != "A printed bracket for the shelf." {
					t.Errorf("model description = %v, want %q", desc, "A printed bracket for the shelf.")
				}
				if label == nil || *label != "v1 — first pass" {
					t.Errorf("version label = %v, want %q", label, "v1 — first pass")
				}
				if notes == nil || *notes != "Printed with a 0.2 mm layer height." {
					t.Errorf("version notes = %v, want %q", notes, "Printed with a 0.2 mm layer height.")
				}

				// An import into the existing model carries its notes too.
				path2 := writeFile(t, "bracket_v2.stl", "fixed overhang bytes")
				res2, err := p.Import(ctx, path2, ingest.Target{ModelID: res.ModelID, Notes: "Sliced at 50 mm/s."})
				if err != nil {
					t.Fatalf("second Import: %v", err)
				}
				var notes2 *string
				if err := pool.QueryRow(ctx,
					`SELECT mv.notes FROM file f
					 JOIN model_version mv ON mv.id = f.version_id
					 WHERE f.id = $1`,
					res2.FileID).Scan(&notes2); err != nil {
					t.Fatalf("read second version notes: %v", err)
				}
				if notes2 == nil || *notes2 != "Sliced at 50 mm/s." {
					t.Errorf("second version notes = %v, want %q", notes2, "Sliced at 50 mm/s.")
				}
			},
		},
		{
			name: "same bytes twice: one blob, two file rows in two versions",
			run: func(t *testing.T) {
				ctx, pool, _, blobDir, p := fixture(t, 1<<20)
				content := "identical bytes"
				pathA := writeFile(t, "one.stl", content)
				pathB := writeFile(t, "two.stl", content)

				first, err := p.Import(ctx, pathA, ingest.Target{NewName: "Bracket"})
				if err != nil {
					t.Fatalf("first Import: %v", err)
				}
				second, err := p.Import(ctx, pathB, ingest.Target{ModelID: first.ModelID})
				if err != nil {
					t.Fatalf("second Import: %v", err)
				}

				// Dedup: one blob row, one physical object, same hash.
				if first.SHA256 != second.SHA256 {
					t.Errorf("hashes differ: %s vs %s", first.SHA256, second.SHA256)
				}
				if got := countRows(ctx, t, pool, "blob"); got != 1 {
					t.Errorf("blob rows = %d, want 1 (dedup)", got)
				}
				if got := countBlobFiles(t, blobDir); got != 1 {
					t.Errorf("stored blob files = %d, want 1 (dedup)", got)
				}
				// Two file rows, versions 1 and 2.
				if got := countRows(ctx, t, pool, "file"); got != 2 {
					t.Fatalf("file rows = %d, want 2", got)
				}
				_, _, _, versionNo1, _ := importChain(ctx, t, pool, first.FileID)
				_, _, _, versionNo2, _ := importChain(ctx, t, pool, second.FileID)
				if versionNo1 != 1 || versionNo2 != 2 {
					t.Errorf("version numbers = (%d, %d), want (1, 2)", versionNo1, versionNo2)
				}
			},
		},
		{
			name: "unknown extension still stores",
			run: func(t *testing.T) {
				ctx, pool, _, _, p := fixture(t, 1<<20)
				path := writeFile(t, "mystery.xyz", "not a known format")

				res, err := p.Import(ctx, path, ingest.Target{NewName: "Mystery"})
				if err != nil {
					t.Fatalf("Import: %v", err)
				}
				if res.Format != "unknown" {
					t.Errorf("Import format = %q, want unknown", res.Format)
				}
				_, format, _, _, _ := importChain(ctx, t, pool, res.FileID)
				if format != "unknown" {
					t.Errorf("stored format = %q, want unknown", format)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t)
		})
	}
}

// TestPipelineErrors covers the failure paths: every one must report a
// wrapped error and leave no partial rows (issue 005 acceptance
// criteria).
func TestPipelineErrors(t *testing.T) {
	tests := []struct {
		name     string
		maxBytes int64
		run      func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline)
	}{
		{
			name:     "missing file",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				_, err := p.Import(ctx, filepath.Join(t.TempDir(), "no-such-file.stl"), ingest.Target{NewName: "Bracket"})
				if err == nil {
					t.Fatal("Import of missing file succeeded, want error")
				}
				if !errors.Is(err, os.ErrNotExist) {
					t.Errorf("Import error = %v, want it to wrap os.ErrNotExist", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "directory as input",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				_, err := p.Import(ctx, t.TempDir(), ingest.Target{NewName: "Bracket"})
				if err == nil || !strings.Contains(err.Error(), "is a directory") {
					t.Errorf("Import of directory error = %v, want one naming the directory", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "oversize file",
			maxBytes: 16,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				path := writeFile(t, "big.stl", strings.Repeat("x", 100))
				_, err := p.Import(ctx, path, ingest.Target{NewName: "Bracket"})
				if err == nil || !strings.Contains(err.Error(), "exceeds the 16-byte cap") {
					t.Errorf("Import oversize error = %v, want one naming the cap", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "missing model",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				path := writeFile(t, "bracket.stl", "bytes")
				_, err := p.Import(ctx, path, ingest.Target{ModelID: 999999})
				if err == nil {
					t.Fatal("Import of missing model succeeded, want error")
				}
				if !errors.Is(err, errs.ErrModelNotFound) {
					t.Errorf("Import error = %v, want it to wrap errs.ErrModelNotFound", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "no target",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				path := writeFile(t, "bracket.stl", "bytes")
				_, err := p.Import(ctx, path, ingest.Target{})
				if !errors.Is(err, errs.ErrNoTarget) {
					t.Errorf("Import error = %v, want errs.ErrNoTarget", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "both targets",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				path := writeFile(t, "bracket.stl", "bytes")
				_, err := p.Import(ctx, path, ingest.Target{ModelID: 1, NewName: "Bracket"})
				if !errors.Is(err, errs.ErrBothTargets) {
					t.Errorf("Import error = %v, want errs.ErrBothTargets", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
		{
			name:     "empty file violates the blob size constraint",
			maxBytes: 1 << 20,
			run: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, p *ingest.Pipeline) {
				path := writeFile(t, "empty.stl", "")
				_, err := p.Import(ctx, path, ingest.Target{NewName: "Bracket"})
				if err == nil {
					t.Fatal("Import of empty file succeeded, want error")
				}
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != sqlStateCheckViolation {
					t.Errorf("Import error = %v, want a check_violation (blob size > 0)", err)
				}
				assertNoRows(t, ctx, pool)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, pool, _, _, p := fixture(t, tt.maxBytes)
			tt.run(t, ctx, pool, p)
		})
	}
}

// assertNoRows verifies a failed import left no partial rows behind.
func assertNoRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, table := range []string{"blob", "model", "model_version", "file"} {
		if got := countRows(ctx, t, pool, table); got != 0 {
			t.Errorf("table %s has %d rows after a failed import, want 0", table, got)
		}
	}
}
