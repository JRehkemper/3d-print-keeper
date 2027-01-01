package web_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// This file holds the upload-route tests that need no database (issue
// 008): the form pages and the validation error paths, driven through the
// chrome handler with httptest multipart requests — the issue's "multipart
// handler tests". The full upload flows (real DB + blob store) live in
// upload_integration_test.go.

// uploadFile describes one file part of a test upload.
type uploadFile struct {
	field    string // the form field name (all files share "files")
	filename string // the name the client reports
	content  string // the file's bytes
}

// multipartUpload builds a multipart/form-data POST request with the given
// text fields and file parts, ready for httptest.
func multipartUpload(t *testing.T, target string, fields map[string]string, files []uploadFile) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := w.WriteField(name, value); err != nil {
			t.Fatalf("write field %q: %v", name, err)
		}
	}
	for _, f := range files {
		fw, err := w.CreateFormFile(f.field, f.filename)
		if err != nil {
			t.Fatalf("create file part %q: %v", f.filename, err)
		}
		if _, err := fw.Write([]byte(f.content)); err != nil {
			t.Fatalf("write file %q: %v", f.filename, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

// post performs a request and returns the recorder, failing on transport
// errors.
func post(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestModelNewFormPage covers GET /models/new (issue 008): the form
// renders with the multipart encoding, the name field, and the multi-file
// input — the chrome handler suffices because the form touches no
// dependencies.
func TestModelNewFormPage(t *testing.T) {
	rec := httptest.NewRecorder()
	chromeHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/models/new", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`action="/models/new"`,
		`enctype="multipart/form-data"`,
		`name="name"`,
		`name="description"`,
		`name="label"`,
		`name="source_url"`,
		`name="source_note"`,
		`name="files"`,
		"multiple",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("form page lacks %q: %s", want, body)
		}
	}
}

// TestVersionUploadFormBadIDs covers the version form's id validation
// (issue 008): a non-numeric or non-positive id gets the 404 page before
// any database access — never a 500 and never a panic.
func TestVersionUploadFormBadIDs(t *testing.T) {
	h := chromeHandler()
	for _, target := range []string{"/models/abc/versions/new", "/models/0/versions/new", "/models/-1/versions/new"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status = %d, want 404", target, rec.Code)
		}
	}
}

// TestModelNewSubmitValidation covers the new-model submit's validation
// errors (issue 008): every failing case re-renders the form (200) with
// the error shown inline — none of them 500s or redirects. None of these
// paths reaches the ingest pipeline, so the chrome handler (nil Ingest)
// exercises them.
func TestModelNewSubmitValidation(t *testing.T) {
	t.Run("empty name", func(t *testing.T) {
		req := multipartUpload(t, "/models/new",
			map[string]string{"description": "d", "label": "l"},
			[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid"}})
		rec := post(t, chromeHandler(), req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "A model name is required.") {
			t.Errorf("error not shown inline: %s", rec.Body.String())
		}
	})

	t.Run("no files", func(t *testing.T) {
		req := multipartUpload(t, "/models/new",
			map[string]string{"name": "Bracket"}, nil)
		rec := post(t, chromeHandler(), req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "At least one file is required.") {
			t.Errorf("error not shown inline: %s", rec.Body.String())
		}
	})

	t.Run("not a multipart body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/models/new",
			strings.NewReader("name=Bracket"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := post(t, chromeHandler(), req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "parse form") {
			t.Errorf("parse error not shown inline: %s", rec.Body.String())
		}
	})

	// The source URL is validated before any import (issue 017): a
	// non-http(s) URL re-renders the form with the message and the
	// submitted value — the chrome handler suffices, the validation
	// runs before the pipeline.
	t.Run("invalid source URL", func(t *testing.T) {
		req := multipartUpload(t, "/models/new",
			map[string]string{"name": "Bracket", "source_url": "ftp://example.com/x"},
			[]uploadFile{{field: "files", filename: "bracket.stl", content: "solid"}})
		rec := post(t, chromeHandler(), req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "must be http or https") {
			t.Errorf("source validation error not shown inline: %s", body)
		}
		if !strings.Contains(body, `value="ftp://example.com/x"`) {
			t.Errorf("re-rendered form lost the submitted URL: %s", body)
		}
	})
}
