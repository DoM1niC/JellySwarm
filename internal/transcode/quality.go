package transcode

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Bitstream-Filter und dynamische HDR-Daten

type hdrRemoval int

const (
	removeNone hdrRemoval = iota
	removeDovi
	removeHdr10Plus
)

func containsFold(l []string, s string) bool {
	return slices.ContainsFunc(l, func(x string) bool { return eq(x, s) })
}

// hdrRemovalPlan ist ShouldRemoveDynamicHdrMetadata: was beim Kopieren entfernt werden muss, damit der Client es abspielt.
func hdrRemovalPlan(st *State) hdrRemoval {
	v := st.VideoStream
	t := rangeType(v)
	if !isHDR(v) && t != dto.VideoRangeTypeDOVIInvalid {
		return removeNone
	}
	want := st.requestedRangeTypes(v.Codec)
	if len(want) == 0 {
		return removeNone
	}
	has := func(r dto.VideoRangeType) bool { return containsFold(want, string(r)) }
	dovi, el := has(dto.VideoRangeTypeDOVI), has(dto.VideoRangeTypeDOVIWithEL)
	// Client kann HDR10, aber kein DV mit Erweiterungsschicht; oder er kann DV und die Angaben sind kaputt
	rmDovi := !el && has(dto.VideoRangeTypeHDR10) && t == dto.VideoRangeTypeDOVIWithEL || dovi && t == dto.VideoRangeTypeDOVIInvalid
	rmPlus := false
	if t == dto.VideoRangeTypeDOVIWithELHDR10Plus {
		rmPlus = el && !has(dto.VideoRangeTypeDOVIWithELHDR10Plus)
		rmDovi = rmDovi || !rmPlus
	}
	switch {
	case rmDovi:
		return removeDovi
	case rmPlus || dovi && t == dto.VideoRangeTypeDOVIWithHDR10Plus:
		return removeHdr10Plus
	}
	return removeNone
}

func (h *EncodingHelper) canRemoveHdr(p hdrRemoval, v *dto.MediaStream) bool {
	has := h.caps.HasBitStreamFilterOption
	switch p {
	case removeDovi:
		return has(DoviRpuStrip) || isH265(v) && has(HevcMetadataRemoveDovi) || isAv1(v) && has(Av1MetadataRemoveDovi)
	case removeHdr10Plus:
		return isH265(v) && has(HevcMetadataRemoveHdr10Plus) || isAv1(v) && has(Av1MetadataRemoveHdr10Plus)
	}
	return true
}

func (h *EncodingHelper) doviRemoved(st *State) bool {
	return st.VideoStream != nil && hdrRemovalPlan(st) == removeDovi && h.canRemoveHdr(removeDovi, st.VideoStream)
}

func (h *EncodingHelper) hdr10PlusRemoved(st *State) bool {
	return st.VideoStream != nil && hdrRemovalPlan(st) == removeHdr10Plus && h.canRemoveHdr(removeHdr10Plus, st.VideoStream)
}

// bitStreamArgs ist GetBitStreamArgs.
func (h *EncodingHelper) bitStreamArgs(st *State, s *dto.MediaStream) string {
	switch {
	case isH264(s):
		return "-bsf:v h264_mp4toannexb"
	case isAAC(s):
		return "-bsf:a aac_adtstoasc"
	case isH265(s):
		f := "-bsf:v hevc_mp4toannexb"
		switch hdrRemovalPlan(st) {
		case removeDovi:
			if h.caps.HasBitStreamFilterOption(HevcMetadataRemoveDovi) {
				return f + ",hevc_metadata=remove_dovi=1"
			}
			return f + ",dovi_rpu=strip=1"
		case removeHdr10Plus:
			return f + ",hevc_metadata=remove_hdr10plus=1"
		}
		return f
	case isAv1(s):
		switch hdrRemovalPlan(st) {
		case removeDovi:
			if h.caps.HasBitStreamFilterOption(Av1MetadataRemoveDovi) {
				return "-bsf:v av1_metadata=remove_dovi=1"
			}
			return "-bsf:v dovi_rpu=strip=1"
		case removeHdr10Plus:
			return "-bsf:v av1_metadata=remove_hdr10plus=1"
		}
	}
	return ""
}

