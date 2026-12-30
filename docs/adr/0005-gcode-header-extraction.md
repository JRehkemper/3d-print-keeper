# 0005 — G-code metadata via header comments with manual override

- **Status:** accepted
- **Date:** 2026-12-30

## Context

The owner wants to extract printer, filament type, and print length from G-code
"to choose the right gcode for the model". G-code is a text format whose
slicers emit useful metadata as `;` comments in the header (and sometimes a
footer). Full toolpath parsing (counting G1 E-moves for true filament usage)
is far more work and only pays off if real measured numbers are needed —
estimated values from the slicer are usually sufficient for choosing.

## Decision

- `internal/gcode` parses the **first 64 KiB** (configurable) of `;` comments
  for known slicer dialects: PrusaSlicer/OrcaSlicer, Cura, and generic/other
  (best effort).
- Extract what the slicer exposes: printer profile, slicer name/version,
  filament type, nozzle diameter, layer height, estimated print time, and
  where available layer count / filament length.
- Missing fields stay `NULL`. The UI (issue 014) lets the user fill or
  correct any field.
- A `gcode_profile.source` column (`extracted` | `manual`) records provenance.
  **Extraction never overwrites a `manual` row** — once a human corrects a
  field, re-importing must not clobber it.
- **No toolpath/"deep" parsing in v1.** If measured filament usage becomes
  necessary, that's a new issue + ADR.

## Consequences

- Cheap to implement and test (golden files per dialect in
  `internal/gcode/testdata/`, anonymized).
- Coverage varies by slicer — some fields will often be NULL; the manual
  override is the reliable fallback, not an afterthought.
- "Which G-code fits printer X / filament Y / ~2h?" becomes a search filter
  (issue 014), closing the reuse loop.
