# Issue 001 — Project skeleton & dev environment

- **Status:** done (2026-12-30 — merged as PR #3: config, web, CLI, tooling,
  Docker/compose stack; GitHub issue #2 closed)
- **Phase:** 1 — Foundation
- **Size:** M
- **Depends on:** —
- **Blocks:** 002, 004, 006

## Goal

A runnable Go skeleton: `keeper serve` starts an HTTP server with a `/healthz`
endpoint, config is validated at startup, and a Docker Compose stack (app +
Postgres 18) comes up cleanly. `make check` is the gate for everything after.

## Scope

**In:**
- `go.mod` (module path: `github.com/jrehkemper/3d-print-keeper` — lowercase,
  per decision; the GitHub owner is `JRehkemper`, but Go module paths follow
  the lowercase convention).
- `cmd/keeper/main.go` with subcommand dispatch: `serve` (and stubs for
  `migrate`, `import`, `backup` that error "not implemented yet" for now).
- `internal/config`: env-only config (`DATABASE_URL`, `LISTEN_ADDR`,
  `DATA_DIR`, `UPLOAD_MAX_BYTES`, `BACKUP_DIR`), validated at startup with
  clear wrapped errors. No config files.
- `internal/web`: minimal — `/healthz` handler + static file serving from
  `internal/web/static/` (empty dir with a `.gitkeep` for now).
- `Dockerfile`: multi-stage, static binary, non-root.
- `docker-compose.yml`: `app` + `db` (`postgres:18-alpine`), named volumes
  for `blobs`/`backups`/`pgdata`, healthchecks on both.
- `Makefile`: `fmt`, `vet`, `lint`, `test`, `build`, `check` (runs fmt-check +
  vet + lint + test + build), `test-integration` (stub for now; real in 002).
- `.golangci.yml`: committed lint config (ADR 0007).
- `.github/workflows/ci.yml`: CI on PRs + pushes to `main` — lint, build, unit
  tests; integration job present (Postgres service), fully wired in 002.
- Branch protection on `main` (repo setting): require green CI + review.

**Out:**
- Migrations, DB queries, business logic, templates (those are later issues).
- CD / auto-deploy (deployment stays manual via `docker compose` for now).

## Acceptance criteria

- [ ] `docker compose up` brings up app + db; both healthchecks pass.
- [ ] `GET /healthz` returns 200 with a small JSON/body payload.
- [ ] `make check` passes on a clean checkout (paste real output in the PR).
- [ ] `make lint` passes and `make check` includes lint (ADR 0007).
- [ ] `.github/workflows/ci.yml` runs on a PR and goes green (lint + build +
      unit; integration job present, fully wired in 002).
- [ ] Branch protection on `main` enabled: PRs require green CI + review.
- [ ] Missing/invalid required env var ⇒ startup fails with a clear, wrapped
      error (not a panic, not a silent default).
- [ ] Server shuts down cleanly on SIGTERM (context-cancellation pattern).
- [ ] Exported identifiers have doc comments.

## Tests

- `internal/config`: table-driven — valid env, missing required, invalid
  `LISTEN_ADDR`, default applied for `UPLOAD_MAX_BYTES`. Error paths covered.
- `internal/web`: `/healthz` returns 200; static file serving works and
  path-traversal attempts are rejected.

## Notes

- Establish the graceful-shutdown pattern here; every later long-running
  thing reuses it.
- This issue defines `make check` — from here on, no issue merges without it
  passing (GUIDELINES: Definition of done).
- CI/lint tooling choices are recorded in ADR 0007; this issue implements them.
