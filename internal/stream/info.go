package stream

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Option ist eine Angabe wie „h264-level=41“, die unverändert in die Adresse kommt.
type Option struct{ Name, Value string }

// Info beschreibt den gewählten Weg (StreamInfo).
type Info struct {
	ItemID           dto.ID
	PlayMethod       dto.PlayMethod
	Context          dto.EncodingContext
	MediaType        dto.DlnaProfileType
	Container        string
	SubProtocol      dto.MediaStreamProtocol
	TranscodeReasons Reasons

	StartPositionTicks         int64
	RunTimeTicks               *int64
	SegmentLength, MinSegments *int

	RequireAVC, RequireNonAnamorphic         bool
	CopyTimestamps, EstimateContentLength    bool
	EnableMpegtsM2TsMode                     bool
	EnableSubtitlesInManifest                bool
	EnableAudioVbrEncoding                   bool
	AlwaysBurnInSubtitleWhenTranscoding      bool
	TranscodeSeekInfo                        dto.TranscodeSeekInfo
	AudioCodecs, VideoCodecs, SubtitleCodecs []string
	AudioStreamIndex, SubtitleStreamIndex    *int
	TranscodingMaxAudioChannels              *int
	GlobalMaxAudioChannels                   *int
	AudioBitrate, AudioSampleRate            *int
	VideoBitrate, MaxWidth, MaxHeight        *int
	MaxFramerate                             *float32
	SubtitleDeliveryMethod                   dto.SubtitleDeliveryMethod
	SubtitleFormat                           string
	DeviceProfile                            *dto.DeviceProfile
	DeviceProfileID, DeviceID, PlaySessionID string
	MediaSource                              *dto.MediaSourceInfo // zeigt auf die übergebene Quelle
	StreamOptions                            []Option             // in der Reihenfolge des ersten Setzens
}

// newInfo setzt die Vorgabewerte des Originals.
func newInfo() *Info {
	return &Info{
		PlayMethod:             dto.PlayMethodTranscode,
		Context:                dto.EncodingContextStreaming,
		MediaType:              dto.DlnaProfileTypeAudio,
		SubProtocol:            dto.MediaStreamProtocolHttp,
		TranscodeSeekInfo:      dto.TranscodeSeekInfoAuto,
		SubtitleDeliveryMethod: dto.SubtitleDeliveryMethodEncode,
	}
}

func (i *Info) MediaSourceID() string {
	if i.MediaSource == nil {
		return ""
	}
	return i.MediaSource.Id
}

// IsDirectStream: Die Datei geht unverändert an den Client (auch bei DirectPlay).
func (i *Info) IsDirectStream() bool {
	if i.MediaSource != nil {
		if t := i.MediaSource.VideoType; t != nil && (*t == dto.VideoTypeDvd || *t == dto.VideoTypeBluRay) {
			return false
		}
	}
	return i.PlayMethod == dto.PlayMethodDirectStream || i.PlayMethod == dto.PlayMethodDirectPlay
}

// SetOption setzt „kennung-name“, ohne Kennung nur „name“. Die Schreibung des ersten Setzens bleibt.
func (i *Info) SetOption(qualifier, name, value string) {
	if qualifier != "" {
		name = qualifier + "-" + name
	}
	for n := range i.StreamOptions {
		if equal(i.StreamOptions[n].Name, name) {
			i.StreamOptions[n].Value = value
			return
		}
	}
	i.StreamOptions = append(i.StreamOptions, Option{name, value})
}

// Option liest „kennung-name“, ersatzweise „name“.
func (i *Info) Option(qualifier, name string) string {
	if v := i.option(qualifier + "-" + name); v != "" {
		return v
	}
	return i.option(name)
}

func (i *Info) option(name string) string {
	for _, o := range i.StreamOptions {
		if equal(o.Name, name) {
			return o.Value
		}
	}
	return ""
}

