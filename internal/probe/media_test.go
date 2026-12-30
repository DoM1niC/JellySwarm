package probe

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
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

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " fehlt")
		}
	}
}

func ffmpeg(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg", append([]string{"-nostdin", "-y", "-v", "error"}, args...)...).CombinedOutput()
	if err != nil {
		return errors.New(err.Error() + ": " + string(out))
	}
	return nil
}

var clipDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "probe-test-*")
	if err != nil {
		panic(err)
	}
	clipDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// makeClip erzeugt 12 s Bild und Ton mit zwei Untertitelspuren, drei Kapiteln und zwei Anhängen, einer davon mit bösartigem Namen.
var makeClip = sync.OnceValues(func() (string, error) {
	put := func(name, text string) string {
		p := filepath.Join(clipDir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			panic(err)
		}
		return p
	}
	srt := put("a.srt", "1\n00:00:01,000 --> 00:00:02,500\nErste <i>Zeile</i>\n\n2\n00:00:08,000 --> 00:00:09,000\nZweite\n\n")
	ass := put("b.ass", "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n"+
		"Style: Default,Arial,20,&H00FFFFFF,&H000000FF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,2,2,2,10,10,10,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:03.00,0:00:04.00,Default,,0,0,0,,{\\b1}Fett{\\b0}\n")
	meta := put("meta.txt", ";FFMETADATA1\ntitle=Testfilm\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=4000\ntitle=Anfang\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=4000\nEND=8000\ntitle=00:00:04.000\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=8000\nEND=12000\ntitle=Ende\n")
	font := put("font.ttf", strings.Repeat("Schrift", 100))
	evil := put("evil.ttf", strings.Repeat("Boese", 100))
	out := filepath.Join(clipDir, "clip.mkv")
	return out, ffmpeg("-f", "lavfi", "-i", "testsrc=size=320x180:rate=25:duration=12", "-f", "lavfi", "-i", "sine=duration=12", "-i", srt, "-i", ass, "-i", meta,
		"-map", "0", "-map", "1", "-map", "2", "-map", "3", "-map_metadata", "4", "-map_chapters", "4", "-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-sc_threshold", "0",
		"-pix_fmt", "yuv420p", "-c:a", "flac", "-c:s:0", "srt", "-c:s:1", "ass", "-metadata:s:s:0", "language=ger", "-metadata:s:a:0", "language=eng",
		"-attach", font, "-metadata:s:t:0", "mimetype=application/x-truetype-font", "-metadata:s:t:0", "filename=font.ttf",
		"-attach", evil, "-metadata:s:t:1", "mimetype=application/x-truetype-font", "-metadata:s:t:1", "filename=../../../evil.ttf", out)
})

func clip(t *testing.T, s *Service) *dto.MediaSourceInfo {
	t.Helper()
	needFFmpeg(t)
	path, err := makeClip()
	if err != nil {
		t.Fatal(err)
	}
	src := &dto.MediaSourceInfo{Id: testID, Path: path, Protocol: dto.MediaProtocolFile}
	info, err := s.Probe(t.Context(), Request{Source: src, Chapters: true})
	if err != nil {
		t.Fatal(err)
	}
	src.Container, src.RunTimeTicks, src.MediaStreams, src.MediaAttachments = info.Container, info.RunTimeTicks, info.Streams, info.Attachments
	return src
}

func streamOf(src *dto.MediaSourceInfo, kind dto.MediaStreamType, n int) *dto.MediaStream {
	for i := range src.MediaStreams {
		if src.MediaStreams[i].Type == kind {
			if n == 0 {
				return &src.MediaStreams[i]
			}
			n--
		}
	}
	return nil
}

