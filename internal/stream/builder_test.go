package stream

import (
	"bytes"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

type support struct{ audio, extract bool }

func (s support) CanEncodeToAudioCodec(string) bool { return s.audio }
func (s support) CanExtractSubtitles(string) bool   { return s.extract }

// load liest eine Testdatei des Originals.
func load[T any](t testing.TB, name string, defaults func(map[string]any)) *T {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return decode[T](t, complete(t, raw, defaults))
}

// complete ergänzt fehlende Angaben um die Vorgabewerte der C#-Klassen, die dto.Decode nicht kennt.
func complete(t testing.TB, raw []byte, defaults func(map[string]any)) []byte {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	defaults(tree)
	raw, _ = json.Marshal(tree)
	return raw
}

func decode[T any](t testing.TB, raw []byte) *T {
	t.Helper()
	v := new(T)
	if err := dto.Decode(bytes.NewReader(raw), v); err != nil {
		t.Fatal(err)
	}
	return v
}

func preset(m map[string]any, value any, keys ...string) {
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			m[k] = value
		}
	}
}

func each(m map[string]any, key string, f func(map[string]any)) {
	l, _ := m[key].([]any)
	for _, x := range l {
		f(x.(map[string]any))
	}
}

func sourceDefaults(m map[string]any) {
	preset(m, true, "SupportsTranscoding", "SupportsDirectStream", "SupportsDirectPlay", "SupportsProbing")
}

func profileDefaults(m map[string]any) {
	preset(m, 8000000, "MaxStreamingBitrate", "MaxStaticBitrate", "MaxStaticMusicBitrate")
	preset(m, 128000, "MusicStreamingTranscodingBitrate")
	required := func(c map[string]any) { preset(c, true, "IsRequired") }
	for _, k := range []string{"CodecProfiles", "ContainerProfiles", "TranscodingProfiles"} {
		each(m, k, func(p map[string]any) {
			each(p, "Conditions", required)
			each(p, "ApplyConditions", required)
			if k == "TranscodingProfiles" {
				preset(p, true, "EnableAudioVbrEncoding")
			}
		})
	}
}

func loadSource(t testing.TB, name string) *dto.MediaSourceInfo {
	return load[dto.MediaSourceInfo](t, "MediaSourceInfo-"+name, sourceDefaults)
}

func loadProfile(t testing.TB, name string) *dto.DeviceProfile {
	return load[dto.DeviceProfile](t, "DeviceProfile-"+name, profileDefaults)
}

func mediaOptions(t testing.TB, device, source string) Options {
	src := loadSource(t, source)
	return Options{
		ItemID:               dto.MustID("11D229B7-2D48-4B95-9F9B-49F6AB75E613"),
		MediaSourceID:        src.Id,
		MediaSources:         []*dto.MediaSourceInfo{src},
		DeviceID:             "test-deviceId",
		Profile:              loadProfile(t, device),
		Support:              support{},
		EnableDirectPlay:     true,
		AllowAudioStreamCopy: true,
		AllowVideoStreamCopy: true,
	}
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v, erwartet %v", what, got, want)
	}
}

func eqPtr[T comparable](t *testing.T, what string, got, want *T) {
	t.Helper()
	if (got == nil) != (want == nil) || got != nil && *got != *want {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Errorf("%s: %s, erwartet %s", what, g, w)
	}
}

func has(t *testing.T, what string, l []string, s string, want bool) {
	t.Helper()
	if slices.Contains(l, s) != want {
		t.Errorf("%s: %q in %q, erwartet %v", what, s, l, want)
	}
}

func parseURI(t *testing.T, i *Info) (filename, extension string, query url.Values) {
	t.Helper()
	p, q, _ := strings.Cut(i.ToURL("media:", "ACCESSTOKEN", ""), "?")
	query, err := url.ParseQuery(q)
	if err != nil {
		t.Error(err)
	}
	extension = strings.TrimPrefix(path.Ext(p), ".")
	return strings.TrimSuffix(path.Base(p), path.Ext(p)), extension, query
}

