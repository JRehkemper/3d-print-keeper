package preview

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"sort"
)

// The projection, shading, and fit constants. The view direction is
// (1,1,1): the classic isometric orientation, in which the three axes
// project 120° apart with equal lengths.
const (
	marginPx = 32 // blank border (px) the fit leaves around the mesh

	ambientFloor = 0.30 // shading floor: even a facet facing away keeps 30%
)

// The projection basis scales, computed once at init (the math package
// only pins Sqrt2 as a constant).
var (
	invSqrt2 = 1 / math.Sqrt(2) // u basis axis scale
	invSqrt6 = 1 / math.Sqrt(6) // v basis axis scale
	invSqrt3 = 1 / math.Sqrt(3) // unit view direction, per axis
)

// extent is the drawable span in pixels: the image size minus the
// margin on both sides.
const extent = Size - 2*marginPx

// project maps a 3D point to isometric screen coordinates: the
// orthographic projection along the (1,1,1) view direction, with basis
// a = (1,-1,0)/√2 (screen u) and b = (1,1,-2)/√6 (screen v). The
// renderer flips v when mapping to image rows, so +z points up on
// screen.
func project(p [3]float64) (u, v float64) {
	u = (p[0] - p[1]) * invSqrt2
	v = (p[0] + p[1] - 2*p[2]) * invSqrt6
	return
}

// faceNormal derives the facet's unit normal from its vertices: the
// normalized cross product of two edge vectors. The stored normal is
// ignored — exporters write zeros and flips — the derived one is exact
// for the triangle as stored. ok is false for a degenerate facet (the
// three vertices collinear or coincident): it has no normal and no
// area, and is skipped.
func faceNormal(t Triangle) (normal [3]float64, ok bool) {
	var p [3][3]float64
	for i := range 3 {
		for j := range 3 {
			p[i][j] = float64(t.Vertices[i][j])
		}
	}
	var e1, e2 [3]float64
	for i := range 3 {
		e1[i] = p[1][i] - p[0][i]
		e2[i] = p[2][i] - p[0][i]
	}
	var n [3]float64
	n[0] = e1[1]*e2[2] - e1[2]*e2[1]
	n[1] = e1[2]*e2[0] - e1[0]*e2[2]
	n[2] = e1[0]*e2[1] - e1[1]*e2[0]
	l := math.Sqrt(n[0]*n[0] + n[1]*n[1] + n[2]*n[2])
	if l < 1e-9 {
		return normal, false
	}
	return [3]float64{n[0] / l, n[1] / l, n[2] / l}, true
}

// facet is one triangle ready to paint: its projected corners (screen
// coordinates, before the fit), its shaded brightness, and the depth
// that orders the paint run.
type facet struct {
	corners    [3][2]float64
	brightness float64 // 0..1 gray level of the painted pixels
	depth      float64 // centroid's projection onto the view direction
}

