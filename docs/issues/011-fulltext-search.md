# Issue 011 — Full-text search

- **Status:** planned
- **Phase:** 3 — Search & G-code
- **Size:** M
- **Depends on:** 009
- **Blocks:** 014

## Goal

A search page that finds models by name, description, tags, and version
labels/notes, ranked, with the first facets (tag, format). Implements the
`search.Search` seam from ADR 0004 so semantic search can be added later
without touching handlers.

## Scope

**In:**
- `GET /search?q=…`: `websearch_to_tsquery` over `model.name`,
  `model.description`, `model_version.label/notes`, `tag.name` (joined at
  query time), ranked with `ts_rank`. Empty `q` ⇒ show all models (or a
  friendly prompt — pick one, document it).
- Facets on the search page: tag (from 009), format (of any file in the
  model's versions). Combined with the query via `AND`.
- Expression GIN index on `to_tsvector(model.name || ' ' || model.description)`
  (measure; trigger-maintained column is the documented upgrade path, not
  built here).
- `internal/search`: `Search` interface (`Query(ctx, opts) ([]Result, error)`)
  + the FTS implementation behind it. Handlers depend on the interface.
- Friendly empty-state when no results.

**Out:**
- Printer/filament/time facets (014), person facet (016), embeddings (future).

## Acceptance criteria

- [ ] Searching a term present in name/description/tag/version-notes returns
      the model, ranked sensibly.
- [ ] `?tag=` and `?format=` narrow results and combine with `q`.
- [ ] No results ⇒ friendly empty state (not an error).
- [ ] Query is parameterized (no SQL injection via `q`).
- [ ] Handlers depend on `search.Search`, not the FTS implementation.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration with seeded fixtures, table-driven: match-by-field, no-match,
  ranking (more matches rank higher), tag/format facets, injection attempt is
  inert, empty query behavior.

## Notes

- Personal scale ⇒ joins are fine; if benchmarks show otherwise, the
  trigger-maintained `tsvector` column is the recorded next step (ADR 0004).
- Keep `opts` extensible so 014/016 facets slot in without interface churn.
