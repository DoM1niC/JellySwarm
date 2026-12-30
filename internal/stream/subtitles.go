package stream

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// SelectSubtitleProfile bestimmt, wie eine Untertitelspur zum Client kommt (GetSubtitleProfile). Passt nichts,
// wird sie eingebrannt (Encode). protocol ist das der Umwandlung, sonst leer.
func SelectSubtitleProfile(src *dto.MediaSourceInfo, s *dto.MediaStream, profiles []dto.SubtitleProfile, method dto.PlayMethod,
	support TranscoderSupport, outputContainer string, protocol dto.MediaStreamProtocol) dto.SubtitleProfile {
	if support == nil {
		support = noSupport{}
	}
	if canEmbed(s, method, protocol, outputContainer) {
		for _, convert := range []bool{false, true} {
			for n := range profiles {
				p := &profiles[n]
				if def(p.Method) != dto.SubtitleDeliveryMethodEmbed || !supportsLanguage(p, s.Language) || !ContainsContainer(p.Container, outputContainer) ||
					method == dto.PlayMethodTranscode && !embedsSubtitles(outputContainer) {
					continue
				}
				if !convert && IsTextSubtitle(s) == IsTextFormat(p.Format) && equal(p.Format, s.Codec) || convert && convertibleTo(s, p.Format) {
					return *p
				}
			}
		}
	}
	for _, convert := range []bool{false, true} {
		if p := externalProfile(src, s, profiles, method, support, convert); p != nil {
			return *p
		}
	}
	return dto.SubtitleProfile{Method: dto.SubtitleDeliveryMethodEncode, Format: s.Codec}
}

// embedsSubtitles: Nur in Matroska schreibt der Server Untertitel mit hinein.
func embedsSubtitles(container string) bool {
	return container != "" && !ContainsContainer(container, "ts,mpegts,mp4") && ContainsContainer(container, "mkv,matroska")
}

func canEmbed(s *dto.MediaStream, method dto.PlayMethod, protocol dto.MediaStreamProtocol, container string) bool {
	if s.IsExternal {
		return method == dto.PlayMethodTranscode && protocol != dto.MediaStreamProtocolHls && embedsSubtitles(container)
	}
	return method != dto.PlayMethodTranscode || protocol != dto.MediaStreamProtocolHls
}

func externalProfile(src *dto.MediaSourceInfo, s *dto.MediaStream, profiles []dto.SubtitleProfile, method dto.PlayMethod,
	support TranscoderSupport, convert bool) *dto.SubtitleProfile {
	transcode := method == dto.PlayMethodTranscode
	text := IsTextSubtitle(s)
	for n := range profiles {
		p := &profiles[n]
		external := p.Method == dto.SubtitleDeliveryMethodExternal
		if !external && (p.Method != dto.SubtitleDeliveryMethodHls || !transcode) || !supportsLanguage(p, s.Language) {
			continue
		}
		if !s.IsExternal && transcode && !support.CanExtractSubtitles(s.Codec) && !isPgsSubtitle(s) && !isVobSubSubtitle(s) {
			continue
		}
		mks := isVobSubMks(p, s)
		if external && !mks && (isVobSubMksProfile(p) || text != IsTextFormat(p.Format)) || !external && !text {
			continue
		}
		if mks || equal(s.Codec, p.Format) {
			return p
		}
		if convert && !src.IsInfiniteStream && s.SupportsExternalStream && convertibleTo(s, p.Format) {
			return p
		}
	}
	return nil
}

func isVobSubMksProfile(p *dto.SubtitleProfile) bool {
	return isVobSubFormat(p.Format) && strings.TrimSpace(p.Container) != "" && ContainsContainer(p.Container, "mks")
}

// isVobSubMks: ffmpeg kann kein .idx/.sub schreiben, herausgelöste VobSub-Spuren gibt es daher als .mks.
func isVobSubMks(p *dto.SubtitleProfile, s *dto.MediaStream) bool {
	return isVobSubMksProfile(p) && isVobSubSubtitle(s) && (!s.IsExternal || strings.HasSuffix(strings.ToLower(s.Path), ".mks"))
}
