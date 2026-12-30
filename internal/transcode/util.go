// Package transcode baut ffmpeg-Aufrufe wie Jellyfin 12.4 (EncodingHelper), liefert HLS und progressive Ausgabe und
// verwaltet die laufenden Transkodierungen.
package transcode

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var (
	// containerRE entspricht ContainerValidationRegex; \z statt $ schließt einen angehängten Zeilenumbruch aus.
	containerRE = regexp.MustCompile(`\A[a-zA-Z0-9\-\._,|]{0,40}\z`)
	// levelRE entspricht LevelValidationRegex, hier als voller Treffer.
	levelRE = regexp.MustCompile(`\A-?[0-9]+(?:\.[0-9]+)?\z`)
	spaceRE = regexp.MustCompile(`\s+`)
)

func validName(s string) bool { return containerRE.MatchString(s) }

func eq(a, b string) bool { return strings.EqualFold(a, b) }

func eqAny(a string, bs ...string) bool {
	for _, b := range bs {
		if strings.EqualFold(a, b) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(sub)) }

func hasPrefix(s, p string) bool { return len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) }

func hasSuffix(s, p string) bool { return len(s) >= len(p) && strings.EqualFold(s[len(s)-len(p):], p) }

// split teilt an | und , und lässt Leeres weg.
func split(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '|' || r == ',' })
}

func first(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}

// or liefert den Zeigerwert oder den Ersatz.
func or[T any](p *T, d T) T {
	if p == nil {
		return d
	}
	return *p
}

// some liefert den ersten gesetzten Zeiger.
func some[T any](ps ...*T) *T {
	for _, p := range ps {
		if p != nil {
			return p
		}
	}
	return nil
}

func val[T any](p *T) T { return or(p, *new(T)) }

func itoa[T ~int | ~int64](v T) string { return strconv.FormatInt(int64(v), 10) }

// f32 schreibt eine Zahl wie float.ToString (kürzeste eindeutige Form in einfacher Genauigkeit).
func f32(v float64) string { return strconv.FormatFloat(v, 'f', -1, 32) }

// f64 schreibt eine Zahl wie double.ToString.
func f64(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// round rundet wie Convert.ToInt32 (zur geraden Zahl) und begrenzt auf den Bereich von int32.
func round(v float64) int {
	if math.IsNaN(v) {
		return 0
	}
	return int(max(math.MinInt32, min(math.MaxInt32, math.RoundToEven(v))))
}

// clamp32 begrenzt auf int32.
func clamp32(v int64) int { return int(max(math.MinInt32, min(math.MaxInt32, v))) }

// parseInt liest eine Zahl wie int.TryParse.
func parseInt(s string) *int {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return nil
	}
	return dto.P(int(n))
}

// parseFloat liest eine Zahl wie double.TryParse, aber nur endliche Werte.
func parseFloat(s string) *float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// timeParam schreibt Ticks als hh:mm:ss.fff. Wie im Original entfallen ganze Tage.
func timeParam(ticks int64) string {
	ms := ticks / dto.TicksPerMillisecond
	if ms < 0 {
		ms = -ms
	}
	p := func(v int64, n int) string {
		s := itoa(v)
		return strings.Repeat("0", max(0, n-len(s))) + s
	}
	return p(ms/3600000%24, 2) + ":" + p(ms/60000%60, 2) + ":" + p(ms/1000%60, 2) + "." + p(ms%1000, 3)
}

// collapse fasst Leerraum zusammen.
func collapse(s string) string { return strings.TrimSpace(spaceRE.ReplaceAllString(s, " ")) }

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func trimExt(p string) string { return strings.TrimSuffix(p, filepath.Ext(p)) }

// Version ist eine Versionsnummer wie System.Version; fehlende Stellen sind -1.
type Version [4]int

func ver(n ...int) Version {
	v := Version{-1, -1, -1, -1}
	copy(v[:], n)
	return v
}

// ParseVersion liest „7.1.1“; Unlesbares ergibt 0.
func ParseVersion(s string) Version {
	v := ver()
	for i, t := range strings.Split(strings.Trim(s, "."), ".") {
		n, err := strconv.Atoi(t)
		if err != nil || i >= len(v) {
			break
		}
		v[i] = n
	}
	if v[0] < 0 {
		return ver(0, 0)
	}
	return v
}

// AtLeast meldet v >= w.
func (v Version) AtLeast(w Version) bool {
	for i := range v {
		if v[i] != w[i] {
			return v[i] > w[i]
		}
	}
	return true
}

func (v Version) String() string {
	var t []string
	for _, n := range v {
		if n < 0 {
			break
		}
		t = append(t, itoa(n))
	}
	return strings.Join(t, ".")
}

// esc entschärft Fremdes für eine Stelle zwischen Anführungszeichen (wie EscapeProcessArgument): SplitArgs liefert
// danach genau den Ausgangstext zurück. NUL entfällt, es ist in keinem Argument möglich.
func esc(s string) string {
	var b strings.Builder
	back := 0
	for i := range len(s) {
		switch s[i] {
		case 0:
			continue
		case '\\':
			back++
			continue
		case '"':
			b.WriteString(strings.Repeat(`\`, back*2+1))
		default:
			b.WriteString(strings.Repeat(`\`, back))
		}
		back = 0
		b.WriteByte(s[i])
	}
	b.WriteString(strings.Repeat(`\`, back*2))
	return b.String()
}

// quote setzt Fremdes als genau ein Argument in Anführungszeichen.
func quote(s string) string { return `"` + esc(s) + `"` }

// headerValue macht aus Fremdem einen einzeiligen Kopfzeilenwert.
func headerValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// SplitArgs zerlegt eine Befehlszeile nach denselben Regeln wie .NET (ProcessStartInfo.Arguments unter Unix).
func SplitArgs(line string) []string {
	var out []string
	space := func(c byte) bool { return c == ' ' || c == '\t' }
	for i, n := 0, len(line); ; {
		for i < n && space(line[i]) {
			i++
		}
		if i == n {
			return out
		}
		var b strings.Builder
		quoted := false
		for i < n {
			back := i
			for i < n && line[i] == '\\' {
				i++
			}
			if back = i - back; back > 0 {
				if i < n && line[i] == '"' {
					// 2n Schrägstriche ergeben n, ein übriger macht das Anführungszeichen wörtlich
					b.WriteString(strings.Repeat(`\`, back/2))
					if back%2 != 0 {
						b.WriteByte('"')
						i++
					}
				} else {
					b.WriteString(strings.Repeat(`\`, back))
				}
				continue
			}
			c := line[i]
			if space(c) && !quoted {
				break
			}
			i++
			switch {
			case c != '"':
				b.WriteByte(c)
			case quoted && i < n && line[i] == '"':
				b.WriteByte('"')
				i++
			default:
				quoted = !quoted
			}
		}
		out = append(out, b.String())
	}
}
