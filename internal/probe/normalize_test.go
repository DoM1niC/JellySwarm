package probe

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func normalizeFile(t *testing.T, name string, isAudio bool) *Info {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "probing", name))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := parseResult(b)
	if err != nil {
		t.Fatal(err)
	}
	var typ *dto.VideoType
	if !isAudio {
		typ = dto.P(dto.VideoTypeVideoFile)
	}
	info := New(Config{}, nil).normalize(raw, typ, isAudio, "http://192.168.1.19:5004/auto/v4", dto.MediaProtocolHttp)
	FinishAll(info.Streams, Texts{})
	return info
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v statt %v", what, got, want)
	}
}

func TestFrameRate(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]float32{
		"2997/125": 23.976, "1/50": 0.02, "25/1": 25, "120/1": 120, "1704753000/71073479": 23.98578237601117, "1/1000": 0.001,
		"1/90000": 1.1111111e-05, "1/48000": 2.0833333e-05,
	} {
		if got := frameRate(in); got == nil || float32(*got) != want {
			t.Errorf("%s: %v statt %v", in, dto.V(got), want)
		}
	}
	if frameRate("0/0") != nil || frameRate("") != nil || frameRate("25") != nil {
		t.Error("ungültige Bildrate")
	}
}

func TestNearSquareSar(t *testing.T) {
	t.Parallel()
	for sar, want := range map[string]bool{
		"1:1": true, "3201:3200": true, "1215:1216": true, "1001:1000": true, "16:15": false, "8:9": false, "32:27": false, "10:11": false,
		"64:45": false, "4:3": false, "0:1": false, "": false,
	} {
		eq(t, sar, isNearSquareSar(sar), want)
	}
}

func TestEstimatedAudioBitrate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		codec, profile string
		channels, want int
	}{
		{"aac", "", 2, 192000}, {"mp3", "", 2, 192000}, {"mp2", "", 2, 192000}, {"aac", "", 6, 320000}, {"ac3", "", 2, 192000}, {"eac3", "", 6, 640000},
		{"opus", "", 2, 128000}, {"vorbis", "", 6, 320000}, {"wmav2", "", 2, 192000}, {"dts", "", 2, 768000}, {"dts", "DTS", 6, 1509000},
		{"dts", "DTS-HD HRA", 8, 1509000}, {"dts", "DTS-HD MA", 6, 4200000}, {"dts", "DTS-HD MA + DTS:X", 8, 5600000}, {"flac", "", 2, 960000},
		{"flac", "", 6, 2880000}, {"flac", "", 8, 3840000}, {"alac", "", 6, 2880000}, {"truehd", "", 2, 1400000}, {"truehd", "", 6, 4200000},
		{"truehd", "Dolby TrueHD + Dolby Atmos", 8, 5600000}, {"aac", "", 3, 320000}, {"ac3", "", 4, 640000}, {"AAC", "", 2, 192000}, {"pcm_s16le", "", 2, 0},
	} {
		eq(t, c.codec+c.profile, dto.V(estimatedAudioBitrate(c.codec, c.profile, &c.channels)), c.want)
	}
	if estimatedAudioBitrate("aac", "", nil) != nil {
		t.Error("ohne Kanalzahl keine Schätzung")
	}
}

