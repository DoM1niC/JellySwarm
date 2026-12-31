package subtitle

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	assStyles = "[V4+ Styles]"
	ssaStyles = "[V4 Styles]"

	assEventFormat = "Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text"
	ssaEventFormat = "Format: Marked, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text"

	assDefaultStyle = "Style: Default,Arial,20,&H00FFFFFF,&H0000FFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,1,1,2,10,10,10,1"
	ssaDefaultStyle = "Style: Default,Arial,20,16777215,65535,0,0,0,0,1,1,1,2,10,10,10,0,1"
)

func assHeader(title, styles string) string {
	return "[Script Info]\n; This is an Advanced Sub Station Alpha v4+ script.\nTitle: " + title +
		"\nScriptType: v4.00+\nPlayDepth: 0\nScaledBorderAndShadow: Yes\n\n" + assStyles +
		"\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n" +
		strings.TrimSpace(styles) + "\n\n[Events]\n" + assEventFormat + "\n"
}

func ssaHeader(title, styles string) string {
	return "[Script Info]\n; This is a Sub Station Alpha v4 script.\nTitle: " + title +
		"\nScriptType: v4.00\nCollisions: Normal\nPlayDepth: 0\n\n" + ssaStyles +
		"\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, TertiaryColour, BackColour, Bold, Italic, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, AlphaLevel, Encoding\n" +
		strings.TrimSpace(styles) + "\n\n[Events]\n" + ssaEventFormat + "\n"
}

// eventColumns merkt sich die Spalten der Format-Zeile; -1 = nicht vorhanden.
type eventColumns struct{ layer, start, end, style, name, marginL, marginR, marginV, effect, text int }

var defaultColumns = eventColumns{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}

func (c eventColumns) read(format string, reset bool) eventColumns {
	if reset {
		c = eventColumns{-1, -1, -1, -1, -1, -1, -1, -1, -1, -1}
	}
	columns := map[string]*int{
		"layer": &c.layer, "start": &c.start, "end": &c.end, "style": &c.style, "marginl": &c.marginL, "marginr": &c.marginR,
		"marginv": &c.marginV, "effect": &c.effect, "text": &c.text,
	}
	if reset { // ssa hat die Spalte „Name“ immer an derselben Stelle
		columns["name"] = &c.name
	}
	actor := -1
	for i, f := range strings.Split(format, ",") {
		f = strings.TrimSpace(f)
		if p := columns[f]; p != nil {
			*p = i
		} else if f == "actor" {
			actor = i
		}
	}
	if c.name == -1 {
		c.name = actor
	}
	return c
}

func parseASS(g *guard, lines []string) *Subtitle { return parseScript(g, lines, true) }

func parseSSA(g *guard, lines []string) *Subtitle { return parseScript(g, lines, false) }

// parseScript liest beide Fassungen. ass behält die Anweisungen im Text, bei ssa werden einfache zu HTML-Auszeichnungen.
func parseScript(g *guard, lines []string, plus bool) *Subtitle {
	out := &Subtitle{}
	var header, footer strings.Builder
	columns := defaultColumns
	const (
		head = iota
		events
		extra
	)
	section := head
	for _, line := range lines {
		if g.stop(0) {
			return out
		}
		trimmed := strings.TrimSpace(line)
		low := strings.ToLower(trimmed)
		if plus && section == head && startsAny(trimmed, "dialog:", "dialogue:") {
			section = events // [Events] fehlt
		}
		switch low {
		case "[events]":
			if section == head {
				header.WriteString(line + "\n")
			}
			section = events
			continue
		case "[fonts]", "[graphics]", "[aegisub extradata]":
			if plus || low != "[aegisub extradata]" {
				section = extra
				footer.WriteString("\n" + map[string]string{
					"[fonts]": "[Fonts]", "[graphics]": "[Graphics]", "[aegisub extradata]": "[Aegisub Extradata]",
				}[low] + "\n")
				continue
			}
		}
		switch section {
		case head:
			header.WriteString(line + "\n")
		case extra:
			footer.WriteString(line + "\n")
		case events:
			if trimmed == "" || trimmed[0] == ';' {
				continue
			}
			line, low = clip(line, maxText), clip(low, maxText)
			if format, ok := strings.CutPrefix(low, "format:"); ok && len(line) > 10 {
				columns = columns.read(format, plus)
				continue
			}
			if c, ok := parseEvent(line, columns, plus); ok {
				out.Cues = append(out.Cues, c)
			}
		}
	}
	out.Header = header.String()
	out.Footer = strings.TrimSpace(footer.String())
	out.renumber()
	return out
}

