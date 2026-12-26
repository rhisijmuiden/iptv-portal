package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/rhisijmuiden/iptv-portal/internal/entra"
	"github.com/rhisijmuiden/iptv-portal/internal/i18n"
	"github.com/rhisijmuiden/iptv-portal/internal/mail"
)

// Settings are the values an admin can change from the admin panel.
type Settings struct {
	// PortalName is shown in the admin panel and sent to clients.
	PortalName string
	// PublicURL is the address clients use to reach the portal, e.g.
	// "https://tv.example.com". It is used to build every link handed to
	// clients, so it must be the address behind any reverse proxy. Empty
	// means "derive from the incoming request".
	PublicURL string
	// AdminPort is the port the admin panel listens on.
	AdminPort int
	// PortalPort is the port the client portal (M3U / Xtream API) listens on.
	PortalPort int
	// EPGURLs are XMLTV guide sources (plain or gzipped) that are merged
	// into the guide served to players.
	EPGURLs []string
	// AutoUpdateCheck makes the portal look for new releases once a day.
	// It only checks; installing is always started by an admin.
	AutoUpdateCheck bool
	// UpdateChannel is "stable" (normal releases only) or "test" (also
	// pre-releases such as v1.2.0-rc.1).
	UpdateChannel string
	// Language is the default language of the interface ("en" or "nl"):
	// used for the invitation pages, emails to users and admins who did
	// not pick a language themselves.
	Language string
	// Mail is the SMTP server used to email users their login details and
	// invitations. An empty host means mail is off.
	Mail mail.Config
	// RadioNowPlaying makes the portal read what radio stations play from
	// their streams and show it in the guide of the players.
	RadioNowPlaying bool
	// RadioLabel puts "Radio | " in front of the names of radio
	// categories in the players, for players that list radio stations
	// between the TV channels.
	RadioLabel bool
	// AccountPortal lets users log in at <portal>/account to see their
	// account, their player details and their viewing history, change
	// their password and reset a forgotten one by email.
	AccountPortal bool
	// StalkerPortal lets MAG boxes and apps that emulate them log in with
	// the MAC address of the device (Stalker / Ministra middleware API).
	// Off by default: a MAC address is easier to guess than a password.
	StalkerPortal bool
	// WebPlayer lets users watch their channels, radio stations and On
	// Demand in the browser from the account pages.
	WebPlayer bool
	// WebPlayerProxy says when the web player gets streams through the
	// portal instead of from the source; see the WebPlayer* constants.
	WebPlayerProxy string
	// SSO lets admins sign in with Microsoft Entra ID next to the local
	// accounts, which keep working as a fallback.
	SSO entra.Config

	// The settings below are set by the "station" command when the portal
	// runs as part of Build My TV Station; a standalone install leaves them
	// empty.

	// BasePath serves the admin panel under a path such as "/portal-admin"
	// instead of the root. The portal itself always stays at the root.
	BasePath string
	// TrustedProxies are the IPs or CIDRs of the reverse proxy. When set,
	// X-Forwarded-* headers are only believed from these addresses.
	TrustedProxies []string
	// ServiceToken lets the station panel use the admin API with
	// "Authorization: Bearer <token>". Empty means no token.
	ServiceToken string
}

// Release channels for UpdateChannel.
const (
	UpdateChannelStable = "stable"
	UpdateChannelTest   = "test"
)

// Modes for WebPlayerProxy.
const (
	// WebPlayerAuto plays from the source and goes through the portal
	// when the browser cannot: an http stream on an https portal, or a
	// source that does not allow other websites (CORS).
	WebPlayerAuto = "auto"
	// WebPlayerAlways sends every stream through the portal.
	WebPlayerAlways = "always"
	// WebPlayerNever never sends live streams through the portal.
	WebPlayerNever = "never"
)

// MinServiceTokenLength is the shortest service token accepted.
const MinServiceTokenLength = 32

