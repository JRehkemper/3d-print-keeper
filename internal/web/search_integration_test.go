//go:build integration

// This file holds the search page integration tests (issue 011;
// ADR 0004): result rendering, the tag/format facets, the friendly
// empty states, and injection inertness at the HTTP level — against a
// real scratch database and blob store (db.NewTestDB, the
// archiveHandler fixture of models_integration_test.go). Run them with
// `make test-integration`; when no server is reachable they skip with
// a clear message (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// TestSearchPage covers the page end to end: the empty query lists
// every model, a query narrows the list (name and description
// surfaces), the facets narrow and combine with the query, "nothing
// matched" is a friendly empty state and never an error, an injection
// attempt is inert at the HTTP level, and the form echoes the current
// q/tag/format back.
func TestSearchPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	// Benchy: one STL file, the name surface.
	benchyID := d.SeedModel(ctx, t, "Benchy")
	bv := d.SeedVersion(ctx, t, benchyID, 1, "")
	d.SeedFile(ctx, t, bv, "benchy.stl", "stl", "solid bytes")

	// Garage Shelf Bracket: one G-code file, the tag "shelf", and a
	// description whose term ("hinged") sits in no other surface.
	shelfID := d.SeedModel(ctx, t, "Garage Shelf Bracket")
	if _, err := d.Pool.Exec(ctx,
		`UPDATE model SET description = $1 WHERE id = $2`,
		"A hinged bracket for the garage shelf.", shelfID); err != nil {
		t.Fatalf("seed description: %v", err)
	}
	sv := d.SeedVersion(ctx, t, shelfID, 1, "")
	d.SeedFile(ctx, t, sv, "bracket.gcode", "gcode", "; gcode bytes")
	tagID, err := db.InsertTag(ctx, d.Pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}
	if err := db.AssignTag(ctx, d.Pool, shelfID, tagID); err != nil {
		t.Fatalf("AssignTag: %v", err)
	}

	t.Run("empty query lists every model", func(t *testing.T) {
		rec := get(t, h, "/search/")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Benchy") || !strings.Contains(body, "Garage Shelf Bracket") {
			t.Errorf("empty search lacks the seeded models: %s", body)
		}
		if !strings.Contains(body, `<form method="get" action="/search/">`) {
			t.Errorf("search page lacks the query form: %s", body)
		}
	})

	t.Run("query narrows to the name match", func(t *testing.T) {
		rec := get(t, h, "/search/?q=benchy")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, ">Benchy</a>") {
			t.Errorf("search for benchy lacks the model link: %s", body)
		}
		if strings.Contains(body, "Garage Shelf Bracket") {
			t.Errorf("search for benchy leaks an unrelated model: %s", body)
		}
	})

	t.Run("the description surface is searched", func(t *testing.T) {
		// "hinged" sits in the description only — no name, no tag, no
		// version label/notes carries it.
		rec := get(t, h, "/search/?q=hinged")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, ">Garage Shelf Bracket</a>") {
			t.Errorf("search for hinged lacks the description match: %s", body)
		}
		if strings.Contains(body, ">Benchy</a>") {
			t.Errorf("search for hinged leaks Benchy: %s", body)
		}
	})

	t.Run("facets narrow and combine with the query", func(t *testing.T) {
		tests := []struct {
			name     string
			path     string
			contains []string
			lacks    []string
		}{
			{
				name:     "format facet",
				path:     "/search/?format=gcode",
				contains: []string{">Garage Shelf Bracket</a>"},
				lacks:    []string{">Benchy</a>"},
			},
			{
				name:     "tag facet",
				path:     "/search/?tag=shelf",
				contains: []string{">Garage Shelf Bracket</a>"},
				lacks:    []string{">Benchy</a>"},
			},
			{
				name:     "query and format combine with AND",
				path:     "/search/?q=benchy&format=stl",
				contains: []string{">Benchy</a>"},
				lacks:    []string{">Garage Shelf Bracket</a>"},
			},
			{
				name: "query match without the facet is dropped",
				path: "/search/?q=benchy&tag=shelf",
				lacks: []string{
					">Benchy</a>", ">Garage Shelf Bracket</a>",
				},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := get(t, h, tt.path)
				if rec.Code != 200 {
					t.Fatalf("status = %d, want 200", rec.Code)
				}
				body := rec.Body.String()
				for _, want := range tt.contains {
					if !strings.Contains(body, want) {
						t.Errorf("%s lacks %q: %s", tt.path, want, body)
					}
				}
				for _, unwanted := range tt.lacks {
					if strings.Contains(body, unwanted) {
						t.Errorf("%s shows %q: %s", tt.path, unwanted, body)
					}
				}
			})
		}
	})

	t.Run("no results is a friendly empty state", func(t *testing.T) {
		rec := get(t, h, "/search/?q=zzznosuchterm")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200 (no results is not an error)", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Nothing matches") {
			t.Errorf("empty state missing: %s", body)
		}
		if strings.Contains(body, "Server error") {
			t.Errorf("empty state rendered the 500 page: %s", body)
		}
	})

	t.Run("injection is inert at the HTTP level", func(t *testing.T) {
		path := "/search/?q=" + url.QueryEscape("' OR 1=1; DROP TABLE model; --")
		rec := get(t, h, path)
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		// The archive still works afterwards: both models are listed.
		rec2 := get(t, h, "/models/")
		body := rec2.Body.String()
		if rec2.Code != 200 || !strings.Contains(body, "Benchy") || !strings.Contains(body, "Garage Shelf Bracket") {
			t.Errorf("model list after the injection attempt is damaged (status %d): %s", rec2.Code, body)
		}
	})

	t.Run("the form echoes the current query and facets", func(t *testing.T) {
		rec := get(t, h, "/search/?q=benchy&tag=shelf&format=gcode")
		body := rec.Body.String()
		for _, want := range []string{
			`value="benchy"`,
			`<option selected value="shelf">`,
			`<option selected value="gcode">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("form lacks %q: %s", want, body)
			}
		}
	})

	t.Run("the slashless form redirects to the nav's form", func(t *testing.T) {
		// The route is GET /search/{$} (the nav link points at the
		// trailing-slash form); ServeMux answers the slashless form
		// with a 307 (StatusTemporaryRedirect) to it, query string
		// intact — the same behavior the existing /models/ route has.
		rec := get(t, h, "/search?q=benchy")
		if rec.Code != http.StatusTemporaryRedirect {
			t.Fatalf("status = %d, want 307", rec.Code)
		}
		if got := rec.Result().Header.Get("Location"); got != "/search/?q=benchy" {
			t.Errorf("Location = %q, want %q", got, "/search/?q=benchy")
		}
	})
}
