package transcode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	qsvAlias    = "qs"
	vaapiAlias  = "va"
	d3d11Alias  = "dx11"
	vtAlias     = "vt"
	rkmppAlias  = "rk"
	openclAlias = "ocl"
	cudaAlias   = "cu"
	drmAlias    = "dr"
	vulkanAlias = "vk"
)

const (
	hwNone         = dto.HardwareAccelerationTypeNone
	hwAmf          = dto.HardwareAccelerationTypeAmf
	hwQsv          = dto.HardwareAccelerationTypeQsv
	hwNvenc        = dto.HardwareAccelerationTypeNvenc
	hwV4l2         = dto.HardwareAccelerationTypeV4l2m2m
	hwVaapi        = dto.HardwareAccelerationTypeVaapi
	hwVideotoolbox = dto.HardwareAccelerationTypeVideotoolbox
	hwRkmpp        = dto.HardwareAccelerationTypeRkmpp
)

var (
	videoProfilesH264 = []string{"ConstrainedBaseline", "Baseline", "Extended", "Main", "High", "ProgressiveHigh",
		"ConstrainedHigh", "High10"}
	videoProfilesH265 = []string{"Main", "Main10"}
	videoProfilesAv1  = []string{"Main", "High", "Professional"}
	mp4Containers     = []string{"mp4", "m4a", "m4p", "m4b", "m4r", "m4v"}
	// Kodierer, die nicht beliebig viele Kanäle können
	maxEncoderChannels = map[string]int{"libmp3lame": 2, "libfdk_aac": 6, "ac3": 6, "eac3": 6, "dca": 6, "mlp": 6, "truehd": 6}
	losslessAudio      = []string{"alac", "ape", "flac", "mlp", "truehd", "wavpack"}
)

// EncodingHelper baut die ffmpeg-Argumente für einen Lauf (Port von EncodingHelper.cs).
type EncodingHelper struct {
	o    *dto.EncodingOptions
	caps Capabilities
	dev  VaapiDevice

	OS              string  // wie runtime.GOOS
	Kernel          Version // Linux-Kernel, unter macOS die Systemversion
	VideoToolboxAv1 bool    // Apple-Chip kann AV1 dekodieren
	ProbeSize       string  // FFmpeg:probesize
	AnalyzeDuration string  // FFmpeg:analyzeduration

	exists func(string) bool
}

// NewEncodingHelper liefert einen Helfer für die übergebenen Einstellungen.
func NewEncodingHelper(caps Capabilities, o *dto.EncodingOptions) *EncodingHelper {
	h := &EncodingHelper{o: o, caps: caps, OS: runtime.GOOS, Kernel: kernelVersion(), ProbeSize: "1G", AnalyzeDuration: "200M",
		exists: fileExists}
	if o.HardwareAccelerationType == hwVaapi {
		h.dev = caps.VaapiDevice(o.VaapiDevice)
	}
	return h
}

func kernelVersion() Version {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	s := string(b)
	if i := strings.IndexFunc(s, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }); i >= 0 {
		s = s[:i]
	}
	return ParseVersion(s)
}

func (h *EncodingHelper) linux() bool   { return h.OS == "linux" }
func (h *EncodingHelper) windows() bool { return h.OS == "windows" }
func (h *EncodingHelper) macos() bool   { return h.OS == "darwin" }

// since meldet, ob ffmpeg mindestens die Version hat.
func (h *EncodingHelper) since(n ...int) bool { return h.caps.Version().AtLeast(ver(n...)) }

func (h *EncodingHelper) hasFilters(names ...string) bool {
	return !slices.ContainsFunc(names, func(n string) bool { return !h.caps.HasFilter(n) })
}

