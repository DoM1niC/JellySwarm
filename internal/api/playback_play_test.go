package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// clips erzeugt Dateien mit den Spuren, die laut Datenbank der Aufnahme darin sind, nur mit kleinem Bild.
func (e *playbackEnv) clips() {
	e.Helper()
	root := e.TempDir()
	run := func(path string, args ...string) {
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			e.Fatal(err)
		}
		if out, err := exec.Command("ffmpeg", append(append([]string{"-nostdin", "-v", "error", "-y"}, args...), p)...).CombinedOutput(); err != nil {
			e.Fatal(path, err, string(out))
		}
	}
	picture := func(seconds string) []string {
		return []string{"-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=" + seconds, "-f", "lavfi", "-i", "sine=440:d=" + seconds}
	}
	encode := []string{"-pix_fmt", "yuv420p", "-g", "48", "-preset", "ultrafast", "-c:a", "aac", "-ac", "2"}
	srt := filepath.Join(root, "u.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:08,000\nHallo Welt\n"), 0o644); err != nil {
		e.Fatal(err)
	}
	font, _ := filepath.Glob("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf")
	heat := append(picture("60"), "-i", srt, "-i", srt, "-map", "0", "-map", "1", "-map", "1", "-map", "2", "-map", "3", "-c:v", "libx264")
	heat = append(append(heat, encode...), "-c:a:0", "ac3", "-c:s", "srt")
	if len(font) > 0 {
		heat = append(heat, "-attach", font[0], "-metadata:s:t:0", "mimetype=application/x-truetype-font")
	}
	run("medien/Filme/The Matrix (1999)/The Matrix (1999).mp4", append(append(picture("60"), "-c:v", "libx264"), encode...)...)
	run("medien/Filme/Heat (1995)/Heat (1995).mkv", heat...)
	run("medien/Filme/Fight Club (1999) [imdbid-tt0137523]/Fight Club (1999).mkv", append(append(picture("30"), "-c:v", "libx265", "-x265-params", "log-level=error"), encode...)...)
	flac, _ := e.Store.Item(e.Context(), e.item("flac"))
	song, _ := e.Store.Item(e.Context(), e.item("lied"))
	run(flac.Path, "-f", "lavfi", "-i", "sine=330:d=20", "-ac", "1")
	run(song.Path, "-f", "lavfi", "-i", "sine=220:d=20", "-ac", "1", "-c:a", "libmp3lame")
	if err := os.Rename(srt, filepath.Join(root, "medien/Filme/Heat (1995)/Heat (1995).fr.srt")); err != nil {
		e.Fatal(err)
	}
	for _, t := range []string{"BaseItems", "MediaStreamInfos"} {
		files := `"Path" LIKE '/medien/%.%'` // Ordner bleiben, an ihnen hängt die Bibliothek
		if _, err := e.Store.DB.Exec(e.Context(), `UPDATE "`+t+`" SET "Path" = ? || "Path" WHERE `+files, root); err != nil {
			e.Fatal(err)
		}
	}
	if len(font) > 0 {
		if _, err := e.Store.DB.Exec(e.Context(), `INSERT INTO "AttachmentStreamInfos" ("ItemId", "Index", "Codec", "FileName") VALUES (?, 5, 'ttf', 'DejaVuSans.ttf')`, e.item("heat")); err != nil {
			e.Fatal(err)
		}
	}
}

// fetch lädt eine Adresse, wie sie der Client bekommt; eine Anmeldung steckt nur in der Adresse.
func (e *playbackEnv) fetch(path string) []byte {
	e.Helper()
	w := e.ask("GET", path, "", nil, nil)
	if w.Code != 200 {
		e.Fatalf("%d %s: %s", w.Code, path, w.Body)
	}
	return w.Body.Bytes()
}

// tracks prüft, dass sich Daten ganz lesen lassen, und nennt ihre Spuren.
func (e *playbackEnv) tracks(data []byte) string {
	e.Helper()
	p := filepath.Join(e.TempDir(), "x")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		e.Fatal(err)
	}
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", p, "-f", "null", "-").CombinedOutput(); err != nil {
		e.Errorf("nicht abspielbar: %v %s", err, out)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "json", p).Output()
	var r struct {
		Streams []struct {
			Name string `json:"codec_name"`
		}
	}
	if err != nil || json.Unmarshal(out, &r) != nil {
		e.Fatalf("ffprobe: %v %s", err, out)
	}
	var l []string
	for _, s := range r.Streams {
		l = append(l, s.Name)
	}
	return strings.Join(l, "+")
}

// uris nennt die Adressen einer Playlist, bezogen auf die Playlist selbst.
func uris(t *testing.T, base string, text []byte) []string {
	t.Helper()
	b, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	var l []string
	for _, line := range strings.Split(string(text), "\n") {
		if m, ok := strings.CutPrefix(line, `#EXT-X-MAP:URI="`); ok {
			line = strings.TrimRight(strings.TrimSpace(m), `"`)
		}
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		u, err := b.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		l = append(l, u.String())
	}
	return l
}

