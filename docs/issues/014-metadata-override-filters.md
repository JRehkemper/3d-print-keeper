# Issue 014 — Manual metadata override & search filters

- **Status:** planned
- **Phase:** 3 — Search & G-code
- **Size:** M
- **Depends on:** 011, 013
- **Blocks:** —

## Goal

Let the owner correct G-code metadata by hand (extraction is best-effort,
coverage varies per slicer — ADR 0005), and filter search by those metadata
facets so "find the right G-code for printer X / filament Y / ~2h" works.

## Scope

**In:**
- Edit form on the file/model detail page for `gcode_profile` fields: edit
  any field ⇒ set `source='manual'`, `updated_at=now`. HTMX form with
  plain-HTML fallback.
- Extend `search.Search` opts + the search page with facets: printer,
  filament, est. print time range (e.g. `?time_max=2h`), combining with `q`
  and the existing tag/format facets (011).
- A "compatible G-code" hint is **out of scope** here (that's a reuse
  feature; note it as a possible future issue).

**Out:**
- Bulk metadata editing, auto-correcting extraction, per-model metadata
  inheritance.

## Acceptance criteria

- [ ] Editing a profile field flips `source` to `manual` and persists.
- [ ] After a manual edit, re-importing the same file does **not** overwrite
      the manual value (ties into 013's rule — regression-tested here).
- [ ] Search facets (`printer`, `filament`, `time_max`) narrow results and
      combine with `q` and tag/format.
- [ ] NULL metadata fields are excluded from facet matches (not treated as
      empty-string matches).
- [ ] Works without JS.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: edit→manual, manual survives re-import
  (regression), each facet filters, facets combine with `q`, NULL exclusion.
- Unit: facet SQL construction / opts handling.

## Notes

- This closes the "reuse G-code" loop: search by the metadata extracted in
  012/013, corrected by hand where the slicer was sparse.
- Keep `search.Search` opts extensible for the person facet (016).
