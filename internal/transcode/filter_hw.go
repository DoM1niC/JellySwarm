package transcode

// Filterketten je Hardware. Aufbau immer gleich: Farbangaben, Entflechten, Drehen, Skalieren, Tonemapping, Untertitel.
// „Speicher“ heißt, das Bild liegt danach im Hauptspeicher und Textuntertitel gehen direkt in Software hinein.

// swInput sind die Filter für ein in Software dekodiertes Bild.
func (c *chain) swInput(format string) { c.add(c.swDeint(), c.swScale(), "format="+format) }

// nvidia ist GetNvidiaVidFilterChain: NVDEC/CUVID, CUDA-Filter, NVENC.
func (c *chain) nvidia() {
	hwEnc := contains(c.enc, "nvenc")
	swDec, nvDec := c.dec == "", contains(c.dec, "cuda")
	if swDec && !hwEnc || !c.h.cudaFull() || !c.h.hasFilters("alphasrc") {
		c.software()
		return
	}
	tonemap := c.h.hwTonemap(c.st)
	transpose := c.transpose != "" && c.h.hasFilters("transpose_cuda")
	c.setSwap(swDec || nvDec && transpose)
	c.add(colorProps(c.st, tonemap))
	if swDec {
		if tonemap {
			c.swInput("p010le")
			c.add("hwupload=derive_device=cuda")
		} else {
			c.swInput("yuv420p")
		}
	}
	if nvDec {
		c.add(c.hwDeint("cuda"))
		if transpose {
			c.add("transpose_cuda=dir=" + c.transpose)
		}
		format := "yuv420p"
		if tonemap {
			format = ""
			if isHevcRext(c.st) {
				format = "p010"
			}
		}
		c.add(c.hwScale("scale", "cuda", format, false))
	}
	if tonemap {
		c.add(c.hwTonemap("cuda", "yuv420p", c.mjpeg))
	}
	memory := swDec && hwEnc && !tonemap
	if nvDec && !hwEnc || swDec && tonemap && c.hasSubs {
		memory = true
		c.add("hwdownload", "format=yuv420p")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if !nvDec || !hwEnc {
		c.swGraphicSubs()
		return
	}
	if c.hasSubs {
		c.gpuSubs("yuva420p", c.maxH)
		add(&c.sub, "hwupload=derive_device=cuda")
		add(&c.overlay, "overlay_cuda=eof_action=pass:repeatlast=0"+c.alphaFormat(OverlayCudaAlphaFormat))
	}
}

func (c *chain) alphaFormat(o FilterOption) string {
	if c.textSubs && c.h.caps.HasFilterOption(o) {
		return ":alpha_format=premultiplied"
	}
	return ""
}

// amf ist GetAmdVidFilterChain (Windows): D3D11VA, OpenCL-Filter, AMF.
func (c *chain) amf() {
	hwEnc := contains(c.enc, "amf")
	swDec, dxDec := c.dec == "", contains(c.dec, "d3d11va")
	if swDec && !hwEnc || !c.h.windows() || !c.h.caps.HasHwaccel("d3d11va") || !c.h.openclFull() || !c.h.hasFilters("alphasrc") {
		c.software()
		return
	}
	const toD3D11 = "hwmap=derive_device=d3d11va:mode=write:reverse=1"
	tonemap := c.h.hwTonemap(c.st)
	transpose := c.transpose != "" && c.h.caps.HasFilterOption(TransposeOpenclReversal)
	c.setSwap(swDec || dxDec && transpose)
	c.add(colorProps(c.st, tonemap))
	if swDec {
		if tonemap {
			c.swInput("yuv420p10le")
			c.add("hwupload=derive_device=d3d11va:extra_hw_frames=24", "format=d3d11", mapOpencl)
		} else {
			c.swInput("yuv420p")
		}
	}
	if dxDec {
		c.add(mapOpencl, c.hwDeint("opencl"))
		if transpose {
			c.add("transpose_opencl=dir=" + c.transpose)
		}
		format := "nv12"
		if tonemap {
			format = ""
		}
		c.add(c.hwScale("scale", "opencl", format, false))
	}
	if tonemap {
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
	}
	memory := swDec && hwEnc && !tonemap
	if dxDec && !hwEnc {
		memory = true
		if c.graphicSubs {
			c.add("hwdownload")
		} else {
			c.add(mapRead)
		}
		c.add("format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	switch onGPU := dxDec && hwEnc || swDec && tonemap; {
	case onGPU && !c.hasSubs:
		c.add(toD3D11, "format=d3d11")
	case onGPU:
		c.gpuSubs("yuva420p", c.maxH)
		add(&c.sub, "hwupload=derive_device=opencl")
		add(&c.overlay, "overlay_opencl=eof_action=pass:repeatlast=0"+c.alphaFormat(OverlayOpenclAlphaFormat), toD3D11, "format=d3d11")
	case memory:
		c.swGraphicSubs()
	}
}

// intel ist GetIntelVidFilterChain: QSV mit VAAPI (Linux) oder D3D11VA (Windows) und OpenCL.
func (c *chain) intel() {
	ocl := c.h.caps.HasHwaccel("qsv") && c.h.openclFull()
	linux := c.h.linux() && c.h.vaapiSupported(c.st) && ocl
	windows := c.h.windows() && c.h.caps.HasHwaccel("d3d11va") && ocl
	switch {
	case c.dec == "" && !contains(c.enc, "qsv"), !linux && !windows, !c.h.hasFilters("alphasrc"):
		c.software()
	case linux:
		c.qsvVaapi()
	default:
		c.qsvD3D11()
	}
}

// intelSwInput ist der gemeinsame Anfang bei Software-Dekodierung.
func (c *chain) intelSwInput(oclTonemap bool) {
	format := "nv12"
	if oclTonemap {
		format = "yuv420p10le"
	} else if c.graphicSubs {
		format = "yuv420p"
	}
	scale := c.swScale()
	if c.mjpeg && !oclTonemap {
		if scale == "" {
			scale = "scale=out_range=pc"
		} else {
			scale += ":out_range=pc"
		}
	}
	c.add(c.swDeint(), scale, "format="+format)
	if oclTonemap {
		c.add("hwupload=derive_device=opencl")
	}
}

// qsvSubs legt Untertitel mit overlay_qsv über das Bild. Das skaliert selbst, daher reichen 1080 Zeilen.
func (c *chain) qsvSubs() {
	if !c.hasSubs {
		return
	}
	h := 1080
	c.gpuSubs("bgra", &h)
	// QSV braucht eine feste Zahl von Puffern, manche iGPU mindestens 64
	add(&c.sub, "hwupload=derive_device=qsv:extra_hw_frames=64")
	add(&c.overlay, "overlay_qsv=eof_action=pass:repeatlast=0"+c.overlaySize())
}

func (c *chain) overlaySize() string {
	if w, h, ok := c.outSize(); ok {
		return ":w=" + itoa(w) + ":h=" + itoa(h)
	}
	return ""
}

// qsvD3D11 ist GetIntelQsvDx11VidFiltersPrefered.
func (c *chain) qsvD3D11() {
	hwEnc := contains(c.enc, "qsv")
	swDec, dxDec := c.dec == "", contains(c.dec, "d3d11va")
	hwDec := dxDec || contains(c.dec, "qsv")
	vpp := c.h.intelVppTonemap(c.st)
	ocl := !vpp && c.h.hwTonemap(c.st)
	transpose := c.transpose != ""
	c.setSwap(swDec || hwDec && transpose)
	c.add(colorProps(c.st, vpp || ocl))
	if swDec {
		c.intelSwInput(ocl)
	} else if hwDec {
		rext := isHevcRext(c.st)
		procamp := ""
		if vpp {
			if c.brightness() {
				procamp += ":brightness=" + f64(c.o.VppTonemappingBrightness)
			}
			if c.contrast() {
				procamp += ":contrast=" + f64(c.o.VppTonemappingContrast)
			}
			if procamp != "" {
				procamp += ":procamp=1:async_depth=2"
			}
		}
		twoPass := vpp && (rext || procamp != "")
		format := "nv12"
		switch {
		case twoPass, ocl && (transpose || rext):
			format = "p010"
		case ocl:
			format = ""
		}
		scale := c.hwScale("vpp", "qsv", format, transpose && c.swap)
		if scale != "" {
			if dxDec {
				scale += ":passthrough=0" // sonst gehen dem Dekoder die Puffer aus
			}
			if transpose {
				scale += ":transpose=" + c.transpose
			}
			if c.mjpeg {
				if c.h.since(7, 0, 1) && !ocl {
					scale += ":out_range=pc"
				}
				if c.h.since(6, 0) {
					scale += ":scale_mode=hq"
				}
			}
			if procamp != "" {
				scale += procamp
			} else if vpp && !twoPass {
				scale += ":tonemap=1"
			}
		}
		if dxDec && (scale != "" || c.deint) {
			c.add("hwmap=derive_device=qsv")
		}
		c.add(c.hwDeint("qsv"), scale)
		if twoPass {
			c.add("vpp_qsv=tonemap=1:format=nv12:async_depth=2")
		}
		if vpp {
			c.add(colorProps(c.st, false)) // falls das Tonemapping gar nicht griff
		}
	}
	if ocl {
		if hwDec {
			c.add(mapOpencl)
		}
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
	}
	memory := swDec && hwEnc
	if hwDec && !hwEnc || swDec && ocl {
		memory = true
		if !hwEnc && ocl {
			c.add(mapRead)
		} else {
			c.add("hwdownload")
		}
		c.add("format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if hwDec && hwEnc {
		if ocl {
			c.add("hwmap=derive_device=qsv:mode=write:reverse=1", "format=qsv")
		}
		c.qsvSubs()
	} else if memory {
		c.swGraphicSubs()
	}
}

// qsvVaapi ist GetIntelQsvVaapiVidFiltersPrefered: der Weg auf Linux mit Intel-Grafik.
func (c *chain) qsvVaapi() {
	hwEnc := contains(c.enc, "qsv")
	swDec, vaDec, qsvDec := c.dec == "", contains(c.dec, "vaapi"), contains(c.dec, "qsv")
	hwDec := vaDec || qsvDec
	vpp := c.h.intelVppTonemap(c.st)
	ocl := !vpp && c.h.hwTonemap(c.st)
	transpose := c.transpose != ""
	c.setSwap(swDec || hwDec && transpose)
	c.add(colorProps(c.st, vpp || ocl))
	if swDec {
		c.intelSwInput(ocl)
	} else if hwDec {
		suffix, prefix := "qsv", "vpp"
		if vaDec {
			suffix, prefix = "vaapi", "scale"
		}
		c.add(c.hwDeint(suffix))
		if vaDec && transpose {
			c.add("transpose_vaapi=dir=" + c.transpose)
		}
		format := "nv12"
		if vpp || ocl {
			format = ""
			if qsvDec && transpose || isHevcRext(c.st) {
				format = "p010"
			}
		}
		scale := c.hwScale(prefix, suffix, format, qsvDec && transpose && c.swap)
		if scale != "" {
			if qsvDec && transpose {
				scale += ":transpose=" + c.transpose
			}
			if c.mjpeg {
				if !(qsvDec && !c.h.since(7, 0, 1) || ocl) {
					scale += ":out_range=pc"
				}
				if !qsvDec {
					scale += ":mode=hq"
				} else if c.h.since(6, 0) {
					scale += ":scale_mode=hq"
				}
			}
			if vaDec {
				scale += ":extra_hw_frames=24"
			}
		}
		c.add(scale)
	}
	if vpp && hwDec {
		if qsvDec {
			c.add("hwmap=derive_device=vaapi", "format=vaapi")
		}
		c.add(c.hwTonemap("vaapi", "nv12", c.mjpeg))
		if qsvDec {
			c.add("hwmap=derive_device=qsv", "format=qsv")
		}
	}
	if ocl {
		if hwDec {
			c.add(mapOpencl)
		}
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
	}
	memory := swDec && hwEnc
	if hwDec && !hwEnc || swDec && ocl {
		memory = true
		// hwmap ist für QSV unvollständig
		if !hwEnc && (ocl || vaDec) {
			c.add(mapRead)
		} else {
			c.add("hwdownload")
		}
		c.add("format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if hwDec && hwEnc {
		if ocl {
			// ohne zusätzliche Puffer meldet hevc_qsv „cannot allocate memory“
			c.add("hwmap=derive_device=qsv:mode=write:reverse=1:extra_hw_frames=16", "format=qsv")
		} else if vaDec {
			c.add("hwmap=derive_device=qsv", "format=qsv")
		}
		c.qsvSubs()
	} else if memory {
		c.swGraphicSubs()
	}
}

// vaapi ist GetVaapiVidFilterChain.
func (c *chain) vaapi() {
	h := c.h
	hwEnc := contains(c.enc, "vaapi")
	full := h.linux() && h.vaapiSupported(c.st) && h.vaapiFull()
	switch {
	case c.dec == "" && !hwEnc, !full || !h.openclFull(), !h.hasFilters("alphasrc"):
		c.software()
		if hwEnc {
			if len(c.overlay) == 0 {
				c.add("hwupload=derive_device=vaapi")
			} else {
				add(&c.overlay, "hwupload=derive_device=vaapi")
			}
		}
	case h.dev.IntelIHD:
		c.vaapiIntel()
	case h.dev.AMD && h.amdVulkan():
		c.vaapiAMD()
	default:
		c.vaapiLimited()
	}
}

// vaSwInput ist der gemeinsame Anfang bei Software-Dekodierung für VAAPI.
func (c *chain) vaSwInput(oclTonemap bool) {
	sub := c.graphicSubs
	c.graphicSubs = false // hier bleibt es auch mit Bilduntertiteln bei NV12
	c.intelSwInput(oclTonemap)
	c.graphicSubs = sub
}

func (c *chain) vaScale(format string, oclTonemap bool) string {
	s := c.hwScale("scale", "vaapi", format, false)
	if s == "" {
		return ""
	}
	if c.mjpeg {
		if !oclTonemap {
			s += ":out_range=pc"
		}
		s += ":mode=hq"
	}
	return s + ":extra_hw_frames=24"
}

// vaapiIntel ist GetIntelVaapiFullVidFiltersPrefered (Treiber iHD).
func (c *chain) vaapiIntel() {
	hwEnc := contains(c.enc, "vaapi")
	swDec, hwDec := c.dec == "", contains(c.dec, "vaapi")
	vpp := hwDec && c.h.intelVppTonemap(c.st)
	ocl := !vpp && c.h.hwTonemap(c.st)
	transpose := c.transpose != ""
	c.setSwap(swDec || hwDec && transpose)
	c.add(colorProps(c.st, vpp || ocl))
	if swDec {
		c.vaSwInput(ocl)
	} else if hwDec {
		c.add(c.hwDeint("vaapi"))
		if transpose {
			c.add("transpose_vaapi=dir=" + c.transpose)
		}
		format := "nv12"
		if vpp || ocl {
			format = ""
			if isHevcRext(c.st) {
				format = "p010"
			}
		}
		c.add(c.vaScale(format, ocl))
	}
	if vpp {
		c.add(c.hwTonemap("vaapi", "nv12", c.mjpeg))
	}
	if ocl {
		if hwDec {
			c.add(mapOpencl)
		}
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
		if hwDec && hwEnc {
			c.add("hwmap=derive_device=vaapi:mode=write:reverse=1", "format=vaapi")
		}
	}
	memory := swDec && hwEnc
	if hwDec && !hwEnc || swDec && ocl {
		memory = true
		if swDec && hwEnc {
			c.add("hwdownload")
		} else {
			c.add(mapRead)
		}
		c.add("format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if memory && hwEnc && !c.graphicSubs {
		c.add("hwupload_vaapi")
	}
	if hwDec && hwEnc {
		if c.hasSubs {
			max := 1080 // overlay_vaapi skaliert selbst
			c.gpuSubs("bgra", &max)
			add(&c.sub, "hwupload=derive_device=vaapi")
			add(&c.overlay, "overlay_vaapi=eof_action=pass:repeatlast=0"+c.overlaySize())
		}
	} else if memory {
		c.vaSwSubs(hwEnc)
	}
}

func (c *chain) vaSwSubs(hwEnc bool) {
	c.swGraphicSubs()
	if c.graphicSubs && hwEnc {
		add(&c.overlay, "hwupload_vaapi")
	}
}

// vaapiAMD ist GetAmdVaapiFullVidFiltersPrefered: VAAPI mit Vulkan (libplacebo) ab Polaris.
func (c *chain) vaapiAMD() {
	hwEnc := contains(c.enc, "vaapi")
	swDec, hwDec := c.dec == "", contains(c.dec, "vaapi")
	tonemap := c.h.vulkanTonemap(c.st)
	transpose := hwDec && c.transpose != ""
	c.setSwap(swDec || transpose)
	c.add(colorProps(c.st, tonemap))
	if swDec {
		c.add(c.swDeint())
		if tonemap || c.hasSubs {
			c.add("hwupload=derive_device=vulkan", "format=vulkan")
		} else {
			c.add(c.swScale(), "format=nv12")
		}
	} else if hwDec {
		switch {
		case !transpose && !tonemap && !c.hasSubs:
			scale := c.hwScale("scale", "vaapi", "nv12", false)
			if scale != "" && c.mjpeg {
				scale += ":out_range=pc:mode=hq"
			}
			c.add(c.hwDeint("vaapi"), scale)
		case !c.h.since(7, 0, 1):
			c.add("hwmap=derive_device=vulkan", "format=vulkan")
		default:
			// der direkte Weg VAAPI→Vulkan ist unzuverlässig, daher über DRM; libplacebo nimmt auch DRM direkt
			c.add("hwmap=derive_device=drm", "format=drm_prime")
			if transpose || !c.h.dev.VulkanDrmModifier {
				c.add("hwmap=derive_device=vulkan", "format=vulkan")
			}
			if !c.h.dev.VulkanDrmModifier {
				c.add("scale_vulkan")
			}
		}
	}
	if transpose {
		if c.transpose == "reversal" {
			c.add("flip_vulkan")
		} else {
			c.add("transpose_vulkan=dir=" + c.transpose)
		}
	}
	if tonemap || c.hasSubs {
		c.add(c.libplacebo("bgra", tonemap, c.mjpeg), "format=vulkan")
	}
	pc := c.tonemapRange(false) == "pc"
	toVaapi := func(l *[]string, limited bool) {
		csc := "scale_vaapi=format=nv12"
		if limited {
			csc += ":out_range=tv"
		}
		add(l, "hwmap=derive_device=vaapi", "format=vaapi", csc, c.hwDeint("vaapi"))
	}
	if !c.hasSubs {
		if tonemap {
			toVaapi(&c.main, !c.mjpeg && !pc)
		}
		if !hwEnc && (tonemap || hwDec) {
			c.add("hwdownload", "format=nv12")
		}
		if swDec && hwEnc && !tonemap {
			c.add("hwupload_vaapi")
		}
		return
	}
	c.gpuSubs("bgra", c.maxH)
	add(&c.sub, "hwupload=derive_device=vulkan", "format=vulkan")
	add(&c.overlay, "overlay_vulkan=eof_action=pass:repeatlast=0")
	if hwEnc {
		toVaapi(&c.overlay, !tonemap || !pc)
	} else {
		add(&c.overlay, "scale_vulkan=format=nv12", "hwdownload", "format=nv12")
	}
}

// vaapiLimited ist GetVaapiLimitedVidFiltersPrefered: i965 und ältere AMD-Karten können nur skalieren und entflechten.
func (c *chain) vaapiLimited() {
	hwEnc := contains(c.enc, "vaapi")
	swDec, hwDec := c.dec == "", contains(c.dec, "vaapi")
	i965 := c.h.dev.IntelI965
	ocl := c.h.hwTonemap(c.st)
	c.setSwap(swDec)
	c.add(colorProps(c.st, ocl))
	if swDec {
		c.vaSwInput(ocl)
	} else if hwDec {
		format := "nv12"
		if ocl {
			format = ""
		}
		c.add(c.hwDeint("vaapi"), c.vaScale(format, ocl))
	}
	if ocl {
		if hwDec && i965 {
			c.add("hwmap=derive_device=opencl")
		} else if hwDec {
			c.add("hwdownload", "format=p010le", "hwupload=derive_device=opencl")
		}
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
		if hwDec && hwEnc && i965 {
			c.add("hwmap=derive_device=vaapi:reverse=1", "format=vaapi")
		}
	}
	memory := swDec && hwEnc
	fromOcl := ocl && (swDec || hwDec && !i965)
	if hwDec && !hwEnc || fromOcl || c.hasSubs && hwDec {
		memory = true
		if c.graphicSubs || fromOcl {
			c.add("hwdownload")
		} else {
			c.add("hwmap")
		}
		c.add("format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if c.textSubs && hwDec && hwEnc && !fromOcl {
		c.add("hwmap", "format=vaapi")
	} else if memory && hwEnc && !c.graphicSubs {
		c.add("hwupload_vaapi")
	}
	if memory {
		c.vaSwSubs(hwEnc)
	}
}

// apple ist GetAppleVidFilterChain (macOS): VideoToolbox mit Metal-Filtern.
func (c *chain) apple() {
	hwEnc, hwDec := contains(c.enc, "videotoolbox"), contains(c.dec, "videotoolbox")
	if !hwEnc && !hwDec || !c.h.macos() || !c.h.videotoolboxFull() || !c.h.hasFilters("alphasrc") {
		c.software()
		return
	}
	vt := c.h.videotoolboxTonemap(c.st)
	metal := !vt && c.h.hwTonemap(c.st)
	transpose := c.transpose != "" && c.h.hasFilters("transpose_vt")
	c.setSwap(transpose)
	format := ""
	if pix := c.st.VideoStream.PixelFormat; !eq(pix, "yuv420p") {
		if !metal {
			format = "nv12"
		} else if !eq(pix, "yuv420p10le") {
			format = "p010le"
		}
	}
	scale := c.hwScale("scale", "vt", format, false)
	c.add(c.hwDeint("videotoolbox"))
	if transpose {
		c.add("transpose_vt=dir=" + c.transpose)
	}
	if vt {
		if scale == "" {
			scale = "scale_vt="
		} else {
			scale += ":"
		}
		scale += "color_matrix=bt709:color_primaries=bt709:color_transfer=bt709"
	}
	c.add(scale)
	if metal {
		c.add(c.hwTonemap("videotoolbox", "nv12", c.mjpeg))
	}
	if c.hasSubs {
		c.gpuSubs("bgra", c.maxH)
		add(&c.sub, "hwupload")
		add(&c.overlay, "overlay_videotoolbox=eof_action=pass:repeatlast=0")
	}
	hwSurface := hwDec && c.h.since(7, 0, 1)
	if !hwSurface {
		if len(c.main)+len(c.sub)+len(c.overlay) == 0 {
			return
		}
		c.main = append([]string{"format=nv12|p010le|videotoolbox_vld", "hwupload"}, c.main...)
	}
	if !hwEnc {
		c.add("hwdownload", "format=nv12")
	}
}

// rkmpp ist GetRkmppVidFilterChain: Rockchip-MPP, RGA und OpenCL.
func (c *chain) rkmpp() {
	hwEnc, hwDec := contains(c.enc, "rkmpp"), contains(c.dec, "rkmpp")
	if c.dec == "" && !hwEnc || !c.h.linux() || !c.h.rkmppFull() || !c.h.openclFull() || !c.h.hasFilters("alphasrc") {
		c.software()
		return
	}
	afbc := hwEnc && (contains(c.enc, "h264") || contains(c.enc, "hevc"))
	ocl := c.h.hwTonemap(c.st)
	transpose := c.transpose != ""
	c.setSwap(!hwDec || transpose)
	c.add(colorProps(c.st, ocl))
	if !hwDec {
		format := "nv12"
		if ocl {
			format = "yuv420p10le"
		} else if c.graphicSubs {
			format = "yuv420p"
		}
		scale := c.swScale()
		if c.mjpeg && !ocl {
			if scale == "" {
				scale = "scale=out_range=pc"
			} else {
				scale += ":out_range=pc"
			}
		}
		if scale != "" {
			scale += ":flags=fast_bilinear"
		}
		c.add(c.swDeint(), scale, "format="+format)
		if ocl {
			c.add("hwupload=derive_device=opencl")
		}
	} else {
		fullAfbc := afbc && !ocl // AFBC spart Speicherbandbreite
		swapOut := transpose && c.swap
		format := "nv12"
		if ocl {
			format = "p010"
		}
		scale := c.hwScale("vpp", "rkrga", format, swapOut)
		scaling := c.hwScale("vpp", "rkrga", "", swapOut) != ""
		if !c.hasSubs || transpose || !fullAfbc || scaling {
			// RGA3 schafft je Durchgang nur 1/8 bis 8
			fits := scaleRatioSupported(c.inW, c.inH, c.w, c.h_, c.maxW, c.maxH, 8)
			if scaling && !fits {
				inter := format
				if ocl {
					inter = "nv15" // P010 geht mit dem Treiber des Herstellers kaputt
				} else if c.mjpeg {
					inter = "bgra"
				}
				c.add("scale_rkrga=w=iw/7.9:h=ih/7.9:format=" + inter +
					":force_original_aspect_ratio=increase:force_divisible_by=4:afbc=1")
			}
			if c.mjpeg && !ocl && (fits || !scaling) {
				c.add("vpp_rkrga=format=bgra:afbc=1")
			}
			if scale != "" && transpose {
				scale += ":transpose=" + c.transpose
			}
			if scale != "" && fullAfbc {
				scale += ":afbc=1"
			}
			c.add(scale)
		}
	}
	if ocl {
		if hwDec {
			c.add("hwmap=derive_device=opencl")
		}
		c.add(c.hwTonemap("opencl", "nv12", c.mjpeg))
	}
	memory := !hwDec && hwEnc
	if hwDec && !hwEnc || !hwDec && ocl {
		memory = true
		c.add("hwdownload", "format=nv12")
	}
	if memory && c.textSubs {
		c.add(c.textSubFilter(false, false))
	}
	if !hwDec || !hwEnc {
		if memory {
			c.swGraphicSubs()
		}
		return
	}
	if ocl {
		c.add("hwmap=derive_device=rkmpp:reverse=1", "format=drm_prime")
	}
	if c.hasSubs {
		subH := 1080
		c.gpuSubs("bgra", &subH)
		add(&c.sub, "hwupload=derive_device=rkmpp")
		if w, h, ok := c.outSize(); ok && h > subH {
			add(&c.sub, "vpp_rkrga=w="+itoa(w)+":h="+itoa(h)+":format=bgra:afbc=1")
		}
		o := "overlay_rkrga=eof_action=pass:repeatlast=0:format=nv12"
		if afbc {
			o += ":afbc=1"
		}
		add(&c.overlay, o)
	}
}