func parseEvent(line string, col eventColumns, plus bool) (Cue, bool) {
	line = strings.TrimLeft(line, " \t")
	comment := hasPrefixFold(line, "comment:")
	for _, p := range []string{"dialogue:", "dialog:", "comment:"} {
		if hasPrefixFold(line, p) {
			line = line[len(p):]
			if !plus {
				line = strings.TrimPrefix(line, " ")
			}
			break
		}
	}
	// die Textspalte ist die letzte und darf Kommas enthalten
	fields := strings.Split(line, ",")
	if col.text >= 0 && col.text < len(fields) {
		fields = strings.SplitN(line, ",", col.text+1)
	}
	field := func(i int) string {
		if i < 0 || i >= len(fields) {
			return ""
		}
		return fields[i]
	}
	trim := func(i int) string { return strings.TrimSpace(field(i)) }

	c := Cue{Comment: comment, MarginL: trim(col.marginL), MarginR: trim(col.marginR), MarginV: trim(col.marginV)}
	var ok bool
	if c.Start, ok = assTime(trim(col.start)); !ok {
		return c, false
	}
	if c.End, ok = assTime(trim(col.end)); !ok {
		return c, false
	}
	c.Layer, _ = parseInt(field(col.layer))
	text := strings.NewReplacer("\\N", "\n", "\\n", "\n").Replace(field(col.text))
	if plus {
		c.Extra, c.Actor, c.Effect, c.Text = trim(col.style), trim(col.name), trim(col.effect), text
	} else {
		c.Extra, c.Actor, c.Effect, c.Text = field(col.style), field(col.name), field(col.effect), overridesToHTML(text)
	}
	return c, true
}

// assTime liest h:mm:ss.cc. Der letzte Teil wird wie in der Vorlage mit 10 malgenommen.
func assTime(s string) (time.Duration, bool) {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ':' || r == '.' })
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
	return timeCode(v[0], v[1], v[2], v[3]*10), true
}

// complexTags lassen sich nicht in HTML ausdrücken; solche Zeilen bleiben, wie sie sind.
var complexTags = []string{
	`\alpha`, `\be0`, `\be1`, `\bord`, `\blur`, `\clip`, `\fa`, `\fscx`, `\fscy`, `\fr`, `\iclip`, `\k`, `\K`, `\move`, `\org`,
	`\p`, `\s0`, `\s1`, `\t(`, `\xbord`, `\ybord`, `\xshad`, `\yshad`,
}

var overrideBlock = regexp.MustCompile(`\{\\[^{}]*\}`)

