package main

import (
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/auto"
)

// TestParseAutoArgs checks the auto subcommand's argument handling
// (issue 42): the optional path, --no-create, --model with its
// single-file requirement, and the validation errors. None of these
// cases starts anything — parsing fails or returns before the
// database or a slicer is involved.
func TestParseAutoArgs(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantPath string
		wantOpts auto.Options
		wantErr  string // substring expected in the error message
	}{
		{name: "no arguments — the directory comes from the environment"},
		{name: "directory", args: []string{"inbox"}, wantPath: "inbox"},
		{name: "file", args: []string{"model.stl"}, wantPath: "model.stl"},
		{name: "no-create", args: []string{"--no-create"}, wantOpts: auto.Options{NoCreate: true}},
		{name: "no-create with directory", args: []string{"--no-create", "inbox"}, wantPath: "inbox", wantOpts: auto.Options{NoCreate: true}},
		{name: "model id with file", args: []string{"model.stl", "--model", "7"}, wantPath: "model.stl", wantOpts: auto.Options{ModelID: 7}},
		{name: "model id before file", args: []string{"--model", "7", "model.stl"}, wantPath: "model.stl", wantOpts: auto.Options{ModelID: 7}},
		{
			name:    "model without value",
			args:    []string{"--model"},
			wantErr: "--model needs a model id",
		},
		{
			name:    "model non-numeric id",
			args:    []string{"--model", "abc"},
			wantErr: "invalid id",
		},
		{
			name:    "model zero id",
			args:    []string{"--model", "0"},
			wantErr: "must be positive",
		},
		{
			name:    "model without a path",
			args:    []string{"--model", "5"},
			wantErr: "needs a file path",
		},
		{
			name:    "unknown flag",
			args:    []string{"--wat"},
			wantErr: `unknown flag "--wat"`,
		},
		{
			name:    "two paths",
			args:    []string{"a.stl", "b.stl"},
			wantErr: "unexpected argument",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, opts, err := parseAutoArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("parseAutoArgs(%v) error = nil, want error containing %q", tt.args, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("parseAutoArgs(%v) error = %q, want it to contain %q", tt.args, err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAutoArgs(%v): %v", tt.args, err)
			}
			if path != tt.wantPath {
				t.Errorf("parseAutoArgs(%v) path = %q, want %q", tt.args, path, tt.wantPath)
			}
			if opts != tt.wantOpts {
				t.Errorf("parseAutoArgs(%v) opts = %+v, want %+v", tt.args, opts, tt.wantOpts)
			}
		})
	}
}
