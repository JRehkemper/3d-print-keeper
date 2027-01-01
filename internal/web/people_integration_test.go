//go:build integration

// This file holds the people-route integration tests (issue 010): create,
// duplicate name, edit, delete-unused, delete-referenced, and list,
// against a real scratch database. Run them with `make test-integration`;
// when no server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
//
// It lives in the internal test package (package web) because the
// delete-refuse branch hangs on the personInUse seam, which the tests
// swap for the "fake reference" the issue's test list asks for; the
// seam's default is the real print_request query (db.TestPersonInUse
// pins it).
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// defaultPeopleTestDatabaseURL matches the local compose stack
// (docker-compose.yml), like the db package's integration tests.
const defaultPeopleTestDatabaseURL = "postgres://keeper:keeper@localhost:5432/keeper?sslmode=disable"

// peopleScratchPool creates a fresh, uniquely named scratch database,
// migrates it, and returns a pool; the database is dropped when the test
// finishes. When no server is reachable the test skips with a clear
// message instead of failing or passing silently (GUIDELINES: Testing).
func peopleScratchPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()

	rawURL := os.Getenv("DATABASE_URL")
	if rawURL == "" {
		rawURL = defaultPeopleTestDatabaseURL
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("people: parse DATABASE_URL %q: %v", rawURL, err)
	}

	// Connect to the server's maintenance database to create the scratch
	// database.
	maintenance := *u
	maintenance.Path = "/postgres"
	conn, err := pgx.Connect(ctx, maintenance.String())
	if err != nil {
		t.Skipf("people: no reachable PostgreSQL at %q (%v); skipping — see docs/GUIDELINES.md (Testing)", rawURL, err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	name := fmt.Sprintf("keeper_people_test_%d", time.Now().UnixNano())
	quoted := pgx.Identifier{name}.Sanitize()

	if _, err := conn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("people: create test database %s: %v", name, err)
	}

	t.Cleanup(func() {
		// Cleanups run last-in-first-out and every test connection is
		// closed by then, so the drop cannot be blocked by an open
		// connection.
		if _, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted); err != nil {
			t.Errorf("people: drop test database %s: %v", name, err)
		}
	})

	testURL := *u
	testURL.Path = "/" + name

	if _, err := db.MigrateUp(ctx, testURL.String()); err != nil {
		t.Fatalf("people: migrate up: %v", err)
	}

	pool, err := db.Open(ctx, testURL.String())
	if err != nil {
		t.Fatalf("people: open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// peopleHandler returns a handler wired against a fresh scratch database.
// The people routes read the database only; Store and the static assets
// stay inert for these requests.
func peopleHandler(t *testing.T) (http.Handler, *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	pool := peopleScratchPool(ctx, t)
	return Handler(Deps{Pool: pool, Static: fstest.MapFS{}}), pool
}

// postForm posts url-encoded values to target and returns the recorder.
func postForm(t *testing.T, h http.Handler, target string, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	return rec
}

// redirectMsg follows a 303 redirect and returns the ?msg= parameter.
func redirectMsg(t *testing.T, rec *httptest.ResponseRecorder) string {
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
	if !strings.HasPrefix(u.Path, "/people") {
		t.Errorf("redirect target = %q, want the people pages", loc)
	}
	return u.Query().Get("msg")
}

// TestPeopleCreateAndList covers create and list (issue 010): the form
// posts, the redirect carries the message, and the list shows the person
// with its fields.
func TestPeopleCreateAndList(t *testing.T) {
	ctx := t.Context()
	h, pool := peopleHandler(t)

	rec := postForm(t, h, "/people/new", url.Values{
		"name":  {"Ada Lovelace"},
		"email": {"ada@example.com"},
		"notes": {"Analytical Engine, first programmer"},
	})
	if msg := redirectMsg(t, rec); msg != `Created "Ada Lovelace".` {
		t.Errorf("create message = %q", msg)
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/people/", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", rec2.Code)
	}
	body := rec2.Body.String()
	for _, want := range []string{"Ada Lovelace", "ada@example.com", "Analytical Engine, first programmer"} {
		if !strings.Contains(body, want) {
			t.Errorf("list missing %q: %s", want, body)
		}
	}

	// The row really is in the database.
	var count int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM person`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("person count = %d (err %v), want 1", count, err)
	}
}

// TestPeopleDuplicateName covers the acceptance criterion "creating a
// person with a duplicate name is rejected clearly" — and the empty-name
// path.
func TestPeopleDuplicateName(t *testing.T) {
	ctx := t.Context()
	h, pool := peopleHandler(t)

	rec := postForm(t, h, "/people/new", url.Values{"name": {"Ada"}})
	if msg := redirectMsg(t, rec); msg != `Created "Ada".` {
		t.Fatalf("first create message = %q", msg)
	}

	rec2 := postForm(t, h, "/people/new", url.Values{"name": {"Ada"}})
	if msg := redirectMsg(t, rec2); msg != `A person named "Ada" already exists.` {
		t.Errorf("duplicate message = %q, want the clear rejection", msg)
	}

	// The list still shows exactly one Ada.
	var count int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM person WHERE name = 'Ada'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("Ada count = %d (err %v), want 1", count, err)
	}

	// An empty name is refused before the database sees it.
	rec3 := postForm(t, h, "/people/new", url.Values{"name": {"   "}})
	if msg := redirectMsg(t, rec3); msg != "A name is required." {
		t.Errorf("empty-name message = %q", msg)
	}
}

// TestPeopleEdit covers edit (issue 010): the form comes pre-filled, the
// submit updates the fields, and the list reflects the change. A
// duplicate name on edit is refused like on create.
func TestPeopleEdit(t *testing.T) {
	ctx := t.Context()
	h, pool := peopleHandler(t)

	id, err := db.InsertPerson(ctx, pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// The edit form is pre-filled.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/people/%d/edit", id), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("edit form status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `value="Ada"`) {
		t.Errorf("edit form not pre-filled: %s", rec.Body.String())
	}

	// Saving changes name and adds an email.
	rec2 := postForm(t, h, fmt.Sprintf("/people/%d/edit", id), url.Values{
		"name":  {"Ada L."},
		"email": {"ada@example.com"},
	})
	// The handler formats the message with %q; mirror that here.
	want := fmt.Sprintf("Updated %q.", "Ada L.")
	if msg := redirectMsg(t, rec2); msg != want {
		t.Errorf("edit message = %q", msg)
	}

	var name string
	err = pool.QueryRow(ctx, `SELECT name FROM person WHERE id = $1`, id).Scan(&name)
	if err != nil || name != "Ada L." {
		t.Fatalf("name in db = %q (err %v), want Ada L.", name, err)
	}

	// Editing onto another person's name is refused.
	otherID, err := db.InsertPerson(ctx, pool, "Bob", nil, nil)
	if err != nil {
		t.Fatalf("seed Bob: %v", err)
	}
	rec3 := postForm(t, h, fmt.Sprintf("/people/%d/edit", otherID), url.Values{"name": {"Ada L."}})
	if msg := redirectMsg(t, rec3); msg != `A person named "Ada L." already exists.` {
		t.Errorf("duplicate-on-edit message = %q", msg)
	}
}

// TestPeopleDeleteUnused covers delete of an unreferenced person
// (issue 010): the row disappears and the list reflects it.
func TestPeopleDeleteUnused(t *testing.T) {
	ctx := t.Context()
	h, pool := peopleHandler(t)

	id, err := db.InsertPerson(ctx, pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rec := postForm(t, h, fmt.Sprintf("/people/%d/delete", id), nil)
	if msg := redirectMsg(t, rec); msg != `Deleted "Ada".` {
		t.Errorf("delete message = %q", msg)
	}

	var count int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM person`).Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("person count = %d (err %v), want 0", count, err)
	}
}

