package stream

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Reasons sind die Gründe für eine Umwandlung als Flags; die Bits entsprechen TranscodeReason im Original.
type Reasons uint32

const (
	ReasonContainerNotSupported Reasons = 1 << iota
	ReasonVideoCodecNotSupported
	ReasonAudioCodecNotSupported
	ReasonSubtitleCodecNotSupported
	ReasonAudioIsExternal
	ReasonSecondaryAudioNotSupported
	ReasonVideoProfileNotSupported
	ReasonVideoLevelNotSupported
	ReasonVideoResolutionNotSupported
	ReasonVideoBitDepthNotSupported
	ReasonVideoFramerateNotSupported
	ReasonRefFramesNotSupported
	ReasonAnamorphicVideoNotSupported
	ReasonInterlacedVideoNotSupported
	ReasonAudioChannelsNotSupported
	ReasonAudioProfileNotSupported
	ReasonAudioSampleRateNotSupported
	ReasonAudioBitDepthNotSupported
	ReasonContainerBitrateExceedsLimit
	ReasonVideoBitrateNotSupported
	ReasonAudioBitrateNotSupported
	ReasonUnknownVideoStreamInfo
	ReasonUnknownAudioStreamInfo
	ReasonDirectPlayError
	ReasonVideoRangeTypeNotSupported
	ReasonVideoCodecTagNotSupported
	ReasonStreamCountExceedsLimit
	ReasonVideoRotationNotSupported
)

const (
	containerReasons  = ReasonContainerNotSupported | ReasonContainerBitrateExceedsLimit
	audioCodecReasons = ReasonAudioBitrateNotSupported | ReasonAudioChannelsNotSupported | ReasonAudioProfileNotSupported |
		ReasonAudioSampleRateNotSupported | ReasonSecondaryAudioNotSupported | ReasonAudioBitDepthNotSupported | ReasonAudioIsExternal
	audioReasons      = ReasonAudioCodecNotSupported | audioCodecReasons
	videoCodecReasons = ReasonVideoResolutionNotSupported | ReasonAnamorphicVideoNotSupported | ReasonInterlacedVideoNotSupported |
		ReasonVideoBitDepthNotSupported | ReasonVideoBitrateNotSupported | ReasonVideoFramerateNotSupported | ReasonVideoLevelNotSupported |
		ReasonRefFramesNotSupported | ReasonVideoRangeTypeNotSupported | ReasonVideoProfileNotSupported | ReasonVideoRotationNotSupported
	videoReasons        = ReasonVideoCodecNotSupported | videoCodecReasons
	directStreamReasons = audioReasons | ReasonContainerNotSupported | ReasonVideoCodecTagNotSupported
)

// List liefert die einzelnen Gründe in der Reihenfolge des Originals (nach Bit), wie sie in URL und JSON stehen.
func (r Reasons) List() dto.List[dto.TranscodeReason] {
	var l dto.List[dto.TranscodeReason]
	for i, name := range dto.TranscodeReason("").Values() { // nach Bit geordnet
		if r&(1<<i) != 0 {
			l = append(l, dto.TranscodeReason(name))
		}
	}
	return l
}

func (r Reasons) String() string {
	var s []string
	for _, x := range r.List() {
		s = append(s, string(x))
	}
	return strings.Join(s, ",")
}

// reasonFor ordnet einer nicht erfüllten Bedingung den Grund zu; 0, wo das Original keinen kennt.
func reasonFor(c *dto.ProfileCondition) Reasons {
	switch c.Property {
	case dto.ProfileConditionValueAudioBitrate:
		return ReasonAudioBitrateNotSupported
	case dto.ProfileConditionValueAudioChannels:
		return ReasonAudioChannelsNotSupported
	case dto.ProfileConditionValueAudioProfile:
		return ReasonAudioProfileNotSupported
	case dto.ProfileConditionValueAudioSampleRate:
		return ReasonAudioSampleRateNotSupported
	case dto.ProfileConditionValueAudioBitDepth:
		return ReasonAudioBitDepthNotSupported
	case dto.ProfileConditionValueIsSecondaryAudio:
		return ReasonSecondaryAudioNotSupported
	case dto.ProfileConditionValueHeight, dto.ProfileConditionValueWidth:
		return ReasonVideoResolutionNotSupported
	case dto.ProfileConditionValueIsAnamorphic:
		return ReasonAnamorphicVideoNotSupported
	case dto.ProfileConditionValueIsInterlaced:
		return ReasonInterlacedVideoNotSupported
	case dto.ProfileConditionValueNumStreams:
		return ReasonStreamCountExceedsLimit
	case dto.ProfileConditionValueRefFrames:
		return ReasonRefFramesNotSupported
	case dto.ProfileConditionValueVideoBitDepth:
		return ReasonVideoBitDepthNotSupported
	case dto.ProfileConditionValueVideoBitrate:
		return ReasonVideoBitrateNotSupported
	case dto.ProfileConditionValueVideoCodecTag:
		return ReasonVideoCodecTagNotSupported
	case dto.ProfileConditionValueVideoFramerate:
		return ReasonVideoFramerateNotSupported
	case dto.ProfileConditionValueVideoLevel:
		return ReasonVideoLevelNotSupported
	case dto.ProfileConditionValueVideoProfile:
		return ReasonVideoProfileNotSupported
	case dto.ProfileConditionValueVideoRangeType:
		return ReasonVideoRangeTypeNotSupported
	case dto.ProfileConditionValueVideoRotation:
		return ReasonVideoRotationNotSupported
	}
	return 0
}
