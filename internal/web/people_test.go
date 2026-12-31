package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestOptionalFields covers the form-field mapping (issue 010): trimmed
// values become pointers, empty or whitespace-only values become nil
// (stored as NULL).
func TestOptionalFields(t *testing.T) {
	tests := []struct {
		name      string
		form      url.Values
		wantEmail *string
		wantNotes *string
	}{
		{"all set", url.Values{"email": {"a@b.c"}, "notes": {"hi"}}, strPtr("a@b.c"), strPtr("hi")},
		{"values trimmed", url.Values{"email": {"  a@b.c  "}, "notes": {"\nhi\n"}}, strPtr("a@b.c"), strPtr("hi")},
		{"empty email", url.Values{"email": {""}}, nil, nil},
		{"whitespace notes", url.Values{"notes": {"   "}}, nil, nil},
		{"missing fields", url.Values{}, nil, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/people/new", nil)
			r.PostForm = tt.form
			email, notes := optionalFields(r)
			if !sameStrPtr(email, tt.wantEmail) {
				t.Errorf("email = %v, want %v", email, tt.wantEmail)
			}
			if !sameStrPtr(notes, tt.wantNotes) {
				t.Errorf("notes = %v, want %v", notes, tt.wantNotes)
			}
		})
	}
}

// TestIsUniqueViolation covers the duplicate-name detection (issue 010):
// a *pgconn.PgError with code 23505 is a unique violation; anything else
// is not.
func TestIsUniqueViolation(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unique violation", &pgconn.PgError{Code: "23505"}, true},
		{"other pg error", &pgconn.PgError{Code: "23503"}, false}, // foreign_key_violation
		{"plain error", errPlain{}, false},
		{"nil", nil, false},
		{"wrapped violation", wrapPgError(&pgconn.PgError{Code: "23505"}), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isUniqueViolation(tt.err); got != tt.want {
				t.Errorf("isUniqueViolation(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// TestPersonURLs checks the URL builders the people templates use
// (issue 010).
func TestPersonURLs(t *testing.T) {
	if got := personEditURL(42); got != "/people/42/edit" {
		t.Errorf("personEditURL(42) = %q, want /people/42/edit", got)
	}
	if got := personDeleteURL(7); got != "/people/7/delete" {
		t.Errorf("personDeleteURL(7) = %q, want /people/7/delete", got)
	}
}

// TestRedirectWithMessage covers the PRG redirect (issue 010): 303 to the
// target, the message percent-encoded into ?msg=, and no message means a
// bare target.
func TestRedirectWithMessage(t *testing.T) {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/people/new", nil)

	msg := `Created "Ada L.".`
	redirectWithMessage(rec, r, "/people/", msg)

	res := rec.Result()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", res.StatusCode)
	}
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse location %q: %v", res.Header.Get("Location"), err)
	}
	if u.Path != "/people/" {
		t.Errorf("location path = %q, want /people/", u.Path)
	}
	if got := u.Query().Get("msg"); got != msg {
		t.Errorf("msg = %q, want the message percent-decoded back", got)
	}

	// No message: the bare target.
	rec2 := httptest.NewRecorder()
	redirectWithMessage(rec2, r, "/people/", "")
	if loc := rec2.Result().Header.Get("Location"); loc != "/people/" {
		t.Errorf("bare redirect location = %q, want /people/", loc)
	}
}

// errPlain is a non-PgError error for the isUniqueViolation table.
type errPlain struct{}

func (errPlain) Error() string { return "plain" }

// wrapPgError wraps a PgError the way the query layer does.
func wrapPgError(err error) error {
	return &wrappedError{err: err}
}

type wrappedError struct{ err error }

func (w *wrappedError) Error() string { return "wrapped: " + w.err.Error() }
func (w *wrappedError) Unwrap() error { return w.err }

// sameStrPtr compares two *string values (both nil, or equal points).
func sameStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// strPtr is a shorthand for the *string test arguments.
func strPtr(s string) *string { return &s }
