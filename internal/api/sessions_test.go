package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	filmMatrix  = "a880997dea1f94465483952e80ee310b"
	filmHeat    = "cc45e67cdd245f7ed1d3f38fc0ff4e48"
	unbekannter = "11111111111111111111111111111111"
)

type sitzungsTest struct {
	*Server
	t     testing.TB
	h     *httptest.Server
	tok   string
	admin *store.User
}

func sitzungen(t testing.TB) *sitzungsTest {
	t.Helper()
	s, h := testServer(t, func(d *Deps) {
		d.Sessions = session.New(session.Deps{Config: d.Config, Store: d.Store, Bus: d.Bus, Log: d.Log, ServerID: "server"})
		d.SyncPlay = d.Sessions.NewSyncPlay()
		d.Present = &present.Service{Config: d.Config, Store: d.Store, ServerID: "server", Log: d.Log}
		t.Cleanup(func() { d.SyncPlay.Close(); d.Sessions.Close() })
	})
	e := &sitzungsTest{Server: s, t: t, h: h}
	e.tok, e.admin = token(t, s)
	return e
}

// als meldet einen weiteren Benutzer an und liefert sein Token.
func (e *sitzungsTest) als(name string, f func(*store.User)) (string, *store.User) {
	e.t.Helper()
	u := store.NewUser(name)
	if f != nil {
		f(u)
	}
	if err := e.Store.AddUser(e.t.Context(), u); err != nil {
		e.t.Fatal(err)
	}
	r, err := e.Sessions.Login(e.t.Context(), u, session.Info{Client: "Test", Version: "1", DeviceID: "test", Device: "Test", Remote: "127.0.0.1"})
	if err != nil {
		e.t.Fatal(err)
	}
	return r.AccessToken, u
}

func (e *sitzungsTest) soll(status int, methode, pfad, tok, body string, ziel any) {
	e.t.Helper()
	n, _, b := call(e.t, e.h, methode, pfad, tok, body)
	if n != status {
		e.t.Fatalf("%s %s: %d statt %d: %s", methode, pfad, n, status, b)
	}
	if ziel != nil {
		if err := json.Unmarshal(b, ziel); err != nil {
			e.t.Fatalf("%s %s: %v: %s", methode, pfad, err, b)
		}
	}
}

// sitzung ist die Sitzung des Administrators.
func (e *sitzungsTest) sitzung(tok string) (s dto.SessionInfoDto) {
	e.t.Helper()
	var l []dto.SessionInfoDto
	e.soll(200, "GET", "/Sessions?deviceId=test", tok, "", &l)
	for _, x := range l {
		if x.UserId == e.admin.ID {
			return x
		}
	}
	return s
}

type meldung struct {
	MessageType string
	Data        json.RawMessage
}

func (e *sitzungsTest) socket(tok string) (naechste func(art string) json.RawMessage) {
	e.t.Helper()
	ws, _, err := websocket.Dial(e.t.Context(), strings.Replace(e.h.URL, "http", "ws", 1)+"/socket?ApiKey="+tok+"&deviceId=test", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { ws.CloseNow() })
	return func(art string) json.RawMessage {
		e.t.Helper()
		for {
			_, b, err := ws.Read(e.t.Context())
			if err != nil {
				e.t.Fatal(art, err)
			}
			var m meldung
			if err := json.Unmarshal(b, &m); err != nil {
				e.t.Fatal(err)
			}
			if m.MessageType == art {
				return m.Data
			}
		}
	}
}

func TestSessionRoutesAreRegistered(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	for _, l := range [][]ContractRoute{contract, legacy} {
		for _, r := range l {
			if strings.HasPrefix(r.Path, "/Sessions") || strings.HasPrefix(r.Path, "/SyncPlay") || strings.HasPrefix(r.Operation, "OnPlayback") || strings.HasPrefix(r.Path, "/UserPlayedItems") {
				if e.ops[r.Operation] == nil {
					t.Errorf("%s fehlt", r.Operation)
				}
			}
		}
	}
}