// DefaultSettings are used for every key that has not been stored yet.
var DefaultSettings = Settings{
	PortalName:      "IPTV Portal",
	AdminPort:       8080,
	PortalPort:      80,
	AutoUpdateCheck: true,
	UpdateChannel:   UpdateChannelStable,
	Language:        i18n.Default,
	RadioNowPlaying: true,
	RadioLabel:      true,
	AccountPortal:   true,
	WebPlayer:       true,
	WebPlayerProxy:  WebPlayerAuto,
	Mail:            mail.Config{Port: 587, Security: mail.StartTLS},
}

const (
	keyPortalName = "portal_name"
	keyPublicURL  = "public_url"
	keyAdminPort  = "admin_port"
	keyPortalPort = "portal_port"
	keyEPGURLs    = "epg_urls"
	keyAutoUpdate = "auto_update_check"
	keyChannel    = "update_channel"
	keyLanguage   = "language"
	keyNowPlaying = "radio_now_playing"
	keyAccounts   = "account_portal"
	keyRadioLabel = "radio_category_label"
	keyStalker    = "stalker_portal"
	keyWebPlayer  = "web_player"
	keyWebProxy   = "web_player_proxy"

	keySMTPHost     = "smtp_host"
	keySMTPPort     = "smtp_port"
	keySMTPSecurity = "smtp_security"
	keySMTPUser     = "smtp_username"
	keySMTPPassword = "smtp_password"
	keySMTPFrom     = "smtp_from"
	keySMTPFromName = "smtp_from_name"

	keySSOEnabled  = "sso_enabled"
	keySSOTenant   = "sso_tenant_id"
	keySSOClient   = "sso_client_id"
	keySSOSecret   = "sso_client_secret"
	keySSOAdminURL = "sso_admin_url"
	keySSOGroups   = "sso_allowed_groups"
	keySSOAllowAll = "sso_allow_all"

	keyBasePath       = "base_path"
	keyTrustedProxies = "trusted_proxies"
	keyServiceToken   = "service_token"
)

// readSettings reads the settings from the database, falling back to
// defaults.
func (s *Store) readSettings(ctx context.Context) (Settings, error) {
	out := DefaultSettings.clone()
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		switch k {
		case keyPortalName:
			out.PortalName = v
		case keyPublicURL:
			out.PublicURL = v
		case keyAdminPort:
			if p, err := strconv.Atoi(v); err == nil {
				out.AdminPort = p
			}
		case keyPortalPort:
			if p, err := strconv.Atoi(v); err == nil {
				out.PortalPort = p
			}
		case keyEPGURLs:
			out.EPGURLs = strings.Fields(v)
		case keyAutoUpdate:
			out.AutoUpdateCheck = v == "1"
		case keyChannel:
			out.UpdateChannel = v
		case keyLanguage:
			out.Language = v
		case keyNowPlaying:
			out.RadioNowPlaying = v == "1"
		case keyAccounts:
			out.AccountPortal = v == "1"
		case keyRadioLabel:
			out.RadioLabel = v == "1"
		case keyStalker:
			out.StalkerPortal = v == "1"
		case keyWebPlayer:
			out.WebPlayer = v == "1"
		case keyWebProxy:
			out.WebPlayerProxy = v
		case keySMTPHost:
			out.Mail.Host = v
		case keySMTPPort:
			if p, err := strconv.Atoi(v); err == nil {
				out.Mail.Port = p
			}
		case keySMTPSecurity:
			out.Mail.Security = mail.Security(v)
		case keySMTPUser:
			out.Mail.Username = v
		case keySMTPPassword:
			out.Mail.Password = v
		case keySMTPFrom:
			out.Mail.From = v
		case keySMTPFromName:
			out.Mail.FromName = v
		case keySSOEnabled:
			out.SSO.Enabled = v == "1"
		case keySSOTenant:
			out.SSO.TenantID = v
		case keySSOClient:
			out.SSO.ClientID = v
		case keySSOSecret:
			out.SSO.ClientSecret = v
		case keySSOAdminURL:
			out.SSO.AdminURL = v
		case keySSOGroups:
			out.SSO.AllowedGroups = strings.Fields(v)
		case keySSOAllowAll:
			out.SSO.AllowAll = v == "1"
		case keyBasePath:
			out.BasePath = v
		case keyTrustedProxies:
			out.TrustedProxies = strings.Fields(v)
		case keyServiceToken:
			out.ServiceToken = v
		}
	}
	return out, rows.Err()
}

