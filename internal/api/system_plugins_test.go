package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestPlugins(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	e.do(401, "GET", "/Plugins", "", "") // PluginsControllerTests.GetPlugins_Unauthorized
	var l, original []dto.PluginInfo
	e.do(200, "GET", "/Plugins", e.tok, "", &l)
	b, err := os.ReadFile("testdata/system/plugins.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &original); err != nil {
		t.Fatal(err)
	}
	if len(l) != len(original)+4 {
		t.Error(len(l), "Plugins")
	}
	for _, o := range original {
		if !slices.Contains(l, o) {
			t.Errorf("fehlt oder anders: %+v", o)
		}
	}
	for _, x := range l {
		id := x.Id.String()
		var alles any
		e.do(200, "GET", "/Plugins/"+id+"/Configuration", e.tok, "", &alles)
		e.do(200, "POST", "/Plugins/"+id+"/Manifest", e.tok, "", &alles)
		st, h, bild := call(t, e.h, "GET", "/Plugins/"+id+"/"+x.Version+"/Image", "", "")
		if x.HasImage != (st == 200) || x.HasImage && (!strings.HasPrefix(h.Get("Content-Type"), "image/") || len(bild) == 0) {
			t.Error(x.Name, st, h)
		}
		e.do(404, "GET", "/Plugins/"+id+"/1.0/Image", "", "") // PluginsControllerTests.GetPluginImage_UnknownPlugin
		e.do(404, "POST", "/Plugins/"+id+"/"+x.Version+"/Disable", e.tok, "")
		e.do(204, "DELETE", "/Plugins/"+id+"/"+x.Version, e.tok, "")
	}
	e.do(400, "GET", "/Plugins/"+l[0].Id.String()+"/x/Image", "", "")
	fremd := dto.NewID().String()
	e.do(404, "GET", "/Plugins/"+fremd+"/Configuration", e.tok, "")
	e.do(404, "POST", "/Plugins/"+fremd+"/Configuration", e.tok, "{}")
	e.do(404, "GET", "/Plugins/"+fremd+"/1.0/Image", "", "")

	var seiten []dto.ConfigurationPageInfo
	e.do(200, "GET", "/web/ConfigurationPages", e.tok, "", &seiten)
	for _, s := range seiten {
		st, _, b := call(t, e.h, "GET", "/web/ConfigurationPage?name="+strings.ReplaceAll(s.Name, " ", "%20"), "", "")
		if st != 200 || len(b) == 0 || s.PluginId == nil {
			t.Error(s.Name, st)
		}
	}
	// DashboardControllerTests
	e.do(404, "GET", "/web/ConfigurationPage?name=ThisPageDoesntExists", "", "")
	if e.do(200, "GET", "/web/ConfigurationPages?enableInMainMenu=true", e.tok, "", &seiten); len(seiten) != 2 || seiten[0].Name != "Verbundene Server" || seiten[1].Name != "Verwaltung und Statistik" {
		t.Errorf("Menü: %+v", seiten)
	}
	if _, h, _ := call(t, e.h, "GET", "/web/ConfigurationPage?name=TMDb", "", ""); !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Error(h)
	}
	e.do(200, "GET", "/Tmdb/ClientConfiguration", e.tok, "", &struct{ PosterSizes []string }{})
}

