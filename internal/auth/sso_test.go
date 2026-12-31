package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"golang.org/x/oauth2"
)

var testKey = sync.OnceValue(func() *rsa.PrivateKey { return must(rsa.GenerateKey(rand.Reader, 2048)) })

// fakeIDP ist ein OpenID-Anbieter: Beschreibung, Schlüssel, Token, Profil und auf Wunsch Pushed Authorization.
type fakeIDP struct {
	*httptest.Server
	mu       sync.Mutex
	par      bool
	claims   map[string]any // zusätzlich im ID-Token
	info     map[string]any // Profil
	meta     map[string]any // ersetzt Angaben der Beschreibung
	change   func(claims map[string]any)
	key      *rsa.PrivateKey
	codes    map[string]url.Values
	pushed   map[string]url.Values
	requests map[string]int
}

func newIDP(t *testing.T) *fakeIDP {
	p := &fakeIDP{codes: map[string]url.Values{}, pushed: map[string]url.Values{}, requests: map[string]int{}, key: testKey(),
		claims: map[string]any{"sub": "max", "preferred_username": "max", "groups": []string{"Warez"}}}
	p.info = p.claims
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)
	return p
}

func (p *fakeIDP) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests[r.URL.Path]++
	_ = r.ParseForm()
	deny := func(code int, e string) { writeJSON(w, code, map[string]string{"error": e}) }
	switch r.URL.Path {
	case "/oidc" + wellKnown:
		m := map[string]any{"issuer": p.URL + "/oidc", "authorization_endpoint": p.URL + "/oidc/authorize?mandant=1", "token_endpoint": p.URL + "/oidc/token",
			"userinfo_endpoint": p.URL + "/oidc/userinfo", "jwks_uri": p.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256", "HS256", "none"}}
		if p.par {
			m["pushed_authorization_request_endpoint"] = p.URL + "/oidc/par"
		}
		for k, v := range p.meta {
			m[k] = v
		}
		writeJSON(w, http.StatusOK, m)
	case "/keys":
		(&oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: testKey().Public(), KeyID: "k", Algorithm: oidc.RS256}}}).ServeHTTP(w, r)
	case "/oidc/par":
		if r.PostForm.Get("client_secret") != "geheim" {
			deny(http.StatusUnauthorized, "invalid_client")
			return
		}
		id := "urn:ietf:params:oauth:request_uri:" + randomToken()
		p.pushed[id] = r.PostForm
		writeJSON(w, http.StatusCreated, map[string]any{"request_uri": id, "expires_in": 60})
	case "/oidc/token":
		q, ok := p.codes[r.PostForm.Get("code")]
		delete(p.codes, r.PostForm.Get("code"))
		if !ok || r.PostForm.Get("client_id") != "jellyfin" || r.PostForm.Get("client_secret") != "geheim" ||
			r.PostForm.Get("redirect_uri") != q.Get("redirect_uri") || oauth2.S256ChallengeFromVerifier(r.PostForm.Get("code_verifier")) != q.Get("code_challenge") {
			deny(http.StatusBadRequest, "invalid_grant")
			return
		}
		c := map[string]any{"iss": p.URL + "/oidc", "aud": "jellyfin", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": q.Get("nonce")}
		for k, v := range p.claims {
			c[k] = v
		}
		if p.change != nil {
			p.change(c)
		}
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 60,
			"id_token": oidctest.SignIDToken(p.key, "k", oidc.RS256, string(must(json.Marshal(c))))})
	case "/oidc/userinfo":
		if r.Header.Get("Authorization") != "Bearer at" {
			deny(http.StatusUnauthorized, "invalid_token")
			return
		}
		writeJSON(w, http.StatusOK, p.info)
	case "/bild.jpg":
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(picture(color.Black))
	default:
		http.NotFound(w, r)
	}
}

