package web

// This file holds the model detail page's interactive 3D preview wiring
// (issue 69): which version's mesh the viewer shows, and the URLs it
// needs. The viewer itself is static/viewer.js — progressive
// enhancement: the section renders the target version's static preview
// image (issue 68) as its loading state and fallback, and the script
// replaces it with a canvas only when JS runs, the vendored Three.js
// loads, and the mesh fetch and parse succeed. A failure of any of
// those leaves the image in place — never a blank canvas.

// viewerTarget is the mesh the detail page's interactive viewer shows
// (issue 69): the newest version that has both an STL file and a
// rendered preview image. MeshURL is the STL's download endpoint — the
// viewer's data source, the same endpoint the page's file links use
// (no new endpoint, ADR 0009 untouched). PreviewURL is the version's
// static preview image: the viewer's loading state and its fallback.
type viewerTarget struct {
	VersionID  int64
	VersionNo  int
	MeshURL    string
	PreviewURL string
}

// pickViewerTarget selects the detail page's viewer target from the
// version timeline (newest first, the order ListVersions returns): the
// first version that has an STL file and a rendered preview image. It
// returns nil when no version qualifies — a model with no STL, or one
// whose STL renders all failed (the best-effort state, issue 68), gets
// no viewer section; the page's per-version previews still cover the
// static view.
func pickViewerTarget(timeline []versionTimeline) *viewerTarget {
	for _, vt := range timeline {
		if vt.version.PreviewSHA256 == nil {
			continue // no rendered image: no viewer fallback, skip
		}
		for _, f := range vt.files {
			if f.Format == "stl" {
				return &viewerTarget{
					VersionID:  vt.version.ID,
					VersionNo:  vt.version.VersionNo,
					MeshURL:    fileDownloadURL(f.ID),
					PreviewURL: versionPreviewURL(vt.version.ID),
				}
			}
		}
	}
	return nil
}
