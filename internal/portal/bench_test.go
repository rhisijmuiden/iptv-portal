package portal

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rhisijmuiden/iptv-portal/internal/activity"
	"github.com/rhisijmuiden/iptv-portal/internal/epg"
	"github.com/rhisijmuiden/iptv-portal/internal/stats"
	"github.com/rhisijmuiden/iptv-portal/internal/store"
)

// benchPortal builds a portal with a realistic amount of data: 3000
// channels in 100 groups, 300 radio stations and a guide with a week of
// programmes for 1000 channels.
func benchPortal(b *testing.B) (http.Handler, string) {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	var entries []store.ImportEntry
	for i := range 3000 {
		e := store.ImportEntry{Name: fmt.Sprintf("Channel %d", i), StreamURL: fmt.Sprintf("https://s.example/%d/index.m3u8", i),
			LogoURL: fmt.Sprintf("https://s.example/%d.png", i), Group: fmt.Sprintf("Group %d", i%100)}
		if i < 1000 {
			e.EPGID = fmt.Sprintf("ch%d.nl", i)
		}
		entries = append(entries, e)
	}
	for i := range 300 {
		entries = append(entries, store.ImportEntry{Kind: store.KindRadio, Name: fmt.Sprintf("Radio %d", i),
			StreamURL: fmt.Sprintf("https://r.example/%d.mp3", i), Group: fmt.Sprintf("Radio group %d", i%10)})
	}
	if _, err := st.ImportChannels(ctx, entries); err != nil {
		b.Fatal(err)
	}
	pkg, err := st.SavePackage(ctx, store.Package{Name: "All", AllChannels: true})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := st.SaveUser(ctx, store.User{Username: "jan", Enabled: true, PackageIDs: []int64{pkg}}, "secret1"); err != nil {
		b.Fatal(err)
	}
	// A week of half-hour programmes for 1000 channels.
	var sb strings.Builder
	sb.WriteString("<tv>\n")
	start := time.Now().Add(-5 * time.Hour).Truncate(time.Hour)
	for c := range 1000 {
		fmt.Fprintf(&sb, `<channel id="ch%d.nl"><display-name>Channel %d</display-name></channel>`+"\n", c, c)
	}
	for c := range 1000 {
		for p := range 7 * 48 {
			s := start.Add(time.Duration(p) * 30 * time.Minute)
			fmt.Fprintf(&sb, `<programme start="%s" stop="%s" channel="ch%d.nl"><title>Show %d &amp; more</title><desc>Description of show %d</desc></programme>`+"\n",
				s.Format("20060102150405 -0700"), s.Add(30*time.Minute).Format("20060102150405 -0700"), c, p, p)
		}
	}
	sb.WriteString("</tv>\n")
	xmlPath := filepath.Join(dir, "guide.xml")
	if err := os.WriteFile(xmlPath, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	guideSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, xmlPath) }))
	b.Cleanup(guideSrv.Close)
	guide := epg.New(slog.New(slog.DiscardHandler), dir)
	if err := guide.Refresh(ctx, []string{guideSrv.URL}); err != nil {
		b.Fatal(err)
	}
	h, err := New(st, guide, activity.New(), nil, slog.New(slog.DiscardHandler))
	if err != nil {
		b.Fatal(err)
	}
	h.SetStats(stats.New(st, slog.New(slog.DiscardHandler)))
	chs, _ := st.Channels(ctx, store.ChannelFilter{})
	return h, fmt.Sprint(chs[len(chs)/2].ID)
}

// discardWriter is a ResponseWriter that counts and drops the body, so the
// benchmarks measure the portal and not a growing buffer.
type discardWriter struct {
	hdr  http.Header
	code int
	n    int64
}

func (d *discardWriter) Header() http.Header         { return d.hdr }
func (d *discardWriter) WriteHeader(code int)        { d.code = code }
func (d *discardWriter) Write(b []byte) (int, error) { d.n += int64(len(b)); return len(b), nil }

func benchGet(b *testing.B, h http.Handler, path string, want int, gzip bool) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	var n int64
	for b.Loop() {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.0.2.10:1234"
		if gzip {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		w := &discardWriter{hdr: http.Header{}, code: http.StatusOK}
		h.ServeHTTP(w, req)
		if w.code != want {
			b.Fatalf("%s: status %d", path, w.code)
		}
		n = w.n
	}
	b.ReportMetric(float64(n), "bytes/resp")
}

func BenchmarkPortal(b *testing.B) {
	h, id := benchPortal(b)
	for _, gz := range []bool{false, true} {
		sfx := ""
		if gz {
			sfx = "_gzip"
		}
		b.Run("live_redirect"+sfx, func(b *testing.B) { benchGet(b, h, "/live/jan/secret1/"+id+".m3u8", http.StatusFound, gz) })
		b.Run("player_api_info"+sfx, func(b *testing.B) { benchGet(b, h, "/player_api.php?"+creds, http.StatusOK, gz) })
		b.Run("live_categories"+sfx, func(b *testing.B) {
			benchGet(b, h, "/player_api.php?"+creds+"&action=get_live_categories", http.StatusOK, gz)
		})
		b.Run("live_streams"+sfx, func(b *testing.B) {
			benchGet(b, h, "/player_api.php?"+creds+"&action=get_live_streams", http.StatusOK, gz)
		})
		b.Run("short_epg"+sfx, func(b *testing.B) {
			benchGet(b, h, "/player_api.php?"+creds+"&action=get_short_epg&stream_id=500", http.StatusOK, gz)
		})
		b.Run("m3u"+sfx, func(b *testing.B) { benchGet(b, h, "/get.php?"+creds+"&type=m3u_plus", http.StatusOK, gz) })
		b.Run("xmltv"+sfx, func(b *testing.B) { benchGet(b, h, "/xmltv.php?"+creds, http.StatusOK, gz) })
	}
}

// BenchmarkDumpOutputs writes the responses of the benchmarked endpoints
// to $DUMP_DIR, to compare the output of two versions byte by byte.
func BenchmarkDumpOutputs(b *testing.B) {
	dir := os.Getenv("DUMP_DIR")
	if dir == "" {
		b.Skip("DUMP_DIR not set")
	}
	h, id := benchPortal(b)
	for name, path := range map[string]string{
		"redirect":   "/live/jan/secret1/" + id + ".m3u8",
		"categories": "/player_api.php?" + creds + "&action=get_live_categories",
		"streams":    "/player_api.php?" + creds + "&action=get_live_streams",
		"streams_c":  "/player_api.php?" + creds + "&action=get_live_streams&category_id=" + "5",
		"short_epg":  "/player_api.php?" + creds + "&action=get_short_epg&stream_id=500",
		"table":      "/player_api.php?" + creds + "&action=get_simple_data_table&stream_id=500",
		"m3u":        "/get.php?" + creds + "&type=m3u_plus",
		"m3u_ts":     "/get.php?" + creds + "&type=m3u&output=ts",
		"xmltv":      "/xmltv.php?" + creds,
	} {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		out := fmt.Sprintf("%d %v\n%s", rec.Code, rec.Header(), rec.Body.String())
		if err := os.WriteFile(filepath.Join(dir, name), []byte(out), 0o600); err != nil {
			b.Fatal(err)
		}
	}
}
