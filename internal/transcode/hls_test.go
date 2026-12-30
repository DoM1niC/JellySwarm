package transcode

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const ms = dto.TicksPerMillisecond

// Portiert aus Jellyfin.MediaEncoding.Hls.Tests und Jellyfin.Api.Tests/Controllers.

func TestSegments(t *testing.T) {
	t.Parallel()
	for i, c := range []struct {
		keys    []int64
		total   int64
		desired int
		wants   []int64
	}{
		{[]int64{0, 10427 * ms, 20854 * ms, 31240 * ms}, 35000 * ms, 6000, []int64{10427 * ms, 10427 * ms, 10386 * ms, 3760 * ms}},
		{[]int64{0, 1000 * ms, 2000 * ms, 3000 * ms, 4000 * ms, 5000 * ms}, 10000 * ms, 2000, []int64{2000 * ms, 2000 * ms, 6000 * ms}},
		{[]int64{0}, 10000 * ms, 6000, []int64{10000 * ms}},
		{nil, 10000 * ms, 6000, []int64{10000 * ms}},
		{[]int64{10000 * ms}, 0, 6000, []int64{10000 * ms}},
		{[]int64{0, 5000 * ms, 10000 * ms}, 9900 * ms, 6000, []int64{10000 * ms}},
	} {
		if got := computeSegments(c.keys, c.total, c.desired); !slices.Equal(got, c.wants) {
			t.Errorf("Schlüsselbilder %d: %v statt %v", i, got, c.wants)
		}
	}
	for i, c := range []struct {
		desired int
		total   int64
		wants   []int64
	}{
		{6000, 13000, []int64{6000, 6000, 1000}}, {3000, 15000, []int64{3000, 3000, 3000, 3000, 3000}},
		{6000, 25000, []int64{6000, 6000, 6000, 6000, 1000}}, {6000, 20123, []int64{6000, 6000, 6000, 2123}}, {6000, 1234, []int64{1234}},
	} {
		got, err := equalSegments(c.desired, c.total*ms)
		for j := range c.wants {
			c.wants[j] *= ms
		}
		if err != nil || !slices.Equal(got, c.wants) {
			t.Errorf("gleiche Länge %d: %v %v", i, got, err)
		}
	}
	for _, c := range [][2]int64{{0, 1000000}, {1000, 0}, {-1, 1}, {1000, -5}} {
		if _, err := equalSegments(int(c[0]), c[1]); err == nil {
			t.Errorf("%v angenommen", c)
		}
	}
	for _, c := range []struct {
		path    string
		allowed []string
		ok      bool
	}{{"testfile.mkv", nil, false}, {"testfile.flv", []string{".mp4", ".mkv", ".ts"}, false},
		{"testfile.flv", []string{".mp4", ".mkv", ".ts", ".flv"}, true}, {"/some/arbitrarily/long/path/testfile.mkv", []string{"mkv"}, true},
		{"testfile", []string{".mp4"}, false}} {
		if extractionAllowed(c.path, c.allowed) != c.ok {
			t.Errorf("%s %v", c.path, c.allowed)
		}
	}
}

func TestDoviTag(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		profile *int
		wants   string
	}{{dto.P(8), "hvc1"}, {dto.P(5), "dvh1"}, {dto.P(7), "dvh1"}, {nil, "dvh1"}} {
		if got := doviTag(&dto.MediaStream{DvProfile: c.profile}); got != c.wants {
			t.Errorf("%v: %s", c.profile, got)
		}
	}
}

func testJob() *Job { return &Job{log: slog.Default(), done: make(chan struct{})} }

