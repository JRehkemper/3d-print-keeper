//go:build integration

// This file holds the print queue page integration tests (issue 016):
// the list (GET /queue) — the default open view, the ?status= filter,
// the joined display columns (model, person, chosen G-code), the PRG
// message, and the unknown-filter fallback — against a real scratch
// database and blob store (db.NewTestDB). The requests are written
// through the queue service itself (issue 015's rule: the lifecycle
// lives in internal/queue); the page's own write routes land in the
// issue's follow-up commits. Run them with `make test-integration`;
// when no server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// TestQueueListPage covers the queue list page end to end (issue 016):
// the default view shows the open requests (requested + scheduled) in
// requested_at order and hides the terminal ones; the status filter
// narrows to one status, "all" shows every status, and an unknown value
// falls back to the default view instead of erroring. Every row carries
// the joined names — the model detail link, the person edit link, the
// status, and, once one is chosen, the G-code file's download link.
func TestQueueListPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	svc := queue.New(d.Pool)

	benchyID := seedModel(ctx, t, d, "Benchy", 1)

	// Wall Mount gets a file the request can choose.
	wallID := seedModel(ctx, t, d, "Wall Mount")
	wallVersionID := d.SeedVersion(ctx, t, wallID, 1, "version 1")
	wallFileID, _ := d.SeedFile(ctx, t, wallVersionID, "wall.gcode", "gcode", "gcode bytes")

	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}
	graceID, err := db.InsertPerson(ctx, d.Pool, "Grace", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	// r1: Benchy by Ada, with notes, backdated so the ordering is
	// deterministic (every service write stamps now()).
	r1, err := svc.Create(ctx, benchyID, adaID, "needs printing")
	if err != nil {
		t.Fatalf("Create r1: %v", err)
	}
	if _, err := d.Pool.Exec(ctx,
		`UPDATE print_request SET requested_at = $1 WHERE id = $2`,
		time.Now().Add(-time.Hour), r1.ID); err != nil {
		t.Fatalf("backdate r1: %v", err)
	}

	// r2: Wall Mount by Grace, no notes, its G-code file chosen.
	r2, err := svc.Create(ctx, wallID, graceID, "")
	if err != nil {
		t.Fatalf("Create r2: %v", err)
	}
	if _, err := svc.ChooseFile(ctx, r2.ID, wallFileID); err != nil {
		t.Fatalf("ChooseFile r2: %v", err)
	}

	// r3: requested → scheduled → printed (terminal).
	r3, err := svc.Create(ctx, benchyID, graceID, "")
	if err != nil {
		t.Fatalf("Create r3: %v", err)
	}
	if _, err := svc.Transition(ctx, r3.ID, queue.StatusScheduled); err != nil {
		t.Fatalf("schedule r3: %v", err)
	}
	if _, err := svc.Transition(ctx, r3.ID, queue.StatusPrinted); err != nil {
		t.Fatalf("print r3: %v", err)
	}

	// r4: requested → cancelled (terminal).
	r4, err := svc.Create(ctx, wallID, adaID, "")
	if err != nil {
		t.Fatalf("Create r4: %v", err)
	}
	if _, err := svc.Transition(ctx, r4.ID, queue.StatusCancelled); err != nil {
		t.Fatalf("cancel r4: %v", err)
	}

	t.Run("the default view shows open requests only", func(t *testing.T) {
		rec := get(t, h, "/queue/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			">Benchy</a>",        // r1's model link
			">Ada</a>",           // r1's person link
			">Grace</a>",         // r2's person link
			"<td>requested</td>", // r1's (and r2's) status cell
			"needs printing",     // r1's notes
		} {
			if !strings.Contains(body, want) {
				t.Errorf("default view lacks %q", want)
			}
		}
		// Terminal requests stay out of the default view.
		for _, unwanted := range []string{"<td>printed</td>", "<td>cancelled</td>"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("default view shows a terminal status: %s", body)
			}
		}
		// requested_at order: r1 (backdated) before r2.
		if strings.Index(body, ">Benchy</a>") > strings.Index(body, ">Wall Mount</a>") {
			t.Errorf("r2 listed before backdated r1: %s", body)
		}
	})

	t.Run("the chosen G-code file links to its download", func(t *testing.T) {
		rec := get(t, h, "/queue/")
		body := rec.Body.String()
		want := fmt.Sprintf(`<a href="/api/v1/files/%d/download">wall.gcode</a>`, wallFileID)
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %s", want, body)
		}
	})

	t.Run("the status filter narrows", func(t *testing.T) {
		tests := []struct {
			name     string
			path     string
			contains []string
			lacks    []string
		}{
			// The status checks name the exact table cell: the
			// filter's select echoes every status word, so a bare
			// ">requested<" would match the option markup too.
			{
				name:     "printed shows only the printed request",
				path:     "/queue/?status=printed",
				contains: []string{"<td>printed</td>"},
				lacks:    []string{"<td>requested</td>", "<td>scheduled</td>", "<td>cancelled</td>"},
			},
			{
				name:     "cancelled shows only the cancelled request",
				path:     "/queue/?status=cancelled",
				contains: []string{"<td>cancelled</td>"},
				lacks:    []string{"<td>requested</td>", "<td>scheduled</td>", "<td>printed</td>"},
			},
			{
				name:     "all shows every request",
				path:     "/queue/?status=all",
				contains: []string{"<td>requested</td>", "<td>printed</td>", "<td>cancelled</td>"},
			},
			{
				name:     "an unknown filter falls back to the default view",
				path:     "/queue/?status=bogus",
				contains: []string{"<td>requested</td>"},
				lacks:    []string{"<td>printed</td>", "<td>cancelled</td>"},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := get(t, h, tt.path)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200", rec.Code)
				}
				body := rec.Body.String()
				for _, want := range tt.contains {
					if !strings.Contains(body, want) {
						t.Errorf("%s lacks %q: %s", tt.path, want, body)
					}
				}
				for _, unwanted := range tt.lacks {
					if strings.Contains(body, unwanted) {
						t.Errorf("%s shows %q: %s", tt.path, unwanted, body)
					}
				}
			})
		}
	})

	t.Run("the filter echoes its selection", func(t *testing.T) {
		rec := get(t, h, "/queue/?status=printed")
		body := rec.Body.String()
		if !strings.Contains(body, `<option selected value="printed">`) {
			t.Errorf("filter does not echo the selection: %s", body)
		}
	})

	t.Run("a redirect message renders", func(t *testing.T) {
		rec := get(t, h, "/queue/?msg=hello+world")
		body := rec.Body.String()
		if !strings.Contains(body, `<p class="message">hello world</p>`) {
			t.Errorf("message missing: %s", body)
		}
	})
}

// TestQueueListPageEmpty covers the queue page's empty states (issue
// 016): a fresh archive shows the friendly "no open requests" line, and
// the status filter's empty results say so per status.
func TestQueueListPageEmpty(t *testing.T) {
	h, _ := archiveHandler(t)

	rec := get(t, h, "/queue/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "No open print requests.") {
		t.Errorf("empty queue lacks the friendly state: %s", rec.Body.String())
	}

	rec = get(t, h, "/queue/?status=printed")
	if !strings.Contains(rec.Body.String(), "No printed print requests.") {
		t.Errorf("empty filtered view lacks its message: %s", rec.Body.String())
	}
}
