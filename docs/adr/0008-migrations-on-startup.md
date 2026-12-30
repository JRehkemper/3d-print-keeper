# 0008 — Migrations run on every startup

- **Status:** accepted
- **Date:** 2026-12-30

## Context

The owner wants the schema to stay in sync with the binary without a separate
deploy step: whenever `keeper serve` starts, the database should be migrated
to the version the binary expects. This keeps a single command
(`docker compose up` / `keeper serve`) bringing the whole stack to a
consistent, running state.

## Decision

- `keeper serve` runs `migrate up` automatically on startup, before serving.
  If migration fails, the process exits with a clear wrapped error — it does
  **not** serve against a half-migrated database.
- Migrations must be **idempotent** and safe to re-run: starting twice must
  not double-apply or error.
- The `keeper migrate` subcommand (`up` / `down N` / `status`) remains for
  manual operations and debugging.
- Deployment stays a single step: `docker compose up` (the app migrates on
  boot).

## Consequences

- No separate "run migrations" step to forget; the app is always
  schema-correct when it serves.
- Restarts are safe (idempotent migrations).
- A broken migration blocks startup loudly — fail fast, don't serve
  inconsistent data. That is the desired behaviour.
- Assumes a single app instance (single-user v1, ADR 0003). If instances are
  ever run concurrently, rely on golang-migrate's advisory locking — revisit
  then.
