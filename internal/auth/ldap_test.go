package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"github.com/go-ldap/ldap/v3"
)

// setup verbindet Nutzer, Verzeichnis und Dienst mit den Einstellungen, wie sie für 3DNS eingetragen sind.
func setup(t *testing.T, s *fakeLDAP, users *memUsers, change func(*LDAPConfig)) (*Service, *LDAP) {
	t.Helper()
	c := defaultLDAPConfig()
	c.LdapServer, c.LdapPort, c.UseSsl = "127.0.0.1", 1, false
	if s != nil {
		c.LdapPort = s.port()
	}
	c.LdapBindUser, c.LdapBindPassword, c.LdapBaseDn = serviceDN, servicePW, usersDN
	c.LdapSearchFilter, c.LdapAdminFilter = "(&(memberOf="+warezDN+")(o=true))", "_disabled_"
	if change != nil {
		change(c)
	}
	path := filepath.Join(t.TempDir(), "LDAP-Auth.xml")
	check(t, writeFile(path, marshalConfig(c)))
	l := NewLDAP(path, users, quiet)
	t.Cleanup(l.Close)
	return New(Options{Users: users, LDAP: l, DataDir: t.TempDir(), Log: quiet}), l
}

const lan = "192.168.1.2"

var member = []string{warezDN}

func TestLDAPLogin(t *testing.T) {
	t.Parallel()
	folder := dto.NewID()
	users := newUsers()
	s := newLDAPServer(t, nil, false, user("Max", member), user("Eva", nil), user("Aus", member, "o", "false"))
	svc, l := setup(t, s, users, func(c *LDAPConfig) { c.EnabledFolders = []string{folder.String(), "unlesbar"} })
	ctx := t.Context()

	u := must(svc.Authenticate(ctx, "max@3dns.test", "pw-Max", lan)) // über ein Suchattribut
	if u.Name != "Max" || u.AuthProviderID != LDAPProviderID || u.PasswordResetProviderID != LDAPProviderID || u.IsAdmin {
		t.Errorf("%+v", u)
	}
	if h := must(ParsePasswordHash(u.Password)); h.ID != hashMethod {
		t.Error("neues Konto ohne Passwort-Hash")
	}
	if a := users.access[u.ID]; a.AllFolders == nil || *a.AllFolders || !slices.Equal(a.Folders, []dto.ID{folder}) {
		t.Errorf("Rechte %+v", a)
	}
	if got := l.Config().LdapUsers; len(got) != 1 || got[0].LdapUid != "max" || got[0].LinkedJellyfinUserId != u.ID {
		t.Errorf("Verknüpfung %+v", got)
	}

	// Anderer Name im Verzeichnis, gleiche Uid: dasselbe Konto, umbenannt.
	s.set(func(s *fakeLDAP) { s.entries[0].attrs["cn"] = []string{"Maximilian"} })
	again := must(svc.Authenticate(ctx, "max", "pw-Max", lan))
	if again.ID != u.ID || again.Name != "Maximilian" || users.count() != 1 {
		t.Errorf("%+v", again)
	}

	for name, pw := range map[string]string{
		"Maximilian": "falsch", "Eva": "pw-Eva", "Aus": "pw-Aus", "niemand": "x", "*": "pw-Max", "max)(uid=*": "pw-Max", "max\x00": "pw-Max",
		"max": "", strings.Repeat("x", 300): "x",
	} {
		_, err := svc.Authenticate(ctx, name, pw, lan)
		wantErr(t, err, ErrInvalidCredentials)
	}
	if u := users.get(t, "Maximilian"); u.InvalidLogins != 1 {
		t.Errorf("%d Fehlversuche", u.InvalidLogins)
	}
	if s.emptyBind != 0 {
		t.Error("leeres Passwort gesendet")
	}
	if code, _ := Status(ErrInvalidCredentials); code != http.StatusUnauthorized {
		t.Error(code)
	}
}

