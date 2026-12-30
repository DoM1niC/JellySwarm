package stream

import (
	"cmp"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// videoValues sind die Eigenschaften, gegen die Bedingungen für Video geprüft werden. nil heißt unbekannt.
type videoValues struct {
	width, height, bitDepth, bitrate, packetLength, refFrames, rotation *int
	numStreams, numVideoStreams, numAudioStreams                        *int
	level, framerate                                                    *float64
	profile, codecTag                                                   string
	rangeType                                                           dto.VideoRangeType
	anamorphic, interlaced, avc                                         *bool
	timestamp                                                           *dto.TransportStreamTimestamp
}

func videoValuesOf(src *dto.MediaSourceInfo, v *dto.MediaStream) videoValues {
	r := videoValues{
		numStreams:      dto.P(len(src.MediaStreams)),
		numVideoStreams: streamCount(src, dto.MediaStreamTypeVideo),
		numAudioStreams: streamCount(src, dto.MediaStreamTypeAudio),
		framerate:       dto.P(0.0),
		timestamp:       dto.P(dto.TransportStreamTimestampNone),
	}
	if v == nil {
		return r
	}
	r.width, r.height, r.bitDepth, r.bitrate = v.Width, v.Height, v.BitDepth, v.BitRate
	r.packetLength, r.refFrames, r.rotation = v.PacketLength, v.RefFrames, v.Rotation
	r.level, r.profile, r.codecTag = v.Level, v.Profile, v.CodecTag
	if f := referenceFrameRate(v); f != nil {
		r.framerate = dto.P(float64(*f))
	}
	_, r.rangeType = VideoRange(v)
	r.anamorphic, r.interlaced, r.avc = v.IsAnamorphic, &v.IsInterlaced, v.IsAVC
	r.timestamp = src.Timestamp
	return r
}

// satisfied prüft eine Bedingung; unbekannte Eigenschaften gelten als erfüllt.
func (v *videoValues) satisfied(c *dto.ProfileCondition) bool {
	switch c.Property {
	case dto.ProfileConditionValueIsInterlaced:
		return satisfiesBool(c, v.interlaced)
	case dto.ProfileConditionValueIsAnamorphic:
		return satisfiesBool(c, v.anamorphic)
	case dto.ProfileConditionValueIsAvc:
		return satisfiesBool(c, v.avc)
	case dto.ProfileConditionValueVideoFramerate:
		return satisfiesNumber(c, v.framerate, parseFloat)
	case dto.ProfileConditionValueVideoLevel:
		return satisfiesNumber(c, v.level, parseFloat)
	case dto.ProfileConditionValueVideoProfile:
		return satisfiesText(c, v.profile)
	case dto.ProfileConditionValueVideoRangeType:
		return satisfiesRange(c, v.rangeType)
	case dto.ProfileConditionValueVideoCodecTag:
		return satisfiesText(c, v.codecTag)
	case dto.ProfileConditionValuePacketLength:
		return satisfiesNumber(c, v.packetLength, parseInt)
	case dto.ProfileConditionValueVideoBitDepth:
		return satisfiesNumber(c, v.bitDepth, parseInt)
	case dto.ProfileConditionValueVideoBitrate:
		return satisfiesNumber(c, v.bitrate, parseInt)
	case dto.ProfileConditionValueHeight:
		return satisfiesNumber(c, v.height, parseInt)
	case dto.ProfileConditionValueWidth:
		return satisfiesNumber(c, v.width, parseInt)
	case dto.ProfileConditionValueRefFrames:
		return satisfiesNumber(c, v.refFrames, parseInt)
	case dto.ProfileConditionValueNumStreams:
		return satisfiesNumber(c, v.numStreams, parseInt)
	case dto.ProfileConditionValueNumAudioStreams:
		return satisfiesNumber(c, v.numAudioStreams, parseInt)
	case dto.ProfileConditionValueNumVideoStreams:
		return satisfiesNumber(c, v.numVideoStreams, parseInt)
	case dto.ProfileConditionValueVideoTimestamp:
		return satisfiesTimestamp(c, v.timestamp)
	case dto.ProfileConditionValueVideoRotation:
		return satisfiesNumber(c, v.rotation, parseInt)
	}
	return true
}

func (v *videoValues) all(l []dto.ProfileCondition) bool {
	for i := range l {
		if !v.satisfied(&l[i]) {
			return false
		}
	}
	return true
}

// failures sammelt die Gründe aller nicht erfüllten Bedingungen.
func (v *videoValues) failures(l []dto.ProfileCondition) (r Reasons) {
	for i := range l {
		if !v.satisfied(&l[i]) {
			r |= reasonFor(&l[i])
		}
	}
	return r
}

// audioValues sind die Eigenschaften einer Tonspur; video sagt, ob sie zu einem Video gehört.
type audioValues struct {
	channels, bitrate, sampleRate, bitDepth *int
	profile                                 string
	secondary                               *bool
	video                                   bool
}

func audioValuesOf(a *dto.MediaStream, video bool, secondary *bool) audioValues {
	if a == nil {
		return audioValues{video: video, secondary: secondary}
	}
	return audioValues{a.Channels, a.BitRate, a.SampleRate, a.BitDepth, a.Profile, secondary, video}
}

func (v *audioValues) satisfied(c *dto.ProfileCondition) bool {
	switch c.Property {
	case dto.ProfileConditionValueAudioBitrate:
		return satisfiesNumber(c, v.bitrate, parseInt)
	case dto.ProfileConditionValueAudioChannels:
		return satisfiesNumber(c, v.channels, parseInt)
	case dto.ProfileConditionValueAudioSampleRate:
		return satisfiesNumber(c, v.sampleRate, parseInt)
	case dto.ProfileConditionValueAudioBitDepth:
		return satisfiesNumber(c, v.bitDepth, parseInt)
	case dto.ProfileConditionValueAudioProfile:
		if v.video {
			return satisfiesText(c, v.profile)
		}
	case dto.ProfileConditionValueIsSecondaryAudio:
		if v.video {
			return satisfiesBool(c, v.secondary)
		}
	}
	panic(invalid("Bedingung " + string(c.Property) + " passt nicht zu Ton"))
}

func (v *audioValues) all(l []dto.ProfileCondition) bool {
	for i := range l {
		if !v.satisfied(&l[i]) {
			return false
		}
	}
	return true
}

func (v *audioValues) failures(l []dto.ProfileCondition) (r Reasons) {
	for i := range l {
		if !v.satisfied(&l[i]) {
			r |= reasonFor(&l[i])
		}
	}
	return r
}

// ImageConditionSatisfied prüft eine Bedingung für ein Bild.
func ImageConditionSatisfied(c dto.ProfileCondition, width, height *int) (ok bool, err error) {
	defer catch(&err)
	c.Condition, c.Property = def(c.Condition), def(c.Property)
	switch c.Property {
	case dto.ProfileConditionValueHeight:
		return satisfiesNumber(&c, height, parseInt), nil
	case dto.ProfileConditionValueWidth:
		return satisfiesNumber(&c, width, parseInt), nil
	}
	return false, invalid("Bedingung " + string(c.Property) + " passt nicht zu Bildern")
}

func unexpected(c *dto.ProfileCondition) bool {
	panic(invalid("Vergleich " + string(c.Condition) + " passt nicht zu " + string(c.Property)))
}

func satisfiesNumber[T cmp.Ordered](c *dto.ProfileCondition, v *T, parse func(string) (T, bool)) bool {
	if v == nil {
		return !c.IsRequired
	}
	if c.Condition == dto.ProfileConditionTypeEqualsAny {
		for s := range strings.SplitSeq(c.Value, "|") {
			if n, ok := parse(s); ok && n == *v {
				return true
			}
		}
		return false
	}
	want, ok := parse(c.Value)
	if !ok {
		return false
	}
	switch c.Condition {
	case dto.ProfileConditionTypeEquals:
		return *v == want
	case dto.ProfileConditionTypeNotEquals:
		return *v != want
	case dto.ProfileConditionTypeGreaterThanEqual:
		return *v >= want
	case dto.ProfileConditionTypeLessThanEqual:
		return *v <= want
	}
	return unexpected(c)
}

func satisfiesText(c *dto.ProfileCondition, v string) bool {
	if v == "" {
		return !c.IsRequired
	}
	switch c.Condition {
	case dto.ProfileConditionTypeEqualsAny:
		return containsFold(strings.Split(c.Value, "|"), v)
	case dto.ProfileConditionTypeEquals:
		return equal(v, c.Value)
	case dto.ProfileConditionTypeNotEquals:
		return !equal(v, c.Value)
	}
	return unexpected(c)
}

func satisfiesBool(c *dto.ProfileCondition, v *bool) bool {
	if v == nil {
		return !c.IsRequired
	}
	want, ok := parseBool(c.Value)
	if !ok {
		return false
	}
	switch c.Condition {
	case dto.ProfileConditionTypeEquals:
		return *v == want
	case dto.ProfileConditionTypeNotEquals:
		return *v != want
	}
	return unexpected(c)
}

func satisfiesTimestamp(c *dto.ProfileCondition, v *dto.TransportStreamTimestamp) bool {
	if v == nil {
		return !c.IsRequired
	}
	want, err := dto.ParseEnum[dto.TransportStreamTimestamp](strings.TrimSpace(c.Value))
	if err != nil {
		panic(invalid("Wert „" + c.Value + "“ passt nicht zu " + string(c.Property)))
	}
	switch c.Condition {
	case dto.ProfileConditionTypeEquals:
		return def(*v) == want
	case dto.ProfileConditionTypeNotEquals:
		return def(*v) != want
	}
	return unexpected(c)
}

func satisfiesRange(c *dto.ProfileCondition, v dto.VideoRangeType) bool {
	if v == "" || v == dto.VideoRangeTypeUnknown {
		return !c.IsRequired
	}
	// HDR10+ enthält HDR10.
	if v == dto.VideoRangeTypeHDR10Plus && satisfiesRange(c, dto.VideoRangeTypeHDR10) {
		return true
	}
	if c.Condition == dto.ProfileConditionTypeEqualsAny {
		for s := range strings.SplitSeq(c.Value, "|") {
			if w, err := dto.ParseEnum[dto.VideoRangeType](strings.TrimSpace(s)); err == nil && w == v {
				return true
			}
		}
		return false
	}
	want, err := dto.ParseEnum[dto.VideoRangeType](strings.TrimSpace(c.Value))
	if err != nil {
		return false
	}
	switch c.Condition {
	case dto.ProfileConditionTypeEquals:
		return v == want
	case dto.ProfileConditionTypeNotEquals:
		return v != want
	}
	return unexpected(c)
}
