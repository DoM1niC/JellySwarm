package transcode

import (
	"runtime"
	"strings"
)

// normCodec führt Schreibweisen zusammen.
func normCodec(c string) string {
	switch c = strings.ToLower(c); c {
	case "avc":
		return "h264"
	case "h265":
		return "hevc"
	}
	return c
}

// hwDecoder ist GetHardwareVideoDecoder: die Dekoder-Argumente oder leer für Software.
func (h *EncodingHelper) hwDecoder(st *State) string {
	v := st.VideoStream
	hw := h.o.HardwareAccelerationType
	if v == nil || st.MediaSource == nil || st.VideoType == "" || st.copyVideo() || v.Codec == "" || hw == hwNone || hw == "" {
		return ""
	}
	depth := colorBitDepth(st)
	if eq(v.Codec, "h264") {
		// Hi10P kann nur Rockchip (und macOS ab 14.6 auf Apple Silicon); 4:2:2 und 4:4:4 stecken manchmal in 4:2:0
		apple := hw == hwVideotoolbox && runtime.GOARCH == "arm64"
		if depth == 10 && hw != hwRkmpp && !(apple && h.Kernel.AtLeast(ver(14, 6))) ||
			(contains(v.Profile, "4:2:2") || contains(v.Profile, "4:4:4")) && !apple {
			return ""
		}
	}

	pix := strings.ToLower(v.PixelFormat)
	is8 := pix == "yuv420p" || pix == "yuvj420p"
	is10 := is8 || pix == "yuv420p10le"
	is444 := is10 || eqAny(pix, "yuv444p", "yuv444p10le", "yuv420p12le", "yuv444p12le")
	isAll := is444 || eqAny(pix, "yuv422p", "yuv422p10le", "yuv422p12le")
	codec := normCodec(v.Codec)
	surface := h.hasFilters("alphasrc")

	switch hw {
	case hwQsv, hwVaapi:
		ok := false
		switch codec {
		case "h264", "vc1", "vp8", "mpeg2video":
			ok = is8
		case "vp9", "av1":
			ok = is10
		case "hevc":
			ok = isAll
		}
		if !ok {
			return ""
		}
		if hw == hwVaapi {
			if !h.linux() {
				return ""
			}
			return h.hwaccel(st, codec, depth, surface && h.vaapiSupported(st) && h.vaapiFull() && h.openclFull())
		}
		if !h.linux() && !h.windows() {
			return ""
		}
		surface = surface && h.caps.HasHwaccel("qsv") && h.openclFull() &&
			(h.windows() && h.caps.HasHwaccel("d3d11va") || h.linux() && h.vaapiSupported(st))
		return h.hwaccel(st, codec, depth, surface) + h.hwDecoderName("qsv", codec, depth)
	case hwNvenc:
		ok := false
		switch codec {
		case "h264", "mpeg2video", "vc1", "mpeg4", "vp8":
			ok = is8
		case "vp9", "av1":
			ok = is10
		case "hevc":
			ok = is444
		}
		if !ok || !h.linux() && !h.windows() {
			return ""
		}
		return h.hwaccel(st, codec, depth, surface && h.cudaFull()) + h.hwDecoderName("cuvid", codec, depth)
	case hwAmf:
		ok := false
		switch codec {
		case "h264", "mpeg2video", "vc1":
			ok = is8
		case "hevc", "vp9", "av1":
			ok = is10
		}
		if !ok || !h.windows() {
			return ""
		}
		return h.hwaccel(st, codec, depth, surface && h.caps.HasHwaccel("d3d11va") && h.openclFull())
	case hwVideotoolbox:
		ok := false
		switch codec {
		case "vp8":
			ok = is8
		case "h264", "vp9":
			ok = is10
		case "hevc":
			ok = isAll
		case "av1":
			ok = h.VideoToolboxAv1 && (is10 || pix == "yuv420p12le")
		}
		if !ok || !h.macos() {
			return ""
		}
		return h.hwaccel(st, codec, depth, h.since(7, 0, 1) && h.videotoolboxFull())
	case hwRkmpp:
		return h.rkmppDecoder(st, codec, depth, is8, is10, surface)
	}
	return ""
}

func (h *EncodingHelper) rkmppDecoder(st *State, codec string, depth int, is8, is10, surface bool) string {
	fits := func(limit float64) bool {
		r := st.Req
		return scaleRatioSupported(st.VideoStream.Width, st.VideoStream.Height, r.Width, r.Height, r.MaxWidth, r.MaxHeight, limit)
	}
	surface = surface && h.rkmppFull() && h.openclFull()
	if !h.linux() || !fits(16) || !is8 && !surface {
		return ""
	}
	switch codec {
	case "mpeg1video", "mpeg2video", "mpeg4", "vp8":
		if is8 {
			return h.hwaccel(st, codec, depth, surface)
		}
	case "h264", "hevc", "vp9", "av1":
		if !is10 {
			return ""
		}
		a := h.hwaccel(st, codec, depth, surface)
		if a != "" && codec != "av1" && surface && fits(8) {
			a += " -afbc rga"
		}
		return a
	}
	return ""
}

