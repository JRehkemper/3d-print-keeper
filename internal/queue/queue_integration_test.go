//go:build integration

// This file holds the print-request integration tests (issue 015;
// ARCHITECTURE §8): create, every valid and invalid transition, the
// terminal states, choose-file valid/invalid, FK enforcement, and the
// list endpoints — table-driven against a real scratch database
// (db.NewTestDB, the pattern of the search package's tests). Run them
// with `make test-integration`; when no server is reachable they skip
// with a clear message (docs/GUIDELINES.md, "Testing").
package queue_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/errs"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// sqlStateForeignKey is the SQLSTATE of a foreign-key violation — the
// constraint the schema must produce for a request naming a nonexistent
// model, person, or file (the constant of schema_integration_test.go,
// which lives in another package).
const sqlStateForeignKey = "23503" // foreign_key_violation

// fixture bundles a queue service over a fresh scratch database with
// the seed data the tests need: two models (each with one G-code file),
// and one person. pool is exposed for the raw-SQL schema test below.
type fixture struct {
	svc          *queue.Service
	pool         *pgxpool.Pool
	modelID      int64
	otherModelID int64
	personID     int64
	fileID       int64 // a file of modelID
	otherFileID  int64 // a file of otherModelID
}

// newFixture returns a fixture on a fresh scratch database.
func newFixture(ctx context.Context, t *testing.T) fixture {
	t.Helper()
	d := db.NewTestDB(ctx, t, "")

	modelID := d.SeedModel(ctx, t, "Benchy")
	otherModelID := d.SeedModel(ctx, t, "Wall Mount")

	personID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("seed person: %v", err)
	}

	v1 := d.SeedVersion(ctx, t, modelID, 1, "")
	fileID, _ := d.SeedFile(ctx, t, v1, "benchy.gcode", "gcode", "; gcode bytes")

	v2 := d.SeedVersion(ctx, t, otherModelID, 1, "")
	otherFileID, _ := d.SeedFile(ctx, t, v2, "wall.gcode", "gcode", "; gcode bytes")

	return fixture{
		svc:          queue.New(d.Pool),
		pool:         d.Pool,
		modelID:      modelID,
		otherModelID: otherModelID,
		personID:     personID,
		fileID:       fileID,
		otherFileID:  otherFileID,
	}
}

// requestIn returns a print request brought to status via the state
// machine's canonical paths: requested → scheduled → printed, or the
// cancellation path. It fails the test on any seeding error.
func requestIn(ctx context.Context, t *testing.T, f fixture, status queue.Status) queue.Request {
	t.Helper()
	req, err := f.svc.Create(ctx, f.modelID, f.personID, "")
	if err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	switch status {
	case queue.StatusScheduled:
		req, err = f.svc.Transition(ctx, req.ID, queue.StatusScheduled)
	case queue.StatusPrinted:
		req, err = f.svc.Transition(ctx, req.ID, queue.StatusScheduled)
		if err == nil {
			req, err = f.svc.Transition(ctx, req.ID, queue.StatusPrinted)
		}
	case queue.StatusCancelled:
		req, err = f.svc.Transition(ctx, req.ID, queue.StatusCancelled)
	}
	if err != nil {
		t.Fatalf("seed transition to %q: %v", status, err)
	}
	return req
}

