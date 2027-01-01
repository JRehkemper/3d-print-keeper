// Package backup implements the keeper backup and restore tooling
// (issue 018, roadmap 018). A backup is a pair: a pg_dump of the
// database and a tar.gz of the blob store, written under the backup
// directory with a UTC timestamp; restore rebuilds a clean environment
// from the newest pair. Both halves are required — the database's rows
// reference blobs by sha256 (ADR 0002), so neither half alone recovers
// the collection.
//
// The PostgreSQL 18 client tools (pg_dump, psql) must be on PATH: the
// app image ships them (Dockerfile). pg_dump refuses a client whose
// major version is older than the server's, so a mismatched toolchain
// fails loudly rather than writing a broken dump.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// namePrefix is the file-name prefix of a backup pair; the fixed-width
// UTC timestamp suffix keeps pairs sortable by name, which is how
// restore picks the newest.
const namePrefix = "keeper-"

// pairPattern matches the dump half of a backup pair: the prefix, the
// fixed-width timestamp, and the .sql suffix. The archive half is the
// same name with .tar.gz.
var pairPattern = regexp.MustCompile(`^keeper-(\d{8}-\d{6})\.sql$`)

// Backup writes a backup pair into dir: a pg_dump --clean --if-exists
// of the database at databaseURL (so restore can reapply it over
// existing objects) and a tar.gz of the blobs directory under blobRoot,
// named keeper-<UTC timestamp>.sql and keeper-<UTC timestamp>.tar.gz.
// It returns the two paths. dir is created if missing. If the archive
// half fails the dump is removed — a pair is only ever left whole.
func Backup(ctx context.Context, databaseURL, blobRoot, dir string) (dumpPath, archivePath string, err error) {
	if databaseURL == "" {
		return "", "", errors.New("backup: database URL is required")
	}
	if blobRoot == "" {
		return "", "", errors.New("backup: blob root is required")
	}
	if dir == "" {
		return "", "", errors.New("backup: backup directory is required")
	}

	dumpName, archiveName := backupNames(time.Now())
	dumpPath = filepath.Join(dir, dumpName)
	archivePath = filepath.Join(dir, archiveName)

	// 0750, not 0755 (gosec G301): single-tenant deployment — the
	// runtime user owns the backup tree; "other" needs no access.
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", fmt.Errorf("backup: create backup directory %s: %w", dir, err)
	}

	if err := pgDump(ctx, databaseURL, dumpPath); err != nil {
		return "", "", err
	}
	if err := tarBlobs(blobRoot, archivePath); err != nil {
		// The dump is on disk but the pair would be incomplete: a
		// half-written pair confuses a later restore, so it goes.
		_ = os.Remove(dumpPath)
		return "", "", err
	}
	return dumpPath, archivePath, nil
}

// backupNames returns the dump and archive file names of a backup taken
// at now: the shared UTC timestamp (fixed width, so names sort
// chronologically) with the .sql and .tar.gz suffixes.
func backupNames(now time.Time) (dumpName, archiveName string) {
	stamp := now.UTC().Format("20060102-150405")
	return namePrefix + stamp + ".sql", namePrefix + stamp + ".tar.gz"
}

// Restore rebuilds the database and the blob store from the newest
// backup pair in dir. Restore is destructive by design: the dump's
// --clean statements drop and recreate the keeper's objects, and the
// archive unpacks over the blob store. confirm must be true — the CLI's
// --confirm flag is the gate, and Restore refuses a false confirm so
// the library cannot be driven destructive by accident. The blobs are
// unpacked first: the dump application is the step whose failure
// leaves a recoverable state (the dump reapplies cleanly over itself),
// and until it runs the database is untouched.
func Restore(ctx context.Context, databaseURL, blobRoot, dir string, confirm bool) error {
	if !confirm {
		return errors.New("backup: restore requires confirmation: pass --confirm — it overwrites the database and the blob store")
	}
	if databaseURL == "" {
		return errors.New("backup: database URL is required")
	}
	if blobRoot == "" {
		return errors.New("backup: blob root is required")
	}
	if dir == "" {
		return errors.New("backup: backup directory is required")
	}

	dumpPath, archivePath, err := findPair(dir)
	if err != nil {
		return err
	}

	if err := untarBlobs(blobRoot, archivePath); err != nil {
		return err
	}
	if err := psql(ctx, databaseURL, dumpPath); err != nil {
		return err
	}
	return nil
}

