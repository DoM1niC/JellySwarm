package stream

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Eigenschaften, die das Original aus den Feldern von MediaStream und MediaSourceInfo berechnet.

func videoStream(s *dto.MediaSourceInfo) *dto.MediaStream {
	return findStream(s, func(x *dto.MediaStream) bool { return x.Type == dto.MediaStreamTypeVideo })
}

func findStream(s *dto.MediaSourceInfo, ok func(*dto.MediaStream) bool) *dto.MediaStream {
	for i := range s.MediaStreams {
		if x := &s.MediaStreams[i]; ok(x) {
			return x
		}
	}
	return nil
}

// filterStreams liefert Zeiger auf alle passenden Spuren der Quelle.
func filterStreams(s *dto.MediaSourceInfo, kind dto.MediaStreamType, ok func(*dto.MediaStream) bool) []*dto.MediaStream {
	var l []*dto.MediaStream
	for i := range s.MediaStreams {
		if x := &s.MediaStreams[i]; def(x.Type) == kind && ok(x) {
			l = append(l, x)
		}
	}
	return l
}

func mediaStream(s *dto.MediaSourceInfo, kind dto.MediaStreamType, index int) *dto.MediaStream {
	return findStream(s, func(x *dto.MediaStream) bool { return x.Type == kind && x.Index == index })
}

// defaultAudio liefert die gewünschte Tonspur, sonst die mit Standard-Kennzeichen, sonst die erste.
func defaultAudio(s *dto.MediaSourceInfo, index *int) *dto.MediaStream {
	if index != nil && *index != -1 {
		if x := mediaStream(s, dto.MediaStreamTypeAudio, *index); x != nil {
			return x
		}
	}
	if x := findStream(s, func(x *dto.MediaStream) bool { return x.Type == dto.MediaStreamTypeAudio && x.IsDefault }); x != nil {
		return x
	}
	return findStream(s, func(x *dto.MediaStream) bool { return x.Type == dto.MediaStreamTypeAudio })
}

// streamCount zählt die Spuren einer Art; nil, wenn gar keine bekannt sind.
func streamCount(s *dto.MediaSourceInfo, kind dto.MediaStreamType) *int {
	if len(s.MediaStreams) == 0 {
		return nil
	}
	n := 0
	for i := range s.MediaStreams {
		if s.MediaStreams[i].Type == kind {
			n++
		}
	}
	return &n
}

// isSecondaryAudio: nicht die erste eingebettete Tonspur.
func isSecondaryAudio(s *dto.MediaSourceInfo, a *dto.MediaStream) *bool {
	if a.IsExternal {
		return dto.P(false)
	}
	first := findStream(s, func(x *dto.MediaStream) bool { return x.Type == dto.MediaStreamTypeAudio && !x.IsExternal })
	if first == nil {
		return nil
	}
	return dto.P(first.Index != a.Index)
}

// referenceFrameRate übergeht den Mittelwert, wenn er wegen kaputter Zeitangaben unsinnig hoch ist.
func referenceFrameRate(s *dto.MediaStream) *float32 {
	f := s.AverageFrameRate
	if f == nil || float32(*f) >= 1000 {
		f = s.RealFrameRate
	}
	if f == nil {
		return nil
	}
	return dto.P(float32(*f))
}

func hasSubtitleCodec(s *dto.MediaStream) bool {
	return s.Type == dto.MediaStreamTypeSubtitle && (s.Codec != "" || s.IsExternal)
}

// IsTextSubtitle meldet Untertitel, die aus Text bestehen (IsTextSubtitleStream).
func IsTextSubtitle(s *dto.MediaStream) bool   { return hasSubtitleCodec(s) && IsTextFormat(s.Codec) }
func isPgsSubtitle(s *dto.MediaStream) bool    { return hasSubtitleCodec(s) && isPgsFormat(s.Codec) }
func isVobSubSubtitle(s *dto.MediaStream) bool { return hasSubtitleCodec(s) && isVobSubFormat(s.Codec) }

// IsTextFormat meldet Untertitelformate aus Text. „.sub“ gibt es als Text (microdvd) und als Bild (dvdsub/vobsub).
func IsTextFormat(codec string) bool {
	return contains(codec, "microdvd") ||
		!contains(codec, "pgs") && !contains(codec, "dvdsub") && !contains(codec, "vobsub") && !contains(codec, "dvbsub") &&
			!equal(codec, "sup") && !equal(codec, "sub")
}

