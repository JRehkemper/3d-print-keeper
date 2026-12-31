package web

import "testing"

// TestSanitizeUploadName covers the uploaded-filename sanitization: the
// name must survive as a bare basename inside the temp directory — no
// directory elements, no "." / ".." escapes, empty becomes "upload".
func TestSanitizeUploadName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain name", "bracket.stl", "bracket.stl"},
		{"directory prefix dropped", "some/dir/bracket.stl", "bracket.stl"},
		{"parent traversal dropped", "../evil.stl", "evil.stl"},
		{"windows separators", `..\windows\bracket.stl`, "bracket.stl"},
		{"absolute path", "/etc/passwd", "passwd"},
		{"dot special", ".", "upload"},
		{"dotdot special", "..", "upload"},
		{"empty", "", "upload"},
		{"dots stay dots", "...", "..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeUploadName(tt.in); got != tt.want {
				t.Errorf("sanitizeUploadName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestFilesLabel covers the pluralization of the redirect message's file
// count.
func TestFilesLabel(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{0, "0 files"},
		{1, "1 file"},
		{3, "3 files"},
	}
	for _, tt := range tests {
		if got := filesLabel(tt.n); got != tt.want {
			t.Errorf("filesLabel(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}
