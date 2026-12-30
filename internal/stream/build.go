package stream

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var (
	hlsVideoCodecs    = []string{"h264", "hevc", "vp9", "av1"}
	hlsAudioCodecsTS  = []string{"aac", "ac3", "eac3", "mp3"}
	hlsAudioCodecsMP4 = []string{"aac", "ac3", "eac3", "mp3", "alac", "flac", "opus", "dts", "truehd"}
)

// manifestContainers beschreiben nur einen Strom; als Datei kann der Client damit nichts anfangen.
const manifestContainers = "hls,applehttp,dash"

func hlsAudioCodecs(container string) []string {
	if equal(container, "mp4") {
		return hlsAudioCodecsMP4
	}
	return hlsAudioCodecsTS
}

func (o *Options) newInfo(src *dto.MediaSourceInfo, kind dto.DlnaProfileType) *Info {
	i := newInfo()
	i.ItemID, i.MediaType, i.MediaSource, i.RunTimeTicks = o.ItemID, kind, src, src.RunTimeTicks
	i.Context, i.DeviceProfile = o.Context, o.Profile
	return i
}

// exceedsBitrate: Die Quelle ist zu groß für die Grenze. Fremde Quellen werden nicht begrenzt.
func exceedsBitrate(src *dto.MediaSourceInfo, limit *int) bool {
	if src.IsRemote {
		return false
	}
	allowed := math.MaxInt32
	if dto.V(limit) > 0 {
		allowed = *limit
	}
	bitrate := 40_000_000 // unbekannt: unter 40 Mbit/s lieber umwandeln
	if src.Bitrate != nil {
		bitrate = *src.Bitrate
	}
	return bitrate > allowed
}

// buildAudio entspricht GetOptimalAudioStream(MediaSourceInfo, MediaOptions).
func (o *Options) buildAudio(src *dto.MediaSourceInfo) *Info {
	const kind = dto.DlnaProfileTypeAudio
	i := o.newInfo(src, kind)
	if o.ForceDirectPlay || o.ForceDirectStream {
		i.PlayMethod = dto.PlayMethodDirectStream
		if o.ForceDirectPlay {
			i.PlayMethod = dto.PlayMethodDirectPlay
		}
		i.Container = NormalizeContainer(src.Container, o.Profile, kind, nil)
		return i
	}
	audio := defaultAudio(src, nil)
	if audio == nil {
		panic(invalid("die Quelle hat keine Tonspur"))
	}

	profile, method, reasons := o.audioDirectPlay(src, audio)
	switch method {
	case dto.PlayMethodDirectPlay:
		failures := o.audioFailures(src, src.Container, audio, "", false, dto.P(false))
		reasons |= failures
		if failures == 0 {
			i.PlayMethod = method
			i.Container = NormalizeContainer(src.Container, o.Profile, kind, profile)
			return i
		}
	case dto.PlayMethodDirectStream:
		container := cmp.Or(src.TranscodingContainer, "ts")
		if equal(profile.Container, "ts") || equal(profile.Container, "mp4") {
			container = profile.Container
		}
		// Außerhalb von HLS gilt der Behälter des Clients als richtig.
		if src.TranscodingSubProtocol != dto.MediaStreamProtocolHls ||
			slices.Contains(hlsAudioCodecs(container), cmp.Or(profile.AudioCodec, profile.Container)) {
			i.PlayMethod, i.Container, i.TranscodeReasons, i.SubProtocol = method, container, reasons, src.TranscodingSubProtocol
			src.TranscodingContainer = container
			return i
		}
		reasons |= ReasonAudioCodecNotSupported
	}

	for n := range o.Profile.TranscodingProfiles {
		p := &o.Profile.TranscodingProfiles[n]
		if p.Type != kind || p.Context != o.Context || !o.Support.CanEncodeToAudioCodec(p.AudioCodec) {
			continue
		}
		if !src.SupportsTranscoding {
			return nil
		}
		i.applyTranscoding(src, p)
		values := audioValuesOf(audio, false, nil)
		for _, c := range o.audioProfiles(&values, p.Container, p.AudioCodec) {
			i.applyConditions(c.Conditions, "")
		}
		i.GlobalMaxAudioChannels = o.MaxAudioChannels

		limit := o.maxBitrate(true)
		bitrate := 128_000
		switch {
		case o.AudioTranscodingBitrate != nil:
			bitrate = *o.AudioTranscodingBitrate
		case o.Context == dto.EncodingContextStreaming && o.Profile.MusicStreamingTranscodingBitrate != nil:
			bitrate = *o.Profile.MusicStreamingTranscodingBitrate
		case limit != nil:
			bitrate = *limit
		}
		if limit != nil {
			bitrate = min(bitrate, *limit)
		}
		if i.AudioBitrate != nil {
			bitrate = min(bitrate, *i.AudioBitrate)
		}
		i.AudioBitrate = &bitrate
		if p.AudioCodec != "" {
			i.AudioCodecs = []string{p.AudioCodec} // Musik kennt nur einen Zielcodec
		}
		break
	}
	i.TranscodeReasons = reasons
	return i
}

