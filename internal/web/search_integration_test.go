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
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// TestSearchPage covers the page end to end: the empty query lists
// every model, a query narrows the list (name and description
// surfaces), the facets narrow and combine with the query, "nothing
// matched" is a friendly empty state and never an error, an injection
// attempt is inert at the HTTP level, and the form echoes the current
// q/tag/format/person back.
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

	// Ada requests Benchy in the print queue — the person facet's
	// subject (issue 016).
	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}
	if _, err := queue.New(d.Pool).Create(ctx, benchyID, adaID, ""); err != nil {
		t.Fatalf("Create Ada's request: %v", err)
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
			{
				name:     "person facet",
				path:     "/search/?person=Ada",
				contains: []string{">Benchy</a>"},
				lacks:    []string{">Garage Shelf Bracket</a>"},
			},
			{
				name:  "query and person combine with AND",
				path:  "/search/?q=shelf&person=Ada",
				lacks: []string{">Benchy</a>", ">Garage Shelf Bracket</a>"},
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
		rec := get(t, h, "/search/?q=benchy&tag=shelf&format=gcode&person=Ada")
		body := rec.Body.String()
		for _, want := range []string{
			`value="benchy"`,
			`<option selected value="shelf">`,
			`<option selected value="gcode">`,
			`<option selected value="Ada">`,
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

// TestSearchProfileFacetsPage covers the search page's G-code profile
// facets end to end (issue 014): ?printer=, ?filament=, and ?time_max=
// narrow the results like the tag/format facets do, combine with the
// query and with each other, and echo back in the form. An unparsable
// time_max is ignored rather than rejected — the pages'
// normalize-don't-reject philosophy — and a facet-only search with no
// hits shows the "nothing matched" empty state, not the "no models yet"
// one.
func TestSearchProfileFacetsPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	// Fast Bracket: MK4S / PLA, 1h estimate.
	fastID := d.SeedModel(ctx, t, "Fast Bracket")
	fv := d.SeedVersion(ctx, t, fastID, 1, "")
	ff, _ := d.SeedFile(ctx, t, fv, "fast.gcode", "gcode", "; gcode bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, ff, gcode.Profile{
		Printer: "MK4S", Filament: "PLA", EstPrintTime: time.Hour,
	}); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	// Slow Bracket: MK3S / PETG, 5h estimate.
	slowID := d.SeedModel(ctx, t, "Slow Bracket")
	sv := d.SeedVersion(ctx, t, slowID, 1, "")
	sf, _ := d.SeedFile(ctx, t, sv, "slow.gcode", "gcode", "; gcode bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, sf, gcode.Profile{
		Printer: "MK3S", Filament: "PETG", EstPrintTime: 5 * time.Hour,
	}); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	// Plain Bracket: a G-code file with no profile — no facet matches.
	plainID := d.SeedModel(ctx, t, "Plain Bracket")
	pv := d.SeedVersion(ctx, t, plainID, 1, "")
	d.SeedFile(ctx, t, pv, "plain.gcode", "gcode", "; gcode bytes")

	all := []string{">Fast Bracket</a>", ">Slow Bracket</a>", ">Plain Bracket</a>"}

	t.Run("the profile facets narrow and combine", func(t *testing.T) {
		tests := []struct {
			name     string
			path     string
			contains []string
			lacks    []string
		}{
			{
				name:     "printer facet alone",
				path:     "/search/?printer=MK4S",
				contains: []string{">Fast Bracket</a>"},
				lacks:    []string{">Slow Bracket</a>", ">Plain Bracket</a>"},
			},
			{
				name:     "printer facet is case-insensitive",
				path:     "/search/?printer=mk4s",
				contains: []string{">Fast Bracket</a>"},
				lacks:    []string{">Slow Bracket</a>"},
			},
			{
				name:     "filament facet alone",
				path:     "/search/?filament=PETG",
				contains: []string{">Slow Bracket</a>"},
				lacks:    []string{">Fast Bracket</a>"},
			},
			{
				name:     "time max facet: 2h keeps the 1h file",
				path:     "/search/?time_max=2h",
				contains: []string{">Fast Bracket</a>"},
				lacks:    []string{">Slow Bracket</a>", ">Plain Bracket</a>"},
			},
			{
				name:     "time max facet: 6h keeps both timed files",
				path:     "/search/?time_max=6h",
				contains: []string{">Fast Bracket</a>", ">Slow Bracket</a>"},
				lacks:    []string{">Plain Bracket</a>"},
			},
			{
				name:     "printer and filament combine with AND",
				path:     "/search/?printer=MK4S&filament=PETG",
				contains: nil,
				lacks:    all,
			},
			{
				name:     "query and printer facet combine with AND",
				path:     "/search/?q=slow&printer=MK3S",
				contains: []string{">Slow Bracket</a>"},
				lacks:    []string{">Fast Bracket</a>", ">Plain Bracket</a>"},
			},
			{
				name:  "query match without the facet is dropped",
				path:  "/search/?q=fast&printer=MK3S",
				lacks: all,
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

	t.Run("an unparsable time max is ignored", func(t *testing.T) {
		rec := get(t, h, "/search/?time_max=soon")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range all {
			if !strings.Contains(body, want) {
				t.Errorf("time_max=soon must not narrow: %s", body)
			}
		}
	})

	t.Run("the form echoes the profile facets back", func(t *testing.T) {
		rec := get(t, h, "/search/?printer=MK4S&filament=PLA&time_max=soon")
		body := rec.Body.String()
		for _, want := range []string{
			`name="printer" value="MK4S"`,
			`name="filament" value="PLA"`,
			`name="time_max" value="soon"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("form lacks %q: %s", want, body)
			}
		}
	})

	t.Run("a facet-only search with no hits keeps the friendly empty state", func(t *testing.T) {
		rec := get(t, h, "/search/?printer=NOPE")
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Nothing matches") {
			t.Errorf("empty state missing: %s", body)
		}
		if strings.Contains(body, "No models yet") {
			t.Errorf("a facet search must not show the no-models placeholder: %s", body)
		}
	})
}
