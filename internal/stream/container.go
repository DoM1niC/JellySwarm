package stream

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ContainsContainer prüft, ob einer der Namen in input in der Liste profile steht (beide mit Komma getrennt).
// Eine leere Liste erlaubt alles, eine mit „-“ davor alles außer den genannten.
func ContainsContainer(profile, input string) bool {
	profile, negative := strings.CutPrefix(profile, "-")
	if input == "" {
		return negative
	}
	return listContains(profile, negative, input)
}

// containsSpan ist die zweite Fassung des Originals: Bei einer leeren Liste zählt auch ein leerer Name als erlaubt.
func containsSpan(profile, input string) bool {
	profile, negative := strings.CutPrefix(profile, "-")
	return listContains(profile, negative, input)
}

func listContains(profile string, negative bool, input string) bool {
	if profile == "" {
		return true
	}
	return anyContains(strings.Split(profile, ","), negative, input)
}

// anyContains ist die Fassung für fertige Listen; hier erlaubt eine leere Liste nichts.
func anyContains(profile []string, negative bool, input string) bool {
	for _, c := range split(input) {
		if containsFold(profile, c) {
			return !negative
		}
	}
	return negative
}

// split trennt an Kommas und lässt leere Einträge weg.
func split(s string) []string {
	var l []string
	for t := range strings.SplitSeq(s, ",") {
		if t != "" {
			l = append(l, t)
		}
	}
	return l
}

// splitTrim trennt an „|“, entfernt Leerraum und lässt leere Einträge weg.
func splitTrim(s string) []string {
	var l []string
	for t := range strings.SplitSeq(s, "|") {
		if t = strings.TrimSpace(t); t != "" {
			l = append(l, t)
		}
	}
	return l
}

func supportsVideoCodec(p *dto.DirectPlayProfile, codec string) bool {
	return p.Type == dto.DlnaProfileTypeVideo && ContainsContainer(p.VideoCodec, codec)
}

func supportsAudioCodec(p *dto.DirectPlayProfile, codec string) bool {
	// Auch Videoprofile schränken den Ton ein.
	return (p.Type == dto.DlnaProfileTypeAudio || p.Type == dto.DlnaProfileTypeVideo) && ContainsContainer(p.AudioCodec, codec)
}

// codecContainer liefert den Behälter, für den ein Codec-Profil gilt.
func codecContainer(p *dto.CodecProfile, useSubContainer bool) string {
	if useSubContainer && equal(p.Container, "hls") {
		return p.SubContainer
	}
	return p.Container
}

func appliesTo(p *dto.CodecProfile, codec, container string, useSubContainer bool) bool {
	return ContainsContainer(codecContainer(p, useSubContainer), container) && listContains(p.Codec, false, codec)
}

func appliesToAny(p *dto.CodecProfile, codecs []string, container string, useSubContainer bool) bool {
	if !ContainsContainer(codecContainer(p, useSubContainer), container) {
		return false
	}
	for _, c := range codecs {
		if c != "" && listContains(p.Codec, false, c) {
			return true
		}
	}
	return false
}

// supportsLanguage prüft die Sprache eines Untertitelprofils.
func supportsLanguage(p *dto.SubtitleProfile, language string) bool {
	if p.Language == "" {
		return true
	}
	if language == "" {
		language = "und"
	}
	return ContainsContainer(p.Language, language)
}

// NormalizeContainer wählt aus einer Liste wie „mov,mp4,m4a“ den Behälter, den das Gerät abspielt
// (NormalizeMediaSourceFormatIntoSingleContainer). only beschränkt die Auswahl auf ein Profil.
func NormalizeContainer(container string, profile *dto.DeviceProfile, kind dto.DlnaProfileType, only *dto.DirectPlayProfile) string {
	if profile == nil || !strings.Contains(container, ",") {
		return container
	}
	profiles := []dto.DirectPlayProfile(profile.DirectPlayProfiles)
	if only != nil {
		profiles = []dto.DirectPlayProfile{*only}
	}
	for _, format := range split(container) {
		for i := range profiles {
			if def(profiles[i].Type) == kind && ContainsContainer(profiles[i].Container, format) {
				return format
			}
		}
	}
	return container
}
