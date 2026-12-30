package transcode

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// FilterOption ist FilterOptionType: ein Filter mit einer bestimmten Option.
type FilterOption int

const (
	ScaleCudaFormat FilterOption = iota
	TonemapCudaName
	TonemapOpenclBt2390
	OverlayOpenclFrameSync
	OverlayVaapiFrameSync
	OverlayVulkanFrameSync
	TransposeOpenclReversal
	OverlayOpenclAlphaFormat
	OverlayCudaAlphaFormat
)

// BitStreamFilterOption ist BitStreamFilterOptionType.
type BitStreamFilterOption int

const (
	HevcMetadataRemoveDovi BitStreamFilterOption = iota
	HevcMetadataRemoveHdr10Plus
	Av1MetadataRemoveDovi
	Av1MetadataRemoveHdr10Plus
	DoviRpuStrip
)

// VaapiDevice beschreibt den Treiber hinter einem Render-Knoten.
type VaapiDevice struct {
	AMD, IntelIHD, IntelI965 bool
	VulkanDrmModifier        bool
	VulkanDrmInterop         bool
}

// Capabilities sagt, was das vorhandene ffmpeg und die Grafikkarte können.
type Capabilities interface {
	HasEncoder(name string) bool
	HasDecoder(name string) bool
	HasFilter(name string) bool
	HasHwaccel(name string) bool
	HasFilterOption(o FilterOption) bool
	HasBitStreamFilterOption(o BitStreamFilterOption) bool
	Version() Version
	// VaapiDevice prüft einen Render-Knoten; nur bei HardwareAccelerationType=vaapi gefragt.
	VaapiDevice(node string) VaapiDevice
	// PauseKey meldet, ob ffmpeg sich mit „p“/„u“ anhalten lässt.
	PauseKey() bool
}

// Nur diese Namen beachtet das Original (EncoderValidator); andere gelten als nicht vorhanden.
var (
	knownDecoders = strings.Fields(`h264 hevc vp8 libvpx vp9 libvpx-vp9 av1 libdav1d mpeg2video mpeg4 msmpeg4 dca ac3 ac4 aac mp3
		flac truehd h264_qsv hevc_qsv mpeg2_qsv vc1_qsv vp8_qsv vp9_qsv av1_qsv h264_cuvid hevc_cuvid mpeg2_cuvid vc1_cuvid
		mpeg4_cuvid vp8_cuvid vp9_cuvid av1_cuvid h264_rkmpp hevc_rkmpp mpeg1_rkmpp mpeg2_rkmpp mpeg4_rkmpp vp8_rkmpp vp9_rkmpp
		av1_rkmpp`)
	knownEncoders = strings.Fields(`libx264 libx265 libsvtav1 aac aac_at libfdk_aac ac3 alac dca libmp3lame libopus libvorbis flac
		truehd srt h264_amf hevc_amf av1_amf h264_qsv hevc_qsv mjpeg_qsv av1_qsv h264_nvenc hevc_nvenc av1_nvenc h264_vaapi
		hevc_vaapi av1_vaapi mjpeg_vaapi h264_v4l2m2m h264_videotoolbox hevc_videotoolbox mjpeg_videotoolbox h264_rkmpp hevc_rkmpp
		mjpeg_rkmpp`)
	knownFilters = strings.Fields(`alphasrc zscale tonemapx scale_qsv vpp_qsv deinterlace_qsv overlay_qsv scale_cuda yadif_cuda
		bwdif_cuda tonemap_cuda overlay_cuda transpose_cuda hwupload_cuda scale_opencl tonemap_opencl overlay_opencl
		transpose_opencl yadif_opencl bwdif_opencl scale_vaapi deinterlace_vaapi tonemap_vaapi procamp_vaapi overlay_vaapi
		transpose_vaapi hwupload_vaapi libplacebo scale_vulkan overlay_vulkan transpose_vulkan flip_vulkan yadif_videotoolbox
		bwdif_videotoolbox scale_vt transpose_vt overlay_videotoolbox tonemap_videotoolbox scale_rkrga vpp_rkrga overlay_rkrga`)

	eofAction     = "Action to take when encountering EOF from secondary input"
	filterOptions = map[FilterOption][2]string{
		ScaleCudaFormat:          {"scale_cuda", "format"},
		TonemapCudaName:          {"tonemap_cuda", "GPU accelerated HDR to SDR tonemapping"},
		TonemapOpenclBt2390:      {"tonemap_opencl", "bt2390"},
		OverlayOpenclFrameSync:   {"overlay_opencl", eofAction},
		OverlayVaapiFrameSync:    {"overlay_vaapi", eofAction},
		OverlayVulkanFrameSync:   {"overlay_vulkan", eofAction},
		TransposeOpenclReversal:  {"transpose_opencl", "rotate by half-turn"},
		OverlayOpenclAlphaFormat: {"overlay_opencl", "alpha_format"},
		OverlayCudaAlphaFormat:   {"overlay_cuda", "alpha_format"},
	}
	bsfOptions = map[BitStreamFilterOption][2]string{
		HevcMetadataRemoveDovi:      {"hevc_metadata", "remove_dovi"},
		HevcMetadataRemoveHdr10Plus: {"hevc_metadata", "remove_hdr10plus"},
		Av1MetadataRemoveDovi:       {"av1_metadata", "remove_dovi"},
		Av1MetadataRemoveHdr10Plus:  {"av1_metadata", "remove_hdr10plus"},
		DoviRpuStrip:                {"dovi_rpu", "strip"},
	}
	vulkanModifierExts = []string{"VK_EXT_image_drm_format_modifier"}
	vulkanInteropExts  = []string{"VK_KHR_external_memory_fd", "VK_EXT_external_memory_dma_buf", "VK_KHR_external_semaphore_fd",
		"VK_EXT_external_memory_host"}

	versionRE = regexp.MustCompile(`^ffmpeg version n?((?:[0-9]+\.?)+)`)
	libraryRE = regexp.MustCompile(`(?m)(lib\w+)\s+([0-9]+)\.\s*([0-9]+)`)
	codecRE   = regexp.MustCompile(`(?m)^\s\S{6}\s([\w|-]+)\s+.+$`)
	filterRE  = regexp.MustCompile(`(?m)^\s\S{2,3}\s([\w|-]+)\s+.+$`)

	minVersion    = ver(4, 4)
	minLibVersion = map[string]Version{"libavutil": ver(56, 70), "libavcodec": ver(58, 134), "libavformat": ver(58, 76),
		"libavdevice": ver(58, 13), "libavfilter": ver(7, 110), "libswscale": ver(5, 9), "libswresample": ver(3, 9)}
)

