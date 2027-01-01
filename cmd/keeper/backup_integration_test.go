//go:build integration

// This file holds the backup/restore integration test (issue 018): the
// operations smoke test the issue asks for — back up a seeded scratch
// database, restore into a clean one, and verify the archive comes back
// whole: the sample query (model rows and ids), the blob's bytes, the
// row counts, the schema version, and healthz from a server started
// against the restored database. It needs the PostgreSQL 18 client
// tools (pg_dump, psql) on PATH: the compose stack's app image ships
// them; a development host installs them (dnf install postgresql on
// Fedora, apt-get install postgresql-client-18 on Ubuntu). When they
// are missing the test skips with a clear message (docs/GUIDELINES.md,
// "Testing"); when present, their major version is checked against the
// server's — the issue's acceptance criterion — and a mismatch fails.
// Run them with `make test-integration`.
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// versionNum matches the first number run in a PostgreSQL version
// string.
var versionNum = regexp.MustCompile(`\d+`)

// pairNamePattern matches a timestamped pair file name
// (keeper-<stamp>.sql / keeper-<stamp>.tar.gz) — the shape issue 018
// requires of a backup.
var pairNamePattern = regexp.MustCompile(`^keeper-\d{8}-\d{6}\.(sql|tar\.gz)$`)

// majorOf parses the major version out of a version string
// ("18.7", "pg_dump (PostgreSQL) 18.7"); the backup contract cares
// about the major (issue 018).
func majorOf(s string) int {
	m := versionNum.FindString(s)
	if m == "" {
		return 0
	}
	n, err := strconv.Atoi(m)
	if err != nil {
		return 0
	}
	return n
}

// requireClientTools skips the test when pg_dump or psql is missing
// from PATH and returns pg_dump's major version — the caller checks it
// against the server's (issue 018's acceptance criterion).
func requireClientTools(t *testing.T) int {
	t.Helper()
	for _, bin := range []string{"pg_dump", "psql"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not found in PATH (%v) — the app image ships the PostgreSQL 18 client, a host needs it installed; skipping", bin, err)
		}
	}
	out, err := exec.Command("pg_dump", "--version").Output()
	if err != nil {
		t.Fatalf("pg_dump --version: %v", err)
	}
	return majorOf(string(out))
}

// captureStdout runs fn with os.Stdout swapped for a pipe and returns
// what was written — the CLI's "prints what it wrote" contract
// (issue 018), asserted rather than eyeballed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	return string(out)
}

// freeAddr reserves a loopback address for the test server: it listens
// on port 0, reports the address, and releases it for serve to re-bind
// (the window between close and re-bind is negligible on a test
// runner).
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve address: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

// countRows returns the row count of a table — the restored-vs-source
// parity check (issue 018's test plan). The table names are test
// constants, never user input.
func countRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// blobEntry looks up an entry in a backup archive and returns its
// header, or nil when the archive has no such entry — the archive's
// shape check (the blob lives at its content-addressed path under
// blobs/, ADR 0002).
func blobEntry(t *testing.T, archivePath, name string) *tar.Header {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() { _ = f.Close() }()

	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			t.Fatalf("read archive: %v", err)
		}
		if hdr.Name == name {
			return hdr
		}
	}
}

