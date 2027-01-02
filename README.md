# 3D Print Keeper

A self-hosted archive for everything related to 3D printing: STL, G-code,
slicer project files and all other 3D formats — versioned per model,
richly searchable, with G-code metadata (printer, filament, print time/length),
people, tags, a print-request queue, and references to model sites like
Thingiverse and Printables.

**Status: early development.** The foundation is in place — schema,
content-addressed blob storage, the web scaffold, and a G-code parser —
and features land issue by issue. The [issue tracker] is the source of
truth for what is done and what is in flight; [ROADMAP.md] lists the
milestones.

## Quick start (Docker)

The whole stack — app plus PostgreSQL 18 — runs with one command:

```sh
docker compose up --build
```

`--build` makes compose rebuild the app image from your checkout instead
of reusing the cached one — without it, pulled changes silently stay out
of the running app. The command starts the database, migrates the schema
on app startup, and brings the stack up. Then open
<http://localhost:8080/>: today that serves the home
page, the model pages (`/models/`, `/models/{id}`) with their upload forms
(`/models/new`, `/models/{id}/versions/new`), the people pages
(`/people/`), the tag list (`/tags/`) with the model list's `?tag=`
filter, the search page (`/search/`) with full-text ranking and tag/format/
person facets plus the G-code profile facets — printer, filament, max print
time (issues 011, 014, and 016; ADR 0004), the print queue page (`/queue/`) —
requests listed by status (default: the open ones), created through the
new-request form, moved through the lifecycle by status buttons (htmx,
with plain form posts as the no-JS fallback), and matched against the
G-code that was used (issue 016) — and a health endpoint at `/api/v1/healthz`
(machine-facing endpoints are versioned under `/api/v1/`, ADR 0009). G-code
imports also extract the slicer's header metadata — printer, filament,
nozzle, layer height, estimated time — and the model detail page shows it
per file, with unknown fields marked; the profile can be corrected by hand
on the same page, and a manual correction survives re-imports (issue 014).
STL imports are rendered to a static isometric preview image — the
standard library's renderer, no external dependencies — shown per version
on the model detail page and as a thumbnail on the search results;
identical STLs share one preview blob, and a render that fails never
blocks the import (issue 68).
Models can also carry images — photos of the printed object or reference
shots — uploaded through the same forms as any other file, stored with the
seeded `image` format and served with the right content type, and grouped
on the model detail page as linked thumbnails (issue 70).
Models with an STL also get an interactive 3D preview on the detail page:
a vendored Three.js viewer (pinned, no build step) that loads the mesh
and lets you rotate and zoom; without JavaScript, or when the viewer
cannot load the mesh, the static preview image is what remains
(issue 69).
Models can carry a source reference
— a Thingiverse or Printables link with an optional note — set on the
new-model form or edited on the model detail page and shown as a badge;
bookmarks only, the archive never fetches from the site. The model detail
page also lists the model's open print requests, with a pointer to the
queue page (issue 016). Every file row on the model detail page also
carries a "Download with client" link (issue 41): a plain href into the
localhost client's default port that saves the file into the client's
directory instead of the browser's download folder — useful while
`keeper client` runs; the normal download link is unaffected.

The interface is card-based rather than table-based: the model list,
search results, tags, people, and print requests each render as cards
with their facts on meta lines, and the pages follow the operating
system's color-scheme preference — light and dark themes with no
manual toggle (issues 74 and 75).

Notes for local use:

- The database is published on `localhost:5432` (user/password
  `keeper`/`keeper`, database `keeper`) so local tooling and the
  integration tests can reach it.
- Uploaded blobs and backups live in the `blobs` and `backups` Docker
  volumes; the database in `pgdata`.
- If `keeper serve` aborts with "no migration found for version N", the
  dev database was migrated by different code than the app image carries
  (a sibling branch, or a stale image from before a migration landed).
  Rebuild with `--build` to run the matching code; for a throwaway dev
  stack, `docker compose down -v` (removes the dev volumes) followed by
  `docker compose up --build` resets it.
- The app image is built `FROM scratch` (issue 51): the static keeper
  binary plus the PostgreSQL 18 client tools (copied from the same image
  tag the database runs) — no shell, no package manager. The container
  healthcheck runs through `keeper healthcheck` for that reason.
- Set `POSTGRES_PASSWORD` in your environment to change the database
  password (it defaults to `keeper`).

## Manual setup

Requirements: Go 1.27+ (see `go.mod`), PostgreSQL 18, and `make` for the
development tasks.

```sh
go build -o keeper ./cmd/keeper

export DATABASE_URL="postgres://keeper:keeper@localhost:5432/keeper?sslmode=disable"
export LISTEN_ADDR=":8080"
export DATA_DIR="./data"

./keeper serve
```

Migrations run automatically on `serve` startup (ADR 0008). You can also
manage the schema by hand:

```sh
./keeper migrate status     # report the current schema version
./keeper migrate up         # apply all pending migrations
./keeper migrate down 1     # revert the last migration
```

Backup and restore ship as subcommands — see the Usage section below.

## Usage

- `keeper import <file> --new <name>` — archive a file as a new model;
  `--model <id>` adds a version to an existing model instead, and `--label`
  annotates the version. Prints the blob's sha256, size, and format plus
  the created model/version/file ids. Re-importing identical bytes is
  idempotent: one blob, a new file row. Config comes from the environment:
  `DATABASE_URL`, `DATA_DIR`, optional `UPLOAD_MAX_BYTES`.
