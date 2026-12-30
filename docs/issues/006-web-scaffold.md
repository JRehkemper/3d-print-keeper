# Issue 006 — Web scaffold: router, layout, static assets

- **Status:** in-progress (2026-12-30)
- **Phase:** 2 — Models & UI
- **Size:** M
- **Depends on:** 001
- **Blocks:** 007, 010, 019

## Goal

The web app's structural foundation: `net/http` router (Go 1.22 patterns),
a `templ` base layout (header/nav/footer), vendored HTMX + CSS, error pages,
and minimal middleware. No model pages yet — those come in 007.

## Scope

**In:**
- `internal/web`: router wiring with Go 1.22 method+path patterns
  (`GET /{$}`, `GET /models/{$}`, …). No router framework (ADR 0006).
- `templ` base layout: `layout.templ` with header, nav (links: Models,
  Search [stub], Queue [stub], Tags [stub]), footer. `templ generate` wired
  into `make check`.
- Vendor `htmx.min.js` + a small `app.css` into `internal/web/static/`;
  serve `/static/`.
- Middleware: request logging (structured, minimal) + panic recovery
  (500 page, no stack trace leaked to the client).
- Error pages: 404 and 500 rendered through the layout.
- `/healthz` stays (from 001).

**Out:**
- Model/tag/queue pages and handlers (007, 009, 016).
- Auth (ADR 0003 — none in v1).

## Acceptance criteria

- [ ] `GET /` renders the layout (nav + footer) — 200, valid HTML.
- [ ] `/static/htmx.min.js` and `/static/app.css` served correctly.
- [ ] Unknown route ⇒ 404 page through the layout; a panicking handler ⇒
      500 page, recovery middleware logs the error.
- [ ] `make check` runs `templ generate` and passes.
- [ ] Every page works without JS (HTMX is additive only — GUIDELINES).
- [ ] Exported identifiers have doc comments.

## Tests

- Handler tests via `httptest`: `/` renders, static files served, 404,
  500-recovery. Table-driven for status codes.
- Layout render test (golden or snapshot of key elements).

## Notes

- Establish the handler/package conventions here (one file per page group,
  `*render` helpers) so later issues slot in without churn.
- The nav stub links (Search/Queue/Tags) will 404 until their issues land —
  acceptable, or hide them until implemented; pick one and note it.
  - Decision (2026-12-30): keep them visible. The nav shows the planned
    shape of the app, and the 404 page explains itself. Noted in
    `internal/web/layout.templ`.
