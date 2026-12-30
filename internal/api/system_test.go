package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

type systemEnv struct {
	*Server
	t       testing.TB
	h       *httptest.Server
	tok     string
	restart chan string
	changed chan string
}

func systemServer(t testing.TB, aendern ...func(*Deps)) *systemEnv {
	t.Helper()
	e := &systemEnv{t: t, restart: make(chan string, 4), changed: make(chan string, 32)}
	aendern = append([]func(*Deps){func(d *Deps) {
		if err := BuildAuth(d); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.LDAP.Close)
		d.Restart = func() { e.restart <- "Neustart" }
		d.Shutdown = func() { e.restart <- "Ende" }
		d.Tasks = tasks.New(d.Config.Paths, d.Bus, d.Log)
		t.Cleanup(d.Tasks.Close)
		event.On(d.Bus, func(x event.ConfigChanged) { e.changed <- x.Key })
	}}, aendern...)
	e.Server, e.h = testServer(t, aendern...)
	e.Tasks.Add(e.SystemTasks()...)
	e.tok, _ = token(t, e.Server)
	return e
}

func (e *systemEnv) do(status int, methode, pfad, tok, body string, ziel ...any) string {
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

// wie vergleicht eine Antwort mit einer aufgezeichneten des Originals; ohne nennt Felder, die vom Rechner abhängen.
func (e *systemEnv) wie(datei, antwort string, ohne ...string) {
	e.t.Helper()
	b, err := os.ReadFile("testdata/system/" + datei)
	if err != nil {
		e.t.Fatal(err)
	}
	var soll, ist any
	if err := json.Unmarshal(b, &soll); err != nil {
		e.t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(antwort), &ist); err != nil {
		e.t.Fatalf("%s: %v: %s", datei, err, antwort)
	}
	if m, ok := soll.(map[string]any); ok {
		n, _ := ist.(map[string]any)
		for k, v := range m { // leere Texte dürfen fehlen
			if _, da := n[k]; !da && v == "" {
				delete(m, k)
			}
		}
		for _, k := range ohne {
			if _, da := n[k]; !da {
				e.t.Errorf("%s: %s fehlt", datei, k)
			}
			delete(m, k)
			delete(n, k)
		}
	}
	if !reflect.DeepEqual(soll, ist) {
		x, _ := json.Marshal(soll)
		y, _ := json.Marshal(ist)
		e.t.Errorf("%s:\n ist  %s\n soll %s", datei, y, x)
	}
}

func TestSystemInfo(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	e.wie("sysinfo.json", e.do(200, "GET", "/System/Info", e.tok, ""), "ProgramDataPath", "WebPath", "ItemsByNamePath", "CachePath", "LogPath", "InternalMetadataPath",
		"TranscodingTempPath", "LocalAddress", "ServerName", "Id", "SystemArchitecture", "StartupWizardCompleted")
	e.wie("sysinfo_public.json", e.do(200, "GET", "/System/Info/Public", "", ""), "LocalAddress", "ServerName", "Id", "StartupWizardCompleted")
	for _, m := range []string{"GET", "POST"} {
		if b := e.do(200, m, "/System/Ping", "", ""); b != `"Jellyfin Server"` {
			t.Error(m, b)
		}
	}
	var p dto.EndPointInfo
	if e.do(200, "GET", "/System/Endpoint", e.tok, "", &p); !p.IsLocal || !p.IsInNetwork {
		t.Error(p)
	}
	var z dto.UtcTimeResponse
	if e.do(200, "GET", "/GetUtcTime", "", "", &z); time.Since(z.RequestReceptionTime.Time) > time.Minute || z.ResponseTransmissionTime.Before(z.RequestReceptionTime.Time) {
		t.Error(z)
	}
	var s dto.SystemStorageDto
	e.do(200, "GET", "/System/Info/Storage", e.tok, "", &s)
	if f := s.ProgramDataFolder; f.Path != e.Config.Program || f.FreeSpace <= 0 || f.UsedSpace <= 0 || f.StorageType == "" || f.DeviceId == "" {
		t.Error(f)
	}
	if f := s.ImageCacheFolder; f.FreeSpace != -1 || f.UsedSpace != -1 || f.StorageType != "" {
		t.Error("fehlender Ordner", f)
	}
}

// Ohne Anmeldung ist nach der Einrichtung nur wenig erreichbar, vieles nur für Administratoren.
func TestSystemAccess(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	k := config.Clone(e.Config.Server())
	k.IsStartupWizardCompleted = true
	if err := e.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	u := store.NewUser("gast")
	if err := e.Store.AddUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	d := &store.Device{UserID: u.ID, AccessToken: dto.NewID().String(), AppName: "Test", AppVersion: "1", DeviceName: "Test", DeviceID: "gast", DateCreated: dto.Now(), DateModified: dto.Now(), LastActivity: dto.Now()}
	if err := e.Store.SaveDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		methode, pfad          string
		ohne, gast, verwaltung int
	}{
		{"GET", "/System/Info", 401, 200, 200}, {"GET", "/System/Logs", 401, 403, 200}, {"GET", "/System/Logs/Log?name=x", 401, 403, 404},
		{"GET", "/System/ActivityLog/Entries", 401, 403, 200}, {"GET", "/System/Configuration", 401, 200, 200}, {"GET", "/System/Configuration/network", 401, 200, 200},
		{"POST", "/System/Configuration", 401, 403, 400}, {"GET", "/ScheduledTasks", 401, 403, 200}, {"GET", "/Plugins", 401, 403, 200}, {"GET", "/Backup", 401, 403, 200},
		{"POST", "/Backup/Restore", 401, 403, 400}, {"GET", "/Environment/Drives", 401, 403, 200}, {"POST", "/Packages/Installed/x", 401, 403, 501}, {"GET", "/Repositories", 401, 403, 200},
		{"GET", "/Localization/Options", 401, 200, 200}, {"GET", "/Localization/Cultures", 401, 200, 200}, {"GET", "/Branding/Configuration", 200, 200, 200}, {"GET", "/Branding/Css", 200, 200, 200},
		{"GET", "/LiveTv/Info", 401, 200, 200}, {"POST", "/LiveTv/TunerHosts", 401, 403, 501}, {"GET", "/Channels", 401, 200, 200},
		{"GET", "/web/ConfigurationPages", 401, 403, 200}, {"GET", "/web/ConfigurationPage?name=TMDb", 200, 200, 200},
	} {
		for tok, soll := range map[string]int{"": x.ohne, d.AccessToken: x.gast, e.tok: x.verwaltung} {
			if st, _, b := call(t, e.h, x.methode, x.pfad, tok, ""); st != soll {
				t.Errorf("%s %s: %d statt %d (%q) %.100s", x.methode, x.pfad, st, soll, tok, b)
			}
		}
	}
}