// checkBuild entspricht BuildVideoItemSimpleTest.
func checkBuild(t *testing.T, o Options, c builderCase) *Info {
	t.Helper()
	info, err := BestVideo(o)
	if err != nil || info == nil {
		t.Fatal(info, err)
	}
	if c.method != "" {
		eq(t, "PlayMethod", info.PlayMethod, c.method)
	}
	eq(t, "Gründe", info.TranscodeReasons, c.reasons)

	src := o.MediaSources[slices.IndexFunc(o.MediaSources, func(s *dto.MediaSourceInfo) bool { return s.Id == info.MediaSourceID() })]
	video, audio := info.TargetVideoStream(), info.TargetAudioStream()
	filename, extension, _ := parseURI(t, info)
	codec := func(s *dto.MediaStream) string {
		if s == nil {
			return "(keine Spur)"
		}
		return s.Codec
	}

	switch c.method {
	case dto.PlayMethodDirectPlay:
		has(t, "Behälter", strings.Split(src.Container, ","), extension, true)
		if video != nil && video.Codec != "" && !slices.Equal(info.TargetVideoCodec(), []string{video.Codec}) {
			t.Errorf("Videocodec %q", info.TargetVideoCodec())
		}
		if audio != nil && audio.Codec != "" && !slices.Equal(info.TargetAudioCodec(), []string{audio.Codec}) {
			t.Errorf("Tonspur %q", info.TargetAudioCodec())
		}
		if c.mode == "DirectStream" {
			eq(t, "Endung", extension, info.Container)
		}

	case dto.PlayMethodTranscode:
		if info.Container == "" || len(info.VideoCodecs) == 0 || len(info.AudioCodecs) == 0 {
			t.Errorf("unvollständig: %q %q %q", info.Container, info.VideoCodecs, info.AudioCodecs)
		}
		switch c.protocol {
		case "http":
			eq(t, "Endung", extension, info.Container)
			eq(t, "Datei", filename, "stream")
			eq(t, "Protokoll", info.SubProtocol, dto.MediaStreamProtocolHttp)
		default:
			container := "ts"
			if c.protocol == "HLS.mp4" {
				container = "mp4"
			}
			eq(t, "Behälter", info.Container, container)
			eq(t, "Endung", extension, "m3u8")
			eq(t, "Datei", filename, "master")
			eq(t, "Protokoll", info.SubProtocol, dto.MediaStreamProtocolHls)
		}
		if c.mode == "Transcode" {
			if info.TranscodeReasons&(containerReasons|ReasonDirectPlayError|ReasonVideoRangeTypeNotSupported) == 0 {
				for _, s := range filterStreams(src, dto.MediaStreamTypeVideo, func(*dto.MediaStream) bool { return true }) {
					has(t, "Videocodecs", info.VideoCodecs, s.Codec, false)
				}
			}
			break
		}
		if !slices.Equal(info.TargetVideoCodec(), []string{codec(video)}) {
			t.Errorf("Videocodec %q", info.TargetVideoCodec())
		}
		if c.mode == "DirectStream" && audio != nil && !audio.IsExternal {
			if c.reasons&ReasonAudioChannelsNotSupported == 0 {
				has(t, "Toncodecs", info.AudioCodecs, audio.Codec, false)
			} else {
				eqPtr(t, "Kanäle", info.TranscodingMaxAudioChannels, audio.Channels)
			}
		}
		if c.mode == "Remux" && !slices.Equal(info.AudioCodecs, []string{codec(audio)}) {
			t.Errorf("Toncodecs %q", info.AudioCodecs)
		}
		eq(t, "EstimateContentLength", info.EstimateContentLength, false)
		eq(t, "TranscodeSeekInfo", info.TranscodeSeekInfo, dto.TranscodeSeekInfoAuto)
		has(t, "Profil", strings.Split(strings.ToLower(info.TargetVideoProfile()), ","), strings.ToLower(video.Profile), true)
		eqPtr(t, "Level", info.TargetVideoLevel(), video.Level)
		eqPtr(t, "Bittiefe", info.TargetVideoBitDepth(), video.BitDepth)
		if b := dto.V(info.VideoBitrate); b < dto.V(video.BitRate) || b > math.MaxInt32 {
			t.Errorf("Videobitrate %d", b)
		}
		if c.reasons&ReasonAudioCodecNotSupported == 0 {
			break
		}
		if dto.V(o.AudioStreamIndex) >= 0 && o.AudioStreamIndex != nil {
			if audio != nil && !audio.IsExternal {
				has(t, "Toncodecs", info.AudioCodecs, audio.Codec, false)
			}
			break
		}
		for _, s := range filterStreams(src, dto.MediaStreamTypeAudio, func(s *dto.MediaStream) bool {
			if audio != nil && audio.IsDefault {
				return s.IsDefault
			}
			return audio != nil && s.Language == audio.Language
		}) {
			if !s.IsExternal {
				has(t, "Toncodecs", info.AudioCodecs, s.Codec, false)
			}
		}

	default:
		eq(t, "Protokoll", info.SubProtocol, dto.MediaStreamProtocolHttp)
		eq(t, "Datei", filename, "stream")
		eq(t, "EstimateContentLength", info.EstimateContentLength, false)
		eq(t, "TranscodeSeekInfo", info.TranscodeSeekInfo, dto.TranscodeSeekInfoAuto)
	}
	return info
}

