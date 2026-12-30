package probe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// FilterOption und BitStreamFilterOption heißen wie die Aufzählungen im Original.
type (
	FilterOption          string
	BitStreamFilterOption string
)

const (
	ScaleCudaFormat          FilterOption = "ScaleCudaFormat"
	TonemapCudaName          FilterOption = "TonemapCudaName"
	TonemapOpenclBt2390      FilterOption = "TonemapOpenclBt2390"
	OverlayOpenclFrameSync   FilterOption = "OverlayOpenclFrameSync"
	OverlayVaapiFrameSync    FilterOption = "OverlayVaapiFrameSync"
	OverlayVulkanFrameSync   FilterOption = "OverlayVulkanFrameSync"
	TransposeOpenclReversal  FilterOption = "TransposeOpenclReversal"
	OverlayOpenclAlphaFormat FilterOption = "OverlayOpenclAlphaFormat"
	OverlayCudaAlphaFormat   FilterOption = "OverlayCudaAlphaFormat"

	HevcMetadataRemoveDovi      BitStreamFilterOption = "HevcMetadataRemoveDovi"
	HevcMetadataRemoveHdr10Plus BitStreamFilterOption = "HevcMetadataRemoveHdr10Plus"
	Av1MetadataRemoveDovi       BitStreamFilterOption = "Av1MetadataRemoveDovi"
	Av1MetadataRemoveHdr10Plus  BitStreamFilterOption = "Av1MetadataRemoveHdr10Plus"
	DoviRpuStrip                BitStreamFilterOption = "DoviRpuStrip"
)

// Nur was der Server verwendet, wird vermerkt: Unbekannte Decoder gelten wie im Original als nicht vorhanden.
var (
	requiredDecoders = strings.Fields(`h264 hevc vp8 libvpx vp9 libvpx-vp9 av1 libdav1d mpeg2video mpeg4 msmpeg4 dca ac3 ac4 aac mp3 flac
		truehd h264_qsv hevc_qsv mpeg2_qsv vc1_qsv vp8_qsv vp9_qsv av1_qsv h264_cuvid hevc_cuvid mpeg2_cuvid vc1_cuvid mpeg4_cuvid vp8_cuvid
		vp9_cuvid av1_cuvid h264_rkmpp hevc_rkmpp mpeg1_rkmpp mpeg2_rkmpp mpeg4_rkmpp vp8_rkmpp vp9_rkmpp av1_rkmpp`)
	requiredEncoders = strings.Fields(`libx264 libx265 libsvtav1 aac aac_at libfdk_aac ac3 alac dca libmp3lame libopus libvorbis flac truehd srt
		h264_amf hevc_amf av1_amf h264_qsv hevc_qsv mjpeg_qsv av1_qsv h264_nvenc hevc_nvenc av1_nvenc h264_vaapi hevc_vaapi av1_vaapi
		mjpeg_vaapi h264_v4l2m2m h264_videotoolbox hevc_videotoolbox mjpeg_videotoolbox h264_rkmpp hevc_rkmpp mjpeg_rkmpp`)
	requiredFilters = strings.Fields(`alphasrc zscale tonemapx
		scale_qsv vpp_qsv deinterlace_qsv overlay_qsv
		scale_cuda yadif_cuda bwdif_cuda tonemap_cuda overlay_cuda transpose_cuda hwupload_cuda
		scale_opencl tonemap_opencl overlay_opencl transpose_opencl yadif_opencl bwdif_opencl
		scale_vaapi deinterlace_vaapi tonemap_vaapi procamp_vaapi overlay_vaapi transpose_vaapi hwupload_vaapi
		libplacebo scale_vulkan overlay_vulkan transpose_vulkan flip_vulkan
		yadif_videotoolbox bwdif_videotoolbox scale_vt transpose_vt overlay_videotoolbox tonemap_videotoolbox
		scale_rkrga vpp_rkrga overlay_rkrga`)

	filterOptions = map[FilterOption][2]string{
		ScaleCudaFormat:          {"scale_cuda", "format"},
		TonemapCudaName:          {"tonemap_cuda", "GPU accelerated HDR to SDR tonemapping"},
		TonemapOpenclBt2390:      {"tonemap_opencl", "bt2390"},
		OverlayOpenclFrameSync:   {"overlay_opencl", "Action to take when encountering EOF from secondary input"},
		OverlayVaapiFrameSync:    {"overlay_vaapi", "Action to take when encountering EOF from secondary input"},
		OverlayVulkanFrameSync:   {"overlay_vulkan", "Action to take when encountering EOF from secondary input"},
		TransposeOpenclReversal:  {"transpose_opencl", "rotate by half-turn"},
		OverlayOpenclAlphaFormat: {"overlay_opencl", "alpha_format"},
		OverlayCudaAlphaFormat:   {"overlay_cuda", "alpha_format"},
	}
	bitStreamFilterOptions = map[BitStreamFilterOption][2]string{
		HevcMetadataRemoveDovi:      {"hevc_metadata", "remove_dovi"},
		HevcMetadataRemoveHdr10Plus: {"hevc_metadata", "remove_hdr10plus"},
		Av1MetadataRemoveDovi:       {"av1_metadata", "remove_dovi"},
		Av1MetadataRemoveHdr10Plus:  {"av1_metadata", "remove_hdr10plus"},
		DoviRpuStrip:                {"dovi_rpu", "strip"},
	}

	// Stand der Bibliotheken bei ffmpeg 4.4
	minimumLibraries = map[string]Version{
		"libavutil": {56, 70}, "libavcodec": {58, 134}, "libavformat": {58, 76}, "libavdevice": {58, 13},
		"libavfilter": {7, 110}, "libswscale": {5, 9}, "libswresample": {3, 9},
	}
)