func TestWaitIdle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if waitIdle(ctx, nil) != nil || waitIdle(ctx, testJob()) != nil {
		t.Error("ohne Anfragen darf nichts warten")
	}
	j := testJob()
	j.addActive(2)
	done := make(chan error, 1)
	go func() { done <- waitIdle(ctx, j) }()
	j.addActive(-1)
	select {
	case <-done:
		t.Error("wartet nicht auf jede Anfrage")
	case <-time.After(150 * time.Millisecond):
	}
	j.addActive(-1)
	if err := <-done; err != nil {
		t.Error(err)
	}
	j.addActive(1)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := waitIdle(cctx, j); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	j = testJob()
	var wg sync.WaitGroup
	for range 1000 {
		wg.Go(func() { j.addActive(1) })
		wg.Go(func() { j.addActive(-1) })
	}
	wg.Wait()
	if j.activeRequests() != 0 {
		t.Error(j.active)
	}
}

func TestHighestServed(t *testing.T) {
	t.Parallel()
	const sec = dto.TicksPerSecond
	j := testJob()
	j.segmentServed(-1, 0)
	if n := j.highestServed(3600 * sec); n != -1 {
		t.Errorf("Init-Datei zählt mit: %d", n)
	}
	j.segmentServed(0, 6*sec)
	j.segmentServed(1, 12*sec)
	if j.highestServed(12*sec) != 1 || j.highestServed(119*sec/10) != 0 {
		t.Error("Grenze falsch")
	}
	j = testJob()
	for i := range 520 {
		j.segmentServed(i, int64(i+1)*66*sec/10)
	}
	if n := j.highestServed(520*66*sec/10 - 120*sec); n != 500 {
		t.Error(n)
	}
}

func testService(t *testing.T, d Deps) *Service {
	t.Helper()
	base := t.TempDir()
	if d.Options == nil {
		o := defaults()
		d.Options = func() *dto.EncodingOptions { return o }
	}
	if d.Caps == nil {
		d.Caps = &fakeCaps{all: true, version: ver(7, 1)}
	}
	if d.Source == nil {
		d.Source = func(context.Context, dto.ID, string, string) (*Source, error) { return nil, ErrNotFound }
	}
	if d.FFmpeg == "" {
		d.FFmpeg = "/gibt/es/nicht"
	}
	if d.LogDir == "" {
		d.LogDir = filepath.Join(base, "log")
	}
	d.TranscodeDir = func() string { return filepath.Join(base, "transcodes") }
	d.Log = slog.New(slog.DiscardHandler)
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	s.deleteDelay = time.Millisecond
	t.Cleanup(s.Close)
	return s
}

