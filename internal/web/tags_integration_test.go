//go:build integration

// This file holds the tag-route integration tests (issue 009): the tag
// list and its create form, the model detail page's tag management
// (assign/remove with their error paths), and the ?tag= filter of the
// model list with its pagination, against a real scratch database and
// blob store (db.NewTestDB). Run them with `make test-integration`; when
// no server is reachable they skip with a clear message
// (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/queue"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

// tagHandler returns a handler wired against a fresh scratch database
// and blob store — tag routes read and write the database only, so the
// archive handler's shape suffices (issue 009). Queue rides along: the
// model detail page the tag forms redirect back to reads the model's
// open print requests (issue 016).
func tagHandler(t *testing.T) (http.Handler, *db.TestDB) {
	t.Helper()
	ctx := t.Context()
	d := db.NewTestDB(ctx, t, "")
	return web.Handler(web.Deps{
		Pool:   d.Pool,
		Store:  d.Store,
		Queue:  queue.New(d.Pool),
		Static: testStaticFS(),
	}), d
}

// postForm performs an urlencoded form POST and returns the recorder,
// failing on transport errors. (The people suite has its own copy in
// the internal test package — a different package cannot share it.)
func postForm(t *testing.T, h http.Handler, target string, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestTagsPage covers the tag list end to end (issue 009): the empty
// page, creating a tag through the form (with description), the
// duplicate-name rejection (case-insensitive), the empty-name refusal,
// the name's link to the filtered model list, and the usage counts
// after assignment.
func TestTagsPage(t *testing.T) {
	ctx := t.Context()
	h, d := tagHandler(t)

	t.Run("empty page", func(t *testing.T) {
		rec := get(t, h, "/tags/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No tags yet") {
			t.Errorf("empty list body lacks the placeholder: %s", rec.Body.String())
		}
	})

	t.Run("create with description", func(t *testing.T) {
		rec := postForm(t, h, "/tags/new", url.Values{
			"name":        {"shelf"},
			"description": {"For the garage shelf."},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG)", rec.Code)
		}
		if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/tags/") || !strings.Contains(loc, "msg=") {
			t.Fatalf("redirect target = %q, want the tag list with a message", loc)
		}

		rec2 := get(t, h, rec.Header().Get("Location"))
		body := rec2.Body.String()
		for _, want := range []string{
			`Created tag &#34;shelf&#34;.`,
			"shelf",
			"For the garage shelf.",
			`href="/models/?tag=shelf"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("tag list lacks %q: %s", want, body)
			}
		}
		// Usage count starts at zero.
		if !strings.Contains(body, "<td>0</td>") {
			t.Errorf("usage count missing: %s", body)
		}
	})

	t.Run("duplicate name, case-insensitive", func(t *testing.T) {
		rec := postForm(t, h, "/tags/new", url.Values{"name": {"SHELF"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG)", rec.Code)
		}
		rec2 := get(t, h, rec.Header().Get("Location"))
		if !strings.Contains(rec2.Body.String(), `A tag named &#34;shelf&#34; already exists.`) {
			t.Errorf("duplicate message missing: %s", rec2.Body.String())
		}
		// Still exactly one tag.
		var n int64
		if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM tag`).Scan(&n); err != nil {
			t.Fatalf("count tags: %v", err)
		}
		if n != 1 {
			t.Errorf("tags = %d, want 1", n)
		}
	})

	t.Run("empty name", func(t *testing.T) {
		rec := postForm(t, h, "/tags/new", url.Values{"name": {"   "}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG)", rec.Code)
		}
		rec2 := get(t, h, rec.Header().Get("Location"))
		if !strings.Contains(rec2.Body.String(), "A name is required.") {
			t.Errorf("empty-name message missing: %s", rec2.Body.String())
		}
	})

	t.Run("usage counts", func(t *testing.T) {
		var tagID int64
		if err := d.Pool.QueryRow(ctx, `SELECT id FROM tag WHERE name = 'shelf'`).Scan(&tagID); err != nil {
			t.Fatalf("find tag id: %v", err)
		}
		modelID := seedModel(ctx, t, d, "bracket", 1)
		if err := db.AssignTag(ctx, d.Pool, modelID, tagID); err != nil {
			t.Fatalf("AssignTag: %v", err)
		}
		rec := get(t, h, "/tags/")
		if !strings.Contains(rec.Body.String(), "<td>1</td>") {
			t.Errorf("usage count after assignment missing: %s", rec.Body.String())
		}
	})
}

// TestModelTagManagement covers the detail page's tag section (issue
// 009): the add form lists the existing tags, assigning shows the tag
// with its remove form, removing takes it away, and the error paths
// (missing model, missing tag, missing form field) answer 404 or a
// message — never a 500.
func TestModelTagManagement(t *testing.T) {
	ctx := t.Context()
	h, d := tagHandler(t)

	modelID := seedModel(ctx, t, d, "bracket", 1)
	detail := fmt.Sprintf("/models/%d", modelID)

	// Before any tag exists: the section points at the tags page.
	rec := get(t, h, detail)
	if !strings.Contains(rec.Body.String(), "No tags exist yet") {
		t.Errorf("detail page lacks the no-tags note: %s", rec.Body.String())
	}

	// Create a tag through the form, then the detail page's add form
	// offers it.
	rec = postForm(t, h, "/tags/new", url.Values{"name": {"shelf"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create tag: status = %d, want 303", rec.Code)
	}
	var tagID int64
	if err := d.Pool.QueryRow(ctx, `SELECT id FROM tag WHERE name = 'shelf'`).Scan(&tagID); err != nil {
		t.Fatalf("find tag id: %v", err)
	}
	rec = get(t, h, detail)
	if !strings.Contains(rec.Body.String(), fmt.Sprintf(`value="%d"`, tagID)) {
		t.Errorf("add form does not offer the tag: %s", rec.Body.String())
	}

	// Assign: the redirect lands on the detail page, which shows the tag
	// with its remove form.
	rec = postForm(t, h, fmt.Sprintf("/models/%d/tags/assign", modelID), url.Values{"tag_id": {fmt.Sprint(tagID)}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("assign: status = %d, want 303 (PRG)", rec.Code)
	}
	rec2 := get(t, h, rec.Header().Get("Location"))
	body := rec2.Body.String()
	if !strings.Contains(body, "Tag assigned.") || !strings.Contains(body, `href="/models/?tag=shelf"`) {
		t.Errorf("detail page after assign lacks the message or the tag link: %s", body)
	}
	if !strings.Contains(body, fmt.Sprintf("/models/%d/tags/remove", modelID)) {
		t.Errorf("remove form missing: %s", body)
	}

	// Remove: the tag is gone again.
	rec = postForm(t, h, fmt.Sprintf("/models/%d/tags/remove", modelID), url.Values{"tag_id": {fmt.Sprint(tagID)}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("remove: status = %d, want 303 (PRG)", rec.Code)
	}
	rec2 = get(t, h, rec.Header().Get("Location"))
	if !strings.Contains(rec2.Body.String(), "Tag removed.") || !strings.Contains(rec2.Body.String(), "No tags yet.") {
		t.Errorf("detail page after remove lacks the message or the empty state: %s", rec2.Body.String())
	}

	// Error paths — never a 500.
	t.Run("missing model", func(t *testing.T) {
		rec := postForm(t, h, "/models/999999/tags/assign", url.Values{"tag_id": {fmt.Sprint(tagID)}})
		if rec.Code != http.StatusNotFound {
			t.Errorf("assign to missing model: status = %d, want 404", rec.Code)
		}
		rec = postForm(t, h, "/models/999999/tags/remove", url.Values{"tag_id": {fmt.Sprint(tagID)}})
		if rec.Code != http.StatusNotFound {
			t.Errorf("remove from missing model: status = %d, want 404", rec.Code)
		}
	})

	t.Run("missing tag", func(t *testing.T) {
		rec := postForm(t, h, fmt.Sprintf("/models/%d/tags/assign", modelID), url.Values{"tag_id": {"999999"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG message)", rec.Code)
		}
		rec2 := get(t, h, rec.Header().Get("Location"))
		if !strings.Contains(rec2.Body.String(), "That tag does not exist.") {
			t.Errorf("missing-tag message absent: %s", rec2.Body.String())
		}
	})

	t.Run("missing form field", func(t *testing.T) {
		rec := postForm(t, h, fmt.Sprintf("/models/%d/tags/assign", modelID), url.Values{})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG message)", rec.Code)
		}
		rec2 := get(t, h, rec.Header().Get("Location"))
		if !strings.Contains(rec2.Body.String(), "Pick a tag to add.") {
			t.Errorf("no-tag-selected message absent: %s", rec2.Body.String())
		}
	})

	t.Run("remove unassigned link", func(t *testing.T) {
		rec := postForm(t, h, fmt.Sprintf("/models/%d/tags/remove", modelID), url.Values{"tag_id": {fmt.Sprint(tagID)}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG message)", rec.Code)
		}
		rec2 := get(t, h, rec.Header().Get("Location"))
		if !strings.Contains(rec2.Body.String(), "That tag is not assigned to this model.") {
			t.Errorf("unassigned-link message absent: %s", rec2.Body.String())
		}
	})
}

// TestModelsTagFilter covers the ?tag= filter (issue 009): only the
// models carrying the tag show up, pagination and the sort links carry
// the filter, the filter indicator renders, a case-different query
// matches the stored (lowercase) name, and an unknown tag reports an
// empty filtered list.
func TestModelsTagFilter(t *testing.T) {
	ctx := t.Context()
	h, d := tagHandler(t)

	tagID, err := db.InsertTag(ctx, d.Pool, "shelf", nil)
	if err != nil {
		t.Fatalf("InsertTag: %v", err)
	}

	a := seedModel(ctx, t, d, "a-bracket", 1)
	b := seedModel(ctx, t, d, "b-bracket", 1)
	seedModel(ctx, t, d, "c-other", 1)
	if err := db.AssignTag(ctx, d.Pool, a, tagID); err != nil {
		t.Fatalf("AssignTag a: %v", err)
	}
	if err := db.AssignTag(ctx, d.Pool, b, tagID); err != nil {
		t.Fatalf("AssignTag b: %v", err)
	}

	t.Run("filtered list", func(t *testing.T) {
		rec := get(t, h, "/models/?tag=shelf")
		body := rec.Body.String()
		if !strings.Contains(body, "a-bracket") || !strings.Contains(body, "b-bracket") {
			t.Errorf("filtered list missing tagged models: %s", body)
		}
		if strings.Contains(body, "c-other") {
			t.Errorf("filtered list includes the untagged model: %s", body)
		}
		if !strings.Contains(body, "Filtered by tag") {
			t.Errorf("filter indicator missing: %s", body)
		}
		// The sort links carry the filter (& renders escaped in HTML).
		if !strings.Contains(body, "/models/?page=1&amp;sort=updated&amp;tag=shelf") {
			t.Errorf("sort link does not carry the tag filter: %s", body)
		}
	})

	t.Run("pagination under the filter", func(t *testing.T) {
		rec := get(t, h, "/models/?tag=shelf&size=1&page=2")
		body := rec.Body.String()
		if !strings.Contains(body, "b-bracket") || strings.Contains(body, "a-bracket") {
			t.Errorf("page 2 of the filtered list is wrong: %s", body)
		}
		if !strings.Contains(body, "Page 2 of 2") {
			t.Errorf("pagination line wrong: %s", body)
		}
		// The Previous link carries the filter too.
		if !strings.Contains(body, "/models/?page=1&amp;sort=name&amp;tag=shelf") {
			t.Errorf("previous link does not carry the tag filter: %s", body)
		}
	})

	t.Run("case-insensitive filter", func(t *testing.T) {
		rec := get(t, h, "/models/?tag=SHELF")
		if !strings.Contains(rec.Body.String(), "a-bracket") {
			t.Errorf("uppercase filter did not match the lowercase tag: %s", rec.Body.String())
		}
	})

	t.Run("unknown tag", func(t *testing.T) {
		rec := get(t, h, "/models/?tag=nothing")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No models carry the tag nothing.") {
			t.Errorf("empty filtered list lacks its message: %s", rec.Body.String())
		}
	})

	t.Run("unfiltered list unaffected", func(t *testing.T) {
		rec := get(t, h, "/models/")
		if !strings.Contains(rec.Body.String(), "c-other") {
			t.Errorf("unfiltered list lost a model: %s", rec.Body.String())
		}
	})
}
