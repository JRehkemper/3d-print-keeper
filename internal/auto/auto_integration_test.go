//go:build integration

// This file holds the slice-automation integration tests (issue 42):
// they run against a real PostgreSQL through the shared TestDB fixture,
// with a fake slicer script standing in for a real one — real slicers
// are never test dependencies — and prove the acceptance criteria:
// new-version and create imports, oldest-wins name matching, per-file
// isolation on slicer failure, the empty-output gate, --no-create
// skipping, and the --model override. Run them with
// `make test-integration`; when no server is reachable they skip with
// a clear message (docs/GUIDELINES.md, "Testing").
package auto_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/auto"
	"github.com/jrehkemper/3d-print-keeper/internal/config"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
)

// fakeSlicer writes a fake slicer script and returns its path. The
// script takes the same shape as the real thing — input path, then
// output path — and writes canned gcode. A file named fail.stl makes
// it exit 1 with a complaint on stderr; empty.stl makes it exit 0
// without writing: the triggers for the failure and empty-output
// gates.
func fakeSlicer(t *testing.T) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-slicer")
	content := "#!/bin/sh\n" +
		"name=$(basename \"$1\")\n" +
		"case \"$name\" in\n" +
		"  fail.stl) echo \"fake slicer: boom\" >&2; exit 1 ;;\n" +
		"  empty.stl) exit 0 ;;\n" +
		"esac\n" +
		"printf 'GCODE from %s\\n' \"$name\" > \"$2\"\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatalf("write fake slicer: %v", err)
	}
	return script
}

// writeInputs creates the named files in dir with placeholder content.
func writeInputs(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("STL bytes of "+name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

// modelMention reports whether a result detail names the model with
// the given id — the trailing space keeps "model 1" from matching
// "model 12".
func modelMention(detail string, id int64) bool {
	return strings.Contains(detail, fmt.Sprintf("model %d ", id))
}

func TestAutoRun(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	pipe := ingest.New(d.Pool, d.Store, config.DefaultUploadMaxBytes)
	template := fakeSlicer(t) + " {input} {output}"

	t.Run("new version of the name-matched model", func(t *testing.T) {
		modelID := d.SeedModel(ctx, t, "bracket")
		dir := t.TempDir()
		writeInputs(t, dir, "bracket.stl", "notes.txt", "old.gcode")
		if err := os.Mkdir(filepath.Join(dir, "sub.stl"), 0o750); err != nil {
			t.Fatalf("mkdir sub.stl: %v", err)
		}

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(summary.Results) != 1 {
			t.Fatalf("Run processed %d files, want 1 (only .stl/.3mf inputs): %+v", len(summary.Results), summary.Results)
		}
		result := summary.Results[0]
		if result.Status != auto.StatusImported {
			t.Errorf("status = %q (%s), want %q", result.Status, result.Detail, auto.StatusImported)
		}
		if !modelMention(result.Detail, modelID) {
			t.Errorf("detail = %q, want it to name model %d", result.Detail, modelID)
		}
		versions, err := db.ListVersions(ctx, d.Pool, modelID)
		if err != nil || len(versions) != 1 {
			t.Errorf("versions of model %d = %d (err %v), want 1", modelID, len(versions), err)
		}
	})

	t.Run("creates the missing model", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "widget.stl")

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(summary.Results) != 1 {
			t.Fatalf("Run processed %d files, want 1", len(summary.Results))
		}
		result := summary.Results[0]
		if result.Status != auto.StatusCreated {
			t.Errorf("status = %q (%s), want %q", result.Status, result.Detail, auto.StatusCreated)
		}
		id, err := db.LookupModelByName(ctx, d.Pool, "widget")
		if err != nil || id == 0 {
			t.Errorf("LookupModelByName(widget) = %d, err %v; want the created model", id, err)
		}
		if !modelMention(result.Detail, id) {
			t.Errorf("detail = %q, want it to name the new model %d", result.Detail, id)
		}
	})

	t.Run("oldest wins on duplicate names", func(t *testing.T) {
		older := d.SeedModel(ctx, t, "dup")
		newer := d.SeedModel(ctx, t, "dup")
		if older >= newer {
			t.Fatalf("seeded ids %d, %d — expected older < newer", older, newer)
		}
		dir := t.TempDir()
		writeInputs(t, dir, "dup.stl")

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		result := summary.Results[0]
		if result.Status != auto.StatusImported {
			t.Errorf("status = %q (%s), want %q", result.Status, result.Detail, auto.StatusImported)
		}
		if !modelMention(result.Detail, older) || modelMention(result.Detail, newer) {
			t.Errorf("detail = %q, want the older model %d, not the newer %d", result.Detail, older, newer)
		}
	})

	t.Run("one failure does not stop the batch", func(t *testing.T) {
		// Seed the two models that should import cleanly, so the
		// batch exercises import-failure-import, not create.
		d.SeedModel(ctx, t, "aaa")
		d.SeedModel(ctx, t, "zzz")
		dir := t.TempDir()
		writeInputs(t, dir, "aaa.stl", "fail.stl", "zzz.stl")

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(summary.Results) != 3 {
			t.Fatalf("Run processed %d files, want 3", len(summary.Results))
		}
		byName := map[string]auto.Result{}
		for _, r := range summary.Results {
			byName[filepath.Base(r.Path)] = r
		}
		if got := byName["aaa.stl"]; got.Status != auto.StatusImported {
			t.Errorf("aaa.stl status = %q (%s), want %q", got.Status, got.Detail, auto.StatusImported)
		}
		if got := byName["fail.stl"]; got.Status != auto.StatusFailed || !strings.Contains(got.Detail, "boom") {
			t.Errorf("fail.stl result = %+v, want failed carrying the slicer complaint", got)
		}
		if got := byName["zzz.stl"]; got.Status != auto.StatusImported {
			t.Errorf("zzz.stl status = %q (%s), want %q", got.Status, got.Detail, auto.StatusImported)
		}
	})

	t.Run("empty output is refused", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "empty.stl")

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		result := summary.Results[0]
		if result.Status != auto.StatusFailed || !strings.Contains(result.Detail, "no output") {
			t.Errorf("result = %+v, want failed mentioning no output", result)
		}
	})

	t.Run("--no-create skips the unmatched", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "orphan.stl")

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template, NoCreate: true})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		result := summary.Results[0]
		if result.Status != auto.StatusSkipped {
			t.Errorf("status = %q (%s), want %q", result.Status, result.Detail, auto.StatusSkipped)
		}
		if _, err := db.LookupModelByName(ctx, d.Pool, "orphan"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("orphan model lookup = %v, want ErrNoRows — nothing may be created", err)
		}
	})

	t.Run("nothing to do", func(t *testing.T) {
		dir := t.TempDir()

		summary, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: template})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(summary.Results) != 0 {
			t.Errorf("empty dir produced %d results, want 0", len(summary.Results))
		}
	})

	t.Run("a malformed template fails before any work", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "anything.stl")

		_, err := auto.Run(ctx, d.Pool, pipe, dir, auto.Options{SliceCmd: "slicer {input}"})
		if err == nil || !strings.Contains(err.Error(), "{output}") {
			t.Errorf("Run with incomplete template = %v, want an error naming {output}", err)
		}
	})
}

