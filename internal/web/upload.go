package web

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/source"
)

// This file holds the upload forms (issue 008): the new-model upload
// (GET/POST /models/new) and the add-a-version upload
// (GET/POST /models/{id}/versions/new). Both stream the uploaded files
// into per-file temp files and hand them to the ingest pipeline — the one
// pipeline every import path reuses (ADR 0002) — one file per import, so
// a multi-file upload creates one version per file. Writes are plain form
// posts that work without JS: on success the request redirects to the
// model detail with a message (PRG); on failure the form re-renders with
// the submitted values and the wrapped error — validation never 500s.
// The new-model form also carries the source reference (issue 017):
// URL and note fields, validated before any file is imported.

// uploadFormMaxMemory bounds the in-memory buffer for multipart parsing:
// file parts beyond it spill to disk, so no full upload is ever held in
// memory (the issue's streaming requirement).
const uploadFormMaxMemory = 1 << 20

// newModelForm holds the new-model upload form's text fields (issue 008,
// plus the source reference of issue 017): the submitted values kept
// together so the re-render paths hand them back as one — six positional
// strings would be easy to transpose.
type newModelForm struct {
	name        string
	description string
	label       string
	sourceURL   string
	sourceNote  string
}

// handleModelNewForm serves GET /models/new: the new-model upload form
// (issue 008). It touches no dependencies — the form is static.
func handleModelNewForm(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		renderPage(w, r, 0, "New model", ModelNewForm(newModelForm{}, ""))
	}
}

// handleModelNewSubmit serves POST /models/new: the form's submit. The
// first file creates the model (name, description, label); every further
// file becomes a new version of it. On success the request redirects to
// the new model's detail page (PRG). On any failure the form re-renders
// with the submitted values and the wrapped error; files already imported
// before a later failure stay imported — the pipeline's per-import
// transaction is the atomicity unit (ADR 0002), and a failed import
// leaves no partial rows of its own.
func handleModelNewSubmit(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		form, files, err := parseUploadFiles(r)
		if err != nil {
			renderPage(w, r, 0, "New model", ModelNewForm(newModelForm{}, err.Error()))
			return
		}
		defer func() { _ = form.RemoveAll() }()

		name := strings.TrimSpace(r.PostFormValue("name"))
		description := strings.TrimSpace(r.PostFormValue("description"))
		label := strings.TrimSpace(r.PostFormValue("label"))
		sourceURL := strings.TrimSpace(r.PostFormValue("source_url"))
		sourceNote := strings.TrimSpace(r.PostFormValue("source_note"))
		submitted := newModelForm{name: name, description: description, label: label, sourceURL: sourceURL, sourceNote: sourceNote}

		if name == "" {
			renderPage(w, r, 0, "New model", ModelNewForm(submitted, "A model name is required."))
			return
		}
		if len(files) == 0 {
			renderPage(w, r, 0, "New model", ModelNewForm(submitted, "At least one file is required."))
			return
		}

		// The source reference (issue 017) is validated before any
		// file is imported: a bad URL fails fast and creates nothing.
		var site string
		if sourceURL != "" {
			var err error
			site, err = source.Parse(sourceURL)
			if err != nil {
				renderPage(w, r, 0, "New model", ModelNewForm(submitted, err.Error()))
				return
			}
		}

		var modelID int64
		imported := 0
		for _, fh := range files {
			target := ingest.Target{NewName: name, Description: description, Label: label}
			if modelID != 0 {
				// The model exists from the first import onward.
				target = ingest.Target{ModelID: modelID, Label: label}
			}

			path, err := stageUploadFile(fh)
			if err != nil {
				slog.Error("web: stage upload", "file", fh.Filename, "error", err)
				renderPage(w, r, 0, "New model", ModelNewForm(submitted, err.Error()))
				return
			}

			res, err := deps.Ingest.Import(r.Context(), path, target)
			// The staged copy is no longer needed — the blob is in the
			// store whether the import succeeded or failed.
			_ = os.RemoveAll(filepath.Dir(path))
			if err != nil {
				slog.Error("web: upload import", "file", fh.Filename, "error", err)
				renderPage(w, r, 0, "New model", ModelNewForm(submitted, err.Error()))
				return
			}

			if modelID == 0 {
				modelID = res.ModelID
			}
			imported++
		}

		// With the model created: store the source reference. A write
		// failure does not undo the import — the model exists either
		// way, and the detail page's source form (issue 017) is the
		// way to fix it.
		if sourceURL != "" || sourceNote != "" {
			var urlArg, siteArg, noteArg *string
			if sourceURL != "" {
				urlArg, siteArg = &sourceURL, &site
			}
			if sourceNote != "" {
				noteArg = &sourceNote
			}
			if err := db.UpdateModelSource(r.Context(), deps.Pool, modelID, urlArg, siteArg, noteArg); err != nil {
				slog.Error("web: save model source", "model", modelID, "error", err)
				redirectWithMessage(w, r, modelURL(modelID), fmt.Sprintf("Created %q (%s), but the source reference could not be saved.", name, filesLabel(imported)))
				return
			}
		}

		redirectWithMessage(w, r, modelURL(modelID), fmt.Sprintf("Created %q (%s).", name, filesLabel(imported)))
	}
}