// WebSocketTests
func TestSocketNeedsToken(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	d, err := e.Store.DeviceByToken(t.Context(), e.tok)
	if err != nil {
		t.Fatal(err)
	}
	card, _, err := e.newTicket(t.Context(), dto.MustID(filmMatrix), d.UserID, Identity{Row: d})
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", "falsch", card} { // auch Karten öffnen keine Verbindung
		ws, a, err := websocket.Dial(t.Context(), strings.Replace(e.h.URL, "http", "ws", 1)+"/socket?ApiKey="+tok, nil)
		if err == nil {
			ws.CloseNow()
			t.Fatal("ohne Token verbunden")
		}
		if a == nil || a.StatusCode != http.StatusUnauthorized && a.StatusCode != http.StatusForbidden {
			t.Error(a, err)
		}
	}
}

func TestRemoteControlOverHTTP(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	naechste := e.socket(e.tok)
	naechste("ForceKeepAlive")
	id := e.sitzung(e.tok).Id
	e.soll(204, "POST", "/Sessions/Capabilities/Full", e.tok, `{"PlayableMediaTypes":["Video"],"SupportedCommands":["DisplayMessage"],"SupportsMediaControl":true,"IconUrl":"x"}`, nil)
	if s := e.sitzung(e.tok); !s.SupportsRemoteControl || s.Capabilities == nil || s.Capabilities.IconUrl != "x" || s.Capabilities.SupportsPersistentIdentifier {
		t.Errorf("%+v", s.Capabilities)
	}
	e.soll(204, "POST", "/Sessions/Capabilities?playableMediaTypes=Audio,Video&supportsMediaControl=true", e.tok, "", nil)
	if s := e.sitzung(e.tok); len(s.PlayableMediaTypes) != 2 || !s.Capabilities.SupportsPersistentIdentifier {
		t.Errorf("%+v", s.Capabilities)
	}

	var g dto.GeneralCommand
	lies := func(art string, ziel any) {
		t.Helper()
		if err := json.Unmarshal(naechste(art), ziel); err != nil {
			t.Fatal(err)
		}
	}
	e.soll(204, "POST", "/Sessions/"+id+"/Message", e.tok, `{"Text":"Hallo"}`, nil)
	if lies("GeneralCommand", &g); g.Arguments["Text"] != "Hallo" || g.Arguments["Header"] != "Message from Server" || !g.ControllingUserId.IsEmpty() {
		t.Errorf("%+v", g)
	}
	e.soll(400, "POST", "/Sessions/"+id+"/Message", e.tok, `{"Header":"x"}`, nil)
	e.soll(204, "POST", "/Sessions/"+id+"/Command/VolumeUp", e.tok, "", nil)
	if lies("GeneralCommand", &g); g.Name != dto.GeneralCommandTypeVolumeUp || g.ControllingUserId != e.admin.ID {
		t.Errorf("%+v", g)
	}
	e.soll(400, "POST", "/Sessions/"+id+"/Command/Quatsch", e.tok, "", nil)
	e.soll(204, "POST", "/Sessions/"+id+"/System/GoHome", e.tok, "", nil)
	e.soll(204, "POST", "/Sessions/"+id+"/Command", e.tok, `{"Name":"SetVolume","Arguments":{"Volume":"5"}}`, nil)
	if lies("GeneralCommand", &g); g.Name != dto.GeneralCommandTypeGoHome {
		t.Errorf("%+v", g)
	}
	if lies("GeneralCommand", &g); g.Arguments["Volume"] != "5" {
		t.Errorf("%+v", g)
	}
	e.soll(204, "POST", "/Sessions/"+id+"/Viewing?itemType=Movie&itemId="+filmMatrix+"&itemName=Matrix", e.tok, "", nil)
	lies("GeneralCommand", &g)
	e.soll(400, "POST", "/Sessions/"+id+"/Viewing?itemType=Movie", e.tok, "", nil)
	var p dto.PlayRequest
	e.soll(204, "POST", "/Sessions/"+id+"/Playing?playCommand=PlayNow&startPositionTicks=7&itemIds="+filmMatrix+","+filmHeat, e.tok, "", nil)
	if lies("Play", &p); len(p.ItemIds) != 2 || dto.V(p.StartPositionTicks) != 7 || p.ControllingUserId != e.admin.ID {
		t.Errorf("%+v", p)
	}
	e.soll(400, "POST", "/Sessions/"+id+"/Playing?playCommand=PlayNow", e.tok, "", nil)
	var z dto.PlaystateRequest
	e.soll(204, "POST", "/Sessions/"+id+"/Playing/Pause", e.tok, "", nil)
	if lies("Playstate", &z); z.Command != dto.PlaystateCommandPause {
		t.Errorf("%+v", z)
	}
	e.soll(404, "POST", "/Sessions/"+unbekannter+"/Playing/Pause", e.tok, "", nil)
	e.soll(204, "POST", "/Sessions/Viewing?itemId="+filmMatrix, e.tok, "", nil)
	if s := e.sitzung(e.tok); s.NowViewingItem == nil {
		t.Error("NowViewingItem fehlt")
	}

	anna, u := e.als("anna", func(u *store.User) { u.Policy.EnableRemoteControlOfOtherUsers = false })
	e.soll(403, "POST", "/Sessions/"+id+"/Playing/Pause", anna, "", nil)
	e.soll(204, "POST", "/Sessions/"+id+"/User/"+u.ID.String(), e.tok, "", nil)
	e.soll(204, "POST", "/Sessions/"+id+"/Playing/Pause", anna, "", nil)
	e.soll(204, "DELETE", "/Sessions/"+id+"/User/"+u.ID.String(), e.tok, "", nil)
	e.soll(403, "GET", "/Sessions?controllableByUserId="+e.admin.ID.String(), anna, "", nil)
	var l []dto.SessionInfoDto
	if e.soll(200, "GET", "/Sessions?activeWithinSeconds=960", anna, "", &l); len(l) != 1 || l[0].UserId != u.ID {
		t.Errorf("%+v", l)
	}
	e.soll(204, "POST", "/Sessions/Logout", anna, "", nil)
	e.soll(401, "GET", "/Sessions", anna, "", nil)
	e.soll(200, "GET", "/Sessions", e.tok, "", nil)
}

