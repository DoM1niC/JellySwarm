package api

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func viewerServer(t *testing.T) (*systemEnv, string, *store.User) {
	t.Helper()
	e := systemServer(t, func(d *Deps) {
		s, err := stats.New(t.Context(), d.Config, d.Store, d.Bus, d.Log)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		d.Stats = s
		d.Present = &present.Service{Config: d.Config, Store: d.Store, ServerID: "server", Log: d.Log}
	})
	u := store.NewUser("zuschauer")
	u.Policy.EnableAllFolders = false
	if err := e.Store.AddUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	d := &store.Device{UserID: u.ID, AccessToken: dto.NewID().String(), AppName: "Test", AppVersion: "1", DeviceName: "Test", DeviceID: "gast", DateCreated: dto.Now(), DateModified: dto.Now(), LastActivity: dto.Now()}
	if err := e.Store.SaveDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	return e, d.AccessToken, u
}

type newsAnswer struct {
	Library, Added newsCounts
	Previous       *newsCounts
	Days           []newsDay
}

func TestNews(t *testing.T) {
	t.Parallel()
	e, guest, _ := viewerServer(t)
	var all, none newsAnswer
	e.do(200, "GET", "/Instant/News?days=0", e.tok, "", &all)
	if all.Library.Movies == 0 || all.Library.Episodes == 0 || all.Library.Series == 0 || all.Added != all.Library || all.Previous != nil || len(all.Days) == 0 {
		t.Errorf("%+v", all)
	}
	var sum newsCounts
	last := ""
	for _, d := range all.Days {
		if d.Date <= last {
			t.Error("Tage nicht in Folge", d.Date, last)
		}
		last = d.Date
		sum.Movies, sum.Episodes, sum.Songs = sum.Movies+d.Counts.Movies, sum.Episodes+d.Counts.Episodes, sum.Songs+d.Counts.Songs
	}
	if sum.Movies != all.Library.Movies || sum.Episodes != all.Library.Episodes || sum.Songs != all.Library.Songs {
		t.Errorf("%+v gegen %+v", sum, all.Library)
	}
	if e.do(200, "GET", "/Instant/News", guest, "", &none); none.Library != (newsCounts{}) || none.Previous == nil {
		t.Errorf("ohne Bibliotheken: %+v", none)
	}
	var l struct {
		Items            []newsEntry
		TotalRecordCount int
	}
	e.do(200, "GET", "/Instant/News/Items?days=0&kind=movies&limit=2", e.tok, "", &l)
	if l.TotalRecordCount != all.Library.Movies || len(l.Items) != min(2, all.Library.Movies) || l.Items[0].Item.Type != dto.BaseItemKindMovie {
		t.Errorf("%+v", l)
	}
	e.do(200, "GET", "/Instant/News/Items?days=0&kind=series", e.tok, "", &l)
	n := 0
	for _, x := range l.Items {
		if n += x.Count; x.Item.Type != dto.BaseItemKindSeries {
			t.Error(x.Item.Type)
		}
	}
	if n != all.Library.Episodes {
		t.Errorf("%d Folgen statt %d", n, all.Library.Episodes)
	}
	if e.do(200, "GET", "/Instant/News/Items?days=0", guest, "", &l); len(l.Items) != 0 || l.TotalRecordCount != 0 {
		t.Errorf("%+v", l)
	}
}

