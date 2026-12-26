package portal

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/rhisijmuiden/iptv-portal/internal/epg"
	"github.com/rhisijmuiden/iptv-portal/internal/i18n"
	"github.com/rhisijmuiden/iptv-portal/internal/store"
	"github.com/rhisijmuiden/iptv-portal/internal/web"
)

// This file implements the parts of the Xtream Codes API that IPTV players
// (MyTVOnline, TiviMate, IPTV Smarters, ...) use for live TV (On Demand is
// in vod.go), plus the
// classic get.php playlist and xmltv.php guide. Streams are never proxied:
// /live/... answers with a redirect to the broadcaster's own URL.

// auth checks the username and password of a player request. On failure it
// writes the response and returns false.
func (h *Handler) auth(w http.ResponseWriter, r *http.Request, username, password string) (store.User, bool) {
	ip := web.ClientIP(r)
	if !h.authLimiter.Allow(ip) {
		http.Error(w, "too many failed logins, try again later", http.StatusTooManyRequests)
		return store.User{}, false
	}
	u, err := h.store.AuthenticateUser(r.Context(), username, password)
	switch {
	case errors.Is(err, store.ErrInvalidLogin):
		h.authLimiter.Fail(ip)
		http.Error(w, "invalid username or password", http.StatusUnauthorized)
		return u, false
	case errors.Is(err, store.ErrUserInactive):
		http.Error(w, "account is disabled or expired", http.StatusForbidden)
		return u, false
	case err != nil:
		h.serverError(w, err)
		return u, false
	}
	h.authLimiter.Reset(ip)
	h.seen(r, u, ip)
	return u, true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// ---- player_api.php ----

func (h *Handler) playerAPI(w http.ResponseWriter, r *http.Request) {
	username, password := r.FormValue("username"), r.FormValue("password")
	ip := web.ClientIP(r)
	if !h.authLimiter.Allow(ip) {
		w.WriteHeader(http.StatusTooManyRequests)
		writeJSON(w, map[string]any{"user_info": map[string]any{"auth": 0}})
		return
	}
	u, err := h.store.AuthenticateUser(r.Context(), username, password)
	if errors.Is(err, store.ErrInvalidLogin) {
		h.authLimiter.Fail(ip)
		writeJSON(w, map[string]any{"user_info": map[string]any{"auth": 0}})
		return
	}
	if err != nil && !errors.Is(err, store.ErrUserInactive) {
		h.serverError(w, err)
		return
	}
	h.authLimiter.Reset(ip)
	active := err == nil
	if active {
		h.seen(r, u, ip)
	}

	action := r.FormValue("action")
	if action == "" {
		st, err := h.store.Settings(r.Context())
		if err != nil {
			h.serverError(w, err)
			return
		}
		writeJSON(w, map[string]any{
			"user_info":   userInfo(u, password, h.activity.ActiveConnections(u.ID)),
			"server_info": serverInfo(web.BaseURL(st.PublicURL, r)),
		})
		return
	}
	if !active {
		writeJSON(w, []any{})
		return
	}
	switch action {
	case "get_live_categories":
		h.liveCategories(w, r, u)
	case "get_live_streams":
		h.liveStreams(w, r, u)
	case "get_short_epg":
		h.shortEPG(w, r, u, false)
	case "get_simple_data_table":
		h.shortEPG(w, r, u, true)
	case "get_vod_categories", "get_vod_streams", "get_series_categories", "get_series",
		"get_vod_info", "get_series_info":
		h.vodAction(w, r, u, action)
	default:
		writeJSON(w, []any{})
	}
}

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// userInfo describes the account; a max_connections of "0" means no limit.
func userInfo(u store.User, password string, activeCons int) map[string]any {
	status := "Active"
	switch {
	case !u.Enabled:
		status = "Disabled"
	case u.Expired():
		status = "Expired"
	}
	var exp any // null means no expiry
	if u.ExpiresAt != nil {
		exp = unix(*u.ExpiresAt)
	}
	return map[string]any{
		"username":               u.Username,
		"password":               password,
		"message":                "",
		"auth":                   1,
		"status":                 status,
		"exp_date":               exp,
		"is_trial":               "0",
		"active_cons":            strconv.Itoa(activeCons),
		"created_at":             unix(u.CreatedAt),
		"max_connections":        strconv.Itoa(u.ConnectionLimit()),
		"allowed_output_formats": []string{"m3u8", "ts"},
	}
}

func serverInfo(base string) map[string]any {
	u, _ := url.Parse(base)
	scheme, host, port := "http", base, "80"
	if u != nil {
		scheme, host = u.Scheme, u.Hostname()
		port = u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[scheme]
		}
	}
	httpsPort := "443"
	if scheme == "https" {
		httpsPort = port
	}
	now := time.Now()
	return map[string]any{
		"url":             host,
		"port":            port,
		"https_port":      httpsPort,
		"server_protocol": scheme,
		"rtmp_port":       "0",
		"timezone":        timezoneName(),
		"timestamp_now":   now.Unix(),
		"time_now":        now.Format("2006-01-02 15:04:05"),
	}
}