// sameTime reports whether two optional timestamps hold the same
// instant — both NULL, or the same time. Two reads hand out separate
// *time.Time, so their pointers never compare equal.
func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// findRequest returns the request with the given id from a full
// listing, failing the test when it is absent — the "state unchanged"
// re-read of the error paths.
func findRequest(ctx context.Context, t *testing.T, f fixture, id int64) queue.Request {
	t.Helper()
	all, err := f.svc.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	for _, r := range all {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("request %d absent from ListAll", id)
	return queue.Request{}
}

// TestCreate covers the first acceptance criterion: a created request
// is in status requested with requested_at set, carries its notes (or
// NULL for empty notes), and the foreign keys reject unknown models and
// persons.
func TestCreate(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	t.Run("with notes", func(t *testing.T) {
		req, err := f.svc.Create(ctx, f.modelID, f.personID, "print it for the shelf")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if req.Status != queue.StatusRequested {
			t.Errorf("status = %q, want requested", req.Status)
		}
		if req.RequestedAt.IsZero() {
			t.Error("requested_at is zero, want now")
		}
		if req.Notes == nil || *req.Notes != "print it for the shelf" {
			t.Errorf("notes = %v, want %q", req.Notes, "print it for the shelf")
		}
		if req.ModelID != f.modelID || req.PersonID != f.personID {
			t.Errorf("model/person = %d/%d, want %d/%d", req.ModelID, req.PersonID, f.modelID, f.personID)
		}
		if req.ChosenFileID != nil || req.ScheduledAt != nil || req.PrintedAt != nil || req.CancelledAt != nil {
			t.Errorf("fresh request carries state it should not: %+v", req)
		}
	})

	t.Run("empty notes store NULL", func(t *testing.T) {
		req, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if req.Notes != nil {
			t.Errorf("notes = %v, want NULL", req.Notes)
		}
	})

	t.Run("unknown model is rejected by the foreign key", func(t *testing.T) {
		_, err := f.svc.Create(ctx, 999999, f.personID, "")
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("Create: err = %v, want a foreign-key violation", err)
		}
		if pgErr.Code != sqlStateForeignKey {
			t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, sqlStateForeignKey)
		}
	})

	t.Run("unknown person is rejected by the foreign key", func(t *testing.T) {
		_, err := f.svc.Create(ctx, f.modelID, 999999, "")
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("Create: err = %v, want a foreign-key violation", err)
		}
		if pgErr.Code != sqlStateForeignKey {
			t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, sqlStateForeignKey)
		}
	})

	t.Run("the chosen_file_id foreign key is enforced by the schema", func(t *testing.T) {
		// The service turns a bad file into errs.ErrFileNotOfModel
		// before writing (TestChooseFile); the schema's FK is the
		// backstop for any other writer — proven with raw SQL here.
		var id int64
		err := f.pool.QueryRow(ctx,
			`INSERT INTO print_request (model_id, person_id, status, chosen_file_id)
			 VALUES ($1, $2, 'requested', 999999) RETURNING id`,
			f.modelID, f.personID).Scan(&id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("raw insert: err = %v, want a foreign-key violation", err)
		}
		if pgErr.Code != sqlStateForeignKey {
			t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, sqlStateForeignKey)
		}
	})
}

// TestTransitions covers the state machine in one table: every valid
// transition (status plus its timestamp column), every invalid one
// (skips, back-steps, self-transitions, exits from the terminal states,
// and unknown statuses — each leaves the row untouched), and the
// missing-request path.
func TestTransitions(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	tests := []struct {
		name   string
		from   queue.Status
		to     queue.Status
		wantOK bool
	}{
		{"requested to scheduled", queue.StatusRequested, queue.StatusScheduled, true},
		{"scheduled to printed", queue.StatusScheduled, queue.StatusPrinted, true},
		{"requested to cancelled", queue.StatusRequested, queue.StatusCancelled, true},
		{"scheduled to cancelled", queue.StatusScheduled, queue.StatusCancelled, true},
		{"requested to printed skips scheduled", queue.StatusRequested, queue.StatusPrinted, false},
		{"scheduled to requested is a back-step", queue.StatusScheduled, queue.StatusRequested, false},
		{"requested to requested is a self-transition", queue.StatusRequested, queue.StatusRequested, false},
		{"scheduled to scheduled is a self-transition", queue.StatusScheduled, queue.StatusScheduled, false},
		{"printed to scheduled exits a terminal state", queue.StatusPrinted, queue.StatusScheduled, false},
		{"printed to cancelled exits a terminal state", queue.StatusPrinted, queue.StatusCancelled, false},
		{"printed to printed is terminal", queue.StatusPrinted, queue.StatusPrinted, false},
		{"cancelled to scheduled exits a terminal state", queue.StatusCancelled, queue.StatusScheduled, false},
		{"cancelled to printed exits a terminal state", queue.StatusCancelled, queue.StatusPrinted, false},
		{"cancelled to cancelled is terminal", queue.StatusCancelled, queue.StatusCancelled, false},
		{"scheduled to an unknown status", queue.StatusScheduled, queue.Status("bogus"), false},
		{"requested to an empty status", queue.StatusRequested, queue.Status(""), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := requestIn(ctx, t, f, tt.from)

			got, err := f.svc.Transition(ctx, req.ID, tt.to)

			if !tt.wantOK {
				if !errors.Is(err, errs.ErrInvalidTransition) {
					t.Fatalf("Transition(%q → %q): err = %v, want errs.ErrInvalidTransition", tt.from, tt.to, err)
				}
				// The row is untouched: same status, no new timestamps.
				after := findRequest(ctx, t, f, req.ID)
				if after.Status != tt.from {
					t.Errorf("status after the rejected transition = %q, want %q", after.Status, tt.from)
				}
				if !sameTime(after.ScheduledAt, req.ScheduledAt) ||
					!sameTime(after.PrintedAt, req.PrintedAt) ||
					!sameTime(after.CancelledAt, req.CancelledAt) {
					t.Errorf("timestamps changed by the rejected transition: %+v (was %+v)", after, req)
				}
				return
			}

			if err != nil {
				t.Fatalf("Transition(%q → %q): %v", tt.from, tt.to, err)
			}
			if got.Status != tt.to {
				t.Errorf("status = %q, want %q", got.Status, tt.to)
			}
			switch tt.to {
			case queue.StatusScheduled:
				if got.ScheduledAt == nil {
					t.Error("scheduled_at is NULL after scheduling")
				}
			case queue.StatusPrinted:
				if got.PrintedAt == nil {
					t.Error("printed_at is NULL after printing")
				}
			case queue.StatusCancelled:
				if got.CancelledAt == nil {
					t.Error("cancelled_at is NULL after cancelling")
				}
			}
		})
	}

	t.Run("a missing request is not found", func(t *testing.T) {
		_, err := f.svc.Transition(ctx, 999999, queue.StatusScheduled)
		if !errors.Is(err, errs.ErrRequestNotFound) {
			t.Errorf("err = %v, want errs.ErrRequestNotFound", err)
		}
	})
}

