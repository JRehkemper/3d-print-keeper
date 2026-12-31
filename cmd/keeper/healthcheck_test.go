package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestHealthcheckCmd checks the health probe subcommand (issue 51):
// the compose healthcheck's executable for the scratch runtime image,
// which ships no wget. A healthy 200 passes; a non-200, a dead address,
// and misuse (missing LISTEN_ADDR, positional arguments) all fail —
// misuse before anything is probed.
func TestHealthcheckCmd(t *testing.T) {
	// A healthy and an unhealthy server, both up for the table below.
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(healthy.Close)
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(sick.Close)

	// An address with nothing listening behind it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve dead address: %v", err)
	}
	deadAddr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close dead address listener: %v", err)
	}

	tests := []struct {
		name    string
		addr    string // LISTEN_ADDR; "" = unset
		args    []string
		wantErr string // substring expected in the error
	}{
		{
			// The bare ":port" form serve binds probes loopback.
			name:    "healthy server",
			addr:    ":" + portOf(healthy.URL),
			wantErr: "",
		},
		{
			name:    "unhealthy status",
			addr:    addrOf(sick.URL),
			wantErr: "503",
		},
		{
			name:    "nothing listening",
			addr:    deadAddr,
			wantErr: "keeper healthcheck:",
		},
		{
			name:    "missing LISTEN_ADDR",
			addr:    "",
			wantErr: "LISTEN_ADDR is required",
		},
		{
			name:    "positional argument",
			addr:    ":" + portOf(healthy.URL),
			args:    []string{"extra"},
			wantErr: "unexpected argument",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LISTEN_ADDR", tt.addr)
			err := run(t.Context(), append([]string{"healthcheck"}, tt.args...))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("healthcheck error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("healthcheck error = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("healthcheck error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// addrOf extracts the "host:port" part out of an httptest server URL.
func addrOf(url string) string {
	return strings.TrimPrefix(url, "http://")
}

// portOf extracts the port out of an httptest server URL — the bare
// ":port" form LISTEN_ADDR takes.
func portOf(url string) string {
	addr := strings.TrimPrefix(url, "http://")
	_, port, _ := strings.Cut(addr, ":")
	return port
}
