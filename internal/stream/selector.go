package stream

import (
	"cmp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// DefaultAudioIndex wählt die Tonspur nach den bevorzugten Sprachen; preferDefault zieht Standardspuren vor.
func DefaultAudioIndex(streams []dto.MediaStream, languages []string, preferDefault bool) *int {
	sorted := byScore(streams, dto.MediaStreamTypeAudio, languages)
	if preferDefault {
		if s := first(sorted, func(s *dto.MediaStream) bool { return s.IsDefault }); s != nil {
			return dto.P(s.Index)
		}
	}
	return indexOf(first(sorted, nil))
}

// DefaultSubtitleIndex wählt die Untertitelspur nach der Einstellung des Nutzers.
func DefaultSubtitleIndex(streams []dto.MediaStream, languages []string, mode dto.SubtitlePlaybackMode, audioLanguage string) *int {
	preferred := func(s *dto.MediaStream) bool { return matchesLanguage(s.Language, languages) }
	var sorted []*dto.MediaStream
	for i := range streams {
		if streams[i].Type == dto.MediaStreamTypeSubtitle {
			sorted = append(sorted, &streams[i])
		}
	}
	// extern > Standard > volle Spur in der Sprache > erzwungene in der Sprache > erzwungene ohne Sprache > erzwungene
	sortFlags(sorted, func(s *dto.MediaStream) []bool {
		return []bool{s.IsExternal, s.IsDefault, !s.IsForced && preferred(s), s.IsForced && preferred(s), s.IsForced && undefinedLanguage(s.Language), s.IsForced}
	})
	switch def(mode) {
	case dto.SubtitlePlaybackModeDefault:
		return indexOf(first(sorted, flagged))
	case dto.SubtitlePlaybackModeSmart:
		// Nur wenn der Ton nicht in einer der gewünschten Sprachen ist, sonst wie „nur erzwungene“.
		if !containsFold(languages, audioLanguage) {
			return indexOf(first(sorted, preferred))
		}
		return indexOf(first(onlyForced(sorted, languages), nil))
	case dto.SubtitlePlaybackModeAlways:
		if s := first(sorted, func(s *dto.MediaStream) bool { return !s.IsForced && preferred(s) }); s != nil {
			return dto.P(s.Index)
		}
		return indexOf(first(onlyForced(sorted, languages), nil))
	case dto.SubtitlePlaybackModeOnlyForced:
		return indexOf(first(onlyForced(sorted, languages), nil))
	}
	return nil
}

// ScoreSubtitles bewertet die Untertitel, die nach der Einstellung in Frage kommen (Feld Score).
func ScoreSubtitles(streams []dto.MediaStream, languages []string, mode dto.SubtitlePlaybackMode, audioLanguage string) {
	list := byScore(streams, dto.MediaStreamTypeSubtitle, languages)
	keep := func(ok func(*dto.MediaStream) bool) {
		list = slices.DeleteFunc(list, func(s *dto.MediaStream) bool { return !ok(s) })
	}
	switch def(mode) {
	case dto.SubtitlePlaybackModeNone:
		return
	case dto.SubtitlePlaybackModeDefault:
		keep(flagged)
	case dto.SubtitlePlaybackModeSmart:
		if containsFold(languages, audioLanguage) {
			list = onlyForced(list, languages)
		} else {
			keep(func(s *dto.MediaStream) bool { return matchesLanguage(s.Language, languages) })
		}
	case dto.SubtitlePlaybackModeAlways:
		keep(func(s *dto.MediaStream) bool { return !s.IsForced && matchesLanguage(s.Language, languages) })
	case dto.SubtitlePlaybackModeOnlyForced:
		list = onlyForced(list, languages)
	}
	for _, s := range list {
		s.Score = dto.P(streamScore(s, languages))
	}
}

// first liefert die erste passende Spur; ok nil lässt alle zu.
func first(l []*dto.MediaStream, ok func(*dto.MediaStream) bool) *dto.MediaStream {
	for _, s := range l {
		if ok == nil || ok(s) {
			return s
		}
	}
	return nil
}

func indexOf(s *dto.MediaStream) *int {
	if s == nil {
		return nil
	}
	return dto.P(s.Index)
}

func flagged(s *dto.MediaStream) bool { return s.IsExternal || s.IsDefault || s.IsForced }

func byScore(streams []dto.MediaStream, kind dto.MediaStreamType, languages []string) []*dto.MediaStream {
	var l []*dto.MediaStream
	for i := range streams {
		if def(streams[i].Type) == kind {
			l = append(l, &streams[i])
		}
	}
	slices.SortStableFunc(l, func(a, b *dto.MediaStream) int {
		return cmp.Compare(streamScore(b, languages), streamScore(a, languages))
	})
	return l
}

// sortFlags ordnet nach mehreren Kennzeichen, gesetzte zuerst.
func sortFlags(l []*dto.MediaStream, flags func(*dto.MediaStream) []bool) {
	slices.SortStableFunc(l, func(a, b *dto.MediaStream) int {
		x, y := flags(a), flags(b)
		for i := range x {
			if x[i] != y[i] {
				if x[i] {
					return -1
				}
				return 1
			}
		}
		return 0
	})
}

// matchesLanguage: Ohne Vorlieben passt jede Sprache.
func matchesLanguage(language string, preferred []string) bool {
	return len(preferred) == 0 || containsFold(preferred, language)
}

func undefinedLanguage(language string) bool {
	switch strings.ToLower(language) {
	case "", "und", "unknown", "undetermined", "mul", "zxx":
		return true
	}
	return false
}

// onlyForced liefert erzwungene Spuren in der Sprache, danach solche ohne Sprachangabe.
func onlyForced(l []*dto.MediaStream, languages []string) []*dto.MediaStream {
	var r []*dto.MediaStream
	for _, s := range l {
		if s.IsForced && (matchesLanguage(s.Language, languages) || undefinedLanguage(s.Language)) {
			r = append(r, s)
		}
	}
	sortFlags(r, func(s *dto.MediaStream) []bool {
		return []bool{matchesLanguage(s.Language, languages), undefinedLanguage(s.Language)}
	})
	return r
}

func streamScore(s *dto.MediaStream, languages []string) int {
	score := 1
	if i := slices.IndexFunc(languages, func(l string) bool { return equal(l, s.Language) }); i >= 0 {
		score = 101 - i
	}
	for _, flag := range []bool{s.IsForced, s.IsDefault, s.SupportsExternalStream, IsTextSubtitle(s), s.IsExternal} {
		score *= 10
		if flag {
			score++
		}
		score++
	}
	return score
}

// TrackPrefs sind die Einstellungen eines Nutzers und seine letzte Wahl bei diesem Titel.
type TrackPrefs struct {
	AudioLanguage, SubtitleLanguage     string // AudioLanguage darf „OriginalLanguage“ sein
	SubtitleMode                        dto.SubtitlePlaybackMode
	PlayDefaultAudio                    bool
	RememberAudio, RememberSubtitles    bool // Einstellung des Nutzers und vom Titel erlaubt
	SavedAudioIndex, SavedSubtitleIndex *int
	OriginalLanguage                    string
	// Languages liefert alle Kürzel einer Sprache („de“ → „deu“, „ger“); nil oder ein leeres Ergebnis: nur die Angabe selbst.
	Languages func(string) []string
}

func (p *TrackPrefs) languages(s string) []string {
	if s == "" {
		return nil
	}
	if p.Languages != nil {
		if l := p.Languages(s); len(l) > 0 {
			return l
		}
	}
	return []string{s}
}

// SetDefaultStreams trägt Standardspuren und Bewertung in die Quelle ein (SetDefaultAudioAndSubtitleStreamIndices).
// Das Ergebnis gehört als AudioIndexSource in Options bzw. Request.
func SetDefaultStreams(src *dto.MediaSourceInfo, kind dto.MediaType, p TrackPrefs) AudioIndexSource {
	completeSource(src)
	switch kind {
	case dto.MediaTypeAudio:
		if s := findStream(src, func(s *dto.MediaStream) bool { return s.Type == dto.MediaStreamTypeAudio }); s != nil {
			src.DefaultAudioStreamIndex = dto.P(s.Index)
		}
		return AudioIndexNone
	case dto.MediaTypeVideo:
	default:
		return AudioIndexNone
	}
	from := p.setAudio(src)
	p.setSubtitle(src)
	return from
}

func (p *TrackPrefs) setAudio(src *dto.MediaSourceInfo) AudioIndexSource {
	if i := p.SavedAudioIndex; i != nil && p.RememberAudio && mediaStream(src, dto.MediaStreamTypeAudio, *i) != nil {
		src.DefaultAudioStreamIndex = dto.P(*i)
		return AudioIndexUser
	}
	preferred := p.AudioLanguage
	if equal(p.AudioLanguage, "OriginalLanguage") {
		if p.PlayDefaultAudio {
			src.DefaultAudioStreamIndex = DefaultAudioIndex(src.MediaStreams, p.languages(p.OriginalLanguage), true)
			return AudioIndexNone
		}
		known := strings.TrimSpace(p.OriginalLanguage) != ""
		// Wie im Original die Stelle in der Liste, nicht der Index der Spur.
		n := slices.IndexFunc(src.MediaStreams, func(s dto.MediaStream) bool { return s.Type == dto.MediaStreamTypeAudio && s.IsOriginal })
		if n >= 0 && (!known || slices.Contains(p.languages(src.MediaStreams[n].Language), p.languages(p.OriginalLanguage)[0])) {
			src.DefaultAudioStreamIndex = &n
			return AudioIndexNone
		}
		if known {
			preferred = p.OriginalLanguage
		}
	}
	languages := p.languages(preferred)
	src.DefaultAudioStreamIndex = DefaultAudioIndex(src.MediaStreams, languages, p.PlayDefaultAudio)
	from := AudioIndexNone
	if p.PlayDefaultAudio {
		from |= AudioIndexDefault
	}
	if len(languages) > 0 {
		from |= AudioIndexLanguage
	}
	return from
}

func (p *TrackPrefs) setSubtitle(src *dto.MediaSourceInfo) {
	mode := def(p.SubtitleMode)
	if i := p.SavedSubtitleIndex; i != nil && p.RememberSubtitles && mode != dto.SubtitlePlaybackModeNone {
		saved := mediaStream(src, dto.MediaStreamTypeSubtitle, *i)
		// „Nur erzwungene“ schließt volle Spuren aus, auch gemerkte.
		if *i == -1 || saved != nil && (mode != dto.SubtitlePlaybackModeOnlyForced || saved.IsForced) {
			src.DefaultSubtitleStreamIndex = dto.P(*i)
			return
		}
	}
	audioLanguage := ""
	if i := src.DefaultAudioStreamIndex; i != nil {
		if a := mediaStream(src, dto.MediaStreamTypeAudio, *i); a != nil {
			audioLanguage = a.Language
		}
	}
	languages := p.languages(p.SubtitleLanguage)
	src.DefaultSubtitleStreamIndex = DefaultSubtitleIndex(src.MediaStreams, languages, mode, audioLanguage)
	ScoreSubtitles(src.MediaStreams, languages, mode, audioLanguage)
}