// authorize spielt die Anmeldeseite des Anbieters und liefert die Adresse, zu der er zurückschickt.
func (p *fakeIDP) authorize(t *testing.T, location string) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	u := must(url.Parse(location))
	q := u.Query()
	if u.Path != "/oidc/authorize" || q.Get("mandant") != "1" || q.Get("client_id") != "jellyfin" {
		t.Fatalf("Ziel %s", location)
	}
	if id := q.Get("request_uri"); id != "" {
		if len(q) != 3 {
			t.Errorf("Angaben trotz Pushed Authorization in der Adresse: %s", location)
		}
		q = p.pushed[id]
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || len(q.Get("nonce")) < 40 || len(q.Get("state")) < 40 || q.Get("scope") != "openid profile groups" {
		t.Fatalf("Anfrage %v", q)
	}
	code := randomToken()
	p.codes[code] = q
	back := must(url.Parse(q.Get("redirect_uri")))
	back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	return back.String()
}

type ssoEnv struct {
	t     *testing.T
	idp   *fakeIDP
	sso   *SSO
	users *memUsers
	srv   *httptest.Server
	path  string
}

func newSSOEnv(t *testing.T, change func(*OidConfig), list ...User) *ssoEnv {
	e := &ssoEnv{t: t, idp: newIDP(t), users: newUsers(list...), path: filepath.Join(t.TempDir(), "SSO-Auth.xml")}
	c := OidConfig{OidEndpoint: e.idp.URL + "/oidc/", OidClientId: " jellyfin", OidSecret: "geheim", Enabled: true, RoleClaim: "groups", Roles: []string{"Warez"},
		OidScopes: []string{"groups"}}
	if change != nil {
		change(&c)
	}
	check(t, writeFile(e.path, marshalConfig(&SSOConfig{OidConfigs: map[string]OidConfig{"3DNS": c, "Aus": {OidEndpoint: "http://127.0.0.1:1"}}})))
	svc := New(Options{Users: e.users, DataDir: t.TempDir(), Log: quiet})
	e.sso = NewSSO(e.path, SSOOptions{
		Auth: svc, BasePath: "/jellyfin", Log: quiet,
		CreateSession: func(ctx context.Context, id dto.ID, app, device, deviceID, version string) (dto.AuthenticationResult, error) {
			u, _ := e.users.ByID(ctx, id)
			return dto.AuthenticationResult{AccessToken: "token-" + deviceID, ServerId: "server", User: &dto.UserDto{Id: id, Name: u.Name}}, nil
		},
		Caller: func(r *http.Request) (Caller, error) {
			switch h := r.Header.Get("X-Token"); {
			case h == "admin":
				return Caller{IsAdmin: true}, nil
			case h != "":
				return Caller{UserID: dto.MustID(h), CanEditPreferences: true}, nil
			}
			return Caller{}, errors.New("kein Token")
		},
	})
	e.srv = httptest.NewServer(e.sso.Handler())
	t.Cleanup(e.srv.Close)
	return e
}

