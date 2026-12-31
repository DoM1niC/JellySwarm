// Package subtitle liest und schreibt Textuntertitel (srt, vtt, ass, ssa, ttml, JSON). Verhalten nach libse 4.0.12
// (Subtitle Edit), die das Original dafür benutzt; Zeilenumbrüche im Text sind immer „\n“.
package subtitle

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// MaxSize begrenzt die Größe einer eingelesenen Untertiteldatei.
const MaxSize = 32 << 20

const (
	maxOutput = 2 * MaxSize
	maxLines  = 2_000_000
	maxText   = 64 << 10 // Text eines Eintrags; was darüber hinausgeht, fällt weg
	maxStyles = 10_000
	maxName   = 1 << 10 // Namen von Stilen, Schriften und Farben
)

var (
	ErrFormat = errors.New("Untertitelformat wird nicht unterstützt")
	ErrEmpty  = errors.New("Untertitel enthält keine lesbaren Einträge")
	ErrSize   = errors.New("Untertiteldatei ist zu groß")
)

// Cue ist ein einzelner Untertitel.
type Cue struct {
	Number     int
	Start, End time.Duration
	Text       string

	Style, Region string // vtt, ttml
	Extra         string // Stil bei ass/ssa
	Actor, Effect string
	MarginL       string
	MarginR       string
	MarginV       string
	Layer         int
	Comment       bool
}

// Subtitle ist eine eingelesene Untertiteldatei.
type Subtitle struct {
	Cues           []Cue
	Header, Footer string
}

func (s *Subtitle) renumber() {
	for i := range s.Cues {
		s.Cues[i].Number = i + 1
	}
}

// Extension bringt Codecnamen auf die Endung, unter der die Formate geführt werden.
func Extension(codecOrExtension string) string {
	switch f := strings.ToLower(strings.TrimPrefix(codecOrExtension, ".")); f {
	case "subrip":
		return "srt"
	case "webvtt":
		return "vtt"
	default:
		return f
	}
}

// CanParse sagt, ob es für die Endung einen Leser gibt.
func CanParse(extension string) bool {
	switch Extension(extension) {
	case "srt", "vtt", "ass", "ssa", "ttml", "dfxp":
		return true
	}
	return false
}

// guard beendet die Arbeit, wenn niemand mehr auf sie wartet oder das Ergebnis zu groß wird.
type guard struct {
	ctx context.Context
	n   int
	err error
}

// stop gehört in jede Schleife über Zeilen oder Einträge; size ist die Größe des bisherigen Ergebnisses.
func (g *guard) stop(size int) bool {
	if g.n++; g.err == nil && g.n%256 == 0 {
		g.err = g.ctx.Err()
	}
	if g.err == nil && size > maxOutput {
		g.err = ErrSize
	}
	return g.err != nil
}

// clip kürzt auf höchstens n Bytes, ohne ein Zeichen zu zerteilen.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Parse liest Untertitel. Dateien mit einzelnen fehlerhaften Einträgen werden so weit wie möglich übernommen.
func Parse(data []byte, format string) (*Subtitle, error) {
	return parse(&guard{ctx: context.Background()}, data, format)
}

func parse(g *guard, data []byte, format string) (*Subtitle, error) {
	if len(data) > MaxSize {
		return nil, ErrSize
	}
	text := decodeText(data)
	if strings.Count(text, "\n")+strings.Count(text, "\r") > maxLines {
		return nil, ErrSize
	}
	lines := splitLines(text)
	var s *Subtitle
	var err error
	switch Extension(format) {
	case "srt":
		s = parseSRT(g, lines)
	case "vtt":
		s = parseVTT(g, lines)
	case "ass":
		s = parseASS(g, lines)
	case "ssa":
		s = parseSSA(g, lines)
	case "ttml", "dfxp":
		s, err = parseTTML(g, lines)
	default:
		return nil, fmt.Errorf("%w: %s", ErrFormat, format)
	}
	if err = cmp.Or(err, g.err); err != nil {
		return nil, err
	}
	if len(s.Cues) == 0 {
		return nil, fmt.Errorf("%w (%s)", ErrEmpty, format)
	}
	return s, nil
}

