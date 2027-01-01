package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestValidateName checks the bare-basename rule (issue 40): plain
// names — including unicode and dots inside — pass; traversal,
// absolute, separator-bearing, and control-character names are
// refused.
func TestValidateName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"model.gcode", true},
		{"Bracket v2.stl", true},
		{"Modèle.stl", true}, // unicode is fine
		{"a..b.gcode", true}, // dots inside are fine
		{"with-dash_under_score.tar.gz", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../x.gcode", false},      // traversal
		{"a/../../x.gcode", false}, // traversal
		{"/etc/passwd", false},     // absolute
		{`a\b.gcode`, false},       // backslash separator
		{"model\x00.gcode", false}, // NUL
		{"model\x7f.gcode", false}, // DEL
		{"model\n.gcode", false},   // newline
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%q", tt.name), func(t *testing.T) {
			err := validateName(tt.name)
			if tt.ok && err != nil {
				t.Errorf("validateName(%q) = %v, want nil", tt.name, err)
			}
			if !tt.ok && err == nil {
				t.Errorf("validateName(%q) = nil, want an error", tt.name)
			}
		})
	}
}

// TestDispositionFilename checks the Content-Disposition parsing: the
// quoted filename= form and the RFC 5987 filename* form the keeper
// download endpoint emits, filename* preferred when both are present,
// quoted-pair unescaping, ';' inside a quoted string, and the
// non-filename and non-UTF-8 refusals.
func TestDispositionFilename(t *testing.T) {
	tests := []struct {
		header string
		want   string
		ok     bool
	}{
		{`attachment; filename="model.gcode"`, "model.gcode", true},
		{`attachment; filename="Bracket \"x\".stl"`, `Bracket "x".stl`, true},
		{`attachment; filename="semi;colon.gcode"`, "semi;colon.gcode", true},
		{`attachment; filename=model.gcode`, "model.gcode", true}, // unquoted token
		// The exact shape the keeper endpoint emits for a non-ASCII
		// name: ASCII fallback with _ placeholders plus the exact
		// name in filename* ("Über.gcode" → Ü is %C3%9C).
		{`attachment; filename="___ber.gcode"; filename*=UTF-8''%C3%9Cber.gcode`, "Über.gcode", true},
		// filename* wins and may come first.
		{`attachment; filename*=UTF-8''%20space.gcode; filename="fallback.gcode"`, " space.gcode", true},
		// A malformed percent-escape falls back to the quoted name.
		{`attachment; filename="bad.gcode"; filename*=UTF-8''%zz`, "bad.gcode", true},
		// A non-UTF-8 charset cannot be decoded here.
		{`attachment; filename*=ISO-8859-1''x.gcode`, "", false},
		{`attachment`, "", false},
		{`attachment; type=foo`, "", false},
		{`filename*=UTF-8''`, "", false}, // empty ext-val: nothing usable
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			got, ok := dispositionFilename(tt.header)
			if ok != tt.ok || got != tt.want {
				t.Errorf("dispositionFilename(%q) = (%q, %v), want (%q, %v)", tt.header, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// TestUniquePath checks the collision suffix (issue 40): a free name
// stays, a taken name gets " (N)" before the extension, and a name
// without an extension gets the suffix appended.
func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"model.gcode", "model (1).gcode", "noext"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	tests := []struct {
		name string
		want string
	}{
		{"model.gcode", filepath.Join(dir, "model (2).gcode")},
		{"fresh.stl", filepath.Join(dir, "fresh.stl")},
		{"noext", filepath.Join(dir, "noext (1)")},
		{"model.tar.gz", filepath.Join(dir, "model.tar.gz")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := uniquePath(dir, tt.name)
			if err != nil {
				t.Fatalf("uniquePath(%q): %v", tt.name, err)
			}
			if got != tt.want {
				t.Errorf("uniquePath(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

// TestNew checks the save-directory validation and creation (issue 40).
func TestNew(t *testing.T) {
	if _, err := New(""); err == nil || !strings.Contains(err.Error(), "save directory is required") {
		t.Errorf(`New("") error = %v, want "save directory is required"`, err)
	}
	if _, err := New("   "); err == nil {
		t.Error(`New("   ") error = nil, want an error`)
	}

	// A directory under a regular file cannot be created.
	notDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := New(filepath.Join(notDir, "sub")); err == nil {
		t.Error("New under a regular file: error = nil, want an error")
	}

	// A missing directory is created.
	inbox := filepath.Join(t.TempDir(), "inbox")
	if _, err := New(inbox); err != nil {
		t.Fatalf("New(%q): %v", inbox, err)
	}
	info, err := os.Stat(inbox)
	if err != nil || !info.IsDir() {
		t.Errorf("save directory %q not created: %v", inbox, err)
	}
}

// TestDownloadEndToEnd runs the real handler against a fake source
// server (issue 40's integration criterion): exact bytes on disk under
// the Content-Disposition name, the unicode filename* form, a collision
// suffix, and the form-encoded body shape.
func TestDownloadEndToEnd(t *testing.T) {
	newSource := func(header, body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if header != "" {
				w.Header().Set("Content-Disposition", header)
			}
			_, _ = fmt.Fprint(w, body)
		}))
		return srv
	}

	post := func(t *testing.T, clientURL, contentType, body string) *http.Response {
		t.Helper()
		resp, err := http.Post(clientURL+"/download", contentType, strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST /download: %v", err)
		}
		return resp
	}

	decodeResult := func(t *testing.T, resp *http.Response) downloadResult {
		t.Helper()
		var result downloadResult
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatalf("decode result: %v (status %s)", err, resp.Status)
		}
		return result
	}

	t.Run("ascii name", func(t *testing.T) {
		dir := t.TempDir()
		c, err := New(dir)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(c.Handler())
		defer srv.Close()

		source := newSource(`attachment; filename="bracket.gcode"`, "GCODE-BYTES")
		defer source.Close()

		body, err := json.Marshal(map[string]string{"url": source.URL})
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		resp := post(t, srv.URL, "application/json", string(body))
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %s, want 200", resp.Status)
		}

		result := decodeResult(t, resp)
		if result.Status != "ok" || result.Path == "" {
			t.Fatalf("result = %+v, want status ok with a path", result)
		}
		if filepath.Base(result.Path) != "bracket.gcode" || filepath.Dir(result.Path) != dir {
			t.Errorf("saved path %q, want bracket.gcode under %s", result.Path, dir)
		}
		got, err := os.ReadFile(result.Path)
		if err != nil || string(got) != "GCODE-BYTES" {
			t.Errorf("saved file content = %q (err %v), want GCODE-BYTES", got, err)
		}
	})

	t.Run("unicode name via filename*", func(t *testing.T) {
		dir := t.TempDir()
		c, err := New(dir)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(c.Handler())
		defer srv.Close()

		source := newSource(
			`attachment; filename="___bel.gcode"; filename*=UTF-8''M%C3%B6bel.gcode`,
			"UNICODE-BYTES")
		defer source.Close()

		body, err := json.Marshal(map[string]string{"url": source.URL})
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		resp := post(t, srv.URL, "application/json", string(body))
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %s, want 200", resp.Status)
		}

		result := decodeResult(t, resp)
		if filepath.Base(result.Path) != "Möbel.gcode" {
			t.Errorf("saved name = %q, want Möbel.gcode", filepath.Base(result.Path))
		}
	})

	t.Run("collision suffix", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bracket.gcode"), []byte("old"), 0o600); err != nil {
			t.Fatalf("seed file: %v", err)
		}
		c, err := New(dir)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(c.Handler())
		defer srv.Close()

		source := newSource(`attachment; filename="bracket.gcode"`, "NEW-BYTES")
		defer source.Close()

		body, err := json.Marshal(map[string]string{"url": source.URL})
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		resp := post(t, srv.URL, "application/json", string(body))
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %s, want 200", resp.Status)
		}

		result := decodeResult(t, resp)
		if filepath.Base(result.Path) != "bracket (1).gcode" {
			t.Errorf("saved name = %q, want bracket (1).gcode", filepath.Base(result.Path))
		}
		got, err := os.ReadFile(result.Path)
		if err != nil || string(got) != "NEW-BYTES" {
			t.Errorf("new file content = %q (err %v), want NEW-BYTES", got, err)
		}
		// The pre-existing file is untouched.
		old, err := os.ReadFile(filepath.Join(dir, "bracket.gcode"))
		if err != nil || string(old) != "old" {
			t.Errorf("old file changed: %q (err %v)", old, err)
		}
	})

	t.Run("form body", func(t *testing.T) {
		dir := t.TempDir()
		c, err := New(dir)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(c.Handler())
		defer srv.Close()

		source := newSource(`attachment; filename="form.gcode"`, "FORM-BYTES")
		defer source.Close()

		resp := post(t, srv.URL, "application/x-www-form-urlencoded",
			"url="+url.QueryEscape(source.URL))
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %s, want 200", resp.Status)
		}

		result := decodeResult(t, resp)
		if result.Status != "ok" || filepath.Base(result.Path) != "form.gcode" {
			t.Errorf("result = %+v, want ok with form.gcode", result)
		}
	})
}

