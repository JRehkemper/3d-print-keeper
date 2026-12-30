# Issue 017 — Source references (Thingiverse/Printables)

- **Status:** planned
- **Phase:** 5 — References & ops
- **Size:** S
- **Depends on:** 008
- **Blocks:** 020

## Goal

Store where a model came from: a `source_url` (+ detected site + note) on the
model, added/edited through the upload form and shown on the detail page.
**Bookmarks only — no network fetching in v1** (per decision). Download
adapters are a separate future issue (020).

## Scope

**In:**
- The `source_url` / `source_site` / `source_note` columns already exist on
  `model` (issue 003) — this issue is the UI + detection logic.
- On the new-model form (008) and an edit affordance: fields for source URL
  and note. Validate URL is http/https.
- Site detection from the host: `thingiverse.com` ⇒ `thingiverse`,
  `printables.com` ⇒ `printables`, else `other` (also `null` if no URL).
- Model detail shows a source badge/link ("From Thingiverse ↗").
- `internal/source`: small pure package — `Detect(host) (site, ok)` —
  table-tested, no I/O.

**Out:**
- Downloading files from sites (020), scraping metadata, auto-filling name/
  description from the site.

## Acceptance criteria

- [ ] Adding a Thingiverse URL on a model stores `source_site='thingiverse'`
      and the detail page shows the badge/link.
- [ ] A Printables URL ⇒ `printables`; any other host ⇒ `other`; no URL ⇒
      `null`.
- [ ] Non-http(s) URL rejected with a clear message.
- [ ] Editing/clearing the source works.
- [ ] No outbound network calls are made (bookmarks only).
- [ ] Exported identifiers have doc comments.

## Tests

- Unit: `source.Detect` table-driven (thingiverse, printables, other, empty,
  malformed host, subdomains).
- Integration: form submit stores + detects; invalid URL rejected; detail
  renders badge.

## Notes

- Keep detection pure and behind `internal/source` so 020 (download adapters)
  can extend it without touching handlers.
- This satisfies "import links … as reference" from the owner; "quickstart"
  (download) is explicitly 020.
