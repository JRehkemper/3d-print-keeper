# 3D Print Keeper

A self-hosted archive for everything related to my 3D printing: STL, G-code,
slicer project files and all other 3D formats — versioned per model, richly
searchable, with G-code metadata (printer, filament, print time/length),
people, tags, a print-request queue, and references to model sites like
Thingiverse and Printables.

## Status

**Planning phase.** No application code yet. The project is documented and
split into small issues so it can be developed incrementally, including with
AI agents (see `docs/GUIDELINES.md`).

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
| `docs/issues/` | One markdown file per issue — the spec for each unit of work |

## Development

Not set up yet. Issue `001` introduces the `Makefile`; the definition of done
for every change is `make check` passing, per `docs/GUIDELINES.md`.
