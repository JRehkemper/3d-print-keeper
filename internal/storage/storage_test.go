package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// maxChunkReader wraps r and records the largest chunk size it was asked
// to read. A streaming implementation (io.Copy) keeps this at 32 KiB; an
// implementation that buffers the whole content would show huge chunks —
// this is how the tests prove Put never buffers a whole file.
type maxChunkReader struct {
	r   io.Reader
	max int
}

// Read implements io.Reader, recording the chunk size before delegating.
func (m *maxChunkReader) Read(p []byte) (int, error) {
	if len(p) > m.max {
		m.max = len(p)
	}
	return m.r.Read(p)
}

// infiniteReader produces data forever and never returns io.EOF, so a Put
// reading from it only stops when the context is cancelled.
type infiniteReader struct{}

// Read implements io.Reader, always filling p.
func (infiniteReader) Read(p []byte) (int, error) {
	for i := range len(p) {
		p[i] = 'x'
	}
	return len(p), nil
}

// newStore returns a Store rooted at a fresh temp directory, together with
// that directory.
func newStore(t *testing.T) (*storage.Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := storage.New(dir)
	if err != nil {
		t.Fatalf("storage.New(%q): %v", dir, err)
	}
	return s, dir
}

// sum returns the lowercase hex SHA-256 of content.
func sum(content []byte) string {
	return hex.EncodeToString(sha256Sum(content))
}

// sha256Sum returns the SHA-256 digest of content.
func sha256Sum(content []byte) []byte {
	d := sha256.Sum256(content)
	return d[:]
}

// countBlobs counts the files under <dir>/blobs. Temp files are transient
// and gone by the time tests assert, so the count equals the number of
// stored objects.
func countBlobs(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(filepath.Join(dir, "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("count blobs under %s: %v", dir, err)
	}
	return n
}

// TestPutOpenRoundTrip checks Put/Open/Exists for empty, small, and large
// content: correct hash and size, byte-identical content back, the
// documented on-disk layout, and streaming (no huge read chunks).
func TestPutOpenRoundTrip(t *testing.T) {
	s, dir := newStore(t)
	ctx := t.Context()

	tests := []struct {
		name    string
		content []byte
	}{
		{name: "empty", content: nil},
		{name: "small", content: []byte("hello, 3d print keeper")},
		{name: "large", content: bytes.Repeat([]byte("x"), 8<<20)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &maxChunkReader{r: bytes.NewReader(tt.content)}
			gotSum, gotSize, err := s.Put(ctx, r)
			if err != nil {
				t.Fatalf("Put(%s): %v", tt.name, err)
			}
			if gotSum != sum(tt.content) {
				t.Errorf("Put hash = %s, want %s", gotSum, sum(tt.content))
			}
			if gotSize != int64(len(tt.content)) {
				t.Errorf("Put size = %d, want %d", gotSize, len(tt.content))
			}
			if r.max > 64*1024 {
				t.Errorf("Put read in %d-byte chunks — content must be streamed, not buffered", r.max)
			}

			f, err := s.Open(ctx, gotSum)
			if err != nil {
				t.Fatalf("Open(%s): %v", gotSum, err)
			}
			got, err := io.ReadAll(f)
			if err != nil {
				t.Fatalf("read blob: %v", err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("close blob: %v", err)
			}
			if !bytes.Equal(got, tt.content) {
				t.Errorf("Open returned %d bytes, want content identical to the %d bytes put", len(got), len(tt.content))
			}

			if !s.Exists(ctx, gotSum) {
				t.Errorf("Exists(%s) = false after Put", gotSum)
			}

			// The documented layout: blobs/<2-char-prefix>/<sha256>.
			path := filepath.Join(dir, "blobs", gotSum[:2], gotSum)
			if _, err := os.Stat(path); err != nil {
				t.Errorf("blob not at documented path %s: %v", path, err)
			}
		})
	}
}

// TestPutDedup checks that two puts of identical content produce one
// object on disk with the same hash and size both times.
func TestPutDedup(t *testing.T) {
	s, dir := newStore(t)
	ctx := t.Context()
	content := []byte("dedup me, twice")

	sum1, size1, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("first Put: %v", err)
	}
	sum2, size2, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("second Put: %v", err)
	}

	if sum1 != sum2 || sum1 != sum(content) {
		t.Errorf("Put hashes = (%s, %s), want both %s", sum1, sum2, sum(content))
	}
	if size1 != size2 || size1 != int64(len(content)) {
		t.Errorf("Put sizes = (%d, %d), want both %d", size1, size2, len(content))
	}
	if n := countBlobs(t, dir); n != 1 {
		t.Errorf("blobs on disk = %d, want 1 (dedup)", n)
	}
}

