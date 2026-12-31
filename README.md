# 3D Print Keeper

A self-hosted archive for everything related to my 3D printing: STL, G-code,
slicer project files and all other 3D formats — versioned per model, richly
searchable, with G-code metadata (printer, filament, print time/length),
people, tags, a print-request queue, and references to model sites like
Thingiverse and Printables.

## Status

**Foundation.** The skeleton, migration tooling, core schema, blob store,
web scaffold, and G-code parser are in place; work proceeds issue by issue.
Issues are tracked on GitHub (the source of truth — see `ROADMAP.md` for
milestones and `docs/GUIDELINES.md` for the contract each change follows).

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

## Usage

- `keeper import <file> --new <name>` — archive a file as a new model;
  `--model <id>` adds a version to an existing model instead, and `--label`
  annotates the version. Prints the blob's sha256, size, and format plus
  the created model/version/file ids. Re-importing identical bytes is
  idempotent: one blob, a new file row. Config comes from the environment:
  `DATABASE_URL`, `DATA_DIR`, optional `UPLOAD_MAX_BYTES`.
- `keeper serve` — the HTTP server (migrations run on every startup).
- `keeper migrate up | down [N] | status` — manual migration tooling.

## Development

- `make check` — templ generate, fmt-check, vet, lint, unit tests, build. The
  gate for every change (needs `golangci-lint` on your `PATH`).
- `make test-integration` — integration tests against a real Postgres
  (`docker compose up -d db` locally or `DATABASE_URL`); they create a
  scratch database per run and skip with a clear message when no server is
  reachable.
- `docker compose up` — app + Postgres 18 dev stack; the web scaffold
  (issue 006: layout, nav, error pages) renders at `http://localhost:8080/`,
  health endpoint at `http://localhost:8080/healthz`.
- Config is env-only: `DATABASE_URL`, `LISTEN_ADDR`, `DATA_DIR`,
  `UPLOAD_MAX_BYTES`, `BACKUP_DIR` — see `internal/config`.