// audioProfiles liefert die Codec-Profile, die für diese Tonspur gelten.
func (o *Options) audioProfiles(v *audioValues, container, codec string) []*dto.CodecProfile {
	kind := dto.CodecTypeAudio
	if v.video {
		kind = dto.CodecTypeVideoAudio
	}
	var l []*dto.CodecProfile
	for n := range o.Profile.CodecProfiles {
		if p := &o.Profile.CodecProfiles[n]; p.Type == kind && appliesTo(p, codec, container, false) && v.all(p.ApplyConditions) {
			l = append(l, p)
		}
	}
	return l
}

// audioFailures liefert, was gegen die Wiedergabe der Tonspur spricht; codec ersetzt den der Spur.
func (o *Options) audioFailures(src *dto.MediaSourceInfo, container string, a *dto.MediaStream, codec string, video bool, secondary *bool) (r Reasons) {
	v := audioValuesOf(a, video, secondary)
	for _, p := range o.audioProfiles(&v, container, cmp.Or(codec, a.Codec)) {
		r |= v.failures(p.Conditions)
	}
	return r
}

// audioDirectPlay sucht ein Profil, mit dem die Musikdatei unverändert oder umgepackt läuft. method "" heißt: keins von beiden.
func (o *Options) audioDirectPlay(src *dto.MediaSourceInfo, a *dto.MediaStream) (p *dto.DirectPlayProfile, method dto.PlayMethod, r Reasons) {
	find := func(ok func(*dto.DirectPlayProfile) bool) *dto.DirectPlayProfile {
		for n := range o.Profile.DirectPlayProfiles {
			if p := &o.Profile.DirectPlayProfiles[n]; p.Type == dto.DlnaProfileTypeAudio && ok(p) {
				return p
			}
		}
		return nil
	}
	container := func(p *dto.DirectPlayProfile) bool {
		// mkv zählt sonst als webm; reine webm-Geräte können es aber nicht (jellyfin#13344).
		return ContainsContainer(p.Container, src.Container) &&
			(!ContainsContainer("mkv", src.Container) || ContainsContainer(p.Container, "mkv"))
	}
	p = find(func(p *dto.DirectPlayProfile) bool { return container(p) && supportsAudioCodec(p, a.Codec) })
	if p == nil {
		p = find(func(p *dto.DirectPlayProfile) bool {
			return !container(p) && (equal(p.AudioCodec, a.Codec) || equal(p.Container, a.Codec))
		})
		if p == nil {
			return nil, "", o.audioProfileReasons(src, a)
		}
		r = ReasonContainerNotSupported
	}
	tooBig := exceedsBitrate(src, o.maxBitrate(true))
	if src.SupportsDirectPlay && r == 0 {
		if tooBig {
			r |= ReasonContainerBitrateExceedsLimit
		} else if o.EnableDirectPlay {
			return p, dto.PlayMethodDirectPlay, 0
		}
	}
	if src.SupportsDirectStream {
		// EnableDirectStream zählt hier nicht: Musik lässt sich immer umpacken.
		if tooBig {
			r |= ReasonContainerBitrateExceedsLimit
		} else if r == ReasonContainerNotSupported {
			return p, dto.PlayMethodDirectStream, r
		}
	}
	return p, "", r
}