func TestMyStats(t *testing.T) {
	t.Parallel()
	e, guest, u := viewerServer(t)
	for _, p := range []string{"/Instant/Me/Stats", "/Instant/Me/History", "/Instant/News", "/Instant/News/Items", "/Instant/Popular"} {
		if st, _, _ := call(t, e.h, "GET", p, "", ""); st != 401 {
			t.Error(p, "ohne Anmeldung", st)
		}
	}
	f := store.NewQuery(nil)
	f.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
	films, _, err := e.Store.Find(t.Context(), f, store.Load{})
	if err != nil || len(films) == 0 {
		t.Fatal(err)
	}
	other, now := dto.NewID(), time.Now()
	save := func(user, item dto.ID, name string, ago time.Duration) {
		p := &store.Playback{ID: dto.NewID(), UserID: user, ItemID: item, Kind: dto.BaseItemKindMovie, Name: name, Started: dto.At(now.Add(-ago)), Ended: dto.At(now), Seconds: 600, PositionTicks: 9, RunTimeTicks: 10, Completed: true, Method: "DirectPlay", Source: "live"}
		if err := e.Store.SavePlaybacks(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	save(u.ID, films[0].ID, films[0].Name, 0)
	save(u.ID, films[0].ID, films[0].Name, 24*time.Hour)
	save(u.ID, films[0].ID, films[0].Name, 72*time.Hour)
	save(other, films[0].ID, films[0].Name, time.Hour)
	save(other, dto.NewID(), "Geheim", time.Hour)
	var m struct {
		Overview struct {
			Totals   struct{ Plays, Viewers int }
			UserRows []any
		}
		Streak   int
		Recorded bool
	}
	b := e.do(200, "GET", "/Instant/Me/Stats?timeZone=UTC&userId="+other.String(), guest, "", &m)
	if m.Overview.Totals.Plays != 3 || m.Streak != 2 || !m.Recorded || strings.Contains(b, "Geheim") || strings.Contains(b, other.String()) || len(m.Overview.UserRows) != 0 {
		t.Errorf("%+v %s", m, b)
	}
	var h struct {
		Items            []struct{ Name string }
		TotalRecordCount int
	}
	if b = e.do(200, "GET", "/Instant/Me/History?limit=2&userId="+other.String(), guest, "", &h); h.TotalRecordCount != 3 || len(h.Items) != 2 || strings.Contains(b, "Geheim") {
		t.Errorf("%s", b)
	}
	var p []dto.BaseItemDto
	if b = e.do(200, "GET", "/Instant/Popular", e.tok, "", &p); len(p) != 1 || p[0].Id != films[0].ID || strings.Contains(b, "Geheim") {
		t.Errorf("%+v", p)
	}
	if e.do(200, "GET", "/Instant/Popular", guest, "", &p); len(p) != 0 {
		t.Errorf("gesperrte Titel: %+v", p)
	}
}

func TestDisplayNames(t *testing.T) {
	t.Parallel()
	e, guest, u := viewerServer(t)
	path := "/Instant/Users/" + u.ID.String() + "/DisplayName"
	e.do(403, "POST", path, guest, `{"DisplayName":"Ich"}`)
	a := e.accounts()
	name := func() string {
		var d dto.UserDto
		e.do(200, "GET", "/Users/"+u.ID.String(), e.tok, "", &d)
		if d.Name != "zuschauer" {
			t.Error("der Name zum Anmelden ändert sich", d.Name)
		}
		return d.DisplayName
	}
	if n := name(); n != "" {
		t.Error(n)
	}
	if err := a.SetDisplayName(t.Context(), u.ID, "Aus LDAP"); err != nil || name() != "Aus LDAP" {
		t.Error(err, name())
	}
	e.do(204, "POST", path, e.tok, `{"DisplayName":" Von Hand "}`)
	if err := a.SetDisplayName(t.Context(), u.ID, "Aus LDAP"); err != nil || name() != "Von Hand" {
		t.Error(err, name())
	}
	e.do(204, "POST", path, e.tok, `{"DisplayName":""}`)
	if n := name(); n != "" {
		t.Error(n)
	}
	if err := a.SetDisplayName(t.Context(), u.ID, "Wieder LDAP"); err != nil || name() != "Wieder LDAP" {
		t.Error(err, name())
	}
	e.do(400, "POST", path, e.tok, `{"DisplayName":"`+strings.Repeat("x", 101)+`"}`)
	e.do(404, "POST", "/Instant/Users/"+dto.NewID().String()+"/DisplayName", e.tok, `{"DisplayName":"x"}`)
	if b := e.do(200, "GET", "/Users/Public", "", ""); strings.Contains(b, "LDAP") {
		t.Error("voller Name vor der Anmeldung:", b)
	}
}

func TestApp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := systemServer(t, func(d *Deps) { d.Config.App = dir })
	const firefox = "Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0"
	home := func() string {
		_, h, _ := hole(t, e, "GET", "/", "User-Agent", firefox)
		return h.Get("Location")
	}
	if home() != "web/" {
		t.Error("ohne Dateien bleibt es bei der bisherigen Oberfläche")
	}
	for n, b := range map[string]string{"index.html": "<!doctype html>Neu", "assets/x-1a2b.js": "1", "manifest.webmanifest": "{}"} {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if home() != "web/" {
		t.Error("die Einrichtung läuft in der Oberfläche des Originals")
	}
	k := e.Config.Server()
	wizard := *k
	wizard.IsStartupWizardCompleted = true
	if err := e.Config.Save("system", &wizard); err != nil {
		t.Fatal(err)
	}
	if home() != "app/" {
		t.Error("ohne Wahl gilt die eigene Oberfläche:", home())
	}
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"classic"}`)
	if home() != "web/" {
		t.Error("gewählt ist die gewohnte:", home())
	}
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"app"}`)
	for p, want := range map[string]string{"/web/": "../app/", "/web/index.html": "../app/", "/web/?x=1": "../app/", "/web/?classic=1": "", "/web/index.html?classic=1": "", "/web/config.json": "", "/web/main.js": ""} {
		if _, h, _ := hole(t, e, "GET", p, "User-Agent", firefox); h.Get("Location") != want {
			t.Errorf("%s: %q statt %q", p, h.Get("Location"), want)
		}
	}
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"only"}`)
	for p, want := range map[string]string{"/": "app/", "/web/": "../app/", "/web/?classic=1": "../app/", "/web/index.html?classic=1": "../app/", "/web/main.js": ""} {
		if _, h, _ := hole(t, e, "GET", p, "User-Agent", firefox); h.Get("Location") != want {
			t.Errorf("gesperrt, %s: %q statt %q", p, h.Get("Location"), want)
		}
	}
	if _, h, _ := hole(t, e, "GET", "/web/", "User-Agent", "JellyfinMediaPlayer 1.12.0 (windows-x86_64 10)"); h.Get("Location") != "" {
		t.Error("Apps brauchen die Oberfläche des Originals:", h.Get("Location"))
	}
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"app"}`)
	// Die Apps laden Jellyfin Web vom Server, für sie bleibt alles beim Alten.
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0":                                    "app/",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1":                          "app/",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36":                                                  "app/",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9 Build/AP4A; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/143.0.0.0 Mobile Safari/537.36":                 "web/",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148":                                                    "web/",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)":                                                                         "web/",
		"JellyfinDesktop/2.0.0 (Linux; x86_64) Chrome/134.0.0.0":                                                                                                           "web/",
		"JellyfinMediaPlayer 1.12.0 (windows-x86_64 10)":                                                                                                                   "web/",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; Xbox; Xbox Series X) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0 WebView2 Xbox": "web/",
		"Mozilla/5.0 (Web0S; Linux/SmartTV) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/108.0.5359.211 Safari/537.36 WebAppManager":                                      "web/",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) jellyswarm/1.0.0 Chrome/144.0.0.0 Electron/45.8.2 Safari/537.36":                           "web/",
		"curl/8.17.0": "web/",
		"":            "web/",
	} {
		if _, h, _ := hole(t, e, "GET", "/", "User-Agent", ua); h.Get("Location") != want {
			t.Errorf("%q: %q statt %q", ua, h.Get("Location"), want)
		}
	}
	if _, h, _ := hole(t, e, "HEAD", "/", "User-Agent", firefox); h.Get("Location") != "web/" {
		t.Error("Vorprüfung einer App:", h.Get("Location"))
	}
	for p, want := range map[string]string{"/app/": "no-cache", "/app/index.html": "no-cache", "/app/assets/x-1a2b.js": "public, max-age=31536000, immutable", "/app/manifest.webmanifest": "no-cache"} {
		st, h, _ := call(t, e.h, "GET", p, "", "")
		if st != 200 || h.Get("Cache-Control") != want || !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self' 'wasm-unsafe-eval';") {
			t.Error(p, st, h)
		}
	}
	for _, p := range []string{"/app/fehlt.js", "/app/assets/fehlt.js", "/app/" + url.PathEscape("../config.xml"), "/app/assets/"} {
		if st, h, _ := call(t, e.h, "GET", p, "", ""); st != 404 || strings.Contains(h.Get("Cache-Control"), "immutable") {
			t.Error(p, st, h.Get("Cache-Control"))
		}
	}
	// Linkvorschau: Messenger bekommen Name, Beschreibung und Bild, aber keinen Titel der Mediathek
	page := "<!doctype html><head><title>JellySwarm</title></head>"
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, b := hole(t, e, "GET", "/app/"); !strings.Contains(b, `<title>JellySwarm</title>`) || !strings.Contains(b, `<meta property="og:title" content="JellySwarm">`) {
		t.Error("ohne eingestellten Namen:", b)
	}
	named := wizard
	named.ServerName, named.UICulture = `Kino "Süd" <b>`, "de"
	if err := e.Config.Save("system", &named); err != nil {
		t.Fatal(err)
	}
	st, h, b := hole(t, e, "GET", "/app/", "User-Agent", firefox)
	for _, x := range []string{`<title>Kino &#34;Süd&#34; &lt;b&gt;</title>`, `<meta name="description" content="Filme, Serien und Musik streamen.">`, `<meta property="og:url" content="` + e.h.URL + `/app/">`,
		`<meta property="og:image" content="` + e.h.URL + `/app/og.jpg?v=`, `<meta property="og:site_name" content="JellySwarm">`} {
		if st != 200 || !strings.Contains(b, x) {
			t.Errorf("%d: %s fehlt in %s", st, x, b)
		}
	}
	if strings.Contains(b, "<b>") {
		t.Error("Name nicht maskiert:", b)
	}
	if st, _, _ := hole(t, e, "GET", "/app/index.html", "If-None-Match", h.Get("ETag")); st != 304 {
		t.Error("unverändert:", st)
	}
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"app","Description":"  Unser\n Kino "}`)
	e.do(200, "POST", "/Instant/Web", e.tok, `{"Home":"app"}`) // ohne Angabe bleibt sie
	if st, h2, b := hole(t, e, "GET", "/app/", "If-None-Match", h.Get("ETag")); st != 200 || h2.Get("ETag") == h.Get("ETag") || !strings.Contains(b, `content="Unser Kino"`) {
		t.Error(st, b)
	}
	if _, _, b := hole(t, e, "GET", "/app/manifest.webmanifest"); !strings.Contains(b, `"description":"Unser Kino"`) {
		t.Error(b)
	}
	e.do(400, "POST", "/Instant/Web", e.tok, `{"Home":"app","Description":"`+strings.Repeat("ü", maxDescription+1)+`"}`)
	for _, ua := range []string{"WhatsApp/2.24.6.77 A", "TelegramBot (like TwitterBot)", "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)", "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)"} {
		for p, want := range map[string]string{"/": "app/", "/web/": "../app/"} {
			if _, h, _ := hole(t, e, "GET", p, "User-Agent", ua); h.Get("Location") != want {
				t.Errorf("%s, %s: %q", ua, p, h.Get("Location"))
			}
		}
	}
	if st, _, b := hole(t, e, "GET", "/robots.txt"); st != 200 || !strings.Contains(b, "User-agent: Twitterbot\n") || !strings.HasSuffix(b, "User-agent: *\nDisallow: /\n") {
		t.Error(st, b)
	}
	e.do(400, "POST", "/Instant/Web", e.tok, `{"Home":"https://boese.test"}`)
	e.do(401, "POST", "/Instant/Web", "", `{"Home":"app"}`)
	if b := e.do(200, "GET", "/Instant/Web", "", ""); !strings.Contains(b, `"Home":"app"`) || !strings.Contains(b, `"Present":true`) || !strings.Contains(b, `"Description":"Unser Kino"`) {
		t.Error(b)
	}
}
