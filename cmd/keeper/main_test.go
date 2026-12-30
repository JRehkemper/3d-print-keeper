package main

import (
	"strings"
	"testing"
)

func TestRunSubcommandDispatch(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string // substring expected in the error message
	}{
		{
			name:    "no subcommand",
			args:    nil,
			wantErr: "missing subcommand",
		},
		{
			name:    "migrate is a stub",
			args:    []string{"migrate"},
			wantErr: "keeper migrate: not implemented yet",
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