// TestChooseFile covers the file-choice criterion: a file of the
// request's model is accepted in any state (choosing is data, not a
// transition); a file of another model — or a file id that does not
// exist at all — is rejected with errs.ErrFileNotOfModel and leaves the
// row untouched; a missing request is not found.
func TestChooseFile(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	t.Run("a file of the request's model", func(t *testing.T) {
		req, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		got, err := f.svc.ChooseFile(ctx, req.ID, f.fileID)
		if err != nil {
			t.Fatalf("ChooseFile: %v", err)
		}
		if got.ChosenFileID == nil || *got.ChosenFileID != f.fileID {
			t.Errorf("chosen_file_id = %v, want %d", got.ChosenFileID, f.fileID)
		}
		if got.Status != queue.StatusRequested {
			t.Errorf("status = %q, want requested (choosing is not a transition)", got.Status)
		}
	})

	t.Run("a file of another model", func(t *testing.T) {
		req, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		_, err = f.svc.ChooseFile(ctx, req.ID, f.otherFileID)
		if !errors.Is(err, errs.ErrFileNotOfModel) {
			t.Errorf("err = %v, want errs.ErrFileNotOfModel", err)
		}
		after := findRequest(ctx, t, f, req.ID)
		if after.ChosenFileID != nil {
			t.Errorf("chosen_file_id = %d after the rejection, want NULL", *after.ChosenFileID)
		}
	})

	t.Run("a file id that does not exist", func(t *testing.T) {
		req, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		_, err = f.svc.ChooseFile(ctx, req.ID, 999999)
		if !errors.Is(err, errs.ErrFileNotOfModel) {
			t.Errorf("err = %v, want errs.ErrFileNotOfModel", err)
		}
	})

	t.Run("a printed request can still choose", func(t *testing.T) {
		req := requestIn(ctx, t, f, queue.StatusPrinted)
		got, err := f.svc.ChooseFile(ctx, req.ID, f.fileID)
		if err != nil {
			t.Fatalf("ChooseFile on a printed request: %v", err)
		}
		if got.ChosenFileID == nil || *got.ChosenFileID != f.fileID {
			t.Errorf("chosen_file_id = %v, want %d", got.ChosenFileID, f.fileID)
		}
	})

	t.Run("a missing request is not found", func(t *testing.T) {
		_, err := f.svc.ChooseFile(ctx, 999999, f.fileID)
		if !errors.Is(err, errs.ErrRequestNotFound) {
			t.Errorf("err = %v, want errs.ErrRequestNotFound", err)
		}
	})
}

