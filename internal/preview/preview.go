// Package preview renders a static preview image of a mesh (issue
// #68): an isometric projection of an STL mesh, shaded by face normal,
// rasterized to a fixed square PNG — with the standard library alone
// (image, image/png, encoding/binary): no external renderer, no new
// dependency, no JavaScript.
//
// The preview is generated at import time (the ingest pipeline, issue
// 008) when an STL lands, stored through the content-addressed blob
// store like any other blob, and shown on the model detail page and in
// the search results. Rendering is deterministic — the same mesh bytes
// always produce the same PNG bytes — so identical STLs dedup to one
// preview blob for free.
//
// The viewer for interactive 3D (a vendored Three.js viewer) is a
// separate, later issue; this package is its static fallback and its
// loading state.
package preview

import (
	"bytes"
	"fmt"
	"io"
)

// Size is the fixed edge length, in pixels, of every rendered preview.
// The documented, fixed size keeps previews comparable across models
// and the fit math simple; 512px is large enough for a recognizable
// view and small enough to stay a few tens of kilobytes as PNG.
const Size = 512

// Render parses the STL mesh in r — binary or ASCII — and returns its
// preview as PNG bytes of size Size×Size. The mesh is projected
// isometrically (view direction (1,1,1)), every facet is shaded by its
// derived face normal, and facets are painted back-to-front (the
// painter's algorithm). The background is transparent.
//
// Render reads the whole mesh into memory; callers import files the
// archive caps (UPLOAD_MAX_BYTES), which bounds it. A render failure —
// a malformed mesh, an empty or degenerate one — is an error; the
// ingest pipeline treats it as best-effort (logged, import continues),
// because the archived file is the source of truth and the preview is
// derived metadata.
func Render(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("preview: render: read mesh: %w", err)
	}
	tris, err := parseSTL(data)
	if err != nil {
		return nil, fmt.Errorf("preview: render: parse STL: %w", err)
	}
	img, err := renderMesh(tris)
	if err != nil {
		return nil, fmt.Errorf("preview: render: %w", err)
	}
	var buf bytes.Buffer
	if err := encodePNG(&buf, img); err != nil {
		return nil, fmt.Errorf("preview: render: encode PNG: %w", err)
	}
	return buf.Bytes(), nil
}