// TestDownloadGET covers the plain-link path (issue 41): a GET to
// /download carries the source URL as the ?url= query parameter — the
// browser's <a href> click in the web UI's "download with client" links
// — and saves the body like the POST path does.
func TestDownloadGET(t *testing.T) {
	dir := t.TempDir()
	c, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="bracket.gcode"`)
		_, _ = fmt.Fprint(w, "GCODE-BYTES")
	}))
	defer source.Close()

	resp, err := http.Get(srv.URL + "/download?url=" + url.QueryEscape(source.URL))
	if err != nil {
		t.Fatalf("GET /download: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %s, want 200", resp.Status)
	}

	var result downloadResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.Status != "ok" {
		t.Errorf("result = %+v, want status ok", result)
	}

	// The file landed under the save directory with its content.
	data, err := os.ReadFile(filepath.Join(dir, "bracket.gcode"))
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if string(data) != "GCODE-BYTES" {
		t.Errorf("saved content = %q, want %q", data, "GCODE-BYTES")
	}
}

// TestDownloadErrors covers the refusal paths (issue 40): malformed and
// missing source URLs, unsupported content types and schemes, source
// failures (404, unreachable, no filename), a traversal filename, and
// the GET path's missing-parameter refusal (issue 41). Every error
// answers with the JSON result shape.
func TestDownloadErrors(t *testing.T) {
	dir := t.TempDir()
	c, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// A source that answers 404.
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer notFound.Close()

	// A source without a Content-Disposition.
	noName := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "BYTES")
	}))
	defer noName.Close()

	// A source whose filename tries to escape the save directory.
	traversal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="../../evil.gcode"`)
		_, _ = fmt.Fprint(w, "BYTES")
	}))
	defer traversal.Close()

	// A source that is already gone.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	tests := []struct {
		name        string
		method      string
		contentType string
		body        string
		url         string // the source URL handed to the client
		wantStatus  int
		wantErr     string
	}{
		{
			name:        "malformed JSON body",
			contentType: "application/json",
			body:        "not json",
			wantStatus:  http.StatusBadRequest,
			wantErr:     "parse JSON body",
		},
		{
			name:        "JSON body without url",
			contentType: "application/json",
			body:        `{"other": "x"}`,
			wantStatus:  http.StatusBadRequest,
			wantErr:     "no url field",
		},
		{
			name:        "unsupported content type",
			contentType: "text/plain",
			body:        "url=http://example.invalid/x",
			wantStatus:  http.StatusBadRequest,
			wantErr:     "unsupported content type",
		},
		{
			name:        "file scheme refused",
			contentType: "application/json",
			body:        `{"url": "file:///etc/passwd"}`,
			wantStatus:  http.StatusBadRequest,
			wantErr:     "unsupported source scheme",
		},
		{
			name:        "source answers 404",
			contentType: "application/json",
			body:        `{"url": "` + notFound.URL + `"}`,
			wantStatus:  http.StatusBadGateway,
			wantErr:     "source answered 404",
		},
		{
			name:        "source unreachable",
			contentType: "application/json",
			body:        `{"url": "` + deadURL + `"}`,
			wantStatus:  http.StatusBadGateway,
			wantErr:     "fetch source",
		},
		{
			name:        "source without a filename",
			contentType: "application/json",
			body:        `{"url": "` + noName.URL + `"}`,
			wantStatus:  http.StatusBadGateway,
			wantErr:     "no Content-Disposition filename",
		},
		{
			name:        "traversal filename refused",
			contentType: "application/json",
			body:        `{"url": "` + traversal.URL + `"}`,
			wantStatus:  http.StatusBadGateway,
			wantErr:     "path separators",
		},
		{
			// Issue 41: GET is served now — the plain-link path.
			// Without the ?url= parameter there is no source, and
			// the refusal is the same 400 shape as the other parse
			// errors.
			name:       "GET without url is refused",
			method:     http.MethodGet,
			wantStatus: http.StatusBadRequest,
			wantErr:    "no url query parameter",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method := tt.method
			if method == "" {
				method = http.MethodPost
			}
			req, err := http.NewRequest(method, srv.URL+"/download", strings.NewReader(tt.body))
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %s, want %d", resp.Status, tt.wantStatus)
			}
			if tt.wantErr == "" {
				return
			}
			var result downloadResult
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if result.Status != "error" || !strings.Contains(result.Error, tt.wantErr) {
				t.Errorf("result = %+v, want status error mentioning %q", result, tt.wantErr)
			}
		})
	}

	// The traversal case must not have written anything.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read save dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("save dir holds %d entries after refusals, want 0", len(entries))
	}
}

