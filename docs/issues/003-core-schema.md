# Issue 003 — Core schema: blob, formats, models, versions, files

- **Status:** in-progress (2026-12-30)
- **Phase:** 1 — Foundation
- **Size:** M
- **Depends on:** 002
- **Blocks:** 005, 007, 015

## Goal

The core data model from `docs/ARCHITECTURE.md` §4, as one migration:
`blob`, `file_format` (seeded), `model`, `model_version`, `file`. Foreign
keys, uniqueness, and indexes in place. No query layer yet beyond what tests
need.

## Scope

**In:**
- Migration creating:
  - `blob(sha256 char(64) PK, size bigint NOT NULL CHECK (>0), created_at)`
  - `file_format(name text PK, description text)` seeded with: `stl`,
    `gcode`, `3mf`, `step`, `stp`, `obj`, `amf`, `ply`, `off`, `unknown`.
  - `model(id, name, description, source_url, source_site, source_note,
    created_at, updated_at)`
  - `model_version(id, model_id FK, version_no int, label, notes, created_at)`
    with `UNIQUE(model_id, version_no)`
  - `file(id, version_id FK, blob_sha256 FK, original_name, format FK, size,
    created_at)`
- Indexes per ARCHITECTURE §4 (e.g. `file(version_id)`,
  `model_version(model_id, version_no DESC)`).
- `internal/db` query helpers needed to insert/read these rows for tests
  (kept minimal — the full query layer grows in later issues).

**Out:**
- `gcode_profile`, `tag`, `model_tag`, `person`, `print_request` (later
  issues: 009, 010, 013, 015).
- Any HTTP surface.

## Acceptance criteria

- [ ] Migration applies up and down cleanly on a fresh DB (integration test).
- [ ] `UNIQUE(model_id, version_no)` enforced; duplicate rejected.
- [ ] `file.blob_sha256` and `file.format` FKs enforced; orphan rejected.
- [ ] `blob.size > 0` CHECK enforced.
- [ ] Seed rows present after `up`.
- [ ] Append-only migration; documented in `docs/ARCHITECTURE.md` if the
      shape deviates from §4 (it shouldn't).

## Tests

- Integration: apply on clean DB; assert constraints by attempting inserts
  that must fail (duplicate version_no, orphan blob FK, zero size).
- Table-driven where several constraint cases exist.

## Notes

- This is the schema every later issue extends. Deviating from
  ARCHITECTURE §4 requires an ADR update first (GUIDELINES: Migrations).
