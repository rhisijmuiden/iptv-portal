package web

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestForwardedHeaders(t *testing.T) {
	req := func(remote string) *http.Request {
		r := httptest.NewRequest("GET", "http://portal.local/", nil)
		r.RemoteAddr = remote + ":5000"
		r.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.5")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "tv.example.com")
		return r
	}
	t.Cleanup(func() { SetTrustedProxies(nil) })

	// Without trusted proxies: today's rules.
	SetTrustedProxies(nil)
	if ip := ClientIP(req("10.0.0.1")); ip != "10.0.0.5" {
		t.Errorf("private proxy: ClientIP = %s", ip)
	}
	if ip := ClientIP(req("198.51.100.1")); ip != "198.51.100.1" {
		t.Errorf("public client: ClientIP = %s", ip)
	}
	if !IsHTTPS(req("198.51.100.1")) {
		t.Error("X-Forwarded-Proto should be read without trusted proxies")
	}
	if u := BaseURL("", req("10.0.0.1")); u != "https://portal.local" {
		t.Errorf("BaseURL = %s", u)
	}

	// With trusted proxies: only from those.
	_, n, _ := net.ParseCIDR("10.0.0.0/24")
	SetTrustedProxies([]*net.IPNet{n})
	if ip := ClientIP(req("10.0.0.1")); ip != "203.0.113.9" {
		t.Errorf("trusted proxy: ClientIP = %s", ip)
	}
	if ip := ClientIP(req("192.168.1.1")); ip != "192.168.1.1" {
		t.Errorf("untrusted private address: ClientIP = %s", ip)
	}
	if IsHTTPS(req("192.168.1.1")) {
		t.Error("X-Forwarded-Proto believed from an untrusted address")
	}
	if u := BaseURL("", req("10.0.0.1")); u != "https://tv.example.com" {
		t.Errorf("trusted BaseURL = %s", u)
	}
	if u := BaseURL("", req("192.168.1.1")); u != "http://portal.local" {
		t.Errorf("untrusted BaseURL = %s", u)
	}
}

func TestIsLocalPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/":                true,
		"/users?q=a%2Fb":   true,
		"/account/login":   true,
		"":                 false,
		"users":            false,
		"//evil.com":       false,
		`/\evil.com`:       false,
		"/\t/evil.com":     false,
		"/\n/evil.com":     false,
		"/\r//evil.com":    false,
		"https://evil.com": false,
	} {
		if got := IsLocalPath(p); got != want {
			t.Errorf("IsLocalPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("10.0.0.1") {
			t.Fatalf("blocked after %d failures", i)
		}
		l.Fail("10.0.0.1")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("allowed after max failures")
	}
	if !l.Allow("10.0.0.2") {
		t.Fatal("other address blocked")
	}

	// A success clears the count, but alternating guesses with a working
	// login still runs into the total.
	l = NewLimiter(3, time.Minute)
	n := 0
	for l.Allow("10.0.0.1") && n < 100 {
		l.Fail("10.0.0.1")
		l.Fail("10.0.0.1")
		l.Reset("10.0.0.1")
		n += 2
	}
	if n != 3*hardFactor+1 {
		t.Errorf("%d failures allowed with resets in between, want %d", n, 3*hardFactor+1)
	}

	// IPv6 addresses in one /64 share a count.
	l = NewLimiter(2, time.Minute)
	l.Fail("2001:db8:1:2::1")
	l.Fail("2001:db8:1:2:ffff::9")
	if l.Allow("2001:db8:1:2::abcd") {
		t.Error("address in the same /64 allowed")
	}
	if !l.Allow("2001:db8:1:3::1") {
		t.Error("other /64 blocked")
	}
}
