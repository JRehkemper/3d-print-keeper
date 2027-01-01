package web

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
)

// This file holds the search page (roadmap issue 011; ADR 0004):
// GET /search (and /search/) runs the archive's full-text search over
// model names, descriptions, version labels/notes, and tag names, with
// tag and format facets. The handler talks to the search.Search seam —
// never to the FTS implementation — so a semantic-search backend can
// replace it without touching this file.

// handleSearch serves GET /search (and /search/): the search page. The
// ?q= text and the ?tag=/?format= facets go through deps.Search (issue
// 011); the facet forms' choices — every tag and every seeded format —
// come from the query layer. An empty q shows all models (the
// documented choice of the issue); a search failure is logged and
// answered with the 500 page, while "nothing matched" is a friendly
// empty state, never an error.
func handleSearch(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		tag := tagFilterFromQuery(r.URL.Query().Get("tag"))
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))

		results, err := deps.Search.Query(r.Context(), search.Options{
			Query:  q,
			Tag:    tag,
			Format: format,
		})
		if err != nil {
			slog.Error("web: search models", "q", q, "tag", tag, "format", format, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}

		// The forms' choices: every tag (issue 009) and every seeded
		// file format.
		tags, err := db.ListTags(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list tags", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}
		formats, err := db.ListFileFormats(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list file formats", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}

		renderPage(w, r, 0, "Search", SearchPage(results, q, tag, format, tags, formats))
	}
}