// findPair locates the newest backup pair in dir: the greatest
// timestamped dump (the fixed-width stamps sort chronologically)
// together with its same-stamp .tar.gz sibling. Files that are not
// pair-shaped are ignored. An empty dir or an incomplete pair is an
// error naming what is missing; restore never guesses.
func findPair(dir string) (dumpPath, archivePath string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", fmt.Errorf("backup: read backup directory %s: %w", dir, err)
	}

	var newest string // the newest timestamp found, "" = none yet
	for _, e := range entries {
		m := pairPattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		if m[1] > newest {
			newest = m[1]
		}
	}
	if newest == "" {
		return "", "", fmt.Errorf("backup: no backups found in %s (expected %s<timestamp>.sql plus a .tar.gz sibling)", dir, namePrefix)
	}

	dumpPath = filepath.Join(dir, namePrefix+newest+".sql")
	archivePath = filepath.Join(dir, namePrefix+newest+".tar.gz")
	if _, err := os.Stat(archivePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", fmt.Errorf("backup: the backup pair in %s is incomplete: %s.sql has no %s.tar.gz sibling", dir, namePrefix+newest, namePrefix+newest)
		}
		return "", "", fmt.Errorf("backup: check backup archive %s: %w", archivePath, err)
	}
	return dumpPath, archivePath, nil
}