func (h *EncodingHelper) h26xOrAv1Encoder(def, codec string, st *State) string {
	// Ordner-Rips (DVD/Blu-ray über concat) nur in Software: scheitert dort die Sitzung, hängt ffmpeg.
	if st.VideoType == dto.VideoTypeVideoFile && h.o.EnableHardwareEncoding {
		suffix := map[dto.HardwareAccelerationType]string{hwAmf: "_amf", hwNvenc: "_nvenc", hwQsv: "_qsv", hwVaapi: "_vaapi",
			hwVideotoolbox: "_videotoolbox", hwV4l2: "_v4l2m2m", hwRkmpp: "_rkmpp"}[h.o.HardwareAccelerationType]
		if suffix != "" && h.caps.HasEncoder(codec+suffix) {
			return codec + suffix
		}
	}
	return def
}

func (h *EncodingHelper) mjpegEncoder(st *State) string {
	if st.VideoType == dto.VideoTypeVideoFile && h.o.EnableHardwareEncoding {
		hw := h.o.HardwareAccelerationType
		if hw == hwVaapi && !h.dev.IntelIHD {
			return "mjpeg"
		}
		switch hw {
		case hwVaapi, hwQsv, hwVideotoolbox, hwRkmpp:
			if e := "mjpeg_" + string(hw); h.caps.HasEncoder(e) {
				return e
			}
		}
	}
	return "mjpeg"
}

// videoEncoder ist GetVideoEncoder.
func (h *EncodingHelper) videoEncoder(st *State) string {
	c := strings.ToLower(st.OutputVideoCodec)
	switch c {
	case "":
		return "copy"
	case "av1":
		return h.h26xOrAv1Encoder("libsvtav1", "av1", st)
	case "h265", "hevc":
		return h.h26xOrAv1Encoder("libx265", "hevc", st)
	case "h264":
		return h.h26xOrAv1Encoder("libx264", "h264", st)
	case "mjpeg":
		return h.mjpegEncoder(st)
	}
	if validName(c) {
		return c
	}
	return "copy"
}

// audioEncoder ist GetAudioEncoder.
func (h *EncodingHelper) audioEncoder(st *State) string {
	c := strings.ToLower(st.OutputAudioCodec)
	if !validName(c) {
		c = "aac"
	}
	switch c {
	case "aac":
		for _, e := range []string{"aac_at", "libfdk_aac"} {
			if h.caps.HasEncoder(e) {
				return e
			}
		}
	case "mp3":
		return "libmp3lame"
	case "vorbis":
		return "libvorbis"
	case "opus":
		return "libopus"
	case "dts":
		return "dca"
	}
	return c
}

func (h *EncodingHelper) vaapiSupported(st *State) bool {
	return !eq(codecOf(st.VideoStream), "mpeg4") && h.caps.HasHwaccel("vaapi")
}

func (h *EncodingHelper) vaapiFull() bool {
	return h.caps.HasHwaccel("drm") && h.caps.HasHwaccel("vaapi") && h.caps.HasFilterOption(OverlayVaapiFrameSync) &&
		h.hasFilters("scale_vaapi", "deinterlace_vaapi", "tonemap_vaapi", "procamp_vaapi", "transpose_vaapi", "hwupload_vaapi")
}

func (h *EncodingHelper) rkmppFull() bool {
	return h.caps.HasHwaccel("rkmpp") && h.hasFilters("scale_rkrga", "vpp_rkrga", "overlay_rkrga")
}

func (h *EncodingHelper) openclFull() bool {
	return h.caps.HasHwaccel("opencl") && h.hasFilters("scale_opencl") && h.caps.HasFilterOption(TonemapOpenclBt2390) &&
		h.caps.HasFilterOption(OverlayOpenclFrameSync)
}

func (h *EncodingHelper) cudaFull() bool {
	return h.caps.HasHwaccel("cuda") && h.caps.HasFilterOption(ScaleCudaFormat) && h.caps.HasFilterOption(TonemapCudaName) &&
		h.hasFilters("yadif_cuda", "overlay_cuda", "hwupload_cuda")
}

func (h *EncodingHelper) vulkanFull() bool {
	return h.caps.HasHwaccel("vulkan") && h.caps.HasFilterOption(OverlayVulkanFrameSync) &&
		h.hasFilters("libplacebo", "scale_vulkan", "transpose_vulkan", "flip_vulkan")
}

