package livetv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
)

const master = `#EXTM3U
#EXT-X-VERSION:6
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="ton",NAME="Klare Sprache",DEFAULT=NO,LANGUAGE="de",URI="ton/klar.m3u8"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="ton",NAME="Deutsch, Original",DEFAULT=YES,LANGUAGE="de",URI="ton/de.m3u8?a=1,2"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="anderer",NAME="x",DEFAULT=YES,URI="ton/x.m3u8"
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="text",NAME="Deutsch",DEFAULT=YES,URI="text/de.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=640x360,CODECS="avc1.4d401e,mp4a.40.2",AUDIO="ton",SUBTITLES="text"
klein.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=9000000,RESOLUTION=1920x1080,CODECS="hvc1.1.6.L120,mp4a.40.2",AUDIO="ton",SUBTITLES="text"
hevc.m3u8
#EXT-X-STREAM-INF:AVERAGE-BANDWIDTH=1,BANDWIDTH=8000000,RESOLUTION=1920x1080,CODECS="avc1.64002a,mp4a.40.2",AUDIO="ton",SUBTITLES="text",CLOSED-CAPTIONS=NONE
/hd/bild.m3u8?t=9
#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=99999999,RESOLUTION=3840x2160,URI="vorschau.m3u8"
`

func TestBestVariant(t *testing.T) {
	t.Parallel()
	base, _ := url.Parse("https://sender.example/live/master.m3u8?token=x")
	got, apart, err := bestVariant("\ufeff"+strings.ReplaceAll(master, "\n", "\r\n"), base)
	want := `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="ton",NAME="Deutsch, Original",DEFAULT=YES,LANGUAGE="de",URI="https://sender.example/live/ton/de.m3u8?a=1,2"
#EXT-X-STREAM-INF:AVERAGE-BANDWIDTH=1,BANDWIDTH=8000000,RESOLUTION=1920x1080,CODECS="avc1.64002a,mp4a.40.2",AUDIO="ton"
https://sender.example/hd/bild.m3u8?t=9
`
	if err != nil || got != want || !apart {
		t.Errorf("%v\n%s", err, got)
	}
	inf := "#EXT-X-STREAM-INF:BANDWIDTH=%\nx.m3u8\n"
	two := strings.Replace(inf, "%", "1", 1) + strings.Replace(inf, "%", "2", 1)
	if got, apart, err := bestVariant("#EXTM3U\n"+two, base); err != nil || apart || !strings.Contains(got, "BANDWIDTH=2\nhttps://sender.example/live/x.m3u8") {
		t.Errorf("ohne Größe: %v\n%s", err, got)
	}
	for name, l := range map[string]string{
		"keine Liste": "<html>", "leer": "", "schon die Stücke": "#EXTM3U\n#EXTINF:2,\n1.ts\n", "nur eine Größe": "#EXTM3U\n" + strings.Replace(inf, "%", "1", 1),
		"Datei": "#EXTM3U\n" + strings.ReplaceAll(two, "x.m3u8", "file:///etc/passwd"), "Variablen": "#EXTM3U\n#EXT-X-DEFINE:NAME=\"a\",VALUE=\"b\"\n" + two,
		"Ton fehlt": "#EXTM3U\n" + strings.ReplaceAll(two, "\nx", `,AUDIO="fort"`+"\nx"), "ohne Adresse": "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n",
	} {
		if got, _, err := bestVariant(l, base); err == nil {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Beim Einschalten eines HLS-Senders bekommen ffprobe und ffmpeg die gekürzte Liste, der Client erfährt sie nicht.
func TestStreamManifest(t *testing.T) {
	t.Parallel()
	s := testService(t)
	var asked atomic.Int32
	var cookie, dead atomic.Bool
	x := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case dead.Load():
			w.WriteHeader(http.StatusBadGateway)
		case r.URL.Path == "/list":
			_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:-1 tvg-chno=\"1\",Eins\nhttp://" + r.Host + "/geheim/master.m3u8\n"))
		default:
			if cookie.Load() {
				w.Header().Set("Set-Cookie", "a=b")
			}
			asked.Add(1)
			_, _ = w.Write([]byte(master))
		}
	}))
	t.Cleanup(x.Close)
	var probed string
	s.Probe = func(_ context.Context, q *dto.MediaSourceInfo) (*probe.Info, error) {
		probed = q.Path
		return &probe.Info{Container: "hls", Streams: []dto.MediaStream{{Type: dto.MediaStreamTypeVideo, Codec: "h264", Width: dto.P(1920)}, {Type: dto.MediaStreamTypeAudio, Codec: "aac", Index: 1}}}, nil
	}
	if _, err := s.SaveTuner(t.Context(), tuner("m3u", x.URL+"/list")); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshGuide(t.Context(), func(float64) {}); err != nil {
		t.Fatal(err)
	}
	channels, err := s.Channels(t.Context(), true)
	if err != nil || len(channels) != 1 {
		t.Fatalf("%v %v", channels, err)
	}
	i, err := s.Store.Item(t.Context(), s.ChannelID(channels[0].ID))
	if err != nil || i == nil {
		t.Fatal(err)
	}
	open := func() (*LiveStream, dto.MediaSourceInfo) {
		t.Helper()
		l, err := s.Sources(t.Context(), i)
		if err != nil || len(l) != 1 {
			t.Fatalf("%v %v", l, err)
		}
		a, err := s.OpenStream(t.Context(), l[0].OpenToken)
		if err != nil {
			t.Fatal(err)
		}
		return a, a.Source()
	}
	a, q := open()
	if !strings.HasSuffix(q.Path, "/geheim/master.m3u8") || !strings.HasSuffix(q.EncoderPath, "/stream.m3u8") || probed != q.EncoderPath || dto.V(q.EncoderProtocol) != dto.MediaProtocolHttp {
		t.Errorf("Quelle: %+v, ausgelesen %s", q, probed)
	}
	if q.IgnoreDts {
		t.Error("der getrennte Ton geht verloren")
	}
	id := a.manifest.id
	text, ok := s.Manifest(t.Context(), id)
	if !ok || !strings.Contains(text, "/hd/bild.m3u8") || strings.Contains(text, "klein") || asked.Load() != 1 {
		t.Errorf("%d Abrufe\n%s", asked.Load(), text)
	}
	a.manifest.at = time.Now().Add(-time.Hour)
	if s.Manifest(t.Context(), id); asked.Load() != 2 {
		t.Error("veraltete Liste nicht erneuert")
	}
	a.manifest.at = time.Now().Add(-time.Hour)
	dead.Store(true)
	if again, ok := s.Manifest(t.Context(), id); !ok || again != text {
		t.Error("ohne Verbindung gilt die vorige Liste nicht")
	}
	dead.Store(false)

	// Wieder eingeschaltet: Die Abmeldung des vorigen Laufs trifft den neuen nicht.
	s.CloseStream(a.ID)
	if _, ok := s.Manifest(t.Context(), id); ok {
		t.Error("Liste nach dem Ende noch zu haben")
	}
	probed = ""
	b, _ := open()
	s.CloseStream(a.ID)
	if a.ID == b.ID || s.Stream(b.ID) == nil || probed != "" {
		t.Errorf("neuer Strom %q beendet oder neu ausgelesen (%s)", b.ID, probed)
	}
	cookie.Store(true)
	if _, q := open(); q.EncoderPath != "" || q.IgnoreDts {
		t.Error("Cookies des Anbieters gehen verloren")
	}
}
