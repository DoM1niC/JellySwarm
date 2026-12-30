package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"golang.org/x/oauth2"
)

const (
	loginLifetime = 10 * time.Minute // so lange darf die Anmeldung beim Anbieter dauern
	grantLifetime = 2 * time.Minute  // danach holt die Antwortseite die Sitzung sofort ab
	loginMax      = 2000
	loginPerUser  = 50
	idpParallel   = 16
	avatarTimeout = 3 * time.Second
	cookieName    = "sso-browser"
)

var (
	errIDP     = errors.New("Der Anmeldedienst antwortet nicht wie erwartet")
	errExpired = errors.New("Die Anmeldung ist abgelaufen oder wurde in einem anderen Browser begonnen")
)

// SSOOptions fasst zusammen, was SSO von außen braucht.
type SSOOptions struct {
	Auth          *Service // Nutzer und Zugangsprüfung
	CreateSession SessionFunc
	Caller        CallerFunc
	// ClientIP und Origin müssen Proxy-Kopfzeilen nur von vertrauten Proxys übernehmen. Ohne Angabe zählt die Verbindung selbst.
	ClientIP   func(r *http.Request) string
	Origin     func(r *http.Request) (scheme, host string)
	BasePath   string // BaseUrl des Servers, etwa „/jellyfin“
	WebVersion string // Version der Web-UI, steht in der Geräteliste
	Log        *slog.Logger
}

// SSO meldet Nutzer über OpenID-Anbieter an, mit den Adressen des Plugins unter /sso/.
type SSO struct {
	SSOOptions
	file   *configFile[SSOConfig]
	client *http.Client
	now    func() time.Time

	logins tickets[login]
	grants tickets[granted]
	busy   chan struct{} // laufende Anfragen an Anbieter

	mu       sync.Mutex
	idps     map[string]*idp
	avatars  map[dto.ID][32]byte // zuletzt gesetztes Bild, damit nicht jede Anmeldung es neu schreibt
	accounts sync.Mutex
}

// granted ist eine geprüfte Anmeldung, die die Antwortseite einmal gegen eine Sitzung oder Verknüpfung eintauscht.
type granted struct {
	login
	grant
	host string // Rechner des Anbieters
}

// NewSSO liest SSO-Auth.xml. Fehlt die Datei oder ist sie nicht lesbar, gibt es keine Anbieter.
func NewSSO(path string, o SSOOptions) *SSO {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.ClientIP == nil {
		o.ClientIP = func(r *http.Request) string {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				return r.RemoteAddr
			}
			return host
		}
	}
	if o.Origin == nil {
		o.Origin = func(r *http.Request) (string, string) {
			if r.TLS != nil {
				return "https", r.Host
			}
			return "http", r.Host
		}
	}
	if o.WebVersion == "" {
		o.WebVersion = "12.4.0"
	}
	o.BasePath = strings.TrimRight(o.BasePath, "/")
	s := &SSO{
		SSOOptions: o, file: openConfig(path, defaultSSOConfig), client: idpClient(idpTransport()), now: time.Now,
		logins: tickets[login]{life: loginLifetime, max: loginMax, maxPerUser: loginPerUser},
		grants: tickets[granted]{life: grantLifetime, max: loginMax, maxPerUser: loginPerUser},
		busy:   make(chan struct{}, idpParallel), idps: map[string]*idp{}, avatars: map[dto.ID][32]byte{},
	}
	if _, _, err := s.file.get(); err != nil {
		o.Log.Error("SSO-Einstellungen nicht lesbar, SSO bleibt aus", "err", err)
	}
	return s
}

// Config liefert die Einstellungen (nur lesen). Sie enthalten die Geheimnisse der Anbieter.
func (s *SSO) Config() *SSOConfig { c, _, _ := s.file.get(); return c }

// SetConfigJSON speichert, was die Einstellungsseite schickt.
func (s *SSO) SetConfigJSON(data []byte) error { return s.file.setJSON(data) }

// Reload liest die Datei neu ein.
func (s *SSO) Reload() error { return s.file.reload() }

