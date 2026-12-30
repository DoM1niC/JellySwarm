package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func tracksServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	s, h := testServer(t, func(d *Deps) {
		data := t.TempDir()
		d.Probe = probe.New(probe.Config{
			FFmpegPath: "ffmpeg", FFprobePath: "ffprobe", DataPath: filepath.Join(data, "data"), TrickplayPath: filepath.Join(data, "trickplay"),
			InternalMetadataPath: d.Config.Metadata(), TempPath: filepath.Join(data, "temp"),
		}, nil)
		t.Cleanup(d.Probe.Close)
		d.Library = library.New(library.Deps{Config: d.Config, Store: d.Store, Bus: d.Bus, Probe: d.Probe, Log: slog.New(slog.DiscardHandler)})
		t.Cleanup(d.Library.Close)
	})
	k, _ := token(t, s)
	return s, h, k
}

func trackItem(t *testing.T, s *Server, kind store.Kind, path string) *store.Item {
	t.Helper()
	i := &store.Item{ID: dto.NewID(), Kind: kind, Path: path, Name: "Test", DateCreated: dto.Now(), DateModified: dto.Now()}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	return i
}

func put(t *testing.T, path, text string) string {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSubtitleRoutes(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg fehlt")
	}
	s, h, k := tracksServer(t)
	dir := t.TempDir()
	srt := put(t, filepath.Join(dir, "innen.srt"), "1\n00:00:01,000 --> 00:00:02,000\nHallo\n\n2\n00:00:03,000 --> 00:00:03,500\nWelt\n")
	font := put(t, filepath.Join(dir, "a.ttf"), "schrift")
	page := put(t, filepath.Join(dir, "b.html"), "<script>1</script>")
	film := filepath.Join(dir, "Film.mkv")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=64x64:d=4:r=5", "-i", srt, "-c:v", "libx264", "-preset", "ultrafast", "-c:s", "srt",
		"-attach", font, "-metadata:s:t:0", "mimetype=font/ttf", "-attach", page, "-metadata:s:t:1", "mimetype=text/html", film).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	i := trackItem(t, s, dto.BaseItemKindMovie, film)
	if err := s.Library.Analyze(t.Context(), i, library.RefreshOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	other := trackItem(t, s, dto.BaseItemKindMovie, filepath.Join(dir, "Anderer.mkv"))
	id := i.ID.String()
	get := func(path, token string) (int, http.Header, string) {
		t.Helper()
		status, head, b := call(t, h, "GET", path, token, "")
		return status, head, string(b)
	}
	base := "/Videos/" + id + "/" + id + "/Subtitles/1/"
	// Untertitel holen Clients ohne Anmeldung, deshalb ohne Token.
	for _, c := range []struct{ path, typ, want string }{
		{base + "0/Stream.vtt", "text/vtt", "Hallo"}, {base + "Stream.srt", "application/x-subrip", "00:00:01,000"}, {base + "Stream.js", "application/json", `"Text":"Hallo"`},
		{base + "Stream.vtt?addVttTimeMap=true", "text/vtt", "X-TIMESTAMP-MAP=MPEGTS:900000"}, {base + "Stream.vtt?format=json", "application/json", "TrackEvents"},
	} {
		if status, head, b := get(c.path, ""); status != 200 || !strings.HasPrefix(head.Get("Content-Type"), c.typ) || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d %s %.200s", c.path, status, head.Get("Content-Type"), b)
		}
	}
	if _, _, b := get(base+"25000000/Stream.vtt?copyTimestamps=true", ""); strings.Contains(b, "Hallo") || !strings.Contains(b, "00:00:03.000") {
		t.Errorf("Ausschnitt: %s", b)
	}
	for path, want := range map[string]int{
		"/Videos/" + id + "/" + id + "/Subtitles/7/Stream.vtt":                   404,
		"/Videos/" + id + "/" + other.ID.String() + "/Subtitles/1/Stream.vtt":    404, // fremde Datei
		"/Videos/" + id + "/unsinn/Subtitles/1/Stream.vtt":                       404,
		"/Videos/" + dto.NewID().String() + "/" + id + "/Subtitles/1/Stream.vtt": 404,
		base + "Stream.exe": 400,
	} {
		if status, _, b := get(path, ""); status != want {
			t.Errorf("%s: %d statt %d (%.100s)", path, status, want, b)
		}
	}

	list := "/Videos/" + id + "/" + id + "/Subtitles/1/subtitles.m3u8"
	if status, head, b := get(list+"?segmentLength=3", k); status != 200 || head.Get("Content-Type") != playlistType || strings.Count(b, "#EXTINF") != 2 {
		t.Errorf("Liste: %d %s %s", status, head.Get("Content-Type"), b)
	}
	for q, want := range map[string]int{"": 400, "?segmentLength=0": 400} {
		if status, _, _ := get(list+q, k); status != want {
			t.Errorf("Liste %q: %d", q, status)
		}
	}
	if status, _, _ := get(list+"?segmentLength=3", ""); status != 401 {
		t.Errorf("Liste ohne Anmeldung: %d", status)
	}

	// Anhänge: die HTML-Seite darf kein Browser ausführen.
	var types []string
	src, err := s.Library.MediaSource(t.Context(), i)
	if err != nil || len(src.MediaAttachments) != 2 {
		t.Fatalf("Anhänge: %+v (%v)", src, err)
	}
	for _, a := range src.MediaAttachments {
		status, head, _ := get("/Videos/"+id+"/"+id+"/Attachments/"+strconv.Itoa(a.Index), "")
		if status != 200 || head.Get("Content-Disposition") != "attachment" || head.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("Anhang %d: %d %v", a.Index, status, head)
		}
		types = append(types, head.Get("Content-Type"))
	}
	if strings.Join(types, " ") != "font/ttf application/octet-stream" {
		t.Errorf("Typen der Anhänge: %v", types)
	}
	if status, _, _ := get("/Videos/"+id+"/"+id+"/Attachments/99", ""); status != 404 {
		t.Errorf("fehlender Anhang: %d", status)
	}

	// Hochladen und Löschen.
	body := func(language, data string) string {
		b, _ := json.Marshal(dto.UploadSubtitleDto{Language: language, Format: "srt", Data: data})
		return string(b)
	}
	text := base64.StdEncoding.EncodeToString([]byte("1\n00:00:01,000 --> 00:00:02,000\nNeu\n"))
	for _, c := range []struct {
		body string
		want int
	}{{body("de", text), 204}, {body("../x", text), 400}, {body("de", "kein base64!"), 400}} {
		if status, _, b := call(t, h, "POST", "/Videos/"+id+"/Subtitles", k, c.body); status != c.want {
			t.Errorf("Hochladen %s: %d %s", c.body, status, b)
		}
	}
	if status, _, _ := call(t, h, "DELETE", "/Videos/"+id+"/Subtitles/1", k, ""); status != 404 {
		t.Errorf("eingebettete Spur gelöscht: %d", status)
	}
	if _, err := os.Stat(film); err != nil {
		t.Error("Film ist weg")
	}
}

