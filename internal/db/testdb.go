//go:build integration

// This file provides the shared integration-test fixture (issue 007; later
// issues 008, 009, … reuse it): TestDB is a scratch database, fully
// migrated, with a companion blob store rooted in a temp directory, plus
// seed builders for models, versions, and files. It compiles only under
// the integration build tag — production builds never see it — and is run
// via `make test-integration`. When no server is reachable the test skips
// with a clear message instead of failing or passing silently
// (docs/GUIDELINES.md, "Testing").
package db

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// defaultTestDatabaseURL matches the local compose stack
// (docker-compose.yml); integrationURL below overrides it via
// DATABASE_URL.
const defaultTestDatabaseURL = "postgres://keeper:keeper@localhost:5432/keeper?sslmode=disable"

// TestDB is a fully migrated scratch database for one test, with a
// companion blob store. Cleanup is registered on the test: the pool is
// closed, the scratch database dropped, and the blob directory (t.TempDir)
// removed, so every test starts from a clean state and leaves nothing
// behind.
type TestDB struct {
	Pool    *pgxpool.Pool  // open pool on the scratch database
	Store   *storage.Store // blob store rooted in BlobDir
	BlobDir string         // the store's root; blobs live under BlobDir/blobs

	// DatabaseURL is the scratch database's connection string — what a
	// CLI-level test (keeper backup/restore, issue 018) points the
	// subcommands at.
	DatabaseURL string
}

// NewTestDB creates a fresh, uniquely named scratch database on the server
// behind rawURL, applies all migrations, opens a pool, and roots a blob store
// in a temp directory. rawURL is the connection string under test: DATABASE_URL
// when set, the compose stack URL otherwise (the same convention as the
// integration tests in this package). When no server is reachable the test
// skips with a clear message.
func NewTestDB(ctx context.Context, t *testing.T, rawURL string) *TestDB {
	t.Helper()

	if rawURL == "" {
		rawURL = os.Getenv("DATABASE_URL")
	}
	if rawURL == "" {
		rawURL = defaultTestDatabaseURL
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("testdb: parse connection string %q: %v", rawURL, err)
	}

	// Connect to the server's maintenance database to create the scratch
	// database.
	maintenance := *u
	maintenance.Path = "/postgres"
	conn, err := pgx.Connect(ctx, maintenance.String())
	if err != nil {
		t.Skipf("testdb: no reachable PostgreSQL at %q (%v); skipping — see docs/GUIDELINES.md (Testing)", rawURL, err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	name := fmt.Sprintf("keeper_testdb_%d", time.Now().UnixNano())
	quoted := pgx.Identifier{name}.Sanitize()

	if _, err := conn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("testdb: create test database %s: %v", name, err)
	}

	t.Cleanup(func() {
		// Cleanups run last-in-first-out and every test connection is
		// closed by then, so the drop cannot be blocked by an open
		// connection.
		if _, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted); err != nil {
			t.Errorf("testdb: drop test database %s: %v", name, err)
		}
	})

	testURL := *u
	testURL.Path = "/" + name

	if _, err := MigrateUp(ctx, testURL.String()); err != nil {
		t.Fatalf("testdb: migrate up: %v", err)
	}

	pool, err := Open(ctx, testURL.String())
	if err != nil {
		t.Fatalf("testdb: open pool: %v", err)
	}
	t.Cleanup(pool.Close)

	blobDir := t.TempDir()
	store, err := storage.New(blobDir)
	if err != nil {
		t.Fatalf("testdb: new blob store: %v", err)
	}

	return &TestDB{
		Pool:        pool,
		Store:       store,
		BlobDir:     blobDir,
		DatabaseURL: testURL.String(),
	}
}

// SeedModel inserts a model named name and returns its id. The test fails
// on any error.
func (d *TestDB) SeedModel(ctx context.Context, t *testing.T, name string) int64 {
	t.Helper()
	id, err := InsertModel(ctx, d.Pool, name)
	if err != nil {
		t.Fatalf("testdb: seed model %q: %v", name, err)
	}
	return id
}

// SeedVersion inserts version versionNo for model modelID and returns its
// id; an empty label leaves the version unlabeled (NULL). It mirrors
// InsertModelVersion with the optional label the detail pages display.
func (d *TestDB) SeedVersion(ctx context.Context, t *testing.T, modelID int64, versionNo int, label string) int64 {
	t.Helper()
	var labelArg any
	if label != "" {
		labelArg = label
	}
	var id int64
	err := d.Pool.QueryRow(ctx,
		`INSERT INTO model_version (model_id, version_no, label) VALUES ($1, $2, $3) RETURNING id`,
		modelID, versionNo, labelArg).Scan(&id)
	if err != nil {
		t.Fatalf("testdb: seed version %d of model %d: %v", versionNo, modelID, err)
	}
	return id
}

// SeedPreview stores content in the blob store, inserts the blob row,
// and sets it as versionID's preview (issue 68); it returns the blob's
// sha256. Content seeds once — blobs are content-addressed (ADR 0002),
// so the metadata insert is ON CONFLICT DO NOTHING. Empty content is
// rejected by the blob size CHECK — seed non-empty content.
func (d *TestDB) SeedPreview(ctx context.Context, t *testing.T, versionID int64, content string) string {
	t.Helper()

	sha, size, err := d.Store.Put(ctx, strings.NewReader(content))
	if err != nil {
		t.Fatalf("testdb: store preview blob: %v", err)
	}
	if _, err := d.Pool.Exec(ctx,
		`INSERT INTO blob (sha256, size) VALUES ($1, $2) ON CONFLICT (sha256) DO NOTHING`,
		sha, size); err != nil {
		t.Fatalf("testdb: insert preview blob %s: %v", sha, err)
	}
	if _, err := d.Pool.Exec(ctx,
		`UPDATE model_version SET preview_sha256 = $1 WHERE id = $2`,
		sha, versionID); err != nil {
		t.Fatalf("testdb: set version %d preview: %v", versionID, err)
	}
	return sha
}

// SeedFile stores content in the blob store, inserts the blob and file
// rows for versionID, and returns the file's id and the blob's sha256.
// Identical content seeds once: blobs are content-addressed (ADR 0002),
// so the blob metadata insert is ON CONFLICT DO NOTHING — the existing
// row already carries the same size. Empty content is rejected by the
// blob size CHECK — seed non-empty content.
func (d *TestDB) SeedFile(ctx context.Context, t *testing.T, versionID int64, originalName, format, content string) (int64, string) {
	t.Helper()

	sha, size, err := d.Store.Put(ctx, strings.NewReader(content))
	if err != nil {
		t.Fatalf("testdb: store blob: %v", err)
	}
	if _, err := d.Pool.Exec(ctx,
		`INSERT INTO blob (sha256, size) VALUES ($1, $2) ON CONFLICT (sha256) DO NOTHING`,
		sha, size); err != nil {
		t.Fatalf("testdb: insert blob %s: %v", sha, err)
	}
	if err := InsertFile(ctx, d.Pool, versionID, sha, originalName, format, size); err != nil {
		t.Fatalf("testdb: insert file %q: %v", originalName, err)
	}

	// InsertFile does not return the id; look it up (version+sha is unique
	// in practice — one file row per seeded version in tests).
	var id int64
	err = d.Pool.QueryRow(ctx,
		`SELECT id FROM file WHERE version_id = $1 AND blob_sha256 = $2`,
		versionID, sha).Scan(&id)
	if err != nil {
		t.Fatalf("testdb: look up seeded file %q: %v", originalName, err)
	}
	return id, sha
}