func TestMetadata(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "video_metadata.json", false)
	eq(t, "Container", res.Container, "mkv")
	eq(t, "Spuren", len(res.Streams), 3)
	v := res.Streams[0]
	eq(t, "AspectRatio", v.AspectRatio, "4:3")
	eq(t, "AverageFrameRate", *v.AverageFrameRate, 25)
	eq(t, "BitDepth", *v.BitDepth, 8)
	if v.BitRate != nil {
		t.Error("die Bitrate des Containers ist nicht die der Videospur")
	}
	eq(t, "Codec", v.Codec, "h264")
	eq(t, "CodecTimeBase", v.CodecTimeBase, "1/50")
	eq(t, "Height", *v.Height, 240)
	eq(t, "Width", *v.Width, 320)
	eq(t, "Index", v.Index, 0)
	eq(t, "IsAnamorphic", *v.IsAnamorphic, false)
	eq(t, "IsAVC", *v.IsAVC, true)
	eq(t, "IsDefault", v.IsDefault, true)
	eq(t, "IsForced", v.IsForced, false)
	eq(t, "IsHearingImpaired", v.IsHearingImpaired, false)
	eq(t, "IsInterlaced", v.IsInterlaced, false)
	eq(t, "IsTextSubtitleStream", v.IsTextSubtitleStream, false)
	eq(t, "Level", *v.Level, 13)
	eq(t, "NalLengthSize", v.NalLengthSize, "4")
	eq(t, "PixelFormat", v.PixelFormat, "yuv444p")
	eq(t, "Profile", v.Profile, "High 4:4:4 Predictive")
	eq(t, "RealFrameRate", *v.RealFrameRate, 25)
	eq(t, "RefFrames", *v.RefFrames, 1)
	eq(t, "TimeBase", v.TimeBase, "1/1000")
	eq(t, "Type", v.Type, dto.MediaStreamTypeVideo)
	for i, p := range []struct {
		got  *int
		want int
	}{{v.DvVersionMajor, 1}, {v.DvVersionMinor, 0}, {v.DvProfile, 5}, {v.DvLevel, 6}, {v.RpuPresentFlag, 1}, {v.ElPresentFlag, 0}, {v.BlPresentFlag, 1},
		{v.DvBlSignalCompatibilityId, 0}, {v.Rotation, -180}} {
		if p.got == nil || *p.got != p.want {
			t.Errorf("DV-Feld %d: %v statt %d", i, p.got, p.want)
		}
	}
	eq(t, "Ton 1", res.Streams[1].Codec, "eac3")
	eq(t, "Ton 1 Original", res.Streams[1].IsOriginal, true)
	eq(t, "Ton 1 Raumklang", res.Streams[1].AudioSpatialFormat, dto.AudioSpatialFormatDolbyAtmos)
	eq(t, "Ton 2", res.Streams[2].Codec, "dts")
	eq(t, "Ton 2 Original", res.Streams[2].IsOriginal, false)
	eq(t, "Ton 2 Raumklang", res.Streams[2].AudioSpatialFormat, dto.AudioSpatialFormatDTSX)
	eq(t, "Kapitel", len(res.Chapters), 0)
	eq(t, "Overview", res.Overview, "Just color bars")
}

func TestMp4Metadata(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "video_mp4_metadata.json", false)
	eq(t, "Spuren", len(res.Streams), 6)
	v := res.Streams[0]
	eq(t, "Codec", v.Codec, "h264")
	eq(t, "Profile", v.Profile, "High")
	eq(t, "Height", *v.Height, 358)
	eq(t, "Width", *v.Width, 720)
	eq(t, "AspectRatio", v.AspectRatio, "2.40:1")
	eq(t, "IsAnamorphic", *v.IsAnamorphic, true) // 32:27, tatsächlich anamorph
	eq(t, "Level", *v.Level, 31)
	eq(t, "RefFrames", *v.RefFrames, 1)
	eq(t, "IsAVC", *v.IsAVC, true)
	eq(t, "RealFrameRate", *v.RealFrameRate, 120)
	eq(t, "TimeBase", v.TimeBase, "1/90000")
	eq(t, "BitRate", *v.BitRate, 1147365)
	eq(t, "BitDepth", *v.BitDepth, 8)
	eq(t, "Language", v.Language, "und")
	for i, w := range []struct {
		typ             dto.MediaStreamType
		codec, language string
		title           string
		channels        int
		def, hearing    bool
	}{
		{dto.MediaStreamTypeAudio, "aac", "eng", "Surround 6.1", 7, true, false},
		{dto.MediaStreamTypeAudio, "aac", "eng", "Commentary", 2, false, false},
		{dto.MediaStreamTypeSubtitle, "DVDSUB", "spa", "", 0, false, false},
		{dto.MediaStreamTypeSubtitle, "mov_text", "eng", "SDH", 0, false, true},
		{dto.MediaStreamTypeSubtitle, "mov_text", "eng", "Commentary", 0, false, false},
	} {
		s := res.Streams[i+1]
		if s.Type != w.typ || s.Codec != w.codec || s.Language != w.language || s.Title != w.title || dto.V(s.Channels) != w.channels || s.IsHearingImpaired != w.hearing ||
			(w.typ == dto.MediaStreamTypeAudio && s.IsDefault != w.def) {
			t.Errorf("Spur %d: %+v", i+1, s)
		}
	}
}

