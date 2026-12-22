package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	trustedProxies, err := parseTrustedProxies("192.0.2.0/24, 198.51.100.0/24")
	if err != nil {
		t.Fatalf("parse proxies: %v", err)
	}
	trustedV6, err := parseTrustedProxies("2001:db8::/64")
	if err != nil {
		t.Fatalf("parse v6 proxies: %v", err)
	}

	makeRequest := func(remote string, xff []string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/raw", nil)
		req.RemoteAddr = remote
		for _, value := range xff {
			req.Header.Add("X-Forwarded-For", value)
		}
		return req
	}

	cases := []struct {
		name    string
		remote  string
		xff     []string
		trusted []netip.Prefix
		want    string
	}{
		{"untrusted peer ignores XFF", "192.0.2.1:1234", []string{"203.0.113.5"}, nil, "192.0.2.1"},
		{"ipv6 peer", "[2001:db8::1]:443", nil, nil, "2001:db8::1"},
		{"ipv4-mapped ipv6 peer", "[::ffff:192.0.2.1]:443", nil, nil, "192.0.2.1"},
		{"bare ipv4", "192.0.2.1", nil, nil, "192.0.2.1"},
		{"bare ipv6", "2001:db8::1", nil, nil, "2001:db8::1"},
		{"invalid remote falls back", "unix-socket", nil, nil, "unix-socket"},
		{"trusted proxy single hop", "192.0.2.10:1234", []string{"203.0.113.9"}, trustedProxies, "203.0.113.9"},
		{"trusted proxy chain", "192.0.2.10:1234", []string{"203.0.113.9, 198.51.100.7"}, trustedProxies, "203.0.113.9"},
		{"spoofed left entry ignored", "192.0.2.10:1234", []string{"1.1.1.1, 203.0.113.9, 198.51.100.7"}, trustedProxies, "203.0.113.9"},
		{"multiple XFF headers", "192.0.2.10:1234", []string{"203.0.113.9", "198.51.100.7"}, trustedProxies, "203.0.113.9"},
		{"trusted proxy without XFF", "192.0.2.10:1234", nil, trustedProxies, "192.0.2.10"},
		{"trusted proxy empty XFF", "192.0.2.10:1234", []string{""}, trustedProxies, "192.0.2.10"},
		{"trusted proxy malformed XFF", "192.0.2.10:1234", []string{"203.0.113.9, not-an-ip"}, trustedProxies, "192.0.2.10"},
		{"all hops trusted", "192.0.2.10:1234", []string{"198.51.100.7"}, trustedProxies, "192.0.2.10"},
		{"trusted ipv6 proxy", "[2001:db8::10]:443", []string{"2606:4700::1111"}, trustedV6, "2606:4700::1111"},
		{"trusted ipv6 proxy chain", "[2001:db8::10]:443", []string{"2606:4700::1111, 2001:db8::20"}, trustedV6, "2606:4700::1111"},
		{"trusted ipv6 proxy ipv4 client", "[2001:db8::10]:443", []string{"203.0.113.5"}, trustedV6, "203.0.113.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := makeRequest(tc.remote, tc.xff)
			if got := clientIP(req, tc.trusted); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOriginMatchesHost(t *testing.T) {
	cases := []struct {
		origin string
		host   string
		want   bool
	}{
		{"http://example.com", "example.com", true},
		{"https://example.com", "example.com", true},
		{"https://example.com:443", "example.com", true},
		{"http://example.com:80", "example.com", true},
		{"http://example.com:80", "example.com:80", true},
		{"https://EXAMPLE.COM", "example.com", true},
		{"https://example.com:8443", "example.com:8443", true},
		{"http://example.com:8080", "example.com", false},
		{"http://example.com:8080", "example.com:8081", false},
		{"https://[2001:db8::1]", "[2001:db8::1]", true},
		{"https://[2001:db8::1]:8443", "[2001:db8::1]:8443", true},
		{"https://[2001:db8::1]:8443", "[2001:db8::1]", false},
		{"null", "example.com", false},
		{"ftp://example.com", "example.com", false},
		{"https://example.com/path", "example.com", false},
		{"https://example.com?x=1", "example.com", false},
		{"https://example.com#frag", "example.com", false},
		{"https://user@example.com", "example.com", false},
		{"https://example.com.evil.test", "example.com", false},
		{"", "example.com", false},
		{"::bad", "example.com", false},
	}
	for _, tc := range cases {
		if got := originMatchesHost(tc.origin, tc.host); got != tc.want {
			t.Errorf("originMatchesHost(%q, %q) = %v, want %v", tc.origin, tc.host, got, tc.want)
		}
	}
}

func TestIsCrossSiteRequest(t *testing.T) {
	makeRequest := func(origin, referer, fetchSite string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "http://example.com/messages", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		if fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		return req
	}
	cases := []struct {
		name                   string
		origin, referer, fetch string
		wantCrossSite          bool
	}{
		{"no headers (curl)", "", "", "", false},
		{"same origin", "https://example.com", "", "", false},
		{"cross-site origin", "https://evil.example", "", "", true},
		{"null origin", "null", "", "", true},
		{"null origin with same-origin fetch metadata", "null", "", "same-origin", false},
		{"null origin with same-site fetch metadata", "null", "", "same-site", true},
		{"null origin with cross-site fetch metadata", "null", "", "cross-site", true},
		{"same referer", "", "https://example.com/page", "", false},
		{"cross-site referer", "", "https://evil.example/page", "", true},
		{"cross-site fetch metadata", "", "", "cross-site", true},
		{"same-origin fetch metadata", "", "", "same-origin", false},
		{"none fetch metadata", "", "", "none", false},
		{"fetch metadata overrides matching origin", "https://example.com", "", "cross-site", true},
		{"origin overrides matching referer", "https://evil.example", "https://example.com/", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := makeRequest(tc.origin, tc.referer, tc.fetch)
			if got := isCrossSiteRequest(req); got != tc.wantCrossSite {
				t.Errorf("isCrossSiteRequest = %v, want %v", got, tc.wantCrossSite)
			}
		})
	}
}