// Von PlaybackInfo bis zum letzten Bild: Jede Adresse, die ein Gerät bekommt, lässt sich abspielen.
// Mit eingehängter Test-Mediathek (UMGEBUNG="-v /root/instant-server-test/medien:/medien:ro") laufen dieselben Dateien wie beim Original.
func TestPlay(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	_, err := os.Stat("/medien/fertig")
	real := err == nil
	if !real {
		e.clips()
	}
	burnIn := func(index int) map[string]any {
		return map[string]any{"MediaSourceId": e.IDs["heat"], "SubtitleStreamIndex": index, "AlwaysBurnInSubtitleWhenTranscoding": true, "EnableDirectPlay": false}
	}
	for _, x := range []struct {
		item, profile string
		extra         map[string]any
		tracks        string // Spuren der ausgelieferten Daten
		transcode     bool
	}{
		{"matrix", "Chrome", nil, "h264+aac", false},
		{"matrix", "Chrome", map[string]any{"MaxStreamingBitrate": 1000000}, "h264+aac", true},
		{"heat", "Chrome", nil, "h264+aac", true},
		{"heat", "Tizen3-stereo", nil, "", false},
		{"heat", "WebOS-23", nil, "h264+ac3", true},
		{"heat", "Chrome", burnIn(4), "h264+aac", true},
		{"heat", "Chrome", burnIn(0), "h264+aac", true},
		{"heat", "JellyfinMediaPlayer", nil, "", false},
		{"fight", "Chrome", nil, "hevc+aac", true},
		{"fight", "Firefox", nil, "h264+aac", true},
		{"fight", "AndroidTVExoPlayer-NoHevcRotation", nil, "h264+aac", true},
		{"fight", "Chrome-NoHLS", nil, "h264+aac", true},
		{"fight", "SafariNext", nil, "hevc+aac", true},
		{"fight", "AndroidPixel", nil, "", false},
		{"matrix", "LowBandwidth", nil, "h264+aac", true},
		{"flac", "SafariNext", nil, "", true},
		{"lied", "Chrome", nil, "mp3", false},
		{"flac", "Yatse", nil, "", false},
	} {
		a := e.info(e.item(x.item), "admin", x.profile, x.extra)
		q := &a.MediaSources[0]
		name := x.item + " " + x.profile
		var data []byte
		switch {
		case q.TranscodingUrl == "":
			kind := "Videos"
			if q.MediaStreams[0].Type == dto.MediaStreamTypeAudio {
				kind = "Audio"
			}
			data = e.fetch("/" + kind + "/" + e.IDs[x.item] + "/stream?static=true&mediaSourceId=" + q.Id + "&ApiKey=" + e.Token["admin"])
			i, err := e.Store.Item(t.Context(), dto.MustID(q.Id))
			if err != nil {
				t.Fatal(err)
			}
			if s, err := os.Stat(i.Path); err != nil || s.Size() != int64(len(data)) {
				t.Errorf("%s: %d Bytes statt der ganzen Datei", name, len(data))
			}
		case strings.Contains(q.TranscodingUrl, ".m3u8"):
			variants := uris(t, q.TranscodingUrl, e.fetch(q.TranscodingUrl))
			if len(variants) == 0 {
				t.Errorf("%s: leere Hauptliste", name)
				continue
			}
			list := e.fetch(variants[0])
			segments := uris(t, variants[0], list)
			if len(segments) < 4 {
				t.Errorf("%s: %d Segmente\n%s", name, len(segments), list)
				continue
			}
			for _, s := range segments[:2+strings.Count(string(list), "#EXT-X-MAP")] {
				data = append(data, e.fetch(s)...)
			}
			e.fetch(segments[len(segments)-2]) // Sprung ans Ende; das letzte Stück kann kürzer als ein Bild sein
		default:
			data = e.fetch(q.TranscodingUrl)
		}
		if transcode := q.TranscodingUrl != ""; transcode != x.transcode {
			t.Errorf("%s: Umwandlung %v", name, transcode)
		}
		if got := e.tracks(data); x.tracks != "" && got != x.tracks {
			t.Errorf("%s: %s statt %s\n%s", name, got, x.tracks, q.TranscodingUrl)
		}
		for _, s := range q.MediaStreams {
			if s.DeliveryUrl != "" && s.DeliveryUrl[0] == '/' {
				if b := e.fetch(s.DeliveryUrl); !strings.Contains(string(b), "Hallo Welt") {
					t.Errorf("%s: Untertitel %s: %.80q", name, s.DeliveryUrl, b)
				}
			}
		}
		if w := e.ask("DELETE", "/Videos/ActiveEncodings?deviceId=wiedergabe&playSessionId="+a.PlaySessionId, "admin", nil, nil); w.Code != 204 {
			t.Errorf("%s: Beenden %d", name, w.Code)
		}
	}
	// Töne über die Adresse, die Weboberfläche und Finamp benutzen
	for query, want := range map[string]string{
		"container=flac": "flac", "container=opus&transcodingContainer=mp3&audioCodec=mp3&maxStreamingBitrate=96000": "mp3",
		"container=opus&transcodingContainer=ts&transcodingProtocol=hls&audioCodec=aac": "aac",
	} {
		p := "/Audio/" + e.IDs["flac"] + "/universal?deviceId=wiedergabe&ApiKey=" + e.Token["admin"] + "&" + query
		data := e.fetch(p)
		if strings.HasPrefix(string(data), "#EXTM3U") {
			list := uris(t, p, data)[0]
			data = nil
			for _, s := range uris(t, list, e.fetch(list)) {
				data = append(data, e.fetch(s)...)
			}
		}
		if got := e.tracks(data); got != want {
			t.Errorf("%s: %s statt %s", query, got, want)
		}
	}
	if _, ticks, ok := e.Store.Keyframes(t.Context(), e.item("heat")); !ok || len(ticks) < 20 {
		t.Error("Schlüsselbilder nicht gespeichert:", len(ticks))
	}
	if dir, _ := e.Probe.AttachmentFolder(e.IDs["heat"]); !real {
		if l, _ := os.ReadDir(dir); len(l) != 1 {
			t.Error("Schriften zum Einbrennen nicht herausgelöst")
		}
	}
	e.Transcode.Stop("wiedergabe", "")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		left, _ := filepath.Glob(filepath.Join(e.Config.Transcodes(), "[^.]*"))
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("übrig: ", left)
		}
	}
}

