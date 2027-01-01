package web

import (
	"log/slog"
	"net/http"
	"strings"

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
