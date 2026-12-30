package transcode

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	overlaySW = "overlay=eof_action=pass:repeatlast=0"
	mapRead   = "hwmap=mode=read"
	mapOpencl = "hwmap=derive_device=opencl:mode=read"
)

// colorBitDepth ist GetVideoColorBitDepth.
func colorBitDepth(st *State) int {
	v := st.VideoStream
	if v == nil {
		return 0
	}
	if v.BitDepth != nil {
		return *v.BitDepth
	}
	switch strings.ToLower(v.PixelFormat) {
	case "yuv420p10le", "yuv422p10le", "yuv444p10le":
		return 10
	case "yuv420p12le", "yuv422p12le", "yuv444p12le":
		return 12
	}
	return 8
}

// colorProps ist GetOverwriteColorPropertiesParam.
func colorProps(st *State, tonemap bool) string {
	switch {
	case !tonemap:
		return "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709"
	case st.VideoStream != nil && eq(st.VideoStream.ColorTransfer, "arib-std-b67"):
		return "setparams=color_primaries=bt2020:color_trc=arib-std-b67:colorspace=bt2020nc"
	}
	return "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc"
}

// size ist GetFixedOutputSize: Ausgabegröße für Hardware-Filter, gerade und höchstens 4096.
func size(vw, vh, w, h, maxW, maxH *int) (int, int, bool) {
	inW, inH := some(vw, w), some(vh, h)
	if inW == nil || inH == nil {
		return 0, 0, false
	}
	outW, outH := or(w, *inW), or(h, *inH)
	limitW, limitH := min(or(maxW, outW), 4096), min(or(maxH, outH), 4096)
	if outW > limitW || outH > limitH {
		scale := min(float64(limitW)/float64(outW), float64(limitH)/float64(outH))
		outW, outH = min(limitW, round(float64(outW)*scale)), min(limitH, round(float64(outH)*scale))
	}
	return outW / 2 * 2, outH / 2 * 2, true
}

// scaleRatioSupported ist IsScaleRatioSupported.
func scaleRatioSupported(vw, vh, w, h, maxW, maxH *int, limit float64) bool {
	outW, outH, ok := size(vw, vh, w, h, maxW, maxH)
	if !ok || val(vw) <= 0 || val(vh) <= 0 || limit < 1 {
		return false
	}
	rw, rh := float64(outW)/float64(*vw), float64(outH)/float64(*vh)
	return rw >= 1/limit && rw <= limit && rh >= 1/limit && rh <= limit
}

// chain sammelt die Filter für Bild, Untertitel und deren Überlagerung.
type chain struct {
	h        *EncodingHelper
	o        *dto.EncodingOptions
	st       *State
	enc, dec string

	inW, inH, w, h_, maxW, maxH *int
	swpW, swpH                  *int
	swap                        bool // Breite und Höhe wegen Drehung vertauscht
	rotation                    int
	transpose                   string

	deint, mjpeg                   bool
	hasSubs, textSubs, graphicSubs bool
	main, sub, overlay             []string
}

func (h *EncodingHelper) newChain(st *State, enc string) *chain {
	c := &chain{h: h, o: h.o, st: st, enc: enc, dec: h.hwDecoder(st), w: st.Req.Width, h_: st.Req.Height,
		maxW: st.Req.MaxWidth, maxH: st.Req.MaxHeight, deint: deintAvailable(st), mjpeg: contains(enc, "mjpeg")}
	if v := st.VideoStream; v != nil {
		c.inW, c.inH, c.rotation = v.Width, v.Height, val(v.Rotation)
	}
	c.transpose = map[int]string{90: "cclock", 180: "reversal", -90: "clock", -180: "reversal"}[c.rotation]
	c.hasSubs = st.SubtitleStream != nil && encodeSubtitle(st)
	c.textSubs = c.hasSubs && isTextSub(st.SubtitleStream)
	c.graphicSubs = c.hasSubs && !c.textSubs
	c.setSwap(false)
	return c
}

func (c *chain) reset() { c.main, c.sub, c.overlay = nil, nil, nil }

// setSwap legt fest, ob die Kette das gedrehte Bild sieht.
func (c *chain) setSwap(can bool) {
	c.swap = can && (c.rotation == 90 || c.rotation == -90)
	c.swpW, c.swpH = c.inW, c.inH
	if c.swap {
		c.swpW, c.swpH = c.inH, c.inW
	}
}