// parseFFmpegVersion liest die Ausgabe von „ffmpeg -version“; bei Eigenbauten entscheiden die Bibliotheken.
func parseFFmpegVersion(out string) (Version, bool) {
	if m := versionRE.FindStringSubmatch(out); m != nil && strings.Contains(strings.Trim(m[1], "."), ".") {
		return ParseVersion(m[1]), true
	}
	have := map[string]Version{}
	for _, m := range libraryRE.FindAllStringSubmatch(out, -1) {
		have[m[1]] = ver(val(parseInt(m[2])), val(parseInt(m[3])))
	}
	for lib, minimum := range minLibVersion {
		if v, ok := have[lib]; !ok || !v.AtLeast(minimum) {
			return Version{}, false
		}
	}
	return minVersion, true
}

// FFmpegCaps ist die durch Aufrufe von ffmpeg ermittelte Fassung von Capabilities.
type FFmpegCaps struct {
	path                                 string
	version                              Version
	encoders, decoders, filters, hwaccel []string
	filterOpts                           map[FilterOption]bool
	bsfOpts                              map[BitStreamFilterOption]bool
	pause                                bool

	mu      sync.Mutex
	devices map[string]VaapiDevice
}

const probeLimit = 4 << 20

// probe startet ffmpeg kurz und liefert seine Ausgabe, auch wenn es mit einem Fehler endet.
func probe(ctx context.Context, path, stdin string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	w := &limitWriter{w: &out, n: probeLimit}
	cmd.Stdout, cmd.Stderr = w, w
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		slog.Debug("ffmpeg-Abfrage fehlgeschlagen", "befehl", args, "fehler", err)
	}
	return out.String()
}

// limitWriter verwirft alles nach n Bytes.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	k := min(len(p), l.n)
	l.n -= k
	if _, err := l.w.Write(p[:k]); err != nil {
		return 0, err
	}
	return len(p), nil
}

