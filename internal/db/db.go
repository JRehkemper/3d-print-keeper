// Package db opens the PostgreSQL connection pool and applies the embedded
// schema migrations (ADR 0008): keeper serve migrates on every startup, and
// the keeper migrate subcommand offers manual up/down/status operations.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	migrateiofs "github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/migrations"

	// The pgx/v5 stdlib package registers the "pgx/v5" database/sql driver
	// that the migration connection below is opened with.
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Open returns a pgx connection pool for url (a PostgreSQL connection
// string), verified with a ping. The caller must call pool.Close when done
// with it.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: connect to database: %w", err)
	}
	return pool, nil
}

// MigrateUp applies all pending migrations to the database at url and
// returns the version it reached. It is idempotent (ADR 0008): when the
// database is already up to date it applies nothing and returns the current
// version. A dirty database (a failed migration) is refused.
func MigrateUp(ctx context.Context, url string) (uint, error) {
	m, err := newMigrate(ctx, url)
	if err != nil {
		return 0, err
	}
	defer closeMigrations(m)

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return 0, fmt.Errorf("db: apply migrations: %w", err)
	}

	version, _, err := m.Version()
	if err != nil {
		return 0, fmt.Errorf("db: read schema version: %w", err)
	}
	return version, nil
}

// MigrateDown reverts the last steps migrations from the database at url
// and returns the version it reached. Reverting more steps than there are
// applied migrations, or reverting an unmigrated database, is an error.
func MigrateDown(ctx context.Context, url string, steps int) (uint, error) {
	if steps <= 0 {
		return 0, fmt.Errorf("db: revert migrations: step count must be positive, got %d", steps)
	}

	m, err := newMigrate(ctx, url)
	if err != nil {
		return 0, err
	}
	defer closeMigrations(m)

	if err := m.Steps(-steps); err != nil {
		var short migrate.ErrShortLimit
		if errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("db: revert %d migration(s): nothing to revert, the database is not migrated", steps)
		}
		if errors.As(err, &short) {
			return 0, fmt.Errorf("db: revert %d migration(s): only %d were available (the database ran out of migrations)", steps, steps-int(short.Short))
		}
		return 0, fmt.Errorf("db: revert %d migration(s): %w", steps, err)
	}

	version, _, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, nil // fully reverted: the driver empties the version table
	}
	if err != nil {
		return 0, fmt.Errorf("db: read schema version: %w", err)
	}
	return version, nil
}

// Version reports the current schema migration version and whether it is
// dirty (the last migration failed midway). A database that has never been
// migrated reports version 0 and a clean state.
func Version(ctx context.Context, url string) (uint, bool, error) {
	m, err := newMigrate(ctx, url)
	if err != nil {
		return 0, false, err
	}
	defer closeMigrations(m)

	version, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, false, nil // never migrated yet
	}
	if err != nil {
		return 0, false, fmt.Errorf("db: read schema version: %w", err)
	}
	return version, dirty, nil
}

// newMigrate builds a golang-migrate instance for url: the embedded
// migration files (migrations.FS) are the source, and a pgx/v5 connection
// is the database. The caller must release the instance with
// closeMigrations; on every failure path below the connection is closed
// here.
func newMigrate(ctx context.Context, url string) (*migrate.Migrate, error) {
	sqlDB, err := sql.Open("pgx/v5", url)
	if err != nil {
		return nil, fmt.Errorf("db: open migration connection: %w", err)
	}

	cleanup := func() { _ = sqlDB.Close() }

	if err := sqlDB.PingContext(ctx); err != nil {
		cleanup()
		return nil, fmt.Errorf("db: connect for migrations: %w", err)
	}

	src, err := migrateiofs.New(migrations.FS, ".")
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("db: embedded migration source: %w", err)
	}

	drv, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("db: migration database driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "pgx5", drv)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("db: migration instance: %w", err)
	}
	return m, nil
}

// closeMigrations releases a golang-migrate instance and its connections.
// Close errors are logged rather than returned: the operation that produced
// the instance has already succeeded or failed on its own.
func closeMigrations(m *migrate.Migrate) {
	if srcErr, dbErr := m.Close(); srcErr != nil || dbErr != nil {
		slog.Warn("db: closing migration tooling", "source_error", srcErr, "database_error", dbErr)
	}
}
