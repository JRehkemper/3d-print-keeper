package gcode

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestExtractGoldenSamples runs Extract over the anonymized real-world
// samples in testdata/ — one per supported dialect plus a generic and a
// truncated file — and compares the extracted profile field by field.
func TestExtractGoldenSamples(t *testing.T) {
	tests := []struct {
		name string
		path string
		want Profile
	}{
		{
			name: "prusaslicer",
			path: "testdata/prusa.gcode",
			want: Profile{
				Slicer:           "PrusaSlicer",
				SlicerVersion:    "2.8.1",
				Printer:          "MK4S",
				Filament:         "PLA",
				NozzleDiameterMM: 0.4,
				LayerHeightMM:    0.2,
				EstPrintTime:     3*time.Hour + 12*time.Minute + 45*time.Second,
				FilamentLengthMM: 8422, // 8421.55mm rounded to whole mm
			},
		},
		{
			name: "orcaslicer",
			path: "testdata/orca.gcode",
			want: Profile{
				Slicer:           "OrcaSlicer",
				SlicerVersion:    "2.2.0",
				Printer:          "Bambu Lab X1 Carbon",
				Filament:         "PETG",
				NozzleDiameterMM: 0.4,
				LayerHeightMM:    0.2,
				EstPrintTime:     5*time.Hour + 4*time.Minute + 10*time.Second,
				FilamentLengthMM: 12034, // 12033.7mm rounded to whole mm
			},
		},
		{
			name: "cura",
			path: "testdata/cura.gcode",
			want: Profile{
				Slicer:           "Cura",
				SlicerVersion:    "15.04_03",
				Printer:          "Creality Ender-3",
				LayerHeightMM:    0.2,
				EstPrintTime:     1831 * time.Second,
				FilamentLengthMM: 4000, // 2.5m + 1.5m across two extruders
				// NozzleDiameterMM and Filament stay zero: the Marlin
				// flavour does not expose them.
			},
		},
		{
			name: "comment-free",
			path: "testdata/commentfree.gcode",
			want: Profile{}, // toolpath only: every field stays zero
		},
		{
			name: "generic",
			path: "testdata/generic.gcode",
			want: Profile{
				// The slicer is unknown, but the well-known keys still
				// match (best effort).
				NozzleDiameterMM: 0.4,
				LayerHeightMM:    0.2,
				LayerCount:       250,
				EstPrintTime:     time.Hour + 15*time.Minute,
			},
		},
		{
			name: "truncated",
			path: "testdata/truncated.gcode",
			want: Profile{
				Slicer:        "PrusaSlicer",
				SlicerVersion: "2.8.1",
				Printer:       "MK4S",
				// The header was cut off mid-way; everything after the
				// cut stays zero — and there is no error.
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := os.Open(tt.path)
			if err != nil {
				t.Fatalf("open %s: %v", tt.path, err)
			}
			t.Cleanup(func() {
				if err := f.Close(); err != nil {
					t.Errorf("close %s: %v", tt.path, err)
				}
			})

			got, err := Extract(context.Background(), f)
			if err != nil {
				t.Fatalf("Extract(%s): %v", tt.path, err)
			}
			if got != tt.want {
				t.Errorf("Extract(%s) = %+v, want %+v", tt.path, got, tt.want)
			}
		})
	}
}

// countingReader counts the bytes it was asked to deliver, so tests can
// verify Extract does not read past the head size.
type countingReader struct {
	r    strings.Reader
	read int
}

// Read implements io.Reader, counting the bytes delivered.
func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.read += n
	return n, err
}

// errReader fails on the first Read with a fixed error.
type errReader struct{ err error }

// Read implements io.Reader, always failing with r.err.
func (er errReader) Read([]byte) (int, error) { return 0, er.err }

// cancelReader cancels ctx after the first successful Read, simulating a
// cancellation mid-stream.
type cancelReader struct {
	r      strings.Reader
	cancel context.CancelFunc
}

// Read implements io.Reader, cancelling after the first read.
func (cr *cancelReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.cancel()
	return n, err
}

