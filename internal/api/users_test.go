package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// recorder merkt sich Konto- und Anmeldeereignisse in Kurzform.
type recorder struct {
	mu sync.Mutex
	l  []string
}

func (r *recorder) add(t string) { r.mu.Lock(); r.l = append(r.l, t); r.mu.Unlock() }

// take liefert die Ereignisse seit dem letzten Aufruf.
func (r *recorder) take() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := strings.Join(r.l, " ")
	r.l = nil
	return t
}

func recordUsers(b *event.Bus) *recorder {
	r := &recorder{}
	event.On(b, func(e event.UserChanged) {
		t := "geändert"
		for _, x := range []struct {
			an   bool
			name string
		}{{e.Created, "neu"}, {e.Deleted, "gelöscht"}, {e.Policy, "rechte"}, {e.Password, "kennwort"}, {e.Lockout, "gesperrt"}} {
			if x.an {
				t = x.name
			}
		}
		r.add(t + ":" + e.User.Name)
	})
	event.On(b, func(e event.Login) {
		if e.Name == "" || e.Remote != "127.0.0.1" && e.Remote != "" || e.DeviceID == "" {
			r.add("unvollständig")
		}
		r.add(fmt.Sprintf("login:%s:%v:%v", e.Name, e.User != nil, e.OK))
	})
	return r
}

type userEnv struct {
	*Server
	h     *httptest.Server
	ev    *recorder
	admin string // Token
	t     testing.TB
}

// userServer ist testServer mit Anmeldung und Sitzungen; ein Administrator ist angemeldet.
func userServer(t testing.TB, eingerichtet bool) *userEnv {
	t.Helper()
	e := &userEnv{t: t}
	e.Server, e.h = testServer(t, func(d *Deps) {
		k := config.Clone(d.Config.Server())
		k.IsStartupWizardCompleted, k.QuickConnectAvailable = eingerichtet, true
		if err := d.Config.Save("system", k); err != nil {
			t.Fatal(err)
		}
		d.Sessions = session.New(session.Deps{Config: d.Config, Store: d.Store, Bus: d.Bus, Log: d.Log})
		t.Cleanup(d.Sessions.Close)
		if err := BuildAuth(d); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.LDAP.Close)
		e.ev = recordUsers(d.Bus)
	})
	e.admin, _ = token(t, e.Server)
	return e
}

// do schickt eine Anfrage, prüft den Status und liest die Antwort in ziel, wenn eins angegeben ist.
func (e *userEnv) do(status int, methode, pfad, tok, body string, ziel ...any) string {
	e.t.Helper()
	st, _, b := call(e.t, e.h, methode, pfad, tok, body)
	if st != status {
		e.t.Fatalf("%s %s: %d statt %d: %s", methode, pfad, st, status, b)
	}
	for _, z := range ziel {
		if err := json.Unmarshal(b, z); err != nil {
			e.t.Fatalf("%s %s: %v: %s", methode, pfad, err, b)
		}
	}
	return string(b)
}

func (e *userEnv) create(name, pw string) dto.UserDto {
	e.t.Helper()
	var u dto.UserDto
	b, _ := json.Marshal(map[string]string{"Name": name, "Password": pw})
	e.do(200, "POST", "/Users/New", e.admin, string(b), &u)
	return u
}

// login meldet an einem eigenen Gerät an.
func (e *userEnv) login(status int, name, pw, device string) (r dto.AuthenticationResult) {
	e.t.Helper()
	b, _ := json.Marshal(map[string]string{"Username": name, "Pw": pw})
	q, _ := http.NewRequestWithContext(e.t.Context(), "POST", e.h.URL+"/Users/AuthenticateByName", strings.NewReader(string(b)))
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", `MediaBrowser Client="Test", Device="Gerät", DeviceId="`+device+`", Version="1"`)
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		e.t.Fatal(err)
	}
	defer a.Body.Close()
	if a.StatusCode != status {
		e.t.Fatalf("Anmeldung %s: %d statt %d", name, a.StatusCode, status)
	}
	if status == 200 {
		if err := json.NewDecoder(a.Body).Decode(&r); err != nil {
			e.t.Fatal(err)
		}
		if r.AccessToken == "" || r.ServerId != e.ID || r.User == nil || !strings.EqualFold(r.User.Name, name) || r.User.LastLoginDate == nil {
			e.t.Fatalf("Anmeldung %s: unvollständig", name)
		}
	}
	return r
}

func (e *userEnv) policy(u dto.UserDto, aendern func(p *dto.UserPolicy)) string {
	e.t.Helper()
	var d dto.UserDto
	e.do(200, "GET", "/Users/"+u.Id.String(), e.admin, "", &d)
	aendern(d.Policy)
	b, _ := json.Marshal(d.Policy)
	return string(b)
}

// Die Antwort eines echten Jellyfin 12.4 auf POST /Users/New.
const neuerNutzer = `{"Name":"vgl_a","ServerId":"SERVER","Id":"ID","HasPassword":true,"HasConfiguredPassword":true,"HasConfiguredEasyPassword":false,"EnableAutoLogin":false,"Configuration":{"PlayDefaultAudioTrack":true,"DisplayMissingEpisodes":false,"GroupedFolders":[],"SubtitleLanguagePreference":"","SubtitleMode":"Default","DisplayCollectionsView":false,"EnableLocalPassword":false,"OrderedViews":[],"LatestItemsExcludes":[],"MyMediaExcludes":[],"HidePlayedInLatest":true,"RememberAudioSelections":true,"RememberSubtitleSelections":true,"EnableNextEpisodeAutoPlay":true,"CastReceiverId":"F007D354"},"Policy":{"IsAdministrator":false,"IsHidden":true,"EnableCollectionManagement":false,"EnableSubtitleManagement":false,"EnableLyricManagement":false,"IsDisabled":false,"BlockedTags":[],"AllowedTags":[],"EnableUserPreferenceAccess":true,"AccessSchedules":[],"BlockUnratedItems":[],"EnableRemoteControlOfOtherUsers":false,"EnableSharedDeviceControl":true,"EnableRemoteAccess":true,"EnableLiveTvManagement":false,"EnableLiveTvAccess":true,"EnableMediaPlayback":true,"EnableAudioPlaybackTranscoding":true,"EnableVideoPlaybackTranscoding":true,"EnablePlaybackRemuxing":true,"ForceRemoteSourceTranscoding":false,"EnableContentDeletion":false,"EnableContentDeletionFromFolders":[],"EnableContentDownloading":true,"EnableSyncTranscoding":true,"EnableMediaConversion":true,"EnabledDevices":[],"EnableAllDevices":true,"EnabledChannels":[],"EnableAllChannels":true,"EnabledFolders":[],"EnableAllFolders":true,"InvalidLoginAttemptCount":0,"LoginAttemptsBeforeLockout":-1,"MaxActiveSessions":0,"EnablePublicSharing":true,"BlockedMediaFolders":[],"BlockedChannels":[],"RemoteClientBitrateLimit":0,"AuthenticationProviderId":"Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider","PasswordResetProviderId":"Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider","SyncPlayAccess":"CreateAndJoinGroups"}}`

