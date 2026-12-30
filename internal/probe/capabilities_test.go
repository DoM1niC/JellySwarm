package probe

import (
	"slices"
	"testing"
)

const libs44 = `
libavutil      56. 70.100 / 56. 70.100
libavcodec     58.134.100 / 58.134.100
libavformat    58. 76.100 / 58. 76.100
libavdevice    58. 13.100 / 58. 13.100
libavfilter     7.110.100 /  7.110.100
libswscale      5.  9.100 /  5.  9.100
libswresample   3.  9.100 /  3.  9.100
libpostproc    55.  9.100 / 55.  9.100`

const libs2026 = `
libavutil      60. 26.102 / 60. 26.102
libavcodec     62. 28.102 / 62. 28.102
libavformat    62. 12.102 / 62. 12.102
libavdevice    62.  3.102 / 62.  3.102
libavfilter    11. 14.102 / 11. 14.102
libswscale      9.  5.102 /  9.  5.102
libswresample   6.  3.102 /  6.  3.102`

const libsOld = `
libavutil      56.  9.100 / 56.  9.100
libavcodec     58. 14.100 / 58. 14.100
libavformat    58. 10.100 / 58. 10.100
libavdevice    58.  2.100 / 58.  2.100
libavfilter     7. 13.100 /  7. 13.100
libswscale      5.  0.102 /  5.  0.102
libswresample   3.  0.101 /  3.  0.101
libpostproc    55.  0.100 / 55.  0.100`

// EncoderValidatorTests
func TestVersion(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		out   string
		want  Version
		valid bool
	}{
		{"ffmpeg version 7.0.1-Jellyfin Copyright (c) 2000-2024 the FFmpeg developers", Version{7, 0, 1}, true},
		{"ffmpeg version n6.1.1-16-g33efa50fa4-20240317 Copyright (c) 2000-2023 the FFmpeg developers", Version{6, 1, 1}, true},
		{"ffmpeg version 6.0-Jellyfin Copyright (c) 2000-2023 the FFmpeg developers", Version{6, 0}, true},
		{"ffmpeg version 5.1.2-Jellyfin Copyright (c) 2000-2022 the FFmpeg developers", Version{5, 1, 2}, true},
		{"ffmpeg version 4.4-Jellyfin Copyright (c) 2000-2021 the FFmpeg developers" + libs44, Version{4, 4}, true},
		{"ffmpeg version n4.3.2-Jellyfin Copyright (c) 2000-2021 the FFmpeg developers", Version{4, 3, 2}, false},
		{"ffmpeg version N-g01fc3034ee-20240317 Copyright (c) 2000-2023 the FFmpeg developers" + libs44, Version{4, 4}, true},
		{"ffmpeg version N-122128-gdeadbeef Copyright (c) 2000-2026 the FFmpeg developers" + libs2026, Version{4, 4}, true},
		{"ffmpeg version N-45325-gb173e0353-static https://johnvansickle.com/ffmpeg/" + libsOld, nil, false},
		{"avconv version 11, Copyright (c) 2000-2014 the Libav developers" + libs2026, nil, false},
	} {
		v, err := CheckVersion(c.out)
		if !slices.Equal(v, c.want) || (err == nil) != c.valid {
			t.Errorf("%.60s: %v, %v", c.out, v, err)
		}
	}
	if (Version{5, 1, 6}).AtLeast(5, 2) || !(Version{5, 1, 6}).AtLeast(5, 1) || (Version)(nil).AtLeast(1) {
		t.Error("AtLeast")
	}
}

func TestFFprobePath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"ffmpeg":                             "ffprobe",
		"/usr/lib/jellyfin-ffmpeg/ffmpeg":    "/usr/lib/jellyfin-ffmpeg/ffprobe",
		`C:\Program Files\ffmpeg\ffmpeg.exe`: `C:\Program Files\ffmpeg\ffprobe.exe`,
		"/opt/ffmpeg-7.1/bin/ffmpeg":         "/opt/ffmpeg-7.1/bin/ffprobe",
	} {
		if got := FFprobePath(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	c, err := Validate(t.Context(), nil, "ffmpeg", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Version.AtLeast(4, 4) || !c.SupportsEncoder("LIBX264") || !c.SupportsDecoder("h264") || !c.CanEncodeToAudioCodec("opus") || c.SupportsDecoder("gibtsnicht") {
		t.Errorf("%v %v %v", c.Version, c.Encoders(), c.Decoders())
	}
	if _, err := Validate(t.Context(), nil, "/gibt/es/nicht", "", ""); err == nil {
		t.Error("fehlendes Programm muss ein Fehler sein")
	}
}