func TestLegacySegments(t *testing.T) {
	t.Parallel()
	s := testService(t, Deps{})
	dir := s.dir()
	for name, text := range map[string]string{"segment.mp3": "ton", "list.m3u8": "#EXTM3U", "playlist123.m3u8": "#EXTM3U", "seg1.ts": "bild"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	evil := dir + "-evil"
	if err := os.MkdirAll(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(evil, "passwd.mp3"), []byte("geheim"), 0o600)
	try := func(f func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f(w, httptest.NewRequest("GET", "/x", nil))
		return w
	}
	audio := func(id, ext string) *httptest.ResponseRecorder {
		return try(func(w http.ResponseWriter, r *http.Request) { s.ServeLegacyAudioSegment(w, r, id, ext) })
	}
	list := func(id string) *httptest.ResponseRecorder {
		return try(func(w http.ResponseWriter, r *http.Request) { s.ServeLegacyPlaylist(w, r, id) })
	}
	seg := func(pl, id, c string) *httptest.ResponseRecorder {
		return try(func(w http.ResponseWriter, r *http.Request) { s.ServeLegacySegment(w, r, pl, id, c) })
	}
	if w := audio("segment", ".mp3"); w.Code != 200 || w.Body.String() != "ton" || w.Header().Get("Content-Type") != "audio/mpeg" {
		t.Error(w.Code, w.Body, w.Header())
	}
	for _, id := range []string{"../../../../etc/passwd", "subdir/../../../../etc/passwd", "/etc/passwd", "../" + filepath.Base(evil) + "/passwd",
		`..\x`, "..", "a\x00"} {
		if w := audio(id, ".mp3"); w.Code != 400 && (id != ".." || w.Code != 404) { // „...mp3“ ist ein harmloser Name
			t.Errorf("Ton %q: %d", id, w.Code)
		}
		if w := list(id); w.Code != 400 && w.Code != 404 {
			t.Errorf("Playlist %q: %d", id, w.Code)
		}
		if w := seg("playlist123", id, "ts"); w.Code != 400 && w.Code != 404 {
			t.Errorf("Segment %q: %d", id, w.Code)
		}
	}
	if w := audio("list", ".m3u8"); w.Code != 400 {
		t.Error("andere Endung", w.Code)
	}
	if w := list("list"); w.Code != 200 || w.Header().Get("Content-Type") != mimePlaylist {
		t.Error(w.Code, w.Header())
	}
	if w := seg("playlist123", "seg1", "ts"); w.Code != 200 || w.Body.String() != "bild" {
		t.Error(w.Code, w.Body)
	}
	if w := seg("fehlt", "seg1", "ts"); w.Code != 404 {
		t.Error(w.Code)
	}
	if w := seg("playlist123", "seg1", "t/s"); w.Code != 400 {
		t.Error(w.Code)
	}
}

func TestQuery(t *testing.T) {
	t.Parallel()
	q, err := parseQuery("DeviceId=a%20b&videocodec=h264,hevc&h264-Profile=high&h264-profile=main&params=;dev;src;true;vp9;;3&x=1;2")
	if err != nil {
		t.Fatal(err)
	}
	r, err := parseRequest(q, dto.ID{}, dto.SubtitleDeliveryMethodExternal, dto.EncodingContextStreaming)
	if err != nil {
		t.Fatal(err)
	}
	if r.DeviceID != "dev" || r.VideoCodec != "vp9" || r.MediaSourceID != "src" || !r.Static || val(r.AudioStreamIndex) != 3 ||
		r.option("h264-profile") != "high,main" || r.option("X") != "1;2" || r.option("DeviceId") != "" {
		t.Errorf("%+v", r)
	}
	for _, bad := range []string{"videoCodec=h264;rm", "audioCodec=" + strings.Repeat("a", 41), "container=a/b", "level=4.1%0a", "level=x",
		"maxWidth=-1", "maxWidth=99999999999", "framerate=NaN", "framerate=Inf", "segmentLength=-3", "static=ja", "subtitleMethod=Quatsch",
		"startTimeTicks=9223372036854775807", "params=;;;;;;x", "a=%zz", "width=100000", "segmentContainer=%22", "audioChannels=1000"} {
		q, err := parseQuery(bad)
		if err == nil {
			_, err = parseRequest(q, dto.ID{}, dto.SubtitleDeliveryMethodExternal, dto.EncodingContextStreaming)
		}
		if !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s angenommen: %v", bad, err)
		}
	}
	if q2 := q.with("VIDEOCODEC", "av1"); q2.get("videoCodec") != "av1" || q.get("videoCodec") != "h264,hevc" || q2[1].key != "videocodec" {
		t.Error("with")
	}
	if _, err := parseQuery(strings.Repeat("a", maxQuery+1)); err == nil {
		t.Error("lange Abfrage angenommen")
	}
}

func TestCodecStrings(t *testing.T) {
	t.Parallel()
	for got, wants := range map[string]string{
		h264String("High", 51): "avc1.640033", h264String("Main", 41): "avc1.4D4029", h264String("Baseline", 30): "avc1.42E01E",
		h264String("", 40): "avc1.424028", h265String("Main 10", 153): "hvc1.2.4.L153.B0", h265String("Main", 120): "hvc1.1.4.L120.B0",
		aacString("HE-AAC"): "mp4a.40.5", aacString("LC"): "mp4a.40.2", dtsString("DTS-HD MA"): "dtsh", dtsString("x"): "dtsc",
		av1String("Main", 8, 10): "av01.0.08M.10", av1String("High", 99, 7): "av01.1.19M.08", doviString(5, 6, "hevc"): "dvh1.05.06",
		doviString(10, 9, "AV1"): "dav1.10.09", vp9String(1920, 1080, "yuv420p", 24, 8): "vp09.00.40.08",
		vp9String(3840, 2160, "yuv420p10le", 60, 10): "vp09.02.51.10", vp9String(0, 0, "", 0, 0): "vp09.00.00.08",
	} {
		if got != wants {
			t.Errorf("%s statt %s", got, wants)
		}
	}
}