// timezoneName returns the IANA name of the server's time zone (Go only
// reports "Local" when it comes from /etc/localtime).
func timezoneName() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	if b, err := os.ReadFile("/etc/timezone"); err == nil {
		if tz := strings.TrimSpace(string(b)); tz != "" {
			return tz
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(target, "zoneinfo/"); i >= 0 {
			return target[i+len("zoneinfo/"):]
		}
	}
	return "UTC"
}

// uncategorisedRadio is the Xtream category id of radio stations without
// a category, so they do not end up in "Other" between the TV channels.
const uncategorisedRadio = 999999999

// categoryID is the Xtream category id of a channel; uncategorised TV
// channels are grouped under "0".
func categoryID(c store.Channel) string {
	if c.IsRadio() && c.CategoryID == 0 {
		return strconv.Itoa(uncategorisedRadio)
	}
	return strconv.FormatInt(c.CategoryID, 10)
}

// categoryName is the group name players show for a channel. With
// label on, radio groups start with "Radio | " unless their name already
// says radio, so players without a radio section still keep them apart
// from TV.
func categoryName(c store.Channel, label bool) string {
	switch {
	case c.CategoryID == 0 && c.IsRadio():
		return "Radio"
	case c.CategoryID == 0:
		return "Other"
	case c.IsRadio() && label && !strings.Contains(strings.ToLower(c.Category), "radio"):
		return "Radio | " + c.Category
	}
	return c.Category
}

// streamType is the Xtream stream type: "radio_streams" lets players with
// a radio section put the station there.
func streamType(c store.Channel) string {
	if c.IsRadio() {
		return "radio_streams"
	}
	return "live"
}

// playerEntry is a channel in the list a player gets, under the group it
// is listed in.
type playerEntry struct {
	store.Channel
	favourite bool // listed in the Favourites group
}

func (e playerEntry) categoryID() string {
	if e.favourite {
		return strconv.Itoa(favouritesCategory)
	}
	return categoryID(e.Channel)
}

func (e playerEntry) categoryName(label bool, favourites string) string {
	if e.favourite {
		return favourites
	}
	return categoryName(e.Channel, label)
}

// playerChannels returns the list of channels players get: the
// favourites group first when the user wants it, then all TV channels,
// then the radio stations, each in the user's order of groups.
func (h *Handler) playerChannels(ctx context.Context, u store.User) ([]playerEntry, error) {
	v, prefs, err := h.playerView(ctx, u)
	if err != nil {
		return nil, err
	}
	n := len(v.Channels)
	if prefs.FavouritesGroup {
		n += len(v.Favourites)
	}
	out := make([]playerEntry, 0, n)
	if prefs.FavouritesGroup {
		for _, c := range v.Favourites {
			out = append(out, playerEntry{Channel: c, favourite: true})
		}
	}
	for _, c := range v.Channels {
		out = append(out, playerEntry{Channel: c})
	}
	return out, nil
}