// audioProfileReasons sagt, woran die Profile scheitern (GetTranscodeReasonsFromDirectPlayProfile, nur für Musik benutzt).
func (o *Options) audioProfileReasons(src *dto.MediaSourceInfo, a *dto.MediaStream) Reasons {
	container, audio, video := false, false, false
	for n := range o.Profile.DirectPlayProfiles {
		p := &o.Profile.DirectPlayProfiles[n]
		if p.Type != dto.DlnaProfileTypeAudio || !ContainsContainer(p.Container, src.Container) {
			continue
		}
		container, video, audio = true, true, supportsAudioCodec(p, a.Codec)
		if audio {
			break
		}
	}
	var r Reasons
	if !container {
		r |= ReasonContainerNotSupported
	}
	if !video { // ohne passenden Behälter meldet das Original auch bei Musik den Videocodec
		r |= ReasonVideoCodecNotSupported
	}
	if !audio {
		r |= ReasonAudioCodecNotSupported
	}
	return r
}

// applyTranscoding übernimmt die Angaben des Umwandlungsprofils.
func (i *Info) applyTranscoding(src *dto.MediaSourceInfo, p *dto.TranscodingProfile) {
	src.TranscodingContainer, src.TranscodingSubProtocol = p.Container, p.Protocol
	if i.PlayMethod == dto.PlayMethodTranscode {
		i.Container, i.SubProtocol = p.Container, p.Protocol
	}
	i.TranscodeSeekInfo = p.TranscodeSeekInfo
	if n, ok := parseInt(p.MaxAudioChannels); ok {
		i.TranscodingMaxAudioChannels = &n
	}
	i.EstimateContentLength = p.EstimateContentLength
	i.CopyTimestamps = p.CopyTimestamps
	i.EnableSubtitlesInManifest = p.EnableSubtitlesInManifest
	i.EnableMpegtsM2TsMode = p.EnableMpegtsM2TsMode
	i.EnableAudioVbrEncoding = p.EnableAudioVbrEncoding
	if p.MinSegments > 0 {
		i.MinSegments = dto.P(p.MinSegments)
	}
	if p.SegmentLength > 0 {
		i.SegmentLength = dto.P(p.SegmentLength)
	}
}