// ToURL baut die Adresse, unter der der Client den Strom abruft. query wird unverändert angehängt („&a=b“).
func (i *Info) ToURL(baseURL, accessToken, query string) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(baseURL, "/"))
	if i.MediaType == dto.DlnaProfileTypeAudio {
		b.WriteString("/audio/")
	} else {
		b.WriteString("/videos/")
	}
	b.WriteString(i.ItemID.Dashed())
	hls := i.SubProtocol == dto.MediaStreamProtocolHls
	if hls {
		b.WriteString("/master.m3u8")
	} else {
		b.WriteString("/stream")
		if i.Container != "" {
			b.WriteString("." + i.Container)
		}
	}

	next := byte('?')
	add := func(name, value string) {
		b.WriteByte(next)
		next = '&'
		b.WriteString(name + "=" + value)
	}
	text := func(name, value string) {
		if value != "" {
			add(name, value)
		}
	}
	number := func(name string, value *int) {
		if value != nil {
			add(name, strconv.Itoa(*value))
		}
	}
	flag := func(name string, value bool) {
		if value {
			add(name, formatBool(value))
		}
	}
	list := func(name string, value []string) {
		if len(value) > 0 {
			add(name, strings.Join(value, ","))
		}
	}

	direct := i.IsDirectStream()
	method := def(i.SubtitleDeliveryMethod)
	external := method == dto.SubtitleDeliveryMethodExternal
	text("DeviceProfileId", i.DeviceProfileID)
	text("DeviceId", i.DeviceID)
	text("MediaSourceId", i.MediaSourceID())
	if direct {
		add("Static", "true")
	}
	list("VideoCodec", i.VideoCodecs)
	list("AudioCodec", i.AudioCodecs)
	number("AudioStreamIndex", i.AudioStreamIndex)
	if i.SubtitleStreamIndex != nil && *i.SubtitleStreamIndex != -1 && (i.AlwaysBurnInSubtitleWhenTranscoding || !external) {
		number("SubtitleStreamIndex", i.SubtitleStreamIndex)
	}
	number("VideoBitrate", i.VideoBitrate)
	number("AudioBitrate", i.AudioBitrate)
	number("AudioSampleRate", i.AudioSampleRate)
	if i.MaxFramerate != nil {
		add("MaxFramerate", formatFloat(float64(*i.MaxFramerate), 32))
	}
	number("MaxWidth", i.MaxWidth)
	number("MaxHeight", i.MaxHeight)
	if hls {
		text("SegmentContainer", i.Container)
		number("SegmentLength", i.SegmentLength)
		number("MinSegments", i.MinSegments)
	} else if i.StartPositionTicks != 0 {
		add("StartTimeTicks", strconv.FormatInt(i.StartPositionTicks, 10))
	}
	text("PlaySessionId", i.PlaySessionID)
	text("ApiKey", accessToken)
	if i.MediaSource != nil {
		text("LiveStreamId", i.MediaSource.LiveStreamId)
	}
	if !direct {
		flag("RequireNonAnamorphic", i.RequireNonAnamorphic)
		number("TranscodingMaxAudioChannels", i.TranscodingMaxAudioChannels)
		flag("EnableSubtitlesInManifest", i.EnableSubtitlesInManifest)
		flag("EnableMpegtsM2TsMode", i.EnableMpegtsM2TsMode)
		flag("EstimateContentLength", i.EstimateContentLength)
		if s := def(i.TranscodeSeekInfo); s != dto.TranscodeSeekInfoAuto {
			add("TranscodeSeekInfo", string(s))
		}
		flag("CopyTimestamps", i.CopyTimestamps)
		add("RequireAvc", strconv.FormatBool(i.RequireAVC))
		add("EnableAudioVbrEncoding", strconv.FormatBool(i.EnableAudioVbrEncoding))
	}
	if i.MediaSource != nil {
		text("Tag", i.MediaSource.ETag)
	}
	if i.SubtitleStreamIndex != nil && !external {
		add("SubtitleMethod", string(method))
	}
	if i.SubtitleStreamIndex != nil && method == dto.SubtitleDeliveryMethodEmbed {
		list("SubtitleCodec", i.SubtitleCodecs)
	}
	for _, o := range i.StreamOptions {
		add(o.Name, strings.ReplaceAll(o.Value, " ", "")) // spart das Kodieren von Profilnamen wie „high 10“
	}
	if !direct && i.TranscodeReasons != 0 {
		add("TranscodeReasons", i.TranscodeReasons.String())
	}
	if query != "" {
		if next == '?' {
			query = "?" + query[1:]
		}
		b.WriteString(query)
	}
	return b.String()
}

// SubtitleInfo beschreibt, wie eine Untertitelspur zum Client kommt.
type SubtitleInfo struct {
	URL, Language, Name, Format, DisplayTitle string
	Index                                     int
	IsForced, IsExternalURL                   bool
	DeliveryMethod                            dto.SubtitleDeliveryMethod
}

