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
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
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

// TestMigrationLifecycle exercises the full migration cycle against a
// clean database: the version of a fresh database, up, idempotent up,
// down, and up again (issue 002, ADR 0008).
func TestMigrationLifecycle(t *testing.T) {
	ctx := t.Context()
	url := createTestDatabase(ctx, t, integrationURL())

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

	t.Run("up applies the baseline", func(t *testing.T) {
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			t.Fatalf("MigrateUp: %v", err)
		}
		if version != 1 {
			t.Errorf("MigrateUp version = %d, want 1", version)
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
		if version != 1 {
			t.Errorf("second MigrateUp version = %d, want 1", version)
		}
	})

	t.Run("down reverts the baseline", func(t *testing.T) {
		version, err := db.MigrateDown(ctx, url, 1)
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

	t.Run("up after down re-applies the baseline", func(t *testing.T) {
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			t.Fatalf("MigrateUp after down: %v", err)
		}
		if version != 1 {
			t.Errorf("version = %d, want 1", version)
		}
		if !tableExists() {
			t.Error("baseline table missing after re-applying")
		}
	})
}
