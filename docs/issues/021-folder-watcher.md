# Issue 021 — Folder watcher import (roadmap)

- **Status:** planned (future — not scheduled)
- **Phase:** 6 — Future
- **Size:** M
- **Depends on:** 005
- **Blocks:** —

> **Roadmap item.** Do not start until M1–M5 are done and the owner explicitly
> pulls it forward. This is the owner's "save files to a folder on my drive and
> they get imported" requirement — the feature that makes the app worth using
> over plain folder sync.

## Goal

Watch a directory; when files appear/change, import them through the existing
ingest pipeline (issue 005) — no new ingest path, no re-inventing storage.

## Design constraints (recorded now)

- The ingest pipeline (005) is the single entry point all import paths reuse
  (ADR 0002). The watcher is just a repeated `keeper import` loop.
- **Dedup makes re-imports safe**: same bytes ⇒ one blob, new file rows. The
  watcher can re-run without duplicating storage.
- `fsnotify` is **not** pre-approved (ADR 0006) — adding it requires an ADR
  update before it lands in `go.mod`.
- Decide: in-process `keeper watch <dir>` subcommand vs an external agent
  calling `keeper import`. Recommendation: in-process subcommand (simpler
  ops); record the choice.

## Scope (when picked up)

- **Design doc first**: watch mechanism (in-process vs external), how a new
  file maps to a model (new model per file? configurable target dir → model
  mapping?), ignore rules (temp files, partial writes), and error handling
  (a bad file must not kill the watcher). Owner sign-off before code.
- `keeper watch <dir> [--target-model …]` (or the chosen design): detect
  creates/moves, wait for write-completion (size stable / temp-file
  convention), then call the ingest pipeline.
- Graceful shutdown (context) — every goroutine has a clear stop (global
  rules).
- Logging of what was imported/skipped/failed.

**Out:** recursive watching beyond the design doc, cross-device sync,
deletion propagation.

## Acceptance criteria (when implemented)

- [ ] Design doc approved before implementation.
- [ ] Dropping a file in the watched dir imports it (model/version/file rows
      exist, file downloadable).
- [ ] Re-dropping the same file does not duplicate the blob (dedup verified).
- [ ] A corrupt/oversize file is logged and skipped; the watcher keeps running.
- [ ] Partial writes are not imported until complete (size-stable check or
      temp-file convention).
- [ ] Shutdown is clean (no goroutine leaks).
- [ ] ADR recorded for `fsnotify` (or the chosen alternative).

## Tests

- Integration: file-appears → imported; re-import dedup; corrupt file skipped;
  watcher survives a bad file; clean shutdown. Use a temp dir + real ingest.
- Unit: the write-completion / ignore-rule logic.

## Notes

- This is the feature the owner called out as "otherwise I will probably not
  use this app" — it's the difference between a database and a folder sync.
  Keep the ingest seam clean so this stays a thin watcher, not a new pipeline.
- No network, no JS — pure filesystem + DB (GUIDELINES: Testing).
