package subtitle

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	ttmlNamespace = "http://www.w3.org/ns/ttml"
	maxXMLDepth   = 64
	maxXMLNodes   = 1_000_000
)

// node ist ein Knoten des Dokuments; Text hat keinen Namen. Namensräume spielen beim Lesen keine Rolle, damit auch
// die älteren TTML-Entwürfe verstanden werden.
type node struct {
	name, text string
	attrs      []xml.Attr
	children   []*node
	parent     *node
}

func (n *node) attr(name string) string {
	for _, a := range n.attrs {
		if a.Name.Local == name && a.Name.Space != "xmlns" {
			return a.Value
		}
	}
	return ""
}

// inherited sucht das Attribut auch bei den Eltern.
func (n *node) inherited(name string) string {
	for ; n != nil; n = n.parent {
		if v := n.attr(name); v != "" {
			return v
		}
	}
	return ""
}

func (n *node) find(name string) []*node {
	var out []*node
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
		}
		out = append(out, c.find(name)...)
	}
	return out
}

func parseXML(s string) (*node, error) {
	d := xml.NewDecoder(strings.NewReader(s))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // ist schon UTF-8
	d.Entity = xml.HTMLEntity
	root := &node{}
	cur, depth := root, 0
	for count := 0; ; count++ {
		if count > maxXMLNodes {
			return nil, ErrSize
		}
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if depth++; depth > maxXMLDepth {
				return nil, errors.New("XML ist zu tief verschachtelt")
			}
			n := &node{name: t.Name.Local, attrs: slices.Clone(t.Attr), parent: cur}
			cur.children = append(cur.children, n)
			cur = n
		case xml.EndElement:
			cur, depth = cur.parent, depth-1
		case xml.CharData:
			cur.children = append(cur.children, &node{text: string(t), parent: cur})
		}
	}
	for _, c := range root.children {
		if c.name != "" {
			c.parent = nil
			return c, nil
		}
	}
	return nil, errors.New("XML ohne Wurzelelement")
}

func removeControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

var bareAmpersand = regexp.MustCompile(`&(amp;)?`)

func parseTTML(g *guard, lines []string) (*Subtitle, error) {
	text := strings.TrimSpace(removeControl(strings.Join(lines, "\n")))
	doc, err := parseXML(text)
	if err != nil {
		fixed := bareAmpersand.ReplaceAllString(text[max(0, strings.IndexByte(text, '<')):], "&amp;")
		if doc, err = parseXML(fixed); err != nil {
			return nil, fmt.Errorf("TTML ist kein gültiges XML: %w", err)
		}
		text = fixed
	}
	if doc.name != "tt" {
		return nil, fmt.Errorf("%w: kein TTML-Dokument", ErrFormat)
	}
	out := &Subtitle{Header: text}
	rate := ttmlFrameRate(doc)
	styles := map[string]*node{}
	for _, s := range doc.find("style") {
		if id := s.attr("id"); id != "" {
			styles[id] = s
		}
	}
	top := topRegions(doc)
	var lastEnd time.Duration
	size := 0
	for _, p := range doc.find("p") {
		if g.stop(size) {
			return nil, g.err
		}
		start, end, ok := ttmlTimes(p, lastEnd, rate)
		if !ok {
			continue
		}
		var b strings.Builder
		readTTML(&b, p, styles)
		c := Cue{Start: start, End: end, Style: p.inherited("style"), Region: p.inherited("region")}
		c.Text = clip(b.String(), maxText)
		size += len(c.Text)
		if c.Region != "" {
			if i := slices.Index(ttmlRegions, c.Region); i >= 0 {
				if i != 1 {
					c.Text = fmt.Sprintf(`{\an%d}`, i+1) + c.Text
				}
			} else if top[c.Region] {
				c.Text = `{\an8}` + c.Text
			}
		}
		c.Text = collapseBreaks(strings.TrimSpace(c.Text))
		lastEnd = end
		out.Cues = append(out.Cues, c)
	}
	out.renumber()
	return out, nil
}

