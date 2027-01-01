// Package config loads and validates the application configuration from
// environment variables. There are no config files: every setting comes from
// the environment and is validated at startup with clear, wrapped errors.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
)

// DefaultUploadMaxBytes is the upload size cap in bytes applied when
// UPLOAD_MAX_BYTES is unset. It matches the documented default of 512 MiB
// (see docs/ARCHITECTURE.md, section 5).
const DefaultUploadMaxBytes int64 = 512 << 20

// Config holds the validated application configuration.
type Config struct {
	// DatabaseURL is the PostgreSQL connection URL (env DATABASE_URL).
	DatabaseURL string

	// ListenAddr is the HTTP listen address in host:port form (env
	// LISTEN_ADDR). An empty host means "all interfaces".
	ListenAddr string

	// DataDir is the root data directory (env DATA_DIR); it holds blobs and
	// backups.
	DataDir string

	// UploadMaxBytes is the maximum accepted upload size in bytes (env
	// UPLOAD_MAX_BYTES). It defaults to DefaultUploadMaxBytes when unset.
	UploadMaxBytes int64

	// BackupDir is the backup output directory (env BACKUP_DIR). Empty when
	// unset.
	BackupDir string

	// SliceCmd is the slicer command template for "keeper auto" (env
	// KEEPER_SLICE_CMD, issue 42): a shell command run through sh -c
	// with {input} and {output} placeholders, substituted with
	// shell-quoted paths. Empty when unset.
	SliceCmd string

	// AutoDir is the directory "keeper auto" sweeps for model files when
	// no path is given (env KEEPER_AUTO_DIR, issue 42). Empty when unset.
	AutoDir string
}

// Load reads the configuration from the environment and validates it. A
// missing or invalid setting yields a wrapped error naming the offending
// variable. Load never panics and never silently defaults a required
// setting.
func Load() (Config, error) {
	var cfg Config

	cfg.DatabaseURL = os.Getenv("DATABASE_URL")
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("config: DATABASE_URL is required")
	}

	cfg.ListenAddr = os.Getenv("LISTEN_ADDR")
	if cfg.ListenAddr == "" {
		return Config{}, fmt.Errorf("config: LISTEN_ADDR is required")
	}
	if err := validateListenAddr(cfg.ListenAddr); err != nil {
		return Config{}, fmt.Errorf("config: invalid LISTEN_ADDR %q: %w", cfg.ListenAddr, err)
	}

	cfg.DataDir = os.Getenv("DATA_DIR")
	if cfg.DataDir == "" {
		return Config{}, fmt.Errorf("config: DATA_DIR is required")
	}

	maxBytes, err := uploadMaxBytes()
	if err != nil {
		return Config{}, err
	}
	cfg.UploadMaxBytes = maxBytes

	cfg.BackupDir = os.Getenv("BACKUP_DIR")
	return cfg, nil
}

// LoadCLI loads the settings the CLI subcommands need (import, backup,
// restore): DATABASE_URL and DATA_DIR are required; UPLOAD_MAX_BYTES
// optionally overrides the default upload cap; BACKUP_DIR optionally
// names the backup output directory (keeper backup requires it or
// --out DIR). Serve-only settings such as LISTEN_ADDR are not required
// — see Load.
func LoadCLI() (Config, error) {
	var cfg Config

	cfg.DatabaseURL = os.Getenv("DATABASE_URL")
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("config: DATABASE_URL is required")
	}

	cfg.DataDir = os.Getenv("DATA_DIR")
	if cfg.DataDir == "" {
		return Config{}, fmt.Errorf("config: DATA_DIR is required")
	}

	maxBytes, err := uploadMaxBytes()
	if err != nil {
		return Config{}, err
	}
	cfg.UploadMaxBytes = maxBytes

	cfg.BackupDir = os.Getenv("BACKUP_DIR")
	return cfg, nil
}

// LoadAuto loads the settings "keeper auto" needs (issue 42): the CLI
// base (DATABASE_URL and DATA_DIR — the automation imports through the
// ingest pipeline) plus KEEPER_SLICE_CMD, the slicer command template,
// which is required, and the optional KEEPER_AUTO_DIR default directory.
func LoadAuto() (Config, error) {
	cfg, err := LoadCLI()
	if err != nil {
		return Config{}, err
	}

	cfg.SliceCmd = os.Getenv("KEEPER_SLICE_CMD")
	if cfg.SliceCmd == "" {
		return Config{}, fmt.Errorf("config: KEEPER_SLICE_CMD is required")
	}

	cfg.AutoDir = os.Getenv("KEEPER_AUTO_DIR")
	return cfg, nil
}

// uploadMaxBytes returns the UPLOAD_MAX_BYTES setting: the default when
// unset, the parsed value otherwise. An invalid or non-positive value is
// rejected with a wrapped error naming the variable.
func uploadMaxBytes() (int64, error) {
	raw := os.Getenv("UPLOAD_MAX_BYTES")
	if raw == "" {
		return DefaultUploadMaxBytes, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config: invalid UPLOAD_MAX_BYTES %q: %w", raw, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("config: UPLOAD_MAX_BYTES must be positive, got %d", n)
	}
	return n, nil
}

// validateListenAddr checks that addr is a usable host:port TCP address: the
// port must be numeric and within 1..65535. The host may be empty, which
// means "all interfaces"; a non-empty host is accepted as-is and validated
// by the listener itself.
func validateListenAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("must be host:port: %w", err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("port %q is not a number: %w", port, err)
	}
	if p < 1 || p > 65535 {
		return fmt.Errorf("port %d is out of range 1..65535", p)
	}
	return nil
}
