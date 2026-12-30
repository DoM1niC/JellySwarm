package stream

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// legacyURL ist ToUrl_Original aus LegacyStreamInfo.cs (Fassung 10.6), mit der die neue verglichen wird.
func legacyURL(i *Info, baseURL, accessToken string) string {
	var list []string
	add := func(name, value string) {
		if value == "" || equal(name, "StartTimeTicks") && value == "0" || equal(name, "SubtitleStreamIndex") && value == "-1" ||
			equal(name, "Static") && equal(value, "false") {
			return
		}
		list = append(list, name+"="+strings.ReplaceAll(value, " ", "%20"))
	}
	number := func(name string, n *int) {
		if n != nil {
			add(name, strconv.Itoa(*n))
		}
	}
	flag := func(name string, b bool) {
		if b {
			add(name, "true")
		}
	}
	var src dto.MediaSourceInfo
	if i.MediaSource != nil {
		src = *i.MediaSource
	}
	add("DeviceProfileId", i.DeviceProfileID)
	add("DeviceId", i.DeviceID)
	add("MediaSourceId", src.Id)
	add("Static", strconv.FormatBool(i.IsDirectStream()))
	add("VideoCodec", strings.Join(i.VideoCodecs, ","))
	add("AudioCodec", strings.Join(i.AudioCodecs, ","))
	number("AudioStreamIndex", i.AudioStreamIndex)
	if i.AlwaysBurnInSubtitleWhenTranscoding || i.SubtitleDeliveryMethod != dto.SubtitleDeliveryMethodExternal {
		number("SubtitleStreamIndex", i.SubtitleStreamIndex)
	}
	number("VideoBitrate", i.VideoBitrate)
	number("AudioBitrate", i.AudioBitrate)
	number("AudioSampleRate", i.AudioSampleRate)
	if i.MaxFramerate != nil {
		add("MaxFramerate", formatFloat(float64(*i.MaxFramerate), 32))
	}
	number("MaxWidth", i.MaxWidth)
	number("MaxHeight", i.MaxHeight)
	hls := i.SubProtocol == dto.MediaStreamProtocolHls
	if hls {
		add("SegmentContainer", i.Container)
		number("SegmentLength", i.SegmentLength)
		number("MinSegments", i.MinSegments)
	} else {
		add("StartTimeTicks", strconv.FormatInt(i.StartPositionTicks, 10))
	}
	add("PlaySessionId", i.PlaySessionID)
	add("ApiKey", accessToken)
	add("LiveStreamId", src.LiveStreamId)
	if !i.IsDirectStream() {
		flag("RequireNonAnamorphic", i.RequireNonAnamorphic)
		number("TranscodingMaxAudioChannels", i.TranscodingMaxAudioChannels)
		flag("EnableSubtitlesInManifest", i.EnableSubtitlesInManifest)
		flag("EnableMpegtsM2TsMode", i.EnableMpegtsM2TsMode)
		flag("EstimateContentLength", i.EstimateContentLength)
		if i.TranscodeSeekInfo != dto.TranscodeSeekInfoAuto {
			add("TranscodeSeekInfo", string(i.TranscodeSeekInfo))
		}
		flag("CopyTimestamps", i.CopyTimestamps)
		add("RequireAvc", strconv.FormatBool(i.RequireAVC))
		add("EnableAudioVbrEncoding", strconv.FormatBool(i.EnableAudioVbrEncoding))
	}
	add("Tag", src.ETag)
	if i.SubtitleStreamIndex != nil {
		if i.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodEmbed {
			add("SubtitleCodec", strings.Join(i.SubtitleCodecs, ","))
		}
		if i.SubtitleDeliveryMethod != dto.SubtitleDeliveryMethodExternal {
			add("SubtitleMethod", string(i.SubtitleDeliveryMethod))
		}
	}
	for _, o := range i.StreamOptions {
		add(o.Name, strings.ReplaceAll(o.Value, " ", ""))
	}
	if !i.IsDirectStream() {
		add("TranscodeReasons", strings.ReplaceAll(i.TranscodeReasons.String(), ",", ", "))
	}

	kind, file := "/videos/", "/stream"
	if i.MediaType == dto.DlnaProfileTypeAudio {
		kind = "/audio/"
	}
	if hls {
		file = "/master.m3u8"
	} else if i.Container != "" {
		file += "." + i.Container
	}
	return strings.TrimRight(baseURL, "/") + kind + i.ItemID.Dashed() + file + "?" + strings.Join(list, "&")
}

func TestBlankURL(t *testing.T) {
	t.Parallel()
	for _, kind := range []dto.DlnaProfileType{dto.DlnaProfileTypeAudio, dto.DlnaProfileTypeVideo, dto.DlnaProfileTypePhoto} {
		i := newInfo()
		i.MediaType, i.DeviceProfile = kind, &dto.DeviceProfile{}
		if got, want := i.ToURL("/test/", "123", ""), legacyURL(i, "/test/", "123"); !equal(got, want) {
			t.Errorf("%s\n%s", got, want)
		}
	}
}

