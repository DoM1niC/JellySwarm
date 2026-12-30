package transcode

import (
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// fakeCaps sind Fähigkeiten für Tests. Mit all gibt es alles, sonst nur das Aufgezählte.
type fakeCaps struct {
	all                                  bool
	encoders, decoders, filters, hwaccel []string
	missing                              []string // trotz all nicht vorhanden
	bsf, options                         bool
	version                              Version
	device                               VaapiDevice
	noPause                              bool
}

func (c *fakeCaps) has(l []string, n string) bool {
	return (c.all || slices.Contains(l, n)) && !slices.Contains(c.missing, n)
}
func (c *fakeCaps) HasEncoder(n string) bool                              { return c.has(c.encoders, n) }
func (c *fakeCaps) HasDecoder(n string) bool                              { return c.has(c.decoders, n) }
func (c *fakeCaps) HasFilter(n string) bool                               { return c.has(c.filters, n) }
func (c *fakeCaps) HasHwaccel(n string) bool                              { return c.has(c.hwaccel, n) }
func (c *fakeCaps) HasFilterOption(FilterOption) bool                     { return c.options }
func (c *fakeCaps) HasBitStreamFilterOption(o BitStreamFilterOption) bool { return c.bsf }
func (c *fakeCaps) Version() Version                                      { return c.version }
func (c *fakeCaps) VaapiDevice(string) VaapiDevice                        { return c.device }
func (c *fakeCaps) PauseKey() bool                                        { return !c.noPause }

// defaults sind die Vorgaben der EncodingOptions.
func defaults() *dto.EncodingOptions {
	return &dto.EncodingOptions{EncodingThreadCount: -1, DownMixAudioBoost: 2, DownMixStereoAlgorithm: dto.DownMixStereoAlgorithmsNone,
		MaxMuxingQueueSize: 2048, ThrottleDelaySeconds: 180, SegmentKeepSeconds: 720, VaapiDevice: "/dev/dri/renderD128",
		HardwareAccelerationType: dto.HardwareAccelerationTypeNone, TonemappingAlgorithm: dto.TonemappingAlgorithmBt2390,
		TonemappingMode: dto.TonemappingModeAuto, TonemappingRange: dto.TonemappingRangeAuto, TonemappingPeak: 100,
		VppTonemappingBrightness: 16, VppTonemappingContrast: 1, H264Crf: 23, H265Crf: 28, EncoderPreset: dto.EncoderPresetAuto,
		DeinterlaceMethod: dto.DeinterlaceMethodYadif, EnableDecodingColorDepth10Hevc: true, EnableDecodingColorDepth10Vp9: true,
		EnableEnhancedNvdecDecoder: true, PreferSystemNativeHwDecoder: true, EnableHardwareEncoding: true, EnableSubtitleExtraction: true,
		HardwareDecodingCodecs: []string{"h264", "vc1"},
		AllowOnDemandMetadataBasedKeyframeExtractionForExtensions: []string{"mkv"},
		HlsAudioSeekStrategy: dto.HlsAudioSeekStrategyTrimCopiedAudio}
}

func newHelper(c *fakeCaps, o *dto.EncodingOptions) *EncodingHelper {
	if o == nil {
		o = defaults()
	}
	h := NewEncodingHelper(c, o)
	h.OS, h.Kernel = "linux", ver(6, 6)
	h.exists = func(string) bool { return true }
	return h
}
