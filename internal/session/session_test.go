package session

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Einträge aus store/testdata/referenz.db
var (
	fightClub  = dto.MustID("32a08435ec01645acea82d8142ce71d1")
	inception  = dto.MustID("2a64279848912db4d6b2331bbd816ec5")
	inception2 = dto.MustID("40ce32fc43b107d95701bc98c2f2f99d") // andere Fassung
	matrix     = dto.MustID("a880997dea1f94465483952e80ee310b")
	filme      = dto.MustID("7a2175bccb1f1a94152cbd2b2bae8f6d")
	filmordner = dto.MustID("66d26d774d88a81715b889c184b69007")
	serien     = dto.MustID("43cfe12fe7d9d8d21251e0964e0232e2")
	breaking   = dto.MustID("2a34b3e06ee118fa816641f4932b37ff")
	specials   = dto.MustID("86ae0c5b06d75d67853b867d47b357fd")
	folge1x01  = dto.MustID("6aef81ecb2e7dc25c117d2a02617d167")
	folge1x02  = dto.MustID("fdf4ed685bee31ffb0ef8783d4ec55cf")
	album      = dto.MustID("1962e78070f562dd695e43a826422e44")
	lied1      = dto.MustID("b40241743b553f5916a5734b9ea58fe7")
	rock       = dto.MustID("56fb6975193af0b35d4dc8edf77a419d")
	kuenstler  = dto.MustID("80dfeb6ae06caeca571f5df992783f6c")
)

type umgebung struct {
	*Manager
	t     testing.TB
	admin *store.User
	mu    sync.Mutex
	ev    []any
}

// neu legt einen Manager auf der Referenzdatenbank an. Der erste Teil von aendern ändert die Einstellungen.
func neu(t testing.TB, k func(*dto.ServerConfiguration), aendern ...func(*Deps)) *umgebung {
	t.Helper()
	d := t.TempDir()
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	datei := filepath.Join(d, "jellyfin.db")
	if err := os.WriteFile(datei, b, 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), datei)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	if k != nil {
		n := config.Clone(c.Server())
		k(n)
		if err := c.Save("system", n); err != nil {
			t.Fatal(err)
		}
	}
	e := &umgebung{t: t}
	deps := Deps{Config: c, Store: store.New(x, store.Paths{Data: p.Program, Metadata: p.Metadata()}), Bus: &event.Bus{}, ServerID: "server", Log: slog.New(slog.DiscardHandler)}
	for _, f := range aendern {
		f(&deps)
	}
	e.Manager = New(deps)
	t.Cleanup(e.Close)
	event.On(e.Bus, func(x event.Playback) { e.merke(x) })
	event.On(e.Bus, func(x event.SessionChanged) { e.merke(x) })
	l, err := e.Store.Users(t.Context())
	if err != nil || len(l) != 1 {
		t.Fatal(len(l), err)
	}
	e.admin = l[0]
	return e
}

func (e *umgebung) merke(x any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ev = append(e.ev, x)
}

func (e *umgebung) stopps() (l []event.Playback) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, x := range e.ev {
		if p, ok := x.(event.Playback); ok && p.Kind == event.PlaybackStopped {
			l = append(l, p)
		}
	}
	return l
}

func (e *umgebung) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *umgebung) will(err, soll error) {
	e.t.Helper()
	if !errors.Is(err, soll) {
		e.t.Errorf("Fehler %v, erwartet %v", err, soll)
	}
}

// benutzer legt einen Benutzer ohne besondere Rechte an.
func (e *umgebung) benutzer(name string, f func(*store.User)) *store.User {
	e.t.Helper()
	u := store.NewUser(name)
	if f != nil {
		f(u)
	}
	e.ok(e.Store.AddUser(e.t.Context(), u))
	return u
}