// TestLists covers the listing endpoints: open means requested or
// scheduled, both lists are oldest first (requested_at, then id), and
// an empty queue lists nothing without erroring.
func TestLists(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	t.Run("an empty queue lists nothing", func(t *testing.T) {
		empty := newFixture(ctx, t)
		open, err := empty.svc.ListOpen(ctx)
		if err != nil {
			t.Fatalf("ListOpen: %v", err)
		}
		if len(open) != 0 {
			t.Errorf("ListOpen = %d requests, want 0", len(open))
		}
		all, err := empty.svc.ListAll(ctx)
		if err != nil {
			t.Fatalf("ListAll: %v", err)
		}
		if len(all) != 0 {
			t.Errorf("ListAll = %d requests, want 0", len(all))
		}
	})

	t.Run("open versus all, oldest first", func(t *testing.T) {
		r1, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create r1: %v", err)
		}
		r2, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create r2: %v", err)
		}
		r2, err = f.svc.Transition(ctx, r2.ID, queue.StatusScheduled)
		if err != nil {
			t.Fatalf("schedule r2: %v", err)
		}
		r3, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create r3: %v", err)
		}
		r3, err = f.svc.Transition(ctx, r3.ID, queue.StatusScheduled)
		if err != nil {
			t.Fatalf("schedule r3: %v", err)
		}
		r3, err = f.svc.Transition(ctx, r3.ID, queue.StatusPrinted)
		if err != nil {
			t.Fatalf("print r3: %v", err)
		}
		r4, err := f.svc.Create(ctx, f.modelID, f.personID, "")
		if err != nil {
			t.Fatalf("Create r4: %v", err)
		}
		r4, err = f.svc.Transition(ctx, r4.ID, queue.StatusCancelled)
		if err != nil {
			t.Fatalf("cancel r4: %v", err)
		}

		open, err := f.svc.ListOpen(ctx)
		if err != nil {
			t.Fatalf("ListOpen: %v", err)
		}
		if len(open) != 2 || open[0].ID != r1.ID || open[1].ID != r2.ID {
			t.Errorf("ListOpen = %d requests (%v), want [r1 r2] oldest first", len(open), open)
		}

		all, err := f.svc.ListAll(ctx)
		if err != nil {
			t.Fatalf("ListAll: %v", err)
		}
		if len(all) != 4 {
			t.Fatalf("ListAll = %d requests, want 4", len(all))
		}
		for i, want := range []int64{r1.ID, r2.ID, r3.ID, r4.ID} {
			if all[i].ID != want {
				t.Errorf("ListAll[%d] = %d, want %d", i, all[i].ID, want)
			}
		}
	})
}

