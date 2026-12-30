# 0003 — Single-user v1; multi-user and OIDC later

- **Status:** accepted
- **Date:** 2026-12-30

## Context

The app is for one person today, but multi-user is on the roadmap and OIDC
is a desired later addition. The owner asked to "take preparations where
necessary (db-schema) but leave it without for the moment".

## Decision

- v1 has **no auth and no login**.
- No `users` table in v1 — an unused table is dead schema that misleads.
  Preparation happens through design constraints instead:
  - No global-unique constraints on entities that will later be
    user-owned (beyond what a single-owner archive genuinely needs).
  - The query layer is written so an `owner_id` filter can be introduced in
    one migration plus one middleware, without rewriting call sites.
  - `person` (who requested/is intended for a print) is a standalone
    metadata entity; when accounts exist, a nullable `person.user_id` links
    them.
- Issue 019 (roadmap) delivers: `users` table (with `auth_subject` for
  OIDC), owner columns, auth middleware, and the OIDC integration (library
  choice requires an ADR at that time — not pre-approved).

## Consequences

- Simpler schema, UI, and tests now.
- Multi-user later is a schema migration + middleware + ownership plumbing,
  not a rewrite — provided the query-layer rule above is respected in every
  issue until then.
- Anyone reviewing issues 006–018 should check: "could an owner filter be
  added here without restructuring?"