func TestPlaybackOverHTTP(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	stand := func() (d dto.UserItemDataDto) {
		t.Helper()
		e.soll(200, "GET", "/UserItems/"+filmHeat+"/UserData", e.tok, "", &d)
		return d
	}
	e.soll(204, "POST", "/Sessions/Playing", e.tok, `{"ItemId":"`+filmHeat+`","PlayMethod":"Transcode"}`, nil)
	s := e.sitzung(e.tok)
	if s.NowPlayingItem == nil || dto.V(s.PlayState.PlayMethod) != dto.PlayMethodDirectPlay {
		t.Errorf("ohne laufende Umwandlung: %+v", s.PlayState)
	}
	e.soll(204, "POST", "/Sessions/Playing/Progress", e.tok, `{"ItemId":"`+filmHeat+`","PositionTicks":300000000,"IsPaused":true}`, nil)
	if s = e.sitzung(e.tok); !s.PlayState.IsPaused || s.LastPausedDate == nil {
		t.Errorf("%+v", s)
	}
	e.soll(204, "POST", "/Sessions/Playing/Ping?playSessionId=x", e.tok, "", nil)
	e.soll(400, "POST", "/Sessions/Playing/Ping", e.tok, "", nil)
	e.soll(400, "POST", "/Sessions/Playing/Stopped", e.tok, `{"ItemId":"`+filmHeat+`","PositionTicks":-1}`, nil)
	e.soll(204, "POST", "/Sessions/Playing/Stopped", e.tok, `{"ItemId":"`+filmHeat+`"}`, nil)
	if d := stand(); !d.Played || d.PlayCount != 2 {
		t.Errorf("%+v", d)
	}
	e.soll(400, "POST", "/Sessions/Playing", e.tok, "", nil)
	e.soll(400, "POST", "/Sessions/Playing", e.tok, "{", nil)

	// die alten Wege
	alt := "/PlayingItems/" + filmHeat
	e.soll(204, "POST", alt+"?canSeek=true&playMethod=DirectStream", e.tok, "", nil)
	if s = e.sitzung(e.tok); !s.PlayState.CanSeek || dto.V(s.PlayState.PlayMethod) != dto.PlayMethodDirectStream {
		t.Errorf("%+v", s.PlayState)
	}
	e.soll(204, "POST", alt+"/Progress?positionTicks=300000000&isPaused=true&volumeLevel=30&repeatMode=RepeatAll", e.tok, "", nil)
	if s = e.sitzung(e.tok); dto.V(s.PlayState.VolumeLevel) != 30 || s.PlayState.RepeatMode != dto.RepeatModeRepeatAll {
		t.Errorf("%+v", s.PlayState)
	}
	e.soll(204, "DELETE", "/Users/"+e.admin.ID.String()+alt+"?positionTicks=0", e.tok, "", nil)
	if d := stand(); d.PlayCount != 3 {
		t.Errorf("%+v", d)
	}
}