func TestLDAPNoCreateAndConflict(t *testing.T) {
	t.Parallel()
	users := newUsers(User{Name: "Max", AuthProviderID: DefaultProviderID, Password: quickHash("lokal")})
	second := user("Doppel", member)
	second.dn, second.attrs["cn"] = "cn=zwei,ou=x,"+usersDN, []string{"Lisa"}
	s := newLDAPServer(t, nil, false, user("Max", member), user("Eva", member), user("Lisa", member), second)
	svc, l := setup(t, s, users, func(c *LDAPConfig) { c.CreateUsersFromLdap = false })
	_, err := svc.Authenticate(t.Context(), "eva", "pw-Eva", lan)
	wantErr(t, err, ErrCreationDisabled)
	_, err = svc.Authenticate(t.Context(), "max@3dns.test", "pw-Max", lan)
	wantErr(t, err, ErrAccountConflict)
	if must(svc.Authenticate(t.Context(), "max", "lokal", lan)).AuthProviderID != DefaultProviderID {
		t.Error("lokales Konto umgestellt")
	}
	check(t, l.file.update(func(c *LDAPConfig) error { c.CreateUsersFromLdap = true; return nil }))
	lisa := must(svc.Authenticate(t.Context(), "lisa", "pw-Lisa", lan))
	_, err = svc.Authenticate(t.Context(), "doppel", "pw-Doppel", lan)
	wantErr(t, err, ErrAccountConflict)
	// Wechselt die Uid und gibt es die alte nicht mehr, bleibt es dasselbe Konto.
	s.set(func(s *fakeLDAP) { s.entries[2].attrs["uid"] = []string{"lisa2"} })
	if must(svc.Authenticate(t.Context(), "lisa2", "pw-Lisa", lan)).ID != lisa.ID || len(l.Config().LdapUsers) != 1 {
		t.Error("neue Uid nicht übernommen")
	}
}

func TestLDAPBusyAndDown(t *testing.T) {
	t.Parallel()
	users := newUsers(User{Name: "root", Password: quickHash("lokal")}, User{Name: "Max", AuthProviderID: LDAPProviderID, MaxInvalidLogins: dto.P(1)})
	s := newLDAPServer(t, nil, false, user("Max", member))
	svc, _ := setup(t, s, users, nil)
	ctx := t.Context()
	s.set(func(s *fakeLDAP) { s.busy = true })
	_, err := svc.Authenticate(ctx, "max", "pw-Max", lan)
	wantErr(t, err, ErrDirectoryBusy)
	if code, text := Status(err); code != http.StatusTooManyRequests || !strings.Contains(text, "bitte kurz warten") {
		t.Error(code, text)
	}
	s.set(func(s *fakeLDAP) { s.busy = false })
	s.dropAll() // ruhende Verbindung getrennt: unbemerkt neu aufbauen
	_ = must(svc.Authenticate(ctx, "max", "pw-Max", lan))

	s.ln.Close()
	s.dropAll()
	for range 2 {
		_, err = svc.Authenticate(ctx, "max", "pw-Max", lan)
		wantErr(t, err, ErrDirectoryUnavailable)
	}
	if u := users.get(t, "Max"); u.InvalidLogins != 0 || u.IsDisabled {
		t.Errorf("Ausfall als Fehlversuch gezählt: %+v", u)
	}
	_ = must(svc.Authenticate(ctx, "root", "lokal", lan))
	_, err = svc.Authenticate(ctx, "root", "falsch", lan)
	wantErr(t, err, ErrInvalidCredentials)
}

func TestLDAPCancelAndTimeout(t *testing.T) {
	t.Parallel()
	s := newLDAPServer(t, nil, false, user("Max", member))
	svc, _ := setup(t, s, newUsers(), nil)
	s.set(func(s *fakeLDAP) { s.bindDelay = time.Second })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := svc.Authenticate(ctx, "max", "pw-Max", lan)
	wantErr(t, err, context.DeadlineExceeded)
	if time.Since(start) > 900*time.Millisecond {
		t.Error("Abbruch kommt nicht an")
	}
}

