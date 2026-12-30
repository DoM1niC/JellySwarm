package transcode

import (
	"fmt"
	"math"
	"net/http"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// master baut die Hauptplaylist (DynamicHlsHelper).
type master struct {
	*session
	b    strings.Builder
	subs string // Untertitelgruppe
}

// ServeMaster liefert master.m3u8.
func (s *Service) ServeMaster(w http.ResponseWriter, r *http.Request, itemID dto.ID, audio bool) {
	q, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	req, err := parseRequest(q.without("container"), itemID, dto.SubtitleDeliveryMethodExternal, dto.EncodingContextStreaming)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if req.MediaSourceID == "" {
		s.fail(w, r, badRequest("mediaSourceId fehlt"))
		return
	}
	req.EnableTrickplay = req.EnableTrickplay && !audio
	// den Parameter dazu kennt nur live.m3u8, hier zählt allein die alte Liste „params“
	p := strings.Split(req.Params, ";")
	req.EnableSubtitlesInManifest = !audio && len(p) > 27 && eq(p[27], "true")
	if err := s.master(w, r, req, q, audio); err != nil {
		s.fail(w, r, err)
	}
}

func (s *Service) master(w http.ResponseWriter, r *http.Request, req *Request, q query, audio bool) error {
	x, err := s.open(r, req, q, Hls, !audio)
	if err != nil {
		return err
	}
	defer s.release(x.st)
	w.Header().Set("Expires", "0")
	w.Header().Set("Content-Type", mimePlaylist)
	if head(r) {
		return nil
	}
	st := x.st
	m := &master{session: x}
	m.b.WriteString("#EXTM3U\n")

	raw := rawQuery(r)
	if !eq(st.OutputAudioCodec, q.get("AudioCodec")) {
		raw = q.with("AudioCodec", st.OutputAudioCodec).String()
	}
	has := func(s string) bool { return contains(raw, s) }
	if req.SegmentContainer != "" && !has("SegmentContainer") {
		raw += "&SegmentContainer=" + escape(req.SegmentContainer)
	}
	if req.TranscodeReasons != "" && !has("TranscodeReasons=") {
		raw += "&TranscodeReasons=" + escape(req.TranscodeReasons)
	}
	v := st.VideoStream
	video := v != nil && !audio
	if video && val(v.Rotation) != 0 && st.copyVideo() && req.SegmentContainer != "" && !eq(req.SegmentContainer, "mp4") {
		raw += "&AllowVideoStreamCopy=false" // nur fMP4 kennt die Drehung
	}
	live := st.segmentedLive()
	base := "main.m3u8"
	if live {
		base = "live.m3u8"
	}
	url := base + raw
	next, err := parseQuery(strings.TrimPrefix(raw, "?"))
	if err != nil {
		return err
	}
	rate := st.totalOutputBitrate()

	var texts []*dto.MediaStream
	for i := range st.MediaSource.MediaStreams {
		if t := &st.MediaSource.MediaStreams[i]; isTextSub(t) {
			texts = append(texts, t)
		}
	}
	if len(texts) > 0 && (st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodHls || req.EnableSubtitlesInManifest) &&
		(st.SubtitleStream == nil || st.SubtitleDeliveryMethod != dto.SubtitleDeliveryMethodEncode) {
		m.subs = "subs"
		m.subtitles(texts)
	}

	if video && st.copyVideo() && rangeType(v) == dto.VideoRangeTypeDOVI && v.DvProfile != nil && v.DvLevel != nil &&
		containsFold(st.requestedRangeTypes(v.Codec), string(dto.VideoRangeTypeDOVI)) {
		// Dolby Vision ohne Rückfallebene: zuerst der Eintrag nach Vorschrift, danach der mit hvc1
		codecs := join(doviString(*v.DvProfile, *v.DvLevel, st.actualVideoCodec()), m.audioCodecs())
		m.entry(url, rate, ",VIDEO-RANGE=PQ", `,CODECS="`+codecs+`"`, "")
	}
	level := m.videoLevel()
	basic := m.playlist(url, rate, level)
	if video {
		range_, _ := videoRange(v)
		sdr := func(codec string) {
			next = next.with("VideoCodec", codec)
			if codec != "h264" {
				next = next.with(codec+"-profile", "main")
			}
			next = next.with("AllowVideoStreamCopy", "false")
			st.OutputVideoCodec = codec
			m.playlist(base+next.String(), rate, m.videoLevel()) // gleiche Bitrate, damit der Client nach Farbraum wählt
			st.OutputVideoCodec = "copy"
		}
		if st.copyVideo() && range_ == dto.VideoRangeHDR {
			actual := st.actualVideoCodec()
			if x.h.o.AllowAv1Encoding && eq(actual, "av1") {
				sdr("av1")
			}
			if x.h.o.AllowHevcEncoding && eq(actual, "hevc") {
				sdr("hevc")
			}
			sdr("h264")
		}
		if st.copyVideo() && v.Level != nil && *v.Level > 150 && range_ == dto.VideoRangeSDR && eq(st.actualVideoCodec(), "hevc") {
			// ältere Apple-Geräte lehnen Stufe 5.1 ab, können sie aber: ein zweiter Eintrag mit 5.0
			low := 150
			m.b.WriteString(strings.Replace(basic, m.codecs(level), m.codecs(&low), 1))
		}
	}

	if req.EnableAdaptiveBitrateStreaming && !x.acc.Local && !live && strings.TrimSpace(st.MediaPath) != "" && !st.copyVideo() &&
		!st.copyAudio() && !audio && req.VideoBitRate != nil {
		step := bitrateStep(rate)
		for i := 1; i <= 2; i++ {
			n := rate - i*step
			next = next.with("VideoBitrate", itoa(*req.VideoBitRate-i*step))
			m.playlist(base+next.String(), n, m.videoLevel())
		}
	}
	if !live && req.EnableTrickplay && !audio && s.d.Trickplay != nil {
		infos, err := s.d.Trickplay(r.Context(), req.ID, req.MediaSourceID)
		if err != nil {
			s.log.Warn("Trickplay nicht lesbar", "fehler", err)
		}
		for _, t := range infos {
			fmt.Fprintf(&m.b, "#EXT-X-IMAGE-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"jpeg\",URI=\"Trickplay/%d/tiles.m3u8?"+
				"MediaSourceId=%s&ApiKey=%s\"\n", t.Bandwidth, t.Width, t.Height, t.Width, escape(req.MediaSourceID), escape(x.acc.Token))
		}
	}
	_, err = w.Write([]byte(m.b.String()))
	if err != nil {
		s.log.Debug("Playlist nicht zugestellt", "fehler", err)
	}
	return nil
}

func join(a, b string) string {
	if a != "" && b != "" {
		return a + "," + b
	}
	return a + b
}

// attribute entfernt, was in Anführungszeichen einer Playlist nicht stehen darf.
func attribute(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '"':
			return '\''
		case r < ' ' || r == 0x7f:
			return -1
		}
		return r
	}, s)
}