// TestListEntries covers the issue 016 display read: every request
// arrives with its model and person names, the chosen file's filename
// appears once ChooseFile recorded one, the statuses filter narrows the
// listing, empty means open (requested + scheduled), and the order
// follows requested_at — which the test moves into the past by hand for
// the older row, since every service write stamps now().
func TestListEntries(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	t.Run("empty archive", func(t *testing.T) {
		entries, err := f.svc.ListEntries(ctx)
		if err != nil {
			t.Fatalf("ListEntries: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("empty archive listed %d entries, want 0", len(entries))
		}
	})

	// Two requests: Benchy by Ada with notes, Wall Mount by Ada without.
	r1, err := f.svc.Create(ctx, f.modelID, f.personID, "needs printing")
	if err != nil {
		t.Fatalf("Create r1: %v", err)
	}
	r2, err := f.svc.Create(ctx, f.otherModelID, f.personID, "")
	if err != nil {
		t.Fatalf("Create r2: %v", err)
	}

	// Move r1's requested_at into the past: the listing must order by
	// requested_at, not by insertion.
	if _, err := f.pool.Exec(ctx,
		`UPDATE print_request SET requested_at = $1 WHERE id = $2`,
		time.Now().Add(-time.Hour), r1.ID); err != nil {
		t.Fatalf("backdate r1: %v", err)
	}

	// r2 chooses its model's gcode file.
	if _, err := f.svc.ChooseFile(ctx, r2.ID, f.otherFileID); err != nil {
		t.Fatalf("ChooseFile r2: %v", err)
	}

	t.Run("default view: open, oldest first, names joined", func(t *testing.T) {
		entries, err := f.svc.ListEntries(ctx)
		if err != nil {
			t.Fatalf("ListEntries: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("ListEntries = %d entries, want 2", len(entries))
		}
		if entries[0].Request.ID != r1.ID || entries[1].Request.ID != r2.ID {
			t.Errorf("entries = [%d %d], want [%d %d] (requested_at order)",
				entries[0].Request.ID, entries[1].Request.ID, r1.ID, r2.ID)
		}
		if entries[0].ModelName != "Benchy" || entries[0].PersonName != "Ada" {
			t.Errorf("r1 entry names = %q / %q, want Benchy / Ada", entries[0].ModelName, entries[0].PersonName)
		}
		if entries[0].Request.Notes == nil || *entries[0].Request.Notes != "needs printing" {
			t.Errorf("r1 notes = %+v, want 'needs printing'", entries[0].Request.Notes)
		}
		if entries[0].ChosenFileName != nil {
			t.Errorf("r1 chose no file, ChosenFileName = %+v", entries[0].ChosenFileName)
		}
		if entries[1].ModelName != "Wall Mount" || entries[1].PersonName != "Ada" {
			t.Errorf("r2 entry names = %q / %q, want Wall Mount / Ada", entries[1].ModelName, entries[1].PersonName)
		}
		if entries[1].Request.Notes != nil {
			t.Errorf("r2 has no notes, Notes = %+v", entries[1].Request.Notes)
		}
		if entries[1].ChosenFileName == nil || *entries[1].ChosenFileName != "wall.gcode" {
			t.Errorf("r2 ChosenFileName = %+v, want wall.gcode", entries[1].ChosenFileName)
		}
	})

	t.Run("single status filter", func(t *testing.T) {
		if _, err := f.svc.Transition(ctx, r1.ID, queue.StatusScheduled); err != nil {
			t.Fatalf("schedule r1: %v", err)
		}
		entries, err := f.svc.ListEntries(ctx, queue.StatusScheduled)
		if err != nil {
			t.Fatalf("ListEntries(scheduled): %v", err)
		}
		if len(entries) != 1 || entries[0].Request.ID != r1.ID {
			t.Errorf("ListEntries(scheduled) = %+v, want exactly r1", entries)
		}
	})

	t.Run("multiple statuses union, still requested_at ordered", func(t *testing.T) {
		if _, err := f.svc.Transition(ctx, r2.ID, queue.StatusScheduled); err != nil {
			t.Fatalf("schedule r2: %v", err)
		}
		entries, err := f.svc.ListEntries(ctx, queue.StatusScheduled, queue.StatusPrinted)
		if err != nil {
			t.Fatalf("ListEntries(scheduled, printed): %v", err)
		}
		if len(entries) != 2 || entries[0].Request.ID != r1.ID || entries[1].Request.ID != r2.ID {
			t.Errorf("union listing = %+v, want [r1 r2]", entries)
		}
	})

	t.Run("terminal states list under their own status", func(t *testing.T) {
		if _, err := f.svc.Transition(ctx, r1.ID, queue.StatusPrinted); err != nil {
			t.Fatalf("print r1: %v", err)
		}
		if _, err := f.svc.Transition(ctx, r2.ID, queue.StatusCancelled); err != nil {
			t.Fatalf("cancel r2: %v", err)
		}
		printed, err := f.svc.ListEntries(ctx, queue.StatusPrinted)
		if err != nil {
			t.Fatalf("ListEntries(printed): %v", err)
		}
		if len(printed) != 1 || printed[0].Request.ID != r1.ID {
			t.Errorf("ListEntries(printed) = %+v, want exactly r1", printed)
		}
		cancelled, err := f.svc.ListEntries(ctx, queue.StatusCancelled)
		if err != nil {
			t.Fatalf("ListEntries(cancelled): %v", err)
		}
		if len(cancelled) != 1 || cancelled[0].Request.ID != r2.ID {
			t.Errorf("ListEntries(cancelled) = %+v, want exactly r2", cancelled)
		}
		// The default view now shows nothing: both requests are terminal.
		open, err := f.svc.ListEntries(ctx)
		if err != nil {
			t.Fatalf("ListEntries after terminal transitions: %v", err)
		}
		if len(open) != 0 {
			t.Errorf("open listing = %+v, want empty", open)
		}
	})
}

// TestListOpenForModel covers the model detail page's read (issue
// 016): the open requests (requested + scheduled) of one model, oldest
// first, with the joined names; the other model's requests and the
// terminal ones stay out. A model without open requests yields an empty
// list.
func TestListOpenForModel(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	// r1: Benchy, requested, backdated so the ordering is deterministic.
	r1, err := f.svc.Create(ctx, f.modelID, f.personID, "needs printing")
	if err != nil {
		t.Fatalf("Create r1: %v", err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE print_request SET requested_at = $1 WHERE id = $2`,
		time.Now().Add(-time.Hour), r1.ID); err != nil {
		t.Fatalf("backdate r1: %v", err)
	}
	// r2: Benchy, scheduled — also open.
	r2, err := f.svc.Create(ctx, f.modelID, f.personID, "")
	if err != nil {
		t.Fatalf("Create r2: %v", err)
	}
	if _, err := f.svc.Transition(ctx, r2.ID, queue.StatusScheduled); err != nil {
		t.Fatalf("schedule r2: %v", err)
	}
	// r3: Benchy, cancelled — terminal, out of the view.
	r3, err := f.svc.Create(ctx, f.modelID, f.personID, "")
	if err != nil {
		t.Fatalf("Create r3: %v", err)
	}
	if _, err := f.svc.Transition(ctx, r3.ID, queue.StatusCancelled); err != nil {
		t.Fatalf("cancel r3: %v", err)
	}
	// r4: the other model, requested — not this model's.
	r4, err := f.svc.Create(ctx, f.otherModelID, f.personID, "")
	if err != nil {
		t.Fatalf("Create r4: %v", err)
	}

	entries, err := f.svc.ListOpenForModel(ctx, f.modelID)
	if err != nil {
		t.Fatalf("ListOpenForModel: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("ListOpenForModel = %d entries, want the 2 open Benchy requests", len(entries))
	}
	// requested_at order: backdated r1 before r2.
	if entries[0].Request.ID != r1.ID || entries[1].Request.ID != r2.ID {
		t.Errorf("entries = [%d %d], want [%d %d]",
			entries[0].Request.ID, entries[1].Request.ID, r1.ID, r2.ID)
	}
	if entries[0].ModelName != "Benchy" || entries[0].PersonName != "Ada" {
		t.Errorf("names = %q / %q, want Benchy / Ada", entries[0].ModelName, entries[0].PersonName)
	}

	// The other model's view carries exactly r4 — the model filter.
	none, err := f.svc.ListOpenForModel(ctx, f.otherModelID)
	if err != nil {
		t.Fatalf("ListOpenForModel(other): %v", err)
	}
	if len(none) != 1 || none[0].Request.ID != r4.ID {
		t.Errorf("other model = %+v, want exactly r4", none)
	}

	// A model without open requests: cancel r4, the view goes empty.
	if _, err := f.svc.Transition(ctx, r4.ID, queue.StatusCancelled); err != nil {
		t.Fatalf("cancel r4: %v", err)
	}
	none, err = f.svc.ListOpenForModel(ctx, f.otherModelID)
	if err != nil {
		t.Fatalf("ListOpenForModel(other, cancelled): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("cancelled model = %+v, want empty", none)
	}
}

// TestGetDisplay covers the single-row display read (issue 016): the
// queue page's HTMX path reads a request back after a transition to
// render the swapped fragment. The entry carries the joined names and
// the chosen file's filename; a missing id yields errs.ErrRequestNotFound
// — the same sentinel the lifecycle writes use.
func TestGetDisplay(t *testing.T) {
	ctx := t.Context()
	f := newFixture(ctx, t)

	req, err := f.svc.Create(ctx, f.modelID, f.personID, "needs printing")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := f.svc.ChooseFile(ctx, req.ID, f.fileID); err != nil {
		t.Fatalf("ChooseFile: %v", err)
	}

	t.Run("existing request", func(t *testing.T) {
		d, err := f.svc.GetDisplay(ctx, req.ID)
		if err != nil {
			t.Fatalf("GetDisplay: %v", err)
		}
		if d.ID != req.ID || d.ModelID != f.modelID || d.PersonID != f.personID {
			t.Errorf("GetDisplay = %+v, want the request's ids", d)
		}
		if d.ModelName != "Benchy" || d.PersonName != "Ada" {
			t.Errorf("names = %q / %q, want Benchy / Ada", d.ModelName, d.PersonName)
		}
		if d.ChosenFileName == nil || *d.ChosenFileName != "benchy.gcode" {
			t.Errorf("ChosenFileName = %+v, want benchy.gcode", d.ChosenFileName)
		}
		if d.Request.Notes == nil || *d.Request.Notes != "needs printing" {
			t.Errorf("Notes = %+v, want 'needs printing'", d.Request.Notes)
		}
	})

	t.Run("missing request", func(t *testing.T) {
		_, err := f.svc.GetDisplay(ctx, 999999)
		if !errors.Is(err, errs.ErrRequestNotFound) {
			t.Errorf("GetDisplay(missing) error = %v, want errs.ErrRequestNotFound", err)
		}
	})
}
