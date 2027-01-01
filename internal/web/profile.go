package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
)

// This file holds the G-code profile edit form's handler (roadmap issue
// 014): POST /models/{id}/files/{fileID}/profile saves one file's
// profile as 'manual' — the correction path ADR 0005 documents for
// extraction's best-effort coverage.
//
// The form posts from the model detail page with method+action: a plain
// form post gets the PRG redirect back to the page with ?msg=, the
// fallback every other form here uses. On top, the form carries HTMX
// attributes (model.templ): a request with HX-Request gets only the
// swapped fragment — the updated profile line on success, a message
// paragraph on a validation error — so the page needs no reload
// (GUIDELINES: frontend, "plain form posts and full page reloads are
// the fallback for every HTMX interaction").

// handleProfileSave serves POST /models/{id}/files/{fileID}/profile
// (issue 014). The model and the file are resolved through the query
// layer — a bad id, a missing model, or a file that does not belong to
// the model in the URL (the route encodes the relationship,
// GetFileOfModel) gets the 404 page; a file that exists but is not
// G-code, and every field the parser rejects, comes back as a message
// on the redirect (plain) or swapped in place of the profile line
// (htmx) — never a 500 and never a partial write.
func handleProfileSave(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		modelID, ok := parseModelID(deps, w, r)
		if !ok {
			return
		}
		fileID, err := strconv.ParseInt(r.PathValue("fileID"), 10, 64)
		if err != nil || fileID <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}

		f, err := db.GetFileOfModel(r.Context(), deps.Pool, modelID, fileID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get file of model", "model", modelID, "file", fileID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
			return
		}

		// Profiles belong to G-code files: the form only renders for
		// them, and a crafted post must not land a profile row on an
		// STL.
		if f.Format != "gcode" {
			replyProfileSave(w, r, modelID, "That file is not G-code — it has no profile to edit.")
			return
		}

		// ParseForm fills r.PostForm (the convention here is the lazy
		// r.PostFormValue; this handler reads the whole form at once).
		// A body that will not parse writes nothing — an unparsable
		// submit must not blank the stored profile.
		if err := r.ParseForm(); err != nil {
			replyProfileSave(w, r, modelID, "The submitted form could not be read — reload the page and try again.")
			return
		}

		profile, problems := parseProfileForm(r.PostForm)
		if problems != "" {
			replyProfileSave(w, r, modelID, "Profile not saved: "+problems)
			return
		}

		err = db.UpsertManualProfile(r.Context(), deps.Pool, fileID, profile)
		switch {
		case isForeignKeyViolation(err):
			// The file went away between rendering the form and the
			// submit — the only FK this write can violate.
			replyProfileSave(w, r, modelID, "That file no longer exists — reload the page.")
		case err != nil:
			slog.Error("web: save gcode profile", "model", modelID, "file", fileID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			replyProfileSaved(deps, w, r, modelID, fileID)
		}
	}
}

// parseProfileForm reads the profile edit form's nine fields into a
// gcode.Profile (issue 014). Empty means "leave this field unknown":
// the zero value maps to a NULL column, as everywhere in this codebase.
// Numbers must parse and be positive; est_print_time parses as a Go
// duration ("2h15m", "90m"). Problems come back as one sentence naming
// every offending field — the caller shows it as ?msg= (plain) or swaps
// it in place (htmx); nothing unparseable reaches the database.
func parseProfileForm(form url.Values) (gcode.Profile, string) {
	var p gcode.Profile
	var problems []string

	p.Slicer = strings.TrimSpace(form.Get("slicer"))
	p.SlicerVersion = strings.TrimSpace(form.Get("slicer_version"))
	p.Printer = strings.TrimSpace(form.Get("printer"))
	p.Filament = strings.TrimSpace(form.Get("filament"))

	if v := strings.TrimSpace(form.Get("nozzle_diameter_mm")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			p.NozzleDiameterMM = f
		} else {
			problems = append(problems, fmt.Sprintf("nozzle_diameter_mm: %q is not a positive number", v))
		}
	}
	if v := strings.TrimSpace(form.Get("layer_height_mm")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			p.LayerHeightMM = f
		} else {
			problems = append(problems, fmt.Sprintf("layer_height_mm: %q is not a positive number", v))
		}
	}
	if v := strings.TrimSpace(form.Get("est_print_time")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			p.EstPrintTime = d
		} else {
			problems = append(problems, fmt.Sprintf("est_print_time: %q is not a duration like 2h15m", v))
		}
	}
	if v := strings.TrimSpace(form.Get("filament_length_mm")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			p.FilamentLengthMM = n
		} else {
			problems = append(problems, fmt.Sprintf("filament_length_mm: %q is not a positive whole number", v))
		}
	}
	if v := strings.TrimSpace(form.Get("layer_count")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			p.LayerCount = int(n)
		} else {
			problems = append(problems, fmt.Sprintf("layer_count: %q is not a positive whole number", v))
		}
	}
	return p, strings.Join(problems, "; ")
}

