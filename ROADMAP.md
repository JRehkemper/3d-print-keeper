# Roadmap

Source of truth for planning. Each issue has a spec file in `docs/issues/`;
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

## Issue index

Status values: `planned`, `in-progress`, `done`.

| # | Title | Phase | Size | Status | Depends on |
|---|---|---|---|---|---|
| 001 | Project skeleton & dev environment | 1 — Foundation | M | done | — |
| 002 | Migration tooling | 1 — Foundation | S | done | 001 |
| 003 | Core schema: blob, formats, models, versions, files | 1 — Foundation | M | in-progress | 002 |
| 004 | Blob store package | 1 — Foundation | S | done | 001 |
| 005 | Ingest service & CLI import | 1 — Foundation | M | planned | 003, 004 |
| 006 | Web scaffold: router, layout, static assets | 2 — Models & UI | M | in-progress | 001 |
| 007 | Model list, detail & file download | 2 — Models & UI | M | planned | 003, 006 |
| 008 | Upload & versioning UI | 2 — Models & UI | M | planned | 005, 007 |
| 009 | Tags | 2 — Models & UI | S | planned | 007 |
| 010 | People | 2 — Models & UI | S | planned | 006 |
| 011 | Full-text search | 3 — Search & G-code | M | planned | 009 |
| 012 | G-code header parser package | 3 — Search & G-code | M | in-progress | 001 |
| 013 | Wire G-code extraction into ingest | 3 — Search & G-code | S | planned | 005, 012 |
| 014 | Manual metadata override & search filters | 3 — Search & G-code | M | planned | 011, 013 |
| 015 | Print request schema & lifecycle | 4 — Queue | S | planned | 003, 010 |
| 016 | Print queue UI | 4 — Queue | M | planned | 010, 015 |
| 017 | Source references (Thingiverse/Printables) | 5 — References & ops | S | planned | 008 |
| 018 | Backup & restore tooling | 5 — References & ops | M | planned | 005 |
| 019 | Multi-user & OIDC (roadmap, design-first) | 6 — Future | L | planned | 006 |
| 020 | Site download adapters (roadmap) | 6 — Future | L | planned | 017 |
| 021 | Folder watcher import (roadmap) | 6 — Future | M | planned | 005 |

## Conventions

- Pick the lowest-numbered issue whose dependencies are `done`.
- One issue = one branch (`issue-NNN-slug`) = one **PR**. Work in small
  atomic commits (each compiles + passes `make check`). Never push to `main`.
- Every PR: CI green (lint + tests) **and owner-reviewed before merge**
  (branch protection enforces this) — see ADR 0007 + `docs/GUIDELINES.md`.
- Update the issue file header (`Status:`) and this table when work starts/finishes.
- If an issue turns out to be wrong or too big: stop, fix or split the issue
  file first — never silently widen scope (see `docs/GUIDELINES.md`).
- Issue tracking stays in this repo (`docs/issues/` + `ROADMAP.md`) as the
  source of truth; issues are mirrored to GitHub: issue 001 → #2, issue NNN ≥
  002 → #NNN+2 (PRs share the numbering sequence, so #3 was consumed by PR
  #3). If they disagree, the repo file wins. On GitHub, every issue carries
  its milestone (M1–M6, mirroring the milestone table above) and
  "blocked by" links mirroring the "Depends on" column.
