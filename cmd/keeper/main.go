// Command keeper is the 3D Print Keeper application: an HTTP server that
// archives 3D-printing files. Migrations run automatically on serve startup
// (ADR 0008) and manually via the migrate subcommand; import archives a
// file into the store (issue 005); client runs the localhost download
// helper (issue 40); auto slices model files headless and
// imports the results (issue 42); backup and restore rebuild the archive
// pair — database dump plus blob tar (issue 018).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/backup"
	"github.com/jrehkemper/3d-print-keeper/internal/config"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		slog.Error("keeper: fatal", "error", err)
		os.Exit(1)
	}
}

// run dispatches the subcommand. It returns a non-nil error for a missing
// subcommand, an unknown one, or a failed run.
func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("keeper: missing subcommand (try: keeper serve|migrate|import|client|auto|backup|restore|healthcheck)")
	}
	switch args[0] {
	case "serve":
		return serve(ctx)
	case "migrate":
		return migrate(ctx, args[1:])
	case "import":
		return importCmd(ctx, args[1:])
	case "auto":
		return autoCmd(ctx, args[1:])
	case "backup":
		return backupCmd(ctx, args[1:])
	case "restore":
		return restoreCmd(ctx, args[1:])
	case "client":
		return clientCmd(ctx, args[1:])
	case "healthcheck":
		return healthcheckCmd(ctx, args[1:])
	default:
		return fmt.Errorf("keeper: unknown subcommand %q", args[0])
	}
}

// migrate implements "keeper migrate up|down N|status", the manual
// migration tooling of ADR 0008. It reads DATABASE_URL from the
// environment: "up" applies all pending migrations, "down N" reverts the
// last N (default 1), and "status" reports the current schema version.
// Arguments are validated before the environment is consulted, so
// obvious misuse is reported without requiring a configured database.
func migrate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("keeper migrate: missing direction (try: keeper migrate up|down N|status)")
	}

	switch args[0] {
	case "up":
		if len(args) > 1 {
			return fmt.Errorf("keeper migrate up: unexpected argument %q (takes no arguments)", args[1])
		}
		url, err := migrateURL()
		if err != nil {
			return err
		}
		version, err := db.MigrateUp(ctx, url)
		if err != nil {
			return fmt.Errorf("keeper migrate up: %w", err)
		}
		fmt.Printf("migrations up to date at version %d\n", version)
		return nil
	case "down":
		if len(args) > 2 {
			return fmt.Errorf("keeper migrate down: unexpected argument %q (usage: keeper migrate down [N])", args[2])
		}
		steps := 1
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("keeper migrate down: invalid step count %q: %w", args[1], err)
			}
			if n <= 0 {
				return fmt.Errorf("keeper migrate down: step count must be positive, got %d", n)
			}
			steps = n
		}
		url, err := migrateURL()
		if err != nil {
			return err
		}
		version, err := db.MigrateDown(ctx, url, steps)
		if err != nil {
			return fmt.Errorf("keeper migrate down: %w", err)
		}
		fmt.Printf("reverted to version %d\n", version)
		return nil
	case "status":
		if len(args) > 1 {
			return fmt.Errorf("keeper migrate status: unexpected argument %q (takes no arguments)", args[1])
		}
		url, err := migrateURL()
		if err != nil {
			return err
		}
		version, dirty, err := db.Version(ctx, url)
		if err != nil {
			return fmt.Errorf("keeper migrate status: %w", err)
		}
		fmt.Printf("current schema version: %d\n", version)
		if dirty {
			return fmt.Errorf("keeper migrate status: version %d is dirty: the last migration failed and must be fixed or forced before migrating again", version)
		}
		return nil
	default:
		return fmt.Errorf("keeper migrate: unknown direction %q (try: keeper migrate up|down N|status)", args[0])
	}
}

// migrateURL returns the DATABASE_URL for the migrate subcommands, with a
// clear error when it is unset.
func migrateURL() (string, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return "", errors.New("keeper migrate: DATABASE_URL is required")
	}
	return url, nil
}

