# Issue 008 — Upload & versioning UI

- **Status:** planned
- **Phase:** 2 — Models & UI
- **Size:** M
- **Depends on:** 005, 007
- **Blocks:** 017

## Goal

Upload files through the web UI using the ingest pipeline (issue 005): create
a **new model** with files, or **add a version** to an existing model. Plain
forms first (HTMX optional), with validation errors shown and PRG redirects.

## Scope

**In:**
- `GET/POST /models/new`: form — model name, description, optional label,
  one or more files (multipart). POST runs the ingest pipeline per file
  against the new model; on success redirect to the model detail (PRG); on
  error re-render with field errors.
- `GET/POST /models/{id}/versions/new`: form — add a version (label,
  optional notes) + files to an existing model.
- Validation: empty name, no files, oversize file (from `UPLOAD_MAX_BYTES`),
  missing model id. Errors wrapped and shown, never 500.
- Stream uploads to a temp file, then hand to `ingest.Pipeline` (no
  full-file-in-memory).

**Out:**
- Drag-and-drop, multi-model upload, editing/deleting models (future).

## Acceptance criteria

- [ ] Creating a new model with a file ⇒ model + version + file rows exist;
      redirect to detail; the file downloads (via 007).
- [ ] Adding a version to an existing model ⇒ new `version_no`, files
      attached; detail page reflects it.
- [ ] Re-uploading identical bytes ⇒ dedup (one blob) per ADR 0002.
- [ ] Validation errors render inline (empty name, no file, oversize);
      no partial rows on failure.
- [ ] Works without JS (plain POST + redirect).
- [ ] Exported identifiers have doc comments.

## Tests

- Integration (real DB + temp blob dir), table-driven: success (new model),
  success (new version), dedup, empty name, no files, oversize, missing
  model. Error paths covered.
- Multipart handler tests via `httptest`.

## Notes

- Reuse `ingest.Pipeline` exactly — no second ingest path in the web layer
  (ADR 0002: one pipeline for all entry points).
- This is where `source_url` fields (017) will hang off the new-model form.
