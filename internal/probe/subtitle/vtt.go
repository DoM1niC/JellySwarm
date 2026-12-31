package subtitle

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	vttTimes       = regexp.MustCompile(`^-?\d+:-?\d+:-?\d+\.-?\d+\s*-->\s*-?\d+:-?\d+:-?\d+\.-?\d+`)
	vttTimesMiddle = regexp.MustCompile(`^-?\d+:-?\d+\.-?\d+\s*-->\s*-?\d+:-?\d+:-?\d+\.-?\d+`)
	vttTimesShort  = regexp.MustCompile(`^-?\d+:-?\d+\.-?\d+\s*-->\s*-?\d+:-?\d+\.-?\d+`)
	vttNumber      = regexp.MustCompile(`^(\d+|\d+x\d+)$`)
)

func isVttTime(s string) bool {
	return strings.Contains(s, "-->") && (vttTimes.MatchString(s) || vttTimesMiddle.MatchString(s) || vttTimesShort.MatchString(s))
}

func parseVTT(g *guard, lines []string) *Subtitle {
	out := &Subtitle{}
	var cur *Cue
	var header, text strings.Builder
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "WEBVTT") {
		header.WriteString("WEBVTT\n\n")
	}
	var position string
	var offset time.Duration
	var hadEmpty bool
	numbers := 0
	block := "" // offener NOTE-, STYLE- oder REGION-Block

	finish := func() {
		if cur != nil {
			cur.Text = trimEnd(text.String())
			out.Cues = append(out.Cues, *cur)
		}
		text.Reset()
	}
	starts := func(line, word string) bool { return line == word || strings.HasPrefix(line, word+" ") }

	for i, line := range lines {
		if g.stop(0) {
			return out
		}
		next := ""
		if i+1 < len(lines) {
			next = lines[i+1]
		}
		if i == 0 && strings.HasPrefix(line, "WEBVTT") {
			header.WriteString(line + "\n\n")
			continue
		}
		switch {
		case i > 0 && lines[i-1] == "" && starts(line, "NOTE"):
			block = "NOTE"
		case len(out.Cues) == 0 && starts(line, "STYLE"):
			block = "STYLE"
		case len(out.Cues) == 0 && starts(line, "REGION"):
			block = "REGION"
		}
		if block != "" && line != "" {
			if len(out.Cues) == 0 || block != "NOTE" {
				if starts(line, block) {
					header.WriteString("\n\n")
				}
				header.WriteString(line + "\n")
			}
			continue
		}
		if i >= 1 && hasPrefixFold(line, "X-TIMESTAMP-MAP=") && strings.Contains(strings.ToUpper(line), "MPEGTS:") {
			offset = timestampOffset(line)
			continue
		}
		if i > 1 && line == "WEBVTT" {
			continue
		}
		block = ""

		s, isTime := line, strings.Contains(line, "-->")
		if isTime && vttTimesMiddle.MatchString(s) {
			s = "00:" + s
		}
		if isTime && vttTimesShort.MatchString(s) {
			s = "00:" + strings.Replace(s, "--> ", "--> 00:", 1)
		}
		switch {
		case strings.Contains(next, "-->") && vttNumber.MatchString(strings.Trim(s, "$£¥%*")) && text.Len() > 0:
			numbers++
		case isTime && vttTimes.MatchString(strings.TrimLeft(s, " \t")):
			finish()
			cur = nil
			from, to, _ := strings.Cut(strings.TrimLeft(s, " \t"), "-->")
			start, ok1 := vttTime(from)
			end, ok2 := vttTime(to)
			if ok1 && ok2 {
				cur = &Cue{Start: start + offset, End: end + offset, Style: cueSettings(s), Region: cueSetting(s, "region:")}
				position = cuePosition(s)
			}
			hadEmpty = false
		case cur != nil && hadEmpty && isVttTime(next):
			numbers++ // Nummer oder Kennung des nächsten Eintrags
		case cur != nil:
			t := position + strings.TrimSpace(line)
			if t == "" {
				hadEmpty = true
			}
			if left := maxText - text.Len(); left > 0 {
				text.WriteString(clip(t, left) + "\n")
			}
			position = ""
		}
	}
	finish()

	for i := range out.Cues {
		if g.stop(0) {
			return out
		}
		c := &out.Cues[i]
		c.Text = strings.NewReplacer("&gt;", ">", "&lt;", "<").Replace(c.Text)
		c.Text = repeatedHeader(tidySpaces(strings.ReplaceAll(c.Text, "&amp;", "&")))
	}
	out.renumber()
	out.Header = strings.TrimSpace(strings.ReplaceAll(header.String(), "\n\n", "\n"))
	return out
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func vttTime(s string) (time.Duration, bool) {
	parts := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool { return r == ':' || r == '.' || r == ' ' || r == '\t' })
	if len(parts) < 4 {
		return 0, false
	}
	var v [4]int
	for i := range v {
		var ok bool
		if v[i], ok = parseInt(parts[i]); !ok {
			return 0, false
		}
	}
	return timeCode(v[0], v[1], v[2], v[3]), true
}

