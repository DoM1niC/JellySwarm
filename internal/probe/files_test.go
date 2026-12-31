package probe

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe/subtitle"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const testID = "0b0c8fd1e5b14c5da2c1a8f7f0a7a001"

func newService(t *testing.T, change func(*Config)) *Service {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{
		FFmpegPath: "ffmpeg", FFprobePath: "ffprobe",
		DataPath: filepath.Join(dir, "data"), TrickplayPath: filepath.Join(dir, "data", "trickplay"),
		InternalMetadataPath: filepath.Join(dir, "metadata"), TempPath: filepath.Join(dir, "temp 100% [x]"),
	}
	if change != nil {
		change(&cfg)
	}
	s := New(cfg, nil)
	t.Cleanup(s.Close)
	return s
}

// PathHelperTests.
func TestSafeLeafName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"": "", ".": "", "..": "", "font.ttf": "font.ttf", "/etc/passwd": "passwd", "../../../etc/passwd": "passwd",
		"a/b/font.ttf": "font.ttf", "dir/": "", "a\x00b": "",
	} {
		if got := SafeLeafName(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
	for path, want := range map[string]bool{
		"/tmp/root/sub/file.txt": true, "/tmp/root": true, "/tmp/root/../../etc/passwd": false, "/tmp/rootset/file.txt": false, "/tmp/root/..file": true,
	} {
		if got := Contained("/tmp/root", path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestPaths(t *testing.T) {
	t.Parallel()
	s := New(Config{DataPath: "/data", TrickplayPath: "/data/trickplay", InternalMetadataPath: "/meta"}, nil)
	id := dto.MustID(testID)
	const dashed = "0b/0b0c8fd1-e5b1-4c5d-a2c1-a8f7f0a7a001"
	if p, ok := s.SubtitlePath(testID, 3, ".srt"); !ok || p != "/data/subtitles/"+dashed+"/3.srt" {
		t.Error(p, ok)
	}
	if p, ok := s.AttachmentFolder(testID); !ok || p != "/data/attachments/"+dashed {
		t.Error(p, ok)
	}
	if _, ok := s.SubtitlePath("../../etc", 3, ".srt"); ok {
		t.Error("Kennung ohne GUID angenommen")
	}
	if p := TrickplayTilePath(s.TrickplayFolder(id), dto.TrickplayInfoDto{Width: 320, TileWidth: 10, TileHeight: 9}, 2); p != "/data/trickplay/"+dashed+"/320 - 10x9/2.jpg" {
		t.Error(p)
	}
	if p := TrickplayFolderBeside("/media/Film.2020.mkv"); p != "/media/Film.2020.trickplay" {
		t.Error(p)
	}
	at := time.Date(2024, 1, 2, 3, 4, 5, 600, time.UTC)
	if p := s.ChapterImagePath(id, at, 150); p != "/meta/library/0b/"+testID+"/chapters/638397614450000006_150.jpg" {
		t.Error(p)
	}
}

// SubtitleEncoderTests.GetReadableFile_Valid_Success.
func TestSubtitleFileExternal(t *testing.T) {
	t.Parallel()
	s := New(Config{}, nil)
	for _, c := range []struct {
		path, codec, format string
		protocol            dto.MediaProtocol
	}{
		{"/media/sub.ass", "", "ass", dto.MediaProtocolFile},
		{"/media/sub.ssa", "", "ssa", dto.MediaProtocolFile},
		{"/media/sub.SRT", "", "srt", dto.MediaProtocolFile},
		{"/media/sub.sup", "", "pgssub", dto.MediaProtocolFile},
		{"/media/sub", "subrip", "srt", dto.MediaProtocolFile},
		{"https://example.org/sub.vtt?token=x", "", "vtt", dto.MediaProtocolHttp},
	} {
		got, err := s.SubtitleFile(t.Context(), &dto.MediaSourceInfo{Protocol: dto.MediaProtocolHttp}, &dto.MediaStream{Path: c.path, Codec: c.codec, IsExternal: true})
		if want := (SubtitleFile{Path: c.path, Protocol: c.protocol, Format: c.format, External: true}); err != nil || got != want {
			t.Errorf("%s: %+v %v", c.path, got, err)
		}
	}
	if _, err := s.SubtitleFile(t.Context(), &dto.MediaSourceInfo{Id: "livetv_1"}, &dto.MediaStream{Codec: "srt"}); !errors.Is(err, ErrNoCache) {
		t.Error(err)
	}
}

func TestSubtitlePlaylist(t *testing.T) {
	t.Parallel()
	got, err := SubtitlePlaylist(65*dto.TicksPerSecond, 30, "a&b")
	want := `#EXTM3U
#EXT-X-TARGETDURATION:30
#EXT-X-VERSION:3
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-PLAYLIST-TYPE:VOD
#EXTINF:30,
stream.vtt?CopyTimestamps=true&AddVttTimeMap=true&StartPositionTicks=0&EndPositionTicks=300000000&ApiKey=a%26b
#EXTINF:30,
stream.vtt?CopyTimestamps=true&AddVttTimeMap=true&StartPositionTicks=300000000&EndPositionTicks=600000000&ApiKey=a%26b
#EXTINF:5,
stream.vtt?CopyTimestamps=true&AddVttTimeMap=true&StartPositionTicks=600000000&EndPositionTicks=650000000&ApiKey=a%26b
#EXT-X-ENDLIST
`
	if err != nil || got != want {
		t.Errorf("%v\n%s", err, got)
	}
	for _, c := range [][2]int64{{0, 10}, {1 << 60, 1}, {10, 0}, {10, -1}} {
		if _, err := SubtitlePlaylist(c[0], int(c[1]), ""); err == nil {
			t.Errorf("%v: Fehler erwartet", c)
		}
	}
}

func TestAttachmentJobs(t *testing.T) {
	t.Parallel()
	got := attachmentJobs([]dto.MediaAttachment{
		{Index: 3, FileName: "a.ttf"}, {Index: 4, FileName: "../../a.ttf"}, {Index: 5}, {Index: 6, FileName: "cover.jpg", Codec: "MJPEG"}, {Index: 7, FileName: "x/.."},
	})
	if want := []attachmentJob{{3, "a.ttf"}, {4, "4"}, {5, "5"}, {7, "7"}}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// FFProbeVideoInfoTests.
func TestChapters(t *testing.T) {
	t.Parallel()
	const minute = 60 * dto.TicksPerSecond
	for _, bad := range []int64{-1, -1 << 63, 1<<63 - 1} {
		if _, err := DummyChapters(bad, 5*time.Minute); err == nil {
			t.Errorf("%d: Fehler erwartet", bad)
		}
	}
	for runtime, want := range map[int64]int{0: 0, 1: 1, 3 * minute: 1, 5 * minute: 1, 5*minute + 1: 1, 50 * minute: 10, 50*minute + 1: 10} {
		c, err := DummyChapters(runtime, 5*time.Minute)
		if err != nil || len(c) != want {
			t.Errorf("%d: %d Kapitel, %v", runtime, len(c), err)
		}
		if len(TrimChapters(c, runtime)) != len(c) {
			t.Errorf("%d: Kapitel hinter dem Ende", runtime)
		}
	}
	c := []store.Chapter{{Name: "Anfang"}, {Name: ""}, {Name: "00:10:00.000"}, {Name: " "}}
	NameChapters(c, "Kapitel {0}")
	if c[0].Name != "Anfang" || c[1].Name != "Kapitel 2" || c[2].Name != "Kapitel 3" || c[3].Name != "Kapitel 4" {
		t.Errorf("%+v", c)
	}
}

// FfProbeKeyframeExtractorTests.
func TestParseKeyframes(t *testing.T) {
	t.Parallel()
	for in, out := range map[string]string{"keyframes.txt": "keyframes_result.json", "keyframes_streamduration.txt": "keyframes_streamduration_result.json"} {
		f, err := os.Open("testdata/keyframes/" + in)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var want struct {
			TotalDuration int64
			KeyframeTicks []int64
		}
		b, err := os.ReadFile("testdata/keyframes/" + out)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &want); err != nil {
			t.Fatal(err)
		}
		got, err := parseKeyframes(f)
		if err != nil || got.DurationTicks != want.TotalDuration || !slices.Equal(got.Ticks, want.KeyframeTicks) {
			t.Errorf("%s: %v %d statt %d, %d statt %d Bilder", in, err, got.DurationTicks, want.TotalDuration, len(got.Ticks), len(want.KeyframeTicks))
		}
	}
}

func FuzzMatroska(f *testing.F) {
	f.Add("\x1A\x45\xDF\xA3\x80\x18\x53\x80\x67\xFF\x11\x4D\x9B\x74\x85\x4D\xBB\x82\x53\xAB")
	f.Add("\x18\x53\x80\x67\x01\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x15\x49\xA9\x66\x80")
	f.Fuzz(func(_ *testing.T, s string) { _, _ = readMatroska(strings.NewReader(s)) })
}

func TestTrickplayGuess(t *testing.T) {
	t.Parallel()
	const second = dto.TicksPerSecond
	for _, c := range []struct {
		tiles, perTile, configured int
		runtime                    int64
		interval, count            int
	}{
		{1, 100, 10000, 600 * second, 10000, 60},
		{8, 100, 10000, 7200 * second, 10000, 720},
		{15, 100, 10000, 7200 * second, 5000, 1440}, // andere Einstellung als hier
		{2, 100, 10000, 0, 10000, 200},
		{1, 4, 500, 0, 1000, 4},
	} {
		if i, n := guessTrickplay(c.tiles, c.perTile, c.configured, c.runtime); i != c.interval || n != c.count {
			t.Errorf("%+v: %d %d", c, i, n)
		}
	}
}

func TestTrickplayPlaylist(t *testing.T) {
	t.Parallel()
	got := TrickplayPlaylist(dto.TrickplayInfoDto{Width: 320, Height: 180, TileWidth: 2, TileHeight: 2, ThumbnailCount: 5, Interval: 1500}, dto.MustID(testID), "k")
	want := `#EXTM3U
#EXT-X-TARGETDURATION:2
#EXT-X-VERSION:7
#EXT-X-MEDIA-SEQUENCE:1
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-IMAGES-ONLY
#EXTINF:6,
#EXT-X-TILES:RESOLUTION=320x180,LAYOUT=2x2,DURATION=1.5
0.jpg?MediaSourceId=` + testID + `&ApiKey=k
#EXTINF:1.5,
#EXT-X-TILES:RESOLUTION=320x180,LAYOUT=2x2,DURATION=1.5
1.jpg?MediaSourceId=` + testID + `&ApiKey=k
#EXT-X-ENDLIST
`
	if got != want {
		t.Error(got)
	}
	if TrickplayPlaylist(dto.TrickplayInfoDto{TileWidth: 1, TileHeight: 1}, dto.EmptyID, "") != "" {
		t.Error("Liste ohne Bilder")
	}
}

func TestDVDFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	add := func(name string, size int64) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "VIDEO_TS"), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "VIDEO_TS", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(size), f.Close()); err != nil { // Loch statt Inhalt
			t.Fatal(err)
		}
	}
	list := func(title int) string {
		files, err := DVDFiles(dir, title)
		var names []string
		for _, f := range files {
			names = append(names, filepath.Base(f))
		}
		return strings.Join(names, " ") + errText(err)
	}
	add("VIDEO_TS.VOB", 1)
	add("VTS_01_0.VOB", 1)
	if got := list(0); !strings.Contains(got, "nicht gefunden") {
		t.Error(got)
	}
	add("VTS_01_1.VOB", 1)
	add("VTS_02_0.VOB", 1)
	add("VTS_02_2.VOB", 5)
	add("VTS_02_1.VOB", 5)
	if got := list(0); got != "VTS_01_1.VOB" {
		t.Error(got)
	}
	if got := list(2); got != "VTS_02_1.VOB VTS_02_2.VOB" {
		t.Error(got)
	}
	add("VTS_02_1.VOB", bigVob)
	if got := list(0); got != "VTS_02_1.VOB VTS_02_2.VOB" {
		t.Error(got)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestImageArguments(t *testing.T) {
	t.Parallel()
	at := 90*time.Second + 250*time.Millisecond
	req := ImageRequest{
		Source: &dto.MediaSourceInfo{Container: "mpegts", Path: "/a.ts", Video3DFormat: dto.P(dto.Video3DFormatFullSideBySide)},
		Stream: &dto.MediaStream{Type: dto.MediaStreamTypeVideo, IsInterlaced: true, ColorTransfer: "smpte2084"}, Offset: &at,
	}
	s := New(Config{ChapterImageResolution: dto.ImageResolutionP360}, NewCapabilities(Version{7, 1}, nil, nil, []string{"tonemapx"}, nil))
	args, hdr := s.imageArguments(req, "file:/a.ts", "out.jpg", true)
	line := strings.Join(args, " ")
	if !hdr || !strings.HasPrefix(line, "-nostdin -f mpegts -skip_frame nokey -ss 00:01:30.250 -i file:/a.ts -threads 0") ||
		!strings.Contains(line, "-vf bwdif=0:-1:0,crop=iw/2:ih:0:0,setdar=dar=a,") || !strings.Contains(line, "thumbnail=n=24,tonemapx=tonemap=bt2390:desat=0:peak=100:") ||
		!strings.Contains(line, " -s 640x360 -fps_mode auto ") {
		t.Error(line)
	}
	s = New(Config{ImageTradeoff: true}, NewCapabilities(Version{4, 4}, nil, nil, []string{"zscale"}, nil))
	args, _ = s.imageArguments(req, "file:/a.ts", "out.jpg", false)
	if line = strings.Join(args, " "); strings.Contains(line, "-skip_frame") || strings.Contains(line, "thumbnail") || !strings.Contains(line, "zscale=t=linear") || !strings.Contains(line, "-vsync -1") {
		t.Error(line)
	}
	for in, want := range map[string]string{"mkv,webm": "matroska,webm", "ts": "mpegts", "m4v": "", "mp4": "mp4", "a b": "", "": "", "-i": "-i"} {
		if got := inputFormat(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestRunLimits(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	start := time.Now()
	if _, err := run(t.Context(), s.log, command{tool: "sleep", args: []string{"30"}, timeout: 100 * time.Millisecond, maxOut: 10}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	if _, err := run(t.Context(), s.log, command{tool: "yes", timeout: 30 * time.Second, maxOut: 1000}); !errors.Is(err, ErrOutputLimit) {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	// Das Kind hält die Ausgabe offen: Es muss mit beendet werden.
	if _, err := run(ctx, s.log, command{tool: "sh", args: []string{"-c", "sleep 30 & wait"}, timeout: time.Minute, maxOut: 10}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Abbruch dauerte %s", d)
	}
	var exit *ExitError
	if _, err := run(t.Context(), s.log, command{tool: "sh", args: []string{"-c", "echo Grund >&2; exit 3"}, timeout: time.Minute, maxOut: 10}); !errors.As(err, &exit) || exit.Code != 3 || !strings.Contains(err.Error(), "Grund") {
		t.Error(err)
	}
}

// Windows-1253 und ein fremdes Format (MicroDVD, ohne eigenen Leser) neben dem Medium.
func TestExternalSubtitleContent(t *testing.T) {
	t.Parallel()
	needFFmpeg(t)
	s := newService(t, nil)
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	greek := strings.Repeat("1\n00:00:01,000 --> 00:00:02,000\n\xca\xe1\xeb\xe7\xec\xdd\xf1\xe1 \xea\xfc\xf3\xec\xe5, \xe1\xf5\xf4\xfc \xe5\xdf\xed\xe1\xe9 \xdd\xed\xe1\xf2 \xf5\xf0\xfc\xf4\xe9\xf4\xeb\xef\xf2\n\n", 8)
	source := &dto.MediaSourceInfo{Id: testID, Path: filepath.Join(dir, "film.mkv"), Protocol: dto.MediaProtocolFile, MediaStreams: []dto.MediaStream{
		{Index: 0, Type: dto.MediaStreamTypeSubtitle, IsExternal: true, Codec: "subrip", Path: write("film.el.srt", greek)},
		{Index: 1, Type: dto.MediaStreamTypeSubtitle, IsExternal: true, Codec: "microdvd", Path: write("film.sub", "{1}{1}25\n{25}{50}Hallo|Welt\n{75}{100}Ende\n")},
		{Index: 2, Type: dto.MediaStreamTypeSubtitle, IsExternal: true, Codec: "subrip", Path: write("film.srt", "1\n00:00:01,000 --> 00:00:02,000\nGrüße\n")},
		{Index: 3, Type: dto.MediaStreamTypeSubtitle, IsExternal: true, Codec: "pgssub", Path: write("film.sup", "PG")},
	}}
	for _, c := range []struct {
		index        int
		format, want string
	}{
		{0, "srt", "Καλημέρα κόσμε, αυτό είναι ένας υπότιτλος"},
		{0, "vtt", "Καλημέρα κόσμε, αυτό είναι ένας υπότιτλος"},
		{1, "vtt", "00:00:01.000 --> 00:00:02.000\nHallo\nWelt"},
		{1, "srt", "Ende"},
	} {
		got, err := s.Subtitles(t.Context(), source, c.index, c.format, subtitle.Window{})
		if got.Path != "" {
			got.Data, _ = os.ReadFile(got.Path)
		}
		if err != nil || !strings.Contains(strings.ReplaceAll(string(got.Data), "\r", ""), c.want) {
			t.Errorf("%d nach %s: %v\n%s", c.index, c.format, err, got.Data)
		}
	}
	if got, err := s.Subtitles(t.Context(), source, 2, "subrip", subtitle.Window{}); err != nil || got.Path != source.MediaStreams[2].Path {
		t.Errorf("utf-8 soll direkt ausgeliefert werden: %+v %v", got, err)
	}
	if got, err := s.Subtitles(t.Context(), source, 3, "pgssub", subtitle.Window{}); err != nil || got.Path != source.MediaStreams[3].Path {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := s.Subtitles(t.Context(), source, 3, "vtt", subtitle.Window{}); !errors.Is(err, ErrUnsupported) {
		t.Error(err)
	}
	if _, err := s.Subtitles(t.Context(), source, 9, "vtt", subtitle.Window{}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if name, err := s.SubtitleCharset(t.Context(), source, &source.MediaStreams[0]); err != nil || name != "windows-1253" && name != "iso-8859-7" {
		t.Error(name, err)
	}
}

// Stürzt gemeinsame Arbeit ab, bekommen alle Wartenden einen Fehler, und der nächste Aufruf beginnt neu.
func TestOncePanic(t *testing.T) {
	t.Parallel()
	s := newService(t, func(c *Config) { c.Log = slog.New(slog.DiscardHandler) })
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if v, err := s.once(t.Context(), "k", func(context.Context) (any, error) { time.Sleep(50 * time.Millisecond); panic("oh") }); err == nil {
				t.Error("kein Fehler", v)
			}
		})
	}
	wg.Wait()
	if v, err := s.once(t.Context(), "k", func(context.Context) (any, error) { return 1, nil }); v != 1 || err != nil {
		t.Error(v, err)
	}
}