func TestRemoteTracks(t *testing.T) {
	t.Parallel()
	s, h, k := tracksServer(t)
	film := trackItem(t, s, dto.BaseItemKindMovie, "/x/Film.mkv").ID.String()
	song := trackItem(t, s, dto.BaseItemKindAudio, "/x/Lied.mp3").ID.String()
	for _, c := range []struct {
		method, path string
		status       int
		want         string
	}{
		{"GET", "/Items/" + film + "/RemoteSearch/Subtitles/ger", 200, "[]"}, {"POST", "/Items/" + film + "/RemoteSearch/Subtitles/abc", 204, ""},
		{"GET", "/Providers/Subtitles/Subtitles/abc", 404, ""}, {"GET", "/Audio/" + song + "/RemoteSearch/Lyrics", 200, "[]"},
		{"POST", "/Audio/" + song + "/RemoteSearch/Lyrics/abc", 404, ""}, {"GET", "/Providers/Lyrics/abc", 404, ""},
		{"GET", "/Items/" + song + "/RemoteSearch/Subtitles/ger", 404, ""}, {"GET", "/Audio/" + film + "/Lyrics", 404, ""},
	} {
		status, _, b := call(t, h, c.method, c.path, k, "")
		if status != c.status || c.want != "" && strings.TrimSpace(string(b)) != c.want {
			t.Errorf("%s %s: %d %s", c.method, c.path, status, b)
		}
		if status, _, _ := call(t, h, c.method, c.path, "", ""); status != 401 {
			t.Errorf("%s %s ohne Anmeldung: %d", c.method, c.path, status)
		}
	}
}