func (e *ssoEnv) browser() *http.Client {
	return &http.Client{Jar: must(cookiejar.New(nil)), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *ssoEnv) get(c *http.Client, address string) (int, string, http.Header) {
	e.t.Helper()
	if !strings.HasPrefix(address, "http") {
		address = e.srv.URL + address
	}
	res, err := c.Get(address)
	check(e.t, err)
	defer res.Body.Close()
	return res.StatusCode, string(must(io.ReadAll(res.Body))), res.Header
}

func (e *ssoEnv) call(c *http.Client, method, path, token string, body any) (int, string) {
	e.t.Helper()
	r := must(http.NewRequest(method, e.srv.URL+path, strings.NewReader(string(must(json.Marshal(body))))))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Token", token)
	res, err := c.Do(r)
	check(e.t, err)
	defer res.Body.Close()
	return res.StatusCode, string(must(io.ReadAll(res.Body)))
}

var codeInPage = regexp.MustCompile(`data: "([\w-]{43})"`)

// login geht den ganzen Weg bis zum Einmal-Code der Antwortseite.
func (e *ssoEnv) login(c *http.Client, start string) (status int, code, page string) {
	e.t.Helper()
	st, body, h := e.get(c, start)
	if st != http.StatusFound {
		return st, "", body
	}
	status, page, _ = e.get(c, e.idp.authorize(e.t, h.Get("Location")))
	if m := codeInPage.FindStringSubmatch(page); m != nil {
		code = m[1]
	}
	return status, code, page
}

func device(code string) map[string]string {
	return map[string]string{"deviceId": "gerät", "deviceName": "Firefox", "appName": "Jellyfin Web", "appVersion": "12.4.0", "data": code}
}

const startURL = "/jellyfin/sso/OID/start/3DNS"

func TestSSOLogin(t *testing.T) {
	t.Parallel()
	folder := dto.NewID()
	for _, par := range []bool{false, true} {
		e := newSSOEnv(t, func(c *OidConfig) {
			c.EnableAuthorization, c.EnableFolderRoles, c.AdminRoles, c.EnableLiveTvRoles = true, true, []string{"Admins"}, true
			c.LiveTvRoles, c.FolderRoleMapping = []string{"Warez"}, []FolderRoleMap{{Role: " Warez ", Folders: []string{folder.String()}}}
			c.AvatarUrlFormat, c.DefaultProvider = "@{picture}", LDAPProviderID
		})
		e.idp.par = par
		e.idp.claims["picture"] = e.idp.URL + "/bild.jpg"
		b := e.browser()
		if _, body, _ := e.get(b, "/jellyfin/SSO/oid/GetNames"); strings.TrimSpace(body) != `["3DNS"]` {
			t.Error(body)
		}
		status, code, page := e.login(b, startURL)
		if status != http.StatusOK || code == "" {
			t.Fatalf("%d %s", status, page)
		}
		st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code))
		var res dto.AuthenticationResult
		check(t, json.Unmarshal([]byte(body), &res))
		if st != http.StatusOK || res.AccessToken != "token-gerät" || res.User.Name != "max" {
			t.Fatalf("%d %s", st, body)
		}
		u := e.users.get(t, "max")
		a := e.users.access[u.ID]
		if u.AuthProviderID != LDAPProviderID || u.IsAdmin || !u.HasImage || u.Password == "" || *a.AllFolders || !slices.Equal(a.Folders, []dto.ID{folder}) || !*a.LiveTV || *a.LiveTVManagement {
			t.Errorf("%+v %+v", u, a)
		}
		saved := defaultSSOConfig()
		check(t, unmarshalConfig(must(os.ReadFile(e.path)), saved))
		if c := saved.OidConfigs["3DNS"]; c.CanonicalLinks["max"] != u.ID || !c.NewPath || c.OidSecret != "geheim" {
			t.Errorf("%+v", c)
		}
		// Der Code gilt genau einmal.
		if st, _ := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != http.StatusBadRequest {
			t.Error("Code zweimal eingelöst:", st)
		}
		// Zweite Anmeldung: dasselbe Konto über die Verknüpfung, neue Rechte.
		check(t, e.users.Rename(t.Context(), u.ID, "Maximilian"))
		e.idp.claims["groups"] = []string{"Warez", "Admins"}
		_, code, _ = e.login(b, "/jellyfin/sso/OID/p/3DNS")
		if st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != 200 || e.users.count() != 1 || !e.users.get(t, "Maximilian").IsAdmin {
			t.Error(st, body)
		}
		if n := e.idp.requests["/oidc"+wellKnown]; n != 1 {
			t.Errorf("Beschreibung %d-mal geladen", n)
		}
	}
}

