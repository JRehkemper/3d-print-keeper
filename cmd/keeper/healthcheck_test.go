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
		// LISTEN_ADDR must be a bare host:port with an IP or hostname; a
		// malformed or injection-laden value is rejected before anything is
		// probed (issue 51 SSRF hardening).
		{
			name:    "address without a port",
			addr:    "not-an-address",
			wantErr: "invalid LISTEN_ADDR",
		},
		{
			name:    "port out of range",
			addr:    "127.0.0.1:99999",
			wantErr: "out of range",
		},
		{
			name:    "non-numeric port",
			addr:    "127.0.0.1:abc",
			wantErr: "not a number",
		},
		{
			name:    "host carrying a path",
			addr:    "evil.com/path:80",
			wantErr: "not an IP address or hostname",
		},
		{
			name:    "host carrying user-info",
			addr:    "user@evil.com:80",
			wantErr: "not an IP address or hostname",
		},
		{
			name:    "scheme in the address",
			addr:    "http://evil.com:80",
			wantErr: "invalid LISTEN_ADDR",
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

// TestValidProbeHost checks the SSRF-hardening host filter (issue 51): only
// bare IP addresses and RFC 1123 hostnames pass; anything carrying URL
// structure or metacharacters is rejected, so a hostile LISTEN_ADDR cannot
// redirect the health probe.
func TestValidProbeHost(t *testing.T) {
	tests := []struct {
		name string
		host string
		want bool
	}{
		// IPv4 and IPv6 literals.
		{name: "ipv4 loopback", host: "127.0.0.1", want: true},
		{name: "ipv4 any", host: "0.0.0.0", want: true},
		{name: "ipv6 loopback", host: "::1", want: true},
		{name: "ipv6 global", host: "2001:db8::1", want: true},
		// Hostnames.
		{name: "localhost", host: "localhost", want: true},
		{name: "fqdn", host: "example.com", want: true},
		{name: "hyphenated label", host: "my-host-1", want: true},
		// Rejected: URL structure and metacharacters.
		{name: "path", host: "evil.com/path", want: false},
		{name: "query", host: "evil.com?x=1", want: false},
		{name: "fragment", host: "evil.com#frag", want: false},
		{name: "user-info", host: "user@evil.com", want: false},
		{name: "scheme", host: "http://evil.com", want: false},
		{name: "space", host: "evil com", want: false},
		{name: "leading hyphen", host: "-host", want: false},
		{name: "trailing hyphen", host: "host-", want: false},
		{name: "empty label", host: "a..b", want: false},
		{name: "empty", host: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validProbeHost(tt.host); got != tt.want {
				t.Errorf("validProbeHost(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

// TestValidProbePort checks the port filter (issue 51): 1..65535 passes,
// everything else — non-numeric or out of range — is rejected.
func TestValidProbePort(t *testing.T) {
	tests := []struct {
		name    string
		port    string
		wantErr bool
	}{
		{name: "loopback port", port: "8080", wantErr: false},
		{name: "lowest", port: "1", wantErr: false},
		{name: "highest", port: "65535", wantErr: false},
		{name: "zero", port: "0", wantErr: true},
		{name: "negative", port: "-1", wantErr: true},
		{name: "above range", port: "65536", wantErr: true},
		{name: "non-numeric", port: "abc", wantErr: true},
		{name: "empty", port: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validProbePort(tt.port)
			if (err != nil) != tt.wantErr {
				t.Errorf("validProbePort(%q) error = %v, wantErr %v", tt.port, err, tt.wantErr)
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
