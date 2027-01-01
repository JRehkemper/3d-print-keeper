package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunSubcommandDispatch checks the subcommand router, including the
// error paths of the migrate subcommand (issue 002: bad/missing
// DATABASE_URL, unknown direction, invalid step count), the argument
// handling of import (issue 005), the argument/flag handling of backup
// and restore (issue 018 — including the gate that refuses a restore
// without --confirm), and the argument handling of the client
// (issue 40) and the healthcheck's guard rails (issue 51). None of these 
// cases needs a running database or starts a server: every one of them
// fails before either is touched.

func TestRunSubcommandDispatch(t *testing.T) {
	// A real sample file for the import cases that get past argument
	// parsing; none of them reaches the database.
	dir := t.TempDir()
	sample := filepath.Join(dir, "sample.stl")
	if err := os.WriteFile(sample, []byte("solid"), 0o644); err != nil {
		t.Fatalf("write sample file: %v", err)
	}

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
			name:    "import without path",
			args:    []string{"import", "--new", "Bracket"},
			wantErr: "missing file path",
		},
		{
			name:    "import without a target",
			args:    []string{"import", sample},
			wantErr: "one target is required",
		},
		{
			name:    "import with both targets",
			args:    []string{"import", sample, "--model", "1", "--new", "Bracket"},
			wantErr: "mutually exclusive",
		},
		{
			name:    "import unknown flag",
			args:    []string{"import", sample, "--wat", "x"},
			wantErr: `unknown flag "--wat"`,
		},
		{
			name:    "import --model without value",
			args:    []string{"import", sample, "--model"},
			wantErr: "--model needs a model id",
		},
		{
			name:    "import --model non-numeric id",
			args:    []string{"import", sample, "--model", "abc"},
			wantErr: "invalid id",
		},
		{
			name:    "import --model zero id",
			args:    []string{"import", sample, "--model", "0"},
			wantErr: "must be positive",
		},
		{
			name:    "import --new empty name",
			args:    []string{"import", sample, "--new", "  "},
			wantErr: "must not be empty",
		},
		{
			name:    "import two file paths",
			args:    []string{"import", sample, "extra.stl", "--new", "X"},
			wantErr: "exactly one file path",
		},
		{
			name:    "import missing file",
			args:    []string{"import", filepath.Join(dir, "no-such.stl"), "--new", "Bracket"},
			wantErr: "no such file or directory",
		},
		{
			name:    "import without DATABASE_URL",
			args:    []string{"import", sample, "--new", "Bracket"},
			wantErr: "DATABASE_URL is required",
		},
		{
			name:    "import with bad DATABASE_URL",
			args:    []string{"import", sample, "--new", "Bracket"},
			env:     map[string]string{"DATABASE_URL": "not-a-url", "DATA_DIR": "/data"},
			wantErr: "db: connect for migrations",
		},
		{
			name:    "backup without DATABASE_URL",
			args:    []string{"backup"},
			wantErr: "DATABASE_URL is required",
		},
		{
			name:    "backup unknown flag",
			args:    []string{"backup", "--wat"},
			wantErr: `unknown flag "--wat"`,
		},
		{
			name:    "backup positional argument",
			args:    []string{"backup", "extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "backup --out without value",
			args:    []string{"backup", "--out"},
			wantErr: "--out needs a directory",
		},
		{
			name:    "backup --out twice",
			args:    []string{"backup", "--out", dir, "--out", dir},
			wantErr: "--out given more than once",
		},
		{
			// The no-destructive-default gate (issue 018): a restore
			// with --from but no --confirm refuses.
			name:    "restore without --confirm",
			args:    []string{"restore", "--from", dir},
			wantErr: "--confirm is required",
		},
		{
			name:    "restore with no arguments",
			args:    []string{"restore"},
			wantErr: "missing --from",
		},
		{
			name:    "restore without --from",
			args:    []string{"restore", "--confirm"},
			wantErr: "missing --from",
		},
		{
			name:    "restore --from without value",
			args:    []string{"restore", "--from"},
			wantErr: "--from needs a directory",
		},
		{
			name:    "restore --from twice",
			args:    []string{"restore", "--from", dir, "--from", dir, "--confirm"},
			wantErr: "--from given more than once",
		},
		{
			name:    "restore unexpected argument",
			args:    []string{"restore", "--from", dir, "--confirm", "extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "restore unknown flag",
			args:    []string{"restore", "--from", dir, "--confirm", "--wat"},
			wantErr: `unknown flag "--wat"`,
		},
		{
			name:    "client with invalid port",
			args:    []string{"client", "--port", "0"},
			wantErr: "port must be between 1 and 65535",
		},
		{
			name:    "client --port without value",
			args:    []string{"client", "--port"},
			wantErr: "--port needs a port number",
		},
		{
			name:    "client with unexpected argument",
			args:    []string{"client", "extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "healthcheck without LISTEN_ADDR",
			args:    []string{"healthcheck"},
			wantErr: "LISTEN_ADDR is required",
		},
		{
			name:    "healthcheck with positional argument",
			args:    []string{"healthcheck", "extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "unknown subcommand",
			args:    []string{"bogus"},
			wantErr: `unknown subcommand "bogus"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Start from a clean slate so a DATABASE_URL or LISTEN_ADDR
			// exported in the developer's shell cannot change the outcome.
			t.Setenv("DATABASE_URL", "")
			t.Setenv("KEEPER_CLIENT_PORT", "")
			t.Setenv("KEEPER_CLIENT_DIR", "")
			t.Setenv("LISTEN_ADDR", "")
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