// Ein Angreifer beginnt die Anmeldung, das Opfer schließt sie ab: Keiner von beiden bekommt die Sitzung des anderen.
func TestSSOBrowserBinding(t *testing.T) {
	t.Parallel()
	e := newSSOEnv(t, nil)
	attacker, victim := e.browser(), e.browser()
	_, _, h := e.get(attacker, startURL)
	back := e.idp.authorize(t, h.Get("Location"))
	if st, page, _ := e.get(victim, back); st != http.StatusBadRequest || codeInPage.MatchString(page) {
		t.Error("fremde Anmeldung angenommen", st)
	}
	if st, _, _ := e.get(attacker, back); st != http.StatusBadRequest {
		t.Error("state zweimal eingelöst", st)
	}
	_, code, _ := e.login(victim, startURL)
	if st, _ := e.call(attacker, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != http.StatusBadRequest {
		t.Error("Code in fremdem Browser eingelöst", st)
	}
	if e.users.count() != 0 {
		t.Error("Konto angelegt")
	}
	// Zwei Reiter im selben Browser stören sich nicht.
	_, _, one := e.get(victim, startURL)
	_, _, two := e.get(victim, startURL)
	for _, h := range []http.Header{one, two} {
		if st, _, _ := e.get(victim, e.idp.authorize(t, h.Get("Location"))); st != http.StatusOK {
			t.Error("Reiter", st)
		}
	}
}

func TestSSORejects(t *testing.T) {
	t.Parallel()
	other := must(rsa.GenerateKey(rand.Reader, 2048))
	for name, c := range map[string]struct {
		idp    func(*fakeIDP)
		conf   func(*OidConfig)
		status int
	}{
		"Nonce":          {idp: func(p *fakeIDP) { p.change = func(c map[string]any) { c["nonce"] = "x" } }, status: 502},
		"ohne Nonce":     {idp: func(p *fakeIDP) { p.change = func(c map[string]any) { delete(c, "nonce") } }, status: 502},
		"Aussteller":     {idp: func(p *fakeIDP) { p.change = func(c map[string]any) { c["iss"] = "https://andere.test" } }, status: 502},
		"Empfänger":      {idp: func(p *fakeIDP) { p.change = func(c map[string]any) { c["aud"] = "andere" } }, status: 502},
		"abgelaufen":     {idp: func(p *fakeIDP) { p.change = func(c map[string]any) { c["exp"] = 1 } }, status: 502},
		"Schlüssel":      {idp: func(p *fakeIDP) { p.key = other }, status: 502},
		"Profil":         {idp: func(p *fakeIDP) { p.info = map[string]any{"sub": "admin"} }, status: 502},
		"Rolle":          {idp: func(p *fakeIDP) { p.claims["groups"] = []string{"warez"} }, status: 403},
		"Beschreibung":   {idp: func(p *fakeIDP) { p.meta = map[string]any{"issuer": "https://andere.test/oidc"} }, status: 502},
		"Endpunkt":       {idp: func(p *fakeIDP) { p.meta = map[string]any{"token_endpoint": "https://andere.test/token"} }, status: 502},
		"iss verlangt":   {idp: func(p *fakeIDP) { p.meta = map[string]any{"authorization_response_iss_parameter_supported": true} }, status: 502},
		"Geheimnis":      {conf: func(c *OidConfig) { c.OidSecret = "falsch" }, status: 502},
		"PAR":            {idp: func(p *fakeIDP) { p.par = true }, conf: func(c *OidConfig) { c.OidSecret = "falsch" }, status: 502},
		"nicht erreicht": {conf: func(c *OidConfig) { c.OidEndpoint = "http://127.0.0.1:1/oidc" }, status: 502},
		"http":           {conf: func(c *OidConfig) { c.OidEndpoint = "http://sso.example.test/oidc" }, status: 502},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSSOEnv(t, c.conf)
			if c.idp != nil {
				c.idp(e.idp)
			}
			status, code, page := e.login(e.browser(), startURL)
			if status != c.status || code != "" || strings.Contains(page, "<script") {
				t.Errorf("%d, erwartet %d: %s", status, c.status, page)
			}
		})
	}
}

func TestSSOAccounts(t *testing.T) {
	t.Parallel()
	run := func(e *ssoEnv) (int, string) {
		b := e.browser()
		_, code, _ := e.login(b, startURL)
		return e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code))
	}
	e := newSSOEnv(t, nil, User{Name: "Max", AuthProviderID: LDAPProviderID})
	if st, body := run(e); st != 200 || e.users.count() != 1 || e.users.get(t, "max").AuthProviderID != LDAPProviderID {
		t.Error("vorhandenes Konto nicht verknüpft", st, body)
	}
	e = newSSOEnv(t, nil, User{Name: "max", IsAdmin: true})
	if st, _ := run(e); st != http.StatusForbidden || len(e.sso.Config().OidConfigs["3DNS"].CanonicalLinks) != 0 {
		t.Error("lokaler Administrator übernommen", st)
	}
	e = newSSOEnv(t, nil, User{Name: "max", IsAdmin: true, AuthProviderID: LDAPProviderID})
	if st, _ := run(e); st != http.StatusForbidden {
		t.Error("Administrator aus dem Verzeichnis übernommen", st)
	}
	if err := e.sso.change("3DNS", func(c *OidConfig) { c.CanonicalLinks["max"] = e.users.get(t, "max").ID }); err != nil {
		t.Fatal(err)
	}
	if st, body := run(e); st != 200 {
		t.Error("verknüpfter Administrator abgewiesen", st, body)
	}
	e = newSSOEnv(t, func(c *OidConfig) { c.EnableAuthorization, c.AdminRoles = true, []string{"Warez"} }, User{Name: "max", IsAdmin: true, AuthProviderID: LDAPProviderID})
	if st, body := run(e); st != 200 {
		t.Error("Administrator des Anbieters abgewiesen", st, body)
	}
	e = newSSOEnv(t, nil, User{Name: "Max", IsDisabled: true})
	if st, body := run(e); st != http.StatusForbidden || !strings.Contains(body, "deaktiviert") {
		t.Error(st, body)
	}
	e = newSSOEnv(t, nil)
	e.idp.claims["preferred_username"] = "a/../b"
	if st, _ := run(e); st != http.StatusUnauthorized || e.users.count() != 0 {
		t.Error("ungültiger Name", st)
	}
}

