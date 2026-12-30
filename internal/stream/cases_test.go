package stream

import "git.3dns.eu/3DNS/instant-server/internal/dto"

// Alle InlineData-Zeilen aus StreamBuilderTests.cs (Jellyfin 12.4). method "" steht für null: nicht geprüft.
type builderCase struct {
	device, source string
	method         dto.PlayMethod
	reasons        Reasons
	mode, protocol string
}

var simpleCases = []builderCase{
	// Chrome
	{"Chrome", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                // #6450
	{"Chrome", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},                           // #6450
	{"Chrome", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},                           // #6450
	{"Chrome", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodTranscode, ReasonAudioIsExternal, "DirectStream", "HLS.mp4"},                               // #6450
	{"Chrome", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},                               // #6450
	{"Chrome", "mkv-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Chrome", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Chrome", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},
	{"Chrome", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},
	{"Chrome", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported, "Remux", "HLS.mp4"},                                       // #6450
	{"Chrome", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Chrome", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                             // #6450
	{"Chrome", "mp4-h264-hi10p-aac-5000k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Chrome", "mkv-h264-hi10p-aac-5000k-brokenfps", dto.PlayMethodTranscode, ReasonContainerNotSupported, "Remux", "HLS.mp4"},
	{"Chrome", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Chrome", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoRangeTypeNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Chrome", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoRangeTypeNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Chrome", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Chrome", "numstreams-32", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Chrome", "numstreams-33", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	// Firefox
	{"Firefox", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                // #6450
	{"Firefox", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},                           // #6450
	{"Firefox", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},                           // #6450
	{"Firefox", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodTranscode, ReasonAudioIsExternal, "DirectStream", "HLS.mp4"},                               // #6450
	{"Firefox", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},                               // #6450
	{"Firefox", "mkv-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Firefox", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonSecondaryAudioNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported, "Remux", "HLS.mp4"},                                       // #6450
	{"Firefox", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Firefox", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                             // #6450
	{"Firefox", "mp4-h264-hi10p-aac-5000k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoProfileNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mkv-h264-hi10p-aac-5000k-brokenfps", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoProfileNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	// Safari
	{"SafariNext", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                               // #6450
	{"SafariNext", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                           // #6450
	{"SafariNext", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                        // #6450
	{"SafariNext", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                        // #6450
	{"SafariNext", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                               // #6450
	{"SafariNext", "mkv-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},             // #6450
	{"SafariNext", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported, "Remux", "HLS.mp4"},                                                 // #6450
	{"SafariNext", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},    // #6450
	{"SafariNext", "mp4-hevc-ac3-aacExt-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"SafariNext", "mp4-h264-hi10p-aac-5000k", dto.PlayMethodTranscode, ReasonVideoProfileNotSupported, "Remux", "HLS.mp4"},
	{"SafariNext", "mkv-h264-hi10p-aac-5000k-brokenfps", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoProfileNotSupported, "Remux", "HLS.mp4"},
	{"SafariNext", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"SafariNext", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},
	{"SafariNext", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},
	{"SafariNext", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},
	// AndroidPixel
	{"AndroidPixel", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},        // #6450
	{"AndroidPixel", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},    // #6450
	{"AndroidPixel", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""}, // #6450
	{"AndroidPixel", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},        // #6450
	{"AndroidPixel", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"AndroidPixel", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	// Yatse
	{"Yatse", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                      // #6450
	{"Yatse", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""}, // #6450
	{"Yatse", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""}, // #6450
	{"Yatse", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Yatse", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                         // #6450
	{"Yatse", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""},        // Full transcode because profile only has ts which does not allow hevc
	{"Yatse", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonSecondaryAudioNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow hevc
	// RokuSSPlus
	{"RokuSSPlus", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                   // #6450
	{"RokuSSPlus", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},                              // #6450
	{"RokuSSPlus", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                            // #6450 should be DirectPlay
	{"RokuSSPlus", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},                                  // #6450
	{"RokuSSPlus", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                  // #6450
	{"RokuSSPlus", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow hevc
	{"RokuSSPlus", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                           // #6450
	{"RokuSSPlus", "mp4-hevc-ac3-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""},     // Full transcode because profile only has ts which does not allow hevc
	// JellyfinMediaPlayer
	{"JellyfinMediaPlayer", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},     // #6450
	{"JellyfinMediaPlayer", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""}, // #6450
	{"JellyfinMediaPlayer", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},     // #6450
	{"JellyfinMediaPlayer", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"JellyfinMediaPlayer", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"JellyfinMediaPlayer", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},    // #6450
	{"JellyfinMediaPlayer", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},    // #6450
	{"JellyfinMediaPlayer", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""}, // #6450
	// Non-HLS Progressive transcoding
	{"Chrome-NoHLS", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                   // #6450
	{"Chrome-NoHLS", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "http"}, // #6450
	{"Chrome-NoHLS", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "http"}, // #6450
	{"Chrome-NoHLS", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodTranscode, ReasonAudioIsExternal, "Remux", "http"},            // #6450
	{"Chrome-NoHLS", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "http"},     // #6450
	{"Chrome-NoHLS", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported, "Transcode", "http"},
	{"Chrome-NoHLS", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "http"},
	{"Chrome-NoHLS", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonSecondaryAudioNotSupported, "Transcode", "http"},
	{"Chrome-NoHLS", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "http"}, // webm requested, aac not supported
	{"Chrome-NoHLS", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "http"}, // #6450
	{"Chrome-NoHLS", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", "http"},                                                             // #6450
	// TranscodeMedia
	{"TranscodeMedia", "mp4-h264-aac-vtt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.mp4"},
	{"TranscodeMedia", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "HLS.mp4"},
	{"TranscodeMedia", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.mp4"},
	{"TranscodeMedia", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "HLS.mp4"},
	{"TranscodeMedia", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.mp4"},
	{"TranscodeMedia", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "HLS.mp4"},
	{"TranscodeMedia", "mp4-hevc-ac3-aacDef-srt-15200k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.mp4"},
	{"TranscodeMedia", "mkv-av1-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "http"},
	{"TranscodeMedia", "mkv-av1-vorbis-srt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "http"},
	{"TranscodeMedia", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "http"},
	{"TranscodeMedia", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported | ReasonDirectPlayError, "DirectStream", "http"},
	{"TranscodeMedia", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "http"},
	// DirectMedia
	{"DirectMedia", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"DirectMedia", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"DirectMedia", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"DirectMedia", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	// LowBandwidth
	{"LowBandwidth", "mp4-h264-aac-vtt-2600k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"LowBandwidth", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	// Null
	{"Null", "mp4-h264-aac-vtt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mp4-h264-ac3-aac-srt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mp4-h264-ac3-srt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mp4-hevc-aac-srt-15200k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mp4-hevc-ac3-aac-srt-15200k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mkv-vp9-aac-srt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mkv-vp9-ac3-srt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	{"Null", "mkv-vp9-vorbis-vtt-2600k", "", ReasonContainerBitrateExceedsLimit, "DirectStream", ""},
	// AndroidTV
	{"AndroidTVExoPlayer", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow vp9
	{"AndroidTVExoPlayer", "mp4-hevc-aac-4000k-r180", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                        // #13712
	// AndroidTV NoHevcRotation
	{"AndroidTVExoPlayer-NoHevcRotation", "mp4-hevc-aac-4000k-r180", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonVideoRotationNotSupported, "Transcode", ""}, // #13712
	// Tizen 3 Stereo
	{"Tizen3-stereo", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-dts-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-truehd-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported | ReasonAudioChannelsNotSupported, "Transcode", ""},
	{"Tizen3-stereo", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonVideoBitrateNotSupported | ReasonVideoRangeTypeNotSupported | ReasonAudioChannelsNotSupported, "Transcode", ""},
	{"Tizen3-stereo", "numstreams-32", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "numstreams-33", dto.PlayMethodTranscode, ReasonStreamCountExceedsLimit, "Remux", ""},
	// Tizen 4 4K 5.1
	{"Tizen4-4K-5.1", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-dts-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-truehd-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported, "Transcode", ""},
	{"Tizen4-4K-5.1", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported, "Transcode", ""},
	{"Tizen4-4K-5.1", "numstreams-32", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "numstreams-33", dto.PlayMethodTranscode, ReasonStreamCountExceedsLimit, "Remux", ""},
	// WebOS 23
	{"WebOS-23", "mkv-dvhe.08-eac3-15200k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported, "Remux", ""},
	{"WebOS-23", "mp4-dvh1.05-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"WebOS-23", "mp4-dvhe.08-eac3-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"WebOS-23", "mkv-dvhe.05-eac3-28000k", dto.PlayMethodTranscode, ReasonVideoRangeTypeNotSupported, "Remux", ""},
}

var firstExplicitCases = []builderCase{
	// Chrome
	{"Chrome", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                         // #6450
	{"Chrome", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},    // #6450
	{"Chrome", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450 <BUG: this is direct played>
	{"Chrome", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Chrome", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},        // #6450
	{"Chrome", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Chrome", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},
	{"Chrome", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported, "Remux", "HLS.mp4"},                                       // #6450
	{"Chrome", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Chrome", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", "HLS.mp4"},                                                             // #6450
	// Firefox
	{"Firefox", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                         // #6450
	{"Firefox", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},    // #6450
	{"Firefox", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Firefox", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"},        // #6450
	{"Firefox", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", "HLS.mp4"},
	{"Firefox", "mkv-vp9-aac-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported, "Remux", "HLS.mp4"},                                       // #6450
	{"Firefox", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonContainerNotSupported | ReasonAudioCodecNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	{"Firefox", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                    // #6450
	// Safari
	{"SafariNext", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                               // #6450
	{"SafariNext", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                           // #6450
	{"SafariNext", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                        // #6450
	{"SafariNext", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                        // #6450
	{"SafariNext", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                                                               // #6450
	{"SafariNext", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported, "Remux", "HLS.mp4"},                                                 // #6450
	{"SafariNext", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"},    // #6450
	{"SafariNext", "mp4-hevc-ac3-aacExt-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecTagNotSupported | ReasonAudioChannelsNotSupported, "DirectStream", "HLS.mp4"}, // #6450
	// AndroidPixel
	{"AndroidPixel", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},        // #6450
	{"AndroidPixel", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""}, // #6450
	{"AndroidPixel", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},        // #6450
	{"AndroidPixel", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	{"AndroidPixel", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonContainerBitrateExceedsLimit, "Transcode", ""},
	// Yatse
	{"Yatse", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                         // #6450
	{"Yatse", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},    // #6450
	{"Yatse", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""}, // #6450
	{"Yatse", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Yatse", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                  // #6450
	{"Yatse", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow hevc
	// RokuSSPlus
	{"RokuSSPlus", "mp4-h264-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                   // #6450
	{"RokuSSPlus", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},                              // #6450 should be DirectPlay
	{"RokuSSPlus", "mp4-h264-ac3-aacDef-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},                           // #6450
	{"RokuSSPlus", "mp4-h264-ac3-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},                                  // #6450
	{"RokuSSPlus", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                                                  // #6450
	{"RokuSSPlus", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow hevc
	{"RokuSSPlus", "mp4-hevc-ac3-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""},     // Full transcode because profile only has ts which does not allow hevc
	// JellyfinMediaPlayer
	{"JellyfinMediaPlayer", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                          // #6450
	{"JellyfinMediaPlayer", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                      // #6450
	{"JellyfinMediaPlayer", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},                                          // #6450
	{"JellyfinMediaPlayer", "mp4-hevc-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""},     // #6450
	{"JellyfinMediaPlayer", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonContainerBitrateExceedsLimit, "Transcode", ""}, // #6450
	{"JellyfinMediaPlayer", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                    // #6450
	{"JellyfinMediaPlayer", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                    // #6450
	{"JellyfinMediaPlayer", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},                                 // #6450
	// AndroidTV
	{"AndroidTVExoPlayer", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"AndroidTVExoPlayer", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonAudioCodecNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow vp9
	// Tizen 3 Stereo
	{"Tizen3-stereo", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-h264-dts-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mp4-hevc-truehd-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen3-stereo", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	// Tizen 4 4K 5.1
	{"Tizen4-4K-5.1", "mp4-h264-aac-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-h264-dts-srt-2600k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-truehd-srt-15200k", dto.PlayMethodTranscode, ReasonAudioCodecNotSupported, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-ac3-srt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
	{"Tizen4-4K-5.1", "mkv-vp9-vorbis-vtt-2600k", dto.PlayMethodDirectPlay, 0, "DirectStream", ""},
}

var explicitCases = []builderCase{
	// Chrome
	{"Chrome", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"}, // #6450
	{"Chrome", "mp4-h264-ac3-aac-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},
	{"Chrome", "mp4-h264-ac3-aacExt-srt-2600k", dto.PlayMethodTranscode, ReasonAudioIsExternal, "DirectStream", "HLS.mp4"}, // #6450
	{"Chrome", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},
	// Firefox
	{"Firefox", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"}, // #6450
	{"Firefox", "mp4-h264-ac3-aac-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", "HLS.mp4"},
	{"Firefox", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonSecondaryAudioNotSupported, "Transcode", "HLS.mp4"},
	// Yatse
	{"Yatse", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""}, // #6450
	{"Yatse", "mp4-h264-ac3-aac-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	{"Yatse", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported | ReasonSecondaryAudioNotSupported, "Transcode", ""}, // Full transcode because profile only has ts which does not allow hevc
	// RokuSSPlus
	{"RokuSSPlus", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},  // #6450
	{"RokuSSPlus", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""}, // #6450
	// no streams
	{"Chrome", "no-streams", dto.PlayMethodTranscode, ReasonVideoCodecNotSupported, "Transcode", "HLS.mp4"}, // #6450
	// AndroidTV
	{"AndroidTVExoPlayer", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	{"AndroidTVExoPlayer", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodDirectPlay, 0, "Remux", ""},
	// Tizen 3 Stereo
	{"Tizen3-stereo", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	{"Tizen3-stereo", "mp4-h264-ac3-aac-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	{"Tizen3-stereo", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	// Tizen 4 4K 5.1
	{"Tizen4-4K-5.1", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	{"Tizen4-4K-5.1", "mp4-h264-ac3-aac-aac-srt-2600k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	{"Tizen4-4K-5.1", "mp4-hevc-ac3-aac-srt-15200k", dto.PlayMethodTranscode, ReasonSecondaryAudioNotSupported, "Remux", ""},
	// TranscodeMedia
	{"TranscodeMedia", "mp4-h264-ac3-aac-srt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.mp4"},
	{"TranscodeMedia", "mp4-h264-ac3-aac-mp3-srt-2600k", dto.PlayMethodTranscode, ReasonDirectPlayError, "Remux", "HLS.ts"},
}
