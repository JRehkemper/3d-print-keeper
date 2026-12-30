# 0002 — Model-centric versioning with a content-addressed blob store

- **Status:** accepted
- **Date:** 2026-12-30

## Context

Files must be versioned per model ("iterations of models"), and the same
bytes are often stored repeatedly (re-uploads, the same G-code shared between
models, future folder re-imports). Storing BLOBs in Postgres would bloat
backups and complicate the compose setup; storing files under arbitrary user
paths loses dedup and rename safety.

## Decision

- **Data model:** `model` → `model_version` → `file`. A model is the thing
  you iterate on; each version is a snapshot; files reference content.
- **Storage:** bytes live on disk under `$DATA_DIR/blobs/<2-char-prefix>/<sha256>`,
  content-addressed. Postgres stores only metadata (`blob` rows: hash, size).
- **Dedup:** free via the hash. No refcounting: deleting a model does not
  delete blobs (archive semantics — deletion is a rare, deliberate act).
- **One ingest pipeline** for all entry points (CLI, web upload, future
  folder watcher), streaming end-to-end.

## Consequences

- Re-importing the same file is safe and idempotent (one blob, new file
  rows) — this is what makes the future folder watcher trivial.
- Backups = `pg_dump` + tar of the blob dir (issue 018).
- "Which G-code belongs to which model/version?" is a first-class query.
- Disk usage grows monotonically; pruning is a future, explicit feature.
