package transcode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const clipSeconds = 40

// clip ist ein im Test erzeugtes Video: schwarz, damit eingebrannter Text auffällt, Schlüsselbild jede Sekunde.
type clip struct {
	path, srt, audio, font string
	caps                   *FFmpegCaps
}

var clipDir string // legt TestMain an

var makeClip = sync.OnceValues(func() (*clip, error) {
	dir := clipDir
	c := &clip{path: filepath.Join(dir, "Clip 'eins', [2]; 100%.mkv"), srt: filepath.Join(dir, "it's, a:b [x].srt"),
		audio: filepath.Join(dir, "ton.flac")}
	if err := os.WriteFile(c.srt, []byte("1\n00:00:00,000 --> 00:00:39,000\nHALLO WELT ÄÖÜ\n"), 0o600); err != nil {
		return nil, err
	}
	d := itoa(clipSeconds)
	in := []string{"-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "color=black:s=320x180:r=25:d=" + d, "-f", "lavfi", "-i",
		"sine=440:d=" + d + ":r=48000"}
	args := append(in, "-i", c.srt, "-map", "0", "-map", "1", "-map", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-g", "25", "-c:a", "aac", "-ac", "2", "-c:s", "srt")
	if fonts, _ := filepath.Glob("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"); len(fonts) > 0 {
		c.font = fonts[0]
	}
	for _, a := range [][]string{append(args, c.path), append(in, "-map", "1", c.audio)} {
		if out, err := exec.Command("ffmpeg", a...).CombinedOutput(); err != nil {
			return nil, &exec.Error{Name: string(out), Err: err}
		}
	}
	var err error
	c.caps, err = ProbeFFmpeg(context.Background(), "ffmpeg")
	return c, err
})

var clipID, audioID = dto.MD5ID("clip"), dto.MD5ID("ton")

func (c *clip) source(_ context.Context, id dto.ID, _, _ string) (*Source, error) {
	run := dto.P(clipSeconds * dto.TicksPerSecond)
	audio := dto.MediaStream{Index: 1, Type: dto.MediaStreamTypeAudio, Codec: "aac", Channels: dto.P(2), SampleRate: dto.P(48000),
		BitRate: dto.P(128000), ChannelLayout: "stereo", Profile: "LC", IsDefault: true}
	info := dto.MediaSourceInfo{Id: id.String(), Protocol: dto.MediaProtocolFile, RunTimeTicks: run, SupportsTranscoding: true}
	switch id {
	case clipID:
		info.Path, info.Container = c.path, "mkv"
		info.VideoType = dto.P(dto.VideoTypeVideoFile)
		info.MediaStreams = []dto.MediaStream{{Index: 0, Type: dto.MediaStreamTypeVideo, Codec: "h264", Width: dto.P(320), Height: dto.P(180),
			RealFrameRate: dto.P(25.0), AverageFrameRate: dto.P(25.0), PixelFormat: "yuv420p", BitDepth: dto.P(8), Profile: "Constrained Baseline",
			Level: dto.P(13.0), BitRate: dto.P(300000), IsAVC: dto.P(false), RefFrames: dto.P(1)}, audio,
			{Index: 2, Type: dto.MediaStreamTypeSubtitle, Codec: "subrip", Language: "ger"},
			{Index: 3, Type: dto.MediaStreamTypeSubtitle, Codec: "subrip", IsExternal: true, Path: c.srt, SupportsExternalStream: true}}
	case audioID:
		audio.Index, audio.Codec, audio.Channels, audio.ChannelLayout = 0, "flac", dto.P(1), "mono"
		info.Path, info.Container, info.MediaStreams = c.audio, "flac", []dto.MediaStream{audio}
	default:
		return nil, ErrNotFound
	}
	return &Source{Info: info, Video: id == clipID}, nil
}

type env struct {
	*testing.T
	c   *clip
	s   *Service
	url string
}

func newEnv(t *testing.T, change func(*Deps)) *env {
	t.Helper()
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("kein ffmpeg")
	}
	c, err := makeClip()
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Caps: c.caps, FFmpeg: "ffmpeg", Source: c.source, LogDir: filepath.Join(t.TempDir(), "log"),
		SubtitleFile: func(context.Context, *Source, int) (string, error) { return c.srt, nil },
		Fonts:        func(context.Context, *Source, int) (string, error) { return filepath.Dir(c.font), nil },
		Keyframes: func(context.Context, *Source) ([]int64, int64, error) {
			var l []int64
			for i := range int64(clipSeconds) {
				l = append(l, i*dto.TicksPerSecond)
			}
			return l, clipSeconds * dto.TicksPerSecond, nil
		}}
	if change != nil {
		change(&d)
	}
	e := &env{T: t, c: c, s: testService(t, d)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { route(t, e.s, w, r) }))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

