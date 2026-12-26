package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzip(t *testing.T) {
	body := strings.Repeat("#EXTINF:-1,Channel\nhttp://example/live/1.m3u8\n", 200)
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "https://example/stream.m3u8", http.StatusFound)
		case "/error":
			http.Error(w, "invalid username or password", http.StatusUnauthorized)
		default:
			w.Header().Set("Content-Type", "audio/x-mpegurl")
			io.WriteString(w, body)
		}
	}))
	get := func(path, enc string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := get("/m3u", "gzip, deflate")
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("headers = %v", rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	if string(got) != body {
		t.Error("body differs after decompressing")
	}

	for _, enc := range []string{"", "identity", "gzip;q=0", "br"} {
		if rec := get("/m3u", enc); rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != body {
			t.Errorf("Accept-Encoding %q: compressed or changed", enc)
		}
	}
	if rec := get("/redirect", "gzip"); rec.Code != http.StatusFound || rec.Header().Get("Content-Encoding") != "" ||
		rec.Header().Get("Location") != "https://example/stream.m3u8" {
		t.Errorf("redirect: %d %v", rec.Code, rec.Header())
	}
	rec = get("/error", "gzip")
	zr, err = gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(zr)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(string(got), "invalid username") {
		t.Errorf("error: %d %q", rec.Code, got)
	}
}

func TestStaticETag(t *testing.T) {
	h := Static()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/static/style.css", nil))
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || tag == "" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("first request: %d %v", rec.Code, rec.Header())
	}
	req := httptest.NewRequest("GET", "/static/style.css", nil)
	req.Header.Set("If-None-Match", tag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("revalidation: %d, want 304", rec.Code)
	}
}
