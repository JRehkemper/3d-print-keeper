package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// This file holds the tag pages and actions (issue 009): the tag list
// with its create form (GET /tags/, POST /tags/new) and the tag
// management on the model detail page — assign (POST
// /models/{id}/tags/assign) and remove (POST
// /models/{id}/tags/remove). Writes are plain form posts with PRG
// redirects back to the page the user came from; everything works without
// JS — HTMX would only be an enhancement (GUIDELINES: frontend).

// handleTagsList serves GET /tags (and /tags/): the list of tags with
// their usage counts, plus the create form and any message carried by a
// redirect (PRG — the people-list pattern).
func handleTagsList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tags, err := db.ListTags(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list tags", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Tags", InternalError())
			return
		}
		renderPage(w, r, 0, "Tags", TagsList(tags, r.URL.Query().Get("msg")))
	}
}

// handleTagCreate serves POST /tags/new: the create form's submit. An
// empty name is refused with a message; a duplicate name — case-
// insensitive, names are stored lowercase — is refused by the UNIQUE
// constraint and reported as such; either way the request redirects back
// to the list (PRG).
func handleTagCreate(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.PostFormValue("name"))
		if name == "" {
			redirectWithMessage(w, r, "/tags/", "A name is required.")
			return
		}
		var description *string
		if d := strings.TrimSpace(r.PostFormValue("description")); d != "" {
			description = &d
		}

		_, err := db.InsertTag(r.Context(), deps.Pool, name, description)
		switch {
		case isUniqueViolation(err):
			redirectWithMessage(w, r, "/tags/", fmt.Sprintf("A tag named %q already exists.", strings.ToLower(name)))
		case err != nil:
			slog.Error("web: create tag", "name", name, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Tags", InternalError())
		default:
			redirectWithMessage(w, r, "/tags/", fmt.Sprintf("Created tag %q.", strings.ToLower(name)))
		}
	}
}

// handleTagAssign serves POST /models/{id}/tags/assign: the detail
// page's add-tag form. The model must exist (404 otherwise); the chosen
// tag must exist — a missing one is rejected by the foreign key and
// reported as a message, never a 500. Assigning is idempotent; the
// request redirects back to the detail page (PRG).
func handleTagAssign(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseModelID(deps, w, r)
		if !ok {
			return
		}

		tagID, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("tag_id")), 10, 64)
		if err != nil || tagID <= 0 {
			redirectWithMessage(w, r, modelURL(id), "Pick a tag to add.")
			return
		}

		err = db.AssignTag(r.Context(), deps.Pool, id, tagID)
		switch {
		case isForeignKeyViolation(err):
			redirectWithMessage(w, r, modelURL(id), "That tag does not exist.")
		case err != nil:
			slog.Error("web: assign tag", "model", id, "tag", tagID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			redirectWithMessage(w, r, modelURL(id), "Tag assigned.")
		}
	}
}

// handleTagRemove serves POST /models/{id}/tags/remove: the detail
// page's per-tag remove forms. The model must exist (404 otherwise);
// removing a link that does not exist is reported as a message. The
// request redirects back to the detail page (PRG).
func handleTagRemove(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseModelID(deps, w, r)
		if !ok {
			return
		}

		tagID, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("tag_id")), 10, 64)
		if err != nil || tagID <= 0 {
			redirectWithMessage(w, r, modelURL(id), "No tag selected.")
			return
		}

		err = db.UnassignTag(r.Context(), deps.Pool, id, tagID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			redirectWithMessage(w, r, modelURL(id), "That tag is not assigned to this model.")
		case err != nil:
			slog.Error("web: remove tag", "model", id, "tag", tagID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		default:
			redirectWithMessage(w, r, modelURL(id), "Tag removed.")
		}
	}
}

// parseModelID parses the {id} path parameter of a model route and
// verifies the model exists. On failure it answers the response itself —
// the 404 page for a non-numeric, non-positive, or missing model (the
// detail route's rule: never a 500 and never a panic) or the 500 page for
// a query failure — and reports false; the caller returns.
func parseModelID(deps Deps, w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		return 0, false
	}
	if _, err := db.GetModel(r.Context(), deps.Pool, id); err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		default:
			slog.Error("web: get model", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Models", InternalError())
		}
		return 0, false
	}
	return id, true
}

// isForeignKeyViolation reports whether err is a PostgreSQL
// foreign-key-violation (code 23503): an assign whose model or tag id
// does not exist — the issue 009 error path the handlers turn into a
// message.
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// modelsTagURL builds the model-list URL filtered by the tag named name
// (the tag list's name links, issue 009).
func modelsTagURL(name string) string {
	return "/models/?tag=" + url.QueryEscape(name)
}

// modelTagAssignURL builds the assign-action URL of model id (the detail
// page's add-tag form).
func modelTagAssignURL(id int64) string {
	return fmt.Sprintf("/models/%d/tags/assign", id)
}

// modelTagRemoveURL builds the remove-action URL of model id (the detail
// page's per-tag remove forms carry the tag id in the form body).
func modelTagRemoveURL(id int64) string {
	return fmt.Sprintf("/models/%d/tags/remove", id)
}
