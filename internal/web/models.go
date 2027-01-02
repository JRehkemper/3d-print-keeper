package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/source"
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
// paginated, sortable, and filterable by tag (issue 009). See
// parseModelsQuery for the parameter rules; a query failure is logged and
// answered with the 500 page.
func handleModelsList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, size, sort := parseModelsQuery(r)
		tag := tagFilterFromQuery(r.URL.Query().Get("tag"))

		models, total, err := db.ListModels(r.Context(), deps.Pool, page, size, sort, tag)
		if err != nil {
			slog.Error("web: list models", "page", page, "size", size, "sort", sort, "tag", tag, "error", err)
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
		renderPage(w, r, 0, "Models", ModelsList(models, page, pages, sort, tag))
	}
}

// tagFilterFromQuery normalizes the ?tag= parameter (issue 009): trimmed
// and lowercased to match the stored (normalized) tag names; an empty
// result means no filter.
func tagFilterFromQuery(q string) string {
	return strings.ToLower(strings.TrimSpace(q))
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
// 007) plus the "download with client" link beside them (issue 41: the
// request's Host header builds the absolute URL the localhost client
// resolves), the interactive 3D preview's target — the newest version
// with an STL and a rendered preview (issue 69), nil when none exists —
// the G-code files' extracted profiles (issue 013), the model's image
// files grouped into their own section (issue 70), the model's
// tags and the add-tag form (issue 009), the model's open print
// requests (issue 016), and any ?msg= carried by a redirect — the
// upload forms (issue 008) and the tag forms land here after a write.
// A non-numeric or missing id, or a model that does not exist, gets the
// 404 page — never a 500 and never a panic.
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
			// reuse. The same goes for the G-code profiles (issue 013):
			// one lookup per G-code file, no join machinery.
			versions, err := db.ListVersions(r.Context(), deps.Pool, id)
			if err != nil {
				slog.Error("web: list versions", "id", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
				return
			}

			// Images across versions (issue 70): photos and reference
			// shots are regular files attached to versions like any
			// other — the detail page groups them into one section
			// (newest version first, the timeline's order) while the
			// timeline still lists them per version.
			var images []db.File
			timeline := make([]versionTimeline, 0, len(versions))
			for _, v := range versions {
				files, err := db.ListFiles(r.Context(), deps.Pool, v.ID)
				if err != nil {
					slog.Error("web: list files", "version", v.ID, "error", err)
					renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
					return
				}
				views := make([]fileView, 0, len(files))
				for _, f := range files {
					if f.Format == "image" {
						images = append(images, f)
					}
					view := fileView{File: f}
					if f.Format == "gcode" {
						// A missing profile is the normal "nothing was
						// extracted" state, not an error; a failing
						// query is, like every other query failure
						// here, the 500 page.
						p, err := db.GetGcodeProfile(r.Context(), deps.Pool, f.ID)
						switch {
						case errors.Is(err, pgx.ErrNoRows):
						case err != nil:
							slog.Error("web: get gcode profile", "file", f.ID, "error", err)
							renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
							return
						default:
							view.profile = p
						}
					}
					views = append(views, view)
				}
				timeline = append(timeline, versionTimeline{version: v, files: views})
			}

			// The detail page's tag section (issue 009): the model's
			// tags (with their remove forms) and every existing tag
			// (the add form's choices).
			tags, err := db.ListModelTags(r.Context(), deps.Pool, id)
			if err != nil {
				slog.Error("web: list model tags", "id", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
				return
			}
			availableTags, err := db.ListTags(r.Context(), deps.Pool)
			if err != nil {
				slog.Error("web: list tags", "error", err)
				renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
				return
			}

			// The detail page's print-request section (issue 016):
			// the model's open requests — requested and scheduled —
			// through the queue service's display read. A failing
			// query is, like every other query failure here, the 500
			// page.
			requests, err := deps.Queue.ListOpenForModel(r.Context(), id)
			if err != nil {
				slog.Error("web: list open print requests", "model", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
				return
			}

			renderPage(w, r, 0, m.Name, ModelDetail(m, timeline, pickViewerTarget(timeline), images, tags, availableTags, r.Host, requests, r.URL.Query().Get("msg")))
		}
	}
}

// handleSourceSave serves POST /models/{id}/source: the model detail
// page's source form (issue 017). An empty source_url clears the
// reference — URL, site, and note all go NULL (the note belongs to the
// source); a non-empty URL is validated (http/https, with a host) and
// its host classified by the source package before it is stored. Either
// way the request redirects back to the detail page (PRG) with a
// message; a URL the source package rejects comes back as that message.
func handleSourceSave(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseModelID(deps, w, r)
		if !ok {
			return
		}
		sourceURL := strings.TrimSpace(r.PostFormValue("source_url"))
		sourceNote := strings.TrimSpace(r.PostFormValue("source_note"))

		var urlArg, siteArg, noteArg *string
		if sourceURL != "" {
			site, err := source.Parse(sourceURL)
			if err != nil {
				redirectWithMessage(w, r, modelURL(id), err.Error())
				return
			}
			urlArg, siteArg = &sourceURL, &site
		}
		if sourceNote != "" {
			noteArg = &sourceNote
		}

		err := db.UpdateModelSource(r.Context(), deps.Pool, id, urlArg, siteArg, noteArg)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			redirectWithMessage(w, r, modelURL(id), "That model does not exist.")
		case err != nil:
			slog.Error("web: save model source", "model", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		case sourceURL == "":
			redirectWithMessage(w, r, modelURL(id), "Source cleared.")
		default:
			redirectWithMessage(w, r, modelURL(id), "Source saved.")
		}
	}
}

