//go:build integration

// This file holds the profile edit route's integration tests (issue
// 014): the manual correction path ADR 0005 documents for extraction's
// best-effort coverage. A plain form post — the no-JS fallback — saves
// the file's profile as 'manual' and PRG-redirects back to the detail
// page; the htmx path swaps the profile line in place. Validation
// problems come back as a message, never a 500; a file that is not
// G-code, or that does not belong to the model in the URL, is refused.
// The fixture helpers mirror models_integration_test.go in this
// package. Run them with `make test-integration`; when no server is
// reachable they skip with a clear message (docs/GUIDELINES.md,
// "Testing").
package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

// profileHandler returns a handler wired against a fresh scratch database
// and blob store, like archiveHandler in models_integration_test.go. The
// detail page's open-requests section (issue 016) needs the queue service,
// so Deps carries it — the handler is strict about its dependencies rather
// than nil-guarding.
func profileHandler(t *testing.T) (http.Handler, *db.TestDB) {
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

// postFormHX performs an htmx form POST — the HX-Request header htmx
// sets on every request — and returns the recorder, failing on
// transport errors. (The plain-post twin is postForm in
// tags_integration_test.go.)
func postFormHX(t *testing.T, h http.Handler, target string, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestProfileEditRoute covers the edit route end to end (issue 014):
// the detail page renders the form for every G-code file (pre-filled
// from the stored profile, empty where the column is NULL), a plain
// post saves and redirects (the no-JS fallback), an htmx post swaps the
// profile line in place, validation problems come back as messages on
// both paths, and the refusal paths — non-G-code file, foreign file,
// bad ids — never write and never 500.
func TestProfileEditRoute(t *testing.T) {
	ctx := t.Context()
	h, d := profileHandler(t)

	id := seedModel(ctx, t, d, "bracket", 1)

	// Look up the seeded gcode file: bracket-v1.gcode.
	var fileID int64
	err := d.Pool.QueryRow(ctx,
		`SELECT f.id FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = $1`, id).
		Scan(&fileID)
	if err != nil {
		t.Fatalf("look up seeded file: %v", err)
	}
	target := fmt.Sprintf("/models/%d/files/%d/profile", id, fileID)
	lineID := "gcode-profile-" + strconv.FormatInt(fileID, 10)

	t.Run("detail page renders the edit form", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", id))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		// The plain fallback: method+action on the route.
		if !strings.Contains(body, fmt.Sprintf(`action="%s"`, target)) {
			t.Errorf("form lacks its action URL: %s", body)
		}
		if !strings.Contains(body, `method="post"`) {
			t.Errorf("form lacks method=post: %s", body)
		}
		// The HTMX attributes that swap the profile line in place.
		if !strings.Contains(body, `hx-target="#`+lineID+`"`) {
			t.Errorf("form's hx-target does not match the profile line id %q: %s", lineID, body)
		}
		if !strings.Contains(body, `hx-swap="outerHTML"`) {
			t.Errorf("form lacks hx-swap: %s", body)
		}
		// Every profile field has an input.
		for _, name := range []string{"slicer", "printer", "filament", "est_print_time"} {
			if !strings.Contains(body, fmt.Sprintf(`name="%s"`, name)) {
				t.Errorf("form lacks the %q field: %s", name, body)
			}
		}
		// No profile stored yet: the pre-fill is empty (the "fill in
		// by hand" case).
		if strings.Contains(body, `value="MK4S"`) {
			t.Errorf("pre-fill should be empty without a stored profile")
		}
	})

	t.Run("plain post saves manual and redirects", func(t *testing.T) {
		rec := postForm(t, h, target, url.Values{
			"printer":        {"MK4S"},
			"filament":       {"PLA"},
			"est_print_time": {"2h15m"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.HasPrefix(loc, fmt.Sprintf("/models/%d?", id)) || !strings.Contains(loc, "msg=") {
			t.Errorf("redirect = %q, want the detail page with ?msg=", loc)
		}
		// The issue's acceptance criterion: the edit flips the source
		// to manual and persists the values; fields the form left
		// empty stay NULL.
		p, err := db.GetGcodeProfile(ctx, d.Pool, fileID)
		if err != nil {
			t.Fatalf("GetGcodeProfile after the save: %v", err)
		}
		if p.Source != "manual" {
			t.Errorf("source = %q, want manual", p.Source)
		}
		if p.Printer == nil || *p.Printer != "MK4S" || p.Filament == nil || *p.Filament != "PLA" ||
			p.EstPrintTime == nil || *p.EstPrintTime != 2*time.Hour+15*time.Minute {
			t.Errorf("saved fields = %+v, want MK4S / PLA / 2h15m", p)
		}
		if p.Slicer != nil || p.LayerCount != nil {
			t.Errorf("fields the form left empty should be NULL: %+v", p)
		}
	})

	t.Run("detail page shows the correction", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", id))
		body := rec.Body.String()
		if !strings.Contains(body, "Printer: MK4S") || !strings.Contains(body, "Material: PLA") {
			t.Errorf("corrected profile missing from the detail page: %s", body)
		}
		if !strings.Contains(body, "Source: manual") {
			t.Errorf("the line should show the manual provenance: %s", body)
		}
		// The pre-fill now carries the stored values (the parser
		// accepts them back unchanged).
		if !strings.Contains(body, `value="MK4S"`) {
			t.Errorf("form pre-fill lacks the stored printer: %s", body)
		}
	})

	t.Run("htmx post swaps the profile line", func(t *testing.T) {
		rec := postFormHX(t, h, target, url.Values{
			"printer":  {"MK3S"},
			"filament": {"PETG"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		// Exactly the swapped element — the profile line with the
		// stored values, not a full page.
		if !strings.Contains(body, `class="gcode-profile"`) || !strings.Contains(body, fmt.Sprintf(`id="%s"`, lineID)) {
			t.Errorf("response lacks the profile line element: %s", body)
		}
		if !strings.Contains(body, "Printer: MK3S") || !strings.Contains(body, "Material: PETG") ||
			!strings.Contains(body, "Source: manual") {
			t.Errorf("swapped line lacks the stored values: %s", body)
		}
		if strings.Contains(body, "<html") {
			t.Errorf("htmx response must be the fragment alone: %s", body)
		}
	})

	t.Run("htmx validation error swaps a message", func(t *testing.T) {
		rec := postFormHX(t, h, target, url.Values{"layer_count": {"abc"}})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `<p class="message">`) || !strings.Contains(body, "layer_count") {
			t.Errorf("error response lacks the message paragraph: %s", body)
		}
		// Nothing was written: the stored profile is the one from the
		// previous subtest.
		p, err := db.GetGcodeProfile(ctx, d.Pool, fileID)
		if err != nil {
			t.Fatalf("GetGcodeProfile: %v", err)
		}
		if p.Printer == nil || *p.Printer != "MK3S" {
			t.Errorf("a rejected submit must not write: %+v", p)
		}
	})

	t.Run("plain validation error redirects with message", func(t *testing.T) {
		rec := postForm(t, h, target, url.Values{"est_print_time": {"soon"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "msg=") || !strings.Contains(loc, "est_print_time") {
			t.Errorf("redirect = %q, want the message naming the field", loc)
		}
	})

	t.Run("non-gcode file is refused", func(t *testing.T) {
		vid := d.SeedVersion(ctx, t, id, 2, "")
		fid, _ := d.SeedFile(ctx, t, vid, "bracket.stl", "stl", "solid x")
		rec := postForm(t, h, fmt.Sprintf("/models/%d/files/%d/profile", id, fid), url.Values{"printer": {"MK4S"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "not+G-code") {
			t.Errorf("redirect = %q, want the not-G-code message (query-escaped)", loc)
		}
		// No profile row landed on the STL.
		var n int
		if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM gcode_profile WHERE file_id = $1`, fid).Scan(&n); err != nil {
			t.Fatalf("count profiles: %v", err)
		}
		if n != 0 {
			t.Errorf("a refused submit must not write: gcode_profile rows = %d", n)
		}
	})

	t.Run("file of another model is 404", func(t *testing.T) {
		other := seedModel(ctx, t, d, "gear", 1)
		var otherFile int64
		err := d.Pool.QueryRow(ctx,
			`SELECT f.id FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = $1`, other).
			Scan(&otherFile)
		if err != nil {
			t.Fatalf("look up other model's file: %v", err)
		}
		// The route encodes the model↔file relationship: gear's file
		// under bracket's id is a 404, not a cross-model write.
		rec := postForm(t, h, fmt.Sprintf("/models/%d/files/%d/profile", id, otherFile), url.Values{"printer": {"MK4S"}})
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
		var n int
		if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM gcode_profile WHERE file_id = $1`, otherFile).Scan(&n); err != nil {
			t.Fatalf("count profiles: %v", err)
		}
		if n != 0 {
			t.Errorf("a foreign file must not be written: gcode_profile rows = %d", n)
		}
	})

	t.Run("404 paths", func(t *testing.T) {
		tests := []struct {
			name   string
			target string
		}{
			{"missing model", fmt.Sprintf("/models/999999/files/%d/profile", fileID)},
			{"missing file", fmt.Sprintf("/models/%d/files/999999/profile", id)},
			{"non-numeric file id", fmt.Sprintf("/models/%d/files/abc/profile", id)},
			{"zero file id", fmt.Sprintf("/models/%d/files/0/profile", id)},
			{"non-numeric model id", fmt.Sprintf("/models/abc/files/%d/profile", fileID)},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := postForm(t, h, tt.target, url.Values{"printer": {"MK4S"}})
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 404", tt.name, rec.Code)
				}
			})
		}
	})
}

// TestProfileEditExtractedThenManual is the issue 014 acceptance
// criterion through the UI: extraction stores an 'extracted' profile
// (what a re-import runs), the owner corrects it through the edit form,
// and the correction wins — source 'manual', the corrected values, and
// a re-extraction of the same file leaves it untouched. The db-level
// twin is TestManualProfileSurvivesReExtract in internal/db; this one
// exercises the route.
func TestProfileEditExtractedThenManual(t *testing.T) {
	ctx := t.Context()
	h, d := profileHandler(t)

	id := seedModel(ctx, t, d, "bracket", 1)
	var fileID int64
	err := d.Pool.QueryRow(ctx,
		`SELECT f.id FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = $1`, id).
		Scan(&fileID)
	if err != nil {
		t.Fatalf("look up seeded file: %v", err)
	}

	// The file's first import extracted this profile.
	if err := db.UpsertExtractedProfile(ctx, d.Pool, fileID, gcode.Profile{
		Slicer: "Cura", Filament: "ABS", Printer: "Ender",
	}); err != nil {
		t.Fatalf("UpsertExtractedProfile: %v", err)
	}

	// The owner corrects it by hand — the edit form's plain post.
	rec := postForm(t, h, fmt.Sprintf("/models/%d/files/%d/profile", id, fileID), url.Values{
		"slicer":   {"PrusaSlicer"},
		"printer":  {"MK4S"},
		"filament": {"PLA"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	p, err := db.GetGcodeProfile(ctx, d.Pool, fileID)
	if err != nil {
		t.Fatalf("GetGcodeProfile: %v", err)
	}
	if p.Source != "manual" {
		t.Errorf("source = %q, want manual", p.Source)
	}
	if p.Slicer == nil || *p.Slicer != "PrusaSlicer" ||
		p.Printer == nil || *p.Printer != "MK4S" ||
		p.Filament == nil || *p.Filament != "PLA" {
		t.Errorf("correction lost: %+v", p)
	}

	// A re-import of the same file re-extracts — the manual row must
	// survive untouched (extraction keeps its ON CONFLICT guard).
	if err := db.UpsertExtractedProfile(ctx, d.Pool, fileID, gcode.Profile{
		Slicer: "Cura", Filament: "ABS", Printer: "Ender", LayerCount: 999,
	}); err != nil {
		t.Fatalf("UpsertExtractedProfile over manual: %v", err)
	}
	p, err = db.GetGcodeProfile(ctx, d.Pool, fileID)
	if err != nil {
		t.Fatalf("GetGcodeProfile after re-extract: %v", err)
	}
	if p.Source != "manual" || p.Slicer == nil || *p.Slicer != "PrusaSlicer" || p.LayerCount != nil {
		t.Errorf("re-extraction overwrote the manual correction: %+v", p)
	}
}