func (e *umgebung) sitzung(geraet string, u *store.User) string {
	e.t.Helper()
	id, err := e.Activity(e.t.Context(), Info{"Test", "1", geraet, "Gerät " + geraet, "127.0.0.1", ""}, u)
	e.ok(err)
	return id
}

func (e *umgebung) eintrag(id dto.ID) *store.Item {
	e.t.Helper()
	i, err := e.Store.Item(e.t.Context(), id)
	if err != nil || i == nil {
		e.t.Fatal("Eintrag fehlt:", id, err)
	}
	return i
}

func (e *umgebung) stand(u *store.User, id dto.ID) *store.UserData {
	e.t.Helper()
	d, err := e.Store.UserData(e.t.Context(), u.ID, e.eintrag(id))
	e.ok(err)
	return d
}

// horcher ist eine Verbindung ohne Netz.
type horcher struct {
	e *umgebung
	c *conn
}

func (e *umgebung) horche(id string, u *store.User) *horcher {
	e.t.Helper()
	c := &conn{m: e.Manager, out: make(chan []byte, queueSize), quit: make(chan struct{}), done: make(chan struct{}), last: time.Now(), alive: time.Now()}
	if u != nil {
		c.user = u.ID
	}
	go func() { <-c.quit; close(c.done) }()
	if !e.attach(c, e.find(id)) {
		e.t.Fatal("Sitzung ist beendet")
	}
	return &horcher{e, c}
}

type nachricht struct {
	MessageId   string
	MessageType dto.SessionMessageType
	Data        json.RawMessage
}

func (n nachricht) lies(t testing.TB, ziel any) {
	t.Helper()
	if err := json.Unmarshal(n.Data, ziel); err != nil {
		t.Fatalf("%s: %v", n.Data, err)
	}
}

// naechste liefert die nächste Nachricht der Art t und übergeht andere.
func (h *horcher) naechste(t dto.SessionMessageType) nachricht {
	h.e.t.Helper()
	ende := time.After(10 * time.Second)
	for {
		select {
		case b := <-h.c.out:
			var n nachricht
			if err := json.Unmarshal(b, &n); err != nil {
				h.e.t.Fatalf("%s: %v", b, err)
			}
			if n.MessageType == t {
				return n
			}
		case <-ende:
			h.e.t.Fatalf("keine Nachricht %s", t)
		}
	}
}

// jede wartet auf je eine Nachricht dieser Arten, gleich in welcher Reihenfolge.
func (h *horcher) jede(arten ...dto.SessionMessageType) map[dto.SessionMessageType]nachricht {
	h.e.t.Helper()
	da := map[dto.SessionMessageType]nachricht{}
	for ende := time.After(10 * time.Second); len(da) < len(arten); {
		select {
		case b := <-h.c.out:
			var n nachricht
			if err := json.Unmarshal(b, &n); err != nil {
				h.e.t.Fatalf("%s: %v", b, err)
			}
			if slices.Contains(arten, n.MessageType) {
				da[n.MessageType] = n
			}
		case <-ende:
			h.e.t.Fatalf("nur %d von %v", len(da), arten)
		}
	}
	return da
}

func (h *horcher) leer(t dto.SessionMessageType) {
	h.e.t.Helper()
	for len(h.c.out) > 0 {
		if b := <-h.c.out; strings.Contains(string(b), `"MessageType":"`+string(t)+`"`) {
			h.e.t.Errorf("unerwartet: %s", b)
		}
	}
}

