# Issue 016 — Print queue UI

- **Status:** planned
- **Phase:** 4 — Queue
- **Size:** M
- **Depends on:** 010, 015
- **Blocks:** —

## Goal

The "order list" as a usable page: see open requests, create new ones, move
them through the lifecycle, pick the G-code that was used, and see who
requested it. HTMX for status buttons, plain-HTML fallback required.

## Scope

**In:**
- `GET /queue`: list requests (default: open = `requested`+`scheduled`),
  filter by status, show model, person, status, timestamps, notes, chosen
  file. Sort by `requested_at`.
- `GET/POST /queue/new`: create — pick model (dropdown of models), person
  (dropdown of people), notes. Runs `queue.Create`.
- Status transitions via HTMX buttons on each row (Schedule / Mark printed /
  Cancel), calling the 015 service; invalid transitions show an inline error.
- Choose G-code: on a request, dropdown of that model's gcode files ⇒
  `queue.ChooseFile`.
- Model detail (007) shows that model's open requests.
- Search facet: person (extends 011/014 opts) — "models/people in the queue".

**Out:**
- Notifications, priority, bulk actions, printing to a printer.

## Acceptance criteria

- [ ] `/queue` lists open requests with model/person/status; status filter works.
- [ ] Creating a request via the form works; it appears in the list.
- [ ] HTMX status buttons transition correctly; invalid transition shows an
      error and doesn't change state.
- [ ] Choosing a G-code file records `chosen_file_id`.
- [ ] Model detail shows open requests for that model.
- [ ] Works without JS (plain form posts + full reloads as fallback).
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: list + filter, create, each transition via the
  service, invalid transition error surfaced, choose-file, person facet in
  search.
- Handler tests for the HTMX endpoints (status change returns the right
  partial/redirect).

## Notes

- Reuse the 015 service exclusively — no status logic in handlers.
- The person facet here is the last search facet; keep `search.Search` opts
  stable (ADR 0004 seam).
- This completes the "link prints to persons" requirement from the owner.
