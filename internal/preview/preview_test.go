package preview

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/png"
	"math"
	"strings"
	"testing"
)

// cubeFacets returns the twelve facets of the unit cube [0,1]³ — two
// triangles per face — as a mesh the parser and renderer can consume.
func cubeFacets() []Triangle {
	v := func(x, y, z float32) [3]float32 { return [3]float32{x, y, z} }
	var tris []Triangle
	add := func(a, b, c [3]float32) { tris = append(tris, Triangle{Vertices: [3][3]float32{a, b, c}}) }

	// bottom (z=0) and top (z=1)
	add(v(0, 0, 0), v(1, 1, 0), v(1, 0, 0))
	add(v(0, 0, 0), v(0, 1, 0), v(1, 1, 0))
	add(v(0, 0, 1), v(1, 0, 1), v(1, 1, 1))
	add(v(0, 0, 1), v(1, 1, 1), v(0, 1, 1))
	// front (y=0) and back (y=1)
	add(v(0, 0, 0), v(1, 0, 0), v(1, 0, 1))
	add(v(0, 0, 0), v(1, 0, 1), v(0, 0, 1))
	add(v(0, 1, 0), v(0, 1, 1), v(1, 1, 1))
	add(v(0, 1, 0), v(1, 1, 1), v(1, 1, 0))
	// left (x=0) and right (x=1)
	add(v(0, 0, 0), v(0, 0, 1), v(0, 1, 1))
	add(v(0, 0, 0), v(0, 1, 1), v(0, 1, 0))
	add(v(1, 0, 0), v(1, 1, 0), v(1, 1, 1))
	add(v(1, 0, 0), v(1, 1, 1), v(1, 0, 1))
	return tris
}

// binarySTL encodes tris as a binary STL: an 80-byte header, the facet
// count, and 50 bytes per facet (zero normal, three vertices, zero
// attribute count).
func binarySTL(tris []Triangle) []byte {
	var out bytes.Buffer
	out.Write(bytes.Repeat([]byte("-"), 80)) // the 80-byte header; contents are irrelevant
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], uint32(len(tris)))
	out.Write(count[:])
	for _, t := range tris {
		var normal [12]byte // the stored normal is zero; the parser skips it
		out.Write(normal[:])
		for _, p := range t.Vertices {
			for _, c := range p {
				var f [4]byte
				binary.LittleEndian.PutUint32(f[:], math.Float32bits(c))
				out.Write(f[:])
			}
		}
		var attr [2]byte
		out.Write(attr[:])
	}
	return out.Bytes()
}

// asciiSTL encodes tris as an ASCII STL.
func asciiSTL(tris []Triangle) []byte {
	var b strings.Builder
	b.WriteString("solid cube\n")
	for _, t := range tris {
		b.WriteString("  facet normal 0 0 0\n    outer loop\n")
		for _, p := range t.Vertices {
			fmt.Fprintf(&b, "      vertex %g %g %g\n", float64(p[0]), float64(p[1]), float64(p[2]))
		}
		b.WriteString("    endloop\n  endfacet\n")
	}
	b.WriteString("endsolid cube\n")
	return []byte(b.String())
}

// TestParseBinarySTL covers the binary parser: facet count and exact
// vertex values (including negatives and fractions, which must survive
// the float32 encoding unchanged).
func TestParseBinarySTL(t *testing.T) {
	tris := []Triangle{
		{Vertices: [3][3]float32{{0, 0, 0}, {1, 0.5, 0}, {0, 1, -2}}},
		{Vertices: [3][3]float32{{1, 1, 1}, {0, 0, 0}, {0.25, -0.5, 1}}},
	}
	got, err := parseSTL(binarySTL(tris))
	if err != nil {
		t.Fatalf("parseSTL: %v", err)
	}
	if len(got) != len(tris) {
		t.Fatalf("facet count = %d, want %d", len(got), len(tris))
	}
	for i := range tris {
		if got[i] != tris[i] {
			t.Errorf("facet %d = %+v, want %+v", i, got[i], tris[i])
		}
	}
}

// TestParseASCIISTL covers the ASCII parser: the same mesh in the other
// format parses to the same triangles (the values are exactly
// representable, so float32 round-trips cleanly).
func TestParseASCIISTL(t *testing.T) {
	tris := cubeFacets()
	got, err := parseSTL(asciiSTL(tris))
	if err != nil {
		t.Fatalf("parseSTL: %v", err)
	}
	if len(got) != len(tris) {
		t.Fatalf("facet count = %d, want %d", len(got), len(tris))
	}
	for i := range tris {
		if got[i] != tris[i] {
			t.Errorf("facet %d = %+v, want %+v", i, got[i], tris[i])
		}
	}
}

