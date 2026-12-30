# 0004 — Postgres full-text search first; semantic search deferred

- **Status:** accepted
- **Date:** 2026-12-30

## Context

"Great search" must find models by name, description, tags, version notes,
and G-code metadata (printer, filament). The owner wants rich search but the
stack must stay simple. Vector/embedding search (pgvector) would add an
extension, an embedding pipeline, and model choices — heavy for a personal
archive where the search space is small and well-labelled.

## Decision

- v1 search = PostgreSQL full-text search: `websearch_to_tsquery` over
  `model.name`, `model.description`, `model_version.label/notes`,
  `tag.name`, joined at query time and ranked with `ts_rank`.
- Faceted filters combine with the query: tag, format, printer, filament,
  est. print time range, person.
- Indexing starts with an expression GIN index on the model's name+description;
  upgrade to a trigger-maintained `tsvector` column only if joins dominate
  (measure first — personal scale makes joins cheap).
- **Seam:** a `search.Search` interface
  (`Query(ctx, opts) ([]Result, error)`) so a future pgvector/embedding
  implementation can be added without touching handlers.

## Consequences

- No external services, no new extensions in v1.
- Search quality depends on good names/descriptions/tags — the UI must make
  adding those easy (issues 008–009).
- Semantic search is possible later without schema rework: new table + index
  behind the same interface. That's a future issue, not v1.
