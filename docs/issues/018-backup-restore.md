# Issue 018 — Backup & restore tooling

- **Status:** planned
- **Phase:** 5 — References & ops
- **Size:** M
- **Depends on:** 005
- **Blocks:** —

## Goal

Make the archive recoverable: `keeper backup` produces a restorable pair
(Postgres dump + blob tar); `keeper restore` rebuilds a clean environment.
Backups are the safety net for the content-addressed store (ADR 0002).

## Scope

**In:**
- `keeper backup [--out DIR]`: runs `pg_dump` (the postgres image ships the
  client tools) into a timestamped SQL file + tars the blob dir into a
  timestamped archive, both under `BACKUP_DIR`. Prints what it wrote.
- `keeper restore --from DIR --confirm`: requires an explicit `--confirm`
  flag (destructive); restores the DB from the dump and unpacks blobs;
  refuses to run without confirmation.
- Document the backup/restore procedure in `docs/ARCHITECTURE.md` §10 and
  `README.md`.
- Optional: a compose one-shot service or documented `docker compose exec`
  invocation for scheduled backups (recommendation: document manual + cron,
  don't build a scheduler).

**Out:**
- Incremental/differential backups, offsite upload, retention policy
  automation (note as future).

## Acceptance criteria

- [ ] `keeper backup` writes a DB dump + blob tar; both are non-empty and
      timestamped.
- [ ] `keeper restore --from DIR --confirm` on a clean environment reproduces
      the archive (healthz + a sample query + a blob opens).
- [ ] `keeper restore` without `--confirm` refuses (no destructive default).
- [ ] `pg_dump` version matches the server major (18) — verified in the
      integration test.
- [ ] Errors wrapped; non-zero exit on failure.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration: backup → wipe → restore → verify (healthz, row counts, blob
  integrity). This is the key error/recovery path — cover it fully.
- Unit: arg/flag handling (missing `--confirm`, bad `--from`).

## Notes

- Restore is destructive by design; the `--confirm` gate is the guard. Test
  that it truly refuses without the flag.
- This issue validates the whole storage story end-to-end (DB + blobs) —
  treat it as the "operations smoke test".
