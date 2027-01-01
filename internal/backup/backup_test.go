package backup

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBackupNames checks the pair's file names (issue 018): the shared
// UTC timestamp — fixed width, so names sort chronologically — with the
// .sql and .tar.gz suffixes. A local-time input is stamped in UTC: the
// name does not depend on the runner's timezone.
func TestBackupNames(t *testing.T) {
	tests := []struct {
		now         time.Time
		wantDump    string
		wantArchive string
	}{
		{
			now:         time.Date(2026, 12, 31, 15, 4, 5, 0, time.UTC),
			wantDump:    "keeper-20261231-150405.sql",
			wantArchive: "keeper-20261231-150405.tar.gz",
		},
		{
			// 00:30 in a +01:00 zone is 23:30 UTC the previous day.
			now:         time.Date(2026, 1, 1, 0, 30, 0, 0, time.FixedZone("CET", 3600)),
			wantDump:    "keeper-20251231-233000.sql",
			wantArchive: "keeper-20251231-233000.tar.gz",
		},
	}
	for _, tt := range tests {
		dump, archive := backupNames(tt.now)
		if dump != tt.wantDump {
			t.Errorf("backupNames(%v) dump = %q, want %q", tt.now, dump, tt.wantDump)
		}
		if archive != tt.wantArchive {
			t.Errorf("backupNames(%v) archive = %q, want %q", tt.now, archive, tt.wantArchive)
		}
	}
}

// TestRestoreConfirmGate checks the destructive-default guard (issue
// 018): Restore refuses confirm=false — before it looks at anything —
// and the refusal names the flag and what it overwrites.
func TestRestoreConfirmGate(t *testing.T) {
	ctx := t.Context()

	// The gate comes first: a missing directory behind confirm=false
	// still yields the confirmation refusal, not a directory error.
	err := Restore(ctx, "postgres://keeper@localhost/keeper", "/data", filepath.Join(t.TempDir(), "nope"), false)
	if err == nil {
		t.Fatal("Restore(confirm=false) error = nil, want refusal")
	}
	if !strings.Contains(err.Error(), "--confirm") {
		t.Errorf("refusal does not name the flag: %v", err)
	}
	if !strings.Contains(err.Error(), "overwrites") {
		t.Errorf("refusal does not say what is at stake: %v", err)
	}
}

// TestFindPair covers the pair discovery (issue 018): the newest
// timestamped dump wins, non-pair-shaped files are ignored, an
// incomplete pair is named as such, and an empty or missing directory
// is an error — restore never guesses.
func TestFindPair(t *testing.T) {
	tests := []struct {
		name        string
		files       []string // created in the temp dir
		wantStamp   string   // expected pair stamp, "" = error expected
		wantErrPart string   // substring expected in the error
	}{
		{
			name:        "empty directory",
			wantErrPart: "no backups found",
		},
		{
			name:        "no dumps",
			files:       []string{"keeper-20260101-000000.tar.gz", "readme.txt"},
			wantErrPart: "no backups found",
		},
		{
			name:        "incomplete pair",
			files:       []string{"keeper-20260101-000000.sql"},
			wantErrPart: "incomplete",
		},
		{
			name:      "newest wins",
			files:     []string{"keeper-20260101-000000.sql", "keeper-20260101-000000.tar.gz", "keeper-20260202-000000.sql", "keeper-20260202-000000.tar.gz"},
			wantStamp: "20260202-000000",
		},
		{
			name:      "non-pair files ignored",
			files:     []string{"keeper-20260303-120000.sql", "keeper-20260303-120000.tar.gz", "notes.txt", "old.sql", "keeper-backup.sql"},
			wantStamp: "20260303-120000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
					t.Fatalf("write %s: %v", f, err)
				}
			}

			dump, archive, err := findPair(dir)
			if tt.wantErrPart != "" {
				if err == nil {
					t.Fatalf("findPair(%v) error = nil, want error containing %q", tt.files, tt.wantErrPart)
				}
				if !strings.Contains(err.Error(), tt.wantErrPart) {
					t.Errorf("findPair error = %q, want it to contain %q", err, tt.wantErrPart)
				}
				return
			}
			if err != nil {
				t.Fatalf("findPair(%v): %v", tt.files, err)
			}
			if got := filepath.Base(dump); got != "keeper-"+tt.wantStamp+".sql" {
				t.Errorf("findPair dump = %q, want keeper-%s.sql", got, tt.wantStamp)
			}
			if got := filepath.Base(archive); got != "keeper-"+tt.wantStamp+".tar.gz" {
				t.Errorf("findPair archive = %q, want keeper-%s.tar.gz", got, tt.wantStamp)
			}
		})
	}

	// A missing directory is an error, not a panic.
	if _, _, err := findPair(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("findPair on a missing directory error = nil, want error")
	}
}

