package preview

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Triangle is one mesh facet: three vertices in 3D space. The facet's
// stored normal is deliberately not kept — exporters frequently write
// zero or flipped normals, and the renderer derives the normal from
// the vertices, which is exact for the triangle as stored.
type Triangle struct {
	Vertices [3][3]float32
}

// parseSTL parses the STL mesh in data — binary or ASCII, the two
// formats the archive seeds (migration 0002). The format is detected
// by size, the standard discriminator: a binary STL's facet count
// (uint32 at offset 80) must account for exactly the remaining bytes
// (84 + count*50 == len(data)). An ASCII file does not satisfy that
// equation, so the size check decides without parsing either format
// twice. Anything that is neither is refused.
func parseSTL(data []byte) ([]Triangle, error) {
	const binaryHeader = 84 // 80-byte header + the uint32 facet count
	if len(data) >= binaryHeader {
		count := binary.LittleEndian.Uint32(data[80:84])
		if int64(binaryHeader)+int64(count)*50 == int64(len(data)) {
			return parseBinarySTL(data)
		}
	}
	return parseASCIISTL(data)
}

// parseBinarySTL parses a binary STL: 80 header bytes, a uint32 facet
// count, then count facets of 50 bytes each — a 12-byte normal (skipped;
// see Triangle), three vertices of three little-endian float32s each,
// and a uint16 attribute count. Every coordinate is checked finite, so
// a corrupt file cannot smuggle NaNs into the renderer.
func parseBinarySTL(data []byte) ([]Triangle, error) {
	count := int(binary.LittleEndian.Uint32(data[80:84]))
	if count == 0 {
		return nil, fmt.Errorf("binary file holds no facets")
	}
	tris := make([]Triangle, 0, count)
	off := 84
	for i := range count {
		var v [3][3]float32
		for j := range 3 {
			base := off + 12 + j*12 // one float32 per coordinate
			for k := range 3 {
				v[j][k] = float32fromLE(data[base+k*4 : base+k*4+4])
			}
		}
		for _, p := range v {
			for _, c := range p {
				if math.IsNaN(float64(c)) || math.IsInf(float64(c), 0) {
					return nil, fmt.Errorf("facet %d has a non-finite coordinate", i)
				}
			}
		}
		off += 50 // 12 normal + 36 vertex + 2 attribute bytes
		tris = append(tris, Triangle{Vertices: v})
	}
	return tris, nil
}

// parseASCIISTL parses an ASCII STL: the file opens with "solid" and
// holds facet blocks of "facet normal" / "outer loop" / three "vertex"
// lines / "endloop" / "endfacet", closed by "endsolid". Keywords are
// matched case-insensitively (exporters vary); the normal values are
// skipped like the binary ones. A facet with anything but three
// vertices, a file that ends with an open facet, or a file with no
// facets at all is malformed.
func parseASCIISTL(data []byte) ([]Triangle, error) {
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 {
		return nil, fmt.Errorf("empty input")
	}
	if kw := strings.ToLower(fields0(lines[0])); kw != "solid" {
		return nil, fmt.Errorf("not an ASCII STL (first line starts %q)", excerpt(lines[0]))
	}

	var tris []Triangle
	var current [3][3]float32
	nv := 0 // vertices of the facet being read
	for _, line := range lines {
		f := fields(line)
		if len(f) == 0 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "facet":
			// A facet's normal fields follow; they are skipped. A new
			// facet while one is open means the old one never closed.
			if nv > 0 {
				return nil, fmt.Errorf("facet with %d vertices never closed", nv)
			}
		case "vertex":
			if len(f) < 4 {
				return nil, fmt.Errorf("vertex line has %d fields, want 4", len(f))
			}
			if nv >= 3 {
				return nil, fmt.Errorf("facet has more than three vertices")
			}
			var p [3]float32
			for k := 1; k <= 3; k++ {
				c, err := strconv.ParseFloat(f[k], 32)
				if err != nil {
					return nil, fmt.Errorf("vertex coordinate %d: %w", k, err)
				}
				if math.IsNaN(c) || math.IsInf(c, 0) {
					return nil, fmt.Errorf("facet %d has a non-finite coordinate", len(tris))
				}
				p[k-1] = float32(c) // ParseFloat(…, 32) parses at float32 precision, returns float64
			}
			current[nv] = p
			nv++
		case "endfacet":
			if nv != 3 {
				return nil, fmt.Errorf("facet closed with %d vertices, want 3", nv)
			}
			tris = append(tris, Triangle{Vertices: current})
			current = [3][3]float32{}
			nv = 0
		case "outer", "endloop", "endsolid":
			// Structural keywords ("outer loop" arrives as two fields);
			// nothing to do — "endsolid" ends the file, and the open-facet
			// check below catches a premature one.
		}
	}
	if nv > 0 {
		return nil, fmt.Errorf("file ended with an open facet (%d vertices)", nv)
	}
	if len(tris) == 0 {
		return nil, fmt.Errorf("no facets in file")
	}
	return tris, nil
}

// fields splits a line into whitespace-separated fields.
func fields(line string) []string {
	return strings.Fields(line)
}

// fields0 returns the first field of a line ("solid <name>" ⇒ "solid";
// an empty line ⇒ "").
func fields0(line string) string {
	f := fields(line)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// excerpt returns a display-safe excerpt of a line for error messages.
func excerpt(line string) string {
	if len(line) > 40 {
		line = line[:40] + "…"
	}
	return line
}

// float32fromLE decodes four little-endian bytes as an IEEE 754
// float32 — the binary STL's coordinate encoding.
func float32fromLE(b []byte) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(b))
}
