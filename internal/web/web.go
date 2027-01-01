// Package web provides the application's HTTP surface: server-rendered
// pages (templ), static assets, and the versioned machine-facing API
// (health endpoint, file downloads).
//
// Conventions established here (issue 006): one file per page group, pages
// render through the Page base layout via renderPage, and routing uses
// net/http's Go 1.22 method+path patterns — no router framework (ADR 0006).
// Machine-facing endpoints mount under /api/v1/ (ADR 0009); pages and
// static assets stay unversioned.
package web

import (
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// staticFS holds the static assets embedded at compile time: the vendored
// htmx.min.js and app.css (issue 006), the app's own viewer.js, and the
// vendored Three.js ES modules under vendor/three (issue 69 — the pin and
// its provenance are recorded in vendor/three/VERSION).
//
//go:embed static
var staticFS embed.FS

// healthzBody is the fixed JSON payload returned by /api/v1/healthz.
const healthzBody = `{"status":"ok"}`

// Deps bundles the dependencies the HTTP handlers need (issue 007 onward):
// the database pool behind the archive routes, the blob store serving
// downloads, the ingest pipeline running the upload forms (issue 008),
// the print-request service behind the queue pages (issue 016), and
// the static assets. The chrome routes (index, healthz, 404) touch
// none of them, so chrome-only tests may leave Pool, Store, Ingest,
// Queue, and Search nil; the archive routes require Pool and Store, the
// upload routes additionally Ingest, the queue routes Queue, and the
// search route Search.
type Deps struct {
	Pool   *pgxpool.Pool    // PostgreSQL pool backing the archive routes
	Store  *storage.Store   // content-addressed blob store (file downloads)
	Ingest *ingest.Pipeline // upload pipeline, same as the CLI's (ADR 0002)
	Queue  *queue.Service   // print-request lifecycle (issue 015's service, issue 016's pages)
	Search search.Search    // model search (issue 011; the ADR 0004 seam)
	Static fs.FS            // filesystem served under /static/ (use StaticFS)
}

// Handler returns the application HTTP handler:
//
//   - GET /{$} renders the index page through the base layout;
//   - GET /api/v1/healthz reports liveness (kept from issue 001; the
//     versioned prefix is ADR 0009);
//   - GET /models and GET /models/ list the archive's models, paginated
//     (?page=&size=), sortable (?sort=name|updated), and filterable by
//     tag (?tag=, issue 009);
//   - GET /models/{id} renders a model's version timeline — newest first —
//     with each version's files and their download links (issue 007),
//     the G-code files' extracted profiles (issue 013), and the model's
//     tags with their management forms (issue 009);
//   - GET /models/new renders the new-model upload form and POST to it
//     creates the model from the uploaded files (issue 008);
//   - GET /models/{id}/versions/new renders the add-a-version upload form
//     and POST to it attaches the uploaded files to the model (issue 008);
//   - POST /models/{id}/source saves or clears a model's source reference
//     (issue 017 — the form lives on the detail page);
//   - POST /models/{id}/files/{fileID}/profile saves a G-code file's
//     profile as 'manual' (issue 014 — the detail page's per-file edit
//     form; HTMX swaps the profile line in place, the plain post is the
//     no-JS fallback);
//   - GET /tags and GET /tags/ list the tags with their usage counts and
//     a create form; POST /tags/new creates one (issue 009);
//   - POST /models/{id}/tags/assign and POST /models/{id}/tags/remove
//     manage a model's tags (issue 009);
//   - GET /api/v1/files/{id}/download streams a file's blob under its
//     original filename (issue 007);
//   - GET /queue and GET /queue/ list the print requests — open by
//     default, filterable by ?status= — with model, requester, status,
//     timestamps, notes, and the chosen G-code file (issue 016);
//   - GET /queue/new renders the create-a-request form (model, person,
//     notes dropdowns/text) and POST to it creates the request through
//     the queue service, redirecting back to the list (issue 016);
//   - POST /queue/{id}/status moves a request through the lifecycle
//     (Schedule / Mark printed / Cancel row buttons): plain posts take
//     the PRG redirect, htmx requests the swapped row or rejection
//     message (issue 016);
//   - POST /queue/{id}/choose records the request's chosen G-code file
//     (the row's dropdown; the service verifies it belongs to the
//     model) (issue 016);
//   - GET /api/v1/versions/{id}/preview streams a version's rendered
//     preview image — the STL mesh rendered to PNG at import (issue 68);
//     versions without a preview get the 404 page;
//   - GET /search and GET /search/ search the archive by name,
//     description, version notes, and tag names, ranked, with tag and
//     format facets (issue 011; the ADR 0004 seam);
//   - GET /people and GET /people/ list the people (name, email, notes,
//     created) with a create form (issue 010);
//   - GET /people/{id}/edit renders a person's edit form, POST to it to
//     save (issue 010);
//   - POST /people/new creates a person, POST /people/{id}/delete deletes
//     one (refusing when a print request references it) (issue 010);
//   - GET /static/… serves files from deps.Static, which must be rooted
//     at the static assets (use StaticFS for the embedded assets).
//
// Directory-traversal attempts under /static/ are rejected with 400.
// Unknown routes get the 404 page through the layout; panics are
// recovered, logged, and answered with the 500 page.
func Handler(deps Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", handleIndex)
	// Machine-facing endpoints live under /api/v1/ (ADR 0009); the page
	// and static routes below are the UI and stay unversioned.
	mux.HandleFunc("GET /api/v1/healthz", handleHealthz)
	// {$} matches "/models" and "/models/" exactly (the nav links point
	// at the trailing-slash form); "/models/{id}" is the detail route and
	// matches no other shape.
	mux.HandleFunc("GET /models/{$}", handleModelsList(deps))
	mux.HandleFunc("GET /models/{id}", handleModelDetail(deps))
	// The upload forms (issue 008): the static "/models/new" pattern wins
	// over "/models/{id}" for exactly that path; the version forms are the
	// more specific patterns under the detail route's shape.
	mux.HandleFunc("GET /models/new", handleModelNewForm(deps))
	mux.HandleFunc("POST /models/new", handleModelNewSubmit(deps))
	mux.HandleFunc("GET /models/{id}/versions/new", handleVersionUploadForm(deps))
	mux.HandleFunc("POST /models/{id}/versions/new", handleVersionUploadSubmit(deps))
	// The source reference form (issue 017): the detail page's Source
	// section posts here to save or clear the model's source link.
	mux.HandleFunc("POST /models/{id}/source", handleSourceSave(deps))
	// The G-code profile edit form (issue 014): the detail page's
	// per-file form posts here; the file must belong to the model in
	// the URL.
	mux.HandleFunc("POST /models/{id}/files/{fileID}/profile", handleProfileSave(deps))
	mux.HandleFunc("GET /api/v1/files/{id}/download", handleFileDownload(deps))
	// The queue page (issue 016): {$} matches "/queue" and "/queue/"
	// exactly, like the models, search, and people routes; the nav link
	// points at the trailing-slash form. The create form is the more
	// specific pattern below; the transition and choose-file routes land
	// as further specific patterns in the issue's follow-up commits.
	mux.HandleFunc("GET /queue/{$}", handleQueueList(deps))
	mux.HandleFunc("GET /queue/new", handleQueueNewForm(deps))
	mux.HandleFunc("POST /queue/new", handleQueueNewSubmit(deps))
	// The status transitions (issue 016): every row's buttons post here
	// with their target status in the status field; the plain form post
	// and htmx's partial request share the route.
	mux.HandleFunc("POST /queue/{id}/status", handleQueueStatusTransition(deps))
	// The choose-file form (issue 016): a row's G-code dropdown posts
	// here with the file id; queue.ChooseFile verifies it belongs to the
	// request's model.
	mux.HandleFunc("POST /queue/{id}/choose", handleQueueChooseFile(deps))
	// The version preview endpoint (issue 68): the detail page's
	// per-version images and the search page's thumbnails point here.
	mux.HandleFunc("GET /api/v1/versions/{id}/preview", handleVersionPreview(deps))
	// The search page (issue 011): {$} matches "/search" and "/search/"
	// exactly, like the models, queue, and people routes; the nav link
	// points at the trailing-slash form.
	mux.HandleFunc("GET /search/{$}", handleSearch(deps))
	// {$} matches "/people" and "/people/" exactly (the nav link points at
	// the trailing-slash form); the /people/{id}/… routes are the more
	// specific patterns and win for their shapes.
	mux.HandleFunc("GET /people/{$}", handlePeopleList(deps))
	mux.HandleFunc("POST /people/new", handlePersonCreate(deps))
	mux.HandleFunc("GET /people/{id}/edit", handlePersonEditForm(deps))
	mux.HandleFunc("POST /people/{id}/edit", handlePersonEditSubmit(deps))
	mux.HandleFunc("POST /people/{id}/delete", handlePersonDelete(deps))
	// The tag pages and actions (issue 009): the list with its create
	// form, and the model detail page's assign/remove forms.
	mux.HandleFunc("GET /tags/{$}", handleTagsList(deps))
	mux.HandleFunc("POST /tags/new", handleTagCreate(deps))
	mux.HandleFunc("POST /models/{id}/tags/assign", handleTagAssign(deps))
	mux.HandleFunc("POST /models/{id}/tags/remove", handleTagRemove(deps))
	mux.Handle("GET /static/", rejectTraversal(http.StripPrefix("/static/", http.FileServerFS(deps.Static))))
	// Catch-all: net/http's ServeMux has no NotFoundHandler, and a bare
	// "/" has the lowest pattern precedence, so every specific route
	// above still wins; only unmatched routes reach handleNotFound.
	mux.HandleFunc("/", handleNotFound)
	// Middleware, outermost first: logging wraps recovery, which wraps the
	// router — a panic is recovered and answered with the 500 page, and
	// the logging middleware still records the resulting status.
	return logRequests(recoverPanics(mux))
}

// handleIndex renders the home page through the base layout.
func handleIndex(w http.ResponseWriter, r *http.Request) {
	renderPage(w, r, 0, "3D Print Keeper", Index())
}

// handleNotFound answers unknown routes with the 404 page through the
// base layout. The requested path is echoed (escaped) so the user sees
// what was not found.
func handleNotFound(w http.ResponseWriter, r *http.Request) {
	renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
}

// renderPage renders body through the base layout (Page) and writes it to
// w. status, when > 0, is written before the body (the error pages); 0
// leaves net/http's default (200). A rendering failure is logged; by the
// time it surfaces the response may already be partially written, so
// there is nothing better to do.
func renderPage(w http.ResponseWriter, r *http.Request, status int, title string, body templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status > 0 {
		w.WriteHeader(status)
	}
	if err := Page(title, body).Render(r.Context(), w); err != nil {
		slog.Error("web: render page", "title", title, "error", err)
	}
}

// StaticFS returns the embedded static-asset filesystem rooted at static/.
// It panics if the embedded assets are missing, which cannot happen because
// static/ is embedded at compile time.
func StaticFS() fs.FS {
	fsys, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(fmt.Sprintf("web: embedded static assets are missing: %v", err))
	}
	return fsys
}

// handleHealthz reports that the server is alive.
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(healthzBody))
}

// rejectTraversal wraps h and answers 400 Bad Request to any request whose
// decoded path contains a ".." element — a directory-traversal attempt in
// any encoding (plain, %2f-, or %2e-encoded). Remaining paths are served by
// h unchanged.
func rejectTraversal(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasDotDotElement(r.URL.Path) {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// hasDotDotElement reports whether path contains a ".." path element.
// path must be the URL-decoded request path (r.URL.Path), so encoded
// traversal attempts are visible here.
func hasDotDotElement(path string) bool {
	for _, elem := range strings.Split(path, "/") {
		if elem == ".." {
			return true
		}
	}
	return false
}