func TestProbeClip(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	src := clip(t, s)
	info, err := s.Probe(t.Context(), Request{Source: src, Chapters: true})
	if err != nil {
		t.Fatal(err)
	}
	v, a := streamOf(src, dto.MediaStreamTypeVideo, 0), streamOf(src, dto.MediaStreamTypeAudio, 0)
	sub, ass := streamOf(src, dto.MediaStreamTypeSubtitle, 0), streamOf(src, dto.MediaStreamTypeSubtitle, 1)
	if len(info.Streams) != 4 || v == nil || a == nil || sub == nil || ass == nil {
		t.Fatalf("%+v", info.Streams)
	}
	if v.Codec != "h264" || dto.V(v.Width) != 320 || dto.V(v.ReferenceFrameRate) != 25 || v.VideoRange != dto.VideoRangeSDR || a.Codec != "flac" || a.Language != "eng" ||
		sub.Codec != "subrip" || sub.Language != "ger" || !sub.IsTextSubtitleStream || !sub.SupportsExternalStream || ass.Codec != "ass" {
		t.Errorf("%+v", info.Streams)
	}
	if d := math.Abs(float64(dto.V(info.RunTimeTicks))/float64(dto.TicksPerSecond) - 12); d > 0.2 || info.Name != "Testfilm" || !strings.Contains(info.Container, "mkv") || dto.V(info.Size) == 0 {
		t.Errorf("Laufzeit %v, Titel %q, Container %q", dto.V(info.RunTimeTicks), info.Name, info.Container)
	}
	if len(info.Chapters) != 3 || info.Chapters[2].StartPositionTicks != 8*dto.TicksPerSecond || info.Chapters[2].Name != "Ende" {
		t.Errorf("%+v", info.Chapters)
	}
	if len(info.Attachments) != 2 || info.Attachments[0].FileName != "font.ttf" || info.Attachments[1].FileName != "../../../evil.ttf" {
		t.Errorf("%+v", info.Attachments)
	}
	if _, err := s.Probe(t.Context(), Request{Source: &dto.MediaSourceInfo{Path: filepath.Join(t.TempDir(), "fehlt.mkv")}}); err == nil {
		t.Error("fehlende Datei ohne Fehler")
	}
}

// countedTool zählt die Aufrufe eines Programms.
func countedTool(t *testing.T, tool string) (path string, calls func() int) {
	t.Helper()
	dir := t.TempDir()
	path, list := filepath.Join(dir, tool), filepath.Join(dir, "calls")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho x >> '"+list+"'\nexec "+tool+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, func() int {
		b, _ := os.ReadFile(list)
		return len(b) / 2
	}
}

func TestSubtitlesFromClip(t *testing.T) {
	t.Parallel()
	needFFmpeg(t)
	tool, calls := countedTool(t, "ffmpeg")
	s := newService(t, func(c *Config) { c.FFmpegPath = tool })
	src := clip(t, s)
	// Eigene Kopie, denn die Änderungszeit wird verstellt.
	b, err := os.ReadFile(src.Path)
	if err != nil {
		t.Fatal(err)
	}
	src.Path = filepath.Join(t.TempDir(), "film mit ' und %.mkv")
	if err := os.WriteFile(src.Path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	first, second := streamOf(src, dto.MediaStreamTypeSubtitle, 0).Index, streamOf(src, dto.MediaStreamTypeSubtitle, 1).Index

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			got, err := s.Subtitles(t.Context(), src, []int{first, second}[i%2], "vtt", subtitle.Window{})
			if err != nil || !strings.HasPrefix(string(got.Data), "WEBVTT") {
				t.Errorf("%v\n%s", err, got.Data)
			}
		})
	}
	wg.Wait()
	if n := calls(); n != 1 {
		t.Errorf("%d Aufrufe von ffmpeg statt einem", n)
	}
	got, err := s.Subtitles(t.Context(), src, first, "json", subtitle.Window{StartTicks: 7 * dto.TicksPerSecond})
	if err != nil || !strings.Contains(string(got.Data), `"StartPositionTicks":10000000`) || strings.Contains(string(got.Data), "Erste") {
		t.Errorf("%v %s", err, got.Data)
	}
	got, err = s.Subtitles(t.Context(), src, second, "ass", subtitle.Window{})
	if err != nil || got.Path == "" {
		t.Fatalf("%+v %v", got, err)
	}
	if b, _ := os.ReadFile(got.Path); !strings.Contains(string(b), ",Arial Unicode MS,") || !strings.Contains(string(b), `{\b1}Fett`) {
		t.Errorf("%s", b)
	}
	if n := calls(); n != 1 {
		t.Errorf("Ablage nicht benutzt: %d Aufrufe", n)
	}
	at := time.Now().Add(time.Hour)
	if err := os.Chtimes(src.Path, at, at); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Subtitles(t.Context(), src, first, "srt", subtitle.Window{}); err != nil || calls() != 2 {
		t.Errorf("geändertes Medium: %v, %d Aufrufe", err, calls())
	}
	folder, _ := s.SubtitleFolder(testID)
	if left, _ := filepath.Glob(filepath.Join(folder, ".tmp-*")); len(left) != 0 {
		t.Errorf("Reste: %v", left)
	}
	// Eine Spur, die es nicht gibt, darf die Ablage der anderen nicht zerstören.
	src.MediaStreams = append(src.MediaStreams, dto.MediaStream{Index: 99, Type: dto.MediaStreamTypeSubtitle, Codec: "subrip"})
	if _, err = s.Subtitles(t.Context(), src, 99, "srt", subtitle.Window{}); err == nil {
		t.Error("Fehler erwartet")
	}
	if _, err = s.Subtitles(t.Context(), src, first, "srt", subtitle.Window{}); err != nil {
		t.Error(err)
	}
}