func TestSessionsAreSeparate(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	anna := e.benutzer("anna", nil)
	a, b := e.sitzung("tv", e.admin), e.sitzung("tv", anna)
	if a == b {
		t.Error("Zwei Benutzer mit derselben Gerätekennung teilen sich eine Sitzung")
	}
	if c := e.sitzung("TV", anna); c != b {
		t.Error("Groß- und Kleinschreibung der Gerätekennung zählt")
	}
	l, err := e.Sessions(t.Context(), Filter{User: anna})
	e.ok(err)
	if len(l) != 1 || l[0].UserId != anna.ID || l[0].DeviceName != "Gerät TV" || !l[0].IsActive {
		t.Errorf("Anna sieht %+v", l)
	}
	if l, err = e.Sessions(t.Context(), Filter{User: e.admin}); err != nil || len(l) != 2 {
		t.Errorf("Admin sieht %d Sitzungen, %v", len(l), err)
	}
	if _, err := e.Activity(t.Context(), Info{Client: "Test", Version: "1"}, anna); !errors.Is(err, ErrInvalid) {
		t.Error("ohne Gerätekennung:", err)
	}
}

func TestSessionLimit(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	erste := e.sitzung("immer-an", e.admin)
	h := e.horche(erste, e.admin)
	for i := range maxSessions + 5 {
		e.sitzung("g"+strings.Repeat("x", i), e.admin)
	}
	l, err := e.Sessions(t.Context(), Filter{User: e.admin})
	e.ok(err)
	if len(l) != maxSessions || !slices.ContainsFunc(l, func(s dto.SessionInfoDto) bool { return s.Id == erste }) {
		t.Errorf("%d Sitzungen", len(l))
	}
	select {
	case <-h.c.quit:
		t.Error("verbundene Sitzung wurde verdrängt")
	default:
	}
}

