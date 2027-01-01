package web

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// This file holds the model preview endpoint (issue 68): it streams the
// version's rendered preview image — the STL mesh rendered to PNG at
// import time. Like the file download endpoint, the stream is a plain
// io.Copy with no whole-file buffering, and the blob reader is closed
// when the handler returns.

// handleVersionPreview serves GET /api/v1/versions/{id}/preview (issue
// 68): the version's preview image, streamed as image/png. A non-numeric
// or non-positive id, a version that does not exist, a version without a
// preview (no STL, or a render that failed — the NULL state), or a blob
// gone from disk gets the 404 page; any other failure is a 500.
func handleVersionPreview(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}

		sha, err := db.GetVersionPreview(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get version preview", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Preview", InternalError())
		case sha == nil:
			// The version exists but has no preview — the same "nothing
			// to serve" answer as a missing row.
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		default:
			servePreviewBlob(w, r, deps, id, *sha)
		}
	}
}

// servePreviewBlob streams the preview blob sha256 to w as image/png.
// The blob is opened after the row lookup; a blob missing from disk (an
// archive inconsistency — blobs are never garbage-collected, ADR 0002)
// is logged loudly and answered 404, any other store error a 500.
func servePreviewBlob(w http.ResponseWriter, r *http.Request, deps Deps, versionID int64, sha256 string) {
	rc, err := deps.Store.Open(r.Context(), sha256)
	switch {
	case errors.Is(err, os.ErrNotExist):
		slog.Error("web: preview blob missing from the store", "version", versionID, "sha256", sha256, "error", err)
		renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
	case err != nil:
		slog.Error("web: open preview blob", "version", versionID, "sha256", sha256, "error", err)
		renderPage(w, r, http.StatusInternalServerError, "Preview", InternalError())
	default:
		defer func() { _ = rc.Close() }()

		// Inline, not a download: the endpoint exists for <img> tags. The
		// size is not on the version row and the blob row is not read here,
		// so the stream goes out chunked — browsers handle that fine for
		// images.
		w.Header().Set("Content-Type", "image/png")
		if _, err := io.Copy(w, rc); err != nil {
			// Headers are already on the wire; all that is left is to
			// log the truncated stream.
			slog.Error("web: stream preview blob", "version", versionID, "sha256", sha256, "error", err)
		}
	}
}

// versionPreviewURL builds the preview URL of version id (used by the
// detail page's per-version images and the search page's thumbnails).
// Machine-facing endpoints are versioned under /api/v1/ (ADR 0009).
func versionPreviewURL(id int64) string {
	return fmt.Sprintf("/api/v1/versions/%d/preview", id)
}
