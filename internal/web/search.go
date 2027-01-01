package web

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
)

// This file holds the search page (roadmap issue 011; ADR 0004):
// GET /search (and /search/) runs the archive's full-text search over
// model names, descriptions, version labels/notes, and tag names, with
// tag and format facets — and the G-code profile facets of issue 014
// (printer, filament, max print time) and the person facet of issue
// 016. The handler talks to the
// search.Search seam — never to the FTS implementation — so a
// semantic-search backend can replace it without touching this file.

// handleSearch serves GET /search (and /search/): the search page. The
// ?q= text and the ?tag=/?format=/?person= facets go through deps.Search
// (issue 011; the person facet lands with issue 016); the
// ?printer=/?filament=/?time_max= facets of issue 014 join them. The
// facet forms' choices — every tag, every seeded format, and every
// person — come from the query layer, and each result's preview
// thumbnail (issue 68) is resolved in one batch query against the
// version table. An empty q shows all models (the documented choice of
// the issue); a search failure is logged and answered with the 500
// page, while "nothing matched" is a friendly empty state, never an
// error.
func handleSearch(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		q := strings.TrimSpace(query.Get("q"))
		tag := tagFilterFromQuery(query.Get("tag"))
		format := strings.ToLower(strings.TrimSpace(query.Get("format")))
		printer := strings.TrimSpace(query.Get("printer"))
		filament := strings.TrimSpace(query.Get("filament"))
		timeMaxRaw := strings.TrimSpace(query.Get("time_max"))
		timeMax := timeMaxFromQuery(timeMaxRaw)
		person := strings.TrimSpace(query.Get("person"))

		results, err := deps.Search.Query(r.Context(), search.Options{
			Query:    q,
			Tag:      tag,
			Format:   format,
			Printer:  printer,
			Filament: filament,
			TimeMax:  timeMax,
			Person:   person,
		})
		if err != nil {
			slog.Error("web: search models", "q", q, "tag", tag, "format", format,
				"printer", printer, "filament", filament, "time_max", timeMaxRaw,
				"person", person, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}

		// The result thumbnails (issue 68): the newest preview version
		// per result model, resolved in one batch query. Models without
		// a preview are simply absent from the map — their rows carry no
		// thumbnail.
		modelIDs := make([]int64, 0, len(results))
		for _, res := range results {
			modelIDs = append(modelIDs, res.Model.ID)
		}
		previews, err := db.ListLatestVersionPreviews(r.Context(), deps.Pool, modelIDs)
		if err != nil {
			slog.Error("web: list latest version previews", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}

		// The forms' choices: every tag (issue 009), every seeded
		// file format, and every person (issue 016).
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
		people, err := db.ListPeople(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list people", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Search", InternalError())
			return
		}

		renderPage(w, r, 0, "Search", SearchPage(results, previews, q, tag, format, printer, filament, timeMaxRaw, person, tags, formats, people))
	}
}

// timeMaxFromQuery normalizes the ?time_max= parameter (issue 014): a Go
// duration string ("2h15m", "90m"). Anything that does not parse — and
// every non-positive duration — means "no condition", the pages'
// normalize-don't-reject answer to a malformed parameter: the raw value
// still echoes back in the form, and the search simply ignores it.
func timeMaxFromQuery(s string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}
