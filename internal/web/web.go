// Package web provides the application's HTTP surface: server-rendered
// pages (templ), static assets, and the health endpoint.
//
// Conventions established here (issue 006): one file per page group, pages
// render through the Page base layout via renderPage, and routing uses
// net/http's Go 1.22 method+path patterns — no router framework (ADR 0006).
package web

import (
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/a-h/templ"
)

// staticFS holds the static assets embedded at compile time: the vendored
// htmx.min.js and app.css (issue 006).
//
//go:embed static
var staticFS embed.FS

// healthzBody is the fixed JSON payload returned by /healthz.
const healthzBody = `{"status":"ok"}`

// Handler returns the application HTTP handler:
//
//   - GET /{$} renders the index page through the base layout;
//   - GET /healthz reports liveness (kept from issue 001);
//   - GET /static/… serves files from fsys, which must be rooted at the
//     static assets (use StaticFS for the embedded assets).
//
// Directory-traversal attempts under /static/ are rejected with 400.
func Handler(fsys fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", handleIndex)
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.Handle("GET /static/", rejectTraversal(http.StripPrefix("/static/", http.FileServerFS(fsys))))
	return mux
}

// handleIndex renders the home page through the base layout.
func handleIndex(w http.ResponseWriter, r *http.Request) {
	renderPage(w, r, "3D Print Keeper", Index())
}

// renderPage renders body through the base layout (Page) and writes it to
// w. A rendering failure is logged; by the time it surfaces the response
// may already be partially written, so there is nothing better to do.
func renderPage(w http.ResponseWriter, r *http.Request, title string, body templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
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
