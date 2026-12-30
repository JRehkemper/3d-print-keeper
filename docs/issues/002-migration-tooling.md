# Issue 002 — Migration tooling

- **Status:** done (2026-12-30 — merged as PR #26: embedded golang-migrate,
  serve-startup migration, manual up/down/status; GitHub issue #4 closed by
  the merge)
- **Phase:** 1 — Foundation
- **Size:** S
- **Depends on:** 001
- **Blocks:** 003

## Goal

Embedded `golang-migrate` wired so `keeper serve` migrates automatically on
every startup, plus a `keeper migrate` subcommand (`up`/`down`/`status`) for
manual ops, and a real integration test that runs migrations against a clean
Postgres. This is the foundation every schema issue builds on.

## Scope

**In:**
- `migrations/` directory with `embed.FS`; one harmless baseline migration
  (e.g. a `CREATE TABLE IF NOT EXISTS _migrations_meta` or a no-op comment
  migration) so the tooling is exercised end-to-end.
- `keeper migrate up|down N|status` subcommand reading `DATABASE_URL`.
- `internal/db`: small helper to open a `pgx` pool from `DATABASE_URL` and
  run migrations (used by `migrate` and by integration tests).
- `make test-integration`: spins up/uses the compose Postgres, runs
  migrations up + down, and asserts. Skips with a clear message if the DB is
  unavailable (never silently green — GUIDELINES: Testing).
- `keeper serve` runs migrations on every startup (idempotent, ADR 0008);
  `keeper migrate` stays available for manual `down`/`status`.

**Out:**
- The real schema (issue 003). Only the baseline + tooling here.

## Acceptance criteria

- [ ] `keeper serve` migrates on startup and is idempotent (safe to restart;
      a second start does not re-apply or error).
- [ ] `keeper migrate up` applies the baseline; `down` reverts it; `status`
      reports the current version.
- [ ] Bad `DATABASE_URL` ⇒ clear wrapped error, non-zero exit.
- [ ] `make test-integration` passes against compose Postgres; skips cleanly
      when the DB is down.
- [ ] Migrations are append-only and numbered per GUIDELINES.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration: up/down/idempotent-up against a clean DB (real Postgres).
- Unit: config/error paths for the migrate command (bad URL, unknown
  direction).

## Notes

- Decision (ADR 0008): migrations run on every `keeper serve` startup. They
  must be idempotent and safe under restart; `keeper migrate` remains for
  manual `down`/`status`.