func TestSSOLinking(t *testing.T) {
	t.Parallel()
	e := newSSOEnv(t, func(c *OidConfig) { c.NewPath = true }, User{Name: "Lokal", IsAdmin: true}, User{Name: "Andere"})
	id, other := e.users.get(t, "Lokal").ID.String(), e.users.get(t, "Andere").ID.String()
	b := e.browser()
	const start = "/jellyfin/SSO/oid/p/3DNS?isLinking=true"
	_, code, _ := e.login(b, start)
	link := "/jellyfin/sso/OID/Link/3DNS/"
	for _, c := range []struct {
		path, token string
		want        int
	}{{"/jellyfin/sso/OID/Auth/3DNS", "", 400}, {link + id, "", 401}, {link + id, other, 403}, {link + "x", id, 400}} {
		if st, body := e.call(b, http.MethodPost, c.path, c.token, device(code)); st != c.want {
			t.Errorf("%+v: %d %s", c, st, body)
		}
	}
	_, code, page := e.login(b, start)
	if !strings.Contains(page, `"max"`) {
		t.Error("Seite nennt das fremde Konto nicht")
	}
	if st, body := e.call(b, http.MethodPost, link+id, id, device(code)); st != http.StatusNoContent {
		t.Fatal(st, body)
	}
	if st, body := e.call(b, http.MethodGet, "/jellyfin/sso/oid/links/"+id, id, nil); st != 200 || strings.TrimSpace(body) != `{"3DNS":["max"],"Aus":[]}` {
		t.Error(st, body)
	}
	_, code, _ = e.login(b, startURL)
	if st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != 200 || !strings.Contains(body, id) {
		t.Error(st, body)
	}
	for _, c := range []struct {
		path, token string
		want        int
	}{{other + "/max", other, 409}, {id + "/max", other, 403}, {id + "/nix", id, 404}, {id + "/max", id, 200}, {id + "/max", id, 404}} {
		if st, body := e.call(b, http.MethodDelete, link+c.path, c.token, nil); st != c.want {
			t.Errorf("%+v: %d %s", c, st, body)
		}
	}
}