func TestTS(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "video_ts.json", false)
	eq(t, "Spuren", len(res.Streams), 2)
	eq(t, "IsAVC", *res.Streams[0].IsAVC, false)
	for name, ratio := range map[string]string{"video_ts_no_dimensions.json": "", "video_ts_no_dimensions_zero_dar.json": "0:1"} {
		res := normalizeFile(t, name, false)
		v := res.Streams[0]
		if len(res.Streams) != 2 || v.Type != dto.MediaStreamTypeVideo || v.Codec != "mpeg2video" || v.Width != nil || v.Height != nil || v.AspectRatio != ratio || *v.IsAnamorphic {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func TestWebM(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "video_webm.json", false)
	eq(t, "Container", res.Container, "mkv,webm")
	eq(t, "Spuren", len(res.Streams), 2)
	eq(t, "Width", *res.Streams[0].Width, 540)
	eq(t, "Height", *res.Streams[0].Height, 360)
	res = normalizeFile(t, "video_web_like_mkv_with_subtitle.json", false)
	eq(t, "Container", res.Container, "mkv")
	eq(t, "Spuren", len(res.Streams), 3)
}

func TestVideoFiles(t *testing.T) {
	t.Parallel()
	for name, w := range map[string]struct {
		streams, height, width, level, bitrate int
		profile, timeBase                      string
		rate                                   float32
		interlaced                             bool
	}{
		"video_progressive_no_field_order.json":  {2, 1080, 1920, 41, 3948341, "Main", "1/24000", 23.9760246, false},
		"video_progressive_no_field_order2.json": {1, 720, 1280, 31, 53288, "High", "1/12800", 25, false},
		"video_interlaced.json":                  {1, 720, 1280, 40, 56945, "High", "1/12800", 25, true},
		"video_single_frame_mjpeg.json":          {3, 1080, 1920, 42, -1, "High", "1/1000", 50, false},
	} {
		res := normalizeFile(t, name, false)
		v := res.Streams[0]
		if len(res.Streams) != w.streams || v.Index != 0 || v.Codec != "h264" || v.Profile != w.profile || v.Type != dto.MediaStreamTypeVideo || *v.Height != w.height || *v.Width != w.width ||
			v.IsInterlaced != w.interlaced || v.AspectRatio != "16:9" || v.PixelFormat != "yuv420p" || *v.Level != float64(w.level) || *v.RefFrames != 1 || !*v.IsAVC ||
			float32(*v.RealFrameRate) != w.rate || v.TimeBase != w.timeBase || *v.BitDepth != 8 || !v.IsDefault || (w.bitrate >= 0 && dto.V(v.BitRate) != w.bitrate) {
			t.Errorf("%s: %+v", name, v)
		}
		if w.streams == 3 {
			eq(t, "eingebettetes Bild", res.Streams[2].Codec, "mjpeg")
		}
	}
}

func TestBitrates(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "video_missing_video_bitrate.json", false)
	eq(t, "Spuren", len(res.Streams), 2)
	eq(t, "Ton", *res.Streams[1].BitRate, 128000)
	eq(t, "Video", *res.Streams[0].BitRate, 5000000)
	eq(t, "Container", *res.Bitrate, 5128000)
	res = normalizeFile(t, "video_nanosecond_duration_bitrate.json", false)
	eq(t, "aus Bytes", *res.Streams[0].BitRate, 800000)
	res = normalizeFile(t, "video_missing_video_bitrate_unknown_audio.json", false)
	if len(res.Streams) != 2 || res.Streams[0].BitRate != nil || res.Streams[1].BitRate != nil || *res.Bitrate != 5128000 {
		t.Errorf("%+v", res.Streams)
	}
}

