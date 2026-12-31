package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// testServer startet einen Server mit der Referenzdatenbank eines echten Jellyfin 12.4 (Benutzer „admin“). aendern ergänzt Dienste vor dem Aufbau der Wege.
func testServer(t testing.TB, aendern ...func(*Deps)) (*Server, *httptest.Server) {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Data(), 0o755); err != nil {
		t.Fatal(err)
	}
	datei := filepath.Join(p.Data(), "jellyfin.db")
	if err := os.WriteFile(datei, b, 0o644); err != nil {
		t.Fatal(err)
	}
	k, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), datei)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	log := slog.New(slog.DiscardHandler)
	n := config.Clone(k.Network())
	n.EnableRemoteAccess = true
	deps := Deps{Config: k, Store: store.New(x, store.Paths{Data: p.Data(), Metadata: p.Metadata()}), Net: network.New(n, "", log), Bus: &event.Bus{}, Log: log}
	for _, f := range aendern {
		f(&deps)
	}
	s, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	return s, h
}

// token meldet den Benutzer der Referenzdatenbank an einem Testgerät an.
func token(t testing.TB, s *Server) (string, *store.User) {
	t.Helper()
	l, err := s.Store.Users(t.Context())
	if err != nil || len(l) == 0 {
		t.Fatal(err)
	}
	d := &store.Device{UserID: l[0].ID, AccessToken: dto.NewID().String(), AppName: "Test", AppVersion: "1", DeviceName: "Test", DeviceID: "test", DateCreated: dto.Now(), DateModified: dto.Now(), LastActivity: dto.Now()}
	if err := s.Store.SaveDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	return d.AccessToken, l[0]
}

// call schickt eine Anfrage und liefert Status, Kopfzeilen und Antwort.
func call(t testing.TB, h *httptest.Server, methode, pfad, token, body string) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), methode, h.URL+pfad, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", `MediaBrowser Client="Test", Device="Test", DeviceId="test", Version="1", Token="`+token+`"`)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	a, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	if err != nil {
		t.Fatal(err)
	}
	return a.StatusCode, a.Header, b
}

func TestWege(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	werte := func(r ContractRoute) string { // jeder Platzhalter bekommt einen eindeutigen Wert
		return platzhalter.ReplaceAllStringFunc(r.Path, func(p string) string { return "x" + strings.Trim(p, "{}") + "x" })
	}
	for _, l := range [][]ContractRoute{contract, legacy} {
		for _, r := range l {
			for _, p := range []string{werte(r), strings.ToUpper(werte(r)), werte(r) + "/"} {
				g, m, status := s.routes.lookup(r.Method, p)
				if g == nil {
					t.Errorf("%s %s: %d", r.Method, p, status)
					continue
				}
				if g.Path != r.Path {
					t.Errorf("%s %s landet bei %s", r.Method, p, g.Path)
				}
				for k, v := range m {
					if !strings.EqualFold(v, "x"+k+"x") {
						t.Errorf("%s: %s = %s", r.Path, k, v)
					}
				}
			}
		}
	}
	for _, x := range []struct{ methode, pfad, weg string }{
		{"GET", "/Items/Root", "/Items/Root"},
		{"GET", "/items/latest", "/Items/Latest"},
		{"GET", "/Videos/abc/stream.mkv", "/Videos/{itemId}/stream.{container}"},
		{"GET", "/videos/abc/hls1/main/0.mp4", "/Videos/{itemId}/hls1/{playlistId}/{segmentId}.{container}"},
		{"GET", "/Videos/a/b/Subtitles/3/0/Stream.vtt", "/Videos/{routeItemId}/{routeMediaSourceId}/Subtitles/{routeIndex}/{routeStartPositionTicks}/Stream.{routeFormat}"},
		{"GET", "/Artists/AC%2FDC", "/Artists/{name}"},
		{"GET", "/System/Configuration/branding", "/System/Configuration/{key}"},
		{"POST", "/System/Configuration/branding", "/System/Configuration/Branding"},
	} {
		if r, _, _ := s.routes.lookup(x.methode, x.pfad); r == nil || r.Path != x.weg {
			t.Errorf("%s: %+v", x.pfad, r)
		}
	}
	if _, _, st := s.routes.lookup("PUT", "/Items/Root"); st != 405 {
		t.Error("falsche Methode:", st)
	}
}

