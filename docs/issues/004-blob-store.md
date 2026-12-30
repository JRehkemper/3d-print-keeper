# Issue 004 — Blob store package

- **Status:** done (2026-12-30 — merged as PR #27: internal/storage
  content-addressed blob store; GitHub issue #6 closed by the merge)
- **Phase:** 1 — Foundation
- **Size:** S
- **Depends on:** 001
- **Blocks:** 005

## Goal

`internal/storage`: a content-addressed blob store on disk. Put a stream, get
back `(sha256, size)`; open a blob by hash. Dedup and atomicity fall out of
the design (ADR 0002). Pure package — no DB, no HTTP.

## Scope

**In:**
- `Put(ctx, r io.Reader) (sha256, int64, error)` — streams through SHA-256,
  writes to a temp file, `rename`s into `blobs/<2-char-prefix>/<sha>`
  (atomic). If the blob already exists, skip the write and return the same
  hash (dedup).
- `Open(ctx, sha256) (io.ReadCloser, error)` — returns the bytes; wrapped
  error if missing.
- `Exists(ctx, sha256) bool`.
- Configurable root dir (from `DATA_DIR`); created on first use.
- Streaming end-to-end: never buffer a whole file in memory.

**Out:**
- DB rows (the `blob` table insert happens in the ingest pipeline, issue 005).
- Deletion/GC (archive semantics — no refcounting, ADR 0002).

## Acceptance criteria

- [ ] Two `Put`s of identical content ⇒ one object on disk, same hash both
      times, `size` correct.
- [ ] `Open` returns byte-identical content; missing hash ⇒ wrapped error.
- [ ] Concurrent `Put`s of the same content are safe (no torn file, no error).
- [ ] No full-file buffering (assert via a large-ish test file / io.Reader
      that would OOM if buffered — or a counting reader proving streaming).
- [ ] Exported identifiers have doc comments.

## Tests

- Table-driven unit tests: empty file, small file, large file (streaming),
  dedup (same content twice), concurrent same-content puts, missing blob,
  unwritable root dir.
- Error paths wrapped with context (`fmt.Errorf("storage: %w", err)`).

## Notes

- Path layout `blobs/ab/cdef…` keeps directories from getting too deep;
  document the layout in the package doc.