// favouritesName is the name of the Favourites group in the portal's
// default language.
func favouritesName(st store.Settings) string { return i18n.T(st.Language, "Favourites") }

func (h *Handler) liveCategories(w http.ResponseWriter, r *http.Request, u store.User) {
	chs, err := h.playerChannels(r.Context(), u)
	if err != nil {
		h.serverError(w, err)
		return
	}
	st, err := h.store.Settings(r.Context())
	if err != nil {
		h.serverError(w, err)
		return
	}
	out := []map[string]any{}
	seen := map[string]bool{}
	favourites := favouritesName(st)
	for _, c := range chs {
		id := c.categoryID()
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, map[string]any{"category_id": id, "category_name": c.categoryName(st.RadioLabel, favourites), "parent_id": 0})
	}
	writeJSON(w, out)
}

func (h *Handler) liveStreams(w http.ResponseWriter, r *http.Request, u store.User) {
	chs, err := h.playerChannels(r.Context(), u)
	if err != nil {
		h.serverError(w, err)
		return
	}
	st, err := h.store.Settings(r.Context())
	if err != nil {
		h.serverError(w, err)
		return
	}
	base := web.BaseURL(st.PublicURL, r)
	want := r.FormValue("category_id")
	out := make([]liveStream, 0, len(chs))
	for i, c := range chs {
		catID := c.categoryID()
		if want != "" && want != catID {
			continue
		}
		cat, _ := strconv.ParseInt(catID, 10, 64)
		var epg *string
		if id := epgID(c.Channel); id != "" {
			epg = &id
		}
		out = append(out, liveStream{
			Num:          i + 1,
			Name:         c.Name,
			StreamType:   streamType(c.Channel),
			StreamID:     c.ID,
			StreamIcon:   logoURL(base, c.Channel),
			EPGChannelID: epg,
			Added:        "0",
			CategoryID:   catID,
			CategoryIDs:  []int64{cat},
		})
	}
	writeJSON(w, out)
}

