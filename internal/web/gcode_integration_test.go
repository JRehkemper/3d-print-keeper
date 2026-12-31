//go:build integration

// This file holds the detail-page G-code profile tests (issue 013): a
// model's G-code files render their extracted profile lines with NULLs
// marked "—", a file whose extraction stored nothing says so plainly,
// and non-G-code files render no profile at all. They run against a
// real scratch database and blob store (db.NewTestDB, the
// archiveHandler fixture of models_integration_test.go). Run them with
// `make test-integration`; when no server is reachable they skip with
// a clear message (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
)

// TestGcodeProfileOnDetailPage covers the display end to end: the
// extracted profile's fields appear on the model's detail page under
// the file, unknown fields are "—", a G-code file without a profile
// renders the "no profile" note, and a non-G-code file renders no
// profile line at all.
func TestGcodeProfileOnDetailPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	modelID := d.SeedModel(ctx, t, "Bracket")
	versionID := d.SeedVersion(ctx, t, modelID, 1, "first cut")

	// A G-code file with a full extracted profile.
	gcodeID, _ := d.SeedFile(ctx, t, versionID, "bracket.gcode", "gcode", "; header bytes")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, gcodeID, gcode.Profile{
		Slicer:           "PrusaSlicer",
		SlicerVersion:    "2.8.1",
		Printer:          "MK4S",
		Filament:         "PLA",
		NozzleDiameterMM: 0.4,
		LayerHeightMM:    0.2,
		EstPrintTime:     3*time.Hour + 12*time.Minute + 45*time.Second,
		FilamentLengthMM: 8422,
		LayerCount:       250,
	}); err != nil {
		t.Fatalf("UpsertExtractedProfile: %v", err)
	}

	// A G-code file whose extraction stored nothing (zero profile).
	emptyID, _ := d.SeedFile(ctx, t, versionID, "plain.gcode", "gcode", "; no metadata")
	if err := db.UpsertExtractedProfile(ctx, d.Pool, emptyID, gcode.Profile{}); err != nil {
		t.Fatalf("UpsertExtractedProfile(zero): %v", err)
	}

	// A G-code file with no profile row at all.
	_, _ = d.SeedFile(ctx, t, versionID, "bare.gcode", "gcode", "; whatever")

	// A non-G-code file: no profile machinery.
	_, _ = d.SeedFile(ctx, t, versionID, "bracket.stl", "stl", "solid bytes")

	rec := get(t, h, "/models/"+strconv.FormatInt(modelID, 10))
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// The full profile renders, field by field.
	for _, want := range []string{
		"Slicer: PrusaSlicer 2.8.1",
		"Printer: MK4S",
		"Material: PLA",
		"Nozzle: 0.4 mm",
		"Layer height: 0.2 mm",
		"Est. time: 3h12m45s",
		"Filament length: 8422 mm",
		"Layers: 250",
		"Source: extracted",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page lacks %q: %s", want, body)
		}
	}

	// The zero profile renders with every field marked unknown.
	if !strings.Contains(body, "Slicer: — · Printer: — · Material: — · Nozzle: — · Layer height: — · Est. time: — · Filament length: — · Layers: — · Source: extracted") {
		t.Errorf("zero profile did not render as all-dashes: %s", body)
	}

	// The profile-less G-code file says so plainly (templ escapes the
	// apostrophe, so match up to it).
	if !strings.Contains(body, "No G-code profile extracted from this file") {
		t.Errorf("profile-less file lacks its note: %s", body)
	}

	// The non-G-code file renders no profile line: the STL row exists,
	// but "Slicer:" appears exactly twice (the two G-code profiles).
	if !strings.Contains(body, "bracket.stl") {
		t.Errorf("STL file missing from the page: %s", body)
	}
	if n := strings.Count(body, "Slicer:"); n != 2 {
		t.Errorf("\"Slicer:\" appears %d times, want 2 (only G-code files render profiles)", n)
	}
}