// ProbeFFmpeg fragt ffmpeg nach Version, Codecs, Filtern und Hardware-Schnittstellen (EncoderValidator).
func ProbeFFmpeg(ctx context.Context, path string) (*FFmpegCaps, error) {
	out := probe(ctx, path, "", "-version")
	if contains(out, "Libav developers") {
		return nil, fmt.Errorf("%s ist avconv, nicht ffmpeg", path)
	}
	v, ok := parseFFmpegVersion(out)
	if !ok {
		return nil, fmt.Errorf("%s: kein ffmpeg ab Version %s", path, minVersion)
	}
	if !v.AtLeast(minVersion) {
		slog.Warn("ffmpeg ist älter als empfohlen", "version", v.String(), "mindestens", minVersion.String())
	}
	c := &FFmpegCaps{path: path, version: v, filterOpts: map[FilterOption]bool{}, bsfOpts: map[BitStreamFilterOption]bool{},
		devices: map[string]VaapiDevice{}}
	list := func(re *regexp.Regexp, known []string, arg string) []string {
		var l []string
		for _, m := range re.FindAllStringSubmatch(probe(ctx, path, "", "-hide_banner", arg), -1) {
			if slices.Contains(known, m[1]) {
				l = append(l, m[1])
			}
		}
		return l
	}
	c.encoders = list(codecRE, knownEncoders, "-encoders")
	c.decoders = list(codecRE, knownDecoders, "-decoders")
	c.filters = list(filterRE, knownFilters, "-filters")
	if _, l, ok := strings.Cut(probe(ctx, path, "", "-hide_banner", "-hwaccels"), "\n"); ok {
		c.hwaccel = strings.Fields(l)
	}
	help := map[string]string{}
	ask := func(what string) string {
		if _, ok := help[what]; !ok {
			help[what] = probe(ctx, path, "", "-hide_banner", "-h", what)
		}
		return help[what]
	}
	for o, f := range filterOptions {
		c.filterOpts[o] = strings.Contains(ask("filter="+f[0]), f[1])
	}
	for o, f := range bsfOptions {
		c.bsfOpts[o] = strings.Contains(ask("bsf="+f[0]), f[1])
	}
	c.pause = strings.Contains(probe(ctx, path, "?q", "-hide_banner", "-re", "-f", "lavfi", "-i", "nullsrc=s=1x1:r=1:d=5", "-f",
		"null", "-"), "p      pause transcoding")
	return c, ctx.Err()
}

func (c *FFmpegCaps) HasEncoder(n string) bool {
	return slices.Contains(c.encoders, strings.ToLower(n))
}
func (c *FFmpegCaps) HasDecoder(n string) bool {
	return slices.Contains(c.decoders, strings.ToLower(n))
}
func (c *FFmpegCaps) HasFilter(n string) bool                               { return slices.Contains(c.filters, strings.ToLower(n)) }
func (c *FFmpegCaps) HasHwaccel(n string) bool                              { return slices.Contains(c.hwaccel, strings.ToLower(n)) }
func (c *FFmpegCaps) HasFilterOption(o FilterOption) bool                   { return c.filterOpts[o] }
func (c *FFmpegCaps) HasBitStreamFilterOption(o BitStreamFilterOption) bool { return c.bsfOpts[o] }
func (c *FFmpegCaps) Version() Version                                      { return c.version }
func (c *FFmpegCaps) PauseKey() bool                                        { return c.pause }

// VaapiDevice prüft den Treiber beim ersten Gebrauch.
func (c *FFmpegCaps) VaapiDevice(node string) VaapiDevice {
	if runtime.GOOS != "linux" || node == "" || !c.HasHwaccel("vaapi") {
		return VaapiDevice{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.devices[node]
	if ok {
		return d
	}
	ctx := context.Background()
	out := probe(ctx, c.path, "", "-v", "verbose", "-hide_banner", "-init_hw_device", "vaapi=va:"+node)
	d.AMD = strings.Contains(out, "Mesa Gallium driver")
	d.IntelIHD = strings.Contains(out, "Intel iHD driver")
	d.IntelI965 = strings.Contains(out, "Intel i965 driver")
	out = probe(ctx, c.path, "", "-v", "verbose", "-hide_banner", "-init_hw_device", "drm=dr:"+node, "-init_hw_device", "vulkan=vk@dr")
	all := func(l []string) bool {
		return !slices.ContainsFunc(l, func(e string) bool { return !strings.Contains(out, e) })
	}
	d.VulkanDrmModifier, d.VulkanDrmInterop = all(vulkanModifierExts), all(vulkanInteropExts)
	c.devices[node] = d
	slog.Info("VAAPI-Gerät geprüft", "gerät", node, "amd", d.AMD, "ihd", d.IntelIHD, "i965", d.IntelI965, "vulkan", d.VulkanDrmInterop)
	return d
}