// Subtitles liefert die Untertitel, die gewählte Spur zuerst. allProfiles liefert je Spur alle Formate des Geräts.
func (i *Info) Subtitles(support TranscoderSupport, selectedOnly, allProfiles bool, baseURL, accessToken string) []SubtitleInfo {
	if i.MediaSource == nil {
		return nil
	}
	if support == nil {
		support = noSupport{}
	}
	// Bei HLS bleiben die Zeitstempel erhalten, dort gilt immer die ganze Spur.
	start := i.StartPositionTicks
	if i.SubProtocol == dto.MediaStreamProtocolHls || i.PlayMethod != dto.PlayMethodTranscode || i.CopyTimestamps {
		start = 0
	}
	var list []SubtitleInfo
	add := func(selected bool) {
		for n := range i.MediaSource.MediaStreams {
			s := &i.MediaSource.MediaStreams[n]
			if s.Type != dto.MediaStreamTypeSubtitle || selected != (i.SubtitleStreamIndex != nil && s.Index == *i.SubtitleStreamIndex) {
				continue
			}
			profiles := []dto.SubtitleProfile(i.DeviceProfile.SubtitleProfiles)
			if !allProfiles {
				list = append(list, i.subtitle(s, profiles, support, baseURL, accessToken, start))
				continue
			}
			for p := range profiles {
				list = append(list, i.subtitle(s, profiles[p:p+1], support, baseURL, accessToken, start))
			}
		}
	}
	add(true)
	if !selectedOnly {
		add(false)
	}
	return list
}

func (i *Info) subtitle(s *dto.MediaStream, profiles []dto.SubtitleProfile, support TranscoderSupport, baseURL, accessToken string, start int64) SubtitleInfo {
	p := SelectSubtitleProfile(i.MediaSource, s, profiles, i.PlayMethod, support, i.Container, i.SubProtocol)
	r := SubtitleInfo{
		Language: s.Language, Name: s.Language, Format: p.Format, DisplayTitle: s.DisplayTitle,
		Index: s.Index, IsForced: s.IsForced, DeliveryMethod: p.Method,
	}
	if r.Name == "" {
		r.Name = "Unknown"
	}
	if p.Method != dto.SubtitleDeliveryMethodExternal {
		return r
	}
	if s.IsExternal && s.SupportsExternalStream && equal(s.Codec, p.Format) && isWebAddress(s.Path) {
		r.URL, r.IsExternalURL = s.Path, true
		return r
	}
	r.URL = baseURL + "/Videos/" + i.ItemID.Dashed() + "/" + i.MediaSourceID() + "/Subtitles/" + strconv.Itoa(s.Index) + "/" +
		strconv.FormatInt(start, 10) + "/Stream." + p.Format
	if accessToken != "" {
		r.URL += "?ApiKey=" + accessToken
	}
	return r
}

func isWebAddress(s string) bool {
	scheme, rest, ok := strings.Cut(s, "://")
	return ok && (equal(scheme, "http") || equal(scheme, "https")) && rest != "" && !strings.ContainsAny(rest[:1], "/?#")
}

func (i *Info) targetInt(codec, name string) *int {
	if n, ok := parseInt(i.Option(codec, name)); ok {
		return &n
	}
	return nil
}

func (i *Info) targetLevel(codec string) *float64 {
	if f, ok := parseFloat(i.Option(codec, "level")); ok {
		return &f
	}
	return nil
}

func (i *Info) targetChannels(codec string) *int {
	limit := i.GlobalMaxAudioChannels
	if limit == nil {
		limit = i.TranscodingMaxAudioChannels
	}
	if n, ok := parseInt(i.Option(codec, "audiochannels")); ok {
		if limit != nil {
			n = min(n, *limit)
		}
		return &n
	}
	return limit
}

// Die Target…-Angaben beschreiben, was beim Client ankommt.

func (i *Info) TargetAudioStream() *dto.MediaStream {
	if i.MediaSource == nil {
		return nil
	}
	return defaultAudio(i.MediaSource, i.AudioStreamIndex)
}

func (i *Info) TargetVideoStream() *dto.MediaStream {
	if i.MediaSource == nil {
		return nil
	}
	return videoStream(i.MediaSource)
}

func (i *Info) targetCodec(s *dto.MediaStream, codecs []string) []string {
	source := ""
	if s != nil {
		source = s.Codec
	}
	if i.IsDirectStream() {
		if source == "" {
			return nil
		}
		return []string{source}
	}
	for _, c := range codecs {
		if c != "" && equal(c, source) {
			return []string{c}
		}
	}
	return codecs
}