// Version ist eine Versionsnummer aus zwei bis vier Teilen; leer = unbekannt.
type Version []int

// MinVersion ist die älteste unterstützte Version.
var MinVersion = Version{4, 4}

func (v Version) String() string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ".")
}

// AtLeast vergleicht mit einer Mindestversion; eine unbekannte Version ist nie ausreichend.
func (v Version) AtLeast(parts ...int) bool {
	return len(v) > 0 && slices.Compare(v, Version(parts)) >= 0
}

func parseVersion(s string) Version {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 4 {
		return nil
	}
	v := make(Version, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil {
			return nil
		}
		v[i] = int(n)
	}
	return v
}

// VaapiDevice beschreibt Treiber und Vulkan-Fähigkeiten eines Render-Knotens.
type VaapiDevice struct {
	AMD, InteliHD, Inteli965            bool
	VulkanDrmModifier, VulkanDrmInterop bool
}

// Capabilities sagt, was das vorhandene ffmpeg kann. Der Typ ist nach dem Anlegen unveränderlich.
type Capabilities struct {
	Version                Version
	decoders, encoders     map[string]bool
	filters, hwaccels      map[string]bool
	filterOptions          map[FilterOption]bool
	bitStreamFilterOptions map[BitStreamFilterOption]bool
	PauseKey               bool // ffmpeg kann über die Taste „p“ angehalten werden (jellyfin-ffmpeg)
	LowPriorityHwDecode    bool // -hwaccel_flags +low_priority
	FirstVideoFrame        bool // ffprobe kennt -only_first_vframe
	VideoToolboxAv1Decode  bool // nur macOS; wird hier nicht ermittelt
	Vaapi                  VaapiDevice
	FFmpegPath             string
	FFprobePath            string
}

// SupportsEncoder und die folgenden Abfragen vergleichen ohne Rücksicht auf Groß-/Kleinschreibung.
func (c *Capabilities) SupportsEncoder(name string) bool { return c.encoders[strings.ToLower(name)] }

// SupportsDecoder meldet, ob der Decoder da ist und verwendet werden soll.
func (c *Capabilities) SupportsDecoder(name string) bool { return c.decoders[strings.ToLower(name)] }

// SupportsFilter meldet einen der vom Server benötigten Filter.
func (c *Capabilities) SupportsFilter(name string) bool { return c.filters[strings.ToLower(name)] }

// SupportsHwaccel meldet eine Hardware-Beschleunigung, etwa „vaapi“.
func (c *Capabilities) SupportsHwaccel(name string) bool { return c.hwaccels[strings.ToLower(name)] }

// SupportsFilterWithOption meldet, ob ein Filter die Option kennt.
func (c *Capabilities) SupportsFilterWithOption(o FilterOption) bool { return c.filterOptions[o] }

// SupportsBitStreamFilterWithOption meldet, ob ein Bitstrom-Filter die Option kennt.
func (c *Capabilities) SupportsBitStreamFilterWithOption(o BitStreamFilterOption) bool {
	return c.bitStreamFilterOptions[o]
}