// TestSafeJoin covers the tar-slip check (issue 018's restore treats
// the archive as untrusted input): names are joined onto the root, and
// anything escaping it — absolute, "..", or climbing out via dot
// segments — is refused.
func TestSafeJoin(t *testing.T) {
	tests := []struct {
		name  string
		entry string
		want  string // joined path, "" = refused
	}{
		{name: "plain blob path", entry: "blobs/ab/cdef1234", want: "/root/blobs/ab/cdef1234"},
		{name: "dot segments normalise inside", entry: "blobs/./ab/../ab/cdef", want: "/root/blobs/ab/cdef"},
		{name: "absolute", entry: "/etc/passwd"},
		{name: "bare parent", entry: ".."},
		{name: "parent climb", entry: "../etc/passwd"},
		{name: "climb out via segments", entry: "blobs/../../etc/passwd"},
	}
	for _, tt := range tests {
		got, err := safeJoin("/root", tt.entry)
		if tt.want == "" {
			if err == nil {
				t.Errorf("safeJoin(%q) = %q, want refusal", tt.entry, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("safeJoin(%q): %v", tt.entry, err)
			continue
		}
		if got != tt.want {
			t.Errorf("safeJoin(%q) = %q, want %q", tt.entry, got, tt.want)
		}
	}
}

// TestPgDumpMissing checks the missing-toolchain error path (issue
// 018): with no pg_dump on PATH the failure names the tool and the fix,
// and does not hang.
func TestPgDumpMissing(t *testing.T) {
	t.Setenv("PATH", "")
	err := pgDump(t.Context(), "postgres://keeper@localhost/keeper", filepath.Join(t.TempDir(), "dump.sql"))
	if err == nil {
		t.Fatal("pgDump with empty PATH error = nil, want error")
	}
	if !strings.Contains(err.Error(), "pg_dump not found") {
		t.Errorf("error does not name the tool: %v", err)
	}
	if !strings.Contains(err.Error(), "PostgreSQL 18") {
		t.Errorf("error does not say which client is needed: %v", err)
	}
}

// TestBlobArchiveRoundtrip checks the archive half end to end on the
// filesystem alone (no database): blobs laid down the way the store
// writes them (0600 files under blobs/) come back out of the archive
// into a fresh root, byte-identical and with the store's conventions.
func TestBlobArchiveRoundtrip(t *testing.T) {
	src := t.TempDir()
	blobDir := filepath.Join(src, "blobs", "ca")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatalf("mkdir blobs: %v", err)
	}
	content := "solid bracket"
	blobPath := filepath.Join(blobDir, "cafe0000")
	if err := os.WriteFile(blobPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write blob: %v", err)
	}

	archive := filepath.Join(t.TempDir(), "keeper-20260101-000000.tar.gz")
	if err := tarBlobs(src, archive); err != nil {
		t.Fatalf("tarBlobs: %v", err)
	}

	dst := t.TempDir()
	if err := untarBlobs(dst, archive); err != nil {
		t.Fatalf("untarBlobs: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "blobs", "ca", "cafe0000"))
	if err != nil {
		t.Fatalf("read restored blob: %v", err)
	}
	if string(got) != content {
		t.Errorf("restored blob = %q, want %q", got, content)
	}
	info, err := os.Stat(filepath.Join(dst, "blobs", "ca", "cafe0000"))
	if err != nil {
		t.Fatalf("stat restored blob: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("restored blob mode = %o, want 0600 (the store's convention)", perm)
	}
}

// TestTarBlobsMissingDir checks that a store without a blobs directory
// (fresh install, nothing archived yet) still backs up: an empty but
// valid archive — gzip and tar both parse, and the tar holds no entries.
func TestTarBlobsMissingDir(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "keeper-20260101-000000.tar.gz")
	if err := tarBlobs(filepath.Join(t.TempDir(), "store"), archive); err != nil {
		t.Fatalf("tarBlobs on a store without blobs: %v", err)
	}

	f, err := os.Open(archive)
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
	if _, err := tr.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("empty store's archive carries entries: %v", err)
	}
}