func TestLDAPConnectionLimit(t *testing.T) {
	t.Parallel()
	var entries []ldapEntry
	for i := range 40 {
		entries = append(entries, user(fmt.Sprintf("Nutzer%d", i), member))
	}
	s := newLDAPServer(t, nil, false, entries...)
	s.set(func(s *fakeLDAP) { s.bindDelay = 5 * time.Millisecond })
	users := newUsers()
	svc, l := setup(t, s, users, nil)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if _, err := svc.Authenticate(t.Context(), fmt.Sprintf("nutzer%d", i), fmt.Sprintf("pw-Nutzer%d", i), lan); err != nil {
				t.Error(i, err)
			}
		})
	}
	wg.Wait()
	s.set(func(s *fakeLDAP) {
		n := 0
		for _, dn := range s.binds {
			if dn == serviceDN {
				n++
			}
		}
		// Der Server bemerkt das Trennen etwas später, daher der Spielraum.
		if n > ldapServiceConns || s.peak > 2*(ldapServiceConns+ldapUserBinds) {
			t.Errorf("%d Anmeldungen des Dienstkontos, höchstens %d Verbindungen", n, s.peak)
		}
	})
	if users.count() != 40 || len(l.Config().LdapUsers) != 40 {
		t.Error(users.count(), len(l.Config().LdapUsers))
	}
}

func TestLDAPAdmin(t *testing.T) {
	t.Parallel()
	posix := ldapEntry{dn: "cn=chefs,ou=Gruppen," + usersDN, attrs: map[string][]string{"memberuid": {"Max"}, "o": {"true"}}}
	s := newLDAPServer(t, nil, false, user("Max", []string{warezDN, adminsDN}), user("Eva", member), posix)
	users := newUsers()
	svc, l := setup(t, s, users, func(c *LDAPConfig) { c.LdapAdminFilter = "(memberOf=" + adminsDN + ")" })
	login := func(name string) bool {
		t.Helper()
		return must(svc.Authenticate(t.Context(), name, "pw-"+name, lan)).IsAdmin
	}
	if !login("Max") || login("Eva") {
		t.Error("Admin-Filter falsch ausgewertet")
	}
	set := func(fn func(*LDAPConfig)) { check(t, l.file.update(func(c *LDAPConfig) error { fn(c); return nil })) }
	set(func(c *LDAPConfig) { c.LdapAdminFilter = "_disabled_" })
	if !login("Max") {
		t.Error("ohne Filter bleibt das Recht")
	}
	set(func(c *LDAPConfig) { c.LdapAdminFilter = "(kaputt" })
	_, err := svc.Authenticate(t.Context(), "Max", "pw-Max", lan)
	wantErr(t, err, ErrDirectoryConfig)
	if u := users.get(t, "Max"); !u.IsAdmin || u.InvalidLogins != 0 {
		t.Error("kaputter Filter nimmt Rechte")
	}
	set(func(c *LDAPConfig) {
		c.LdapAdminFilter, c.EnableLdapAdminFilterMemberUid = "(memberUid={UserName})", true
	})
	if !login("Max") || login("Eva") {
		t.Error("memberUid falsch ausgewertet")
	}
	set(func(c *LDAPConfig) {
		c.EnableLdapAdminFilterMemberUid, c.LdapAdminFilter, c.LdapAdminBaseDn = false, "(o=true)", "ou=Gruppen,"+usersDN
	})
	if login("Max") {
		t.Error("liegt nicht unter LdapAdminBaseDn")
	}
}

