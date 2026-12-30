package config

import (
	"runtime"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Die Vorgabewerte stehen im Original in den Konstruktoren der Klassen.

func defaultServer() *dto.ServerConfiguration {
	leer := func(art string, ohne, ohneBild []string) dto.MetadataOptions {
		if ohne == nil {
			ohne = []string{}
		}
		if ohneBild == nil {
			ohneBild = []string{}
		}
		return dto.MetadataOptions{ItemType: art, DisabledMetadataFetchers: ohne, DisabledImageFetchers: ohneBild, DisabledMetadataSavers: []string{},
			LocalMetadataReaderOrder: []string{}, MetadataFetcherOrder: []string{}, ImageFetcherOrder: []string{}}
	}
	omdb, adb := []string{"The Open Movie Database"}, []string{"TheAudioDB"}
	return &dto.ServerConfiguration{
		LogFileRetentionDays: 3, EnableNormalizedItemByNameIds: true, QuickConnectAvailable: true, EnableCaseSensitiveItemIds: true, DisableLiveTvChannelUserDataName: true,
		PreferredMetadataLanguage: "en", MetadataCountryCode: "US",
		SortReplaceCharacters: dto.List[string]{".", "+", "%"}, SortRemoveCharacters: dto.List[string]{",", "&", "-", "{", "}", "'"}, SortRemoveWords: dto.List[string]{"the", "a", "an"},
		MinResumePct: 5, MaxResumePct: 90, MinResumeDurationSeconds: 300, MinAudiobookResume: 5, MaxAudiobookResume: 5, LibraryMonitorDelay: 60, LibraryUpdateDuration: 30,
		CacheSize: runtime.NumCPU() * 100, ImageSavingConvention: dto.ImageSavingConventionLegacy, SkipDeserializationForBasicTypes: true, UICulture: "en-US",
		MetadataOptions: dto.List[dto.MetadataOptions]{leer("Book", nil, nil), leer("Movie", nil, nil), leer("MusicVideo", omdb, omdb), leer("Series", nil, nil), leer("MusicAlbum", adb, nil),
			leer("MusicArtist", adb, nil), leer("BoxSet", nil, nil), leer("Season", nil, nil), leer("Episode", nil, nil)},
		DisplaySpecialsWithinSeasons: true, EnableExternalContentInSuggestions: true, EnableSlowResponseWarning: true, SlowResponseThresholdMs: 500, CorsHosts: dto.List[string]{"*"},
		ActivityLogRetentionDays: dto.P(30), AllowClientLogUpload: true, ChapterImageResolution: dto.ImageResolutionMatchSource,
		TrickplayOptions: dto.TrickplayOptions{ScanBehavior: dto.TrickplayScanBehaviorNonBlocking, ProcessPriority: dto.ProcessPriorityClassBelowNormal, Interval: 10000,
			WidthResolutions: dto.List[int]{320}, TileWidth: 10, TileHeight: 10, Qscale: 4, JpegQuality: 90, ProcessThreads: 1},
	}
}

func defaultNetwork() *dto.NetworkConfiguration {
	return &dto.NetworkConfiguration{InternalHttpPort: 8096, InternalHttpsPort: 8920, PublicHttpPort: 8096, PublicHttpsPort: 8920, AutoDiscovery: true, EnableIPv4: true,
		EnableRemoteAccess: true, IgnoreVirtualInterfaces: true, VirtualInterfaceNames: dto.List[string]{"veth"}}
}

func defaultEncoding() *dto.EncodingOptions {
	return &dto.EncodingOptions{EncodingThreadCount: -1, DownMixAudioBoost: 2, DownMixStereoAlgorithm: dto.DownMixStereoAlgorithmsNone, MaxMuxingQueueSize: 2048, ThrottleDelaySeconds: 180,
		SegmentKeepSeconds: 720, HardwareAccelerationType: dto.HardwareAccelerationTypeNone, VaapiDevice: "/dev/dri/renderD128", TonemappingAlgorithm: dto.TonemappingAlgorithmBt2390,
		TonemappingMode: dto.TonemappingModeAuto, TonemappingRange: dto.TonemappingRangeAuto, TonemappingPeak: 100, VppTonemappingBrightness: 16, VppTonemappingContrast: 1,
		H264Crf: 23, H265Crf: 28, EncoderPreset: dto.EncoderPresetAuto, DeinterlaceMethod: dto.DeinterlaceMethodYadif, EnableDecodingColorDepth10Hevc: true, EnableDecodingColorDepth10Vp9: true,
		EnableEnhancedNvdecDecoder: true, PreferSystemNativeHwDecoder: true, EnableHardwareEncoding: true, EnableSubtitleExtraction: true, SubtitleExtractionTimeoutMinutes: 30,
		HardwareDecodingCodecs: []string{"h264", "vc1"}, AllowOnDemandMetadataBasedKeyframeExtractionForExtensions: []string{"mkv"}, HlsAudioSeekStrategy: dto.HlsAudioSeekStrategyTrimCopiedAudio}
}

func defaultLiveTv() *dto.LiveTvOptions {
	return &dto.LiveTvOptions{TunerHosts: []dto.TunerHostInfo{}, ListingProviders: []dto.ListingsProviderInfo{}, MediaLocationsCreated: []string{},
		RecordingPostProcessorArguments: `"{path}"`, SaveRecordingNFO: true, SaveRecordingImages: true}
}

func defaultNfo() *dto.XbmcMetadataOptions {
	return &dto.XbmcMetadataOptions{ReleaseDateFormat: "yyyy-MM-dd", SaveImagePathsInNfo: true, EnablePathSubstitution: true}
}

// DefaultLibraryOptions sind die Vorgaben einer Bibliothek.
func DefaultLibraryOptions() *dto.LibraryOptions {
	o := new(dto.LibraryOptions)
	o.SetDefaults()
	return o
}
