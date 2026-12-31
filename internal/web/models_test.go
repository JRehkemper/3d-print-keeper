package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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

// TestPageURLs checks the URL builders the templates use (issue 007):
// the detail URL and the list URL, which carries the tag filter (issue
// 009) so pagination and the sort links keep it.
func TestPageURLs(t *testing.T) {
	if got := modelURL(42); got != "/models/42" {
		t.Errorf("modelURL(42) = %q, want /models/42", got)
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
