// Package source classifies where a model came from (roadmap issue 017):
// the archive stores source links as bookmarks — a URL, the site detected
// from its host, and an optional note. Detection is pure and local: the
// package never touches the network (the issue's rule; download adapters
// are a separate future issue, 020, and extend it behind the same seam).
package source

import (
	"fmt"
	"net/url"
	"strings"
)

// The sites the detector knows. They are stored lowercase, like the tag
// names; the web layer capitalizes them for display.
const (
	// SiteThingiverse is the site thingiverse.com (and its subdomains).
	SiteThingiverse = "thingiverse"
	// SitePrintables is the site printables.com (and its subdomains).
	SitePrintables = "printables"
	// SiteOther is every other host — the archive's "somewhere else".
	SiteOther = "other"
)

// Detect classifies host — a bare hostname, without scheme, port, or
// path — into one of the Site constants. thingiverse.com and
// printables.com (and their subdomains, e.g. www.thingiverse.com) map to
// their sites; every other host is SiteOther. Matching is
// case-insensitive and ignores surrounding whitespace, and the suffix
// match is dot-prefixed so lookalikes (evilthingiverse.com,
// thingiverse.com.evil.com) classify as SiteOther.
//
// ok is false only for an empty host: any real hostname classifies, so
// callers that have parsed a URL (Parse) always get ok true.
func Detect(host string) (site string, ok bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "", false
	}
	switch {
	case host == "thingiverse.com" || strings.HasSuffix(host, ".thingiverse.com"):
		return SiteThingiverse, true
	case host == "printables.com" || strings.HasSuffix(host, ".printables.com"):
		return SitePrintables, true
	default:
		return SiteOther, true
	}
}

// Parse validates rawURL as a bookmarkable source link and returns the
// site Detect finds for its host. A source link must be an absolute
// http or https URL with a host — anything else (a relative path, another
// scheme such as javascript:, a bare hostname, an empty string) is
// rejected with a wrapped error the web layer shows on the form.
//
// The URL is not fetched, rewritten, or normalized: it is stored as
// given, a bookmark. Validation exists so the detail page can render the
// link safely — a javascript: or data: URL in an href is not a source
// link.
func Parse(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("source: parse %q: %w", rawURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("source: %q: source links must be http or https", rawURL)
	}
	if u.Host == "" {
		return "", fmt.Errorf("source: %q: source link has no host", rawURL)
	}
	// A parsed URL with a host always classifies (Detect's ok).
	site, _ := Detect(u.Hostname())
	return site, nil
}