// Names liefert die eingeschalteten OpenID-Anbieter.
func (s *SSO) Names() []string {
	names := []string{}
	for name, c := range s.Config().OidConfigs {
		if c.Enabled {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (s *SSO) provider(name string) (*OidConfig, error) {
	c, ok := s.Config().OidConfigs[name]
	if !ok || !c.Enabled {
		return nil, fmt.Errorf("%w: SSO-Anbieter", ErrNotFound)
	}
	return &c, nil
}

// Handler beantwortet alles unter /sso/. Wie beim Original ist die Schreibung der Adresse egal.
func (s *SSO) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		path := r.URL.EscapedPath()
		if n := len(s.BasePath); n > 0 && len(path) > n && strings.EqualFold(path[:n], s.BasePath) {
			path = path[n:]
		}
		seg := strings.Split(strings.Trim(path, "/"), "/")
		for i := range seg {
			x, err := url.PathUnescape(seg[i])
			if err != nil {
				writeJSON(w, http.StatusBadRequest, message{ErrBadRequest.Error()})
				return
			}
			seg[i] = x
		}
		if len(seg) < 3 || !strings.EqualFold(seg[0], "sso") {
			writeJSON(w, http.StatusNotFound, message{ErrNotFound.Error()})
			return
		}
		s.route(w, r, seg[1:])
	})
}

func (s *SSO) route(w http.ResponseWriter, r *http.Request, seg []string) {
	mode, action := strings.ToLower(seg[0]), strings.ToLower(seg[1])
	key := r.Method + " " + mode + "/" + action + " " + strconv.Itoa(len(seg)-2)
	if mode == "unregister" {
		key = r.Method + " " + mode
	}
	var err error
	switch key {
	case "GET oid/getnames 0":
		writeJSON(w, http.StatusOK, s.Names())
	case "GET saml/getnames 0":
		writeJSON(w, http.StatusOK, []string{})
	case "GET oid/start 1", "GET oid/p 1":
		s.start(w, r, seg[2], action == "start")
	case "GET oid/redirect 1", "GET oid/r 1":
		s.redirect(w, r, seg[2])
	case "POST oid/auth 1":
		err = s.auth(w, r, seg[2])
	case "GET oid/get 0", "GET oid/states 0", "POST oid/add 1", "GET oid/del 1", "POST unregister":
		err = s.admin(w, r, seg, action)
	case "POST oid/link 2":
		err = s.link(w, r, seg[2], seg[3])
	case "DELETE oid/link 3", "DELETE saml/link 3":
		err = s.unlink(w, r, mode, seg[2], seg[3], seg[4])
	case "GET oid/links 1", "GET saml/links 1":
		err = s.links(w, r, mode, seg[2])
	default:
		err = ErrNotFound
	}
	if err != nil {
		code, text := Status(err)
		if errors.Is(err, errExpired) {
			code, text = http.StatusBadRequest, errExpired.Error()
		}
		if errors.Is(err, errUnauthorized) {
			code, text = http.StatusUnauthorized, errUnauthorized.Error()
		}
		s.Log.Warn("SSO-Anfrage abgelehnt", "aktion", mode+"/"+action, "von", s.ClientIP(r), "grund", err)
		writeJSON(w, code, message{text})
	}
}

var errUnauthorized = errors.New("Nicht angemeldet")

// ── Anmeldung im Browser ──

// browserCookie bindet Anmeldung und Abholung an denselben Browser. Allein am „state“ könnte ein Angreifer eine Anmeldung beginnen, sie
// jemand anderen abschließen lassen und dann dessen Sitzung abholen.
func (s *SSO) browserCookie(scheme string) string {
	if scheme == "https" {
		return "__Host-" + cookieName
	}
	return cookieName
}

func (s *SSO) browser(r *http.Request, scheme string) (id string, hash [32]byte, ok bool) {
	c, err := r.Cookie(s.browserCookie(scheme))
	if err != nil || len(c.Value) != 43 {
		return "", hash, false
	}
	return c.Value, sha256.Sum256([]byte(c.Value)), true
}

func (s *SSO) sameBrowser(r *http.Request, c *OidConfig, want [32]byte) bool {
	scheme, _ := s.Origin(r)
	_, have, ok := s.browser(r, c.scheme(scheme))
	return ok && subtle.ConstantTimeCompare(have[:], want[:]) == 1
}