// buildVideo entspricht BuildVideoItem.
func (o *Options) buildVideo(src *dto.MediaSourceInfo) *Info {
	const kind = dto.DlnaProfileTypeVideo
	i := o.newInfo(src, kind)
	i.AlwaysBurnInSubtitleWhenTranscoding = o.AlwaysBurnInSubtitleWhenTranscoding
	i.SubtitleStreamIndex = o.SubtitleStreamIndex
	if i.SubtitleStreamIndex == nil {
		i.SubtitleStreamIndex = defaultSubtitle(src, o.Profile.SubtitleProfiles)
	}
	var subtitle *dto.MediaStream
	if i.SubtitleStreamIndex != nil {
		subtitle = mediaStream(src, dto.MediaStreamTypeSubtitle, *i.SubtitleStreamIndex)
	}
	index := o.AudioStreamIndex
	if index == nil {
		index = src.DefaultAudioStreamIndex
	}
	audio := defaultAudio(src, index)
	if audio != nil {
		i.AudioStreamIndex = dto.P(audio.Index)
	}
	candidates := o.audioCandidates(src, audio)
	video := videoStream(src)

	tooBig := exceedsBitrate(src, o.maxBitrate(false))
	directPlay := o.EnableDirectPlay && (o.ForceDirectPlay || !tooBig)
	directStream := o.EnableDirectStream && (o.ForceDirectStream || !tooBig)
	if t := dto.V(src.VideoType); t == dto.VideoTypeDvd || t == dto.VideoTypeBluRay || ContainsContainer(manifestContainers, src.Container) {
		directPlay = false
	}
	var reasons Reasons
	if tooBig {
		reasons = ReasonContainerBitrateExceedsLimit
	}

	var profile *dto.DirectPlayProfile
	if directPlay || directStream {
		m := o.videoDirectPlay(src, video, audio, candidates, subtitle, directPlay, directStream)
		reasons |= m.reasons
		if m.method != "" {
			profile = m.profile
			p := dto.V(profile)
			i.PlayMethod = m.method
			i.Container = NormalizeContainer(src.Container, o.Profile, kind, profile)
			i.VideoCodecs = nil
			if video != nil && video.Codec != "" {
				i.VideoCodecs = []string{video.Codec}
			}
			if m.method == dto.PlayMethodDirectPlay {
				i.SubProtocol = dto.MediaStreamProtocolHttp
				if m.audio == nil {
					m.audio = audio
				}
				if m.audio != nil {
					i.AudioStreamIndex, i.AudioCodecs = dto.P(m.audio.Index), nil
					if a := mediaStream(src, dto.MediaStreamTypeAudio, m.audio.Index); a.Codec != "" {
						i.AudioCodecs = []string{a.Codec}
					}
				}
			} else {
				i.applyDirectStream(src, video, p)
				o.buildCodecs(i, src, video, audio, candidates, p.Container, p.VideoCodec, p.AudioCodec)
			}
			if subtitle != nil {
				s := SelectSubtitleProfile(src, subtitle, o.Profile.SubtitleProfiles, m.method, o.Support, p.Container, "")
				i.SubtitleDeliveryMethod, i.SubtitleFormat = s.Method, s.Format
			}
		}
	}
	i.TranscodeReasons = reasons

	if i.PlayMethod == dto.PlayMethodTranscode {
		if p := o.transcodingProfile(src, i, video, audio); p != nil {
			i.applyTranscoding(src, p)
			o.buildCodecs(i, src, video, audio, candidates, p.Container, p.VideoCodec, p.AudioCodec)
			if subtitle != nil {
				s := SelectSubtitleProfile(src, subtitle, o.Profile.SubtitleProfiles, dto.PlayMethodTranscode, o.Support, p.Container, p.Protocol)
				i.SubtitleDeliveryMethod, i.SubtitleFormat, i.SubtitleCodecs = s.Method, s.Format, []string{s.Format}
			}
			if i.TranscodeReasons&(videoReasons|ReasonContainerBitrateExceedsLimit) != 0 {
				i.applyConditions(p.Conditions, "")
			}
		}
	}
	src.Container = NormalizeContainer(src.Container, o.Profile, kind, profile)
	return i
}

// audioCandidates liefert die Tonspuren, unter denen der Server frei wählen darf.
func (o *Options) audioCandidates(src *dto.MediaSourceInfo, audio *dto.MediaStream) []*dto.MediaStream {
	var l []*dto.MediaStream
	if audio != nil {
		l = []*dto.MediaStream{audio}
	}
	from := o.AudioIndexSource
	// Hat Client oder Nutzer die Spur bestimmt, bleibt es dabei.
	if from&AudioIndexUser != 0 || o.AudioStreamIndex != nil && *o.AudioStreamIndex >= 0 {
		return l
	}
	pick := func(ok func(*dto.MediaStream) bool) []*dto.MediaStream {
		return filterStreams(src, dto.MediaStreamTypeAudio, ok)
	}
	isDefault := func(s *dto.MediaStream) bool { return s.IsDefault }
	switch {
	case from == AudioIndexNone && audio != nil:
		// Ohne Vorlieben zählen alle Spuren; ist die gewählte eine Standardspur, nur diese.
		return pick(func(s *dto.MediaStream) bool { return s.IsDefault || !audio.IsDefault })
	case from&AudioIndexLanguage != 0:
		language := ""
		if audio != nil {
			language = audio.Language
		}
		l = pick(func(s *dto.MediaStream) bool { return s.Language == language })
		if from&AudioIndexDefault != 0 {
			// Standardspuren in der Sprache, sonst Standardspuren jeder Sprache.
			if d := pick(func(s *dto.MediaStream) bool { return s.Language == language && s.IsDefault }); len(d) > 0 {
				return d
			}
			return pick(isDefault)
		}
	case from&AudioIndexDefault != 0:
		return pick(isDefault)
	}
	return l
}

