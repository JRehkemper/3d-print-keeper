package web

import (
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// TestPickViewerTarget covers the detail page's viewer target selection
// (issue 69): the newest version with both an STL file and a rendered
// preview wins; versions missing either half are skipped; a model with
// no qualifying version gets no viewer (nil).
func TestPickViewerTarget(t *testing.T) {
	tests := []struct {
		name     string
		timeline []versionTimeline
		want     *viewerTarget // nil when no version qualifies
	}{
		{
			name:     "empty timeline",
			timeline: nil,
			want:     nil,
		},
		{
			name: "no stl files",
			timeline: []versionTimeline{
				{
					version: db.ModelVersion{ID: 11, VersionNo: 2, PreviewSHA256: nil},
					files:   []fileView{{File: db.File{ID: 101, Format: "gcode"}}},
				},
				{
					version: db.ModelVersion{ID: 12, VersionNo: 1, PreviewSHA256: nil},
					files:   []fileView{{File: db.File{ID: 102, Format: "unknown"}}},
				},
			},
			want: nil,
		},
		{
			name: "stl without a rendered preview is skipped",
			timeline: []versionTimeline{
				{
					version: db.ModelVersion{ID: 11, VersionNo: 2, PreviewSHA256: nil},
					files:   []fileView{{File: db.File{ID: 101, Format: "stl"}}},
				},
				{
					version: db.ModelVersion{ID: 12, VersionNo: 1, PreviewSHA256: strPtr("abc")},
					files:   []fileView{{File: db.File{ID: 102, Format: "stl"}}},
				},
			},
			want: &viewerTarget{
				VersionID:  12,
				VersionNo:  1,
				MeshURL:    "/api/v1/files/102/download",
				PreviewURL: "/api/v1/versions/12/preview",
			},
		},
		{
			name: "a preview without an stl file is skipped",
			timeline: []versionTimeline{
				{
					version: db.ModelVersion{ID: 11, VersionNo: 2, PreviewSHA256: strPtr("abc")},
					files:   []fileView{{File: db.File{ID: 101, Format: "3mf"}}},
				},
			},
			want: nil,
		},
		{
			name: "newest qualifying version wins",
			timeline: []versionTimeline{
				{
					version: db.ModelVersion{ID: 11, VersionNo: 3, PreviewSHA256: strPtr("abc")},
					files: []fileView{
						{File: db.File{ID: 101, Format: "gcode"}},
						{File: db.File{ID: 102, Format: "stl"}},
					},
				},
				{
					version: db.ModelVersion{ID: 12, VersionNo: 2, PreviewSHA256: strPtr("def")},
					files:   []fileView{{File: db.File{ID: 103, Format: "stl"}}},
				},
			},
			want: &viewerTarget{
				VersionID:  11,
				VersionNo:  3,
				MeshURL:    "/api/v1/files/102/download",
				PreviewURL: "/api/v1/versions/11/preview",
			},
		},
		{
			name: "a version with no files qualifies for nothing",
			timeline: []versionTimeline{
				{
					version: db.ModelVersion{ID: 11, VersionNo: 1, PreviewSHA256: strPtr("abc")},
					files:   nil,
				},
				{
					version: db.ModelVersion{ID: 12, VersionNo: 1, PreviewSHA256: strPtr("def")},
					files:   []fileView{{File: db.File{ID: 103, Format: "stl"}}},
				},
			},
			want: &viewerTarget{
				VersionID:  12,
				VersionNo:  1,
				MeshURL:    "/api/v1/files/103/download",
				PreviewURL: "/api/v1/versions/12/preview",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pickViewerTarget(tt.timeline)
			if tt.want == nil {
				if got != nil {
					t.Errorf("pickViewerTarget() = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("pickViewerTarget() = nil, want %+v", tt.want)
			}
			if *got != *tt.want {
				t.Errorf("pickViewerTarget() = %+v, want %+v", *got, *tt.want)
			}
		})
	}
}