// CanWrite sagt, ob es für das Format einen Schreiber gibt.
func CanWrite(format string) bool {
	switch Extension(format) {
	case "srt", "vtt", "ass", "ssa", "ttml", "json":
		return true
	}
	return false
}

// Write gibt die Untertitel im angegebenen Format aus.
func (s *Subtitle) Write(format string) ([]byte, error) {
	return s.write(&guard{ctx: context.Background()}, format)
}

func (s *Subtitle) write(g *guard, format string) ([]byte, error) {
	var out string
	switch Extension(format) {
	case "srt":
		out = writeSRT(g, s)
	case "vtt":
		out = writeVTT(g, s)
	case "ass":
		out = writeASS(g, s, "untitled")
	case "ssa":
		out = writeSSA(g, s, "untitled")
	case "ttml":
		out = writeTTML(g, s)
	case "json":
		return s.writeJSON()
	default:
		return nil, fmt.Errorf("%w: %s", ErrFormat, format)
	}
	if g.err != nil {
		return nil, g.err
	}
	return []byte(out), nil
}

// Window beschränkt eine Umwandlung auf einen Ausschnitt.
type Window struct {
	StartTicks, EndTicks int64 // EndTicks 0 = bis zum Schluss
	KeepTimestamps       bool  // sonst werden die Zeiten um StartTicks nach vorn geschoben
}

// Filter wirft Einträge außerhalb des Ausschnitts weg und verschiebt die übrigen.
func (s *Subtitle) Filter(w Window) {
	start, end := dto.FromTicks(w.StartTicks), dto.FromTicks(w.EndTicks)
	s.Cues = slices.DeleteFunc(s.Cues, func(c Cue) bool {
		return c.Start < start && c.End < start || w.EndTicks > 0 && c.Start > end
	})
	if w.KeepTimestamps {
		return
	}
	for i := range s.Cues {
		s.Cues[i].Start = max(0, s.Cues[i].Start-start)
		s.Cues[i].End = max(0, s.Cues[i].End-start)
	}
}

// SameFormat sagt, ob die Datei ohne Umwandlung ausgeliefert werden kann (ass ist eine Obermenge von ssa).
func SameFormat(from, to string) bool {
	return strings.EqualFold(from, to) || strings.EqualFold(from, "ssa") && strings.EqualFold(to, "ass")
}

// Convert wandelt den Inhalt einer Untertiteldatei um. Gleiche Formate werden unverändert zurückgegeben.
func Convert(ctx context.Context, data []byte, from, to string, w Window) ([]byte, error) {
	if SameFormat(from, to) {
		return data, nil
	}
	if !CanWrite(to) {
		return nil, fmt.Errorf("%w: %s", ErrFormat, to)
	}
	g := &guard{ctx: ctx}
	s, err := parse(g, data, from)
	if err != nil {
		return nil, err
	}
	s.Filter(w)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.write(g, to)
}

// AddTimestampMap ergänzt die X-TIMESTAMP-MAP für HLS (Versatz 10 s wie bei den ts-Segmenten).
func AddTimestampMap(vtt []byte) []byte {
	return bytes.Replace(vtt, []byte("WEBVTT"), []byte("WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:900000,LOCAL:00:00:00.000"), 1000)
}

// TrackEvent ist ein Eintrag in der Form der API (SubtitleTrackEvent).
type TrackEvent struct {
	ID                 string `json:"Id"`
	Text               string
	StartPositionTicks int64
	EndPositionTicks   int64
}

// TrackInfo ist die JSON-Ausgabe der API (SubtitleTrackInfo).
type TrackInfo struct {
	TrackEvents []TrackEvent
}

