//go:build integration

// This file holds the ingest pipeline's STL preview tests (issue 68):
// an STL import renders its mesh to a preview PNG on the version, the
// render is deterministic so identical meshes in either STL format
// share one preview blob, a malformed mesh imports fine without a
// preview (the render is best-effort), and non-STL imports carry no
// preview. They run against a real PostgreSQL — the fixture helpers
// mirror ingest_integration_test.go in this package. Run them with
// `make test-integration`; when no server is reachable they skip with a
// clear message (docs/GUIDELINES.md, "Testing").
package ingest_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/preview"
)

// tetraFacets is a unit tetrahedron — four non-degenerate facets — the
// smallest closed mesh the renderer can paint. Vertices: the origin and
// the three unit axes.
var tetraFacets = [4][3][3]float32{
	{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}}, // z=0 face
	{{0, 0, 0}, {0, 0, 1}, {1, 0, 0}}, // y=0 face
	{{1, 0, 0}, {0, 0, 1}, {0, 1, 0}}, // slanted face
	{{0, 1, 0}, {1, 0, 0}, {0, 0, 1}}, // x=0 face
}

// tetraBinarySTL encodes tetraFacets as a binary STL: an 80-byte
// header, the facet count, and 50 bytes per facet (zero normal, three
// vertices, zero attribute count).
func tetraBinarySTL() []byte {
	var out bytes.Buffer
	out.Write(bytes.Repeat([]byte("-"), 80)) // header; contents irrelevant
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], uint32(len(tetraFacets)))
	out.Write(count[:])
	for _, f := range tetraFacets {
		out.Write(make([]byte, 12)) // zero normal; the parser skips it
		for _, p := range f {
			for _, c := range p {
				var b [4]byte
				binary.LittleEndian.PutUint32(b[:], math.Float32bits(c))
				out.Write(b[:])
			}
		}
		out.Write(make([]byte, 2)) // attribute count
	}
	return out.Bytes()
}

// tetraASCIISTL encodes tetraFacets as an ASCII STL.
func tetraASCIISTL() string {
	var b strings.Builder
	b.WriteString("solid tetra\n")
	for _, f := range tetraFacets {
		b.WriteString("  facet normal 0 0 0\n    outer loop\n")
		for _, p := range f {
			fmt.Fprintf(&b, "      vertex %g %g %g\n", float64(p[0]), float64(p[1]), float64(p[2]))
		}
		b.WriteString("    endloop\n  endfacet\n")
	}
	b.WriteString("endsolid tetra\n")
	return b.String()
}

// versionPreview returns version versionID's preview blob hash, or nil
// when the version has no preview (NULL in the schema).
func versionPreview(ctx context.Context, t *testing.T, pool *pgxpool.Pool, versionID int64) *string {
	t.Helper()
	var sha *string
	err := pool.QueryRow(ctx,
		`SELECT preview_sha256 FROM model_version WHERE id = $1`, versionID).
		Scan(&sha)
	if err != nil {
		t.Fatalf("integration: read version %d preview: %v", versionID, err)
	}
	return sha
}

// TestStlImportStoresPreview covers the happy path (issue 68): importing
// a binary STL renders its mesh to a preview PNG — decodable, the fixed
// size, with a painted silhouette — and points the version at the blob.
func TestStlImportStoresPreview(t *testing.T) {
	ctx, pool, store, _, p := fixture(t, 1<<20)
	path := writeFile(t, "tetra.stl", string(tetraBinarySTL()))

	res, err := p.Import(ctx, path, ingest.Target{NewName: "Tetra"})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}

	sha := versionPreview(ctx, t, pool, res.VersionID)
	if sha == nil {
		t.Fatal("version has no preview after an STL import")
	}

	// The preview blob exists and is a decodable PNG of the fixed size
	// with a painted silhouette.
	rc, err := store.Open(ctx, *sha)
	if err != nil {
		t.Fatalf("Open preview blob: %v", err)
	}
	defer func() { _ = rc.Close() }()
	img, err := png.Decode(rc)
	if err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if img.Bounds().Dx() != preview.Size || img.Bounds().Dy() != preview.Size {
		t.Errorf("preview bounds = %v, want %dx%d", img.Bounds(), preview.Size, preview.Size)
	}
	painted := false
	for y := range preview.Size {
		for x := range preview.Size {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0 {
				painted = true
				break
			}
		}
		if painted {
			break
		}
	}
	if !painted {
		t.Error("preview image is fully transparent — nothing was painted")
	}
}