// audioBitStreamArgs ist GetAudioBitStreamArguments.
func (h *EncodingHelper) audioBitStreamArgs(st *State, segmentContainer, sourceContainer string) string {
	var f []string
	// Umgewandeltes Video beginnt genau an der Sprungstelle, kopierter Ton am Schlüsselbild davor: überzählige Pakete
	// verwerfen. Nicht bei wtv, dort geht das Springen kaputt.
	if st.Type == Hls && st.IsVideoRequest && !st.copyVideo() && st.copyAudio() && !eq(st.InputContainer, "wtv") &&
		h.since(5, 0) && st.startTicks() > 0 {
		f = append(f, fmt.Sprintf(`noise=drop='lt(pts*tb\,%.3f)'`, seconds(st.startTicks())))
	}
	mp4 := eq(strings.TrimLeft(segmentExt(segmentContainer), "."), "mp4")
	// Abweichend vom Original: Der Vorlauf neu kodierten Tons liegt vor Null und stünde mit frag_discont als negative
	// Startzeit im ersten Teilstück. ExoPlayer (Android) bricht daran ab; ohne diese Pakete ändert sich sonst nichts.
	if st.Type == Hls && st.IsVideoRequest && mp4 && !st.copyAudio() && h.since(5, 0) && st.startTicks() == 0 {
		f = append(f, `noise=drop='lt(pts\,0)'`)
	}
	if mp4 && eqAny(sourceContainer, "ts", "aac", "hls") && isAAC(st.AudioStream) {
		f = append(f, "aac_adtstoasc")
	}
	if len(f) == 0 {
		return ""
	}
	return " -bsf:a " + strings.Join(f, ",")
}

// segmentExt ist GetSegmentFileExtension.
func segmentExt(container string) string {
	if strings.TrimSpace(container) == "" {
		return ".ts"
	}
	return "." + container
}

// Qualität

func (h *EncodingHelper) videoBitrateParam(st *State, enc string) string {
	if st.OutputVideoBitrate == nil {
		return ""
	}
	rate := *st.OutputVideoBitrate
	if enc == "h264_qsv" {
		rate = max(rate, 1000)
	}
	r := int64(rate)
	buf := clamp32(r * 2)
	switch enc {
	case "libsvtav1":
		return fmt.Sprintf(" -b:v %d -bufsize %d", rate, buf)
	case "libx264", "libx265":
		return fmt.Sprintf(" -maxrate %d -bufsize %d", rate, buf)
	case "h264_qsv", "hevc_qsv", "av1_qsv":
		// Schwache H.264-Dekoder verlangen eine strenge CPB-Größe
		factor := int64(2)
		codec := st.actualVideoCodec()
		if l := parseFloat(st.requestedLevel(codec)); eq(codec, "h264") && l != nil && *l < 51 {
			factor = 1
		}
		// maxrate = bitrate+1 schaltet VBR ein
		return fmt.Sprintf(" -b:v %d -maxrate %d -rc_init_occupancy %d -bufsize %d", rate, clamp32(r+1), clamp32(r*factor),
			clamp32(r*2*factor))
	case "h264_amf", "hevc_amf":
		return fmt.Sprintf(" -rc cbr -qmin 0 -qmax 32 -b:v %d -maxrate %d -bufsize %d", rate, rate, buf)
	case "h264_vaapi", "hevc_vaapi", "av1_vaapi":
		mode := "VBR"
		if h.dev.IntelI965 {
			mode = "CBR" // VBR ergibt mit i965 Klötzchen
		}
		return fmt.Sprintf(" -rc_mode %s -b:v %d -maxrate %d -bufsize %d", mode, rate, rate, buf)
	case "h264_videotoolbox", "hevc_videotoolbox":
		return fmt.Sprintf(" -b:v %d -qmin -1 -qmax -1", rate)
	}
	return fmt.Sprintf(" -b:v %d -maxrate %d -bufsize %d", rate, rate, buf)
}

// encoderParam ist GetEncoderParam: Voreinstellung und Güte je Kodierer.
func (h *EncodingHelper) encoderParam(enc string) string {
	p := h.o.EncoderPreset
	if p == "" {
		p = dto.EncoderPresetAuto
	}
	// Position in veryslow…ultrafast, -1 für auto und placebo
	i := slices.Index([]dto.EncoderPreset{dto.EncoderPresetVeryslow, dto.EncoderPresetSlower, dto.EncoderPresetSlow,
		dto.EncoderPresetMedium, dto.EncoderPresetFast, dto.EncoderPresetFaster, dto.EncoderPresetVeryfast,
		dto.EncoderPresetSuperfast, dto.EncoderPresetUltrafast}, p)
	switch enc {
	case "libx264", "libx265":
		if p == dto.EncoderPresetAuto {
			p = dto.EncoderPresetVeryfast
		}
		crf, def := h.o.H264Crf, 23
		if enc == "libx265" {
			crf, def = h.o.H265Crf, 28
		}
		if crf < 0 || crf > 51 {
			crf = def
		}
		return " -preset " + strings.ToLower(string(p)) + " -crf " + itoa(crf)
	case "libsvtav1":
		n := 10
		if i >= 0 {
			n = 5 + i
		}
		return " -preset " + itoa(n)
	case "h264_vaapi", "hevc_vaapi", "av1_vaapi":
		// auf AMD unzuverlässig
		if h.dev.IntelIHD && i >= 0 {
			return " -compression_level " + itoa(min(i+1, 7))
		}
	case "h264_qsv", "hevc_qsv", "av1_qsv":
		if i < 0 || i > 6 {
			p = dto.EncoderPresetVeryfast
		}
		s := " -preset " + strings.ToLower(string(p))
		if enc != "av1_qsv" {
			s += " -mbbrc 1"
		}
		return s
	case "h264_nvenc", "hevc_nvenc", "av1_nvenc":
		n := 1
		if i >= 0 {
			n = max(1, 7-i)
		}
		s := " -preset p" + itoa(n)
		if enc != "h264_nvenc" {
			s += " -spatial-aq 1 -aq-strength 15"
		}
		return s
	case "h264_amf", "hevc_amf", "av1_amf":
		s := " -quality speed"
		if i >= 0 && i <= 2 {
			s = " -quality quality"
		} else if i == 3 {
			s = " -quality balanced"
		}
		if enc != "av1_amf" {
			s += " -vbaq 1"
		} else if h.since(7, 1) {
			s += " -aq_mode caq"
		}
		if enc != "h264_amf" {
			s += " -header_insertion_mode gop"
		}
		if enc == "hevc_amf" {
			s += " -gops_per_idr 1"
		}
		return s
	case "h264_videotoolbox", "hevc_videotoolbox":
		if i >= 0 && i <= 3 {
			return " -prio_speed 0"
		}
		return " -prio_speed 1"
	}
	return ""
}