func (h *EncodingHelper) videotoolboxFull() bool {
	return h.caps.HasHwaccel("videotoolbox") &&
		h.hasFilters("yadif_videotoolbox", "overlay_videotoolbox", "tonemap_videotoolbox", "scale_vt")
}

func (h *EncodingHelper) swTonemap(st *State) bool {
	return st.VideoStream != nil && colorBitDepth(st) >= 10 && h.caps.HasFilter("tonemapx") && isHDR(st.VideoStream)
}

func (h *EncodingHelper) hwTonemap(st *State) bool {
	if st.VideoStream == nil || !h.o.EnableTonemapping || colorBitDepth(st) < 10 || !isHDR(st.VideoStream) {
		return false
	}
	if rangeType(st.VideoStream) != dto.VideoRangeTypeDOVI {
		return true
	}
	// Die RPU von Dolby Vision verstehen nur der Software-Dekoder, die Hardware-Schnittstellen und hevc_rkmpp.
	d := h.hwDecoder(st)
	if contains(d, "rkmpp") && h.since(7, 1, 1) && eq(st.VideoStream.Codec, "hevc") {
		return true
	}
	return d == "" || contains(d, "cuda") || contains(d, "vaapi") || contains(d, "d3d11va") || contains(d, "videotoolbox")
}

func (h *EncodingHelper) vulkanTonemap(st *State) bool {
	return st.VideoStream != nil && h.o.EnableTonemapping && isHDR(st.VideoStream) && colorBitDepth(st) == 10
}

func (h *EncodingHelper) intelVppTonemap(st *State) bool {
	v := st.VideoStream
	if v == nil || !h.o.EnableVppTonemapping || colorBitDepth(st) < 10 {
		return false
	}
	// Unter Linux tonemap_vaapi statt vpp_qsv, das läuft auch auf Gen9.
	if h.windows() && h.o.HardwareAccelerationType == hwQsv && !h.since(7, 0, 1) {
		return false
	}
	return isHDR(v) && (rangeType(v) == dto.VideoRangeTypeHDR10 || isHdr10Plus(v) || isDoviWithHdr10Bl(v))
}

func (h *EncodingHelper) videotoolboxTonemap(st *State) bool {
	v := st.VideoStream
	if v == nil || !h.o.EnableVideoToolboxTonemapping || colorBitDepth(st) < 10 {
		return false
	}
	t := rangeType(v)
	return isHDR(v) && (t == dto.VideoRangeTypeHDR10 || isHdr10Plus(v) || isDoviWithHdr10Bl(v) || t == dto.VideoRangeTypeHLG ||
		t == dto.VideoRangeTypeDOVIInvalid)
}

// deintAvailable ist IsDeinterlaceAvailable; mit force=true zählt allein, ob das Bild verschachtelt ist.
func deintAvailable(st *State) bool { return st.deinterlace("h264", true) }

func isHevcRext(st *State) bool {
	v := st.VideoStream
	return v != nil && eq(v.Codec, "hevc") && (eq(v.Profile, "Rext") || eqAny(v.PixelFormat, "yuv420p12le", "yuv422p",
		"yuv422p10le", "yuv422p12le", "yuv444p", "yuv444p10le", "yuv444p12le"))
}

func header(st *State, name string) string {
	for k, v := range st.RemoteHTTPHeader {
		if eq(k, name) {
			return headerValue(v)
		}
	}
	return ""
}

func userAgentParam(st *State) string {
	if v := header(st, "User-Agent"); v != "" {
		return "-user_agent " + quote(v)
	}
	return ""
}

func refererParam(st *State) string {
	if v := header(st, "Referer"); v != "" {
		return "-referer " + quote(v)
	}
	return ""
}