func TestMusic(t *testing.T) {
	t.Parallel()
	res := normalizeFile(t, "music_video_metadata.json", false)
	eq(t, "Name", res.Name, "The Title")
	eq(t, "SortName", res.SortName, "Title, The")
	eq(t, "Album", res.Album, "Album")
	eq(t, "Jahr", *res.ProductionYear, 2021)
	eq(t, "Datum", res.PremiereDate.Format("2006-01-02"), "2021-01-01")
	if !slices.Equal(res.Artists, []string{"The Artist"}) {
		t.Errorf("%v", res.Artists)
	}

	res = normalizeFile(t, "music_year_only_metadata.json", true)
	eq(t, "Name", res.Name, "Baker Street")
	eq(t, "Album", res.Album, "City to City")
	eq(t, "Jahr", *res.ProductionYear, 1978)
	eq(t, "Datum", res.PremiereDate.Format("2006-01-02"), "1978-01-01")
	if !slices.Equal(res.Artists, []string{"Gerry Rafferty"}) {
		t.Errorf("%v", res.Artists)
	}
	for _, g := range []string{"Electronic", "Ambient", "Pop", "Jazz"} {
		if !slices.Contains(res.Genres, g) {
			t.Errorf("Genre %s fehlt: %v", g, res.Genres)
		}
	}

	res = normalizeFile(t, "music_metadata.json", true)
	eq(t, "Name", res.Name, "UP NO MORE")
	eq(t, "Album", res.Album, "Eyes wide open")
	eq(t, "Jahr", *res.ProductionYear, 2020)
	eq(t, "Datum", res.PremiereDate.Format("2006-01-02"), "2020-10-26")
	if !slices.Equal(res.Artists, []string{"TWICE"}) {
		t.Errorf("%v", res.Artists)
	}
	eq(t, "Personen", len(res.People), 22)
	for i, p := range []store.Person{
		{Name: "Krysta Youngs", Type: dto.PersonKindComposer}, {Name: "Julia Ross", Type: dto.PersonKindComposer}, {Name: "Yiwoomin", Type: dto.PersonKindComposer},
		{Name: "Ji-hyo Park", Type: dto.PersonKindLyricist}, {Name: "Yiwoomin", Type: dto.PersonKindActor, Role: "Electric Piano"},
	} {
		if g := res.People[i]; g.Name != p.Name || g.Type != p.Type || g.Role != p.Role {
			t.Errorf("Person %d: %+v", i, g)
		}
	}
	slices.Sort(res.Genres)
	if !slices.Equal(res.Genres, []string{"Dance", "Electronic", "Jazz", "Trance"}) {
		t.Errorf("%v", res.Genres)
	}
}

func TestSplitArtists(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		"AC/DC; Beyoncé/Beyonce":   {"AC/DC", "Beyoncé"},
		"Eminem feat. Rihanna":     {"Eminem", "Rihanna"},
		"A featuring B | C\\D / A": {"A", "B", "C", "D"},
		"Simon, Garfunkel":         {"Simon, Garfunkel"},
	} {
		if got := SplitArtists(in, nameDelimiters, true); !slices.Equal(got, want) {
			t.Errorf("%s: %q", in, got)
		}
	}
	if got := SplitArtists("AC/DC", basicDelimiters, false); !slices.Equal(got, []string{"AC/DC"}) {
		t.Errorf("%q", got)
	}
}

