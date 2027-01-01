//go:build integration

// This file holds the full-text search integration tests (issue 011;
// ADR 0004): the four match surfaces (name, description, version
// label/notes, tag name), the ranking order, the tag/format/person
// facets, the G-code profile facets (issue 014: printer, filament, max
// print time), the injection-inertness criterion, and the empty-query
// behaviour — against a real scratch database and blob store
// (db.NewTestDB). Run them with `make test-integration`; when no
// server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
package search_test

import (
	"context"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/search"
)

// seededArchive returns a search implementation over a fresh scratch
// database seeded with one model per match surface:
//
//	"Benchy"              — the name surface
//	"Garage Shelf Bracket" — description "For the garage shelf." (the
//	                        description surface)
//	"Wall Mount"          — version 1 labelled "benchy calibration"
//	                      (the version-label surface)
//	"Enclosure Box"       — version 1 with notes "printed with the
//	                      benchy profile" (the version-notes surface)
//	"Hinge Plate"         — tagged "benchy" (the tag surface)
func seededArchive(ctx context.Context, t *testing.T) *search.Postgres {
	t.Helper()
	d := db.NewTestDB(ctx, t, "")
	s := search.NewPostgres(d.Pool)

	d.SeedModel(ctx, t, "Benchy")

	shelf := d.SeedModel(ctx, t, "Garage Shelf Bracket")
	if _, err := d.Pool.Exec(ctx,
		`UPDATE model SET description = $1 WHERE id = $2`,
		"For the garage shelf.", shelf); err != nil {
		t.Fatalf("seed description: %v", err)
	}

	wall := d.SeedModel(ctx, t, "Wall Mount")
	d.SeedVersion(ctx, t, wall, 1, "benchy calibration")

	box := d.SeedModel(ctx, t, "Enclosure Box")
	// SeedVersion writes labels only; the notes surface goes in directly.
	if _, err := d.Pool.Exec(ctx,
		`INSERT INTO model_version (model_id, version_no, notes) VALUES ($1, 1, $2)`,
		box, "printed with the benchy profile"); err != nil {
		t.Fatalf("seed version notes: %v", err)
	}

	plate := d.SeedModel(ctx, t, "Hinge Plate")
	tagID, err := db.InsertTag(ctx, d.Pool, "benchy", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}
	if err := db.AssignTag(ctx, d.Pool, plate, tagID); err != nil {
		t.Fatalf("AssignTag: %v", err)
	}
	return s
}

// contains reports whether results carries the model named name.
func contains(results []search.Result, name string) bool {
	for _, r := range results {
		if r.Model.Name == name {
			return true
		}
	}
	return false
}

// indexOf returns the position of the model named name in results,
// or -1 when it is absent.
func indexOf(results []search.Result, name string) int {
	for i, r := range results {
		if r.Model.Name == name {
			return i
		}
	}
	return -1
}

// TestSearchMatchSurfaces covers the acceptance criterion "searching a
// term present in name/description/tag/version-notes returns the
// model": one model per surface, plus a description-only term.
func TestSearchMatchSurfaces(t *testing.T) {
	ctx := t.Context()
	s := seededArchive(ctx, t)

	// "benchy" sits in the name (Benchy), the version label (Wall
	// Mount), the version notes (Enclosure Box), and the tag name
	// (Hinge Plate) — all four must come back, and nothing else.
	results, err := s.Query(ctx, search.Options{Query: "benchy"})
	if err != nil {
		t.Fatalf("Query(benchy): %v", err)
	}
	for _, name := range []string{"Benchy", "Wall Mount", "Enclosure Box", "Hinge Plate"} {
		if !contains(results, name) {
			t.Errorf("Query(benchy) lacks %q", name)
		}
	}
	if len(results) != 4 {
		t.Errorf("Query(benchy) returned %d results, want 4", len(results))
	}

	// "shelf" sits in the description (and the name) of Garage Shelf
	// Bracket — the description surface must find it.
	results, err = s.Query(ctx, search.Options{Query: "shelf"})
	if err != nil {
		t.Fatalf("Query(shelf): %v", err)
	}
	if !contains(results, "Garage Shelf Bracket") || len(results) != 1 {
		t.Errorf("Query(shelf) = %d results, want exactly Garage Shelf Bracket", len(results))
	}
}