// serve loads the configuration, migrates the database (ADR 0008: every
// startup brings the schema up to date; a failed migration aborts startup
// rather than serving against a half-migrated database), starts the HTTP
// server, and shuts it down gracefully when ctx is cancelled
// (SIGINT/SIGTERM): it stops accepting connections and lets in-flight
// requests finish within a bounded window.
func serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("keeper serve: %w", err)
	}

	version, err := db.MigrateUp(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("keeper serve: migrate: %w", err)
	}
	slog.Info("keeper serve: schema migrations up to date", "version", version)

	// The archive routes (issue 007) read the database and stream blobs
	// for downloads; the people routes (issue 010) read the database as
	// well. Pool and store live as long as the server: the pool is closed
	// when serve returns — after Shutdown has let in-flight requests
	// finish.
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("keeper serve: open database: %w", err)
	}
	defer pool.Close()

	store, err := storage.New(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("keeper serve: blob store: %w", err)
	}

	// The upload forms (issue 008) run the same ingest pipeline as the CLI
	// (ADR 0002): one pipeline for every import path, built once for the
	// server's lifetime.
	pipeline := ingest.New(pool, store, cfg.UploadMaxBytes)

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: web.Handler(web.Deps{Pool: pool, Store: store, Ingest: pipeline, Queue: queue.New(pool), Search: search.NewPostgres(pool), Static: web.StaticFS()}),
		// ReadHeaderTimeout guards against slow-header clients; everything
		// else stays on net/http defaults.
		ReadHeaderTimeout: 10 * time.Second,
	}

	// The server runs in a goroutine; it stops when Shutdown completes
	// (ErrServerClosed) or on a fatal listen error. The error channel is
	// buffered so the goroutine never blocks.
	errCh := make(chan error, 1)
	go func() {
		slog.Info("keeper serve: listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("keeper serve: listen and serve: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		slog.Info("keeper: shutting down")
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// importCmd implements "keeper import <path> [--model ID | --new NAME]
// [--label TEXT]" (issue 005): stream the file into the blob store and
// record it as a new version of an existing model (--model) or as version
// 1 of a new model (--new). It reads DATABASE_URL, DATA_DIR, and the
// optional UPLOAD_MAX_BYTES cap from the environment (config.LoadCLI),
// brings the schema up to date like serve does (ADR 0008), and prints the
// blob's sha256, size, and format plus the created model/version/file ids.
func importCmd(ctx context.Context, args []string) error {
	path, target, err := parseImportArgs(args)
	if err != nil {
		return fmt.Errorf("keeper import: %w", err)
	}

	// Fail fast on a missing path before touching the database.
	if _, err := os.Stat(path); err != nil { // #nosec G703 -- path is the operator's own CLI argument; keeper import archives the file they point at
		return fmt.Errorf("keeper import: %w", err)
	}

	cfg, err := config.LoadCLI()
	if err != nil {
		return fmt.Errorf("keeper import: %w", err)
	}

	// Migrations run on import like on serve startup (ADR 0008), so a
	// fresh stack works without a manual "keeper migrate up" first.
	if _, err := db.MigrateUp(ctx, cfg.DatabaseURL); err != nil {
		return fmt.Errorf("keeper import: migrate: %w", err)
	}

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("keeper import: %w", err)
	}
	defer pool.Close()

	store, err := storage.New(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("keeper import: %w", err)
	}

	res, err := ingest.New(pool, store, cfg.UploadMaxBytes).Import(ctx, path, target)
	if err != nil {
		return fmt.Errorf("keeper import: %w", err)
	}

	fmt.Printf("imported %s\n  sha256:  %s\n  size:    %d bytes\n  format:  %s\n  model:   %d\n  version: %d\n  file:    %d\n",
		path, res.SHA256, res.Size, res.Format, res.ModelID, res.VersionID, res.FileID)
	return nil
}

// parseImportArgs parses "keeper import" arguments: exactly one file path,
// exactly one of --model <id> or --new <name>, and an optional --label
// <text>. Unlike the flag package, flags may follow the path — the
// documented usage is "keeper import file.stl --new Bracket". Target
// exclusivity is enforced here so misuse is reported without a database
// connection; the pipeline enforces it again for library users.
func parseImportArgs(args []string) (string, ingest.Target, error) {
	var (
		path string
		seen int // positional arguments seen
	)
	var target ingest.Target

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--model":
			if i+1 >= len(args) {
				return "", ingest.Target{}, errors.New("--model needs a model id")
			}
			id, err := strconv.ParseInt(args[i+1], 10, 64)
			if err != nil {
				return "", ingest.Target{}, fmt.Errorf("--model: invalid id %q: %w", args[i+1], err)
			}
			if id <= 0 {
				return "", ingest.Target{}, fmt.Errorf("--model: id must be positive, got %d", id)
			}
			target.ModelID = id
			i++
		case "--new":
			if i+1 >= len(args) {
				return "", ingest.Target{}, errors.New("--new needs a model name")
			}
			if strings.TrimSpace(args[i+1]) == "" {
				return "", ingest.Target{}, errors.New("--new: model name must not be empty")
			}
			target.NewName = args[i+1]
			i++
		case "--label":
			if i+1 >= len(args) {
				return "", ingest.Target{}, errors.New("--label needs text")
			}
			target.Label = args[i+1]
			i++
		default:
			if strings.HasPrefix(arg, "-") {
				return "", ingest.Target{}, fmt.Errorf("unknown flag %q", arg)
			}
			if seen > 0 {
				return "", ingest.Target{}, fmt.Errorf("unexpected argument %q (import takes exactly one file path)", arg)
			}
			path = arg
			seen++
		}
	}

	if seen == 0 {
		return "", ingest.Target{}, errors.New("missing file path (usage: keeper import <path> [--model ID | --new NAME] [--label TEXT])")
	}

	switch {
	case target.ModelID != 0 && target.NewName != "":
		return "", ingest.Target{}, errors.New("--model and --new are mutually exclusive")
	case target.ModelID == 0 && target.NewName == "":
		return "", ingest.Target{}, errors.New("one target is required: --model <id> or --new <name>")
	}

	return path, target, nil
}

