# Roadmap

Planning context: phases and milestones. Issue tracking lives on GitHub —
the issue is the source of truth (spec in the body, status in open/closed);
work on it follows `docs/GUIDELINES.md`.

## Milestones

| Milestone | Theme | Issues | Done when |
|---|---|---|---|
| M1 | Archive works | 001–005 | A file can be imported via CLI, stored deduplicated, and is queryable in Postgres |
| M2 | Browse & upload | 006–010 | Models/versions/files are browsable and uploadable in the web UI; tags and people exist |
| M3 | Find anything | 011–014 | Full-text search with filters; G-code metadata extracted, overridable, and searchable |
| M4 | Queue | 015–016 | Print requests can be created, tracked, and completed in the UI |
| M5 | References & ops | 017–018 | Source links (Thingiverse/Printables) stored on models; backup/restore tooling |
| M6 | Future | 019–021 | Multi-user/OIDC, site download adapters, folder watcher — design-first, not scheduled |

## Issue tracking

Issues are tracked on GitHub — **the GitHub issue is the source of truth**:
the spec lives in the issue body (goal, scope, acceptance criteria, tests),
status is open/closed, and work is claimed by commenting on the issue. The
markdown issue files in `docs/issues/` were removed; every issue body keeps
its milestone (M1–M6, mirroring the table above) and its "Depends on" /
"Blocks" links.

Numbering history: roadmap issue 001 is GitHub #2, and roadmap issue NNN ≥
002 is GitHub #NNN+2 (the planning PR took #1 and the first implementation
PR took #3). Everything filed after that — including questions and ideas —
is a regular GitHub issue with the next free number.

## Conventions

- Pick the lowest-numbered open issue whose dependencies are `done`.
- One issue = one branch (`issue-<N>-slug`, N the GitHub issue number) =
  one **PR**. Work in small atomic commits (each compiles + passes
  `make check`). Never push to `main`.
- Every PR: CI green (lint + tests) **and owner-reviewed before merge**
  (branch protection enforces this) — see ADR 0007 + `docs/GUIDELINES.md`.
- Claim an issue by commenting on it when work starts; the PR links the
  issue (`Closes #<n>`) and the merge closes it.
- If an issue turns out to be wrong or too big: stop, update or split the
  GitHub issue first — never silently widen scope (see `docs/GUIDELINES.md`).
- Agent answers and comments on issues are signed off as `qwen4` (see the
  attribution rules in `docs/GUIDELINES.md`).
