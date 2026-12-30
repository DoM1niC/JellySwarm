package probe

import (
	"encoding/json"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// MediaStreamTests.Get_DisplayTitle_should_return_valid_title
func TestDisplayTitle(t *testing.T) {
	t.Parallel()
	sub, audio := dto.MediaStreamTypeSubtitle, dto.MediaStreamTypeAudio
	for want, s := range map[string]dto.MediaStream{
		"English - Und - ASS":              {Type: sub, Title: "English", Codec: "ASS"},
		"English - Und":                    {Type: sub, Title: "English"},
		"English":                          {Type: sub, Title: "English", Language: "EN"},
		"English - Default - Forced - SRT": {Type: sub, Title: "English", Language: "EN", IsForced: true, IsDefault: true, Codec: "SRT"},
		"Title - EN - Default - Forced - SRT - External": {Type: sub, Title: "Title", Language: "EN", IsForced: true, IsDefault: true, Codec: "SRT", IsExternal: true},
		"Und": {Type: sub},
		"Title - EN - Hearing Impaired - Default - Forced - SRT": {Type: sub, Title: "Title", Language: "EN", IsForced: true, IsDefault: true, IsHearingImpaired: true, Codec: "SRT"},
		"Title - AAC - Default - External":                       {Type: audio, Title: "Title", IsDefault: true, Codec: "AAC", IsExternal: true},
		"Chinese (Simplified) - SRT":                             {Type: sub, Language: "zh-CN", LocalizedLanguage: "Chinese (Simplified)", Codec: "SRT"},
		"Japanese - AAC - Stereo":                                {Type: audio, Language: "jpn", LocalizedLanguage: "Japanese", Codec: "AAC", ChannelLayout: "stereo"},
		"Eng - ASS":                                              {Type: sub, Language: "eng", Codec: "ASS"},
		// eigene Fälle
		"Dolby Digital+ - 6 ch - Original": {Type: audio, Language: "und", Codec: "eac3", Channels: dto.P(6), IsOriginal: true},
		"DTS-HD MA - 5.1":                  {Type: audio, Profile: "DTS-HD MA", Codec: "dts", ChannelLayout: "5.1"},
		"4K HEVC Dolby Vision Profile 8.1 (HDR10)": {Type: dto.MediaStreamTypeVideo, Codec: "hevc", Width: dto.P(3840), Height: dto.P(1600), DvProfile: dto.P(8),
			RpuPresentFlag: dto.P(1), BlPresentFlag: dto.P(1), DvBlSignalCompatibilityId: dto.P(1)},
		"1080i H264 SDR": {Type: dto.MediaStreamTypeVideo, Codec: "h264", Width: dto.P(1920), Height: dto.P(1080), IsInterlaced: true},
	} {
		Finish(&s, Texts{})
		if s.DisplayTitle != want {
			t.Errorf("%q statt %q", s.DisplayTitle, want)
		}
	}
}

func TestFinishTexts(t *testing.T) {
	t.Parallel()
	texts := Texts{Default: "Standard", External: "Extern", Forced: "Erzwungen", HearingImpaired: "Hörgeschädigt", Original: "Original", Undefined: "Unbekannt",
		Language: func(c string) string { return map[string]string{"ger": "Deutsch"}[c] }}
	s := dto.MediaStream{Type: dto.MediaStreamTypeSubtitle, Language: "ger", IsForced: true, IsExternal: true, Codec: "subrip"}
	Finish(&s, texts)
	Finish(&s, texts)
	if s.DisplayTitle != "Deutsch - Erzwungen - SUBRIP - Extern" || !s.IsTextSubtitleStream || !s.SupportsExternalStream || s.LocalizedHearingImpaired != "Hörgeschädigt" {
		t.Errorf("%+v", s)
	}
	v := dto.MediaStream{Type: dto.MediaStreamTypeVideo, AverageFrameRate: dto.P(float64(float32(24000) / 1001)), RealFrameRate: dto.P(90000.0)}
	Finish(&v, texts)
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"ReferenceFrameRate":23.976025,`) || v.LocalizedDefault != "" {
		t.Errorf("%s", b)
	}
	v.AverageFrameRate = dto.P(1000.0)
	Finish(&v, texts)
	if *v.ReferenceFrameRate != 90000 {
		t.Errorf("%v", *v.ReferenceFrameRate)
	}
}

// MediaStreamTests.GetResolutionText_Valid
func TestResolutionText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		w, h       int
		interlaced bool
		want       string
	}{
		{256, 144, false, "144p"}, {256, 144, true, "144i"}, {426, 240, false, "240p"}, {426, 240, true, "240i"}, {640, 360, false, "360p"}, {640, 360, true, "360i"},
		{854, 480, false, "480p"}, {854, 480, true, "480i"}, {960, 540, false, "540p"}, {960, 540, true, "540i"}, {1024, 576, false, "576p"}, {1024, 576, true, "576i"},
		{1280, 720, false, "720p"}, {1280, 720, true, "720i"}, {2560, 1080, false, "1080p"}, {2560, 1080, true, "1080i"}, {4096, 3072, false, "4K"}, {8192, 6144, false, "8K"},
		{512, 384, false, "384p"}, {576, 336, false, "360p"}, {576, 336, true, "360i"}, {624, 352, false, "360p"}, {640, 352, false, "360p"}, {640, 480, false, "480p"},
		{704, 396, false, "404p"}, {720, 404, false, "404p"}, {720, 480, false, "480p"}, {720, 576, false, "576p"}, {768, 576, false, "576p"}, {960, 544, false, "540p"},
		{960, 544, true, "540i"}, {960, 720, false, "720p"}, {1280, 528, false, "720p"}, {1280, 532, false, "720p"}, {1280, 534, false, "720p"}, {1280, 536, false, "720p"},
		{1280, 544, false, "720p"}, {1280, 690, false, "720p"}, {1280, 694, false, "720p"}, {1280, 696, false, "720p"}, {1280, 716, false, "720p"}, {1280, 718, false, "720p"},
		{1920, 1080, false, "1080p"}, {1440, 1070, false, "1080p"}, {1440, 1072, false, "1080p"}, {1440, 1080, false, "1080p"}, {1440, 1440, false, "1080p"},
		{1912, 792, false, "1080p"}, {1916, 1076, false, "1080p"}, {1918, 1080, false, "1080p"}, {1920, 796, false, "1080p"}, {1920, 800, false, "1080p"},
		{1920, 802, false, "1080p"}, {1920, 804, false, "1080p"}, {1920, 808, false, "1080p"}, {1920, 816, false, "1080p"}, {1920, 856, false, "1080p"},
		{1920, 960, false, "1080p"}, {1920, 1024, false, "1080p"}, {1920, 1040, false, "1080p"}, {1920, 1070, false, "1080p"}, {1920, 1072, false, "1080p"},
		{1920, 1440, false, "1080p"}, {3840, 1600, false, "4K"}, {3840, 1606, false, "4K"}, {3840, 1608, false, "4K"}, {3840, 2160, false, "4K"}, {4090, 3070, false, "4K"},
		{7680, 4320, false, "8K"}, {8190, 6140, false, "8K"}, {9000, 100, false, ""},
	} {
		if got := resolutionText(&dto.MediaStream{Width: &c.w, Height: &c.h, IsInterlaced: c.interlaced}); got != c.want {
			t.Errorf("%dx%d: %q statt %q", c.w, c.h, got, c.want)
		}
	}
	if resolutionText(&dto.MediaStream{Width: dto.P(0)}) != "" || resolutionText(&dto.MediaStream{Height: dto.P(0)}) != "" {
		t.Error("ohne Bildgröße kein Text")
	}
}

func TestVideoRange(t *testing.T) {
	t.Parallel()
	dovi := func(profile, compat int, transfer string, plus bool) dto.MediaStream {
		return dto.MediaStream{Type: dto.MediaStreamTypeVideo, DvProfile: &profile, DvBlSignalCompatibilityId: &compat, RpuPresentFlag: dto.P(1), BlPresentFlag: dto.P(1),
			ColorTransfer: transfer, ColorSpace: "bt2020nc", ColorPrimaries: "bt2020", Hdr10PlusPresentFlag: &plus}
	}
	for i, c := range []struct {
		s dto.MediaStream
		r dto.VideoRange
		t dto.VideoRangeType
	}{
		{dto.MediaStream{Type: dto.MediaStreamTypeAudio}, dto.VideoRangeUnknown, dto.VideoRangeTypeUnknown},
		{dto.MediaStream{Type: dto.MediaStreamTypeVideo}, dto.VideoRangeSDR, dto.VideoRangeTypeSDR},
		{dto.MediaStream{Type: dto.MediaStreamTypeVideo, ColorTransfer: "smpte2084"}, dto.VideoRangeHDR, dto.VideoRangeTypeHDR10},
		{dto.MediaStream{Type: dto.MediaStreamTypeVideo, ColorTransfer: "smpte2084", Hdr10PlusPresentFlag: dto.P(true)}, dto.VideoRangeHDR, dto.VideoRangeTypeHDR10Plus},
		{dto.MediaStream{Type: dto.MediaStreamTypeVideo, ColorTransfer: "arib-std-b67"}, dto.VideoRangeHDR, dto.VideoRangeTypeHLG},
		{dovi(5, 0, "", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVI},
		{dovi(8, 1, "smpte2084", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithHDR10},
		{dovi(8, 1, "smpte2084", true), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithHDR10Plus},
		{dovi(8, 1, "bt709", false), dto.VideoRangeSDR, dto.VideoRangeTypeDOVIInvalid},
		{dovi(8, 4, "arib-std-b67", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithHLG},
		{dovi(8, 2, "bt709", false), dto.VideoRangeSDR, dto.VideoRangeTypeDOVIWithSDR},
		{dovi(8, 6, "smpte2084", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIInvalid},
		{dovi(7, 6, "smpte2084", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithEL},
		{dovi(7, 6, "smpte2084", true), dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithELHDR10Plus},
		{dovi(10, 0, "", false), dto.VideoRangeHDR, dto.VideoRangeTypeDOVI},
		{dovi(4, 1, "smpte2084", false), dto.VideoRangeHDR, dto.VideoRangeTypeHDR10},
		{dto.MediaStream{Type: dto.MediaStreamTypeVideo, CodecTag: "dvh1", ColorTransfer: "smpte2084"}, dto.VideoRangeSDR, dto.VideoRangeTypeSDR},
	} {
		if r, typ := VideoColorRange(&c.s); r != c.r || typ != c.t {
			t.Errorf("%d: %s/%s statt %s/%s", i, r, typ, c.r, c.t)
		}
	}
}

func TestSubtitleFormats(t *testing.T) {
	t.Parallel()
	for codec, want := range map[string][3]bool{ // Text, PGS, VobSub
		"subrip": {true}, "ass": {true}, "microdvd": {true}, "PGSSUB": {false, true}, "sup": {false, true}, "DVDSUB": {false, false, true},
		"vobsub": {false, false, true}, "sub": {}, "DVBSUB": {}, "DVBTXT": {true},
	} {
		if got := [3]bool{IsTextFormat(codec), IsPgsFormat(codec), IsVobSubFormat(codec)}; got != want {
			t.Errorf("%s: %v", codec, got)
		}
	}
	s := dto.MediaStream{Type: dto.MediaStreamTypeSubtitle, Codec: "subrip"}
	if !SupportsSubtitleConversionTo(&s, "vtt") || SupportsSubtitleConversionTo(&s, "ass") {
		t.Error("Umwandlung")
	}
}
