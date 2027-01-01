// Package client implements the localhost download helper (issue 40): a
// small HTTP server, bound to 127.0.0.1 by construction, that fetches a
// URL the operator's browser or curl hands it — typically the keeper
// server's /api/v1/files/{id}/download endpoint — and saves the response
// body under a directory the user controls, so files land directly in,
// say, a slicer's inbox instead of the browser's download folder.
//
// The trust model (issue 40): the client fetches whatever URL a local
// page hands it and never executes anything; it binds loopback only,
// carries no auth, and writes only bare basenames under its save
// directory. v1 is the fixed-port convention: the default port is what
// lets a plain form in the web UI reach the client with no JavaScript
// and no discovery.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxSourceURLBody bounds the request body the handler reads: the source
// URL arrives as a small JSON object or form field, and a capped read
// keeps a hostile local page from spooling unbounded data into the
// client.
const maxSourceURLBody = 64 << 10

// DefaultPort is the port the client binds when no --port flag and no
// KEEPER_CLIENT_PORT are given (issue 40's fixed-port convention — the
// port is the discovery mechanism). The web UI's "download with client"
// links (issue 41) point at this port, so both sides read it from here:
// one definition, no drift.
const DefaultPort = 7788

// Client is the download helper: an HTTP handler and listener that
// fetch source URLs and save their bodies under one directory.
type Client struct {
	dir        string
	httpClient *http.Client
	// mu serializes downloads: one at a time (issue 40). A second
	// request waits for the first rather than racing for collision
	// suffixes or interleaving writes.
	mu sync.Mutex
}

// New prepares a client that saves downloads under dir, creating the
// directory when missing (0750 — single user: the runtime user owns the
// tree). An empty dir is an error; so is a dir that cannot be created
// (a path under a file, say).
func New(dir string) (*Client, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("client: save directory is required")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("client: create save directory %s: %w", dir, err)
	}
	return &Client{dir: dir, httpClient: &http.Client{}}, nil
}

// Handler returns the client's HTTP handler. POST /download takes a
// source URL — JSON {"url": "..."} or the form field url=..., the two
// shapes a plain browser form or curl can produce without JavaScript —
// fetches it, saves the response body under the client's directory, and
// answers with a small JSON result: {"status": "ok", "path": "/abs/path"}
// on success, {"status": "error", "error": "..."} otherwise. The status
// codes mirror that: 400 for a malformed request, 502 when the source
// could not be fetched or gave no usable filename, 500 when the file
// could not be written. The browser tab that opened the link shows
// exactly this body.
// Handler returns the client's HTTP handler. Both methods land on
// /download: POST carries the source URL as JSON {"url": ...} or a form
// field url=... (the original contract, issue 40), GET carries it as the
// ?url=... query parameter (issue 41) — the plain <a href> click in the
// web UI's "download with client" links is a GET, and it must work
// without JavaScript.
func (c *Client) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /download", c.handleDownload)
	mux.HandleFunc("GET /download", c.handleDownload)
	return mux
}