// Validate checks and normalises the settings.
func (st *Settings) Validate() error {
	st.PortalName = strings.TrimSpace(st.PortalName)
	if st.PortalName == "" {
		return errors.New("name must not be empty")
	}
	st.PublicURL = strings.TrimRight(strings.TrimSpace(st.PublicURL), "/")
	if st.PublicURL != "" {
		u, err := url.Parse(st.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("public URL must start with http:// or https://")
		}
	}
	for _, p := range []int{st.AdminPort, st.PortalPort} {
		if p < 1 || p > 65535 {
			return fmt.Errorf("port %d is invalid (1-65535)", p)
		}
	}
	switch st.UpdateChannel {
	case UpdateChannelStable, UpdateChannelTest:
	case "":
		st.UpdateChannel = UpdateChannelStable
	default:
		return fmt.Errorf("release channel %q is invalid (stable or test)", st.UpdateChannel)
	}
	switch st.WebPlayerProxy {
	case WebPlayerAuto, WebPlayerAlways, WebPlayerNever:
	case "":
		st.WebPlayerProxy = WebPlayerAuto
	default:
		return fmt.Errorf("web player mode %q is invalid (auto, always or never)", st.WebPlayerProxy)
	}
	if st.Language == "" {
		st.Language = i18n.Default
	}
	if i18n.Match(st.Language) != st.Language {
		return fmt.Errorf("language %q is not supported", st.Language)
	}
	if st.AdminPort == st.PortalPort {
		return errors.New("admin panel and portal must use different ports")
	}
	var urls []string
	seen := map[string]bool{}
	for _, u := range st.EPGURLs {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		if !isHTTPURL(u) {
			return fmt.Errorf("guide URL %q must start with http:// or https://", u)
		}
		seen[u] = true
		urls = append(urls, u)
	}
	st.EPGURLs = urls
	base, err := CleanBasePath(st.BasePath)
	if err != nil {
		return err
	}
	st.BasePath = base
	var proxies []string
	for _, p := range st.TrustedProxies {
		for _, p := range strings.Split(p, ",") {
			if p = strings.TrimSpace(p); p == "" {
				continue
			}
			if _, err := ParseProxy(p); err != nil {
				return err
			}
			proxies = append(proxies, p)
		}
	}
	st.TrustedProxies = proxies
	st.ServiceToken = strings.TrimSpace(st.ServiceToken)
	if st.ServiceToken != "" && len(st.ServiceToken) < MinServiceTokenLength {
		return fmt.Errorf("service token must be at least %d characters", MinServiceTokenLength)
	}
	if err := st.SSO.Validate(); err != nil {
		return err
	}
	return st.Mail.Validate()
}

// CleanBasePath normalises an admin panel base path: "" and "/" mean the
// root (returned as ""), anything else becomes "/a/b" without a trailing
// slash.
func CleanBasePath(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("base path %q is invalid", "/"+p)
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
				return "", fmt.Errorf("base path %q may only contain letters, digits and - . _ ~", "/"+p)
			}
		}
	}
	return "/" + p, nil
}