// TestPutConcurrent checks that concurrent puts of the same content are
// safe: no errors, one object, intact content.
func TestPutConcurrent(t *testing.T) {
	s, dir := newStore(t)
	ctx := t.Context()
	content := bytes.Repeat([]byte("c"), 1<<20)

	const workers = 8
	sums := make(chan string, workers)
	errs := make(chan error, workers)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			sum, _, err := s.Put(ctx, bytes.NewReader(content))
			sums <- sum
			errs <- err
		})
	}
	wg.Wait()
	close(sums)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Put: %v", err)
		}
	}
	for got := range sums {
		if got != sum(content) {
			t.Errorf("concurrent Put hash = %s, want %s", got, sum(content))
		}
	}
	if n := countBlobs(t, dir); n != 1 {
		t.Errorf("blobs on disk = %d, want 1 (dedup)", n)
	}

	f, err := s.Open(ctx, sum(content))
	if err != nil {
		t.Fatalf("Open after concurrent puts: %v", err)
	}
	defer func() { _ = f.Close() }()
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Error("blob content is torn or wrong after concurrent puts")
	}
}

// TestOpenMissingAndInvalid checks the Open error paths: a missing blob
// and malformed hashes.
func TestOpenMissingAndInvalid(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()

	if _, _, err := s.Put(ctx, bytes.NewReader([]byte("x"))); err != nil {
		t.Fatalf("Put: %v", err)
	}

	missing := strings.Repeat("0", 64)
	t.Run("missing blob", func(t *testing.T) {
		_, err := s.Open(ctx, missing)
		if err == nil {
			t.Fatal("Open of missing blob = nil error, want error")
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Open error = %v, want it to wrap fs.ErrNotExist", err)
		}
		if !strings.Contains(err.Error(), "storage:") {
			t.Errorf("Open error = %v, want it wrapped with storage: context", err)
		}
		if s.Exists(ctx, missing) {
			t.Error("Exists of missing blob = true, want false")
		}
	})

	for _, tc := range []struct {
		name string
		sum  string
	}{
		{name: "too short", sum: "abc"},
		{name: "non-hex character", sum: strings.Repeat("g", 64)},
		{name: "uppercase hex", sum: strings.Repeat("A", 64)},
	} {
		t.Run("invalid hash "+tc.name, func(t *testing.T) {
			_, err := s.Open(ctx, tc.sum)
			if err == nil {
				t.Fatalf("Open(%q) = nil error, want error", tc.sum)
			}
			if !strings.Contains(err.Error(), "invalid sha256") {
				t.Errorf("Open(%q) error = %v, want it to mention the invalid hash", tc.sum, err)
			}
			if s.Exists(ctx, tc.sum) {
				t.Errorf("Exists(%q) = true, want false", tc.sum)
			}
		})
	}
}

// TestPutContextCancellation checks that Put honours its context: a
// cancelled context fails immediately, and a deadline stops an endless
// stream.
func TestPutContextCancellation(t *testing.T) {
	s, _ := newStore(t)

	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err := s.Put(ctx, bytes.NewReader([]byte("some content")))
		if err == nil {
			t.Fatal("Put with cancelled context = nil error, want error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Put error = %v, want it to wrap context.Canceled", err)
		}
	})

	t.Run("deadline while streaming", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		_, _, err := s.Put(ctx, infiniteReader{})
		if err == nil {
			t.Fatal("Put with deadline = nil error, want error")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Put error = %v, want it to wrap context.DeadlineExceeded", err)
		}
	})
}

// TestPutUnwritableRoot checks that a root directory which cannot be
// written to produces a wrapped error.
func TestPutUnwritableRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("unwritable-directory test needs a non-root user (root bypasses file permissions)")
	}

	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatalf("chmod read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })

	s, err := storage.New(filepath.Join(ro, "data"))
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

	_, _, err = s.Put(t.Context(), bytes.NewReader([]byte("x")))
	if err == nil {
		t.Fatal("Put into unwritable root = nil error, want error")
	}
	if !strings.Contains(err.Error(), "storage: put:") {
		t.Errorf("Put error = %v, want it wrapped with storage: put: context", err)
	}
}

// TestNewEmptyRoot checks that New rejects an empty root directory.
func TestNewEmptyRoot(t *testing.T) {
	_, err := storage.New("")
	if err == nil {
		t.Fatal(`storage.New("") = nil error, want error`)
	}
	if !strings.Contains(err.Error(), "storage:") {
		t.Errorf("New error = %v, want it wrapped with storage: context", err)
	}
}