// ttmlRegions sind die Regionen, die der Schreiber anlegt, in der Reihenfolge von {\an1} bis {\an9}.
var ttmlRegions = []string{
	"bottomLeft", "bottomCenter", "bottomRight", "centerLeft", "centerCenter", "centerRight", "topLeft", "topCenter", "topRight",
}

func ttmlFrameRate(doc *node) float64 {
	rate := 23.976
	fr, err := strconv.ParseFloat(doc.attr("frameRate"), 64)
	if err != nil {
		return rate
	}
	if fr > 20 && fr < 100 {
		rate = fr
	}
	if m := strings.Fields(doc.attr("frameRateMultiplier")); len(m) == 2 {
		a, ok1 := parseInt(m[0])
		b, ok2 := parseInt(m[1])
		if ok1 && ok2 && b > 0 {
			if a == 999 && b == 1000 {
				a, b = 1000, 1001
			}
			if v := fr * float64(a) / float64(b); v > 20 && v < 100 {
				rate = v
			}
		}
	}
	return rate
}

func ttmlTimes(p *node, last time.Duration, rate float64) (start, end time.Duration, ok bool) {
	ok = true
	if v := p.attr("begin"); v != "" {
		if start, ok = ttmlTime(v, rate); !ok {
			return
		}
	} else {
		start = last
	}
	end = start + 3*time.Second
	if v := p.attr("end"); v != "" {
		end, ok = ttmlTime(v, rate)
	} else if v := p.attr("dur"); v != "" {
		end, ok = ttmlTime(v, rate)
		end += start
	}
	return
}

// ttmlTime liest 12.5s, 1250ms, 125000t, 300f, hh:mm:ss, hh:mm:ss.fff und hh:mm:ss:ff.
func ttmlTime(s string, rate float64) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	for _, u := range []struct {
		suffix string
		ms     float64
	}{{"ms", 1}, {"s", 1000}, {"t", 0.0001}, {"f", 1000 / exactRate(rate)}} {
		v, ok := strings.CutSuffix(s, u.suffix)
		if !ok || strings.Contains(v, ":") {
			continue
		}
		f, err := strconv.ParseFloat(strings.ReplaceAll(v, ",", "."), 64)
		return milliseconds(f * u.ms), err == nil && !math.IsNaN(f)
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(":.,;", r) })
	if len(parts) < 3 {
		return 0, false
	}
	var v [4]int
	for i := range min(4, len(parts)) {
		var ok bool
		if v[i], ok = parseInt(parts[i]); !ok {
			return 0, false
		}
	}
	if len(parts) == 3 {
		return timeCode(v[0], v[1], v[2], 0), true
	}
	fraction := parts[3]
	switch sep := s[len(s)-len(fraction)-1]; {
	case len(fraction) >= 3: // Millisekunden
	case len(s) == 11 && sep == '.':
		v[3] *= 10
	default:
		v[3] = framesToMilliseconds(float64(v[3]), rate)
	}
	return timeCode(v[0], v[1], v[2], min(v[3], 999)), true
}

// readTTML schreibt den Inhalt eines <p> mit <i>, <b>, <u> und <font>.
func readTTML(b *strings.Builder, n *node, styles map[string]*node) {
	for _, c := range n.children {
		if b.Len() > maxText {
			return
		}
		switch c.name {
		case "":
			b.WriteString(c.text)
		case "br":
			b.WriteByte('\n')
		case "span":
			style := styles[c.attr("style")]
			get := func(name string) string {
				v := c.attr(name)
				if v == "" && style != nil {
					v = style.attr(name)
				}
				return clip(v, maxName)
			}
			var open, end string
			add := func(o, e string) { open, end = open+o, e+end }
			if get("fontStyle") == "italic" {
				add("<i>", "</i>")
			}
			if get("fontWeight") == "bold" {
				add("<b>", "</b>")
			}
			if get("textDecoration") == "underline" {
				add("<u>", "</u>")
			}
			font := ""
			if v := strings.ReplaceAll(get("fontFamily"), `"`, ""); v != "" {
				font += ` face="` + v + `"`
			}
			if v := strings.ReplaceAll(get("color"), `"`, ""); v != "" {
				font += ` color="` + v + `"`
			}
			if font != "" {
				add("<font"+font+">", "</font>")
			}
			b.WriteString(open)
			readTTML(b, c, styles)
			b.WriteString(end)
		}
	}
}