func TestLDAPTLS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ca, cert := certs(t, dir)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	conf := &tls.Config{Certificates: []tls.Certificate{cert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	for _, ldaps := range []bool{true, false} {
		s := newLDAPServer(t, conf, ldaps, user("Max", member))
		svc, l := setup(t, s, newUsers(), func(c *LDAPConfig) {
			c.UseSsl, c.UseStartTls, c.LdapRootCaPath = ldaps, !ldaps, filepath.Join(dir, "ca.pem")
			c.LdapClientCertPath, c.LdapClientKeyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
		})
		if _, err := svc.Authenticate(t.Context(), "max", "pw-Max", lan); err != nil {
			t.Errorf("ldaps=%v: %v", ldaps, err)
		}
		if r := l.TestServerBind(t.Context()); r.Error != "" || r.Bind != "Success" || (r.StartTls == "Success") == ldaps {
			t.Errorf("%+v", r)
		}
		s.set(func(s *fakeLDAP) { s.binds = nil })
		for _, change := range []func(*LDAPConfig){
			func(c *LDAPConfig) { c.LdapRootCaPath = "" },
			func(c *LDAPConfig) { c.LdapRootCaPath = filepath.Join(dir, "fehlt.pem") },
			func(c *LDAPConfig) { c.LdapRootCaPath, c.LdapClientCertPath = filepath.Join(dir, "ca.pem"), "" },
		} {
			check(t, l.file.update(func(c *LDAPConfig) error { change(c); return nil }))
			if _, err := svc.Authenticate(t.Context(), "max", "pw-Max", lan); !isDirectoryError(err) {
				t.Errorf("ldaps=%v: %v", ldaps, err)
			}
		}
		s.set(func(s *fakeLDAP) {
			if len(s.binds) != 0 {
				t.Error("Passwort trotz gescheitertem TLS gesendet")
			}
		})
	}
	// Ohne StartTLS auf dem Server darf nichts im Klartext gehen.
	s := newLDAPServer(t, nil, false, user("Max", member))
	svc, l := setup(t, s, newUsers(), func(c *LDAPConfig) { c.UseStartTls, c.SkipSslVerify = true, true })
	_, err := svc.Authenticate(t.Context(), "max", "pw-Max", lan)
	wantErr(t, err, ErrDirectoryUnavailable)
	if r := l.TestServerBind(t.Context()); r.Connect != "Success" || r.StartTls != "Testing..." || r.Error == "" {
		t.Errorf("%+v", r)
	}
	if len(s.binds) != 0 {
		t.Error("im Klartext angemeldet")
	}
}

func certs(t *testing.T, dir string) (*x509.Certificate, tls.Certificate) {
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	caT := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test-CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER := must(x509.CreateCertificate(rand.Reader, caT, caT, &key.PublicKey, key))
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "ldap"}, NotBefore: caT.NotBefore, NotAfter: caT.NotAfter,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	leafKey := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	der := must(x509.CreateCertificate(rand.Reader, leaf, caT, &leafKey.PublicKey, key))
	files := map[string][]byte{
		"ca.pem":   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		"cert.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"key.pem":  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(leafKey))}),
	}
	for name, b := range files {
		check(t, os.WriteFile(filepath.Join(dir, name), b, 0o600))
	}
	return must(x509.ParseCertificate(caDER)), must(tls.X509KeyPair(files["cert.pem"], files["key.pem"]))
}