// sameCaller prüft, ob die Sitzung abholt, wer die Anmeldung begonnen hat. Die Android-App hat das Cookie des Browsers nicht; sie weist sich
// wie bei PKCE mit dem Geheimnis aus, dessen Hash beim Start mitkam. Fängt eine andere App den Rückruf ab, nützt ihr der Code nichts.
func (s *SSO) sameCaller(r *http.Request, c *OidConfig, l login, verifier string) bool {
	if l.target != targetNative {
		return s.sameBrowser(r, c, l.browser)
	}
	hash := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(hash[:])), []byte(l.challenge)) == 1
}

func (s *SSO) idpSlot(ctx context.Context) (release func(), err error) {
	select {
	case s.busy <- struct{}{}:
		return func() { <-s.busy }, nil
	case <-time.After(idpTimeout):
		return nil, ErrServerBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *SSO) start(w http.ResponseWriter, r *http.Request, name string, newPath bool) {
	target := targetOf(r.URL.Query())
	challenge := r.URL.Query().Get("native")
	c, err := s.provider(name)
	if err != nil {
		s.fail(w, r, "", target, challenge, err)
		return
	}
	if target == targetNative && len(challenge) != 43 {
		s.fail(w, r, "", target, "", fmt.Errorf("%w: Prüfwert der App fehlt", ErrBadRequest))
		return
	}
	l := login{provider: name, nonce: randomToken(), verifier: oauth2.GenerateVerifier(), newPath: newPath, target: target, challenge: challenge}
	if l.linking, _ = strconv.ParseBool(r.URL.Query().Get("isLinking")); l.linking {
		l.newPath, l.target, l.challenge = c.NewPath, targetWeb, "" // so ist die Adresse beim Anbieter eingetragen
	}
	scheme, host := s.Origin(r)
	short := "r"
	if l.newPath {
		short = "redirect"
	}
	l.redirectURI = c.base(scheme, host, s.BasePath) + "/sso/OID/" + short + "/" + name

	release, err := s.idpSlot(r.Context())
	if err != nil {
		s.fail(w, r, name, l.target, l.challenge, err)
		return
	}
	defer release()
	p, err := s.discover(r.Context(), c)
	if err != nil {
		s.fail(w, r, name, l.target, l.challenge, err)
		return
	}
	id, hash, ok := s.browser(r, c.scheme(scheme))
	if !ok {
		id = randomToken()
		hash = sha256.Sum256([]byte(id))
	}
	l.browser = hash
	state := randomToken()
	to, err := s.authURL(r.Context(), c, p, l, state)
	if err != nil {
		s.fail(w, r, name, l.target, l.challenge, err)
		return
	}
	s.logins.put(state, ownerOf(s.ClientIP(r)), l, s.now())
	http.SetCookie(w, &http.Cookie{
		Name: s.browserCookie(c.scheme(scheme)), Value: id, Path: "/", MaxAge: int((loginLifetime + grantLifetime).Seconds()),
		Secure: c.scheme(scheme) == "https", HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusFound)
}

func (s *SSO) redirect(w http.ResponseWriter, r *http.Request, name string) {
	g, err := s.finish(r, name)
	if err != nil {
		var l login
		if g != nil {
			l = g.login
		}
		s.fail(w, r, name, l.target, l.challenge, err)
		return
	}
	code := randomToken()
	s.grants.put(code, ownerOf(s.ClientIP(r)), *g, s.now())
	s.page(w, r, http.StatusOK, pageData{Code: code, Provider: name, Linking: g.linking, Target: g.target, Username: g.username})
}

// finish prüft die Rückkehr vom Anbieter. Auch bei einem Fehler steht im Ergebnis, soweit bekannt, welche Anmeldung es war.
func (s *SSO) finish(r *http.Request, name string) (*granted, error) {
	c, err := s.provider(name)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	l, ok := s.logins.take(q.Get("state"), s.now())
	if !ok || l.provider != name || !s.sameBrowser(r, c, l.browser) {
		return nil, errExpired
	}
	known := &granted{login: l}
	release, err := s.idpSlot(r.Context())
	if err != nil {
		return known, err
	}
	defer release()
	p, err := s.discover(r.Context(), c)
	if err != nil {
		return known, err
	}
	if iss := q.Get("iss"); iss != "" && iss != p.Issuer || iss == "" && p.IssInReply {
		return known, fmt.Errorf("%w: Antwort von falschem Aussteller %q", errIDP, clip(iss))
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return known, fmt.Errorf("%w: beim Anbieter abgelehnt", ErrNotAllowed)
		}
		return known, fmt.Errorf("%w: %q", errIDP, clip(e))
	}
	if q.Get("code") == "" {
		return known, fmt.Errorf("%w: kein Code", errIDP)
	}
	claims, err := s.redeem(r.Context(), c, p, l, q.Get("code"))
	if err != nil {
		return known, fmt.Errorf("%w: %w", errIDP, err)
	}
	g, ok := c.evaluate(claims)
	if !ok {
		return known, fmt.Errorf("%w: %q hat keine passende Rolle", ErrNotAllowed, clip(g.username))
	}
	return &granted{l, g, p.host}, nil
}

// authRequest ist, was die Antwortseite schickt (AuthResponse im Plugin).
type authRequest struct{ DeviceID, DeviceName, AppName, AppVersion, Data, Verifier string }

// takeGrant löst den Einmal-Code der Antwortseite ein.
func (s *SSO) takeGrant(w http.ResponseWriter, r *http.Request, name string, linking bool) (in authRequest, g granted, c *OidConfig, err error) {
	if c, err = s.provider(name); err != nil {
		return in, g, c, err
	}
	body, err := readJSON(w, r)
	if err != nil {
		return in, g, c, err
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return in, g, c, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	for _, x := range []string{in.DeviceID, in.DeviceName, in.AppName, in.AppVersion} {
		if x == "" || len(x) > 512 {
			return in, g, c, fmt.Errorf("%w: Angaben zum Gerät fehlen", ErrBadRequest)
		}
	}
	g, ok := s.grants.take(in.Data, s.now())
	if !ok || g.provider != name || g.linking != linking || !s.sameCaller(r, c, g.login, in.Verifier) {
		return in, g, c, errExpired
	}
	return in, g, c, nil
}

func (s *SSO) auth(w http.ResponseWriter, r *http.Request, name string) error {
	in, g, c, err := s.takeGrant(w, r, name, false)
	if err != nil {
		return err
	}
	ctx, users := r.Context(), s.Auth.Users
	u, created, err := s.account(ctx, c, name, g)
	if err != nil {
		return err
	}
	if err := s.Auth.CheckAccess(u, s.ClientIP(r)); err != nil {
		return err
	}
	if !created {
		if err := users.SetAccess(ctx, u.ID, c.access(g.grant)); err != nil {
			return err
		}
	}
	if p := strings.TrimSpace(c.DefaultProvider); p != "" && !strings.EqualFold(p, u.AuthProviderID) {
		if err := users.SetAuthProvider(ctx, u.ID, p); err != nil {
			return err
		}
	}
	takeDisplayName(ctx, users, s.Log, u, g.label)
	s.avatar(ctx, u, g)
	if err := users.LoginSucceeded(ctx, u.ID, true); err != nil {
		return err
	}
	if g.target == targetAdmin { // erst jetzt, denn die Rechte hat gerade der Anbieter vergeben
		if u, err = users.ByID(ctx, u.ID); err != nil {
			return err
		}
		if u == nil || !u.IsAdmin {
			return ErrNoAdmin
		}
	}
	res, err := s.CreateSession(ctx, u.ID, in.AppName, in.DeviceName, in.DeviceID, in.AppVersion)
	if err != nil {
		return err
	}
	s.Log.Info("Per SSO angemeldet", "nutzer", u.Name, "anbieter", name, "von", s.ClientIP(r))
	writeJSON(w, http.StatusOK, res)
	return nil
}

// account sucht das Konto über die Verknüpfung, dann über den Namen, und legt es sonst an.
func (s *SSO) account(ctx context.Context, c *OidConfig, name string, g granted) (u *User, created bool, err error) {
	s.accounts.Lock()
	defer s.accounts.Unlock()
	users := s.Auth.Users
	linked := s.Config().OidConfigs[name].CanonicalLinks[g.username]
	if !linked.IsEmpty() {
		if u, err = users.ByID(ctx, linked); err != nil {
			return nil, false, err
		}
	}
	if u == nil {
		linked = dto.EmptyID
		if u, err = users.ByName(ctx, g.username); err != nil {
			return nil, false, err
		}
		// Ein lokales Administratorkonto bekommt nicht schon, wer beim Anbieter genauso heißt.
		if u != nil && u.IsAdmin && !g.admin && isProvider(providerOf(u), DefaultProviderID) {
			return nil, false, fmt.Errorf("%w: %s ist lokaler Administrator und noch nicht verknüpft", ErrAccountConflict, u.Name)
		}
	}
	if u == nil {
		if !ValidUsername(g.username) {
			return nil, false, fmt.Errorf("%w: %q ist als Benutzername nicht erlaubt", ErrCreationDisabled, clip(g.username))
		}
		if u, err = users.Create(ctx, NewUser{g.username, unusableHash().String(), SSOProviderID, DefaultResetID, c.access(g.grant)}); err != nil {
			return nil, false, err
		}
		created = true
		s.Log.Info("Konto per SSO angelegt", "nutzer", u.Name, "anbieter", name)
	}
	if linked != u.ID || c.NewPath != g.newPath {
		err := s.change(name, func(c *OidConfig) { c.CanonicalLinks[g.username], c.NewPath = u.ID, g.newPath })
		if err != nil {
			s.Log.Error("SSO-Verknüpfung nicht gespeichert", "nutzer", u.Name, "err", err)
		}
	}
	return u, created, nil
}

func (s *SSO) change(name string, fn func(*OidConfig)) error {
	return s.file.update(func(all *SSOConfig) error {
		c, ok := all.OidConfigs[name]
		if !ok {
			return fmt.Errorf("%w: SSO-Anbieter", ErrNotFound)
		}
		if c.CanonicalLinks == nil {
			c.CanonicalLinks = map[string]dto.ID{}
		}
		fn(&c)
		all.OidConfigs[name] = c
		return nil
	})
}

func (s *SSO) avatar(ctx context.Context, u *User, g granted) {
	if g.avatar == "" || strings.Contains(g.avatar, "@{") {
		return
	}
	short, cancel := context.WithTimeout(ctx, avatarTimeout)
	defer cancel()
	img, err := fetchImage(short, g.avatar, func(host string, _ netip.Addr) bool { return strings.EqualFold(host, g.host) })
	if err != nil {
		s.Log.Warn("Profilbild vom SSO-Anbieter nicht geladen", "nutzer", u.Name, "err", err)
		return
	}
	hash := sha256.Sum256(img.Data)
	s.mu.Lock()
	same := u.HasImage && s.avatars[u.ID] == hash
	s.mu.Unlock()
	if same {
		return
	}
	if err := s.Auth.Users.SetImage(ctx, u.ID, img); err != nil {
		s.Log.Warn("Profilbild vom SSO-Anbieter nicht gespeichert", "nutzer", u.Name, "err", err)
		return
	}
	s.mu.Lock()
	s.avatars[u.ID] = hash
	s.mu.Unlock()
}

// ── Verknüpfen ──

// mayEdit: für sich selbst (mit EnableUserPreferenceAccess) oder als Administrator.
func (s *SSO) mayEdit(r *http.Request, user string) (dto.ID, error) {
	id, err := dto.ParseID(user)
	if err != nil || id.IsEmpty() {
		return id, fmt.Errorf("%w: Nutzer-Id", ErrBadRequest)
	}
	c, err := s.Caller(r)
	if err != nil {
		return id, errUnauthorized
	}
	if !c.IsAdmin && (c.UserID != id || !c.CanEditPreferences) {
		return id, ErrNotAllowed
	}
	return id, nil
}

func (s *SSO) link(w http.ResponseWriter, r *http.Request, name, user string) error {
	id, err := s.mayEdit(r, user)
	if err != nil {
		return err
	}
	if u, err := s.Auth.Users.ByID(r.Context(), id); err != nil {
		return err
	} else if u == nil {
		return fmt.Errorf("%w: Nutzer", ErrNotFound)
	}
	_, g, _, err := s.takeGrant(w, r, name, true)
	if err != nil {
		return err
	}
	if err := s.change(name, func(c *OidConfig) { c.CanonicalLinks[g.username] = id }); err != nil {
		return err
	}
	s.Log.Info("SSO verknüpft", "nutzer", id, "anbieter", name, "name", g.username)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *SSO) unlink(w http.ResponseWriter, r *http.Request, mode, name, user, canonical string) error {
	id, err := s.mayEdit(r, user)
	if err != nil {
		return err
	}
	conflict := false
	err = s.file.update(func(all *SSOConfig) error {
		links := all.OidConfigs[name].CanonicalLinks
		if mode == "saml" {
			links = all.SamlConfigs[name].CanonicalLinks
		}
		have, ok := links[canonical]
		if !ok {
			return fmt.Errorf("%w: Verknüpfung", ErrNotFound)
		}
		if conflict = have != id; !conflict {
			delete(links, canonical)
		}
		return nil
	})
	if conflict {
		writeJSON(w, http.StatusConflict, message{"Die Verknüpfung gehört zu einem anderen Nutzer"})
		return nil
	}
	return err
}

func (s *SSO) links(w http.ResponseWriter, r *http.Request, mode, user string) error {
	id, err := s.mayEdit(r, user)
	if err != nil {
		return err
	}
	out := map[string][]string{}
	add := func(name string, links map[string]dto.ID) {
		out[name] = []string{}
		for _, k := range sortedKeys(links) {
			if links[k] == id {
				out[name] = append(out[name], k)
			}
		}
	}
	if mode == "saml" {
		for name, c := range s.Config().SamlConfigs {
			add(name, c.CanonicalLinks)
		}
	} else {
		for name, c := range s.Config().OidConfigs {
			add(name, c.CanonicalLinks)
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// ── Verwaltung ──

type ssoState struct {
	Provider            string
	Created             dto.Time
	Username            string `json:",omitzero"`
	Valid, IsLinking    bool
	Admin, EnableLiveTv bool
}

func (s *SSO) admin(w http.ResponseWriter, r *http.Request, seg []string, action string) error {
	if c, err := s.Caller(r); err != nil {
		return errUnauthorized
	} else if !c.IsAdmin {
		return ErrNotAllowed
	}
	if strings.EqualFold(seg[0], "unregister") {
		return s.unregister(w, r, seg[1])
	}
	switch action {
	case "get":
		writeJSON(w, http.StatusOK, s.Config().OidConfigs)
	case "states":
		// Anders als im Plugin ohne „state“ und Prüfwerte: Damit ließe sich eine laufende Anmeldung übernehmen.
		out := map[string]ssoState{}
		s.logins.each(s.now(), func(at time.Time, l login) {
			out[shortID(l)] = ssoState{Provider: l.provider, Created: dto.At(at), IsLinking: l.linking}
		})
		s.grants.each(s.now(), func(at time.Time, g granted) {
			out[shortID(g.login)] = ssoState{g.provider, dto.At(at), g.username, true, g.linking, g.admin, g.liveTV}
		})
		writeJSON(w, http.StatusOK, out)
	case "add":
		return s.add(w, r, seg[2])
	case "del":
		return s.file.update(func(all *SSOConfig) error { delete(all.OidConfigs, seg[2]); return nil })
	}
	return nil
}

func shortID(l login) string {
	h := sha256.Sum256([]byte(l.nonce))
	return hex.EncodeToString(h[:6])
}

func (s *SSO) add(w http.ResponseWriter, r *http.Request, name string) error {
	body, err := readJSON(w, r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" || len(name) > 128 || strings.ContainsAny(name, "/\\?#%\"'<>\x00\r\n") {
		return fmt.Errorf("%w: Name des Anbieters", ErrBadRequest)
	}
	return s.file.update(func(all *SSOConfig) error {
		var c OidConfig
		if err := dto.Decode(bytes.NewReader(body), &c); err != nil {
			return fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		old := all.OidConfigs[name]
		if c.CanonicalLinks == nil { // sonst verlöre eine Änderung ohne diese Angabe alle Zuordnungen
			c.CanonicalLinks = old.CanonicalLinks
		}
		c.Unknown = old.Unknown
		all.OidConfigs[name] = c
		return nil
	})
}

func (s *SSO) unregister(w http.ResponseWriter, r *http.Request, username string) error {
	body, err := readJSON(w, r)
	if err != nil {
		return err
	}
	var provider string
	if err := json.Unmarshal(body, &provider); err != nil || provider == "" || len(provider) > 255 {
		return fmt.Errorf("%w: Anmeldeart", ErrBadRequest)
	}
	u, err := s.Auth.Users.ByName(r.Context(), username)
	if err != nil {
		return err
	}
	if u == nil {
		return fmt.Errorf("%w: Nutzer", ErrNotFound)
	}
	return s.Auth.Users.SetAuthProvider(r.Context(), u.ID, provider)
}