- `keeper auto [dir]` — slice model files headless and import the
  results: every `.stl`/`.3mf` in the directory (default `KEEPER_AUTO_DIR`,
  a file path processes that one file) goes through the slicer command
  `KEEPER_SLICE_CMD` (a `sh -c` template with `{input}`/`{output}`
  placeholders) and the gcode lands as a new version of the model with
  the same name, creating it when missing. `--no-create` turns create into
  skip; `--model <id>` pins the target for a single file. Files are
  independent — one failure doesn't stop the batch — and the command
  exits non-zero when any file did not import cleanly. Config comes from
  the environment: `DATABASE_URL`, `DATA_DIR`, `KEEPER_SLICE_CMD`
  (required), optional `KEEPER_AUTO_DIR` and `UPLOAD_MAX_BYTES`.
- `keeper serve` — the HTTP server (migrations run on every startup). The
  upload forms (`/models/new` creates a model, `/models/{id}/versions/new`
  adds a version) archive files through the browser, reusing the same
  ingest pipeline as the CLI.
- `keeper migrate up | down [N] | status` — manual migration tooling.
- `keeper backup [--out DIR]` — archive the collection: a timestamped
  `pg_dump` of the database plus a `tar.gz` of the blob store, written
  under `BACKUP_DIR` (or `--out DIR`). In the compose stack:
  `docker compose exec app keeper backup` — the app image ships the
  PostgreSQL 18 client tools.
- `keeper restore --from DIR --confirm` — rebuild the database and the
  blob store from the newest backup pair in `DIR`. Destructive by
  design: the `--confirm` flag is required, and the app should be
  stopped while restoring.
- `keeper client [--port N] [--dir DIR]` — the localhost download helper
  (issue 40): a small server on 127.0.0.1 (default port 7788; never
  0.0.0.0) that fetches a URL — typically the server's
  `/api/v1/files/{id}/download` — and saves it under `DIR` (default
  `$HOME/Downloads`, overridable via `KEEPER_CLIENT_DIR`), so files land
  directly in, say, a slicer's inbox instead of the browser's download
  folder. `POST /download` takes the source as JSON `{"url": ...}` or
  form `url=...`; `GET /download?url=...` takes it as a query parameter
  (issue 41) — the model detail page's "Download with client" links are
  plain `<a href>`s pointing at exactly that, no JavaScript. Both answer
  `{"status": "ok", "path": ...}`. No database involved;
  `KEEPER_CLIENT_PORT` overrides the port.
- `keeper healthcheck` — the compose healthcheck's probe: exits 0 when
  the server answers `/api/v1/healthz` on `LISTEN_ADDR`, 1 otherwise.

## Configuration

Configuration is env-only — there are no config files, and every setting
is validated at startup with a clear error:

| Variable | Required | Meaning |
|---|---|---|
| `DATABASE_URL` | yes | PostgreSQL connection URL |
| `LISTEN_ADDR` | yes | HTTP listen address, `host:port` (an empty host means all interfaces) |
| `DATA_DIR` | yes | data root: blobs and backups live under it |
| `UPLOAD_MAX_BYTES` | no | upload size cap in bytes (default 512 MiB) |
| `BACKUP_DIR` | no | backup output directory |
| `KEEPER_SLICE_CMD` | for `keeper auto` | slicer command template (`sh -c`, `{input}`/`{output}` placeholders) |
| `KEEPER_AUTO_DIR` | no | directory `keeper auto` sweeps when given no path |

## Contributing

- **The contract:** [docs/GUIDELINES.md] defines how work happens here —
  definition of done, Go and frontend conventions, migrations, dependency
  policy, and testing. Read it before your first change.
- **The work:** the [issue tracker] is the source of truth; [ROADMAP.md]
  explains the milestones and the conventions (one issue = one branch =
  one PR, claim an issue by commenting, owner review before merge).
- **Decisions:** [docs/adr/] records the architecture decisions (ADR
  0001–0008); read the relevant one before changing the stack, the data
  model, or the pipelines. `docs/ARCHITECTURE.md` is the long-form
  picture (stack, repo layout, data model, pipelines).
- **The gate:** `make check` must pass for every change (templ generate,
  fmt-check, vet, lint, unit tests, build; needs `golangci-lint` on your
  `PATH`). Changes that touch the database also need `make
  test-integration` (`docker compose up -d db` locally or set
  `DATABASE_URL`); the tests create a scratch database per run and skip
  with a clear message when no server is reachable. CI also runs the
  security scans (issue 52) on every PR: `make security` locally
  (govulncheck + gosec, installed like golangci-lint).

## Documents

| File | Purpose |
|---|---|
| [ROADMAP.md] | Phases, milestones, issue index |
| [docs/ARCHITECTURE.md] | Stack, repo layout, data model, pipelines |
| [docs/GUIDELINES.md] | How to work on this repo — the contract each change follows |
| [docs/adr/] | Architecture decision records |
| [issue tracker] | Issues — the spec and status for each unit of work |

[issue tracker]: https://github.com/JRehkemper/3d-print-keeper/issues
[ROADMAP.md]: ROADMAP.md
[docs/GUIDELINES.md]: docs/GUIDELINES.md
[docs/adr/]: docs/adr/
[docs/ARCHITECTURE.md]: docs/ARCHITECTURE.md