func TestProgress(t *testing.T) {
	t.Parallel()
	p, ok := parseProgress("frame=  120 fps= 48 q=28.0 size=    1024kB time=00:00:05.00 bitrate=1677.7kbits/s speed=2x", 10*dto.TicksPerSecond,
		dto.P(60*dto.TicksPerSecond))
	if !ok || *p.fps != 48 || *p.position != 15*dto.TicksPerSecond || *p.percent != 25 || *p.bytes != 1<<20 ||
		*p.bitrate != int(math.Ceil(1677.7*1024)) {
		t.Errorf("%+v", p)
	}
	if _, ok := parseProgress("Press [q] to stop", 0, nil); ok {
		t.Error("keine Statuszeile")
	}
	if p, ok := parseProgress("frame=1 fps=0.0 q=0 size=N/A time=N/A bitrate=N/A", 0, dto.P(int64(1))); !ok || p.position != nil {
		t.Error("N/A")
	}
}

func TestPrepareDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".jellyfin-data"), nil, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "jellyfin.db"), []byte("wichtig"), 0o600)
	_, err := New(Deps{Options: defaults, Caps: &fakeCaps{}, FFmpeg: "x", LogDir: dir, TranscodeDir: func() string { return dir },
		Source: func(context.Context, dto.ID, string, string) (*Source, error) { return nil, nil }})
	if err == nil || !fileExists(filepath.Join(dir, "jellyfin.db")) {
		t.Error("fremder Ordner geleert", err)
	}
	above := t.TempDir() // die Daten liegen eine Ebene tiefer
	if err := errors.Join(os.Mkdir(filepath.Join(above, "jellyfin"), 0o755), os.WriteFile(filepath.Join(above, "jellyfin", ".jellyfin-data"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if prepareDir(above) == nil {
		t.Error("Ordner oberhalb der Daten angenommen")
	}
	if prepareDir("relativ") == nil || prepareDir("") == nil {
		t.Error("relativer Pfad angenommen")
	}
}

// Beim Start verschwinden nur Dateien: weder der Ordner selbst, auch nicht als Verweis, noch etwas außerhalb.
func TestClearDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir, other, link := filepath.Join(base, "echt"), filepath.Join(base, "fremd"), filepath.Join(base, "verweis")
	for _, p := range []string{filepath.Join(dir, "unter", "b.ts"), filepath.Join(dir, "a.m3u8"), filepath.Join(other, "film.mkv")} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte("x"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(dir, link), os.Symlink(other, filepath.Join(dir, "ordner")), os.Symlink(filepath.Join(other, "film.mkv"), filepath.Join(dir, "datei"))); err != nil {
		t.Fatal(err)
	}
	s, err := New(Deps{Options: defaults, Caps: &fakeCaps{}, FFmpeg: "x", LogDir: base, TranscodeDir: func() string { return link },
		Source: func(context.Context, dto.ID, string, string) (*Source, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{link, filepath.Join(link, marker), filepath.Join(dir, "unter"), filepath.Join(dir, "ordner"), filepath.Join(other, "film.mkv")} {
		if _, err := os.Lstat(p); err != nil {
			t.Error(err)
		}
	}
	for _, p := range []string{"a.m3u8", "unter/b.ts", "datei"} {
		if _, err := os.Lstat(filepath.Join(dir, p)); err == nil {
			t.Error("nicht gelöscht", p)
		}
	}
}