// TestFuzzyComparison füllt wie das Original alles mit Zufallswerten; Wahrheitswerte sind dort immer false,
// Zahlen mit „kein Wert“ bleiben ungesetzt.
func TestFuzzyComparison(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(298347823, 0))
	text := func() string {
		b := make([]byte, r.IntN(256))
		for n := range b {
			b[n] = byte(65 + r.IntN(32))
		}
		return string(b)
	}
	// Der letzte Wert kommt wie im Original nie vor.
	pick := func(values []string) string { return values[r.IntN(len(values)-1)] }
	i := newInfo()
	i.DeviceProfile = &dto.DeviceProfile{}
	for range 100000 {
		i.ItemID = dto.NewID()
		i.PlayMethod = dto.PlayMethod(pick(i.PlayMethod.Values()))
		i.Context = dto.EncodingContext(pick(i.Context.Values()))
		i.MediaType = dto.DlnaProfileType(pick(i.MediaType.Values()))
		i.SubProtocol = dto.MediaStreamProtocol(pick(i.SubProtocol.Values()))
		i.TranscodeSeekInfo = dto.TranscodeSeekInfo(pick(i.TranscodeSeekInfo.Values()))
		i.SubtitleDeliveryMethod = dto.SubtitleDeliveryMethod(pick(i.SubtitleDeliveryMethod.Values()))
		i.TranscodeReasons = 1 << r.IntN(27)
		i.StartPositionTicks = r.Int64()
		i.Container, i.DeviceProfileID, i.DeviceID, i.SubtitleFormat, i.PlaySessionID = text(), text(), text(), text(), text()
		if got, want := i.ToURL("/test/", "123", ""), legacyURL(i, "/test/", "123"); !equal(got, want) {
			t.Fatalf("%s\n%s", got, want)
		}
	}
}

func TestURLDetails(t *testing.T) {
	t.Parallel()
	i := newInfo()
	i.MediaType, i.SubProtocol, i.Container = dto.DlnaProfileTypeVideo, dto.MediaStreamProtocolHls, "ts"
	i.MaxFramerate, i.TranscodeReasons = dto.P(float32(23.976025)), ReasonVideoRotationNotSupported|ReasonDirectPlayError|ReasonAudioCodecNotSupported
	i.SubtitleStreamIndex, i.RequireNonAnamorphic = dto.P(-1), true
	i.SetOption("H264", "Profile", "high 10")
	i.SetOption("h264", "level", "41")
	i.SetOption("h264", "profile", "main 10")
	want := "/videos/00000000-0000-0000-0000-000000000000/master.m3u8?MaxFramerate=23.976025&SegmentContainer=ts&RequireNonAnamorphic=True" +
		"&RequireAvc=false&EnableAudioVbrEncoding=false&SubtitleMethod=Encode&H264-Profile=main10&h264-level=41" +
		"&TranscodeReasons=AudioCodecNotSupported,DirectPlayError,VideoRotationNotSupported&x=1"
	eq(t, "Adresse", i.ToURL("", "", "&x=1"), want)
}

func TestReasonNames(t *testing.T) {
	t.Parallel()
	for r, want := range map[Reasons]dto.TranscodeReason{
		ReasonContainerNotSupported: dto.TranscodeReasonContainerNotSupported, ReasonSecondaryAudioNotSupported: dto.TranscodeReasonSecondaryAudioNotSupported,
		ReasonVideoProfileNotSupported: dto.TranscodeReasonVideoProfileNotSupported, ReasonInterlacedVideoNotSupported: dto.TranscodeReasonInterlacedVideoNotSupported,
		ReasonAudioBitDepthNotSupported: dto.TranscodeReasonAudioBitDepthNotSupported, ReasonAudioBitrateNotSupported: dto.TranscodeReasonAudioBitrateNotSupported,
		ReasonDirectPlayError: dto.TranscodeReasonDirectPlayError, ReasonVideoRangeTypeNotSupported: dto.TranscodeReasonVideoRangeTypeNotSupported,
		ReasonVideoCodecTagNotSupported: dto.TranscodeReasonVideoCodecTagNotSupported, ReasonStreamCountExceedsLimit: dto.TranscodeReasonStreamCountExceedsLimit,
		ReasonVideoRotationNotSupported: dto.TranscodeReasonVideoRotationNotSupported,
	} {
		if l := r.List(); len(l) != 1 || l[0] != want {
			t.Errorf("%d: %v, erwartet %s", r, l, want)
		}
	}
	eq(t, "höchstes Bit", ReasonVideoRotationNotSupported, 1<<27)
}

func TestFormatFloat(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f    float64
		bits int
		want string
	}{
		{23.976025, 32, "23.976025"}, {59.94006, 32, "59.94006"}, {25, 32, "25"}, {0, 64, "0"}, {4.1, 64, "4.1"}, {153, 64, "153"}, {-99, 64, "-99"},
		{0.0001, 64, "0.0001"}, {0.00001, 64, "1E-05"}, {1.5e300, 64, "1.5E+300"}, {math.Inf(1), 64, "Infinity"},
	} {
		eq(t, c.want, formatFloat(c.f, c.bits), c.want)
	}
}
