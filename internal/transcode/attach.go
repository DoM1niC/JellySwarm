package transcode

import (
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// attach ist AttachMediaSourceInfo: Ströme wählen und Vorgaben aus der Quelle übernehmen.
func (h *EncodingHelper) attach(st *State, src *dto.MediaSourceInfo) {
	r := st.Req
	st.MediaSource = src
	st.VideoType = dto.VideoTypeVideoFile // so auch im Original: für DVD- und Blu-ray-Ordner gilt nichts anderes
	st.MediaPath, st.InputProtocol = src.Path, src.Protocol
	if src.EncoderPath != "" && src.EncoderProtocol != nil {
		st.MediaPath, st.InputProtocol = src.EncoderPath, *src.EncoderProtocol
	}
	st.InputContainer = src.Container
	st.RunTimeTicks = src.RunTimeTicks
	st.RemoteHTTPHeader = src.RequiredHttpHeaders
	st.InputTimestamp = val(src.Timestamp)
	st.ReadNative = src.ReadAtNativeFramerate
	if st.ReadNative && !st.segmentedLive() || src.Protocol == dto.MediaProtocolFile && eq(src.Container, "wtv") {
		st.InputVideoSync, st.InputAudioSync = "-1", "1"
	}
	if eqAny(src.Container, "wma", "asf") {
		st.InputAudioSync = "1"
	}
	all := src.MediaStreams
	if st.IsVideoRequest {
		if r.VideoCodec == "" {
			url := st.RequestedURL
			if url == "" {
				url = "test." + r.Container
			}
			r.VideoCodec = inferVideoCodec(url)
		}
		st.VideoStream = mediaStream(all, r.VideoStreamIndex, dto.MediaStreamTypeVideo, true)
		st.SubtitleStream = mediaStream(all, r.SubtitleStreamIndex, dto.MediaStreamTypeSubtitle, false)
		st.SubtitleDeliveryMethod = r.SubtitleMethod
		st.AudioStream = mediaStream(all, r.AudioStreamIndex, dto.MediaStreamTypeAudio, true)
		if s := st.SubtitleStream; s != nil && !s.IsExternal {
			st.InternalSubtitleStreamOffset = 0
			for i := range all {
				if all[i].Type == dto.MediaStreamTypeSubtitle && !all[i].IsExternal {
					if &all[i] == s {
						break
					}
					st.InternalSubtitleStreamOffset++
				}
			}
		}
		enforceResolutionLimit(r)
		// DVBSUB säße nach dem Umwandeln falsch, daher einbrennen
		if s := st.SubtitleStream; s != nil && st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodEmbed && eq(s.Codec, "DVBSUB") {
			st.SubtitleDeliveryMethod = dto.SubtitleDeliveryMethodEncode
		}
	} else {
		st.AudioStream = mediaStream(all, nil, dto.MediaStreamTypeAudio, true)
	}
	if len(st.SupportedAudioCodecs) > 0 {
		st.SupportedAudioCodecs = shiftAudioCodecs(st.SupportedAudioCodecs, st.AudioStream)
		r.AudioCodec = first(st.SupportedAudioCodecs)
		for _, c := range st.SupportedAudioCodecs {
			if h.canEncodeAudio(c) {
				r.AudioCodec = c
				break
			}
		}
	}
	if len(st.SupportedVideoCodecs) > 0 {
		st.SupportedVideoCodecs = h.shiftVideoCodecs(st.SupportedVideoCodecs)
		r.VideoCodec = first(st.SupportedVideoCodecs)
	}
}

func (h *EncodingHelper) canEncodeAudio(codec string) bool { return canEncodeAudio(h.caps, codec) }

func canEncodeAudio(caps Capabilities, codec string) bool {
	switch strings.ToLower(codec) {
	case "opus":
		codec = "libopus"
	case "mp3":
		codec = "libmp3lame"
	}
	return caps.HasEncoder(codec)
}

// CanEncodeToAudioCodec und CanExtractSubtitles sagen dem StreamBuilder, was ffmpeg und die Einstellungen hergeben.
func (s *Service) CanEncodeToAudioCodec(codec string) bool { return canEncodeAudio(s.d.Caps, codec) }
func (s *Service) CanExtractSubtitles(string) bool         { return s.d.Options().EnableSubtitleExtraction }

// shift schiebt unerwünschte Codecs vom Anfang ans Ende; stehen nur solche da, bleibt alles, wie es ist.
func shift(l, unwanted []string) []string {
	l = slices.Clone(l)
	i := slices.IndexFunc(l, func(c string) bool { return !containsFold(unwanted, c) })
	if i <= 0 {
		return l
	}
	return append(l[i:len(l):len(l)], l[:i]...)
}

func shiftAudioCodecs(l []string, a *dto.MediaStream) []string {
	channels := 6
	if a != nil {
		channels = or(a.Channels, 6)
	}
	if channels >= 6 {
		return shift(l, []string{"dts", "truehd"}) // kann HLS nicht
	}
	return shift(l, []string{"ac3", "eac3"}) // mit zwei Kanälen fast nirgends abspielbar
}

func (h *EncodingHelper) shiftVideoCodecs(l []string) []string {
	var no []string
	if !h.o.AllowHevcEncoding {
		no = append(no, "hevc", "h265")
	}
	if !h.o.AllowAv1Encoding {
		no = append(no, "av1")
	}
	return shift(l, no)
}