func picture(c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(3, 3, c)
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func TestLDAPImages(t *testing.T) {
	t.Parallel()
	red, blue := picture(color.RGBA{255, 0, 0, 255}), picture(color.RGBA{0, 0, 255, 255})
	s := newLDAPServer(t, nil, false,
		user("Max", member, "jpegphoto", string(red)), user("Eva", member, "jpegphoto", base64.StdEncoding.EncodeToString(blue)),
		user("Url", member, "jpegphoto", "https://bilder.test/url.jpg"), user("Kaputt", member, "jpegphoto", "\x00kein Bild"))
	users := newUsers()
	svc, l := setup(t, s, users, func(c *LDAPConfig) { c.EnableLdapProfileImageSync, c.RemoveImagesNotInLdap = true, true })
	l.fetchURL = func(_ context.Context, url string) (Image, error) {
		if url != "https://bilder.test/url.jpg" {
			t.Error(url)
		}
		return checkImage(blue)
	}
	ids := map[string]dto.ID{}
	for _, name := range []string{"Max", "Eva", "Url", "Kaputt"} {
		ids[name] = must(svc.Authenticate(t.Context(), name, "pw-"+name, lan)).ID
	}
	if !bytes.Equal(users.images[ids["Max"]].Data, red) || !bytes.Equal(users.images[ids["Eva"]].Data, blue) ||
		!bytes.Equal(users.images[ids["Url"]].Data, blue) || len(users.images) != 3 || users.images[ids["Max"]].Ext != ".jpg" {
		t.Fatalf("%d Bilder", len(users.images))
	}
	s.set(func(s *fakeLDAP) {
		s.entries[0].attrs["jpegphoto"] = []string{string(blue)}
		delete(s.entries[1].attrs, "jpegphoto")
		s.entries[2].attrs["memberof"] = nil // nicht mehr in der Gruppe: Bild bleibt
	})
	last := 0.0
	check(t, l.SyncImages(t.Context(), func(p float64) { last = p }))
	if last != 100 || !bytes.Equal(users.images[ids["Max"]].Data, blue) || users.get(t, "Eva").HasImage || !users.get(t, "Url").HasImage {
		t.Error("Abgleich falsch")
	}
	for _, u := range l.Config().LdapUsers {
		if want := map[dto.ID]string{ids["Max"]: imageHash(blue), ids["Eva"]: "", ids["Url"]: imageHash(blue), ids["Kaputt"]: ""}[u.LinkedJellyfinUserId]; u.ProfileImageHash != want {
			t.Errorf("%s: %q", u.LdapUid, u.ProfileImageHash)
		}
	}
	s.ln.Close()
	s.dropAll()
	wantErr(t, l.SyncImages(t.Context(), nil), ErrDirectoryUnavailable)
	if !users.get(t, "Max").HasImage {
		t.Error("Ausfall löscht Bilder")
	}
}

func TestCheckImage(t *testing.T) {
	t.Parallel()
	var huge bytes.Buffer
	check(t, png.Encode(&huge, image.NewGray(image.Rect(0, 0, 10000, 6000))))
	for _, b := range [][]byte{nil, []byte("<svg/>"), []byte("<html>"), huge.Bytes()} {
		if _, err := checkImage(b); err == nil {
			t.Errorf("%.10q angenommen", b)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/weiter" {
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
			return
		}
		_, _ = w.Write(picture(color.White))
	}))
	defer srv.Close()
	yes, no := func(string, netip.Addr) bool { return true }, func(string, netip.Addr) bool { return false }
	if _, err := fetchImage(t.Context(), srv.URL, yes); err != nil {
		t.Error(err)
	}
	for url, internal := range map[string]func(string, netip.Addr) bool{srv.URL: no, srv.URL + "/weiter": yes, "file:///etc/passwd": yes, "http://a:b@127.0.0.1/": yes} {
		if _, err := fetchImage(t.Context(), url, internal); err == nil {
			t.Errorf("%s geladen", url)
		}
	}
}

func TestLDAPChangePassword(t *testing.T) {
	t.Parallel()
	users := newUsers(User{Name: "Max", AuthProviderID: LDAPProviderID})
	s := newLDAPServer(t, nil, false, user("Max", member))
	svc, l := setup(t, s, users, nil)
	id := users.get(t, "Max").ID
	wantErr(t, svc.ChangePassword(t.Context(), id, "neu"), ErrPasswordUnsupported)
	check(t, l.file.update(func(c *LDAPConfig) error { c.AllowPassChange = true; return nil }))
	wantErr(t, svc.ChangePassword(t.Context(), id, "neu"), ErrPasswordUnsupported) // nur lesender Server
	wantErr(t, svc.ChangePassword(t.Context(), id, ""), ErrPasswordUnsupported)
	s.set(func(s *fakeLDAP) { s.writable = true })
	check(t, svc.ChangePassword(t.Context(), id, "neu"))
	check(t, svc.CheckPassword(t.Context(), id, "neu"))
	wantErr(t, svc.CheckPassword(t.Context(), id, "pw-Max"), ErrInvalidCredentials)
	if users.get(t, "Max").Password != "" {
		t.Error("LDAP-Passwort in der Datenbank")
	}
}

