//go:build integration

// This file holds the source-reference integration tests (issue 017):
// the new-model form's source fields (stored URL, detected site, note;
// the detail badge), the URL-validation error path, and the detail
// page's source form — save, clear, invalid — against a real scratch
// database and blob store (db.NewTestDB). Detection itself is pure and
// unit-tested in internal/source; nothing here touches the network. Run
// them with `make test-integration`; when no server is reachable they
// skip with a clear message (docs/GUIDELINES.md, "Testing").
package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/source"
)

// readSource returns the model named name's source columns (URL, site,
// note — any NULL) straight from the database, the ground truth behind
// the rendered pages.
func readSource(ctx context.Context, t *testing.T, d *db.TestDB, name string) (srcURL, site, note *string) {
	t.Helper()
	if err := d.Pool.QueryRow(ctx,
		`SELECT source_url, source_site, source_note FROM model WHERE name = $1`, name).
		Scan(&srcURL, &site, &note); err != nil {
		t.Fatalf("read source of %q: %v", name, err)
	}
	return srcURL, site, note
}

// TestUploadNewModelSource covers the new-model form's source fields
// (issue 017): a Thingiverse URL stores site "thingiverse", a Printables
// URL "printables", any other host "other", and the note rides along —
// and the detail page shows the badge (the capitalized site name), the
// link, and the note. A model uploaded without source fields stores
// NULLs.
func TestUploadNewModelSource(t *testing.T) {
	tests := []struct {
		name      string
		url       string
		note      string
		wantSite  string
		wantBadge string // the badge's markup on the page: "From" + the site in a badge pill
	}{
		{
			name:      "thingiverse",
			url:       "https://www.thingiverse.com/thing:12345",
			note:      "printed twice, shelf copy",
			wantSite:  source.SiteThingiverse,
			wantBadge: `From <span class="badge">Thingiverse</span>`,
		},
		{
			name:      "printables",
			url:       "http://printables.com/model/xyz",
			wantSite:  source.SitePrintables,
			wantBadge: `From <span class="badge">Printables</span>`,
		},
		{
			name:      "other host",
			url:       "https://my-site.example.com/bracket",
			wantSite:  source.SiteOther,
			wantBadge: `From <span class="badge">Other</span>`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			h, d := uploadHandler(t, 1<<20)

			fields := map[string]string{"name": "Bracket", "source_url": tt.url}
			if tt.note != "" {
				fields["source_note"] = tt.note
			}
			rec := post(t, h, multipartUpload(t, "/models/new", fields,
				[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid bracket"}}))

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
			}

			// The stored reference: URL as given, the detected site,
			// the note (or NULL).
			srcURL, site, note := readSource(ctx, t, d, "Bracket")
			if srcURL == nil || *srcURL != tt.url {
				t.Errorf("source_url = %v, want %q", srcURL, tt.url)
			}
			if site == nil || *site != tt.wantSite {
				t.Errorf("source_site = %v, want %q", site, tt.wantSite)
			}
			if tt.note == "" {
				if note != nil {
					t.Errorf("source_note = %v, want NULL", note)
				}
			} else if note == nil || *note != tt.note {
				t.Errorf("source_note = %v, want %q", note, tt.note)
			}

			// The detail page: the badge (capitalized site), the link,
			// and the note.
			rec2 := get(t, h, rec.Header().Get("Location"))
			body := rec2.Body.String()
			for _, want := range []string{
				tt.wantBadge,
				tt.url,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("detail page lacks %q: %s", want, body)
				}
			}
			if tt.note != "" && !strings.Contains(body, tt.note) {
				t.Errorf("detail page lacks the note %q: %s", tt.note, body)
			}
		})
	}
}