// TestSearchRanking covers "ranked sensibly (more matches rank higher)":
// the model carrying the term in both name and description outranks the
// one carrying it once, and every hit carries a positive rank.
func TestSearchRanking(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	s := search.NewPostgres(d.Pool)

	d.SeedModel(ctx, t, "Benchy")
	double := d.SeedModel(ctx, t, "Benchy Print")
	if _, err := d.Pool.Exec(ctx,
		`UPDATE model SET description = $1 WHERE id = $2`,
		"a printed benchy for the shelf, another benchy test", double); err != nil {
		t.Fatalf("seed description: %v", err)
	}

	results, err := s.Query(ctx, search.Options{Query: "benchy"})
	if err != nil {
		t.Fatalf("Query(benchy): %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("Query(benchy) = %d results, want 2", len(results))
	}
	if indexOf(results, "Benchy Print") > indexOf(results, "Benchy") {
		t.Errorf("two-match model ranks below the one-match model: %q before %q",
			results[indexOf(results, "Benchy")].Model.Name,
			results[indexOf(results, "Benchy Print")].Model.Name)
	}
	for _, r := range results {
		if r.Rank <= 0 {
			t.Errorf("hit %q has rank %v, want > 0", r.Model.Name, r.Rank)
		}
	}
}

// TestSearchFacets covers "?tag= and ?format= narrow results and combine
// with q": each facet alone, the facet's case-insensitivity, and the AND
// semantics (a model matching the query but not the facet is dropped).
func TestSearchFacets(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	s := search.NewPostgres(d.Pool)

	// m1: an STL file; m2: a G-code file and the tag "shelf".
	m1 := d.SeedModel(ctx, t, "Benchy")
	v1 := d.SeedVersion(ctx, t, m1, 1, "")
	d.SeedFile(ctx, t, v1, "benchy.stl", "stl", "solid bytes")

	m2 := d.SeedModel(ctx, t, "Garage Shelf Bracket")
	v2 := d.SeedVersion(ctx, t, m2, 1, "")
	d.SeedFile(ctx, t, v2, "bracket.gcode", "gcode", "; gcode bytes")
	tagID, err := db.InsertTag(ctx, d.Pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}
	if err := db.AssignTag(ctx, d.Pool, m2, tagID); err != nil {
		t.Fatalf("AssignTag: %v", err)
	}

	tests := []struct {
		name string
		opts search.Options
		want []string // model names expected, in order
	}{
		{
			name: "tag facet alone",
			opts: search.Options{Tag: "shelf"},
			want: []string{"Garage Shelf Bracket"},
		},
		{
			name: "tag facet is case-insensitive",
			opts: search.Options{Tag: "Shelf"},
			want: []string{"Garage Shelf Bracket"},
		},
		{
			name: "format facet alone",
			opts: search.Options{Format: "gcode"},
			want: []string{"Garage Shelf Bracket"},
		},
		{
			name: "format facet is case-insensitive",
			opts: search.Options{Format: "GCODE"},
			want: []string{"Garage Shelf Bracket"},
		},
		{
			name: "query and tag combine with AND",
			opts: search.Options{Query: "bracket", Tag: "shelf"},
			want: []string{"Garage Shelf Bracket"},
		},
		{
			name: "query match without the facet is dropped",
			opts: search.Options{Query: "benchy", Tag: "shelf"},
			want: nil,
		},
		{
			name: "query and format combine with AND",
			opts: search.Options{Query: "benchy", Format: "stl"},
			want: []string{"Benchy"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := s.Query(ctx, tt.opts)
			if err != nil {
				t.Fatalf("Query(%+v): %v", tt.opts, err)
			}
			if len(results) != len(tt.want) {
				t.Fatalf("Query(%+v) returned %d results, want %d", tt.opts, len(results), len(tt.want))
			}
			for i, name := range tt.want {
				if results[i].Model.Name != name {
					t.Errorf("result %d = %q, want %q", i, results[i].Model.Name, name)
				}
			}
		})
	}
}

// TestSearchGcodeProfileFacets covers issue 014's facets: Printer,
// Filament, and TimeMax narrow to models whose files carry a G-code
// profile matching the value — case-insensitively for the text facets,
// "no longer than" for the duration — and combine with q and the other
// facets. Two NULL-exclusion cases pin the acceptance criterion "NULL
// metadata fields are excluded from facet matches": a profile column
// that is NULL never matches an equality or range comparison, and a
// file without a profile row never matches any profile facet.
func TestSearchGcodeProfileFacets(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	s := search.NewPostgres(d.Pool)

	// m1: MK4S / PLA, 1h estimate.
	m1 := d.SeedModel(ctx, t, "Fast Bracket")
	v1 := d.SeedVersion(ctx, t, m1, 1, "")
	f1, _ := d.SeedFile(ctx, t, v1, "fast.gcode", "gcode", "; gcode bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, f1, gcode.Profile{
		Printer: "MK4S", Filament: "PLA", EstPrintTime: time.Hour,
	}); err != nil {
		t.Fatalf("seed profile m1: %v", err)
	}

	// m2: MK3S / PETG, 5h estimate, tag "shelf".
	m2 := d.SeedModel(ctx, t, "Slow Bracket")
	v2 := d.SeedVersion(ctx, t, m2, 1, "")
	f2, _ := d.SeedFile(ctx, t, v2, "slow.gcode", "gcode", "; gcode bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, f2, gcode.Profile{
		Printer: "MK3S", Filament: "PETG", EstPrintTime: 5 * time.Hour,
	}); err != nil {
		t.Fatalf("seed profile m2: %v", err)
	}
	tagID, err := db.InsertTag(ctx, d.Pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}
	if err := db.AssignTag(ctx, d.Pool, m2, tagID); err != nil {
		t.Fatalf("AssignTag: %v", err)
	}

	// m3: a G-code file whose profile carries no printer and no print
	// time (the slicer exposed neither) — the printer and time facets
	// must not match it, while the filament facet does.
	m3 := d.SeedModel(ctx, t, "Partial Bracket")
	v3 := d.SeedVersion(ctx, t, m3, 1, "")
	f3, _ := d.SeedFile(ctx, t, v3, "partial.gcode", "gcode", "; gcode bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, f3, gcode.Profile{
		Filament: "ABS",
	}); err != nil {
		t.Fatalf("seed profile m3: %v", err)
	}

	// m4: a G-code file with no profile row at all — extraction stored
	// nothing; no profile facet may match it.
	m4 := d.SeedModel(ctx, t, "Plain Bracket")
	v4 := d.SeedVersion(ctx, t, m4, 1, "")
	d.SeedFile(ctx, t, v4, "plain.gcode", "gcode", "; gcode bytes")

	tests := []struct {
		name string
		opts search.Options
		want []string // model names expected, in order
	}{
		{
			name: "printer facet alone",
			opts: search.Options{Printer: "MK4S"},
			want: []string{"Fast Bracket"},
		},
		{
			name: "printer facet is case-insensitive",
			opts: search.Options{Printer: "mk4s"},
			want: []string{"Fast Bracket"},
		},
		{
			name: "printer facet excludes NULL printer columns",
			opts: search.Options{Printer: "MK3S"},
			want: []string{"Slow Bracket"},
		},
		{
			name: "filament facet alone",
			opts: search.Options{Filament: "PLA"},
			want: []string{"Fast Bracket"},
		},
		{
			name: "filament facet matches the partial profile",
			opts: search.Options{Filament: "ABS"},
			want: []string{"Partial Bracket"},
		},
		{
			name: "time max facet: 2h keeps the 1h file only",
			opts: search.Options{TimeMax: 2 * time.Hour},
			want: []string{"Fast Bracket"},
		},
		{
			name: "time max facet: 6h keeps both timed files",
			opts: search.Options{TimeMax: 6 * time.Hour},
			want: []string{"Fast Bracket", "Slow Bracket"},
		},
		{
			name: "time max excludes NULL estimates and profile-less files",
			opts: search.Options{TimeMax: time.Hour},
			want: []string{"Fast Bracket"},
		},
		{
			name: "zero time max is no condition",
			opts: search.Options{TimeMax: 0},
			want: []string{"Fast Bracket", "Partial Bracket", "Plain Bracket", "Slow Bracket"},
		},
		{
			name: "negative time max is no condition",
			opts: search.Options{TimeMax: -time.Hour},
			want: []string{"Fast Bracket", "Partial Bracket", "Plain Bracket", "Slow Bracket"},
		},
		{
			name: "printer and time max combine with AND",
			opts: search.Options{Printer: "MK4S", TimeMax: 2 * time.Hour},
			want: []string{"Fast Bracket"},
		},
		{
			name: "query and printer facet combine with AND",
			opts: search.Options{Query: "slow", Printer: "MK3S"},
			want: []string{"Slow Bracket"},
		},
		{
			name: "query match without the facet is dropped",
			opts: search.Options{Query: "fast", Printer: "MK3S"},
			want: nil,
		},
		{
			name: "printer facet and tag combine",
			opts: search.Options{Printer: "MK3S", Tag: "shelf"},
			want: []string{"Slow Bracket"},
		},
		{
			name: "query match on a profile-less file with a facet is dropped",
			opts: search.Options{Query: "plain", Printer: "MK4S"},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := s.Query(ctx, tt.opts)
			if err != nil {
				t.Fatalf("Query(%+v): %v", tt.opts, err)
			}
			if len(results) != len(tt.want) {
				t.Fatalf("Query(%+v) returned %d results, want %d", tt.opts, len(results), len(tt.want))
			}
			for i, name := range tt.want {
				if results[i].Model.Name != name {
					t.Errorf("result %d = %q, want %q", i, results[i].Model.Name, name)
				}
			}
		})
	}
}

