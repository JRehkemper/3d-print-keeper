package web

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/client"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// This file holds the file download endpoint (issue 007): it streams the
// file's blob under its original filename. The stream is a plain io.Copy —
// no whole-file buffering (the issue's note) — and the blob reader is
// closed when the handler returns.

// downloadContentTypes maps a file_format name to the Content-Type the
// download endpoint serves (issue 007). Only formats whose type is
// unambiguous are mapped; everything else (binary meshes, unknown) falls
// back to application/octet-stream below. The Content-Disposition is what
// makes the response a download regardless of type.
var downloadContentTypes = map[string]string{
	"gcode": "text/plain; charset=utf-8", // sliced printer instructions are text
	"obj":   "text/plain; charset=utf-8", // Wavefront OBJ is ASCII
	"step":  "text/plain; charset=utf-8", // ISO 10303-21 STEP is ASCII
	"stp":   "text/plain; charset=utf-8",
	"3mf":   "application/zip", // 3MF is a ZIP container
}

// defaultDownloadContentType is served for formats without a confident
// mapping (stl, ply, off, amf, unknown).
const defaultDownloadContentType = "application/octet-stream"

// imageContentTypes maps image extensions to their Content-Type. The
// 'image' format (issue 70) covers several image types, so its content
// type is derived from the file's extension within the format; an
// extension outside the map falls back to octet-stream below.
var imageContentTypes = map[string]string{
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"gif":  "image/gif",
	"webp": "image/webp",
}

// handleFileDownload serves GET /api/v1/files/{id}/download (issue 007): the
// file's blob, streamed under its original filename. A non-numeric or
// missing id, a file row that does not exist, or a blob gone from disk
// gets the 404 page; any other store failure is a 500.
func handleFileDownload(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}

		f, err := db.GetFile(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get file", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Download", InternalError())
		default:
			downloadFile(w, r, deps, f)
		}
	}
}

// downloadFile streams file f's blob to w with download headers. The blob
// is opened after the row lookup; a blob missing from disk (an archive
// inconsistency — blobs are never garbage-collected, ADR 0002) is logged
// loudly and answered 404, any other store error a 500.
func downloadFile(w http.ResponseWriter, r *http.Request, deps Deps, f db.File) {
	rc, err := deps.Store.Open(r.Context(), f.BlobSHA256)
	switch {
	case errors.Is(err, os.ErrNotExist):
		slog.Error("web: blob missing from the store", "file", f.ID, "sha256", f.BlobSHA256, "error", err)
		renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
	case err != nil:
		slog.Error("web: open blob", "file", f.ID, "sha256", f.BlobSHA256, "error", err)
		renderPage(w, r, http.StatusInternalServerError, "Download", InternalError())
	default:
		defer func() { _ = rc.Close() }()

		w.Header().Set("Content-Disposition", contentDisposition(f.OriginalName))
		w.Header().Set("Content-Type", downloadContentType(f.Format, f.OriginalName))
		// The row knows the size — telling the browser up front lets it
		// show download progress.
		w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))

		if _, err := io.Copy(w, rc); err != nil {
			// Headers are already on the wire; all that is left is to
			// log the truncated stream.
			slog.Error("web: stream blob", "file", f.ID, "sha256", f.BlobSHA256, "error", err)
		}
	}
}

// fileDownloadURL builds the download URL of file id (used by the detail
// page's file links). Machine-facing endpoints are versioned under
// /api/v1/ (ADR 0009).
func fileDownloadURL(id int64) string {
	return fmt.Sprintf("/api/v1/files/%d/download", id)
}

// clientDownloadURL builds the "download with client" href of file id
// (issue 41): the localhost download client's default port with the
// file's download URL as the ?url= parameter, encoded. host is the
// request's Host header — the app's own address as the browser sees it
// (localhost:8080 or a LAN host:port) — because the client cannot
// resolve a relative URL. The scheme is http: the compose stack and the
// LAN use it today; a TLS deployment would need a scheme hint (out of
// scope for v1, the issue's note). A plain <a href>, no JS — the client
// serves GET /download for exactly this click.
func clientDownloadURL(host string, id int64) string {
	return fmt.Sprintf("http://%s:%d%s?url=%s",
		host, client.DefaultPort, fileDownloadURL(id), url.QueryEscape(fileDownloadURL(id)))
}

// downloadContentType returns the Content-Type for a file: the mapped
// type when the format has a confident one, the extension-derived type
// for the image format (issue 70 — one format, several image types),
// application/octet-stream otherwise. originalName supplies the
// extension for images; the other formats ignore it.
func downloadContentType(format, originalName string) string {
	if format == "image" {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(originalName), "."))
		if ct, ok := imageContentTypes[ext]; ok {
			return ct
		}
		return defaultDownloadContentType
	}
	if ct, ok := downloadContentTypes[format]; ok {
		return ct
	}
	return defaultDownloadContentType
}

// contentDisposition builds a Content-Disposition header value that makes
// the browser download the response under name (RFC 6266). The quoted
// filename escapes backslashes and quotes and stays ASCII (non-ASCII
// runes become _ in that fallback); names containing non-ASCII characters
// additionally get an RFC 5987 filename* parameter carrying the exact
// UTF-8 name, which modern browsers prefer over the quoted form.
func contentDisposition(name string) string {
	var b strings.Builder
	b.WriteString(`attachment; filename="`)
	ascii := true
	for _, r := range name {
		switch {
		case r == '\\' || r == '"':
			b.WriteRune('\\')
			b.WriteRune(r)
		case r < 0x20 || r > 0x7e:
			ascii = false
			b.WriteByte('_') // placeholder in the ASCII fallback
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(`"`)
	if !ascii {
		b.WriteString("; filename*=UTF-8''")
		b.WriteString(percentEncode(name))
	}
	return b.String()
}

// percentEncode percent-encodes s for an RFC 5987 ext-val parameter:
// every byte outside the unreserved set (letters, digits, -, ., _, ~)
// becomes %XX. UTF-8 sequences encode byte by byte, which decoders
// reassemble into the original characters.
func percentEncode(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
