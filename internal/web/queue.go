package web

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// This file holds the print queue pages (issue 016): the list (GET
// /queue) with its status filter. The writes — creating requests, the
// status transitions, the G-code choice — land in the issue's follow-up
// commits; every lifecycle decision belongs to internal/queue (issue
// 015's rule: "the state machine lives here and nowhere else"), never
// in a handler.

// handleQueueList serves GET /queue (and /queue/): the print queue
// list. The default view is the open requests (requested + scheduled);
// ?status= narrows to one status, "all" shows every status, and an
// unknown value falls back to the default view — the pages'
// normalize-don't-reject answer to a malformed parameter. Rows carry
// the joined display read's names (model, person, chosen G-code
// filename) and are ordered by requested_at, the queue's processing
// order. A message carried by a redirect (?msg=) renders above the
// list, like the people page's.
func handleQueueList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := normalizeQueueStatus(strings.TrimSpace(r.URL.Query().Get("status")))
		entries, err := deps.Queue.ListEntries(r.Context(), queueStatuses(status)...)
		if err != nil {
			slog.Error("web: list print requests", "status", status, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
			return
		}
		renderPage(w, r, 0, "Queue", QueueList(entries, status, r.URL.Query().Get("msg")))
	}
}

// normalizeQueueStatus canonicalizes the ?status= parameter (issue
// 016): the four status names, "all", and "open" pass through; empty
// is the default view; anything else becomes the default view rather
// than an error — the pages' normalize-don't-reject philosophy. The
// canonical value echoes back in the filter's select.
func normalizeQueueStatus(s string) string {
	switch s {
	case "", "open", "all",
		string(queue.StatusRequested), string(queue.StatusScheduled),
		string(queue.StatusPrinted), string(queue.StatusCancelled):
		return s
	default:
		return ""
	}
}

// handleQueueNewForm serves GET /queue/new: the create-a-request form
// (issue 016) — dropdowns of the archive's models and people, plus a
// notes textarea. The form is plain HTML (no JS): submitting it posts to
// /queue/new, and the PRG redirect lands back on the queue list. The
// model dropdown reads through the list page's capped query (personal
// scale keeps the archive well under the cap); an archive missing
// models or people gets a hint instead of an unusable form.
func handleQueueNewForm(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		models, _, err := db.ListModels(r.Context(), deps.Pool, 1, maxModelsPageSize, sortName, "")
		if err != nil {
			slog.Error("web: list models for queue form", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "New print request", InternalError())
			return
		}
		people, err := db.ListPeople(r.Context(), deps.Pool)
		if err != nil {
			slog.Error("web: list people for queue form", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "New print request", InternalError())
			return
		}
		renderPage(w, r, 0, "New print request", QueueNewForm(models, people))
	}
}

// handleQueueNewSubmit serves POST /queue/new: the create form's submit
// (issue 016). The model and person ids must parse and be positive —
// anything else is refused with a message and the PRG redirect lands
// back on the queue list. The write itself is queue.Create (issue 015's
// service): the handler decides nothing about the lifecycle. A
// foreign-key violation means the form named a model or person that no
// longer exists; any other failure is logged and answered with the 500
// page.
func handleQueueNewSubmit(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		modelID, modelErr := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("model_id")), 10, 64)
		personID, personErr := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("person_id")), 10, 64)
		if modelErr != nil || personErr != nil || modelID <= 0 || personID <= 0 {
			redirectWithMessage(w, r, "/queue/", "Select a model and a person to request.")
			return
		}
		notes := strings.TrimSpace(r.PostFormValue("notes"))

		_, err := deps.Queue.Create(r.Context(), modelID, personID, notes)
		switch {
		case isForeignKeyViolation(err):
			redirectWithMessage(w, r, "/queue/", "That model or person no longer exists.")
		case err != nil:
			slog.Error("web: create print request", "model_id", modelID, "person_id", personID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
		default:
			redirectWithMessage(w, r, "/queue/", "Print request created.")
		}
	}
}

// queueStatuses maps the canonicalized status filter to the statuses
// the listing narrows to: "all" is every status, a single status name
// is that status, and the default (empty or "open") is the open
// requests — requested and scheduled.
func queueStatuses(status string) []queue.Status {
	switch status {
	case "all":
		return []queue.Status{
			queue.StatusRequested, queue.StatusScheduled,
			queue.StatusPrinted, queue.StatusCancelled,
		}
	case string(queue.StatusRequested):
		return []queue.Status{queue.StatusRequested}
	case string(queue.StatusScheduled):
		return []queue.Status{queue.StatusScheduled}
	case string(queue.StatusPrinted):
		return []queue.Status{queue.StatusPrinted}
	case string(queue.StatusCancelled):
		return []queue.Status{queue.StatusCancelled}
	default: // "" or "open": the default view
		return []queue.Status{queue.StatusRequested, queue.StatusScheduled}
	}
}
