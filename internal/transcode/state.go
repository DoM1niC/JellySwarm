package transcode

import (
	"math"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// JobType ist TranscodingJobType.
type JobType int

const (
	Progressive JobType = iota
	Hls
	Dash
)

// Request fasst BaseEncodingJobOptions, StreamingRequestDto und VideoRequestDto zusammen.
type Request struct {
	ID            dto.ID
	MediaSourceID string
	DeviceID      string
	Container     string
	AudioCodec    string
	VideoCodec    string
	SubtitleCodec string

	EnableAutoStreamCopy bool
	AllowVideoStreamCopy bool
	AllowAudioStreamCopy bool

	AudioSampleRate             *int
	MaxAudioBitDepth            *int
	AudioBitRate                *int
	AudioChannels               *int
	MaxAudioChannels            *int
	TranscodingMaxAudioChannels *int

	Static         bool
	Profile        string
	VideoRangeType string
	Level          string
	CodecTag       string
	Rotation       string

	Framerate        *float64
	MaxFramerate     *float64
	CopyTimestamps   bool
	StartTimeTicks   *int64
	Width            *int
	Height           *int
	MaxWidth         *int
	MaxHeight        *int
	VideoBitRate     *int
	MaxRefFrames     *int
	MaxVideoBitDepth *int

	SubtitleStreamIndex *int
	SubtitleMethod      dto.SubtitleDeliveryMethod
	AudioStreamIndex    *int
	VideoStreamIndex    *int

	RequireAvc           bool
	DeInterlace          bool
	RequireNonAnamorphic bool
	EnableMpegtsM2TsMode bool
	CPUCoreLimit         *int
	LiveStreamID         string
	TranscodeReasons     string
	Context              dto.EncodingContext
	StreamOptions        map[string]string // Schlüssel klein

	EnableAudioVbrEncoding              bool
	AlwaysBurnInSubtitleWhenTranscoding bool

	// StreamingRequestDto
	PlaySessionID            string
	SegmentContainer         string
	SegmentLength            *int
	MinSegments              *int
	Tag                      string
	Params                   string
	CurrentRuntimeTicks      int64
	ActualSegmentLengthTicks int64

	// VideoRequestDto, HlsVideoRequestDto
	EnableSubtitlesInManifest      bool
	EnableTrickplay                bool
	EnableAdaptiveBitrateStreaming bool
}

// NewRequest liefert eine Anfrage mit den Vorgaben des Originals.
func NewRequest() *Request {
	return &Request{EnableAutoStreamCopy: true, AllowVideoStreamCopy: true, AllowAudioStreamCopy: true,
		Context: dto.EncodingContextStreaming, SubtitleMethod: dto.SubtitleDeliveryMethodEncode, StreamOptions: map[string]string{}}
}

func (r *Request) option(name string) string { return r.StreamOptions[strings.ToLower(name)] }

// codecOption liest „h264-profile“ und ersatzweise „profile“.
func (r *Request) codecOption(codec, name string) string {
	if v := r.option(codec + "-" + name); v != "" {
		return v
	}
	return r.option(name)
}

// State fasst EncodingJobInfo und StreamState zusammen.
type State struct {
	Req  *Request
	Type JobType

	IsVideoRequest bool
	IsInputVideo   bool

	MediaSource                  *dto.MediaSourceInfo
	VideoStream                  *dto.MediaStream
	AudioStream                  *dto.MediaStream
	SubtitleStream               *dto.MediaStream
	SubtitleDeliveryMethod       dto.SubtitleDeliveryMethod
	InternalSubtitleStreamOffset int

	VideoType        dto.VideoType
	InputProtocol    dto.MediaProtocol
	InputContainer   string
	InputTimestamp   dto.TransportStreamTimestamp
	MediaPath        string
	RemoteHTTPHeader map[string]string
	RunTimeTicks     *int64
	ReadNative       bool // ReadInputAtNativeFramerate

	OutputVideoCodec    string
	OutputAudioCodec    string
	OutputVideoBitrate  *int
	OutputAudioBitrate  *int
	OutputAudioChannels *int
	OutputContainer     string
	OutputFilePath      string
	OutputVideoSync     string
	InputVideoSync      string
	InputAudioSync      string
	MimeType            string

	SupportedVideoCodecs    []string
	SupportedAudioCodecs    []string
	SupportedSubtitleCodecs []string

	// Rechte des Benutzers (EnableVideo-/EnableAudioPlaybackTranscoding), hier umgekehrt
	NoVideoTranscoding bool
	NoAudioTranscoding bool

	// vor dem Start aufgelöste Dateien
	SubtitlePath    string // herausgezogener Textuntertitel
	SubtitleCharset string
	AttachmentDir   string
	ConcatPath      string

	UserAgent    string
	RequestedURL string
	WaitForPath  string

	reasons []dto.TranscodeReason
}

func (st *State) addReason(r dto.TranscodeReason) {
	for _, x := range st.TranscodeReasons() {
		if x == r {
			return
		}
	}
	st.reasons = append(st.reasons, r)
}

// TranscodeReasons liest die Gründe aus der Anfrage; ist ein Name unbekannt, gilt wie bei Enum.TryParse keiner.
func (st *State) TranscodeReasons() []dto.TranscodeReason {
	if st.reasons == nil {
		st.reasons = []dto.TranscodeReason{}
		for _, t := range strings.Split(st.Req.TranscodeReasons, ",") {
			r, err := dto.ParseEnum[dto.TranscodeReason](strings.TrimSpace(t))
			if err != nil {
				st.reasons = []dto.TranscodeReason{}
				break
			}
			st.reasons = append(st.reasons, r)
		}
	}
	return st.reasons
}

func (st *State) startTicks() int64 { return val(st.Req.StartTimeTicks) }

func (st *State) segmentedLive() bool { return st.Type != Progressive && st.RunTimeTicks == nil }

func (st *State) copyVideo() bool { return isCopyCodec(st.OutputVideoCodec) }
func (st *State) copyAudio() bool { return isCopyCodec(st.OutputAudioCodec) }

func (st *State) staticOrCopy() bool { return st.Req.Static || st.copyVideo() }

func (st *State) totalOutputBitrate() int {
	return val(st.OutputAudioBitrate) + val(st.OutputVideoBitrate)
}

// outputSize sind OutputWidth und OutputHeight.
func (st *State) outputSize() (w, h *int) {
	r := st.Req
	if v := st.VideoStream; v != nil && v.Width != nil && v.Height != nil {
		nw, nh := resize(*v.Width, *v.Height, val(r.Width), val(r.Height), val(r.MaxWidth), val(r.MaxHeight))
		return &nw, &nh
	}
	if !st.IsVideoRequest {
		return nil, nil
	}
	return some(r.MaxWidth, r.Width), some(r.MaxHeight, r.Height)
}

func (st *State) outputAudioSampleRate() *int {
	if st.Req.Static || st.copyAudio() {
		if st.AudioStream != nil {
			return st.AudioStream.SampleRate
		}
		return nil
	}
	return st.Req.AudioSampleRate
}

func (st *State) outputAudioBitDepth() *int {
	if (st.Req.Static || st.copyAudio()) && st.AudioStream != nil {
		return st.AudioStream.BitDepth
	}
	return nil
}

func (st *State) targetVideoLevel() *float64 {
	if st.staticOrCopy() {
		if st.VideoStream != nil {
			return st.VideoStream.Level
		}
		return nil
	}
	return parseFloat(st.requestedLevel(st.actualVideoCodec()))
}

func (st *State) targetFramerate() *float64 {
	if st.staticOrCopy() {
		return refFrameRate(st.VideoStream)
	}
	return some(st.Req.MaxFramerate, st.Req.Framerate)
}

func (st *State) targetVideoProfile() string {
	if st.staticOrCopy() {
		if st.VideoStream != nil {
			return st.VideoStream.Profile
		}
		return ""
	}
	return first(st.requestedProfiles(st.actualVideoCodec()))
}

func (st *State) targetRangeType() dto.VideoRangeType {
	if st.staticOrCopy() {
		return rangeType(st.VideoStream)
	}
	if t, err := dto.ParseEnum[dto.VideoRangeType](first(st.requestedRangeTypes(st.actualVideoCodec()))); err == nil {
		return t
	}
	return dto.VideoRangeTypeUnknown
}

func (st *State) actualVideoCodec() string {
	if st.VideoStream == nil {
		return ""
	}
	if st.copyVideo() {
		return st.VideoStream.Codec
	}
	return st.OutputVideoCodec
}

func (st *State) actualAudioCodec() string {
	if st.AudioStream == nil {
		return ""
	}
	if st.copyAudio() {
		return st.AudioStream.Codec
	}
	return st.OutputAudioCodec
}

func (st *State) deinterlace(codec string, force bool) bool {
	if st.VideoStream == nil || !st.VideoStream.IsInterlaced {
		return false
	}
	return st.Req.DeInterlace || codec != "" && eq(st.Req.codecOption(codec, "deinterlace"), "true") || force
}

func (st *State) requested(direct, codec, name string) string {
	if direct == "" && codec != "" {
		return st.Req.codecOption(codec, name)
	}
	return direct
}

func (st *State) requestedProfiles(codec string) []string {
	return split(st.requested(st.Req.Profile, codec, "profile"))
}

func (st *State) requestedRangeTypes(codec string) []string {
	return split(st.requested(st.Req.VideoRangeType, codec, "rangetype"))
}

func (st *State) requestedCodecTags(codec string) []string {
	return split(st.requested(st.Req.CodecTag, codec, "codectag"))
}

func (st *State) requestedRotations(codec string) []string {
	return split(st.requested(st.Req.Rotation, codec, "rotation"))
}

func (st *State) requestedLevel(codec string) string {
	return st.requested(st.Req.Level, codec, "level")
}

func (st *State) requestedInt(direct *int, codec, name string) *int {
	if direct == nil && codec != "" {
		return parseInt(st.Req.codecOption(codec, name))
	}
	return direct
}

func (st *State) requestedMaxRefFrames(codec string) *int {
	return st.requestedInt(st.Req.MaxRefFrames, codec, "maxrefframes")
}

func (st *State) requestedVideoBitDepth(codec string) *int {
	return st.requestedInt(st.Req.MaxVideoBitDepth, codec, "videobitdepth")
}

func (st *State) requestedAudioBitDepth(codec string) *int {
	return st.requestedInt(st.Req.MaxAudioBitDepth, codec, "audiobitdepth")
}

func (st *State) requestedAudioChannels(codec string) *int {
	if codec != "" {
		if n := parseInt(st.Req.codecOption(codec, "audiochannels")); n != nil {
			return n
		}
	}
	return some(st.Req.MaxAudioChannels, st.Req.AudioChannels, st.Req.TranscodingMaxAudioChannels)
}

// segmentLength ist StreamState.SegmentLength.
func (st *State) segmentLength() int {
	if st.Req.SegmentLength != nil {
		return *st.Req.SegmentLength
	}
	if st.copyVideo() {
		ua := st.UserAgent
		apple := contains(ua, "AppleTV") || contains(ua, "cfnetwork") || contains(ua, "ipad") || contains(ua, "iphone") ||
			contains(ua, "ipod")
		if st.segmentedLive() && !apple {
			return 2 // im Original 3: So lang muss das erste Stück mindestens sein, bevor es ein Bild gibt
		}
		return 6
	}
	return 3
}

// minSegments ist StreamState.MinSegments.
func (st *State) minSegments() int {
	if st.Req.MinSegments != nil {
		return *st.Req.MinSegments
	}
	if st.segmentLength() >= 10 {
		return 2
	}
	return 3
}

func scaled(a, b, c int) int { return round(float64(a) / float64(b) * float64(c)) }

// resize ist DrawingUtils.Resize.
func resize(w, h, width, height, maxW, maxH int) (int, int) {
	if w <= 0 || h <= 0 {
		return w, h
	}
	switch {
	case width > 0 && height > 0:
		w, h = width, height
	case height > 0:
		w, h = scaled(height, h, w), height
	case width > 0:
		w, h = width, scaled(width, w, h)
	}
	if maxH > 0 && maxH < h {
		w, h = scaled(maxH, h, w), maxH
	}
	if maxW > 0 && maxW < w {
		w, h = maxW, scaled(maxW, w, h)
	}
	return w, h
}

var resolutionTable = [][2]int{{416, 365000}, {640, 730000}, {768, 1100000}, {960, 3000000}, {1280, 6000000},
	{1920, 13500000}, {2560, 28000000}, {3840, 50000000}}

// normalizeResolution ist ResolutionNormalizer.Normalize: kleine Bitraten verkleinern das Bild.
func normalizeResolution(inBitrate *int, outBitrate, h264Bitrate int, maxW, maxH *int, fps *float64) (*int, *int) {
	if inBitrate != nil && outBitrate >= *inBitrate && (maxW != nil || maxH != nil) {
		return maxW, maxH
	}
	ref := float32(or(fps, 30))
	scale := 30 / ref
	if ref > 30 {
		scale = 1 / float32(math.Sqrt(float64(ref/30)))
	}
	rate := round(float64(float32(h264Bitrate) * scale))
	for _, c := range resolutionTable {
		if rate > c[1] {
			continue
		}
		w := min(c[0], or(maxW, c[0]))
		if maxW == nil || *maxW != w {
			maxH = nil
		}
		return &w, maxH
	}
	return maxW, maxH
}