func TestConfigurations(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	for _, k := range []string{"network", "encoding", "livetv", "metadata", "xbmcmetadata"} {
		b, err := os.ReadFile("testdata/system/cfg_" + k + ".json")
		if err != nil {
			t.Fatal(err)
		}
		e.do(204, "POST", "/System/Configuration/"+strings.ToUpper(k), e.tok, string(b))
		if x := <-e.changed; x != k {
			t.Errorf("gemeldet wurde %q statt %q", x, k)
		}
		e.wie("cfg_"+k+".json", e.do(200, "GET", "/System/Configuration/"+k, e.tok, ""))
	}
	b, err := os.ReadFile("testdata/system/cfg_system.json")
	if err != nil {
		t.Fatal(err)
	}
	e.do(204, "POST", "/System/Configuration", e.tok, string(b))
	e.wie("cfg_system.json", e.do(200, "GET", "/System/Configuration", e.tok, ""))
	k, err := config.New(e.Config.Paths) // aus den geschriebenen XML-Dateien
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(k.Server(), e.Config.Server()) || !reflect.DeepEqual(k.Network(), e.Config.Network()) {
		t.Error("nach dem Neustart gelten andere Einstellungen")
	}
	if n := e.Config.Server(); n.ServerName != "Referenz" || e.Name() != "Referenz" {
		t.Error(n.ServerName)
	}
	e.do(404, "GET", "/System/Configuration/gibtesnicht", e.tok, "")
	e.do(404, "POST", "/System/Configuration/gibtesnicht", e.tok, "{}")
	e.do(400, "POST", "/System/Configuration", e.tok, "null")
	e.do(400, "POST", "/System/Configuration", e.tok, `{"ServerName":`)
	e.do(400, "POST", "/System/Configuration/network", e.tok, `{"InternalHttpPort":"x"}`)
	e.wie("cfg_system.json", e.do(200, "GET", "/System/Configuration", e.tok, "")) // Fehler ändern nichts
	e.wie("metaopt.json", e.do(200, "GET", "/System/Configuration/MetadataOptions/Default", e.tok, ""))
}