// parseUploadFiles parses the request's multipart form and returns the
// form (the caller cleans it up) and the "files" parts in arrival order.
// A parse failure is returned wrapped so the handler can show it on the
// re-rendered form.
func parseUploadFiles(r *http.Request) (*multipart.Form, []*multipart.FileHeader, error) {
	if err := r.ParseMultipartForm(uploadFormMaxMemory); err != nil { // #nosec G120 -- parse memory is bounded by uploadFormMaxMemory (1 MiB); per-file caps are enforced in the ingest pipeline
		return nil, nil, fmt.Errorf("web: upload: parse form: %w", err)
	}
	return r.MultipartForm, r.MultipartForm.File["files"], nil
}

// stageUploadFile copies one uploaded file part into a fresh temp
// directory under its sanitized original name and returns the path. The
// name matters: the ingest pipeline derives the file row's original_name
// and the format from the path. The copy is a plain io.Copy — no full
// file in memory. The caller removes the directory once the import is
// done or failed.
func stageUploadFile(fh *multipart.FileHeader) (string, error) {
	src, err := fh.Open()
	if err != nil {
		return "", fmt.Errorf("web: upload: open %q: %w", fh.Filename, err)
	}
	defer func() { _ = src.Close() }()

	dir, err := os.MkdirTemp("", "keeper-upload-*")
	if err != nil {
		return "", fmt.Errorf("web: upload: create temp dir: %w", err)
	}

	name := sanitizeUploadName(fh.Filename)
	path := filepath.Join(dir, name)

	dst, err := os.Create(path) // #nosec G304 -- dir is a fresh MkdirTemp; the name is sanitized to a bare basename (sanitizeUploadName)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("web: upload: create %q: %w", name, err)
	}

	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("web: upload: copy %q: %w", fh.Filename, err)
	}
	if err := dst.Close(); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("web: upload: finish %q: %w", name, err)
	}
	return path, nil
}

// sanitizeUploadName reduces an uploaded filename to a bare basename that
// is safe to place inside the temp directory: directory elements (some
// clients send full paths, and backslashes are separators on the client
// OS) are dropped, and the "." / ".." specials cannot survive. An empty
// result becomes "upload".
func sanitizeUploadName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	switch name {
	case ".", "..", "":
		return "upload"
	}
	return name
}

// handleVersionUploadForm serves GET /models/{id}/versions/new: the
// add-a-version upload form for an existing model (issue 008). A
// non-numeric or missing id, or a model that does not exist, gets the
// 404 page — never a 500 and never a panic (the same rule as the detail
// route).
func handleVersionUploadForm(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}
		m, err := db.GetModel(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get model", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			renderPage(w, r, 0, "Add a version to "+m.Name, VersionUploadForm(m, "", "", ""))
		}
	}
}

// handleVersionUploadSubmit serves POST /models/{id}/versions/new: the
// form's submit. Every uploaded file becomes its own version of the model
// (one ingest.Pipeline call per file — ADR 0002), carrying the submitted
// label and notes. On success the request redirects to the model detail
// (PRG); on any failure the form re-renders with the submitted values and
// the wrapped error — validation never 500s. Files already imported
// before a later failure stay imported: the per-import transaction is the
// atomicity unit (ADR 0002).
func handleVersionUploadSubmit(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}
		m, err := db.GetModel(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get model", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			submitVersionUpload(w, r, deps, m)
		}
	}
}

// submitVersionUpload runs the parsed add-a-version form: it validates,
// stages every file part, and imports it into model m as the next
// version. m is already verified to exist by the caller.
func submitVersionUpload(w http.ResponseWriter, r *http.Request, deps Deps, m db.Model) {
	title := "Add a version to " + m.Name

	form, files, err := parseUploadFiles(r)
	if err != nil {
		renderPage(w, r, 0, title, VersionUploadForm(m, "", "", err.Error()))
		return
	}
	defer func() { _ = form.RemoveAll() }()

	label := strings.TrimSpace(r.PostFormValue("label"))
	notes := strings.TrimSpace(r.PostFormValue("notes"))

	if len(files) == 0 {
		renderPage(w, r, 0, title, VersionUploadForm(m, label, notes, "At least one file is required."))
		return
	}

	imported := 0
	for _, fh := range files {
		target := ingest.Target{ModelID: m.ID, Label: label, Notes: notes}

		path, err := stageUploadFile(fh)
		if err != nil {
			slog.Error("web: stage upload", "file", fh.Filename, "error", err)
			renderPage(w, r, 0, title, VersionUploadForm(m, label, notes, err.Error()))
			return
		}

		_, err = deps.Ingest.Import(r.Context(), path, target)
		// The staged copy is no longer needed — the blob is in the
		// store whether the import succeeded or failed.
		_ = os.RemoveAll(filepath.Dir(path))
		if err != nil {
			slog.Error("web: upload import", "file", fh.Filename, "error", err)
			renderPage(w, r, 0, title, VersionUploadForm(m, label, notes, err.Error()))
			return
		}
		imported++
	}

	redirectWithMessage(w, r, modelURL(m.ID), fmt.Sprintf("Added %s to %q.", filesLabel(imported), m.Name))
}

// versionUploadURL builds the add-a-version form URL of model id.
func versionUploadURL(id int64) string {
	return fmt.Sprintf("/models/%d/versions/new", id)
}

// filesLabel pluralizes a file count for the redirect message ("1 file",
// "3 files").
func filesLabel(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