// PlaystateControllerTests und die übrigen Nutzerdaten
func TestUserDataOverHTTP(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	var d dto.UserItemDataDto
	for _, m := range []string{"POST", "DELETE"} {
		e.soll(404, m, "/UserPlayedItems/"+filmMatrix+"?userId="+unbekannter, e.tok, "", nil)
		e.soll(404, m, "/UserPlayedItems/"+unbekannter, e.tok, "", nil)
	}
	e.soll(200, "POST", "/UserPlayedItems/"+filmMatrix+"?datePlayed=20260501120000", e.tok, "", &d)
	if !d.Played || d.PlayCount != 1 || d.LastPlayedDate == nil || d.LastPlayedDate.Year() != 2026 {
		t.Errorf("%+v", d)
	}
	d = dto.UserItemDataDto{}
	if e.soll(200, "DELETE", "/Users/"+e.admin.ID.String()+"/PlayedItems/"+filmMatrix, e.tok, "", &d); d.Played || d.PlayCount != 0 {
		t.Errorf("%+v", d)
	}
	if e.soll(200, "POST", "/UserFavoriteItems/"+filmMatrix, e.tok, "", &d); !d.IsFavorite {
		t.Errorf("%+v", d)
	}
	if e.soll(200, "POST", "/UserItems/"+filmMatrix+"/Rating?likes=true", e.tok, "", &d); !dto.V(d.Likes) {
		t.Errorf("%+v", d)
	}
	d = dto.UserItemDataDto{}
	if e.soll(200, "DELETE", "/UserItems/"+filmMatrix+"/Rating", e.tok, "", &d); d.Likes != nil || !d.IsFavorite {
		t.Errorf("%+v", d)
	}
	if e.soll(200, "DELETE", "/UserFavoriteItems/"+filmMatrix, e.tok, "", &d); d.IsFavorite {
		t.Errorf("%+v", d)
	}
	e.soll(200, "POST", "/UserFavoriteItems/00000000000000000000000000000000", e.tok, "", &d) // oberster Ordner
	if e.soll(200, "POST", "/UserItems/"+filmMatrix+"/UserData", e.tok, `{"PlaybackPositionTicks":5,"Played":true}`, &d); d.PlaybackPositionTicks != 5 || !d.Played {
		t.Errorf("%+v", d)
	}

	anna, u := e.als("anna", func(u *store.User) {
		u.Policy.EnableUserPreferenceAccess, u.Policy.EnableAllFolders = false, false
	})
	e.soll(403, "GET", "/UserItems/"+filmMatrix+"/UserData", anna, "", nil)
	e.soll(403, "GET", "/UserItems/"+filmMatrix+"/UserData?userId="+e.admin.ID.String(), anna, "", nil)
	e.soll(403, "POST", "/UserPlayedItems/"+filmMatrix+"?userId="+e.admin.ID.String(), anna, "", nil)
	e.soll(404, "POST", "/UserFavoriteItems/"+filmMatrix, anna, "", nil) // unsichtbar

	// Wer mitsieht, hat es danach auch gesehen.
	_, w := e.als("ben", nil)
	e.soll(204, "POST", "/Sessions/"+e.sitzung(e.tok).Id+"/User/"+w.ID.String(), e.tok, "", nil)
	e.soll(200, "POST", "/UserPlayedItems/"+filmMatrix, e.tok, "", nil)
	i, err := e.Store.Item(t.Context(), dto.MustID(filmMatrix))
	if err != nil {
		t.Fatal(err)
	}
	if x, err := e.Store.UserData(t.Context(), w.ID, i); err != nil || !x.Played {
		t.Errorf("%+v %v", x, err)
	}
	if x, err := e.Store.UserData(t.Context(), u.ID, i); err != nil || x.Played {
		t.Errorf("%+v %v", x, err)
	}
}

