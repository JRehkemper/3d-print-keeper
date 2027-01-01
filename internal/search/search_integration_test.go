//go:build integration

// This file holds the full-text search integration tests (issue 011;
// ADR 0004): the four match surfaces (name, description, version
// label/notes, tag name), the ranking order, the tag/format facets,
// the injection-inertness criterion, and the empty-query behaviour —
// against a real scratch database and blob store (db.NewTestDB). Run
// them with `make test-integration`; when no server is reachable they
// skip with a clear message (docs/GUIDELINES.md, "Testing").
package search_test

import (
	"context"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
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