func TestLDAPHandler(t *testing.T) {
	t.Parallel()
	s := newLDAPServer(t, nil, false, user("Max", []string{warezDN, adminsDN}), user("Eva", member), user("Chef", []string{adminsDN}))
	_, l := setup(t, s, newUsers(), nil)
	h := l.Handler(func(r *http.Request) (Caller, error) {
		switch r.Header.Get("X-Token") {
		case "admin":
			return Caller{IsAdmin: true}, nil
		case "nutzer":
			return Caller{}, nil
		}
		return Caller{}, errors.New("kein Token")
	})
	call := func(token, path string, body any) (int, map[string]any) {
		r := httptest.NewRequest(http.MethodPost, "/Ldap/"+path, bytes.NewReader(must(json.Marshal(body))))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		check(t, json.Unmarshal(w.Body.Bytes(), &out))
		return w.Code, out
	}
	for token, want := range map[string]int{"": 401, "nutzer": 403} {
		if code, _ := call(token, "TestServerBind", nil); code != want {
			t.Errorf("%q: %d", token, code)
		}
	}
	server := map[string]any{"LdapServer": "127.0.0.1", "LdapPort": s.port(), "LdapBaseDn": usersDN, "LdapBindUser": serviceDN, "LdapBindPassword": servicePW}
	if code, out := call("admin", "TestServerBind", server); code != 200 || out["Bind"] != "Success" || out["BaseSearch"] != "Found 4 Entities" || out["StartTls"] != nil {
		t.Error(code, out)
	}
	server["LdapBindPassword"] = "falsch"
	if _, out := call("admin", "testserverbind", server); out["Connect"] != "Success" || out["Bind"] != "Testing..." || out["Error"] == nil {
		t.Error(out)
	}
	if code, _ := call("admin", "TestServerBind", map[string]any{"LdapServer": "x"}); code != 400 {
		t.Error(code)
	}
	server["LdapBindPassword"] = servicePW
	call("admin", "TestServerBind", server)
	filters := map[string]any{"LdapSearchFilter": "(memberOf=" + warezDN + ")", "LdapAdminFilter": "(memberOf=" + adminsDN + ")"}
	if code, out := call("admin", "TestLdapFilters", filters); code != 200 || out["Users"] != 2.0 || out["Admins"] != 2.0 || out["IsSubset"] != false {
		t.Error(code, out)
	}
	filters["LdapAdminFilter"] = "(kaputt"
	if code, out := call("admin", "TestLdapFilters", filters); code != 400 || !strings.HasPrefix(out["Message"].(string), "Admin Filter: ") {
		t.Error(code, out)
	}
	if code, out := call("admin", "LdapUserSearch", map[string]any{"LdapSearchAttributes": "uid", "TestSearchUsername": "eva"}); code != 200 || out["LocatedDn"] != "cn=Eva,"+usersDN {
		t.Error(code, out)
	}
	if code, out := call("admin", "LdapUserSearch", map[string]any{"LdapSearchAttributes": "uid", "TestSearchUsername": "nix"}); code != 200 || len(out) != 0 {
		t.Error(code, out)
	}
	if c := l.Config(); c.LdapSearchAttributes != "uid" || c.LdapAdminFilter != "(kaputt" {
		t.Error("Einstellungen nicht gespeichert")
	}
}

