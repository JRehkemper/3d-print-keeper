// This file holds the query-builder unit tests (roadmap issue 014):
// buildQuery is the whole of the SQL assembly — normalization, fragments,
// parameters, ordering — as a pure function, so the facet construction is
// covered without a database (the integration tests in
// search_integration_test.go cover the matching against real data). Run
// them with `make check` / `go test ./internal/search/`.
package search

import (
	"strings"
	"testing"
	"time"
)

// TestBuildQuery covers the fragment assembly table-driven: each facet
// alone contributes exactly its fragment and one parameter, the facets
// combine with AND in the fixed order, an empty option contributes
// nothing, values are normalized (trim, lowercase) before becoming
// parameters, a non-positive TimeMax contributes nothing, and no value is
// ever interpolated into the SQL text (issue 011's injection criterion
// extends to the new facets).
func TestBuildQuery(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		// wantArgs are the parameters buildQuery must hand to
		// PostgreSQL, in placeholder order.
		wantArgs []any
		// wantRanked mirrors the ranked return value.
		wantRanked bool
		// wantIn are fragments (or full placeholders) the SQL must
		// carry; wantOut are fragments it must not.
		wantIn  []string
		wantOut []string
	}{
		{
			name:       "no options: every model, name-ordered",
			opts:       Options{},
			wantIn:     []string{"ORDER BY m.name ASC, m.id ASC"},
			wantOut:    []string{"\nWHERE ", "match_rank"},
			wantRanked: false,
		},
		{
			name:       "query only: ranked",
			opts:       Options{Query: "benchy"},
			wantArgs:   []any{"benchy"},
			wantRanked: true,
			wantIn: []string{
				"websearch_to_tsquery('english', $1)",
				"ORDER BY match_rank DESC",
				"ts_rank(",
			},
			wantOut: []string{"LOWER(gp.", "est_print_time"},
		},
		{
			name:       "tag facet alone",
			opts:       Options{Tag: "shelf"},
			wantArgs:   []any{"shelf"},
			wantIn:     []string{"t.name = $1", "model_tag mt"},
			wantOut:    []string{"gcode_profile", "match_rank"},
			wantRanked: false,
		},
		{
			name:       "format facet alone",
			opts:       Options{Format: "gcode"},
			wantArgs:   []any{"gcode"},
			wantIn:     []string{"f.format = $1"},
			wantOut:    []string{"gcode_profile", "match_rank"},
			wantRanked: false,
		},
		{
			name:     "printer facet alone",
			opts:     Options{Printer: "MK4S"},
			wantArgs: []any{"mk4s"},
			wantIn: []string{
				"JOIN gcode_profile gp ON gp.file_id = f.id",
				"LOWER(gp.printer) = $1",
			},
			wantOut:    []string{"match_rank", "t.name"},
			wantRanked: false,
		},
		{
			name:       "filament facet alone",
			opts:       Options{Filament: "PLA"},
			wantArgs:   []any{"pla"},
			wantIn:     []string{"LOWER(gp.filament) = $1"},
			wantOut:    []string{"LOWER(gp.printer)", "match_rank"},
			wantRanked: false,
		},
		{
			name:       "time max facet alone",
			opts:       Options{TimeMax: 2 * time.Hour},
			wantArgs:   []any{2 * time.Hour},
			wantIn:     []string{"gp.est_print_time <= $1"},
			wantOut:    []string{"match_rank", "LOWER(gp."},
			wantRanked: false,
		},
		{
			name: "query and every facet combine with AND, placeholders in order",
			opts: Options{
				Query:    "bracket",
				Tag:      "shelf",
				Format:   "gcode",
				Printer:  "MK4S",
				Filament: "PLA",
				TimeMax:  90 * time.Minute,
			},
			wantArgs: []any{"bracket", "shelf", "gcode", "mk4s", "pla", 90 * time.Minute},
			wantIn: []string{
				"t.name = $2",
				"f.format = $3",
				"LOWER(gp.printer) = $4",
				"LOWER(gp.filament) = $5",
				"gp.est_print_time <= $6",
				"ORDER BY match_rank DESC",
			},
			wantRanked: true,
		},
		{
			name:     "values are trimmed and lowercased into parameters",
			opts:     Options{Query: "  benchy  ", Tag: " Shelf ", Printer: " Mk4S ", Filament: " PLA "},
			wantArgs: []any{"benchy", "shelf", "mk4s", "pla"},
			wantIn: []string{
				"websearch_to_tsquery('english', $1)",
				"t.name = $2",
				"LOWER(gp.printer) = $3",
				"LOWER(gp.filament) = $4",
			},
			wantRanked: true,
		},
		{
			name:       "zero time max contributes nothing",
			opts:       Options{Query: "", TimeMax: 0},
			wantIn:     []string{"ORDER BY m.name ASC"},
			wantOut:    []string{"est_print_time", "\nWHERE "},
			wantRanked: false,
		},
		{
			name:       "negative time max contributes nothing",
			opts:       Options{TimeMax: -time.Hour},
			wantIn:     []string{"ORDER BY m.name ASC"},
			wantOut:    []string{"est_print_time", "\nWHERE "},
			wantRanked: false,
		},
		{
			name:     "hostile facet values stay parameters, never SQL text",
			opts:     Options{Printer: "' OR 1=1; DROP TABLE model; --", Filament: "x'}--"},
			wantArgs: []any{"' or 1=1; drop table model; --", "x'}--"},
			wantIn: []string{
				"LOWER(gp.printer) = $1",
				"LOWER(gp.filament) = $2",
			},
			wantOut:    []string{"DROP TABLE"},
			wantRanked: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, args, ranked := buildQuery(tt.opts)

			if ranked != tt.wantRanked {
				t.Errorf("ranked = %v, want %v", ranked, tt.wantRanked)
			}
			if len(args) != len(tt.wantArgs) {
				t.Fatalf("len(args) = %d, want %d (args: %v)", len(args), len(tt.wantArgs), args)
			}
			for i, want := range tt.wantArgs {
				if args[i] != want {
					t.Errorf("args[%d] = %#v, want %#v", i, args[i], want)
				}
			}
			for _, want := range tt.wantIn {
				if !strings.Contains(query, want) {
					t.Errorf("query lacks %q:\n%s", want, query)
				}
			}
			for _, unwanted := range tt.wantOut {
				if strings.Contains(query, unwanted) {
					t.Errorf("query must not contain %q:\n%s", unwanted, query)
				}
			}
		})
	}
}

// TestBuildQueryFacetOrder pins the fragment order the placeholder
// numbering depends on: query, tag, format, printer, filament, time max.
// A reordering would renumber the parameters and is caught here before it
// reaches a database.
func TestBuildQueryFacetOrder(t *testing.T) {
	query, _, _ := buildQuery(Options{
		Query:    "q",
		Tag:      "t",
		Format:   "f",
		Printer:  "p",
		Filament: "fi",
		TimeMax:  time.Hour,
	})

	fragments := []string{
		"websearch_to_tsquery", // query facet
		"t.name = $2",          // tag
		"f.format = $3",        // format
		"LOWER(gp.printer)",    // printer
		"LOWER(gp.filament)",   // filament
		"est_print_time <=",    // time max
	}
	prev := -1
	for i, frag := range fragments {
		pos := strings.Index(query, frag)
		if pos < 0 {
			t.Fatalf("fragment %d (%q) missing from the query", i, frag)
		}
		if pos <= prev {
			t.Errorf("fragment %d (%q) out of order (pos %d, previous %d)", i, frag, pos, prev)
		}
		prev = pos
	}
}
