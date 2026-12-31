package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type fedServer struct {
	testing.TB
	*App
	h   *httptest.Server
	dir string
}

// fedStart baut einen vollständigen Server mit den Daten der Vergleichsaufnahme; ihre Filme liegen unter dir/medien.
func fedStart(t testing.TB, fresh bool) *fedServer {
	t.Helper()
	s := &fedServer{TB: t, dir: t.TempDir()}
	auspacken(t, s.dir)
	if fresh { // eigene Kennung, sonst wären beide derselbe Server
		if err := os.Remove(filepath.Join(s.dir, "data", "device.txt")); err != nil {
			t.Fatal(err)
		}
	}
	x, err := db.Open(t.Context(), filepath.Join(s.dir, "data", "jellyfin.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"BaseItems", "MediaStreamInfos"} {
		if _, err := x.Exec(t.Context(), `UPDATE "`+table+`" SET "Path" = ? || "Path" WHERE "Path" LIKE '/medien/%.%'`, s.dir); err != nil {
			t.Fatal(err)
		}
	}
	x.Close()
	p, err := config.NewPaths(s.dir, filepath.Join(s.dir, "config"), filepath.Join(s.dir, "cache"), filepath.Join(s.dir, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if s.App, err = Build(t.Context(), Options{Paths: p, Log: slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelInfo}))}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.App.Close)
	s.h = httptest.NewServer(s.App)
	t.Cleanup(s.h.Close)
	return s
}

func (s *fedServer) ask(method, path, token string, body any, into any) int {
	s.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	st, _, a := call(s, s.h, method, path, token, string(b))
	if into != nil {
		if st/100 != 2 {
			s.Fatalf("%s %s: %d %.300s", method, path, st, a)
		}
		if err := json.Unmarshal(a, into); err != nil {
			s.Fatalf("%s %s: %v %.300s", method, path, err, a)
		}
	}
	return st
}

type fedItem struct {
	Id, Name, Type, SeriesId, SeasonId, ParentId, Path, Overview, OfficialRating string
	Genres                                                                       []string
	People                                                                       []struct{ Name, Role, Type string }
	Studios                                                                      []struct{ Name string }
	MediaSources                                                                 []struct {
		Id, Name, Path, Container string
		MediaStreams              []struct{ Type, Codec, Language string }
	}
	Chapters       []struct{ Name string }
	ImageTags      map[string]string
	ProviderIds    map[string]string
	RunTimeTicks   int64
	IndexNumber    int
	ProductionYear int
	ChildCount     int
	CanDelete      bool
	CanDownload    bool
	LocationType   string
}

func (s *fedServer) items(token, query string) []fedItem {
	s.Helper()
	var r struct{ Items []fedItem }
	s.ask("GET", "/Items?recursive=true&fields=Genres,People,Studios,MediaSources,MediaStreams,Chapters,Path,Overview,ProviderIds,ParentId,CanDelete,CanDownload,ChildCount&sortBy=SortName,Path&"+query, token, nil, &r)
	return r.Items
}

func (s *fedServer) library(token, name string) string {
	s.Helper()
	var r struct{ Items []fedItem }
	s.ask("GET", "/UserViews", token, nil, &r)
	var names []string
	for _, i := range r.Items {
		if i.Name == name {
			return i.Id
		}
		names = append(names, i.Name)
	}
	s.Fatalf("Bibliothek „%s“ fehlt, da sind %q", name, names)
	return ""
}

func (s *fedServer) sync(id dto.ID) {
	s.Helper()
	if err := s.Remote.Sync(s.Context(), id, func(float64) {}); err != nil {
		s.Fatal(err)
	}
}

// get lädt eine Adresse ohne Anmeldung im Kopf und folgt Weiterleitungen. host ist der Rechner, der zuletzt geantwortet hat.
func (s *fedServer) get(address string, header ...string) (status int, host string, body []byte) {
	s.Helper()
	if strings.HasPrefix(address, "/") {
		address = s.h.URL + address
	}
	r, err := http.NewRequestWithContext(s.Context(), "GET", address, nil)
	if err != nil {
		s.Fatal(err)
	}
	for n := 0; n+1 < len(header); n += 2 {
		r.Header.Set(header[n], header[n+1])
	}
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		s.Fatal(err)
	}
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	if err != nil {
		s.Fatal(err)
	}
	return a.StatusCode, a.Request.URL.Host, b
}

