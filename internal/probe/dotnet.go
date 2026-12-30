package probe

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Kleine Entsprechungen zu .NET-Funktionen, auf deren Verhalten sich das Original stützt.

// parseInt entspricht int.TryParse (32 Bit, umgebende Leerzeichen und Vorzeichen erlaubt).
func parseInt(s string) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int(n), err == nil
}

func parseIntPtr(s string) *int {
	if n, ok := parseInt(s); ok {
		return &n
	}
	return nil
}

func parseLongPtr(s string) *int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// parseSeconds entspricht TimeSpan.FromSeconds(double.Parse(s)).Ticks.
func parseSeconds(s string) (int64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return secondsToTicks(f)
}

func secondsToTicks(f float64) (int64, bool) {
	t := f * float64(dto.TicksPerSecond)
	if math.IsNaN(t) || t >= math.MaxInt64 || t <= math.MinInt64 {
		return 0, false
	}
	return int64(t), true
}

// parseTimeSpan entspricht TimeSpan.TryParse: d | [d.]hh:mm[:ss[.fffffff]] | d:hh:mm:ss[.fffffff].
func parseTimeSpan(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	num := func(p string, maxValue int) (int, bool) {
		if p == "" || len(p) > 8 {
			return 0, false
		}
		n := 0
		for _, c := range []byte(p) {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, n <= maxValue
	}
	parts := strings.Split(s, ":")
	var d, h, m, sec, frac int
	ok := true
	need := func(v int, good bool) int { ok = ok && good; return v }
	if len(parts) == 1 {
		d = need(num(parts[0], 10675199))
	} else {
		if len(parts) == 4 {
			d = need(num(parts[0], 10675199))
			parts = parts[1:]
		} else if a, b, found := strings.Cut(parts[0], "."); found {
			d = need(num(a, 10675199))
			parts[0] = b
		}
		if len(parts) > 3 {
			return 0, false
		}
		if len(parts) == 3 {
			a, b, found := strings.Cut(parts[2], ".")
			if found {
				if len(b) > 7 {
					return 0, false
				}
				if b != "" {
					frac = need(num((b + "0000000")[:7], 9999999))
				}
			}
			parts[2] = a
		}
		if len(parts) == 3 && d == 0 && frac == 0 {
			// „24:00:00“ liest .NET als d:hh:mm
			if v, good := num(parts[0], 10675199); good && v > 23 {
				d, parts = v, []string{parts[1], parts[2]}
			}
		}
		h, m = need(num(parts[0], 23)), need(num(parts[1], 59))
		if len(parts) == 3 {
			sec = need(num(parts[2], 59))
		}
	}
	if !ok {
		return 0, false
	}
	if d > 106000 { // mehr passt nicht in time.Duration und ist als Laufzeit unsinnig
		return 0, false
	}
	t := time.Duration(d)*24*time.Hour + time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec)*time.Second + time.Duration(frac)*100
	if neg {
		t = -t
	}
	return t, true
}

var dateLayouts = []string{
	time.RFC3339Nano, "2006-01-02T15:04:05.9999999", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05 -07:00", "2006-01-02 15:04:05",
	"2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02 15:04", "2006-1-2", "2006/1/2", "2006/1/2 15:04:05", "2006-1", "2006/1",
	"1/2/2006", "1/2/2006 15:04:05", "1/2/2006 3:04:05 PM", "January 2, 2006", "Jan 2, 2006", "2 January 2006", "2 Jan 2006",
	"January 2006", "Jan 2006", time.RFC1123, time.RFC1123Z, "2006",
}

// parseDate entspricht FFProbeHelpers.GetDictionaryDateTime (DateTime.TryParse bzw. „yyyy“, Ergebnis in UTC).
func parseDate(s string) *dto.Time {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil && t.Year() >= 1 {
			return dto.P(dto.At(t))
		}
	}
	return nil
}

func isSpace(s string) bool { return strings.TrimSpace(s) == "" }

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func hasSuffixFold(s, suf string) bool {
	return len(s) >= len(suf) && strings.EqualFold(s[len(s)-len(suf):], suf)
}

// replaceFold ersetzt alle Vorkommen ohne Rücksicht auf Groß-/Kleinschreibung und meldet, ob es eins gab.
func replaceFold(s, old, repl string) (string, bool) {
	r, o := []rune(s), []rune(old)
	eq := func(i int) bool {
		if i+len(o) > len(r) {
			return false
		}
		for j, c := range o {
			if r[i+j] != c && unicode.ToUpper(r[i+j]) != unicode.ToUpper(c) {
				return false
			}
		}
		return true
	}
	var b strings.Builder
	found := false
	for i := 0; i < len(r); {
		if eq(i) {
			b.WriteString(repl)
			i += len(o)
			found = true
			continue
		}
		b.WriteRune(r[i])
		i++
	}
	if !found {
		return s, false
	}
	return b.String(), true
}

func firstToUpper(s string) string {
	for i, r := range s {
		if i == 0 && unicode.IsLower(r) {
			return string(unicode.ToUpper(r)) + s[len(string(r)):]
		}
		break
	}
	return s
}

// titleCase entspricht TextInfo.ToTitleCase: ganz groß geschriebene Wörter bleiben.
func titleCase(s string) string {
	r := []rune(s)
	for i := 0; i < len(r); {
		if !unicode.IsLetter(r[i]) {
			i++
			continue
		}
		j, lower := i, false
		for j < len(r) && (unicode.IsLetter(r[j]) || unicode.IsMark(r[j]) || (r[j] == '\'' && j > i)) {
			lower = lower || unicode.IsLower(r[j])
			j++
		}
		if lower {
			for k := i + 1; k < j; k++ {
				r[k] = unicode.ToLower(r[k])
			}
		}
		r[i] = unicode.ToTitle(r[i])
		i = j
	}
	return string(r)
}

// Buchstaben, die Unicode nicht zerlegt, die Bibliothek „Diacritics“ aber ersetzt.
var undecomposed = strings.NewReplacer("Ø", "O", "ø", "o", "Đ", "D", "đ", "d", "Ł", "L", "ł", "l", "Ħ", "H", "ħ", "h", "ı", "i",
	"Æ", "AE", "æ", "ae", "Œ", "OE", "œ", "oe", "ß", "ss", "\ufffd", "")

func removeDiacritics(s string) string {
	s = undecomposed.Replace(s)
	d := norm.NFD.String(s)
	d = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, d)
	return norm.NFC.String(d)
}

func distinct(in []string, key func(string) string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if k := strings.ToUpper(key(s)); !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}

func distinctFold(in []string) []string {
	return distinct(in, func(s string) string { return s })
}

// splitTrim entspricht Split mit RemoveEmptyEntries und TrimEntries.
func splitTrim(s, delimiters string) []string {
	out := []string{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(delimiters, r) }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func leftPart(s string, sep byte) string {
	if i := strings.IndexByte(s, sep); i >= 0 {
		return s[:i]
	}
	return s
}

// roundEven entspricht Convert.ToInt32(double); außerhalb von 32 Bit nil.
func roundEven(f float64) *int {
	f = math.RoundToEven(f)
	if math.IsNaN(f) || f > math.MaxInt32 || f < math.MinInt32 {
		return nil
	}
	return dto.P(int(f))
}
