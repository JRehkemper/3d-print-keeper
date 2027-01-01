// Package queue implements the print-request lifecycle (roadmap issue
// 015; ARCHITECTURE §8): print requests — "someone wants this model
// printed" — behind a service that enforces the status state machine.
// The queue UI (issue 016) builds on this service; until then the
// package has no callers, by design.
//
// The state machine lives here and nowhere else (the issue's rule for
// 016): requested → scheduled → printed; requested and scheduled may
// be cancelled; printed and cancelled are terminal. The CHECK
// constraint on print_request.status (migration 0007) is the schema's
// backstop, not the enforcement.
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
)

// Status is a print request's lifecycle state. The values mirror the
// CHECK constraint on print_request.status.
type Status string

const (
	// StatusRequested is a request waiting to be scheduled.
	StatusRequested Status = "requested"
	// StatusScheduled is a request that is on the printer's list.
	StatusScheduled Status = "scheduled"
	// StatusPrinted is a request that has been printed; terminal.
	StatusPrinted Status = "printed"
	// StatusCancelled is a request that was abandoned; terminal.
	StatusCancelled Status = "cancelled"
)

// transitions maps each status to the statuses reachable from it
// (ARCHITECTURE §8). Printed and cancelled are terminal: they map to
// the empty set. The map is the single source of truth for validity —
// handlers never decide what is allowed, and a status with no path to
// it (requested, as a target) can never be reached.
var transitions = map[Status]map[Status]bool{
	StatusRequested: {StatusScheduled: true, StatusCancelled: true},
	StatusScheduled: {StatusPrinted: true, StatusCancelled: true},
	StatusPrinted:   {},
	StatusCancelled: {},
}

// timestampColumn maps a transition target to the print_request column
// that records it. requested is never a target (no transition leads to
// it), so it has no column.
var timestampColumn = map[Status]string{
	StatusScheduled: "scheduled_at",
	StatusPrinted:   "printed_at",
	StatusCancelled: "cancelled_at",
}

// Request is one print_request row: what was requested (model, person),
// where it stands (Status, plus the timestamps of the transitions it
// went through), and its optional notes and chosen file.
type Request struct {
	ID           int64
	ModelID      int64
	PersonID     int64
	Status       Status
	RequestedAt  time.Time
	ScheduledAt  *time.Time
	PrintedAt    *time.Time
	CancelledAt  *time.Time
	Notes        *string
	ChosenFileID *int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// requestColumns is the column list every read selects and every write
// returns, in scan order.
const requestColumns = `id, model_id, person_id, status, requested_at,
	scheduled_at, printed_at, cancelled_at, notes, chosen_file_id,
	created_at, updated_at`

// requestSelect is the shared SELECT for every single-row read.
const requestSelect = `SELECT ` + requestColumns + ` FROM print_request`

// scanRequest scans one row (in requestColumns order) into a Request.
func scanRequest(row pgx.Row, r *Request) error {
	return row.Scan(&r.ID, &r.ModelID, &r.PersonID, &r.Status, &r.RequestedAt,
		&r.ScheduledAt, &r.PrintedAt, &r.CancelledAt, &r.Notes, &r.ChosenFileID,
		&r.CreatedAt, &r.UpdatedAt)
}

// Service creates and advances print requests. Every transition is
// validated against the state machine before it is written, and every
// write sets updated_at — the schema has no trigger for it.
type Service struct {
	pool *pgxpool.Pool
}

// New returns a *Service backed by pool.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// Create inserts a new print request for modelID by personID: status
// requested, requested_at (and created_at/updated_at) now. Empty notes
// are stored as NULL — the column is optional, like a model's
// description. The model and person must exist; the foreign keys reject
// anything else (SQLSTATE 23503, wrapped).
func (s *Service) Create(ctx context.Context, modelID, personID int64, notes string) (Request, error) {
	var notesArg *string
	if notes != "" {
		notesArg = &notes
	}

	var r Request
	err := scanRequest(s.pool.QueryRow(ctx,
		`INSERT INTO print_request (model_id, person_id, status, requested_at, notes, created_at, updated_at)
		 VALUES ($1, $2, 'requested', now(), $3, now(), now())
		 RETURNING `+requestColumns,
		modelID, personID, notesArg), &r)
	if err != nil {
		return Request{}, fmt.Errorf("queue: create print request: %w", err)
	}
	return r, nil
}

// Transition advances the request to status to and returns the updated
// row. The state machine (ARCHITECTURE §8) is the only source of truth:
// anything it does not list — a skip, a back-step, a transition out of
// printed or cancelled, an unknown status — is rejected with a wrapped
// errs.ErrInvalidTransition and the row is left untouched. The target's
// timestamp column (scheduled_at, printed_at, cancelled_at) is set to
// now along with updated_at.
//
// The write is conditional on the status the validation read: if the
// row moved in between, the error says so and the caller can re-read
// and retry. At single-owner personal scale this is a guard, not a hot
// path.
func (s *Service) Transition(ctx context.Context, id int64, to Status) (Request, error) {
	var current Request
	err := scanRequest(s.pool.QueryRow(ctx, requestSelect+` WHERE id = $1`, id), &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, fmt.Errorf("queue: transition request %d: %w", id, errs.ErrRequestNotFound)
	}
	if err != nil {
		return Request{}, fmt.Errorf("queue: transition request %d: %w", id, err)
	}

	if !transitions[current.Status][to] {
		return Request{}, fmt.Errorf("queue: transition request %d from %q to %q: %w",
			id, current.Status, to, errs.ErrInvalidTransition)
	}
	col, ok := timestampColumn[to]
	if !ok {
		// Unreachable while the state machine and the column map agree;
		// a disagreement is a programming error, not a user error.
		return Request{}, fmt.Errorf("queue: transition request %d to %q: no timestamp column", id, to)
	}

	var r Request
	err = scanRequest(s.pool.QueryRow(ctx,
		`UPDATE print_request SET status = $2, `+col+` = now(), updated_at = now()
		 WHERE id = $1 AND status = $3
		 RETURNING `+requestColumns,
		id, to, current.Status), &r)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, fmt.Errorf("queue: transition request %d: status changed concurrently, re-read and retry", id)
	}
	if err != nil {
		return Request{}, fmt.Errorf("queue: transition request %d: %w", id, err)
	}
	return r, nil
}