// CanEncodeToAudioCodec übersetzt den Codec in den Namen des Encoders.
func (c *Capabilities) CanEncodeToAudioCodec(codec string) bool {
	switch strings.ToLower(codec) {
	case "opus":
		codec = "libopus"
	case "mp3":
		codec = "libmp3lame"
	}
	return c.SupportsEncoder(codec)
}

func names(m map[string]bool) []string { return slices.Sorted(maps.Keys(m)) }

// Encoders, Decoders, Filters und Hwaccels liefern die gefundenen Namen sortiert.
func (c *Capabilities) Encoders() []string { return names(c.encoders) }

// Decoders liefert die gefundenen Decoder.
func (c *Capabilities) Decoders() []string { return names(c.decoders) }

// Filters liefert die gefundenen Filter.
func (c *Capabilities) Filters() []string { return names(c.filters) }

// Hwaccels liefert die gefundenen Beschleuniger.
func (c *Capabilities) Hwaccels() []string { return names(c.hwaccels) }

// NewCapabilities baut Fähigkeiten aus Listen, etwa für Tests.
func NewCapabilities(v Version, encoders, decoders, filters, hwaccels []string) *Capabilities {
	return &Capabilities{Version: v, encoders: set(encoders), decoders: set(decoders), filters: set(filters), hwaccels: set(hwaccels)}
}

func set(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, s := range list {
		m[strings.ToLower(s)] = true
	}
	return m
}

var (
	versionLine = regexp.MustCompile(`^ffmpeg version n?((?:[0-9]+\.?)+)`)
	libraryLine = regexp.MustCompile(`(lib\w+)\s+([0-9]+)\.\s*([0-9]+)`)
	codecLine   = regexp.MustCompile(`(?m)^\s\S{6}\s([\w|-]+)\s+.+$`)
	filterLine  = regexp.MustCompile(`(?m)^\s\S{2,3}\s([\w|-]+)\s+.+$`)
)

// FFmpegVersion liest die Version aus der Ausgabe von „ffmpeg -version“. Eigenbauten ohne Nummer werden an den
// Bibliotheken erkannt und gelten dann als MinVersion; sonst nil.
func FFmpegVersion(out string) Version {
	if m := versionLine.FindStringSubmatch(out); m != nil {
		if v := parseVersion(m[1]); v != nil {
			return v
		}
	}
	found := map[string]Version{}
	for _, m := range libraryLine.FindAllStringSubmatch(out, -1) {
		if _, ok := found[m[1]]; !ok {
			found[m[1]] = parseVersion(m[2] + "." + m[3])
		}
	}
	for name, v := range minimumLibraries {
		if !found[name].AtLeast(v...) {
			return nil
		}
	}
	return MinVersion
}

// CheckVersion prüft die Ausgabe von „ffmpeg -version“.
func CheckVersion(out string) (Version, error) {
	switch v := FFmpegVersion(out); {
	case isSpace(out):
		return nil, errors.New("ffmpeg lieferte keine Ausgabe")
	case containsFold(out, "Libav developers"):
		return nil, errors.New("avconv statt ffmpeg wird nicht unterstützt")
	case v == nil:
		return nil, fmt.Errorf("unbekannte ffmpeg-Version, empfohlen ist mindestens %s", MinVersion)
	case !v.AtLeast(MinVersion...):
		return v, fmt.Errorf("ffmpeg %s ist zu alt, nötig ist mindestens %s", v, MinVersion)
	default:
		return v, nil
	}
}

var ffprobePath = regexp.MustCompile(`[^/\\]+?(\.[^/\\\n.]+)?$`)

// FFprobePath leitet den Pfad zu ffprobe aus dem von ffmpeg ab.
func FFprobePath(ffmpeg string) string { return ffprobePath.ReplaceAllString(ffmpeg, "ffprobe$1") }