func TestZugriff(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	k := config.Clone(s.Config.Server())
	k.IsStartupWizardCompleted, k.EnableLegacyAuthorization = true, true
	if err := s.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	tok, admin := token(t, s)
	status := func(regeln []string, tok string) int {
		s.routes = &node{}
		_ = s.routes.add(&route{ContractRoute: ContractRoute{"GET", "/x", "x", regeln}, handle: func(c *Ctx) error { return c.NoContent() }})
		st, _, _ := call(t, h, "GET", "/x", tok, "")
		return st
	}
	alle := []string{"RequiresElevation", "DefaultAuthorization", "CollectionManagement", "Download", "FirstTimeSetupOrDefault", "FirstTimeSetupOrElevated", "FirstTimeSetupOrIgnoreParentalControl", "IgnoreParentalControl", "LiveTvAccess", "LiveTvManagement", "SubtitleManagement", "LyricManagement"}
	for _, r := range alle {
		if st := status([]string{r}, tok); st != 204 {
			t.Errorf("Administrator, %s: %d", r, st)
		}
		if st := status([]string{r}, ""); st != 401 {
			t.Errorf("ohne Token, %s: %d", r, st)
		}
		if st := status([]string{r}, "falsch"); st != 401 {
			t.Errorf("falsches Token, %s: %d", r, st)
		}
	}
	if st := status(nil, "falsch"); st != 204 {
		t.Errorf("offener Weg: %d", st)
	}
	if st := status([]string{"LocalAccessOrRequiresElevation"}, ""); st != 204 {
		t.Errorf("Heimnetz: %d", st)
	}
	admin.Policy.IsAdministrator = false
	if err := s.Store.SaveUser(t.Context(), admin); err != nil {
		t.Fatal(err)
	}
	erlaubt := map[string]bool{"DefaultAuthorization": true, "Download": true, "FirstTimeSetupOrDefault": true, "FirstTimeSetupOrIgnoreParentalControl": true, "IgnoreParentalControl": true, "LiveTvAccess": true,
		"LiveTvManagement": admin.Policy.EnableLiveTvManagement}
	for _, r := range alle {
		want := 403
		if erlaubt[r] {
			want = 204
		}
		if st := status([]string{r}, tok); st != want {
			t.Errorf("Benutzer, %s: %d", r, st)
		}
	}
	admin.Policy.IsDisabled = true
	_ = s.Store.SaveUser(t.Context(), admin)
	if st := status([]string{"DefaultAuthorization"}, tok); st != 401 {
		t.Errorf("gesperrt: %d", st)
	}
	schluessel, err := s.Store.CreateAPIKey(t.Context(), "Skript")
	if err != nil {
		t.Fatal(err)
	}
	if st := status([]string{"RequiresElevation"}, schluessel); st != 204 {
		t.Errorf("API-Schlüssel: %d", st)
	}
	for _, q := range []string{"ApiKey", "apikey", "api_key"} {
		if st, _, _ := call(t, h, "GET", "/x?"+q+"="+schluessel, "", ""); st != 204 {
			t.Errorf("Schlüssel in der Abfrage (%s): %d", q, st)
		}
	}
	k = config.Clone(k)
	k.EnableLegacyAuthorization = false
	_ = s.Config.Save("system", k)
	if st, _, _ := call(t, h, "GET", "/x?api_key="+schluessel, "", ""); st != 401 {
		t.Errorf("alter Name trotz Abschaltung: %d", st)
	}
}

// Demnächst laufende Folgen nennt der Server nur aus freigegebenen Bibliotheken, auch über den Ordner der Serie.
func TestUpcomingNeedsAccess(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	if _, err := e.Store.DB.Exec(t.Context(), `UPDATE "BaseItems" SET "PremiereDate" = ? WHERE "Type" LIKE '%Episode'`, dto.At(time.Now().AddDate(0, 0, 5))); err != nil {
		t.Fatal(err)
	}
	l, _, err := e.Store.Find(t.Context(), &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindSeries}}, store.Load{})
	if err != nil {
		t.Fatal(err)
	}
	found := func(tok string) (n int) {
		for _, x := range l {
			var r dto.BaseItemDtoQueryResult
			e.soll(200, "GET", "/Shows/Upcoming?parentId="+x.ID.String(), tok, "", &r)
			n += len(r.Items)
		}
		return n
	}
	all, _ := e.als("alles", nil)
	none, _ := e.als("nichts", func(u *store.User) { u.Policy.EnableAllFolders = false })
	if a, b := found(all), found(none); a == 0 || b != 0 {
		t.Errorf("%d Folgen mit, %d ohne Freigabe", a, b)
	}
}

