# Issue 005 — Ingest service & CLI import

- **Status:** planned
- **Phase:** 1 — Foundation
- **Size:** M
- **Depends on:** 003, 004
- **Blocks:** 008, 013, 018, 021

## Goal

`internal/ingest`: one pipeline that turns "a file + a target" into stored
rows. Exposed via `keeper import <path>`. This is the single entry point all
later import paths (web upload 008, folder watcher 021) reuse (ADR 0002).

## Scope

**In:**
- `internal/format`: extension → `file_format` name mapping (lowercased
  extension, known formats from the seeded table, unknown ⇒ `unknown`).
- `internal/ingest.Pipeline` with injected `*sql.DB` and `storage.Store`:
  1. stream SHA-256 → `blob` store `Put`
  2. insert/verify `blob` row
  3. detect format
  4. resolve target:
     - `--model <id>` ⇒ next `version_no` of that model (error if model
       missing)
     - `--new <name>` ⇒ create model + version 1
  5. insert `file` row (version, blob, original_name, format, size)
  6. G-code extraction hook: **stubbed here** — a clearly-marked seam
     (`if format == "gcode" { /* wired in issue 013 */ }`), no parsing yet.
- `keeper import <path> [--model ID | --new NAME] [--label TEXT]`:
  prints the resulting sha256, size, format, and created model/version/file
  ids. Non-zero exit + wrapped error on failure.
- Size cap from `UPLOAD_MAX_BYTES` (default 512 MiB); exceeding ⇒ clear error.

**Out:**
- G-code parsing (issue 012/013), HTTP upload (008), dedup-across-versions
  policy beyond "same bytes ⇒ same blob".

## Acceptance criteria

- [ ] `keeper import file.stl --new "Bracket"` creates model+version+file;
      prints ids and sha.
- [ ] `keeper import file.stl --model <id>` adds a new version to that model.
- [ ] Importing the same file twice ⇒ **one blob**, two `file` rows (each in
      its own version) — idempotent re-import (the folder-watcher property).
- [ ] Unknown extension ⇒ stored with format `unknown`, still succeeds.
- [ ] Missing model id / missing file / oversize file ⇒ wrapped error,
      non-zero exit, no partial rows.
- [ ] Streaming: no full-file buffering.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration (real Postgres + temp blob dir), table-driven: new model,
  existing model, dedup (same content twice), unknown extension, oversize
  file, missing file, missing model.
- Unit: `internal/format` mapping table (known, case-insensitive, unknown).

## Notes

- The G-code seam must be obvious so issue 013 can drop in the parser without
  restructuring. Leave a `// TODO(013)`-style marker referencing the issue.
- This pipeline is the contract issue 021 (watcher) will call repeatedly.
