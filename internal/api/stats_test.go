package api

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func TestAdminPages(t *testing.T) {
	t.Parallel()
	_, h := testServer(t)
	get := func(p string) (int, string, string, string) {
		st, k, b := call(t, h, "GET", p, "", "")
		return st, k.Get("Content-Type"), k.Get("Content-Security-Policy"), string(b)
	}
	if st, k, _ := call(t, h, "GET", "/admin", "", ""); st != 301 || k.Get("Location") != "admin/" {
		t.Error(st, k)
	}
	for p, base := range map[string]string{"/admin/": "./", "/admin/stats": "./", "/Admin/settings/network": "../", "/admin/settings/sso/a.b%2Fc": "../../", "/admin/logs/log_1.log": "../"} {
		st, art, csp, b := get(p)
		if st != 200 || art != "text/html; charset=utf-8" || !strings.Contains(csp, "script-src 'self';") || !strings.Contains(b, `<base href="`+base+`">`) {
			t.Errorf("%s: %d %s %s", p, st, art, csp)
		}
	}
	for p, want := range map[string]string{"/admin/app.css": "text/css; charset=utf-8", "/admin/js/app.js": "text/javascript; charset=utf-8", "/admin/icon.svg": "image/svg+xml; charset=utf-8"} {
		if st, art, _, b := get(p); st != 200 || art != want || len(b) == 0 {
			t.Error(p, st, art)
		}
	}
	for _, p := range []string{"/admin/js/fehlt.js", "/admin/fehlt.css", "/admin/js/", "/admin/js/../../config.go"} {
		if st, _, _, _ := get(p); st != 404 && st != 301 {
			t.Error(p, st)
		}
	}
	st, k, _ := call(t, h, "GET", "/admin/js/app.js", "", "")
	if st != 200 || k.Get("ETag") == "" || k.Get("Cache-Control") != "no-cache" {
		t.Error(k)
	}
}

func TestStatsRoutes(t *testing.T) {
	t.Parallel()
	e := systemServer(t, func(d *Deps) {
		s, err := stats.New(t.Context(), d.Config, d.Store, d.Bus, d.Log)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		d.Stats = s
	})
	u := &store.User{ID: dto.NewID(), Name: "zuschauer"}
	if err := e.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	d := &store.Device{UserID: u.ID, AccessToken: dto.NewID().String(), AppName: "Test", AppVersion: "1", DeviceName: "Test", DeviceID: "gast", DateCreated: dto.Now(), DateModified: dto.Now(), LastActivity: dto.Now()}
	if err := e.Store.SaveDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	guest := d.AccessToken
	paths := []string{"/Instant/Status", "/Instant/Stats/Overview", "/Instant/Stats/Titles", "/Instant/Stats/History", "/Instant/Stats/Clients", "/Instant/Stats/Untouched", "/Instant/Stats/Options", "/Instant/Stats/Titles/" + dto.NewID().String()}
	for _, p := range paths {
		if st, _, _ := call(t, e.h, "GET", p, "", ""); st != 401 {
			t.Error(p, "ohne Anmeldung", st)
		}
		if st, _, _ := call(t, e.h, "GET", p, guest, ""); st != 403 {
			t.Error(p, "ohne Rechte", st)
		}
	}
	if st, _, _ := call(t, e.h, "DELETE", "/Instant/Stats/History", guest, ""); st != 403 {
		t.Error("löschen ohne Rechte", st)
	}
	user, film := dto.NewID(), dto.NewID()
	now := time.Now()
	for n := range 3 {
		if err := e.Store.SavePlaybacks(t.Context(), &store.Playback{ID: dto.NewID(), UserID: user, ItemID: film, Kind: dto.BaseItemKindMovie, Name: "Das Boot", Started: dto.At(now.Add(-time.Duration(n+1) * time.Hour)), Ended: dto.At(now),
			Seconds: 600, PositionTicks: 5, RunTimeTicks: 10, Completed: n == 0, Method: "DirectPlay", Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	var o struct {
		Totals struct{ Plays, Finished, Open int }
		Hours  [][]int64
	}
	e.do(200, "GET", "/Instant/Stats/Overview?days=7&timeZone=Europe/Berlin", e.tok, "", &o)
	if o.Totals.Plays != 3 || o.Totals.Finished != 1 || o.Totals.Open != 0 || len(o.Hours) != 7 || len(o.Hours[0]) != 24 {
		t.Errorf("%+v", o)
	}
	var l struct {
		Items            []struct{ Id, Name, UserName string }
		TotalRecordCount int
	}
	if e.do(200, "GET", "/Instant/Stats/History?limit=2&search="+url.QueryEscape("das b"), e.tok, "", &l); l.TotalRecordCount != 3 || len(l.Items) != 2 || l.Items[0].Name != "Das Boot" {
		t.Errorf("%+v", l)
	}
	newest := l.Items[0].Id
	if e.do(200, "GET", "/Instant/Stats/History?outcome=open&method=DirectPlay&reverse=true", e.tok, "", &l); l.TotalRecordCount != 2 || l.Items[0].Id == newest || l.Items[1].Id == newest {
		t.Errorf("%+v", l)
	}
	if e.do(200, "GET", "/Instant/Stats/History?reverse=true", e.tok, "", &l); l.TotalRecordCount != 3 || l.Items[2].Id != newest {
		t.Errorf("%+v", l)
	}
	if e.do(200, "GET", "/Instant/Stats/History?client=TV", e.tok, "", &l); l.TotalRecordCount != 0 {
		t.Errorf("%+v", l)
	}
	var clients []string
	if e.do(200, "GET", "/Instant/Stats/Clients", e.tok, "", &clients); len(clients) != 0 {
		t.Error(clients)
	}
	e.do(200, "GET", "/Instant/Stats/History?limit=1", e.tok, "", &l)
	e.do(204, "DELETE", "/Instant/Stats/History/"+l.Items[0].Id, e.tok, "")
	e.do(404, "DELETE", "/Instant/Stats/History/"+l.Items[0].Id, e.tok, "")
	if e.do(200, "GET", "/Instant/Stats/Titles?group=movies&sortBy=last&startIndex=5", e.tok, "", &l); l.TotalRecordCount != 1 || len(l.Items) != 0 {
		t.Errorf("%+v", l)
	}
	e.do(200, "GET", "/Instant/Stats/Titles/"+film.String(), e.tok, "", &struct{ Plays int }{})
	e.do(404, "GET", "/Instant/Stats/Titles/"+dto.NewID().String(), e.tok, "")
	var s struct {
		Cores    int
		Database struct{ Kind string }
	}
	if e.do(200, "GET", "/Instant/Status", e.tok, "", &s); s.Cores == 0 || s.Database.Kind == "" {
		t.Errorf("%+v", s)
	}
	b, _ := json.Marshal(map[string]any{"Enabled": false, "KeepDays": 30, "ExcludedUsers": []string{user.String()}})
	var opt statsOptionsDto
	if e.do(200, "POST", "/Instant/Stats/Options", e.tok, string(b), &opt); opt.Enabled || opt.KeepDays != 30 || len(opt.ExcludedUsers) != 1 {
		t.Errorf("%+v", opt)
	}
	e.do(204, "DELETE", "/Instant/Stats/History", e.tok, "")
	if e.do(200, "GET", "/Instant/Stats/History", e.tok, "", &l); l.TotalRecordCount != 0 {
		t.Errorf("%+v", l)
	}
}
