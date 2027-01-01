//go:build integration

// This file holds the interactive 3D viewer integration tests (issue
// 69): the viewer section on the detail page — its markup, the target
// selection's skip rules, and the static-preview fallback — and the
// mesh served by the viewer's data source, the existing download
// endpoint. They mirror models_integration_test.go's fixtures
// (archiveHandler, get). Run them with `make test-integration`; when
// no server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestDetailPageViewerSection covers the viewer section (issue 69): a
// model with a version that has both an STL file and a rendered
// preview gets the data-viewer container — pointed at the STL's
// download URL, carrying the version's static preview image as the
// fallback — plus the page's references to the vendored viewer assets
// (the importmap's "three" entry and viewer.js). A model without such
// a version gets no viewer section at all: no STL, or an STL whose
// render failed (the best-effort state, issue 68) — the section's
// fallback is the target version's image, so the section only exists
// when that image exists.
func TestDetailPageViewerSection(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	// The viewer's model: version 1 carries the STL and the rendered
	// preview (the target); version 2 is a newer G-code version that
	// leaves the target alone — the picker skips it (no preview, no
	// STL).
	viewerID := d.SeedModel(ctx, t, "Viewer Bracket")
	meshVersion := d.SeedVersion(ctx, t, viewerID, 1, "")
	const meshContent = "facet normal 0 0 1\n  outer loop\n    vertex 0 0 0\n  endloop\nendfacet"
	stlFileID, _ := d.SeedFile(ctx, t, meshVersion, "bracket.stl", "stl", meshContent)
	d.SeedPreview(ctx, t, meshVersion, "preview png bytes")
	gcodeVersion := d.SeedVersion(ctx, t, viewerID, 2, "")
	gcodeFileID, _ := d.SeedFile(ctx, t, gcodeVersion, "bracket.gcode", "gcode", "G1 Z10")

	// No STL anywhere: no viewer section.
	gcodeOnlyID := d.SeedModel(ctx, t, "Gcode Only")
	gcodeOnlyVersion := d.SeedVersion(ctx, t, gcodeOnlyID, 1, "")
	d.SeedFile(ctx, t, gcodeOnlyVersion, "print.gcode", "gcode", "G1 Z10")

	// An STL whose render failed (issue 68's best-effort state): the
	// viewer has no fallback image, so no viewer section.
	failedRenderID := d.SeedModel(ctx, t, "Failed Render")
	failedVersion := d.SeedVersion(ctx, t, failedRenderID, 1, "")
	d.SeedFile(ctx, t, failedVersion, "broken.stl", "stl", "not a mesh")

	t.Run("the viewer section", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", viewerID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			// The container and its data source.
			`data-viewer="true"`,
			fmt.Sprintf(`data-mesh-url="/api/v1/files/%d/download"`, stlFileID),
			// The fallback: the target version's static preview.
			fmt.Sprintf(`src="/api/v1/versions/%d/preview"`, meshVersion),
			"Isometric preview of version 1 of Viewer Bracket",
			// The vendored viewer's assets on the page.
			`"three":"/static/vendor/three/three.module.js"`,
			`<script type="module" src="/static/viewer.js"></script>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body lacks %q", want)
			}
		}
		// The target is version 1's STL, not the newer version's file.
		if strings.Contains(body, fmt.Sprintf(`data-mesh-url="/api/v1/files/%d/download"`, gcodeFileID)) {
			t.Error("body points the viewer at the G-code file")
		}
	})

	t.Run("no viewer without an stl", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", gcodeOnlyID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "data-viewer") {
			t.Error("a model with no STL carries a viewer section")
		}
	})

	t.Run("no viewer without a rendered preview", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/models/%d", failedRenderID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "data-viewer") {
			t.Error("a model whose STL render failed carries a viewer section")
		}
	})
}

// TestViewerMeshSourceServesSTL covers the viewer's data source (issue
// 69's test plan): the download endpoint the viewer's data-mesh-url
// points at serves the mesh's bytes — the viewer fetches through the
// existing endpoint, no new surface. STL has no confident content-type
// mapping, so the download answers octet-stream; the viewer reads the
// bytes either way.
func TestViewerMeshSourceServesSTL(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	id := d.SeedModel(ctx, t, "Viewer Bracket")
	version := d.SeedVersion(ctx, t, id, 1, "")
	const meshContent = "facet normal 0 0 1\n  outer loop\n    vertex 0 0 0\n  endloop\nendfacet"
	fileID, _ := d.SeedFile(ctx, t, version, "bracket.stl", "stl", meshContent)

	rec := get(t, h, fmt.Sprintf("/api/v1/files/%d/download", fileID))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Result().Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", ct)
	}
	if got := rec.Body.String(); got != meshContent {
		t.Errorf("body = %q, want the seeded mesh %q", got, meshContent)
	}
}
