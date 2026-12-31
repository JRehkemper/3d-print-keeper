package web

import "testing"

// TestContentDisposition covers the download header builder (issue 007):
// plain names, the RFC 6266 escapes, and the RFC 5987 filename* for
// non-ASCII names.
func TestContentDisposition(t *testing.T) {
	tests := []struct {
		name string
		file string
		want string
	}{
		{
			name: "plain name",
			file: "bracket.stl",
			want: `attachment; filename="bracket.stl"`,
		},
		{
			name: "quotes are escaped",
			file: `weird "name".stl`,
			want: `attachment; filename="weird \"name\".stl"`,
		},
		{
			name: "backslash is escaped",
			file: `a\b.stl`,
			want: `attachment; filename="a\\b.stl"`,
		},
		{
			name: "non-ascii gets a filename* parameter",
			file: "brücke.stl",
			want: `attachment; filename="br_cke.stl"; filename*=UTF-8''br%C3%BCcke.stl`,
		},
		{
			name: "empty name",
			file: "",
			want: `attachment; filename=""`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := contentDisposition(tt.file); got != tt.want {
				t.Errorf("contentDisposition(%q) = %q, want %q", tt.file, got, tt.want)
			}
		})
	}
}

// TestDownloadContentType covers the format → Content-Type mapping
// (issue 007): known text/zip formats, the octet-stream default for
// everything else.
func TestDownloadContentType(t *testing.T) {
	tests := []struct {
		format string
		want   string
	}{
		{"gcode", "text/plain; charset=utf-8"},
		{"obj", "text/plain; charset=utf-8"},
		{"step", "text/plain; charset=utf-8"},
		{"stp", "text/plain; charset=utf-8"},
		{"3mf", "application/zip"},
		{"stl", "application/octet-stream"}, // binary mesh: no confident type
		{"ply", "application/octet-stream"}, // ascii or binary: ambiguous
		{"unknown", "application/octet-stream"},
		{"", "application/octet-stream"},
	}

	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			if got := downloadContentType(tt.format); got != tt.want {
				t.Errorf("downloadContentType(%q) = %q, want %q", tt.format, got, tt.want)
			}
		})
	}
}

// TestPercentEncode covers the RFC 5987 encoder: unreserved bytes pass
// through, everything else becomes %XX (UTF-8 byte by byte).
func TestPercentEncode(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"abc-._~", "abc-._~"},
		{"a b", "a%20b"},
		{"ü", "%C3%BC"},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := percentEncode(tt.in); got != tt.want {
				t.Errorf("percentEncode(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
