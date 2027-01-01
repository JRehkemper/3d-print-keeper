//go:build integration

// This file holds the model preview integration tests (issue 68): the
// preview endpoint against a real scratch database and blob store, and
// the preview display on the detail page and the search page. They
// mirror models_integration_test.go's fixtures (archiveHandler, get).
// Run them with `make test-integration`; when no server is reachable
// they skip with a clear message (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestVersionPreviewEndpoint covers the preview route (issue 68): the
// endpoint streams the version's preview blob as image/png; a version
// without a preview, a version that does not exist, and a malformed id
// all get the 404 page.
func TestVersionPreviewEndpoint(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	id := d.SeedModel(ctx, t, "Preview Bracket")
	withPreview := d.SeedVersion(ctx, t, id, 1, "")
	const previewContent = "preview png bytes"
	d.SeedPreview(ctx, t, withPreview, previewContent)
	withoutPreview := d.SeedVersion(ctx, t, id, 2, "")

	t.Run("streams the preview blob", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/api/v1/versions/%d/preview", withPreview))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Result().Header.Get("Content-Type"); ct != "image/png" {
			t.Errorf("Content-Type = %q, want image/png", ct)
		}
		if got := rec.Body.String(); got != previewContent {
			t.Errorf("body = %q, want the seeded blob %q", got, previewContent)
		}
	})

	t.Run("version without a preview", func(t *testing.T) {
		rec := get(t, h, fmt.Sprintf("/api/v1/versions/%d/preview", withoutPreview))
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("version that does not exist", func(t *testing.T) {
		rec := get(t, h, "/api/v1/versions/999999/preview")
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("malformed id", func(t *testing.T) {
		for _, target := range []string{
			"/api/v1/versions/abc/preview",
			"/api/v1/versions/0/preview",
			"/api/v1/versions/-1/preview",
		} {
			rec := get(t, h, target)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET %s: status = %d, want 404", target, rec.Code)
			}
		}
	})
}

// TestDetailPageShowsPreviews covers the detail page's per-version
// images (issue 68): a version with a preview renders an img pointing
// at its preview endpoint; a version without one renders no image.
func TestDetailPageShowsPreviews(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	id := d.SeedModel(ctx, t, "Preview Bracket")
	withPreview := d.SeedVersion(ctx, t, id, 1, "")
	d.SeedPreview(ctx, t, withPreview, "preview png bytes")
	withoutPreview := d.SeedVersion(ctx, t, id, 2, "")

	rec := get(t, h, fmt.Sprintf("/models/%d", id))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	wantSrc := fmt.Sprintf("src=\"/api/v1/versions/%d/preview\"", withPreview)
	if !strings.Contains(body, wantSrc) {
		t.Errorf("body lacks the preview image for version %d: %s", withPreview, body)
	}
	unwantedSrc := fmt.Sprintf("src=\"/api/v1/versions/%d/preview\"", withoutPreview)
	if strings.Contains(body, unwantedSrc) {
		t.Errorf("body has a preview image for the preview-less version %d", withoutPreview)
	}
}

// TestSearchPageThumbnails covers the search page's thumbnails (issue
// 68): a result whose newest version has a preview renders the image
// linking to its preview endpoint; a result without a preview renders
// an empty cell. The thumbnail is the *newest* version with a preview:
// a preview-less head does not blank it.
func TestSearchPageThumbnails(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	withThumb := d.SeedModel(ctx, t, "Preview Bracket")
	thumbVersion := d.SeedVersion(ctx, t, withThumb, 1, "")
	d.SeedPreview(ctx, t, thumbVersion, "preview png bytes")
	// A preview-less head version: the thumbnail must stay.
	d.SeedVersion(ctx, t, withThumb, 2, "")

	withoutThumb := d.SeedModel(ctx, t, "Plain Bracket")
	d.SeedVersion(ctx, t, withoutThumb, 1, "")

	rec := get(t, h, "/search/?q=bracket")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	wantSrc := fmt.Sprintf("src=\"/api/v1/versions/%d/preview\"", thumbVersion)
	if !strings.Contains(body, wantSrc) {
		t.Errorf("body lacks the thumbnail for Preview Bracket: %s", body)
	}
	if !strings.Contains(body, "Preview of Preview Bracket") {
		t.Errorf("body lacks the thumbnail's alt text: %s", body)
	}
	// The preview-less model's row carries no image at all.
	if n := strings.Count(body, "<img"); n != 1 {
		t.Errorf("body has %d images, want exactly 1 (the thumbnail)", n)
	}
}