// Der Ordner für Umwandlungen kommt aus den Einstellungen, auch wenn sie sich im Betrieb ändern.
func TestTranscodingTempPath(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	e.clips()
	o, dir := *e.Config.Encoding(), filepath.Join(t.TempDir(), "eigener")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	o.TranscodingTempPath = dir
	if err := e.Config.Save("encoding", &o); err != nil {
		t.Fatal(err)
	}
	a := e.info(e.item("matrix"), "admin", "LowBandwidth", nil)
	if e.Transcode.Active(a.PlaySessionId) {
		t.Error("meldet eine Umwandlung vor der ersten Anfrage")
	}
	p := a.MediaSources[0].TranscodingUrl
	for range 2 {
		p = uris(t, p, e.fetch(p))[0]
	}
	e.fetch(p)
	if l, _ := filepath.Glob(filepath.Join(dir, "*.ts")); len(l) == 0 {
		t.Error("nichts im eingestellten Ordner")
	}
	if l, _ := os.ReadDir(filepath.Join(e.Config.Cache(), "transcodes")); len(l) > 1 {
		t.Error("Dateien im alten Ordner", l)
	}
	if !e.Transcode.Active(a.PlaySessionId) {
		t.Error("kennt die laufende Umwandlung nicht")
	}
	e.Transcode.Stop("wiedergabe", a.PlaySessionId)
	if e.Transcode.Active(a.PlaySessionId) {
		t.Error("meldet eine beendete Umwandlung")
	}
}

// Eine .strm-Datei verweist auf eine Netzadresse; was dahinter liegt, liest erst die Wiedergabe aus.
func TestStrm(t *testing.T) {
	t.Parallel()
	e := newPlayback(t)
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mp4")
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=6", "-f", "lavfi", "-i", "sine=440:d=6",
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-movflags", "faststart", clip).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	web := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(web.Close)
	strm := filepath.Join(dir, "Netzfilm (2020).strm")
	if err := os.WriteFile(strm, []byte(web.URL+"/clip.mp4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.item("netz")
	for _, q := range []string{`UPDATE "BaseItems" SET "Path" = '` + strm + `' WHERE "Id" = ?`, `DELETE FROM "MediaStreamInfos" WHERE "ItemId" = ?`} {
		if _, err := e.Store.DB.Exec(t.Context(), q, id); err != nil {
			t.Fatal(err)
		}
	}
	a := e.info(id, "admin", "Chrome", nil)
	q := &a.MediaSources[0]
	if !q.IsRemote || q.Path != web.URL+"/clip.mp4" || !q.SupportsDirectPlay || len(q.MediaStreams) != 2 || dto.V(q.RunTimeTicks)/dto.TicksPerSecond != 6 {
		t.Fatalf("%+v", q)
	}
	if got := e.tracks(e.fetch("/Videos/" + id.String() + "/stream.mp4?static=true&mediaSourceId=" + q.Id)); got != "h264+aac" {
		t.Error("durchgereicht:", got)
	}
	a = e.info(id, "englisch", "Chrome", nil) // darf entfernte Quellen nicht direkt abspielen
	if q = &a.MediaSources[0]; q.SupportsDirectPlay || q.TranscodingUrl == "" {
		t.Fatalf("%+v", q)
	}
	if got := e.tracks(e.fetch(strings.ReplaceAll(q.TranscodingUrl, "Static=true", "Static=false"))); got != "h264+aac" {
		t.Error("umgewandelt:", got)
	}
}
