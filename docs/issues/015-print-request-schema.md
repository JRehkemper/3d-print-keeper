# Issue 015 — Print request schema & lifecycle

- **Status:** planned
- **Phase:** 4 — Queue
- **Size:** S
- **Depends on:** 003, 010
- **Blocks:** 016

## Goal

The `print_request` table and a service layer that enforces the status state
machine (requested → scheduled → printed; cancelled is terminal). No UI yet —
that's 016. This is the "order list" data contract.

## Scope

**In:**
- Migration: `print_request` per ARCHITECTURE §4 — `model_id` FK, `person_id`
  FK (the `person` table comes from issue 010, a dependency of this issue),
  `status` CHECK in
  (`requested`,`scheduled`,`printed`,`cancelled`), timestamps
  (`requested_at`, `scheduled_at`, `printed_at`, `cancelled_at`), `notes`,
  `chosen_file_id` FK (nullable).
- `internal/queue` service:
  - `Create(ctx, modelID, personID, notes) → request` (status `requested`,
    `requested_at=now`).
  - `Transition(ctx, id, to)`: enforce the state machine; invalid transition
    ⇒ wrapped error; set the matching timestamp.
  - `ChooseFile(ctx, id, fileID)`: set `chosen_file_id` (must be a file of
    the request's model — validate).
  - List open / all requests.
- Cancelled is terminal (no transitions out of it).

**Out:**
- HTTP surface (016), notifications, priority ordering.

## Acceptance criteria

- [ ] Create ⇒ status `requested`, `requested_at` set.
- [ ] Valid transitions update status + timestamp; invalid transitions return
      a wrapped error and leave state unchanged.
- [ ] Cancelled requests cannot transition further.
- [ ] `chosen_file_id` must reference a file belonging to the request's model;
      otherwise error.
- [ ] FKs enforced (model, person, file).
- [ ] Exported identifiers have doc comments.

## Tests

- Integration, table-driven: create, each valid transition, each invalid
  transition, cancelled-terminal, choose-file valid/invalid, FK violations.
- Error paths covered (this is mostly an error-path issue).

## Notes

- The state machine is small but load-bearing for 016 — keep transitions in
  one place (the service), not scattered in handlers.
- `chosen_file_id` is what closes the loop with search ("which G-code worked
  for model X?").
