package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// TestGcodeProfileText covers the detail page's profile rendering
// (issue 013): the full line, the "—" placeholder for fields the
// slicer did not expose, the slicer-without-version case, and the
// nil-profile note.
func TestGcodeProfileText(t *testing.T) {
	tests := []struct {
		name string
		p    *db.GcodeProfile
		want string
	}{
		{
			name: "full profile",
			p: &db.GcodeProfile{
				Slicer:           strPtr("PrusaSlicer"),
				SlicerVersion:    strPtr("2.8.1"),
				Printer:          strPtr("MK4S"),
				Filament:         strPtr("PLA"),
				NozzleDiameterMM: floatPtr(0.4),
				LayerHeightMM:    floatPtr(0.2),
				EstPrintTime:     durPtr(3*time.Hour + 12*time.Minute + 45*time.Second),
				FilamentLengthMM: i64Ptr(8422),
				LayerCount:       intPtr(250),
				Source:           "extracted",
			},
			want: "Slicer: PrusaSlicer 2.8.1 · Printer: MK4S · Material: PLA · " +
				"Nozzle: 0.4 mm · Layer height: 0.2 mm · Est. time: 3h12m45s · " +
				"Filament length: 8422 mm · Layers: 250 · Source: extracted",
		},
		{
			name: "slicer without version",
			p: &db.GcodeProfile{
				Slicer: strPtr("Cura"),
				Source: "extracted",
			},
			want: "Slicer: Cura · Printer: — · Material: — · Nozzle: — · " +
				"Layer height: — · Est. time: — · Filament length: — · " +
				"Layers: — · Source: extracted",
		},
		{
			name: "partial profile",
			p: &db.GcodeProfile{
				Filament:         strPtr("PETG"),
				NozzleDiameterMM: floatPtr(0.4),
				EstPrintTime:     durPtr(50 * time.Minute),
				Source:           "manual",
			},
			want: "Slicer: — · Printer: — · Material: PETG · Nozzle: 0.4 mm · " +
				"Layer height: — · Est. time: 50m0s · Filament length: — · " +
				"Layers: — · Source: manual",
		},
		{
			name: "no profile",
			p:    nil,
			want: "No G-code profile extracted from this file's header.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := gcodeProfileText(tt.p); got != tt.want {
				t.Errorf("gcodeProfileText() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The pointer helpers build the profile's nullable fields in tests;
// strPtr lives in people_test.go (same package).

func floatPtr(f float64) *float64 { return &f }

func durPtr(d time.Duration) *time.Duration { return &d }

func i64Ptr(i int64) *int64 { return &i }

func intPtr(i int) *int { return &i }

// TestParseModelsQuery covers the list page's parameter normalization
// (issue 007): defaults, valid values, the size cap, and the fallbacks
// for invalid input — a malformed URL must never 400 a browse.
func TestParseModelsQuery(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		wantPage int
		wantSize int
		wantSort string
	}{
		{"no params", "/models/", 1, defaultModelsPageSize, sortName},
		{"page", "/models/?page=3", 3, defaultModelsPageSize, sortName},
		{"size", "/models/?size=50", 1, 50, sortName},
		{"size capped", "/models/?size=500", 1, maxModelsPageSize, sortName},
		{"invalid page falls back", "/models/?page=abc", 1, defaultModelsPageSize, sortName},
		{"zero page falls back", "/models/?page=0", 1, defaultModelsPageSize, sortName},
		{"negative page falls back", "/models/?page=-2", 1, defaultModelsPageSize, sortName},
		{"invalid size falls back", "/models/?size=abc", 1, defaultModelsPageSize, sortName},
		{"zero size falls back", "/models/?size=0", 1, defaultModelsPageSize, sortName},
		{"sort updated", "/models/?sort=updated", 1, defaultModelsPageSize, sortUpdated},
		{"unknown sort falls back", "/models/?sort=bogus", 1, defaultModelsPageSize, sortName},
		{"all params", "/models/?page=2&size=10&sort=updated", 2, 10, sortUpdated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.url, nil)
			page, size, sort := parseModelsQuery(r)
			if page != tt.wantPage || size != tt.wantSize || sort != tt.wantSort {
				t.Errorf("parseModelsQuery(%s) = (%d, %d, %q), want (%d, %d, %q)",
					tt.url, page, size, sort, tt.wantPage, tt.wantSize, tt.wantSort)
			}
		})
	}
}

// TestHumanSize covers the display formatting of byte counts (issue 007):
// whole bytes below 1 KiB, binary units with one decimal above.
func TestHumanSize(t *testing.T) {
	tests := []struct {
		name string
		n    int64
		want string
	}{
		{"zero", 0, "0 B"},
		{"bytes", 512, "512 B"},
		{"just under a kib", 1023, "1023 B"},
		{"one kib", 1024, "1.0 KiB"},
		{"one and a half kib", 1536, "1.5 KiB"},
		{"one mib", 1 << 20, "1.0 MiB"},
		{"mib with fraction", 1536 * 1024, "1.5 MiB"},
		{"gib", 5 << 30, "5.0 GiB"},
		{"negative degrades gracefully", -1, "-1 B"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := humanSize(tt.n); got != tt.want {
				t.Errorf("humanSize(%d) = %q, want %q", tt.n, got, tt.want)
			}
		})
	}
}

