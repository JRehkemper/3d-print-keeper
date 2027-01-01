//go:build integration

// This file holds the upload-route integration tests (issue 008): the
// new-model upload, the add-a-version upload, dedup on identical bytes,
// and the validation error paths, against a real scratch database and
// blob store (db.NewTestDB). Run them with `make test-integration`; when
// no server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

// uploadHandler returns a handler wired against a fresh scratch database,
// blob store, and an ingest pipeline capped at maxBytes (issue 008). The
// test owns their lifecycle (db.NewTestDB registers the cleanups). The
// multipart request helpers (multipartUpload, uploadFile, post) live in
// upload_routes_test.go, same package. Queue rides along: the model
// detail page the upload forms redirect back to reads the model's open
// print requests (issue 016).
func uploadHandler(t *testing.T, maxBytes int64) (http.Handler, *db.TestDB) {
	t.Helper()
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	return web.Handler(web.Deps{
		Pool:   d.Pool,
		Store:  d.Store,
		Ingest: ingest.New(d.Pool, d.Store, maxBytes),
		Queue:  queue.New(d.Pool),
		Static: testStaticFS(),
	}), d
}

// countRows returns the number of rows in table (test-local literal names).
func countRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestUploadNewModel covers the new-model upload end to end (issue 008):
// the POST creates model, version, and file rows through the ingest
// pipeline, redirects to the model detail (PRG), the detail page reflects
// the upload with its message, and the uploaded file downloads (issue
// 007's route).
func TestUploadNewModel(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	rec := post(t, h, multipartUpload(t, "/models/new",
		map[string]string{
			"name":        "Bracket",
			"description": "A printed bracket for the shelf.",
			"label":       "v1 — first pass",
		},
		[]uploadFile{
			{field: "files", filename: "bracket.stl", content: "solid bracket v1"},
			{field: "files", filename: "bracket_v2.stl", content: "solid bracket v2"},
		}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/models/") || !strings.Contains(loc, "?msg=") {
		t.Fatalf("redirect target = %q, want the new model's detail page with a message", loc)
	}

	// Follow the redirect: the detail page shows the model with its
	// description, both versions with their files, and the success message.
	rec2 := get(t, h, loc)
	if rec2.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", rec2.Code)
	}
	body := rec2.Body.String()
	for _, want := range []string{
		"Bracket",
		"A printed bracket for the shelf.",
		"v1 — first pass",
		"Version 1",
		"Version 2",
		"bracket.stl",
		"bracket_v2.stl",
		"2 files",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page after upload lacks %q: %s", want, body)
		}
	}

	// The rows: one model (with the description), two versions, two file
	// rows — created by the pipeline, one version per file (ADR 0002).
	var models, versions, files int64
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM model WHERE name = 'Bracket'`).Scan(&models); err != nil {
		t.Fatalf("count models: %v", err)
	}
	if err := d.Pool.QueryRow(ctx,
		`SELECT count(*) FROM model_version mv JOIN model m ON m.id = mv.model_id WHERE m.name = 'Bracket'`).Scan(&versions); err != nil {
		t.Fatalf("count versions: %v", err)
	}
	if err := d.Pool.QueryRow(ctx,
		`SELECT count(*) FROM file f JOIN model_version mv ON mv.id = f.version_id JOIN model m ON m.id = mv.model_id WHERE m.name = 'Bracket'`).Scan(&files); err != nil {
		t.Fatalf("count files: %v", err)
	}
	if models != 1 || versions != 2 || files != 2 {
		t.Errorf("rows = (models %d, versions %d, files %d), want (1, 2, 2)", models, versions, files)
	}
	var desc *string
	if err := d.Pool.QueryRow(ctx, `SELECT description FROM model WHERE name = 'Bracket'`).Scan(&desc); err != nil {
		t.Fatalf("read description: %v", err)
	}
	if desc == nil || *desc != "A printed bracket for the shelf." {
		t.Errorf("model description = %v, want %q", desc, "A printed bracket for the shelf.")
	}

	// The uploaded file downloads through the 007 route, under its
	// original name and with its exact bytes.
	var fileID int64
	if err := d.Pool.QueryRow(ctx,
		`SELECT f.id FROM file f
		 JOIN model_version mv ON mv.id = f.version_id
		 JOIN model m ON m.id = mv.model_id
		 WHERE m.name = 'Bracket' AND f.original_name = 'bracket.stl'`).Scan(&fileID); err != nil {
		t.Fatalf("find file id: %v", err)
	}
	rec3 := get(t, h, "/api/v1/files/"+strconv.FormatInt(fileID, 10)+"/download")
	if rec3.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200", rec3.Code)
	}
	if rec3.Body.String() != "solid bracket v1" {
		t.Errorf("downloaded content = %q, want %q", rec3.Body.String(), "solid bracket v1")
	}
}

// TestUploadDedup covers re-uploading identical bytes (issue 008, ADR
// 0002): two file parts with the same content land as two file rows in
// two versions but share exactly one blob.
func TestUploadDedup(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	rec := post(t, h, multipartUpload(t, "/models/new",
		map[string]string{"name": "Bracket"},
		[]uploadFile{
			{field: "files", filename: "bracket.stl", content: "identical bytes"},
			{field: "files", filename: "bracket_copy.stl", content: "identical bytes"},
		}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
	}

	var blobs int64
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM blob`).Scan(&blobs); err != nil {
		t.Fatalf("count blobs: %v", err)
	}
	var files int64
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM file`).Scan(&files); err != nil {
		t.Fatalf("count files: %v", err)
	}
	if blobs != 1 {
		t.Errorf("blobs = %d, want 1 (dedup, ADR 0002)", blobs)
	}
	if files != 2 {
		t.Errorf("files = %d, want 2 (one row per upload)", files)
	}
}

// TestUploadNewVersion covers adding a version to an existing model
// (issue 008): the form posts label, notes, and a file; the pipeline
// attaches it as the next version, and the detail page reflects it.
func TestUploadNewVersion(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	id := seedModel(ctx, t, d, "bracket", 1)
	target := fmt.Sprintf("/models/%d/versions/new", id)

	rec := post(t, h, multipartUpload(t, target,
		map[string]string{"label": "v2 — fixed overhang", "notes": "Printed at 50 mm/s."},
		[]uploadFile{{field: "files", filename: "bracket_v2.stl", content: "fixed overhang bytes"}}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, fmt.Sprintf("/models/%d", id)) || !strings.Contains(loc, "?msg=") {
		t.Fatalf("redirect target = %q, want the model's detail page with a message", loc)
	}

	// Follow the redirect target: the detail page shows the new version
	// with its label, notes, and file — plus the PRG message.
	rec2 := get(t, h, loc)
	body := rec2.Body.String()
	for _, want := range []string{"Version 2", "v2 — fixed overhang", "Printed at 50 mm/s.", "bracket_v2.stl", "Added 1 file"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page lacks %q: %s", want, body)
		}
	}

	// The version row: version_no 2, with the submitted label and notes.
	var versionNo int
	var label, notes *string
	if err := d.Pool.QueryRow(ctx,
		`SELECT mv.version_no, mv.label, mv.notes
		 FROM model_version mv JOIN model m ON m.id = mv.model_id
		 WHERE m.id = $1 AND mv.version_no = 2`, id).Scan(&versionNo, &label, &notes); err != nil {
		t.Fatalf("read new version: %v", err)
	}
	if versionNo != 2 {
		t.Errorf("version_no = %d, want 2", versionNo)
	}
	if label == nil || *label != "v2 — fixed overhang" {
		t.Errorf("version label = %v, want %q", label, "v2 — fixed overhang")
	}
	if notes == nil || *notes != "Printed at 50 mm/s." {
		t.Errorf("version notes = %v, want %q", notes, "Printed at 50 mm/s.")
	}
}

// TestUploadValidation covers the issue's error paths (issue 008): every
// failure re-renders with the error shown inline — none 500s, none leaves
// partial rows. Each case runs against a fresh scratch database.
func TestUploadValidation(t *testing.T) {
	tests := []struct {
		name     string
		maxBytes int64
		run      func(t *testing.T, h http.Handler, d *db.TestDB)
	}{
		{
			name:     "empty name",
			maxBytes: 1 << 20,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				rec := post(t, h, multipartUpload(t, "/models/new",
					map[string]string{},
					[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid"}}))
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
				}
				if !strings.Contains(rec.Body.String(), "A model name is required.") {
					t.Errorf("error not shown inline: %s", rec.Body.String())
				}
				if n := countRows(t.Context(), t, d.Pool, "model"); n != 0 {
					t.Errorf("models = %d, want 0 (no partial rows)", n)
				}
			},
		},
		{
			name:     "no files",
			maxBytes: 1 << 20,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				rec := post(t, h, multipartUpload(t, "/models/new",
					map[string]string{"name": "Bracket"}, nil))
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
				}
				if !strings.Contains(rec.Body.String(), "At least one file is required.") {
					t.Errorf("error not shown inline: %s", rec.Body.String())
				}
				if n := countRows(t.Context(), t, d.Pool, "model"); n != 0 {
					t.Errorf("models = %d, want 0 (no partial rows)", n)
				}
			},
		},
		{
			name:     "oversize file",
			maxBytes: 10,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				rec := post(t, h, multipartUpload(t, "/models/new",
					map[string]string{"name": "Bracket"},
					[]uploadFile{{field: "files", filename: "big.stl", content: strings.Repeat("x", 50)}}))
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
				}
				if !strings.Contains(rec.Body.String(), "exceeds") {
					t.Errorf("size-cap error not shown inline: %s", rec.Body.String())
				}
				// The cap is checked before the blob is stored: nothing
				// lands, not even the blob.
				if n := countRows(t.Context(), t, d.Pool, "model"); n != 0 {
					t.Errorf("models = %d, want 0", n)
				}
				if n := countRows(t.Context(), t, d.Pool, "blob"); n != 0 {
					t.Errorf("blobs = %d, want 0", n)
				}
			},
		},
		{
			name:     "not a multipart body",
			maxBytes: 1 << 20,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				req := httptest.NewRequest(http.MethodPost, "/models/new", strings.NewReader("name=Bracket"))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rec := post(t, h, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
				}
				if !strings.Contains(rec.Body.String(), "parse form") {
					t.Errorf("parse error not shown inline: %s", rec.Body.String())
				}
				if n := countRows(t.Context(), t, d.Pool, "model"); n != 0 {
					t.Errorf("models = %d, want 0", n)
				}
			},
		},
		{
			name:     "missing model",
			maxBytes: 1 << 20,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				target := "/models/999999/versions/new"
				if rec := get(t, h, target); rec.Code != http.StatusNotFound {
					t.Errorf("GET %s: status = %d, want 404", target, rec.Code)
				}
				rec := post(t, h, multipartUpload(t, target,
					map[string]string{"label": "v2"},
					[]uploadFile{{field: "files", filename: "bracket_v2.stl", content: "solid"}}))
				if rec.Code != http.StatusNotFound {
					t.Errorf("POST %s: status = %d, want 404", target, rec.Code)
				}
			},
		},
		{
			name:     "non-numeric model id",
			maxBytes: 1 << 20,
			run: func(t *testing.T, h http.Handler, d *db.TestDB) {
				target := "/models/abc/versions/new"
				if rec := get(t, h, target); rec.Code != http.StatusNotFound {
					t.Errorf("GET %s: status = %d, want 404", target, rec.Code)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, d := uploadHandler(t, tt.maxBytes)
			tt.run(t, h, d)
		})
	}
}