func (e *env) do(method, path string, header ...string) (*http.Response, []byte) {
	e.Helper()
	r, err := http.NewRequest(method, e.url+path, nil)
	if err != nil {
		e.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	c := http.Client{Timeout: time.Minute}
	res, err := c.Do(r)
	if err != nil {
		e.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		e.Fatal(err)
	}
	return res, b
}

func (e *env) get(path string) []byte {
	e.Helper()
	res, b := e.do("GET", path)
	if res.StatusCode != 200 {
		e.Fatalf("%s: %d %s", path, res.StatusCode, b)
	}
	return b
}

type probed struct {
	Streams []struct {
		Codec  string `json:"codec_name"`
		Type   string `json:"codec_type"`
		Width  int
		Height int
		Start  string `json:"start_time"`
	}
	Format struct {
		Start    string `json:"start_time"`
		Duration string
		Name     string `json:"format_name"`
	}
}

func seconds64(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }

// probe prüft Daten mit ffprobe und liest sie einmal ganz.
func (e *env) probe(data []byte) *probed {
	e.Helper()
	p := filepath.Join(e.TempDir(), "x")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		e.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", p).Output()
	var r probed
	if err != nil || json.Unmarshal(out, &r) != nil {
		e.Fatalf("ffprobe: %v %s", err, out)
	}
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", p, "-f", "null", "-").CombinedOutput(); err != nil {
		e.Errorf("nicht abspielbar: %v %s", err, out)
	}
	return &r
}

// brightest ist die größte Helligkeit im ersten Bild.
func (e *env) brightest(data []byte) int {
	e.Helper()
	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", "-", "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "gray", "-")
	cmd.Stdin = bytes.NewReader(data)
	b, err := cmd.Output()
	if err != nil || len(b) == 0 {
		e.Fatal("kein Bild", err)
	}
	m := byte(0)
	for _, v := range b {
		m = max(m, v)
	}
	return int(m)
}

// clean prüft nach dem Beenden: keine Läufe, keine Dateien, keine Prozesse.
func (e *env) clean() {
	e.Helper()
	dir := e.s.dir()
	left := ""
	for range 100 {
		left = ""
		if n := len(e.s.find(func(*Job) bool { return true })); n > 0 {
			left = itoa(n) + " Läufe"
		}
		entries, _ := os.ReadDir(dir)
		for _, f := range entries {
			if f.Name() != marker {
				left += " " + f.Name()
			}
		}
		procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, p := range procs {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(dir)) {
				left += " Prozess " + p
			}
		}
		if left == "" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.Error("übrig:", left)
}

// lines liefert die Adressen einer Playlist, relativ zu base.
func playlistURLs(base string, text []byte) []string {
	var l []string
	for _, line := range strings.Split(string(text), "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			l = append(l, base+line)
		}
	}
	return l
}

func near(a, b, tolerance float64) bool { return a-b < tolerance && b-a < tolerance }