func yesNo(b bool) string {
	if b {
		return "YES"
	}
	return "NO"
}

func (m *master) subtitles(l []*dto.MediaStream) {
	st := m.st
	if st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodDrop {
		return
	}
	for _, s := range l {
		def := st.SubtitleStream != nil && st.SubtitleDeliveryMethod == dto.SubtitleDeliveryMethodHls && st.SubtitleStream.Index == s.Index
		lang := s.Language
		if lang == "" {
			lang = "Unknown"
		}
		fmt.Fprintf(&m.b, "#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"%s\",DEFAULT=%s,FORCED=%s,AUTOSELECT=YES,"+
			"URI=\"%s/Subtitles/%d/subtitles.m3u8?SegmentLength=30&ApiKey=%s\",LANGUAGE=\"%s\"\n", attribute(s.DisplayTitle),
			yesNo(def), yesNo(s.IsForced), escape(st.Req.MediaSourceID), s.Index, escape(m.acc.Token), attribute(lang))
	}
}

func (m *master) entry(url string, rate int, rng, codecs, supplemental string) string {
	st := m.st
	s := fmt.Sprintf("#EXT-X-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d%s%s%s", rate, rate, rng, codecs, supplemental)
	if w, h := st.outputSize(); w != nil && h != nil {
		s += fmt.Sprintf(",RESOLUTION=%dx%d", *w, *h)
	}
	fps := st.targetFramerate()
	if fps == nil && st.VideoStream != nil {
		fps = st.VideoStream.RealFrameRate
	}
	if fps != nil {
		s += ",FRAME-RATE=" + f64(math.RoundToEven(*fps*1000)/1000)
	}
	if m.subs != "" {
		s += `,SUBTITLES="` + m.subs + `"`
	}
	s += "\n" + url + "\n"
	m.b.WriteString(s)
	return s
}

func (m *master) playlist(url string, rate int, level *int) string {
	st, rng := m.st, ""
	if v := st.VideoStream; v != nil {
		r, t := videoRange(v)
		switch {
		case r == dto.VideoRangeUnknown:
		case r == dto.VideoRangeSDR || !st.copyVideo(): // umgewandelt wird nur nach SDR
			rng = ",VIDEO-RANGE=SDR"
		case t == dto.VideoRangeTypeHLG, t == dto.VideoRangeTypeDOVIWithHLG,
			t == dto.VideoRangeTypeDOVIInvalid && eq(v.ColorTransfer, "arib-std-b67"):
			rng = ",VIDEO-RANGE=HLG"
		default:
			rng = ",VIDEO-RANGE=PQ"
		}
	}
	return m.entry(url, rate, rng, m.codecs(level), m.supplemental(level))
}