func TestLDAPUserFilter(t *testing.T) {
	t.Parallel()
	c := defaultLDAPConfig()
	c.LdapSearchFilter, c.LdapSearchAttributes = "o=true", "uid, cn,mail"
	if got := c.userFilter(`a*)(\`); got != `(&(o=true)(|(uid=a\2a\29\28\5c)(cn=a\2a\29\28\5c)(mail=a\2a\29\28\5c)))` {
		t.Error(got)
	}
	c.LdapSearchFilter = "(&(o=true)(|(uid={username})(cn={USERNAME})))"
	if got := c.userFilter("a(b"); got != `(&(o=true)(|(uid=a\28b)(cn=a\28b)))` {
		t.Error(got)
	}
	if _, err := ldap.CompileFilter(c.userFilter("ü\x00")); err != nil {
		t.Error(err)
	}
	c.LdapServer, c.LdapPort = "eins zwei:636 [::1]:389 ::1", 3890
	if got := fmt.Sprint(c.addresses()); got != "[[eins eins:3890] [zwei zwei:636] [::1 [::1]:389] [::1 [::1]:3890]]" {
		t.Error(got)
	}
}

func TestLDAPNames(t *testing.T) {
	t.Parallel()
	s := newLDAPServer(t, nil, false, user("Max", member, "displayname", " Max\n Mustermann "), user("Eva", member, "givenname", "Eva", "sn", "Beispiel"), user("Udo", member), user("Neu", member, "displayname", "Neu Hier"))
	neu, local := dto.NewID(), dto.NewID()
	users := newUsers(User{ID: neu, Name: "Neu", AuthProviderID: LDAPProviderID}, User{ID: local, Name: "Udo2", AuthProviderID: DefaultProviderID})
	svc, l := setup(t, s, users, nil)
	for name, want := range map[string]string{"Max": "Max Mustermann", "Eva": "Eva Beispiel", "Udo": ""} {
		if must(svc.Authenticate(t.Context(), name, "pw-"+name, lan)); users.get(t, name).DisplayName != want {
			t.Errorf("%s: %q", name, users.get(t, name).DisplayName)
		}
	}
	s.set(func(s *fakeLDAP) { s.entries[0].attrs["displayname"] = []string{"Max Neumann"} })
	check(t, l.SyncNames(t.Context(), nil))
	for name, want := range map[string]string{"Max": "Max Neumann", "Eva": "Eva Beispiel", "Udo": "", "Neu": "Neu Hier", "Udo2": ""} {
		if got := users.get(t, name).DisplayName; got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// eine ältere Fassung hat Vor- und Nachnamen auch dann verbunden, wenn sie gleich sind
	s.set(func(s *fakeLDAP) { s.entries[0].attrs["displayname"] = []string{"Max"} })
	check(t, users.SetDisplayName(t.Context(), users.get(t, "Max").ID, "Max Max"))
	check(t, l.SyncNames(t.Context(), nil))
	if got := users.get(t, "Max").DisplayName; got != "Max" {
		t.Errorf("doppelter Name: %q", got)
	}
	s.ln.Close()
	s.dropAll()
	wantErr(t, l.SyncNames(t.Context(), nil), ErrDirectoryUnavailable)
}

func TestDisplayName(t *testing.T) {
	t.Parallel()
	for _, x := range [][5]string{{"max", "Max M.", "", "", "Max M."}, {"max", "max", "", "", ""}, {"max", " ", "Max", "Mustermann", "Max Mustermann"}, {"max", "", "Max", "", "Max"}, {"max", "", "", "", ""},
		{"max", "M!x M!x", "", "", "M!x"}, {"max", "", "max", "max", ""}, {"max", "Max von Max Von", "", "", "Max von"}, {"max", "Max Max Muster", "", "", "Max Max Muster"},
		{"max", "a\x00b\u202e c", "", "", "a b c"}, {"max", strings.Repeat("ä", 300), "", "", strings.Repeat("ä", 100)}} {
		if got := displayName(x[0], x[1], x[2], x[3]); got != x[4] {
			t.Errorf("%q: %q", x, got)
		}
	}
}