func isPgsFormat(codec string) bool    { return contains(codec, "pgs") || equal(codec, "sup") }
func isVobSubFormat(codec string) bool { return contains(codec, "dvdsub") || contains(codec, "vobsub") }

func convertibleTo(s *dto.MediaStream, format string) bool {
	styled := func(c string) bool { return equal(c, "ass") || equal(c, "ssa") }
	return IsTextSubtitle(s) && !styled(s.Codec) && !styled(format)
}

// VideoRange bestimmt Dynamikumfang und HDR-Art aus Farbangaben und Dolby-Vision-Daten (GetVideoColorRange).
func VideoRange(s *dto.MediaStream) (dto.VideoRange, dto.VideoRangeType) {
	const sdr, hdr = dto.VideoRangeSDR, dto.VideoRangeHDR
	if s.Type != dto.MediaStreamTypeVideo {
		return dto.VideoRangeUnknown, dto.VideoRangeTypeUnknown
	}
	isPQ, isHLG := equal(s.ColorTransfer, "smpte2084"), equal(s.ColorTransfer, "arib-std-b67")
	hdr10Plus := dto.V(s.Hdr10PlusPresentFlag)
	if !isDolbyVision(s) {
		switch {
		case isPQ && hdr10Plus:
			return hdr, dto.VideoRangeTypeHDR10Plus
		case isPQ:
			return hdr, dto.VideoRangeTypeHDR10
		case isHLG:
			return hdr, dto.VideoRangeTypeHLG
		}
		return sdr, dto.VideoRangeTypeSDR
	}

	// Ungültiges Dolby Vision bleibt nur HDR, wenn die Grundebene PQ oder HLG angibt.
	base := sdr
	if isPQ || isHLG {
		base = hdr
	}
	profile, compat := dto.V(s.DvProfile), -1
	if s.DvBlSignalCompatibilityId != nil {
		compat = *s.DvBlSignalCompatibilityId
	}
	r, t := sdr, dto.VideoRangeTypeSDR
	switch {
	case profile == 5, profile == 10 && compat == 0:
		r, t = hdr, dto.VideoRangeTypeDOVI
	case profile == 7:
		r, t = hdr, dto.VideoRangeTypeDOVIWithEL
	case profile != 8 && profile != 10:
	case compat == 1:
		r, t = hdr, dto.VideoRangeTypeDOVIWithHDR10
	case compat == 2:
		r, t = sdr, dto.VideoRangeTypeDOVIWithSDR
	case compat == 4:
		r, t = hdr, dto.VideoRangeTypeDOVIWithHLG
	default:
		return base, dto.VideoRangeTypeDOVIInvalid
	}

	transfer := ""
	switch t {
	case dto.VideoRangeTypeDOVIWithHDR10, dto.VideoRangeTypeDOVIWithEL:
		transfer = "smpte2084"
	case dto.VideoRangeTypeDOVIWithHLG:
		transfer = "arib-std-b67"
	}
	if transfer != "" && (!equal(s.ColorSpace, "bt2020nc") || !equal(s.ColorTransfer, transfer) || !equal(s.ColorPrimaries, "bt2020")) {
		return base, dto.VideoRangeTypeDOVIInvalid
	}
	if hdr10Plus {
		switch t {
		case dto.VideoRangeTypeDOVIWithHDR10:
			t = dto.VideoRangeTypeDOVIWithHDR10Plus
		case dto.VideoRangeTypeDOVIWithEL:
			t = dto.VideoRangeTypeDOVIWithELHDR10Plus
		}
	}
	return r, t
}

func isDolbyVision(s *dto.MediaStream) bool {
	switch strings.ToLower(s.CodecTag) {
	case "dovi", "dvh1", "dvhe", "dav1":
		return true
	}
	switch dto.V(s.DvProfile) {
	case 5, 7, 8, 10:
	default:
		return false
	}
	if dto.V(s.RpuPresentFlag) != 1 || dto.V(s.BlPresentFlag) != 1 || s.DvBlSignalCompatibilityId == nil {
		return false
	}
	switch *s.DvBlSignalCompatibilityId {
	case 0, 1, 2, 4, 6:
		return true
	}
	return false
}