func TestSSOAdmin(t *testing.T) {
	t.Parallel()
	e := newSSOEnv(t, nil, User{Name: "Max"})
	b := e.browser()
	for _, path := range []string{"GET oid/Get", "GET OID/States", "POST OID/Add/x", "GET OID/Del/3DNS", "POST Unregister/Max"} {
		method, p, _ := strings.Cut(path, " ")
		for token, want := range map[string]int{"": 401, dto.NewID().String(): 403} {
			if st, body := e.call(b, method, "/jellyfin/sso/"+p, token, "x"); st != want || strings.Contains(body, "geheim") {
				t.Errorf("%s: %d %s", path, st, body)
			}
		}
	}
	_, _, h := e.get(b, startURL)
	state := must(url.Parse(h.Get("Location"))).Query().Get("state")
	if st, body := e.call(b, http.MethodGet, "/jellyfin/sso/OID/States", "admin", nil); st != 200 || !strings.Contains(body, `"Provider":"3DNS"`) || strings.Contains(body, state) {
		t.Error(st, body)
	}
	add := map[string]any{"OidEndpoint": "https://x.test", "Enabled": true, "PortOverride": "8443", "DefaultUsernameClaim": nil}
	if st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Add/Neu", "admin", add); st != 200 {
		t.Error(st, body)
	}
	if st, _ := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Add/%3Cb%3E", "admin", add); st != 400 {
		t.Error(st)
	}
	if st, _ := e.call(b, http.MethodGet, "/jellyfin/sso/OID/Del/Aus", "admin", nil); st != 200 {
		t.Error(st)
	}
	if got := fmt.Sprint(e.sso.Names(), *e.sso.Config().OidConfigs["Neu"].PortOverride); got != "[3DNS Neu] 8443" {
		t.Error(got)
	}
	if st, _ := e.call(b, http.MethodPost, "/jellyfin/sso/Unregister/Max", "admin", DefaultProviderID); st != 200 || e.users.get(t, "Max").AuthProviderID != DefaultProviderID {
		t.Error(st)
	}
	for _, p := range []string{"/jellyfin/sso/OID/start/Aus", "/jellyfin/sso/OID/start/nix", "/jellyfin/sso/SAML/start/x", "/jellyfin/sso", "/jellyfin/sso/OID/r/3DNS"} {
		if st, _, _ := e.get(b, p); st != 404 && st != 400 {
			t.Errorf("%s: %d", p, st)
		}
	}
}

// Anmeldung von /admin aus: nur für Administratoren, und die Seite führt dorthin zurück.
func TestSSOManage(t *testing.T) {
	t.Parallel()
	e := newSSOEnv(t, func(c *OidConfig) { c.EnableAuthorization, c.AdminRoles = true, []string{"Admins"} })
	const start = "/jellyfin/sso/OID/start/3DNS?manage=true"
	b := e.browser()
	st, code, page := e.login(b, start)
	if st != 200 || !strings.Contains(page, `const target = "admin";`) || !strings.Contains(page, `href="/jellyfin/admin/"`) {
		t.Fatal(st, page)
	}
	if st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != 403 || !strings.Contains(body, ErrNoAdmin.Error()) || strings.Contains(body, "token-") {
		t.Error("ohne Rolle:", st, body)
	}
	if st, code, _ = e.login(b, "/jellyfin/sso/OID/start/3DNS"); st != 200 {
		t.Fatal(st)
	}
	if st, _ := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != 200 {
		t.Error("die Mediathek bleibt für alle offen:", st)
	}
	e.idp.claims["name"] = "Max Mustermann"
	e.idp.claims["groups"] = []string{"Warez", "Admins"} // zählt sofort, auch wenn das Konto bisher keine Rechte hatte
	_, code, _ = e.login(b, start)
	if st, body := e.call(b, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", device(code)); st != 200 || !strings.Contains(body, "token-") {
		t.Error("mit Rolle:", st, body)
	}
	if all, _ := e.users.All(t.Context()); !slices.ContainsFunc(all, func(u *User) bool { return u.DisplayName == "Max Mustermann" }) {
		t.Error("Anzeigename fehlt")
	}
	if st, _, page = e.login(b, "/jellyfin/sso/OID/start/3DNS?app=true"); st != 200 || !strings.Contains(page, `const target = "app";`) || !strings.Contains(page, `href="/jellyfin/app/#/login?sso=0"`) {
		t.Error(st, page)
	}
	e.idp.claims["groups"] = []string{"Andere"}
	if st, _, page = e.login(b, start); st != 403 || !strings.Contains(page, `href="/jellyfin/sso/OID/start/3DNS?manage=true"`) || !strings.Contains(page, `href="/jellyfin/admin/"`) {
		t.Error(st, page)
	}
}