func TestLyricRoutes(t *testing.T) {
	t.Parallel()
	s, h, k := tracksServer(t)
	dir := t.TempDir()
	i := trackItem(t, s, dto.BaseItemKindAudio, put(t, filepath.Join(dir, "Lied.mp3"), "x"))
	path := "/Audio/" + i.ID.String() + "/Lyrics"
	if status, _, _ := call(t, h, "GET", path, k, ""); status != 404 {
		t.Errorf("ohne Liedtext: %d", status)
	}
	for _, c := range []struct {
		query, body string
		want        int
	}{
		{"", "x", 400}, {"?fileName=a.lrc", "", 400}, {"?fileName=ohne", "x", 400}, {"?fileName=a.exe", "x", 400}, {"?fileName=../../a.lrc", "[00:01.00]Hallo", 200},
	} {
		if status, _, b := call(t, h, "POST", path+c.query, k, c.body); status != c.want {
			t.Errorf("Hochladen %q: %d %s", c.query, status, b)
		} else if status == 200 && !strings.Contains(string(b), `"Text":"Hallo"`) {
			t.Errorf("Antwort: %s", b)
		}
	}
	lrc := put(t, filepath.Join(dir, "Lied.lrc"), "[00:01.00]Hallo")
	if err := s.Store.SaveStreams(t.Context(), i.ID, []dto.MediaStream{{Index: 0, Type: dto.MediaStreamTypeLyric, Path: lrc, IsExternal: true}}); err != nil {
		t.Fatal(err)
	}
	if status, _, b := call(t, h, "GET", path, k, ""); status != 200 || !strings.Contains(string(b), `"Start":10000000`) {
		t.Errorf("Liedtext: %d %s", status, b)
	}
}

func TestTrickplayRoutes(t *testing.T) {
	t.Parallel()
	s, h, k := tracksServer(t)
	i := trackItem(t, s, dto.BaseItemKindMovie, "/x/Film.mkv")
	info := dto.TrickplayInfoDto{Width: 320, Height: 180, TileWidth: 2, TileHeight: 2, ThumbnailCount: 5, Interval: 10_000, Bandwidth: 1}
	if err := s.Store.SaveTrickplay(t.Context(), i.ID, info); err != nil {
		t.Fatal(err)
	}
	put(t, probe.TrickplayTilePath(s.Probe.TrickplayFolder(i.ID), info, 0), "bild")
	base := "/Videos/" + i.ID.String() + "/Trickplay/"
	if status, head, b := call(t, h, "GET", base+"320/tiles.m3u8", k, ""); status != 200 || head.Get("Content-Type") != playlistType || !strings.Contains(string(b), "1.jpg?MediaSourceId="+i.ID.String()+"&ApiKey="+k) {
		t.Errorf("Liste: %d %s", status, b)
	}
	if status, head, b := call(t, h, "GET", base+"320/0.jpg", k, ""); status != 200 || head.Get("Content-Type") != "image/jpeg" || head.Get("Content-Disposition") != "attachment" || string(b) != "bild" {
		t.Errorf("Kachel: %d %v", status, head)
	}
	for _, p := range []string{"320/1.jpg", "640/0.jpg", "640/tiles.m3u8", "320/0.jpg?mediaSourceId=" + dto.NewID().String()} {
		if status, _, _ := call(t, h, "GET", base+p, k, ""); status != 404 {
			t.Errorf("%s: %d", p, status)
		}
	}
}

