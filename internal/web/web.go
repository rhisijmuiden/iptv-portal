// Package web holds what the admin panel and the client portal share: the
// stylesheet, login rate limiting, client address handling and the health
// check.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rhisijmuiden/iptv-portal/internal/version"
)

// App is the name this program reports in /healthz and station.json.
const App = "iptv-portal"

// StationContract is the version of the Build My TV Station contract this
// program implements.
const StationContract = 1

//go:embed static
var staticFS embed.FS

// Static serves the shared assets under /static/.
//
// Embedded files have no modification time, so browsers got no validator
// and downloaded the stylesheet, fonts and scripts again on every page.
// Each file now has an ETag (a hash of its content, so it changes with an
// update) and browsers revalidate it: unchanged files cost a 304.
func Static() http.Handler {
	sub, _ := fs.Sub(staticFS, "static")
	files := http.FileServerFS(sub)
	tags := staticETags(sub)
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tag, ok := tags[r.URL.Path]; ok {
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
}

// staticETags hashes every file once.
func staticETags(fsys fs.FS) map[string]string {
	tags := map[string]string{}
	fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(b)
		tags[p] = `"` + hex.EncodeToString(sum[:12]) + `"`
		return nil
	})
	return tags
}

// Limiter counts failed attempts per client address within a time window.
//
// Reset clears the count after a successful attempt, so a user who mistyped
// a few times is not held back. A second count is never cleared by Reset
// and allows hardFactor times as many failures: without it, anyone with one
// working login could alternate it with guesses at other accounts and never
// be stopped.
type Limiter struct {
	mu        sync.Mutex
	max       int
	window    time.Duration
	failures  map[string][]time.Time
	total     map[string][]time.Time
	lastSweep time.Time
}

// hardFactor is how many times max failures an address may make within the
// window in total, successful attempts in between or not.
const hardFactor = 5

// NewLimiter allows max failures per address within window.
func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, failures: map[string][]time.Time{}, total: map[string][]time.Time{}}
}

// limiterKey groups IPv6 addresses by their /64, the block one subscriber
// usually gets, so rotating through it does not give fresh attempts. Other
// keys are used as they are.
func limiterKey(key string) string {
	ip := net.ParseIP(key)
	if ip == nil || ip.To4() != nil {
		return key
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

func recent(m map[string][]time.Time, key string, cutoff time.Time) []time.Time {
	var keep []time.Time
	for _, t := range m[key] {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(m, key)
	} else {
		m[key] = keep
	}
	return keep
}

// sweep drops expired entries now and then, so addresses that failed once
// and never came back do not pile up in memory.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < l.window {
		return
	}
	l.lastSweep = now
	cutoff := now.Add(-l.window)
	for _, m := range []map[string][]time.Time{l.failures, l.total} {
		for k := range m {
			recent(m, k, cutoff)
		}
	}
}

// Allow reports whether ip may make another attempt.
func (l *Limiter) Allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.sweep(now)
	key, cutoff := limiterKey(ip), now.Add(-l.window)
	return len(recent(l.failures, key, cutoff)) < l.max && len(recent(l.total, key, cutoff)) < l.max*hardFactor
}

// Fail records a failed attempt.
func (l *Limiter) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	key, cutoff := limiterKey(ip), now.Add(-l.window)
	l.failures[key] = append(recent(l.failures, key, cutoff), now)
	l.total[key] = append(recent(l.total, key, cutoff), now)
}

// Failed reports whether ip failed at all within the window, successful
// attempts in between or not.
func (l *Limiter) Failed(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(recent(l.total, limiterKey(ip), time.Now().Add(-l.window))) > 0
}

// Reset clears the failures of ip after a successful attempt. The total
// count stays, see Limiter.
func (l *Limiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, limiterKey(ip))
}

// trustedProxies holds the configured reverse proxy addresses; nil (the
// default) keeps the built-in rules below.
var trustedProxies atomic.Pointer[[]*net.IPNet]

// SetTrustedProxies limits the X-Forwarded-* headers to requests from these
// networks. An empty list restores the default rules.
func SetTrustedProxies(nets []*net.IPNet) {
	if len(nets) == 0 {
		trustedProxies.Store(nil)
		return
	}
	trustedProxies.Store(&nets)
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host
}

func isTrusted(nets []*net.IPNet, addr string) bool {
	ip := net.ParseIP(strings.TrimSpace(addr))
	if ip == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// fromTrustedProxy reports whether r came from a configured trusted proxy.
// ok is false when no proxies are configured.
func fromTrustedProxy(r *http.Request) (trusted, ok bool) {
	nets := trustedProxies.Load()
	if nets == nil {
		return false, false
	}
	return isTrusted(*nets, remoteIP(r)), true
}

// ClientIP returns the remote address. Without configured trusted proxies,
// X-Forwarded-For is only trusted when the request comes from a local or
// private address, i.e. a reverse proxy on the same host or network. With
// trusted proxies, it is only read from those, and the client is the last
// address in the chain that is not a trusted proxy itself.
func ClientIP(r *http.Request) string {
	host := remoteIP(r)
	fwd := r.Header.Get("X-Forwarded-For")
	if nets := trustedProxies.Load(); nets != nil {
		if fwd == "" || !isTrusted(*nets, host) {
			return host
		}
		parts := strings.Split(fwd, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			if p := strings.TrimSpace(parts[i]); p != "" && !isTrusted(*nets, p) {
				return p
			}
		}
		return strings.TrimSpace(parts[0])
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || ip.IsPrivate()) && fwd != "" {
		parts := strings.Split(fwd, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	return host
}

// IsHTTPS reports whether the client used HTTPS, directly or via a proxy.
// With trusted proxies configured, X-Forwarded-Proto is only believed from
// those.
func IsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if trusted, ok := fromTrustedProxy(r); ok && !trusted {
		return false
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// requestHost is the host the client asked for. X-Forwarded-Host is only
// used when it comes from a configured trusted proxy.
func requestHost(r *http.Request) string {
	if trusted, _ := fromTrustedProxy(r); trusted {
		if fh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fh != "" {
			return fh
		}
	}
	return r.Host
}

// BaseURL returns the address clients use to reach the server that
// received r: publicURL when set, otherwise the scheme and host of r.
func BaseURL(publicURL string, r *http.Request) string {
	if publicURL != "" {
		return strings.TrimRight(publicURL, "/")
	}
	scheme := "http"
	if IsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + requestHost(r)
}

// Health answers /healthz with the status, name, version and station
// contract of this program. It needs no login and holds no secrets.
func Health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(struct {
		Status   string `json:"status"`
		App      string `json:"app"`
		Version  string `json:"version"`
		Contract int    `json:"contract"`
	}{"ok", App, version.Version, StationContract})
}

// Sentence capitalises an error message and ends it with a period, for
// display on a page.
func Sentence(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// IsLocalPath reports whether p is a path on this server ("/users?q=x"),
// so redirecting to it cannot send the visitor to another site.
//
// Control characters are refused because browsers drop tabs and line
// breaks from a Location header: "/\t/evil.com" would become "//evil.com".
func IsLocalPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(p, `\`) {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == ""
}

// LocalPath returns p when it is a local path, otherwise "/".
func LocalPath(p string) string {
	if IsLocalPath(p) {
		return p
	}
	return "/"
}