// defaultSubtitle wählt bei Gleichstand der Bewertung die Spur, die das Gerät ohne Umwandlung kann.
func defaultSubtitle(src *dto.MediaSourceInfo, profiles []dto.SubtitleProfile) *int {
	highest := -1
	scored := func(s *dto.MediaStream) bool { return s.Score != nil }
	for _, s := range filterStreams(src, dto.MediaStreamTypeSubtitle, scored) {
		highest = max(highest, *s.Score)
	}
	top := filterStreams(src, dto.MediaStreamTypeSubtitle, func(s *dto.MediaStream) bool { return scored(s) && *s.Score == highest })
	if len(top) > 1 {
		for _, s := range top {
			for n := range profiles {
				p := &profiles[n]
				if p.Method == dto.SubtitleDeliveryMethodExternal &&
					(isVobSubMks(p, s) || !isVobSubMksProfile(p) && equal(p.Format, s.Codec)) {
					return dto.P(s.Index)
				}
			}
		}
	}
	return src.DefaultSubtitleStreamIndex
}

// applyDirectStream trägt den unveränderten Behälter ein (SetStreamInfoOptionsFromDirectPlayProfile).
func (i *Info) applyDirectStream(src *dto.MediaSourceInfo, video *dto.MediaStream, p dto.DirectPlayProfile) {
	i.SubProtocol = dto.MediaStreamProtocolHttp
	src.TranscodingContainer, src.TranscodingSubProtocol = i.Container, i.SubProtocol
	if video == nil {
		panic(invalid("die Quelle hat keine Videospur"))
	}
	i.VideoCodecs, i.AudioCodecs = []string{video.Codec}, split(p.AudioCodec)
}

type directMatch struct {
	profile *dto.DirectPlayProfile
	method  dto.PlayMethod // leer: läuft nicht direkt
	audio   *dto.MediaStream
	reasons Reasons
}

// videoDirectPlay sucht das beste Profil für die unveränderte oder umgepackte Wiedergabe (GetVideoDirectPlayProfile).
func (o *Options) videoDirectPlay(src *dto.MediaSourceInfo, video, audio *dto.MediaStream, candidates []*dto.MediaStream,
	subtitle *dto.MediaStream, directPlay, directStream bool) directMatch {
	switch {
	case o.ForceDirectPlay:
		return directMatch{method: dto.PlayMethodDirectPlay, audio: audio}
	case o.ForceDirectStream:
		return directMatch{method: dto.PlayMethodDirectStream, audio: audio}
	}
	container := src.Container
	values := videoValuesOf(src, video)

	var common, videoFailures Reasons
	for n := range o.Profile.ContainerProfiles {
		if p := &o.Profile.ContainerProfiles[n]; p.Type == dto.DlnaProfileTypeVideo && containsSpan(p.Container, container) {
			common |= values.failures(p.Conditions)
		}
	}
	if video != nil {
		for n := range o.Profile.CodecProfiles {
			p := &o.Profile.CodecProfiles[n]
			if p.Type == dto.CodecTypeVideo && appliesTo(p, video.Codec, container, false) && values.all(p.ApplyConditions) {
				videoFailures |= values.failures(p.Conditions)
			}
		}
	}
	audioFailures := map[*dto.MediaStream]Reasons{}
	for _, a := range candidates {
		r := o.audioFailures(src, container, a, "", true, dto.P(dto.V(isSecondaryAudio(src, a))))
		if a.IsExternal {
			r |= ReasonAudioIsExternal
		}
		audioFailures[a] = r
	}
	if subtitle != nil {
		p := SelectSubtitleProfile(src, subtitle, o.Profile.SubtitleProfiles, dto.PlayMethodDirectPlay, o.Support, container, "")
		if p.Method != dto.SubtitleDeliveryMethodDrop && p.Method != dto.SubtitleDeliveryMethodExternal && p.Method != dto.SubtitleDeliveryMethodEmbed {
			common |= ReasonSubtitleCodecNotSupported
		}
	}

	type ranked struct {
		directMatch
		rank int
	}
	var matches []ranked
	containerSupported := false
	for n := range o.Profile.DirectPlayProfiles {
		p := &o.Profile.DirectPlayProfiles[n]
		if p.Type != dto.DlnaProfileTypeVideo {
			continue
		}
		m := ranked{directMatch: directMatch{profile: p, reasons: common}}
		if ContainsContainer(p.Container, container) {
			containerSupported = true
		} else {
			m.reasons |= ReasonContainerNotSupported
		}
		codec := ""
		if video != nil {
			codec = video.Codec
		}
		if supportsVideoCodec(p, codec) {
			m.reasons |= videoFailures
		} else {
			m.reasons |= ReasonVideoCodecNotSupported
		}
		if len(candidates) > 0 {
			if a := slices.IndexFunc(candidates, func(a *dto.MediaStream) bool { return supportsAudioCodec(p, a.Codec) }); a >= 0 {
				m.audio = candidates[a]
				m.reasons |= audioFailures[m.audio]
			} else {
				m.reasons |= ReasonAudioCodecNotSupported
			}
		}
		switch {
		case m.reasons == 0 && directPlay && src.SupportsDirectPlay:
			m.method = dto.PlayMethodDirectPlay
		case m.reasons&^directStreamReasons == 0 && directStream && src.SupportsDirectStream:
			m.method = dto.PlayMethodDirectStream
		}
		m.rank = rankReasons(m.reasons)
		matches = append(matches, m)
	}
	slices.SortStableFunc(matches, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(methodRank(b.method), methodRank(a.method)), cmp.Compare(b.rank, a.rank))
	})
	if len(matches) > 0 && matches[0].method != "" {
		return matches[0].directMatch
	}
	// Gemeldet wird das aussichtsreichste Profil; kann eines den Behälter, zählen nur diese.
	for _, m := range matches {
		if !containerSupported || m.reasons&ReasonContainerNotSupported == 0 {
			return directMatch{reasons: cmp.Or(m.reasons, ReasonDirectPlayError)}
		}
	}
	return directMatch{reasons: ReasonDirectPlayError}
}

