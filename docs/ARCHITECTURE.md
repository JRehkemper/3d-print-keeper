# Architecture — 3D Print Keeper

Status: draft (planning phase). Decisions recorded in `docs/adr/`.

## 1. Purpose

A self-hosted app that is the single source of truth for 3D-printing files:

- Archive every 3D file format owned (STL, G-code, slicer project files, CAD
  exports, …) with **versions and iterations per model**.
- Make everything findable: rich search across names, tags, people, and
  metadata extracted from G-code.
- **Reuse G-code**: pick the right G-code for a model (printer, filament,
  print time/length) instead of re-slicing blindly.
- Track **who requested what** in a print queue ("order list").
- Remember **where a model came from** (Thingiverse/Printables links).
- Later: folder-watch import, multi-user/OIDC, downloading files from model
  sites.

**Non-goals for v1:** slicing, printer control, multi-user auth, semantic
(vector) search, public hosting/sharing, scraping model sites.

## 2. Stack

| Concern | Choice | Decision record |
|---|---|---|
| Language | Go, stdlib-first | ADR 0006 |
| Database | PostgreSQL 18 | — |
| Web | `net/http` (Go 1.22 routing patterns) + `templ` → `html/template` + HTMX | ADR 0001 |
| Migrations | `golang-migrate`, embedded FS | ADR 0006 |
| DB driver | `pgx` | ADR 0006 |
| Deployment | Docker Compose: app + `postgres:18-alpine` | ADR 0001 |
| File storage | Content-addressed files on disk; metadata in Postgres | ADR 0002 |

Rationale: one small static binary, server-rendered pages with minimal JS,
no external services. Postgres full-text search covers the search needs
without Elasticsearch or vector databases (ADR 0004). Machine-facing
endpoints (healthz, file downloads) mount under the versioned prefix
`/api/v1/` (ADR 0009); server-rendered pages are the UI and stay
unversioned.

## 3. Repository layout

```
cmd/keeper/              main; subcommands: serve, migrate, import,
                         backup (018), watch (021, future)
internal/
  config/                env/config parsing & validation
  storage/               blob store (content-addressed, on disk)
  format/                file format registry & detection
  ingest/                pipeline: hash → store → rows → (gcode extract)
  gcode/                 G-code header comment parser
  db/                    pgx pool, schema migrations, query helpers
  web/                   handlers, templates (templ), static assets
migrations/              numbered SQL migrations (append-only)
docs/                    ARCHITECTURE.md, GUIDELINES.md, adr/
testdata/                sample files per package (e.g. internal/gcode/testdata)
Makefile                 fmt, vet, test, build, check, test-integration
docker-compose.yml
Dockerfile
```

Per-package `testdata/` is the Go convention; golden G-code samples live in
`internal/gcode/testdata/`.

## 4. Data model

Model-centric versioning (ADR 0002): a **model** is the thing you iterate on;
each **version** is a snapshot holding files; files reference content-addressed
**blobs**.

```mermaid
erDiagram
    MODEL ||--o{ MODEL_VERSION : has
    MODEL_VERSION ||--o{ FILE : contains
    FILE }o--|| BLOB : "bytes live in blob store"
    FILE ||--o| GCODE_PROFILE : "describes (gcode only)"
    MODEL ||--o{ MODEL_TAG : tagged
    TAG ||--o{ MODEL_TAG : ""
    MODEL ||--o{ PRINT_REQUEST : requested
    PERSON ||--o{ PRINT_REQUEST : requests
    PRINT_REQUEST }o--o| FILE : "prints with"
```

### Tables

**`blob`** — metadata only; bytes live under `$DATA_DIR/blobs/<2-char-prefix>/<sha>`.

| column | type | notes |
|---|---|---|
| `sha256` | `char(64)` PK | content hash |
| `size` | `bigint` | not null, > 0 for stored files |
| `created_at` | `timestamptz` | |

Deduplication falls out of the hash. No refcounting: deleting a model does
not delete blobs (archive semantics).

**`file_format`** — `name text PK`, `description text`. Seeded rows: `stl`,
`gcode`, `3mf`, `step`, `stp`, `obj`, `amf`, `ply`, `off`, `unknown`. The
ingest maps a file extension to a format name; unknown extensions map to
`unknown` (the file is still stored).

**`model`**

| column | type | notes |
|---|---|---|
| `id` | `bigint` identity PK | |
| `name` | `text` | not null |
| `description` | `text` | |
| `source_url` | `text` | nullable — Thingiverse/Printables/other link (issue 017) |
| `source_site` | `text` | nullable — detected: `thingiverse`, `printables`, `other` |
| `source_note` | `text` | nullable |
| `created_at` / `updated_at` | `timestamptz` | |

