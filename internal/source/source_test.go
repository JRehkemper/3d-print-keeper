package source_test

import (
	"strings"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/source"
)

// TestDetect covers the host classification (issue 017's test list): the
// two known sites, their subdomains, case and whitespace insensitivity,
// every other host as "other", the lookalikes that must not match by
// substring, and the empty host.
func TestDetect(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		wantSite string
		wantOK   bool
	}{
		{"thingiverse", "thingiverse.com", source.SiteThingiverse, true},
		{"www subdomain", "www.thingiverse.com", source.SiteThingiverse, true},
		{"deep subdomain", "cdn.sub.thingiverse.com", source.SiteThingiverse, true},
		{"printables", "printables.com", source.SitePrintables, true},
		{"www.printables subdomain", "www.printables.com", source.SitePrintables, true},
		{"uppercase host", "WWW.THINGIVERSE.COM", source.SiteThingiverse, true},
		{"mixed case", "PrinTableS.com", source.SitePrintables, true},
		{"surrounding whitespace", " thingiverse.com ", source.SiteThingiverse, true},
		{"other host", "example.com", source.SiteOther, true},
		{"other with www", "www.example.org", source.SiteOther, true},
		{"lookalike suffix", "thingiverse.com.evil.com", source.SiteOther, true},
		{"lookalike prefix", "evilthingiverse.com", source.SiteOther, true},
		{"lookalike printables", "notprintables.com", source.SiteOther, true},
		{"empty host", "", "", false},
		{"blank host", "   ", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site, ok := source.Detect(tt.host)
			if ok != tt.wantOK || site != tt.wantSite {
				t.Errorf("Detect(%q) = (%q, %v), want (%q, %v)", tt.host, site, ok, tt.wantSite, tt.wantOK)
			}
		})
	}
}

// TestParse covers the source-link validation: the accepted http/https
// URLs with their detected sites, and every rejected shape — other
// schemes (including javascript:, which the detail page must never
// render as a link), a missing scheme, a missing host, the empty string,
// and a malformed URL.
func TestParse(t *testing.T) {
	tests := []struct {
		name       string
		rawURL     string
		wantSite   string
		wantErrHas string // non-empty: the error must contain this text
	}{
		{"https thingiverse", "https://www.thingiverse.com/thing:12345", source.SiteThingiverse, ""},
		{"http printables", "http://printables.com/model/xyz", source.SitePrintables, ""},
		{"other host", "https://my-site.example.com/x", source.SiteOther, ""},
		{"bare known site", "https://thingiverse.com", source.SiteThingiverse, ""},
		{"uppercase scheme and host", "HTTPS://THINGIVERSE.COM/x", source.SiteThingiverse, ""},
		{"path and query", "https://www.printables.com/model/1?foo=bar", source.SitePrintables, ""},
		{"ftp scheme", "ftp://example.com/x", "", "must be http or https"},
		{"javascript scheme", "javascript:alert(1)", "", "must be http or https"},
		{"data scheme", "data:text/html,hi", "", "must be http or https"},
		{"mailto scheme", "mailto:someone@example.com", "", "must be http or https"},
		{"no scheme", "example.com/thing", "", "must be http or https"},
		{"no host", "https://", "", "has no host"},
		{"empty string", "", "", "must be http or https"},
		{"malformed url", "https://[bad", "", "parse"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site, err := source.Parse(tt.rawURL)
			if tt.wantErrHas == "" {
				if err != nil {
					t.Fatalf("Parse(%q): unexpected error: %v", tt.rawURL, err)
				}
				if site != tt.wantSite {
					t.Errorf("Parse(%q) site = %q, want %q", tt.rawURL, site, tt.wantSite)
				}
				return
			}
			if err == nil {
				t.Fatalf("Parse(%q): want an error, got site %q", tt.rawURL, site)
			}
			if !strings.Contains(err.Error(), tt.wantErrHas) {
				t.Errorf("Parse(%q) error = %q, want it to contain %q", tt.rawURL, err, tt.wantErrHas)
			}
		})
	}
}