// ParseProxy reads a trusted proxy entry: an IP address or a CIDR range.
func ParseProxy(s string) (*net.IPNet, error) {
	if _, n, err := net.ParseCIDR(s); err == nil {
		return n, nil
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return nil, fmt.Errorf("trusted proxy %q is not an IP address or CIDR range", s)
	}
	bits := 128
	if ip4 := ip.To4(); ip4 != nil {
		ip, bits = ip4, 32
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
}

// SaveSettings validates and stores the settings.
func (s *Store) SaveSettings(ctx context.Context, st Settings) error {
	if err := st.Validate(); err != nil {
		return err
	}
	values := map[string]string{
		keyPortalName: st.PortalName,
		keyPublicURL:  st.PublicURL,
		keyAdminPort:  strconv.Itoa(st.AdminPort),
		keyPortalPort: strconv.Itoa(st.PortalPort),
		keyEPGURLs:    strings.Join(st.EPGURLs, "\n"),
		keyAutoUpdate: boolString(st.AutoUpdateCheck),
		keyChannel:    st.UpdateChannel,
		keyLanguage:   st.Language,
		keyNowPlaying: boolString(st.RadioNowPlaying),
		keyAccounts:   boolString(st.AccountPortal),
		keyRadioLabel: boolString(st.RadioLabel),
		keyStalker:    boolString(st.StalkerPortal),
		keyWebPlayer:  boolString(st.WebPlayer),
		keyWebProxy:   st.WebPlayerProxy,

		keySMTPHost:     st.Mail.Host,
		keySMTPPort:     strconv.Itoa(st.Mail.Port),
		keySMTPSecurity: string(st.Mail.Security),
		keySMTPUser:     st.Mail.Username,
		keySMTPPassword: st.Mail.Password,
		keySMTPFrom:     st.Mail.From,
		keySMTPFromName: st.Mail.FromName,

		keySSOEnabled:  boolString(st.SSO.Enabled),
		keySSOTenant:   st.SSO.TenantID,
		keySSOClient:   st.SSO.ClientID,
		keySSOSecret:   st.SSO.ClientSecret,
		keySSOAdminURL: st.SSO.AdminURL,
		keySSOGroups:   strings.Join(st.SSO.AllowedGroups, "\n"),
		keySSOAllowAll: boolString(st.SSO.AllowAll),

		keyBasePath:       st.BasePath,
		keyTrustedProxies: strings.Join(st.TrustedProxies, "\n"),
		keyServiceToken:   st.ServiceToken,
	}
	defer s.settings.forget()
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for k, v := range values {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO settings(key, value) VALUES(?, ?)
				 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// SetEPGURLs replaces the guide sources.
func (s *Store) SetEPGURLs(ctx context.Context, urls []string) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.EPGURLs = urls
	return s.SaveSettings(ctx, st)
}

// AddEPGURL adds a guide source unless it is already configured. It
// reports whether the source was added.
func (s *Store) AddEPGURL(ctx context.Context, u string) (bool, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return false, err
	}
	for _, have := range st.EPGURLs {
		if have == u {
			return false, nil
		}
	}
	st.EPGURLs = append(st.EPGURLs, u)
	return true, s.SaveSettings(ctx, st)
}

func boolString(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// SetAutoUpdateCheck switches the daily update check on or off.
func (s *Store) SetAutoUpdateCheck(ctx context.Context, on bool) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.AutoUpdateCheck = on
	return s.SaveSettings(ctx, st)
}

// SetUpdateChannel selects the release channel ("stable" or "test").
func (s *Store) SetUpdateChannel(ctx context.Context, channel string) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.UpdateChannel = channel
	return s.SaveSettings(ctx, st)
}

// SetMail replaces the mail server settings.
func (s *Store) SetMail(ctx context.Context, m mail.Config) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.Mail = m
	return s.SaveSettings(ctx, st)
}

// SetSSO replaces the Microsoft Entra sign-in settings.
func (s *Store) SetSSO(ctx context.Context, c entra.Config) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.SSO = c
	return s.SaveSettings(ctx, st)
}

// SetRadioNowPlaying switches reading now playing information from radio
// streams on or off.
func (s *Store) SetRadioNowPlaying(ctx context.Context, on bool) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.RadioNowPlaying = on
	return s.SaveSettings(ctx, st)
}

// SetRadioLabel switches the "Radio | " label in front of radio
// categories in the players on or off.
func (s *Store) SetRadioLabel(ctx context.Context, on bool) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	st.RadioLabel = on
	return s.SaveSettings(ctx, st)
}
