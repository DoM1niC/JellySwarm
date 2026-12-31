package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Identity sind die Angaben des Clients über sich und das Ergebnis der Token-Prüfung.
type Identity struct {
	Client, Device, DeviceID, Version, Token string
	IsAPIKey                                 bool
	Valid                                    bool // Token gültig und Konto nicht gesperrt
	User                                     *store.User
	Row                                      *store.Device
	key                                      *store.APIKey
	ticket                                   *ticket // Zugang nur zu einem Titel, siehe tickets.go
}

// authParts zerlegt „Client="…", Device="…", Token="…"“ wie AuthorizationContext.GetParts.
func authParts(h string) map[string]string {
	m := map[string]string{}
	var key string
	zu := func(t string) string {
		t = strings.Trim(t, `"`)
		if u, err := url.QueryUnescape(t); err == nil {
			return u
		}
		return t
	}
	inText, start := false, 0
	for i := 0; i < len(h); i++ {
		switch h[i] {
		case '"':
			inText = !inText
		case ',':
			if inText {
				continue
			}
			if start < i {
				m[key] = zu(strings.TrimSpace(h[start:i]))
				key = ""
			}
			start = i + 1
		case '=':
			if !inText {
				key = strings.TrimSpace(h[start:i])
				start = i + 1
			}
		}
	}
	if start < len(h) {
		m[key] = zu(strings.TrimSpace(h[start:]))
	}
	return m
}

func (s *Server) claims(r *http.Request, query map[string][]string) Identity {
	alt := s.Config.Server().EnableLegacyAuthorization
	h := r.Header.Get("Authorization")
	if h == "" && alt {
		h = r.Header.Get("X-Emby-Authorization")
	}
	var i Identity
	if art, rest, ok := strings.Cut(h, " "); ok && (strings.EqualFold(art, "MediaBrowser") || alt && strings.EqualFold(art, "Emby")) {
		m := authParts(rest)
		i = Identity{Client: m["Client"], Device: m["Device"], DeviceID: m["DeviceId"], Version: m["Version"], Token: m["Token"]}
	}
	erster := func(k string) string {
		if l := query[k]; len(l) > 0 {
			return l[0]
		}
		return ""
	}
	if i.Token == "" && alt {
		if i.Token = r.Header.Get("X-Emby-Token"); i.Token == "" {
			i.Token = r.Header.Get("X-MediaBrowser-Token")
		}
	}
	if i.Token == "" {
		i.Token = erster("apikey")
	}
	if i.Token == "" && alt {
		i.Token = erster("api_key")
	}
	return i
}

// identify prüft das Token (AuthorizationContext + AuthService). Karten zählen nur mit tickets; wer sie annimmt, muss auch ticket.allows fragen.
func (s *Server) identify(ctx context.Context, r *http.Request, query map[string][]string, tickets bool) (Identity, error) {
	i := s.claims(r, query)
	if i.Token == "" {
		return i, nil
	}
	if strings.HasPrefix(i.Token, ticketPrefix) {
		if !tickets {
			return i, nil
		}
		t, err := s.openTicket(ctx, i.Token)
		if err != nil || t == nil {
			return i, err
		}
		return s.identifyTicket(ctx, i, t, query)
	}
	d, err := s.Store.DeviceByToken(ctx, i.Token)
	if err != nil {
		return i, err
	}
	leer := func(t string) bool { return strings.TrimSpace(t) == "" }
	if d == nil {
		k, err := s.Store.APIKeyByToken(ctx, i.Token)
		if err != nil || k == nil {
			return i, err
		}
		i.IsAPIKey, i.Valid, i.key = true, true, k
		i.Client = k.Name
		if leer(i.DeviceID) {
			i.DeviceID = s.ID
		}
		if leer(i.Device) {
			i.Device = s.Name()
		}
		if leer(i.Version) {
			i.Version = Version
		}
		if time.Since(k.LastActivity.Time) > 3*time.Minute {
			_ = s.Store.TouchAPIKey(ctx, k.ID)
		}
		return i, nil
	}
	i.Row = d
	neu := *d
	aendern := false
	if leer(i.Client) {
		i.Client = d.AppName
	}
	if leer(i.DeviceID) {
		i.DeviceID = d.DeviceID
	}
	darf := !strings.Contains(strings.ToLower(i.Client), "chromecast") // Token kann an ein Cast-Gerät weitergegeben sein
	if leer(i.Device) {
		i.Device = d.DeviceName
	} else if i.Device != d.DeviceName && darf {
		neu.DeviceName, aendern = i.Device, true
	}
	if leer(i.Version) {
		i.Version = d.AppVersion
	} else if i.Version != d.AppVersion && darf {
		neu.AppVersion, aendern = i.Version, true
	}
	if time.Since(d.LastActivity.Time) > 3*time.Minute {
		neu.LastActivity, aendern = dto.Now(), true
	}
	if i.User, err = s.Store.User(ctx, d.UserID); err != nil {
		return i, err
	}
	if i.User == nil {
		return i, nil
	}
	if aendern {
		if err := s.Store.SaveDevice(ctx, &neu); err != nil {
			s.Log.Warn("Gerät nicht gespeichert", "fehler", err)
		}
		i.Row = &neu
	}
	i.Valid = !i.User.Policy.IsDisabled
	return i, nil
}