// timestampOffset rechnet X-TIMESTAMP-MAP=MPEGTS:…,LOCAL:… in den Versatz der folgenden Zeiten um.
func timestampOffset(line string) time.Duration {
	s := strings.ToUpper(strings.ReplaceAll(line, " ", ""))
	value := func(key, allowed string) string {
		_, rest, _ := strings.Cut(s, key)
		return rest[:len(rest)-len(strings.TrimLeft(rest, allowed))]
	}
	local := value("LOCAL:", "0123456789:.")
	if strings.Count(local, ":") == 1 {
		local = "00:" + local
	}
	sub, _ := vttTime(local)
	n, err := strconv.ParseInt(value("MPEGTS:", "0123456789"), 10, 64)
	if err != nil {
		return 0
	}
	if sec := float64(n)/90000 - sub.Seconds(); sec > 0 && sec < 90000 {
		return milliseconds(sec * 1000)
	}
	return 0
}

func cueSetting(s, tag string) string {
	_, v, ok := strings.Cut(s, tag)
	if !ok {
		return ""
	}
	v = strings.TrimSpace(v)
	if i := strings.Index(v, "%,"); i >= 0 {
		v = v[:i+1]
	}
	v, _, _ = strings.Cut(v, " ")
	return v
}

// cueSettings gibt den Teil der Zeile ab der ersten Positionsangabe zurück.
func cueSettings(s string) string {
	first := len(s)
	for _, tag := range []string{"line:", "align:", "position:", "size:"} {
		if i := strings.Index(s, tag); i >= 0 {
			first = min(first, i)
		}
	}
	return s[first:]
}

// cuePosition bildet position und line auf die Ausrichtung {\anN} von ass ab.
func cuePosition(s string) string {
	column, row := 1, 0 // 0 links/unten, 1 Mitte, 2 rechts/oben
	if v, ok := strings.CutSuffix(cueSetting(s, "position:"), "%"); ok {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			switch {
			case n < 25:
				column = 0
			case n > 75:
				column = 2
			}
		}
	}
	line := cueSetting(s, "line:")
	v, percent := strings.CutSuffix(line, "%")
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		switch {
		case percent && n < 25, !percent && n >= 0 && n <= 7:
			row = 2
		case percent && n < 75, !percent && n > 7 && n < 11:
			row = 1
		}
	}
	if column == 1 && row == 0 {
		return ""
	}
	return fmt.Sprintf(`{\an%d}`, row*3+column+1)
}

// tidySpaces fasst mehrfache Leerzeichen zusammen und entfernt sie neben Umbrüchen.
func tidySpaces(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != ' ' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] == ' ' {
			j++
		}
		if i == 0 {
			b.WriteString(s[:j])
		} else if s[i-1] != '\n' && (j == len(s) || s[j] != '\n') {
			b.WriteByte(' ')
		}
		i = j
	}
	return b.String()
}

// repeatedHeader entfernt Kopfzeilen, die beim Zusammenkleben von HLS-Segmenten im Text gelandet sind.
func repeatedHeader(s string) string {
	style := strings.HasSuffix(s, "}")
	switch i, j := strings.Index(s, "\nWEBVTT"), strings.Index(s, "\nSTYLE\n"); {
	case i >= 0 && style && strings.Contains(s, "STYLE"):
		return strings.TrimSpace(s[:i])
	case i >= 0 && i == strings.LastIndex(s, "\nWEBVTT") && strings.HasSuffix(s, "\nWEBVTT"):
		return strings.TrimSpace(s[:i])
	case i < 0 && j >= 0 && style:
		return strings.TrimSpace(s[:j])
	}
	return s
}

