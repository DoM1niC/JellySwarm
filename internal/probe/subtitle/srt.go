package subtitle

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// parseSRT ist absichtlich großzügig: fehlende Nummern, fehlende Leerzeilen und Leerzeilen im Text kommen oft vor.
func parseSRT(g *guard, lines []string) *Subtitle {
	const (
		number = iota
		times
		body
	)
	out := &Subtitle{}
	cur, last := &Cue{}, (*Cue)(nil)
	var text strings.Builder // Text von cur
	add := func(s string) { text.WriteString(clip(s, maxText-min(text.Len(), maxText))) }
	expect, renumber, frames := number, false, true

	read := func(line string, into *Cue) bool {
		t, ok := srtTimes(line)
		if !ok {
			return false
		}
		if frames && !t.frames {
			frames = false
		}
		if into != nil {
			into.Start, into.End = t.start, t.end
		}
		return true
	}
	isTime := func(line string) bool { return read(strings.TrimSpace(line), nil) }
	isText := func(line string) bool { return strings.TrimSpace(line) != "" && !isInteger(line) && !isTime(line) }
	flush := func() {
		cur.Text = text.String()
		out.Cues = append(out.Cues, *cur)
		last, cur = &out.Cues[len(out.Cues)-1], &Cue{}
		text.Reset()
	}
	at := func(i int) string {
		if i < len(lines) {
			return lines[i]
		}
		return ""
	}

	for i := range lines {
		if g.stop(0) {
			return out
		}
		line := strings.Trim(trimEnd(lines[i]), "\u007F")
		next, next2, next3 := at(i+1), at(i+2), at(i+3)

		if expect == number && isTime(line) {
			expect, renumber = times, true
		} else if text.Len() > 0 && expect == body && isTime(line) {
			flush()
			expect, renumber = times, true
		}

		switch expect {
		case number:
			if n, ok := parseInt(line); ok {
				cur.Number, expect = n, times
			} else if strings.TrimSpace(line) != "" && last != nil && strconv.Itoa(last.Number+1) == next2 {
				last.Text = clip(strings.TrimSpace(last.Text+"\n"+strings.TrimSpace(line)), maxText)
			}
		case times:
			if read(line, cur) {
				expect = body
				text.Reset()
			} else if strings.TrimSpace(line) != "" {
				expect = number
			}
		case body:
			switch {
			case isInteger(line) && (isTime(next) || next == "" && isTime(next2)):
				flush()
				cur.Number, _ = parseInt(line)
				expect = number
			case read(line, nil):
				if cur.End > 0 || text.Len() > 0 {
					flush()
				}
				cur = &Cue{}
				read(line, cur)
			case strings.TrimSpace(line) != "" || isText(next) || isText(next2) || next3 == strconv.Itoa(cur.Number+1):
				if text.Len() > 0 {
					add("\n")
				}
				add(trimEnd(strings.ReplaceAll(line, "\x00", " ")))
			case line == "" && text.Len() == 0:
				if next != "" && (isInteger(next) || isTime(next)) {
					flush()
					expect = number
				}
			case line == "" && next == "":
				add("\n")
			default:
				flush()
				expect = number
			}
		}
	}
	if cur.Text = text.String(); cur.Start != 0 || cur.End != 0 || cur.Text != "" || expect == body {
		out.Cues = append(out.Cues, *cur)
	}
	if renumber {
		out.renumber()
	}
	for i := range out.Cues {
		c := &out.Cues[i]
		if frames {
			c.Start, c.End = framesToTime(c.Start), framesToTime(c.End)
		}
		c.Text = trimEnd(c.Text)
	}
	return out
}

// framesToTime deutet den Millisekundenteil als Bildnummer (23,976 Bilder/s wie in der Vorlage).
func framesToTime(d time.Duration) time.Duration {
	h, m, s, ms := clock(d)
	return timeCode(h, m, s, framesToMilliseconds(float64(ms), 23.976))
}

type srtTime struct {
	start, end time.Duration
	frames     bool // beide Zeiten haben nur zwei Nachkommastellen bis 30
}

var srtFixes = strings.NewReplacer("،", ",", "\uF7C8", ",", "¡", ",", "\u200B", " ", "\uFEFF", " ")

func srtTimes(input string) (t srtTime, ok bool) {
	if s := strings.TrimLeft(input, "- "); len(s) < 10 || s[0] < '0' || s[0] > '9' || !strings.Contains(s, ">") {
		return t, false
	}
	const sep = " --> "
	line := srtFixes.Replace(input)
	for _, bad := range []string{" -> ", " —> ", " ——> ", " - > ", " ->> ", " -- > ", " - -> ", " -->> ", " ---> "} {
		line = strings.ReplaceAll(line, bad, sep)
	}
	line = strings.ReplaceAll(line, "  ", " ")
	line = strings.ReplaceAll(line, ": ", ":")
	line = strings.TrimSpace(strings.ReplaceAll(line, " :", ":"))

	// Angaben hinter den Zeiten abschneiden, z. B. „X1:100 X2:100“
	if len(line) > 30 {
		for _, n := range []int{29, 28, 27} {
			if line[n] == ' ' {
				line = line[:n]
				break
			}
		}
	}
	line = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(line, " ", ""), "-->", sep))
	line = strings.ReplaceAll(line, ".", ":")
	if len(line) >= 29 && (line[8] == ':' || line[8] == ';') {
		line = line[:8] + "," + line[9:]
	}
	if n := len(line); (n == 29 || n == 30) && (line[25] == ':' || line[25] == ';') {
		line = line[:25] + "," + line[26:]
	}
	// fehlende Stunden: 04:48,460 --> 04:52,364
	if len(line) == 23 && line[2] == ':' && line[5] == ',' && line[9] == ' ' && line[12] == '>' && line[13] == ' ' && line[16] == ':' && line[19] == ',' {
		line = "00:" + line[:14] + "00:" + line[14:]
	}
	from, to, found := strings.Cut(line, "-->")
	if !found {
		return t, false
	}
	var okStart, okEnd, f1, f2 bool
	t.start, f1, okStart = srtTimeCode(from)
	t.end, f2, okEnd = srtTimeCode(to)
	t.frames = f1 && f2
	return t, okStart && okEnd
}

func srtTimeCode(s string) (d time.Duration, frames, ok bool) {
	s = strings.TrimSpace(s)
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ':' || r == ',' })
	if len(parts) != 4 || strings.Count(s, ":")+strings.Count(s, ",") != 3 {
		return 0, false, false
	}
	var v [4]int
	for i, p := range parts {
		if v[i], ok = parseInt(p); !ok || strings.TrimSpace(p) != p {
			return 0, false, false
		}
	}
	d = timeCode(v[0], v[1], v[2], v[3])
	if strings.HasPrefix(parts[0], "-") && d > 0 {
		d = -d
	}
	return d, len(parts[3]) == 2 && v[3] <= 30, true
}

func writeSRT(g *guard, s *Subtitle) string {
	var b strings.Builder
	stamp := func(d time.Duration) string {
		h, m, sec, ms := clock(d)
		sign := ""
		if d < 0 {
			sign = "-"
		}
		return fmt.Sprintf("%s%02d:%02d:%02d,%03d", sign, h, m, sec, ms)
	}
	for _, c := range s.Cues {
		if g.stop(b.Len()) {
			break
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", c.Number, stamp(c.Start), stamp(c.End), c.Text)
	}
	return strings.TrimSpace(b.String()) + "\n\n"
}
