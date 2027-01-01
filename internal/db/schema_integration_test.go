//go:build integration

// This file holds the core-schema integration tests (issue 003): they
// run against a real PostgreSQL — the scratch-database helpers from
// integration_test.go — and prove the 0002 migration's tables, seeds,
// and constraints, including the constraint violations the schema must
// reject. Run them with `make test-integration`; when no server is
// reachable they skip with a clear message instead of failing or passing
// silently (docs/GUIDELINES.md, "Testing").
package db_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// SQLSTATE codes of the constraint violations the schema must produce.
const (
	sqlStateUniqueViolation = "23505" // unique_violation
	sqlStateForeignKey      = "23503" // foreign_key_violation
	sqlStateCheckViolation  = "23514" // check_violation
)

// TestCoreSchema exercises the 0002 migration end to end: the tables
// and seeded formats after up, an insert chain through the db query
// helpers, every constraint by attempting an insert that must fail,
// and a clean revert.
func TestCoreSchema(t *testing.T) {
	ctx := t.Context()
	url := createTestDatabase(ctx, t, integrationURL())
	wantVersion := latestVersion(t)

	version, err := db.MigrateUp(ctx, url)
	if err != nil {
		t.Fatalf("integration: migrate up: %v", err)
	}
	if version != uint(wantVersion) {
		t.Errorf("MigrateUp version = %d, want %d", version, wantVersion)
	}

	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("integration: open pool: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	t.Run("core tables exist and formats are seeded", func(t *testing.T) {
		for _, table := range []string{"blob", "file_format", "model", "model_version", "file"} {
			var exists bool
			err := pool.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM information_schema.tables
				 WHERE table_schema = 'public' AND table_name = $1)`,
				table).Scan(&exists)
			if err != nil {
				t.Fatalf("integration: check table %s: %v", table, err)
			}
			if !exists {
				t.Errorf("table %s missing after MigrateUp", table)
			}
		}

		names, err := db.ListFileFormats(ctx, pool)
		if err != nil {
			t.Fatalf("ListFileFormats: %v", err)
		}
		// The seeded set grows with migration 0009's 'image' format
		// (issue 70).
		want := []string{"3mf", "amf", "gcode", "image", "obj", "off", "ply", "step", "stl", "stp", "unknown"}
		if !slices.Equal(names, want) {
			t.Errorf("file formats = %v, want %v", names, want)
		}
	})

	t.Run("insert chain round-trips", func(t *testing.T) {
		sha := strings.Repeat("a", 64)
		if err := db.InsertBlob(ctx, pool, sha, 2048); err != nil {
			t.Fatalf("InsertBlob: %v", err)
		}
		modelID, err := db.InsertModel(ctx, pool, "Bracket")
		if err != nil {
			t.Fatalf("InsertModel: %v", err)
		}
		versionID, err := db.InsertModelVersion(ctx, pool, modelID, 1)
		if err != nil {
			t.Fatalf("InsertModelVersion: %v", err)
		}
		if err := db.InsertFile(ctx, pool, versionID, sha, "bracket_v1.stl", "stl", 2048); err != nil {
			t.Fatalf("InsertFile: %v", err)
		}

		// The chain landed: read the file back through its version and
		// model — the FK wiring is what ties them together.
		var name, format string
		var size int64
		err = pool.QueryRow(ctx,
			`SELECT f.original_name, f.format, f.size
			 FROM file f
			 JOIN model_version mv ON mv.id = f.version_id
			 JOIN model m ON m.id = mv.model_id
			 WHERE m.name = $1`,
			"Bracket").Scan(&name, &format, &size)
		if err != nil {
			t.Fatalf("read back the file chain: %v", err)
		}
		if name != "bracket_v1.stl" || format != "stl" || size != 2048 {
			t.Errorf("read back = (%q, %q, %d), want (bracket_v1.stl, stl, 2048)", name, format, size)
		}
	})

	t.Run("constraints are enforced", func(t *testing.T) {
		tests := []struct {
			name      string
			mustFail  func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error
			wantState string
		}{
			{
				// Deduplication falls out of the hash: the same sha
				// twice is a primary-key violation (ADR 0002).
				name: "duplicate blob sha",
				mustFail: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					sha := strings.Repeat("b", 64)
					if err := db.InsertBlob(ctx, pool, sha, 10); err != nil {
						t.Fatalf("seed: %v", err)
					}
					return db.InsertBlob(ctx, pool, sha, 20)
				},
				wantState: sqlStateUniqueViolation,
			},
			{
				name: "duplicate version_no for one model",
				mustFail: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					modelID, err := db.InsertModel(ctx, pool, "Bracket")
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					if _, err := db.InsertModelVersion(ctx, pool, modelID, 1); err != nil {
						t.Fatalf("seed: %v", err)
					}
					_, err = db.InsertModelVersion(ctx, pool, modelID, 1)
					return err
				},
				wantState: sqlStateUniqueViolation,
			},
			{
				name: "file pointing at a blob that does not exist",
				mustFail: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					modelID, err := db.InsertModel(ctx, pool, "Bracket")
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					versionID, err := db.InsertModelVersion(ctx, pool, modelID, 1)
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					return db.InsertFile(ctx, pool, versionID, strings.Repeat("c", 64), "ghost.stl", "stl", 1)
				},
				wantState: sqlStateForeignKey,
			},
			{
				name: "file with an unseeded format",
				mustFail: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					modelID, err := db.InsertModel(ctx, pool, "Bracket")
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					versionID, err := db.InsertModelVersion(ctx, pool, modelID, 1)
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					sha := strings.Repeat("d", 64)
					if err := db.InsertBlob(ctx, pool, sha, 1); err != nil {
						t.Fatalf("seed: %v", err)
					}
					return db.InsertFile(ctx, pool, versionID, sha, "mystery.xyz", "xyz", 1)
				},
				wantState: sqlStateForeignKey,
			},
			{
				name: "file pointing at a version that does not exist",
				mustFail: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					sha := strings.Repeat("e", 64)
					if err := db.InsertBlob(ctx, pool, sha, 1); err != nil {
						t.Fatalf("seed: %v", err)
					}
					return db.InsertFile(ctx, pool, 999999, sha, "ghost.stl", "stl", 1)
				},
				wantState: sqlStateForeignKey,
			},
			{
				name: "blob with zero size",
				mustFail: func(_ *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					return db.InsertBlob(ctx, pool, strings.Repeat("f", 64), 0)
				},
				wantState: sqlStateCheckViolation,
			},
			{
				name: "blob with negative size",
				mustFail: func(_ *testing.T, ctx context.Context, pool *pgxpool.Pool) error {
					return db.InsertBlob(ctx, pool, strings.Repeat("1", 64), -1)
				},
				wantState: sqlStateCheckViolation,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := tt.mustFail(t, ctx, pool)
				if err == nil {
					t.Fatal("insert succeeded, want a constraint violation")
				}
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) {
					t.Fatalf("error %v is not a *pgconn.PgError — the violation is not a constraint one", err)
				}
				if pgErr.Code != tt.wantState {
					t.Errorf("SQLSTATE %s (%s), want %s", pgErr.Code, pgErr.Message, tt.wantState)
				}
			})
		}
	})

	t.Run("down reverts the core schema", func(t *testing.T) {
		version, err := db.MigrateDown(ctx, url, migrationCount(t))
		if err != nil {
			t.Fatalf("integration: migrate down: %v", err)
		}
		if version != 0 {
			t.Errorf("version after full down = %d, want 0", version)
		}
		for _, table := range []string{"blob", "file_format", "model", "model_version", "file"} {
			var exists bool
			err := pool.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM information_schema.tables
				 WHERE table_schema = 'public' AND table_name = $1)`,
				table).Scan(&exists)
			if err != nil {
				t.Fatalf("integration: check table %s: %v", table, err)
			}
			if exists {
				t.Errorf("table %s still present after MigrateDown", table)
			}
		}
	})
}
