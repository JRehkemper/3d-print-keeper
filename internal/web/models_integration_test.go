//go:build integration

// This file holds the archive-route integration tests (issue 007): the
// model list, the detail timeline, and the download endpoint, against a
// real scratch database and blob store (db.NewTestDB). Run them with
// `make test-integration`; when no server is reachable they skip with a
// clear message (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/client"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

// archiveHandler returns a handler wired against a fresh scratch database
// and blob store. The test owns their lifecycle (db.NewTestDB registers
// the cleanups).
func archiveHandler(t *testing.T) (http.Handler, *db.TestDB) {
	t.Helper()
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	return web.Handler(web.Deps{
		Pool:   d.Pool,
		Store:  d.Store,
		Queue:  queue.New(d.Pool),
		Search: search.NewPostgres(d.Pool),
		Static: testStaticFS(),
	}), d
}

// seedModel adds model name; every version number in versions gets a
// version row labelled "version <n>" and one gcode file named
// <name>-v<n>.gcode. It returns the model id.
func seedModel(ctx context.Context, t *testing.T, d *db.TestDB, name string, versions ...int) int64 {
	t.Helper()
	id := d.SeedModel(ctx, t, name)
	for _, n := range versions {
		vid := d.SeedVersion(ctx, t, id, n, fmt.Sprintf("version %d", n))
		d.SeedFile(ctx, t, vid, name+"-v"+fmt.Sprint(n)+".gcode", "gcode", fmt.Sprintf("content of v%d", n))
	}
	return id
}

