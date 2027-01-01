package config_test

import (
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/config"
)

// configKeys are all environment variables the config package reads. Each
// test case starts from a clean slate (all keys unset).
var configKeys = []string{
	"DATABASE_URL",
	"LISTEN_ADDR",
	"DATA_DIR",
	"UPLOAD_MAX_BYTES",
	"BACKUP_DIR",
	"KEEPER_SLICE_CMD",
	"KEEPER_AUTO_DIR",
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    config.Config
		wantErr string // substring expected in the error message
	}{
		{
			name: "valid minimal",
			env: map[string]string{
				"DATABASE_URL": "postgres://localhost/keeper",
				"LISTEN_ADDR":  ":8080",
				"DATA_DIR":     "/data",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				ListenAddr:     ":8080",
				DataDir:        "/data",
				UploadMaxBytes: config.DefaultUploadMaxBytes,
			},
		},
		{
			name: "valid full",
			env: map[string]string{
				"DATABASE_URL":     "postgres://localhost/keeper",
				"LISTEN_ADDR":      "127.0.0.1:9090",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "1024",
				"BACKUP_DIR":       "/backups",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				ListenAddr:     "127.0.0.1:9090",
				DataDir:        "/data",
				UploadMaxBytes: 1024,
				BackupDir:      "/backups",
			},
		},
		{
			name:    "missing DATABASE_URL",
			env:     map[string]string{"LISTEN_ADDR": ":8080", "DATA_DIR": "/data"},
			wantErr: "DATABASE_URL",
		},
		{
			name:    "missing LISTEN_ADDR",
			env:     map[string]string{"DATABASE_URL": "postgres://x/y", "DATA_DIR": "/data"},
			wantErr: "LISTEN_ADDR",
		},
		{
			name:    "missing DATA_DIR",
			env:     map[string]string{"DATABASE_URL": "postgres://x/y", "LISTEN_ADDR": ":8080"},
			wantErr: "DATA_DIR",
		},
		{
			name: "invalid LISTEN_ADDR without port",
			env: map[string]string{
				"DATABASE_URL": "postgres://x/y",
				"LISTEN_ADDR":  "not-an-address",
				"DATA_DIR":     "/data",
			},
			wantErr: "LISTEN_ADDR",
		},
		{
			name: "invalid LISTEN_ADDR port out of range",
			env: map[string]string{
				"DATABASE_URL": "postgres://x/y",
				"LISTEN_ADDR":  "127.0.0.1:99999",
				"DATA_DIR":     "/data",
			},
			wantErr: "LISTEN_ADDR",
		},
		{
			name: "invalid LISTEN_ADDR non-numeric port",
			env: map[string]string{
				"DATABASE_URL": "postgres://x/y",
				"LISTEN_ADDR":  ":abc",
				"DATA_DIR":     "/data",
			},
			wantErr: "LISTEN_ADDR",
		},
		{
			name: "invalid LISTEN_ADDR zero port",
			env: map[string]string{
				"DATABASE_URL": "postgres://x/y",
				"LISTEN_ADDR":  ":0",
				"DATA_DIR":     "/data",
			},
			wantErr: "LISTEN_ADDR",
		},
		{
			name: "invalid UPLOAD_MAX_BYTES not a number",
			env: map[string]string{
				"DATABASE_URL":     "postgres://x/y",
				"LISTEN_ADDR":      ":8080",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "abc",
			},
			wantErr: "UPLOAD_MAX_BYTES",
		},
		{
			name: "invalid UPLOAD_MAX_BYTES zero",
			env: map[string]string{
				"DATABASE_URL":     "postgres://x/y",
				"LISTEN_ADDR":      ":8080",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "0",
			},
			wantErr: "UPLOAD_MAX_BYTES",
		},
		{
			name: "invalid UPLOAD_MAX_BYTES negative",
			env: map[string]string{
				"DATABASE_URL":     "postgres://x/y",
				"LISTEN_ADDR":      ":8080",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "-1",
			},
			wantErr: "UPLOAD_MAX_BYTES",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range configKeys {
				t.Setenv(key, "")
			}
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			got, err := config.Load()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDefaultUploadMaxBytes(t *testing.T) {
	if config.DefaultUploadMaxBytes != 512*1024*1024 {
		t.Errorf("DefaultUploadMaxBytes = %d, want 512 MiB", config.DefaultUploadMaxBytes)
	}
}

// TestLoadAuto covers the config loader used by keeper auto (issue 42):
// the CLI base (DATABASE_URL, DATA_DIR) plus the required slicer command
// template KEEPER_SLICE_CMD and the optional default directory
// KEEPER_AUTO_DIR.
func TestLoadAuto(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    config.Config
		wantErr string // substring expected in the error message
	}{
		{
			name: "valid minimal",
			env: map[string]string{
				"DATABASE_URL":     "postgres://localhost/keeper",
				"DATA_DIR":         "/data",
				"KEEPER_SLICE_CMD": "slicer {input} --out {output}",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				DataDir:        "/data",
				SliceCmd:       "slicer {input} --out {output}",
				UploadMaxBytes: config.DefaultUploadMaxBytes,
			},
		},
		{
			name: "valid with auto dir",
			env: map[string]string{
				"DATABASE_URL":     "postgres://localhost/keeper",
				"DATA_DIR":         "/data",
				"KEEPER_SLICE_CMD": "slicer {input} --out {output}",
				"KEEPER_AUTO_DIR":  "/inbox",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				DataDir:        "/data",
				SliceCmd:       "slicer {input} --out {output}",
				AutoDir:        "/inbox",
				UploadMaxBytes: config.DefaultUploadMaxBytes,
			},
		},
		{
			name:    "missing KEEPER_SLICE_CMD",
			env:     map[string]string{"DATABASE_URL": "postgres://x/y", "DATA_DIR": "/data"},
			wantErr: "KEEPER_SLICE_CMD",
		},
		{
			name:    "missing DATABASE_URL (base config fails first)",
			env:     map[string]string{"DATA_DIR": "/data", "KEEPER_SLICE_CMD": "slicer {input} {output}"},
			wantErr: "DATABASE_URL",
		},
		{
			name:    "missing DATA_DIR",
			env:     map[string]string{"DATABASE_URL": "postgres://x/y", "KEEPER_SLICE_CMD": "slicer {input} {output}"},
			wantErr: "DATA_DIR",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range configKeys {
				t.Setenv(key, "")
			}
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			got, err := config.LoadAuto()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("LoadAuto() error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("LoadAuto() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadAuto() unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("LoadAuto() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestLoadCLI covers the CLI config loader used by keeper import (issue
// 005): DATABASE_URL and DATA_DIR are required, LISTEN_ADDR is not, and
// UPLOAD_MAX_BYTES is optional but validated.
func TestLoadCLI(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    config.Config
		wantErr string // substring expected in the error message
	}{
		{
			name: "valid minimal",
			env: map[string]string{
				"DATABASE_URL": "postgres://localhost/keeper",
				"DATA_DIR":     "/data",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				DataDir:        "/data",
				UploadMaxBytes: config.DefaultUploadMaxBytes,
			},
		},
		{
			name: "valid with cap",
			env: map[string]string{
				"DATABASE_URL":     "postgres://localhost/keeper",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "1024",
			},
			want: config.Config{
				DatabaseURL:    "postgres://localhost/keeper",
				DataDir:        "/data",
				UploadMaxBytes: 1024,
			},
		},
		{
			name:    "missing DATABASE_URL",
			env:     map[string]string{"DATA_DIR": "/data"},
			wantErr: "DATABASE_URL",
		},
		{
			name:    "missing DATA_DIR",
			env:     map[string]string{"DATABASE_URL": "postgres://x/y"},
			wantErr: "DATA_DIR",
		},
		{
			name: "invalid UPLOAD_MAX_BYTES not a number",
			env: map[string]string{
				"DATABASE_URL":     "postgres://x/y",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "abc",
			},
			wantErr: "UPLOAD_MAX_BYTES",
		},
		{
			name: "invalid UPLOAD_MAX_BYTES zero",
			env: map[string]string{
				"DATABASE_URL":     "postgres://x/y",
				"DATA_DIR":         "/data",
				"UPLOAD_MAX_BYTES": "0",
			},
			wantErr: "UPLOAD_MAX_BYTES",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range configKeys {
				t.Setenv(key, "")
			}
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			got, err := config.LoadCLI()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("LoadCLI() error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("LoadCLI() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadCLI() unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("LoadCLI() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