// TestUploadNoSource covers the no-URL case (issue 017): a model
// uploaded without source fields stores NULL for all three columns —
// the badge does not render.
func TestUploadNoSource(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	rec := post(t, h, multipartUpload(t, "/models/new",
		map[string]string{"name": "Bracket"},
		[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid bracket"}}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
	}
	srcURL, site, note := readSource(ctx, t, d, "Bracket")
	if srcURL != nil || site != nil || note != nil {
		t.Errorf("source columns = (%v, %v, %v), want all NULL", srcURL, site, note)
	}
	rec2 := get(t, h, rec.Header().Get("Location"))
	if strings.Contains(rec2.Body.String(), "From ") {
		t.Errorf("detail page shows a source badge for a model without source: %s", rec2.Body.String())
	}
}

// TestUploadSourceValidation covers the issue's error path: a
// non-http(s) source URL is rejected with a clear message, the form
// re-renders with the submitted values, and no model is created — the
// validation runs before any file is imported.
func TestUploadSourceValidation(t *testing.T) {
	ctx := t.Context()
	h, d := uploadHandler(t, 1<<20)

	rec := post(t, h, multipartUpload(t, "/models/new",
		map[string]string{"name": "Bracket", "source_url": "ftp://example.com/bracket"},
		[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid bracket"}}))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "must be http or https") {
		t.Errorf("validation message not shown inline: %s", body)
	}
	if !strings.Contains(body, `value="ftp://example.com/bracket"`) {
		t.Errorf("re-rendered form lost the submitted URL: %s", body)
	}
	if n := countRows(ctx, t, d.Pool, "model"); n != 0 {
		t.Errorf("models = %d, want 0 (validation fails before the import)", n)
	}
	if n := countRows(ctx, t, d.Pool, "blob"); n != 0 {
		t.Errorf("blobs = %d, want 0", n)
	}
}

// TestSourceEditForm covers the detail page's source form (issue
// 017): saving a URL stores it with the detected site and the note;
// submitting an empty URL clears the whole reference; an invalid URL is
// refused with a message and leaves the stored reference untouched; a
// missing model gets the 404 page (the model routes' rule).
func TestSourceEditForm(t *testing.T) {
	ctx := t.Context()
	h, d := archiveHandler(t)
	id := seedModel(ctx, t, d, "bracket")
	target := "/models/" + strconv.FormatInt(id, 10) + "/source"

	t.Run("save", func(t *testing.T) {
		rec := postForm(t, h, target, url.Values{
			"source_url":  {"https://www.thingiverse.com/thing:777"},
			"source_note": {"the shelf copy"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Location"), "msg=") {
			t.Errorf("redirect lacks the message: %s", rec.Header().Get("Location"))
		}

		srcURL, site, note := readSource(ctx, t, d, "bracket")
		if srcURL == nil || *srcURL != "https://www.thingiverse.com/thing:777" {
			t.Errorf("source_url = %v, want the submitted URL", srcURL)
		}
		if site == nil || *site != source.SiteThingiverse {
			t.Errorf("source_site = %v, want %q", site, source.SiteThingiverse)
		}
		if note == nil || *note != "the shelf copy" {
			t.Errorf("source_note = %v, want %q", note, "the shelf copy")
		}

		// The detail page shows the badge, the link, and the note.
		rec2 := get(t, h, "/models/"+strconv.FormatInt(id, 10))
		body := rec2.Body.String()
		for _, want := range []string{`From <span class="badge">Thingiverse</span>`, "https://www.thingiverse.com/thing:777", "the shelf copy"} {
			if !strings.Contains(body, want) {
				t.Errorf("detail page lacks %q: %s", want, body)
			}
		}
		// The form comes back pre-filled (the edit affordance).
		if !strings.Contains(body, `value="https://www.thingiverse.com/thing:777"`) {
			t.Errorf("source form is not pre-filled: %s", body)
		}
	})

	t.Run("invalid URL is refused", func(t *testing.T) {
		rec := postForm(t, h, target, url.Values{
			"source_url": {"javascript:alert(1)"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG redirect with the message)", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "msg=") || !strings.Contains(loc, url.QueryEscape("must be http or https")) {
			t.Errorf("redirect lacks the validation message: %s", loc)
		}
		// The stored reference is untouched.
		srcURL, site, _ := readSource(ctx, t, d, "bracket")
		if srcURL == nil || *srcURL != "https://www.thingiverse.com/thing:777" || site == nil || *site != source.SiteThingiverse {
			t.Errorf("source changed by the refused write: (%v, %v)", srcURL, site)
		}
	})

	t.Run("clear", func(t *testing.T) {
		rec := postForm(t, h, target, url.Values{
			"source_url":  {""},
			"source_note": {""},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (PRG redirect)", rec.Code)
		}
		srcURL, site, note := readSource(ctx, t, d, "bracket")
		if srcURL != nil || site != nil || note != nil {
			t.Errorf("source columns = (%v, %v, %v) after clearing, want all NULL", srcURL, site, note)
		}
		rec2 := get(t, h, "/models/"+strconv.FormatInt(id, 10))
		if strings.Contains(rec2.Body.String(), `From <span class="badge">Thingiverse</span>`) {
			t.Errorf("detail page still shows the badge after clearing: %s", rec2.Body.String())
		}
	})

	t.Run("missing model", func(t *testing.T) {
		rec := postForm(t, h, "/models/999999/source", url.Values{
			"source_url": {"https://www.thingiverse.com/thing:1"},
		})
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (the model routes' rule)", rec.Code)
		}
	})
}
