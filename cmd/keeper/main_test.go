package main

import (
	"strings"
	"testing"
)

// TestRunSubcommandDispatch checks the subcommand router, including the
// error paths of the migrate subcommand (issue 002: bad/missing
// DATABASE_URL, unknown direction, invalid step count). None of these
// cases needs a running database: every one of them fails before a
// connection is attempted.
func TestRunSubcommandDispatch(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string // applied on top of a cleared DATABASE_URL
		wantErr string            // substring expected in the error message
	}{
		{
			name:    "no subcommand",
			args:    nil,
			wantErr: "missing subcommand",
		},
		{
			name:    "migrate without direction",
			args:    []string{"migrate"},
			wantErr: "missing direction",
		},
		{
			name:    "migrate unknown direction",
			args:    []string{"migrate", "sideways"},
			wantErr: `unknown direction "sideways"`,
		},
		{
			name:    "migrate without DATABASE_URL",
			args:    []string{"migrate", "up"},
			wantErr: "DATABASE_URL is required",
		},
		{
			name:    "migrate with bad DATABASE_URL",
			args:    []string{"migrate", "up"},
			env:     map[string]string{"DATABASE_URL": "not-a-url"},
			wantErr: "db: connect for migrations",
		},
		{
			name:    "migrate down with non-positive step count",
			args:    []string{"migrate", "down", "0"},
			wantErr: "step count must be positive",
		},
		{
			name:    "migrate down with non-numeric step count",
			args:    []string{"migrate", "down", "abc"},
			wantErr: "invalid step count",
		},
		{
			name:    "migrate up with extra argument",
			args:    []string{"migrate", "up", "extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "import is a stub",
			args:    []string{"import"},
			wantErr: "keeper import: not implemented yet",
		},
		{
			name:    "backup is a stub",
			args:    []string{"backup"},
			wantErr: "keeper backup: not implemented yet",
		},
		{
			name:    "unknown subcommand",
			args:    []string{"bogus"},
			wantErr: `unknown subcommand "bogus"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Start from a clean slate so a DATABASE_URL exported in the
			// developer's shell cannot change the outcome.
			t.Setenv("DATABASE_URL", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			err := run(t.Context(), tt.args)
			if err == nil {
				t.Fatalf("run(%v) error = nil, want error containing %q", tt.args, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("run(%v) error = %q, want it to contain %q", tt.args, err.Error(), tt.wantErr)
			}
		})
	}
}
