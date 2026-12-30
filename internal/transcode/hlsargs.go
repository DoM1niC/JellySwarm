package transcode

import (
	"path/filepath"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// hlsArgs ist GetCommandLineArguments aus DynamicHlsController: Playlist und nummerierte Segmente ab start.
func (h *EncodingHelper) hlsArgs(st *State, playlist string, event bool, start int) string {
	enc := h.videoEncoder(st)
	maps := ""
	if st.IsVideoRequest {
		maps = mapArgs(st)
	}
	prefix := trimExt(playlist)
	name := filepath.Base(prefix)
	ext := segmentExt(st.Req.SegmentContainer)

	kind := "vod"
	base := ""
	if event {
		kind = "event"
		base = " -hls_base_url " + quote("hls/"+name+"/")
	}
	hls := "-hls_playlist_type " + kind + " -hls_list_size 0"
	format := "mpegts"
	if eq(ext, ".mp4") {
		init := name // ffmpeg legt sie neben die Playlist
		if h.windows() {
			init = prefix
		}
		format = "fmp4 -hls_fmp4_init_filename " + quote(init+"-1"+ext)
		if st.VideoStream != nil && st.IsVideoRequest {
			opt := " -hls_segment_options"
			if !h.since(5, 0) {
				opt = " -hls_ts_options"
			}
			// frag_discont schreibt die Anfangsverzögerung des Tons ins TFDT; ohne SIDX bleiben offene GOPs unverändert
			hls += opt + " movflags=+frag_discont+skip_sidx"
		}
	}
	return strings.TrimSpace(h.inputModifier(st) + " " + h.inputArgument(st) + " -map_metadata -1 -map_chapters -1 -threads " +
		itoa(h.threads(st)) + " " + maps + " " + h.hlsVideoArgs(st, enc, event, ext) + " " + h.hlsAudioArgs(st) +
		" -copyts -avoid_negative_ts disabled -max_muxing_queue_size " + itoa(max(h.o.MaxMuxingQueueSize, 128)) +
		" -f hls -max_delay 5000000 -hls_time " + itoa(st.segmentLength()) + " -hls_segment_type " + format +
		" -start_number " + itoa(start) + base + " -hls_segment_filename " + quote(prefix+"%d"+ext) + " " + hls +
		" -y " + quote(playlist))
}

// hlsAudioArgs ist GetAudioArguments.
func (h *EncodingHelper) hlsAudioArgs(st *State) string {
	if st.AudioStream == nil {
		return ""
	}
	enc := h.audioEncoder(st)
	actual := st.actualAudioCodec()
	extra := h.audioBitStreamArgs(st, st.Req.SegmentContainer, st.MediaSource.Container)
	if eqAny(actual, "opus", "dts", "truehd") || eq(actual, "flac") && !h.since(6, 0) {
		extra += " -strict -2" // im mp4-Muxer noch als Versuch gekennzeichnet
	}
	if isCopyCodec(enc) {
		if !st.IsVideoRequest {
			return "-vn -acodec copy" + extra
		}
		return "-codec:a:0 copy" + extra
	}
	rate := st.outputAudioSampleRate()
	channels := st.OutputAudioChannels
	args := ""
	if !st.IsVideoRequest {
		args = "-vn -acodec " + enc + extra + h.audioRate(st, enc, actual, or(channels, 2))
		if channels != nil {
			args += " -ac " + itoa(*channels)
		}
		if rate != nil {
			args += " -ar " + itoa(*rate)
		}
		return args
	}
	args = "-codec:a:0 " + enc + extra
	if channels != nil && (*channels != 2 || st.AudioStream.Channels != nil && h.downMixFilter(st.AudioStream) == "") {
		args += " -ac " + itoa(*channels)
	}
	args += h.audioRate(st, enc, actual, or(channels, 2))
	if rate != nil {
		args += " -ar " + itoa(*rate)
	} else if st.AudioStream.CodecTag == "ac-4" {
		args += " -ar 48000" // AC-4 hat krumme Abtastraten
	}
	return args + h.audioFilter(st)
}

// doviTag ist GetDolbyVisionHevcCodecTag.
func doviTag(v *dto.MediaStream) string {
	if val(v.DvProfile) == 8 {
		return "hvc1"
	}
	return "dvh1"
}

// hlsVideoArgs ist GetVideoArguments.
func (h *EncodingHelper) hlsVideoArgs(st *State, enc string, event bool, ext string) string {
	v := st.VideoStream
	if v == nil || !st.IsVideoRequest {
		return ""
	}
	args := "-codec:v:0 " + enc
	cp := isCopyCodec(enc)
	codec := st.actualVideoCodec()
	hevc, av1 := eqAny(codec, "hevc", "h265"), eq(codec, "av1")
	if hevc || av1 {
		// Dolby Vision nur weiterreichen, wenn das Gerät Profile ohne Rückfallebene ausdrücklich nennt
		dovi := cp && isDovi(v) && containsFold(st.requestedRangeTypes(codec), string(dto.VideoRangeTypeDOVI)) && !h.doviRemoved(st)
		switch {
		case dovi && hevc:
			args += " -tag:v:0 " + doviTag(v) + " -strict -2"
		case dovi:
			args += " -tag:v:0 dav1 -strict -2"
		case hevc:
			args += " -tag:v:0 hvc1"
		}
	}
	if cp {
		if v.NalLengthSize != "0" {
			if b := h.bitStreamArgs(st, v); b != "" {
				args += " " + b
			}
		}
		args += " -start_at_zero"
	} else {
		args += h.videoQuality(st, enc) + h.hlsKeyFrameArgs(st, enc, st.segmentLength())
		if eq(enc, "libx265") && !h.since(7, 0, 1) {
			args += " -bf 0" // B-Bilder in fMP4 stören iOS
		}
		filters := h.videoFilters(st, enc)
		args = negativeMapArgs(st, filters) + args + filters
		if s := st.SubtitleStream; s != nil && (!s.IsExternal || isTextSub(s)) {
			args += " -start_at_zero" // sonst stimmt die Sprungstelle nicht
		}
	}
	if event && eq(ext, ".ts") {
		args += " -flags -global_header"
	}
	return args + h.videoSync(st.OutputVideoSync)
}
