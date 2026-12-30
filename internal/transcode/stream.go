package transcode

import (
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Die folgenden Eigenschaften rechnet das Original in MediaStream/MediaSourceInfo aus den Rohwerten; hier genauso, damit
// ein nicht ausgefülltes Feld im DTO keine Rolle spielt.

// refFrameRate ist MediaStream.ReferenceFrameRate.
func refFrameRate(s *dto.MediaStream) *float64 {
	if s == nil {
		return nil
	}
	if s.AverageFrameRate != nil && *s.AverageFrameRate < 1000 {
		return s.AverageFrameRate
	}
	return s.RealFrameRate
}

func isSub(s *dto.MediaStream) bool {
	return s != nil && s.Type == dto.MediaStreamTypeSubtitle && (s.Codec != "" || s.IsExternal)
}

func isTextFormat(c string) bool {
	return contains(c, "microdvd") || !contains(c, "pgs") && !contains(c, "dvdsub") && !contains(c, "vobsub") &&
		!contains(c, "dvbsub") && !eq(c, "sup") && !eq(c, "sub")
}

func isTextSub(s *dto.MediaStream) bool { return isSub(s) && isTextFormat(s.Codec) }

func isPgsSub(s *dto.MediaStream) bool {
	return isSub(s) && (contains(s.Codec, "pgs") || eq(s.Codec, "sup"))
}

func isVobSub(s *dto.MediaStream) bool {
	return isSub(s) && (contains(s.Codec, "dvdsub") || contains(s.Codec, "vobsub"))
}

func isExtractableSub(s *dto.MediaStream) bool { return isTextSub(s) || isPgsSub(s) || isVobSub(s) }

func rangeType(s *dto.MediaStream) dto.VideoRangeType { _, t := videoRange(s); return t }

func isHDR(s *dto.MediaStream) bool { r, _ := videoRange(s); return r == dto.VideoRangeHDR }

// videoRange ist MediaStream.GetVideoColorRange.
func videoRange(s *dto.MediaStream) (dto.VideoRange, dto.VideoRangeType) {
	const sdr, hdr = dto.VideoRangeSDR, dto.VideoRangeHDR
	if s == nil || s.Type != dto.MediaStreamTypeVideo {
		return dto.VideoRangeUnknown, dto.VideoRangeTypeUnknown
	}
	pq, hlg := eq(s.ColorTransfer, "smpte2084"), eq(s.ColorTransfer, "arib-std-b67")
	// Ungültiges DV bleibt nur HDR, wenn die Grundschicht PQ oder HLG angibt.
	base := sdr
	if pq || hlg {
		base = hdr
	}
	profile, compat := or(s.DvProfile, -1), or(s.DvBlSignalCompatibilityId, -1)
	dvProfile := profile == 5 || profile == 7 || profile == 8 || profile == 10
	dvFlag := or(s.RpuPresentFlag, 0) == 1 && or(s.BlPresentFlag, 0) == 1 &&
		(compat == 0 || compat == 1 || compat == 2 || compat == 4 || compat == 6)
	plus := val(s.Hdr10PlusPresentFlag)
	if dvProfile && dvFlag || eqAny(s.CodecTag, "dovi", "dvh1", "dvhe", "dav1") {
		r, t := sdr, dto.VideoRangeTypeSDR
		switch profile {
		case 5:
			r, t = hdr, dto.VideoRangeTypeDOVI
		case 7:
			r, t = hdr, dto.VideoRangeTypeDOVIWithEL
		case 8, 10:
			switch {
			case compat == 0 && profile == 10:
				r, t = hdr, dto.VideoRangeTypeDOVI
			case compat == 1:
				r, t = hdr, dto.VideoRangeTypeDOVIWithHDR10
			case compat == 2:
				r, t = sdr, dto.VideoRangeTypeDOVIWithSDR
			case compat == 4:
				r, t = hdr, dto.VideoRangeTypeDOVIWithHLG
			default:
				r, t = base, dto.VideoRangeTypeDOVIInvalid
			}
		}
		transfer := ""
		switch t {
		case dto.VideoRangeTypeDOVIWithHDR10, dto.VideoRangeTypeDOVIWithEL:
			transfer = "smpte2084"
		case dto.VideoRangeTypeDOVIWithHLG:
			transfer = "arib-std-b67"
		}
		if transfer != "" && (!eq(s.ColorSpace, "bt2020nc") || !eq(s.ColorTransfer, transfer) || !eq(s.ColorPrimaries, "bt2020")) {
			return base, dto.VideoRangeTypeDOVIInvalid
		}
		if plus {
			switch t {
			case dto.VideoRangeTypeDOVIWithHDR10:
				t = dto.VideoRangeTypeDOVIWithHDR10Plus
			case dto.VideoRangeTypeDOVIWithEL:
				t = dto.VideoRangeTypeDOVIWithELHDR10Plus
			}
		}
		return r, t
	}
	switch {
	case pq && plus:
		return hdr, dto.VideoRangeTypeHDR10Plus
	case pq:
		return hdr, dto.VideoRangeTypeHDR10
	case hlg:
		return hdr, dto.VideoRangeTypeHLG
	}
	return sdr, dto.VideoRangeTypeSDR
}

// isDoviWithHdr10Bl meldet Dolby Vision mit HDR10-Grundschicht; ungültiges DV kann auch HLG sein.
func isDoviWithHdr10Bl(s *dto.MediaStream) bool {
	switch rangeType(s) {
	case dto.VideoRangeTypeDOVIWithHDR10, dto.VideoRangeTypeDOVIWithEL, dto.VideoRangeTypeDOVIWithHDR10Plus,
		dto.VideoRangeTypeDOVIWithELHDR10Plus:
		return true
	case dto.VideoRangeTypeDOVIInvalid:
		return eq(s.ColorTransfer, "smpte2084")
	}
	return false
}

func isDovi(s *dto.MediaStream) bool {
	switch rangeType(s) {
	case dto.VideoRangeTypeDOVI, dto.VideoRangeTypeDOVIWithHLG, dto.VideoRangeTypeDOVIWithSDR, dto.VideoRangeTypeDOVIInvalid:
		return true
	}
	return isDoviWithHdr10Bl(s)
}

func isHdr10Plus(s *dto.MediaStream) bool {
	switch rangeType(s) {
	case dto.VideoRangeTypeHDR10Plus, dto.VideoRangeTypeDOVIWithHDR10Plus, dto.VideoRangeTypeDOVIWithELHDR10Plus:
		return true
	}
	return false
}

func codecOf(s *dto.MediaStream) string {
	if s == nil {
		return ""
	}
	return s.Codec
}

func isH264(s *dto.MediaStream) bool {
	return contains(codecOf(s), "264") || contains(codecOf(s), "avc")
}
func isH265(s *dto.MediaStream) bool {
	return contains(codecOf(s), "265") || contains(codecOf(s), "hevc")
}
func isAv1(s *dto.MediaStream) bool { return contains(codecOf(s), "av1") }
func isAAC(s *dto.MediaStream) bool { return contains(codecOf(s), "aac") }

// isCopyCodec entspricht IsCopyCodec.
func isCopyCodec(c string) bool { return eq(c, "copy") }

func isH26x(codec string) bool { return eqAny(codec, "h264", "h265", "hevc") }