func (i *Info) TargetAudioCodec() []string {
	return i.targetCodec(i.TargetAudioStream(), i.AudioCodecs)
}
func (i *Info) TargetVideoCodec() []string {
	return i.targetCodec(i.TargetVideoStream(), i.VideoCodecs)
}

// target liest eine Angabe aus der Spur, bei einer Umwandlung aus den Vorgaben für den Zielcodec.
func target[T any](i *Info, s *dto.MediaStream, codecs []string, source func(*dto.MediaStream) T, wanted func(codec string) T) T {
	if !i.IsDirectStream() && len(codecs) > 0 && codecs[0] != "" {
		return wanted(codecs[0])
	}
	if s == nil {
		var z T
		return z
	}
	return source(s)
}

func (i *Info) TargetVideoBitDepth() *int {
	return target(i, i.TargetVideoStream(), i.TargetVideoCodec(), func(s *dto.MediaStream) *int { return s.BitDepth },
		func(c string) *int { return i.targetInt(c, "videobitdepth") })
}

func (i *Info) TargetAudioBitDepth() *int {
	return target(i, i.TargetAudioStream(), i.TargetAudioCodec(), func(s *dto.MediaStream) *int { return s.BitDepth },
		func(c string) *int { return i.targetInt(c, "audiobitdepth") })
}

func (i *Info) TargetRefFrames() *int {
	return target(i, i.TargetVideoStream(), i.TargetVideoCodec(), func(s *dto.MediaStream) *int { return s.RefFrames },
		func(c string) *int { return i.targetInt(c, "maxrefframes") })
}

func (i *Info) TargetVideoLevel() *float64 {
	return target(i, i.TargetVideoStream(), i.TargetVideoCodec(), func(s *dto.MediaStream) *float64 { return s.Level }, i.targetLevel)
}

func (i *Info) TargetVideoProfile() string {
	return target(i, i.TargetVideoStream(), i.TargetVideoCodec(), func(s *dto.MediaStream) string { return s.Profile },
		func(c string) string { return i.Option(c, "profile") })
}

// TargetAudioChannels liest bei einer Umwandlung wie das Original „maxrefframes“ statt „audiochannels“.
func (i *Info) TargetAudioChannels() *int {
	return target(i, i.TargetAudioStream(), i.TargetAudioCodec(), func(s *dto.MediaStream) *int { return s.Channels },
		func(c string) *int { return i.targetInt(c, "maxrefframes") })
}

func (i *Info) TargetVideoRangeType() dto.VideoRangeType {
	source := dto.VideoRangeTypeUnknown
	if s := i.TargetVideoStream(); s != nil {
		_, source = VideoRange(s)
	}
	if c := i.TargetVideoCodec(); !i.IsDirectStream() && len(c) > 0 && c[0] != "" {
		if t, ok := combinedRangeType(i.Option(c[0], "rangetype")); ok {
			return t
		}
	}
	return source
}

// combinedRangeType entspricht Enum.TryParse: Eine Liste wie „SDR,HDR10,HLG“ ist dort gültig und ergibt den Wert,
// dessen Nummer die ODER-Verknüpfung aller Nummern ist, notfalls eine Nummer ohne Namen.
func combinedRangeType(list string) (dto.VideoRangeType, bool) {
	values := dto.VideoRangeType("").Values()
	sum := 0
	for name := range strings.SplitSeq(list, ",") {
		n := slices.IndexFunc(values, func(v string) bool { return equal(v, strings.TrimSpace(name)) })
		if n < 0 {
			return "", false
		}
		sum |= n
	}
	if sum < len(values) {
		return dto.VideoRangeType(values[sum]), true
	}
	return dto.VideoRangeType(strconv.Itoa(sum)), true
}

// limited liefert die Vorgabe der Umwandlung, sonst den Wert der Spur.
func limited[T any](i *Info, limit *T, s *dto.MediaStream, source func(*dto.MediaStream) *T) *T {
	if limit != nil && !i.IsDirectStream() {
		return limit
	}
	if s == nil {
		return nil
	}
	return source(s)
}

func (i *Info) TargetAudioSampleRate() *int {
	return limited(i, i.AudioSampleRate, i.TargetAudioStream(), func(s *dto.MediaStream) *int { return s.SampleRate })
}

func (i *Info) TargetFramerate() *float32 {
	return limited(i, i.MaxFramerate, i.TargetVideoStream(), referenceFrameRate)
}