// ChooseFile records fileID as the request's chosen file — the G-code
// actually used — and returns the updated row. The file must exist and
// belong to the request's model (of any of its versions); anything else
// is rejected with a wrapped errs.ErrFileNotOfModel and the row is left
// untouched. Choosing is allowed in any state — it is data, not a
// transition; when to offer it is issue 016's call.
func (s *Service) ChooseFile(ctx context.Context, id int64, fileID int64) (Request, error) {
	var current Request
	err := scanRequest(s.pool.QueryRow(ctx, requestSelect+` WHERE id = $1`, id), &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, fmt.Errorf("queue: choose file for request %d: %w", id, errs.ErrRequestNotFound)
	}
	if err != nil {
		return Request{}, fmt.Errorf("queue: choose file for request %d: %w", id, err)
	}

	var one int
	err = s.pool.QueryRow(ctx,
		`SELECT 1 FROM file f JOIN model_version v ON v.id = f.version_id
		 WHERE f.id = $1 AND v.model_id = $2`, fileID, current.ModelID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, fmt.Errorf("queue: choose file %d for request %d: %w", fileID, id, errs.ErrFileNotOfModel)
	}
	if err != nil {
		return Request{}, fmt.Errorf("queue: choose file %d: %w", fileID, err)
	}

	var r Request
	err = scanRequest(s.pool.QueryRow(ctx,
		`UPDATE print_request SET chosen_file_id = $2, updated_at = now()
		 WHERE id = $1
		 RETURNING `+requestColumns,
		id, fileID), &r)
	if err != nil {
		return Request{}, fmt.Errorf("queue: choose file for request %d: %w", id, err)
	}
	return r, nil
}

// ListOpen returns the open requests — requested or scheduled — oldest
// first (requested_at, then id): the queue's processing order. An empty
// list is not an error.
func (s *Service) ListOpen(ctx context.Context) ([]Request, error) {
	return s.list(ctx, `status IN ('requested', 'scheduled')`)
}

// ListAll returns every request, oldest first (requested_at, then id).
func (s *Service) ListAll(ctx context.Context) ([]Request, error) {
	return s.list(ctx, ``)
}

// list runs one request listing. where is an optional SQL predicate —
// the constant fragments from ListOpen and ListAll, never user input —
// and empty means every row.
func (s *Service) list(ctx context.Context, where string) ([]Request, error) {
	query := requestSelect
	if where != "" {
		query += ` WHERE ` + where
	}
	query += ` ORDER BY requested_at ASC, id ASC`

	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("queue: list print requests: %w", err)
	}
	defer rows.Close()

	var requests []Request
	for rows.Next() {
		var r Request
		if err := scanRequest(rows, &r); err != nil {
			return nil, fmt.Errorf("queue: scan print request: %w", err)
		}
		requests = append(requests, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: iterate print requests: %w", err)
	}
	return requests, nil
}

// displayColumns qualifies requestColumns for the joined display reads
// (issue 016): the bare column list would be ambiguous across the joined
// model, person, and file tables. The order matches requestColumns —
// scanDisplayRequest scans them in that order.
const displayColumns = `pr.id, pr.model_id, pr.person_id, pr.status, pr.requested_at,
	pr.scheduled_at, pr.printed_at, pr.cancelled_at, pr.notes, pr.chosen_file_id,
	pr.created_at, pr.updated_at`