// get performs a request and returns the recorder, failing on transport
// errors.
func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// TestModelsListPage covers the list route end to end (issue 007):
// pagination, sorting, the empty archive, and the source badge.
func TestModelsListPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	t.Run("empty archive", func(t *testing.T) {
		rec := get(t, h, "/models/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No models yet") {
			t.Errorf("empty list body lacks the placeholder: %s", rec.Body.String())
		}
	})

	// Seed 25 models — more than the default page size of 20 — plus one
	// model with source metadata for the badge column (the seed helpers
	// only cover names; source columns land with issue 017).
	for i := 1; i <= 25; i++ {
		seedModel(ctx, t, d, fmt.Sprintf("model-%02d", i), 1)
	}
	if _, err := d.Pool.Exec(ctx,
		`INSERT INTO model (name, source_site, source_url) VALUES ('from-thingiverse', 'thingiverse', 'https://example.com/m')`); err != nil {
		t.Fatalf("seed source model: %v", err)
	}

	t.Run("first page default size", func(t *testing.T) {
		rec := get(t, h, "/models/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		// 26 models, name sort: from-thingiverse ('f') comes before
		// model-* ('m'), so page 1 holds it plus model-01..model-19.
		if !strings.Contains(body, "model-01") || !strings.Contains(body, "model-19") {
			t.Errorf("page 1 missing models: %s", body)
		}
		if strings.Contains(body, "model-20") {
			t.Errorf("page 1 must not contain model-20 (page size 20)")
		}
		if !strings.Contains(body, "Page 1 of 2") {
			t.Errorf("page 1 lacks the pagination line: %s", body)
		}
		// The badge capitalizes the stored site name (issue 017);
		// the model's own name stays lowercase.
		if !strings.Contains(body, "from-thingiverse") || !strings.Contains(body, "Thingiverse") {
			t.Errorf("source badge missing: %s", body)
		}
	})

	t.Run("second page", func(t *testing.T) {
		rec := get(t, h, "/models/?page=2")
		body := rec.Body.String()
		// Page 2 holds the last six: model-20..model-25.
		if !strings.Contains(body, "model-20") || !strings.Contains(body, "model-25") {
			t.Errorf("page 2 missing models: %s", body)
		}
		if strings.Contains(body, "model-01") {
			t.Errorf("page 2 must not contain model-01")
		}
		if !strings.Contains(body, "Page 2 of 2") {
			t.Errorf("page 2 lacks the pagination line: %s", body)
		}
	})

	t.Run("custom size", func(t *testing.T) {
		rec := get(t, h, "/models/?size=5&page=3")
		body := rec.Body.String()
		// Items 11-15 of the name-sorted list: from-thingiverse first,
		// so page 3 is model-10..model-14.
		if !strings.Contains(body, "model-10") || !strings.Contains(body, "model-14") {
			t.Errorf("size=5 page=3 missing models: %s", body)
		}
		if !strings.Contains(body, "Page 3 of 6") { // 26 models, 5 per page
			t.Errorf("wrong pagination line: %s", body)
		}
	})

	t.Run("sort updated", func(t *testing.T) {
		// The models were inserted in one tight loop: updated DESC with
		// the id tie-break puts the highest id (model-25, inserted
		// last among the numbered models) first.
		rec := get(t, h, "/models/?sort=updated&size=100")
		body := rec.Body.String()
		new := strings.Index(body, "model-25")
		old := strings.Index(body, "model-01")
		if new == -1 || old == -1 || new > old {
			t.Errorf("updated sort does not put the newest model first: %s", body)
		}
	})

	t.Run("invalid params fall back", func(t *testing.T) {
		rec := get(t, h, "/models/?page=abc&size=-1&sort=bogus")
		if rec.Code != http.StatusOK {
			t.Fatalf("malformed params must not fail the request: %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "model-01") {
			t.Errorf("fallback list missing models: %s", rec.Body.String())
		}
	})
}

// TestModelDetailPage covers the detail route end to end (issue 007):
// the version timeline newest-first, file rows with download links, the
// model's open print requests (issue 016), and the 404 paths.
func TestModelDetailPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	id := seedModel(ctx, t, d, "bracket", 1, 2, 3)

	t.Run("timeline newest first", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", id))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		i3 := strings.Index(body, "Version 3")
		i2 := strings.Index(body, "Version 2")
		i1 := strings.Index(body, "Version 1")
		if i3 == -1 || i2 == -1 || i1 == -1 {
			t.Fatalf("timeline missing versions: %s", body)
		}
		if !(i3 < i2 && i2 < i1) {
			t.Errorf("versions not newest-first (positions %d, %d, %d)", i3, i2, i1)
		}
		// Each version's file link is present.
		for _, v := range []int{1, 2, 3} {
			if !strings.Contains(body, fmt.Sprintf("bracket-v%d.gcode", v)) {
				t.Errorf("version %d file missing: %s", v, body)
			}
		}
		// The labels seeded by seedModel show up.
		if !strings.Contains(body, "version 2") {
			t.Errorf("version label missing: %s", body)
		}
	})

	t.Run("every file row offers the client download", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", id))
		body := rec.Body.String()
		// The plain download links are unchanged (issue 007): one per
		// file row.
		if n := strings.Count(body, `/api/v1/files/`); n < 3 {
			t.Errorf("download links = %d, want at least 3", n)
		}
		// The client link (issue 41): one per file row, absolute
		// (host from the request + the client's default port), the
		// file's download URL encoded into ?url=.
		for _, want := range []string{
			"Download with client",
			"lands in your client's directory",
			fmt.Sprintf(`http://example.com:%d/api/v1/files/`, client.DefaultPort),
			"?url=%2Fapi%2Fv1%2Ffiles%2F",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("page lacks %q: %s", want, body)
			}
		}
		// One client link per file row — the three seeded files.
		if n := strings.Count(body, "Download with client"); n != 3 {
			t.Errorf("client links = %d, want 3 (one per file row)", n)
		}
	})

	t.Run("model without versions", func(t *testing.T) {
		emptyID := d.SeedModel(ctx, t, "empty-model")
		rec := get(t, h, fmt.Sprintf("/models/%d", emptyID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No versions yet") {
			t.Errorf("empty timeline placeholder missing: %s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "No open print requests.") {
			t.Errorf("print-request placeholder missing: %s", rec.Body.String())
		}
	})

	t.Run("open print requests show, terminal ones stay out", func(t *testing.T) {
		svc := queue.New(d.Pool)
		adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
		if err != nil {
			t.Fatalf("InsertPerson: %v", err)
		}
		if _, err := svc.Create(ctx, id, adaID, "print this one"); err != nil {
			t.Fatalf("Create open: %v", err)
		}
		scheduled, err := svc.Create(ctx, id, adaID, "")
		if err != nil {
			t.Fatalf("Create scheduled: %v", err)
		}
		if _, err := svc.Transition(ctx, scheduled.ID, queue.StatusScheduled); err != nil {
			t.Fatalf("schedule: %v", err)
		}
		done, err := svc.Create(ctx, id, adaID, "")
		if err != nil {
			t.Fatalf("Create terminal: %v", err)
		}
		if _, err := svc.Transition(ctx, done.ID, queue.StatusScheduled); err != nil {
			t.Fatalf("schedule: %v", err)
		}
		if _, err := svc.Transition(ctx, done.ID, queue.StatusPrinted); err != nil {
			t.Fatalf("print: %v", err)
		}

		rec := get(t, h, fmt.Sprintf("/models/%d", id))
		body := rec.Body.String()
		for _, want := range []string{
			"Print requests",                               // the section header
			">Ada</a>",                                    // the requester, linked
			`<span class="badge">requested</span>`,        // the open request's status
			`<span class="badge">scheduled</span>`,        // the scheduled request's status
			"print this one",                              // the open request's notes
			`href="/queue/"`,                              // the pointer to the queue page
		} {
			if !strings.Contains(body, want) {
				t.Errorf("detail page lacks %q: %s", want, body)
			}
		}
		// The printed request is terminal: out of the section.
		if strings.Contains(body, "badge badge-printed") {
			t.Errorf("detail page shows a terminal request: %s", body)
		}
	})

	t.Run("404 paths", func(t *testing.T) {
		tests := []struct {
			name   string
			target string
		}{
			{"missing model", "/models/999999"},
			{"non-numeric id", "/models/abc"},
			{"zero id", "/models/0"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := get(t, h, tt.target)
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 404", tt.name, rec.Code)
				}
			})
		}
	})
}

