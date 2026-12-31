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

// This file holds the people pages (issue 010): the list (GET /people)
// with its create form, the edit form (GET/POST /people/{id}/edit), and
// the delete action (POST /people/{id}/delete). Every write is a plain
// form post that redirects back to the list with a message in the query
// string (PRG) — the pages work without JS.

// personInUse is the delete handler's "is this person referenced?" check.
// It defaults to db.PersonInUse, which always reports false until the
// print_request table lands (roadmap 015, GitHub #17); the integration
// tests swap it to exercise the refuse branch, and roadmap 015 replaces
// the default with the real query.
var personInUse = db.PersonInUse

// handlePeopleList serves GET /people (and /people/): the list of people
// with their name, email, notes, and creation date, plus the create form
// and any message carried by the redirect (?msg=).
func handlePeopleList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		people, err := db.ListPeople(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list people", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
			return
		}
		renderPage(w, r, 0, "People", PeopleList(people, r.URL.Query().Get("msg")))
	}
}

// handlePersonCreate serves POST /people/new: the create form's submit.
// An empty name is refused with a message; a duplicate name is refused by
// the UNIQUE constraint and reported as such; either way the request
// redirects back to the list (PRG).
func handlePersonCreate(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.PostFormValue("name"))
		if name == "" {
			redirectWithMessage(w, r, "/people/", "A name is required.")
			return
		}
		email, notes := optionalFields(r)

		_, err := db.InsertPerson(r.Context(), deps.Pool, name, email, notes)
		switch {
		case isUniqueViolation(err):
			redirectWithMessage(w, r, "/people/", fmt.Sprintf("A person named %q already exists.", name))
		case err != nil:
			slog.Error("web: create person", "name", name, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
		default:
			redirectWithMessage(w, r, "/people/", fmt.Sprintf("Created %q.", name))
		}
	}
}

// handlePersonEditForm serves GET /people/{id}/edit: the edit form,
// pre-filled with the person's current values. A non-numeric or missing
// id gets the 404 page.
func handlePersonEditForm(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}
		p, err := db.GetPerson(r.Context(), deps.Pool, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case err != nil:
			slog.Error("web: get person", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
		default:
			renderPage(w, r, 0, "Edit "+p.Name, PersonEditForm(p))
		}
	}
}

// handlePersonEditSubmit serves POST /people/{id}/edit: the edit form's
// submit. Like create, an empty name or a duplicate name is refused with
// a message and the request redirects back to the list (PRG); a missing
// id also redirects with a message rather than 404ing (the form came from
// a page that no longer exists).
func handlePersonEditSubmit(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			redirectWithMessage(w, r, "/people/", "That person does not exist.")
			return
		}
		name := strings.TrimSpace(r.PostFormValue("name"))
		if name == "" {
			redirectWithMessage(w, r, "/people/", "A name is required.")
			return
		}
		email, notes := optionalFields(r)

		err = db.UpdatePerson(r.Context(), deps.Pool, id, name, email, notes)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			redirectWithMessage(w, r, "/people/", "That person does not exist.")
		case isUniqueViolation(err):
			redirectWithMessage(w, r, "/people/", fmt.Sprintf("A person named %q already exists.", name))
		case err != nil:
			slog.Error("web: edit person", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
		default:
			redirectWithMessage(w, r, "/people/", fmt.Sprintf("Updated %q.", name))
		}
	}
}

// handlePersonDelete serves POST /people/{id}/delete: the delete action.
// A person referenced by a print request is refused with a clear message
// (the check lands for real with roadmap 015, the queue schema); an
// unreferenced person is deleted. Either way the request redirects back
// to the list (PRG).
func handlePersonDelete(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			redirectWithMessage(w, r, "/people/", "That person does not exist.")
			return
		}
		inUse, err := personInUse(r.Context(), deps.Pool, id)
		switch {
		case err != nil:
			slog.Error("web: check person references", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
			return
		case inUse:
			redirectWithMessage(w, r, "/people/", "This person is referenced by a print request and cannot be deleted.")
			return
		}

		p, err := db.GetPerson(r.Context(), deps.Pool, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				redirectWithMessage(w, r, "/people/", "That person does not exist.")
			} else {
				slog.Error("web: get person before delete", "id", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
			}
			return
		}

		if err := db.DeletePerson(r.Context(), deps.Pool, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				// Deleted between the lookup and the delete — the
				// outcome the user asked for either way.
				redirectWithMessage(w, r, "/people/", "That person does not exist.")
			} else {
				slog.Error("web: delete person", "id", id, "error", err)
				renderPage(w, r, http.StatusInternalServerError, "People", InternalError())
			}
			return
		}
		redirectWithMessage(w, r, "/people/", fmt.Sprintf("Deleted %q.", p.Name))
	}
}

// optionalFields reads the optional email and notes form fields, mapping
// empty (or whitespace-only) values to nil so they store as NULL.
func optionalFields(r *http.Request) (email, notes *string) {
	if e := strings.TrimSpace(r.PostFormValue("email")); e != "" {
		email = &e
	}
	if n := strings.TrimSpace(r.PostFormValue("notes")); n != "" {
		notes = &n
	}
	return
}

// isUniqueViolation reports whether err is a PostgreSQL unique-violation
// (SQLSTATE 23505) — the duplicate-name case of issue 010.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// personEditURL builds the edit-page URL of person id (the list's name
// links and the edit form's action both use it).
func personEditURL(id int64) string {
	return fmt.Sprintf("/people/%d/edit", id)
}

// personDeleteURL builds the delete-action URL of person id (the list's
// per-row delete form).
func personDeleteURL(id int64) string {
	return fmt.Sprintf("/people/%d/delete", id)
}

// redirectWithMessage sends the PRG redirect (303 See Other) to target
// with msg in the ?msg= query parameter; the target page renders it.
func redirectWithMessage(w http.ResponseWriter, r *http.Request, target, msg string) {
	u := target
	if msg != "" {
		u += "?msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}