// TestBackupRestoreCycle is issue 018's operations smoke test: back up
// a seeded scratch database, restore into a clean one, and verify the
// archive comes back whole — the seeded model (ids included: the dump
// carries the sequences), its blob's bytes, the row counts, the schema
// version, and healthz from a server started against the restored
// database.
func TestBackupRestoreCycle(t *testing.T) {
	ctx := t.Context()
	clientMajor := requireClientTools(t) // skips when the tools are missing

	// Two scratch databases up front, both on the ambient server: the
	// seeded source and the clean restore target.
	d1 := db.NewTestDB(ctx, t, "")
	d2 := db.NewTestDB(ctx, t, "")

	// Seed the source: one model, one version, one file — the file's
	// content lands in the blob store (ADR 0002).
	modelID := d1.SeedModel(ctx, t, "Bracket")
	versionID := d1.SeedVersion(ctx, t, modelID, 1, "v1")
	content := "solid bracket"
	_, sha := d1.SeedFile(ctx, t, versionID, "bracket.stl", "stl", content)

	// The client's major must match the server's (issue 018): pg_dump
	// refuses a mismatched major, and the acceptance criterion verifies
	// the match rather than trusting it.
	var serverVersion string
	if err := d1.Pool.QueryRow(ctx, "SHOW server_version").Scan(&serverVersion); err != nil {
		t.Fatalf("SHOW server_version: %v", err)
	}
	if got := majorOf(serverVersion); got != clientMajor {
		t.Errorf("pg_dump major %d does not match server major %d (%s): the backup toolchain is wrong for this server", clientMajor, got, serverVersion)
	}

	// --- backup: the pair on disk, timestamped, non-empty, announced ---
	backupDir := t.TempDir()
	t.Setenv("DATABASE_URL", d1.DatabaseURL)
	t.Setenv("DATA_DIR", d1.BlobDir)
	t.Setenv("BACKUP_DIR", backupDir)

	out := captureStdout(t, func() {
		if err := run(ctx, []string{"backup"}); err != nil {
			t.Fatalf("keeper backup: %v", err)
		}
	})

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read backup directory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("backup directory holds %d entries (%v), want the pair", len(entries), entries)
	}
	var dumpPath, archivePath string
	for _, e := range entries {
		name := e.Name()
		// The names are timestamped (issue 018) and both halves are
		// non-empty.
		if !pairNamePattern.MatchString(name) {
			t.Errorf("backup file %q is not a timestamped pair member", name)
		}
		if info, err := e.Info(); err == nil && info.Size() == 0 {
			t.Errorf("backup file %q is empty", name)
		}
		// The CLI announced what it wrote.
		if !strings.Contains(out, name) {
			t.Errorf("backup output does not mention %q: %q", name, out)
		}
		switch {
		case strings.HasSuffix(name, ".sql"):
			dumpPath = filepath.Join(backupDir, name)
		case strings.HasSuffix(name, ".tar.gz"):
			archivePath = filepath.Join(backupDir, name)
		default:
			t.Errorf("unexpected backup entry %q", name)
		}
	}
	if dumpPath == "" || archivePath == "" {
		t.Fatalf("backup pair incomplete on disk: dump=%q archive=%q", dumpPath, archivePath)
	}

	// The dump really carries the archive's content — a check on the
	// pg_dump invocation, not just its exit code.
	dumpBytes, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read dump: %v", err)
	}
	if !strings.Contains(string(dumpBytes), "Bracket") {
		t.Errorf("dump does not mention the seeded model (%d bytes)", len(dumpBytes))
	}
	// The archive carries the blob at its content-addressed path.
	if hdr := blobEntry(t, archivePath, path.Join("blobs", sha[:2], sha)); hdr == nil {
		t.Errorf("archive lacks the blob under blobs/%s", sha[:2])
	} else if hdr.Size != int64(len(content)) {
		t.Errorf("archive blob size = %d, want %d", hdr.Size, len(content))
	}

	// --- restore into a clean environment ---
	freshDir := t.TempDir()
	t.Setenv("DATABASE_URL", d2.DatabaseURL)
	t.Setenv("DATA_DIR", freshDir)

	if err := run(ctx, []string{"restore", "--from", backupDir, "--confirm"}); err != nil {
		t.Fatalf("keeper restore: %v", err)
	}

	// The sample query: the seeded model came back — id included, the
	// dump carries the sequences.
	var name string
	if err := d2.Pool.QueryRow(ctx, `SELECT name FROM model WHERE id = $1`, modelID).Scan(&name); err != nil {
		t.Fatalf("query restored model %d: %v", modelID, err)
	}
	if name != "Bracket" {
		t.Errorf("restored model %d = %q, want %q", modelID, name, "Bracket")
	}

	// The row counts match the source (issue 018's test plan).
	for _, table := range []string{"model", "model_version", "file", "blob"} {
		want := countRows(ctx, t, d1.Pool, table)
		got := countRows(ctx, t, d2.Pool, table)
		if got != want {
			t.Errorf("table %s: restored %d rows, source had %d", table, got, want)
		}
	}

	// The blob opens from the restored store and is byte-identical.
	store2, err := storage.New(freshDir)
	if err != nil {
		t.Fatalf("new blob store: %v", err)
	}
	rc, err := store2.Open(ctx, sha)
	if err != nil {
		t.Fatalf("open restored blob: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("read restored blob: %v", err)
	}
	if string(got) != content {
		t.Errorf("restored blob = %q, want %q", got, content)
	}

	// The schema version matches the source — the dump carries
	// schema_migrations.
	srcVersion, _, err := db.Version(ctx, d1.DatabaseURL)
	if err != nil {
		t.Fatalf("source schema version: %v", err)
	}
	restoredVersion, _, err := db.Version(ctx, d2.DatabaseURL)
	if err != nil {
		t.Fatalf("restored schema version: %v", err)
	}
	if srcVersion != restoredVersion {
		t.Errorf("schema version: restored %d, source %d", restoredVersion, srcVersion)
	}

	// healthz: the app serves against the restored database again —
	// the issue's "reproduces the archive" criterion, end to end. The
	// server is shut down before the test's cleanups run, so no
	// connection outlives the scratch databases.
	addr := freeAddr(t)
	t.Setenv("LISTEN_ADDR", addr)
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = run(serveCtx, []string{"serve"})
	}()
	defer func() {
		cancel()
		<-done
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get("http://" + addr + "/api/v1/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("healthz status = %d, want 200", resp.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("healthz never came up: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