func (h *EncodingHelper) hwCodecEnabled(codec string) bool {
	return containsFold(h.o.HardwareDecodingCodecs, codec)
}

// hwDecoderName ist GetHwDecoderName: eigene Dekoder von QSV und CUVID, sofern gewünscht.
func (h *EncodingHelper) hwDecoderName(suffix, codec string, depth int) string {
	prefix := codec
	if codec == "mpeg2video" {
		prefix = "mpeg2"
	}
	name := prefix + "_" + suffix
	if !h.caps.HasDecoder(name) || !h.hwCodecEnabled(codec) ||
		depth == 10 && (codec == "hevc" && !h.o.EnableDecodingColorDepth10Hevc || codec == "vp9" && !h.o.EnableDecodingColorDepth10Vp9) ||
		suffix == "cuvid" && h.o.EnableEnhancedNvdecDecoder || suffix == "qsv" && h.o.PreferSystemNativeHwDecoder {
		return ""
	}
	return " -c:v " + name
}

// hwaccel ist GetHwaccelType.
func (h *EncodingHelper) hwaccel(st *State, codec string, depth int, surface bool) string {
	o, hw := h.o, h.o.HardwareAccelerationType
	if !h.hwCodecEnabled(codec) {
		return ""
	}
	if hw != hwVideotoolbox { // VideoToolbox weicht selbst auf Software aus
		switch {
		case codec == "hevc" && isHevcRext(st):
			if depth <= 10 && !o.EnableDecodingColorDepth10HevcRext || depth == 12 && !o.EnableDecodingColorDepth12HevcRext ||
				hw == hwVaapi && !h.dev.IntelIHD {
				return ""
			}
		case depth == 10 && (codec == "hevc" && !o.EnableDecodingColorDepth10Hevc || codec == "vp9" && !o.EnableDecodingColorDepth10Vp9):
			return ""
		}
	}
	v := st.VideoStream
	strip, mismatch, av1 := "", "", ""
	if val(v.Rotation) != 0 && h.since(6, 0) {
		strip = " -display_rotation 0"
	}
	if codec == "h264" && eq(v.Profile, "baseline") {
		mismatch = " -hwaccel_flags +allow_profile_mismatch"
	}
	if codec == "av1" && !h.since(6, 0) {
		av1 = " -c:v av1" // sonst nimmt ffmpeg libdav1d
	}
	accel := func(name, format string) string {
		s := " -hwaccel " + name
		if surface {
			s += " -hwaccel_output_format " + format + " -noautorotate" + strip
		}
		return s
	}
	desktop := h.linux() || h.windows()
	d3d11 := h.windows() && h.caps.HasHwaccel("d3d11va")
	vaapi := h.linux() && h.vaapiSupported(st)
	switch hw {
	case hwQsv:
		if o.PreferSystemNativeHwDecoder {
			if vaapi {
				return accel("vaapi", "vaapi") + mismatch + av1
			}
			if d3d11 {
				return accel("d3d11va", "d3d11") + mismatch + " -threads 2" + av1
			}
		} else if desktop && h.caps.HasHwaccel("qsv") {
			return accel("qsv", "qsv")
		}
	case hwNvenc:
		if desktop && h.cudaFull() {
			s := accel("cuda", "cuda")
			if o.EnableEnhancedNvdecDecoder {
				if h.since(6, 0) {
					s += " -hwaccel_flags +unsafe_output"
				}
				s += " -threads 1" + av1 // NVDEC kennt keine Threads
			}
			return s
		}
	case hwAmf:
		if d3d11 {
			return accel("d3d11va", "d3d11") + mismatch + " -threads 2" + av1
		}
	case hwVaapi:
		if vaapi {
			return accel("vaapi", "vaapi") + mismatch + av1
		}
	case hwVideotoolbox:
		if h.macos() && h.caps.HasHwaccel("videotoolbox") {
			s := " -hwaccel videotoolbox"
			if surface {
				s += " -hwaccel_output_format videotoolbox_vld"
			}
			return s + " -noautorotate" + strip
		}
	case hwRkmpp:
		if h.linux() && h.rkmppFull() {
			return accel("rkmpp", "drm_prime")
		}
	}
	return ""
}