// inputFormat ist GetInputFormat: der Name des Demuxers, leer wenn ffmpeg selbst erkennen soll.
func inputFormat(container string) string {
	if container == "" || !validName(container) {
		return ""
	}
	if i := strings.Index(strings.ToLower(container), "mkv"); i >= 0 {
		container = container[:i] + "matroska" + container[i+3:]
	}
	if eq(container, "ts") {
		return "mpegts"
	}
	if eqAny(container, "m2ts", "wmv", "mts", "vob", "mpg", "mpeg", "rec", "dvr-ms", "ogm", "divx", "tp", "rmvb", "rtp", "m4v",
		"strm", "iso") {
		return ""
	}
	return container
}

func (h *EncodingHelper) decoderFromCodec(codec string) string {
	if codec == "" || eqAny(codec, "mp2", "aac_latm", "eac3") || !h.caps.HasDecoder(codec) {
		return ""
	}
	return codec
}

// inferAudioCodec rät den Audiocodec aus dem Container; Unbekanntes wird nie als Kodierer an ffmpeg gegeben.
func inferAudioCodec(container string) string {
	switch c := strings.ToLower(container); c {
	case "ogg", "oga", "ogv", "webm", "webma":
		return "opus"
	case "ts", "avi", "flv", "f4v", "swf":
		return "mp3"
	case "aac", "ac3", "alac", "dts", "eac3", "flac", "mp2", "mp3", "opus", "truehd", "vorbis":
		return c
	}
	return "aac"
}

func inferVideoCodec(url string) string {
	switch strings.ToLower(filepath.Ext(url)) {
	case ".asf":
		return "wmv"
	case ".webm":
		return "vp8"
	case ".ogg", ".ogv":
		return "theora"
	case ".m3u8", ".ts":
		return "h264"
	}
	return "copy"
}

func videoProfileScore(codec, profile string) int {
	profile = strings.ReplaceAll(profile, " ", "")
	var l []string
	switch strings.ToLower(codec) {
	case "h264":
		l = videoProfilesH264
	case "hevc":
		l = videoProfilesH265
	case "av1":
		l = videoProfilesAv1
	}
	return slices.IndexFunc(l, func(p string) bool { return eq(p, profile) })
}

// Geräte

func vulkanDevice(src string) string {
	if src != "" {
		return " -init_hw_device vulkan=" + vulkanAlias + "@" + src
	}
	return " -init_hw_device vulkan=" + vulkanAlias + ":0"
}

func openclDevice(vendor, src string) string {
	opt := ":0.0"
	switch {
	case src != "":
		opt = "@" + src
	case vendor != "":
		opt = `:.0,device_vendor="` + vendor + `"`
	}
	return " -init_hw_device opencl=" + openclAlias + opt
}

func d3d11Device(index int, vendor string) string {
	opt := itoa(max(0, index))
	if vendor != "" {
		opt = ",vendor=" + vendor
	}
	return " -init_hw_device d3d11va=" + d3d11Alias + ":" + opt
}

func (h *EncodingHelper) vaapiDevice(node, driver, kernelDriver, vendorID, src string) string {
	arg := " -init_hw_device vaapi=" + vaapiAlias
	if src != "" {
		return arg + "@" + src
	}
	opt := ""
	switch {
	case node != "" && h.exists(node):
		opt = quoteNode(node)
	case vendorID != "" && h.since(7, 0, 1):
		opt = ",vendor_id=" + vendorID
	case kernelDriver != "":
		opt = ",kernel_driver=" + kernelDriver
	}
	if driver != "" {
		opt += ",driver=" + driver
	}
	if opt == "" {
		return arg
	}
	return arg + ":" + opt
}

// quoteNode setzt den Render-Knoten nur dann in Anführungszeichen, wenn es nötig ist.
func quoteNode(p string) string {
	if strings.ContainsAny(p, " \t\"\\") {
		return quote(p)
	}
	return p
}