// TrackInfo liefert die Einträge in der Form der API.
func (s *Subtitle) TrackInfo() TrackInfo {
	out := TrackInfo{TrackEvents: make([]TrackEvent, 0, len(s.Cues))}
	for _, c := range s.Cues {
		out.TrackEvents = append(out.TrackEvents, TrackEvent{
			ID: strconv.Itoa(c.Number), Text: c.Text, StartPositionTicks: dto.Ticks(c.Start), EndPositionTicks: dto.Ticks(c.End),
		})
	}
	return out
}

func (s *Subtitle) writeJSON() ([]byte, error) { return json.Marshal(s.TrackInfo()) }

// decodeText beachtet nur Byte-Order-Marken; andere Zeichensätze wandelt der Aufrufer vorher um.
func decodeText(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		b = b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return utf16Text(b[2:], func(p []byte) uint16 { return uint16(p[0]) | uint16(p[1])<<8 })
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return utf16Text(b[2:], func(p []byte) uint16 { return uint16(p[1]) | uint16(p[0])<<8 })
	}
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func utf16Text(b []byte, unit func([]byte) uint16) string {
	u := make([]uint16, 0, len(b)/2)
	for ; len(b) >= 2; b = b[2:] {
		u = append(u, unit(b))
	}
	return string(utf16.Decode(u))
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(s, "\n")
	if n := len(lines); lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}

func trimEnd(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }

func isInteger(s string) bool { _, ok := parseInt(s); return ok }

func parseInt(s string) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int(n), err == nil
}

func milliseconds(f float64) time.Duration {
	if math.IsNaN(f) || math.Abs(f) > 1e12 {
		return 0
	}
	return time.Duration(math.Round(f * float64(time.Millisecond)))
}

func timeCode(h, m, s, ms int) time.Duration {
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second + time.Duration(ms)*time.Millisecond
}

// clock zerlegt eine Zeit in Stunden, Minuten, Sekunden und Millisekunden (ohne Vorzeichen).
func clock(d time.Duration) (h, m, s, ms int) {
	d = d.Abs()
	return int(d / time.Hour), int(d / time.Minute % 60), int(d / time.Second % 60), int(d / time.Millisecond % 1000)
}

// framesToMilliseconds rechnet die Bildnummer innerhalb einer Sekunde um.
func framesToMilliseconds(frames, rate float64) int {
	return min(999, int(math.Round(frames*(1000/exactRate(rate)))))
}

func exactRate(rate float64) float64 {
	for _, r := range []float64{24, 30, 60, 120} {
		if math.Abs(rate-r*1000/1001) < 0.01 {
			return r * 1000 / 1001
		}
	}
	return rate
}

// removeOverrides entfernt {\…}-Anweisungen und wandelt die Umbruchzeichen von ass um (Utilities.RemoveSsaTags).
func removeOverrides(s string) string {
	k := strings.Index(s, "{\\")
	if kara := strings.Index(s, "{Kara Effector"); k == -1 || kara >= 0 && kara < k {
		k = kara
	}
	if k >= 0 {
		var b strings.Builder
		b.WriteString(s[:k])
		for s = s[k:]; ; {
			l := strings.IndexByte(s, '}')
			if l < 0 {
				break
			}
			s = s[l+1:]
			n := strings.IndexByte(s, '{')
			if n < 0 {
				break
			}
			b.WriteString(s[:n])
			s = s[n:]
		}
		b.WriteString(s)
		s = b.String()
	}
	if strings.Contains(s, "\\") {
		s = strings.NewReplacer("\\n", "\n", "\\N", "\n", "\\h", " ").Replace(s)
	}
	return s
}

func collapseBreaks(s string) string {
	for strings.Contains(s, "\n\n") {
		s = strings.ReplaceAll(s, "\n\n", "\n")
	}
	return s
}