func TestE2EHls(t *testing.T) {
	// gebremst, damit beim Spulen noch nicht alles fertig ist
	slow := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec ffmpeg -readrate 4 \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(d *Deps) { d.FFmpeg = slow })
	base := "/Videos/" + clipID.String() + "/"
	q := "MediaSourceId=" + clipID.String() + "&DeviceId=d&PlaySessionId=p&VideoCodec=h264&AudioCodec=mp3&VideoBitrate=500000&AudioBitrate=128000" +
		"&AllowVideoStreamCopy=false&SegmentContainer=ts&MaxWidth=160"
	master := playlistURLs(base, e.get(base+"master.m3u8?"+q))
	if len(master) == 0 {
		t.Fatal("Master ohne Eintrag")
	}
	main := e.get(master[0])
	segs := playlistURLs(base, main)
	if len(segs) != 14 || !bytes.Contains(main, []byte("#EXT-X-ENDLIST")) {
		t.Fatalf("%d Segmente\n%s", len(segs), main)
	}
	var both []byte
	const offset = 10 // ffmpeg verschiebt ts wegen -max_delay
	for i, u := range segs[:2] {
		b := e.get(u)
		p := e.probe(b)
		if len(p.Streams) != 2 || p.Streams[0].Codec != "h264" || p.Streams[0].Width != 160 || p.Streams[1].Codec != "mp3" ||
			!near(seconds64(p.Format.Duration), 3, 0.3) || !near(seconds64(p.Streams[0].Start), offset+float64(i*3), 0.2) {
			t.Errorf("Segment %d: %+v", i, p)
		}
		both = append(both, b...)
	}
	if e.brightest(both) > 40 {
		t.Error("Bild ist nicht schwarz")
	}
	first := e.s.byPath(filepath.Join(e.s.dir(), outputName(t, e)), Hls)
	// Spulen: neuer Lauf ab Segment 11, danach zurück. In die letzten fünf Sekunden springt auch das Original nicht genau.
	for _, i := range []int{11, 12, 4} {
		if p := e.probe(e.get(segs[i])); !near(seconds64(p.Streams[0].Start), offset+float64(i*3), 0.2) {
			t.Errorf("nach dem Spulen auf %d: %+v", i, p.Streams)
		}
	}
	if first == nil || !first.exited() {
		t.Error("alter Lauf lebt noch")
	}
	if res, b := e.do("HEAD", segs[0]); res.StatusCode != 200 || len(b) != 0 {
		t.Error("HEAD", res.Status)
	}
	e.s.Stop("d", "p")
	e.clean()
	logs, _ := filepath.Glob(filepath.Join(e.s.d.LogDir, "FFmpeg.Transcode-*_"+clipID.String()+"_*.log"))
	if len(logs) != 3 {
		t.Error("Protokolle", logs)
	}
}

// outputName ist der Name der einzigen laufenden Playlist.
func outputName(t *testing.T, e *env) string {
	t.Helper()
	l := e.s.find(func(*Job) bool { return true })
	if len(l) != 1 {
		t.Fatal(len(l), "Läufe")
	}
	return filepath.Base(l[0].Path)
}

func TestE2EFmp4(t *testing.T) {
	e := newEnv(t, nil)
	base := "/Videos/" + clipID.String() + "/"
	for name, c := range map[string]struct {
		q      string
		codecs [2]string
		length int // copyVideo nimmt 6 Sekunden
	}{
		"umwandeln": {"&VideoCodec=h264&AudioCodec=aac&AllowVideoStreamCopy=false&AllowAudioStreamCopy=false&VideoBitrate=300000&MaxWidth=160", [2]string{"h264", "aac"}, 3},
		"kopieren":  {"&VideoCodec=h264&AudioCodec=aac&VideoBitrate=9000000&AudioBitrate=640000", [2]string{"h264", "aac"}, 6},
	} {
		text := e.get(base + "main.m3u8?SegmentContainer=mp4&DeviceId=d&PlaySessionId=" + name + "&MediaSourceId=" + clipID.String() + c.q)
		m := regexp.MustCompile(`#EXT-X-MAP:URI="([^"]+)"`).FindSubmatch(text)
		segs := playlistURLs(base, text)
		if m == nil || len(segs) != (clipSeconds+c.length-1)/c.length {
			t.Fatalf("%s: %s", name, text)
		}
		init := e.get(base + string(m[1]))
		for _, i := range []int{0, 1, len(segs) - 3} {
			seg := e.get(segs[i])
			// ExoPlayer lehnt negative Startzeiten ab
			for at := seg; ; {
				n := bytes.Index(at, []byte("tfdt"))
				if n < 0 {
					break
				}
				if at = at[n+4:]; at[0] == 1 && at[4] >= 0x80 {
					t.Errorf("%s %d: negative Startzeit", name, i)
				}
			}
			p := e.probe(append(bytes.Clone(init), seg...))
			if len(p.Streams) != 2 || p.Streams[0].Codec != c.codecs[0] || p.Streams[1].Codec != c.codecs[1] {
				t.Errorf("%s %d: %+v", name, i, p)
			}
			if !near(seconds64(p.Streams[0].Start), float64(i*c.length), 0.3) {
				t.Errorf("%s: Segment %d beginnt bei %s", name, i, p.Streams[0].Start)
			}
		}
		e.s.Stop("d", name)
	}
	e.clean()
}