// Die Android-App holt die Sitzung ohne Cookie, aber nur mit dem Geheimnis zu ihrem Prüfwert.
func TestSSONative(t *testing.T) {
	t.Parallel()
	e := newSSOEnv(t, nil)
	verifier := strings.Repeat("geheim", 8)
	hash := sha256.Sum256([]byte(verifier))
	start := startURL + "?native=" + base64.RawURLEncoding.EncodeToString(hash[:])
	link := regexp.MustCompile(`href="jellyswarm://sso\?provider=3DNS&amp;code=([\w-]{43})"`)
	code := func() string {
		t.Helper()
		st, _, page := e.login(e.browser(), start)
		m := link.FindStringSubmatch(page)
		if st != 200 || m == nil || strings.Contains(page, "localStorage") || strings.Contains(page, "location") || !strings.Contains(page, "In der App als max anmelden?") {
			t.Fatal(st, page)
		}
		return m[1]
	}
	app := &http.Client{}
	for v, want := range map[string]int{verifier: 200, "": 400, "falsch": 400} {
		in := device(code())
		in["verifier"] = v
		if st, body := e.call(app, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", in); st != want || strings.Contains(body, "token-") != (want == 200) {
			t.Errorf("%q: %d %s", v, st, body)
		}
	}
	// Ein Geheimnis ersetzt bei den übrigen Anmeldungen das Cookie nicht.
	_, web, _ := e.login(e.browser(), startURL)
	in := device(web)
	in["verifier"] = verifier
	if st, _ := e.call(app, http.MethodPost, "/jellyfin/sso/OID/Auth/3DNS", "", in); st != 400 {
		t.Error("Code der Weboberfläche ohne Cookie eingelöst:", st)
	}
	for _, start := range []string{startURL, startURL + "x"} {
		if st, _, page := e.login(e.browser(), start+"?native=kurz"); st != 400 || !strings.Contains(page, `href="jellyswarm://sso"`) {
			t.Error(st, page)
		}
	}
	e.idp.claims["groups"] = []string{"Andere"}
	if st, _, page := e.login(e.browser(), start); st != 403 || !strings.Contains(page, `href="/jellyfin/sso/OID/start/3DNS?native=`) || !strings.Contains(page, `href="jellyswarm://sso"`) {
		t.Error(st, page)
	}
}

// Nichts aus Anfrage oder Anbieter darf als Markup oder Skript auf die Seite.
func TestSSOPage(t *testing.T) {
	t.Parallel()
	s := NewSSO(filepath.Join(t.TempDir(), "fehlt.xml"), SSOOptions{Log: quiet, BasePath: "/jf/"})
	evil := `</script><img src=x onerror=alert(1)>"'` + "`${1}\u2028"
	w := httptest.NewRecorder()
	s.page(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, pageData{Code: evil, Provider: evil, Username: evil, Linking: true})
	body, csp := w.Body.String(), w.Header().Get("Content-Security-Policy")
	if strings.Contains(body, "<img") || strings.Count(body, "</script>") != 1 {
		t.Error(body)
	}
	nonce := regexp.MustCompile(`script nonce="([\w-]{43})"`).FindStringSubmatch(body)
	if nonce == nil || !strings.Contains(csp, "script-src 'nonce-"+nonce[1]+"'") || strings.Contains(csp, "unsafe") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Error(csp)
	}
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://boese.test/", nil)
	r.Header.Set("Accept-Language", "en-US,en;q=0.9")
	s.fail(w, r, evil, targetWeb, "", fmt.Errorf("%w: %s", errIDP, evil))
	body = w.Body.String()
	if strings.Contains(body, "<img") || strings.Contains(body, "boese") || !strings.Contains(body, "did not respond") || !strings.Contains(body, `href="/jf/web/#/login?sso=0"`) {
		t.Error(body)
	}
}

func TestSSOBase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		conf               OidConfig
		scheme, host, want string
	}{
		{OidConfig{}, "https", "tv.test", "https://tv.test/jf"},
		{OidConfig{}, "http", "tv.test:8096", "http://tv.test:8096/jf"},
		{OidConfig{}, "http", "[::1]:8096", "http://[::1]:8096/jf"},
		{OidConfig{SchemeOverride: "https"}, "http", "tv.test", "https://tv.test/jf"},
		{OidConfig{SchemeOverride: "javascript"}, "http", "tv.test", "http://tv.test/jf"},
		{OidConfig{SchemeOverride: "https", PortOverride: dto.P(8443)}, "http", "tv.test:80", "https://tv.test:8443/jf"},
		{OidConfig{PortOverride: dto.P(443)}, "https", "tv.test:8920", "https://tv.test/jf"},
	} {
		if got := c.conf.base(c.scheme, c.host, "/jf"); got != c.want {
			t.Errorf("%s, erwartet %s", got, c.want)
		}
	}
}

