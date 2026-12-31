# 3D Print Keeper

A self-hosted archive for everything related to my 3D printing: STL, G-code,
slicer project files and all other 3D formats — versioned per model, richly
searchable, with G-code metadata (printer, filament, print time/length),
people, tags, a print-request queue, and references to model sites like
Thingiverse and Printables.

## Status

**Foundation.** The skeleton, migration tooling, core schema, blob store,
**Foundation.** The skeleton, migration tooling, core schema, blob store,
web scaffold, and G-code parser are in place; the model list, detail, and
download pages (`/models`, `/models/{id}`, `/files/{id}/download`) ship
with issue 007, and the people list, create, edit, and delete pages
(`/people`) ship with issue 010. Work proceeds issue by issue. Issues are
tracked on GitHub (the source of truth — see `ROADMAP.md` for milestones
and `docs/GUIDELINES.md` for the contract each change follows).

## Planned stack

- **Backend:** Go (stdlib-first), PostgreSQL
- **Frontend:** Go templates (`templ`) + HTMX — server-rendered, no JS build step
- **Deployment:** Docker Compose (app + Postgres)
- **Storage:** files on disk in a content-addressed store; metadata in Postgres

## Documents

| File | Purpose |
|---|---|
| `ROADMAP.md` | Phases, milestones, issue index |
| `docs/ARCHITECTURE.md` | Stack, repo layout, data model, pipelines |
| `docs/GUIDELINES.md` | How to work on this repo (agentic-engineering rules) |
| `docs/adr/` | Architecture decision records |
| [GitHub issues](https://github.com/JRehkemper/3d-print-keeper/issues) | Issue tracker — the spec and status for each unit of work |

## Development

- `make check` — templ generate, fmt-check, vet, lint, unit tests, build. The
  gate for every change (needs `golangci-lint` on your `PATH`).
- `make test-integration` — integration tests against a real Postgres
  (`docker compose up -d db` locally or `DATABASE_URL`); they create a
  scratch database per run and skip with a clear message when no server is
  reachable.
- `docker compose up` — app + Postgres 18 dev stack; the web scaffold
  (issue 006: layout, nav, error pages) renders at `http://localhost:8080/`,
  the model pages (issue 007) under `http://localhost:8080/models/`, the
  people pages (issue 010) under `http://localhost:8080/people/`, and the
  health endpoint at `http://localhost:8080/healthz`.
- Config is env-only: `DATABASE_URL`, `LISTEN_ADDR`, `DATA_DIR`,
  `UPLOAD_MAX_BYTES`, `BACKUP_DIR` — see `internal/config`.
