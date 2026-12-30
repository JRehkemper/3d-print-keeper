# Issue 020 — Site download adapters (roadmap)

- **Status:** planned (future — not scheduled)
- **Phase:** 6 — Future
- **Size:** L
- **Depends on:** 017
- **Blocks:** —

> **Roadmap item.** Do not start until M1–M5 are done and the owner explicitly
> pulls it forward. v1 stores links as bookmarks only (issue 017); this issue
> is about actually fetching files from model sites.

## Goal

Turn a stored source link into files: fetch the STL/G-code from
Thingiverse/Printables and feed it through the existing ingest pipeline —
the owner's "quickstart" path.

## Design constraints (recorded now)

- v1 is bookmarks-only (issue 017): **no outbound fetching yet**. This issue
  adds it behind a clean seam.
- `internal/source` (from 017) already does pure host detection; extend it,
  don't replace it.
- Any new dependency (HTTP client beyond stdlib, scraping helper) requires an
  ADR (ADR 0006).
- Both sites have anti-bot measures and may require auth; "best effort" is the
  honest expectation — record failures gracefully, never crash the import.

## Scope (when picked up)

- **Design doc first**: a `Source` interface
  (`URL → metadata + files` or a clear "can't fetch" result), adapter
  structure for Thingiverse/Printables, and how failures surface to the user.
  Owner sign-off before code.
- Adapters plugged into `ingest.Pipeline` so fetched files are stored exactly
  like manual uploads (dedup, format detection, G-code extraction all reuse).
- UI affordance on a model with a source link: "try to fetch files" with
  clear success/partial/failure feedback.
- Respect robots/ToS; rate-limit; no aggressive scraping (note in design doc).

**Out:** full metadata scraping (name/description auto-fill) unless the design
doc opts in; bulk fetching.

## Acceptance criteria (when implemented)

- [ ] Design doc approved before implementation.
- [ ] Fetching a supported URL yields files that ingest normally (dedup +
      G-code extraction work).
- [ ] Unsupported/blocked URLs return a clear "can't fetch" result, no crash.
- [ ] No fetch happens without user action (still opt-in per model).
- [ ] ADR recorded for any new dependency.

## Tests

- Integration with a stubbed `Source` (no real network in tests): success,
  partial, failure paths. Adapters unit-tested against recorded fixtures
  (anonymized), not live sites.

## Notes

- This is the "quickstart" half of the owner's import request; 017 is the
  "reference" half. Keeping them separate means reference-only works without
  any fetching risk.
- Network in tests is forbidden — use stubs/fixtures (GUIDELINES: Testing).