func TestUserDto(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	var u dto.UserDto
	var got, want map[string]any
	e.do(200, "POST", "/Users/New", e.admin, `{"Name":"vgl_a"}`, &u, &got)
	if err := json.Unmarshal([]byte(strings.NewReplacer("SERVER", e.ID, `"ID"`, `"`+u.Id.String()+`"`).Replace(neuerNutzer)), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("neu:\n%v\nstatt\n%v", got, want)
	}
	got = nil
	e.do(200, "GET", "/Users/"+u.Id.String(), e.admin, "", &got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("gelesen:\n%v", got)
	}
	if ev := e.ev.take(); ev != "neu:vgl_a" {
		t.Error(ev)
	}
}

// UserControllerTests des Originals.
func TestUserController(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	var l []dto.UserDto
	if e.do(200, "GET", "/Users/Public", "", "", &l); len(l) != 0 { // Konten sind anfangs verborgen
		t.Errorf("öffentlich: %d", len(l))
	}
	if e.do(200, "GET", "/Users", e.admin, "", &l); len(l) != 1 {
		t.Errorf("alle: %d", len(l))
	}
	var me dto.UserDto
	if e.do(200, "GET", "/Users/Me", e.admin, "", &me); me.Name != "admin" || !me.Policy.IsAdministrator {
		t.Errorf("%+v", me)
	}
	u := e.create("testUser01", "")
	for _, name := range []string{`null`, `""`, `"   "`, `"‼️"`, `"TESTUSER01"`, `".."`, `"a/b"`} {
		e.do(400, "POST", "/Users/New", e.admin, `{"Name":`+name+`}`)
	}
	e.do(404, "DELETE", "/User/"+dto.NewID().String(), e.admin, "")
	e.do(404, "DELETE", "/Users/"+dto.NewID().String(), e.admin, "")
	weg := "/Users/" + u.Id.String()
	e.do(204, "POST", weg+"/Password", e.admin, `{"NewPw":"4randomPa$$word"}`)
	if x, _ := e.Store.User(t.Context(), u.Id); x.Password == "" || strings.Contains(x.Password, "random") {
		t.Error("Kennwort nicht als Hash gespeichert")
	}
	e.do(204, "POST", weg+"/Password", e.admin, `{"CurrentPw":"4randomPa$$word"}`)
	if x, _ := e.Store.User(t.Context(), u.Id); x.Password != "" {
		t.Error("Kennwort nicht entfernt")
	}
	e.do(200, "GET", weg, e.admin, "", &u)
	u.Name = strings.ToLower(u.Name)
	b, _ := json.Marshal(u)
	e.do(204, "POST", "/Users?userId="+u.Id.Dashed(), e.admin, string(b))
	var neu dto.UserDto
	if e.do(200, "GET", weg, e.admin, "", &neu); neu.Name != "testuser01" {
		t.Error(neu.Name)
	}
	if ev := e.ev.take(); ev != "neu:testUser01 kennwort:testUser01 kennwort:testUser01 geändert:testuser01" {
		t.Error(ev)
	}
}

