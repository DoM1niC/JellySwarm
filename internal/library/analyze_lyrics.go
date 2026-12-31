package library

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/probe/charset"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// MaxLyrics begrenzt eine Datei mit Liedtext.
const MaxLyrics = 4 << 20

// Lyrics liest den Liedtext, der bei einem Titel liegt; nil, wenn es keinen gibt.
func (s *Service) Lyrics(ctx context.Context, i *store.Item) (*dto.LyricDto, error) {
	streams, err := s.Store.Streams(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	for _, st := range streams[i.ID] {
		if st.Type != dto.MediaStreamTypeLyric || !s.media.owns(i, st.Path) {
			continue
		}
		b, err := readLimited(st.Path, MaxLyrics)
		if err != nil {
			s.Log.Warn("Liedtext nicht lesbar", "datei", st.Path, "fehler", err)
			continue
		}
		if l := ParseLyrics(filepath.Ext(st.Path), b); l != nil {
			return l, nil
		}
	}
	return nil, nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errors.Join(errors.New("keine lesbare Datei"), err)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("Datei ist zu groß")
	}
	return b, err
}

// owns meldet, ob eine Datei im Ordner des Mediums oder im Metadatenordner des Eintrags liegt. Nur solche liest und löscht der Server.
func (x *analyzer) owns(i *store.Item, path string) bool {
	if path == "" || probe.PathProtocol(path) != dto.MediaProtocolFile {
		return false
	}
	folder := local.ContainingFolder(i)
	return folder != "" && probe.PathProtocol(folder) == dto.MediaProtocolFile && probe.Contained(folder, path) || probe.Contained(x.metadataFolder(i), path)
}

// SaveLyrics speichert einen Liedtext zu einem Titel. nil heißt: Das Format ist unbekannt. Danach ist der Titel zu aktualisieren.
func (s *Service) SaveLyrics(ctx context.Context, i *store.Item, format string, data []byte) (*dto.LyricDto, error) {
	return s.media.saveLyrics(i, format, data, s.media.libOptions(ctx, i))
}

func (x *analyzer) saveLyrics(i *store.Item, format string, data []byte, opt *dto.LibraryOptions) (*dto.LyricDto, error) {
	if len(data) > MaxLyrics {
		return nil, errors.New("Liedtext ist zu groß")
	}
	format = strings.ToLower(format)
	l := ParseLyrics("."+format, data) // kennt nur wenige Endungen, format ist danach unbedenklich
	if l == nil {
		return nil, nil
	}
	name := strings.TrimSuffix(filepath.Base(i.Path), filepath.Ext(i.Path)) + "." + format
	var errs []error
	if folder := local.ContainingFolder(i); opt.SaveLyricsWithMedia && folder != "" {
		if _, err := x.writeSide(filepath.Join(folder, name), data, false); err == nil {
			return l, nil
		} else {
			errs = append(errs, err)
		}
	}
	_, err := x.writeSide(filepath.Join(x.metadataFolder(i), name), data, false)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	return l, nil
}