func TestSubtitlesFromMKS(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	src := clip(t, s)
	mks := filepath.Join(t.TempDir(), "film.de.mks")
	if err := ffmpeg("-i", src.Path, "-map", "0:s", "-map", "0:t", "-c", "copy", "-f", "matroska", mks); err != nil {
		t.Fatal(err)
	}
	src.MediaStreams = append([]dto.MediaStream{
		{Index: 0, Type: dto.MediaStreamTypeSubtitle, Codec: "subrip", IsExternal: true, Path: mks, SupportsExternalStream: true},
		{Index: 1, Type: dto.MediaStreamTypeSubtitle, Codec: "ass", IsExternal: true, Path: mks, SupportsExternalStream: true},
	}, src.MediaStreams...)
	for i := range src.MediaStreams {
		src.MediaStreams[i].Index = i
	}
	got, err := s.Subtitles(t.Context(), src, 1, "srt", subtitle.Window{})
	// Wie im Original bleiben die Steuerangaben von ass in srt stehen.
	if err != nil || !strings.Contains(string(got.Data), `{\b1}Fett{\b0}`) {
		t.Errorf("%v %s", err, got.Data)
	}
	got, err = s.Subtitles(t.Context(), src, 4, "vtt", subtitle.Window{KeepTimestamps: true})
	if err != nil || !strings.Contains(string(got.Data), "00:00:08.000 --> 00:00:09.000") {
		t.Errorf("%v %s", err, got.Data)
	}
	if err := s.ExtractAttachments(t.Context(), src, mks); err != nil {
		t.Error(err)
	}
	folder, _ := s.AttachmentFolder(testID)
	if fileSize(filepath.Join(folder, "font.ttf")) != 700 {
		t.Error("Schrift aus der .mks-Datei fehlt")
	}
}

