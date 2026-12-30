package api

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// question ist eine aufgenommene Anfrage an das Original (testdata/playback/erzeugen.py).
type question struct {
	Art, M, Pfad, Wer string
	Profil            string
	Body              json.RawMessage
	Fern              bool
	Kopf, Antwortkopf map[string]string
	Status            int
	Antwort           json.RawMessage
}

// playbackEnv ist ein Server mit Datenbank und Einstellungen der Aufnahme.
type playbackEnv struct {
	testing.TB
	*Server
	dir   string
	IDs   map[string]string
	Token map[string]string

	Fragen    []question
	Protokoll []dto.ActivityLogEntry
}

func newPlayback(t testing.TB) *playbackEnv {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg fehlt")
	}
	e := &playbackEnv{TB: t, dir: t.TempDir()}
	f, err := os.Open("testdata/playback/original.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err == nil && h.Name == "antworten.json" {
			err = json.Unmarshal(b, &struct {
				IDs, Token *map[string]string
				Fragen     *[]question
				Protokoll  *[]dto.ActivityLogEntry
			}{&e.IDs, &e.Token, &e.Fragen, &e.Protokoll})
		} else if p := filepath.Join(e.dir, filepath.Base(filepath.Dir(h.Name)), filepath.Base(h.Name)); err == nil {
			if err = os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
				err = os.WriteFile(p, b, 0o644)
			}
		}
		if err != nil {
			t.Fatal(h.Name, err)
		}
	}
	p, err := config.NewPaths(e.dir, filepath.Join(e.dir, "config"), filepath.Join(e.dir, "cache"), filepath.Join(e.dir, "log"), "", ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	k, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), filepath.Join(p.Data(), "jellyfin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	log := slog.New(slog.DiscardHandler)
	d := Deps{Config: k, Store: store.New(x, store.Paths{Data: p.Program, Metadata: p.Metadata()}), Net: network.New(k.Network(), "", log), Bus: &event.Bus{}, Log: log}
	d.Media = media.New(k, d.Store)
	d.Probe = probe.New(probe.Config{FFmpegPath: ffmpeg, FFprobePath: probe.FFprobePath(ffmpeg), DataPath: p.Data(), TempPath: t.TempDir(),
		Texts: media.Texts(k.Server().UICulture)}, nil)
	t.Cleanup(d.Probe.Close)
	d.Library = library.New(library.Deps{Config: k, Store: d.Store, Bus: d.Bus, Probe: d.Probe, Log: log})
	t.Cleanup(d.Library.Close)
	d.Present = &present.Service{Config: k, Store: d.Store, Media: d.Media, Library: d.Library, Log: log}
	d.Sessions = session.New(session.Deps{Config: k, Store: d.Store, Bus: d.Bus, Log: log})
	t.Cleanup(d.Sessions.Close)
	if err := BuildTranscode(t.Context(), &d, FFmpegPath(k)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Transcode.Close)
	if e.Server, err = New(d); err != nil {
		t.Fatal(err)
	}
	return e
}

// item ist die Kennung eines Eintrags der Aufnahme.
func (e *playbackEnv) item(name string) dto.ID { return dto.MustID(e.IDs[name]) }

// ask schickt eine Anfrage am Netz vorbei, wer steht für den Benutzer der Aufnahme.
func (e *playbackEnv) ask(method, path, wer string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	e.Helper()
	r := httptest.NewRequestWithContext(e.Context(), method, path, strings.NewReader(string(body)))
	r.RemoteAddr = "127.0.0.1:1"
	device := "wiedergabe"
	if wer != "admin" && wer != "" && wer != "schluessel" {
		device += "-" + wer
	}
	auth := `MediaBrowser Client="Test", Device="Test", DeviceId="` + device + `", Version="1"`
	if wer != "" {
		auth += `, Token="` + e.Token[wer] + `"`
	}
	r.Header.Set("Authorization", auth)
	if len(body) > 0 {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, r)
	return w
}

// info fragt PlaybackInfo ab.
func (e *playbackEnv) info(item dto.ID, wer, profile string, extra map[string]any) *dto.PlaybackInfoResponse {
	e.Helper()
	body := map[string]any{"DeviceProfile": deviceProfile(e.TB, profile)}
	for k, v := range extra {
		body[k] = v
	}
	b, err := json.Marshal(body)
	if err != nil {
		e.Fatal(err)
	}
	w := e.ask("POST", "/Items/"+item.String()+"/PlaybackInfo", wer, b, nil)
	var a dto.PlaybackInfoResponse
	if w.Code != 200 || dto.Decode(w.Body, &a) != nil {
		e.Fatalf("%s %s: %d %s", item, profile, w.Code, w.Body)
	}
	return &a
}