// TestConcurrentDownloads checks the one-at-a-time rule (issue 40): two
// simultaneous downloads of the same name both succeed, landing under
// distinct paths — the mutex serializes them, and the race detector
// watches the locking.
func TestConcurrentDownloads(t *testing.T) {
	dir := t.TempDir()
	c, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="same.gcode"`)
		_, _ = fmt.Fprint(w, "BYTES")
	}))
	defer source.Close()

	body, err := json.Marshal(map[string]string{"url": source.URL})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	var wg sync.WaitGroup
	results := make(chan downloadResult, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/download", "application/json", bytes.NewReader(body))
			if err != nil {
				t.Errorf("POST: %v", err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var result downloadResult
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Errorf("decode: %v", err)
				return
			}
			results <- result
		}()
	}
	wg.Wait()
	close(results)

	paths := map[string]bool{}
	for result := range results {
		if result.Status != "ok" {
			t.Errorf("concurrent download result = %+v, want ok", result)
			continue
		}
		if paths[result.Path] {
			t.Errorf("both downloads landed on %q", result.Path)
		}
		paths[result.Path] = true
	}
	if len(paths) != 2 {
		t.Errorf("distinct paths = %d, want 2", len(paths))
	}
}

// TestListenAndServeLoopback checks the binding guarantee (issue 40):
// the client is reachable on 127.0.0.1, refuses a non-loopback local
// address, and shuts down gracefully on context cancellation.
func TestListenAndServeLoopback(t *testing.T) {
	c, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Grab a free port and release it for the client to bind.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("close reservation: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- c.ListenAndServe(ctx, port) }()

	// Wait, bounded, for the listener to come up.
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("client not listening on %s: %v", addr, err)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Loopback only: a non-loopback local address must refuse. Machines
	// without one skip the check.
	if ip := nonLoopbackIP(); ip != "" {
		other := net.JoinHostPort(ip, strconv.Itoa(port))
		if conn, err := net.DialTimeout("tcp", other, 500*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Errorf("client reachable on %s — it must bind 127.0.0.1 only", other)
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ListenAndServe returned %v after cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ListenAndServe did not return after cancellation")
	}
}

// nonLoopbackIP returns the first IPv4 address of a non-loopback
// interface, or "" when the machine has none.
func nonLoopbackIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				return ipnet.IP.String()
			}
		}
	}
	return ""
}