func TestBuildVideoItemSimple(t *testing.T) {
	t.Parallel()
	for _, c := range simpleCases {
		t.Run(c.device+"/"+c.source, func(t *testing.T) { checkBuild(t, mediaOptions(t, c.device, c.source), c) })
	}
}

func TestBuildVideoItemWithFirstExplicitStream(t *testing.T) {
	t.Parallel()
	for _, c := range firstExplicitCases {
		t.Run(c.device+"/"+c.source, func(t *testing.T) {
			o := mediaOptions(t, c.device, c.source)
			o.AudioStreamIndex, o.SubtitleStreamIndex = dto.P(1), dto.P(len(o.MediaSources[0].MediaStreams)-1)
			info := checkBuild(t, o, c)
			eqPtr(t, "AudioStreamIndex", info.AudioStreamIndex, o.AudioStreamIndex)
			eqPtr(t, "SubtitleStreamIndex", info.SubtitleStreamIndex, o.SubtitleStreamIndex)
		})
	}
}

func TestBuildVideoItemWithDirectPlayExplicitStreams(t *testing.T) {
	t.Parallel()
	for _, c := range explicitCases {
		t.Run(c.device+"/"+c.source, func(t *testing.T) {
			o := mediaOptions(t, c.device, c.source)
			if n := len(o.MediaSources[0].MediaStreams); n > 0 {
				o.AudioStreamIndex, o.SubtitleStreamIndex = dto.P(n-2), dto.P(n-1)
			}
			info := checkBuild(t, o, c)
			eqPtr(t, "AudioStreamIndex", info.AudioStreamIndex, o.AudioStreamIndex)
			eqPtr(t, "SubtitleStreamIndex", info.SubtitleStreamIndex, o.SubtitleStreamIndex)
		})
	}
}

func TestSecondaryAudioAndExternalGraphicalSubtitleKeepsVideoCopy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ codec, container string }{{"pgssub", ""}, {"vobsub", "mks"}} {
		t.Run(c.codec, func(t *testing.T) {
			o := mediaOptions(t, "Chrome", "mp4-h264-ac3-aac-srt-2600k")
			streams := o.MediaSources[0].MediaStreams
			s := &streams[len(streams)-1]
			s.Codec, s.IsExternal, s.SupportsExternalStream, s.Path = c.codec, false, true, ""
			o.Profile.SubtitleProfiles = []dto.SubtitleProfile{{Format: c.codec, Container: c.container, Method: dto.SubtitleDeliveryMethodExternal}}
			o.AudioStreamIndex, o.SubtitleStreamIndex = dto.P(2), dto.P(s.Index)
			info, err := BestVideo(o)
			if err != nil || info == nil {
				t.Fatal(info, err)
			}
			eq(t, "PlayMethod", info.PlayMethod, dto.PlayMethodTranscode)
			eq(t, "Gründe", info.TranscodeReasons, ReasonSecondaryAudioNotSupported)
			eq(t, "Untertitel", info.SubtitleDeliveryMethod, dto.SubtitleDeliveryMethodExternal)
			has(t, "Videocodecs", info.VideoCodecs, "h264", true)
			has(t, "Toncodecs", info.AudioCodecs, "aac", true)
			_, _, q := parseURI(t, info)
			eq(t, "SubtitleStreamIndex in der Adresse", q.Has("SubtitleStreamIndex"), false)
			eq(t, "SubtitleMethod in der Adresse", q.Has("SubtitleMethod"), false)
		})
	}
}

