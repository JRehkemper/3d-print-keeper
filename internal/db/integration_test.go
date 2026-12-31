//go:build integration

// This file holds the migration integration tests (issue 002): they run
// against a real PostgreSQL, creating a scratch database per run and
// dropping it afterwards. Run them with `make test-integration`; when no
// server is reachable they skip with a clear message instead of failing or
// passing silently (docs/GUIDELINES.md, "Testing").
package db_test

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/migrations"
)

// defaultIntegrationURL matches the local compose stack (docker-compose.yml).
const defaultIntegrationURL = "postgres://keeper:keeper@localhost:5432/keeper?sslmode=disable"

// baselineTable is the table created by the 0001 baseline migration; its
// presence proves the migration actually ran.
const baselineTable = "_migrations_meta"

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
// dropped when the test finishes, so the migration tests always start from
// a clean state and leave nothing behind. When no server is reachable the
// test skips with a clear message instead of failing (GUIDELINES: Testing).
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

	name := fmt.Sprintf("keeper_migration_test_%d", time.Now().UnixNano())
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

// latestVersion returns the version a fully migrated database reports:
// the highest version number in the embedded migration directory. It is
// derived here — not counted from the files — so the migration tests stay
// correct as migrations are appended (issue 002, then 003, …) *and* when
// a version number is deliberately unused (0004 is reserved for the tags
// migration, issue 009 / PR #49: two migrations sharing a version number
// abort golang-migrate, gaps do not).
func latestVersion(t *testing.T) int {
	t.Helper()

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("integration: read embedded migrations: %v", err)
	}

	max := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		// File names are NNNN_name.up.sql; the prefix is the version.
		v, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			t.Fatalf("integration: parse version from %q: %v", e.Name(), err)
		}
		if v > max {
			max = v
		}
	}
	if max == 0 {
		t.Fatal("integration: no migrations in the embedded source")
	}
	return max
}

// migrationCount returns the number of *.up.sql files in the embedded
// source — the step count MigrateDown reverts in one call (golang-migrate
// counts migrations, not version numbers; with the reserved 0004 gap the
// two differ). Deriving it here keeps the migration tests correct as
// migrations are appended (issue 002, then 003, …).
func migrationCount(t *testing.T) int {
	t.Helper()

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("integration: read embedded migrations: %v", err)
	}

	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".up.sql") {
			n++
		}
	}
	if n == 0 {
		t.Fatal("integration: no migrations in the embedded source")
	}
	return n
}

// TestMigrationLifecycle exercises the full migration cycle against a
// clean database: the version of a fresh database, up, idempotent up,
// down, and up again (issue 002, ADR 0008). The versions are derived
// from the embedded migrations, so the test stays correct as migrations
// are appended.
func TestMigrationLifecycle(t *testing.T) {
	ctx := t.Context()
	url := createTestDatabase(ctx, t, integrationURL())
	wantVersion := latestVersion(t)

	// tableExists reports whether the baseline table exists in the
	// database under test.
	tableExists := func() bool {
		t.Helper()
		pool, err := db.Open(ctx, url)
		if err != nil {
			t.Fatalf("integration: open pool: %v", err)
		}
		defer pool.Close()
		var exists bool
		err = pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables
			 WHERE table_schema = 'public' AND table_name = $1)`,
			baselineTable).Scan(&exists)
		if err != nil {
			t.Fatalf("integration: check baseline table: %v", err)
		}
		return exists
	}

	t.Run("fresh database reports version 0", func(t *testing.T) {
		version, dirty, err := db.Version(ctx, url)
		if err != nil {
			t.Fatalf("Version on fresh database: %v", err)
		}
		if version != 0 || dirty {
			t.Errorf("Version = (%d, %t), want (0, false)", version, dirty)
		}
		if tableExists() {
			t.Error("fresh database already has the baseline table")
		}
	})

	t.Run("up applies all migrations", func(t *testing.T) {
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			t.Fatalf("MigrateUp: %v", err)
		}
		if version != uint(wantVersion) {
			t.Errorf("MigrateUp version = %d, want %d", version, wantVersion)
		}
		if !tableExists() {
			t.Error("baseline table missing after MigrateUp")
		}
	})

	t.Run("up is idempotent", func(t *testing.T) {
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			t.Fatalf("second MigrateUp: %v", err)
		}
		if version != uint(wantVersion) {
			t.Errorf("second MigrateUp version = %d, want %d", version, wantVersion)
		}
	})

	t.Run("down reverts all migrations", func(t *testing.T) {
		version, err := db.MigrateDown(ctx, url, migrationCount(t))
		if err != nil {
			t.Fatalf("MigrateDown: %v", err)
		}
		if version != 0 {
			t.Errorf("MigrateDown version = %d, want 0", version)
		}
		if tableExists() {
			t.Error("baseline table still present after MigrateDown")
		}
	})

	t.Run("up after down re-applies all migrations", func(t *testing.T) {
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			t.Fatalf("MigrateUp after down: %v", err)
		}
		if version != uint(wantVersion) {
			t.Errorf("version = %d, want %d", version, wantVersion)
		}
		if !tableExists() {
			t.Error("baseline table missing after re-applying")
		}
	})
}