func TestAutoProcessFile(t *testing.T) {
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	pipe := ingest.New(d.Pool, d.Store, config.DefaultUploadMaxBytes)
	template := fakeSlicer(t) + " {input} {output}"

	t.Run("--model overrides the name match", func(t *testing.T) {
		targetID := d.SeedModel(ctx, t, "target-model")
		dir := t.TempDir()
		writeInputs(t, dir, "other.stl")

		result := auto.ProcessFile(ctx, d.Pool, pipe, filepath.Join(dir, "other.stl"),
			auto.Options{SliceCmd: template, ModelID: targetID})
		if result.Status != auto.StatusImported {
			t.Errorf("status = %q (%s), want %q", result.Status, result.Detail, auto.StatusImported)
		}
		if !modelMention(result.Detail, targetID) {
			t.Errorf("detail = %q, want it to name model %d", result.Detail, targetID)
		}
		if _, err := db.LookupModelByName(ctx, d.Pool, "other"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("no model 'other' should have been created: %v", err)
		}
	})

	t.Run("a non-input is refused", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "already.gcode")

		result := auto.ProcessFile(ctx, d.Pool, pipe, filepath.Join(dir, "already.gcode"),
			auto.Options{SliceCmd: template})
		if result.Status != auto.StatusFailed || !strings.Contains(result.Detail, "not a slicer input") {
			t.Errorf("result = %+v, want failed mentioning not a slicer input", result)
		}
	})

	t.Run("a bad template is refused per file", func(t *testing.T) {
		dir := t.TempDir()
		writeInputs(t, dir, "thing.stl")

		result := auto.ProcessFile(ctx, d.Pool, pipe, filepath.Join(dir, "thing.stl"),
			auto.Options{SliceCmd: "slicer"})
		if result.Status != auto.StatusFailed || !strings.Contains(result.Detail, "template") {
			t.Errorf("result = %+v, want failed mentioning the template", result)
		}
	})
}