// TestSearchPersonFacet covers the person facet (issue 016): only the
// models the named person has requested in the print queue come back,
// the facet combines with q via AND, and the name matches exactly —
// person names are UNIQUE (issue 010), so a differently-cased name is
// not the same person and narrows to nothing.
func TestSearchPersonFacet(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	s := search.NewPostgres(d.Pool)
	svc := queue.New(d.Pool)

	benchyID := d.SeedModel(ctx, t, "Benchy")
	wallID := d.SeedModel(ctx, t, "Wall Mount")

	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}
	graceID, err := db.InsertPerson(ctx, d.Pool, "Grace", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	// Ada requests Benchy; Grace requests Wall Mount.
	if _, err := svc.Create(ctx, benchyID, adaID, ""); err != nil {
		t.Fatalf("Create Ada's request: %v", err)
	}
	if _, err := svc.Create(ctx, wallID, graceID, ""); err != nil {
		t.Fatalf("Create Grace's request: %v", err)
	}

	t.Run("the facet alone", func(t *testing.T) {
		results, err := s.Query(ctx, search.Options{Person: "Ada"})
		if err != nil {
			t.Fatalf("Query(Person=Ada): %v", err)
		}
		if len(results) != 1 || results[0].Model.Name != "Benchy" {
			t.Errorf("Query(Person=Ada) = %+v, want exactly Benchy", results)
		}
	})

	t.Run("query and person combine with AND", func(t *testing.T) {
		results, err := s.Query(ctx, search.Options{Query: "wall", Person: "Ada"})
		if err != nil {
			t.Fatalf("Query(wall, Person=Ada): %v", err)
		}
		if len(results) != 0 {
			t.Errorf("Query(wall, Person=Ada) = %+v, want none (Ada never requested Wall Mount)", results)
		}
		results, err = s.Query(ctx, search.Options{Query: "wall", Person: "Grace"})
		if err != nil {
			t.Fatalf("Query(wall, Person=Grace): %v", err)
		}
		if len(results) != 1 || results[0].Model.Name != "Wall Mount" {
			t.Errorf("Query(wall, Person=Grace) = %+v, want exactly Wall Mount", results)
		}
	})

	t.Run("an unknown or differently-cased name matches nothing", func(t *testing.T) {
		for _, name := range []string{"ada", "Nobody"} {
			results, err := s.Query(ctx, search.Options{Person: name})
			if err != nil {
				t.Fatalf("Query(Person=%q): %v", name, err)
			}
			if len(results) != 0 {
				t.Errorf("Query(Person=%q) = %+v, want none", name, results)
			}
		}
	})
}

