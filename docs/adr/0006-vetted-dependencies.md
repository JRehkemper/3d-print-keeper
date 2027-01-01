# 0006 — Vetted dependency set

- **Status:** accepted
- **Date:** 2026-12-30

## Context

Global rules require preferring the standard library and asking before adding
dependencies. The owner approved a small, pre-vetted set to keep the codebase
auditable and agentically developable, while avoiding hand-rolling what the
ecosystem already solves well.

## Decision

Pre-approved Go modules (and nothing else without an explicit ask + ADR
update before it lands in `go.mod`):

| Module | Why |
|---|---|
| `github.com/jackc/pgx/v5` | The de-facto PostgreSQL driver; `database/sql` needs a driver, pgx is the standard choice |
| `github.com/a-h/templ` | Type-safe template codegen; pairs with HTMX (ADR 0001) |
| `github.com/golang-migrate/migrate/v4` | Battle-tested migration runner; embedded FS for our `migrations/` |

Static assets (not Go modules):

- `htmx.min.js` + CSS vendored in `internal/web/static/`.
- Three.js (ES modules, the STL loader, and orbit controls) vendored in
  `internal/web/static/vendor/three/`, pinned at 0.188.0 with the
  provenance recorded in that directory's `VERSION` file (issue 69, the
  ADR 0001 amendment).

Explicitly **not** pre-approved (require an ADR when introduced):

- `sqlx` (plain `database/sql` + pgx is enough for now)
- `chi`/`echo`/routers (Go 1.22 `net/http` patterns suffice)
- ORMs (GORM, ent, …)
- `fsnotify` (folder watcher, issue 021)
- OIDC libraries (issue 019)
- Vector/embedding libraries (future, behind ADR 0004's seam)

## Consequences

- Small, auditable dependency surface; every future dependency is a conscious
  decision, recorded.
- `go.mod` changes outside this set must be flagged in review/PR.
- If the approved set ever proves insufficient, supersede this ADR rather
  than editing it.