func methodRank(m dto.PlayMethod) int { return slices.Index(m.Values(), string(m)) }

// rankReasons bewertet Hindernisse: je höher, desto leichter zu umgehen.
func rankReasons(r Reasons) int {
	order := []Reasons{ReasonVideoCodecNotSupported, videoCodecReasons, ReasonAudioCodecNotSupported, audioCodecReasons, containerReasons}
	for i, mask := range order {
		if r&mask != 0 {
			return i + 1
		}
	}
	return len(order) + 1
}

// transcodingProfile wählt das Umwandlungsprofil, das am wenigsten neu kodieren muss (GetVideoTranscodeProfile).
func (o *Options) transcodingProfile(src *dto.MediaSourceInfo, i *Info, video, audio *dto.MediaStream) *dto.TranscodingProfile {
	if !src.SupportsTranscoding && !src.SupportsDirectStream {
		return nil
	}
	var best *dto.TranscodingProfile
	var bestRank int
	for n := range o.Profile.TranscodingProfiles {
		p := &o.Profile.TranscodingProfiles[n]
		if p.Type != i.MediaType || p.Context != o.Context || src.UseMostCompatibleTranscodingProfile && !equal(p.Container, "ts") {
			continue
		}
		videoRank, audioRank := 3, 3
		if video != nil && o.AllowVideoStreamCopy && ContainsContainer(p.VideoCodec, video.Codec) {
			values := videoValuesOf(src, video)
			videoRank = 1
			for c := range o.Profile.CodecProfiles {
				q := &o.Profile.CodecProfiles[c]
				if q.Type == dto.CodecTypeVideo && appliesTo(q, video.Codec, p.Container, false) && values.all(q.ApplyConditions) &&
					values.failures(q.Conditions) != 0 {
					videoRank = 2
				}
			}
		}
		if audio != nil && o.AllowAudioStreamCopy {
			// Zuerst ein Codec, der kopiert werden kann, dann einer, der alle Vorgaben erfüllt: Sonst würde etwa
			// 5.1-FLAC zu Stereo-FLAC, obwohl das Gerät 5.1-AAC kann.
			for _, codec := range split(p.AudioCodec) {
				if o.audioFailures(src, p.Container, audio, codec, true, dto.P(false)) != 0 {
					continue
				}
				if equal(codec, audio.Codec) {
					audioRank = 1
					break
				}
				audioRank = 2
			}
		}
		if rank := videoRank*10 + audioRank; best == nil || rank < bestRank {
			best, bestRank = p, rank
		}
	}
	return best
}

