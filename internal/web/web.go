// Package web provides the application's minimal HTTP surface: a health
// endpoint and static asset serving.
package web

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

// staticFS holds the static assets embedded at compile time. The all: prefix
// includes dotfiles (such as the .gitkeep placeholder) so the directory is
// always embeddable, even while empty.
//
//go:embed all:static
var staticFS embed.FS

// healthzBody is the fixed JSON payload returned by /healthz.
const healthzBody = `{"status":"ok"}`

// Handler returns the application HTTP handler: GET /healthz reports
// liveness, and paths under /static/ serve files from fsys, which must be
// rooted at the static assets (use StaticFS for the embedded assets).
// Directory-traversal attempts under /static/ are rejected with 400.
func Handler(fsys fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.Handle("/static/", rejectTraversal(http.StripPrefix("/static/", http.FileServerFS(fsys))))
	return mux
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