// TestDisplaySite covers the badge's site capitalization (issue 017):
// the stored lowercase name reads like a name on the page; the empty
// string (never rendered, but defensive) stays empty.
func TestDisplaySite(t *testing.T) {
	tests := []struct {
		site string
		want string
	}{
		{"thingiverse", "Thingiverse"},
		{"printables", "Printables"},
		{"other", "Other"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := displaySite(tt.site); got != tt.want {
			t.Errorf("displaySite(%q) = %q, want %q", tt.site, got, tt.want)
		}
	}
}

// TestCountLabel covers the list cards' count phrases (issue 75): the
// singular at exactly 1, the plural otherwise — including 0, which
// takes the plural like any other count.
func TestCountLabel(t *testing.T) {
	tests := []struct {
		n    int
		noun string
		want string
	}{
		{0, "file", "0 files"},
		{1, "version", "1 version"},
		{2, "version", "2 versions"},
		{25, "file", "25 files"},
	}
	for _, tt := range tests {
		if got := countLabel(tt.n, tt.noun); got != tt.want {
			t.Errorf("countLabel(%d, %q) = %q, want %q", tt.n, tt.noun, got, tt.want)
		}
	}
}

// TestPageURLs checks the URL builders the templates use (issue 007):
// the detail URL, the source-form URL (issue 017), and the list URL,
// which carries the tag filter (issue 009) so pagination and the sort
// links keep it.
func TestPageURLs(t *testing.T) {
	if got := modelURL(42); got != "/models/42" {
		t.Errorf("modelURL(42) = %q, want /models/42", got)
	}
	if got := modelSourceURL(7); got != "/models/7/source" {
		t.Errorf("modelSourceURL(7) = %q, want /models/7/source", got)
	}
	if got := modelsPageURL(3, sortUpdated, ""); got != "/models/?page=3&sort=updated" {
		t.Errorf("modelsPageURL(3, updated, no tag) = %q, want /models/?page=3&sort=updated", got)
	}
	if got := modelsPageURL(3, sortName, "shelf"); got != "/models/?page=3&sort=name&tag=shelf" {
		t.Errorf("modelsPageURL(3, name, shelf) = %q, want /models/?page=3&sort=name&tag=shelf", got)
	}
	if got := modelsPageURL(2, sortUpdated, "print shelf"); got != "/models/?page=2&sort=updated&tag=print+shelf" {
		t.Errorf("modelsPageURL(2, updated, multi-word tag) = %q, want the escaped tag", got)
	}
}