func deviceProfile(t testing.TB, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("../stream/testdata/DeviceProfile-" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(strings.TrimPrefix(string(b), "\ufeff"))
}

var playSession = regexp.MustCompile(`"PlaySessionId":"([0-9a-f]{32})"`)

// comparable liest eine Antwort und ersetzt die zufällige Kennung der Wiedergabe.
func comparable(t testing.TB, b []byte) any {
	t.Helper()
	if m := playSession.FindSubmatch(b); m != nil {
		b = []byte(strings.ReplaceAll(string(b), string(m[1]), "SITZUNG"))
	}
	var v any
	if len(b) > 0 {
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%v: %.200s", err, b)
		}
	}
	return v
}

// differences nennt die Stellen, an denen sich zwei JSON-Werte unterscheiden.
func differences(path string, got, want any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			break
		}
		var l []string
		for k, v := range w {
			if x, ok := g[k]; ok {
				l = append(l, differences(path+"."+k, x, v)...)
			} else if v != nil {
				l = append(l, fmt.Sprintf("%s.%s fehlt, im Original %v", path, k, v))
			}
		}
		for k, v := range g {
			if _, ok := w[k]; !ok && v != nil {
				l = append(l, fmt.Sprintf("%s.%s = %v zu viel", path, k, v))
			}
		}
		return l
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			break
		}
		var l []string
		for i := range w {
			l = append(l, differences(path+"["+strconv.Itoa(i)+"]", g[i], w[i])...)
		}
		return l
	default:
		if got == want {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s\n      hier     %v\n      Original %v", path, got, want)}
}

func TestPlaybackInfoOriginal(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	n, bad := 0, 0
	for _, q := range e.Fragen {
		if q.Art != "info" {
			continue
		}
		n++
		body := map[string]json.RawMessage{}
		if len(q.Body) > 0 && string(q.Body) != "null" {
			if err := json.Unmarshal(q.Body, &body); err != nil {
				t.Fatal(err)
			}
		}
		if q.Profil != "" {
			body["DeviceProfile"] = deviceProfile(t, q.Profil)
		}
		var b []byte
		if len(body) > 0 {
			b, _ = json.Marshal(body)
		}
		h := map[string]string{}
		if q.Fern {
			h["X-Forwarded-For"] = "8.8.8.8"
		}
		w := e.ask(q.M, q.Pfad, q.Wer, b, h)
		var l []string
		if want := q.Status; w.Code != want && !(want == 400 && w.Code == 404 && strings.Contains(q.Pfad, dto.EmptyID.String())) &&
			!(want == 404 && w.Code == 400 && strings.Contains(q.Pfad, "userId=0123")) {
			l = []string{fmt.Sprintf("Status %d statt %d", w.Code, want)}
		} else if want == 200 {
			l = differences("", comparable(t, w.Body.Bytes()), comparable(t, q.Antwort))
		}
		if len(l) > 0 {
			if bad++; bad <= 12 {
				t.Errorf("%s %s wer=%s profil=%s fern=%v %s\n   %s", q.M, q.Pfad, q.Wer, q.Profil, q.Fern, q.Body, strings.Join(l[:min(len(l), 6)], "\n   "))
			}
		}
	}
	if n < 600 || bad > 0 {
		t.Errorf("%d von %d Antworten weichen ab", bad, n)
	}
}