// liveStream is an entry of get_live_streams. The fields are in
// alphabetical order, the order the keys had when this was a map.
type liveStream struct {
	Added             string  `json:"added"`
	CategoryID        string  `json:"category_id"`
	CategoryIDs       []int64 `json:"category_ids"`
	CustomSID         string  `json:"custom_sid"`
	DirectSource      string  `json:"direct_source"`
	EPGChannelID      *string `json:"epg_channel_id"`
	Name              string  `json:"name"`
	Num               int     `json:"num"`
	StreamIcon        string  `json:"stream_icon"`
	StreamID          int64   `json:"stream_id"`
	StreamType        string  `json:"stream_type"`
	TVArchive         int     `json:"tv_archive"`
	TVArchiveDuration int     `json:"tv_archive_duration"`
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// userChannel returns a channel the user may open; channels in groups
// locked by parental control are not found.
func (h *Handler) userChannel(r *http.Request, u store.User, id int64) (store.Channel, bool, error) {
	v, _, err := h.playerView(r.Context(), u)
	if err != nil {
		return store.Channel{}, false, err
	}
	c, ok := v.Playable[id]
	return c, ok, nil
}

func (h *Handler) shortEPG(w http.ResponseWriter, r *http.Request, u store.User, all bool) {
	id, _ := strconv.ParseInt(r.FormValue("stream_id"), 10, 64)
	c, ok, err := h.userChannel(r, u, id)
	if err != nil {
		h.serverError(w, err)
		return
	}
	listings := []map[string]any{}
	if ok && epgID(c) != "" {
		now := time.Now()
		from, until := now, now.Add(7*24*time.Hour)
		if all {
			from = now.Add(-6 * time.Hour)
		}
		limit, _ := strconv.Atoi(r.FormValue("limit"))
		if limit <= 0 && !all {
			limit = 4
		}
		var progs []epg.Programme
		if h.radioGuide(c) {
			st, err := h.store.Settings(r.Context())
			if err != nil {
				h.serverError(w, err)
				return
			}
			for _, p := range radioProgrammes(st.Language, c, h.currentSong(r.Context(), st, c, true), now) {
				if p.Stop.After(from) && p.Start.Before(until) {
					progs = append(progs, p)
				}
			}
		} else {
			progs = h.guide.Programmes(c.EPGID, from, until)
		}
		for _, p := range progs {
			if limit > 0 && len(listings) >= limit {
				break
			}
			l := map[string]any{
				"id":              strconv.FormatInt(p.Start.Unix(), 10),
				"epg_id":          p.Channel,
				"title":           base64.StdEncoding.EncodeToString([]byte(p.Title)),
				"lang":            "",
				"start":           p.Start.Local().Format("2006-01-02 15:04:05"),
				"end":             p.Stop.Local().Format("2006-01-02 15:04:05"),
				"description":     base64.StdEncoding.EncodeToString([]byte(p.Desc)),
				"channel_id":      p.Channel,
				"start_timestamp": unix(p.Start),
				"stop_timestamp":  unix(p.Stop),
				"has_archive":     0,
			}
			if all {
				playing := 0
				if !p.Start.After(now) && p.Stop.After(now) {
					playing = 1
				}
				l["now_playing"] = playing
			}
			listings = append(listings, l)
		}
	}
	writeJSON(w, map[string]any{"epg_listings": listings})
}

// ---- stream redirect ----

// liveRedirect handles /live/{user}/{pass}/{id}.{ext} by redirecting the
// player to the channel's own stream URL.
func (h *Handler) liveRedirect(w http.ResponseWriter, r *http.Request) {
	u, ok := h.auth(w, r, r.PathValue("user"), r.PathValue("pass"))
	if !ok {
		return
	}
	file := r.PathValue("file")
	id, err := strconv.ParseInt(strings.TrimSuffix(file, path.Ext(file)), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	c, found, err := h.userChannel(r, u, id)
	if err != nil {
		h.serverError(w, err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if !h.open(w, r, u, c.ID, c.Name, c.Kind) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, c.StreamURL, http.StatusFound)
}

// seen records an authenticated request from a player.
func (h *Handler) seen(r *http.Request, u store.User, ip string) {
	h.activity.Seen(u.ID, u.Username, ip, r.UserAgent())
	h.stats.Seen(r.Context(), u.ID, ip)
}

// open records that the player starts watching, or refuses it with 403
// when the user already watches from as many places as allowed.
func (h *Handler) open(w http.ResponseWriter, r *http.Request, u store.User, channelID int64, title, kind string) bool {
	if h.tryOpen(r, u, channelID, title, kind) {
		return true
	}
	http.Error(w, "maximum number of connections reached", http.StatusForbidden)
	return false
}

// tryOpen records that the user starts watching, unless they already
// watch from as many places as allowed.
func (h *Handler) tryOpen(r *http.Request, u store.User, channelID int64, title, kind string) bool {
	limit := u.ConnectionLimit()
	ip := web.ClientIP(r)
	if h.activity.Open(u.ID, u.Username, ip, r.UserAgent(), channelID, title, limit) {
		h.stats.Open(r.Context(), u.ID, u.Username, ip, r.UserAgent(), channelID, title, kind)
		return true
	}
	h.log.Info("connection limit reached", "username", u.Username, "ip", ip, "limit", limit)
	return false
}

// ---- get.php / xmltv.php ----

var m3uAttrReplacer = strings.NewReplacer(`"`, `'`, "\n", " ", "\r", " ")

func m3uAttr(s string) string { return m3uAttrReplacer.Replace(s) }

// m3uGroup is the group-title of a channel; uncategorised TV channels keep
// an empty group as before.
func m3uGroup(c playerEntry, label bool, favourites string) string {
	if c.CategoryID == 0 && !c.IsRadio() && !c.favourite {
		return ""
	}
	return c.categoryName(label, favourites)
}

func (h *Handler) getPlaylist(w http.ResponseWriter, r *http.Request) {
	username, password := r.FormValue("username"), r.FormValue("password")
	u, ok := h.auth(w, r, username, password)
	if !ok {
		return
	}
	st, err := h.store.Settings(r.Context())
	if err != nil {
		h.serverError(w, err)
		return
	}
	chs, err := h.playerChannels(r.Context(), u)
	if err != nil {
		h.serverError(w, err)
		return
	}
	base := web.BaseURL(st.PublicURL, r)
	creds := url.Values{"username": {username}, "password": {password}}.Encode()
	ext := "m3u8"
	if r.FormValue("output") == "ts" || r.FormValue("output") == "mpegts" {
		ext = "ts"
	}
	plus := r.FormValue("type") != "m3u"

	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="playlist.m3u"`)
	w.Header().Set("Cache-Control", "no-store")
	bw := bufio.NewWriterSize(w, 64<<10)
	favourites := favouritesName(st)
	// The part of every stream address before the channel id.
	live := base + "/live/" + url.PathEscape(username) + "/" + url.PathEscape(password) + "/"
	suffix := "." + ext + "\n"
	var num []byte
	epgURL := base + "/xmltv.php?" + creds
	bw.WriteString(`#EXTM3U url-tvg="` + epgURL + `" x-tvg-url="` + epgURL + "\"\n")
	for _, c := range chs {
		if plus {
			// radio="true" lets players that know it (Kodi, TiviMate) show
			// the station as radio; others ignore it.
			radio := ""
			if c.IsRadio() {
				radio = ` radio="true"`
			}
			bw.WriteString(`#EXTINF:-1 tvg-id="` + m3uAttr(epgID(c.Channel)) + `" tvg-name="` + m3uAttr(c.Name) +
				`" tvg-logo="` + m3uAttr(logoURL(base, c.Channel)) + `" group-title="` + m3uAttr(m3uGroup(c, st.RadioLabel, favourites)) + `"` + radio + `,` + m3uAttr(c.Name) + "\n")
		} else {
			bw.WriteString("#EXTINF:-1," + m3uAttr(c.Name) + "\n")
		}
		bw.WriteString(live)
		num = strconv.AppendInt(num[:0], c.ID, 10)
		bw.Write(num)
		bw.WriteString(suffix)
	}
	bw.Flush()
}

func (h *Handler) xmltv(w http.ResponseWriter, r *http.Request) {
	u, ok := h.auth(w, r, r.FormValue("username"), r.FormValue("password"))
	if !ok {
		return
	}
	v, _, err := h.playerView(r.Context(), u)
	if err != nil {
		h.serverError(w, err)
		return
	}
	chs := v.Listed()
	st, err := h.store.Settings(r.Context())
	if err != nil {
		h.serverError(w, err)
		return
	}
	base, now := web.BaseURL(st.PublicURL, r), time.Now()
	var out []epg.Channel
	for _, c := range chs {
		id := epgID(c)
		if id == "" {
			continue
		}
		ch := epg.Channel{ID: id, Name: c.Name, Logo: logoURL(base, c)}
		if h.radioGuide(c) {
			// Only what is cached: reading every stream would make the
			// guide download slow.
			ch.Programmes = radioProgrammes(st.Language, c, h.currentSong(r.Context(), st, c, false), now)
		}
		out = append(out, ch)
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := h.guide.WriteXMLTV(w, out); err != nil {
		h.log.Warn("writing guide", "err", err)
	}
}