// topRegions sind die Regionen am oberen Bildrand.
func topRegions(doc *node) map[string]bool {
	out := map[string]bool{}
	for _, r := range doc.find("region") {
		id := r.attr("id")
		if id == "" {
			continue
		}
		if slices.ContainsFunc(append(r.find("style"), r), isTop) {
			out[id] = true
		}
	}
	return out
}

func isTop(n *node) bool {
	align := n.attr("displayAlign")
	percent := func(name string) (float64, bool) {
		f := strings.Fields(n.attr(name))
		if len(f) != 2 || !strings.HasSuffix(f[0], "%") || !strings.HasSuffix(f[1], "%") {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(f[1], "%"), 64)
		return v, err == nil
	}
	y, ok1 := percent("origin")
	h, ok2 := percent("extent")
	if ok1 && ok2 && align != "" {
		return y <= 15 && h < 40 || y <= 25 && align == "before"
	}
	return align == "before"
}

// ttmlStyles liest die Stile aus dem Kopf eines TTML-Dokuments.
func ttmlStyles(header string) []scriptStyle {
	doc, err := parseXML(header)
	if err != nil {
		return nil
	}
	var out []scriptStyle
	for _, n := range doc.find("style") {
		id := n.attr("id")
		if id == "" || len(id) > maxName || strings.ContainsAny(id, ",\n") {
			continue
		}
		if len(out) >= maxStyles {
			break
		}
		s := scriptStyle{
			name: id, font: "Arial", size: 20, scaleX: 100, scaleY: 100, outlineWidth: 2, shadow: 2, primary: white,
			secondary: rgba{255, 255, 0, 252}, outline: rgba{a: 255}, back: rgba{a: 253}, alignment: "2", border: "1",
			marginL: 10, marginR: 10, marginV: 10, bold: n.attr("fontWeight") == "bold", italic: n.attr("fontStyle") == "italic",
		}
		if v, _, _ := strings.Cut(n.attr("fontFamily"), ","); v != "" {
			s.font = strings.ReplaceAll(v, "\n", " ")
		}
		if v := n.attr("color"); v != "" {
			s.primary = parseColor(v)
		}
		if f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSuffix(n.attr("fontSize"), "px"), "em"), 64); err == nil && f > 0 && f < 1000 {
			s.size = f
		}
		out = append(out, s)
	}
	return out
}

func escapeXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return strings.NewReplacer("&#xA;", "\n", "&#34;", "&quot;", "&#39;", "'").Replace(b.String())
}

func writeTTML(g *guard, s *Subtitle) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttp="http://www.w3.org/ns/ttml#parameter" ttp:timeBase="media" xmlns:tts="http://www.w3.org/ns/ttml#styling" xml:lang="en" xmlns:ttm="http://www.w3.org/ns/ttml#metadata">
  <head>
    <metadata>
      <ttm:title></ttm:title>
    </metadata>
    <styling>