func TestSSOEvaluate(t *testing.T) {
	t.Parallel()
	claims := func(s string) []claim {
		var m map[string]json.RawMessage
		check(t, json.Unmarshal([]byte(s), &m))
		return flattenClaims(m)
	}
	for _, c := range []struct {
		conf      OidConfig
		claims    string
		name      string
		ok, admin bool
	}{
		{OidConfig{}, `{"sub":"1","preferred_username":"max"}`, "max", true, false},
		{OidConfig{}, `{"sub":"1"}`, "1", true, false},
		{OidConfig{}, `{}`, "", false, false},
		{OidConfig{DefaultUsernameClaim: dto.P("")}, `{"sub":"1","preferred_username":"max"}`, "1", true, false},
		{OidConfig{DefaultUsernameClaim: dto.P(" email ")}, `{"sub":"1","email":"a@b"}`, "a@b", true, false},
		{OidConfig{DefaultUsernameClaim: dto.P("email")}, `{"sub":"1","email":"a@b","email_verified":false}`, "a@b", false, false},
		{OidConfig{Roles: []string{"a"}}, `{"sub":"1","groups":["a"]}`, "1", false, false},
		{OidConfig{RoleClaim: "groups", Roles: []string{"a"}, AdminRoles: []string{"b"}}, `{"sub":"1","groups":["a","b"]}`, "1", true, true},
		{OidConfig{RoleClaim: "groups", Roles: []string{"a"}, AdminRoles: []string{"b"}}, `{"sub":"1","groups":"a"}`, "1", true, false},
		{OidConfig{RoleClaim: "groups", Roles: []string{"a"}, AdminRoles: []string{"b"}}, `{"sub":"1","groups":["b"]}`, "1", false, true},
		{OidConfig{RoleClaim: `re\.alm.roles.x`, Roles: []string{"a"}}, `{"sub":"1","re.alm":{"roles":{"x":["a"]}}}`, "1", true, false},
		{OidConfig{RoleClaim: `realm.roles`, Roles: []string{"a"}}, `{"sub":"1","realm":{"roles":"a"}}`, "1", false, false},
		{OidConfig{RoleClaim: `realm.x.roles`, Roles: []string{"a"}}, `{"sub":"1","realm":["a",null,7]}`, "1", false, false},
	} {
		g, ok := c.conf.evaluate(claims(c.claims))
		if g.username != c.name || ok != c.ok || g.admin != c.admin {
			t.Errorf("%s: %+v %v", c.claims, g, ok)
		}
	}
	conf := OidConfig{EnableLiveTv: true, EnabledFolders: []string{"x"}, AvatarUrlFormat: "https://x/@{sub}.png?@{fehlt}"}
	if g, _ := conf.evaluate(claims(`{"sub":"1"}`)); !g.liveTV || g.avatar != "https://x/1.png?@{fehlt}" || len(g.folders) != 1 {
		t.Errorf("%+v", g)
	}
	if a := conf.access(grant{}); a.Admin != nil || a.AllFolders != nil || a.Folders != nil || a.LiveTV == nil {
		t.Errorf("ohne EnableAuthorization: %+v", a)
	}
}

func TestTickets(t *testing.T) {
	t.Parallel()
	x := tickets[int]{life: time.Minute, max: 3, maxPerUser: 2}
	now := time.Now()
	for i, owner := range []string{"a", "a", "a", "b", "c"} {
		x.put(fmt.Sprint(i), owner, i, now.Add(time.Duration(i)*time.Second))
	}
	got := []string{}
	for i := range 5 {
		if _, ok := x.take(fmt.Sprint(i), now.Add(10*time.Second)); ok {
			got = append(got, fmt.Sprint(i))
		}
	}
	if fmt.Sprint(got) != "[2 3 4]" || len(x.m) != 0 {
		t.Error(got)
	}
	x.put("alt", "a", 1, now)
	if _, ok := x.take("alt", now.Add(time.Minute)); ok {
		t.Error("abgelaufenes Ticket eingelöst")
	}
	if ownerOf("2001:db8:1:2:3::1") != ownerOf("2001:db8:1:2:4::1") || ownerOf("::ffff:1.2.3.4") != "1.2.3.4" || ownerOf("quatsch") != "quatsch" {
		t.Error("Zuordnung der Adressen")
	}
}
