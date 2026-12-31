package transcode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Portiert aus Jellyfin.Controller.Tests/MediaEncoding.

func want(t *testing.T, args, part string) {
	t.Helper()
	if !strings.Contains(args, part) {
		t.Errorf("%q fehlt in %s", part, args)
	}
}

func wantNot(t *testing.T, args, part string) {
	t.Helper()
	if strings.Contains(args, part) {
		t.Errorf("%q steht in %s", part, args)
	}
}

// videoState baut Video, Ton und die übrigen Ströme; sub ist die Stelle des gewählten Untertitels in extra, sonst -1.
func videoState(method dto.SubtitleDeliveryMethod, sub int, extra ...dto.MediaStream) *State {
	streams := append([]dto.MediaStream{{Index: 0, Type: dto.MediaStreamTypeVideo, Codec: "h264"},
		{Index: 1, Type: dto.MediaStreamTypeAudio, Codec: "aac"}}, extra...)
	src := &dto.MediaSourceInfo{Container: "mkv", MediaStreams: streams, Protocol: dto.MediaProtocolFile, Path: "/media/movie.mkv"}
	st := &State{Req: NewRequest(), MediaSource: src, MediaPath: src.Path, InputProtocol: src.Protocol, VideoStream: &streams[0],
		AudioStream: &streams[1], SubtitleDeliveryMethod: method, IsVideoRequest: true, IsInputVideo: true,
		VideoType: dto.VideoTypeVideoFile, OutputVideoCodec: "h264", OutputAudioCodec: "aac"}
	if sub >= 0 {
		st.SubtitleStream = &streams[2+sub]
	}
	return st
}

func subtitle(index int, codec, path string) dto.MediaStream {
	return dto.MediaStream{Index: index, Type: dto.MediaStreamTypeSubtitle, Codec: codec, IsExternal: path != "",
		SupportsExternalStream: path != "", Path: path}
}

func TestMapArgs(t *testing.T) {
	t.Parallel()
	const mks = "/media/movie.mks"
	embed := dto.SubtitleDeliveryMethodEmbed
	args := mapArgs(videoState(dto.SubtitleDeliveryMethodDrop, -1))
	want(t, args, "-map -0:s")
	wantNot(t, args, "-map 1:")
	args = mapArgs(videoState(embed, 0, subtitle(2, "srt", "")))
	want(t, args, "-map 0:2")
	wantNot(t, args, "-map 1:")
	want(t, mapArgs(videoState(embed, 1, subtitle(2, "srt", ""), subtitle(3, "ass", ""))), "-map 0:3")
	want(t, mapArgs(videoState(embed, 0, subtitle(2, "srt", "/media/movie.en.srt"))), "-map 1:0")
	// von zwei Dateien bekommt ffmpeg nur die gewählte, daher bleibt es bei 1:0
	want(t, mapArgs(videoState(embed, 1, subtitle(2, "srt", "/media/movie.en.srt"), subtitle(3, "srt", "/media/movie.fr.srt"))), "-map 1:0")
	want(t, mapArgs(videoState(embed, 0, subtitle(2, "subrip", mks), subtitle(3, "ass", mks))), "-map 1:0")
	want(t, mapArgs(videoState(embed, 1, subtitle(2, "subrip", mks), subtitle(3, "ass", mks), subtitle(4, "subrip", mks))), "-map 1:1")
}