// Dauert der Anfang eines Senders länger, als der Client wartet, fragt er noch einmal. Das darf keinen zweiten Lauf auslösen.
func TestE2ELiveAgain(t *testing.T) {
	dir := t.TempDir()
	slow, starts := filepath.Join(dir, "ffmpeg.sh"), filepath.Join(dir, "starts")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\necho x >>"+starts+"\nsleep 1\nexec ffmpeg \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(d *Deps) { d.FFmpeg = slow })
	path := "/Videos/" + clipID.String() + "/live.m3u8?DeviceId=d&PlaySessionId=nochmal&VideoCodec=h264&AudioCodec=aac&VideoBitrate=300000&SegmentContainer=ts&MinSegments=2&AllowVideoStreamCopy=false"
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.url+path, nil)
		if res, err := http.DefaultClient.Do(r); err == nil {
			res.Body.Close()
			t.Error("antwortet, bevor es etwas gibt")
		}
		cancel()
	}
	if text := string(e.get(path)); strings.Count(text, "#EXTINF") < 2 {
		t.Errorf("%s", text)
	}
	if b, _ := os.ReadFile(starts); string(b) != "x\n" {
		t.Errorf("ffmpeg läuft %d-mal", len(b)/2)
	}
}

func TestE2ELive(t *testing.T) {
	e := newEnv(t, nil)
	base := "/Videos/" + clipID.String() + "/"
	text := e.get(base + "live.m3u8?DeviceId=d&PlaySessionId=live&VideoCodec=h264&AudioCodec=aac&VideoBitrate=300000&SegmentContainer=ts&MinSegments=2&AllowVideoStreamCopy=false")
	segs := playlistURLs(base, text)
	if len(segs) < 2 || !strings.Contains(segs[0], "/hls/") {
		t.Fatalf("%s", text)
	}
	if p := e.probe(e.get(segs[0])); p.Streams[0].Codec != "h264" {
		t.Errorf("%+v", p)
	}
	e.s.Stop("d", "live")
	e.clean()
}

func TestE2EProgressive(t *testing.T) {
	e := newEnv(t, nil)
	video, audio := "/Videos/"+clipID.String()+"/stream", "/Audio/"+audioID.String()+"/stream"
	q := "&DeviceId=d&PlaySessionId="
	res, b := e.do("GET", video+".mp4?VideoCodec=h264&AudioCodec=aac&AllowVideoStreamCopy=false&VideoBitrate=300000&StartTimeTicks=300000000"+q+"v")
	if p := e.probe(b); res.Header.Get("Content-Type") != "video/mp4" || !near(seconds64(p.Format.Duration), 10, 1.2) || len(p.Streams) != 2 {
		t.Errorf("%+v %v", p, res.Header)
	}
	for ext, codec := range map[string]string{"mp3": "mp3", "aac": "aac", "opus": "opus", "flac": "flac"} {
		res, b := e.do("GET", audio+"."+ext+"?AudioCodec="+codec+"&AudioBitrate=96000"+q+ext)
		if res.StatusCode != 200 {
			t.Errorf("%s: %d %s", ext, res.StatusCode, b)
			continue
		}
		if p := e.probe(b); p.Streams[0].Codec != codec {
			t.Errorf("%s: %+v", ext, p)
		}
	}
	// unverändert mit Range
	want, err := os.ReadFile(e.c.path)
	if err != nil {
		t.Fatal(err)
	}
	res, b = e.do("GET", video+"?static=true&MediaSourceId="+clipID.String(), "Range", "bytes=100-299")
	if res.StatusCode != 206 || !bytes.Equal(b, want[100:300]) || res.Header.Get("Content-Type") != "video/x-matroska" {
		t.Error(res.Status, len(b), res.Header)
	}
	if res, b = e.do("GET", video+".mkv?static=true"); !bytes.Equal(b, want) {
		t.Error(res.Status, len(b))
	}
	if res, _ = e.do("HEAD", video+".mkv?static=true"); res.ContentLength != int64(len(want)) {
		t.Error(res.ContentLength)
	}
	e.s.Stop("d", "")
	for _, p := range []string{"v", "mp3", "aac", "opus", "flac"} {
		e.s.Stop("d", p)
	}
	e.clean()
}