func TestSubtitleProfileRespectsExtractionSetting(t *testing.T) {
	t.Parallel()
	const transcode, direct = dto.PlayMethodTranscode, dto.PlayMethodDirectPlay
	const encode, external = dto.SubtitleDeliveryMethodEncode, dto.SubtitleDeliveryMethodExternal
	for _, c := range []struct {
		codec, format     string
		extract, external bool
		method            dto.PlayMethod
		want              dto.SubtitleDeliveryMethod
	}{
		{"srt", "srt", false, false, transcode, encode},
		{"srt", "srt", false, false, direct, external},
		{"pgssub", "pgssub", false, false, transcode, external},
		{"pgssub", "pgssub", false, false, direct, external},
		{"pgssub", "srt", false, false, transcode, encode},
		{"srt", "srt", false, true, transcode, external},
		{"srt", "srt", true, false, transcode, external},
		{"pgssub", "pgssub", true, false, transcode, external},
		{"pgssub", "pgssub", true, false, direct, external},
		{"pgssub", "srt", true, false, transcode, encode},
		{"srt", "srt", true, true, transcode, external},
	} {
		s := dto.MediaStream{Type: dto.MediaStreamTypeSubtitle, IsExternal: c.external, Codec: c.codec, SupportsExternalStream: IsTextFormat(c.codec)}
		if c.external {
			s.Path = "/media/sub." + c.codec
		}
		p := SelectSubtitleProfile(&dto.MediaSourceInfo{}, &s, []dto.SubtitleProfile{{Format: c.format, Method: external}}, c.method, support{extract: c.extract}, "", "")
		if p.Method != c.want {
			t.Errorf("%+v: %s", c, p.Method)
		}
	}
}

func TestSubtitleProfileMatchesVobSubMksOnlyWhenDeliveredAsMks(t *testing.T) {
	t.Parallel()
	const encode, external = dto.SubtitleDeliveryMethodEncode, dto.SubtitleDeliveryMethodExternal
	for _, c := range []struct {
		external bool
		path     string
		extract  bool
		want     dto.SubtitleDeliveryMethod
	}{
		{false, "", true, external},
		{false, "", false, external},
		{true, "/media/sub.mks", true, external},
		{true, "/media/sub.idx", true, encode},
		{true, "/media/sub.sub", true, encode},
	} {
		s := dto.MediaStream{Type: dto.MediaStreamTypeSubtitle, IsExternal: c.external, Path: c.path, Codec: "vobsub"}
		p := SelectSubtitleProfile(&dto.MediaSourceInfo{}, &s, []dto.SubtitleProfile{{Format: "vobsub", Container: "mks", Method: external}},
			dto.PlayMethodTranscode, support{extract: c.extract}, "", "")
		if p.Method != c.want {
			t.Errorf("%+v: %s", c, p.Method)
		}
	}
}