// buildCodecs legt Codecs, Bitraten und Grenzen fest (BuildStreamVideoItem).
func (o *Options) buildCodecs(i *Info, src *dto.MediaSourceInfo, video, audio *dto.MediaStream, candidates []*dto.MediaStream,
	container, videoCodec, audioCodec string) {
	hls := i.SubProtocol == dto.MediaStreamProtocolHls

	videoCodecs := split(videoCodec)
	if len(videoCodecs) == 0 && video != nil {
		videoCodecs = []string{video.Codec}
	}
	if hls {
		videoCodecs = slices.DeleteFunc(videoCodecs, func(c string) bool { return !slices.Contains(hlsVideoCodecs, c) })
	}
	i.VideoCodecs = videoCodecs
	if video != nil && !anyContains(videoCodecs, false, video.Codec) {
		i.TranscodeReasons |= ReasonVideoCodecNotSupported
	}

	// Ausgangswerte sind die der Quelle; die Bedingungen des Geräts grenzen sie danach ein.
	qualifier := ""
	i.MaxFramerate = nil
	if video != nil {
		qualifier = video.Codec
		i.MaxFramerate = referenceFrameRate(video)
		if video.Level != nil {
			i.SetOption(qualifier, "level", formatFloat(*video.Level, 64))
		}
		if video.BitDepth != nil {
			i.SetOption(qualifier, "videobitdepth", strconv.Itoa(*video.BitDepth))
		}
		if video.Profile != "" {
			i.SetOption(qualifier, "profile", strings.ToLower(video.Profile))
		}
	}

	audioCodecs := split(audioCodec)
	if len(audioCodecs) == 0 && audio != nil {
		audioCodecs = []string{audio.Codec}
	}
	if hls {
		allowed := hlsAudioCodecs(i.Container)
		audioCodecs = slices.DeleteFunc(audioCodecs, func(c string) bool { return !slices.Contains(allowed, c) })
	}
	i.AudioCodecs = audioCodecs

	var supported *dto.MediaStream
	if n := slices.IndexFunc(candidates, func(s *dto.MediaStream) bool { return anyContains(audioCodecs, false, s.Codec) }); n >= 0 {
		supported = candidates[n]
	}
	tooManyChannels := false
	copyable := false
	if supported != nil {
		if supported.Channels != nil && i.TranscodingMaxAudioChannels != nil {
			tooManyChannels = *supported.Channels > *i.TranscodingMaxAudioChannels
		}
		failures := o.audioFailures(src, container, supported, "", true, dto.P(false))
		i.TranscodeReasons |= failures
		copyable = !tooManyChannels && failures == 0 && i.TranscodeReasons&ReasonContainerBitrateExceedsLimit == 0
	} else if audio != nil {
		i.TranscodeReasons |= ReasonAudioCodecNotSupported
	}
	if target := i.TargetAudioStream(); tooManyChannels && target != nil {
		i.TranscodeReasons |= ReasonAudioChannelsNotSupported
		target.Channels = i.TranscodingMaxAudioChannels
	}
	if copyable {
		audio = supported
		i.AudioStreamIndex, i.AudioCodecs, i.AudioSampleRate = dto.P(audio.Index), []string{audio.Codec}, audio.SampleRate
		channels := ""
		if audio.Channels != nil {
			channels = strconv.Itoa(*audio.Channels)
		}
		i.SetOption(qualifier, "audiochannels", channels)
		if audio.Profile != "" {
			i.SetOption(audio.Codec, "profile", strings.ToLower(audio.Profile))
		}
		if dto.V(audio.Level) != 0 {
			i.SetOption(audio.Codec, "level", formatFloat(*audio.Level, 64))
		}
	}

	// Das erste Codec-Profil hat Vorrang und kommt deshalb zuletzt.
	videoValues := videoValuesOf(src, video)
	for _, p := range o.reversed(func(p *dto.CodecProfile) bool {
		return p.Type == dto.CodecTypeVideo && appliesToAny(p, i.VideoCodecs, container, hls) && videoValues.all(p.ApplyConditions)
	}) {
		for _, c := range i.VideoCodecs {
			if appliesTo(p, c, container, hls) {
				i.applyConditions(p.Conditions, c)
			}
		}
	}

	i.GlobalMaxAudioChannels = o.MaxAudioChannels
	if tooManyChannels {
		i.GlobalMaxAudioChannels = i.TranscodingMaxAudioChannels
	}
	bitrate := i.pickAudioBitrate(dto.V(o.maxBitrate(true)), audio)
	if i.AudioBitrate != nil {
		bitrate = min(bitrate, *i.AudioBitrate)
	}
	i.AudioBitrate = &bitrate

	var secondary *bool
	if audio != nil {
		secondary = isSecondaryAudio(src, audio)
	}
	audioValues := audioValuesOf(audio, true, secondary)
	for _, p := range o.reversed(func(p *dto.CodecProfile) bool {
		return p.Type == dto.CodecTypeVideoAudio && appliesToAny(p, i.AudioCodecs, container, false) && audioValues.all(p.ApplyConditions)
	}) {
		for _, c := range i.AudioCodecs {
			if appliesTo(p, c, container, false) {
				i.applyConditions(p.Conditions, c)
				break
			}
		}
	}

	if limit := o.maxBitrate(false); limit != nil {
		available := *limit - dto.V(i.AudioBitrate)
		if i.VideoBitrate != nil {
			available = min(available, *i.VideoBitrate)
		}
		i.VideoBitrate = dto.P(max(available, 64_000))
	}
}