func TestE2ESubtitles(t *testing.T) {
	e := newEnv(t, nil)
	for i, index := range []string{"2", "3"} { // eingebettet, extern
		u := "/Videos/" + clipID.String() + "/hls1/main/0.ts?runtimeTicks=0&actualSegmentLengthTicks=30000000&VideoCodec=h264&AudioCodec=aac" +
			"&VideoBitrate=900000&SegmentContainer=ts&DeviceId=d&SubtitleMethod=Encode&PlaySessionId=" + index + "&SubtitleStreamIndex=" + index
		if y := e.brightest(e.get(u)); y < 180 {
			t.Errorf("Untertitel %d nicht im Bild, hellster Punkt %d", i, y)
		}
		e.s.Stop("d", index)
	}
	e.clean()
}

// Viele Anfragen gleichzeitig an dieselbe Wiedergabe dürfen nur einen Lauf ergeben.
func TestE2EParallel(t *testing.T) {
	e := newEnv(t, nil)
	u := func(i int) string {
		return "/Videos/" + clipID.String() + "/hls1/main/" + itoa(i) + ".ts?runtimeTicks=" + itoa(i*30000000) +
			"&actualSegmentLengthTicks=30000000&VideoCodec=h264&AudioCodec=aac&VideoBitrate=300000&SegmentContainer=ts&DeviceId=d&PlaySessionId=p"
	}
	e.get(u(0)) // käme ein späteres Segment zuerst, begänne der Lauf dort und müsste noch einmal zurück
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			r, err := http.Get(e.url + u(i%4))
			if err != nil {
				t.Error(err)
				return
			}
			defer r.Body.Close()
			if b, err := io.ReadAll(r.Body); err != nil || r.StatusCode != 200 || len(b) < 188 || b[0] != 0x47 {
				t.Error(i, r.Status, len(b), err)
			}
		})
	}
	wg.Wait()
	logs, _ := os.ReadDir(e.s.d.LogDir)
	if len(logs) != 1 {
		t.Error(len(logs), "Läufe statt einem")
	}
	e.s.Close()
	e.clean()
}

// Ohne Lebenszeichen endet ein Lauf von selbst, auch wenn der Client mitten im Warten verschwindet.
func TestE2EExpire(t *testing.T) {
	e := newEnv(t, nil)
	e.s.hlsPing, e.s.progressivePing, e.s.deleteDelay = 700*time.Millisecond, 700*time.Millisecond, 10*time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for _, p := range []string{"/stream.mp4?PlaySessionId=a", "/hls1/main/0.ts?runtimeTicks=0&actualSegmentLengthTicks=1&SegmentContainer=ts&PlaySessionId=b"} {
		r, _ := http.NewRequestWithContext(ctx, "GET", e.url+"/Videos/"+clipID.String()+p+"&DeviceId=d&VideoCodec=h264&AudioCodec=aac&VideoBitrate=300000&AllowVideoStreamCopy=false&Width=1920&Height=1080", nil)
		if res, err := http.DefaultClient.Do(r); err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}
	e.clean()
}

// Die Abfrage der Fähigkeiten; jellyfin-ffmpeg muss alles können, worauf sich TestOriginal verlässt.
func TestE2EProbe(t *testing.T) {
	c := newEnv(t, nil).c.caps
	if !c.HasEncoder("libx264") || !c.HasDecoder("h264") || c.HasEncoder("gibtsnicht") {
		t.Errorf("%+v", c)
	}
	out, _ := exec.Command("ffmpeg", "-version").Output()
	if !bytes.Contains(out, []byte("Jellyfin")) {
		return
	}
	for o := range filterOptions {
		if !c.HasFilterOption(o) {
			t.Error("Filteroption fehlt", o)
		}
	}
	for o := range bsfOptions {
		if !c.HasBitStreamFilterOption(o) {
			t.Error("Option eines Bitstream-Filters fehlt", o)
		}
	}
	if !c.PauseKey() || !c.HasEncoder("h264_qsv") || !c.HasEncoder("libfdk_aac") || !c.HasFilter("tonemapx") || !c.HasHwaccel("vaapi") {
		t.Errorf("%+v", c)
	}
	t.Logf("%s, Gerät %+v", c.Version(), c.VaapiDevice("/dev/dri/renderD128"))
}