func (h *EncodingHelper) qsvDevice(node string) string {
	arg := " -init_hw_device qsv=" + qsvAlias
	switch {
	case h.linux():
		// QSV wird vom VAAPI-Gerät abgeleitet
		return h.vaapiDevice(node, "iHD", "i915", "0x8086", "") + arg + "@" + vaapiAlias
	case h.windows():
		if i := parseInt(node); i != nil {
			return d3d11Device(*i, "") + arg + "@" + d3d11Alias
		}
		return d3d11Device(0, "0x8086") + arg + "@" + d3d11Alias
	}
	return ""
}

// canvasSize ist GetGraphicalSubCanvasSize; DVBSUB hat eine feste Fläche von 720x576.
func canvasSize(st *State) string {
	s := st.SubtitleStream
	if s != nil && encodeSubtitle(st) && !isTextSub(s) && !eq(s.Codec, "DVBSUB") && val(s.Width) > 0 && val(s.Height) > 0 {
		return " -canvas_size " + itoa(*s.Width) + "x" + itoa(*s.Height)
	}
	return ""
}

// Env sind Umgebungsvariablen für ffmpeg, die von Treiber und Einstellungen abhängen.
func (h *EncodingHelper) Env(st *State) []string {
	if h.o.HardwareAccelerationType != hwVaapi || !st.IsVideoRequest || st.copyVideo() {
		return nil
	}
	switch {
	case h.dev.IntelIHD:
	case h.dev.IntelI965:
		// i965 kommt in libva erst nach iHD dran
		return []string{"LIBVA_DRIVER_NAME=i965", "LIBVA_DRIVER_NAME_JELLYFIN=i965"}
	case h.dev.AMD:
		return []string{"AMD_DEBUG=noefc"}
	}
	return nil
}

func (h *EncodingHelper) amdVulkan() bool {
	return h.vulkanFull() && h.dev.VulkanDrmInterop && h.Kernel.AtLeast(ver(5, 15))
}

// inputHwaccel ist GetInputVideoHwaccelArgs.
func (h *EncodingHelper) inputHwaccel(st *State) string {
	if !st.IsVideoRequest {
		return ""
	}
	enc := h.videoEncoder(st)
	if isCopyCodec(enc) {
		return ""
	}
	dec := h.hwDecoder(st)
	tonemap := h.hwTonemap(st)
	args, filterDev := "", ""
	switch h.o.HardwareAccelerationType {
	case hwVaapi:
		isDec := contains(dec, "vaapi")
		if !h.linux() || !h.caps.HasHwaccel("vaapi") || !isDec && !contains(enc, "vaapi") {
			return ""
		}
		node := h.o.VaapiDevice
		if h.dev.IntelIHD {
			args = h.vaapiDevice(node, "iHD", "", "", "")
		} else if h.dev.IntelI965 {
			args = h.vaapiDevice(node, "i965", "", "", "")
		}
		ocl := tonemap && h.openclFull()
		switch {
		case h.dev.IntelIHD || h.dev.IntelI965:
			if ocl && !isDec {
				args += openclDevice("", vaapiAlias)
				filterDev = openclAlias
			}
		case h.dev.AMD:
			if h.amdVulkan() {
				if node == "" {
					node = "/dev/dri/renderD128"
				}
				args += " -init_hw_device drm=" + drmAlias + ":" + quoteNode(node) + h.vaapiDevice("", "", "", "", drmAlias) +
					vulkanDevice(drmAlias)
				// libplacebo braucht ausdrücklich ein Vulkan-Gerät
				filterDev = vulkanAlias
				break
			}
			args += h.vaapiDevice(node, "", "", "", "")
			filterDev = vaapiAlias
			if ocl {
				args += openclDevice("Advanced Micro Devices", "")
				filterDev = openclAlias
			}
		case ocl:
			args += openclDevice("", "")
			filterDev = openclAlias
		}
	case hwQsv:
		isDec := contains(dec, "qsv") || contains(dec, "vaapi") || contains(dec, "d3d11va")
		if !h.linux() && !h.windows() || !h.caps.HasHwaccel("qsv") || !isDec && !contains(enc, "qsv") {
			return ""
		}
		args = h.qsvDevice(h.o.QsvDevice)
		filterDev = qsvAlias
		if (h.caps.HasHwaccel("vaapi") || h.caps.HasHwaccel("d3d11va")) && tonemap && h.openclFull() {
			src := d3d11Alias
			if h.linux() {
				src = vaapiAlias
			}
			args += openclDevice("", src)
			if !isDec {
				filterDev = openclAlias
			}
		}
	case hwNvenc:
		isDec := contains(dec, "cuda") || contains(dec, "cuvid")
		if !h.linux() && !h.windows() || !h.cudaFull() || !isDec && !contains(enc, "nvenc") {
			return ""
		}
		args = " -init_hw_device cuda=" + cudaAlias + ":0"
		filterDev = cudaAlias
	case hwAmf:
		if !h.windows() || !h.caps.HasHwaccel("d3d11va") || !contains(dec, "d3d11va") && !contains(enc, "amf") {
			return ""
		}
		args = d3d11Device(0, "0x1002")
		if h.openclFull() {
			args += openclDevice("", d3d11Alias)
			filterDev = openclAlias
		}
	case hwVideotoolbox:
		if !h.macos() || !h.caps.HasHwaccel("videotoolbox") || !contains(dec, "videotoolbox") && !contains(enc, "videotoolbox") {
			return ""
		}
		args = " -init_hw_device videotoolbox=" + vtAlias
	case hwRkmpp:
		isDec := contains(dec, "rkmpp")
		if !h.linux() || !h.caps.HasHwaccel("rkmpp") || !isDec && !contains(enc, "rkmpp") {
			return ""
		}
		args = " -init_hw_device rkmpp=" + rkmppAlias
		if tonemap && h.openclFull() && !isDec {
			args += openclDevice("", rkmppAlias)
			filterDev = openclAlias
		}
	}
	if filterDev != "" {
		args += " -filter_hw_device " + filterDev
	}
	return strings.TrimSpace(args + dec)
}