`)
	var names styleNames
	body := "<body>"
	if strings.Contains(s.Header, assStyles) || strings.Contains(s.Header, ssaStyles) {
		for _, st := range scriptStyles(s.Header) {
			weight, slant := "normal", "normal"
			if st.bold {
				weight = "bold"
			}
			if st.italic {
				slant = "italic"
			}
			fmt.Fprintf(&b, "      <style xml:id=\"%s\" tts:fontFamily=\"%s\" tts:fontWeight=\"%s\" tts:fontStyle=\"%s\" tts:color=\"%s\" tts:fontSize=\"%s\" />\n",
				escapeXML(st.name), escapeXML(st.font), weight, slant, st.primary.hex(), number(st.size))
			names.add(st.name)
		}
	} else {
		body = `<body style="s0">`
		b.WriteString("      <style xml:id=\"s0\" tts:backgroundColor=\"black\" tts:fontStyle=\"normal\" tts:fontSize=\"16px\" tts:fontFamily=\"sansSerif\" tts:color=\"white\" />\n")
	}
	b.WriteString("    </styling>\n    <layout>\n")
	for column, h := range []string{"Left", "Center", "Right"} {
		for _, v := range []struct{ name, origin, align string }{{"top", "10%", "before"}, {"center", "30%", "center"}, {"bottom", "50%", "after"}} {
			fmt.Fprintf(&b, "      <region tts:extent=\"80%% 40%%\" tts:origin=\"10%% %s\" tts:displayAlign=\"%s\" tts:textAlign=\"%s\" xml:id=\"%s%s\" />\n",
				v.origin, v.align, []string{"start", "center", "end"}[column], v.name, h)
		}
	}
	b.WriteString("    </layout>\n  </head>\n  " + body + "\n    <div>\n")
	for i, c := range s.Cues {
		if g.stop(b.Len()) {
			break
		}
		text := removeControl(c.Text)
		region := ""
		if len(text) > 5 && strings.HasPrefix(text, `{\an`) && text[5] == '}' && text[4] >= '1' && text[4] <= '9' {
			region = fmt.Sprintf(` region="%s"`, ttmlRegions[text[4]-'1'])
		}
		style := ""
		if names.known[c.Extra] {
			style = ` style="` + escapeXML(c.Extra) + `"`
		}
		fmt.Fprintf(&b, "      <p begin=\"%s\" xml:id=\"p%d\" end=\"%s\"%s%s>%s</p>\n", ttmlStamp(c.Start), i, ttmlStamp(c.End), region, style, markupToTTML(removeOverrides(text)))
	}
	b.WriteString("    </div>\n  </body>\n</tt>")
	return b.String()
}

func ttmlStamp(d time.Duration) string {
	s := strconv.FormatFloat(math.Round(d.Seconds()*1000)/1000, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s + "s"
}

var htmlTag = regexp.MustCompile(`<(/?)([A-Za-z][\w.-]*)([^<>]*?)(/?)>`)

// markupToTTML übersetzt <i>, <b>, <u> und <font>; andere Auszeichnungen fallen weg, bei kaputten bleibt der blanke Text.
func markupToTTML(s string) string {
	var b strings.Builder
	var stack []string
	last := 0
	plain := func(t string) {
		b.WriteString(strings.ReplaceAll(escapeXML(strings.ReplaceAll(t, "&amp;", "&")), "\n", "<br />"))
	}
	unbalanced := func() string {
		b.Reset()
		plain(htmlTag.ReplaceAllString(s, ""))
		return b.String()
	}
	known := func(tag string) bool { return tag == "i" || tag == "b" || tag == "u" || tag == "font" }
	for _, m := range htmlTag.FindAllStringSubmatchIndex(s, -1) {
		plain(s[last:m[0]])
		last = m[1]
		tag, attrs := s[m[4]:m[5]], s[m[6]:m[7]]
		switch {
		case m[2] != m[3]: // schließt
			if len(stack) == 0 || stack[len(stack)-1] != tag {
				return unbalanced()
			}
			stack = stack[:len(stack)-1]
			if known(tag) {
				b.WriteString("</span>")
			}
		case m[8] != m[9]:
			if tag == "br" {
				b.WriteString("<br />")
			}
		default:
			stack = append(stack, tag)
			switch tag {
			case "i":
				b.WriteString(`<span tts:fontStyle="italic">`)
			case "b":
				b.WriteString(`<span tts:fontWeight="bold">`)
			case "u":
				b.WriteString(`<span tts:textDecoration="underline">`)
			case "font":
				b.WriteString("<span")
				for _, a := range fontAttr.FindAllStringSubmatch(attrs, -1) {
					name := map[string]string{"face": "fontFamily", "color": "color"}[a[1]]
					if name != "" {
						b.WriteString(` tts:` + name + `="` + escapeXML(a[2]+a[3]+a[4]) + `"`)
					}
				}
				b.WriteString(">")
			}
		}
	}
	if len(stack) > 0 {
		return unbalanced()
	}
	plain(s[last:])
	return b.String()
}