// normalizeLevel ist NormalizeTranscodingLevel; Unlesbares ergibt leer.
func normalizeLevel(st *State, level string) string {
	l := parseFloat(level)
	if l == nil {
		return ""
	}
	limit := 0.0
	switch strings.ToLower(st.actualVideoCodec()) {
	case "av1":
		limit = 15 // 5.3
	case "hevc", "h265":
		limit = 150 // 5.0, reicht bis 4K mit 30 Bildern
	case "h264":
		limit = 51 // 5.1, darunter bricht 4K in Safari
	}
	if limit > 0 && (*l < 0 || *l >= limit) {
		return f64(limit)
	}
	return f64(*l)
}

// framerateParam ist GetFramerateParam.
func framerateParam(st *State) *float64 {
	if st.Req.Framerate != nil {
		return st.Req.Framerate
	}
	m, c := st.Req.MaxFramerate, refFrameRate(st.VideoStream)
	if m != nil && c != nil && *c > *m {
		return m
	}
	return nil
}

// hlsKeyFrameArgs ist GetHlsVideoKeyFrameArguments.
func (h *EncodingHelper) hlsKeyFrameArgs(st *State, enc string, segmentLength int) string {
	key := fmt.Sprintf(` -force_key_frames:0 "expr:gte(t,n_forced*%d)"`, segmentLength)
	gop := ""
	if st.VideoStream != nil && st.VideoStream.RealFrameRate != nil {
		// Der Kodierer setzt sonst eigene Schlüsselbilder und das nächste erzwungene läge außerhalb des Segments.
		n := f64(math.Ceil(float64(float32(segmentLength) * float32(*st.VideoStream.RealFrameRate))))
		gop = " -g:v:0 " + n + " -keyint_min:v:0 " + n
	}
	args := key + gop
	switch enc {
	case "h264_qsv", "h264_nvenc", "h264_amf", "h264_rkmpp", "hevc_qsv", "hevc_nvenc", "hevc_rkmpp", "av1_qsv", "av1_nvenc",
		"av1_amf", "libsvtav1":
		args = gop
	case "libx264":
		args = key + " -sc_threshold:v:0 0"
	case "libx265", "h264_vaapi", "hevc_vaapi", "av1_vaapi":
		args = key
	}
	if enc == "hevc_vaapi" && h.dev.AMD {
		// Die Parametersätze von AMD passen nicht zu den Extradaten von ffmpeg
		args += " -flags:v -global_header -bsf:v extract_extradata=remove=0"
	}
	return args
}

// i915Workaround: Linux 5.18 bis 6.1.3 hängt sich beim Zusammenspiel von QSV und OpenCL auf.
func (h *EncodingHelper) i915Workaround(st *State) bool {
	k := h.Kernel
	if !h.linux() || !k.AtLeast(ver(5, 18)) || k != ver(6, 1, 3) && k.AtLeast(ver(6, 1, 3)) ||
		k[0] == 6 && k[1] == 0 && k.AtLeast(ver(6, 0, 18)) {
		return false
	}
	d := h.hwDecoder(st)
	return (contains(d, "qsv") || contains(d, "vaapi")) && h.caps.HasHwaccel("qsv") && h.vaapiSupported(st) && h.openclFull() &&
		!h.intelVppTonemap(st) && h.hwTonemap(st)
}