// TestParseRefusals covers the malformed-input paths: neither format,
// a truncated binary file, ASCII blocks with the wrong vertex count, a
// file ending mid-facet, an empty facet list, and non-finite
// coordinates in either format.
func TestParseRefusals(t *testing.T) {
	nan := math.Float32frombits(0x7fc00000) // a NaN float32
	tests := []struct {
		name string
		data []byte
	}{
		{"garbage, neither format", []byte("this is not a mesh at all, in any format")},
		{"truncated binary (count overruns the file)", truncatedBinary()},
		{"ascii facet closed with two vertices", []byte("solid x\nfacet normal 0 0 0\nouter loop\nvertex 0 0 0\nvertex 1 1 1\nendfacet\nendsolid x\n")},
		{"ascii file ends with an open facet", []byte("solid x\nfacet normal 0 0 0\nouter loop\nvertex 0 0 0\nvertex 1 1 1\nvertex 2 2 2\n")},
		{"ascii file without facets", []byte("solid empty\nendsolid empty\n")},
		{"ascii NaN coordinate", []byte("solid x\nfacet normal 0 0 0\nouter loop\nvertex 0 0 nan\nvertex 1 1 1\nvertex 2 2 2\nendfacet\nendsolid x\n")},
		{"binary NaN coordinate", binarySTLWithVertex(nan)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseSTL(tt.data); err == nil {
				t.Errorf("parseSTL: want error, got none")
			}
		})
	}
}

// truncatedBinary builds a binary STL whose facet count claims more
// facets than the file holds.
func truncatedBinary() []byte {
	var out bytes.Buffer
	out.Write(make([]byte, 80))
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], 2) // claims two facets
	out.Write(count[:])
	out.Write(make([]byte, 30)) // holds half of one facet
	return out.Bytes()
}

// binarySTLWithVertex builds a single-facet binary STL whose first
// coordinate is the given float32.
func binarySTLWithVertex(c float32) []byte {
	var out bytes.Buffer
	out.Write(make([]byte, 80))
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], 1)
	out.Write(count[:])
	out.Write(make([]byte, 12)) // zero normal
	var f [4]byte
	binary.LittleEndian.PutUint32(f[:], math.Float32bits(c))
	out.Write(f[:])
	out.Write(make([]byte, 32)) // remaining vertex floats
	out.Write(make([]byte, 2))  // attribute count
	return out.Bytes()
}

// TestProjectIsometric pins the projection's defining property: the
// three unit axes project to directions of equal length, 120° apart
// (pairwise cosines of -1/2), and the origin projects to the origin.
func TestProjectIsometric(t *testing.T) {
	ux, vx := project([3]float64{1, 0, 0})
	uy, vy := project([3]float64{0, 1, 0})
	uz, vz := project([3]float64{0, 0, 1})

	lx, ly, lz := math.Hypot(ux, vx), math.Hypot(uy, vy), math.Hypot(uz, vz)
	if math.Abs(lx-ly) > 1e-9 || math.Abs(ly-lz) > 1e-9 {
		t.Errorf("axis projection lengths = %v, %v, %v — not equal", lx, ly, lz)
	}

	dotXY := ux*uy + vx*vy
	dotYZ := uy*uz + vy*vz
	dotXZ := ux*uz + vx*vz
	for _, d := range []struct {
		name string
		dot  float64
		la   float64
		lb   float64
	}{
		{"x·y", dotXY, lx, ly},
		{"y·z", dotYZ, ly, lz},
		{"x·z", dotXZ, lx, lz},
	} {
		cos := d.dot / (d.la * d.lb)
		if math.Abs(cos+0.5) > 1e-9 {
			t.Errorf("cos(%s) = %v, want -1/2 (120° apart)", d.name, cos)
		}
	}

	ou, ov := project([3]float64{})
	if ou != 0 || ov != 0 {
		t.Errorf("origin projects to (%v, %v), want (0, 0)", ou, ov)
	}
}

// TestRenderCube covers the end-to-end render: the unit cube renders
// to a decodable PNG of the fixed size, with a substantial opaque
// silhouette (the cube fills its isometric footprint) and a transparent
// background (the image is not a solid rectangle).
func TestRenderCube(t *testing.T) {
	pngBytes, err := Render(bytes.NewReader(binarySTL(cubeFacets())))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if img.Bounds().Dx() != Size || img.Bounds().Dy() != Size {
		t.Errorf("bounds = %v, want %dx%d", img.Bounds(), Size, Size)
	}
	opaque := 0
	for y := range Size {
		for x := range Size {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0 {
				opaque++
			}
		}
	}
	if opaque == 0 {
		t.Error("render painted nothing")
	}
	if opaque >= Size*Size {
		t.Error("render painted the whole image — the background is not transparent")
	}
}

// TestRenderBinaryASCIIAgree pins the determinism the blob dedup
// relies on: the same mesh in either STL format renders to identical
// PNG bytes.
func TestRenderBinaryASCIIAgree(t *testing.T) {
	tris := cubeFacets()
	binPNG, err := Render(bytes.NewReader(binarySTL(tris)))
	if err != nil {
		t.Fatalf("Render binary: %v", err)
	}
	ascPNG, err := Render(bytes.NewReader(asciiSTL(tris)))
	if err != nil {
		t.Fatalf("Render ascii: %v", err)
	}
	if !bytes.Equal(binPNG, ascPNG) {
		t.Error("binary and ASCII renders of the same mesh differ")
	}
}

// TestRenderRefusals covers the render's refusal paths: input that is
// not a mesh, a mesh with no facets, and a mesh with no projected
// extent (every vertex coincident — degenerate by construction).
func TestRenderRefusals(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{"not a mesh", []byte("definitely not an STL file")},
		{"no facets", []byte("solid empty\nendsolid empty\n")},
		{"degenerate mesh", binarySTL([]Triangle{
			{Vertices: [3][3]float32{{1, 1, 1}, {1, 1, 1}, {1, 1, 1}}},
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Render(bytes.NewReader(tt.data)); err == nil {
				t.Errorf("Render: want error, got none")
			}
		})
	}
}
