package db_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// badURL is a syntactically invalid PostgreSQL connection string. Every db
// entry point must reject it with a clear wrapped error before attempting
// to connect, so these tests need no running database.
const badURL = "not-a-url"

// TestDBEntryPointsRejectBadURL checks that Open, MigrateUp, MigrateDown,
// and Version all fail with a wrapped db error on a malformed connection
// string — the error paths behind "bad DATABASE_URL ⇒ clear wrapped error"
// (issue 002, acceptance criteria).
func TestDBEntryPointsRejectBadURL(t *testing.T) {
	tests := []struct {
		name string
		run  func(ctx context.Context, url string) error
	}{
		{
			name: "Open",
			run: func(ctx context.Context, url string) error {
				_, err := db.Open(ctx, url)
				return err
			},
		},
		{
			name: "MigrateUp",
			run: func(ctx context.Context, url string) error {
				_, err := db.MigrateUp(ctx, url)
				return err
			},
		},
		{
			name: "MigrateDown",
			run: func(ctx context.Context, url string) error {
				_, err := db.MigrateDown(ctx, url, 1)
				return err
			},
		},
		{
			name: "Version",
			run: func(ctx context.Context, url string) error {
				_, _, err := db.Version(ctx, url)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run(t.Context(), badURL)
			if err == nil {
				t.Fatalf("%s(%q) error = nil, want error", tt.name, badURL)
			}
			if !strings.Contains(err.Error(), "db:") {
				t.Errorf("%s(%q) error = %q, want a wrapped db error", tt.name, badURL, err)
			}
		})
	}
}

// TestMigrateDownRejectsNonPositiveSteps checks that MigrateDown validates
// its step count before touching the network.
func TestMigrateDownRejectsNonPositiveSteps(t *testing.T) {
	for _, steps := range []int{0, -1, -7} {
		t.Run(fmt.Sprintf("steps=%d", steps), func(t *testing.T) {
			_, err := db.MigrateDown(t.Context(), badURL, steps)
			if err == nil {
				t.Fatalf("MigrateDown(steps=%d) error = nil, want error", steps)
			}
			if !strings.Contains(err.Error(), "step count must be positive") {
				t.Errorf("MigrateDown(steps=%d) error = %q, want it to mention the step count", steps, err)
			}
		})
	}
}