func TestPluginConfiguration(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	datei := filepath.Join(e.Config.Plugins(), "Jellyfin.Plugin.Tmdb.xml")
	if err := os.MkdirAll(filepath.Dir(datei), 0o755); err != nil {
		t.Fatal(err)
	}
	// So schreibt das Original die Datei; NeuesFeld steht für eine Einstellung einer späteren Version.
	xml := `<?xml version="1.0" encoding="utf-8"?>
<PluginConfiguration xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
  <TmdbApiKey>abc</TmdbApiKey>
  <IncludeAdult>true</IncludeAdult>
  <EnabledMissingEpisodeLibraries>
    <string>eins</string>
  </EnabledMissingEpisodeLibraries>
  <MaxCastMembers>20</MaxCastMembers>
  <PosterSize>w500</PosterSize>
  <NeuesFeld>7</NeuesFeld>
</PluginConfiguration>`
	if err := os.WriteFile(datei, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	const pfad = "/Plugins/b8715ed16c4745289ad3f72deb539cd4/Configuration"
	var k tmdbPlugin
	e.do(200, "GET", pfad, e.tok, "", &k)
	if k.TmdbApiKey != "abc" || !k.IncludeAdult || k.MaxCastMembers != 20 || k.MaxCrewMembers != 15 || k.PosterSize != "w500" || k.BackdropSize != "" ||
		len(k.EnabledMissingEpisodeLibraries) != 1 {
		t.Errorf("%+v", k)
	}
	o, err := OnlineConfig(e.Config.Paths)
	if err != nil || o.TMDb.APIKey != "abc" || o.TMDb.MaxCast != 20 || !o.TMDb.IncludeAdult || o.MusicBrainz.Server != musicBrainzServer || o.StudioURL != studioRepository {
		t.Errorf("%v %+v", err, o)
	}
	k.TmdbApiKey, k.MaxCastMembers = "neu", 30
	b, _ := json.Marshal(k)
	e.do(204, "POST", pfad, e.tok, string(b))
	neu, err := os.ReadFile(datei)
	if err != nil {
		t.Fatal(err)
	}
	for _, soll := range []string{"<PluginConfiguration xmlns:xsi=", "<TmdbApiKey>neu</TmdbApiKey>", "<MaxCastMembers>30</MaxCastMembers>", "<string>eins</string>", "<NeuesFeld>7</NeuesFeld>", "</PluginConfiguration>"} {
		if !strings.Contains(string(neu), soll) {
			t.Errorf("%s fehlt in\n%s", soll, neu)
		}
	}
	var i struct{ HasPendingRestart bool }
	if e.do(200, "GET", "/System/Info", e.tok, "", &i); !i.HasPendingRestart {
		t.Error("geänderte Anbieter wirken erst nach einem Neustart, das muss gemeldet werden")
	}
	e.do(400, "POST", pfad, e.tok, `{"MaxCastMembers":"x"}`)
	e.do(400, "POST", pfad, e.tok, "")
	// Nach einem Fehler gilt die alte Datei weiter, unlesbare Dateien ergeben Vorgaben und eine Meldung.
	if x := tmdbConfig(e.Config.Paths); x.TmdbApiKey != "neu" {
		t.Error(x)
	}
	if err := os.WriteFile(datei, []byte("<kaputt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if o, err := OnlineConfig(e.Config.Paths); err == nil || o.TMDb.MaxCast != 15 {
		t.Error(err, o.TMDb)
	}

	const mb = "/Plugins/8c95c4d2e50c4fb0a4f36c06ff0f9a1a/Configuration"
	e.do(204, "POST", mb, e.tok, `{"Server":"https://musicbrainz.org/","RateLimit":0.1,"ReplaceArtistName":true}`)
	var m musicBrainzPlugin
	if e.do(200, "GET", mb, e.tok, "", &m); m.Server != musicBrainzServer || m.RateLimit != 1 || !m.ReplaceArtistName {
		t.Errorf("%+v", m)
	}
	const lb = "/Plugins/a5b2e8c19d4f4a3b8c7e6f1a2b3c4d5e/Configuration"
	e.do(204, "POST", lb, e.tok, `{"LabsServer":"","Algorithm":"SessionBased75Days","RateLimit":2,"SimilarItemsCacheDays":3}`)
	if b := e.do(200, "GET", lb, e.tok, ""); !strings.Contains(b, `"Algorithm":"SessionBased75Days"`) || !strings.Contains(b, "session_based_days_75_") || !strings.Contains(b, listenBrainzServer) {
		t.Error(b)
	}
	for _, id := range []dto.ID{auth.LDAPPluginID, auth.SSOPluginID} {
		p := "/Plugins/" + id.String() + "/Configuration"
		b := e.do(200, "GET", p, e.tok, "")
		e.do(204, "POST", p, e.tok, b)
		if c := e.do(200, "GET", p, e.tok, ""); c != b {
			t.Errorf("%s: nach dem Speichern anders:\n%s\n%s", id, b, c)
		}
	}
}

func TestPackages(t *testing.T) {
	t.Parallel()
	var abrufe atomic.Int32
	quelle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		abrufe.Add(1)
		switch r.URL.Path {
		case "/a":
			fmt.Fprint(w, `[{"guid":"a4df60c5-6ab4-412a-8f79-2cab93fb2bc5","name":"Anime","description":"d","overview":"o","owner":"jellyfin","category":"Metadata","imageUrl":"",
				"versions":[{"version":"2.0.0.0","changelog":"c","targetAbi":"12.0.0.0","sourceUrl":"http://x/a.zip","checksum":"1","timestamp":"2026-01-01T00:00:00Z"},
				{"version":"9.0.0.0","targetAbi":"99.0.0.0","sourceUrl":"http://x/z.zip","checksum":"2","timestamp":"2026-01-01T00:00:00Z"}]},
				{"guid":"b4df60c5-6ab4-412a-8f79-2cab93fb2bc5","name":"Zukunft","versions":[{"version":"1.0.0.0","targetAbi":"99.0.0.0"}]}]`)
		case "/b":
			fmt.Fprint(w, `[{"guid":"a4df60c5-6ab4-412a-8f79-2cab93fb2bc5","name":"Anime","versions":[{"version":"10.0.0.0","targetAbi":"12.0.0.0"}]}]`)
		default:
			http.Error(w, "kaputt", 500)
		}
	}))
	t.Cleanup(quelle.Close)
	e := systemServer(t)
	repos, _ := json.Marshal([]dto.RepositoryInfo{{Name: "A", Url: quelle.URL + "/a", Enabled: true}, {Name: "", Url: quelle.URL + "/b", Enabled: true}, {Name: "Fehler", Url: quelle.URL + "/c", Enabled: true},
		{Name: "aus", Url: quelle.URL + "/aus"}, {Name: "Datei", Url: "file:///etc/passwd", Enabled: true}})
	e.do(204, "POST", "/Repositories", e.tok, string(repos))
	var r []dto.RepositoryInfo
	if e.do(200, "GET", "/Repositories", e.tok, "", &r); len(r) != 5 || r[0].Name != "A" {
		t.Error(r)
	}
	var l []dto.PackageInfo
	e.do(200, "GET", "/Packages", e.tok, "", &l)
	if len(l) != 1 || l[0].Name != "Anime" || len(l[0].Versions) != 2 || l[0].Versions[0].Version != "10.0.0.0" || l[0].Versions[0].RepositoryName != "Unnamed Repo" || l[0].Versions[1].RepositoryName != "A" {
		t.Errorf("%+v", l)
	}
	n := abrufe.Load()
	var p dto.PackageInfo
	if e.do(200, "GET", "/Packages/anime", e.tok, "", &p); p.Name != "Anime" {
		t.Error(p)
	}
	if abrufe.Load() != n+1 { // nur die fehlerhafte Quelle wird neu versucht
		t.Error("Katalog nicht gemerkt", abrufe.Load()-n)
	}
	e.do(404, "GET", "/Packages/TMDb", e.tok, "")
	e.do(404, "GET", "/Packages/gibtesnicht", e.tok, "")
	if b := e.do(501, "POST", "/Packages/Installed/Anime", e.tok, ""); !strings.Contains(b, "Plugins") {
		t.Error(b)
	}
	e.do(404, "POST", "/Packages/Installed/TMDb", e.tok, "")
	e.do(204, "DELETE", "/Packages/Installing/"+dto.NewID().String(), e.tok, "")
	e.do(400, "POST", "/Repositories", e.tok, "null")
	e.do(400, "POST", "/Repositories", e.tok, "{}")
}

