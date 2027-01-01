# 0001 — Go server-rendered stack with HTMX

- **Status:** accepted
- **Date:** 2026-12-30

## Context

The app needs interactivity (upload forms, queue status changes, search), but
the owner prefers Go everywhere and a stack that stays simple to run and to
develop agentically. A JS SPA (React/Vue + separate API) would double the
codebase, add a build toolchain, and split the frontend/backend contract
across two languages.

## Decision

- Backend: Go, `net/http` with Go 1.22 routing patterns (no router
  framework).
- Templates: [`templ`](https://github.com/a-h/templ) (type-safe Go codegen
  to `html/template`), codegen wired into `make check`.
- Interactivity: HTMX for partial updates only (form submits, status
  changes). Vendored as a static asset in `internal/web/static/`.
- Deployment: Docker Compose with an app container and `postgres:18-alpine`.

## Consequences

- One language, one binary, no JS build step.
- Full-page reloads are the default; HTMX upgrades specific interactions.
- Every HTMX interaction must have a plain-HTML fallback (works without JS).
- `templ generate` becomes part of the build/check pipeline.
- If interactivity ever outgrows HTMX, that's a new ADR — not a silent
  migration.

## Amendment — the 3D preview (2027-01-01, issue 69)

The interactive 3D preview is that moment: the model detail page carries a
Three.js canvas next to HTMX. Recorded here rather than as a new ADR
because this ADR's decision still holds — Go server-rendered stack, no JS
build step: Three.js is vendored as a static asset (ES modules + an
importmap, pinned, no bundler — the precedent HTMX set), the viewer is
progressive enhancement whose fallback is the server-rendered preview
image (issue 68), and every page still works without JS. ADR 0006's
dependency gate does not fire: the vendored library is a static asset,
not a Go module.