// pgDump runs pg_dump for databaseURL into path. --clean --if-exists
// makes the dump reappliable over existing objects (restore's job);
// --no-password fails instead of prompting when the URL carries no
// password. pg_dump refuses a client older than the server's major
// version; the command's output is the error's context either way.
func pgDump(ctx context.Context, databaseURL, path string) error {
	bin, err := exec.LookPath("pg_dump")
	if err != nil {
		return fmt.Errorf("backup: pg_dump not found in PATH (install the PostgreSQL 18 client — the app image ships it): %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, "--clean", "--if-exists", "--no-password", "--file", path, databaseURL) // #nosec G204 -- bin is a fixed client name resolved via exec.LookPath; the args are fixed flags plus operator-configured path/URL; no shell is involved
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("backup: pg_dump: %w: %s", err, tailLines(string(out)))
	}
	return nil
}

// psql applies a dump to databaseURL with ON_ERROR_STOP=1: the first
// failing statement aborts the run instead of leaving a half-applied
// schema behind unnoticed. -w fails instead of prompting for a
// password. The command's output is the error's context.
func psql(ctx context.Context, databaseURL, dumpPath string) error {
	bin, err := exec.LookPath("psql")
	if err != nil {
		return fmt.Errorf("backup: psql not found in PATH (install the PostgreSQL 18 client — the app image ships it): %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, "-w", "-v", "ON_ERROR_STOP=1", "-f", dumpPath, databaseURL) // #nosec G204 -- bin is a fixed client name resolved via exec.LookPath; the args are fixed flags plus operator-configured path/URL; no shell is involved
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("backup: psql: %w: %s", err, tailLines(string(out)))
	}
	return nil
}

// tarBlobs writes a tar.gz of the blobs directory under blobRoot, with
// entry paths relative to blobRoot ("blobs/<prefix>/<sha>") — the
// layout untarBlobs unpacks. A store without a blobs directory (fresh
// install) yields an empty archive: there is nothing to back up yet.
func tarBlobs(blobRoot, path string) error {
	f, err := os.Create(path) // #nosec G304 -- path is the operator's backup dir joined with a timestamped name (backupNames); no user-controlled component
	if err != nil {
		return fmt.Errorf("backup: create blob archive %s: %w", path, err)
	}

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	blobsDir := filepath.Join(blobRoot, "blobs")
	err = filepath.WalkDir(blobsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// The walk root missing means no blobs directory yet:
			// an empty archive, not an error.
			if errors.Is(err, os.ErrNotExist) && d == nil {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(blobRoot, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr := &tar.Header{
			Name:    filepath.ToSlash(rel),
			Mode:    int64(info.Mode().Perm()),
			ModTime: info.ModTime(),
		}
		switch {
		case d.IsDir():
			hdr.Typeflag = tar.TypeDir
		case info.Mode().IsRegular():
			hdr.Typeflag = tar.TypeReg
			hdr.Size = info.Size()
		default:
			// The store writes directories and regular files only;
			// anything else is refused rather than silently dropped.
			return fmt.Errorf("backup: blob directory %s: unexpected entry %s (type %v)", blobsDir, rel, d.Type())
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil
		}
		src, err := os.Open(p) // #nosec G122,G304 -- p is a path inside this command's own blob store (single-tenant DATA_DIR, content-addressed names); os.Root confinement is a candidate hardening, not a threat model here
		if err != nil {
			return err
		}
		// A read-only open's close cannot fail meaningfully; the
		// copy's error is the one that matters.
		defer func() { _ = src.Close() }()
		if _, err := io.Copy(tw, src); err != nil {
			return err
		}
		return nil
	})

	// Whatever happened, the archive is finished or discarded: a
	// partial archive is not a backup.
	if err != nil {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("backup: archive blob directory %s: %w", blobsDir, err)
	}
	if err := tw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("backup: finish blob archive %s: %w", path, err)
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("backup: finish blob archive %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("backup: write blob archive %s: %w", path, err)
	}
	return nil
}

// untarBlobs unpacks a backup archive over blobRoot. Entry names are
// joined onto the root only after a tar-slip check (absolute names and
// ".." segments are refused — restore treats the archive as untrusted
// input even though only keeper backup writes it), and entries that are
// not regular files or directories are refused. Files land 0600 and
// directories 0750 — matching the blob store's on-disk convention
// (single-tenant: the runtime user owns the tree), so restored blobs
// are indistinguishable from stored ones.
func untarBlobs(blobRoot, path string) error {
	f, err := os.Open(path) // #nosec G304 -- path comes from --from DIR plus the newest pair's timestamped names; operator-managed backup storage
	if err != nil {
		return fmt.Errorf("backup: open blob archive %s: %w", path, err)
	}
	// Both closes below are read-path: the archive's content is what
	// matters, the closes cannot fail meaningfully.
	defer func() { _ = f.Close() }()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("backup: read blob archive %s: %w", path, err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("backup: read blob archive %s: %w", path, err)
		}

		target, err := safeJoin(blobRoot, hdr.Name)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return fmt.Errorf("backup: create directory %s: %w", target, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return fmt.Errorf("backup: create directory %s: %w", filepath.Dir(target), err)
			}
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- target passed safeJoin's tar-slip check (absolute names and ".." segments refused); the archive is operator-managed input restored behind --confirm
			if err != nil {
				return fmt.Errorf("backup: write blob %s: %w", target, err)
			}
			if _, err := io.Copy(out, tr); err != nil { // #nosec G110 -- the archive is operator-managed backup input (restore requires --confirm); the tar reader bounds each entry to its declared size
				_ = out.Close()
				return fmt.Errorf("backup: write blob %s: %w", target, err)
			}
			if err := out.Close(); err != nil {
				return fmt.Errorf("backup: finish blob %s: %w", target, err)
			}
		default:
			return fmt.Errorf("backup: blob archive %s: unexpected entry %q (type %d)", path, hdr.Name, hdr.Typeflag)
		}
	}
}

// safeJoin joins a tar entry name onto root, refusing anything that
// would escape the root: absolute names and ".." segments (the tar-slip
// check). Dot segments normalise inside the root.
func safeJoin(root, name string) (string, error) {
	cleaned := filepath.Clean(name)
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("backup: blob archive entry %q escapes the blob root", name)
	}
	return filepath.Join(root, cleaned), nil
}

// tailLines returns the last lines of a command's output — the tail
// carries the error and the head is noise; long outputs are capped so
// the wrapped error stays readable.
func tailLines(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(no output)"
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	return strings.Join(lines, "\n")
}
