package format_test

import (
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/format"
)

// TestFromExtension covers the extension → file_format mapping: every
// seeded format, case-insensitivity, with and without the leading dot,
// and unknown extensions (issue 005).
func TestFromExtension(t *testing.T) {
	tests := []struct {
		ext  string
		want string
	}{
		// Seeded formats, as-is, upper- and mixed-case, dotted and bare.
		{"stl", "stl"},
		{"STL", "stl"},
		{".stl", "stl"},
		{".StL", "stl"},
		{"gcode", "gcode"},
		{"GCODE", "gcode"},
		{".gcode", "gcode"},
		{"3mf", "3mf"},
		{"3MF", "3mf"},
		{"step", "step"},
		{"STEP", "step"},
		{"stp", "stp"},
		{"Stp", "stp"},
		{"obj", "obj"},
		{"OBJ", "obj"},
		{"amf", "amf"},
		{"ply", "ply"},
		{"off", "off"},
		// Image extensions map to the seeded 'image' format (issue 70).
		{"png", "image"},
		{"PNG", "image"},
		{".png", "image"},
		{"jpg", "image"},
		{"JPG", "image"},
		{".jpeg", "image"},
		{"gif", "image"},
		{"webp", "image"},
		// Unknown extensions — and degenerate inputs — map to unknown.
		{"xyz", "unknown"},
		{".xyz", "unknown"},
		{"nc", "unknown"},
		{"", "unknown"},
		{".", "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.ext, func(t *testing.T) {
			if got := format.FromExtension(tt.ext); got != tt.want {
				t.Errorf("FromExtension(%q) = %q, want %q", tt.ext, got, tt.want)
			}
		})
	}
}

// TestForPath covers path → format detection, including files without an
// extension and multi-part extensions (only the last part counts).
func TestForPath(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"bracket.stl", "stl"},
		{"/data/uploads/Bracket.STL", "stl"},
		{"dir/slicer.gcode", "gcode"},
		{"model.3mf", "3mf"},
		{"photo.png", "image"},
		{"photos/Bracket.JPG", "image"},
		{"notes.txt", "unknown"},
		{"noextension", "unknown"},
		{"archive.tar.gz", "unknown"}, // only the last extension counts
		{".hidden", "unknown"},        // filepath.Ext(".hidden") == ".hidden"
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := format.ForPath(tt.path); got != tt.want {
				t.Errorf("ForPath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}
