package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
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
		// The choose-file dropdowns' choices, one query per model (the
		// detail page's N+1 tolerance; rows of one model share theirs).
		choices, err := gcodeChoices(r.Context(), deps.Pool, entries)
		if err != nil {
			slog.Error("web: list gcode files for queue", "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
			return
		}
		renderPage(w, r, 0, "Queue", QueueList(entries, choices, status, r.URL.Query().Get("msg")))
	}
}

// gcodeChoices returns, per model id named in entries, the G-code files
// the queue page's choose-file dropdowns offer (issue 016): one query
// per model, cached by id — rows of the same model share their choices.
// The detail page's N+1 is the established tolerance at personal scale.
func gcodeChoices(ctx context.Context, pool *pgxpool.Pool, entries []queue.DisplayRequest) (map[int64][]db.File, error) {
	choices := make(map[int64][]db.File, len(entries))
	for _, e := range entries {
		if _, ok := choices[e.ModelID]; ok {
			continue
		}
		files, err := db.ListGcodeFilesOfModel(ctx, pool, e.ModelID)
		if err != nil {
			return nil, fmt.Errorf("web: list gcode files of model %d: %w", e.ModelID, err)
		}
		choices[e.ModelID] = files
	}
	return choices, nil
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

// handleQueueStatusTransition serves POST /queue/{id}/status (issue
// 016): a row's status button — Schedule / Mark printed / Cancel. The
// target status is the form's status field; the write is
// queue.Transition: the state machine (issue 015) is the only source
// of truth, so a crafted post naming an impossible target is rejected
// exactly like a button would be, and the row stays where it was. A
// bad id or a missing request gets the 404 page — htmx never produces
// those from the rendered form, and a full page is the safe fallback.
//
// The answer follows the profile form's HTMX contract (issue 014): a
// plain form post takes the PRG redirect with ?msg= (the no-JS
// fallback every other form here uses); a request carrying htmx's
// HX-Request header gets the swapped fragment — on success the re-read
// row (what the database says after the move, not what was asked for),
// on a rejected transition the message paragraph. A read-back failure
// after a successful write is a server failure like any other; the 500
// page is the codebase's answer, and no htmx swap can be built from a
// failed read.
func handleQueueStatusTransition(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}

		to := queue.Status(strings.TrimSpace(r.PostFormValue("status")))

		_, err = deps.Queue.Transition(r.Context(), id, to)
		switch {
		case errors.Is(err, errs.ErrRequestNotFound):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case errors.Is(err, errs.ErrInvalidTransition):
			replyQueueTransitionRejected(w, r, "That transition is not allowed.")
		case err != nil:
			// The residual branch: a database failure, or the
			// concurrent-modification guard the service documents —
			// unreachable in practice at single-owner personal scale.
			slog.Error("web: transition print request", "id", id, "to", to, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
		default:
			replyQueueTransitionMoved(deps, w, r, id, to)
		}
	}
}

// handleQueueChooseFile serves POST /queue/{id}/choose (issue 016): the
// row's choose-file form. The file id is the form's file_id field; the
// write is queue.ChooseFile — the service verifies the file exists and
// belongs to the request's model (errs.ErrFileNotOfModel), so the
// handler stays out of the validation. The issue asks HTMX only for the
// status buttons, so this is a plain form post: the PRG redirect back to
// the queue list carries the outcome in ?msg=, the fallback every form
// here uses. A missing request gets the 404 page; a file that does not
// belong to the model comes back as a message; anything else is the 500
// page.
func handleQueueChooseFile(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
			return
		}
		fileID, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("file_id")), 10, 64)
		if err != nil || fileID <= 0 {
			redirectWithMessage(w, r, "/queue/", "Choose one of the model's G-code files.")
			return
		}

		_, err = deps.Queue.ChooseFile(r.Context(), id, fileID)
		switch {
		case errors.Is(err, errs.ErrRequestNotFound):
			renderPage(w, r, http.StatusNotFound, "Not found", NotFound(r.URL.Path))
		case errors.Is(err, errs.ErrFileNotOfModel):
			redirectWithMessage(w, r, "/queue/", "That file does not belong to the request's model.")
		case err != nil:
			slog.Error("web: choose file for print request", "id", id, "file", fileID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
		default:
			redirectWithMessage(w, r, "/queue/", "G-code file chosen.")
		}
	}
}