// Dateien, Downloads und Streams: Status und Kopfzeilen wie beim Original. Von den Dateien zählt nur die Größe.
func TestPlaybackPathsOriginal(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	root := t.TempDir()
	if _, err := e.Store.DB.Exec(t.Context(), `UPDATE "BaseItems" SET "Path" = ? || "Path" WHERE NOT "IsFolder" AND "Path" LIKE '/%'`, root); err != nil {
		t.Fatal(err)
	}
	size := regexp.MustCompile(`/(\d+)$`)
	for _, q := range e.Fragen {
		m := size.FindStringSubmatch(q.Antwortkopf["Content-Range"])
		if m == nil {
			continue
		}
		id := dto.MustID(strings.Split(q.Pfad, "/")[2])
		if _, v, ok := strings.Cut(q.Pfad, "mediaSourceId="); ok {
			id = dto.MustID(v)
		}
		i, err := e.Store.Item(t.Context(), id)
		if err != nil || i == nil {
			t.Fatal(id, err)
		}
		n, _ := strconv.ParseInt(m[1], 10, 64)
		if err := os.MkdirAll(filepath.Dir(i.Path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(i.Path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(i.Path, n); err != nil {
			t.Fatal(err)
		}
	}
	// Bewusst anders: genaue Größe beim Bitratentest, 404 statt 500 bei unbekannter Kennung zum Öffnen
	deviates := map[string]int{"/LiveStreams/Open?openToken=abc_def": 404}
	for _, q := range e.Fragen {
		if q.Art != "weg" {
			continue
		}
		var body []byte
		if s := ""; json.Unmarshal(q.Body, &s) == nil {
			body = []byte(s)
		}
		w := e.ask(q.M, q.Pfad, q.Wer, body, q.Kopf)
		name := fmt.Sprint(q.M, " ", q.Pfad, " ", q.Wer, " ", q.Kopf["Range"])
		if want := cmp.Or(deviates[q.Pfad], q.Status); w.Code != want {
			if q.Kopf["Range"] != "bytes=9-0" { // net/http lehnt verdrehte Grenzen ab, das Original übergeht sie
				t.Errorf("%s: %d statt %d %.100s", name, w.Code, want, w.Body)
			}
			continue
		}
		if q.Status >= 300 && q.Status != 416 {
			continue
		}
		for _, k := range []string{"Content-Type", "Content-Range", "Accept-Ranges", "Content-Disposition", "Content-Length"} {
			if k == "Content-Length" && (q.Status == 416 || q.Antwortkopf[k] == "" || strings.HasPrefix(q.Pfad, "/Playback/")) {
				continue
			}
			if got := w.Header().Get(k); got != q.Antwortkopf[k] && q.Status != 416 {
				t.Errorf("%s: %s\n  %s statt\n  %s", name, k, got, q.Antwortkopf[k])
			}
		}
		if len(q.Antwort) > 0 {
			if l := differences("", comparable(t, w.Body.Bytes()), comparable(t, q.Antwort)); len(l) > 0 {
				t.Errorf("%s: %s", name, l)
			}
		}
	}
	l, _, err := e.Store.Activity(t.Context(), store.ActivityQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var got, want []string
	for _, a := range l {
		if a.Type == "UserDownloadingContent" {
			got = append(got, fmt.Sprint(a.Name, a.ShortOverview, a.ItemId, a.UserId, a.Severity))
		}
	}
	for _, a := range e.Protokoll {
		want = append(want, fmt.Sprint(a.Name, a.ShortOverview, a.ItemId, a.UserId, a.Severity))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(want) == 0 {
		t.Errorf("Aktivitätsprotokoll\n%q statt\n%q", got, want)
	}
}

// MediaInfoControllerTests
func TestBitrateTest(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	tok, _ := token(t, s)
	for _, x := range []struct {
		query        string
		status, size int
	}{{"", 200, 102400}, {"?size=102400", 200, 102400}, {"?size=1", 200, 1}, {"?size=0", 400, 0}, {"?size=-102400", 400, 0}, {"?size=1000000000", 400, 0}} {
		c, k, b := call(t, h, "GET", "/Playback/BitrateTest"+x.query, tok, "")
		if c != x.status || c == 200 && (len(b) != x.size || k.Get("Content-Type") != "application/octet-stream") {
			t.Errorf("%s: %d mit %d Bytes %s", x.query, c, len(b), k.Get("Content-Type"))
		}
	}
}

// LibraryControllerTests.Get_NonexistentItemId_NotFound
func TestFileNotFound(t *testing.T) {
	t.Parallel()
	s, h := testServer(t)
	tok, _ := token(t, s)
	for _, p := range []string{"File", "Download"} {
		if c, _, b := call(t, h, "GET", "/Items/"+dto.NewID().String()+"/"+p, tok, ""); c != 404 {
			t.Errorf("%s: %d %s", p, c, b)
		}
	}
}

// HlsSegmentControllerTests über die echten Wege
func TestLegacyHlsPaths(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	dir := e.Config.Transcodes()
	outside := dir + "-daneben"
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir + "/segment.mp3", dir + "/list.m3u8", dir + "/playlist123.m3u8", dir + "/playlist1230.ts", outside + "/passwd.mp3", outside + "/passwd.ts", outside + "/passwd.m3u8"} {
		if err := os.WriteFile(p, []byte("inhalt"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	v, esc := "/Videos/"+e.IDs["matrix"], "..%2F"+filepath.Base(outside)+"%2Fpasswd"
	for _, x := range []struct {
		path   string
		status int
	}{
		{"/Audio/abc/hls/segment/stream.mp3", 400}, {"/Audio/" + e.IDs["lied"] + "/hls/segment/stream.mp3", 200}, {"/AUDIO/" + e.IDs["lied"] + "/HLS/segment/STREAM.MP3", 200},
		{"/Audio/" + e.IDs["lied"] + "/hls/" + esc + "/stream.mp3", 400}, {"/Audio/" + e.IDs["lied"] + "/hls/%2Fetc%2Fpasswd/stream.mp3", 400},
		{v + "/hls/list/stream.m3u8", 200}, {v + "/hls/" + esc + "/stream.m3u8", 400}, {v + "/hls/playlist123/playlist1230.ts", 200},
		{v + "/hls/ohne/playlist1230.ts", 404}, {v + "/hls/playlist123/" + esc + ".ts", 400}, {v + "/hls/playlist123/fehlt.ts", 404},
	} {
		if w := e.ask("GET", x.path, "admin", nil, nil); w.Code != x.status || x.status == 200 && w.Body.String() != "inhalt" {
			t.Errorf("%s: %d %q statt %d", x.path, w.Code, w.Body, x.status)
		}
	}
}

// Angemeldete sehen über die Streams nur, was sie sehen dürfen; ohne Anmeldung gilt wie beim Original nur die Kennung.
func TestPlaybackRights(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	p := filepath.Join(t.TempDir(), "x.mkv")
	if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "verweis.mkv")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := e.Store.DB.Exec(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE "BaseItems" SET "Path" = ? WHERE NOT "IsFolder" AND "Path" LIKE '/medien/Filme/%'`, link)
	exec(`UPDATE "BaseItems" SET "InheritedParentalRatingValue" = 18 WHERE "Id" = ?`, e.item("inception2"))
	u, err := e.Store.User(ctx, dto.MustID(e.IDs["u-fern"]))
	if err != nil || u == nil {
		t.Fatal(err)
	}
	u.Policy.MaxParentalRating = dto.P(12)
	if err := e.Store.SaveUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	matrix, inception := e.IDs["matrix"], e.IDs["inception"]
	second := "/Videos/" + inception + "/stream?static=true&mediaSourceId=" + e.IDs["inception2"]
	for _, x := range []struct {
		path, wer string
		status    int
	}{
		{"/Videos/" + matrix + "/stream?static=true", "admin", 200}, {"/Videos/" + matrix + "/stream?static=true", "kind", 404},
		{"/Videos/" + matrix + "/stream?static=true", "", 200}, {"/Videos/" + matrix + "/stream?static=true&ApiKey=" + e.Token["kind"], "", 404},
		{"/Videos/" + matrix + "/main.m3u8?mediaSourceId=" + matrix, "kind", 404}, {"/Videos/" + matrix + "/hls1/a/0.ts?runtimeTicks=0&actualSegmentLengthTicks=30000000", "kind", 404},
		{"/Audio/" + matrix + "/universal?container=mp3", "kind", 404}, {"/Audio/" + matrix + "/universal?container=mp3&userId=" + e.IDs["u-fern"], "kind", 403},
		{second, "admin", 200}, {second, "", 200}, {second, "fern", 400}, {"/Videos/" + inception + "/stream?static=true", "fern", 200},
		{"/Videos/" + inception + "/hls1/a/0.ts?runtimeTicks=0&actualSegmentLengthTicks=30000000&mediaSourceId=" + e.IDs["inception2"], "fern", 400},
		{"/Items/" + e.IDs["inception2"] + "/File", "fern", 404}, {"/Items/" + e.IDs["inception2"] + "/PlaybackInfo", "fern", 404},
	} {
		if w := e.ask("GET", x.path, x.wer, nil, nil); w.Code != x.status || x.status == 200 && w.Body.String() != "0123456789" {
			t.Errorf("%s als %q: %d %.60q statt %d", x.path, x.wer, w.Code, w.Body, x.status)
		}
	}
	if n := len(e.info(e.item("inception"), "fern", "Chrome", nil).MediaSources); n != 1 {
		t.Error("PlaybackInfo nennt eine verbotene Fassung,", n, "Quellen")
	}
}

// Ohne Profil in der Anfrage gilt das, was das Gerät der Sitzung gemeldet hat.
func TestPlaybackInfoSessionProfile(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	var profile dto.DeviceProfile
	if err := dto.Decode(bytes.NewReader(deviceProfile(t, "Chrome")), &profile); err != nil {
		t.Fatal(err)
	}
	u, err := e.Store.User(t.Context(), dto.MustID(e.IDs["u-fern"]))
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.Sessions.Activity(t.Context(), session.Info{Client: "Test", Device: "Test", DeviceID: "wiedergabe-fern", Version: "1"}, u)
	if err != nil {
		t.Fatal(err)
	}
	path := "/Items/" + e.IDs["heat"] + "/PlaybackInfo"
	if w := e.ask("POST", path, "fern", nil, nil); strings.Contains(w.Body.String(), "TranscodingUrl") {
		t.Error("Umwandlung ohne Profil")
	}
	if err := e.Sessions.ReportCapabilities(t.Context(), "", id, &dto.ClientCapabilitiesDto{DeviceProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	w := e.ask("POST", path, "fern", nil, nil)
	want, _ := dto.Encode(e.info(e.item("heat"), "fern", "Chrome", nil), false)
	if l := differences("", comparable(t, w.Body.Bytes()), comparable(t, want)); len(l) > 0 || !strings.Contains(w.Body.String(), "TranscodingUrl") {
		t.Error(l)
	}
}

type fakeRemote struct {
	id   dto.ID
	in   dto.PlaybackInfoDto
	seen []string
}

func (f *fakeRemote) Owns(id dto.ID) bool { return id == f.id }
func (f *fakeRemote) PlaybackInfo(_ *Ctx, i *store.Item, in dto.PlaybackInfoDto) (*dto.PlaybackInfoResponse, error) {
	f.in = in
	return &dto.PlaybackInfoResponse{PlaySessionId: "fern " + i.ID.String()}, nil
}
func (f *fakeRemote) Stream(c *Ctx, i *store.Item) error {
	f.seen = append(f.seen, c.Op)
	return c.Text(http.StatusOK, "fern "+i.ID.String())
}

func TestRemotePlayback(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	f := &fakeRemote{id: e.item("matrix")}
	e.SetRemote(f)
	id := f.id.String()
	w := e.ask("POST", "/Items/"+id+"/PlaybackInfo?maxStreamingBitrate=5", "admin", []byte(`{"MaxStreamingBitrate":9,"AudioStreamIndex":3}`), nil)
	if !strings.Contains(w.Body.String(), "fern "+id) || dto.V(f.in.MaxStreamingBitrate) != 5 || dto.V(f.in.AudioStreamIndex) != 3 || f.in.UserId == nil {
		t.Errorf("PlaybackInfo: %s %+v", w.Body, f.in)
	}
	var want []string
	for path, op := range map[string]string{
		"/Items/" + id + "/File": "GetFile", "/Items/" + id + "/Download": "GetDownload", "/Videos/" + id + "/stream": "GetVideoStream",
		"/Videos/" + id + "/master.m3u8": "GetMasterHlsVideoPlaylist", "/Videos/" + id + "/hls1/a/0.ts": "GetHlsVideoSegment", "/Audio/" + id + "/universal": "GetUniversalAudioStream",
	} {
		want = append(want, op)
		if w := e.ask("GET", path, "admin", nil, nil); w.Body.String() != "fern "+id {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		if w := e.ask("GET", path, "kind", nil, nil); w.Code != 404 && w.Code != 403 {
			t.Errorf("%s als Kind: %d %s", path, w.Code, w.Body)
		}
	}
	slices.Sort(want)
	slices.Sort(f.seen)
	if !slices.Equal(want, f.seen) {
		t.Errorf("%v statt %v", f.seen, want)
	}
	if e.info(e.item("heat"), "admin", "Chrome", nil).MediaSources[0].Id != e.IDs["heat"] {
		t.Error("eigener Eintrag ging an den anderen Server")
	}
}