func TestVobSubPath(t *testing.T) {
	t.Parallel()
	for _, m := range []dto.SubtitleDeliveryMethod{dto.SubtitleDeliveryMethodEmbed, dto.SubtitleDeliveryMethodEncode} {
		for _, idx := range []bool{true, false} {
			dir, file := t.TempDir(), "movie.sub"
			if idx {
				file = "movie.idx"
				if err := os.WriteFile(filepath.Join(dir, file), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h := newHelper(&fakeCaps{}, nil)
			h.exists = fileExists
			want(t, h.inputArgument(videoState(m, 0, subtitle(2, "dvdsub", filepath.Join(dir, "movie.sub")))), file)
		}
	}
}

func audioState(codec string, rate int, container string) *State {
	streams := []dto.MediaStream{{Type: dto.MediaStreamTypeAudio, Codec: "flac", SampleRate: dto.P(96000)}}
	r := NewRequest()
	r.AudioCodec, r.AudioSampleRate = codec, &rate
	return &State{Req: r, OutputContainer: container, OutputAudioCodec: codec, AudioStream: &streams[0], OutputFilePath: "/tmp/out",
		MediaPath: "/media/track.flac", InputProtocol: dto.MediaProtocolFile,
		MediaSource: &dto.MediaSourceInfo{Container: "flac", MediaStreams: streams, Path: "/media/track.flac", Protocol: dto.MediaProtocolFile}}
}

func TestProgressiveAudio(t *testing.T) {
	t.Parallel()
	h := newHelper(&fakeCaps{}, nil)
	for _, c := range []struct {
		codec     string
		rate, out string
	}{{"aac", "44100", "44100"}, {"aac", "48000", "48000"}, {"mp3", "22050", "22050"}, {"flac", "96000", "96000"},
		{"opus", "44100", "48000"}, {"opus", "22050", "24000"}, {"opus", "8000", "8000"}} {
		want(t, h.progressiveAudio(audioState(c.codec, *parseInt(c.rate), "")), "-ar "+c.out+" ")
	}
	for _, c := range []string{"wav", "flac", "mp3"} {
		wantNot(t, h.progressiveAudio(audioState("pcm_s16le", 48000, c)), "-f s16le")
	}
	want(t, h.progressiveAudio(audioState("pcm_s16le", 48000, "pcm")), "-f s16le")
	args := h.progressiveAudio(audioState("pcm_s16le", 48000, "wav"))
	wantNot(t, args, "-ar -")
	wantNot(t, args, "-ar  ")
	want(t, args, "-ar 48000")
}

func TestDownmix(t *testing.T) {
	t.Parallel()
	o := defaults()
	o.DownMixStereoAlgorithm, o.DownMixAudioBoost = dto.DownMixStereoAlgorithmsDave750, 1
	h := newHelper(&fakeCaps{}, o)
	st := audioState("aac", 48000, "")
	st.AudioStream.Channels, st.AudioStream.ChannelLayout, st.OutputAudioChannels = dto.P(6), "5.1", dto.P(2)
	pan := h.downMixFilter(st.AudioStream)
	want(t, pan, "pan=stereo")
	want(t, h.progressiveAudio(st), `-af "`+pan+`"`)
	args := h.progressiveVideoAudioArgs(st)
	wantNot(t, args, "-ac ")
	want(t, args, "pan=stereo")
	for _, n := range []int{1, 6} {
		st.OutputAudioChannels = &n
		args := h.progressiveVideoAudioArgs(st)
		want(t, args, "-ac "+itoa(n))
		wantNot(t, args, "pan=")
	}
	st.AudioStream.Channels, st.OutputAudioChannels = dto.P(2), dto.P(2)
	wantNot(t, h.progressiveAudio(st), "-af")
}

func TestAudioBitStream(t *testing.T) {
	t.Parallel()
	const noise, both, adts = ` -bsf:a noise=drop='lt(pts*tb\,63.063)'`, ` -bsf:a noise=drop='lt(pts*tb\,63.063)',aac_adtstoasc`,
		" -bsf:a aac_adtstoasc"
	const seek = int64(630_630_000)
	for i, c := range []struct {
		t                              JobType
		video, audio, source, input    string
		start                          int64
		version, segment, media, wants string
	}{
		{Hls, "libx264", "copy", "aac", "ts", seek, "5.0", "mp4", "ts", both},
		{Hls, "libx264", "copy", "aac", "ts", seek, "5.0", "mp4", "aac", both},
		{Hls, "libx264", "copy", "aac", "ts", seek, "5.0", "mp4", "hls", both},
		{Progressive, "libx264", "copy", "aac", "ts", seek, "5.0", "mp4", "ts", adts},
		{Hls, "copy", "copy", "aac", "ts", seek, "5.0", "mp4", "ts", adts},
		{Hls, "libx264", "aac", "aac", "ts", seek, "5.0", "mp4", "ts", adts},
		{Hls, "libx264", "copy", "aac", "wtv", seek, "5.0", "mp4", "ts", adts},
		{Hls, "libx264", "copy", "aac", "ts", 0, "5.0", "mp4", "ts", adts},
		{Hls, "libx264", "copy", "aac", "ts", seek, "4.4.6", "mp4", "ts", adts},
		{Hls, "libx264", "copy", "aac", "ts", seek, "5.0", "ts", "ts", noise},
		{Hls, "libx264", "copy", "aac", "ts", seek, "5.0", "mp4", "mkv", noise},
		{Hls, "libx264", "copy", "ac3", "ts", seek, "5.0", "mp4", "ts", noise},
		// Vorlauf vor Null nur bei neu kodiertem Ton in fMP4 von Anfang an
		{Hls, "libx264", "aac", "ac3", "mkv", 0, "5.0", "mp4", "mkv", ` -bsf:a noise=drop='lt(pts\,0)'`},
		{Hls, "copy", "aac", "aac", "ts", 0, "5.0", "mp4", "ts", ` -bsf:a noise=drop='lt(pts\,0)',aac_adtstoasc`},
		{Hls, "libx264", "aac", "ac3", "mkv", 0, "5.0", "ts", "mkv", ""},
		{Hls, "libx264", "aac", "ac3", "mkv", seek, "5.0", "mp4", "mkv", ""},
		{Hls, "libx264", "aac", "ac3", "mkv", 0, "4.4.6", "mp4", "mkv", ""},
	} {
		r := NewRequest()
		r.StartTimeTicks = &c.start
		st := &State{Req: r, Type: c.t, IsVideoRequest: true, OutputVideoCodec: c.video, OutputAudioCodec: c.audio, InputContainer: c.input,
			RunTimeTicks: dto.P(600 * dto.TicksPerSecond), AudioStream: &dto.MediaStream{Type: dto.MediaStreamTypeAudio, Codec: c.source}}
		if got := newHelper(&fakeCaps{version: ParseVersion(c.version)}, nil).audioBitStreamArgs(st, c.segment, c.media); got != c.wants {
			t.Errorf("Fall %d: %q statt %q", i, got, c.wants)
		}
	}
}

func doviState(codec, transfer string) *State {
	v := dto.MediaStream{Type: dto.MediaStreamTypeVideo, Codec: codec, Width: dto.P(1920), Height: dto.P(1080), BitDepth: dto.P(10),
		DvProfile: dto.P(10), DvBlSignalCompatibilityId: dto.P(1), RpuPresentFlag: dto.P(1), BlPresentFlag: dto.P(1), ColorSpace: "bt709",
		ColorPrimaries: "bt709", ColorTransfer: transfer}
	if codec == "hevc" {
		v.DvProfile, v.DvBlSignalCompatibilityId = dto.P(7), dto.P(6)
	}
	src := &dto.MediaSourceInfo{Container: "mkv", MediaStreams: []dto.MediaStream{v}}
	return &State{Req: NewRequest(), Type: Hls, MediaSource: src, VideoStream: &src.MediaStreams[0], OutputVideoCodec: "copy",
		IsVideoRequest: true, IsInputVideo: true, VideoType: dto.VideoTypeVideoFile}
}

func doviHelper(removal bool) *EncodingHelper {
	return newHelper(&fakeCaps{bsf: removal, filters: []string{"tonemapx"}, version: ver(8, 1)}, nil)
}

func TestInvalidDovi(t *testing.T) {
	t.Parallel()
	for transfer, tonemap := range map[string]bool{"": false, "bt709": false, "unknown": false, "bt2020-10": false, "smpte2084": true,
		"arib-std-b67": true} {
		st := doviState("hevc", transfer)
		if got := rangeType(st.VideoStream); got != dto.VideoRangeTypeDOVIInvalid {
			t.Errorf("%s: %s", transfer, got)
		}
		c := doviHelper(true).newChain(st, "libx264")
		c.software()
		args := strings.Join(c.main, ",")
		if strings.Contains(args, "tonemapx=") != tonemap {
			t.Errorf("%s: %s", transfer, args)
		}
		if tonemap {
			want(t, args, "color_trc="+transfer)
		} else {
			want(t, args, "color_trc=bt709")
		}
	}
	for transfer, pq := range map[string]bool{"": false, "bt709": false, "arib-std-b67": false, "smpte2084": true, "SMPTE2084": true} {
		v := doviState("hevc", transfer).VideoStream
		if !isDovi(v) || isDoviWithHdr10Bl(v) != pq {
			t.Errorf("%s: %v %v", transfer, isDovi(v), isDoviWithHdr10Bl(v))
		}
	}
	for _, codec := range []string{"hevc", "av1"} {
		for _, transfer := range []string{"", "bt709", "smpte2084", "arib-std-b67"} {
			for ranges, remove := range map[string]bool{"": false, "SDR": false, "HDR10": false, "DOVIWithEL": false, "DOVI": true, "SDR,DOVI": true} {
				st := doviState(codec, transfer)
				st.Req.VideoRangeType = ranges
				h := doviHelper(true)
				if h.doviRemoved(st) != remove || doviHelper(false).doviRemoved(st) {
					t.Errorf("%s %s %s: doviRemoved", codec, transfer, ranges)
				}
				got, exp := h.bitStreamArgs(st, st.VideoStream), codec+"_metadata=remove_dovi=1"
				if remove && !strings.Contains(got, exp) || !remove && got != map[string]string{"hevc": "-bsf:v hevc_mp4toannexb"}[codec] {
					t.Errorf("%s %s %s: %q", codec, transfer, ranges, got)
				}
			}
		}
		for ranges, without := range map[string]bool{"": true, "HDR10": true, "DOVI": false, "SDR,DOVI": false} {
			for _, transfer := range []string{"bt709", "smpte2084"} {
				st := doviState(codec, transfer)
				st.Req.VideoRangeType = ranges
				if !doviHelper(true).canCopyVideo(st, st.VideoStream) || doviHelper(false).canCopyVideo(st, st.VideoStream) != without {
					t.Errorf("%s %s %s: canCopyVideo", codec, transfer, ranges)
				}
			}
		}
	}
	st := doviState("hevc", "smpte2084")
	st.VideoStream.ColorSpace, st.VideoStream.ColorPrimaries, st.Req.VideoRangeType = "bt2020nc", "bt2020", "DOVIWithEL"
	if h := doviHelper(true); h.doviRemoved(st) || h.bitStreamArgs(st, st.VideoStream) != "-bsf:v hevc_mp4toannexb" {
		t.Error("gültiges Dolby Vision verliert seine Metadaten")
	}
}

func TestInferAudioCodec(t *testing.T) {
	t.Parallel()
	for in, out := range map[string]string{"m3u8": "aac", "mpd": "aac", "wtv": "aac", "": "aac", "mp4": "aac", "mkv": "aac", "webm": "opus",
		"ts": "mp3", "flac": "flac", "opus": "opus", "ac3": "ac3"} {
		if got := inferAudioCodec(in); got != out {
			t.Errorf("%s: %s statt %s", in, got, out)
		}
	}
}

// Welches Gerät QSV und VAAPI öffnen, hängt davon ab, ob es den eingestellten Pfad gibt.
func TestDevicePath(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		hw     dto.HardwareAccelerationType
		qsv    string
		exists bool
		want   string
	}{
		{dto.HardwareAccelerationTypeQsv, "/dev/dri/renderD129", true, "-init_hw_device vaapi=va:/dev/dri/renderD129,driver=iHD -init_hw_device qsv=qs@va"},
		{dto.HardwareAccelerationTypeQsv, "", true, "-init_hw_device vaapi=va:,vendor_id=0x8086,driver=iHD -init_hw_device qsv=qs@va"},
		{dto.HardwareAccelerationTypeVaapi, "", true, "-init_hw_device vaapi=va:/dev/dri/renderD128,driver=iHD"},
		{dto.HardwareAccelerationTypeVaapi, "", false, "-init_hw_device vaapi=va:,driver=iHD"},
	} {
		o := defaults()
		o.HardwareAccelerationType, o.QsvDevice, o.HardwareDecodingCodecs = c.hw, c.qsv, []string{"h264"}
		h := newHelper(&fakeCaps{all: true, version: ver(8, 1), device: VaapiDevice{IntelIHD: true}}, o)
		h.exists = func(string) bool { return c.exists }
		st := videoState(dto.SubtitleDeliveryMethodDrop, -1)
		st.OutputFilePath = "/t/x.mp4"
		want(t, h.progressiveVideo(st), c.want)
	}
}

// Jellyfin.MediaEncoding.Tests/EncoderValidatorTests
func TestFFmpegVersion(t *testing.T) {
	t.Parallel()
	for file, v := range map[string]Version{"FFmpegV701Output": ver(7, 0, 1), "FFmpegV611Output": ver(6, 1, 1), "FFmpegV60Output": ver(6, 0),
		"FFmpegV512Output": ver(5, 1, 2), "FFmpegV44Output": ver(4, 4), "FFmpegV432Output": ver(4, 3, 2),
		"FFmpegGitUnknownOutput2": ver(4, 4), "FFmpegGitWithoutLibpostprocOutput": ver(4, 4), "FFmpegGitUnknownOutput": {}} {
		b, err := os.ReadFile("testdata/version/" + file + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := parseFFmpegVersion(string(b)); got != v || ok != (v != Version{}) {
			t.Errorf("%s: %v %v statt %v", file, got, ok, v)
		}
	}
}

// Jellyfin.Extensions.Tests/StringExtensionsTests, dazu der Rückweg
func TestEscape(t *testing.T) {
	t.Parallel()
	for in, out := range map[string]string{"": "", "/media/movies/Film.mkv": "/media/movies/Film.mkv",
		`C:\media\movies\Film.mkv`: `C:\media\movies\Film.mkv`, `/media/a"b.mkv`: `/media/a\"b.mkv`, `/media/a\"b.mkv`: `/media/a\\\"b.mkv`,
		`/media/a\\"b.mkv`: `/media/a\\\\\"b.mkv`, `/media/a\b"c.mkv`: `/media/a\b\"c.mkv`, `/media/trailing\`: `/media/trailing\\`,
		`/media/evil\" -f lavfi -i sine .mkv`: `/media/evil\\\" -f lavfi -i sine .mkv`} {
		if got := esc(in); got != out {
			t.Errorf("%s: %s statt %s", in, got, out)
		}
	}
	for _, in := range []string{"", " ", `a b`, `"`, `\`, `\\" -y /etc/passwd`, "ä\xff\xfe", "a\nb", `""`, `'x'`, `a\" "b`} {
		if got := SplitArgs("-i " + quote(in) + " -y " + quote(in+`\`)); len(got) != 4 || got[1] != in || got[3] != in+`\` {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func FuzzQuote(f *testing.F) {
	f.Add(`a" -f lavfi \`)
	f.Fuzz(func(t *testing.T, s string) {
		s = strings.ReplaceAll(s, "\x00", "")
		if got := SplitArgs("x " + quote(s) + " y"); len(got) != 3 || got[1] != s {
			t.Errorf("%q: %q", s, got)
		}
	})
}