func (o *Options) reversed(ok func(*dto.CodecProfile) bool) []*dto.CodecProfile {
	var l []*dto.CodecProfile
	for n := len(o.Profile.CodecProfiles) - 1; n >= 0; n-- {
		if p := &o.Profile.CodecProfiles[n]; ok(p) {
			l = append(l, p)
		}
	}
	return l
}

// defaultAudioBitrate ist die übliche Bitrate eines Codecs bei dieser Kanalzahl.
func defaultAudioBitrate(codec string, channels *int) int {
	n := dto.V(channels)
	pick := func(mono, stereo, surround int) int {
		switch {
		case n < 2:
			return mono
		case n >= 6:
			return surround
		}
		return stereo
	}
	switch strings.ToLower(codec) {
	case "aac", "mp3", "ac3", "eac3":
		return pick(128_000, 384_000, 640_000)
	case "flac", "alac":
		return pick(768_000, 1_536_000, 3_584_000)
	}
	return 192_000
}

// pickAudioBitrate bestimmt die Bitrate des Tons für die Zielcodecs (GetAudioBitrate).
func (i *Info) pickAudioBitrate(maxTotal int, audio *dto.MediaStream) int {
	codecs := i.TargetAudioCodec()
	codec := ""
	if len(codecs) > 0 {
		codec = codecs[0]
	}
	bitrate, limit := 192_000, math.MaxInt32
	if audio != nil {
		target := i.targetChannels(codec)
		known := target != nil && audio.Channels != nil
		switch {
		case known && *audio.Channels > *target: // heruntergemischt
			bitrate = defaultAudioBitrate(codec, target)
		case known && audio.Codec != "" && len(codecs) > 0 && !containsFold(codecs, audio.Codec): // anderer Codec
			bitrate = defaultAudioBitrate(codec, audio.Channels)
		case audio.BitRate != nil:
			bitrate = *audio.BitRate
		default:
			bitrate = defaultAudioBitrate(codec, target)
		}
		// webm scheitert bei einem Kanal mit mehr als 64 kbit/s.
		if dto.V(audio.Channels) == 1 && dto.V(audio.BitRate) < 64_000 {
			limit = 64_000
		}
	}
	if maxTotal > 0 {
		bitrate = min(bitrate, maxAudioBitrate(maxTotal))
	}
	return min(bitrate, limit)
}

func maxAudioBitrate(total int) int {
	for _, x := range []struct{ total, audio int }{
		{640_000, 128_000}, {2_000_000, 384_000}, {3_000_000, 448_000}, {4_000_000, 640_000},
		{5_000_000, 768_000}, {10_000_000, 1_536_000}, {15_000_000, 2_304_000}, {20_000_000, 3_584_000},
	} {
		if total <= x.total {
			return x.audio
		}
	}
	return 7_168_000
}