func TestParameter(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	var got []any
	s.routes = &node{}
	_ = s.routes.add(&route{ContractRoute: ContractRoute{"GET", "/x/{itemId}", "x", nil}, handle: func(c *Ctx) error {
		got = []any{c.ID("itemId").String(), dto.V(c.Int("limit")), dto.V(c.Bool("isHd")), c.List("fields"), c.Pipe("genres"), Enums[dto.ImageType](c, "types"), c.Options("streamOptions")["a"]}
		if t := c.Time("date"); t != nil {
			got = append(got, t.Format("2006-01-02T15:04:05Z07:00"))
		}
		return c.JSON(dto.NameIdPair{Name: "a", Id: "b"})
	}})
	const id = "a656b907-eb3a-7353-2e40-e44b968d0225"
	st, kopf, b := call(t, h, "GET", "/X/"+id+"?LIMIT=5&ishd=True&Fields=a,b,&genres=x|y,z&types=primary,quatsch,2&streamOptions[a]=1&date=20260102030405", "", "")
	j, _ := json.Marshal(got)
	if want := `["a656b907eb3a73532e40e44b968d0225",5,true,["a","b"],["x","y,z"],["Primary","Backdrop"],"1","2026-01-02T03:04:05Z"]`; st != 200 || string(j) != want {
		t.Errorf("%d %s", st, j)
	}
	if string(b) != `{"Name":"a","Id":"b"}` && string(b) != `{"Id":"b","Name":"a"}` || kopf.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("%s %v", b, kopf)
	}
	for _, p := range []string{"/x/abc", "/x/" + id + "?limit=a", "/x/" + id + "?ishd=vielleicht"} {
		if st, _, b := call(t, h, "GET", p, "", ""); st != 400 || !strings.Contains(string(b), "is not valid") {
			t.Errorf("%s: %d %s", p, st, b)
		}
	}
	if st, _, _ := call(t, h, "GET", "/x/"+id+"?limit=&ishd=", "", ""); st != 200 {
		t.Errorf("leere Werte: %d", st)
	}
	call(t, h, "GET", "/x/"+id+"?limit%3D7%26ishd%3Dtrue", "", "") // ganz kodierte Abfrage
	if got[1] != 7 || got[2] != true {
		t.Errorf("kodierte Abfrage: %v", got)
	}
}

func TestBasisPfad(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	n := config.Clone(s.Config.Network())
	n.BaseUrl = "/jelly"
	if err := s.Config.Save("network", n); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]int{"/jelly/health": 200, "/JELLY/health": 200, "/health": 302, "/": 302, "/jellyfish/health": 302} {
		if st, _, _ := call(t, h, "GET", p, "", ""); st != want {
			t.Errorf("%s: %d", p, st)
		}
	}
}

func TestAuthParts(t *testing.T) {
	t.Parallel()
	m := authParts(`Client="Jellyfin Web", Device="a,b=c", DeviceId=xyz, Version="1%2B2", Token=""`)
	if m["Client"] != "Jellyfin Web" || m["Device"] != "a,b=c" || m["DeviceId"] != "xyz" || m["Version"] != "1+2" || m["Token"] != "" {
		t.Errorf("%q", m)
	}
}

// Neben Ausnahmeregeln nennt die Beschreibung auch DefaultAuthorization: offen nur während der Einrichtung, danach zu.
func TestAusnahmeregeln(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	tok, u := token(t, s)
	u.Policy.IsAdministrator = false
	if err := s.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		regel                string
		fertig               bool
		ohne, falsch, nutzer int
	}{
		{"FirstTimeSetupOrElevated", false, 204, 204, 204},
		{"FirstTimeSetupOrDefault", false, 204, 204, 204},
		{"FirstTimeSetupOrIgnoreParentalControl", false, 204, 204, 204},
		{"FirstTimeSetupOrElevated", true, 401, 401, 403},
		{"FirstTimeSetupOrDefault", true, 401, 401, 204},
		{"FirstTimeSetupOrIgnoreParentalControl", true, 401, 401, 204},
		{"IgnoreParentalControl", false, 401, 401, 204},
		{"IgnoreParentalControl", true, 401, 401, 204},
		{"Download", false, 401, 401, 204},
		{"RequiresElevation", false, 401, 401, 403},
	} {
		k := config.Clone(s.Config.Server())
		k.IsStartupWizardCompleted = x.fertig
		if err := s.Config.Save("system", k); err != nil {
			t.Fatal(err)
		}
		s.routes = &node{}
		_ = s.routes.add(&route{ContractRoute: ContractRoute{"GET", "/x", "x", []string{"DefaultAuthorization", x.regel}}, handle: func(c *Ctx) error { return c.NoContent() }})
		for wer, w := range map[string]int{"": x.ohne, "falsch": x.falsch, tok: x.nutzer} {
			if st, _, _ := call(t, h, "GET", "/x", wer, ""); st != w {
				t.Errorf("%s, Einrichtung fertig=%v, angemeldet=%v: %d statt %d", x.regel, x.fertig, wer == tok, st, w)
			}
		}
	}
	for _, r := range contract {
		if slices.Contains(r.Rules, "DefaultAuthorization") && slices.ContainsFunc(r.Rules, exempt) && len(r.Rules) != 2 {
			t.Errorf("%s %s: unerwartete Regeln %v", r.Method, r.Path, r.Rules)
		}
	}
}
