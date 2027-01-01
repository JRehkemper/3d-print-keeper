// Package format maps file extensions to file_format names (issue 005,
// ADR 0002). The ingest detects a file's format from its extension and
// stores the name the file_format table seeds; extensions outside the
// seeded set map to unknown — the file is still stored.
package format

import (
	"path/filepath"
	"strings"
)

// FormatUnknown is the file_format name every unrecognized extension maps
// to. It is a seeded row: unknown files are stored like any other.
const FormatUnknown = "unknown"

// known maps every lowercased, dot-less file extension that names a seeded
// file_format to that format's name. The set mirrors the rows seeded by
// migration 0002 (docs/ARCHITECTURE.md §4) plus the image extensions of
// migration 0009 (issue 70); anything else is unknown.
var known = map[string]string{
	"stl":   "stl",
	"gcode": "gcode",
	"3mf":   "3mf",
	"step":  "step",
	"stp":   "stp",
	"obj":   "obj",
	"amf":   "amf",
	"ply":   "ply",
	"off":   "off",
	// Image extensions all map to the single seeded 'image' format
	// (issue 70); the download endpoint derives the content type from
	// the file's extension within that format.
	"png":  "image",
	"jpg":  "image",
	"jpeg": "image",
	"gif":  "image",
	"webp": "image",
}

// FromExtension returns the file_format name for ext — a file extension
// with or without its leading dot, in any case. Recognized extensions map
// to their seeded format name; anything else maps to FormatUnknown.
func FromExtension(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if name, ok := known[ext]; ok {
		return name
	}
	return FormatUnknown
}

// ForPath returns the file_format name for the file at path, determined by
// its extension (see FromExtension).
func ForPath(path string) string {
	return FromExtension(filepath.Ext(path))
}