func TestAttachmentsFromClip(t *testing.T) {
	t.Parallel()
	needFFmpeg(t)
	tool, calls := countedTool(t, "ffmpeg")
	s := newService(t, func(c *Config) { c.FFmpegPath = tool })
	src := clip(t, s)
	if err := s.ExtractAttachments(t.Context(), src, ""); err != nil {
		t.Fatal(err)
	}
	folder, _ := s.AttachmentFolder(testID)
	entries, err := os.ReadDir(folder)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if err != nil || !slices.Equal(names, []string{"evil.ttf", "font.ttf"}) {
		t.Errorf("%v %v", names, err)
	}
	a, path, err := s.Attachment(t.Context(), src, src.MediaAttachments[1].Index)
	if err != nil || a.FileName != "../../../evil.ttf" || path != filepath.Join(folder, "evil.ttf") || calls() != 1 {
		t.Errorf("%+v %s %v, %d Aufrufe", a, path, err, calls())
	}
	if _, _, err := s.Attachment(t.Context(), src, 77); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestExtractImage(t *testing.T) {
	t.Parallel()
	s := newService(t, func(c *Config) { c.ChapterImageResolution = dto.ImageResolutionP144 })
	src := clip(t, s)
	at := 5 * time.Second
	img, err := s.ExtractImage(t.Context(), ImageRequest{Source: src, Stream: streamOf(src, dto.MediaStreamTypeVideo, 0), Offset: &at})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := jpeg.DecodeConfig(bytes.NewReader(img)); err != nil || c.Width != 256 || c.Height != 144 {
		t.Errorf("%+v %v", c, err)
	}
	if entries, _ := os.ReadDir(s.cfg.TempPath); len(entries) != 0 {
		t.Errorf("Reste: %v", entries)
	}
	png, err := s.ExtractImage(t.Context(), ImageRequest{Source: src, Extension: ".png", MapIndex: dto.P(0)})
	if err != nil || !strings.HasPrefix(string(png), "\x89PNG") {
		t.Error(err)
	}
	if _, err := s.ExtractImage(t.Context(), ImageRequest{Source: &dto.MediaSourceInfo{Path: "/fehlt.mkv"}}); err == nil {
		t.Error("Fehler erwartet")
	}
	if _, err := s.ExtractImage(t.Context(), ImageRequest{Source: src, Extension: "/../x"}); !errors.Is(err, ErrUnsupported) {
		t.Error(err)
	}
}

func TestChapterImages(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	src := clip(t, s)
	id := dto.MustID(testID)
	r := ChapterImages{ItemID: id, Modified: time.Unix(1_700_000_000, 0), RuntimeTicks: *src.RunTimeTicks, Source: src, Stream: streamOf(src, dto.MediaStreamTypeVideo, 0), Enabled: true}
	fresh := func() []store.Chapter {
		return []store.Chapter{{}, {StartPositionTicks: 6 * dto.TicksPerSecond}, {StartPositionTicks: 60 * dto.TicksPerSecond}}
	}
	chapters := fresh()
	if changed, err := s.RefreshChapterImages(t.Context(), r, chapters); changed || err != nil {
		t.Errorf("ohne Extract: %v %v", changed, err)
	}
	r.Extract = true
	dead := filepath.Join(s.ChapterImageFolder(id), "1_2.jpg")
	if err := writeFile(dead, []byte("alt")); err != nil {
		t.Fatal(err)
	}
	changed, err := s.RefreshChapterImages(t.Context(), r, chapters)
	if !changed || err != nil || fileSize(chapters[0].ImagePath) == 0 || fileSize(chapters[1].ImagePath) == 0 || chapters[2].ImagePath != "" {
		t.Errorf("%v %v %+v", changed, err, chapters)
	}
	if fileSize(dead) != 0 {
		t.Error("verwaistes Bild noch da")
	}
	r.Extract = false
	again := fresh()
	if changed, err := s.RefreshChapterImages(t.Context(), r, again); !changed || err != nil || again[1].ImagePath != chapters[1].ImagePath {
		t.Errorf("vorhandene Bilder nicht zugeordnet: %v %v %+v", changed, err, again)
	}
	r.Enabled = false
	if changed, err := s.RefreshChapterImages(t.Context(), r, again); !changed || err != nil || again[1].ImagePath != "" || fileSize(chapters[1].ImagePath) != 0 {
		t.Errorf("abgeschaltet: %v %v %+v", changed, err, again)
	}
}

func TestTrickplay(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	src := clip(t, s)
	if !CanCreateTrickplay(src, 10000) || CanCreateTrickplay(src, 20000) {
		t.Error("CanCreateTrickplay")
	}
	folder := s.TrickplayFolder(dto.MustID(testID))
	for _, keyframes := range []bool{false, true} {
		o := dto.TrickplayOptions{Interval: 2000, TileWidth: 2, TileHeight: 2, Qscale: 4, JpegQuality: 90, EnableKeyFrameOnlyExtraction: keyframes, ProcessPriority: dto.ProcessPriorityClassBelowNormal}
		info, err := s.CreateTrickplay(t.Context(), TrickplayRequest{Source: src, Stream: streamOf(src, dto.MediaStreamTypeVideo, 0), Options: o, Width: 161, Folder: folder})
		if err != nil {
			t.Fatal(err)
		}
		// 12 s alle 2 s: 5 bis 7 Bilder, je nach Rundung von ffmpeg am Ende.
		if info.Width != 160 || info.Height != 90 || info.ThumbnailCount < 5 || info.ThumbnailCount > 7 || info.Bandwidth == 0 {
			t.Errorf("%+v", info)
		}
		size, err := jpegSize(TrickplayTilePath(folder, info, 1))
		if err != nil || size.X != 320 || size.Y != 180 {
			t.Errorf("%v %v", size, err)
		}
		found, err := FindTrickplay(folder, 2000, *src.RunTimeTicks)
		if err != nil || len(found) != 1 || found[0].Interval != 2000 || found[0].Height != 90 || found[0].Bandwidth != info.Bandwidth {
			t.Errorf("%+v %v", found, err)
		}
	}
	if entries, _ := os.ReadDir(s.cfg.TempPath); len(entries) != 0 {
		t.Errorf("Reste: %v", entries)
	}
	if _, err := s.CreateTrickplay(t.Context(), TrickplayRequest{Source: src, Stream: &dto.MediaStream{Index: 50}, Width: 320, Folder: folder, Options: dto.TrickplayOptions{TileWidth: 1, TileHeight: 1}}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

// Ein hängendes ffmpeg wird nach einer Runde ohne neues Bild beendet.
func TestTrickplayStuck(t *testing.T) {
	t.Parallel()
	tool := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := newService(t, func(c *Config) { c.FFmpegPath, c.ImageTimeout = tool, 100*time.Millisecond })
	src := &dto.MediaSourceInfo{Path: "/a.mkv", MediaStreams: []dto.MediaStream{{Type: dto.MediaStreamTypeVideo}}}
	start := time.Now()
	_, err := s.CreateTrickplay(t.Context(), TrickplayRequest{Source: src, Stream: &src.MediaStreams[0], Width: 320, Folder: t.TempDir(), Options: dto.TrickplayOptions{TileWidth: 1, TileHeight: 1}})
	if !errors.Is(err, errStuck) || time.Since(start) > 10*time.Second {
		t.Errorf("%v nach %s", err, time.Since(start))
	}
}

func TestKeyframes(t *testing.T) {
	t.Parallel()
	s := newService(t, nil)
	src := clip(t, s)
	mkv, err := MatroskaKeyframes(src.Path)
	if err != nil {
		t.Fatal(err)
	}
	slow, err := s.FFprobeKeyframes(t.Context(), src.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(mkv.Ticks) != 6 || !slices.Equal(mkv.Ticks, slow.Ticks) || mkv.Ticks[1] != 2*dto.TicksPerSecond {
		t.Errorf("Index %v, ffprobe %v", mkv.Ticks, slow.Ticks)
	}
	if d := mkv.DurationTicks - slow.DurationTicks; d > dto.TicksPerSecond/10 || d < -dto.TicksPerSecond/10 {
		t.Errorf("Laufzeit %d und %d", mkv.DurationTicks, slow.DurationTicks)
	}
	// Ohne Index bleibt ffprobe.
	live := filepath.Join(t.TempDir(), "live.mkv")
	if err := ffmpeg("-i", src.Path, "-map", "0:v", "-c", "copy", "-f", "matroska", "-live", "1", live); err != nil {
		t.Fatal(err)
	}
	if _, err := MatroskaKeyframes(live); err == nil {
		t.Error("Index in Live-Datei gefunden")
	}
	if k, err := s.Keyframes(t.Context(), live); err != nil || len(k.Ticks) != 6 {
		t.Errorf("%v %v", k, err)
	}
}

func TestDVDProbe(t *testing.T) {
	t.Parallel()
	needFFmpeg(t)
	s := newService(t, nil)
	dir := t.TempDir()
	for _, n := range []string{"VTS_01_1.VOB", "VTS_01_2.VOB"} {
		if err := ffmpeg("-f", "lavfi", "-i", "testsrc=size=352x288:rate=25:duration=2", "-c:v", "mpeg2video", "-f", "vob", filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	src := &dto.MediaSourceInfo{Path: dir, VideoType: dto.P(dto.VideoTypeDvd), Protocol: dto.MediaProtocolFile}
	info, err := s.Probe(t.Context(), Request{Source: src})
	if err != nil || len(info.Streams) != 1 || math.Abs(float64(dto.V(info.RunTimeTicks))/float64(dto.TicksPerSecond)-4) > 0.5 {
		t.Fatalf("%v %+v", err, info)
	}
	var b strings.Builder
	if err := s.WriteConcat(t.Context(), src, &b); err != nil || strings.Count(b.String(), "file '") != 2 || strings.Count(b.String(), "\nduration ") != 2 {
		t.Errorf("%v %s", err, b.String())
	}
	if _, err := s.ExtractImage(t.Context(), ImageRequest{Source: src}); err != nil {
		t.Error(err)
	}
}