// TestSearchInjectionIsInert covers the acceptance criterion "query is
// parameterized (no SQL injection via q)": hostile query strings reach
// PostgreSQL as text parameters, parse as (empty) search terms, and
// leave the schema and the data untouched.
func TestSearchInjectionIsInert(t *testing.T) {
	ctx := t.Context()
	s := seededArchive(ctx, t)

	for _, q := range []string{
		"' OR 1=1; DROP TABLE model; --",
		"' OR '1'='1",
		"benchy'; DELETE FROM model; --",
	} {
		if _, err := s.Query(ctx, search.Options{Query: q}); err != nil {
			t.Errorf("Query(%q): %v", q, err)
		}
	}

	// The schema and the data survived: every seeded model still comes
	// back through a plain query.
	results, err := s.Query(ctx, search.Options{Query: "benchy"})
	if err != nil {
		t.Fatalf("Query(benchy) after injection attempts: %v", err)
	}
	if len(results) != 4 {
		t.Errorf("Query(benchy) after injection attempts = %d results, want 4", len(results))
	}
}

// TestSearchEmptyQueryAndNoMatch covers the documented empty-q behaviour
// ("show all models") and the friendly no-results path (an empty slice,
// never an error).
func TestSearchEmptyQueryAndNoMatch(t *testing.T) {
	ctx := t.Context()
	s := seededArchive(ctx, t)

	all, err := s.Query(ctx, search.Options{})
	if err != nil {
		t.Fatalf("Query(no options): %v", err)
	}
	if len(all) != 5 {
		t.Errorf("Query(no options) = %d results, want 5 (every seeded model)", len(all))
	}
	// Empty q lists everything by name.
	for i := 1; i < len(all); i++ {
		if all[i-1].Model.Name > all[i].Model.Name {
			t.Errorf("empty-query results not name-ordered: %q before %q", all[i-1].Model.Name, all[i].Model.Name)
		}
	}

	none, err := s.Query(ctx, search.Options{Query: "zzznosuchterm"})
	if err != nil {
		t.Fatalf("Query(zzznosuchterm): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("Query(zzznosuchterm) = %d results, want 0", len(none))
	}
}
