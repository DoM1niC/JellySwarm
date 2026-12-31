package transcode

import (
	"cmp"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// canCopyVideo ist CanStreamCopyVideo.
func (h *EncodingHelper) canCopyVideo(st *State, v *dto.MediaStream) bool {
	r := st.Req
	if !r.AllowVideoStreamCopy ||
		v.IsInterlaced && st.deinterlace(v.Codec, false) ||
		val(v.IsAnamorphic) && r.RequireNonAnamorphic ||
		// eingebrannte Untertitel
		or(r.SubtitleStreamIndex, -1) >= 0 && st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodEncode ||
		eq(v.Codec, "h264") && !or(v.IsAVC, true) && r.RequireAvc ||
		v.Codec == "" || len(st.SupportedVideoCodecs) != 0 && !containsFold(st.SupportedVideoCodecs, v.Codec) {
		return false
	}
	// Ein verlangtes Profil muss passen oder mindestens so viel können wie die Quelle
	if want := st.requestedProfiles(v.Codec); len(want) > 0 && v.Profile != "" &&
		!containsFold(want, strings.ReplaceAll(v.Profile, " ", "")) {
		have := videoProfileScore(v.Codec, v.Profile)
		if have == -1 || have > videoProfileScore(v.Codec, want[0]) {
			return false
		}
	}
	if want := st.requestedRangeTypes(v.Codec); len(want) > 0 && !h.canCopyRange(st, v, want) {
		return false
	}
	if want := st.requestedRotations(v.Codec); len(want) > 0 && st.VideoStream != nil {
		if rot := val(st.VideoStream.Rotation); rot != 0 && !slices.Contains(want, itoa(rot)) {
			return false
		}
	}
	if r.MaxWidth != nil && (v.Width == nil || *v.Width > *r.MaxWidth) ||
		r.MaxHeight != nil && (v.Height == nil || *v.Height > *r.MaxHeight) {
		return false
	}
	// etwas Spielraum, manche Dateien geben eine leicht zu hohe Bildrate an
	if want := some(r.MaxFramerate, r.Framerate); want != nil {
		if have := refFrameRate(v); have == nil || *have > *want+0.05 {
			return false
		}
	}
	// Live-TV ohne Angabe der Bitrate darf es versuchen
	if r.VideoBitRate != nil && (v.BitRate == nil && strings.TrimSpace(r.LiveStreamID) == "" ||
		v.BitRate != nil && *v.BitRate > *r.VideoBitRate) {
		return false
	}
	over := func(have, limit *int) bool { return have != nil && limit != nil && *have > *limit }
	if over(v.BitDepth, st.requestedVideoBitDepth(v.Codec)) || over(v.RefFrames, st.requestedMaxRefFrames(v.Codec)) {
		return false
	}
	if l := parseFloat(st.requestedLevel(v.Codec)); l != nil && v.Level != nil && *v.Level > *l {
		return false
	}
	return !(eq(st.InputContainer, "avi") && eq(v.Codec, "h264") && !val(v.IsAVC))
}

func (h *EncodingHelper) canCopyRange(st *State, v *dto.MediaStream, want []string) bool {
	t := rangeType(v)
	has := func(r dto.VideoRangeType) bool { return containsFold(want, string(r)) }
	hdr10, hlg, sdr := has(dto.VideoRangeTypeHDR10), has(dto.VideoRangeTypeHLG), has(dto.VideoRangeTypeSDR)
	switch {
	case t == dto.VideoRangeTypeUnknown,
		len(want) == 1 && sdr && t != dto.VideoRangeTypeSDR,
		// DV ohne Rückfallebene
		!has(dto.VideoRangeTypeDOVI) && t == dto.VideoRangeTypeDOVI:
		return false
	case has(t),
		hdr10 && (t == dto.VideoRangeTypeDOVIWithHDR10 || t == dto.VideoRangeTypeHDR10Plus),
		hlg && t == dto.VideoRangeTypeDOVIWithHLG,
		sdr && t == dto.VideoRangeTypeDOVIWithSDR:
		return true
	case t == dto.VideoRangeTypeHDR10Plus, t == dto.VideoRangeTypeHDR10, t == dto.VideoRangeTypeHLG:
		return false
	}
	// Im Zweifel nicht kopieren, wenn störende Metadaten nicht entfernt werden können
	return h.canRemoveHdr(hdrRemovalPlan(st), v)
}

// canCopyAudio ist CanStreamCopyAudio samt Gründen.
func canCopyAudio(st *State, a *dto.MediaStream, codecs []string) (bool, []dto.TranscodeReason) {
	var why []dto.TranscodeReason
	r := st.Req
	if d := st.requestedAudioBitDepth(a.Codec); d != nil && a.BitDepth != nil && *a.BitDepth > *d {
		why = append(why, dto.TranscodeReasonAudioBitDepthNotSupported)
	}
	if a.Codec == "" || !containsFold(codecs, a.Codec) {
		why = append(why, dto.TranscodeReasonAudioCodecNotSupported)
	}
	outside := func(have, limit *int) bool { return limit != nil && (val(have) <= 0 || *have > *limit) }
	if outside(a.Channels, st.requestedAudioChannels(a.Codec)) {
		why = append(why, dto.TranscodeReasonAudioChannelsNotSupported)
	}
	if outside(a.SampleRate, r.AudioSampleRate) {
		why = append(why, dto.TranscodeReasonAudioSampleRateNotSupported)
	}
	if r.AudioBitRate != nil && a.BitRate != nil && *a.BitRate > *r.AudioBitRate {
		why = append(why, dto.TranscodeReasonAudioBitrateNotSupported)
	}
	return r.AllowAudioStreamCopy && r.EnableAutoStreamCopy && len(why) == 0, why
}

// tryStreamCopy ist TryStreamCopy: wer nicht transkodieren darf, bekommt immer eine Kopie.
func (h *EncodingHelper) tryStreamCopy(st *State) {
	if st.VideoStream != nil && h.canCopyVideo(st, st.VideoStream) || st.NoVideoTranscoding {
		st.OutputVideoCodec = "copy"
	}
	if st.AudioStream != nil {
		prevent := st.Type == Hls && st.VideoStream != nil && !st.copyVideo() &&
			h.o.HlsAudioSeekStrategy == dto.HlsAudioSeekStrategyTranscodeAudio
		ok, why := canCopyAudio(st, st.AudioStream, st.SupportedAudioCodecs)
		if ok && !prevent {
			st.OutputAudioCodec = "copy"
			return
		}
		if !st.NoAudioTranscoding {
			if !st.copyAudio() && slices.Contains(why, dto.TranscodeReasonAudioCodecNotSupported) {
				st.addReason(dto.TranscodeReasonAudioCodecNotSupported)
			}
			return
		}
	}
	if st.NoAudioTranscoding {
		st.OutputAudioCodec = "copy"
	}
}

// Bitraten

// videoBitrate ist GetVideoBitrateParamValue.
func videoBitrate(r *Request, v *dto.MediaStream, outCodec string) int {
	rate := r.VideoBitRate
	if v != nil && rate != nil {
		n := *rate
		upscale := r.Height != nil && v.Height != nil && *r.Height > *v.Height && r.Width != nil && v.Width != nil && *r.Width > *v.Width
		if !upscale && v.BitRate != nil {
			n = min(n, minBitrate(*v.BitRate))
		}
		// 8 Bit braucht mehr Bitrate als die 10-Bit-Quelle
		if v.BitRate != nil && (v.BitDepth == nil || *v.BitDepth > 8) {
			f := 1.05
			switch b := *v.BitRate; {
			case b <= 4_000_000:
				f = 1.5
			case b <= 8_000_000:
				f = 1.2
			case b <= 12_000_000:
				f = 1.1
			}
			n = round(float64(n) * f)
		}
		n = min(scaleBitrate(n, v.Codec, outCodec), *rate)
		rate = &n
	}
	return min(val(rate), 400_000_000)
}

func minBitrate(source int) int {
	switch {
	case source <= 2_000_000:
		return round(float64(source) * 2.5)
	case source <= 3_000_000:
		return source * 2
	}
	return source
}

func codecFactor(c string) float64 {
	switch strings.ToLower(c) {
	case "h265", "hevc", "vp9":
		return .6
	case "av1":
		return .5
	}
	return 1
}

// scaleBitrate ist ScaleBitrate.
func scaleBitrate(rate int, in, out string) int {
	f := max(codecFactor(out)/codecFactor(in), 1)
	switch {
	case rate <= 500_000:
		f = max(f, 4)
	case rate <= 1_000_000:
		f = max(f, 3)
	case rate <= 2_000_000:
		f = max(f, 2.5)
	case rate <= 3_000_000:
		f = max(f, 2)
	case rate >= 30_000_000:
		f = 1
	}
	return round(f * float64(rate))
}

// audioBitrate ist GetAudioBitrateParam.
func audioBitrate(rate *int, codec string, a *dto.MediaStream, outChannels *int) *int {
	if a == nil {
		return nil
	}
	in, out := val(a.Channels), val(outChannels)
	limit := or(rate, math.MaxInt32)
	pick := func(surround, perChannel, unknown int) *int {
		switch {
		case in >= 6 && (out >= 6 || out == 0):
			return dto.P(min(surround, limit))
		case in > 0 && out > 0:
			return dto.P(min(out*perChannel, limit))
		case in > 0:
			return dto.P(min(in*perChannel, limit))
		}
		return dto.P(min(unknown, limit))
	}
	switch strings.ToLower(codec) {
	case "", "aac", "mp3", "opus", "vorbis", "ac3", "eac3":
		return pick(640000, 128000, 384000)
	case "dts", "dca":
		return pick(768000, 136000, 672000)
	}
	return dto.P(clamp32(128000 * int64(val(some(outChannels, a.Channels, dto.P(2))))))
}

// audioVbr ist GetAudioVbrModeParam.
func audioVbr(enc string, rate, channels int) string {
	per := rate / max(channels, 1)
	step := func(limits []int, values ...string) string {
		for i, l := range limits {
			if per < l {
				return values[i]
			}
		}
		return values[len(limits)]
	}
	switch enc {
	case "libfdk_aac":
		return " -vbr:a " + step([]int{32000, 48000, 64000, 96000}, "1", "2", "3", "4", "5")
	case "libmp3lame":
		// lame taugt mit VBR nur im mittleren Bereich
		if per > 48000 && per < 122500 {
			return " -qscale:a " + step([]int{64000, 88000, 112000}, "6", "4", "2", "0")
		}
		return " -abr:a 1 -b:a " + itoa(rate)
	case "aac_at":
		return " -aac_at_mode:a 2 -b:a " + itoa(rate)
	case "libvorbis":
		return " -qscale:a " + step([]int{40000, 56000, 80000, 112000}, "0", "2", "4", "6", "8")
	}
	return ""
}

// Umrechnung auf Stereo (DownMixAlgorithmsHelper); 7.1 geht dabei meist den Weg über 5.1.
const (
	mix71   = "pan=5.1(side)|c0=c0|c1=c1|c2=c2|c3=c3|c4=0.707*c4+0.707*c6|c5=0.707*c5+0.707*c7,"
	mixDave = "pan=stereo|c0=0.5*c2+0.707*c0+0.707*c4+0.5*c3|c1=0.5*c2+0.707*c1+0.707*c5+0.5*c3"
	mixNite = "pan=stereo|c0=c2+0.30*c0+0.30*c4|c1=c2+0.30*c1+0.30*c5"
	mixAc50 = "pan=stereo|c0=c0+0.707*c2+0.707*c3|c1=c1+0.707*c2+0.707*c4"
	mixAc51 = "pan=stereo|c0=c0+0.707*c2+0.707*c4|c1=c1+0.707*c2+0.707*c5"
)

var downMix = map[dto.DownMixStereoAlgorithms]map[string]string{
	dto.DownMixStereoAlgorithmsDave750:           {"5.1": mixDave, "7.1": mix71 + mixDave},
	dto.DownMixStereoAlgorithmsNightmodeDialogue: {"5.1": mixNite, "7.1": mix71 + mixNite},
	dto.DownMixStereoAlgorithmsRfc7845: {
		"3.0":  "pan=stereo|c0=0.414214*c2+0.585786*c0|c1=0.414214*c2+0.585786*c1",
		"quad": "pan=stereo|c0=0.422650*c0+0.366025*c2+0.211325*c3|c1=0.422650*c1+0.366025*c3+0.211325*c2",
		"5.0":  "pan=stereo|c0=0.460186*c2+0.650802*c0+0.563611*c3+0.325401*c4|c1=0.460186*c2+0.650802*c1+0.563611*c4+0.325401*c3",
		"5.1": "pan=stereo|c0=0.374107*c2+0.529067*c0+0.458186*c4+0.264534*c5+0.374107*c3|" +
			"c1=0.374107*c2+0.529067*c1+0.458186*c5+0.264534*c4+0.374107*c3",
		"6.1": "pan=stereo|c0=0.321953*c2+0.455310*c0+0.394310*c5+0.227655*c6+0.278819*c4+0.321953*c3|" +
			"c1=0.321953*c2+0.455310*c1+0.394310*c6+0.227655*c5+0.278819*c4+0.321953*c3",
		"7.1": "pan=stereo|c0=0.274804*c2+0.388631*c0+0.336565*c6+0.194316*c7+0.336565*c4+0.194316*c5+0.274804*c3|" +
			"c1=0.274804*c2+0.388631*c1+0.336565*c7+0.194316*c6+0.336565*c5+0.194316*c4+0.274804*c3",
	},
	dto.DownMixStereoAlgorithmsAc4: {
		"3.0": "pan=stereo|c0=c0+0.707*c2|c1=c1+0.707*c2",
		"5.0": mixAc50,
		"5.1": mixAc51,
		"7.0": "pan=5.0(side)|c0=c0|c1=c1|c2=c2|c3=0.707*c3+0.707*c5|c4=0.707*c4+0.707*c6," + mixAc50,
		"7.1": mix71 + mixAc51,
	},
}

func channelLayout(a *dto.MediaStream) string {
	if strings.TrimSpace(a.ChannelLayout) != "" {
		return a.ChannelLayout
	}
	return map[int]string{1: "mono", 2: "stereo", 3: "2.1", 4: "4.0", 5: "5.0", 6: "5.1", 7: "6.1", 8: "7.1"}[val(a.Channels)]
}

// downMixFilter liefert den Filter für mehr als zwei Kanäle auf Stereo, leer wenn das Verfahren die Anordnung nicht kennt.
func (h *EncodingHelper) downMixFilter(a *dto.MediaStream) string {
	return downMix[h.o.DownMixStereoAlgorithm][channelLayout(a)]
}

// audioFilter ist GetAudioFilterParam.
func (h *EncodingHelper) audioFilter(st *State) string {
	var f []string
	if val(st.OutputAudioChannels) == 2 && st.AudioStream != nil && val(st.AudioStream.Channels) > 2 {
		if m := h.downMixFilter(st.AudioStream); m != "" {
			f = append(f, m)
		}
		if h.o.DownMixAudioBoost != 1 {
			f = append(f, "volume="+f64(h.o.DownMixAudioBoost))
		}
	}
	if isTextSub(st.SubtitleStream) && encodeSubtitle(st) && !keepsTimestamps(st) {
		f = append(f, "asetpts=PTS-"+startSeconds(st)+"/TB")
	}
	if len(f) == 0 {
		return ""
	}
	return ` -af "` + strings.Join(f, ",") + `"`
}

func keepsTimestamps(st *State) bool { return st.Req.CopyTimestamps || st.Type != Progressive }

func startSeconds(st *State) string {
	return f64(math.RoundToEven(seconds(st.startTicks())))
}

// audioChannels ist GetNumAudioChannelsParam.
func (h *EncodingHelper) audioChannels(st *State, a *dto.MediaStream, outCodec string) *int {
	if a == nil {
		return nil
	}
	n := st.requestedAudioChannels(outCodec)
	if in := val(a.Channels); in > 0 && (n == nil || in < *n) {
		n = &in
	}
	if isCopyCodec(outCodec) {
		return n
	}
	limit, ok := maxEncoderChannels[h.audioEncoder(st)]
	if !ok {
		limit = 8
	}
	c := min(or(n, limit), limit, or(st.Req.TranscodingMaxAudioChannels, math.MaxInt32))
	// HLS nur mit 1, 2, 6 oder 8 Kanälen; ein fehlender Basskanal wird ergänzt
	if st.Type != Progressive {
		switch c {
		case 3, 4:
			c = 2
		case 5, 7:
			c++
		}
	}
	return &c
}

func enforceResolutionLimit(r *Request) {
	r.MaxWidth, r.MaxHeight = some(r.MaxWidth, r.Width), some(r.MaxHeight, r.Height)
	r.Width, r.Height = nil, nil
}

// fastSeek ist GetFastSeekCommandLineParameter.
func (h *EncodingHelper) fastSeek(st *State) string {
	t := st.startTicks()
	if t <= 0 {
		return ""
	}
	// Beim Kopieren beginnen Segmente an Schlüsselbildern; ffmpeg springt aber auf das davor. Eine halbe Sekunde mehr trifft meist.
	if st.IsVideoRequest && st.Type == Hls && st.copyVideo() {
		t += dto.TicksPerSecond / 2
	}
	// nie hinter das Ende springen
	if end := val(st.RunTimeTicks); end > 0 {
		t = min(t, max(end-5*dto.TicksPerSecond, 0))
	}
	return "-ss " + timeParam(t)
}

// Datenströme

// findIndex ist FindIndex: die Nummer des Stroms innerhalb seiner Datei.
func findIndex(l []dto.MediaStream, s *dto.MediaStream) int {
	n := 0
	for i := range l {
		if l[i].Index == s.Index && l[i].Type == s.Type {
			return n
		}
		if l[i].Path == s.Path {
			n++
		}
	}
	return -1
}

func encodeSubtitle(st *State) bool {
	return st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodEncode ||
		st.Req.AlwaysBurnInSubtitleWhenTranscoding && !st.copyVideo()
}

func needsExternalSubMuxing(st *State) bool {
	s := st.SubtitleStream
	return s != nil && s.IsExternal && (st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodEmbed || encodeSubtitle(st) && !isTextSub(s))
}

// mapArgs ist GetMapArgs.
func mapArgs(st *State) string {
	v, a, s := st.VideoStream, st.AudioStream, st.SubtitleStream
	if v != nil && v.Index == -1 {
		return "-sn"
	}
	if v == nil && a == nil || a != nil && a.Index == -1 {
		if st.IsInputVideo {
			return "-sn"
		}
		return ""
	}
	all := st.MediaSource.MediaStreams
	args := "-vn"
	if v != nil {
		args = "-map 0:" + itoa(findIndex(all, v))
	}
	switch {
	case a == nil:
		args += " -map -0:a"
	case a.IsExternal:
		in := 1
		if needsExternalSubMuxing(st) {
			in = 2
		}
		args += fmt.Sprintf(" -map %d:%d", in, findIndex(all, a))
	default:
		args += " -map 0:" + itoa(findIndex(all, a))
	}
	switch m := st.SubtitleDeliveryMethod; {
	case s == nil || m == dto.SubtitleDeliveryMethodHls:
		args += " -map -0:s"
	case m == dto.SubtitleDeliveryMethodEmbed && s.IsExternal:
		// zweite Eingabe; in MKS zählen die Ströme davor
		n := 0
		for i := range all {
			if all[i].Path == s.Path {
				if all[i].Index == s.Index {
					break
				}
				n++
			}
		}
		args += " -map 1:" + itoa(n)
	case m == dto.SubtitleDeliveryMethodEmbed:
		args += " -map 0:" + itoa(findIndex(all, s))
	case s.IsExternal && !isTextSub(s):
		args += " -map 1:" + itoa(findIndex(all, s)) + " -sn"
	}
	return args
}

// negativeMapArgs nimmt das Ausgangsbild heraus, wenn ein Filtergraph es ersetzt.
func negativeMapArgs(st *State, filters string) string {
	if st.VideoStream == nil || !strings.Contains(filters, "-filter_complex") {
		return ""
	}
	return "-map -0:" + itoa(findIndex(st.MediaSource.MediaStreams, st.VideoStream)) + " "
}

// mediaStream ist GetMediaStream.
func mediaStream(all []dto.MediaStream, want *int, t dto.MediaStreamType, orFirst bool) *dto.MediaStream {
	var l []*dto.MediaStream
	for i := range all {
		if all[i].Type == t {
			l = append(l, &all[i])
		}
	}
	slices.SortStableFunc(l, func(a, b *dto.MediaStream) int { return cmp.Compare(a.Index, b.Index) })
	if want != nil {
		for _, s := range l {
			if s.Index == *want {
				return s
			}
		}
	}
	if !orFirst || len(l) == 0 {
		return nil
	}
	if t == dto.MediaStreamTypeAudio {
		for _, s := range l {
			if val(s.Channels) > 0 {
				return s
			}
		}
	}
	return l[0]
}

// Allgemeines

func (h *EncodingHelper) analyzeDurationArg(st *State) string {
	if ms := val(st.MediaSource.AnalyzeDurationMs); ms > 0 {
		return "-analyzeduration " + itoa(int64(ms)*1000)
	}
	if h.AnalyzeDuration != "" {
		return "-analyzeduration " + h.AnalyzeDuration
	}
	return ""
}

func (h *EncodingHelper) probeSizeArg() string {
	if h.ProbeSize != "" {
		return "-probesize " + h.ProbeSize
	}
	return ""
}

// threads ist GetNumberOfThreads; 0 überlässt es ffmpeg.
func (h *EncodingHelper) threads(st *State) int {
	return max(0, min(or(st.Req.CPUCoreLimit, h.o.EncodingThreadCount), runtime.NumCPU()))
}

// videoSync ist GetVideoSyncOption.
func (h *EncodingHelper) videoSync(mode string) string {
	n := parseInt(mode)
	if n == nil {
		return ""
	}
	if !h.since(5, 1) {
		return " -vsync " + itoa(*n)
	}
	if *n < -1 || *n > 2 {
		return ""
	}
	return " -fps_mode " + []string{"auto", "passthrough", "cfr", "vfr"}[*n+1]
}

// inputModifier ist GetInputModifier: alles vor der ersten Eingabe.
func (h *EncodingHelper) inputModifier(st *State) string {
	var l []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			l = append(l, s)
		}
	}
	add(h.analyzeDurationArg(st))
	add(h.probeSizeArg())
	add(userAgentParam(st))
	add(refererParam(st))
	add(h.fastSeek(st))
	if st.InputProtocol == dto.MediaProtocolRtsp {
		add("-rtsp_transport tcp+udp -rtsp_flags prefer_tcp")
	}
	if st.InputAudioSync != "" {
		add("-async " + st.InputAudioSync)
	}
	if st.InputVideoSync != "" && !h.since(5, 1) {
		add(h.videoSync(st.InputVideoSync))
	}
	readrate := 0
	if st.ReadNative && st.InputProtocol != dto.MediaProtocolRtsp {
		readrate = 1
		add("-re")
		if h.since(6, 1) && st.segmentedLive() { // der Anfang so schnell, wie er kommt: Sonst vergehen bis zum ersten Bild die Sekunden, die das erste Stück lang ist
			add("-readrate_initial_burst 10")
		}
	} else if h.o.EnableSegmentDeletion && st.VideoStream != nil && st.Type == Hls && st.copyVideo() && h.since(5, 0) {
		// Beim Kopieren wäre ffmpeg sonst fertig, bevor Segmente gelöscht werden können
		readrate = 10
		add("-readrate 10")
	}
	if readrate > 0 && h.since(8, 0) {
		add("-readrate_catchup " + itoa(readrate*100))
	}
	flags := ""
	if st.MediaSource.IgnoreDts {
		flags += "+igndts"
	}
	if st.MediaSource.IgnoreIndex {
		flags += "+ignidx"
	}
	if st.MediaSource.GenPtsInput || st.copyVideo() {
		flags += "+genpts"
	}
	if flags != "" {
		add("-fflags " + flags)
	}
	if hw := h.o.HardwareAccelerationType; st.IsVideoRequest && st.VideoType == dto.VideoTypeVideoFile && hw != hwNone && hw != "" {
		if f := inputFormat(st.InputContainer); f != "" {
			add("-f " + f)
		}
	}
	if st.MediaSource.RequiresLooping {
		add("-stream_loop -1 -reconnect_at_eof 1 -reconnect_streamed 1 -reconnect_delay_max 2")
	}
	return strings.Join(l, " ")
}
