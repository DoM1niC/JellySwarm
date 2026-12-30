package stream

import (
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Fälle aus MediaStreamVideoRangeTests.cs.

func dovi(profile, compat int, space, transfer, primaries string, hdr10Plus bool) *dto.MediaStream {
	return &dto.MediaStream{Type: video, DvProfile: &profile, DvBlSignalCompatibilityId: &compat, RpuPresentFlag: dto.P(1), BlPresentFlag: dto.P(1),
		ColorSpace: space, ColorTransfer: transfer, ColorPrimaries: primaries, Hdr10PlusPresentFlag: &hdr10Plus}
}

func checkRange(t *testing.T, s *dto.MediaStream, wantRange dto.VideoRange, wantType dto.VideoRangeType) {
	t.Helper()
	if r, k := VideoRange(s); r != wantRange || k != wantType {
		t.Errorf("Profil %d.%d %q/%q/%q: %s/%s, erwartet %s/%s", dto.V(s.DvProfile), dto.V(s.DvBlSignalCompatibilityId),
			s.ColorSpace, s.ColorTransfer, s.ColorPrimaries, r, k, wantRange, wantType)
	}
}

func TestVideoRange(t *testing.T) {
	t.Parallel()
	const sdr, hdr = dto.VideoRangeSDR, dto.VideoRangeHDR
	for _, c := range []struct {
		profile, compat int
		transfer        string
		hdr10Plus       bool
		want            dto.VideoRangeType
	}{
		{7, 6, "smpte2084", false, dto.VideoRangeTypeDOVIWithEL},
		{7, 6, "smpte2084", true, dto.VideoRangeTypeDOVIWithELHDR10Plus},
		{8, 1, "smpte2084", false, dto.VideoRangeTypeDOVIWithHDR10},
		{8, 1, "smpte2084", true, dto.VideoRangeTypeDOVIWithHDR10Plus},
		{8, 4, "arib-std-b67", false, dto.VideoRangeTypeDOVIWithHLG},
		{10, 1, "smpte2084", false, dto.VideoRangeTypeDOVIWithHDR10},
		{10, 1, "smpte2084", true, dto.VideoRangeTypeDOVIWithHDR10Plus},
		{10, 4, "arib-std-b67", false, dto.VideoRangeTypeDOVIWithHLG},
		{8, 1, "SMPTE2084", false, dto.VideoRangeTypeDOVIWithHDR10},
		{8, 4, "ARIB-STD-B67", false, dto.VideoRangeTypeDOVIWithHLG},
	} {
		checkRange(t, dovi(c.profile, c.compat, "BT2020NC", c.transfer, "BT2020", c.hdr10Plus), hdr, c.want)
	}

	// Falsche Farbangaben: ungültig, HDR nur nach der Grundebene.
	for _, c := range []struct {
		space, transfer, primaries string
		want                       dto.VideoRange
	}{
		{"bt709", "bt709", "bt709", sdr},
		{"bt2020nc", "bt709", "bt2020", sdr},
		{"bt2020nc", "", "bt2020", sdr}, // null und ""
		{"bt2020nc", "unknown", "bt2020", sdr},
		{"bt2020nc", "bt2020-10", "bt2020", sdr},
		{"", "", "", sdr},
		{"bt709", "smpte2084", "bt2020", hdr},
		{"bt2020nc", "smpte2084", "bt709", hdr},
		{"", "smpte2084", "bt2020", hdr},
		{"bt2020nc", "smpte2084", "", hdr},
		{"bt709", "arib-std-b67", "bt2020", hdr},
		{"bt2020nc", "arib-std-b67", "bt709", hdr},
		{"", "arib-std-b67", "bt2020", hdr},
		{"bt2020nc", "arib-std-b67", "", hdr},
	} {
		for _, p := range [][2]int{{7, 6}, {8, 1}, {8, 4}, {10, 1}, {10, 4}} {
			for _, plus := range []bool{false, true} {
				checkRange(t, dovi(p[0], p[1], c.space, c.transfer, c.primaries, plus), c.want, dto.VideoRangeTypeDOVIInvalid)
			}
		}
	}
	for _, c := range []struct {
		profile, compat int
		transfer        string
	}{{7, 6, "arib-std-b67"}, {8, 1, "arib-std-b67"}, {8, 4, "smpte2084"}, {10, 1, "arib-std-b67"}, {10, 4, "smpte2084"}} {
		checkRange(t, dovi(c.profile, c.compat, "bt2020nc", c.transfer, "bt2020", true), hdr, dto.VideoRangeTypeDOVIInvalid)
	}

	checkRange(t, dovi(5, 0, "bt709", "", "bt709", false), hdr, dto.VideoRangeTypeDOVI)
	checkRange(t, dovi(10, 0, "bt709", "", "bt709", false), hdr, dto.VideoRangeTypeDOVI)
	checkRange(t, dovi(8, 2, "bt709", "bt709", "bt709", false), sdr, dto.VideoRangeTypeDOVIWithSDR)
	checkRange(t, dovi(10, 2, "bt709", "bt709", "bt709", false), sdr, dto.VideoRangeTypeDOVIWithSDR)

	checkRange(t, dovi(8, 6, "bt2020nc", "", "bt2020", false), sdr, dto.VideoRangeTypeDOVIInvalid)
	checkRange(t, dovi(8, 6, "bt2020nc", "bt709", "bt2020", false), sdr, dto.VideoRangeTypeDOVIInvalid)
	checkRange(t, dovi(8, 6, "bt2020nc", "smpte2084", "bt2020", false), hdr, dto.VideoRangeTypeDOVIInvalid)
	checkRange(t, dovi(10, 6, "bt2020nc", "", "bt2020", false), sdr, dto.VideoRangeTypeDOVIInvalid)
	checkRange(t, dovi(10, 6, "bt2020nc", "arib-std-b67", "bt2020", false), hdr, dto.VideoRangeTypeDOVIInvalid)

	for _, c := range []struct {
		transfer string
		plus     bool
		r        dto.VideoRange
		k        dto.VideoRangeType
	}{
		{"bt709", false, sdr, dto.VideoRangeTypeSDR},
		{"", false, sdr, dto.VideoRangeTypeSDR},
		{"smpte2084", false, hdr, dto.VideoRangeTypeHDR10},
		{"smpte2084", true, hdr, dto.VideoRangeTypeHDR10Plus},
		{"arib-std-b67", false, hdr, dto.VideoRangeTypeHLG},
	} {
		s := &dto.MediaStream{Type: video, ColorTransfer: c.transfer, Hdr10PlusPresentFlag: &c.plus}
		checkRange(t, s, c.r, c.k)
		s.Type = audio
		checkRange(t, s, dto.VideoRangeUnknown, dto.VideoRangeTypeUnknown)
	}
}

func TestNormalizeResolution(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                  string
		input                 *int
		output                int
		width, height         *int
		fps                   *float32
		wantWidth, wantHeight *int
	}{
		{"kleinere Bitrate", dto.P(10_000_000), 5_000_000, nil, nil, nil, dto.P(1280), nil},
		{"gleiche Bitrate", dto.P(5_000_000), 5_000_000, dto.P(1920), dto.P(1080), nil, dto.P(1920), dto.P(1080)},
		{"Grenze des Clients ist kleiner", dto.P(10_000_000), 5_000_000, dto.P(640), dto.P(360), nil, dto.P(640), dto.P(360)},
		{"Höhe entfällt mit der Breite", dto.P(10_000_000), 5_000_000, dto.P(1920), dto.P(1080), nil, dto.P(1280), nil},
		{"60 Bilder/s", nil, 8_000_000, nil, nil, dto.P(float32(60)), dto.P(1280), nil},
		{"15 Bilder/s", nil, 5_000_000, nil, nil, dto.P(float32(15)), dto.P(1920), nil},
		{"mehr als die Tabelle", nil, 60_000_000, dto.P(7680), dto.P(4320), nil, dto.P(7680), dto.P(4320)},
	} {
		w, h := NormalizeResolution(c.input, c.output, c.output, c.width, c.height, c.fps)
		eqPtr(t, c.name+": Breite", w, c.wantWidth)
		eqPtr(t, c.name+": Höhe", h, c.wantHeight)
	}
}