// ListenAndServe binds 127.0.0.1:port — loopback only, by construction:
// the host is a constant, never configurable (issue 40's acceptance
// criterion: never 0.0.0.0) — and serves until ctx is cancelled, then
// shuts down gracefully within a bounded window. The port must be
// 1-65535.
func (c *Client) ListenAndServe(ctx context.Context, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("client: invalid port %d (must be 1-65535)", port)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("client: listen on %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler: c.Handler(),
		// ReadHeaderTimeout guards against slow-header clients;
		// downloads themselves carry no timeout — files can be
		// large — but a cancelled context ends them.
		ReadHeaderTimeout: 10 * time.Second,
	}

	// The server runs in a goroutine; it stops when Shutdown completes
	// (ErrServerClosed) or on a fatal serve error. The error channel is
	// buffered so the goroutine never blocks.
	errCh := make(chan error, 1)
	go func() {
		slog.Info("keeper client: listening", "addr", addr)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("client: serve on %s: %w", addr, err)
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// handleDownload implements POST /download (issue 40): parse the source
// URL, fetch it, name it after the source's Content-Disposition
// filename, and save it under the client's directory — all serialized
// behind the mutex, one download at a time.
func (c *Client) handleDownload(w http.ResponseWriter, r *http.Request) {
	sourceURL, err := parseSourceURL(r)
	if err != nil {
		writeDownloadResult(w, http.StatusBadRequest, downloadResult{Status: "error", Error: err.Error()})
		return
	}

	u, err := url.Parse(sourceURL)
	if err != nil {
		writeDownloadResult(w, http.StatusBadRequest, downloadResult{Status: "error", Error: fmt.Sprintf("invalid source URL %q: %v", sourceURL, err)})
		return
	}
	switch u.Scheme {
	case "http", "https":
	default:
		writeDownloadResult(w, http.StatusBadRequest, downloadResult{Status: "error", Error: fmt.Sprintf("unsupported source scheme %q (only http and https)", u.Scheme)})
		return
	}
	if u.Host == "" {
		writeDownloadResult(w, http.StatusBadRequest, downloadResult{Status: "error", Error: "source URL has no host"})
		return
	}

	// One download at a time (issue 40): fetch and save hold the mutex
	// together, so concurrent requests cannot race for collision
	// suffixes or interleave writes.
	c.mu.Lock()
	defer c.mu.Unlock()

	resp, err := c.fetch(r.Context(), sourceURL)
	if err != nil {
		writeDownloadResult(w, http.StatusBadGateway, downloadResult{Status: "error", Error: err.Error()})
		return
	}
	defer func() { _ = resp.Body.Close() }()

	// A source without a usable filename is refused, not guessed: the
	// documented source (the keeper server) always sends one, and an
	// invented name would pollute the save directory.
	name, err := sourceFilename(resp)
	if err != nil {
		writeDownloadResult(w, http.StatusBadGateway, downloadResult{Status: "error", Error: err.Error()})
		return
	}

	path, err := save(c.dir, resp.Body, name)
	if err != nil {
		writeDownloadResult(w, http.StatusInternalServerError, downloadResult{Status: "error", Error: err.Error()})
		return
	}

	writeDownloadResult(w, http.StatusOK, downloadResult{Status: "ok", Path: path})
}

// fetch retrieves sourceURL with a GET within the request's context —
// closing the browser tab cancels the download. A non-2xx answer is an
// error carrying the source's status; the caller closes the body.
func (c *Client) fetch(ctx context.Context, sourceURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil) // #nosec G704 -- by design (issue 40): the client fetches operator-supplied URLs (http/https only); the server binds 127.0.0.1, so the requester is the local operator
	if err != nil {
		return nil, fmt.Errorf("client: build source request: %w", err)
	}
	resp, err := c.httpClient.Do(req) // #nosec G704 -- by design (issue 40): same operator-supplied URL as the request above
	if err != nil {
		return nil, fmt.Errorf("client: fetch source: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("client: source answered %s", resp.Status)
	}
	return resp, nil
}

// sourceFilename determines the save name of a fetched response: the
// Content-Disposition filename, validated to a bare basename. A missing
// or invalid filename is an error.
func sourceFilename(resp *http.Response) (string, error) {
	name, ok := dispositionFilename(resp.Header.Get("Content-Disposition"))
	if !ok {
		return "", errors.New("client: source has no Content-Disposition filename")
	}
	if err := validateName(name); err != nil {
		return "", fmt.Errorf("client: source filename %q: %w", name, err)
	}
	return name, nil
}

// parseSourceURL reads the source URL from a POST /download request:
// JSON {"url": "..."} or the form field url=... (issue 40). The body is
// capped; any other content type, or a body without a url, is a
// malformed-request error.
func parseSourceURL(r *http.Request) (string, error) {
	// The plain-link path (issue 41): a browser's <a href> click is a
	// GET, which carries no body — the source URL is the ?url= query
	// parameter. POST keeps the JSON/form contract below.
	if r.Method == http.MethodGet {
		sourceURL := strings.TrimSpace(r.URL.Query().Get("url"))
		if sourceURL == "" {
			return "", errors.New("client: GET has no url query parameter")
		}
		return sourceURL, nil
	}

	r.Body = http.MaxBytesReader(nil, r.Body, maxSourceURLBody)

	// The content type may carry parameters ("; charset=utf-8"); match
	// on the media type alone.
	media := r.Header.Get("Content-Type")
	if i := strings.Index(media, ";"); i >= 0 {
		media = strings.TrimSpace(media[:i])
	}

	switch media {
	case "application/json":
		var payload struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			return "", fmt.Errorf("client: parse JSON body: %w", err)
		}
		if strings.TrimSpace(payload.URL) == "" {
			return "", errors.New("client: JSON body has no url field")
		}
		return payload.URL, nil
	case "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return "", fmt.Errorf("client: parse form body: %w", err)
		}
		sourceURL := strings.TrimSpace(r.FormValue("url"))
		if sourceURL == "" {
			return "", errors.New("client: form has no url field")
		}
		return sourceURL, nil
	default:
		return "", fmt.Errorf("client: unsupported content type %q (post JSON {\"url\": ...} or form url=..., or GET with ?url=...)", r.Header.Get("Content-Type"))
	}
}

// save streams r into a fresh file under dir, atomically: the body is
// copied into a temporary file (0600, the house convention for stored
// files) and renamed into place, so a half-written download is never
// visible under its final name. The stream is an io.Copy — no
// whole-file buffering anywhere (issue 40). The returned path is dir
// joined with the name — relative when dir is.
func save(dir string, r io.Reader, name string) (string, error) {
	target, err := uniquePath(dir, name)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(dir, ".keeper-download-*") // 0600 by default
	if err != nil {
		return "", fmt.Errorf("client: create temporary download: %w", err)
	}

	_, copyErr := io.Copy(tmp, r)
	closeErr := tmp.Close()
	switch {
	case copyErr != nil:
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("client: stream download: %w", copyErr)
	case closeErr != nil:
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("client: finish temporary download: %w", closeErr)
	}

	if err := os.Rename(tmp.Name(), target); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("client: move download into place: %w", err)
	}
	return target, nil
}

