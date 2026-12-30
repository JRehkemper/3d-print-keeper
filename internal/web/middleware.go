package web

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

// logRequests returns a middleware that logs one structured line per
// request: method, path, status, and duration. It is deliberately minimal
// (issue 006): request bodies and headers stay out of the log.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration", time.Since(start),
		)
	})
}

// statusWriter records the status code written to the response so the
// logging middleware can report it. The status defaults to 200 because
// net/http sends 200 when a handler writes without an explicit
// WriteHeader; the first WriteHeader call wins, as in net/http.
type statusWriter struct {
	http.ResponseWriter
	status int
}

// WriteHeader records the code and passes it on to the wrapped writer.
func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

// recoverPanics returns a middleware that recovers panics in next: it
// logs the panic value, the request, and the stack trace, then answers
// with the 500 error page. Nothing about the panic reaches the client —
// no stack trace, no panic value.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("web: panic recovered",
					"panic", rec,
					"method", r.Method,
					"path", r.URL.Path,
					"stack", string(debug.Stack()),
				)
				renderPage(w, r, http.StatusInternalServerError, "Server error", InternalError())
			}
		}()
		next.ServeHTTP(w, r)
	})
}