// renderMesh rasterizes the mesh into a Size×Size transparent RGBA
// image. Facets are projected, sorted back-to-front by their centroid's
// depth along the view direction (the painter's algorithm), scaled to
// fill the drawable span around the margin (aspect preserved), and
// painted facet by facet with the face-normal shading. A mesh with no
// facets, no usable facets, or no projected extent is degenerate and
// refused.
func renderMesh(tris []Triangle) (*image.RGBA, error) {
	if len(tris) == 0 {
		return nil, fmt.Errorf("mesh has no facets")
	}

	var facets []facet
	uMin, vMin := math.MaxFloat64, math.MaxFloat64
	uMax, vMax := -math.MaxFloat64, -math.MaxFloat64
	for _, t := range tris {
		normal, ok := faceNormal(t)
		if !ok {
			continue // degenerate facet: no area, nothing to paint
		}
		var f facet
		var sum float64
		for j := range 3 {
			var p [3]float64
			for k := range 3 {
				p[k] = float64(t.Vertices[j][k])
			}
			u, v := project(p)
			f.corners[j] = [2]float64{u, v}
			sum += (p[0] + p[1] + p[2]) * invSqrt3
			if u < uMin {
				uMin = u
			}
			if u > uMax {
				uMax = u
			}
			if v < vMin {
				vMin = v
			}
			if v > vMax {
				vMax = v
			}
		}
		f.depth = sum / 3
		// Shading: light comes from the viewer's direction, so a facet's
		// brightness is |normal · view| — two-sided shading, which is
		// what a preview needs: no culling, every facet paints, and the
		// front ones overwrite the back ones.
		lum := math.Abs((normal[0] + normal[1] + normal[2]) * invSqrt3)
		f.brightness = ambientFloor + (1-ambientFloor)*lum
		facets = append(facets, f)
	}
	if len(facets) == 0 {
		return nil, fmt.Errorf("every facet is degenerate")
	}
	if uMax-uMin < 1e-6 || vMax-vMin < 1e-6 {
		return nil, fmt.Errorf("degenerate mesh (no projected extent)")
	}

	// The fit: scale the projected extent into the drawable span (aspect
	// preserved — the larger dimension fills), centered in the image.
	w, h := uMax-uMin, vMax-vMin
	scale := extent / math.Max(w, h)
	ox := marginPx + (extent-w*scale)/2
	oy := marginPx + (extent-h*scale)/2

	// Paint order: the viewer sits along +view, so a facet's depth is
	// its closeness to the viewer; the farthest (smallest depth) paints
	// first and nearer facets overwrite it.
	sort.Slice(facets, func(i, j int) bool { return facets[i].depth < facets[j].depth })

	img := image.NewRGBA(image.Rect(0, 0, Size, Size))
	for _, f := range facets {
		// Map the screen corners to image pixels: u maps to x, v flips
		// (image rows run downward, screen v upward, so +z points up).
		var px [3]float64
		var py [3]float64
		for j := range 3 {
			px[j] = ox + (f.corners[j][0]-uMin)*scale
			py[j] = oy + (vMax-f.corners[j][1])*scale
		}
		// The bounding box of the triangle's pixels, clamped to the image.
		x0 := clampInt(math.Floor(min3(px[0], px[1], px[2])), 0, Size-1)
		x1 := clampInt(math.Ceil(max3(px[0], px[1], px[2])), 0, Size-1)
		y0 := clampInt(math.Floor(min3(py[0], py[1], py[2])), 0, Size-1)
		y1 := clampInt(math.Ceil(max3(py[0], py[1], py[2])), 0, Size-1)

		gray := uint8(f.brightness * 255)
		col := color.RGBA{R: gray, G: gray, B: gray, A: 255}
		// Pixel centers inside the triangle get painted.
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				if inTriangle(float64(x)+0.5, float64(y)+0.5, [3][2]float64{{px[0], py[0]}, {px[1], py[1]}, {px[2], py[2]}}) {
					img.SetRGBA(x, y, col)
				}
			}
		}
	}
	return img, nil
}

// inTriangle reports whether the point lies inside the triangle (edges
// included): the three edge functions share a sign (zero allowed — a
// pixel exactly on an edge belongs to every facet touching it).
func inTriangle(x, y float64, p [3][2]float64) bool {
	var d [3]float64
	for i := range 3 {
		j := (i + 1) % 3
		d[i] = (p[j][0]-p[i][0])*(y-p[i][1]) - (p[j][1]-p[i][1])*(x-p[i][0])
	}
	pos := d[0] >= 0 && d[1] >= 0 && d[2] >= 0
	neg := d[0] <= 0 && d[1] <= 0 && d[2] <= 0
	return pos || neg
}

// clampInt bounds i to [lo, hi].
func clampInt(i float64, lo, hi int) int {
	if i < float64(lo) {
		return lo
	}
	if i > float64(hi) {
		return hi
	}
	return int(i)
}

func min3(a, b, c float64) float64 {
	return math.Min(a, math.Min(b, c))
}

func max3(a, b, c float64) float64 {
	return math.Max(a, math.Max(b, c))
}

// encodePNG writes img as a PNG stream into w.
func encodePNG(w io.Writer, img *image.RGBA) error {
	return png.Encode(w, img)
}
