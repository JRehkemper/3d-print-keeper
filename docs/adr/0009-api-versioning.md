# 0009 — Machine-facing endpoints are versioned under /api/v1/

- **Status:** accepted
- **Date:** 2026-12-31

## Context

The owner wants the HTTP API versioned so future breaking changes can ship
without breaking existing consumers. The machine-facing surface already has
consumers or will: `/healthz` is the liveness probe used by orchestration
(the compose healthcheck), and `/files/{id}/download` is the blob URL
external clients use (issues #33/#40/#41 — local download clients). The
rest of the surface is server-rendered UI — pages, form handlers, static
assets — which evolves with the app itself and has no external consumers.

## Decision

- Machine-facing endpoints mount under the version prefix `/api/v1/`:
  - `GET /api/v1/healthz` — liveness JSON (kept from issue 001).
  - `GET /api/v1/files/{id}/download` — file blob download (issue 007).
- Server-rendered pages (`/`, `/models/…`, `/people/…`) and `/static/…`
  stay unversioned: they are the UI, not the API.
- New machine-facing endpoints (upload API, search API, client-facing
  listings) land under `/api/v1/` from day one.
- A future v2 with breaking changes coexists with v1: v1 endpoints are
  kept until their consumers migrate, and never change in a breaking way.
- The old unversioned paths are not redirected — the app is early
  development with no released consumers, so the move is a clean break.

## Consequences

- The compose healthcheck, README, and ARCHITECTURE.md reference the new
  paths; the move updates them in the same change.
- External clients (download clients, probes) target stable versioned URLs;
  future breaking changes become additive (v2) instead of destructive.
- The web layer gains a convention: when adding an endpoint, first ask
  "machine or human?" — machine ⇒ `/api/v1/`.