func add(l *[]string, fs ...string) {
	for _, f := range fs {
		if f != "" {
			*l = append(*l, f)
		}
	}
}

func (c *chain) add(fs ...string) { add(&c.main, fs...) }

func (c *chain) outSize() (int, int, bool) { return size(c.swpW, c.swpH, c.w, c.h_, c.maxW, c.maxH) }

// hwScale ist GetHwScaleFilter; leer, wenn weder Größe noch Format zu ändern sind.
func (c *chain) hwScale(prefix, suffix, format string, swapOut bool) string {
	w, h, ok := c.outSize()
	if !ok {
		return ""
	}
	fixed := c.swpW == nil || c.swpH == nil || w != *c.swpW || h != *c.swpH
	if swapOut {
		w, h = h, w
	}
	f := prefix + "_" + suffix
	switch {
	case fixed && format != "":
		return fmt.Sprintf("%s=w=%d:h=%d:format=%s", f, w, h, format)
	case fixed:
		return fmt.Sprintf("%s=w=%d:h=%d", f, w, h)
	case format != "":
		return f + "=format=" + format
	}
	return ""
}

// graphicPre ist GetGraphicalSubPreProcessFilters: Bilduntertitel auf die Bildgröße bringen.
func (c *chain) graphicPre(maxH *int) string {
	w, h, ok := size(c.swpW, c.swpH, c.w, c.h_, c.maxW, maxH)
	if !ok || w <= 0 || h <= 0 {
		return ""
	}
	if sw, sh := val(c.st.SubtitleStream.Width), val(c.st.SubtitleStream.Height); sw > 0 && sh > 0 &&
		math.Abs(float64(w)/float64(h)-float64(sw)/float64(sh)) < float64(float32(0.01)) {
		return fmt.Sprintf("scale,scale=%d:%d:fast_bilinear", w, h)
	}
	return fmt.Sprintf(`scale,scale=-1:%[2]d:fast_bilinear,crop,pad=max(%[1]d\,iw):max(%[2]d\,ih):(ow-iw)/2:(oh-ih)/2:black@0,crop=%[1]d:%[2]d`, w, h)
}

// alphaSrc ist GetAlphaSrcFilter: eine durchsichtige Fläche, auf die Textuntertitel gezeichnet werden.
func (c *chain) alphaSrc(maxH *int) string {
	w, h, ok := size(c.swpW, c.swpH, c.w, c.h_, c.maxW, maxH)
	if !ok {
		return ""
	}
	rate := 10.0
	if eqAny(c.st.SubtitleStream.Codec, "ass", "ssa") {
		rate = min(or(c.st.VideoStream.RealFrameRate, 25), 60)
	}
	start := "0"
	if t := c.st.startTicks(); t > 0 {
		start = strings.NewReplacer(":", `\:`, ".", `\.`).Replace(timeParam(t))
	}
	return fmt.Sprintf("alphasrc=s=%dx%d:r=%s:start='%s'", w, h, f32(rate), start)
}

// gpuSubs bereitet Untertitel als eigene Ebene mit Transparenz vor.
func (c *chain) gpuSubs(format string, maxH *int) {
	if c.graphicSubs {
		add(&c.sub, c.graphicPre(maxH), "format="+format)
	} else if c.textSubs {
		add(&c.sub, c.alphaSrc(maxH), "format="+format, c.textSubFilter(true, true))
	}
}

// swGraphicSubs legt Bilduntertitel in Software über das Bild.
func (c *chain) swGraphicSubs() {
	if c.graphicSubs {
		add(&c.sub, c.graphicPre(c.maxH))
		add(&c.overlay, overlaySW)
	}
}

var charsetRE = regexp.MustCompile(`\A[A-Za-z0-9_.+\-]{1,40}\z`)

