package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
)

// TestParseProfileForm covers the profile edit form's parser (issue
// 014): empty means "leave this field unknown" (zero value ⇒ NULL
// column), values are trimmed, numbers must parse and be positive, and
// est_print_time parses as a Go duration. Every rejection path names
// its field in the problem sentence — the caller shows that as ?msg=
// (plain) or swaps it in place (htmx); nothing unparseable reaches
// the database.
func TestParseProfileForm(t *testing.T) {
	tests := []struct {
		name        string
		form        url.Values
		wantProfile gcode.Profile
		wantProblem string // "" ⇒ no problems
	}{
		{
			name:        "empty form: every field stays unknown",
			form:        url.Values{},
			wantProblem: "",
		},
		{
			name: "all fields valid",
			form: url.Values{
				"slicer":             {"PrusaSlicer"},
				"slicer_version":     {"2.8.1"},
				"printer":            {"MK4S"},
				"filament":           {"PLA"},
				"nozzle_diameter_mm": {"0.4"},
				"layer_height_mm":    {"0.2"},
				"est_print_time":     {"3h12m45s"},
				"filament_length_mm": {"8422"},
				"layer_count":        {"250"},
			},
			wantProfile: gcode.Profile{
				Slicer:           "PrusaSlicer",
				SlicerVersion:    "2.8.1",
				Printer:          "MK4S",
				Filament:         "PLA",
				NozzleDiameterMM: 0.4,
				LayerHeightMM:    0.2,
				EstPrintTime:     3*time.Hour + 12*time.Minute + 45*time.Second,
				FilamentLengthMM: 8422,
				LayerCount:       250,
			},
			wantProblem: "",
		},
		{
			name: "surrounding whitespace is trimmed",
			form: url.Values{
				"printer":  {"  MK4S  "},
				"filament": {"\tPLA\n"},
			},
			wantProfile: gcode.Profile{Printer: "MK4S", Filament: "PLA"},
			wantProblem: "",
		},
		{
			name:        "non-numeric nozzle diameter",
			form:        url.Values{"nozzle_diameter_mm": {"abc"}},
			wantProblem: `nozzle_diameter_mm: "abc" is not a positive number`,
		},
		{
			name:        "zero nozzle diameter is rejected",
			form:        url.Values{"nozzle_diameter_mm": {"0"}},
			wantProblem: `nozzle_diameter_mm: "0" is not a positive number`,
		},
		{
			name:        "negative layer height is rejected",
			form:        url.Values{"layer_height_mm": {"-0.2"}},
			wantProblem: `layer_height_mm: "-0.2" is not a positive number`,
		},
		{
			name:        "non-duration print time",
			form:        url.Values{"est_print_time": {"120"}},
			wantProblem: `est_print_time: "120" is not a duration like 2h15m`,
		},
		{
			name:        "zero print time is rejected",
			form:        url.Values{"est_print_time": {"0s"}},
			wantProblem: `est_print_time: "0s" is not a duration like 2h15m`,
		},
		{
			name:        "fractional filament length is rejected",
			form:        url.Values{"filament_length_mm": {"84.2"}},
			wantProblem: `filament_length_mm: "84.2" is not a positive whole number`,
		},
		{
			name:        "zero layer count is rejected",
			form:        url.Values{"layer_count": {"0"}},
			wantProblem: `layer_count: "0" is not a positive whole number`,
		},
		{
			name: "every offending field is named in one sentence",
			form: url.Values{
				"nozzle_diameter_mm": {"abc"},
				"layer_count":        {"-1"},
			},
			wantProblem: `nozzle_diameter_mm: "abc" is not a positive number; layer_count: "-1" is not a positive whole number`,
		},
		{
			name: "valid values alongside invalid ones still parse the valid",
			form: url.Values{
				"filament":    {"PETG"},
				"layer_count": {"xyz"},
			},
			wantProfile: gcode.Profile{Filament: "PETG"},
			wantProblem: `layer_count: "xyz" is not a positive whole number`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, problem := parseProfileForm(tt.form)
			if got != tt.wantProfile {
				t.Errorf("parseProfileForm() profile = %+v, want %+v", got, tt.wantProfile)
			}
			if problem != tt.wantProblem {
				t.Errorf("parseProfileForm() problem = %q, want %q", problem, tt.wantProblem)
			}
		})
	}
}

