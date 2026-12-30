# Issue 007 — Model list, detail & file download

- **Status:** planned
- **Phase:** 2 — Models & UI
- **Size:** M
- **Depends on:** 003, 006
- **Blocks:** 008, 009

## Goal

Browse what's in the archive: a model list (paginated, sortable) and a model
detail page showing its versions (newest first) and the files in each, with
the ability to **download any file** (streams the blob with the original
filename).

## Scope

**In:**
- `GET /models`: list, paginated (`?page=&size=`), sortable by name /
  updated-at. Shows name, version count, file count, source badge if present.
- `GET /models/{id}`: detail — version timeline (newest first), each version
  lists its files (original name, format, size, download link).
- `GET /files/{id}/download`: streams the blob via `storage.Open`, sets
  `Content-Disposition: attachment; filename="<original_name>"`, correct
  `Content-Type` where known. Missing file/blob ⇒ 404/wrapped error.
- Query layer in `internal/db` for models/versions/files (read paths only —
  writes come with 008).

**Out:**
- Upload forms (008), tags (009), search (011), delete (future).

## Acceptance criteria

- [ ] `/models` lists seeded models, paginates correctly, sorts by name.
- [ ] `/models/{id}` shows all versions newest-first with their files.
- [ ] Download returns byte-identical content to the stored blob, with the
      original filename in `Content-Disposition`.
- [ ] Missing model / file / blob ⇒ 404 (not a 500, not a panic).
- [ ] Pages render through the 006 layout and work without JS.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration (seeded DB): list pagination/sorting, detail rendering,
  download bytes + headers, 404 paths. Table-driven.
- Helper: a `db.TestDB` seed helper reused by later issues (document it).

## Notes

- Download must stream (no full-file buffering) — reuse `storage.Open`
  directly with `io.Copy`.
- This issue establishes the read-query conventions the write issues follow.
