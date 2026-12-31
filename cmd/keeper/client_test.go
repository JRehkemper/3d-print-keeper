package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestParseClientArgs checks the client's argument handling (issue 40):
// the defaults, the environment overrides, flag precedence, and the
// validation errors. None of these cases starts a server.
func TestParseClientArgs(t *testing.T) {
	home := t.TempDir()
	downloads := filepath.Join(home, "Downloads")

	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		wantPort int
		wantDir  string
		wantErr  string
	}{
		{
			name:     "defaults",
			args:     nil,
			wantPort: 7788,
			wantDir:  downloads,
		},
		{
			name:     "port flag",
			args:     []string{"--port", "8080"},
			wantPort: 8080,
			wantDir:  downloads,
		},
		{
			name:     "dir flag",
			args:     []string{"--dir", "/tmp/inbox"},
			wantPort: 7788,
			wantDir:  "/tmp/inbox",
		},
		{
			name:     "both flags, any order",
			args:     []string{"--dir", "/tmp/x", "--port", "9000"},
			wantPort: 9000,
			wantDir:  "/tmp/x",
		},
		{
			name:     "env port",
			env:      map[string]string{"KEEPER_CLIENT_PORT": "8081"},
			wantPort: 8081,
			wantDir:  downloads,
		},
		{
			name:     "env dir",
			env:      map[string]string{"KEEPER_CLIENT_DIR": "/tmp/envdir"},
			wantPort: 7788,
			wantDir:  "/tmp/envdir",
		},
		{
			name:     "flag wins over env",
			args:     []string{"--port", "8082"},
			env:      map[string]string{"KEEPER_CLIENT_PORT": "8081"},
			wantPort: 8082,
			wantDir:  downloads,
		},
		{
			name:    "port flag without value",
			args:    []string{"--port"},
			wantErr: "--port needs a port number",
		},
		{
			name:    "port flag non-numeric",
			args:    []string{"--port", "abc"},
			wantErr: "invalid port",
		},
		{
			name:    "port flag out of range",
			args:    []string{"--port", "0"},
			wantErr: "port must be between 1 and 65535",
		},
		{
			name:    "env port non-numeric",
			env:     map[string]string{"KEEPER_CLIENT_PORT": "x"},
			wantErr: "KEEPER_CLIENT_PORT: invalid port",
		},
		{
			name:    "env port out of range",
			env:     map[string]string{"KEEPER_CLIENT_PORT": "70000"},
			wantErr: "port must be between 1 and 65535",
		},
		{
			name:    "dir flag without value",
			args:    []string{"--dir"},
			wantErr: "--dir needs a directory",
		},
		{
			name:    "dir flag blank",
			args:    []string{"--dir", "  "},
			wantErr: "directory must not be empty",
		},
		{
			name:    "positional argument",
			args:    []string{"extra"},
			wantErr: "unexpected argument",
		},
		{
			name:    "unknown flag",
			args:    []string{"--wat"},
			wantErr: "unexpected argument",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A clean slate: no exported client settings in the
			// developer's shell can change the outcome.
			t.Setenv("HOME", home)
			t.Setenv("KEEPER_CLIENT_PORT", "")
			t.Setenv("KEEPER_CLIENT_DIR", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			port, dir, err := parseClientArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("parseClientArgs(%v) error = nil, want error containing %q", tt.args, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("parseClientArgs(%v) error = %q, want it to contain %q", tt.args, err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseClientArgs(%v): %v", tt.args, err)
			}
			if port != tt.wantPort {
				t.Errorf("parseClientArgs(%v) port = %d, want %d", tt.args, port, tt.wantPort)
			}
			if dir != tt.wantDir {
				t.Errorf("parseClientArgs(%v) dir = %q, want %q", tt.args, dir, tt.wantDir)
			}
		})
	}
}
