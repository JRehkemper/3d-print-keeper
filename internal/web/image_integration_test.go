//go:build integration

// This file holds the image-upload integration test (issue 70): the
// acceptance criteria end to end — a .png/.jpg upload through the
// existing form stores with format 'image', the download endpoint serves
// the blob with the image's content type, the detail page groups the
// images into their own section, and an identical re-upload stays
// idempotent (one blob, dedup — the ingest's documented behavior). It
// mirrors upload_integration_test.go's fixtures (uploadHandler and the
// multipart helpers). Run them with `make test-integration`; when no
// server is reachable it skips with a clear message (docs/GUIDELINES.md,
// "Testing").
package web_test

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// TestImageUpload covers issue 70's acceptance criteria end to end.
func TestImageUpload(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	// A small, valid PNG — the upload's payload. The .jpg carries the
	// same bytes under a .jpg name: storage keys on the extension's
	// format, not the content, and the content type follows the
	// extension (issue 70's scope: no image validation beyond the
	// format check).
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode test PNG: %v", err)
	}
	pngBytes := pngBuf.String()

	rec := post(t, h, multipartUpload(t, "/models/new",
		map[string]string{"name": "Photo Bracket"},
		[]uploadFile{
			{field: "files", filename: "photo.png", content: pngBytes},
			{field: "files", filename: "photo.jpg", content: pngBytes},
		}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
	}
	loc := rec.Header().Get("Location")
	first, _, _ := strings.Cut(strings.TrimPrefix(loc, "/models/"), "?")
	modelID, err := strconv.ParseInt(first, 10, 64)
	if err != nil || modelID <= 0 {
		t.Fatalf("redirect target %q carries no model id", loc)
	}

	// Both files landed with format 'image'; remember their ids.
	ids := map[string]int64{}
	rows, err := d.Pool.Query(ctx, `SELECT id, original_name, format FROM file WHERE version_id IN (SELECT id FROM model_version WHERE model_id = $1)`, modelID)
	if err != nil {
		t.Fatalf("query files: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, format string
		if err := rows.Scan(&id, &name, &format); err != nil {
			t.Fatalf("scan file: %v", err)
		}
		ids[name] = id
		if format != "image" {
			t.Errorf("file %q format = %q, want image", name, format)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate files: %v", err)
	}
	if len(ids) != 2 || ids["photo.png"] == 0 || ids["photo.jpg"] == 0 {
		t.Fatalf("file rows = %v, want photo.png and photo.jpg", ids)
	}

	// The download endpoint serves each blob with its image's content
	// type — and the blob's bytes.
	for _, tt := range []struct {
		name string
		want string
	}{
		{"photo.png", "image/png"},
		{"photo.jpg", "image/jpeg"},
	} {
		rec := get(t, h, "/api/v1/files/"+strconv.FormatInt(ids[tt.name], 10)+"/download")
		if rec.Code != http.StatusOK {
			t.Fatalf("download %s: status = %d, want 200", tt.name, rec.Code)
		}
		if ct := rec.Result().Header.Get("Content-Type"); ct != tt.want {
			t.Errorf("download %s: Content-Type = %q, want %q", tt.name, ct, tt.want)
		}
		if rec.Body.String() != pngBytes {
			t.Errorf("download %s: body = %q, want the uploaded bytes", tt.name, rec.Body.String())
		}
	}

	// The detail page groups the images into their own section: one
	// thumbnail per image, pointing at the download endpoint (whose
	// content type drives the rendering).
	rec = get(t, h, "/models/"+strconv.FormatInt(modelID, 10))
	body := rec.Body.String()
	for _, name := range []string{"photo.png", "photo.jpg"} {
		if !strings.Contains(body, `src="/api/v1/files/`+strconv.FormatInt(ids[name], 10)+`/download"`) {
			t.Errorf("detail page lacks the thumbnail for %s: %s", name, body)
		}
		if !strings.Contains(body, `alt="`+name+`"`) {
			t.Errorf("detail page's thumbnail for %s lacks its alt text", name)
		}
	}
	if strings.Contains(body, "No images attached yet.") {
		t.Error("detail page shows the empty-images placeholder despite two uploads")
	}

	// Identical re-upload: one blob, a new file row (the ingest's
	// documented dedup behavior — issue 70's acceptance criterion).
	rec = post(t, h, multipartUpload(t, "/models/"+strconv.FormatInt(modelID, 10)+"/versions/new",
		map[string]string{"label": "same photo again"},
		[]uploadFile{{field: "files", filename: "photo.png", content: pngBytes}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("re-upload: status = %d, want 303", rec.Code)
	}
	var blobs, files int64
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM blob`).Scan(&blobs); err != nil {
		t.Fatalf("count blobs: %v", err)
	}
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM file`).Scan(&files); err != nil {
		t.Fatalf("count files: %v", err)
	}
	if blobs != 1 {
		t.Errorf("blob rows = %d after an identical re-upload, want 1 (dedup)", blobs)
	}
	if files != 3 {
		t.Errorf("file rows = %d after the re-upload, want 3", files)
	}
}