// healthcheckCmd implements "keeper healthcheck" (issue 51): probe the
// running server's health endpoint and exit 0 (healthy) or 1 (unhealthy).
// It is the compose healthcheck's executable — the runtime image builds
// FROM scratch (issue 51) and ships no wget, so the check runs through
// keeper itself. The probe target is LISTEN_ADDR, the address serve binds;
// a bare ":port" form probes loopback. LISTEN_ADDR is validated to a bare
// host:port (an IP address or hostname) before the probe URL is built, so a
// malformed or hostile value cannot inject a scheme, path, query, or user-
// info into it and redirect the probe (SSRF hardening). No database or store
// is needed: the check is pure HTTP.
func healthcheckCmd(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("keeper healthcheck: unexpected argument %q (healthcheck takes no arguments)", args[0])
	}
	// Read LISTEN_ADDR with LookupEnv so the probe target is assembled from a
	// validated host:port rather than an unchecked environment string.
	addr, ok := os.LookupEnv("LISTEN_ADDR")
	if !ok || addr == "" {
		return errors.New("keeper healthcheck: LISTEN_ADDR is required")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("keeper healthcheck: invalid LISTEN_ADDR %q: %w", addr, err)
	}
	// An empty host is serve's ":port" binding form (every interface); the
	// probe connects to loopback. Otherwise the host must be a bare IP or
	// hostname — never a URL carrying a scheme, path, query, or user-info.
	if host == "" {
		host = "127.0.0.1"
	} else if !validProbeHost(host) {
		return fmt.Errorf("keeper healthcheck: invalid LISTEN_ADDR %q: %q is not an IP address or hostname", addr, host)
	}
	if err := validProbePort(port); err != nil {
		return fmt.Errorf("keeper healthcheck: invalid LISTEN_ADDR %q: %w", addr, err)
	}

	target := "http://" + net.JoinHostPort(host, port) + "/api/v1/healthz"
	// The probe times out before the compose healthcheck's own timeout,
	// so a hung server is reported by keeper, not killed mid-flight.
	client := &http.Client{Timeout: 4 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("keeper healthcheck: build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("keeper healthcheck: probe %s: %w", target, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("keeper healthcheck: %s returned %d", target, resp.StatusCode)
	}
	return nil
}

// validProbeHost reports whether host is a bare IP address or a DNS hostname
// safe to embed in a probe URL. Anything else — a value carrying a scheme,
// path, query, fragment, or user-info separator — is rejected, so a hostile
// LISTEN_ADDR cannot redirect the health probe (SSRF hardening, issue 51).
func validProbeHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	// A hostname is dot-separated labels; each label is 1-63 characters of
	// letters, digits, and hyphens, and does not start or end with a hyphen
	// (RFC 1123). This also rules out URL metacharacters and whitespace.
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return false
		}
	}
	return true
}

// validProbePort reports whether port is a valid TCP port number, 1..65535.
func validProbePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("port %q is not a number", port)
	}
	if n < 1 || n > 65535 {
		return fmt.Errorf("port %d is out of range 1..65535", n)
	}
	return nil
}