// TestIdenticalMeshesShareOnePreview pins the determinism the dedup
// relies on (issue 68): the same tetrahedron imported as binary and as
// ASCII STL renders to the same preview — one blob, one hash, on two
// versions — and re-importing the same bytes points the new version at
// the same preview again.
func TestIdenticalMeshesShareOnePreview(t *testing.T) {
	ctx, pool, _, _, p := fixture(t, 1<<20)

	binRes, err := p.Import(ctx, writeFile(t, "tetra.stl", string(tetraBinarySTL())),
		ingest.Target{NewName: "Tetra"})
	if err != nil {
		t.Fatalf("Import binary: %v", err)
	}
	ascRes, err := p.Import(ctx, writeFile(t, "tetra-ascii.stl", tetraASCIISTL()),
		ingest.Target{NewName: "TetraAscii"})
	if err != nil {
		t.Fatalf("Import ascii: %v", err)
	}

	binSHA := versionPreview(ctx, t, pool, binRes.VersionID)
	ascSHA := versionPreview(ctx, t, pool, ascRes.VersionID)
	if binSHA == nil || ascSHA == nil || *binSHA != *ascSHA {
		t.Errorf("binary preview = %v, ascii preview = %v — identical meshes must render to identical bytes", binSHA, ascSHA)
	}

	// Re-import: the new version points at the same preview blob.
	againRes, err := p.Import(ctx, writeFile(t, "tetra.stl", string(tetraBinarySTL())),
		ingest.Target{ModelID: binRes.ModelID})
	if err != nil {
		t.Fatalf("Import again: %v", err)
	}
	againSHA := versionPreview(ctx, t, pool, againRes.VersionID)
	if againSHA == nil || *againSHA != *binSHA {
		t.Errorf("re-import preview = %v, want the same blob %s", againSHA, derefStr(t, binSHA))
	}
}

// TestMalformedStlImportsWithoutPreview covers the best-effort contract
// (issue 68): a malformed STL imports — the archived file is the source
// of truth — and the version simply has no preview (NULL).
func TestMalformedStlImportsWithoutPreview(t *testing.T) {
	ctx, pool, _, _, p := fixture(t, 1<<20)
	path := writeFile(t, "broken.stl", "this is not a mesh, in any format")

	res, err := p.Import(ctx, path, ingest.Target{NewName: "Broken"})
	if err != nil {
		t.Fatalf("Import malformed STL: %v", err)
	}
	if res.Format != "stl" {
		t.Errorf("format = %q, want stl", res.Format)
	}
	if sha := versionPreview(ctx, t, pool, res.VersionID); sha != nil {
		t.Errorf("malformed STL got preview %s, want NULL", *sha)
	}
}

// TestNonStlImportsHaveNoPreview pins that only STL imports render:
// a G-code import — the format the gcode tests exercise — leaves the
// version's preview NULL.
func TestNonStlImportsHaveNoPreview(t *testing.T) {
	ctx, pool, _, _, p := fixture(t, 1<<20)
	path := writeFile(t, "bracket.gcode", "G21\nG90\nM84\n")

	res, err := p.Import(ctx, path, ingest.Target{NewName: "Bracket"})
	if err != nil {
		t.Fatalf("Import gcode: %v", err)
	}
	if sha := versionPreview(ctx, t, pool, res.VersionID); sha != nil {
		t.Errorf("gcode import got preview %s, want NULL", *sha)
	}
}