// TestExtractHeadSizeLimit checks that Extract stops at the head size:
// metadata beyond the limit is not seen, and the underlying reader is
// never read past it — both with the default 64 KiB and with a larger
// option.
func TestExtractHeadSizeLimit(t *testing.T) {
	// ~75 KiB of padding, then the only metadata line in the file.
	content := strings.Repeat("; padding line\n", 5000) + "; nozzle_diameter = 0.4\n"

	tests := []struct {
		name        string
		opts        []Option
		wantNozzle  float64
		wantReadMax int // bytes the underlying reader may deliver
	}{
		{
			name:        "default head misses metadata beyond 64 KiB",
			opts:        nil,
			wantNozzle:  0,
			wantReadMax: DefaultHeadSize,
		},
		{
			name:        "larger head reaches the metadata",
			opts:        []Option{WithHeadSize(len(content))},
			wantNozzle:  0.4,
			wantReadMax: len(content),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cr := &countingReader{r: *strings.NewReader(content)}
			got, err := Extract(context.Background(), cr, tt.opts...)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got.NozzleDiameterMM != tt.wantNozzle {
				t.Errorf("NozzleDiameterMM = %v, want %v", got.NozzleDiameterMM, tt.wantNozzle)
			}
			if cr.read > tt.wantReadMax {
				t.Errorf("read %d bytes, want at most %d", cr.read, tt.wantReadMax)
			}
		})
	}
}

// TestExtractErrors covers the three error paths: reader I/O errors,
// cancelled contexts, and invalid options. Everything else must never
// error (see TestExtractTolerant).
func TestExtractErrors(t *testing.T) {
	errBoom := errors.New("disk on fire")

	tests := []struct {
		name  string
		ctx   context.Context
		r     func() (reader interface{ Read([]byte) (int, error) })
		opts  []Option
		check func(*testing.T, error)
	}{
		{
			name: "reader error",
			ctx:  context.Background(),
			r:    func() interface{ Read([]byte) (int, error) } { return errReader{errBoom} },
			check: func(t *testing.T, err error) {
				if !errors.Is(err, errBoom) {
					t.Errorf("error %v does not wrap the reader error", err)
				}
				if !strings.Contains(err.Error(), "read head") {
					t.Errorf("error %v lacks read-head context", err)
				}
			},
		},
		{
			name: "context cancelled before extract",
			ctx:  func() context.Context { ctx, cancel := context.WithCancel(context.Background()); cancel(); return ctx }(),
			r:    func() interface{ Read([]byte) (int, error) } { return strings.NewReader("; nozzle_diameter = 0.4") },
			check: func(t *testing.T, err error) {
				if !errors.Is(err, context.Canceled) {
					t.Errorf("error %v does not wrap context.Canceled", err)
				}
			},
		},
		{
			name: "zero head size",
			ctx:  context.Background(),
			r:    func() interface{ Read([]byte) (int, error) } { return strings.NewReader("") },
			opts: []Option{WithHeadSize(0)},
			check: func(t *testing.T, err error) {
				if err == nil || !strings.Contains(err.Error(), "head size") {
					t.Errorf("error = %v, want a head-size complaint", err)
				}
			},
		},
		{
			name: "negative head size",
			ctx:  context.Background(),
			r:    func() interface{ Read([]byte) (int, error) } { return strings.NewReader("") },
			opts: []Option{WithHeadSize(-5)},
			check: func(t *testing.T, err error) {
				if err == nil || !strings.Contains(err.Error(), "head size") {
					t.Errorf("error = %v, want a head-size complaint", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Extract(tt.ctx, tt.r(), tt.opts...)
			if err == nil {
				t.Fatal("Extract succeeded, want an error")
			}
			tt.check(t, err)
		})
	}
}

// TestExtractCancelledMidRead checks that a context cancelled while the
// head is being read aborts the extract with a wrapped error — the
// reader and Extract must share the same context for this to bite.
func TestExtractCancelledMidRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cr := &cancelReader{
		r:      *strings.NewReader("; nozzle_diameter = 0.4\n"),
		cancel: cancel,
	}

	_, err := Extract(ctx, cr)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want a wrapped context.Canceled", err)
	}
}