// filterPath ist EscapeSubtitleFilterPath: ffmpeg entschlüsselt Filterwerte zweimal, dazu kommt die Befehlszeile.
func filterPath(p string) string {
	return strings.NewReplacer("\x00", "", `\`, "/", ":", `\:`, "'", `'\\\''`, `"`, `\"`).Replace(p)
}

// textSubFilter ist GetTextSubtitlesFilter.
func (c *chain) textSubFilter(alpha, sub2video bool) string {
	st := c.st
	p, f := st.SubtitlePath, ""
	if st.SubtitleStream.IsExternal {
		p = st.SubtitleStream.Path
		if st.SubtitleStream.Language != "" && charsetRE.MatchString(st.SubtitleCharset) {
			f += ":charenc=" + st.SubtitleCharset
		}
	}
	if alpha {
		f += ":alpha=1"
	}
	if sub2video {
		f += ":sub2video=1"
	}
	if st.AttachmentDir != "" {
		f += ":fontsdir='" + filterPath(st.AttachmentDir) + "'"
	}
	if !keepsTimestamps(st) {
		f += ",setpts=PTS -" + startSeconds(st) + "/TB"
	}
	return "subtitles=f='" + filterPath(p) + "'" + f
}

// swScale ist GetSwScaleFilter.
func (c *chain) swScale() string {
	align, ar := 2, "a"
	v4l2 := eq(c.enc, "h264_v4l2m2m")
	if v4l2 {
		align = 64
	}
	if c.mjpeg {
		ar = "(a*sar)" // MJPEG kennt kein Seitenverhältnis der Bildpunkte
	}
	threeD := c.st.MediaSource.Video3DFormat
	switch {
	case c.w != nil && c.h_ != nil:
		if v4l2 {
			return fmt.Sprintf("scale=trunc(%d/64)*64:trunc(%d/2)*2", *c.w, *c.h_)
		}
		return fixedScale(threeD, *c.w, *c.h_)
	case c.maxW != nil && c.maxH != nil:
		return fmt.Sprintf(`scale=trunc(min(max(iw\,ih*%[4]s)\,min(%[1]d\,%[2]d*%[4]s))/%[3]d)*%[3]d:`+
			`trunc(min(max(iw/%[4]s\,ih)\,min(%[1]d/%[4]s\,%[2]d))/2)*2`, *c.maxW, *c.maxH, align, ar)
	case c.w != nil:
		if threeD != nil {
			return fixedScale(threeD, *c.w, 0)
		}
		return fmt.Sprintf("scale=%d:trunc(ow/%s/2)*2", *c.w, ar)
	case c.h_ != nil:
		return fmt.Sprintf("scale=trunc(oh*%[3]s/%[2]d)*%[2]d:%[1]d", *c.h_, align, ar)
	case c.maxW != nil:
		return fmt.Sprintf(`scale=trunc(min(max(iw\,ih*%[3]s)\,%[1]d)/%[2]d)*%[2]d:trunc(ow/%[3]s/2)*2`, *c.maxW, align, ar)
	case c.maxH != nil:
		return fmt.Sprintf(`scale=trunc(oh*%[3]s/%[2]d)*%[2]d:min(max(iw/%[3]s\,ih)\,%[1]d)`, *c.maxH, align, ar)
	}
	return ""
}

// fixedScale ist GetFixedSwScaleFilter; bei 3D bleibt nur eine Bildhälfte übrig.
func fixedScale(threeD *dto.Video3DFormat, w, h int) string {
	const rest = `setdar=dar=a,crop=min(iw\,ih*dar):min(ih\,iw/dar):(iw-min(iw\,iw*sar))/2:(ih - min (ih\,ih/sar))/2,` +
		`setsar=sar=1,scale=%[1]d:trunc(%[1]d/dar/2)*2`
	pre := map[dto.Video3DFormat]string{
		dto.Video3DFormatHalfSideBySide:   "crop=iw/2:ih:0:0,scale=(iw*2):ih,",
		dto.Video3DFormatFullSideBySide:   "crop=iw/2:ih:0:0,",
		dto.Video3DFormatHalfTopAndBottom: "crop=iw:ih/2:0:0,scale=(iw*2):ih,",
		dto.Video3DFormatFullTopAndBottom: "crop=iw:ih/2:0:0,",
	}[val(threeD)]
	switch {
	case pre != "":
		return fmt.Sprintf(pre+rest, w)
	case h > 0:
		return fmt.Sprintf("scale=trunc(%d/2)*2:trunc(%d/2)*2", w, h)
	}
	return fmt.Sprintf("scale=%[1]d:trunc(%[1]d/a/2)*2", w)
}

func (c *chain) doubleRate() string {
	if c.o.DeinterlaceDoubleRate && or(refFrameRate(c.st.VideoStream), 60) <= 30 {
		return "1"
	}
	return "0"
}

func (c *chain) deintMethod() string {
	if c.o.DeinterlaceMethod == dto.DeinterlaceMethodBwdif {
		return "bwdif"
	}
	return "yadif"
}

func (c *chain) swDeint() string {
	if !c.deint {
		return ""
	}
	return c.deintMethod() + "=" + c.doubleRate() + ":-1:0"
}

// hwDeint ist GetHwDeinterlaceFilter.
func (c *chain) hwDeint(suffix string) string {
	if !c.deint {
		return ""
	}
	double := c.doubleRate()
	switch suffix {
	case "cuda", "videotoolbox":
		m := c.deintMethod()
		if !c.h.caps.HasFilter("bwdif_" + suffix) {
			m = "yadif"
		}
		return m + "_" + suffix + "=" + double + ":-1:0"
	case "opencl":
		if c.h.hasFilters("yadif_opencl", "bwdif_opencl") {
			return c.deintMethod() + "_opencl=" + double + ":-1:0"
		}
	case "vaapi":
		if double == "1" {
			return "deinterlace_vaapi=rate=field"
		}
		return "deinterlace_vaapi=rate=frame"
	case "qsv":
		return "deinterlace_qsv=mode=2"
	}
	return ""
}

func name(s, def string) string {
	if s == "" {
		return def
	}
	return strings.ToLower(s)
}

func (c *chain) tonemapRange(full bool) string {
	if full {
		return "pc"
	}
	return name(string(c.o.TonemappingRange), "auto")
}

func (c *chain) brightness() bool {
	b := c.o.VppTonemappingBrightness
	return b != 0 && b >= -100 && b <= 100
}

func (c *chain) contrast() bool {
	return c.o.VppTonemappingContrast > 1 && c.o.VppTonemappingContrast <= 10
}

// hwTonemap ist GetHwTonemapFilter.
func (c *chain) hwTonemap(suffix, format string, fullRange bool) string {
	o := c.o
	if suffix == "vaapi" {
		f := ""
		if c.brightness() {
			f = "procamp_vaapi=b=" + f64(o.VppTonemappingBrightness)
		}
		if c.contrast() {
			if f == "" {
				f = "procamp_vaapi=c="
			} else {
				f += ":c="
			}
			f += f64(o.VppTonemappingContrast)
		}
		if f != "" {
			f += ","
		}
		return f + "tonemap_vaapi=format=" + format + ":p=bt709:t=bt709:m=bt709:extra_hw_frames=32"
	}
	f := fmt.Sprintf("tonemap_%s=format=%s:p=bt709:t=bt709:m=bt709:tonemap=%s:peak=%s:desat=%s", suffix, format,
		name(string(o.TonemappingAlgorithm), "none"), f64(o.TonemappingPeak), f64(o.TonemappingDesat))
	switch o.TonemappingMode {
	case dto.TonemappingModeMax, dto.TonemappingModeRgb:
		if c.h.since(5, 1, 3) {
			f += ":tonemap_mode=" + string(o.TonemappingMode)
		}
	case dto.TonemappingModeLum, dto.TonemappingModeItp:
		if c.h.since(7, 0, 1) {
			f += ":tonemap_mode=" + string(o.TonemappingMode)
		}
	}
	if o.TonemappingParam != 0 {
		f += ":param=" + f64(o.TonemappingParam)
	}
	if r := c.tonemapRange(fullRange); r != "auto" {
		f += ":range=" + r
	}
	return f
}

// libplacebo ist GetLibplaceboFilter: Skalieren, Format und Tonemapping auf Vulkan in einem Schritt.
func (c *chain) libplacebo(format string, tonemap, fullRange bool) string {
	f := "libplacebo=upscaler=none:downscaler=none"
	if w, h, ok := c.outSize(); ok && (c.swpW == nil || c.swpH == nil || w != *c.swpW || h != *c.swpH) {
		f += fmt.Sprintf(":w=%d:h=%d", w, h)
	}
	if format != "" {
		f += ":format=" + format
	}
	// RGB gibt es nur mit vollem Wertebereich
	fullRange = fullRange || contains(format, "rgb") || contains(format, "bgr")
	if !tonemap {
		if fullRange {
			f += ":range=pc"
		}
		return f
	}
	algo := name(string(c.o.TonemappingAlgorithm), "none")
	switch algo {
	case "none":
		algo = "clip"
	case "bt2390":
		algo = "bt.2390"
	}
	f += ":tonemapping=" + algo + ":peak_detect=0:color_primaries=bt709:color_trc=bt709:colorspace=bt709"
	if r := c.tonemapRange(fullRange); r != "auto" {
		f += ":range=" + r
	}
	return f
}

// software ist GetSwVidFilterChain.
func (c *chain) software() {
	c.reset()
	c.setSwap(true)
	tonemap := c.h.swTonemap(c.st)
	c.add(colorProps(c.st, tonemap), c.swDeint(), c.swScale())
	format := "nv12"
	if !contains(c.enc, "vaapi") && (c.dec == "" || contains(c.enc, "h264_v4l2m2m")) {
		format = "yuv420p"
	}
	if tonemap {
		if rangeType(c.st.VideoStream) == dto.VideoRangeTypeDOVI {
			format = "yuv420p" // tonemapx verlangt es für Dolby Vision
		}
		f := fmt.Sprintf("tonemapx=tonemap=%s:desat=%s:peak=%s:t=bt709:m=bt709:p=bt709:format=%s",
			name(string(c.o.TonemappingAlgorithm), "none"), f64(c.o.TonemappingDesat), f64(c.o.TonemappingPeak), format)
		if c.o.TonemappingParam != 0 {
			f += ":param=" + f64(c.o.TonemappingParam)
		}
		if r := c.tonemapRange(false); r != "auto" {
			f += ":range=" + r
		}
		c.add(f)
	} else {
		c.add("format=" + format)
	}
	if c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	c.swGraphicSubs()
}

// subIndex ist GetSubtitleStreamIndexForFfmpeg: Bei Blu-ray kennt ffmpeg versteckte AC3-Kerne von TrueHD, die Jellyfin nicht zählt.
func subIndex(src *dto.MediaSourceInfo, s *dto.MediaStream) int {
	n := findIndex(src.MediaStreams, s)
	if n == -1 || s.IsExternal || val(src.VideoType) != dto.VideoTypeBluRay {
		return n
	}
	for i := range src.MediaStreams {
		m := &src.MediaStreams[i]
		if m.Type == dto.MediaStreamTypeAudio && !m.IsExternal && eqAny(m.Codec, "truehd", "atmos") && m.Index < s.Index {
			n++
		}
	}
	return n
}

// buildChain wählt die Kette zur Hardware.
func (h *EncodingHelper) buildChain(st *State, enc string) *chain {
	c := h.newChain(st, enc)
	switch h.o.HardwareAccelerationType {
	case hwVaapi:
		c.vaapi()
	case hwQsv:
		c.intel()
	case hwNvenc:
		c.nvidia()
	case hwAmf:
		c.amf()
	case hwVideotoolbox:
		c.apple()
	case hwRkmpp:
		c.rkmpp()
	default:
		c.software()
	}
	return c
}

// videoFilters ist GetVideoProcessingFilterParam: „ -vf …“ oder „ -filter_complex …“.
func (h *EncodingHelper) videoFilters(st *State, enc string) string {
	if st.VideoStream == nil {
		return ""
	}
	c := h.buildChain(st, enc)
	if r := framerateParam(st); r != nil {
		fps := "fps=" + f64(float64(float32(*r)))
		if c.deint {
			c.main = append(c.main, fps) // erst nach dem Entflechten
		} else {
			c.main = slices.Insert(c.main, 0, fps)
		}
	}
	main := strings.Join(c.main, ",")
	if len(c.overlay) == 0 {
		if main == "" {
			return ""
		}
		return ` -vf "` + main + `"`
	}
	if len(c.sub) == 0 || !c.hasSubs {
		return ""
	}
	in := ""
	if !c.textSubs {
		file := 0
		if st.SubtitleStream.IsExternal {
			file = 1
		}
		in = fmt.Sprintf("[%d:%d]", file, subIndex(st.MediaSource, st.SubtitleStream))
	}
	video := fmt.Sprintf("[0:%d]", findIndex(st.MediaSource.MediaStreams, st.VideoStream))
	if main != "" {
		video += main + "[main];[main]"
	}
	return ` -filter_complex "` + in + strings.Join(c.sub, ",") + "[sub];" + video + "[sub]" + strings.Join(c.overlay, ",") + `"`
}