**`model_version`**

| column | type | notes |
|---|---|---|
| `id` | `bigint` identity PK | |
| `model_id` | FK `model` | |
| `version_no` | `int` | unique per model (1..n, assigned by ingest) |
| `label` | `text` | nullable, e.g. `"v2 — fixed overhang"` |
| `notes` | `text` | |
| `created_at` | `timestamptz` | |

**`file`**

| column | type | notes |
|---|---|---|
| `id` | `bigint` identity PK | |
| `version_id` | FK `model_version` | |
| `blob_sha256` | FK `blob` | |
| `original_name` | `text` | filename as uploaded |
| `format` | FK `file_format` | |
| `size` | `bigint` | |
| `created_at` | `timestamptz` | |

**`gcode_profile`** (1:1 with a `file` whose format is `gcode`) — see ADR 0005.

| column | type | notes |
|---|---|---|
| `file_id` | FK `file`, unique | |
| `slicer`, `slicer_version`, `printer`, `filament` | `text` | nullable — whatever the slicer header exposes |
| `nozzle_diameter_mm`, `layer_height_mm` | `numeric` | nullable |
| `est_print_time` | `interval` | nullable |
| `filament_length_mm` | `bigint` | nullable |
| `layer_count` | `int` | nullable |
| `source` | `text` | `extracted` \| `manual`, not null — extraction never overwrites a `manual` row |
| `updated_at` | `timestamptz` | |

**`tag`** — `id`, `name text unique`, `description`, `created_at`.
**`model_tag`** — `(model_id, tag_id)` PK. Tags are global in v1 (no per-user
tags; see ADR 0003).

