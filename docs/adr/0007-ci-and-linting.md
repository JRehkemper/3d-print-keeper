# 0007 — CI pipeline & linting

- **Status:** accepted
- **Date:** 2026-12-30

## Context

The repo now lives on GitHub (`github.com/JRehkemper/3d-print-keeper`) and the
owner wants to review all code through pull requests before merging. That
requires automated quality gates: linting and testing must run on every change,
and `main` must be protected so nothing merges unreviewed or untested.

## Decision

- **Linter:** `golangci-lint`, config committed in `.golangci.yml`. It bundles
  `go vet`, `staticcheck`, `errcheck`, `unused`, `ineffassign`, and more. Run
  locally via `make lint`; `make check` includes it. `golangci-lint` is a
  CI/dev tool installed in the workflow — **not** a `go.mod` runtime
  dependency, so the ADR 0006 vetted module set is unchanged.
- **CI:** GitHub Actions workflow `.github/workflows/ci.yml`, triggered on
  every pull request and on pushes to `main`:
  1. `lint` — `golangci-lint run`
  2. `build` — `go build ./...`
  3. `test` — `go test ./...` (unit)
  4. `integration` — `make test-integration` against a `postgres:18` service
     container (fully wired in issue 002, when `test-integration` becomes real)
- **Branch protection on `main`:** require green CI checks **and** at least one
  approving review before merge. No direct pushes to `main`.
- **Local parity:** `make check` (fmt + vet + lint + test + build) is the local
  mirror of CI, so "passes locally" ≈ "passes CI".

## Consequences

- Every PR is gated by lint + tests + human review; nothing reaches `main`
  unreviewed.
- The lint config is versioned and reviewable (`.golangci.yml`), so rule
  changes are deliberate and discussed — never silenced ad-hoc to get a pass.
- CI adds a Postgres service for integration tests; the workflow grows a
  little but keeps the full stack covered.
- **CD (auto-deploy) is out of scope here:** deployment stays manual
  (`docker compose` on the owner's server) for now; automating it is a future
  concern, not this decision.
- If lint noise becomes a problem, fix the code or adjust `.golangci.yml`
  deliberately — not by disabling checks.
