// Package storage is a content-addressed blob store on disk (ADR 0002).
//
// A blob's identity is its SHA-256, so identical content is stored exactly
// once (dedup) and the store never needs refcounting or garbage collection
// (archive semantics).
//
// Layout: blobs live under <root>/blobs/<2-char-prefix>/<sha256-hex>, e.g.
// blobs/ab/cdef…. The two-character prefix directory keeps the number of
// entries per directory small.
//
// Writes are atomic and stream end-to-end: content is copied through
// SHA-256 into a temp file inside blobs/ and then renamed into place, so a
// reader never sees a partial blob, a whole file is never buffered in
// memory, and concurrent puts of the same content converge on a single
// object without tearing.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Store is a content-addressed blob store on disk. It is safe for
// concurrent use.
type Store struct {
	root string
}

// New returns a Store rooted at dir, which must not be empty. Blobs are
// kept under dir/blobs; the directory tree is created on first use, not by
// New.
func New(dir string) (*Store, error) {
	if dir == "" {
		return nil, fmt.Errorf("storage: new: root directory must not be empty")
	}
	return &Store{root: dir}, nil
}

// Put streams r into the store and returns the blob's SHA-256 (lowercase
// hex) and its size in bytes. The content is streamed through SHA-256 into
// a temp file and renamed into place (atomic, never buffered whole). If a
// blob with the same hash already exists, the write is skipped and the
// existing hash returned (dedup).
func (s *Store) Put(ctx context.Context, r io.Reader) (string, int64, error) {
	blobsDir := filepath.Join(s.root, "blobs")
	// 0750, not 0755 (gosec G301): the container is single-tenant — the
	// runtime user owns the whole tree — so "other" has no business
	// traversing it. Blob files stay 0600.
	if err := os.MkdirAll(blobsDir, 0o750); err != nil {
		return "", 0, fmt.Errorf("storage: put: create blobs directory: %w", err)
	}

	tmp, err := os.CreateTemp(blobsDir, ".blob-*.tmp")
	if err != nil {
		return "", 0, fmt.Errorf("storage: put: create temp file: %w", err)
	}

	// The temp file is closed and removed unless the content is renamed
	// into place below.
	renamed := false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), &ctxReader{ctx: ctx, r: r}); err != nil {
		return "", 0, fmt.Errorf("storage: put: stream content: %w", err)
	}
	info, err := tmp.Stat()
	if err != nil {
		return "", 0, fmt.Errorf("storage: put: stat temp file: %w", err)
	}
	size := info.Size()

	if err := tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("storage: put: finish temp file: %w", err)
	}

	sum := hex.EncodeToString(h.Sum(nil))
	finalPath := filepath.Join(blobsDir, sum[:2], sum)

	// Dedup: an object with this hash is already stored, so the temp
	// file is discarded and the existing blob kept.
	if _, err := os.Stat(finalPath); err == nil {
		return sum, size, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("storage: put: check existing blob: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(finalPath), 0o750); err != nil {
		return "", 0, fmt.Errorf("storage: put: create blob directory: %w", err)
	}
	if err := os.Rename(tmp.Name(), finalPath); err != nil {
		return "", 0, fmt.Errorf("storage: put: move blob into place: %w", err)
	}
	renamed = true
	return sum, size, nil
}

// Open returns a reader for the blob with the given SHA-256 (lowercase
// hex). A missing or malformed hash yields a wrapped error.
func (s *Store) Open(ctx context.Context, sum string) (io.ReadCloser, error) {
	path, err := blobPath(s.root, sum)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path) // #nosec G304 -- sum is validated as lowercase hex sha256 (blobPath); the path cannot contain separators
	if err != nil {
		return nil, fmt.Errorf("storage: open blob %s: %w", sum, err)
	}
	return f, nil
}

// Exists reports whether the blob with the given SHA-256 (lowercase hex)
// is stored. A malformed hash or any filesystem error counts as "not
// present"; callers that need the underlying error should use Open.
func (s *Store) Exists(ctx context.Context, sum string) bool {
	path, err := blobPath(s.root, sum)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// blobPath returns the filesystem path of the blob with the given SHA-256
// (lowercase hex), rejecting anything that is not exactly 64 hexadecimal
// characters.
func blobPath(root, sum string) (string, error) {
	if len(sum) != sha256.Size*2 || !isHex(sum) {
		return "", fmt.Errorf("storage: blob path: invalid sha256 %q", sum)
	}
	return filepath.Join(root, "blobs", sum[:2], sum), nil
}

// isHex reports whether s consists only of lowercase hexadecimal
// characters.
func isHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// ctxReader wraps r and aborts reads when ctx is cancelled, so a long Put
// stops promptly on shutdown instead of copying the rest of the stream.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

// Read implements io.Reader, failing with the context error when ctx is
// cancelled.
func (cr *ctxReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}
