package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// captureLogs redirects slog's default logger to buf for the duration of
// the test (the middleware log through the default logger) and restores
// the original afterwards. Tests using it must not run in parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// TestRecoverPanics checks that a panicking handler is answered with the
// 500 page through the layout, that the panic is logged (value, request,
// stack), and that nothing about the panic leaks to the client.
func TestRecoverPanics(t *testing.T) {
	buf := captureLogs(t)

	h := recoverPanics(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		panic("boom")
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Server error") {
		t.Errorf("body = %q, want the 500 page through the layout", body)
	}
	if strings.Contains(body, "boom") {
		t.Errorf("panic value leaked to the client: %q", body)
	}
	logged := buf.String()
	if !strings.Contains(logged, "boom") {
		t.Errorf("panic value not logged: %q", logged)
	}
	if !strings.Contains(logged, "/boom") {
		t.Errorf("request path not logged: %q", logged)
	}
	if !strings.Contains(logged, "stack=") {
		t.Errorf("stack trace not logged: %q", logged)
	}
}

// TestLogRequests checks that the logging middleware records method, path,
// and status — both for an explicit WriteHeader and for the implicit 200
// of a handler that only writes.
func TestLogRequests(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		handler http.HandlerFunc
		want    []string
	}{
		{
			name: "explicit status",
			path: "/teapot",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			want: []string{"method=GET", "path=/teapot", "status=404", "duration="},
		},
		{
			name: "implicit status",
			path: "/ok",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("ok"))
			},
			want: []string{"method=GET", "path=/ok", "status=200", "duration="},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf := captureLogs(t)
			h := logRequests(tt.handler)

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			logged := buf.String()
			for _, want := range tt.want {
				if !strings.Contains(logged, want) {
					t.Errorf("log line missing %q: %q", want, logged)
				}
			}
		})
	}
}