// DeleteLyrics löscht alle Dateien mit Liedtext eines Titels und wertet ihn neu aus.
func (s *Service) DeleteLyrics(ctx context.Context, i *store.Item) error {
	streams, err := s.Store.Streams(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, st := range streams[i.ID] {
		if st.Type == dto.MediaStreamTypeLyric {
			if err := s.media.removeSide(i, st.Path); err != nil {
				return err
			}
		}
	}
	return s.media.refreshNow(ctx, i)
}

// removeSide löscht eine Datei, die zu einem Medium gehört, aber nie das Medium selbst.
func (x *analyzer) removeSide(i *store.Item, path string) error {
	if !x.owns(i, path) || filepath.Clean(path) == filepath.Clean(i.Path) {
		return fmt.Errorf("%w: Datei gehört nicht zum Eintrag", probe.ErrNotFound)
	}
	defer x.s.PauseWatch(path)()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (x *analyzer) refreshNow(ctx context.Context, i *store.Item) error {
	_, err := x.s.Refresh(ctx, i, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault})
	return err
}

// ParseLyrics liest einen Liedtext: LRC mit Zeiten, sonst reiner Text. nil heißt: Die Endung ist unbekannt.
func ParseLyrics(ext string, data []byte) *dto.LyricDto {
	ext = strings.ToLower(ext)
	if ext != ".lrc" && ext != ".elrc" && ext != ".txt" {
		return nil
	}
	if !utf8.Valid(data) {
		if out, _, ok := charset.ToUTF8(data); ok {
			data = out
		}
	}
	text := strings.TrimPrefix(strings.ToValidUTF8(string(data), "\ufffd"), "\ufeff")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	if ext != ".txt" {
		if l := parseLRC(text); len(l) > 0 {
			return &dto.LyricDto{Lyrics: l}
		}
	}
	l := &dto.LyricDto{}
	for line := range strings.SplitSeq(text, "\n") {
		if len(l.Lyrics) >= maxLyricLines {
			break
		}
		l.Lyrics = append(l.Lyrics, dto.LyricLine{Text: strings.TrimSpace(line)})
	}
	return l
}

var (
	lineTag = regexp.MustCompile(`\[([0-9]+):([0-9]{2})\.([0-9]{2,3})\]`)
	wordTag = regexp.MustCompile(`<([0-9]+):([0-9]{2})\.([0-9]{2,3})>`)
)

const (
	maxLyricLines = 50_000
	maxLineTags   = 200     // so oft kann sich eine Zeile wiederholen
	maxLyricText  = 8 << 20 // Text aller Zeilen zusammen; Wiederholungen zählen mit
)

// tagTime liest eine Zeitmarke; m sind die Fundstellen von lineTag oder wordTag. false heißt: Unsinn.
func tagTime(s string, m []int) (int64, bool) {
	minutes, err := strconv.ParseInt(s[m[2]:m[3]], 10, 32)
	if err != nil || minutes > 30_000 {
		return 0, false
	}
	seconds, _ := strconv.ParseInt(s[m[4]:m[5]], 10, 32)
	part, _ := strconv.ParseInt(s[m[6]:m[7]], 10, 32)
	if m[7]-m[6] == 2 {
		part *= 10
	}
	return ((minutes*60+seconds)*1000 + part) * dto.TicksPerMillisecond, true
}

// wordTime ist eine Zeitmarke im Text: Stelle in UTF-16-Einheiten, wie sie die Clients erwarten.
type wordTime struct {
	pos  int
	end  bool // Ende des Wortes davor, nicht Anfang des nächsten
	tick int64
}

// parseLRC überträgt LrcParser (karaoke-dev, MIT) und LrcLyricParser. Leer heißt: keine Zeiten gefunden.
func parseLRC(text string) []dto.LyricLine {
	type timed struct {
		start int64
		text  string
		words []wordTime
	}
	var lines []timed
	size := 0
	for line := range strings.SplitSeq(text, "\n") {
		if blank(line) {
			continue
		}
		tags := lineTag.FindAllStringSubmatchIndex(line, maxLineTags+1)
		if len(tags) > maxLineTags {
			return nil
		}
		var starts []int64
		for _, m := range tags {
			t, ok := tagTime(line, m)
			if !ok {
				return nil
			}
			starts = append(starts, t)
		}
		l := timed{text: strings.TrimSpace(lineTag.ReplaceAllString(line, ""))}
		if len(starts) == 1 { // bei mehreren Anfängen passen die Zeiten der Wörter nur zu einem
			var ok bool
			if l.text, l.words, ok = timedWords(l.text, starts[0]); !ok {
				return nil
			}
		}
		if size += len(l.text) * len(starts); size > maxLyricText || len(lines)+len(starts) > maxLyricLines {
			return nil
		}
		for _, l.start = range starts {
			lines = append(lines, l)
		}
	}
	slices.SortStableFunc(lines, func(a, b timed) int { return cmp.Compare(a.start, b.start) })
	out := make([]dto.LyricLine, len(lines))
	for n, l := range lines {
		units := utf16.Encode([]rune(l.text))
		cues := []dto.LyricLineCue{}
		for k, w := range l.words {
			c := dto.LyricLineCue{Position: w.pos, EndPosition: len(units), Start: w.tick}
			if k+1 < len(l.words) {
				c.EndPosition, c.End = l.words[k+1].pos, dto.P(l.words[k+1].tick)
			} else if n+1 < len(lines) {
				c.End = dto.P(lines[n+1].start)
			}
			if c.EndPosition > c.Position && !blank(string(utf16.Decode(units[c.Position:c.EndPosition]))) {
				cues = append(cues, c)
			}
		}
		out[n] = dto.LyricLine{Text: l.text, Start: dto.P(l.start), Cues: cues}
	}
	return out
}

// timedWords trennt Zeitmarken und Text einer Zeile (LrcTimedTextUtils.TimedTextToObject).
func timedWords(s string, start int64) (string, []wordTime, bool) {
	tags := wordTag.FindAllStringSubmatchIndex(s, -1)
	if len(tags) == 0 {
		return s, nil, true
	}
	var text strings.Builder
	var words []wordTime
	length, from := 0, 0
	space, open := false, false // Leerraum vor dem nächsten Wort; letzte Marke war ein Anfang
	write := func(v string) {
		text.WriteString(v)
		length += len(utf16.Encode([]rune(v)))
	}
	add := func(w wordTime) {
		if n := len(words); n == 0 || words[n-1].pos != w.pos || words[n-1].end != w.end {
			words = append(words, w)
		}
	}
	word := func(v string) {
		first, _ := utf8.DecodeRuneInString(v)
		last, _ := utf8.DecodeLastRuneInString(v)
		if length > 0 && (space || unicode.IsSpace(first)) {
			write(" ")
		}
		add(wordTime{pos: length, tick: start})
		write(strings.TrimSpace(v))
		space, open = unicode.IsSpace(last), true
	}
	for _, m := range tags {
		part := s[from:m[0]]
		from = m[1]
		if blank(part) {
			if open {
				add(wordTime{length, true, start})
				open = false
			}
			space = space || part != ""
		} else {
			word(part)
		}
		var ok bool
		if start, ok = tagTime(s, m); !ok {
			return "", nil, false
		}
	}
	if rest := s[from:]; !blank(rest) {
		word(rest)
	} else {
		add(wordTime{length, true, start})
	}
	return text.String(), words, true
}