**`person`** — `id`, `name text unique not null`, `email text nullable`,
`notes text`, `created_at`. Persons are metadata records ("who requested /
who it is for"), not accounts. ADR 0003 plans a nullable `person.user_id`
link once accounts exist.

**`print_request`** (the queue) — see §8.

| column | type | notes |
|---|---|---|
| `id` | `bigint` identity PK | |
| `model_id` | FK `model` | |
| `person_id` | FK `person` | |
| `status` | `text` | `requested` \| `scheduled` \| `printed` \| `cancelled`, not null |
| `requested_at` | `timestamptz` | not null, default now |
| `scheduled_at`, `printed_at`, `cancelled_at` | `timestamptz` | nullable |
| `notes` | `text` | |
| `chosen_file_id` | FK `file`, nullable | the G-code actually used — feeds "which G-code worked for model X?" |
| `created_at` / `updated_at` | `timestamptz` | |

### Multi-user preparation (ADR 0003)

No `users` table and no auth in v1. Preparation instead of dead schema:

- No global-unique constraints on user-owned entities beyond what a
  single-owner archive needs (tags/persons are shared by design).
- Query layer is written so an `owner_id` filter can be added in one
  migration + middleware step later, without rewriting call sites.
- `person.user_id` and a `users` table arrive with issue 019.

## 5. Ingest pipeline

One pipeline, three entry points today (CLI now; web upload in 008; folder
watcher later via CLI — ADR 0002, issue 021):

```
input (reader + filename + target model?)
  │
  ├─ 1. stream SHA-256  ──────────────► blob store Put (dedup, atomic write)
  ├─ 2. detect format   (extension → file_format; unknown ⇒ "unknown")
  ├─ 3. resolve target: --model <id>  → new version of that model
  │                --new <name>       → create model + version 1
  ├─ 4. insert file row (version, blob, name, format, size)
  └─ 5. if format = gcode: gcode.Extract → upsert gcode_profile
        (source=extracted; NEVER overwrite a manual row — ADR 0005)
```

Properties:

- **Idempotent re-import**: same file twice ⇒ one blob, two `file` rows
  (each in its own version). This is what makes the future folder watcher
  safe to re-run.
- Streaming end-to-end: no full file in memory; size cap configured
  (`UPLOAD_MAX_BYTES`, default 512 MiB).
- `internal/ingest.Pipeline` is a plain package with injected `*sql.DB` and
  `storage.Store` — testable without HTTP.

## 6. Search

ADR 0004: Postgres full-text search first, embeddings deferred behind a seam.

- v1: `websearch_to_tsquery` over `model.name`, `model.description`,
  `model_version.label/notes`, `tag.name` (joins at query time — personal
  scale makes this fine), ranked with `ts_rank`.
- Faceted filters combined with the query: tag, format, (from 014) printer,
  filament, est. print time range; (from 016) person.
- Indexing: expression GIN index on `to_tsvector(model.name || ' ' || description)`
  first; if joins dominate, upgrade to a trigger-maintained `tsvector` column
  on `model` (noted, not pre-built).
- Seam: a `search.Search` interface (`Query(ctx, opts) ([]Result, error)`) so
  a future pgvector/embedding implementation can be added without touching
  handlers.

## 7. G-code metadata

ADR 0005: header-comment extraction with manual override.

- `internal/gcode` reads the first 64 KiB (configurable) and parses `;`
  comments for known slicer dialects: PrusaSlicer/OrcaSlicer, Cura, and
  generic/other (best effort).
- Extracts what the slicer exposes — printer profile, slicer name/version,
  filament type, nozzle diameter, layer height, estimated print time, and
  where available layer count / filament length. Anything missing stays
  `NULL`; the UI (014) lets the user fill or correct it.
- No toolpath/"deep" parsing in v1.
- Golden-file tests with anonymized real-world samples in
  `internal/gcode/testdata/` (one per dialect + a comment-free file).

## 8. Print queue

Status machine (enforced in the service layer, issue 015):

```
requested ──► scheduled ──► printed
     │              │
     └──► cancelled ◄┘   (cancelled is terminal)
```

- Creating a request: model + person + notes; optionally pick the G-code file
  now (`chosen_file_id`) or when marking it printed.
- `chosen_file_id` closes the loop with search: "what did we print last time,
  and with which G-code?"
- UI (016): queue page with status filters, HTMX buttons for transitions,
  model detail shows open requests.

## 9. References & imports

v1 (issue 017): a model can carry `source_url` / `source_site` /
`source_note`. The form validates the URL (http/https) and detects the site
from the host (`thingiverse.com`, `printables.com`, else `other`). **No
network fetching in v1** — bookmarks only, per decision.

Seams for later:

- Issue 020 (download adapters): a `Source` interface
  (`URL → metadata + files`) so Thingiverse/Printables downloads plug into
  the existing ingest pipeline behind the bookmark flow.
- Issue 021 (folder watcher): a watched folder is just a repeated
  `keeper import` loop; dedup makes re-imports safe. `fsnotify` would be a
  new dependency — must be approved per ADR 0006 when the issue is picked up.

## 10. Deployment & operations

```
docker-compose.yml
  app:  build (multi-stage Dockerfile → static binary in FROM scratch,
        issue 51),
        env: DATABASE_URL, LISTEN_ADDR=:8080, DATA_DIR=/data,
             UPLOAD_MAX_BYTES, BACKUP_DIR
        volumes: blobs (named volume), backups (named volume)
        healthcheck: keeper healthcheck (GET /api/v1/healthz)
  db:   postgres:18-alpine, volume pgdata, healthcheck pg_isready
```

- Migrations run automatically on every `keeper serve` startup (idempotent,
  ADR 0008); the `keeper migrate` subcommand remains for manual `down`/`status`.
- Backup/restore (issue 018): `keeper backup` writes a pair under
  `BACKUP_DIR` — `pg_dump --clean --if-exists` (the app image carries
  the PostgreSQL 18 client tools) plus a `tar.gz` of the blob store —
  named `keeper-<UTC timestamp>`. `keeper restore --from DIR --confirm`
  rebuilds from the newest pair: blobs unpacked, then the dump applied
  with `ON_ERROR_STOP` — destructive by design, `--confirm` is the
  gate. Stop the app while restoring; schedule with cron
  (`docker compose exec app keeper backup`) — no scheduler is built.
  Incremental backups, offsite upload, and retention automation are
  future work.
- Config is env-only; `internal/config` validates at startup with clear
  errors. No config files, no secrets in the repo.
- The app image is `FROM scratch` (issue 51): the static keeper binary
  plus the PostgreSQL 18 client closure (pg_dump/psql and their
  libraries), copied from the same `postgres:18-alpine` tag the database
  runs — no shell, no package manager. The healthcheck runs through
  `keeper healthcheck`, because scratch ships no wget.

## 11. Testing strategy

Summary; details in `docs/GUIDELINES.md`.

- **Unit**: pure packages (`storage`, `format`, `gcode`, `config`) —
  table-driven, golden files for the parser.
- **Integration**: `internal/db` + handlers against a real Postgres
  (`make test-integration`, uses the compose DB; skipped with a clear
  message if unavailable — never silently passing).
- Every issue ships with tests for its error paths.

## 12. Resolved during planning

- Go module path: `github.com/jrehkemper/3d-print-keeper` (lowercase).
- Migrations run automatically on every `keeper serve` startup — ADR 0008.
- Postgres major version: 18.
