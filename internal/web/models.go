package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// This file holds the model pages (issue 007): the list (GET /models),
// the detail timeline (GET /models/{id}), and the display helpers the
// templates use. Query-parameter handling normalizes instead of rejecting:
// a malformed ?page=/?size=/?sort= falls back to the defaults, so a typo'd
// URL never 400s a browse.

// Pagination and sort knobs of the model list (issue 007).
const (
	defaultModelsPageSize = 20        // page size when ?size= is unset or invalid
	maxModelsPageSize     = 100       // ?size= is capped here
	sortName              = "name"    // default sort: A–Z
	sortUpdated           = "updated" // sort: most recently updated first
)

// handleModelsList serves GET /models (and /models/): the model list,
// paginated and sortable (issue 007). See parseModelsQuery for the
// parameter rules; a query failure is logged and answered with the 500
// page.
func handleModelsList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, size, sort := parseModelsQuery(r)

		models, total, err := db.ListModels(r.Context(), deps.Pool, page, size, sort)
		if err != nil {
			slog.Error("web: list models", "page", page, "size", size, "sort", sort, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
			return
		}

		pages := (total + size - 1) / size
		if pages < 1 {
			pages = 1 // an empty archive still shows "Page 1 of 1"
		}
		if page > pages {
			page = pages // a page beyond the last shows the last page
		}
		renderPage(w, r, 0, "Models", ModelsList(models, page, pages, sort))
	}
}

// parseModelsQuery normalizes the list page's ?page=, ?size=, and ?sort=
// parameters (issue 007): page defaults to 1 and any non-positive or
// invalid value falls back to it; size defaults to defaultModelsPageSize
// and is capped at maxModelsPageSize; sort is sortName (default) or
// sortUpdated, anything else sorts by name.
func parseModelsQuery(r *http.Request) (page, size int, sort string) {
	page, size, sort = 1, defaultModelsPageSize, sortName

	if p := r.URL.Query().Get("page"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			page = n
		}
	}
	if s := r.URL.Query().Get("size"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			if n > maxModelsPageSize {
				n = maxModelsPageSize
			}
			size = n
		}
	}
	if t := r.URL.Query().Get("sort"); t == sortUpdated {
		sort = sortUpdated
	}
	return
}

// handleModelDetail serves GET /models/{id}: the model's version timeline,
// newest first, with each version's files and their download links (issue
// 007), plus any ?msg= carried by a redirect — the upload forms (issue
// 008) land here after a successful import. A non-numeric or missing id,
// or a model that does not exist, gets the 404 page — never a 500 and
// never a panic.
func handleModelDetail(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}

		m, err := db.GetModel(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get model", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			// Files per version, one query per version: personal scale
			// makes the N+1 irrelevant (the issue's note), and it keeps
			// the query layer in simple primitives the write issues
			// reuse.
			versions, err := db.ListVersions(r.Context(), deps.Pool, id)
			if err != nil {
				slog.Error("web: list versions", "id", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
				return
			}

			timeline := make([]versionTimeline, 0, len(versions))
			for _, v := range versions {
				files, err := db.ListFiles(r.Context(), deps.Pool, v.ID)
				if err != nil {
					slog.Error("web: list files", "version", v.ID, "error", err)
					renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
					return
				}
				timeline = append(timeline, versionTimeline{version: v, files: files})
			}

			renderPage(w, r, 0, m.Name, ModelDetail(m, timeline, r.URL.Query().Get("msg")))
		}
	}
}

// versionTimeline pairs a version with its files for the detail page.
type versionTimeline struct {
	version db.ModelVersion
	files   []db.File
}

// modelURL builds the detail-page URL of model id.
func modelURL(id int64) string {
	return fmt.Sprintf("/models/%d", id)
}

// modelsPageURL builds the list-page URL for page (1-based) under sort.
// Sort links reset to page 1 — the page of a different sort is not
// preserved (documented on the page).
func modelsPageURL(page int, sort string) string {
	return fmt.Sprintf("/models/?page=%d&sort=%s", page, sort)
}

// humanSize formats a byte count for display (issue 007): whole bytes
// below 1 KiB ("512 B"), otherwise binary units with one decimal
// ("1.5 KiB", "3.2 MiB"). Negative or oversized values degrade to plain
// formatting rather than panicking.
func humanSize(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(n)
	i := 0
	for value >= 1024 && i < len(units)-1 {
		value /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatInt(n, 10) + " " + units[0]
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}