// TestExtractTolerant checks that malformed, truncated, or comment-free
// input yields zero-valued fields and no error — only I/O, cancellation,
// and bad options error (TestExtractErrors).
func TestExtractTolerant(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Profile
	}{
		{
			name: "empty input",
			in:   "",
			want: Profile{},
		},
		{
			name: "no comments at all",
			in:   "G21\nG90\nM83\nG1 X10 Y10\n",
			want: Profile{},
		},
		{
			name: "malformed values",
			in:   "; nozzle_diameter = abc\n; layer_height = ??\n; estimated printing time = soon\n",
			want: Profile{},
		},
		{
			name: "truncated mid-line",
			in:   "; generated by PrusaSlicer 2.8\n; filament_t",
			want: Profile{},
		},
		{
			name: "CRLF line endings",
			in:   "; generated by PrusaSlicer 2.8.1 on 2026-11-02 at 14:33:21 UTC\r\n; nozzle_diameter = 0.4\r\n",
			want: Profile{Slicer: "PrusaSlicer", SlicerVersion: "2.8.1", NozzleDiameterMM: 0.4},
		},
		{
			name: "UTF-8 BOM before the first comment",
			in:   "\xEF\xBB\xBF; generated by PrusaSlicer 2.8.1 on 2026-11-02 at 14:33:21 UTC\n",
			want: Profile{Slicer: "PrusaSlicer", SlicerVersion: "2.8.1"},
		},
		{
			name: "version with build-platform suffix",
			in:   "; generated by PrusaSlicer 2.8.1+linux64 on 2026-11-02 at 14:33:21 UTC\n",
			want: Profile{Slicer: "PrusaSlicer", SlicerVersion: "2.8.1"},
		},
		{
			name: "duplicate keys: first occurrence wins",
			in:   "; nozzle_diameter = 0.4\n; nozzle_diameter = 0.3\n",
			want: Profile{NozzleDiameterMM: 0.4},
		},
		{
			name: "cura volumetric flavour is volume, not length",
			in:   ";Generated by Cura 15.04_03\n;Filament used: 687.5mm3\n",
			want: Profile{Slicer: "Cura", SlicerVersion: "15.04_03"},
		},
		{
			name: "ulti gcode nozzle size",
			in:   ";NOZZLE_DIAMETER:0.4\n",
			want: Profile{NozzleDiameterMM: 0.4},
		},
		{
			name: "cura steam engine version line",
			in:   ";Cura_SteamEngine version 5.9.0\n",
			want: Profile{Slicer: "Cura", SlicerVersion: "5.9.0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Extract(context.Background(), strings.NewReader(tt.in))
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got != tt.want {
				t.Errorf("Extract = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestParseHumanDuration checks the "3h 12m 45s" grammar slicers use for
// print-time estimates.
func TestParseHumanDuration(t *testing.T) {
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"3h 12m 45s", 3*time.Hour + 12*time.Minute + 45*time.Second},
		{"1d 2h", 26 * time.Hour},
		{"45m", 45 * time.Minute},
		{"10s", 10 * time.Second},
		{"1h30m", 90 * time.Minute}, // no spaces
		{"2.5h", 2*time.Hour + 30*time.Minute},
		{"garbage", 0},
		{"", 0},
		{"3h soon", 3 * time.Hour}, // valid tokens survive, the rest is ignored
	}

	for _, tt := range tests {
		if got := parseHumanDuration(tt.in); got != tt.want {
			t.Errorf("parseHumanDuration(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

// TestSumCuraFilament checks Cura's per-extruder metre lengths are
// summed and converted to mm, and that volume values (mm3) are skipped.
func TestSumCuraFilament(t *testing.T) {
	tests := []struct {
		in   string
		want float64
	}{
		{"2.5m,1.5m", 4000},
		{"1.23m", 1230},
		{"687.5mm3", 0}, // volume, not length
		{"", 0},
		{"n/a", 0},
	}

	for _, tt := range tests {
		if got := sumCuraFilament(tt.in); got != tt.want {
			t.Errorf("sumCuraFilament(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

// TestNormalizeSlicer checks the slicer-name normalization (only Cura
// variants need it; everything else is reported verbatim).
func TestNormalizeSlicer(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"Cura_SteamEngine", "Cura"},
		{"Ultimaker Cura", "Cura"},
		{"cura", "Cura"},
		{"PrusaSlicer", "PrusaSlicer"},
		{"OrcaSlicer", "OrcaSlicer"},
		{"Slic3r", "Slic3r"},
	}

	for _, tt := range tests {
		if got := normalizeSlicer(tt.in); got != tt.want {
			t.Errorf("normalizeSlicer(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestCleanVersion checks the build-platform suffix stripping.
func TestCleanVersion(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"2.8.1+linux64", "2.8.1"},
		{"2.7.0-alpha1+linux-x86_64", "2.7.0-alpha1"},
		{"2.7.0-alpha1", "2.7.0-alpha1"},
		{"5.9.0", "5.9.0"},
		{"15.04_03", "15.04_03"},
	}

	for _, tt := range tests {
		if got := cleanVersion(tt.in); got != tt.want {
			t.Errorf("cleanVersion(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
