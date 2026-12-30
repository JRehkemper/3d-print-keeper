# Issue 012 — G-code header parser package

- **Status:** in-progress (2026-12-30)
- **Phase:** 3 — Search & G-code
- **Size:** M
- **Depends on:** 001
- **Blocks:** 013

## Goal

`internal/gcode`: parse `;` comments from the head of a G-code file and
extract a structured profile (slicer, version, printer, filament, nozzle,
layer height, est. print time, layer count, filament length) per ADR 0005.
Pure package — no DB, no HTTP. Golden-file tested against real samples.

## Scope

**In:**
- `gcode.Profile` struct with the fields from ARCHITECTURE §4 (`gcode_profile`),
  all nullable/zeroable where the slicer doesn't expose them.
- `Extract(ctx, r io.Reader) (Profile, error)`: reads the first 64 KiB
  (configurable via option), scans `;` comment lines, recognizes dialects:
  - PrusaSlicer / OrcaSlicer
  - Cura
  - generic/other (best effort — extract what patterns match)
- Tolerant: malformed/truncated/comment-free input ⇒ zero-valued fields, no
  error (only I/O errors error).
- Anonymized golden samples in `internal/gcode/testdata/`: one per dialect +
  a comment-free file + a truncated file.

**Out:**
- Toolpath/"deep" parsing (true filament usage) — future, per ADR 0005.
- Footer scanning (v1 reads the head only; note footer as a possible future
  extension).
- DB wiring (issue 013).

## Acceptance criteria

- [ ] Each dialect sample yields the expected fields (golden test).
- [ ] Comment-free file ⇒ all fields zero/empty, no error.
- [ ] Truncated file (partial header) ⇒ best-effort fields, no error.
- [ ] Streaming: reads at most the configured head; never buffers the whole
      file.
- [ ] Field names/units documented in the package doc.
- [ ] Exported identifiers have doc comments.

## Tests

- Golden-file tests per dialect (table-driven: sample → expected Profile).
- Edge cases: empty file, comment-free, truncated, CRLF vs LF, BOM.
- A counting-reader test proving bounded reads.

## Notes

- Samples must be anonymized (GUIDELINES: Testing) — strip machine serials,
  user names, paths.
- Document which slicer versions emit which comments; coverage varies (ADR
  0005 — manual override is the fallback).
- This package is the seam issue 013 drops into the ingest pipeline.