// versionTimeline pairs a version with its files for the detail page.
type versionTimeline struct {
	version db.ModelVersion
	files   []fileView
}

// fileView pairs a file with its G-code profile (issue 013) for the
// detail page. profile is nil for every non-G-code file and for G-code
// files whose extraction stored nothing — the template renders the
// difference plainly. Embedding db.File keeps the promoted fields
// (ID, Format, Size, …) readable in the template.
type fileView struct {
	db.File
	profile *db.GcodeProfile
}

// modelURL builds the detail-page URL of model id.
func modelURL(id int64) string {
	return fmt.Sprintf("/models/%d", id)
}

// modelSourceURL builds the source-form action URL of model id (issue
// 017's detail-page form posts here to save or clear the reference).
func modelSourceURL(id int64) string {
	return fmt.Sprintf("/models/%d/source", id)
}

// displaySite capitalizes a source site for display ("thingiverse" ⇒
// "Thingiverse") — the badge reads like a name while the storage stays
// lowercase, like the tag names.
func displaySite(site string) string {
	if site == "" {
		return ""
	}
	return strings.ToUpper(site[:1]) + site[1:]
}

// modelsPageURL builds the list-page URL for page (1-based) under sort,
// carrying the active tag filter (issue 009). Sort links reset to page 1
// — the page of a different sort is not preserved (documented on the
// page) — but the filter carries over with both.
func modelsPageURL(page int, sort, tag string) string {
	u := fmt.Sprintf("/models/?page=%d&sort=%s", page, sort)
	if tag != "" {
		u += "&tag=" + url.QueryEscape(tag)
	}
	return u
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

// countLabel formats "N noun" with the noun pluralized for display
// ("1 version", "3 versions", "0 files") — the list cards' meta lines
// read like phrases rather than bare counts under column headers.
func countLabel(n int, noun string) string {
	if n == 1 {
		return strconv.Itoa(n) + " " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// gcodeProfileText renders one file's G-code profile as a single labeled
// line for the detail page (issue 013): "Slicer: PrusaSlicer 2.8.1 ·
// Printer: MK4S · Material: PLA · …". Fields the slicer did not expose —
// NULL columns — render as "—", marking them clearly as unknown rather
// than leaving blanks. A nil profile says so plainly: extraction ran and
// stored nothing worth a row (or never ran). GcodeProfileLine in
// model.templ wraps this text in the element the edit form's HTMX swap
// targets (issue 014).
func gcodeProfileText(p *db.GcodeProfile) string {
	if p == nil {
		return "No G-code profile extracted from this file's header."
	}

	// The slicer's name and version are one fact split over two columns.
	slicer := "—"
	if p.Slicer != nil {
		slicer = *p.Slicer
		if p.SlicerVersion != nil {
			slicer += " " + *p.SlicerVersion
		}
	}

	return strings.Join([]string{
		"Slicer: " + slicer,
		"Printer: " + optStr(p.Printer),
		"Material: " + optStr(p.Filament),
		"Nozzle: " + optMM(p.NozzleDiameterMM),
		"Layer height: " + optMM(p.LayerHeightMM),
		"Est. time: " + optDuration(p.EstPrintTime),
		"Filament length: " + optLen(p.FilamentLengthMM),
		"Layers: " + optInt(p.LayerCount),
		"Source: " + p.Source,
	}, " · ")
}

// The opt* helpers render a profile's nullable columns for display:
// "—" for NULL (the slicer did not expose the field), the value with
// its unit otherwise.

func optStr(s *string) string {
	if s == nil {
		return "—"
	}
	return *s
}

func optMM(f *float64) string {
	if f == nil {
		return "—"
	}
	return strconv.FormatFloat(*f, 'g', -1, 64) + " mm"
}

func optDuration(d *time.Duration) string {
	if d == nil {
		return "—"
	}
	return d.String()
}

func optLen(n *int64) string {
	if n == nil {
		return "—"
	}
	return strconv.FormatInt(*n, 10) + " mm"
}

func optInt(n *int) string {
	if n == nil {
		return "—"
	}
	return strconv.Itoa(*n)
}