// Echte Hardware, nur wo es sie gibt: AMD über VAAPI, Umwandeln mit Verkleinern und mit eingebranntem Text.
func TestE2EVaapi(t *testing.T) {
	const node = "/dev/dri/renderD128"
	if _, err := os.Stat(node); err != nil {
		t.Skip("keine GPU")
	}
	e := newEnv(t, func(d *Deps) {
		o := defaults()
		o.HardwareAccelerationType, o.VaapiDevice, o.HardwareDecodingCodecs = dto.HardwareAccelerationTypeVaapi, node, []string{"h264"}
		d.Options = func() *dto.EncodingOptions { return o }
	})
	if !e.c.caps.VaapiDevice(node).AMD {
		t.Skip("kein AMD-Treiber")
	}
	for name, sub := range map[string]string{"klein": "", "text": "&SubtitleMethod=Encode&SubtitleStreamIndex=3"} {
		// h264_vaapi von AMD verlangt mindestens 256 Bildpunkte Breite
		b := e.get("/Videos/" + clipID.String() + "/hls1/main/0.ts?runtimeTicks=0&actualSegmentLengthTicks=30000000&VideoCodec=h264&AudioCodec=aac" +
			"&VideoBitrate=900000&SegmentContainer=ts&AllowVideoStreamCopy=false&MaxWidth=288&DeviceId=d&PlaySessionId=" + name + sub)
		if p := e.probe(b); p.Streams[0].Codec != "h264" || p.Streams[0].Width != 288 {
			t.Errorf("%s: %+v", name, p)
		}
		if y := e.brightest(b); (y > 180) != (sub != "") {
			t.Errorf("%s: hellster Punkt %d", name, y)
		}
		e.s.Stop("d", name)
	}
	e.clean()
	src, err := e.s.source(t.Context(), &Request{ID: clipID})
	if err != nil {
		t.Fatal(err)
	}
	for _, keys := range []bool{false, true} {
		a, err := e.s.FrameArguments(&src.Info, &src.Info.MediaStreams[0], 288, time.Second, keys, true)
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		dir := t.TempDir()
		args := append(append([]string{"-nostdin", "-v", "error"}, a.Input...), "-an", "-sn", "-vf", a.Filter, "-c:v", a.Encoder, "-f", "image2", filepath.Join(dir, "%d.jpg"))
		out, err := exec.Command(e.s.d.FFmpeg, args...).CombinedOutput()
		if l, _ := filepath.Glob(filepath.Join(dir, "*.jpg")); err != nil || len(l) < 3 {
			t.Errorf("%d Bilder: %v %s", len(l), err, out)
		}
	}
	logs, _ := filepath.Glob(filepath.Join(e.s.d.LogDir, "*"))
	for _, f := range logs {
		b, _ := os.ReadFile(f)
		want(t, commandLine(string(b)), "h264_vaapi")
		want(t, commandLine(string(b)), "-hwaccel vaapi")
	}
	if len(logs) != 2 {
		t.Error(logs)
	}
}

func TestE2EErrors(t *testing.T) {
	e := newEnv(t, nil)
	id := clipID.String()
	for path, code := range map[string]int{
		"/Videos/" + dto.MD5ID("x").String() + "/main.m3u8?VideoCodec=h264":                            404,
		"/Videos/" + id + "/hls1/main/-2.ts?runtimeTicks=0&actualSegmentLengthTicks=0":                 400,
		"/Videos/" + id + "/hls1/main/0.ts?runtimeTicks=0":                                             400,
		"/Videos/" + id + "/hls1/main/0.ts?runtimeTicks=0&actualSegmentLengthTicks=0&startTimeTicks=5": 400,
		"/Videos/" + id + "/main.m3u8?VideoCodec=h264;x":                                               400,
		"/Videos/" + id + "/main.m3u8?SegmentContainer=mkv":                                            400,
		"/Videos/" + id + "/stream.mp4;x?VideoCodec=h264":                                              400,
		"/Videos/" + id + "/hls/..%2F..%2Fx/a.ts":                                                      404,
	} {
		if res, _ := e.do("GET", path); res.StatusCode != code {
			t.Errorf("%s: %d statt %d", path, res.StatusCode, code)
		}
	}
	e.clean()
}

func TestMain(m *testing.M) {
	var err error
	if clipDir, err = os.MkdirTemp("", "clip"); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(clipDir)
	os.Exit(code)
}