// TestProfileFormValuesRoundTrip covers the pre-fill contract (issue
// 014): what newProfileFormValues puts into the form's fields must
// parse back into the same profile — the form is pre-filled from the
// stored row and a submit that changes nothing must store nothing
// different. A nil profile — extraction stored nothing — yields
// all-empty values, the "fill in by hand" case.
func TestProfileFormValuesRoundTrip(t *testing.T) {
	full := &db.GcodeProfile{
		Slicer:           strPtr("PrusaSlicer"),
		SlicerVersion:    strPtr("2.8.1"),
		Printer:          strPtr("MK4S"),
		Filament:         strPtr("PLA"),
		NozzleDiameterMM: floatPtr(0.4),
		LayerHeightMM:    floatPtr(0.2),
		EstPrintTime:     durPtr(3*time.Hour + 12*time.Minute + 45*time.Second),
		FilamentLengthMM: i64Ptr(8422),
		LayerCount:       intPtr(250),
	}

	t.Run("nil profile: all fields empty", func(t *testing.T) {
		v := newProfileFormValues(nil)
		if v != (profileFormValues{}) {
			t.Errorf("newProfileFormValues(nil) = %+v, want all-empty", v)
		}
	})

	t.Run("stored values pre-fill and parse back unchanged", func(t *testing.T) {
		v := newProfileFormValues(full)
		form := url.Values{
			"slicer":             {v.Slicer},
			"slicer_version":     {v.SlicerVersion},
			"printer":            {v.Printer},
			"filament":           {v.Filament},
			"nozzle_diameter_mm": {v.NozzleDiameter},
			"layer_height_mm":    {v.LayerHeight},
			"est_print_time":     {v.EstPrintTime},
			"filament_length_mm": {v.FilamentLength},
			"layer_count":        {v.LayerCount},
		}
		got, problem := parseProfileForm(form)
		if problem != "" {
			t.Fatalf("re-parsing the pre-filled form reported %q", problem)
		}
		want := gcode.Profile{
			Slicer:           "PrusaSlicer",
			SlicerVersion:    "2.8.1",
			Printer:          "MK4S",
			Filament:         "PLA",
			NozzleDiameterMM: 0.4,
			LayerHeightMM:    0.2,
			EstPrintTime:     3*time.Hour + 12*time.Minute + 45*time.Second,
			FilamentLengthMM: 8422,
			LayerCount:       250,
		}
		if got != want {
			t.Errorf("round-tripped profile = %+v, want %+v", got, want)
		}
	})
}

// TestGcodeProfileLineTarget pins the HTMX swap contract (issue 014):
// the edit form's hx-target must be the #id of the element
// GcodeProfileLine renders for the same file — model.templ builds the
// id with gcodeProfileLineID, profile.go answers with the component
// that carries it. The id is all-safe for a CSS selector (digits and
// dashes), which is what hx-target needs.
func TestGcodeProfileLineTarget(t *testing.T) {
	id := gcodeProfileLineID(42)
	if id != "gcode-profile-42" {
		t.Errorf("gcodeProfileLineID(42) = %q, want gcode-profile-42", id)
	}
	if want := "#" + id; gcodeProfileLineTarget(42) != want {
		t.Errorf("gcodeProfileLineTarget(42) = %q, want %q", gcodeProfileLineTarget(42), want)
	}
}

// TestIsHTMXRequest covers the partial-response switch (issue 014):
// only htmx's HX-Request: true header routes a submit to the fragment
// path; everything else — a plain form post with no JS, a forged or
// empty header — takes the PRG redirect fallback.
func TestIsHTMXRequest(t *testing.T) {
	tests := []struct {
		name  string
		set   bool // whether to send the header at all
		value string
		want  bool
	}{
		{name: "htmx request", set: true, value: "true", want: true},
		{name: "header absent", set: false, want: false},
		{name: "empty header", set: true, value: "", want: false},
		{name: "other value", set: true, value: "false", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.set {
				r.Header.Set("HX-Request", tt.value)
			}
			if got := isHTMXRequest(r); got != tt.want {
				t.Errorf("isHTMXRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}
