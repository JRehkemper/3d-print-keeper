# Issue 013 — Wire G-code extraction into ingest

- **Status:** planned
- **Phase:** 3 — Search & G-code
- **Size:** S
- **Depends on:** 005, 012
- **Blocks:** 014

## Goal

When the ingest pipeline stores a `gcode` file, run `gcode.Extract` and upsert
a `gcode_profile` row — without ever overwriting a manually-corrected profile
(ADR 0005). Show the profile on the file/model detail page.

## Scope

**In:**
- Migration: `gcode_profile` table per ARCHITECTURE §4, with
  `source text NOT NULL CHECK IN ('extracted','manual')` and `file_id` UNIQUE
  FK.
- Replace the issue-005 stub seam: `if format == "gcode"` ⇒ `gcode.Extract`
  ⇒ upsert profile with `source='extracted'`.
- Upsert rule: **if an existing row has `source='manual'`, leave it untouched**
  (extraction only fills `extracted` rows or inserts new ones).
- Display: model detail (007) shows the profile fields for gcode files
  (slicer, printer, filament, est. time, …), marking NULLs clearly.

**Out:**
- Manual override editing (014), profile search facets (014).

## Acceptance criteria

- [ ] Importing a gcode file via CLI creates a `gcode_profile` row with
      `source='extracted'` and the parsed fields.
- [ ] Re-importing the same gcode file does not duplicate the profile and
      does not clobber a `manual` profile.
- [ ] A `manual` profile survives re-import unchanged.
- [ ] Non-gcode files create no profile.
- [ ] Detail page shows profile fields (NULLs visible, not blank confusion).
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: extract-on-import, re-import (idempotent),
  manual-preserved-on-reimport, non-gcode (no profile).
- Unit: the upsert/merge rule (extracted vs manual) with a fake DB row.

## Notes

- The merge rule is the subtle part — test it explicitly (this is an error
  path: "don't overwrite human data").
- Keep the seam from 005 clean; this issue should be a small diff.
