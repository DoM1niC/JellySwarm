package transcode

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Kein Wert aus der Adresse darf ffmpeg eine Option, eine Datei oder einen Filter unterschieben.
func TestInjection(t *testing.T) {
	t.Parallel()
	const evil = "/etc/passwd"
	names := strings.Fields(`container segmentContainer audioCodec videoCodec subtitleCodec params tag playSessionId mediaSourceId deviceId
		liveStreamId profile level transcodeReasons context subtitleMethod videoRangeType codecTag rotation rangetype codectag audiochannels
		h264-profile h264-level h264-rangetype h264-codectag h264-deinterlace h264-maxrefframes h264-videobitdepth h264-audiochannels
		h264-rotation h264-width h264-framerate hevc-profile hevc-level hevc-codectag aac-profile aac-audiochannels aac-audiobitdepth
		aac-audiosamplerate mp3-audiochannels deinterlace maxrefframes videobitdepth preset crf`)
	values := []string{`x" -y ` + evil + ` "`, `high,movie=` + evil, `4.1:x=` + evil, evil, `../../../..` + evil, `high' -i ` + evil, `x\" -i ` + evil,
		"51\n-y\n" + evil, `;;;x" ` + evil + `;h264 -y ` + evil + `;aac;;;;;;;;;;9 ` + evil + `;;;high -y ` + evil}
	src := func(context.Context, dto.ID, string, string) (*Source, error) {
		return &Source{Video: true, Info: dto.MediaSourceInfo{Id: clipID.String(), Path: "/film.mkv", Container: "mkv", Protocol: dto.MediaProtocolFile,
			RunTimeTicks: dto.P(600 * dto.TicksPerSecond), MediaStreams: []dto.MediaStream{
				{Index: 0, Type: dto.MediaStreamTypeVideo, Codec: "mpeg4", Width: dto.P(1920), Height: dto.P(1080), RealFrameRate: dto.P(25.0)},
				{Index: 1, Type: dto.MediaStreamTypeAudio, Codec: "dts", Channels: dto.P(6)},
				{Index: 2, Type: dto.MediaStreamTypeSubtitle, Codec: "subrip"}}}}, nil
	}
	runs := 0
	for _, hw := range []dto.HardwareAccelerationType{dto.HardwareAccelerationTypeNone, dto.HardwareAccelerationTypeQsv} {
		o := defaults()
		o.HardwareAccelerationType, o.AllowHevcEncoding = hw, true
		s := testService(t, Deps{Source: src, FFmpeg: "/bin/false", Options: func() *dto.EncodingOptions { return o }})
		for _, target := range []string{"/Videos/%s/hls1/main/0.ts?runtimeTicks=0&actualSegmentLengthTicks=0&SegmentContainer=ts",
			"/Videos/%s/stream.mkv?SubtitleStreamIndex=2&SubtitleMethod=Embed", "/Audio/%s/stream.mp3?x=1"} {
			for _, n := range names {
				for _, v := range values {
					u := strings.Replace(target, "%s", clipID.String(), 1) + "&VideoCodec=h264&AudioCodec=aac&" + n + "=" + url.QueryEscape(v)
					w := httptest.NewRecorder()
					route(t, s, w, httptest.NewRequest("GET", u, nil))
					if w.Code == 200 {
						t.Errorf("%s: 200 trotz /bin/false", u)
					}
				}
			}
		}
		s.Close()
		files, _ := filepath.Glob(filepath.Join(s.d.LogDir, "*"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			runs++
			if args := commandLine(string(b)); strings.Contains(args, evil) || strings.Contains(args, "movie=") {
				t.Errorf("eingeschleust: %s", args)
			}
		}
		if left, _ := os.ReadDir(s.dir()); len(left) != 1 {
			t.Error("Dateien übrig", left)
		}
	}
	if runs < 200 {
		t.Error("zu wenige Läufe geprüft:", runs)
	}
}

// Auch Angaben aus der Mediendatei sind fremd: Dateinamen, Kopfzeilen, Sprachen, Zeichensätze.
func TestForeignSource(t *testing.T) {
	t.Parallel()
	const name = `/m/a" -y b',c;[d]:\e%d$(x)` + "\n.mkv"
	h := newHelper(&fakeCaps{all: true, version: ver(7, 1)}, nil)
	st := videoState(dto.SubtitleDeliveryMethodEncode, 0, subtitle(2, "srt", name+".srt"))
	st.MediaPath, st.MediaSource.Path = name, name
	st.MediaSource.Container, st.OutputFilePath = `mkv" -y x`, "/t/aus.mp4"
	st.SubtitleCharset = `utf8',movie=x`
	args := SplitArgs(h.progressiveVideo(st))
	inputs := 0
	for i, a := range args {
		if a == "-i" {
			inputs++
			if args[i+1] != "file:"+name {
				t.Errorf("Eingabe %q", args[i+1])
			}
		}
		if a == "-y" && args[i+1] != "/t/aus.mp4" {
			t.Errorf("Ausgabe %q", args[i+1])
		}
		if strings.Contains(a, "movie=") {
			t.Errorf("Filter %q", a)
		}
	}
	if inputs != 1 {
		t.Error(inputs, "Eingaben", args)
	}
	st = videoState(dto.SubtitleDeliveryMethodDrop, -1)
	st.InputProtocol, st.MediaPath, st.OutputFilePath = dto.MediaProtocolHttp, "http://h/x\" -y /b", "/t/aus.mp4"
	st.RemoteHTTPHeader = map[string]string{"User-Agent": "a\" -y /b\r\nX: y", "Referer": "http://r\r\nCookie: z"}
	for _, a := range SplitArgs(h.progressiveVideo(st)) {
		if a == "/b" || strings.Contains(a, "\r\nX: y") || strings.Contains(a, "\r\nCookie") {
			t.Errorf("Kopfzeile bricht aus: %q", a)
		}
	}
}

type pipe struct{ strings.Builder }

func (*pipe) Close() error { return nil }

func TestThrottle(t *testing.T) {
	t.Parallel()
	for _, key := range []bool{true, false} {
		w := &pipe{}
		j := testJob()
		j.stdin = w
		for _, on := range []bool{false, true, true, false, true} {
			j.pause(on, key)
		}
		close(j.done)
		j.stop(key)
		j.pause(true, key)
		if want := map[bool]string{true: "pupuq\n", false: "c\nc\nq\n"}[key]; w.String() != want {
			t.Errorf("%v: %q statt %q", key, w.String(), want)
		}
	}
	const sec = dto.TicksPerSecond
	file := filepath.Join(t.TempDir(), "x")
	_ = os.WriteFile(file, make([]byte, 1000), 0o600)
	for i, c := range []struct {
		j    *Job
		want bool
	}{
		{&Job{}, false}, {&Job{position: 500 * sec}, false}, {&Job{position: 500 * sec, downloadPos: 320 * sec}, true},
		{&Job{position: 500 * sec, downloadPos: 321 * sec}, false}, {&Job{position: 1000 * sec, downloaded: 100, transcoded: dto.P(int64(1000))}, true},
		{&Job{position: 1000 * sec, downloaded: 900, transcoded: dto.P(int64(1000))}, false},
		{&Job{position: 1000 * sec, downloaded: 100, Path: file}, true}, {&Job{position: 1000 * sec, downloaded: 100, Path: "/fehlt"}, false},
	} {
		if got := c.j.tooFarAhead(180); got != c.want {
			t.Errorf("Fall %d: %v", i, got)
		}
	}
}

func TestCleanSegments(t *testing.T) {
	t.Parallel()
	s := testService(t, Deps{})
	playlist := filepath.Join(s.dir(), "abc.m3u8")
	for _, n := range []string{"abc.m3u8", "abc-1.mp4", "abc0.mp4", "abc1.mp4", "abc2.mp4", "abc3.mp4", "fremd1.mp4"} {
		if err := os.WriteFile(filepath.Join(s.dir(), n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	j := testJob()
	j.Path = playlist
	for i := range 3 {
		j.segmentServed(i, int64(i+1)*10*dto.TicksPerSecond)
	}
	s.cleanSegments(j, 40)
	if len(outputFiles(playlist)) != 6 {
		t.Error("zu früh gelöscht")
	}
	s.cleanSegments(j, 5) // Abrufstelle 30, also alles bis 25 Sekunden
	left := map[string]bool{}
	entries, _ := os.ReadDir(s.dir())
	for _, e := range entries {
		left[e.Name()] = true
	}
	for n, want := range map[string]bool{"abc.m3u8": true, "abc-1.mp4": true, "abc0.mp4": false, "abc1.mp4": false, "abc2.mp4": true, "abc3.mp4": true,
		"fremd1.mp4": true} {
		if left[n] != want {
			t.Errorf("%s vorhanden: %v", n, left[n])
		}
	}
}

// Zugangsdaten entfernter Quellen stehen weder im Protokoll noch in der Meldung.
func TestRedact(t *testing.T) {
	t.Parallel()
	const secret = "geheim123"
	src := func(context.Context, dto.ID, string, string) (*Source, error) {
		return &Source{Video: true, Info: dto.MediaSourceInfo{Id: "x", Path: "http://u:" + secret + "@h/a?token=" + secret, Container: "ts",
			Protocol: dto.MediaProtocolHttp, IsRemote: true, RequiredHttpHeaders: map[string]string{"Authorization": secret, "User-Agent": secret},
			MediaStreams: []dto.MediaStream{{Type: dto.MediaStreamTypeVideo, Codec: "h264"}}}}, nil
	}
	s := testService(t, Deps{Source: src, FFmpeg: "/bin/false"})
	w := httptest.NewRecorder()
	route(t, s, w, httptest.NewRequest("GET", "/Videos/"+clipID.String()+"/stream.ts?VideoCodec=h264&DeviceId=d", nil))
	s.Close()
	files, _ := filepath.Glob(filepath.Join(s.d.LogDir, "*"))
	if len(files) != 1 {
		t.Fatal(files, w.Code)
	}
	if b, _ := os.ReadFile(files[0]); strings.Contains(string(b), secret) || strings.Contains(w.Body.String(), secret) {
		t.Errorf("Zugangsdaten sichtbar:\n%s", b)
	}
}

func TestAdmit(t *testing.T) {
	t.Parallel()
	s := testService(t, Deps{})
	add := func(o owner, active int, age time.Duration) *Job {
		j := testJob()
		j.owner, j.active, j.lastPing, j.Path = &o, active, time.Now().Add(-age), "/gibt/es/nicht"
		s.jobs = append(s.jobs, j)
		return j
	}
	try := func(o owner) error {
		err := s.admit(&o)
		s.started(&o)
		return err
	}
	// Dreißig Zuschauer eines verbundenen Servers, alle über einen Zugang
	for n := range 30 {
		o := owner{user: "a", device: itoa(n)}
		if err := try(o); err != nil {
			t.Fatal(n, err)
		}
		add(o, 1, 0)
	}
	// Ein Gerät, das schnell umschaltet: Der am längsten ungenutzte Lauf weicht
	tv := owner{user: "b", device: "tv"}
	var l []*Job
	for n := range maxPerDevice {
		l = append(l, add(tv, 0, time.Duration(n)*time.Second))
	}
	if err := try(tv); err != nil || slices.Contains(s.jobs, l[maxPerDevice-1]) || !slices.Contains(s.jobs, l[0]) {
		t.Error("der älteste Lauf ist nicht gewichen", err)
	}
	if err := try(owner{user: "b", device: "handy"}); err != nil {
		t.Error("anderes Gerät:", err)
	}
	for range 2 {
		add(tv, 1, 0)
	}
	close(l[0].done) // fertig, zählt nicht mehr
	if err := try(tv); err != nil {
		t.Error("fertiger Lauf zählt mit:", err)
	}
	// Ohne Anmeldung
	for n := range maxWithoutSignIn {
		o := owner{device: itoa(n), address: itoa(n / 2)}
		if err := try(o); err != nil {
			t.Fatal(n, err)
		}
		add(o, 1, 0)
		if err := try(owner{address: "0"}); n > 0 && !errors.Is(err, errBusy) {
			t.Error("dritter Lauf einer Adresse:", err)
		}
	}
	if err := try(owner{address: "9"}); !errors.Is(err, errBusy) {
		t.Error("Gesamtzahl ohne Anmeldung:", err)
	}
	if err := try(owner{user: "c"}); err != nil {
		t.Error("angemeldet:", err)
	}
	w := httptest.NewRecorder()
	if s.fail(w, httptest.NewRequest("GET", "/", nil), errBusy); w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Error(w.Code, w.Header())
	}
	s.jobs = nil
}

// Kommt ffmpeg nach einem Sprung nicht in Gang, bleiben die Abschnitte davor nicht liegen.
func TestFailedRestart(t *testing.T) {
	t.Parallel()
	s := testService(t, Deps{Source: func(context.Context, dto.ID, string, string) (*Source, error) {
		return &Source{Video: true, Info: dto.MediaSourceInfo{Id: "1", Path: "/x.mkv", Container: "mkv", Protocol: dto.MediaProtocolFile, RunTimeTicks: dto.P(int64(600 * dto.TicksPerSecond)),
			MediaStreams: []dto.MediaStream{{Type: dto.MediaStreamTypeVideo, Codec: "h264", Width: dto.P(320), Height: dto.P(180)}}}}, nil
	}})
	r := httptest.NewRequest("GET", "/Videos/x/hls1/main/90.ts?VideoCodec=h264&SegmentContainer=ts&DeviceId=d&PlaySessionId=p", nil)
	x, err := s.hlsSession(r, dto.NewID(), false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := trimExt(x.st.OutputFilePath) + ".m3u8"
	for n := range 3 {
		if err := os.WriteFile(segmentPath(list, "ts", n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.segment(t.Context(), x, 90); err == nil {
		t.Fatal("kein Fehler")
	}
	if l := outputFiles(list); len(l) != 0 {
		t.Error("übrig:", l)
	}
}

type endless struct{}

func (endless) Read(b []byte) (int, error) { return len(b), nil }

func TestPump(t *testing.T) {
	t.Parallel()
	s := testService(t, Deps{})
	f, err := os.Create(filepath.Join(t.TempDir(), "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := os.Open(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	j := testJob()
	go func() {
		for _, p := range []string{"eins ", "zwei ", "drei"} {
			_, _ = io.WriteString(f, p)
			time.Sleep(80 * time.Millisecond)
		}
		close(j.done)
	}()
	w := httptest.NewRecorder()
	s.pump(w, httptest.NewRequest("GET", "/", nil), r, j, 0)
	if w.Body.String() != "eins zwei drei" || j.downloaded != 14 {
		t.Errorf("%q %d", w.Body, j.downloaded)
	}

	// Ein Client, der nichts mehr abnimmt, wird bei Live-Streams getrennt
	if writeWait(&State{MediaSource: &dto.MediaSourceInfo{IsInfiniteStream: true}}) != 0 || writeWait(&State{MediaSource: &dto.MediaSourceInfo{LiveStreamId: "1"}}) != 2*time.Minute {
		t.Error("Frist falsch")
	}
	done := make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		s.pump(w, r, endless{}, nil, 200*time.Millisecond)
	}))
	defer h.Close()
	res, err := http.Get(h.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("angehaltener Client hält den Stream")
	}
}