// SyncPlayControllerTests und SyncPlayLostWebSocketTests
func TestSyncPlayOverHTTP(t *testing.T) {
	t.Parallel()
	e := sitzungen(t)
	e.soll(401, "GET", "/SyncPlay/List", "", "", nil)
	e.soll(401, "GET", "/SyncPlay/List", "falsch", "", nil)
	var z dto.UtcTimeResponse
	if e.soll(200, "GET", "/GetUtcTime", "", "", &z); z.RequestReceptionTime.IsZero() || z.ResponseTransmissionTime.Before(z.RequestReceptionTime.Time) {
		t.Errorf("%+v", z)
	}
	verloren, trennen := context.WithCancel(t.Context())
	ws, _, err := websocket.Dial(t.Context(), strings.Replace(e.h.URL, "http", "ws", 1)+"/socket?ApiKey="+e.tok+"&deviceId=test", nil)
	if err != nil {
		t.Fatal(err)
	}
	context.AfterFunc(verloren, func() { ws.CloseNow() })
	defer trennen()
	e.soll(400, "POST", "/SyncPlay/New", e.tok, `{"GroupName":"`+strings.Repeat("x", 201)+`"}`, nil)
	var g dto.GroupInfoDto
	e.soll(200, "POST", "/SyncPlay/New", e.tok, `{"GroupName":"Kino"}`, &g)
	if g.GroupName != "Kino" || len(g.Participants) != 1 || g.Participants[0] != "admin" {
		t.Errorf("%+v", g)
	}
	var l []dto.GroupInfoDto
	if e.soll(200, "GET", "/SyncPlay/List", e.tok, "", &l); len(l) != 1 {
		t.Errorf("%+v", l)
	}
	e.soll(200, "GET", "/SyncPlay/"+g.GroupId.Dashed(), e.tok, "", &g)
	e.soll(404, "GET", "/SyncPlay/"+unbekannter, e.tok, "", nil)
	e.soll(204, "POST", "/SyncPlay/SetNewQueue", e.tok, `{"PlayingQueue":["`+filmMatrix+`"],"PlayingItemPosition":0,"StartPositionTicks":0}`, nil)
	for _, w := range []string{"Unpause", "Pause", "Stop"} {
		e.soll(204, "POST", "/SyncPlay/"+w, e.tok, "", nil)
	}
	e.soll(204, "POST", "/SyncPlay/Ping", e.tok, `{"Ping":20}`, nil)
	e.soll(400, "POST", "/SyncPlay/Ping", e.tok, "", nil)

	anna, _ := e.als("anna", func(u *store.User) { u.Policy.SyncPlayAccess = dto.SyncPlayUserAccessTypeNone })
	e.soll(403, "GET", "/SyncPlay/List", anna, "", nil)
	e.soll(403, "POST", "/SyncPlay/Pause", anna, "", nil)
	ben, _ := e.als("ben", nil)
	e.soll(204, "POST", "/SyncPlay/Join", ben, `{"GroupId":"`+g.GroupId.String()+`"}`, nil)
	if e.soll(200, "GET", "/SyncPlay/List", ben, "", &l); len(l) != 1 || len(l[0].Participants) != 2 {
		t.Errorf("%+v", l)
	}
	e.soll(403, "GET", "/Instant/Groups", anna, "", nil)
	var d []struct {
		GroupId dto.ID
		ItemId  *dto.ID
		Own     bool
		Members []struct{ Name, State string }
	}
	if e.soll(200, "GET", "/Instant/Groups", ben, "", &d); len(d) != 1 || d[0].GroupId != g.GroupId || !d[0].Own || len(d[0].Members) != 2 || d[0].Members[0].State == "" {
		t.Errorf("%+v", d)
	}
	e.soll(204, "POST", "/SyncPlay/Leave", ben, "", nil)
	if e.soll(200, "GET", "/Instant/Groups", ben, "", &d); len(d) != 1 || d[0].Own || len(d[0].Members) != 1 {
		t.Errorf("nach dem Verlassen: %+v", d)
	}

	// Anders als im Original bleibt der Platz nach einem Abriss eine Weile frei (Ablauf der Frist: syncplay.TestGrace).
	stand := func(want bool) {
		t.Helper()
		for range 500 {
			if e.soll(200, "GET", "/Instant/Groups", ben, "", &d); len(d) != 1 || len(d[0].Members) != 1 {
				t.Fatalf("%+v", d)
			}
			if (d[0].Members[0].State == "away") == want {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("Zustand %q, unterbrochen soll %v sein", d[0].Members[0].State, want)
	}
	stand(false)
	trennen()
	stand(true)
	ws, _, err = websocket.Dial(t.Context(), strings.Replace(e.h.URL, "http", "ws", 1)+"/socket?ApiKey="+e.tok+"&deviceId=test", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	stand(false)
}