// Neue Ports gelten erst nach einem Neustart, das zeigt die Oberfläche an.
func TestPendingRestart(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	offen := func() bool {
		var i struct{ HasPendingRestart bool }
		e.do(200, "GET", "/System/Info", e.tok, "", &i)
		return i.HasPendingRestart
	}
	n := config.Clone(e.Config.Network())
	n.EnableUPnP = !n.EnableUPnP
	b, _ := json.Marshal(n)
	e.do(204, "POST", "/System/Configuration/network", e.tok, string(b))
	if offen() {
		t.Error("Neustart ohne Grund verlangt")
	}
	n.InternalHttpPort = 8097
	b, _ = json.Marshal(n)
	e.do(204, "POST", "/System/Configuration/network", e.tok, string(b))
	if !offen() {
		t.Error("neuer Port ohne Hinweis auf den Neustart")
	}
	n.CertificatePath = filepath.Join(t.TempDir(), "fehlt.pfx")
	b, _ = json.Marshal(n)
	e.do(404, "POST", "/System/Configuration/network", e.tok, string(b))

	e.do(204, "POST", "/System/Restart", e.tok, "")
	e.do(204, "POST", "/System/Shutdown", e.tok, "") // läuft schon, der zweite Wunsch zählt nicht
	if x := <-e.restart; x != "Neustart" {
		t.Error(x)
	}
	var i struct{ IsShuttingDown bool }
	if e.do(200, "GET", "/System/Info", e.tok, "", &i); !i.IsShuttingDown {
		t.Error("IsShuttingDown fehlt")
	}
	select {
	case x := <-e.restart:
		t.Error("zweimal beendet", x)
	case <-time.After(150 * time.Millisecond):
	}
}

// BrandingControllerTests
func TestBranding(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	e.do(200, "GET", "/Branding/Configuration", "", "", &dto.BrandingOptionsDto{})
	e.do(204, "POST", "/System/Configuration/Branding", e.tok, `{"CustomCss":"a{color:red}","LoginDisclaimer":"Grüße","SplashscreenEnabled":true}`)
	var b dto.BrandingOptionsDto
	if e.do(200, "GET", "/Branding/Configuration", "", "", &b); b.CustomCss != "a{color:red}" || b.LoginDisclaimer != "Grüße" || !b.SplashscreenEnabled {
		t.Error(b)
	}
	for _, p := range []string{"/Branding/Css", "/Branding/Css.css"} {
		st, h, b := call(t, e.h, "GET", p, "", "")
		if st != 200 || h.Get("Content-Type") != "text/css; charset=utf-8" || string(b) != "a{color:red}" {
			t.Error(p, st, h, string(b))
		}
	}
}

func TestLocalization(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	var o []dto.LocalizationOption
	if e.do(200, "GET", "/Localization/Options", e.tok, "", &o); len(o) < 50 {
		t.Error(len(o))
	}
	var l []dto.CountryInfo
	if e.do(200, "GET", "/Localization/Countries", e.tok, "", &l); len(l) < 100 {
		t.Error(len(l))
	}
	var k []dto.CultureDto
	if e.do(200, "GET", "/Localization/Cultures", e.tok, "", &k); len(k) < 100 {
		t.Error(len(k))
	}
	namen := func() (r []string) {
		var p []dto.ParentalRating
		e.do(200, "GET", "/Localization/ParentalRatings", e.tok, "", &p)
		for _, x := range p {
			r = append(r, x.Name)
		}
		return r
	}
	if n := namen(); !slices.Contains(n, "PG-13") {
		t.Error(n)
	}
	s := config.Clone(e.Config.Server())
	s.MetadataCountryCode = "DE"
	if err := e.Config.Save("system", s); err != nil {
		t.Fatal(err)
	}
	if n := namen(); !slices.Contains(n, "FSK-16") || slices.Contains(n, "PG-13") {
		t.Error(n)
	}
}

