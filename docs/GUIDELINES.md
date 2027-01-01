# Development Guidelines — 3D Print Keeper

How to work on this repo, written for both humans and AI agents. Read this
before touching code. The global rules in `~/.config/opencode/AGENTS.md`
apply on top of this file; nothing here weakens them.

## Sources of truth

| Source | Role |
|---|---|
| GitHub issues | **The tracker and spec for one unit of work.** The issue body is the contract: goal, scope, acceptance criteria, tests; status is open/closed; work is claimed by commenting |
| `ROADMAP.md` | Phases and milestones; issue tracking lives on GitHub |
| `docs/ARCHITECTURE.md` | Design; kept in sync with reality |
| `docs/adr/` | Decisions. Accepted ADRs are immutable — supersede with a new ADR, never edit |

If code and docs disagree, the docs are wrong *or* the code is wrong — flag
it, don't silently pick one.

## Issue lifecycle

1. **Pick**: lowest-numbered open issue whose dependencies are `done`.
2. **Claim**: comment on the GitHub issue ("claiming, branch
   `issue-<N>-slug`") — the issue body is the spec, no file to update.
3. **Branch**: `issue-<N>-slug` off `main`, N the GitHub issue number
   (e.g. `issue-7-ingest-cli` for #7). One issue = one branch = one PR.
   Never commit or push directly to `main`.
4. **Implement**: stay inside the issue's Scope. If it's wrong, too big, or
   needs a new dependency: **stop and update or split the GitHub issue**.
   Never silently widen scope.
   Commit in **small, atomic steps**: each commit does one coherent thing,
   compiles, and passes `make check` — a reviewer reads the branch
   commit-by-commit. Don't batch unrelated changes into one commit.
5. **PR**: open a pull request against `main`. Body: what & why, link the
   issue (`Closes #<n>`), paste the real `make check` output. CI (lint +
   tests) must be green.
6. **Review**: the owner reviews **all code before merging**. A PR merges only
   with green CI **and** owner approval (branch protection enforces both).
   Address review feedback in follow-up commits on the same branch.
7. **Finish**: the `Closes #<n>` line closes the issue when the PR merges.
   When work spans several PRs, keep the issue open and comment progress
   until the last one lands.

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
- [ ] The GitHub issue is claimed (comment) and closed by the merged PR.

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
  search-as-you-type). No JS frameworks — vendored libraries (htmx,
  Three.js) are the exception, pinned and documented. No build step.
- `htmx.min.js`, the viewer script, and CSS are vendored in
  `internal/web/static/`; Three.js's ES modules are vendored in
  `internal/web/static/vendor/three/`, pin and provenance recorded in
  that directory's `VERSION` file (issue 69).
- Pages must degrade gracefully without JS: plain form posts and full page
  reloads are the fallback for every HTMX interaction; the 3D viewer's
  fallback is the server-rendered preview image (issue 68/69).

## HTTP surface & API versioning

- When adding an endpoint, first ask **"machine or human?"** (ADR 0009).
- Machine-facing endpoints — liveness probes, blob downloads, anything an
  external client or script consumes — mount under the version prefix
  `/api/v1/…` from day one.
- Server-rendered UI — pages, form handlers, static assets — stays
  unversioned: it is the UI, not the API, and has no external consumers.
- A breaking change to a machine-facing endpoint ships additively as v2
  alongside v1; v1 endpoints never change in a breaking way.

## Migrations

- Numbered, append-only files in `migrations/`. **Never edit a migration
  that has been applied** anywhere; fix forward with a new one.
- Version numbers are unique in the directory — two migrations sharing a
  number abort `golang-migrate`. Gaps are fine *upwards*: a database
  applies migrations across a missing number, and the schema version is
  the **highest number present**, not the file count (a full `down`
  reverts one step per *file*; the migration tests derive both numbers
  from the directory accordingly).
- Two caveats, both verified against golang-migrate v4.20.1:
  - `MigrateUp`/`MigrateDown` refuse to run when the database's
    **current** version is missing from the directory ("no migration
    found for version N"). A database migrated by a sibling feature
    branch will reject a branch that does not carry that branch's
    number — a local-dev-only state; main never has such a gap.
  - A migration whose version is **at or below** the database's current
    version is **silently skipped** when it lands later. So when two
    open PRs reserve different numbers, the one that merges *second*
    must have the higher number — otherwise renumber it to the next
    free number *before* merging (renumbering a not-yet-applied
    migration is fine; "never edit" covers applied ones).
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
- New work ⇒ GitHub issue (the spec goes in the issue body); keep its
  milestone in sync with `ROADMAP.md`.

## What agents must never do

- Claim `make check` passed without running it.
- Add dependencies outside the approved set.
- Edit applied migrations.
- Widen an issue's scope without updating the GitHub issue first.
- Delete or weaken tests, or add `//nolint`, to get a pass — stop and ask.
- Disable a lint rule or skip a CI check to get a green pipeline.
- Commit directly to `main`, or merge a PR without owner review.
