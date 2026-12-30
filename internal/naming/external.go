package naming

import (
	"slices"
	"strings"
)

// ExternalKind ist die Art einer Datei neben einem Medium.
type ExternalKind uint8

const (
	ExternalSubtitle ExternalKind = iota
	ExternalAudio
	ExternalLyric
)

// External ist eine Datei neben einem Medium und was ihr Name verrät.
type External struct {
	Path, Language, Title                  string
	IsDefault, IsForced, IsHearingImpaired bool
}

// LanguageFinder übersetzt einen Sprachcode oder -namen („de“, „ger“, „German“) in den dreistelligen Code oder, bei
// regionalen Varianten, in den mit Bindestrich („pt-BR“). Unbekannt = leer.
type LanguageFinder func(code string) string

// ParseExternal liest eine externe Datei; nil, wenn die Endung nicht passt. extra ist der Teil des Namens hinter dem
// des Mediums, z. B. „.de.forced“.
func (o *Options) ParseExternal(path, extra string, kind ExternalKind, language LanguageFinder) *External {
	switch {
	case path == "":
		return nil
	case kind == ExternalSubtitle && (o.IsSubtitleFile(path) || strings.EqualFold(Ext(path), ".idx")): // .idx nennt die Sprachen eines .sub
	case kind == ExternalAudio && o.IsAudioFile(path):
	case kind == ExternalLyric && o.IsLyricFile(path):
	default:
		return nil
	}
	e := &External{Path: path}
	title := ""
	for { // von hinten nach vorn
		i := strings.LastIndexByte(extra, '.')
		if i < 0 {
			break
		}
		flag := extra[i+1:]
		has := func(list ...string) bool {
			return slices.ContainsFunc(list, func(s string) bool { return indexFold(flag, s) >= 0 })
		}
		switch {
		case has("default"):
			e.IsDefault = true
		case has("foreign", "forced"):
			e.IsForced = true
		default:
			lang := language(flag)
			switch {
			case lang != "" && e.Language == "":
				e.Language = lang
			case lang != "" && e.Language == "hin": // „hi“ heißt auch hörgeschädigt; Hindi nur, wenn keine andere Sprache folgt
				e.Language, e.IsHearingImpaired = lang, true
			case strings.EqualFold(flag, "cc") || strings.EqualFold(flag, "hi") || strings.EqualFold(flag, "sdh"):
				e.IsHearingImpaired = true
			default:
				title = extra[i:] + title
			}
		}
		extra = extra[:i]
	}
	e.Title = strings.TrimPrefix(title, ".")
	return e
}