// exempt meldet Regeln, die eine Ausnahme von DefaultAuthorization sind.
func exempt(r string) bool {
	return strings.HasPrefix(r, "FirstTimeSetupOr") || r == "IgnoreParentalControl"
}

// allow prüft die Regeln eines Wegs (die Policies des Originals).
func (s *Server) allow(c *Ctx, rules []string) error {
	if len(rules) == 0 {
		return nil
	}
	nein := func() error {
		if c.Auth.Valid {
			return &Error{Status: http.StatusForbidden, leer: true}
		}
		return &Error{Status: http.StatusUnauthorized, leer: true}
	}
	admin := c.Auth.Valid && c.IsAdmin()
	var u *store.User
	if c.Auth.Valid {
		u = c.Auth.User
	}
	for _, r := range rules {
		// Die OpenAPI-Beschreibung nennt DefaultAuthorization auch neben Regeln, die Ausnahmen davon machen (SecurityRequirementsOperationFilter).
		// Geprüft wird im Original dort nur die eigentliche Regel; sie enthält die Grundregeln selbst.
		if r == "DefaultAuthorization" && slices.ContainsFunc(rules, exempt) {
			continue
		}
		switch r {
		case "RequiresElevation":
			if !admin {
				return nein()
			}
			continue
		case "LocalAccessOrRequiresElevation":
			if !admin && !s.Net.IsLocal(c.Client.IP) {
				return nein()
			}
			continue
		}
		einrichtung := strings.HasPrefix(r, "FirstTimeSetupOr") && !s.Config.Server().IsStartupWizardCompleted
		if c.Auth.Valid && c.Auth.IsAPIKey {
			continue
		}
		if u == nil {
			if einrichtung {
				continue
			}
			return nein()
		}
		// Gemeinsame Grundregeln (DefaultAuthorizationHandler)
		if !u.Policy.EnableRemoteAccess && !s.Net.IsLocal(c.Client.IP) {
			return nein()
		}
		if admin {
			continue
		}
		if r != "IgnoreParentalControl" && r != "FirstTimeSetupOrIgnoreParentalControl" && !u.Allowed(time.Now()) {
			return nein()
		}
		ok := false
		switch r {
		case "DefaultAuthorization", "IgnoreParentalControl", "FirstTimeSetupOrDefault", "FirstTimeSetupOrIgnoreParentalControl":
			ok = true
		case "FirstTimeSetupOrElevated":
			ok = einrichtung
		case "CollectionManagement":
			ok = u.Policy.EnableCollectionManagement
		case "Download":
			ok = u.Policy.EnableContentDownloading
		case "LiveTvAccess":
			ok = u.Policy.EnableLiveTvAccess
		case "LiveTvManagement":
			ok = u.Policy.EnableLiveTvManagement
		case "SubtitleManagement":
			ok = u.Policy.EnableSubtitleManagement
		case "LyricManagement":
			ok = u.Policy.EnableLyricManagement
		case "SyncPlayHasAccess", "SyncPlayCreateGroup", "SyncPlayJoinGroup", "SyncPlayIsInGroup":
			ok = s.SyncPlay != nil && s.SyncPlay.Allowed(r, u.ID, u.Policy.SyncPlayAccess)
		}
		if !ok {
			return nein()
		}
	}
	return nil
}