func TestItunesAndWtv(t *testing.T) {
	t.Parallel()
	raw, err := parseResult([]byte(`{"streams":[{"index":"0","codec_type":"video","codec_name":"h264","is_avc":"1"}],"format":{"format_name":"mov,mp4","tags":{
		"iTunEXTC":"mpaa|PG-13|300|For crude humor","stereo_mode":"left_right",
		"iTunMOVI":"<?xml version=\"1.0\"?><!DOCTYPE plist PUBLIC \"x\" \"y\"><plist version=\"1.0\"><dict><key>studio</key><string>Blender</string><key>directors</key><array><dict><key>name</key><string>Sacha</string></dict><dict><key>name</key><string>SACHA</string></dict></array><key>cast</key><array/></dict></plist>"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	info := New(Config{}, nil).normalize(raw, nil, false, "/x", dto.MediaProtocolFile)
	eq(t, "Freigabe", info.OfficialRating, "PG-13")
	eq(t, "Grund", info.OfficialRatingDescription, "For crude humor")
	eq(t, "3D", *info.Video3DFormat, dto.Video3DFormatFullSideBySide)
	if !slices.Equal(info.Studios, []string{"Blender"}) || len(info.People) != 1 || info.People[0].Name != "Sacha" || !*info.Streams[0].IsAVC {
		t.Errorf("%+v", info)
	}

	for desc, want := range map[string]struct {
		overview string
		episode  int
	}{
		"4/13. The Doctor's Wife: Science fiction drama.": {"The Doctor's Wife", 4},
		"CBeebies Bedtime Hour. The Mystery: Animated":    {"The Mystery", 0},
		"Nur Text ohne Doppelpunkt":                       {"Nur Text ohne Doppelpunkt", 0},
	} {
		i := &Info{Tags: Tags{}}
		wtvInfo(i, Tags{"wm/subtitledescription": desc, "wm/genre": "Drama;Krimi", "wm/mediacredits": "A;B/C"})
		if i.Overview != want.overview || dto.V(i.IndexNumber) != want.episode || len(i.Genres) != 2 || len(i.People) != 3 {
			t.Errorf("%s: %+v", desc, i)
		}
	}
	itunesInfo(&Info{}, "<")
}

func TestTagsOrder(t *testing.T) {
	t.Parallel()
	var tags Tags
	if err := tags.UnmarshalJSON([]byte(`{"Title":"eins","TITLE":"zwei","n":5,"x":null}`)); err != nil {
		t.Fatal(err)
	}
	if tags.Get("tItLe") != "eins" || tags.Get("N") != "5" || len(tags) != 2 {
		t.Errorf("%v", tags)
	}
}

func TestParseTimeSpan(t *testing.T) {
	t.Parallel()
	for in, sec := range map[string]float64{
		"00:00:05.0230000": 5.023, "01:02:03": 3723, "1.02:03": 86400 + 2*3600 + 180, "1:02:03:04.5": 86400 + 2*3600 + 184.5, "24:00:00": 24 * 86400,
		"5": 5 * 86400, "-00:01": -60, "00:10": 600,
	} {
		if d, ok := parseTimeSpan(in); !ok || d.Seconds() != sec {
			t.Errorf("%s: %v %v", in, d, ok)
		}
	}
	for _, in := range []string{"", "Kapitel 1", "00:61:00", "1:2:3:4:5", "00:00:01.12345678", "abc:00"} {
		if _, ok := parseTimeSpan(in); ok {
			t.Errorf("%q darf nicht lesbar sein", in)
		}
	}
}

func TestMpegTimestamp(t *testing.T) {
	t.Parallel()
	mk := func(first byte, at4 byte) string {
		b := make([]byte, 400)
		b[0], b[4], b[196] = first, at4, 0x47
		p := filepath.Join(t.TempDir(), "x.ts")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for want, p := range map[dto.TransportStreamTimestamp]string{
		dto.TransportStreamTimestampNone: mk(0x47, 0), dto.TransportStreamTimestampZero: mk(0, 0x47), dto.TransportStreamTimestampValid: mk(1, 0x47),
	} {
		if got, err := mpegTimestamp(p); err != nil || got != want {
			t.Errorf("%s: %s %v", want, got, err)
		}
	}
}

func TestExtraArguments(t *testing.T) {
	t.Parallel()
	const ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64)"
	s := New(Config{AnalyzeDuration: "200M", ProbeSize: "1G"}, nil)
	args := s.probeArguments(Request{Source: &dto.MediaSourceInfo{Path: "http://host/stream", Protocol: dto.MediaProtocolHttp, RequiredHttpHeaders: map[string]string{"user-agent": ua}}, Chapters: true})
	want := []string{"-analyzeduration", "200M", "-probesize", "1G", "-user_agent", ua, "-i", "http://host/stream", "-threads", "0", "-v", "warning",
		"-print_format", "json", "-show_streams", "-show_chapters", "-show_format"}
	if !slices.Equal(args, want) {
		t.Errorf("%q", args)
	}
	if got := redact([]string{"-i", "http://user:geheim@host/a?api_key=1", "file:/x"}); !slices.Equal(got, []string{"-i", "http://host/a", "file:/x"}) {
		t.Errorf("%q", got)
	}
}
