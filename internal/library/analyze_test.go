package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// analyzeService arbeitet mit einer Kopie der Datenbank eines echten Jellyfin 12.4.
func analyzeService(t *testing.T) *Service {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d, "referenz.db")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	log := slog.New(slog.DiscardHandler)
	pr := probe.New(probe.Config{
		FFmpegPath: "ffmpeg", FFprobePath: "ffprobe", DataPath: filepath.Join(d, "data"), TrickplayPath: filepath.Join(d, "data", "trickplay"),
		InternalMetadataPath: c.Metadata(), TempPath: filepath.Join(d, "temp"), Log: log,
	}, nil)
	t.Cleanup(pr.Close)
	s := New(Deps{Config: c, Store: store.New(x, store.Paths{Data: p.Program, Metadata: p.Metadata()}), Bus: &event.Bus{}, Probe: pr, Log: log})
	t.Cleanup(s.Close)
	return s
}

func makeMedia(t *testing.T, path string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg fehlt")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	args = append(append([]string{"-nostdin", "-y", "-v", "error"}, args...), "file:"+path)
	if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func writeText(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// addItem legt einen Eintrag zu einer Datei an, wie es der Scanner tut.
func addItem(t *testing.T, s *Service, kind store.Kind, path string) *store.Item {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	i := &store.Item{ID: dto.NewID(), Kind: kind, Path: path, Name: "x", DateModified: dto.At(st.ModTime()), DateCreated: dto.Now()}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	return i
}

const testSRT = "1\n00:00:01,000 --> 00:00:02,000\nHallo\n"

// Übernommen aus ProbeProviderTests.
func TestMediaChanged(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	video := func(f func(*store.Item)) *store.Item {
		i := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindEpisode, Path: "/media/show/S01E01.mkv"}
		f(i)
		return i
	}
	for name, c := range map[string]struct {
		item *store.Item
		want bool
	}{
		"Video nie ausgelesen": {video(func(*store.Item) {}), true},
		"Musik nie ausgelesen": {&store.Item{Kind: dto.BaseItemKindAudio, Path: "/media/music/track.flac"}, true},
		"Laufzeit":             {video(func(i *store.Item) { i.RunTimeTicks = dto.P(int64(12345)) }), false},
		"Bitrate":              {video(func(i *store.Item) { i.TotalBitrate = dto.P(2480000) }), false},
		"beides":               {video(func(i *store.Item) { i.RunTimeTicks, i.TotalBitrate = dto.P(int64(12345)), dto.P(2480000) }), false},
		"virtuell":             {video(func(i *store.Item) { i.IsVirtualItem = true }), false},
		"Platzhalter":          {video(func(i *store.Item) { i.Path, i.Data.IsPlaceHolder = "/media/show/S01E01.disc", true }), false},
		"Verweis":              {video(func(i *store.Item) { i.Path, i.Data.IsShortcut = "/media/show/S01E01.strm", true }), false},
		"Ordner":               {&store.Item{Kind: dto.BaseItemKindSeason, Path: "/media/show"}, false},
	} {
		if got := s.MediaChanged(c.item); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Übernommen aus FFProbeVideoInfoTests, dazu Sperren und die Übernahme des Titels.
func TestEmbeddedInfo(t *testing.T) {
	t.Parallel()
	info := &probe.Info{ProductionYear: dto.P(2016), PremiereDate: dto.P(dto.At(time.Date(2016, 5, 4, 0, 0, 0, 0, time.UTC))), Name: "Titel", Overview: "neu", Genres: []string{"A", " a ", ""}}
	old := dto.At(time.Date(1982, 6, 25, 0, 0, 0, 0, time.UTC))
	opt := config.DefaultLibraryOptions()
	for _, replace := range []bool{false, true} {
		i := &store.Item{Kind: dto.BaseItemKindVideo, Name: "Datei", Overview: "alt"}
		embeddedInfo(i, info, replace, opt)
		if dto.V(i.ProductionYear) != 2016 || !i.PremiereDate.Equal(info.PremiereDate.Time) || i.Name != "Datei" || !slices.Equal(i.Genres, []string{"A"}) || (i.Overview == "neu") != replace {
			t.Errorf("%v: %+v", replace, i)
		}
		i = &store.Item{Kind: dto.BaseItemKindVideo, ExtraType: dto.P(dto.ExtraTypeTrailer), ProductionYear: dto.P(1982), PremiereDate: old}
		embeddedInfo(i, info, replace, opt)
		if *i.ProductionYear != 1982 || !i.PremiereDate.Equal(old.Time) {
			t.Errorf("Extra %v: %v %v", replace, *i.ProductionYear, i.PremiereDate)
		}
	}
	i := &store.Item{Kind: dto.BaseItemKindVideo, ExtraType: dto.P(dto.ExtraTypeTrailer)}
	embeddedInfo(i, info, false, opt)
	if i.ProductionYear != nil || !i.PremiereDate.IsZero() {
		t.Errorf("Extra ohne Datum: %v %v", i.ProductionYear, i.PremiereDate)
	}
	titles := *opt
	titles.EnableEmbeddedTitles = true
	i = &store.Item{Kind: dto.BaseItemKindMovie, Name: "Datei", LockedFields: []dto.MetadataField{dto.MetadataFieldOverview, dto.MetadataFieldGenres}}
	embeddedInfo(i, info, true, &titles)
	if i.Name != "Titel" || i.Overview != "" || i.Genres != nil {
		t.Errorf("gesperrte Felder: %+v", i)
	}
	i = &store.Item{Kind: dto.BaseItemKindMovie, Name: "Datei", IsLocked: true}
	if embeddedInfo(i, info, true, &titles); i.Name != "Datei" || i.Overview != "" {
		t.Errorf("gesperrter Eintrag: %+v", i)
	}
}

func TestShortcutTarget(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"\ufeff# Kommentar\r\n\r\n https://example.org/a.mp4 \r\nhttp://x": "https://example.org/a.mp4", "/etc/passwd": "", "file:///etc/passwd": "",
		"concat:a|b": "", "": "", "RTSP://cam/1": "RTSP://cam/1", "http": "",
	} {
		if got := shortcutTarget(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAnalyzeVideo(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	dir := t.TempDir()
	meta := writeText(t, filepath.Join(dir, "meta.txt"), ";FFMETADATA1\ntitle=Der Titel\ndate=2016-05-04\n[CHAPTER]\nTIMEBASE=1/1\nSTART=0\nEND=2\ntitle=Anfang\n[CHAPTER]\nTIMEBASE=1/1\nSTART=2\nEND=4\n")
	srt := writeText(t, filepath.Join(dir, "innen.srt"), testSRT)
	film := filepath.Join(dir, "Film.mkv")
	makeMedia(t, film, "-f", "lavfi", "-i", "testsrc2=s=320x180:d=4:r=10", "-f", "lavfi", "-i", "sine=d=4", "-i", srt, "-i", meta, "-map", "0", "-map", "1", "-map", "2",
		"-map_metadata", "3", "-map_chapters", "3", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-c:s", "srt")
	makeMedia(t, filepath.Join(dir, "Film.en.mka"), "-f", "lavfi", "-i", "sine=d=1", "-c:a", "aac")
	german := writeText(t, filepath.Join(dir, "Film.de.forced.srt"), testSRT)
	writeText(t, filepath.Join(dir, "Anderer Film.de.srt"), testSRT)
	i := addItem(t, s, dto.BaseItemKindMovie, film)
	if !s.MediaChanged(i) {
		t.Error("neue Datei gilt als ausgelesen")
	}
	opt := config.DefaultLibraryOptions()
	run := func(o RefreshOptions) []dto.MediaStream {
		t.Helper()
		o.options = opt
		if err := s.Analyze(t.Context(), i, o); err != nil {
			t.Fatal(err)
		}
		l, err := s.Store.Streams(t.Context(), i.ID)
		if err != nil {
			t.Fatal(err)
		}
		return l[i.ID]
	}
	describe := func(l []dto.MediaStream) string {
		var out []string
		for _, st := range l {
			out = append(out, fmt.Sprintf("%d %s %s %v", st.Index, st.Type, st.Language, st.IsExternal))
		}
		return strings.Join(out, ", ")
	}
	l := run(RefreshOptions{})
	if got := describe(l); got != "0 Subtitle deu true, 1 Audio eng true, 2 Video  false, 3 Audio  false, 4 Subtitle  false" {
		t.Errorf("Spuren: %s", got)
	}
	if !l[0].IsForced || l[0].Path != german {
		t.Errorf("externer Untertitel: %+v", l[0])
	}
	st, _ := os.Stat(film)
	if i.Width != 320 || i.Height != 180 || dto.V(i.Data.DefaultVideoStreamIndex) != 2 || !i.Data.HasSubtitles || dto.V(i.Size) != st.Size() || i.Data.Container != "mkv" && i.Data.Container != "mkv,webm" ||
		dto.V(i.RunTimeTicks)/dto.TicksPerSecond != 4 || dto.V(i.TotalBitrate) == 0 || i.Name != "x" || dto.V(i.ProductionYear) != 2016 || !slices.Equal(i.Data.SubtitleFiles, []string{german}) {
		t.Errorf("Eintrag: %+v", i)
	}
	chapters, err := s.Store.Chapters(t.Context(), i.ID)
	if c := chapters[i.ID]; err != nil || len(c) != 2 || c[0].Name != "Anfang" || c[1].Name != "Chapter 2" || c[1].StartPositionTicks != 2*dto.TicksPerSecond {
		t.Errorf("Kapitel: %+v (%v)", c, err)
	}
	if s.MediaChanged(i) {
		t.Error("gerade ausgelesen und schon geändert")
	}
	src, err := s.MediaSource(t.Context(), i)
	if err != nil || len(src.MediaStreams) != 5 || src.MediaStreams[2].DisplayTitle == "" || src.Path != film {
		t.Errorf("Quelle: %+v (%v)", src, err)
	}

	writeText(t, filepath.Join(dir, "Film.fr.srt"), testSRT)
	if !s.MediaChanged(i) {
		t.Error("neuer Untertitel nicht bemerkt")
	}
	if err := errors.Join(os.Remove(filepath.Join(dir, "Film.fr.srt")), os.Chtimes(film, time.Time{}, time.Now().Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if !s.MediaChanged(i) {
		t.Error("geänderte Datei nicht bemerkt")
	}

	opt = config.DefaultLibraryOptions()
	opt.AllowEmbeddedSubtitles, opt.EnableEmbeddedTitles = dto.EmbeddedSubtitleOptionsAllowNone, true
	opt.EnableChapterImageExtraction, opt.ExtractChapterImagesDuringLibraryScan = true, true
	l = run(RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, ReplaceAllMetadata: true})
	if len(l) != 4 || i.Name != "Der Titel" {
		t.Errorf("ohne eingebettete Untertitel: %s, %q", describe(l), i.Name)
	}
	chapters, _ = s.Store.Chapters(t.Context(), i.ID)
	for _, c := range chapters[i.ID] {
		if _, err := os.Stat(c.ImagePath); err != nil || !strings.HasPrefix(c.ImagePath, s.Config.Metadata()) {
			t.Errorf("Kapitelbild %q: %v", c.ImagePath, err)
		}
	}

	// Ohne eigene Kapitel erfindet der Server welche, wenn es eingestellt ist.
	server := config.Clone(s.Config.Server())
	server.DummyChapterDuration = 1
	if err := s.Config.Save("system", server); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "Ohne.mp4")
	makeMedia(t, plain, "-i", film, "-map", "0:v", "-map_chapters", "-1", "-c", "copy")
	j := addItem(t, s, dto.BaseItemKindMovie, plain)
	if err := s.Analyze(t.Context(), j, RefreshOptions{options: config.DefaultLibraryOptions()}); err != nil {
		t.Fatal(err)
	}
	if chapters, _ = s.Store.Chapters(t.Context(), j.ID); len(chapters[j.ID]) != 4 || chapters[j.ID][3].Name != "Chapter 4" {
		t.Errorf("erfundene Kapitel: %+v", chapters[j.ID])
	}
	if j.Data.SubtitleFiles == nil || j.Data.AudioFiles == nil {
		t.Error("leere Listen müssen wie beim Original als [] gespeichert werden")
	}
}

func TestAnalyzeSkips(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	dir := t.TempDir()
	strm := addItem(t, s, dto.BaseItemKindMovie, writeText(t, filepath.Join(dir, "a.strm"), "http://127.0.0.1:1/film.mp4\n"))
	if err := s.Analyze(t.Context(), strm, RefreshOptions{}); err != nil || strm.RunTimeTicks != nil || strm.Data.ShortcutPath != "http://127.0.0.1:1/film.mp4" {
		t.Errorf("Verweis: %+v (%v)", strm, err)
	}
	if err := s.Analyze(t.Context(), strm, RefreshOptions{EnableRemoteContent: dto.P(true)}); err == nil {
		t.Error("Verweis ins Leere ohne Fehler")
	}
	for _, i := range []*store.Item{
		{Kind: dto.BaseItemKindMovie, Path: filepath.Join(dir, "fehlt.mkv"), IsVirtualItem: true}, {Kind: dto.BaseItemKindSeason, Path: dir},
		{Kind: dto.BaseItemKindEpisode, Path: "http://127.0.0.1:1/x.mp4"}, {Kind: dto.BaseItemKindEpisode},
	} {
		if err := s.Analyze(t.Context(), i, RefreshOptions{}); err != nil {
			t.Errorf("%s %q: %v", i.Kind, i.Path, err)
		}
	}
	broken := addItem(t, s, dto.BaseItemKindMovie, writeText(t, filepath.Join(dir, "kaputt.mkv"), "kein Film"))
	if err := s.Analyze(t.Context(), broken, RefreshOptions{}); err == nil {
		t.Error("kaputte Datei ohne Fehler")
	}
	if !s.MediaChanged(broken) {
		t.Error("kaputte Datei wird nicht noch einmal versucht")
	}
}

func TestAnalyzeAudio(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	dir := t.TempDir()
	track := filepath.Join(dir, "01 - Lied.flac")
	makeMedia(t, track, "-f", "lavfi", "-i", "sine=d=2", "-metadata", "title=Lied", "-metadata", "artist=A/B; C", "-metadata", "album_artist=A", "-metadata", "album=Album", "-metadata", "genre=Pop;Rock",
		"-metadata", "track=3/9", "-metadata", "disc=2", "-metadata", "date=2001", "-metadata", "composer=K", "-metadata", "MUSICBRAINZ_ALBUMID=mb-1", "-metadata", "REPLAYGAIN_TRACK_GAIN=-6.50 dB",
		"-metadata", "REPLAYGAIN_ALBUM_GAIN=-5.00 dB", "-metadata", "LYRICS=[00:01.00]Hallo")
	album := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindMusicAlbum, Path: dir, Name: "Album", IsFolder: true, DateCreated: dto.Now()}
	if err := s.Store.Save(t.Context(), album); err != nil {
		t.Fatal(err)
	}
	i := addItem(t, s, dto.BaseItemKindAudio, track)
	i.ParentID = album.ID
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	opt := config.DefaultLibraryOptions()
	opt.UseCustomTagDelimiters, opt.CustomTagDelimiters, opt.DelimiterWhitelist = true, []string{"/", ";"}, []string{"A/B"}
	if err := s.Analyze(t.Context(), i, RefreshOptions{options: opt}); err != nil {
		t.Fatal(err)
	}
	if i.Name != "Lied" || i.Album != "Album" || !slices.Equal(i.Artists, []string{"A/B", "C"}) || !slices.Equal(i.AlbumArtists, []string{"A"}) || !slices.Equal(i.Genres, []string{"Pop", "Rock"}) ||
		dto.V(i.IndexNumber) != 3 || dto.V(i.ParentIndexNumber) != 2 || dto.V(i.ProductionYear) != 2001 || i.Provider("MusicBrainzAlbum") != "mb-1" || dto.V(i.NormalizationGain) != -6.5 ||
		i.Data.Container != "flac" || dto.V(i.RunTimeTicks) != 2*dto.TicksPerSecond || i.PremiereDate.Format("2006-01-02") != "2001-01-01" {
		t.Errorf("Eintrag: %+v", i)
	}
	if a, err := s.Store.Item(t.Context(), album.ID); err != nil || dto.V(a.NormalizationGain) != -5 {
		t.Errorf("Album: %v (%v)", a.NormalizationGain, err)
	}
	people, err := s.Store.People(t.Context(), i.ID)
	var names []string
	for _, p := range people[i.ID] {
		names = append(names, string(p.Type)+" "+p.Name)
	}
	if slices.Sort(names); err != nil || strings.Join(names, ", ") != "AlbumArtist A, Artist A/B, Artist C, Composer K" {
		t.Errorf("Personen: %v (%v)", names, err)
	}
	if !i.Data.HasLyrics || len(i.Data.LyricFiles) != 1 || !strings.HasPrefix(i.Data.LyricFiles[0], s.Config.Metadata()) {
		t.Errorf("Liedtext: %v", i.Data.LyricFiles)
	}
	if l, err := s.Lyrics(t.Context(), i); err != nil || l == nil || l.Lyrics[0].Text != "Hallo" || dto.V(l.Lyrics[0].Start) != dto.TicksPerSecond {
		t.Errorf("Liedtext: %+v (%v)", l, err)
	}
	if s.MediaChanged(i) {
		t.Error("gerade ausgelesen und schon geändert")
	}

	// Eine Datei neben dem Titel geht vor und bleibt, wie sie ist.
	text := writeText(t, filepath.Join(dir, "01 - Lied.txt"), "eigener Text")
	if !s.MediaChanged(i) {
		t.Error("neuer Liedtext nicht bemerkt")
	}
	i.Artists, i.LockedFields = []string{"Meiner"}, []dto.MetadataField{dto.MetadataFieldName}
	i.Name = "Gesperrt"
	if err := s.Analyze(t.Context(), i, RefreshOptions{options: opt}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(text); string(b) != "eigener Text" || i.Name != "Gesperrt" || !slices.Equal(i.Artists, []string{"Meiner"}) {
		t.Errorf("Angaben des Nutzers überschrieben: %q %q %v", b, i.Name, i.Artists)
	}
	if err := s.DeleteLyrics(t.Context(), i); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		t.Error(err)
	}
	if _, err := os.Stat(text); err == nil {
		t.Error("Liedtext nicht gelöscht")
	}
	if _, err := os.Stat(track); err != nil {
		t.Error("Titel gelöscht")
	}
}

func TestSplitTag(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in                    string
		delimiters, whitelist []string
		want                  string
	}{
		{"AC/DC; X", []string{"/", ";"}, []string{"ac/dc"}, "ac/dc|X"},
		{"A / B/a", []string{"/"}, nil, "A|B"},
		{"A feat. B", []string{" feat. "}, nil, "A feat. B"}, // nur einzelne Zeichen zählen
		{"A", nil, nil, "A"},
	} {
		if got := strings.Join(splitTag(c.in, c.delimiters, c.whitelist), "|"); got != c.want {
			t.Errorf("%q: %q, erwartet %q", c.in, got, c.want)
		}
	}
	for in, want := range map[string]float64{"-6.5 dB": -6.5, "3dB": 3, " +1.25 ": 1.25} {
		if g, ok := parseGain(in); !ok || g != want {
			t.Errorf("%q: %v", in, g)
		}
	}
	for _, in := range []string{"", "laut", "NaN dB", "Inf"} {
		if g, ok := parseGain(in); ok {
			t.Errorf("%q: %v", in, g)
		}
	}
}

func TestUploadSubtitle(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	dir := t.TempDir()
	i := addItem(t, s, dto.BaseItemKindMovie, writeText(t, filepath.Join(dir, "Film.mkv"), "x"))
	up := SubtitleUpload{Language: "DE", Format: "SRT", IsForced: true, IsHearingImpaired: true, Data: []byte(testSRT)}
	a, err := s.UploadSubtitle(t.Context(), i, up)
	if err != nil {
		t.Fatal(err)
	}
	up.Data = []byte("zweite")
	b, err := s.UploadSubtitle(t.Context(), i, up)
	if err != nil || filepath.Base(a) != "Film.de.forced.sdh.srt" || filepath.Base(b) != "Film.de.forced.sdh.0.srt" || filepath.Dir(a) != filepath.Dir(b) {
		t.Errorf("%s, %s (%v)", a, b, err)
	}
	if c, _ := os.ReadFile(a); string(c) != testSRT {
		t.Errorf("erste Datei verändert: %q", c)
	}
	for name, u := range map[string]SubtitleUpload{
		"Sprache mit Pfad": {Language: "../../x", Format: "srt", Data: up.Data}, "Format": {Language: "de", Format: "exe", Data: up.Data}, "ohne Sprache": {Format: "srt", Data: up.Data},
		"Format mit Pfad": {Language: "de", Format: "x/../srt", Data: up.Data}, "leer": {Language: "de", Format: "srt"},
	} {
		if p, err := s.UploadSubtitle(t.Context(), i, u); !errors.Is(err, probe.ErrUnsupported) {
			t.Errorf("%s: %q %v", name, p, err)
		}
	}

	// Gelöscht werden nur Dateien, die zum Eintrag gehören.
	other := writeText(t, filepath.Join(t.TempDir(), "fremd.srt"), testSRT)
	external := func(n int, path string) dto.MediaStream {
		return dto.MediaStream{Index: n, Type: dto.MediaStreamTypeSubtitle, IsExternal: true, Path: path, Codec: "srt"}
	}
	if err := s.Store.SaveStreams(t.Context(), i.ID, []dto.MediaStream{external(0, a), external(1, other), external(2, i.Path), {Index: 3, Type: dto.MediaStreamTypeSubtitle}}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 3, 4} {
		if err := s.DeleteSubtitle(t.Context(), i, n); !errors.Is(err, probe.ErrNotFound) {
			t.Errorf("Spur %d: %v", n, err)
		}
	}
	if err := s.DeleteSubtitle(t.Context(), i, 0); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		t.Log(err) // die Datei ist kein echter Film, die Auswertung danach darf scheitern
	}
	for path, want := range map[string]bool{a: false, b: true, other: true, i.Path: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s vorhanden: %v", path, err == nil)
		}
	}
}

func TestTrickplayFiles(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	x := &s.media
	dir := t.TempDir()
	film := filepath.Join(dir, "Film.mkv")
	makeMedia(t, film, "-f", "lavfi", "-i", "testsrc2=s=640x360:d=12:r=5", "-c:v", "libx264", "-preset", "ultrafast", "-g", "5")
	i := addItem(t, s, dto.BaseItemKindMovie, film)
	opt := config.DefaultLibraryOptions()
	if err := s.Analyze(t.Context(), i, RefreshOptions{options: opt}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	server := config.Clone(s.Config.Server())
	server.TrickplayOptions.Interval, server.TrickplayOptions.WidthResolutions = 1000, dto.List[int]{320}
	server.TrickplayOptions.TileWidth, server.TrickplayOptions.TileHeight = 3, 3
	if err := s.Config.Save("system", server); err != nil {
		t.Fatal(err)
	}
	rows := func() map[int]dto.TrickplayInfoDto {
		t.Helper()
		l, err := s.Store.Trickplay(t.Context(), i.ID)
		if err != nil {
			t.Fatal(err)
		}
		return l[i.ID]
	}
	refresh := func(replace bool) {
		t.Helper()
		if err := x.refreshTrickplay(t.Context(), i, replace, opt); err != nil {
			t.Fatal(err)
		}
	}
	if refresh(false); len(rows()) != 0 {
		t.Error("Vorschau trotz abgeschalteter Option")
	}
	opt.EnableTrickplayImageExtraction = true
	refresh(false)
	info := rows()[320]
	if info.Width != 320 || info.Height != 180 || info.TileWidth != 3 || info.TileHeight != 3 || info.Interval != 1000 || info.ThumbnailCount < 11 || info.ThumbnailCount > 13 || info.Bandwidth <= 0 {
		t.Fatalf("Angaben: %+v", info)
	}
	tile, err := s.TrickplayTile(t.Context(), i, 320, 0)
	id := i.ID.String()
	if want := filepath.Join(s.Probe.TrickplayFolder(i.ID), "320 - 3x3", "0.jpg"); err != nil || tile != want || !strings.Contains(tile, id[:2]+"/"+id) && !strings.Contains(tile, i.ID.Dashed()) {
		t.Errorf("Kachel %q, erwartet %q (%v)", tile, want, err)
	}
	for _, c := range [][2]int{{320, -1}, {320, 99}, {640, 0}} {
		if _, err := s.TrickplayTile(t.Context(), i, c[0], c[1]); !errors.Is(err, probe.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	before, _ := os.Stat(tile)
	old := filepath.Join(filepath.Dir(filepath.Dir(tile)), "160 - 10x10")
	mine := filepath.Join(filepath.Dir(filepath.Dir(tile)), "meine Bilder")
	if err := errors.Join(os.Mkdir(old, 0o755), os.Mkdir(mine, 0o755)); err != nil {
		t.Fatal(err)
	}
	refresh(false)
	if after, _ := os.Stat(tile); !after.ModTime().Equal(before.ModTime()) {
		t.Error("vorhandene Vorschau neu erstellt")
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("alte Kacheln nicht aufgeräumt")
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("fremder Ordner gelöscht")
	}

	// Umzug neben das Medium und zurück.
	_ = os.Remove(mine)
	for _, beside := range []bool{true, false} {
		opt.SaveTrickplayWithMedia = beside
		if err := x.moveTrickplay(t.Context(), i, opt); err != nil {
			t.Fatal(err)
		}
		moved, err := s.TrickplayTile(t.Context(), i, 320, 1)
		if want := filepath.Join(x.trickplayFolder(i, beside), "320 - 3x3", "1.jpg"); err != nil || moved != want {
			t.Errorf("nach dem Umzug: %q, erwartet %q (%v)", moved, want, err)
		}
		if _, err := os.Stat(x.trickplayFolder(i, !beside)); err == nil {
			t.Error("alter Ordner ist noch da")
		}
	}

	// Von Hand abgelegte Kacheln werden übernommen und bleiben, auch wenn das Erstellen abgeschaltet ist.
	opt.SaveTrickplayWithMedia, opt.EnableTrickplayImageExtraction = true, false
	hand := filepath.Join(probe.TrickplayFolderBeside(film), "320 - 3x3")
	if err := moveFolder(t.Context(), filepath.Dir(tile), hand); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.DeleteTrickplay(t.Context(), i.ID); err != nil {
		t.Fatal(err)
	}
	refresh(false)
	if got := rows()[320]; got.ThumbnailCount == 0 || got.TileWidth != 3 {
		t.Errorf("gefundene Vorschau: %+v", got)
	}
	if err := os.RemoveAll(hand); err != nil {
		t.Fatal(err)
	}
	if refresh(false); len(rows()) != 0 {
		t.Error("Zeile ohne Kacheln bleibt")
	}
}

func TestBackgroundTrickplay(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	film := filepath.Join(t.TempDir(), "Film.mkv")
	makeMedia(t, film, "-f", "lavfi", "-i", "testsrc2=s=320x180:d=20:r=2", "-c:v", "libx264", "-preset", "ultrafast")
	i := addItem(t, s, dto.BaseItemKindMovie, film)
	opt := config.DefaultLibraryOptions()
	opt.EnableTrickplayImageExtraction, opt.ExtractTrickplayImagesDuringLibraryScan = true, true
	if err := s.Analyze(t.Context(), i, RefreshOptions{options: opt}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if l, _ := s.Store.Trickplay(t.Context(), i.ID); len(l[i.ID]) > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("keine Vorschau im Hintergrund entstanden")
		}
	}
}

// Die Kennungen und Auslöser stammen von einem echten Jellyfin 12.4.
func TestMediaTasks(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	hours := func(h int64) int64 { return h * 3600 * dto.TicksPerSecond }
	want := map[string]struct {
		id, name string
		interval int64
		daily    int64
	}{
		"AudioNormalization":       {"ec2f221fd8e7706b3d3afd2c4591b4d7", "Audio Normalization", hours(24), 0},
		"DownloadLyrics":           {"26649fe0aad57557245351f220da916c", "Download missing lyrics", hours(24), 0},
		"DownloadSubtitles":        {"2c66a88bca43e565d7f8099f825478f1", "Download missing subtitles", hours(24), 0},
		"RefreshChapterImages":     {"4e6637c832ed644d1af3370a2506e80a", "Extract Chapter Images", 0, hours(2)},
		"RefreshTrickplayImages":   {"64f5f44cd30dc273cb9890205473bbcc", "Generate Trickplay Images", 0, hours(3)},
		"KeyframeExtraction":       {"f302d80f31bcacf76f979d277d448581", "Keyframe Extractor", 0, 0},
		"TaskExtractMediaSegments": {"f861734dd71b37f9482b52a820e39013", "Media Segment Scan", hours(12), 0},
		"MoveTrickplayImages":      {"ebb6e58c4e9a8f5d1f77ab6ddefb3143", "Migrate Trickplay Image Location", 0, 0},
	}
	l := s.MediaTasks()
	if len(l) != len(want) {
		t.Errorf("%d Aufgaben", len(l))
	}
	for _, a := range l {
		w := want[a.Key]
		if dto.MD5ID(a.Class).String() != w.id || a.Name != w.name {
			t.Errorf("%s: %s %s", a.Key, dto.MD5ID(a.Class), a.Name)
		}
		var interval, daily int64
		for _, r := range a.Triggers {
			interval, daily = dto.V(r.IntervalTicks), dto.V(r.TimeOfDayTicks)
		}
		if interval != w.interval || daily != w.daily {
			t.Errorf("%s: Auslöser %d, %d", a.Key, interval, daily)
		}
	}
	// Ohne passende Dateien laufen alle Aufgaben durch.
	for _, a := range l {
		last := -1.0
		if err := a.Run(t.Context(), func(p float64) { last = p }); err != nil || last != 100 {
			t.Errorf("%s: %v %% (%v)", a.Key, last, err)
		}
	}
}

func TestKeyframesAndLoudness(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	dir := t.TempDir()
	film := filepath.Join(dir, "Film.mkv")
	makeMedia(t, film, "-f", "lavfi", "-i", "testsrc2=s=64x64:d=4:r=10", "-c:v", "libx264", "-preset", "ultrafast", "-g", "10", "-sc_threshold", "0")
	i := addItem(t, s, dto.BaseItemKindMovie, film)
	for _, a := range s.MediaTasks() {
		if a.Key == "KeyframeExtraction" {
			if err := a.Run(t.Context(), func(float64) {}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if duration, ticks, ok := s.Store.Keyframes(t.Context(), i.ID); !ok || len(ticks) != 4 || duration/dto.TicksPerSecond != 4 {
		t.Errorf("Schlüsselbilder: %v %v %v", duration, ticks, ok)
	}
	ids, err := s.Store.MediaIDs(t.Context(), store.MediaWithoutKeyframe, dto.BaseItemKindMovie)
	if err != nil || slices.Contains(ids, i.ID) {
		t.Errorf("Film wird erneut untersucht (%v)", err)
	}
	if err := s.Store.SetLoudness(t.Context(), i.ID, -17.5); err != nil {
		t.Fatal(err)
	}
	if j, err := s.Store.Item(t.Context(), i.ID); err != nil || dto.V(j.LUFS) != -17.5 {
		t.Errorf("Lautheit: %v (%v)", j.LUFS, err)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "neu", "chapter-failures.txt")
	if err := writeFailures(p, []string{"/a.mkv1", "/b.mkv2"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "/a.mkv1|/b.mkv2" {
		t.Errorf("%q", b)
	}
	if l := readFailures(p); !slices.Equal(l, []string{"/a.mkv1", "/b.mkv2"}) || len(readFailures(p+"x")) != 0 {
		t.Error(l)
	}
}

// Vergleich mit dem, was ein echter Jellyfin 12.4 über dieselben Dateien gespeichert hat. Braucht seine Medien unter /medien.
func TestAnalyzeReference(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/medien/fertig"); err != nil {
		t.Skip("Medien des Referenzservers fehlen")
	}
	s := analyzeService(t)
	ids, err := s.Store.MediaIDs(t.Context(), store.MediaAll, append(slices.Clone(videoKinds), dto.BaseItemKindAudio)...)
	if err != nil || len(ids) == 0 {
		t.Fatal(err)
	}
	items, err := s.Store.Items(t.Context(), ids, store.Load{Providers: true, Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	type view struct {
		Name, Album, Container, Timestamp           string
		Artists, AlbumArtists, Genres, People       []string
		Runtime, Size                               *int64
		Bitrate, Year, Index, Parent, DefaultStream *int
		Width, Height                               int
		HasSubtitles, HasLyrics                     bool
		Subtitles, Audio, Lyrics                    []string
		Premiere                                    string
		Streams                                     []dto.MediaStream
		Chapters                                    []store.Chapter
	}
	look := func(i *store.Item) view {
		streams, err1 := s.Store.Streams(t.Context(), i.ID)
		people, err2 := s.Store.People(t.Context(), i.ID)
		chapters, err3 := s.Store.Chapters(t.Context(), i.ID)
		if err := errors.Join(err1, err2, err3); err != nil {
			t.Fatal(err)
		}
		v := view{
			Name: i.Name, Album: i.Album, Container: i.Data.Container, Timestamp: i.Data.Timestamp, Artists: i.Artists, AlbumArtists: i.AlbumArtists, Genres: i.Genres, Runtime: i.RunTimeTicks,
			Size: i.Size, Bitrate: i.TotalBitrate, Year: i.ProductionYear, Index: i.IndexNumber, Parent: i.ParentIndexNumber, DefaultStream: i.Data.DefaultVideoStreamIndex, Width: i.Width, Height: i.Height,
			HasSubtitles: i.Data.HasSubtitles, HasLyrics: i.Data.HasLyrics, Subtitles: i.Data.SubtitleFiles, Audio: i.Data.AudioFiles, Lyrics: i.Data.LyricFiles, Streams: streams[i.ID], Chapters: chapters[i.ID],
		}
		if !i.PremiereDate.IsZero() {
			v.Premiere = i.PremiereDate.Format(time.DateOnly)
		}
		for _, p := range people[i.ID] {
			v.People = append(v.People, string(p.Type)+" "+p.Name)
		}
		slices.Sort(v.People)
		return v
	}
	text := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	n := 0
	for _, i := range items {
		if _, err := os.Stat(i.Path); err != nil {
			continue
		}
		n++
		if s.MediaChanged(i) {
			t.Errorf("%s: gilt als geändert (%v)", i.Path, i.DateModified)
		}
		want := look(i)
		for _, replace := range []bool{false, true} {
			if err := s.Analyze(t.Context(), i, RefreshOptions{ReplaceAllMetadata: replace && i.IsAudio(), options: config.DefaultLibraryOptions()}); err != nil {
				t.Errorf("%s: %v", i.Path, err)
				continue
			}
			got := look(i)
			for k := range min(len(want.Streams), len(got.Streams)) {
				if a, b := text(want.Streams[k]), text(got.Streams[k]); a != b {
					t.Errorf("%s, Spur %d:\n Original %s\n hier     %s", i.Path, k, a, b)
				}
			}
			if len(want.Streams) != len(got.Streams) {
				t.Errorf("%s: %d Spuren, erwartet %d", i.Path, len(got.Streams), len(want.Streams))
			}
			// Ältere ffmpeg-Fassungen zählen bei MP3 den Vorlauf des Encoders mit (36 ms).
			if d := dto.V(got.Runtime) - dto.V(want.Runtime); i.IsAudio() && max(d, -d) < 50*dto.TicksPerMillisecond {
				got.Runtime, got.Bitrate = want.Runtime, want.Bitrate
			}
			got.Streams, want.Streams = nil, nil
			if a, b := text(want), text(got); a != b {
				t.Errorf("%s:\n Original %s\n hier     %s", i.Path, a, b)
			}
			want = look(i)
		}
	}
	t.Logf("%d Dateien verglichen", n)
	if n < 15 {
		t.Errorf("nur %d Dateien verglichen", n)
	}
}