// queueChooseURL builds the choose-file action URL of request id (issue
// 016): the row's dropdown posts here with the file id in file_id.
func queueChooseURL(id int64) string {
	return fmt.Sprintf("/queue/%d/choose", id)
}

// replyQueueTransitionRejected answers a transition that wrote nothing —
// the state machine said no — with the reason: a plain form post gets
// the PRG redirect back to the queue list with ?msg= (the no-JS
// fallback), an htmx request gets the message paragraph alone, which
// swaps in place of the row.
func replyQueueTransitionRejected(w http.ResponseWriter, r *http.Request, msg string) {
	if isHTMXRequest(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := Message(msg).Render(r.Context(), w); err != nil {
			slog.Error("web: render queue transition message", "error", err)
		}
		return
	}
	redirectWithMessage(w, r, "/queue/", msg)
}

// replyQueueTransitionMoved answers a successful transition: a plain
// form post redirects back to the queue list with a confirmation, an
// htmx request gets the re-read row swapped in place of the old one —
// with its model's G-code choices, so the fragment matches what the
// list page would render.
func replyQueueTransitionMoved(deps Deps, w http.ResponseWriter, r *http.Request, id int64, to queue.Status) {
	if isHTMXRequest(r) {
		entry, err := deps.Queue.GetDisplay(r.Context(), id)
		if err != nil {
			slog.Error("web: read back moved print request", "id", id, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
			return
		}
		files, err := db.ListGcodeFilesOfModel(r.Context(), deps.Pool, entry.ModelID)
		if err != nil {
			slog.Error("web: list gcode files for queue row", "model", entry.ModelID, "error", err)
			renderPage(w, r, http.StatusInternalServerError, "Queue", InternalError())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := QueueRow(entry, files).Render(r.Context(), w); err != nil {
			slog.Error("web: render queue row", "error", err)
		}
		return
	}
	redirectWithMessage(w, r, "/queue/", transitionMessage(to))
}

// transitionMessage is the confirmation sentence of a successful
// transition, per target status (issue 016). Only the three valid
// targets ever reach here — the service's state machine is the gate.
func transitionMessage(to queue.Status) string {
	switch to {
	case queue.StatusScheduled:
		return "Request scheduled."
	case queue.StatusPrinted:
		return "Request marked printed."
	case queue.StatusCancelled:
		return "Request cancelled."
	default: // unreachable: the state machine rejects every other target
		return "Request moved."
	}
}

// queueStatusURL builds the status-transition action URL of request id
// (issue 016): every row button posts here with its target status in
// the status field.
func queueStatusURL(id int64) string {
	return fmt.Sprintf("/queue/%d/status", id)
}

// queueRowID builds the id of request id's row element — the HTMX swap
// target (issue 016). The id is all-safe for a CSS selector (digits and
// dashes), which is what the row's forms' hx-target needs.
func queueRowID(id int64) string {
	return "request-" + strconv.FormatInt(id, 10)
}

// queueRowTarget builds the HTMX target selector for request id's row:
// the #id of the element QueueRow renders.
func queueRowTarget(id int64) string {
	return "#" + queueRowID(id)
}

// statusBadgeClass maps a request's status to the badge class the pages
// render it with (issue 75): the open statuses — requested, scheduled —
// take the neutral accent badge, printed the success tint, and
// cancelled the alert tint. The queue rows and the model detail page's
// print-request section share it.
func statusBadgeClass(s queue.Status) string {
	switch s {
	case queue.StatusPrinted:
		return "badge badge-printed"
	case queue.StatusCancelled:
		return "badge badge-cancelled"
	default:
		return "badge"
	}
}