// Validate prüft Version und Fähigkeiten. ffprobe darf leer sein, dann wird der Pfad abgeleitet. vaapiDevice ist der
// Render-Knoten, falls VAAPI eingestellt ist, sonst leer.
func Validate(ctx context.Context, log *slog.Logger, ffmpeg, ffprobe, vaapiDevice string) (*Capabilities, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if ffprobe == "" {
		ffprobe = FFprobePath(ffmpeg)
	}
	call := func(tool string, stdin string, args ...string) (output, error) {
		c := command{tool: tool, args: args, timeout: 30 * time.Second, maxOut: 8 << 20}
		if stdin != "" {
			c.stdin = strings.NewReader(stdin)
		}
		return run(ctx, log, c)
	}
	text := func(args ...string) string {
		out, err := call(ffmpeg, "", args...)
		if err != nil {
			log.Error("ffmpeg-Fähigkeit nicht ermittelbar", "argumente", args, "fehler", err)
		}
		return string(out.stdout)
	}
	out, err := call(ffmpeg, "", "-version")
	if err != nil {
		return nil, err
	}
	version, err := CheckVersion(string(out.stdout))
	if err != nil {
		return nil, err
	}
	pick := func(re *regexp.Regexp, out string, required []string) map[string]bool {
		m := map[string]bool{}
		for _, f := range re.FindAllStringSubmatch(out, -1) {
			if slices.Contains(required, f[1]) {
				m[f[1]] = true
			}
		}
		return m
	}
	c := &Capabilities{
		Version: version, FFmpegPath: ffmpeg, FFprobePath: ffprobe,
		decoders:      pick(codecLine, text("-decoders"), requiredDecoders),
		encoders:      pick(codecLine, text("-encoders"), requiredEncoders),
		filters:       pick(filterLine, text("-filters"), requiredFilters),
		hwaccels:      map[string]bool{},
		filterOptions: map[FilterOption]bool{}, bitStreamFilterOptions: map[BitStreamFilterOption]bool{},
	}
	for i, l := range splitTrim(text("-hwaccels"), "\r\n") {
		if i > 0 { // erste Zeile ist die Überschrift
			c.hwaccels[strings.ToLower(l)] = true
		}
	}
	for o, f := range filterOptions {
		if c.filters[f[0]] {
			c.filterOptions[o] = strings.Contains(text("-h", "filter="+f[0]), f[1])
		}
	}
	for o, f := range bitStreamFilterOptions {
		h := text("-h", "bsf="+f[0])
		c.bitStreamFilterOptions[o] = strings.Contains(h, "Bit stream filter "+f[0]) && strings.Contains(h, f[1])
	}
	// Kurzer Leerlauf: „?“ listet die Tasten auf, „q“ beendet.
	key, _ := call(ffmpeg, "?q", "-hide_banner", "-re", "-f", "lavfi", "-i", "nullsrc=s=1x1:r=1:d=5", "-f", "null", "-")
	c.PauseKey = strings.Contains(key.stderr, "p      pause transcoding")
	_, err = call(ffmpeg, "", "-loglevel", "quiet", "-hwaccel_flags", "+low_priority", "-hide_banner", "-f", "lavfi", "-i", "nullsrc=s=1x1:d=100", "-f", "null", "-")
	c.LowPriorityHwDecode = err == nil
	_, err = call(ffprobe, "", "-loglevel", "quiet", "-f", "lavfi", "-i", "nullsrc=s=1x1:d=1", "-only_first_vframe")
	c.FirstVideoFrame = err == nil
	if vaapiDevice != "" && runtime.GOOS == "linux" && c.SupportsHwaccel("vaapi") {
		c.Vaapi = vaapiInfo(func(args ...string) string { o, _ := call(ffmpeg, "", args...); return o.stderr }, vaapiDevice)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	log.Info("ffmpeg geprüft", "pfad", ffmpeg, "version", version.String(), "encoder", c.Encoders(), "decoder", c.Decoders(),
		"filter", c.Filters(), "hwaccels", c.Hwaccels())
	return c, nil
}

func vaapiInfo(stderr func(...string) string, device string) VaapiDevice {
	driver := stderr("-v", "verbose", "-hide_banner", "-init_hw_device", "vaapi=va:"+device)
	vulkan := stderr("-v", "verbose", "-hide_banner", "-init_hw_device", "drm=dr:"+device, "-init_hw_device", "vulkan=vk@dr")
	all := func(names ...string) bool {
		return !slices.ContainsFunc(names, func(n string) bool { return !strings.Contains(vulkan, n) })
	}
	return VaapiDevice{
		AMD:               strings.Contains(driver, "Mesa Gallium driver"),
		InteliHD:          strings.Contains(driver, "Intel iHD driver"),
		Inteli965:         strings.Contains(driver, "Intel i965 driver"),
		VulkanDrmModifier: all("VK_EXT_image_drm_format_modifier"),
		VulkanDrmInterop: all("VK_KHR_external_memory_fd", "VK_EXT_external_memory_dma_buf", "VK_KHR_external_semaphore_fd",
			"VK_EXT_external_memory_host"),
	}
}