// profileFormValues are the profile edit form's pre-filled field values
// (issue 014): one string per form field, "" where the stored profile
// (or the row itself) has nothing — the form submits an empty field as
// "leave this field unknown" (NULL).
type profileFormValues struct {
	Slicer         string
	SlicerVersion  string
	Printer        string
	Filament       string
	NozzleDiameter string
	LayerHeight    string
	EstPrintTime   string
	FilamentLength string
	LayerCount     string
}

// newProfileFormValues fills the form's values from p, formatting each
// stored value so the parser accepts it back unchanged (a Go duration
// string, plain numbers). A nil profile — extraction stored nothing —
// yields all-empty values: the "fill in by hand" case (issue 014).
func newProfileFormValues(p *db.GcodeProfile) profileFormValues {
	var v profileFormValues
	if p == nil {
		return v
	}
	if p.Slicer != nil {
		v.Slicer = *p.Slicer
	}
	if p.SlicerVersion != nil {
		v.SlicerVersion = *p.SlicerVersion
	}
	if p.Printer != nil {
		v.Printer = *p.Printer
	}
	if p.Filament != nil {
		v.Filament = *p.Filament
	}
	if p.NozzleDiameterMM != nil {
		v.NozzleDiameter = strconv.FormatFloat(*p.NozzleDiameterMM, 'g', -1, 64)
	}
	if p.LayerHeightMM != nil {
		v.LayerHeight = strconv.FormatFloat(*p.LayerHeightMM, 'g', -1, 64)
	}
	if p.EstPrintTime != nil {
		v.EstPrintTime = p.EstPrintTime.String()
	}
	if p.FilamentLengthMM != nil {
		v.FilamentLength = strconv.FormatInt(*p.FilamentLengthMM, 10)
	}
	if p.LayerCount != nil {
		v.LayerCount = strconv.Itoa(*p.LayerCount)
	}
	return v
}

// profileEditURL builds the profile edit form's action URL for fileID
// on model modelID (issue 014). The route lives under the model because
// the form lives on the model detail page; the handler verifies the
// file belongs to the model.
func profileEditURL(modelID, fileID int64) string {
	return fmt.Sprintf("/models/%d/files/%d/profile", modelID, fileID)
}

// gcodeProfileLineID builds the id of a file's profile-line element —
// the HTMX swap target of the edit form (issue 014). The id is
// all-safe for a CSS selector (digits and dashes), which is what the
// form's hx-target needs.
func gcodeProfileLineID(fileID int64) string {
	return "gcode-profile-" + strconv.FormatInt(fileID, 10)
}

// gcodeProfileLineTarget builds the HTMX target selector for fileID's
// profile line: the #id of the element GcodeProfileLine renders.
func gcodeProfileLineTarget(fileID int64) string {
	return "#" + gcodeProfileLineID(fileID)
}

// isHTMXRequest reports whether the request comes from an HTMX-processed
// element (the HX-Request header htmx sets on every request). The
// profile form's partial-response path (issue 014) and the queue
// transition buttons' (issue 016) both hang on it.
func isHTMXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// replyProfileSave answers a profile submit that wrote nothing — a
// rejected field, a non-G-code file, a gone file — with the problem as
// a message: a plain form post gets the PRG redirect back to the model
// detail page with ?msg= (the no-JS fallback), an htmx request gets the
// message paragraph alone, which swaps in place of the profile line.
func replyProfileSave(w http.ResponseWriter, r *http.Request, modelID int64, msg string) {
	if isHTMXRequest(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := Message(msg).Render(r.Context(), w); err != nil {
			slog.Error("web: render profile message", "error", err)
		}
		return
	}
	redirectWithMessage(w, r, modelURL(modelID), msg)
}

// replyProfileSaved answers a successful profile write: a plain form
// post redirects back to the detail page with a confirmation, an htmx
// request gets the re-read profile line — what was stored, not what was
// sent — swapped in place of the old one.
func replyProfileSaved(deps Deps, w http.ResponseWriter, r *http.Request, modelID, fileID int64) {
	if isHTMXRequest(r) {
		p, err := db.GetGcodeProfile(r.Context(), deps.Pool, fileID)
		// The read-back failing after a successful write is a server
		// failure like any other; the 500 page is the codebase's answer
		// (and no htmx swap can be built from a failed read).
		if err != nil {
			slog.Error("web: read back saved profile", "file", fileID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := GcodeProfileLine(fileID, p).Render(r.Context(), w); err != nil {
			slog.Error("web: render profile line", "error", err)
		}
		return
	}
	redirectWithMessage(w, r, modelURL(modelID), "G-code profile saved.")
}
