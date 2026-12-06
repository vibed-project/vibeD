package runneragent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vibed-project/vibeD/internal/netguard"
)

// TestSourceFetcherRedirectToBlockedAddressIsRefused: a permitted source host
// that redirects to the metadata endpoint, loopback, or an IPv4-mapped /
// IPv6 form of them must be refused. The guard runs at dial time, so it covers
// every hop of a redirect chain, not just the first URL.
func TestSourceFetcherRedirectToBlockedAddressIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		target string // Location the "allowed" server redirects to
	}{
		{"metadata", "http://169.254.169.254/latest/meta-data/"},
		{"metadata scaleway", "http://169.254.42.42/conf"},
		{"ipv4 loopback alias", "http://127.0.0.2:1/x.tgz"},
		{"ipv6 loopback", "http://[::1]:1/x.tgz"},
		{"ipv4-mapped metadata", "http://[::ffff:169.254.169.254]/latest/meta-data/"},
		{"ipv6 link-local", "http://[fe80::1]:1/x.tgz"},
		{"AWS IMDS over IPv6", "http://[fd00:ec2::254]/latest/meta-data/"},
		{"unspecified", "http://0.0.0.0:1/x.tgz"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, c.target, http.StatusFound)
			}))
			defer srv.Close()
			serverIP := netip.MustParseAddrPort(strings.TrimPrefix(srv.URL, "http://")).Addr()

			// Production guard, except the one loopback address the test
			// server listens on, so the first hop connects and the redirect
			// target is what the guard has to judge.
			f := NewSourceFetcher()
			f.dialGuard = func(ip netip.Addr) bool {
				if ip == serverIP {
					return false
				}
				return netguard.IsLinkLocalOrLoopback(ip)
			}

			err := f.Fetch(context.Background(), srv.URL+"/src.tgz", t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "not allowed") {
				t.Fatalf("redirect to %s: want a blocked-dial error, got %v", c.target, err)
			}
			if hits.Load() != 1 {
				t.Fatalf("allowed server hit %d times, want 1", hits.Load())
			}
		})
	}
}

// TestSourceFetcherRedirectToNonHTTPSchemeIsRefused: a redirect cannot switch
// the fetch to a non-http(s) scheme.
func TestSourceFetcherRedirectToNonHTTPSchemeIsRefused(t *testing.T) {
	for _, target := range []string{"file:///etc/passwd", "ftp://example.com/x.tgz", "gopher://127.0.0.1:70/"} {
		t.Run(target, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target)
				w.WriteHeader(http.StatusFound)
			}))
			defer srv.Close()
			err := loopbackFetcher().Fetch(context.Background(), srv.URL+"/src.tgz", t.TempDir())
			if err == nil {
				t.Fatalf("redirect to %s: want an error, got nil", target)
			}
		})
	}
}

// TestSourceFetcherRedirectLoopIsBounded: an endless redirect chain stops.
func TestSourceFetcherRedirectLoopIsBounded(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer srv.Close()
	err := loopbackFetcher().Fetch(context.Background(), srv.URL+"/src.tgz", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("want a redirect-limit error, got %v", err)
	}
	if n := hits.Load(); n > 11 {
		t.Fatalf("server hit %d times; redirect chain not bounded", n)
	}
}
