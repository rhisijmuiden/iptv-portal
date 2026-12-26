package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
	for addr, want := range map[string]bool{
		"169.254.169.254":  true,
		"fe80::1":          true,
		"0.0.0.0":          true,
		"::":               true,
		"224.0.0.1":        true,
		"100.100.100.200":  true,
		"fd00:ec2::254":    true,
		"127.0.0.1":        true,
		"::1":              true,
		"::ffff:127.0.0.1": true,
		"192.168.1.10":     false,
		"10.0.0.5":         false,
		"8.8.8.8":          false,
		"2001:db8::1":      false,
	} {
		if got := Blocked(netip.MustParseAddr(addr), false); got != want {
			t.Errorf("Blocked(%s) = %v, want %v", addr, got, want)
		}
	}
	if Blocked(netip.MustParseAddr("127.0.0.1"), true) {
		t.Error("loopback blocked although allowed")
	}
	if !Blocked(netip.MustParseAddr("169.254.169.254"), true) {
		t.Error("metadata allowed with loopback")
	}
}

func TestControl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	client := func(allow bool) *http.Client {
		tr := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second, Control: Control(allow)}).DialContext}
		return &http.Client{Transport: tr}
	}
	if _, err := client(false).Get(srv.URL); !errors.Is(err, ErrBlocked) {
		t.Errorf("loopback: err = %v, want ErrBlocked", err)
	}
	resp, err := client(true).Get(srv.URL)
	if err != nil {
		t.Fatalf("loopback allowed: %v", err)
	}
	resp.Body.Close()
}

func TestIsLoopbackHost(t *testing.T) {
	for h, want := range map[string]bool{"localhost": true, "127.0.0.2": true, "::1": true, "192.168.1.1": false, "tv.example.com": false} {
		if got := IsLoopbackHost(h); got != want {
			t.Errorf("IsLoopbackHost(%q) = %v", h, got)
		}
	}
}

func TestIsLocal(t *testing.T) {
	if !IsLocal("localhost") || !IsLocal("127.0.1.1") || IsLocal("192.0.2.1") || IsLocal("") {
		t.Error("IsLocal literals")
	}
	if h, err := os.Hostname(); err == nil {
		if addrs, err := net.LookupIP(h); err == nil && len(addrs) > 0 && addrs[0].IsLoopback() && !IsLocal(h) {
			t.Errorf("own host name %s not local", h)
		}
	}
}