// TestPeopleDeleteRefusedWhenInUse covers the delete rule's refuse branch
// (issue 010): "delete only if unused by a print request — otherwise
// refuse with a clear message". The test swaps the personInUse seam for
// the fake reference the issue's test list asks for — the seam exists so
// this branch needs no seeded print request; the default is the real
// query against print_request (roadmap 015's schema), pinned by the
// db package's TestPersonInUse.
func TestPeopleDeleteRefusedWhenInUse(t *testing.T) {
	ctx := t.Context()
	h, pool := peopleHandler(t)

	id, err := db.InsertPerson(ctx, pool, "Ada", nil, nil)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// The fake reference: the seam reports the person as in use.
	orig := personInUse
	t.Cleanup(func() { personInUse = orig })
	personInUse = func(_ context.Context, _ *pgxpool.Pool, _ int64) (bool, error) {
		return true, nil
	}

	rec := postForm(t, h, fmt.Sprintf("/people/%d/delete", id), nil)
	if msg := redirectMsg(t, rec); msg != "This person is referenced by a print request and cannot be deleted." {
		t.Errorf("refuse message = %q", msg)
	}

	// The person is still there.
	var count int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM person`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("person count = %d (err %v), want 1 (refused delete)", count, err)
	}

	// With the seam restored, the same delete goes through — the refuse
	// branch is the seam's, not a dead end.
	personInUse = orig
	rec2 := postForm(t, h, fmt.Sprintf("/people/%d/delete", id), nil)
	if msg := redirectMsg(t, rec2); msg != `Deleted "Ada".` {
		t.Errorf("delete-after-restore message = %q", msg)
	}
}

// TestPeopleErrorPaths covers the table-driven error paths (issue 010):
// missing and malformed ids on every route.
func TestPeopleErrorPaths(t *testing.T) {
	h, _ := peopleHandler(t)

	t.Run("edit form 404s", func(t *testing.T) {
		tests := []struct {
			name   string
			target string
		}{
			{"missing id", "/people/999999/edit"},
			{"non-numeric id", "/people/abc/edit"},
			{"zero id", "/people/0/edit"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.target, nil))
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 404", tt.name, rec.Code)
				}
			})
		}
	})

	t.Run("writes redirect with a message", func(t *testing.T) {
		// The write routes are PRG: even for a missing id they redirect
		// back to the list with a clear message rather than 404ing —
		// the form came from a page that no longer exists. The edit
		// cases carry a name so the handler reaches the row lookup
		// (an empty form would hit the name check first).
		tests := []struct {
			name   string
			target string
			form   url.Values
			want   string
		}{
			{"edit missing", "/people/999999/edit", url.Values{"name": {"Ghost"}}, "That person does not exist."},
			{"delete missing", "/people/999999/delete", nil, "That person does not exist."},
			{"delete malformed", "/people/abc/delete", nil, "That person does not exist."},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := postForm(t, h, tt.target, tt.form)
				if msg := redirectMsg(t, rec); msg != tt.want {
					t.Errorf("message = %q, want %q", msg, tt.want)
				}
			})
		}
	})

	t.Run("list renders a message", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/people/?msg=hello+world", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "hello world") {
			t.Errorf("message not rendered: %s", rec.Body.String())
		}
	})

	t.Run("empty list placeholder", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/people/", nil))
		if !strings.Contains(rec.Body.String(), "No people yet") {
			t.Errorf("empty placeholder missing: %s", rec.Body.String())
		}
	})
}