var vttPositions = map[byte]string{
	'1': " position:20%", '3': " position:80%", '4': " position:20% line:50%", '5': " line:50%", '6': " position:80% line:50%",
	'7': " position:20% line:20%", '8': " line:20%", '9': " position:80% line:20%",
}

func writeVTT(g *guard, s *Subtitle) string {
	native := strings.HasPrefix(s.Header, "WEBVTT")
	var b strings.Builder
	if native {
		b.WriteString(strings.TrimSpace(s.Header))
	} else {
		b.WriteString("WEBVTT")
	}
	b.WriteString("\n\n")
	stamp := func(d time.Duration) string {
		h, m, sec, ms := clock(d)
		return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, sec, ms)
	}
	for _, c := range s.Cues {
		if g.stop(b.Len()) {
			break
		}
		position := ""
		if an, ok := strings.CutPrefix(c.Text, `{\an`); ok && an != "" {
			position = vttPositions[an[0]]
		}
		if native && c.Region != "" {
			position = " region:" + c.Region + position
		}
		text := escapeVTT(fontToClass(collapseBreaks(removeOverrides(c.Text))))
		fmt.Fprintf(&b, "%s --> %s%s\n%s\n\n", stamp(c.Start), stamp(c.End), position, text)
	}
	return strings.TrimSpace(b.String())
}

var (
	fontColor = regexp.MustCompile(`<font color=(?:"(#[A-Fa-f\d]*|[A-Za-z]*)"|([a-z]*))>`)
	entity    = regexp.MustCompile(`^&(?i:lrm;|amp;|lt;|gt;|[a-z]{2,3};)`)
)

// fontToClass macht aus <font color="…"> die Farbklassen von WebVTT.
func fontToClass(s string) string {
	s = strings.ReplaceAll(s, "</font>", "</c>")
	return fontColor.ReplaceAllStringFunc(s, func(tag string) string {
		m := fontColor.FindStringSubmatch(tag)
		v := m[1] + m[2]
		if hex, ok := strings.CutPrefix(v, "#"); ok {
			if c, ok := hexColor(hex); ok {
				if name := closeColor(c); name != "" {
					return "<c." + name + ">"
				}
			}
			return "<c.color" + hex + ">"
		}
		if low := strings.ToLower(v); low != v {
			c, ok := htmlColors[low]
			if !ok {
				return tag
			}
			if name := closeColor(c); name != "" {
				return "<c." + name + ">"
			}
			return "<c.color" + c.hex()[1:] + ">"
		}
		return "<c." + v + ">"
	})
}

// escapeVTT maskiert <, > und &, soweit sie nicht zu einer erlaubten Auszeichnung gehören.
func escapeVTT(s string) string {
	if !strings.ContainsAny(s, "<>&") {
		return s
	}
	var b strings.Builder
	tag := false
	for i := 0; i < len(s); i++ {
		rest := s[i:]
		switch s[i] {
		case '<':
			switch {
			case len(rest) >= 3 && rest[2] == '>' && strings.IndexByte("ibucvIBUCV", rest[1]) >= 0:
				b.WriteString(rest[:3])
				i += 2
			case strings.HasPrefix(rest, "</"):
				b.WriteString("</")
				i++
				tag = true
			case startsAny(rest, "<ruby", "<font", "<v.", "<v ", "<c.", "<c ", "<lang.", "<lang "):
				b.WriteByte('<')
				tag = true
			default:
				b.WriteString("&lt;")
			}
		case '>':
			if tag {
				b.WriteByte('>')
			} else {
				b.WriteString("&gt;")
			}
			tag = false
		case '&':
			if entity.MatchString(rest[:min(len(rest), 6)]) {
				b.WriteByte('&')
			} else {
				b.WriteString("&amp;")
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func startsAny(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if hasPrefixFold(s, p) {
			return true
		}
	}
	return false
}
