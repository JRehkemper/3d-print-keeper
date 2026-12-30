# Issue 010 — People

- **Status:** planned
- **Phase:** 2 — Models & UI
- **Size:** S
- **Depends on:** 006
- **Blocks:** 016

## Goal

A `person` entity ("who requested it / who it's for") with CRUD and a list
page. Persons are metadata records, not accounts (ADR 0003). The queue
(016) links prints to them.

## Scope

**In:**
- Migration: `person(id, name text UNIQUE NOT NULL, email, notes,
  created_at)`.
- `GET /people`: list (name, email, notes, created-at).
- CRUD forms: create / edit / (soft) delete. Delete only if unused by a
  print request — otherwise refuse with a clear message (the queue doesn't
  exist yet, so enforce the rule when 016 lands; for now, block delete of a
  person referenced anywhere and note the hook).
- Query layer for person CRUD.
- Nav link to `/people`.

**Out:**
- Linking people to models (prints link via the queue, 016).
- `person.user_id` (arrives with multi-user, issue 019).

## Acceptance criteria

- [ ] Creating a person with a duplicate name is rejected clearly.
- [ ] Edit updates fields; list reflects changes.
- [ ] Deleting a referenced person is refused with a clear message; deleting
      an unreferenced person works.
- [ ] Works without JS.
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: create, duplicate name, edit, delete-unused,
  delete-referenced (seed a fake reference), list. Error paths covered.

## Notes

- Keep the "referenced by" check as a small query function 016 can reuse for
  the queue's person links.
- Names are unique; if the owner later wants duplicates, that's an ADR +
  migration (e.g. drop UNIQUE, add a dedupe view).
