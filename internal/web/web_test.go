package web_test

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

// testStaticFS returns a small in-memory static asset filesystem for tests.
func testStaticFS() fstest.MapFS {
	return fstest.MapFS{
		"hello.txt":         &fstest.MapFile{Data: []byte("hello world")},
		"nested/dir.txt":    &fstest.MapFile{Data: []byte("nested content")},
		"secret.txt":        &fstest.MapFile{Data: []byte("top secret")},
		".hidden/thing.txt": &fstest.MapFile{Data: []byte("hidden")},
	}
}

// chromeHandler returns a handler wired only for the chrome routes (index,
// healthz, static, 404) and the routes that need no dependencies (the
// upload form pages and their validation errors). The archive routes
// (models, downloads, people) and the upload submissions need a database,
// blob store, and ingest pipeline; the integration tests provide those
// with real scratch databases (models_integration_test.go,
// people_integration_test.go, upload_integration_test.go), so these unit
// tests may leave Deps.Pool, Deps.Store, and Deps.Ingest nil — the routes
// they exercise never touch them (see web.Deps).
func chromeHandler() http.Handler {
	return web.Handler(web.Deps{Static: testStaticFS()})
}

// TestVendoredViewerAssetsServed covers the vendored viewer assets
// (issue 69): the embedded static FS carries Three.js — the importmap's
// entry, its core, the two addons — the pin record, and the viewer
// script, and the handler serves them all under /static/. The files
// travel exactly as published; the pin lives in vendor/three/VERSION.
func TestVendoredViewerAssetsServed(t *testing.T) {
	h := web.Handler(web.Deps{Static: web.StaticFS()})

	for _, path := range []string{
		"/static/vendor/three/three.module.js",
		"/static/vendor/three/three.core.js",
		"/static/vendor/three/addons/STLLoader.js",
		"/static/vendor/three/addons/OrbitControls.js",
		"/static/vendor/three/LICENSE",
		"/static/vendor/three/VERSION",
		"/static/viewer.js",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, rec.Code)
		}
	}

	// The pin record names the pinned version.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/vendor/three/VERSION", nil))
	if !strings.Contains(rec.Body.String(), "0.188.0") {
		t.Errorf("VERSION body lacks the pin %q: %s", "0.188.0", rec.Body.String())
	}
}

// TestIndexRendersLayout checks the acceptance criteria for GET /: it
// renders the base layout (nav + footer) as valid HTML, 200, and references
// the vendored assets. The markup is plain server-rendered HTML — the page
// works without JS (GUIDELINES: Frontend conventions).
func TestIndexRendersLayout(t *testing.T) {
	h := chromeHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", got)
	}

	body := rec.Body.String()
	wants := []string{
		"<!doctype html>", // templ lowercases the doctype
		"<title>3D Print Keeper</title>",
		`href="/static/app.css"`,
		`src="/static/htmx.min.js"`,
		// nav: every section link from the layout
		`href="/models/"`,
		`href="/search/"`,
		`href="/queue/"`,
		`href="/tags/"`,
		// footer
		"<footer>",
		"3D Print Keeper — a self-hosted archive of 3D-printing files.",
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("GET / body missing %q", want)
		}
	}
}

// TestNotFoundPage checks that unknown routes get the 404 page through the
// base layout (nav + footer), not net/http's plain-text default. Search
// (issue 011), Queue (issue 016), and Tags (issue 009) are real pages
// now and carry their own route tests.
func TestNotFoundPage(t *testing.T) {
	h := chromeHandler()

	tests := []struct {
		name string
		path string
	}{
		{"unknown route", "/nope"},
		{"hostile path", "/probe%3Cscript%3E"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want %d", tt.path, rec.Code, http.StatusNotFound)
			}
			body := rec.Body.String()
			for _, want := range []string{
				"Page not found",      // the 404 page body
				`<a href="/models/">`, // rendered through the layout: nav
				"<footer>",            // … and footer
			} {
				if !strings.Contains(body, want) {
					t.Errorf("GET %s body missing %q", tt.path, want)
				}
			}
			if strings.Contains(body, "404 page not found") {
				t.Errorf("GET %s served net/http's default 404, want the custom page", tt.path)
			}
		})
	}

	// The hostile path is echoed escaped, never as raw markup.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/probe%3Cscript%3E", nil))
	body := rec.Body.String()
	if strings.Contains(body, "/probe<script>") {
		t.Errorf("request path leaked as raw markup: %s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("request path was not HTML-escaped: %s", body)
	}
}

func TestHealthz(t *testing.T) {
	h := chromeHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/healthz status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got := rec.Body.String(); got != `{"status":"ok"}` {
		t.Errorf("body = %q, want %q", got, `{"status":"ok"}`)
	}

	// The unversioned path is gone (ADR 0009, clean break): it serves
	// the 404 page like any other unknown route.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /healthz status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if !strings.Contains(rec.Body.String(), "Page not found") {
		t.Errorf("GET /healthz body missing the 404 page marker")
	}
}

func TestStaticServing(t *testing.T) {
	h := chromeHandler()

	tests := []struct {
		path string
		want string
	}{
		{"/static/hello.txt", "hello world"},
		{"/static/nested/dir.txt", "nested content"},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d", tt.path, rec.Code, http.StatusOK)
			}
			body, err := io.ReadAll(rec.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if string(body) != tt.want {
				t.Errorf("GET %s body = %q, want %q", tt.path, body, tt.want)
			}
		})
	}
}

func TestStaticMissing(t *testing.T) {
	h := chromeHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/nope.txt", nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /static/nope.txt status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// TestStaticPathTraversal ensures path-traversal attempts against the static
// handler are rejected and never leak file contents.
func TestStaticPathTraversal(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"dot-dot", "/static/../secret.txt"},
		{"encoded slash dot-dot", "/static/..%2fsecret.txt"},
		{"dot-dot repeated", "/static/../../secret.txt"},
		{"encoded dot-dot", "/static/%2e%2e/secret.txt"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := chromeHandler()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			// ServeMux may clean the path and redirect; follow at most one
			// hop and require the final response to be an error status.
			final := rec.Result()
			if final.StatusCode == http.StatusMovedPermanently || final.StatusCode == http.StatusFound {
				loc := final.Header.Get("Location")
				if loc == "" {
					t.Fatalf("redirect without Location for %s", tt.path)
				}
				rec2 := httptest.NewRecorder()
				h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, loc, nil))
				final = rec2.Result()
			}
			if final.StatusCode == http.StatusOK {
				t.Errorf("GET %s returned 200, traversal must be rejected", tt.path)
			}
			if strings.Contains(rec.Body.String(), "top secret") {
				t.Errorf("GET %s leaked file contents", tt.path)
			}
		})
	}
}

// TestStaticFSSmoke checks the embedded production filesystem is usable:
// the vendored assets (issue 006) are present and non-empty.
func TestStaticFSSmoke(t *testing.T) {
	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("StaticFS() returned nil")
	}
	for _, name := range []string{"htmx.min.js", "app.css"} {
		info, err := fs.Stat(fsys, name)
		if err != nil {
			t.Errorf("embedded static asset %s missing: %v", name, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("embedded static asset %s is empty", name)
		}
	}
}