// UserManagerNormalizedUsernameTests des Originals.
func TestUserNames(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	a, ctx := e.accounts(), t.Context()
	neu := func(n string) dto.ID {
		t.Helper()
		u, err := a.Create(ctx, auth.NewUser{Name: n})
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		return u.ID
	}
	for _, x := range [][2]string{{"münchen", "MÜNCHEN"}, {"Ñoño", "ÑOÑO"}, {"jellyfin", "JELLYFIN"}, {"Çelebi", "ÇELEBI"}, {"testüser", "TestÜser"}} {
		if u, err := a.ByName(ctx, x[0]); u != nil || err != nil {
			t.Errorf("%s gibt es schon: %v", x[0], err)
		}
		id := neu(x[0])
		for _, n := range []string{x[1], x[0], strings.ToLower(x[0])} {
			if u, err := a.ByName(ctx, n); err != nil || u == nil || u.ID != id || u.Name != x[0] {
				t.Errorf("%s: %+v %v", n, u, err)
			}
		}
		if _, err := a.Create(ctx, auth.NewUser{Name: x[1]}); err == nil {
			t.Errorf("%s doppelt", x[1])
		}
	}
	for _, n := range []string{"münchen2", "nono"} {
		neu(n)
	}
	ziel := neu("renametarget")
	for _, n := range []string{"MÜNCHEN", "ñoño", "Jellyfin", "TESTÜSER", "..", " x"} {
		if err := a.Rename(ctx, ziel, n); err == nil {
			t.Errorf("Umbenennen in %s ging", n)
		}
	}
	for _, n := range []string{"alice", "ALI2", "müller", "Müller"} {
		if err := a.Rename(ctx, ziel, n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		if u, _ := a.ByName(ctx, strings.ToUpper(n)); u == nil || u.Name != n || u.ID != ziel {
			t.Errorf("%s: %+v", n, u)
		}
	}
	if u, _ := a.ByName(ctx, "alice"); u != nil {
		t.Error("alter Name noch da")
	}
}

func TestUserPolicy(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	var admin dto.UserDto
	e.do(200, "GET", "/Users/Me", e.admin, "", &admin)
	u := e.create("eins", "pw")
	e.ev.take()
	weg := func(u dto.UserDto) string { return "/Users/" + u.Id.String() + "/Policy" }

	b := e.do(400, "POST", weg(u), e.admin, `{"AuthenticationProviderId":" ","PasswordResetProviderId":""}`)
	if !strings.Contains(b, `"PasswordResetProviderId":["The PasswordResetProviderId field is required."]`) || !strings.Contains(b, `"AuthenticationProviderId":[`) {
		t.Error(b)
	}
	e.do(404, "POST", "/Users/"+dto.NewID().String()+"/Policy", e.admin, e.policy(u, func(p *dto.UserPolicy) {}))
	if b := e.do(403, "POST", weg(admin), e.admin, e.policy(admin, func(p *dto.UserPolicy) { p.IsAdministrator = false })); b != `"There must be at least one user in the system with administrative access."` {
		t.Error(b)
	}
	if b := e.do(403, "POST", weg(admin), e.admin, e.policy(admin, func(p *dto.UserPolicy) { p.IsDisabled = true })); b != `"Administrators cannot be disabled."` {
		t.Error(b)
	}

	// Werte wie im Original: 0 Fehlversuche heißt 3, blockierte Ordner lassen sich hier nicht setzen.
	e.do(204, "POST", weg(u), e.admin, e.policy(u, func(p *dto.UserPolicy) {
		p.LoginAttemptsBeforeLockout, p.IsHidden, p.EnableLyricManagement = 0, false, true
		p.BlockedMediaFolders = []dto.ID{dto.NewID()}
		p.AccessSchedules = []dto.AccessSchedule{{DayOfWeek: dto.DynamicDayOfWeekEveryday, EndHour: 24}}
	}))
	x, _ := e.Store.User(t.Context(), u.Id)
	if p := x.Policy; p.LoginAttemptsBeforeLockout != 3 || p.IsHidden || !p.EnableLyricManagement || len(p.BlockedMediaFolders) != 0 || len(p.AccessSchedules) != 1 || p.AccessSchedules[0].UserId != u.Id {
		t.Errorf("%+v", p)
	}
	if ev := e.ev.take(); ev != "rechte:eins" {
		t.Error(ev)
	}
	var l []dto.UserDto
	if e.do(200, "GET", "/Users/Public", "", "", &l); len(l) != 1 || l[0].Name != "eins" {
		t.Errorf("öffentlich: %+v", l)
	}

	// Sperren macht die Token ungültig.
	tok := e.login(200, "eins", "pw", "g1").AccessToken
	e.do(200, "GET", "/Users/Me", tok, "")
	e.do(403, "POST", weg(u), tok, e.policy(u, func(p *dto.UserPolicy) { p.IsAdministrator = true }))
	e.do(204, "POST", weg(u), e.admin, e.policy(u, func(p *dto.UserPolicy) { p.IsDisabled = true }))
	e.do(401, "GET", "/Users/Me", tok, "")
	if d, _ := e.Store.DeviceByToken(t.Context(), tok); d != nil {
		t.Error("Token noch da")
	}
	e.login(403, "eins", "pw", "g1")

	// Gesperrte zählen nicht als Administratoren-Ersatz; ein zweiter Administrator schon.
	zwei := e.create("zwei", "pw")
	e.do(204, "POST", weg(zwei), e.admin, e.policy(zwei, func(p *dto.UserPolicy) { p.IsAdministrator = true }))
	e.do(204, "POST", weg(admin), e.admin, e.policy(admin, func(p *dto.UserPolicy) { p.IsAdministrator = false }))
	e.do(403, "GET", "/Auth/Keys", e.admin, "")
}

// DeviceAccessHostTests des Originals.
func TestDeviceAccess(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	u := e.create("geräte", "pw")
	a, b := e.login(200, "geräte", "pw", "erlaubt").AccessToken, e.login(200, "geräte", "pw", "anderes").AccessToken
	e.do(204, "POST", "/Users/"+u.Id.String()+"/Policy", e.admin, e.policy(u, func(p *dto.UserPolicy) { p.EnableAllDevices, p.EnabledDevices = false, []string{"Erlaubt"} }))
	e.do(200, "GET", "/Users/Me", a, "")
	e.do(401, "GET", "/Users/Me", b, "")
	e.login(403, "geräte", "pw", "anderes")
	e.login(200, "geräte", "pw", "erlaubt")

	zwei := e.create("begrenzt", "pw")
	e.do(204, "POST", "/Users/"+zwei.Id.String()+"/Policy", e.admin, e.policy(zwei, func(p *dto.UserPolicy) { p.MaxActiveSessions = 1 }))
	e.login(200, "begrenzt", "pw", "x")
	e.login(403, "begrenzt", "pw", "y")

	var r dto.DeviceInfoDtoQueryResult
	if e.do(200, "GET", "/Devices?userId="+u.Id.String(), e.admin, "", &r); r.TotalRecordCount != 1 || r.Items[0].Id != "erlaubt" || r.Items[0].LastUserName != "geräte" {
		t.Errorf("%+v", r)
	}
}

func TestUserPassword(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	var admin dto.UserDto
	e.do(200, "GET", "/Users/Me", e.admin, "", &admin)
	u := e.create("nutzer", "alt")
	a, b := e.login(200, "nutzer", "alt", "a").AccessToken, e.login(200, "NUTZER", "alt", "b").AccessToken
	e.ev.take()
	if t1 := e.do(403, "POST", "/Users/Password", a, `{"CurrentPw":"falsch","NewPw":"neu"}`); t1 != `"Invalid user or password entered."` {
		t.Error(t1)
	}
	fremd := "?userId=" + admin.Id.String()
	if t1 := e.do(403, "POST", "/Users/Password"+fremd, a, `{"NewPw":"neu"}`); t1 != `"User is not allowed to update the password."` {
		t.Error(t1)
	}
	e.do(403, "POST", "/Users/Configuration"+fremd, a, `{}`)
	e.do(403, "POST", "/Users"+fremd, a, `{"Name":"x"}`)
	e.do(404, "POST", "/Users/Password?userId="+dto.NewID().String(), e.admin, `{"NewPw":"neu"}`)
	e.do(400, "POST", "/Users/Password?userId="+dto.EmptyID.String(), a, `{"CurrentPw":"alt","NewPw":"neu"}`)
	card := func(tok string) string {
		d, err := e.Store.DeviceByToken(t.Context(), tok)
		if err != nil {
			t.Fatal(err)
		}
		text, _, err := e.newTicket(t.Context(), dto.NewID(), u.Id, Identity{Row: d})
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	mine, other := card(a), card(b)
	e.do(204, "POST", "/Users/Password", a, `{"CurrentPw":"alt","NewPw":"neu"}`)
	e.do(200, "GET", "/Users/Me", a, "") // die eigene Sitzung bleibt, die anderen enden
	e.do(401, "GET", "/Users/Me", b, "")
	if x, err := e.openTicket(t.Context(), mine); err != nil || x == nil {
		t.Error("Karte der eigenen Sitzung ungültig", err)
	}
	if x, err := e.openTicket(t.Context(), other); err != nil || x != nil {
		t.Error("Karte überlebt ihren Zugang", err)
	}
	e.login(401, "nutzer", "alt", "b")
	e.login(200, "nutzer", "neu", "b")
	if ev := e.ev.take(); ev != "kennwort:nutzer login:nutzer:true:false login:nutzer:true:true" {
		t.Error(ev)
	}

	// Ein Administrator braucht das alte Kennwort nur beim eigenen Konto, und seins darf nicht leer sein.
	e.do(403, "POST", "/Users/Password"+fremd, e.admin, `{"CurrentPw":"falsch","NewPw":"neu"}`)
	e.do(400, "POST", "/Users/"+admin.Id.String()+"/Password", e.admin, `{"ResetPassword":true}`)
	e.do(204, "POST", "/Users/"+u.Id.String()+"/Password", e.admin, `{"ResetPassword":true}`)
	e.login(200, "nutzer", "", "b")
}

func TestLoginFails(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	u := e.create("sperre", "pw")
	e.do(204, "POST", "/Users/"+u.Id.String()+"/Policy", e.admin, e.policy(u, func(p *dto.UserPolicy) { p.LoginAttemptsBeforeLockout = 2 }))
	e.ev.take()
	for _, b := range []string{"", `{"Username":"sperre","Pw":"pw"}`, `{}`} { // ohne Angaben zum Gerät
		if st, _, _ := call(t, e.h, "POST", "/Users/AuthenticateByName", "", b); st != 400 {
			t.Errorf("%q: %d", b, st)
		}
	}
	e.login(400, "", "pw", "d")
	e.login(401, "gibtsnicht", "pw", "d")
	e.login(401, "sperre", "falsch", "d")
	e.login(200, "sperre", "pw", "d")
	e.login(401, "sperre", "falsch", "d")
	e.login(401, "sperre", "falsch", "d")
	e.login(403, "sperre", "pw", "d")
	if ev, want := e.ev.take(), "login:gibtsnicht:false:false login:sperre:true:false login:sperre:true:true login:sperre:true:false gesperrt:sperre login:sperre:true:false"; ev != want {
		t.Errorf("%s\nstatt\n%s", ev, want)
	}
	n := config.Clone(e.Config.Network())
	n.KnownProxies = dto.List[string]{"127.0.0.1"}
	e.Net.Update(n)
	for i := range 21 {
		q, _ := http.NewRequestWithContext(t.Context(), "POST", e.h.URL+"/Users/AuthenticateByName", strings.NewReader(`{"Username":"gibtsnicht","Pw":"x"}`))
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Authorization", `MediaBrowser Client="Test", Device="Gerät", DeviceId="d", Version="1"`)
		q.Header.Set("X-Forwarded-For", "203.0.113.5")
		a, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		if wait, _ := strconv.Atoi(a.Header.Get("Retry-After")); i < 20 && a.StatusCode != 401 || i == 20 && (a.StatusCode != 429 || wait < 1 || wait > 300) {
			t.Errorf("Versuch %d: %d, Retry-After %d", i, a.StatusCode, wait)
		}
	}
	gross := `{"Username":"` + strings.Repeat("x", smallBody) + `"}`
	if st, _, _ := call(t, e.h, "POST", "/Users/AuthenticateByName", "", gross); st != 413 {
		t.Errorf("zu groß: %d", st)
	}
	e.do(404, "POST", "/Users/"+dto.NewID().String()+"/Authenticate?pw=x", "", "")
	e.do(400, "POST", "/Users/"+u.Id.String()+"/Authenticate", "", "")
}

func TestDeleteUser(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	var admin dto.UserDto
	e.do(200, "GET", "/Users/Me", e.admin, "", &admin)
	e.do(400, "DELETE", "/Users/"+admin.Id.String(), e.admin, "")
	u := e.create("weg", "pw")
	if err := e.accounts().SetImage(t.Context(), u.Id, auth.Image{Data: []byte("bild"), Ext: ".png"}); err != nil {
		t.Fatal(err)
	}
	tok := e.login(200, "weg", "pw", "d").AccessToken
	e.do(403, "DELETE", "/Users/"+u.Id.String(), tok, "")
	e.do(400, "DELETE", "/Users/"+admin.Id.String(), e.admin, "") // der letzte Administrator bleibt angemeldet
	e.do(200, "GET", "/Users/Me", e.admin, "")
	e.do(204, "DELETE", "/Users/"+u.Id.String(), e.admin, "")
	e.do(401, "GET", "/Users/Me", tok, "")
	e.do(404, "DELETE", "/Users/"+u.Id.String(), e.admin, "")
	if _, err := os.Stat(filepath.Join(e.Config.Users(), "weg")); !os.IsNotExist(err) {
		t.Error("Profilbild noch da")
	}
	if ev := e.ev.take(); !strings.HasSuffix(ev, "gelöscht:weg") {
		t.Error(ev)
	}
}

// Beim Löschen eines Kontos erbt der erste, der eine Liste bearbeiten darf; ungeteilte Listen verschwinden, fremde bleiben.
func TestReleasePlaylists(t *testing.T) {
	t.Parallel()
	e, ctx := userServer(t, true), t.Context()
	e.Library = library.New(library.Deps{Config: e.Config, Store: e.Store, Bus: e.Bus, Log: e.Log})
	t.Cleanup(e.Library.Close)
	u, leser, schreiber := e.create("besitzer", "").Id, e.create("leser", "").Id, e.create("schreiber", "").Id
	neu := func(d store.ItemData) dto.ID {
		t.Helper()
		i := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindPlaylist, Name: "Liste", Data: d}
		if err := e.Store.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		return i.ID
	}
	allein, offen := neu(store.ItemData{OwnerUserId: u}), neu(store.ItemData{OwnerUserId: u, OpenAccess: true})
	geteilt := neu(store.ItemData{OwnerUserId: u, Shares: []store.PlaylistShare{{UserId: u, CanEdit: true}, {UserId: leser}, {UserId: schreiber, CanEdit: true}}})
	fremd := neu(store.ItemData{OwnerUserId: leser, Shares: []store.PlaylistShare{{UserId: u, CanEdit: true}}})
	if err := e.releasePlaylists(ctx, u); err != nil {
		t.Fatal(err)
	}
	for id, besitzer := range map[dto.ID]dto.ID{allein: dto.EmptyID, offen: u, geteilt: schreiber, fremd: leser} {
		i, err := e.Store.Item(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if i == nil && !besitzer.IsEmpty() || i != nil && (besitzer.IsEmpty() || i.Data.OwnerUserId != besitzer) {
			t.Errorf("Liste von %s: %+v", besitzer, i)
		}
		if id == geteilt && i != nil && !slices.Equal(i.Data.Shares, []store.PlaylistShare{{UserId: leser}}) {
			t.Errorf("%+v", i.Data.Shares)
		}
	}
}

// Rechte aus LDAP und SSO kommen bei jeder Anmeldung; ein Ereignis gibt es nur, wenn sich etwas ändert.
func TestSetAccess(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	a, ctx, u, ordner := e.accounts(), t.Context(), e.create("ldap", "").Id, dto.NewID()
	e.ev.take()
	rechte := auth.Access{Admin: dto.P(true), AllFolders: dto.P(false), Folders: []dto.ID{ordner}, LiveTV: dto.P(false)}
	for i, want := range []string{"rechte:ldap", "", "rechte:ldap"} {
		if i == 2 {
			rechte = auth.Access{Admin: dto.P(false)}
		}
		if err := a.SetAccess(ctx, u, rechte); err != nil {
			t.Fatal(err)
		}
		if ev := e.ev.take(); ev != want {
			t.Errorf("%d: %q", i, ev)
		}
	}
	x, _ := e.Store.User(ctx, u)
	if p := x.Policy; p.IsAdministrator || p.EnableAllFolders || p.EnableLiveTvAccess || !slices.Equal(p.EnabledFolders, []dto.ID{ordner}) {
		t.Errorf("%+v", p)
	}
	if err := a.SetAuthProvider(ctx, u, auth.LDAPProviderID); err != nil {
		t.Fatal(err)
	}
	if x, _ = e.Store.User(ctx, u); x.Policy.AuthenticationProviderId != auth.LDAPProviderID {
		t.Error(x.Policy.AuthenticationProviderId)
	}
	if err := a.SetAccess(ctx, dto.NewID(), rechte); !errors.Is(err, auth.ErrNotFound) {
		t.Error(err)
	}
}

func TestUserConfiguration(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	u := e.create("einst", "pw")
	tok := e.login(200, "einst", "pw", "d").AccessToken
	ordner := dto.NewID().String()
	lies := func() dto.UserConfiguration {
		var d dto.UserDto
		e.do(200, "GET", "/Users/Me", tok, "", &d)
		return *d.Configuration
	}
	e.do(204, "POST", "/Users/Configuration", tok, `{"SubtitleLanguagePreference":"ger","SubtitleMode":"Always","CastReceiverId":"gibtsnicht","OrderedViews":["`+ordner+`"]}`)
	if k := lies(); k.SubtitleLanguagePreference != "ger" || k.SubtitleMode != "Always" || k.CastReceiverId != "F007D354" || len(k.OrderedViews) != 1 || !k.HidePlayedInLatest {
		t.Errorf("%+v", k)
	}
	andere := e.Config.Server().CastReceiverApplications[1].Id
	e.do(204, "POST", "/Users/"+u.Id.String()+"/Configuration", tok, `{"CastReceiverId":"`+andere+`"}`)
	if k := lies(); k.CastReceiverId != andere || k.SubtitleLanguagePreference != "" {
		t.Errorf("%+v", k)
	}
	e.do(204, "POST", "/Users/"+u.Id.String(), tok, `{"Name":"einst"}`) // ohne Einstellungen bleiben sie
	if k := lies(); k.CastReceiverId != andere {
		t.Errorf("%+v", k)
	}
	e.do(204, "POST", "/Users/"+u.Id.String()+"/Policy", e.admin, e.policy(u, func(p *dto.UserPolicy) { p.EnableUserPreferenceAccess = false }))
	e.do(403, "POST", "/Users/Configuration", tok, `{}`)
}

// UserManagerProfileImageTests des Originals und die Ablage der Dateien.
func TestProfileImage(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	a, ctx := e.accounts(), t.Context()
	u := e.create("bild", "")
	tag := func() string {
		var d dto.UserDto
		e.do(200, "GET", "/Users/"+u.Id.String(), e.admin, "", &d)
		return d.PrimaryImageTag
	}
	if err := a.DeleteImage(ctx, u.Id); err != nil || tag() != "" {
		t.Error("ohne Bild:", err)
	}
	ordner := filepath.Join(e.Config.Users(), "bild")
	if err := a.SetImage(ctx, u.Id, auth.Image{Data: []byte("eins"), Ext: ".png"}); err != nil {
		t.Fatal(err)
	}
	erstes := tag()
	if err := a.SetImage(ctx, u.Id, auth.Image{Data: []byte("zwei"), Ext: ".jpg"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(ordner, "profile.jpg")); string(b) != "zwei" || erstes == "" || tag() == erstes {
		t.Errorf("%q %s %s", b, erstes, tag())
	}
	if l, _ := os.ReadDir(ordner); len(l) != 1 {
		t.Error("altes Bild noch da")
	}
	for _, ext := range []string{"", ".PNG", "./x", ".png/../../x"} {
		if err := a.SetImage(ctx, u.Id, auth.Image{Data: []byte("x"), Ext: ext}); err == nil {
			t.Errorf("Endung %q angenommen", ext)
		}
	}

	// Nach einer Umbenennung bekommt ein neues Konto denselben Ordner; dessen Datei darf das Löschen nicht treffen.
	if err := a.Rename(ctx, u.Id, "bild2"); err != nil {
		t.Fatal(err)
	}
	neu := e.create("bild", "")
	if err := a.SetImage(ctx, neu.Id, auth.Image{Data: []byte("neu"), Ext: ".jpg"}); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteImage(ctx, u.Id); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(ordner, "profile.jpg")); string(b) != "neu" || tag() != "" {
		t.Error("Bild des anderen Kontos gelöscht")
	}

	// Ein Pfad aus der Datenbank außerhalb des Ordners bleibt unberührt.
	fremd := filepath.Join(t.TempDir(), "fremd.png")
	_ = os.WriteFile(fremd, []byte("x"), 0o600)
	if _, err := e.Store.UpdateUser(ctx, u.Id, func(x *store.User) error { x.ImagePath, x.ImageModified = fremd, dto.Now(); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteImage(ctx, u.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fremd); err != nil {
		t.Error(err)
	}
}

// Gleichzeitige Änderungen dürfen einander nicht überschreiben.
func TestUserUpdatesParallel(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	u := e.create("viele", "pw")
	a, ctx := e.accounts(), t.Context()
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := a.LoginFailed(ctx, u.Id); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			_, err := e.Store.UpdateUser(ctx, u.Id, func(x *store.User) error {
				x.Policy.EnabledDevices = append(x.Policy.EnabledDevices, fmt.Sprint(i))
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if x, _ := e.Store.User(ctx, u.Id); x.Policy.InvalidLoginAttemptCount != 10 || len(x.Policy.EnabledDevices) != 10 {
		t.Errorf("%d Fehlversuche, %d Geräte", x.Policy.InvalidLoginAttemptCount, len(x.Policy.EnabledDevices))
	}
}

// StartupControllerTests des Originals (beide).
func TestStartup(t *testing.T) {
	t.Parallel()
	e := userServer(t, false)
	const k = `{"MetadataCountryCode":"be","PreferredMetadataLanguage":"nl","ServerName":"NewServer","UICulture":"NewCulture"}`
	e.do(204, "POST", "/Startup/Configuration", "", k)
	if b := e.do(200, "GET", "/Startup/Configuration", "", ""); b != k {
		t.Error(b)
	}
	e.do(204, "POST", "/Startup/RemoteAccess", "", `{"EnableRemoteAccess":false}`)
	if e.Config.Network().EnableRemoteAccess {
		t.Error("Fernzugriff noch an")
	}

	// Das Konto der Referenzdatenbank hat schon ein Kennwort: Die Einrichtung darf es nie überschreiben.
	if b := e.do(200, "GET", "/Startup/User", "", ""); b != `{"Name":"admin"}` {
		t.Error(b)
	}
	e.do(403, "POST", "/Startup/User", "", `{"Name":"attacker","Password":"new-pw"}`)

	l, _ := e.Store.Users(t.Context())
	for _, u := range l {
		_ = e.Store.DeleteUser(t.Context(), u.ID)
	}
	e.do(404, "POST", "/Startup/User", "", `{"Name":"admin","Password":"pw"}`)
	var u dto.StartupUserDto
	if e.do(200, "GET", "/Startup/FirstUser", "", "", &u); u.Name == "" || u.Password != "" {
		t.Errorf("%+v", u)
	}
	if b := e.do(400, "POST", "/Startup/User", "", `{"Name":"NewName","Password":"  "}`); b != `"Password must not be empty"` {
		t.Error(b)
	}
	e.do(400, "POST", "/Startup/User", "", `{"Name":"a/b","Password":"pw"}`)
	e.ev.take()
	e.do(204, "POST", "/Startup/User", "", `{"Name":"NewName","Password":"NewPassword"}`)
	if ev := e.ev.take(); ev != "geändert:NewName kennwort:NewName" {
		t.Error(ev)
	}
	if b := e.do(200, "GET", "/Startup/User", "", ""); b != `{"Name":"NewName"}` {
		t.Error(b)
	}
	e.do(403, "POST", "/Startup/User", "", `{"Password":"anderes"}`)
	e.do(204, "POST", "/Startup/Complete", "", "")
	for _, p := range []string{"User", "FirstUser", "Configuration"} {
		e.do(401, "GET", "/Startup/"+p, "", "")
	}
	r := e.login(200, "NewName", "NewPassword", "d")
	if p := r.User.Policy; !p.IsAdministrator || !p.EnableContentDeletion || !p.EnableRemoteControlOfOtherUsers {
		t.Errorf("%+v", p)
	}
	e.do(200, "GET", "/Startup/User", r.AccessToken, "")
}

func TestKeysAndDevices(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	e.do(400, "POST", "/Auth/Keys", e.admin, "")
	e.do(204, "POST", "/Auth/Keys?app=Skript", e.admin, "")
	var k dto.AuthenticationInfoQueryResult
	e.do(200, "GET", "/Auth/Keys", e.admin, "", &k)
	if k.TotalRecordCount != 1 || k.Items[0].AppName != "Skript" || k.Items[0].AccessToken == "" || k.Items[0].DateCreated.IsZero() {
		t.Fatalf("%+v", k)
	}
	key := k.Items[0].AccessToken
	e.do(400, "GET", "/Users/Me", key, "")
	e.do(400, "POST", "/Users/Password", key, `{"NewPw":"neu"}`)
	e.do(400, "GET", "/DisplayPreferences/usersettings?client=emby", key, "")

	u := e.create("gerät", "pw")
	tok := e.login(200, "gerät", "pw", "mein,gerät").AccessToken
	var r dto.DeviceInfoDtoQueryResult
	if e.do(200, "GET", "/Devices", key, "", &r); r.TotalRecordCount < 2 || r.Items[0].Id != "mein,gerät" {
		t.Errorf("%+v", r)
	}
	const id = "?id=mein%2Cger%C3%A4t"
	e.do(404, "GET", "/Devices/Options"+id, e.admin, "")
	e.do(204, "POST", "/Devices/Options"+id, e.admin, `{"CustomName":"Wohnzimmer"}`)
	var o dto.DeviceOptionsDto
	if e.do(200, "GET", "/Devices/Options"+id, e.admin, "", &o); o.CustomName != "Wohnzimmer" || o.DeviceId != "mein,gerät" || o.Id == 0 {
		t.Errorf("%+v", o)
	}
	var d dto.DeviceInfoDto
	if e.do(200, "GET", "/Devices/Info"+id, e.admin, "", &d); d.CustomName != "Wohnzimmer" || d.Name != "Gerät" || d.AppName != "Test" || dto.V(d.LastUserId) != u.Id || d.AccessToken != "" || !d.Capabilities.SupportsPersistentIdentifier {
		t.Errorf("%+v", d)
	}
	e.do(400, "GET", "/Devices/Info", e.admin, "")
	e.do(404, "GET", "/Devices/Info?id=x", e.admin, "")
	e.do(400, "DELETE", "/Devices"+id+"&id=x", e.admin, "")
	e.do(400, "DELETE", "/Devices?id=", e.admin, "")
	e.do(204, "DELETE", "/Devices", e.admin, "")
	e.do(200, "GET", "/Users/Me", tok, "")
	e.do(204, "DELETE", "/Devices"+id, e.admin, "")
	e.do(401, "GET", "/Users/Me", tok, "")
	ws, _, err := websocket.Dial(t.Context(), strings.Replace(e.h.URL, "http", "ws", 1)+"/socket?ApiKey="+key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	e.do(204, "DELETE", "/Auth/Keys/"+key, e.admin, "")
	e.do(401, "GET", "/Devices", key, "")
	for err == nil { // mit dem Schlüssel endet auch, was damit offen ist
		_, _, err = ws.Read(t.Context())
	}
	if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Error(err)
	}
}

// Die Antworten stammen von einem echten Jellyfin 12.4.
func TestDisplayPreferences(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	u := e.create("anzeige", "pw")
	tok := e.login(200, "anzeige", "pw", "d").AccessToken
	gleich := func(b, want string) {
		t.Helper()
		var x, y any
		_ = json.Unmarshal([]byte(b), &x)
		_ = json.Unmarshal([]byte(want), &y)
		if !reflect.DeepEqual(x, y) {
			t.Errorf("%s\nstatt\n%s", b, want)
		}
	}
	const weg = "/DisplayPreferences/usersettings?client=emby"
	gleich(e.do(200, "GET", weg, tok, ""), `{"Id":"3ce5b65d-e116-d731-65d1-efc4a30ec35c","SortBy":"SortName","RememberIndexing":false,"PrimaryImageHeight":250,"PrimaryImageWidth":250,"CustomPrefs":{"chromecastVersion":"stable","skipForwardLength":"30000","skipBackLength":"10000","enableNextVideoInfoOverlay":"False","tvhome":"","dashboardTheme":""},"ScrollDirection":"Horizontal","ShowBackdrop":true,"RememberSorting":false,"SortOrder":"Ascending","ShowSidebar":false,"Client":"emby"}`)
	e.do(204, "POST", weg, tok, `{"Id":"x","SortBy":"DateCreated","SortOrder":"Descending","CustomPrefs":{"homesection0":"resume","homesection1":"quatsch","landing-a":"movies","landing-b":"blub","eigen":"1","tvhome":null,"skipBackLength":"5000"}}`)
	const want = `{"Id":"3ce5b65d-e116-d731-65d1-efc4a30ec35c","SortBy":"DateCreated","RememberIndexing":false,"PrimaryImageHeight":250,"PrimaryImageWidth":250,"CustomPrefs":{"homesection0":"resume","homesection1":"resume","chromecastVersion":"stable","skipForwardLength":"15000","skipBackLength":"5000","enableNextVideoInfoOverlay":"True","tvhome":"","dashboardTheme":"","eigen":"1","landing-a":"movies"},"ScrollDirection":"Horizontal","ShowBackdrop":true,"RememberSorting":false,"SortOrder":"Descending","ShowSidebar":false,"Client":"emby"}`
	gleich(e.do(200, "GET", weg, tok, ""), want)
	gleich(e.do(200, "GET", weg+"&userId="+u.Id.String(), e.admin, ""), want)
	e.do(400, "GET", "/DisplayPreferences/usersettings", tok, "")
	l, _ := e.Store.Users(t.Context())
	for _, x := range l {
		if x.ID != u.Id {
			e.do(403, "GET", weg+"&userId="+x.ID.String(), tok, "")
			e.do(403, "POST", weg+"&userId="+x.ID.String(), tok, `{}`)
		}
	}
}

func TestQuickConnect(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	e.create("quick", "pw")
	tok := e.login(200, "quick", "pw", "handy").AccessToken
	e.ev.take()
	if b := e.do(200, "GET", "/QuickConnect/Enabled", "", ""); b != "true" {
		t.Error(b)
	}
	e.do(400, "POST", "/QuickConnect/Initiate", "", "") // ohne Angaben zum Gerät
	if b := e.do(404, "GET", "/QuickConnect/Connect?secret=abc", "", ""); b != `"Unknown secret"` {
		t.Error(b)
	}
	var q dto.QuickConnectResult
	e.do(200, "POST", "/QuickConnect/Initiate", "ungueltig", "", &q)
	e.do(404, "POST", "/Users/AuthenticateWithQuickConnect", "", `{"Secret":"`+q.Secret+`"}`)
	e.do(400, "POST", "/QuickConnect/Authorize", tok, "")
	e.do(404, "POST", "/QuickConnect/Authorize?code=1", tok, "")
	e.do(401, "POST", "/QuickConnect/Authorize?code="+q.Code, "", "")
	l, _ := e.Store.Users(t.Context())
	e.do(403, "POST", "/QuickConnect/Authorize?code="+q.Code+"&userId="+l[0].ID.String(), tok, "")
	if b := e.do(200, "POST", "/QuickConnect/Authorize?code="+q.Code, tok, ""); b != "true" {
		t.Error(b)
	}
	e.do(200, "GET", "/QuickConnect/Connect?secret="+q.Secret, "", "", &q)
	if !q.Authenticated || q.DeviceId != "test" {
		t.Errorf("%+v", q)
	}
	var r dto.AuthenticationResult
	e.do(200, "POST", "/Users/AuthenticateWithQuickConnect", "", `{"Secret":"`+q.Secret+`"}`, &r)
	var me dto.UserDto
	if e.do(200, "GET", "/Users/Me", r.AccessToken, "", &me); me.Name != "quick" {
		t.Error(me.Name)
	}
	if ev := e.ev.take(); ev != "login:quick:true:true" {
		t.Error(ev)
	}
	k := config.Clone(e.Config.Server())
	k.QuickConnectAvailable = false
	_ = e.Config.Save("system", k)
	if b := e.do(401, "POST", "/QuickConnect/Initiate", "ungueltig", ""); b != `"Quick connect is disabled"` {
		t.Error(b)
	}
}

func TestForgotPassword(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	e.create("vergesslich", "alt")
	e.ev.take()
	var r, x dto.ForgotPasswordResult
	e.do(200, "POST", "/Users/ForgotPassword", "", `{"EnteredUsername":"gibtsnicht"}`, &x)
	e.do(200, "POST", "/Users/ForgotPassword", "", `{"EnteredUsername":"Vergesslich"}`, &r)
	if r.Action != x.Action || r.Action != dto.ForgotPasswordActionPinCode || filepath.Dir(r.PinFile) != e.Config.Program || r.PinExpirationDate == nil {
		t.Errorf("%+v %+v", r, x)
	}
	if _, err := os.Stat(x.PinFile); err == nil {
		t.Error("PIN-Datei ohne Konto")
	}
	var f struct{ Pin string }
	b, err := os.ReadFile(r.PinFile)
	if err != nil || json.Unmarshal(b, &f) != nil || f.Pin == "" {
		t.Fatal(err)
	}
	e.do(400, "POST", "/Users/ForgotPassword/Pin", "", `{}`)
	e.do(404, "POST", "/Users/ForgotPassword/Pin", "", `{"Pin":"00-00-00-0"}`)
	var p dto.PinRedeemResult
	if e.do(200, "POST", "/Users/ForgotPassword/Pin", "", `{"Pin":"`+f.Pin+`"}`, &p); !p.Success || len(p.UsersReset) != 1 {
		t.Errorf("%+v", p)
	}
	e.login(200, "vergesslich", f.Pin, "d")
	if ev := e.ev.take(); ev != "kennwort:vergesslich login:vergesslich:true:true" {
		t.Error(ev)
	}
}

func TestAuthHandler(t *testing.T) {
	t.Parallel()
	e := userServer(t, true)
	h := httptest.NewServer(e.authHandler())
	t.Cleanup(h.Close)
	e.create("normal", "pw")
	tok := e.login(200, "normal", "pw", "d").AccessToken
	for _, x := range []struct {
		status             int
		methode, pfad, tok string
	}{
		{401, "POST", "/Ldap/TestServerBind", ""}, {403, "POST", "/ldap/testserverbind", tok}, {405, "GET", "/Ldap/TestServerBind", e.admin},
		{200, "GET", "/sso/OID/GetNames", ""}, {403, "GET", "/sso/OID/Get", tok}, {200, "GET", "/SSO/oid/get", e.admin}, {404, "GET", "/anderes", e.admin},
	} {
		if st, _, b := call(t, h, x.methode, x.pfad, x.tok, ""); st != x.status {
			t.Errorf("%s: %d statt %d: %s", x.pfad, st, x.status, b)
		}
	}
	// Karten gelten nur für die Wiedergabe
	d, err := e.Store.DeviceByToken(t.Context(), e.admin)
	if err != nil {
		t.Fatal(err)
	}
	karte, _, err := e.newTicket(t.Context(), dto.NewID(), d.UserID, Identity{Row: d})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range [][2]string{{"GET", "/sso/OID/Get"}, {"POST", "/sso/OID/Add/neu"}, {"GET", "/sso/OID/links/" + d.UserID.String()}, {"POST", "/Ldap/TestServerBind"}} {
		if st, _, b := call(t, h, x[0], x[1]+"?ApiKey="+karte, "", "{}"); st != 401 {
			t.Errorf("Karte %s: %d %s", x[1], st, b)
		}
	}
	n := config.Clone(e.Config.Network())
	n.EnableRemoteAccess, n.KnownProxies = false, dto.List[string]{"127.0.0.1"}
	e.Net.Update(n)
	q, _ := http.NewRequestWithContext(t.Context(), "GET", h.URL+"/sso/OID/GetNames", nil)
	q.Header.Set("X-Forwarded-For", "203.0.113.5")
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	if a.StatusCode != 503 {
		t.Errorf("Fernzugriff trotz Verbot: %d", a.StatusCode)
	}

	l := e.authTasks()
	if len(l) != 2 || l[0].Key != "LdapProfileImageSync" || dto.MD5ID(l[0].Class) != dto.MD5ID("Jellyfin.Plugin.LDAP_Auth.LdapProfileImageSyncTask") || *l[0].Triggers[0].IntervalTicks != dto.Ticks(24*time.Hour) {
		t.Errorf("%+v", l)
	}
	for _, x := range l {
		if err := x.Run(t.Context(), func(float64) {}); err != nil {
			t.Error(x.Key, err)
		}
	}
}