func (i *Info) TargetAudioBitrate() *int {
	return limited(i, i.AudioBitrate, i.TargetAudioStream(), func(s *dto.MediaStream) *int { return s.BitRate })
}

func (i *Info) TargetVideoBitrate() *int {
	return limited(i, i.VideoBitrate, i.TargetVideoStream(), func(s *dto.MediaStream) *int { return s.BitRate })
}

func (i *Info) TargetTotalBitrate() int {
	return dto.V(i.TargetAudioBitrate()) + dto.V(i.TargetVideoBitrate())
}

// TargetSize schätzt bei einer Umwandlung die Größe aus Bitrate und Laufzeit.
func (i *Info) TargetSize() *int64 {
	if i.IsDirectStream() {
		if i.MediaSource == nil {
			return nil
		}
		return i.MediaSource.Size
	}
	if i.RunTimeTicks == nil {
		return nil
	}
	seconds := float64(*i.RunTimeTicks) / 10000 / 1000
	return dto.P(int64(math.RoundToEven(float64(i.TargetTotalBitrate()) * seconds)))
}

func (i *Info) TargetPacketLength() *int {
	if s := i.TargetVideoStream(); s != nil && i.IsDirectStream() {
		return s.PacketLength
	}
	return nil
}

func (i *Info) TargetVideoCodecTag() string {
	if s := i.TargetVideoStream(); s != nil && i.IsDirectStream() {
		return s.CodecTag
	}
	return ""
}

func (i *Info) TargetTimestamp() dto.TransportStreamTimestamp {
	if i.MediaSource != nil && i.IsDirectStream() {
		if i.MediaSource.Timestamp == nil {
			return dto.TransportStreamTimestampNone
		}
		return def(*i.MediaSource.Timestamp)
	}
	if equal(i.Container, "m2ts") {
		return dto.TransportStreamTimestampValid
	}
	return dto.TransportStreamTimestampNone
}

func (i *Info) IsTargetAnamorphic() *bool {
	if !i.IsDirectStream() {
		return dto.P(false)
	}
	if s := i.TargetVideoStream(); s != nil {
		return s.IsAnamorphic
	}
	return nil
}

func (i *Info) IsTargetInterlaced() *bool {
	if c := i.TargetVideoCodec(); !i.IsDirectStream() && len(c) > 0 && c[0] != "" && equal(i.Option(c[0], "deinterlace"), "true") {
		return dto.P(false)
	}
	if s := i.TargetVideoStream(); s != nil {
		return dto.P(s.IsInterlaced)
	}
	return nil
}

func (i *Info) IsTargetAVC() *bool {
	if !i.IsDirectStream() {
		return dto.P(true)
	}
	if s := i.TargetVideoStream(); s != nil {
		return s.IsAVC
	}
	return nil
}

// TargetWidth und TargetHeight verkleinern das Bild auf MaxWidth/MaxHeight, ohne das Seitenverhältnis zu ändern.
func (i *Info) TargetWidth() *int {
	if w, _, ok := i.targetDimensions(); ok {
		return &w
	}
	return i.MaxWidth
}

func (i *Info) TargetHeight() *int {
	if _, h, ok := i.targetDimensions(); ok {
		return &h
	}
	return i.MaxHeight
}

func (i *Info) targetDimensions() (w, h int, ok bool) {
	s := i.TargetVideoStream()
	if s == nil || s.Width == nil || s.Height == nil {
		return 0, 0, false
	}
	w, h = *s.Width, *s.Height
	if m := dto.V(i.MaxHeight); m > 0 && m < h {
		w, h = roundInt(float64(m)/float64(h)*float64(w)), m
	}
	if m := dto.V(i.MaxWidth); m > 0 && m < w {
		w, h = m, roundInt(float64(m)/float64(w)*float64(h))
	}
	return w, h, true
}

func (i *Info) targetStreamCount(kind dto.MediaStreamType) *int {
	if i.MediaSource == nil {
		return nil
	}
	n := streamCount(i.MediaSource, kind)
	if n != nil && !i.IsDirectStream() {
		*n = min(*n, 1)
	}
	return n
}

func (i *Info) TargetVideoStreamCount() *int { return i.targetStreamCount(dto.MediaStreamTypeVideo) }
func (i *Info) TargetAudioStreamCount() *int { return i.targetStreamCount(dto.MediaStreamTypeAudio) }
