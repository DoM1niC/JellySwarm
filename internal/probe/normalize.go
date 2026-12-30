package probe

import (
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// normalize entspricht ProbeResultNormalizer.GetMediaInfo.
func (s *Service) normalize(data *rawResult, videoType *dto.VideoType, isAudio bool, path string, protocol dto.MediaProtocol) *Info {
	info := &Info{Path: path, Protocol: protocol, VideoType: videoType, Tags: Tags{}, ProviderIDs: map[string]string{}}
	for i := range data.Streams {
		raw := &data.Streams[i]
		// Untertitel ohne bekannten Codec führen später nur zu Fehlern.
		if st, ok := mediaStream(isAudio, raw, data); ok && (st.Type != dto.MediaStreamTypeSubtitle || !isSpace(st.Codec)) {
			info.Streams = append(info.Streams, st)
		}
		if a, ok := mediaAttachment(raw); ok {
			info.Attachments = append(info.Attachments, a)
		}
	}
	format := data.Format
	if format == nil {
		format = &rawFormat{}
	}
	info.Size = parseLongPtr(string(format.Size))
	info.Container = normalizeFormat(string(format.FormatName), info.Streams)
	info.Bitrate = parseIntPtr(string(format.BitRate))

	// Die Tags stehen normalerweise am Container, bei Ogg auch an der Spur: beides zusammenführen, der Container gewinnt.
	kind := "video"
	if isAudio {
		kind = "audio"
	}
	if i := slices.IndexFunc(data.Streams, func(r rawStream) bool { return string(r.CodecType) == kind }); i >= 0 {
		for k, v := range data.Streams[i].Tags {
			info.Tags[k] = v
		}
	}
	for k, v := range format.Tags {
		info.Tags[k] = v
	}
	commonTags(info)
	for _, c := range data.Chapters {
		info.Chapters = append(info.Chapters, chapter(c))
	}

	if isAudio {
		if i := slices.IndexFunc(data.Streams, func(r rawStream) bool { return r.CodecType == "audio" }); i >= 0 {
			d := data.Streams[i].Duration
			if d == "" {
				d = format.Duration
			}
			if t, ok := parseSeconds(string(d)); ok {
				info.RunTimeTicks = &t
			}
		}
		audioTags(info)
		return info
	}

	fetchStudios(info, "copyright")
	if v := info.Tags.First("iTunEXTC"); v != "" { // mpaa|G|100|For crude humor
		parts := strings.FieldsFunc(v, func(r rune) bool { return r == '|' })
		if len(parts) > 1 {
			info.OfficialRating = parts[1]
		}
		if len(parts) > 3 {
			info.OfficialRatingDescription = parts[3]
		}
	}
	if v := info.Tags.First("iTunMOVI"); v != "" {
		itunesInfo(info, v)
	}
	if t, ok := parseSeconds(string(format.Duration)); ok {
		info.RunTimeTicks = &t
	}
	wtvInfo(info, format.Tags)
	s.extractTimestamp(info)
	if strings.EqualFold(info.Tags.Get("stereo_mode"), "left_right") {
		info.Video3DFormat = dto.P(dto.Video3DFormatFullSideBySide)
	}
	estimateBitrates(info)
	return info
}

func estimateBitrates(info *Info) {
	var video *dto.MediaStream
	videos, others, audioKnown := 0, 0, true
	for i := range info.Streams {
		st := &info.Streams[i]
		if st.Type == dto.MediaStreamTypeAudio && st.BitRate == nil {
			st.BitRate = estimatedAudioBitrate(st.Codec, st.Profile, st.Channels)
		}
		if st.Type == dto.MediaStreamTypeVideo {
			videos++
			video = st
			continue
		}
		others += dto.V(st.BitRate)
		audioKnown = audioKnown && (st.Type != dto.MediaStreamTypeAudio || st.BitRate != nil)
	}
	// ffprobe nennt bei MP4/MKV oft keine Bitrate der Videospur: Rest des Containers, wenn alle Tonspuren bekannt sind.
	if info.Bitrate != nil && videos == 1 && video.BitRate == nil && audioKnown {
		if n := *info.Bitrate - others; n > 0 {
			video.BitRate = &n
		}
	}
	if info.Bitrate == nil {
		info.Bitrate = totalBitrate(info.Streams)
	}
}

// totalBitrate entspricht MediaSourceInfo.InferTotalBitrate.
func totalBitrate(streams []dto.MediaStream) *int {
	n := 0
	for i := range streams {
		if !streams[i].IsExternal {
			n += dto.V(streams[i].BitRate)
		}
	}
	if n <= 0 || n > math.MaxInt32 {
		return nil
	}
	return &n
}

func normalizeFormat(format string, streams []dto.MediaStream) string {
	if isSpace(format) {
		return ""
	}
	var out []string
	for _, f := range strings.Split(format, ",") {
		switch strings.ToLower(f) {
		case "mpegvideo":
			f = "mpeg"
		case "mpegts":
			f = "ts"
		case "matroska":
			f = "mkv"
		case "webm": // ffprobe meldet „matroska,webm“; webm nur behalten, wenn alle Spuren dazu passen
			if slices.ContainsFunc(streams, func(s dto.MediaStream) bool { return !webmCompatible(&s) }) {
				f = ""
			}
		}
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, ",")
}

func webmCompatible(s *dto.MediaStream) bool {
	switch s.Type {
	case dto.MediaStreamTypeVideo:
		return slices.Contains([]string{"av1", "vp8", "vp9"}, strings.ToLower(s.Codec))
	case dto.MediaStreamTypeAudio:
		return slices.Contains([]string{"opus", "vorbis"}, strings.ToLower(s.Codec))
	}
	return false
}

// estimatedAudioBitrate liefert grobe übliche Werte, wenn ffprobe keine nennt.
func estimatedAudioBitrate(codec, profile string, channels *int) *int {
	n := dto.V(channels)
	if n < 1 || codec == "" {
		return nil
	}
	pick := func(stereo, multi int) *int {
		if n > 2 {
			return &multi
		}
		return &stereo
	}
	switch strings.ToLower(codec) {
	case "aac", "mp3", "mp2":
		return pick(192000, 320000)
	case "ac3", "eac3":
		return pick(192000, 640000)
	case "dts", "dca":
		if containsFold(profile, "HD MA") {
			return dto.P(n * 700000)
		}
		return pick(768000, 1509000)
	case "opus":
		return pick(128000, 256000)
	case "vorbis":
		return pick(160000, 320000)
	case "wmav1", "wmav2", "wmapro":
		return pick(192000, 384000)
	case "flac", "alac":
		return dto.P(n * 480000)
	case "truehd", "mlp":
		return dto.P(n * 700000)
	}
	return nil
}

func normalizeSubtitleCodec(codec string) string {
	switch strings.ToLower(codec) {
	case "dvb_subtitle":
		return "DVBSUB"
	case "dvb_teletext":
		return "DVBTXT"
	case "dvd_subtitle":
		return "DVDSUB" // .sub+.idx
	case "hdmv_pgs_subtitle":
		return "PGSSUB" // .sup
	}
	return codec
}

func mediaAttachment(r *rawStream) (dto.MediaAttachment, bool) {
	if r.CodecType != "attachment" && r.Disposition["attached_pic"].value() != 1 {
		return dto.MediaAttachment{}, false
	}
	a := dto.MediaAttachment{
		Codec: string(r.CodecName), Index: r.Index.value(),
		FileName: r.Tags.Get("filename"), MimeType: r.Tags.Get("mimetype"), Comment: r.Tags.Get("comment"),
	}
	if !isSpace(string(r.CodecTagString)) {
		a.CodecTag = string(r.CodecTagString)
	}
	return a, true
}

func trackTitle(r *rawStream, title, defaultHandler string) string {
	if title != "" {
		return title
	}
	if n := r.Tags.Get("name"); n != "" { // Spurnamen in MP4
		return n
	}
	if h := r.Tags.Get("handler_name"); !strings.EqualFold(h, defaultHandler) {
		return h
	}
	return ""
}

func bitDepth(r *rawStream) *int {
	if n := r.BitsPerSample.value(); n > 0 {
		return &n
	}
	if n := r.BitsPerRawSample.value(); n > 0 {
		return &n
	}
	return nil
}

func mediaStream(isAudio bool, r *rawStream, data *rawResult) (dto.MediaStream, bool) {
	st := dto.MediaStream{
		Codec: string(r.CodecName), Profile: string(r.Profile), Width: r.Width.ptr(), Height: r.Height.ptr(), Index: r.Index.value(),
		PixelFormat: string(r.PixelFormat), NalLengthSize: string(r.NalLengthSize), TimeBase: string(r.TimeBase),
		CodecTimeBase: string(r.CodecTimeBase),
		Language:      r.Tags.Get("language"), Comment: r.Tags.Get("comment"), Title: r.Tags.Get("title"),
	}
	if r.Level.p != nil {
		st.Level = dto.P(float64(*r.Level.p))
	}
	if t := string(r.CodecTagString); !isSpace(t) && !strings.Contains(t, "[0]") {
		st.CodecTag = t
	}
	switch r.CodecType {
	case "audio":
		st.Type = dto.MediaStreamTypeAudio
		st.Channels = r.Channels.ptr()
		st.SampleRate = parseIntPtr(string(r.SampleRate))
		st.ChannelLayout = leftPart(string(r.ChannelLayout), '(')
		st.BitDepth = bitDepth(r)
		st.Title = trackTitle(r, st.Title, "SoundHandler")
	case "subtitle":
		st.Type = dto.MediaStreamTypeSubtitle
		st.Codec = normalizeSubtitleCodec(st.Codec)
		st.Title = trackTitle(r, st.Title, "SubtitleHandler")
	case "video":
		videoStream(&st, isAudio, r, data.Frames)
	case "data":
		st.Type = dto.MediaStreamTypeData
	default:
		return st, false
	}

	bitrate, _ := parseInt(string(r.BitRate))
	// Bei FLAC steht die Bitrate nur am Container. Für Video gilt das nicht: Dort ist es die Summe aller Spuren.
	if bitrate == 0 && data.Format != nil && isAudio && st.Type == dto.MediaStreamTypeAudio {
		bitrate, _ = parseInt(string(data.Format.BitRate))
	}
	if bitrate > 0 {
		st.BitRate = &bitrate
	} else if r.CodecType == "audio" || r.CodecType == "video" {
		st.BitRate = bitrateFromTags(r.Tags)
	}

	st.IsDefault = r.Disposition["default"].value() == 1
	st.IsForced = r.Disposition["forced"].value() == 1
	st.IsHearingImpaired = r.Disposition["hearing_impaired"].value() == 1
	st.IsOriginal = r.Disposition["original"].value() == 1
	if strings.EqualFold(st.Title, "cc") || st.Type == dto.MediaStreamTypeEmbeddedImage {
		st.Title = ""
	}
	return st, true
}

func videoStream(st *dto.MediaStream, isAudio bool, r *rawStream, frames []rawFrame) {
	st.IsAVC = r.IsAvc.p
	st.AverageFrameRate, st.RealFrameRate = frameRate(string(r.AvgFrameRate)), frameRate(string(r.RFrameRate))
	st.IsInterlaced = !isSpace(string(r.FieldOrder)) && !strings.EqualFold(string(r.FieldOrder), "progressive")

	st.Type = dto.MediaStreamTypeVideo
	switch codec := strings.ToLower(st.Codec); {
	case isAudio, codec == "bmp", codec == "gif", codec == "png", codec == "webp":
		st.Type = dto.MediaStreamTypeEmbeddedImage
	case codec == "mjpeg" && isSpace(st.CodecTag): // eingebettete Bilder haben kein Codec-Kürzel
		st.Type = dto.MediaStreamTypeEmbeddedImage
	}

	st.AspectRatio = aspectRatio(string(r.DisplayAspectRatio), r.Width.ptr(), r.Height.ptr())
	if st.BitDepth = bitDepth(r); st.BitDepth == nil {
		switch strings.ToLower(st.PixelFormat) {
		case "yuv420p", "yuv444p":
			st.BitDepth = dto.P(8)
		case "yuv420p10le", "yuv444p10le":
			st.BitDepth = dto.P(10)
		case "yuv420p12le", "yuv444p12le":
			st.BitDepth = dto.P(12)
		}
	}
	st.IsAnamorphic = dto.P(isAnamorphic(r))
	if n := r.Refs.value(); n > 0 {
		st.RefFrames = &n
	}
	st.ColorRange, st.ColorSpace = string(r.ColorRange), string(r.ColorSpace)
	st.ColorTransfer, st.ColorPrimaries = string(r.ColorTransfer), string(r.ColorPrimaries)

	for i := range r.SideData {
		d := &r.SideData[i]
		switch strings.ToLower(string(d.Type)) {
		case "dovi configuration record":
			st.DvVersionMajor, st.DvVersionMinor = d.DvVersionMajor.ptr(), d.DvVersionMinor.ptr()
			st.DvProfile, st.DvLevel = d.DvProfile.ptr(), d.DvLevel.ptr()
			st.RpuPresentFlag, st.ElPresentFlag, st.BlPresentFlag = d.RpuPresent.ptr(), d.ElPresent.ptr(), d.BlPresent.ptr()
			st.DvBlSignalCompatibilityId = d.DvCompatibility.ptr()
		case "display matrix":
			st.Rotation = d.Rotation.ptr()
		case "frame cropping": // künstlich ergänzter Zuschnitt macht das Bild nicht anamorph
			st.IsAnamorphic = dto.P(false)
		}
	}
	for i := range frames {
		if frames[i].StreamIndex.p == nil || frames[i].StreamIndex.value() != st.Index {
			continue
		}
		if slices.ContainsFunc(frames[i].SideData, func(d rawSideData) bool {
			return strings.EqualFold(string(d.Type), "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)")
		}) {
			st.Hdr10PlusPresentFlag = dto.P(true)
		}
		break
	}
}

func isAnamorphic(r *rawStream) bool {
	sar, dar := string(r.SampleAspectRatio), string(r.DisplayAspectRatio)
	switch {
	case sar == "" && dar == "", isNearSquareSar(sar):
		return false
	case sar != "0:1":
		return true
	case dar == "0:1":
		return false
	}
	return dar != aspectRatio("", r.Width.ptr(), r.Height.ptr())
}

// isNearSquareSar: Seitenverhältnisse wie 3201:3200 sind Rundungsfehler von Kodierern, erst ab 1 % Abweichung zählt es.
func isNearSquareSar(sar string) bool {
	n, d, ok := strings.Cut(sar, ":")
	if !ok {
		return false
	}
	num, err1 := strconv.ParseFloat(strings.TrimSpace(n), 64)
	den, err2 := strconv.ParseFloat(strings.TrimSpace(d), 64)
	return err1 == nil && err2 == nil && den > 0 && math.Abs(num/den-1) <= .01
}

var aspectRatios = []struct {
	ratio, variance float64
	text            string
}{
	{1.777777778, .03, "16:9"}, {1.3333333333, .05, "4:3"}, {1.41, .005, "1.41:1"}, {1.5, .005, "1.5:1"}, {1.6, .005, "1.6:1"},
	{1.66666666667, .005, "5:3"}, {1.85, .02, "1.85:1"}, {2.35, .025, "2.35:1"}, {2.4, .025, "2.40:1"},
}

func aspectRatio(original string, w, h *int) string {
	width, height := 0, 0
	if a, b, ok := strings.Cut(original, ":"); ok {
		width, _ = parseInt(a)
		height, _ = parseInt(b)
	}
	if width <= 0 || height <= 0 {
		// Live-TV liefert anfangs mitunter weder Seitenverhältnis noch Bildgröße.
		if width, height = dto.V(w), dto.V(h); width <= 0 || height <= 0 {
			return original
		}
	}
	ratio := float64(width) / float64(height)
	for _, a := range aspectRatios {
		if math.Abs(ratio-a.ratio) <= a.variance {
			return a.text
		}
	}
	return original
}

// frameRate liest „2997/125“ in einfacher Genauigkeit.
func frameRate(v string) *float64 {
	a, b, ok := strings.Cut(v, "/")
	if !ok {
		return nil
	}
	n, err1 := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	d, err2 := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if err1 != nil || err2 != nil || d == 0 {
		return nil
	}
	return dto.P(single(float64(float32(n) / float32(d))))
}

var overPrecision = regexp.MustCompile(`(\.\d{7})\d+`)

func bitrateFromTags(t Tags) *int {
	pick := func(key string) string {
		if v := t.Get(key + "-eng"); v != "" {
			return v
		}
		return t.Get(key)
	}
	if n, _ := parseInt(pick("BPS")); n > 0 {
		return &n
	}
	// Matroska nennt Nanosekunden, .NET kennt nur sieben Nachkommastellen.
	d, ok := parseTimeSpan(overPrecision.ReplaceAllString(pick("DURATION"), "$1"))
	size := parseLongPtr(pick("NUMBER_OF_BYTES"))
	if ok && d.Seconds() >= 1 && size != nil {
		if n := roundEven(float64(*size*8) / d.Seconds()); n != nil && *n > 0 {
			return n
		}
	}
	return nil
}

func chapter(c rawChapter) store.Chapter {
	ch := store.Chapter{Name: c.Tags.Get("title")}
	if t, ok := parseSeconds(string(c.StartTime)); ok { // auf Millisekunden gerundet
		ch.StartPositionTicks = int64(math.RoundToEven(float64(t)/float64(dto.TicksPerMillisecond))) * dto.TicksPerMillisecond
	}
	return ch
}

// extractTimestamp unterscheidet MPEG-TS (188 Byte) von M2TS mit Zeitstempel (192 Byte).
func (s *Service) extractTimestamp(info *Info) {
	if dto.V(info.VideoType) != dto.VideoTypeVideoFile || info.Protocol != dto.MediaProtocolFile {
		return
	}
	switch strings.ToLower(info.Container) {
	case "mpeg2ts", "m2ts", "ts":
	default:
		return
	}
	t, err := mpegTimestamp(info.Path)
	if err != nil {
		s.log.Error("Zeitstempel der MPEG-TS-Datei nicht lesbar", "pfad", info.Path, "fehler", err)
		return
	}
	info.Timestamp = &t
}

func mpegTimestamp(path string) (dto.TransportStreamTimestamp, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var b [197]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return "", err
	}
	switch {
	case b[0] == 0x47, b[4] != 0x47, b[196] != 0x47:
		return dto.TransportStreamTimestampNone, nil
	case b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0:
		return dto.TransportStreamTimestampZero, nil
	}
	return dto.TransportStreamTimestampValid, nil
}