func TestDirectories(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	d := t.TempDir()
	for _, n := range []string{"Musik", "alben"} {
		if err := os.Mkdir(filepath.Join(d, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	datei := filepath.Join(d, "film.mkv")
	if err := os.WriteFile(datei, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d, "Musik"), filepath.Join(d, "verknüpft")); err != nil {
		t.Fatal(err)
	}
	q := func(p string) string { return url.QueryEscape(p) }
	liste := func(args string) string {
		var l []dto.FileSystemEntryInfo
		e.do(200, "GET", "/Environment/DirectoryContents?path="+q(d)+args, e.tok, "", &l)
		var r []string
		for _, x := range l {
			if x.Path != filepath.Join(d, x.Name) {
				t.Error(x)
			}
			r = append(r, fmt.Sprint(x.Name, ":", x.Type))
		}
		return strings.Join(r, " ")
	}
	for args, soll := range map[string]string{
		"":                         "",
		"&includeDirectories=true": "alben:Directory Musik:Directory verknüpft:Directory",
		"&includeFiles=true":       "film.mkv:File",
	} {
		if l := liste(args); l != soll {
			t.Errorf("%q: %q statt %q", args, l, soll)
		}
	}
	e.do(400, "GET", "/Environment/DirectoryContents", e.tok, "")
	e.do(404, "GET", "/Environment/DirectoryContents?path="+q(d+"/fehlt"), e.tok, "")
	for p, soll := range map[string]string{"/a/b": `"/a"`, "/a": `"/"`, "/": "null", "/a/b/": `"/a/b"`, "a": `""`} {
		if b := e.do(200, "GET", "/Environment/ParentPath?path="+q(p), e.tok, ""); b != soll && !(soll == "null" && b == "") {
			t.Errorf("%s: %s statt %s", p, b, soll)
		}
	}
	pruefe := func(status int, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		e.do(status, "POST", "/Environment/ValidatePath", e.tok, string(b))
	}
	type m map[string]any
	pruefe(204, m{"Path": d})
	pruefe(204, m{"Path": d, "ValidateWritable": true})
	pruefe(204, m{"Path": d, "IsFile": false})
	pruefe(204, m{"Path": datei, "IsFile": true})
	pruefe(404, m{"Path": d, "IsFile": true})
	pruefe(404, m{"Path": datei, "IsFile": false})
	pruefe(404, m{"Path": d + "/fehlt"})
	if l, _ := os.ReadDir(d); len(l) != 4 {
		t.Error("Schreibtest hinterlässt Dateien", l)
	}
	e.do(200, "GET", "/Environment/Drives", e.tok, "", &[]dto.FileSystemEntryInfo{})
	e.do(200, "GET", "/Environment/DefaultDirectoryBrowser", e.tok, "", &dto.DefaultDirectoryBrowserInfoDto{})
}

func TestLogs(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	alt := time.Now().Add(-time.Hour)
	for n, inhalt := range map[string]string{"log_20261230.log": strings.Repeat("Zeile\n", 1000), "FFmpeg.x.txt": "ffmpeg", "notiz.md": "geheim"} {
		p := filepath.Join(e.Config.Log, n)
		if err := os.WriteFile(p, []byte(inhalt), 0o644); err != nil {
			t.Fatal(err)
		}
		if n[0] == 'F' {
			if err := os.Chtimes(p, alt, alt); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(e.Config.Program, "geheim.log"), []byte("geheim"), 0o644); err != nil {
		t.Fatal(err)
	}
	var l []dto.LogFile
	e.do(200, "GET", "/System/Logs", e.tok, "", &l)
	if len(l) != 2 || l[0].Name != "log_20261230.log" || l[1].Name != "FFmpeg.x.txt" || l[0].Size != 6000 {
		t.Error(l)
	}
	st, h, b := call(t, e.h, "GET", "/System/Logs/Log?name=LOG_20261230.log", e.tok, "")
	if st != 200 || h.Get("Content-Type") != "text/plain; charset=utf-8" || len(b) != 6000 {
		t.Error(st, h, len(b))
	}
	// SystemControllerTests.GetLogFile_FileDoesNotExist_ReturnsNotFound
	for _, n := range []string{"DOES_NOT_EXIST.txt", "../geheim.log", "..", ".", "/etc/passwd", filepath.Join(e.Config.Log, "log_20261230.log")} {
		if b := e.do(404, "GET", "/System/Logs/Log?name="+url.QueryEscape(n), e.tok, ""); b != `"Log file not found."` {
			t.Error(n, b)
		}
	}
	e.do(400, "GET", "/System/Logs/Log", e.tok, "")

	var a dto.ClientLogDocumentResponseDto
	e.do(200, "POST", "/ClientLog/Document", e.tok, "Absturz im Client", &a)
	if !strings.HasPrefix(a.FileName, "upload_Test_1_") || filepath.Base(a.FileName) != a.FileName {
		t.Error(a.FileName)
	}
	if b, err := os.ReadFile(filepath.Join(e.Config.Log, a.FileName)); err != nil || string(b) != "Absturz im Client" {
		t.Error(err, string(b))
	}
	e.do(200, "POST", "/ClientLog/Document", e.tok, strings.Repeat("x", maxClientLog))
	e.do(413, "POST", "/ClientLog/Document", e.tok, strings.Repeat("x", maxClientLog+1))
	k := config.Clone(e.Config.Server())
	k.AllowClientLogUpload = false
	if err := e.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	e.do(403, "POST", "/ClientLog/Document", e.tok, "x")
	for n, soll := range map[string]string{"../../x": "x", "a/b": "b", "": "unknown", "..": "unknown", "Jellyfin Web": "Jellyfin Web", "a\nb": "ab", "x/": "unknown"} {
		if r := leafName(n, "unknown"); r != soll {
			t.Errorf("%q: %q statt %q", n, r, soll)
		}
	}
}

func TestActivityLog(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	var alle, r dto.ActivityLogEntryQueryResult
	e.do(200, "GET", "/System/ActivityLog/Entries", e.tok, "", &alle)
	if alle.TotalRecordCount == 0 || len(alle.Items) != alle.TotalRecordCount {
		t.Fatal(alle.TotalRecordCount, len(alle.Items))
	}
	e.do(200, "GET", "/System/ActivityLog/Entries?startIndex=1&limit=1", e.tok, "", &r)
	if len(r.Items) != 1 || r.TotalRecordCount != alle.TotalRecordCount || r.StartIndex != 1 || r.Items[0].Id != alle.Items[1].Id {
		t.Error(r)
	}
	for q, passt := range map[string]func(dto.ActivityLogEntry) bool{
		"hasUserId=true":  func(x dto.ActivityLogEntry) bool { return !x.UserId.IsEmpty() },
		"hasUserId=false": func(x dto.ActivityLogEntry) bool { return x.UserId.IsEmpty() },
		"type=" + url.QueryEscape(alle.Items[0].Type): func(x dto.ActivityLogEntry) bool { return x.Type == alle.Items[0].Type },
		"minDate=2999-01-01":                          func(dto.ActivityLogEntry) bool { return false },
	} {
		r = dto.ActivityLogEntryQueryResult{}
		e.do(200, "GET", "/System/ActivityLog/Entries?"+q, e.tok, "", &r)
		n := 0
		for _, x := range alle.Items {
			if passt(x) {
				n++
			}
		}
		if r.TotalRecordCount != n || slices.ContainsFunc(r.Items, func(x dto.ActivityLogEntry) bool { return !passt(x) }) {
			t.Errorf("%s: %d statt %d", q, r.TotalRecordCount, n)
		}
	}
	e.do(200, "GET", "/System/ActivityLog/Entries?sortBy=Name&sortOrder=Ascending", e.tok, "", &r)
	if !slices.IsSortedFunc(r.Items, func(a, b dto.ActivityLogEntry) int { return strings.Compare(a.Name, b.Name) }) {
		t.Error("nicht nach Namen sortiert")
	}
	e.do(400, "GET", "/System/ActivityLog/Entries?limit=x", e.tok, "")
}

// ── Aufgaben ──

func TestTasks(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	b, err := os.ReadFile("testdata/system/tasks.json")
	if err != nil {
		t.Fatal(err)
	}
	var original, l []dto.TaskInfo
	if err := json.Unmarshal(b, &original); err != nil {
		t.Fatal(err)
	}
	e.do(200, "GET", "/ScheduledTasks", e.tok, "", &l)
	if len(l) != 11 {
		t.Error(len(l), "Aufgaben")
	}
	for _, x := range l {
		i := slices.IndexFunc(original, func(o dto.TaskInfo) bool { return o.Key == x.Key })
		if i < 0 {
			t.Error("unbekannt", x.Key)
			continue
		}
		o := original[i]
		if x.Id != o.Id || x.Name != o.Name || x.Description != o.Description || x.Category != o.Category || x.IsHidden != o.IsHidden || !reflect.DeepEqual(x.Triggers, o.Triggers) {
			t.Errorf("%s:\n ist  %+v\n soll %+v", x.Key, x, o)
		}
	}
	// Auch die Namen fremder Aufgaben stimmen.
	for _, o := range original {
		if name, text, gruppe, ok := e.taskText(o.Key, "en-US"); ok && (name != o.Name || text != o.Description || gruppe != o.Category) {
			t.Errorf("%s: %q %q %q", o.Key, name, text, gruppe)
		}
	}
	var de []dto.TaskInfo
	e.do(200, "GET", "/ScheduledTasks?culture=de&isHidden=false", e.tok, "", &de)
	if len(de) != 9 || !slices.ContainsFunc(de, func(x dto.TaskInfo) bool { return x.Key == "CleanLogFiles" && x.Category == "Wartung" }) {
		t.Error(de)
	}

	const logs = "1c8ede62c521bea0bf851344f5b8ca40"
	alt := filepath.Join(e.Config.Log, "FFmpeg.alt.log")
	if err := os.WriteFile(alt, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	vor := time.Now().AddDate(0, 0, -4)
	if err := os.Chtimes(alt, vor, vor); err != nil {
		t.Fatal(err)
	}
	e.do(204, "POST", "/ScheduledTasks/Running/"+logs, e.tok, "")
	if err := e.Tasks.Wait(t.Context(), logs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(alt); err == nil {
		t.Error("altes Protokoll nicht gelöscht")
	}
	var x dto.TaskInfo
	if e.do(200, "GET", "/ScheduledTasks/"+logs, e.tok, "", &x); x.LastExecutionResult == nil || x.LastExecutionResult.Status != dto.TaskCompletionStatusCompleted {
		t.Error(x.LastExecutionResult)
	}
	e.do(204, "DELETE", "/ScheduledTasks/Running/"+logs, e.tok, "")
	e.do(204, "POST", "/ScheduledTasks/"+logs+"/Triggers", e.tok, `[{"Type":"DailyTrigger","TimeOfDayTicks":36000000000}]`)
	x = dto.TaskInfo{}
	if e.do(200, "GET", "/ScheduledTasks/"+logs, e.tok, "", &x); len(x.Triggers) != 1 || x.Triggers[0].Type != dto.TaskTriggerInfoTypeDailyTrigger {
		t.Error(x.Triggers)
	}
	e.do(400, "POST", "/ScheduledTasks/"+logs+"/Triggers", e.tok, `[{"Type":"DailyTrigger"}]`)
	for _, m := range [][2]string{{"GET", "/ScheduledTasks/"}, {"POST", "/ScheduledTasks/Running/"}, {"DELETE", "/ScheduledTasks/Running/"}} {
		e.do(404, m[0], m[1]+"gibtesnicht", e.tok, "")
		e.do(404, m[0], m[1]+"CleanLogFiles", e.tok, "")
	}
}

func TestRemoveOld(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	d := s.Config.Cache()
	vor := time.Now().AddDate(0, 0, -40)
	for n, alt := range map[string]bool{"images/alt.webp": true, "images/neu.webp": false, "leer/x": true, "CACHEDIR.TAG": true, "frisch/y": false} {
		p := filepath.Join(d, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if alt {
			if err := os.Chtimes(p, vor, vor); err != nil {
				t.Fatal(err)
			}
		}
	}
	fremd := filepath.Join(t.TempDir(), "fremd") // Verknüpfungen nach außen werden nicht verfolgt
	if err := os.WriteFile(fremd, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fremd, vor, vor); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(fremd), filepath.Join(d, "verweis")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"leer", "images"} {
		if err := os.Chtimes(filepath.Join(d, n), vor, vor); err != nil {
			t.Fatal(err)
		}
	}
	foreign := filepath.Join(d, "daten") // andere Daten des Servers unterhalb, etwa bei falsch eingestelltem Pfad
	for _, n := range []string{".jellyfin-data", "jellyfin.db"} {
		p := filepath.Join(foreign, n)
		if err := errors.Join(os.MkdirAll(foreign, 0o755), os.WriteFile(p, []byte("x"), 0o644), os.Chtimes(p, vor, vor)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.removeOld(t.Context(), d, time.Now().AddDate(0, 0, -30), true, func(float64) {}, "cache", "transcode"); err != nil {
		t.Fatal(err)
	}
	if s.removeOld(t.Context(), foreign, time.Now(), true, func(float64) {}, "cache") == nil {
		t.Error("fremder Ordner aufgeräumt")
	}
	if _, err := os.Stat(filepath.Join(foreign, "jellyfin.db")); err != nil {
		t.Error("Daten des Servers gelöscht")
	}
	da := func(n string) bool { _, err := os.Lstat(filepath.Join(d, n)); return err == nil }
	for n, soll := range map[string]bool{"images/alt.webp": false, "images/neu.webp": true, "leer": false, "CACHEDIR.TAG": true, "frisch/y": true} {
		if da(n) != soll {
			t.Errorf("%s: vorhanden %v", n, !soll)
		}
	}
	if _, err := os.Stat(fremd); err != nil {
		t.Error("Datei außerhalb gelöscht")
	}
}

func TestCleanDatabaseTasks(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	lauf := func(key string) {
		t.Helper()
		if err := e.Tasks.Run(key); err != nil {
			t.Fatal(err)
		}
		if err := e.Tasks.Wait(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if x, _ := e.Tasks.Info(key); x.LastExecutionResult == nil || x.LastExecutionResult.Status != dto.TaskCompletionStatusCompleted {
			t.Fatalf("%s: %+v", key, x.LastExecutionResult)
		}
	}
	u, err := e.Store.Users(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for key, alter := range map[string]int{"alt": 100, "neu": 10} {
		if _, err := e.Store.DB.Exec(t.Context(), `INSERT INTO "UserData" ("ItemId", "UserId", "CustomDataKey", "IsFavorite", "PlayCount", "PlaybackPositionTicks", "Played", "RetentionDate")
			VALUES (?, ?, ?, FALSE, 0, 0, TRUE, ?)`, store.PlaceholderID, u[0].ID, key, dto.At(time.Now().AddDate(0, 0, -alter))); err != nil {
			t.Fatal(err)
		}
	}
	lauf("CleanupUserDataTask")
	var n int
	if err := e.Store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM "UserData" WHERE "CustomDataKey" = 'neu'`).Scan(&n); err != nil || n != 1 {
		t.Error(n, err)
	}
	if err := e.Store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM "UserData" WHERE "CustomDataKey" = 'alt'`).Scan(&n); err != nil || n != 0 {
		t.Error(n, err)
	}
	k := config.Clone(e.Config.Server())
	k.ActivityLogRetentionDays = dto.P(0)
	if err := e.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	lauf("CleanActivityLog")
	if _, n, err := e.Store.Activity(t.Context(), store.ActivityQuery{}); err != nil || n != 0 {
		t.Error("Aktivitäten nicht gelöscht", n, err)
	}
	for _, k := range []string{"OptimizeDatabaseTask", "DeleteTranscodeFiles", "PluginUpdates", "RefreshGuide", "RefreshInternetChannels"} {
		lauf(k)
	}
}

// ── Live-TV ──

func TestLiveTv(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	datei := filepath.Join(e.Config.Paths.Config, "livetv.xml")
	alt := `<?xml version="1.0" encoding="utf-8"?><LiveTvOptions><RecordingPath>/aufnahmen</RecordingPath></LiveTvOptions>`
	if err := os.WriteFile(datei, []byte(alt), 0o644); err != nil {
		t.Fatal(err)
	}
	var i dto.LiveTvInfo
	if e.do(200, "GET", "/LiveTv/Info", e.tok, "", &i); i.IsEnabled || len(i.Services) > 0 {
		t.Error(i)
	}
	for _, p := range []string{"/LiveTv/Channels", "/LiveTv/Programs", "/LiveTv/Programs/Recommended", "/LiveTv/Recordings", "/LiveTv/Recordings/Folders", "/LiveTv/Timers", "/LiveTv/SeriesTimers", "/Channels",
		"/Channels/Items/Latest"} {
		if b := e.do(200, "GET", p, e.tok, ""); b != `{"Items":[],"StartIndex":0,"TotalRecordCount":0}` {
			t.Error(p, b)
		}
	}
	for _, p := range []string{"/LiveTv/Tuners/Discover", "/Channels/Features", "/LiveTv/ListingProviders/Lineups"} {
		if b := e.do(200, "GET", p, e.tok, ""); b != "[]" {
			t.Error(p, b)
		}
	}
	var g dto.GuideInfo
	if e.do(200, "GET", "/LiveTv/GuideInfo", e.tok, "", &g); g.EndDate.Sub(g.StartDate.Time) < 6*24*time.Hour {
		t.Error(g)
	}
	id := dto.NewID().String()
	for _, x := range []struct {
		methode, pfad, body string
		status              int
	}{
		{"GET", "/LiveTv/Channels/" + id, "", 404}, {"GET", "/LiveTv/Programs/" + id, "", 404}, {"GET", "/LiveTv/Recordings/" + id, "", 404},
		{"GET", "/LiveTv/LiveRecordings/x/stream", "", 404}, {"GET", "/LiveTv/LiveStreamFiles/x/stream.ts", "", 404}, {"GET", "/Channels/" + id + "/Items", "", 400},
		{"POST", "/LiveTv/TunerHosts", `{"Type":"m3u","Url":"Test Data/dummy.m3u8"}`, 501}, {"DELETE", "/LiveTv/TunerHosts?id=x", "", 501}, {"POST", "/LiveTv/ListingProviders", "{}", 501},
		{"POST", "/LiveTv/Timers", "{}", 501}, {"DELETE", "/LiveTv/Timers/x", "", 501}, {"POST", "/LiveTv/SeriesTimers", "{}", 501}, {"DELETE", "/LiveTv/Recordings/" + id, "", 501},
		{"POST", "/LiveTv/Tuners/x/Reset", "", 501}, {"POST", "/LiveTv/ChannelMappings", "{}", 501},
	} {
		if b := e.do(x.status, x.methode, x.pfad, e.tok, x.body); x.status == 501 && b != `"`+noLiveTV+`"` {
			t.Error(x.pfad, b)
		}
	}
	e.do(401, "POST", "/LiveTv/TunerHosts", "", `{"Type":"m3u"}`) // LiveTvControllerTests.AddTunerHost_Unauthorized
	if b, _ := os.ReadFile(datei); string(b) != alt {
		t.Error("livetv.xml verändert")
	}
}

// Jede Operation dieses Bereichs hat einen Handler.
func TestSystemOperations(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	for _, r := range contract {
		p := strings.ToLower(r.Path)
		for _, v := range []string{"/system/", "/branding/", "/environment/", "/localization/", "/scheduledtasks", "/backup", "/plugins", "/packages", "/repositories", "/web/", "/channels", "/livetv/", "/clientlog/"} {
			if strings.HasPrefix(p, v) && !strings.Contains(p, "splashscreen") && s.ops[r.Operation] == nil {
				t.Errorf("%s %s (%s) ohne Handler", r.Method, r.Path, r.Operation)
			}
		}
	}
	if h := s.ops["GetPluginImage"]; h == nil {
		t.Error("GetPluginImage fehlt")
	}
	if i := slices.IndexFunc(contract, func(r ContractRoute) bool { return r.Operation == "GetPluginImage" }); len(contract[i].Rules) != 0 {
		t.Error("Bilder der Plugins verlangen eine Anmeldung")
	}
}
