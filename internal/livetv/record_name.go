package livetv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// recordingName ist der Dateiname einer Aufnahme ohne Endung (RecordingHelper.GetRecordingName).
func recordingName(t *Timer) string {
	stamp := func(x time.Time) string { return x.Local().Format("2006_01_02_15_04_05") }
	name := t.Name
	switch {
	case t.IsProgramSeries:
		hyphen := " -"
		switch {
		case t.SeasonNumber != nil && t.EpisodeNumber != nil:
			name += fmt.Sprintf(" S%02dE%02d", *t.SeasonNumber, *t.EpisodeNumber)
			hyphen = ""
		case t.OriginalAirDate != nil && t.OriginalAirDate.Format(time.DateOnly) != t.StartDate.Format(time.DateOnly):
			name += " " + t.OriginalAirDate.Local().Format(time.DateOnly)
		default:
			name += " " + stamp(t.StartDate.Time)
		}
		if !blank(t.EpisodeTitle) {
			if full := name + hyphen + " " + t.EpisodeTitle; len(full) < 250 {
				name = full
			}
		}
	case t.IsMovie && t.ProductionYear != nil:
		name += fmt.Sprintf(" (%d)", *t.ProductionYear)
	default:
		name += " " + stamp(t.StartDate.Time)
	}
	return name
}

// fileName macht aus einem Titel aus dem Netz einen Namen, der im vorgesehenen Ordner bleibt: keine Trennzeichen, keine Punkte am Rand, nie
// leer und kurz genug für jedes Dateisystem. Das Original ersetzt nur unerlaubte Zeichen, ein Titel „..“ schriebe dort eine Ebene höher.
func fileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError || strings.ContainsRune(`"<>|:*?\/`, r) {
			return ' '
		}
		return r
	}, name)
	for len(name) > 200 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	if name = strings.Trim(name, ". \t"); name == "" {
		return "Aufnahme"
	}
	return name
}

// defaultPath ist der Aufnahmeordner, solange für die Art nichts anderes eingestellt ist.
func (s *Service) defaultPath() string {
	if p := s.Config.LiveTv().RecordingPath; !blank(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(s.Config.Data(), "livetv", "recordings")
}

// recordingPath ist die Datei, in die aufgenommen wird, und bei Serien ihr Ordner (GetRecordingPath). year ist das Jahr der Serie, wenn bekannt.
func (s *Service) recordingPath(t *Timer, year *int) (path, series string) {
	c := s.Config.LiveTv()
	path = s.defaultPath()
	dir := func(custom, sub string) {
		if !blank(custom) {
			if custom = filepath.Clean(custom); !strings.EqualFold(custom, path) {
				path = custom
				return
			}
		}
		if c.EnableRecordingSubfolders {
			path = filepath.Join(path, sub)
		}
	}
	withYear := func(y *int) string {
		n := fileName(t.Name)
		if y != nil {
			n += fmt.Sprintf(" (%d)", *y)
		}
		return n
	}
	switch {
	case t.IsProgramSeries:
		dir(c.SeriesRecordingPath, "Series")
		path = filepath.Join(path, withYear(year))
		series = path
		if t.SeasonNumber != nil {
			path = filepath.Join(path, fmt.Sprintf("Season %d", *t.SeasonNumber))
		}
	case t.IsMovie:
		dir(c.MovieRecordingPath, "Movies")
		path = filepath.Join(path, withYear(t.ProductionYear))
	case t.tagged("Kids"):
		dir("", "Kids")
		path = filepath.Join(path, withYear(t.ProductionYear))
	case t.tagged("Sports"):
		dir("", "Sports")
		path = filepath.Join(path, fileName(t.Name))
	default:
		dir("", "Other")
		path = filepath.Join(path, fileName(t.Name))
	}
	return filepath.Join(path, fileName(recordingName(t))+".ts"), series
}

// unique hängt „ - 1“ und so weiter an, bis es die Datei noch nicht gibt.
func unique(path string, taken func(string) bool) string {
	base := strings.TrimSuffix(path, filepath.Ext(path))
	for n := 1; ; n++ {
		if _, err := os.Lstat(path); err != nil && !taken(path) {
			return path
		}
		path = fmt.Sprintf("%s - %d%s", base, n, filepath.Ext(path))
	}
}