// videoQuality ist GetVideoQualityParam.
func (h *EncodingHelper) videoQuality(st *State, enc string) string {
	param := ""
	enc = strings.ToLower(enc)
	lowPower, workaround := false, false
	switch h.o.HardwareAccelerationType {
	case hwVaapi:
		intel := h.dev.IntelIHD || h.dev.IntelI965
		lowPower = intel && (enc == "h264_vaapi" && h.o.EnableIntelLowPowerH264HwEncoder ||
			enc == "hevc_vaapi" && h.o.EnableIntelLowPowerHevcHwEncoder)
	case hwQsv:
		lowPower = enc == "h264_qsv" && h.o.EnableIntelLowPowerH264HwEncoder || enc == "hevc_qsv" && h.o.EnableIntelLowPowerHevcHwEncoder
		workaround = (enc == "h264_qsv" || enc == "hevc_qsv") && h.i915Workaround(st)
	}
	if lowPower {
		param += " -low_power 1"
	}
	if workaround {
		param += " -async_depth 1"
	}
	param += h.encoderParam(enc) + h.videoBitrateParam(st, enc)
	if r := framerateParam(st); r != nil {
		param += " -r " + f64(float64(float32(*r)))
	}

	codec := strings.ToLower(st.actualVideoCodec())
	if codec == "h265" {
		codec = "hevc"
	}
	if p := encoderProfile(codec, enc, first(st.requestedProfiles(codec))); p != "" && enc != "av1_nvenc" && enc != "h264_v4l2m2m" {
		param += " -profile:v:0 " + p
	}

	if level := normalizeLevel(st, st.requestedLevel(codec)); level != "" {
		switch enc {
		case "hevc_qsv":
			// erwartet 51 statt 153
			param += " -level " + f64(*parseFloat(level)/3)
		case "av1_qsv", "libsvtav1":
			// erwarten 60 statt 16
			if l := parseInt(level); l != nil {
				param += " -level " + itoa((2+*l>>2)*10+*l&3)
			}
		case "h264_nvenc", "hevc_nvenc", "av1_nvenc", "libx265":
			// brechen ab, wenn die Stufe nicht passt
		case "h264_vaapi", "hevc_vaapi", "av1_vaapi":
			// auf AMD entstehen damit kaputte Bilder
			if h.dev.IntelIHD || h.dev.IntelI965 {
				param += " -level " + level
			}
		default:
			param += " -level " + level
		}
	}

	switch enc {
	case "libx264":
		param += " -x264opts:0 subme=0:me_range=16:rc_lookahead=10:me=hex:open_gop=0"
	case "libx265":
		param += " -x265-params:0 no-scenecut=1:no-open-gop=1:no-info=1"
		if h.o.EncoderPreset != dto.EncoderPresetUltrafast {
			param += ":subme=3:merange=25:rc-lookahead=10:me=star:ctu=32:max-tu-size=32:min-cu-size=16:rskip=2:" +
				"rskip-edge-threshold=2:no-sao=1:no-strong-intra-smoothing=1"
		}
	case "libsvtav1":
		if h.since(5, 1) {
			param += " -svtav1-params:0 rc=1:tune=0:film-grain=0:enable-overlays=1:enable-tf=0"
		}
	case "h264_vaapi", "hevc_vaapi":
		if h.since(6, 0) {
			param += " -sei -a53_cc"
		}
	}
	return param
}

// encoderProfile übersetzt das gewünschte Profil in eines, das der Kodierer kennt.
func encoderProfile(codec, enc, profile string) string {
	p := strings.ToLower(spaceRE.ReplaceAllString(profile, ""))
	known := map[string][]string{"h264": videoProfilesH264, "hevc": videoProfilesH265, "av1": videoProfilesAv1}[codec]
	if !containsFold(known, p) {
		return ""
	}
	has := func(s string) bool { return strings.Contains(p, s) }
	if has("main10") || has("mainstill") || has("extended") {
		p = "main" // HEVC wird nur mit 8 Bit erzeugt, Extended kann kein Kodierer
	}
	if enc != "libx264" && has("high10") {
		p = "high"
	}
	if strings.Contains(enc, "av1") && (has("high") || has("professional")) {
		p = "main"
	}
	switch enc {
	case "h264_vaapi", "h264_amf":
		if has("baseline") {
			p = "constrained_baseline"
		} else if enc == "h264_vaapi" && has("high") {
			p = "high"
		} else if has("constrainedhigh") {
			p = "constrained_high"
		}
	case "libx264", "h264_qsv", "h264_nvenc", "h264_rkmpp":
		if has("baseline") {
			p = "baseline"
		} else if has("high") {
			p = "high"
		}
	case "h264_videotoolbox":
		if has("constrainedbaseline") {
			p = "constrained_baseline"
		} else if has("constrainedhigh") {
			p = "constrained_high"
		}
	}
	return p
}
