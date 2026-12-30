# Issue 019 — Multi-user & OIDC (roadmap, design-first)

- **Status:** planned (future — not scheduled)
- **Phase:** 6 — Future
- **Size:** L
- **Depends on:** 006
- **Blocks:** —

> **Roadmap item.** Do not start until M1–M5 are done and the owner explicitly
> pulls it forward. This issue exists to reserve the slot and record the
> constraints now, so the groundwork in 006–018 doesn't have to be undone.

## Goal

Add real accounts and OIDC login, turning the single-user archive (ADR 0003)
into a multi-user one — without rewriting the query layer.

## Design constraints (recorded now, honored by earlier issues)

- No `users` table and no auth exist in v1 (ADR 0003).
- Query layer is written so an `owner_id` filter can be added in one migration
  + one middleware, without rewriting call sites. **Every issue 006–018 must
  respect this** (review checklist item).
- `person` is a standalone metadata entity; when accounts exist, a nullable
  `person.user_id` links a person to an account.

## Scope (when picked up)

- **Design doc first** (`docs/`): decide the ownership model (who owns models,
  files, tags, queue items; what's shared vs private), the migration for
  `users` + `owner_id` columns, and the auth middleware seam. Get owner
  sign-off before code.
- `users` table with `auth_subject` (OIDC subject) for linking IdP identities.
- `owner_id` columns on owned entities + one migration adding them.
- Auth middleware (session or JWT — decide in the design doc) gating
  mutations; reads may stay open or gate per the design doc.
- OIDC integration — **library choice requires a new ADR** (not pre-approved
  per ADR 0006).
- Backfill: existing single-user rows get the default owner.

**Out (for this issue):** granular permissions/roles beyond owner-vs-shared.

## Acceptance criteria (when implemented)

- [ ] Design doc approved before implementation.
- [ ] `users` + `owner_id` migration applies up/down cleanly.
- [ ] Existing data backfilled to the default owner.
- [ ] OIDC login works end-to-end against a test IdP (integration).
- [ ] Mutations require auth; unauthorized ⇒ clear 401/403, no data leak.
- [ ] ADR recorded for the OIDC library and the ownership model.

## Tests

- Integration: login, ownership enforcement (user A can't mutate user B's
  data), backfill correctness. Error paths (unauthorized, expired session).

## Notes

- This is the biggest future change; the whole point of recording constraints
  now is that it stays a migration + middleware, not a rewrite.
- If the ownership design turns out to need schema changes earlier, that's a
  signal to pull a smaller piece forward — discuss with the owner first.