func TestVersionOf(t *testing.T) {
	t.Parallel()
	for v, soll := range map[string]bool{"1.0": true, "12.4.0.0": true, "1": false, "1.x": false, "1.2.3.4.5": false, "-1.0": false, "": false} {
		if _, ok := versionOf(v); ok != soll {
			t.Error(v, ok)
		}
	}
}

// Die Dateien hat ein Jellyfin 12.4 geschrieben; unsere müssen Byte für Byte gleich sein, denn beide Server teilen sie.
func TestPluginFiles(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	n := 0
	for i := range plugins {
		p := &plugins[i]
		if p.fresh == nil {
			continue
		}
		soll, err := os.ReadFile("testdata/system/" + p.file)
		if err != nil {
			t.Fatal(err)
		}
		v := p.fresh()
		if err := config.Unmarshal(soll, v); err != nil {
			t.Fatal(err)
		}
		if err := p.write(s.Config.Paths, v); err != nil {
			t.Fatal(err)
		}
		if ist, err := os.ReadFile(pluginFile(s.Config.Paths, p.file)); err != nil || string(ist) != string(soll) {
			t.Errorf("%s: %v\n%s\nstatt\n%s", p.file, err, ist, soll)
		}
		n++
	}
	if n != 6 {
		t.Error(n)
	}
}