// overridesToHTML wandelt Schrift-, Größen-, Farb- und Stilanweisungen in <font>, <i>, <b>, <u> um.
func overridesToHTML(s string) string {
	if !strings.Contains(s, `{\`) {
		return s
	}
	simple := !slices.ContainsFunc(complexTags, func(t string) bool { return strings.Contains(s, t) })
	var b strings.Builder
	open := map[string]int{}
	fonts := 0
	last := 0
	for _, m := range overrideBlock.FindAllStringIndex(s, -1) {
		b.WriteString(s[last:m[0]])
		last = m[1]
		block := s[m[0]:m[1]]
		if !simple && strings.Count(block, `\`) > 1 {
			b.WriteString(block)
			continue
		}
		var unknown, font, styles strings.Builder
		closed := 0
		for _, tag := range strings.Split(block[2:len(block)-1], `\`) {
			switch {
			case tag == "i1" || tag == "u1" || tag == "b1":
				styles.WriteString("<" + tag[:1] + ">")
				open[tag[:1]]++
			case tag == "i0" || tag == "u0" || tag == "b0" || tag == "i" || tag == "u" || tag == "b":
				styles.WriteString("</" + tag[:1] + ">")
				open[tag[:1]]--
			case !simple:
				unknown.WriteString(`\` + tag)
			case tag == "fn" || tag == "fs" || tag == "c" || tag == "1c":
				if fonts > 0 {
					closed++
					fonts--
				}
			case strings.HasPrefix(tag, "fn"):
				font.WriteString(` face="` + tag[2:] + `"`)
			case strings.HasPrefix(tag, "fs"):
				if _, err := strconv.ParseFloat(tag[2:], 32); err != nil {
					unknown.WriteString(`\` + tag)
					break
				}
				font.WriteString(` size="` + tag[2:] + `"`)
			case strings.HasPrefix(tag, "c&"), strings.HasPrefix(tag, "1c&"):
				font.WriteString(` color="` + parseAssColor(strings.TrimLeft(tag, "1c"), white).hex() + `"`)
			case tag != "":
				unknown.WriteString(`\` + tag)
			}
		}
		if font.Len() > 0 {
			if fonts > 0 {
				b.WriteString("</font>")
				fonts--
			}
			b.WriteString("<font" + font.String() + ">")
			fonts++
		}
		if unknown.Len() > 0 {
			b.WriteString("{" + unknown.String() + "}")
		}
		for range closed {
			b.WriteString("</font>")
		}
		b.WriteString(styles.String())
	}
	b.WriteString(s[last:])
	for range fonts {
		b.WriteString("</font>")
	}
	for _, t := range []string{"i", "u", "b"} {
		if open[t] > 0 {
			b.WriteString("</" + t + ">")
		}
	}
	return b.String()
}

// scriptStyle ist ein Stil aus dem Kopf einer ass- oder ssa-Datei.
type scriptStyle struct {
	name, font                           string
	size, scaleX, scaleY, spacing, angle float64
	outlineWidth, shadow                 float64
	primary, secondary, outline, back    rgba
	bold, italic, underline              bool
	alignment, border                    string
	marginL, marginR, marginV            int
}

func scriptStyles(header string) []scriptStyle {
	var out []scriptStyle
	format := map[string]int{}
	for line := range strings.SplitSeq(header, "\n") {
		if len(out) >= maxStyles {
			break
		}
		line = clip(line, 16*maxName)
		if rest, ok := cutPrefixFold(strings.TrimSpace(line), "format:"); ok {
			clear(format)
			for i, f := range strings.Split(strings.ToLower(rest), ",") {
				format[strings.TrimSpace(f)] = i
			}
			continue
		}
		rest, ok := cutPrefixFold(strings.TrimSpace(line), "style:")
		if !ok || !strings.Contains(rest, ",") {
			continue
		}
		values := strings.Split(rest, ",")
		get := func(key, def string) string {
			if i, ok := format[key]; ok && i < len(values) {
				if v := strings.TrimSpace(values[i]); v != "" {
					return v
				}
			}
			return def
		}
		num := func(key string, def float64) float64 {
			if f, err := strconv.ParseFloat(get(key, ""), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f
			}
			return def
		}
		on := func(key string) bool { v := get(key, "0"); return v == "-1" || v == "1" }
		st := scriptStyle{
			name: clip(strings.TrimSpace(values[0]), maxName), font: get("fontname", "Arial"), size: num("fontsize", 20),
			scaleX: num("scalex", 100), scaleY: num("scaley", 100), spacing: num("spacing", 0), angle: num("angle", 0),
			outlineWidth: num("outline", 1), shadow: num("shadow", 1),
			primary: parseAssColor(get("primarycolour", ""), white), secondary: parseAssColor(get("secondarycolour", ""), rgba{255, 255, 0, 255}),
			outline: parseAssColor(get("outlinecolour", get("tertiarycolour", "")), rgba{a: 255}), back: parseAssColor(get("backcolour", ""), rgba{a: 255}),
			bold: on("bold"), italic: on("italic"), underline: on("underline"),
			alignment: get("alignment", "2"), border: get("borderstyle", "1"),
			marginL: int(num("marginl", 10)), marginR: int(num("marginr", 10)), marginV: int(num("marginv", 10)),
		}
		out = append(out, st)
	}
	return out
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if !hasPrefixFold(s, prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// ssaAlignment übersetzt die Zehnertastatur-Ausrichtung von ass in die Zählweise von ssa.
var ssaAlignment = map[string]string{"1": "1", "3": "3", "4": "9", "5": "10", "6": "11", "7": "5", "8": "6", "9": "7"}

func flag(b bool) string {
	if b {
		return "-1"
	}
	return "0"
}

func (s scriptStyle) ssa() string {
	align, ok := ssaAlignment[s.alignment]
	if !ok {
		align = "2"
	}
	return fmt.Sprintf("Style: %s,%s,%s,%d,%d,%d,%d,%s,%s,%s,%s,%s,%s,%d,%d,%d,0,1", s.name, s.font, number(s.size),
		s.primary.ssa(), s.secondary.ssa(), s.outline.ssa(), s.back.ssa(), flag(s.bold), flag(s.italic), s.border,
		number(s.outlineWidth), number(s.shadow), align, s.marginL, s.marginR, s.marginV)
}

func (s scriptStyle) ass() string {
	return fmt.Sprintf("Style: %s,%s,%s,%s,%s,%s,%s,%s,%s,%s,0,%s,%s,%s,%s,%s,%s,%s,%s,%d,%d,%d,1", s.name, s.font, number(s.size),
		s.primary.ass(), s.secondary.ass(), s.outline.ass(), s.back.ass(), flag(s.bold), flag(s.italic), flag(s.underline),
		number(s.scaleX), number(s.scaleY), number(s.spacing), number(s.angle), s.border, number(s.outlineWidth), number(s.shadow),
		s.alignment, s.marginL, s.marginR, s.marginV)
}

func number(f float64) string { return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) }

// styleNames sind die Namen der Stile einer Datei.
type styleNames struct {
	first string
	known map[string]bool
}

func namesOf(styles []scriptStyle) (n styleNames) {
	for _, s := range styles {
		n.add(s.name)
	}
	return n
}

func (n *styleNames) add(name string) {
	if n.known == nil {
		n.first, n.known = name, map[string]bool{}
	}
	n.known[name] = true
}

func writeASS(g *guard, s *Subtitle, title string) string {
	var b strings.Builder
	var names styleNames
	cues := s.Cues
	useExtra := false
	switch {
	case strings.Contains(s.Header, assStyles):
		b.WriteString(strings.TrimSpace(s.Header) + "\n" + assEventFormat + "\n")
		names, useExtra = namesOf(scriptStyles(s.Header)), true
	case strings.Contains(s.Header, ttmlNamespace):
		styles := ttmlStyles(s.Header)
		if len(styles) == 0 {
			b.WriteString(assHeader(title, assDefaultStyle))
			names.add("Default")
			break
		}
		lines := []string{assDefaultStyle}
		names.add("Default")
		for _, st := range styles {
			lines = append(lines, st.ass())
			names.add(st.name)
		}
		b.WriteString(assHeader(title, strings.Join(lines, "\n")))
		cues = slices.Clone(cues)
		for i := range cues {
			cues[i].Extra, cues[i].Effect = cues[i].Style, ""
		}
		useExtra = true
	case strings.HasPrefix(s.Header, "WEBVTT"):
		b.WriteString(assHeader(title, assDefaultStyle))
		names.add("Default")
		cues = slices.Clone(cues)
		for i := range cues {
			cues[i].Text = classesToOverrides(cues[i].Text)
		}
	default:
		b.WriteString(assHeader(title, assDefaultStyle))
		names.add("Default")
	}

	for _, c := range cues {
		if g.stop(b.Len()) {
			break
		}
		style := "Default"
		if c.Extra != "" && names.known[c.Extra] && (useExtra || !names.known[style]) {
			style = c.Extra
		} else if c.Extra == "" && names.known != nil {
			style = names.first
		}
		kind := "Dialogue"
		if c.Comment {
			kind = "Comment"
		}
		fmt.Fprintf(&b, "%s: %d,%s,%s,%s,%s,%s,%s,%s,%s,%s\n", kind, c.Layer, assStamp(c.Start, true), assStamp(c.End, true), style,
			c.Actor, margin(c.MarginL, "0"), margin(c.MarginR, "0"), margin(c.MarginV, "0"), c.Effect, htmlToOverrides(strings.ReplaceAll(c.Text, "\n", `\N`)))
	}
	writeFooter(&b, s.Footer)
	return strings.TrimSpace(b.String()) + "\n"
}

func writeSSA(g *guard, s *Subtitle, title string) string {
	var b strings.Builder
	var names styleNames
	switch {
	case strings.Contains(s.Header, ssaStyles):
		b.WriteString(strings.TrimSpace(s.Header) + "\n")
		if !strings.Contains(s.Header, ssaEventFormat) {
			b.WriteString(ssaEventFormat + "\n")
		}
		names = namesOf(scriptStyles(s.Header))
	case strings.Contains(s.Header, assStyles), strings.Contains(s.Header, ttmlNamespace):
		styles := scriptStyles(s.Header)
		if !strings.Contains(s.Header, assStyles) {
			styles = ttmlStyles(s.Header)
		}
		lines := make([]string, 0, len(styles))
		for _, st := range styles {
			lines = append(lines, st.ssa())
		}
		names = namesOf(styles)
		if len(lines) == 0 {
			lines = []string{ssaDefaultStyle}
		}
		b.WriteString(ssaHeader(title, strings.Join(lines, "\n")))
	default:
		b.WriteString(ssaHeader(title, ssaDefaultStyle))
	}
	for _, c := range s.Cues {
		if g.stop(b.Len()) {
			break
		}
		style := "*Default"
		if c.Extra != "" && c.Extra != "Default" && names.known[c.Extra] {
			style = c.Extra
		}
		actor := c.Actor
		if actor == "" {
			actor = "NTP"
		}
		pad := func(v string) string { v = margin(v, "0000"); return strings.Repeat("0", max(0, 4-len(v))) + v }
		kind := "Dialogue"
		if c.Comment {
			kind = "Comment"
		}
		fmt.Fprintf(&b, "%s: Marked=%d,%s,%s,%s,%s,%s,%s,%s,%s,%s\n", kind, c.Layer, assStamp(c.Start, false), assStamp(c.End, false), style,
			actor, pad(c.MarginL), pad(c.MarginR), pad(c.MarginV), c.Effect, htmlToOverrides(strings.ReplaceAll(c.Text, "\n", `\N`)))
	}
	writeFooter(&b, s.Footer)
	return strings.TrimSpace(b.String()) + "\n"
}

func writeFooter(b *strings.Builder, footer string) {
	if strings.Contains(footer, "[Fonts]\n") || strings.Contains(footer, "[Graphics]\n") || strings.Contains(footer, "[Aegisub Extradata]\n") {
		b.WriteString("\n" + footer + "\n")
	}
}

func margin(v, def string) string {
	if isInteger(v) {
		return v
	}
	return def
}

// assStamp schreibt h:mm:ss.cc; ass rundet die Hundertstel, ssa schneidet ab.
func assStamp(d time.Duration, round bool) string {
	if round {
		d = d.Truncate(time.Millisecond).Round(10 * time.Millisecond)
	}
	h, m, s, ms := clock(d)
	return fmt.Sprintf("%d:%02d:%02d.%02d", h, m, s, ms/10)
}

var (
	fontTag  = regexp.MustCompile(`(?i)<font([^<>]*)>|</font>`)
	fontAttr = regexp.MustCompile(`(?i)\b(face|size|color)=(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	htmlTags = strings.NewReplacer("<i>", `{\i1}`, "</i>", `{\i0}`, "<u>", `{\u1}`, "</u>", `{\u0}`, "<b>", `{\b1}`, "</b>", `{\b0}`)
)

// htmlToOverrides macht aus HTML-Auszeichnungen die Anweisungen von ass (AdvancedSubStationAlpha.FormatText).
func htmlToOverrides(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	s = htmlTags.Replace(s)
	type font struct{ reset string }
	var stack []font
	var b strings.Builder
	last := 0
	for _, open := range fontTag.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(s[last:open[0]])
		last = open[1]
		if open[2] < 0 { // schließt
			if n := len(stack); n > 0 {
				if last < len(s) {
					b.WriteString(stack[n-1].reset)
				}
				stack = stack[:n-1]
			}
			continue
		}
		tags, f := "", font{}
		attrs := map[string]string{}
		for _, m := range fontAttr.FindAllStringSubmatch(s[open[2]:open[3]], -1) {
			attrs[strings.ToLower(m[1])] = m[2] + m[3] + m[4]
		}
		if v, ok := attrs["color"]; ok {
			c := parseColor(v)
			tags += fmt.Sprintf(`\c&H%02x%02x%02x&`, c.b, c.g, c.r)
			f.reset += `\c`
		}
		if v, ok := attrs["size"]; ok {
			tags += `\fs` + v
			f.reset += `\fs`
		}
		if v, ok := attrs["face"]; ok {
			tags += `\fn` + v
			f.reset += `\fn`
		}
		if tags != "" {
			b.WriteString("{" + tags + "}")
			f.reset = "{" + f.reset + "}"
		}
		stack = append(stack, f)
	}
	b.WriteString(s[last:])
	return b.String()
}

var classTag = regexp.MustCompile(`<c((?:\.[^<>.\s]+)*)[^<>]*>|</c[^<>]*>`)

// classesToOverrides übersetzt die Farbklassen von WebVTT; eigene CSS-Klassen fallen weg.
func classesToOverrides(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	var stack []bool
	return classTag.ReplaceAllStringFunc(s, func(tag string) string {
		if strings.HasPrefix(tag, "</") {
			n := len(stack)
			if n == 0 {
				return ""
			}
			colored := stack[n-1]
			stack = stack[:n-1]
			if colored {
				return `{\c}`
			}
			return ""
		}
		for _, class := range strings.FieldsFunc(tag, func(r rune) bool { return strings.ContainsRune("<>. ", r) }) {
			for _, k := range vttColors {
				if k.name == class {
					stack = append(stack, true)
					return fmt.Sprintf(`{\c&H%02x%02x%02x&}`, k.b, k.g, k.r)
				}
			}
		}
		stack = append(stack, false)
		return ""
	})
}