// backupCmd implements "keeper backup [--out DIR]" (issue 018): write a
// backup pair — a pg_dump of the database plus a tar.gz of the blob
// store, both timestamped — under the backup directory, and print the
// paths and sizes written. The directory is BACKUP_DIR (config.LoadCLI)
// unless --out DIR overrides it; one of the two is required. The
// PostgreSQL 18 client tools (pg_dump, psql) must be on PATH — the app
// image ships them.
func backupCmd(ctx context.Context, args []string) error {
	outDir, err := parseBackupArgs(args)
	if err != nil {
		return fmt.Errorf("keeper backup: %w", err)
	}

	cfg, err := config.LoadCLI()
	if err != nil {
		return fmt.Errorf("keeper backup: %w", err)
	}
	if outDir == "" {
		outDir = cfg.BackupDir
	}
	if outDir == "" {
		return errors.New("keeper backup: no backup directory: set BACKUP_DIR or pass --out DIR")
	}

	dumpPath, archivePath, err := backup.Backup(ctx, cfg.DatabaseURL, cfg.DataDir, outDir)
	if err != nil {
		return fmt.Errorf("keeper backup: %w", err)
	}

	// The issue's contract: print what was written.
	dumpSize, err := fileSize(dumpPath)
	if err != nil {
		return fmt.Errorf("keeper backup: %w", err)
	}
	archiveSize, err := fileSize(archivePath)
	if err != nil {
		return fmt.Errorf("keeper backup: %w", err)
	}
	fmt.Printf("backup written to %s:\n  %s (%d bytes)\n  %s (%d bytes)\n", outDir, dumpPath, dumpSize, archivePath, archiveSize)
	return nil
}

// parseBackupArgs parses "keeper backup [--out DIR]": at most one
// --out <dir> with a non-empty value, and no positional arguments.
// Misuse is reported before the environment is consulted.
func parseBackupArgs(args []string) (string, error) {
	var out string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--out":
			if out != "" {
				return "", errors.New("--out given more than once")
			}
			if i+1 >= len(args) {
				return "", errors.New("--out needs a directory")
			}
			if strings.TrimSpace(args[i+1]) == "" {
				return "", errors.New("--out: directory must not be empty")
			}
			out = args[i+1]
			i++
		default:
			if strings.HasPrefix(arg, "-") {
				return "", fmt.Errorf("unknown flag %q", arg)
			}
			return "", fmt.Errorf("unexpected argument %q (backup takes no positional arguments)", arg)
		}
	}
	return out, nil
}

// restoreCmd implements "keeper restore --from DIR --confirm" (issue
// 018): rebuild the database and the blob store from the newest backup
// pair in DIR. The run is destructive by design; --confirm is required
// and checked before anything is read or written — without it the
// command refuses. Config comes from the environment (config.LoadCLI:
// DATABASE_URL, DATA_DIR). Stop the app while restoring.
func restoreCmd(ctx context.Context, args []string) error {
	dir, confirm, err := parseRestoreArgs(args)
	if err != nil {
		return fmt.Errorf("keeper restore: %w", err)
	}
	if !confirm {
		return errors.New("keeper restore: --confirm is required — restore overwrites the database and the blob store")
	}

	cfg, err := config.LoadCLI()
	if err != nil {
		return fmt.Errorf("keeper restore: %w", err)
	}

	if err := backup.Restore(ctx, cfg.DatabaseURL, cfg.DataDir, dir, true); err != nil {
		return fmt.Errorf("keeper restore: %w", err)
	}
	fmt.Printf("restored database and blob store from %s\n", dir)
	return nil
}

// parseRestoreArgs parses "keeper restore --from DIR --confirm":
// exactly one --from <dir> (non-empty) and the --confirm flag. The
// confirm gate is the caller's job (after parsing, so argument errors
// come first); Restore re-checks it for library users. Misuse is
// reported before the environment is consulted.
func parseRestoreArgs(args []string) (string, bool, error) {
	var (
		dir     string
		confirm bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--from":
			if dir != "" {
				return "", false, errors.New("--from given more than once")
			}
			if i+1 >= len(args) {
				return "", false, errors.New("--from needs a directory")
			}
			if strings.TrimSpace(args[i+1]) == "" {
				return "", false, errors.New("--from: directory must not be empty")
			}
			dir = args[i+1]
			i++
		case "--confirm":
			confirm = true // repeating it is harmless
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, fmt.Errorf("unknown flag %q", arg)
			}
			return "", false, fmt.Errorf("unexpected argument %q (restore takes only --from and --confirm)", arg)
		}
	}
	if dir == "" {
		return "", false, errors.New("missing --from DIR (usage: keeper restore --from DIR --confirm)")
	}
	return dir, confirm, nil
}

// fileSize returns the size in bytes of the file at path.
func fileSize(path string) (int64, error) {
	info, err := os.Stat(path) // #nosec G703 -- path is a timestamped pair name under the operator's backup dir, written by this very run
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
