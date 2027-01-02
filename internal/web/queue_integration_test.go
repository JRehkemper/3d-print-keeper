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
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// queueRedirectMsg asserts the PRG redirect (303) to the queue pages and
// returns the ?msg= value the redirect carries.
func queueRedirectMsg(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	res := rec.Result()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", res.StatusCode)
	}
	loc := res.Header.Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse location %q: %v", loc, err)
	}
	if !strings.HasPrefix(u.Path, "/queue") {
		t.Errorf("redirect target = %q, want the queue pages", loc)
	}
	return u.Query().Get("msg")
}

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
			">Benchy</a>",                          // r1's model link
			">Ada</a>",                             // r1's person link
			">Grace</a>",                           // r2's person link
			`<span class="badge">requested</span>`, // r1's (and r2's) status badge
			"needs printing",                       // r1's notes
		} {
			if !strings.Contains(body, want) {
				t.Errorf("default view lacks %q", want)
			}
		}
		// Terminal requests stay out of the default view.
		for _, unwanted := range []string{"badge badge-printed", "badge badge-cancelled"} {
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

	t.Run("the choose-file dropdown offers the model's G-code files", func(t *testing.T) {
		rec := get(t, h, "/queue/")
		body := rec.Body.String()
		// r1's Benchy row offers Benchy's one G-code file, unchosen.
		benchyFileID := seedModelFileID(ctx, t, d, benchyID)
		if !strings.Contains(body, fmt.Sprintf(`<option value="%d">Benchy-v1.gcode</option>`, benchyFileID)) {
			t.Errorf("Benchy row lacks the unchosen option: %s", body)
		}
		// r2's Wall Mount row echoes its chosen file as selected.
		if !strings.Contains(body, fmt.Sprintf(`<option selected value="%d">wall.gcode</option>`, wallFileID)) {
			t.Errorf("r2's chosen option is not selected: %s", body)
		}
		// The form posts the file id under file_id.
		if !strings.Contains(body, `name="file_id"`) {
			t.Errorf("choose form lacks the file_id field: %s", body)
		}
	})

	t.Run("the status filter narrows", func(t *testing.T) {
		tests := []struct {
			name     string
			path     string
			contains []string
			lacks    []string
		}{
			// The status checks name the exact badge markup: the
			// filter's select echoes every status word, so a bare
			// status word would match the option markup too.
			{
				name:     "printed shows only the printed request",
				path:     "/queue/?status=printed",
				contains: []string{`<span class="badge badge-printed">printed</span>`},
				lacks: []string{
					`<span class="badge">requested</span>`,
					`<span class="badge">scheduled</span>`,
					`<span class="badge badge-cancelled">cancelled</span>`,
				},
			},
			{
				name:     "cancelled shows only the cancelled request",
				path:     "/queue/?status=cancelled",
				contains: []string{`<span class="badge badge-cancelled">cancelled</span>`},
				lacks: []string{
					`<span class="badge">requested</span>`,
					`<span class="badge">scheduled</span>`,
					`<span class="badge badge-printed">printed</span>`,
				},
			},
			{
				name: "all shows every request",
				path: "/queue/?status=all",
				contains: []string{
					`<span class="badge">requested</span>`,
					`<span class="badge badge-printed">printed</span>`,
					`<span class="badge badge-cancelled">cancelled</span>`,
				},
			},
			{
				name:     "an unknown filter falls back to the default view",
				path:     "/queue/?status=bogus",
				contains: []string{`<span class="badge">requested</span>`},
				lacks: []string{
					`<span class="badge badge-printed">printed</span>`,
					`<span class="badge badge-cancelled">cancelled</span>`,
				},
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

// TestQueueNewFormPage covers the create-a-request form (issue 016):
// the dropdowns carry every model and every person, the notes textarea
// and the submit button are there, and the list page links to the form.
// An archive missing models or people gets the hint instead of an
// unusable form.
func TestQueueNewFormPage(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)

	benchyID := seedModel(ctx, t, d, "Benchy", 1)
	wallID := seedModel(ctx, t, d, "Wall Mount", 1)
	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	rec := get(t, h, "/queue/new")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<select name="model_id">`,
		fmt.Sprintf(`<option value="%d">Benchy</option>`, benchyID),
		fmt.Sprintf(`<option value="%d">Wall Mount</option>`, wallID),
		fmt.Sprintf(`<option value="%d">Ada</option>`, adaID),
		`<textarea name="notes"`,
		`<button type="submit">Create request</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %q: %s", want, body)
		}
	}

	// The list page links to the form.
	rec = get(t, h, "/queue/")
	if !strings.Contains(rec.Body.String(), `<a href="/queue/new">New print request</a>`) {
		t.Errorf("queue list lacks the create link: %s", rec.Body.String())
	}
}

// TestQueueNewFormPageEmpty covers the form's hint branch (issue 016):
// an archive without people (or models) cannot make a request, and the
// page says so instead of rendering an unusable form.
func TestQueueNewFormPageEmpty(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	seedModel(ctx, t, d, "Benchy", 1) // models exist, no people

	rec := get(t, h, "/queue/new")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "A print request names a model and a person") {
		t.Errorf("hint missing: %s", body)
	}
	if strings.Contains(body, `<select name="person_id">`) {
		t.Errorf("unusable form rendered: %s", body)
	}
}

// TestQueueNewSubmit covers the create form's submit (issue 016): a
// valid post creates the request through the queue service and redirects
// back to the list with a message (PRG) — the request then shows on the
// queue page. A missing, malformed, or non-positive id is refused with a
// message and nothing is written; an id that no longer exists (the
// foreign-key branch) is refused too.
func TestQueueNewSubmit(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	svc := queue.New(d.Pool)

	benchyID := seedModel(ctx, t, d, "Benchy", 1)
	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	t.Run("a valid post creates the request", func(t *testing.T) {
		rec := postForm(t, h, "/queue/new", url.Values{
			"model_id":  {fmt.Sprint(benchyID)},
			"person_id": {fmt.Sprint(adaID)},
			"notes":     {"needs printing"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "Print request created." {
			t.Errorf("msg = %q, want %q", msg, "Print request created.")
		}

		entries, err := svc.ListEntries(ctx)
		if err != nil {
			t.Fatalf("ListEntries: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("queue holds %d requests, want 1", len(entries))
		}
		if entries[0].ModelName != "Benchy" || entries[0].PersonName != "Ada" {
			t.Errorf("entry names = %q / %q, want Benchy / Ada", entries[0].ModelName, entries[0].PersonName)
		}
		if entries[0].Request.Notes == nil || *entries[0].Request.Notes != "needs printing" {
			t.Errorf("notes = %+v, want 'needs printing'", entries[0].Request.Notes)
		}

		// The PRG redirect's target shows it.
		rec = get(t, h, "/queue/")
		if !strings.Contains(rec.Body.String(), "needs printing") {
			t.Errorf("queue page lacks the new request: %s", rec.Body.String())
		}
	})

	t.Run("missing, malformed, or non-positive ids are refused", func(t *testing.T) {
		tests := []struct {
			name  string
			value url.Values
		}{
			{
				name:  "missing model id",
				value: url.Values{"person_id": {fmt.Sprint(adaID)}},
			},
			{
				name:  "missing person id",
				value: url.Values{"model_id": {fmt.Sprint(benchyID)}},
			},
			{
				name:  "malformed model id",
				value: url.Values{"model_id": {"abc"}, "person_id": {fmt.Sprint(adaID)}},
			},
			{
				name:  "non-positive person id",
				value: url.Values{"model_id": {fmt.Sprint(benchyID)}, "person_id": {"0"}},
			},
			{
				name:  "empty form",
				value: url.Values{},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := postForm(t, h, "/queue/new", tt.value)
				if msg := queueRedirectMsg(t, rec); msg != "Select a model and a person to request." {
					t.Errorf("msg = %q, want the refusal", msg)
				}
			})
		}
		entries, err := svc.ListEntries(ctx)
		if err != nil {
			t.Fatalf("ListEntries: %v", err)
		}
		if len(entries) != 1 { // only the valid one from the previous subtest
			t.Errorf("refusals wrote %d requests, want the queue untouched at 1", len(entries))
		}
	})

	t.Run("an id that no longer exists is refused", func(t *testing.T) {
		rec := postForm(t, h, "/queue/new", url.Values{
			"model_id":  {fmt.Sprint(benchyID)},
			"person_id": {"999999"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "That model or person no longer exists." {
			t.Errorf("msg = %q, want the stale-id refusal", msg)
		}
	})
}

// TestQueueStatusButtons covers the row buttons the queue page renders
// (issue 016): a requested row offers Schedule and Cancel, a scheduled
// row offers Mark printed and Cancel, and a terminal row offers none.
// Every button is a plain form post (the no-JS fallback) carrying the
// HTMX attributes that swap the re-read row in place.
func TestQueueStatusButtons(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	svc := queue.New(d.Pool)

	benchyID := seedModel(ctx, t, d, "Benchy", 1)
	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	requested, err := svc.Create(ctx, benchyID, adaID, "")
	if err != nil {
		t.Fatalf("Create requested: %v", err)
	}
	scheduled, err := svc.Create(ctx, benchyID, adaID, "")
	if err != nil {
		t.Fatalf("Create scheduled: %v", err)
	}
	if _, err := svc.Transition(ctx, scheduled.ID, queue.StatusScheduled); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	printed, err := svc.Create(ctx, benchyID, adaID, "")
	if err != nil {
		t.Fatalf("Create printed: %v", err)
	}
	if _, err := svc.Transition(ctx, printed.ID, queue.StatusScheduled); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	if _, err := svc.Transition(ctx, printed.ID, queue.StatusPrinted); err != nil {
		t.Fatalf("print: %v", err)
	}

	rec := get(t, h, "/queue/?status=all")
	body := rec.Body.String()

	// The requested row offers the Schedule and Cancel buttons — and
	// no Mark printed. The checks name the button markup (">label<"),
	// not the bare word: the row's meta line carries the words
	// "Requested", "Scheduled", and so on as date labels.
	requestedRow := rowHTML(t, body, requested.ID)
	for _, want := range []string{">Schedule<", ">Cancel<"} {
		if !strings.Contains(requestedRow, want) {
			t.Errorf("requested row lacks %q: %s", want, requestedRow)
		}
	}
	if strings.Contains(requestedRow, ">Mark printed<") {
		t.Errorf("requested row offers Mark printed: %s", requestedRow)
	}

	// The scheduled row offers Mark printed and Cancel — and no
	// Schedule.
	scheduledRow := rowHTML(t, body, scheduled.ID)
	for _, want := range []string{">Mark printed<", ">Cancel<"} {
		if !strings.Contains(scheduledRow, want) {
			t.Errorf("scheduled row lacks %q: %s", want, scheduledRow)
		}
	}
	if strings.Contains(scheduledRow, ">Schedule<") {
		t.Errorf("scheduled row offers Schedule: %s", scheduledRow)
	}

	// The terminal (printed) row offers no status button — the state
	// machine has nowhere left to go. The choose-file form is data, not
	// a transition (queue.ChooseFile allows it in any state), so it
	// stays on every row that has G-code files.
	printedRow := rowHTML(t, body, printed.ID)
	for _, unwanted := range []string{">Schedule<", ">Mark printed<", ">Cancel<"} {
		if strings.Contains(printedRow, unwanted) {
			t.Errorf("printed row offers a status button %q: %s", unwanted, printedRow)
		}
	}

	// Every button is a plain form post with the HTMX swap attributes.
	for _, want := range []string{
		`method="post"`,
		`hx-post=`,
		`hx-target=`,
		`hx-swap="outerHTML"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("buttons lack %q: %s", want, body)
		}
	}
}

// rowHTML extracts the card of the request row with the given id from
// a rendered queue page, failing the test when the row is absent.
func rowHTML(t *testing.T, body string, id int64) string {
	t.Helper()
	target := fmt.Sprintf(`id="request-%d"`, id)
	start := strings.Index(body, target)
	if start < 0 {
		t.Fatalf("row %d absent from the page", id)
	}
	end := strings.Index(body[start:], "</article>")
	if end < 0 {
		t.Fatalf("row %d has no closing </article>", id)
	}
	return body[start : start+end+len("</article>")]
}

// TestQueueStatusTransition covers the status button's POST end to end
// (issue 016) on both of its paths. A plain form post redirects back to
// the queue list with the outcome in ?msg= (the no-JS fallback); an htmx
// request (HX-Request) gets the swapped fragment — on success the re-read
// row, on a rejected transition the message paragraph. The state machine
// (issue 015) is the only gate: a skipped transition, a back-step out of
// a terminal state, and an unknown target are all refused with the row
// left untouched.
func TestQueueStatusTransition(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	svc := queue.New(d.Pool)

	benchyID := seedModel(ctx, t, d, "Benchy", 1)
	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	t.Run("a valid transition moves the request (plain)", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"scheduled"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "Request scheduled." {
			t.Errorf("msg = %q, want %q", msg, "Request scheduled.")
		}
		// The row now reads scheduled — the state the service wrote.
		got := findRequestByID(ctx, t, svc, req.ID)
		if got.Status != queue.StatusScheduled {
			t.Errorf("status = %q, want scheduled", got.Status)
		}
		if got.ScheduledAt == nil {
			t.Error("ScheduledAt is nil after scheduling")
		}
	})

	t.Run("a valid transition swaps the re-read row (htmx)", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postFormHX(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"scheduled"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		// The fragment is the row alone — no layout chrome.
		if !strings.Contains(body, fmt.Sprintf(`id="request-%d"`, req.ID)) {
			t.Errorf("fragment lacks the row id: %s", body)
		}
		if strings.Contains(body, "<!DOCTYPE") || strings.Contains(body, "<nav") {
			t.Errorf("fragment carries page chrome: %s", body)
		}
		if !strings.Contains(body, `<span class="badge">scheduled</span>`) {
			t.Errorf("fragment lacks the new status: %s", body)
		}
	})

	t.Run("an impossible transition is refused, row untouched (plain)", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		// requested → printed skips scheduled; the state machine refuses.
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"printed"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "That transition is not allowed." {
			t.Errorf("msg = %q, want the refusal", msg)
		}
		if got := findRequestByID(ctx, t, svc, req.ID); got.Status != queue.StatusRequested {
			t.Errorf("status = %q, want the untouched requested", got.Status)
		}
	})

	t.Run("an impossible transition swaps the message (htmx)", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postFormHX(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"printed"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `<p class="message">That transition is not allowed.</p>`) {
			t.Errorf("fragment lacks the message: %s", body)
		}
		// The row is not swapped: no row id in a message-only fragment.
		if strings.Contains(body, fmt.Sprintf(`id="request-%d"`, req.ID)) {
			t.Errorf("rejection fragment carries the row: %s", body)
		}
	})

	t.Run("a terminal row offers no way out", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if _, err := svc.Transition(ctx, req.ID, queue.StatusScheduled); err != nil {
			t.Fatalf("schedule: %v", err)
		}
		if _, err := svc.Transition(ctx, req.ID, queue.StatusPrinted); err != nil {
			t.Fatalf("print: %v", err)
		}
		// Even the "valid-looking" back-step is refused by the machine.
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"scheduled"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "That transition is not allowed." {
			t.Errorf("msg = %q, want the refusal", msg)
		}
		if got := findRequestByID(ctx, t, svc, req.ID); got.Status != queue.StatusPrinted {
			t.Errorf("status = %q, want the untouched printed", got.Status)
		}
	})

	t.Run("an unknown target is refused", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/status", req.ID), url.Values{
			"status": {"teleported"},
		})
		if msg := queueRedirectMsg(t, rec); msg != "That transition is not allowed." {
			t.Errorf("msg = %q, want the refusal", msg)
		}
	})

	t.Run("a missing request gets the 404 page", func(t *testing.T) {
		rec := postForm(t, h, "/queue/999999/status", url.Values{"status": {"scheduled"}})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Page not found") {
			t.Errorf("404 page missing: %s", rec.Body.String())
		}
	})

	t.Run("a non-numeric id gets the 404 page", func(t *testing.T) {
		rec := postForm(t, h, "/queue/abc/status", url.Values{"status": {"scheduled"}})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

// seedModelFileID returns the id of modelID's first G-code file — the
// option the choose-file dropdowns offer — failing the test when the
// model has none.
func seedModelFileID(ctx context.Context, t *testing.T, d *db.TestDB, modelID int64) int64 {
	t.Helper()
	files, err := db.ListGcodeFilesOfModel(ctx, d.Pool, modelID)
	if err != nil {
		t.Fatalf("ListGcodeFilesOfModel: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("model %d has no G-code files", modelID)
	}
	return files[0].ID
}

// findRequestByID re-reads a request by id from the queue's own listing,
// failing the test when it is absent — the "state unchanged" re-read of
// the refusal paths.
func findRequestByID(ctx context.Context, t *testing.T, svc *queue.Service, id int64) queue.Request {
	t.Helper()
	all, err := svc.ListAll(ctx)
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

// TestQueueChooseFile covers the choose-file form end to end (issue
// 016): a valid choice is recorded by queue.ChooseFile — which verifies
// the file belongs to the request's model — and the outcome travels back
// in ?msg=, the plain form post's PRG fallback. A file of another model,
// a malformed or missing file_id, a missing request, and a non-numeric
// id are each refused their own way.
func TestQueueChooseFile(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	svc := queue.New(d.Pool)

	benchyID := d.SeedModel(ctx, t, "Benchy")
	benchyVersionID := d.SeedVersion(ctx, t, benchyID, 1, "version 1")
	benchyFileID, _ := d.SeedFile(ctx, t, benchyVersionID, "benchy.gcode", "gcode", "gcode bytes")

	wallID := seedModel(ctx, t, d, "Wall Mount", 1)
	wallFileID := seedModelFileID(ctx, t, d, wallID)

	adaID, err := db.InsertPerson(ctx, d.Pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("InsertPerson: %v", err)
	}

	t.Run("a valid choice is recorded", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/choose", req.ID), url.Values{
			"file_id": {fmt.Sprint(benchyFileID)},
		})
		if msg := queueRedirectMsg(t, rec); msg != "G-code file chosen." {
			t.Errorf("msg = %q, want %q", msg, "G-code file chosen.")
		}
		// The request now names the chosen file — the service wrote it.
		disp, err := svc.GetDisplay(ctx, req.ID)
		if err != nil {
			t.Fatalf("GetDisplay: %v", err)
		}
		if disp.ChosenFileID == nil || *disp.ChosenFileID != benchyFileID {
			t.Errorf("ChosenFileID = %+v, want %d", disp.ChosenFileID, benchyFileID)
		}
		if disp.ChosenFileName == nil || *disp.ChosenFileName != "benchy.gcode" {
			t.Errorf("ChosenFileName = %+v, want benchy.gcode", disp.ChosenFileName)
		}
	})

	t.Run("a file of another model is refused", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		rec := postForm(t, h, fmt.Sprintf("/queue/%d/choose", req.ID), url.Values{
			"file_id": {fmt.Sprint(wallFileID)},
		})
		if msg := queueRedirectMsg(t, rec); msg != "That file does not belong to the request's model." {
			t.Errorf("msg = %q, want the foreign-file refusal", msg)
		}
		// Nothing was chosen.
		if got := findRequestByID(ctx, t, svc, req.ID); got.ChosenFileID != nil {
			t.Errorf("ChosenFileID = %+v, want nil after the refusal", got.ChosenFileID)
		}
	})

	t.Run("a missing, malformed, or non-positive file_id is refused", func(t *testing.T) {
		req, err := svc.Create(ctx, benchyID, adaID, "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		for _, values := range []url.Values{
			{},                   // the field is absent
			{"file_id": {"abc"}}, // not a number
			{"file_id": {"0"}},   // not positive
			{"file_id": {"-3"}},  // negative
		} {
			rec := postForm(t, h, fmt.Sprintf("/queue/%d/choose", req.ID), values)
			if msg := queueRedirectMsg(t, rec); msg != "Choose one of the model's G-code files." {
				t.Errorf("values %v: msg = %q, want the refusal", values, msg)
			}
		}
	})

	t.Run("a missing request gets the 404 page", func(t *testing.T) {
		rec := postForm(t, h, "/queue/999999/choose", url.Values{
			"file_id": {fmt.Sprint(benchyFileID)},
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Page not found") {
			t.Errorf("404 page missing: %s", rec.Body.String())
		}
	})

	t.Run("a non-numeric id gets the 404 page", func(t *testing.T) {
		rec := postForm(t, h, "/queue/abc/choose", url.Values{
			"file_id": {fmt.Sprint(benchyFileID)},
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}