// TestFileDownload covers the download route end to end (issue 007):
// exact bytes, download headers, content types, and the 404 paths.
func TestFileDownload(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	id := seedModel(ctx, t, d, "gear", 1)

	t.Run("bytes and headers", func(t *testing.T) {
		// Look up the file seeded by seedModel: gear-v1.gcode, content
		// "content of v1".
		var fileID int64
		err := d.Pool.QueryRow(ctx,
			`SELECT f.id FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = $1`, id).
			Scan(&fileID)
		if err != nil {
			t.Fatalf("look up seeded file: %v", err)
		}

		rec := get(t, h, fmt.Sprintf("/api/v1/files/%d/download", fileID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Body.String(); got != "content of v1" {
			t.Errorf("body = %q, want %q", got, "content of v1")
		}
		if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="gear-v1.gcode"` {
			t.Errorf("Content-Disposition = %q", cd)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("Content-Type = %q, want text/plain for gcode", ct)
		}
		if cl := rec.Header().Get("Content-Length"); cl != fmt.Sprint(len("content of v1")) {
			t.Errorf("Content-Length = %q", cl)
		}
	})

	t.Run("non-ascii filename", func(t *testing.T) {
		// A file whose name carries a non-ASCII rune: the header must
		// carry the ASCII fallback plus the RFC 5987 form.
		vid := d.SeedVersion(ctx, t, id, 20, "")
		fid, _ := d.SeedFile(ctx, t, vid, "brücke.gcode", "gcode", "x")
		rec := get(t, h, fmt.Sprintf("/api/v1/files/%d/download", fid))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		cd := rec.Header().Get("Content-Disposition")
		if !strings.Contains(cd, `filename="br_cke.gcode"`) {
			t.Errorf("ASCII fallback missing from %q", cd)
		}
		if !strings.Contains(cd, "filename*=UTF-8''br%C3%BCcke.gcode") {
			t.Errorf("RFC 5987 parameter missing from %q", cd)
		}
		// Body streams regardless of name.
		if body, err := io.ReadAll(rec.Body); err != nil || string(body) != "x" {
			t.Errorf("body = %q (err %v), want x", body, err)
		}
	})

	t.Run("404 paths", func(t *testing.T) {
		tests := []struct {
			name   string
			target string
		}{
			{"missing file", "/api/v1/files/999999/download"},
			{"non-numeric id", "/api/v1/files/abc/download"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := get(t, h, tt.target)
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 404", tt.name, rec.Code)
				}
			})
		}
	})

	t.Run("missing blob", func(t *testing.T) {
		// A file row whose blob is gone from the store (archive
		// inconsistency) is a 404, logged loudly — not a 500 and not a
		// panic. Insert the blob and file rows directly with a sha that
		// was never stored, so the store lookup fails.
		ghostSHA := strings.Repeat("a", 64)
		vid := d.SeedVersion(ctx, t, id, 30, "")
		if _, err := d.Pool.Exec(ctx, `INSERT INTO blob (sha256, size) VALUES ($1, 3)`, ghostSHA); err != nil {
			t.Fatalf("insert ghost blob: %v", err)
		}
		var fileID int64
		err := d.Pool.QueryRow(ctx,
			`INSERT INTO file (version_id, blob_sha256, original_name, format, size)
			 VALUES ($1, $2, 'ghost.gcode', 'gcode', 3) RETURNING id`, vid, ghostSHA).
			Scan(&fileID)
		if err != nil {
			t.Fatalf("insert ghost file: %v", err)
		}
		rec := get(t, h, fmt.Sprintf("/api/v1/files/%d/download", fileID))
		if rec.Code != http.StatusNotFound {
			t.Errorf("missing blob: status = %d, want 404", rec.Code)
		}
	})
}