func (m *master) codecs(level *int) string {
	v := ""
	if level != nil {
		v = m.videoCodecs(m.st.actualVideoCodec(), *level)
	}
	if c := join(v, m.audioCodecs()); len(c) > 1 {
		return `,CODECS="` + c + `"`
	}
	return ""
}

func (m *master) supplemental(level *int) string {
	st, v := m.st, m.st.VideoStream
	if v == nil || !st.copyVideo() {
		return ""
	}
	codec := st.actualVideoCodec()
	if isDovi(v) && !m.h.doviRemoved(st) {
		suffix := ""
		switch rangeType(v) {
		case dto.VideoRangeTypeDOVIWithHDR10, dto.VideoRangeTypeDOVIWithHDR10Plus:
			suffix = "db1p"
		case dto.VideoRangeTypeDOVIWithHLG:
			suffix = "db4h"
		}
		if v.DvProfile == nil || v.DvLevel == nil || suffix == "" {
			return ""
		}
		return `,SUPPLEMENTAL-CODECS="` + doviString(*v.DvProfile, *v.DvLevel, codec) + "/" + suffix + `"`
	}
	if isHdr10Plus(v) && !m.h.hdr10PlusRemoved(st) && codec != "" && level != nil {
		return `,SUPPLEMENTAL-CODECS="` + m.videoCodecs(codec, *level) + `/cdm4"`
	}
	return ""
}

// videoLevel ist GetOutputVideoCodecLevel.
func (m *master) videoLevel() *int {
	st := m.st
	if st.copyVideo() && st.VideoStream != nil && st.VideoStream.Level != nil {
		l := *st.VideoStream.Level
		if l != math.Trunc(l) {
			return nil
		}
		return dto.P(int(l))
	}
	want, def := "", ""
	switch c := strings.ToLower(st.actualVideoCodec()); c {
	case "h264":
		want, def = st.requestedLevel(c), "41"
	case "h265", "hevc":
		if want, def = st.requestedLevel("h265"), "120"; want == "" {
			want = st.requestedLevel("hevc")
		}
	case "av1":
		want, def = st.requestedLevel("av1"), "19"
	default:
		return nil
	}
	if want == "" {
		want = def
	}
	return parseInt(normalizeLevel(st, want))
}

func (m *master) profile(codec string) string {
	st := m.st
	if st.copyVideo() && st.VideoStream != nil && st.VideoStream.Profile != "" {
		return st.VideoStream.Profile
	}
	return first(st.requestedProfiles(codec))
}

func (m *master) audioCodecs() string {
	st := m.st
	source := ""
	if st.AudioStream != nil {
		source = st.AudioStream.Profile
	}
	switch strings.ToLower(st.actualAudioCodec()) {
	case "aac":
		if !st.copyAudio() {
			source = first(st.requestedProfiles("aac"))
		}
		return aacString(source)
	case "mp3":
		return "mp4a.40.34"
	case "ac3":
		return "ac-3"
	case "eac3":
		return "ec-3"
	case "flac":
		return "fLaC"
	case "alac":
		return "alac"
	case "opus":
		return "Opus"
	case "truehd":
		return "mlpa"
	case "dts":
		if !st.copyAudio() {
			source = "DTS"
		}
		return dtsString(source)
	}
	return ""
}

func (m *master) videoCodecs(codec string, level int) string {
	v := m.st.VideoStream
	if level == 0 || v == nil {
		return ""
	}
	switch strings.ToLower(codec) {
	case "h264":
		return h264String(m.profile("h264"), level)
	case "h265", "hevc":
		return h265String(m.profile("hevc"), level)
	case "av1":
		depth := 8 // umgewandelt wird nur nach 8 Bit
		if m.st.copyVideo() {
			depth = or(v.BitDepth, 8)
		}
		return av1String(m.profile("av1"), level, depth)
	case "vp9":
		return vp9String(val(v.Width), val(v.Height), v.PixelFormat, or(refFrameRate(v), 30), or(v.BitDepth, 8))
	}
	return ""
}

// bitrateStep ist GetBitrateVariation.
func bitrateStep(rate int) int {
	for _, s := range [][2]int{{10_000_000, 2_000_000}, {5_000_000, 1_500_000}, {3_000_000, 1_000_000}, {2_000_000, 500_000},
		{1_000_000, 300_000}, {600_000, 200_000}, {400_000, 100_000}} {
		if rate >= s[0] {
			return s[1]
		}
	}
	return 50_000
}
