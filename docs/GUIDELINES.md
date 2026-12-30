# Development Guidelines — 3D Print Keeper

How to work on this repo, written for both humans and AI agents. Read this
before touching code. The global rules in `~/.config/opencode/AGENTS.md`
apply on top of this file; nothing here weakens them.

## Sources of truth

| File | Role |
|---|---|
| `ROADMAP.md` | Phases, milestones, issue index, statuses |
| `docs/issues/NNN-*.md` | **The spec for one unit of work.** An issue file is the contract: goal, scope, acceptance criteria, tests |
| `docs/ARCHITECTURE.md` | Design; kept in sync with reality |
| `docs/adr/` | Decisions. Accepted ADRs are immutable — supersede with a new ADR, never edit |

If code and docs disagree, the docs are wrong *or* the code is wrong — flag
it, don't silently pick one.

## Issue lifecycle

1. **Pick**: lowest-numbered issue whose dependencies are `done`.
2. **Claim**: set `Status: in-progress` in the issue file + `ROADMAP.md`.
3. **Branch**: `issue-NNN-slug` off `main`. One issue = one branch = one PR.
   Never commit or push directly to `main`.
4. **Implement**: stay inside the issue's Scope. If it's wrong, too big, or
   needs a new dependency: **stop and update the issue file** (or split into
   `NNNa`/`NNNb`). Never silently widen scope.
   Commit in **small, atomic steps**: each commit does one coherent thing,
   compiles, and passes `make check` — a reviewer reads the branch
   commit-by-commit. Don't batch unrelated changes into one commit.
5. **PR**: open a pull request against `main`. Body: what & why, link the
   issue (`Closes #<n>` when tracked on GitHub), paste the real `make check`
   output. CI (lint + tests) must be green.
6. **Review**: the owner reviews **all code before merging**. A PR merges only
   with green CI **and** owner approval (branch protection enforces both).
   Address review feedback in follow-up commits on the same branch.
7. **Finish**: once merged, the issue is `done` — set `Status: done` (date +
   one-line notes) in the issue file and update `ROADMAP.md` (in the PR, or a
   fast follow-up if it merged first).

Issues should stay small: aim for ≤ ~400 diff lines including tests.

## Attribution & sign-off

The agent and the owner share one GitHub account, so every commit and every
PR must make the author explicit — agent work is signed off by **qwen4**,
owner work by the owner's own identity:

- Every commit the agent makes is authored **and** signed off as
  `qwen4 <qwen4@jrehkemper.de>` — never under the owner's git identity.
  In practice: `git -c user.name=qwen4 -c user.email=qwen4@jrehkemper.de
  commit -s ...` (the `-s` trailer then reads `Signed-off-by: qwen4`).
- Every PR the agent opens carries `Signed-off-by: qwen4` in its body and
  states that the implementation, tests, and pasted `make check` output are
  the agent's work.
- Commits the owner makes keep the owner's identity; the agent never
  re-authors or re-signs someone else's commits.

## Definition of done (every issue)

- [ ] Work sits on an `issue-NNN-slug` branch as **small atomic commits**
      (each compiles + passes `make check`).
- [ ] A PR is open against `main`; CI (lint + tests) is **green**.
- [ ] The owner has **reviewed and approved** the code before merge — no
      direct commits or merges to `main`.
- [ ] `make check` passes — **run it, paste the real output in the PR**. Never
      claim a pass you didn't run.
- [ ] New behaviour has tests, **including error paths**. Table-driven where
      there are several cases.
- [ ] Exported identifiers have doc comments.
- [ ] User-facing changes update `README.md` / `docs/`.
- [ ] Issue file + `ROADMAP.md` statuses updated.

## Go conventions

- Prefer the standard library. Ask before adding a dependency (see
  "Dependencies" below).
- Wrap errors with context: `fmt.Errorf("blob store: %w", err)`. Never
  discard errors silently.
- `context.Context` is the first parameter of anything doing I/O.
- Every goroutine has a clear way to stop.
- Small diffs. No unrelated refactoring.
- `net/http` with Go 1.22 routing patterns — no router framework.

## Frontend conventions

- Server-rendered `templ` templates compiled to `html/template`; `templ
  generate` runs as part of `make check`.
- HTMX only for partial interactivity (form submits, status changes,
  search-as-you-type). No JS frameworks, no build step.
- `htmx.min.js` and CSS are vendored in `internal/web/static/`.
- Pages must degrade gracefully without JS: plain form posts and full page
  reloads are the fallback for every HTMX interaction.

## Migrations

- Numbered, append-only files in `migrations/`. **Never edit a migration
  that has been applied** anywhere; fix forward with a new one.
- Every migration must be testable up **and** down on a clean database
  (integration test).
- Schema changes that alter the data model get an ADR (or an update to an
  existing one) *before* the migration is written.

## Dependencies

Pre-approved set (ADR 0006): **`pgx`** (driver), **`templ`** (templates),
**`golang-migrate`** (migrations). HTMX is vendored as a static asset, not a
Go module.

Anything else — `sqlx`, `chi`, `fsnotify`, OIDC libraries, ORMs, etc. —
requires an explicit ask and an ADR update **before** it lands in `go.mod`.

## Testing

- **Unit tests** for pure packages (`storage`, `format`, `gcode`, `config`):
  table-driven, golden files where output is text (parser fixtures in
  per-package `testdata/`).
- **Integration tests** for `internal/db`, `internal/ingest`, and web
  handlers: real Postgres via `make test-integration` (compose DB). If the
  DB is unavailable the test **skips with a clear message** — it must not
  fail and must not be silently green.
- Golden G-code samples must be anonymized (no personal data, no machine
  serials).
- **Never weaken, skip, or delete a test — or add `//nolint` — to get a
  pass. Stop and ask.**

## CI & linting

- **Linter:** `golangci-lint` (config committed in `.golangci.yml`), run via
  `make lint`. It bundles `go vet`, `staticcheck`, `errcheck`, and more — see
  ADR 0007. It's a CI/dev tool, not a `go.mod` dependency.
- **CI:** GitHub Actions (`.github/workflows/ci.yml`) runs on every PR and on
  pushes to `main`: lint → build → unit tests → integration tests (Postgres
  service container). `make check` is the local mirror of CI.
- **Gate:** `main` is branch-protected — a PR merges only when CI is green
  **and** the owner has approved the diff. No direct pushes to `main`.
- Never disable a lint rule or skip a CI check to get a pass — fix the code,
  or raise the rule change for discussion (same spirit as the test rules).

## Documentation rules

- Behaviour change ⇒ update `docs/ARCHITECTURE.md` (and `README.md` if
  user-facing).
- Decision ⇒ ADR in `docs/adr/` (format: Status / Context / Decision /
  Consequences).
- New work ⇒ issue file in `docs/issues/` + row in `ROADMAP.md`.

## What agents must never do

- Claim `make check` passed without running it.
- Add dependencies outside the approved set.
- Edit applied migrations.
- Widen an issue's scope without updating the issue file first.
- Delete or weaken tests, or add `//nolint`, to get a pass — stop and ask.
- Disable a lint rule or skip a CI check to get a green pipeline.
- Commit directly to `main`, or merge a PR without owner review.
