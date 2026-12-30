package transcode

import (
	"path/filepath"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func (h *EncodingHelper) subtitleEmbedArgs(st *State) string {
	if st.SubtitleStream == nil || st.SubtitleDeliveryMethod != dto.SubtitleDeliveryMethodEmbed {
		return ""
	}
	codec := first(st.SupportedSubtitleCodecs)
	if codec == "" || eq(codec, st.SubtitleStream.Codec) || !validName(codec) {
		codec = "copy"
	}
	return " -codec:s:0 " + codec + " -disposition:s:0 default"
}

// progressiveVideo ist GetProgressiveVideoFullCommandLine.
func (h *EncodingHelper) progressiveVideo(st *State) string {
	enc := h.videoEncoder(st)
	format := ""
	if eq(filepath.Ext(st.OutputFilePath), ".mp4") && st.Req.Context == dto.EncodingContextStreaming {
		format = " -f mp4 -movflags frag_keyframe+empty_moov+delay_moov"
	}
	return strings.TrimSpace(h.inputModifier(st) + " " + h.inputArgument(st) + " " + mapArgs(st) + " " +
		h.progressiveVideoArgs(st, enc) + " -map_metadata -1 -map_chapters -1 -threads " + itoa(h.threads(st)) + " " +
		h.progressiveVideoAudioArgs(st) + h.subtitleEmbedArgs(st) + format + " -y " + quote(st.OutputFilePath))
}

// progressiveVideoArgs ist GetProgressiveVideoArguments.
func (h *EncodingHelper) progressiveVideoArgs(st *State, enc string) string {
	args := "-codec:v:0 " + enc
	if st.Req.EnableMpegtsM2TsMode {
		args += " -mpegts_m2ts_mode 1"
	}
	copyTS := st.RunTimeTicks != nil && st.Req.CopyTimestamps
	if isCopyCodec(enc) {
		if st.VideoStream != nil && eq(st.OutputContainer, "ts") && st.VideoStream.NalLengthSize != "0" {
			if b := h.bitStreamArgs(st, st.VideoStream); b != "" {
				args += " " + b
			}
		}
		if copyTS {
			args += " -copyts -avoid_negative_ts disabled -start_at_zero"
		}
		if st.RunTimeTicks == nil {
			args += " -fflags +genpts"
		}
	} else {
		filters := h.videoFilters(st, enc)
		args = negativeMapArgs(st, filters) + args + ` -force_key_frames "expr:gte(t,n_forced*5)"` + filters
		if copyTS {
			args += " -copyts -avoid_negative_ts disabled"
			if s := st.SubtitleStream; s == nil || !s.IsExternal || isTextSub(s) {
				args += " -start_at_zero"
			}
		}
		args += h.videoQuality(st, enc)
	}
	return args + h.videoSync(st.OutputVideoSync)
}

// audioRate liefert „-ab …“ oder die Güteangabe für variable Bitrate; leer bei verlustfreien Codecs.
func (h *EncodingHelper) audioRate(st *State, enc, codec string, channels int) string {
	if st.OutputAudioBitrate == nil || containsFold(losslessAudio, codec) {
		return ""
	}
	if h.o.EnableAudioVbr && st.Req.EnableAudioVbrEncoding {
		if p := audioVbr(enc, *st.OutputAudioBitrate, channels); p != "" {
			return p
		}
	}
	return " -ab " + itoa(*st.OutputAudioBitrate)
}

// stereoFilter meldet, ob der Umrechnungsfilter „-ac 2“ ersetzt.
func (h *EncodingHelper) stereoFilter(st *State) bool {
	return val(st.OutputAudioChannels) == 2 && st.AudioStream != nil && val(st.AudioStream.Channels) > 2 &&
		h.downMixFilter(st.AudioStream) != ""
}

// progressiveVideoAudioArgs ist GetProgressiveVideoAudioArguments.
func (h *EncodingHelper) progressiveVideoAudioArgs(st *State) string {
	if st.AudioStream == nil && st.VideoStream != nil {
		return ""
	}
	enc := h.audioEncoder(st)
	args := "-codec:a:0 " + enc
	if isCopyCodec(enc) {
		return args
	}
	if st.OutputAudioChannels != nil && !h.stereoFilter(st) {
		args += " -ac " + itoa(*st.OutputAudioChannels)
	}
	args += h.audioRate(st, enc, enc, or(st.OutputAudioChannels, 2))
	if r := st.outputAudioSampleRate(); r != nil {
		args += " -ar " + itoa(*r)
	}
	return args + h.audioFilter(st)
}

// opusRate rundet auf eine Abtastrate, die libopus kennt.
func opusRate(r int) int {
	for _, k := range []int{8000, 12000, 16000, 24000} {
		if r <= k {
			return k
		}
	}
	return 48000
}

// progressiveAudio ist GetProgressiveAudioFullCommandLine.
func (h *EncodingHelper) progressiveAudio(st *State) string {
	enc := h.audioEncoder(st)
	p := h.audioRate(st, enc, st.OutputAudioCodec, or(st.OutputAudioChannels, 2))
	if st.OutputAudioChannels != nil {
		p += " -ac " + itoa(*st.OutputAudioChannels)
	}
	if st.OutputAudioCodec != "" {
		p += " -acodec " + enc
	}
	// Nur wer ausdrücklich „pcm“ verlangt, bekommt Rohdaten; in wav bliebe sonst der Kopf weg.
	if raw, ok := strings.CutPrefix(enc, "pcm_"); ok && eq(st.OutputContainer, "pcm") {
		p += " -f " + raw
	}
	if r := st.outputAudioSampleRate(); r != nil {
		if eq(st.OutputAudioCodec, "opus") {
			r = dto.P(opusRate(*r))
		}
		p += " -ar " + itoa(*r)
	}
	p += h.audioFilter(st)
	if containsFold(mp4Containers, st.OutputContainer) {
		p += " -movflags empty_moov+delay_moov"
	}
	return strings.TrimSpace(h.inputModifier(st) + " " + h.inputArgument(st) + " -threads " + itoa(h.threads(st)) + " -vn " +
		strings.TrimSpace(p) + " -id3v2_version 3 -write_id3v1 1 -y " + quote(st.OutputFilePath))
}