func TestSegmentRoute(t *testing.T) {
	t.Parallel()
	s, h, k := tracksServer(t)
	i := trackItem(t, s, dto.BaseItemKindEpisode, "/x/Folge.mkv")
	if err := s.Store.SaveSegments(t.Context(), i.ID, dto.MD5ID("anbieter").String(), []dto.MediaSegmentDto{
		{Id: dto.NewID(), ItemId: i.ID, Type: dto.MediaSegmentTypeOutro, StartTicks: 50, EndTicks: 60}, {Id: dto.NewID(), ItemId: i.ID, Type: dto.MediaSegmentTypeIntro, StartTicks: 1, EndTicks: 9},
	}); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{"": "Intro Outro", "?includeSegmentTypes=Outro": "Outro", "?includeSegmentTypes=Intro&includeSegmentTypes=Outro": "Intro Outro", "?includeSegmentTypes=Recap": ""} {
		status, _, b := call(t, h, "GET", "/MediaSegments/"+i.ID.String()+q, k, "")
		var r dto.MediaSegmentDtoQueryResult
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, g := range r.Items {
			got = append(got, string(g.Type))
		}
		if status != 200 || strings.Join(got, " ") != want || r.TotalRecordCount != len(got) || !strings.Contains(string(b), `"Items":[`) {
			t.Errorf("%q: %d %s", q, status, b)
		}
	}
	if status, _, _ := call(t, h, "GET", "/MediaSegments/"+dto.NewID().String(), k, ""); status != 404 {
		t.Errorf("unbekannter Eintrag: %d", status)
	}
}

func TestFallbackFonts(t *testing.T) {
	t.Parallel()
	s, h, k := tracksServer(t)
	if status, _, b := call(t, h, "GET", "/FallbackFont/Fonts", k, ""); status != 200 || strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("ohne Ordner: %d %s", status, b)
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "b.ttf"), "schrift b")
	put(t, filepath.Join(dir, "a.woff2"), "a")
	put(t, filepath.Join(dir, "geheim.txt"), "geheim")
	put(t, filepath.Join(dir, "unter", "c.ttf"), "c")
	o := config.Clone(s.Config.Encoding())
	o.FallbackFontPath = dir
	if err := s.Config.Save("encoding", o); err != nil {
		t.Fatal(err)
	}
	var l []dto.FontFile
	_, _, b := call(t, h, "GET", "/FallbackFont/Fonts", k, "")
	if err := json.Unmarshal(b, &l); err != nil || len(l) != 2 || l[0].Name != "a.woff2" || l[1].Name != "b.ttf" || l[1].Size != 9 {
		t.Errorf("%s (%v)", b, err)
	}
	for name, want := range map[string]string{"B.TTF": "schrift b", "geheim.txt": "", "..%2Fgeheim": "", "c.ttf": ""} {
		if status, _, b := call(t, h, "GET", "/FallbackFont/Fonts/"+name, k, ""); string(b) != want && status == 200 {
			t.Errorf("%s: %d %q", name, status, b)
		}
	}
}

func TestAttachmentType(t *testing.T) {
	t.Parallel()
	const raw = "application/octet-stream"
	for in, want := range map[string]string{
		"font/ttf": "font/ttf", "application/x-truetype-font": "application/x-truetype-font", "application/vnd.ms-opentype": "application/vnd.ms-opentype", "IMAGE/PNG": "image/png",
		"image/svg+xml": raw, "text/html": raw, "": raw, "font/x\r\nX: y": raw, "application/xhtml+xml": raw,
	} {
		if got := attachmentType(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