// inputPath schreibt eine Eingabe wie EncodingUtils.GetInputArgument.
func inputPath(st *State) string {
	if st.InputProtocol != dto.MediaProtocolFile {
		return quote(st.MediaPath)
	}
	if strings.Contains(st.MediaPath, "://") {
		return quote(st.MediaPath)
	}
	if val(st.MediaSource.IsoType) == dto.IsoTypeBluRay {
		return "bluray:" + quote(st.MediaPath)
	}
	return "file:" + quote(st.MediaPath)
}

// inputArgument ist GetInputArgument: Geräte, Eingaben und deren Sprungmarken.
func (h *EncodingHelper) inputArgument(st *State) string {
	args := h.inputHwaccel(st)
	canvas := canvasSize(st)
	args += canvas
	if t := val(st.MediaSource.VideoType); t == dto.VideoTypeDvd || t == dto.VideoTypeBluRay {
		args += " -f concat -safe 0 -i " + quote(st.ConcatPath) + " "
	} else {
		args += " -i " + inputPath(st)
	}
	add := func(s string) {
		if s != "" {
			args += " " + s
		}
	}
	if needsExternalSubMuxing(st) {
		p := st.SubtitleStream.Path
		if eq(filepath.Ext(p), ".sub") {
			// VobSub besteht aus .sub und .idx
			if idx := trimExt(p) + ".idx"; h.exists(idx) {
				p = idx
			}
		}
		// auch hier gründlich untersuchen, sonst fehlt bei MKS die Auflösung
		add(h.analyzeDurationArg(st))
		add(h.probeSizeArg())
		add(h.fastSeek(st))
		if encodeSubtitle(st) && !isTextSub(st.SubtitleStream) {
			args += canvas
		}
		args += " -i file:" + quote(p)
	}
	if a := st.AudioStream; a != nil && a.IsExternal {
		add(h.fastSeek(st))
		args += " -i " + quote(a.Path)
	}
	if h.hwDecoder(st) != "" {
		// sonst setzt ffmpeg bei wechselnder Auflösung einen Software-Skalierer ein
		args += " -noautoscale"
	}
	return args
}