func TestLogin(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	voll := Info{"App", "1.0", "geraet", "Name", "127.0.0.1", ""}
	for name, f := range map[string]func(*Info){"Client": func(i *Info) { i.Client = "" }, "Version": func(i *Info) { i.Version = "" }, "DeviceID": func(i *Info) { i.DeviceID = "" },
		"Device": func(i *Info) { i.Device = "" }, "zu lang": func(i *Info) { i.Device = strings.Repeat("x", maxField+1) }} {
		i := voll
		f(&i)
		if _, err := e.Login(t.Context(), e.admin, i); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r1, err := e.Login(t.Context(), e.admin, voll)
	e.ok(err)
	if r1.SessionInfo == nil || r1.SessionInfo.UserId != e.admin.ID || len(r1.AccessToken) != 32 {
		t.Fatalf("%+v", r1)
	}
	r2, err := e.Login(t.Context(), e.admin, voll)
	e.ok(err)
	if d, _ := e.Store.DeviceByToken(t.Context(), r1.AccessToken); d != nil {
		t.Error("altes Token desselben Geräts gilt noch")
	}
	voll.DeviceID = "zweites"
	r3, err := e.Login(t.Context(), e.admin, voll)
	e.ok(err)
	e.ok(e.RevokeUser(t.Context(), e.admin.ID, r3.AccessToken))
	if d, _ := e.Store.DeviceByToken(t.Context(), r2.AccessToken); d != nil {
		t.Error("RevokeUser lässt ein Token übrig")
	}
	if d, _ := e.Store.DeviceByToken(t.Context(), r3.AccessToken); d == nil {
		t.Error("RevokeUser löscht das ausgenommene Token")
	}
	e.ok(e.LogoutToken(t.Context(), r3.AccessToken))
	if _, da := e.Get(r3.SessionInfo.Id); da {
		t.Error("Sitzung lebt nach der Abmeldung weiter")
	}
}

func TestLoginLimits(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	u := e.benutzer("kind", func(u *store.User) {
		u.Policy.EnableAllDevices, u.Policy.EnabledDevices, u.Policy.MaxActiveSessions = false, []string{"TV", "Tablet"}, 1
	})
	i := Info{"App", "1.0", "fremd", "Name", "127.0.0.1", ""}
	_, err := e.Login(t.Context(), u, i)
	e.will(err, ErrDeviceDenied)
	i.DeviceID = "tv"
	r, err := e.Login(t.Context(), u, i)
	e.ok(err)
	i.DeviceID = "tablet"
	_, err = e.Login(t.Context(), u, i)
	e.will(err, ErrTooManySessions)
	e.EndSession(r.SessionInfo.Id)
	_, err = e.Login(t.Context(), u, i)
	e.ok(err)

	// Programme ohne feste Kennung unterliegen der Gerätefreigabe nicht.
	andere := e.sitzung("browser", nil)
	e.ok(e.ReportCapabilities(t.Context(), andere, andere, &dto.ClientCapabilitiesDto{}))
	if !e.CanAccessDevice(u, "browser") || e.CanAccessDevice(u, "fremd") || e.Capabilities("browser").SupportsPersistentIdentifier || !e.Capabilities("unbekannt").SupportsPersistentIdentifier {
		t.Error("Fähigkeiten zählen nicht")
	}
}

// Eine abgemeldete Gerätekennung sagt nichts über die Sitzungen anderer Benutzer.
func TestLogoutKeepsOthers(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	i := Info{"App", "1.0", "tv", "Name", "127.0.0.1", ""}
	anna := e.benutzer("anna", nil)
	a, err := e.Login(t.Context(), anna, i)
	e.ok(err)
	b, err := e.Login(t.Context(), e.admin, i)
	e.ok(err)
	e.ok(e.LogoutToken(t.Context(), a.AccessToken))
	if _, da := e.Get(b.SessionInfo.Id); !da {
		t.Error("fremde Sitzung beendet")
	}
}

// DeviceAccessHostTests
func TestDevicesAreCheckedAfterPolicyChange(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	u := e.benutzer("anna", nil)
	tv, err := e.Login(t.Context(), u, Info{"App", "1.0", "tv", "TV", "", ""})
	e.ok(err)
	tab, err := e.Login(t.Context(), u, Info{"App", "1.0", "tablet", "Tablet", "", ""})
	e.ok(err)
	h := e.horche(tv.SessionInfo.Id, u)
	u.Policy.EnableAllDevices, u.Policy.EnabledDevices = false, []string{"TV"}
	e.Bus.Publish(event.UserChanged{User: u, Policy: true})
	var d dto.UserDto
	h.naechste(dto.SessionMessageTypeUserUpdated).lies(t, &d)
	if d.Id != u.ID || d.Name != "anna" || d.Policy == nil {
		t.Errorf("UserUpdated: %+v", d)
	}
	bis(t, func() bool { x, _ := e.Store.DeviceByToken(t.Context(), tab.AccessToken); return x == nil })
	if x, _ := e.Store.DeviceByToken(t.Context(), tv.AccessToken); x == nil {
		t.Error("freigegebenes Gerät abgemeldet")
	}
}

func bis(t testing.TB, f func() bool) {
	t.Helper()
	for range 1000 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("tritt nicht ein")
}

func TestDeviceName(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	id := e.sitzung("tv", e.admin)
	e.ok(e.SetDeviceName(t.Context(), "tv", "Wohnzimmer"))
	e.sitzung("tv", e.admin)
	if s, _ := e.Get(id); s.DeviceName != "Wohnzimmer" || !s.HasCustomDeviceName {
		t.Errorf("%q", s.DeviceName)
	}
	e.ok(e.SetDeviceName(t.Context(), "tv", ""))
	e.sitzung("tv", e.admin)
	if s, _ := e.Get(id); s.DeviceName != "Gerät tv" || s.HasCustomDeviceName {
		t.Errorf("%q", s.DeviceName)
	}
}

func TestShutdown(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	h := e.horche(e.sitzung("tv", e.admin), e.admin)
	e.Shutdown(true)
	h.naechste(dto.SessionMessageTypeServerRestarting)
	<-h.c.done
	if h.c.code != websocket.StatusNormalClosure {
		t.Error(h.c.code)
	}
	if _, err := e.Activity(t.Context(), Info{"Test", "1", "tv", "TV", "", ""}, e.admin); err == nil {
		t.Error("Sitzung nach dem Ende")
	}
	e.Close()
}

func blase(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, f)
}
