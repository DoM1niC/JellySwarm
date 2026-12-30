package local

import (
	"strconv"
	"strings"
)

// xmlWriter schreibt Bytes wie XmlWriter in .NET mit Indent und UTF-8: BOM, zwei Leerzeichen Einzug, leere Elemente als „<x />“,
// kein Zeilenende am Schluss. Dadurch bleiben vom Original geschriebene Dateien unverändert liegen.
type xmlWriter struct {
	b     strings.Builder
	stack []string
}

func newXMLWriter(root string) *xmlWriter {
	w := &xmlWriter{}
	w.b.WriteString("\uFEFF<?xml version=\"1.0\" encoding=\"utf-8\" standalone=\"yes\"?>")
	w.start(root)
	return w
}

func (w *xmlWriter) indent() {
	w.b.WriteByte('\n')
	for range w.stack {
		w.b.WriteString("  ")
	}
}

// start öffnet ein Element, das nur weitere Elemente enthält.
func (w *xmlWriter) start(name string) {
	w.indent()
	w.b.WriteByte('<')
	w.b.WriteString(name)
	w.b.WriteByte('>')
	w.stack = append(w.stack, name)
}

func (w *xmlWriter) end() {
	name := w.stack[len(w.stack)-1]
	w.stack = w.stack[:len(w.stack)-1]
	if s := w.b.String(); strings.HasSuffix(s, "<"+name+">") {
		w.b.Reset()
		w.b.WriteString(s[:len(s)-1])
		w.b.WriteString(" />")
		return
	}
	w.indent()
	w.b.WriteString("</" + name + ">")
}

func (w *xmlWriter) element(name, value string, attrs ...attr) {
	w.indent()
	w.b.WriteByte('<')
	w.b.WriteString(name)
	w.attributes(attrs)
	if value = cleanText(value); value == "" {
		w.b.WriteString(" />")
		return
	}
	w.b.WriteByte('>')
	textEscaper.WriteString(&w.b, value)
	w.b.WriteString("</" + name + ">")
}

func (w *xmlWriter) integer(name string, v int) { w.element(name, strconv.Itoa(v)) }

func (w *xmlWriter) attributes(attrs []attr) {
	for _, a := range attrs {
		w.b.WriteString(" " + a.name + `="`)
		attrEscaper.WriteString(&w.b, cleanText(a.value))
		w.b.WriteByte('"')
	}
}

func (w *xmlWriter) bytes() []byte {
	for len(w.stack) > 0 {
		w.end()
	}
	return []byte(w.b.String())
}

// tidy entfernt vor dem Kopieren, was in XML nicht erlaubt ist, und Texte, von denen danach nur Einzug übrig bleibt. So sieht der Baum
// aus wie nach dem Schreiben und erneuten Lesen, und die Datei ändert sich beim nächsten Speichern nicht noch einmal.
func (n *node) tidy() {
	var l []node
	var texts []string
	flush := func() {
		s := strings.Join(texts, "")
		if texts = texts[:0]; s != "" && (!strings.Contains(s, "\n") || strings.TrimSpace(s) != "") {
			l = append(l, node{kind: nodeText, text: s})
		}
	}
	for _, c := range n.nodes {
		switch {
		case c.kind == nodeText:
			texts = append(texts, cleanText(c.text))
			continue
		case c.kind == nodeCData:
			c.text = cleanText(c.text)
		case !validName(c.name):
			continue
		default:
			c.tidy()
		}
		flush()
		l = append(l, c)
	}
	flush()
	n.nodes = l
}

// copyNode übernimmt einen fremden Knoten unverändert. Leerraum zwischen Elementen wird neu gesetzt; das Original behält ihn
// zusätzlich zum eigenen Einzug, wodurch dort bei jedem Speichern Leerzeilen dazukommen.
func (w *xmlWriter) copyNode(n *node) {
	mixed, hasElements := false, false
	for i := range n.nodes {
		if n.nodes[i].kind == nodeElement {
			hasElements = true
		} else if n.nodes[i].kind == nodeCData || strings.TrimSpace(n.nodes[i].text) != "" {
			mixed = true
		}
	}
	w.indent()
	if !hasElements || mixed {
		w.inline(n)
		return
	}
	w.b.WriteString("<" + n.name)
	w.attributes(validAttrs(n.attrs))
	w.b.WriteByte('>')
	w.stack = append(w.stack, n.name)
	for e := range n.elements {
		w.copyNode(e)
	}
	w.stack = w.stack[:len(w.stack)-1]
	w.indent()
	w.b.WriteString("</" + n.name + ">")
}

func (w *xmlWriter) inline(n *node) {
	switch n.kind {
	case nodeText:
		textEscaper.WriteString(&w.b, n.text)
	case nodeCData:
		w.b.WriteString("<![CDATA[" + n.text + "]]>")
	case nodeElement:
		w.b.WriteString("<" + n.name)
		w.attributes(validAttrs(n.attrs))
		if len(n.nodes) == 0 {
			w.b.WriteString(" />")
			return
		}
		w.b.WriteByte('>')
		for i := range n.nodes {
			w.inline(&n.nodes[i])
		}
		w.b.WriteString("</" + n.name + ">")
	}
}

func validAttrs(l []attr) []attr {
	ok := l[:0:0]
	for _, a := range l {
		if validName(a.name) {
			ok = append(ok, a)
		}
	}
	return ok
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "&#xA;", "\r", "&#xD;", "\t", "&#x9;")
)

// cleanText entfernt Zeichen, die in XML 1.0 nicht vorkommen dürfen (siehe InvalidXMLCharsRegex im Original).
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 && r != '\t' && r != '\n' && r != '\r', r >= 0x7F && r <= 0x9F, r == 0xFEFF, r == 0xFFFE, r == 0xFFFF:
			return -1
		}
		return r
	}, newlines(s))
}

// validName prüft einen Elementnamen (vereinfacht: Buchstaben, Ziffern, _ - . : und alles ab U+00C0).
func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		start := r == '_' || r == ':' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= 0xC0 && r != 0xD7 && r != 0xF7 && r != 0xFFFD
		if !start && (i == 0 || r != '-' && r != '.' && (r < '0' || r > '9')) {
			return false
		}
	}
	return true
}