const fedProfile = `{"MaxStreamingBitrate":20000000,"DirectPlayProfiles":[%s],"TranscodingProfiles":[{"Container":"ts","Type":"Video","VideoCodec":"h264","AudioCodec":"aac","Protocol":"hls","Context":"Streaming","MaxAudioChannels":"2","BreakOnNonKeyFrames":true}],"SubtitleProfiles":[{"Format":"vtt","Method":"External"}]}`

func TestFederation(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg fehlt")
	}
	b, a := fedStart(t, false), fedStart(t, true)
	if a.ID == b.ID {
		t.Fatal("beide Server haben dieselbe Kennung")
	}
	const admin = "x9"
	movie := filepath.Join(b.dir, "medien/Filme/The Matrix (1999)/The Matrix (1999).mp4")
	if err := os.MkdirAll(filepath.Dir(movie), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=60", "-f", "lavfi", "-i", "sine=440:d=60",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "48", "-preset", "ultrafast", "-c:a", "aac", "-ac", "2", movie).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	data, err := os.ReadFile(movie)
	if err != nil {
		t.Fatal(err)
	}

	// Verbinden
	b.ask("POST", "/Users/New", admin, map[string]string{"Name": "verbund", "Password": "geheim-1"}, &struct{}{})
	if st := a.ask("POST", "/Instant/Servers", admin, map[string]string{"Url": b.h.URL, "Username": "verbund", "Password": "falsch"}, nil); st != 400 {
		t.Errorf("falsches Passwort: %d", st)
	}
	if st := a.ask("POST", "/Instant/Servers", admin, map[string]string{"Url": a.h.URL, "Username": "admin", "Password": "x"}, nil); st != 400 {
		t.Errorf("mit sich selbst: %d", st)
	}
	if st := a.ask("GET", "/Instant/Servers", "x10", nil, nil); st != 403 {
		t.Errorf("Liste ohne Rechte: %d", st)
	}
	var x remoteServerDto
	a.ask("POST", "/Instant/Servers", admin, map[string]string{"Name": "Bei B", "Url": b.h.URL + "/", "Username": "verbund", "Password": "geheim-1"}, &x)
	if !x.IsInstant || x.UserName != "verbund" || x.ServerId != b.ID || len(x.Libraries) != 5 {
		t.Fatalf("Verbindung: %+v", x)
	}
	a.sync(x.Id)
	if s := a.Remote.Server(x.Id); s.LastError != "" || s.LastSync.IsZero() {
		t.Fatalf("Stand: %+v", s)
	}

	// Inhalte: überall dasselbe wie beim anderen Server, nur unter eigener Kennung
	here := map[string]string{} // Kennung bei B → Kennung bei A
	for _, name := range []string{"Filme", "Serien", "Musik", "Fotos"} {
		want, got := b.items(admin, "parentId="+b.library(admin, name)), a.items(admin, "parentId="+a.library(admin, name+" (Bei B)"))
		// Der Medienordner steht mit in der Liste, hier unter dem Namen dieses Servers
		want = slices.DeleteFunc(want, func(i fedItem) bool { return i.Type == "Folder" && i.Name == name })
		got = slices.DeleteFunc(got, func(i fedItem) bool { return i.Type == "Folder" && i.Name == name+" (Bei B)" })
		if len(want) == 0 || len(want) != len(got) {
			t.Errorf("%s: %d statt %d Einträge", name, len(got), len(want))
			for _, i := range got {
				t.Log(i.Type, i.Name, i.Path)
			}
			continue
		}
		short := func(i fedItem) string {
			var l []string
			for _, q := range i.MediaSources {
				l = append(l, fmt.Sprint(q.Container, q.MediaStreams))
			}
			slices.Sort(l)
			slices.Sort(i.Genres)
			return fmt.Sprint(i.Type, i.Name, i.ProductionYear, i.IndexNumber, i.RunTimeTicks, i.OfficialRating, i.Genres, i.Studios, i.People, i.ProviderIds, len(i.Chapters), i.ChildCount, len(i.ImageTags), i.LocationType, l)
		}
		// Gleichnamige stehen in beliebiger Reihenfolge
		order := func(x, y fedItem) int { return strings.Compare(short(x), short(y)) }
		slices.SortFunc(want, order)
		slices.SortFunc(got, order)
		for n := range want {
			if s, i := short(want[n]), short(got[n]); s != i {
				t.Errorf("%s:\n  B %s\n  A %s", name, s, i)
			}
			if got[n].CanDelete || got[n].CanDownload != want[n].CanDownload {
				t.Errorf("%s: löschbar %v, herunterladbar %v", got[n].Name, got[n].CanDelete, got[n].CanDownload)
			}
			here[want[n].Id] = got[n].Id
		}
	}
	find := func(l []fedItem, name string) fedItem {
		t.Helper()
		n := slices.IndexFunc(l, func(i fedItem) bool { return i.Name == name })
		if n < 0 {
			t.Fatalf("%s fehlt", name)
		}
		return l[n]
	}
	films := "parentId=" + a.library(admin, "Filme (Bei B)")
	matrix, there := find(a.items(admin, films), "Matrix"), find(b.items(admin, "includeItemTypes=Movie"), "Matrix")
	if here[there.Id] != matrix.Id {
		t.Errorf("Kennung %s statt %s", matrix.Id, here[there.Id])
	}

	// Ein zweiter Abgleich ändert nichts
	links, err := a.Store.RemoteLinks(t.Context(), x.Id)
	if err != nil {
		t.Fatal(err)
	}
	saved := func() string {
		i, err := a.Store.Item(t.Context(), dto.MustID(matrix.Id))
		if err != nil || i == nil {
			t.Fatal("Matrix fehlt", err)
		}
		return i.DateLastSaved.String()
	}
	before := saved()
	a.sync(x.Id)
	if l, _ := a.Store.RemoteLinks(t.Context(), x.Id); len(l) != len(links) || saved() != before {
		t.Errorf("zweiter Abgleich: %d statt %d Einträge, Matrix neu gespeichert: %v", len(l), len(links), saved() != before)
	}

	// Ein neues Bild kommt an
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg=="
	upload := func(id string) {
		r, _ := http.NewRequestWithContext(t.Context(), "POST", b.h.URL+"/Items/"+id+"/Images/Primary", strings.NewReader(pixel))
		r.Header.Set("Content-Type", "image/png")
		r.Header.Set("Authorization", `MediaBrowser Token="`+admin+`"`)
		if res, err := http.DefaultClient.Do(r); err != nil || res.StatusCode != 204 {
			t.Fatal("Bild hochladen", err, res)
		}
	}
	upload(there.Id)
	shows := b.items(admin, "includeItemTypes=Series")
	for _, i := range shows {
		upload(i.Id)
	}
	a.sync(x.Id)
	if st, host, img := a.get("/Items/" + matrix.Id + "/Images/Primary?format=Png"); st != 200 || !strings.HasSuffix(a.h.URL, host) || !strings.HasPrefix(string(img), "\x89PNG") {
		raw, _ := base64.StdEncoding.DecodeString(pixel)
		t.Errorf("Bild: %d von %s, %d Bytes (Vorlage %d)", st, host, len(img), len(raw))
	}

	// Das Bild einer Serie lässt ihre Staffeln und Folgen, wo sie sind; was früher verstellt wurde, berichtigt der Abgleich
	count := func(s *fedServer, id, what string) int {
		var r struct{ Items []fedItem }
		s.ask("GET", "/Shows/"+id+"/"+what, admin, nil, &r)
		return len(r.Items)
	}
	parts := func(when string) {
		t.Helper()
		for _, i := range shows {
			for _, what := range []string{"Seasons", "Episodes"} {
				if want, got := count(b, i.Id, what), count(a, here[i.Id], what); got != want || want == 0 {
					t.Errorf("%s, %s: %d statt %d %s", when, i.Name, got, want, what)
				}
			}
		}
	}
	for _, i := range shows {
		if st, _, _ := a.get("/Items/" + here[i.Id] + "/Images/Primary"); st != 200 {
			t.Errorf("Bild von %s: %d", i.Name, st)
		}
	}
	parts("nach dem Bild")
	if _, err := a.Store.DB.Exec(t.Context(), `UPDATE "BaseItems" SET "PresentationUniqueKey" = 'verstellt-' || "Id" WHERE "Type" IN (?, ?)`, store.TypeName(dto.BaseItemKindSeries), store.TypeName(dto.BaseItemKindSeason)); err != nil {
		t.Fatal(err)
	}
	a.sync(x.Id)
	parts("nach dem Abgleich")

	// Abspielen, erst durch A, dann direkt bei B
	hostA, hostB := strings.TrimPrefix(a.h.URL, "http://"), strings.TrimPrefix(b.h.URL, "http://")
	for _, mode := range []string{remote.ModeProxy, remote.ModeDirect} {
		if st := a.ask("POST", "/Instant/Servers/"+x.Id.String(), admin, map[string]string{"Mode": mode}, nil); st != 204 {
			t.Fatalf("Modus %s: %d", mode, st)
		}
		want := hostA
		if mode == remote.ModeDirect {
			want = hostB
		}
		info := func(direct string) dto.PlaybackInfoResponse {
			var r dto.PlaybackInfoResponse
			a.ask("POST", "/Items/"+matrix.Id+"/PlaybackInfo", admin, json.RawMessage(`{"DeviceProfile":`+fmt.Sprintf(fedProfile, direct)+`}`), &r)
			if len(r.MediaSources) != 1 || r.PlaySessionId == "" {
				t.Fatalf("PlaybackInfo: %+v", r)
			}
			return r
		}
		q := info(`{"Container":"mp4","Type":"Video","VideoCodec":"h264","AudioCodec":"aac"}`).MediaSources[0]
		if q.Id != matrix.Id || !q.SupportsDirectPlay || q.IsRemote || q.Protocol != dto.MediaProtocolFile || strings.Contains(q.Path, b.dir) {
			t.Errorf("Quelle: %s direkt %v fern %v %s %s", q.Id, q.SupportsDirectPlay, q.IsRemote, q.Protocol, q.Path)
		}
		static := "/Videos/" + matrix.Id + "/stream.mp4?static=true&mediaSourceId=" + q.Id + "&ApiKey=" + admin
		if st, host, got := a.get(static); st != 200 || host != want || string(got) != string(data) {
			t.Errorf("%s: Datei %d von %s, %d statt %d Bytes", mode, st, host, len(got), len(data))
		}
		if st, host, got := a.get(static, "Range", "bytes=1000-1999"); st != 206 || host != want || string(got) != string(data[1000:2000]) {
			t.Errorf("%s: Ausschnitt %d von %s, %d Bytes", mode, st, host, len(got))
		}
		play := info("")
		hls := play.MediaSources[0].TranscodingUrl
		if !strings.Contains(hls, matrix.Id) && !strings.Contains(hls, dto.MustID(matrix.Id).String()) || strings.Contains(hls, there.Id) || !strings.Contains(hls, "ApiKey="+admin) {
			t.Fatalf("%s: Adresse %s", mode, hls)
		}
		at := a.h.URL + hls
		for _, what := range []string{"Einstieg", "Liste", "Abschnitt"} {
			st, host, got := a.get(at)
			if st != 200 || host != want {
				t.Fatalf("%s: %s %d von %s: %.300s", mode, what, st, host, got)
			}
			if what == "Abschnitt" {
				p := filepath.Join(t.TempDir(), "x.ts")
				if err := os.WriteFile(p, got, 0o600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", p).CombinedOutput(); err != nil || !strings.Contains(string(out), "h264") {
					t.Errorf("%s: Abschnitt nicht abspielbar: %v %s", mode, err, out)
				}
				break
			}
			if strings.Contains(string(got), a.Remote.Server(x.Id).Token) {
				t.Fatalf("%s: der Zugang zum anderen Server steht in der Antwort", mode)
			}
			if mode == remote.ModeProxy && strings.Contains(string(got), there.Id) {
				t.Errorf("%s: fremde Kennung in der Liste: %.300s", mode, got)
			}
			base := at
			if mode == remote.ModeDirect { // relativ zu der Adresse, die zuletzt geantwortet hat
				base = lastAddress(t, at)
			}
			l := uris(t, base, got)
			if len(l) == 0 {
				t.Fatalf("%s: leere Liste %s", mode, got)
			}
			at = l[0]
		}
		if st := a.ask("DELETE", "/Videos/ActiveEncodings?deviceId=test&playSessionId="+play.PlaySessionId, admin, nil, nil); st != 204 {
			t.Errorf("%s: Beenden %d", mode, st)
		}
	}

	// Eine Karte öffnet genau einen Titel
	var k struct{ Ticket, Id string }
	b.ask("POST", "/Instant/Tickets", admin, map[string]string{"ItemId": there.Id}, &k)
	heat := find(b.items(admin, "includeItemTypes=Movie"), "Heat (aus NFO)")
	for _, id := range []string{there.Id, heat.Id} {
		if err := b.Store.SaveTrickplay(t.Context(), dto.MustID(id), dto.TrickplayInfoDto{Width: 320, Height: 180, TileWidth: 10, TileHeight: 10, ThumbnailCount: 5, Interval: 10000, Bandwidth: 1}); err != nil {
			t.Fatal(err)
		}
	}
	tiles := "/Videos/" + there.Id + "/Trickplay/320/tiles.m3u8?ApiKey=" + k.Ticket
	for path, want := range map[string]int{
		tiles:                                200,
		tiles + "&mediaSourceId=" + there.Id: 200,
		tiles + "&mediaSourceId=" + heat.Id:  401,
		"/Videos/" + there.Id + "/" + there.Id + "/Subtitles/0/Stream.vtt?itemId=" + heat.Id + "&ApiKey=" + k.Ticket:                                  401,
		"/Videos/" + there.Id + "/stream.mp4?static=true&live%C5%BFtreamId=x&ApiKey=" + k.Ticket:                                                      401,
		"/Videos/" + there.Id + "/stream.mp4?static=true&playSessionId=eigene&mediaSourceId=" + dto.MustID(there.Id).Dashed() + "&ApiKey=" + k.Ticket: 200,
		"/Videos/" + there.Id + "/stream.mp4?static=true&ApiKey=" + k.Ticket:                                                                          200,
		"/Items/" + there.Id + "/Download?ApiKey=" + k.Ticket:                                                                                         200,
		"/Items/" + heat.Id + "/Download?ApiKey=" + k.Ticket:                                                                                          401,
		"/Items/" + there.Id + "/Download?ApiKey=" + k.Ticket[:len(k.Ticket)-2]:                                                                       401,
		"/Items/" + there.Id + "?ApiKey=" + k.Ticket:                                                                                                  401,
		"/Users/Me?ApiKey=" + k.Ticket:                                                                                                                401,
		"/System/Info?ApiKey=" + url.QueryEscape(k.Ticket):                                                                                            401,
		"/Items/" + there.Id + "/Download?ApiKey=" + ticketPrefix + k.Ticket[3:40]:                                                                    401,
	} {
		if st, _, _ := b.get(path); st != want {
			t.Errorf("Karte %s: %d statt %d", path, st, want)
		}
	}
	for plays, want := range map[string]int{"playSessionId=eigene": 204, "playSessionId=fremde": 401, "playSessionId=fremde&playSessionId=eigene": 401, "": 401} {
		if st, _, _ := call(t, b.h, "DELETE", "/Videos/ActiveEncodings?deviceId=x&"+plays+"&ApiKey="+k.Ticket, "", ""); st != want {
			t.Errorf("Karte beendet %q: %d statt %d", plays, st, want)
		}
	}
	// Sie endet mit dem Zugang, mit dem sie geholt wurde
	b.ask("POST", "/Auth/Keys?app=Karten", admin, nil, nil)
	var keys dto.AuthenticationInfoQueryResult
	b.ask("GET", "/Auth/Keys", admin, nil, &keys)
	key := keys.Items[len(keys.Items)-1].AccessToken
	d, err := b.Store.DeviceByToken(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	b.ask("POST", "/Instant/Tickets?userId="+d.UserID.String(), key, map[string]string{"ItemId": there.Id}, &k)
	for _, want := range []int{200, 401} {
		if st, _, _ := b.get("/Items/" + there.Id + "/Download?ApiKey=" + k.Ticket); st != want {
			t.Errorf("Karte eines Schlüssels: %d statt %d", st, want)
		}
		b.ask("DELETE", "/Auth/Keys/"+key, admin, nil, nil)
	}

	// Ändern geht nur dort, wo der Titel liegt
	for _, w := range [][2]string{{"DELETE", "/Items/" + matrix.Id}, {"DELETE", "/Items?ids=" + matrix.Id}, {"POST", "/Items/" + matrix.Id}, {"DELETE", "/Items/" + matrix.Id + "/Images/Primary"}} {
		if st := a.ask(w[0], w[1], admin, map[string]string{"Name": "x"}, nil); st != 400 {
			t.Errorf("%s %s: %d", w[0], w[1], st)
		}
	}

	// Ein weiterer Server sieht hier nur Eigenes, sonst liefen Titel im Kreis
	r, _ := http.NewRequestWithContext(t.Context(), "GET", a.h.URL+"/UserViews", nil)
	r.Header.Set("Authorization", `MediaBrowser Token="`+admin+`"`)
	r.Header.Set(remote.PeerHeader, "1")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	views, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(string(views), "Bei B") || !strings.Contains(string(views), "Filme") {
		t.Errorf("Ansichten für einen anderen Server: %.300s", views)
	}

	// Rechte: Ohne Freigabe der Bibliothek bleibt der Titel verborgen
	if st := a.ask("GET", "/Items/"+matrix.Id, "x10", nil, nil); st != 404 && st != 401 {
		t.Errorf("Kind sieht Matrix: %d", st)
	}

	// Gelöschtes verschwindet, Gemerktes bleibt nach dem Trennen und Wiederverbinden erhalten
	if _, err := b.Store.Delete(t.Context(), dto.MustID(heat.Id)); err != nil {
		t.Fatal(err)
	}
	a.ask("POST", "/UserFavoriteItems/"+matrix.Id, admin, nil, &struct{}{})
	a.sync(x.Id)
	if l := a.items(admin, films); slices.ContainsFunc(l, func(i fedItem) bool { return i.Name == heat.Name }) {
		t.Error("Heat ist noch da")
	}
	own := len(a.items(admin, "includeItemTypes=Movie,Series,Episode,Audio"))
	if st := a.ask("DELETE", "/Instant/Servers/"+x.Id.String(), admin, nil, nil); st != 204 {
		t.Fatalf("Trennen: %d", st)
	}
	left := a.items(admin, "includeItemTypes=Movie,Series,Episode,Audio")
	if len(left) == 0 || len(left) >= own || slices.ContainsFunc(left, func(i fedItem) bool { return i.Id == matrix.Id }) {
		t.Errorf("nach dem Trennen %d von %d Titeln", len(left), own)
	}
	if n := countRemote(t, a.Store); n != 0 {
		t.Errorf("%d Reste nach dem Trennen", n)
	}
	a.ask("POST", "/Instant/Servers", admin, map[string]string{"Name": "Bei B", "Url": b.h.URL, "Username": "verbund", "Password": "geheim-1"}, &x)
	a.sync(x.Id)
	var again struct{ UserData struct{ IsFavorite bool } }
	a.ask("GET", "/Items/"+matrix.Id, admin, nil, &again)
	if !again.UserData.IsFavorite {
		t.Error("Favorit ging beim Trennen verloren")
	}
}

// Was der andere Server schickt, erscheint unter der Adresse dieses Servers: Typen, Kopfzeilen und Adressen sind deshalb beschränkt.
func TestFederationAnswers(t *testing.T) {
	t.Parallel()
	b, a := fedStart(t, false), fedStart(t, true)
	const admin = "x9"
	const list = "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-DEFINE:NAME=\"x\",VALUE=\"https://fremd\"\n#EXT-X-MAP:URI=\"init.mp4?a=1\"\n#EXT-X-KEY:METHOD=AES-128,URI=\"https://fremd/k\"\n" +
		"#EXT-X-MEDIA:TYPE=AUDIO, uri =\"//fremd/a\"\n#EXTINF:3,\nhls1/0.ts\n#EXTINF:3,\nhttps://fremd/1.ts\n//fremd/2.ts\n////fremd/3.ts\ndata:video/mp2t,x\n#EXTINF:3,\nHIER/hls1/4.ts?b=2\n#EXT-X-ENDLIST\n"
	var gate *httptest.Server
	gate = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Set-Cookie", "a=b")
		h.Set("Content-Disposition", `inline; filename="x.html"`)
		switch p := strings.ToLower(r.URL.Path); {
		case strings.HasSuffix(p, "/main.m3u8"), strings.HasSuffix(p, "/master.m3u8"):
			h.Set("Content-Type", map[bool]string{true: "text/plain", false: "application/vnd.apple.mpegurl"}[strings.HasSuffix(p, "/master.m3u8")])
			_, _ = io.WriteString(w, strings.ReplaceAll(list, "HIER", gate.URL))
		case strings.HasSuffix(p, "/stream"), strings.HasSuffix(p, "/download"):
			h.Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<p>")
		case strings.HasSuffix(p, "/stream.mp4"):
			h.Set("Content-Type", "video/mp4")
			_, _ = io.WriteString(w, "film")
		default:
			h.Del("Content-Disposition")
			b.ServeHTTP(w, r)
		}
	}))
	defer gate.Close()
	b.ask("POST", "/Users/New", admin, map[string]string{"Name": "verbund", "Password": "geheim-1"}, &struct{}{})
	var x remoteServerDto
	a.ask("POST", "/Instant/Servers", admin, map[string]string{"Name": "Bei B", "Url": gate.URL, "Username": "verbund", "Password": "geheim-1"}, &x)
	a.sync(x.Id)
	if st := a.ask("POST", "/Instant/Servers/"+x.Id.String(), admin, map[string]string{"Mode": remote.ModeProxy}, nil); st != 204 {
		t.Fatal(st)
	}
	l := a.items(admin, "includeItemTypes=Movie&parentId="+a.library(admin, "Filme (Bei B)"))
	if len(l) == 0 {
		t.Fatal("keine Filme")
	}
	id := l[0].Id
	for path, want := range map[string]string{
		"/Videos/" + id + "/stream?static=true":     "application/octet-stream",
		"/Videos/" + id + "/stream.mp4?static=true": "video/mp4",
		"/Items/" + id + "/Download":                "application/octet-stream",
	} {
		st, h, _ := call(t, a.h, "GET", path, admin, "")
		if st != 200 || h.Get("Content-Type") != want || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || h.Get("Set-Cookie") != "" {
			t.Errorf("%s: %d %v", path, st, h)
		}
		if d := h.Get("Content-Disposition"); strings.HasPrefix(d, "attachment; filename=") != strings.HasSuffix(path, "/Download") || strings.Contains(d, "x.html") {
			t.Errorf("%s: %q", path, d)
		}
	}
	const want = "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"init.mp4?a=1&ApiKey=x9\"\n#EXTINF:3,\nhls1/0.ts?ApiKey=x9\n#EXTINF:3,\n#EXTINF:3,\n/hls1/4.ts?b=2&ApiKey=x9\n#EXT-X-ENDLIST\n"
	for _, name := range []string{"main", "master"} { // auch unter falschem Typ
		if st, h, got := call(t, a.h, "GET", "/Videos/"+id+"/"+name+".m3u8?ApiKey="+admin, "", ""); st != 200 || string(got) != want || h.Get("Content-Type") != "application/vnd.apple.mpegurl" {
			t.Errorf("Liste %s: %d %v\n%s", name, st, h, got)
		}
	}
}

func countRemote(t *testing.T, s *store.Store) (n int) {
	t.Helper()
	if err := s.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM "BaseItems" WHERE "ExternalServiceId" LIKE 'instant:%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func lastAddress(t *testing.T, address string) string {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, _ := http.NewRequestWithContext(t.Context(), "GET", address, nil)
	res, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if l := res.Header.Get("Location"); l != "" {
		return l
	}
	return address
}