// uniquePath returns a path under dir for name that does not exist yet:
// name itself when free, "name (N).ext" with N starting at 1 when taken
// (issue 40: collisions get a numeric suffix). The extension is
// preserved; a name without one gets the suffix appended.
func uniquePath(dir, name string) (string, error) {
	candidate := filepath.Join(dir, name)
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) { // #nosec G703 -- name passed validateName (bare basename, no separators or control characters) under the operator-chosen save directory
		return candidate, nil
	} else if err != nil {
		return "", fmt.Errorf("client: check %s: %w", candidate, err)
	}

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 1; n <= 1000; n++ {
		candidate = filepath.Join(dir, stem+" ("+strconv.Itoa(n)+")"+ext)
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) { // #nosec G703 -- same validated bare basename as above, under the operator-chosen save directory
			return candidate, nil
		} else if err != nil {
			return "", fmt.Errorf("client: check %s: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("client: no free name for %q under %s after 1000 attempts", name, dir)
}

// validateName checks that a filename is a bare basename: not empty, not
// "." or "..", no path separators (either kind), no control characters
// (issue 40: the saved file is always a bare basename under the save
// directory, and traversal or absolute names are refused, not
// rewritten).
func validateName(name string) error {
	switch name {
	case "":
		return errors.New("filename must not be empty")
	case ".", "..":
		return errors.New("filename must not be a directory reference")
	}
	if strings.ContainsAny(name, `/\`) {
		return errors.New("filename must not contain path separators")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("filename must not contain control characters")
		}
	}
	return nil
}

// dispositionFilename extracts the filename from a Content-Disposition
// header value, in the forms the keeper download endpoint emits
// (internal/web's contentDisposition): a quoted filename= parameter
// (RFC 6266, backslash-escaped quotes and backslashes, ASCII fallback)
// and — for non-ASCII names — a filename*=UTF-8”percent-encoded
// parameter (RFC 5987) carrying the exact name, which is preferred when
// present. Parameters are ';'-separated, but a quoted string may contain
// ';', so the scan tracks quoting. Returns ok=false when no usable
// filename is present.
func dispositionFilename(value string) (string, bool) {
	var plain, extended string
	hasExtended := false

	for value != "" {
		// Find the end of this parameter: the next ';' outside a
		// quoted string. A backslash escapes the following character
		// (quoted-pair), so \" does not end the string. The label is
		// what stops the scan at that ';' — a bare break would only
		// exit the switch below.
		end := len(value)
		inQuote, escaped := false, false
	scan:
		for i := 0; i < len(value); i++ {
			c := value[i]
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inQuote = !inQuote
			case c == ';' && !inQuote:
				end = i
				break scan
			}
		}
		param := value[:end]
		if end == len(value) {
			value = ""
		} else {
			value = value[end+1:]
		}

		param = strings.TrimSpace(param)
		lower := strings.ToLower(param)
		switch {
		case strings.HasPrefix(lower, "filename*="):
			val := strings.TrimSpace(param[len("filename*="):])
			// The value is charset'language'percent-encoded-name;
			// only UTF-8 names can be decoded here.
			parts := strings.SplitN(val, "'", 3)
			if len(parts) == 3 && strings.EqualFold(parts[0], "UTF-8") {
				if decoded, err := url.PathUnescape(parts[2]); err == nil && decoded != "" {
					extended, hasExtended = decoded, true
				}
			}
		case strings.HasPrefix(lower, "filename="):
			val := strings.TrimSpace(param[len("filename="):])
			if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
				plain = unescapeQuoted(val[1 : len(val)-1])
			} else {
				plain = val // unquoted token form
			}
		}
	}

	if hasExtended {
		return extended, true
	}
	if plain != "" {
		return plain, true
	}
	return "", false
}

// unescapeQuoted resolves a quoted-string's escape sequences: a
// backslash escapes the next character (RFC 2045 quoted-pair), which is
// how the keeper endpoint's \" and \\ arrive.
func unescapeQuoted(s string) string {
	var b strings.Builder
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case escaped:
			b.WriteByte(c)
			escaped = false
		case c == '\\':
			escaped = true
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// downloadResult is the JSON body of a /download answer (issue 40):
// Status is "ok" or "error"; Path is set on success (the saved file's
// path), Error carries the message on failure.
type downloadResult struct {
	Status string `json:"status"`
	Path   string `json:"path,omitempty"`
	Error  string `json:"error,omitempty"`
}

// writeDownloadResult answers with the client's small JSON result: the
// browser tab that opened the link shows exactly this body. A write
// failure means the connection died — nothing useful remains to do.
func writeDownloadResult(w http.ResponseWriter, status int, result downloadResult) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(result); err != nil {
		slog.Error("client: write download result", "error", err)
	}
}