// displayFrom is the FROM/JOIN clause of every display read (issue
// 016): the request joined with its model and person, and — through a
// LEFT JOIN — the chosen G-code file (NULL while the request chose
// none).
const displayFrom = `FROM print_request pr
	JOIN model m ON m.id = pr.model_id
	JOIN person p ON p.id = pr.person_id
	LEFT JOIN file f ON f.id = pr.chosen_file_id`

// DisplayRequest is one print request joined for display (issue 016):
// the request itself plus the names the queue page shows — the model and
// the person it names, and the chosen G-code file's filename (nil while
// the request chose none).
type DisplayRequest struct {
	Request
	ModelName      string
	PersonName     string
	ChosenFileName *string
}

// scanDisplayRequest scans one joined display row: the print_request
// columns first (requestColumns order), then the model name, the person
// name, and the chosen file's filename — NULL while the request has no
// chosen file.
func scanDisplayRequest(row pgx.Row, d *DisplayRequest) error {
	return row.Scan(&d.ID, &d.ModelID, &d.PersonID,
		&d.Status, &d.RequestedAt,
		&d.ScheduledAt, &d.PrintedAt, &d.CancelledAt,
		&d.Notes, &d.ChosenFileID,
		&d.CreatedAt, &d.UpdatedAt,
		&d.ModelName, &d.PersonName, &d.ChosenFileName)
}

// ListEntries returns the print requests for display (issue 016): each
// request joined with its model and person names and, when it has one,
// the chosen file's filename. The listing is ordered by requested_at
// (then id) — the queue's processing order, like every listing here.
//
// statuses narrows the listing to those statuses; empty means the open
// requests (requested and scheduled), the queue page's default view.
// The statuses reach PostgreSQL as a text[] parameter — never
// interpolated. An empty listing is not an error.
func (s *Service) ListEntries(ctx context.Context, statuses ...Status) ([]DisplayRequest, error) {
	query := `SELECT ` + displayColumns + `, m.name, p.name, f.original_name ` + displayFrom
	// An empty listing defaults to the open requests (requested and
	// scheduled), the queue page's default view.
	if len(statuses) == 0 {
		statuses = []Status{StatusRequested, StatusScheduled}
	}
	names := make([]string, len(statuses))
	for i, st := range statuses {
		names[i] = string(st)
	}
	query += ` WHERE pr.status = ANY($1)`
	query += ` ORDER BY pr.requested_at ASC, pr.id ASC`

	rows, err := s.pool.Query(ctx, query, names)
	if err != nil {
		return nil, fmt.Errorf("queue: list print request entries: %w", err)
	}
	defer rows.Close()

	return scanEntries(rows)
}

// ListOpenForModel returns the open requests (requested and scheduled)
// of the model with the given id (issue 016): the model detail page
// shows them beside the model's versions. The same display shape and
// requested_at order as ListEntries; a model without open requests
// yields an empty list, not an error.
func (s *Service) ListOpenForModel(ctx context.Context, modelID int64) ([]DisplayRequest, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+displayColumns+`, m.name, p.name, f.original_name `+displayFrom+`
		 WHERE pr.model_id = $1 AND pr.status = ANY($2)
		 ORDER BY pr.requested_at ASC, pr.id ASC`,
		modelID, []string{string(StatusRequested), string(StatusScheduled)})
	if err != nil {
		return nil, fmt.Errorf("queue: list open requests of model %d: %w", modelID, err)
	}
	defer rows.Close()

	return scanEntries(rows)
}

// scanEntries collects the display rows of rows into a slice: the scan
// and iteration failure handling both display reads share.
func scanEntries(rows pgx.Rows) ([]DisplayRequest, error) {
	var entries []DisplayRequest
	for rows.Next() {
		var d DisplayRequest
		if err := scanDisplayRequest(rows, &d); err != nil {
			return nil, fmt.Errorf("queue: scan print request entry: %w", err)
		}
		entries = append(entries, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: iterate print request entries: %w", err)
	}
	return entries, nil
}

// GetDisplay returns the display entry of the request with the given
// id (issue 016): the request joined with its model and person names
// and the chosen file's filename — the same shape ListEntries returns,
// for a single row. A missing id yields a wrapped errs.ErrRequestNotFound,
// like the lifecycle writes. The queue page's HTMX path reads the row
// back after a transition to render the swapped fragment: what the
// database says, not what was asked for.
func (s *Service) GetDisplay(ctx context.Context, id int64) (DisplayRequest, error) {
	var d DisplayRequest
	err := scanDisplayRequest(s.pool.QueryRow(ctx,
		`SELECT `+displayColumns+`, m.name, p.name, f.original_name `+displayFrom+`
		 WHERE pr.id = $1`, id), &d)
	if errors.Is(err, pgx.ErrNoRows) {
		return DisplayRequest{}, fmt.Errorf("queue: get display entry %d: %w", id, errs.ErrRequestNotFound)
	}
	if err != nil {
		return DisplayRequest{}, fmt.Errorf("queue: get display entry %d: %w", id, err)
	}
	return d, nil
}