func TestSubtitleProfileReturnsExpectedDeliveryMethod(t *testing.T) {
	t.Parallel()
	const transcode, http, hls = dto.PlayMethodTranscode, dto.MediaStreamProtocolHttp, dto.MediaStreamProtocolHls
	const embed, external = dto.SubtitleDeliveryMethodEmbed, dto.SubtitleDeliveryMethodExternal
	for _, c := range []struct {
		codec     string
		external  bool
		method    dto.PlayMethod
		container string
		protocol  dto.MediaStreamProtocol
		want      dto.SubtitleDeliveryMethod
	}{
		{"srt", true, transcode, "mkv", http, embed},
		{"ass", true, transcode, "mkv", http, embed},
		{"pgssub", true, transcode, "mkv", http, embed},
		{"dvdsub", true, transcode, "mkv", http, embed},
		{"srt", true, transcode, "mp4", hls, external},
		{"srt", true, transcode, "ts", hls, external},
		{"srt", true, dto.PlayMethodDirectPlay, "mkv", "", external},
		{"srt", false, transcode, "mkv", http, embed},
		{"pgssub", false, transcode, "mkv", http, embed},
	} {
		s := dto.MediaStream{Codec: c.codec, Language: "eng", IsExternal: c.external, Type: dto.MediaStreamTypeSubtitle, SupportsExternalStream: true}
		p := SelectSubtitleProfile(&dto.MediaSourceInfo{}, &s, []dto.SubtitleProfile{{Format: c.codec, Method: embed}, {Format: c.codec, Method: external}},
			c.method, support{extract: true}, c.container, c.protocol)
		if p.Method != c.want {
			t.Errorf("%+v: %s", c, p.Method)
		}
	}
}

// StreamBuilderManifestContainerTests
func TestManifestContainerDoesNotDirectPlay(t *testing.T) {
	t.Parallel()
	for container, want := range map[string]dto.PlayMethod{
		"hls": dto.PlayMethodTranscode, "hls,applehttp": dto.PlayMethodTranscode, "applehttp": dto.PlayMethodTranscode, "dash": dto.PlayMethodTranscode,
		"mp4": dto.PlayMethodDirectPlay,
	} {
		info, err := BestVideo(Options{
			ItemID:        dto.MustID("11D229B7-2D48-4B95-9F9B-49F6AB75E613"),
			MediaSourceID: "test-source",
			MediaSources: []*dto.MediaSourceInfo{{
				Id: "test-source", Path: "http://example.com/live/channel", Protocol: dto.MediaProtocolHttp, Container: container,
				SupportsDirectPlay: true, SupportsDirectStream: true, SupportsTranscoding: true, IsInfiniteStream: true, IsRemote: true,
				MediaStreams: []dto.MediaStream{
					{Type: dto.MediaStreamTypeVideo, Index: 0, Codec: "h264"},
					{Type: dto.MediaStreamTypeAudio, Index: 1, Codec: "aac"},
				},
			}},
			DeviceID: "test-deviceId",
			Profile: &dto.DeviceProfile{
				Name:                "Manifest aware client",
				DirectPlayProfiles:  []dto.DirectPlayProfile{{Type: dto.DlnaProfileTypeVideo, Container: "mp4,hls,applehttp,dash", VideoCodec: "h264", AudioCodec: "aac"}},
				TranscodingProfiles: []dto.TranscodingProfile{{Type: dto.DlnaProfileTypeVideo, Protocol: dto.MediaStreamProtocolHls, Container: "ts", VideoCodec: "h264", AudioCodec: "aac"}},
			},
			EnableDirectPlay: true, AllowAudioStreamCopy: true, AllowVideoStreamCopy: true,
		})
		if err != nil || info == nil {
			t.Fatal(info, err)
		}
		eq(t, container, info.PlayMethod, want)
	}
}

func TestInvalidInput(t *testing.T) {
	t.Parallel()
	bad := mediaOptions(t, "Chrome", "mp4-h264-aac-vtt-2600k")
	bad.Profile.CodecProfiles = []dto.CodecProfile{{Type: dto.CodecTypeVideoAudio, Conditions: []dto.ProfileCondition{{Property: dto.ProfileConditionValueVideoLevel, Value: "1"}}}}
	if _, err := BestVideo(bad); err == nil {
		t.Error("Videobedingung für Ton nicht gemeldet")
	}
	noSource := mediaOptions(t, "Chrome", "mp4-h264-aac-vtt-2600k")
	noSource.MediaSourceID, noSource.AudioStreamIndex = "", dto.P(1)
	if _, err := BestVideo(noSource); err == nil {
		t.Error("Spur ohne Quelle nicht gemeldet")
	}
	if _, err := BestVideo(Options{}); err == nil {
		t.Error("leere Angaben nicht gemeldet")
	}
	if _, err := FillSource(&dto.MediaSourceInfo{}, Request{ItemID: dto.NewID()}); err == nil {
		t.Error("fehlendes Profil nicht gemeldet")
	}
}
