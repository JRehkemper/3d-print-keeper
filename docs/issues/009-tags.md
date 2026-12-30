# Issue 009 — Tags

- **Status:** planned
- **Phase:** 2 — Models & UI
- **Size:** S
- **Depends on:** 007
- **Blocks:** 011

## Goal

Tags on models: create tags, assign/remove them on a model, list tags, and
filter models by tag. Tags are global in v1 (ADR 0003 — no per-user tags).

## Scope

**In:**
- Migration: `tag(id, name text UNIQUE, description, created_at)` and
  `model_tag(model_id, tag_id)` with composite PK.
- `GET /tags`: list all tags with usage counts.
- Tag management on the model detail page (007): add existing tag / create
  new / remove — via a small HTMX form (plain-HTML fallback required).
- `GET /models?tag=<name>`: filter the model list by tag (combines with 007
  pagination/sorting).
- Query layer for tag CRUD + assignment.

**Out:**
- Hierarchical tags, tag colors, per-user tags, bulk tag operations.

## Acceptance criteria

- [ ] Creating a tag with a duplicate name (case-insensitive) is rejected
      with a clear message (UNIQUE enforced at DB level too).
- [ ] Assigning/removing a tag on a model updates `model_tag` and the detail
      page reflects it.
- [ ] `/models?tag=X` shows only models with that tag; pagination still works.
- [ ] `/tags` shows tags with correct usage counts.
- [ ] Works without JS (HTMX is an enhancement).
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: create, duplicate name, assign, remove,
  filter-by-tag, usage counts. Error paths (duplicate, missing model/tag).

## Notes

- Case-insensitive uniqueness: store `name` lowercased (or a generated
  `name_lower` unique column) — pick one, document it, test both cases.
- Search (011) will join `tag.name`, so keep tag names normalized.
