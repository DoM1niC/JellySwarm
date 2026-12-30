package local

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// Grenzen für fremde Dateien.
const (
	maxNfoSize  = 8 << 20
	maxListSize = 64 << 20 // Wiedergabelisten und Sammlungen dürfen lang sein
	maxXMLDepth = 64
	maxXMLNodes = 1_000_000
)

// ErrTooLarge meldet eine Datei über der Größengrenze.
var ErrTooLarge = errors.New("Datei ist zu groß")

type nodeType uint8

const (
	nodeElement nodeType = iota
	nodeText
	nodeCData
)

// node ist ein Knoten im gelesenen XML. Kommentare, Verarbeitungsanweisungen und DOCTYPE entfallen.
type node struct {
	kind  nodeType
	name  string // Element
	text  string // Text, CDATA
	attrs []attr
	nodes []node
}

type attr struct{ name, value string }

func (n *node) attr(name string) string {
	for _, a := range n.attrs {
		if a.name == name {
			return a.value
		}
	}
	return ""
}

// content liefert den Text eines Elements. Kindelemente bringen das Original aus dem Tritt; hier werden sie übergangen.
func (n *node) content() string {
	if len(n.nodes) == 1 && n.nodes[0].kind != nodeElement {
		return n.nodes[0].text
	}
	var b strings.Builder
	for i := range n.nodes {
		if n.nodes[i].kind != nodeElement {
			b.WriteString(n.nodes[i].text)
		}
	}
	return b.String()
}

func (n *node) trimmed() string { return strings.TrimSpace(n.content()) }

// elements läuft über die Kindelemente.
func (n *node) elements(yield func(*node) bool) {
	for i := range n.nodes {
		if n.nodes[i].kind == nodeElement && !yield(&n.nodes[i]) {
			return
		}
	}
}

func (n *node) child(name string) *node {
	for e := range n.elements {
		if e.name == name {
			return e
		}
	}
	return nil
}

// readLimited liest eine normale Datei bis zu einer Größengrenze.
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s ist keine Datei", path)
	}
	if st.Size() > limit {
		return nil, fmt.Errorf("%s: %w", path, ErrTooLarge)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s: %w", path, ErrTooLarge)
	}
	return b, err
}

// decodeText wandelt den Dateiinhalt nach UTF-8: zuerst zählt die BOM, dann gültiges UTF-8, dann die Angabe im XML-Kopf.
func decodeText(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		b = b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		big := b[0] == 0xFE
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			if big {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			} else {
				u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
			}
		}
		return string(utf16.Decode(u))
	}
	if utf8.Valid(b) {
		return string(b)
	}
	if e, name := charset.Lookup(declaredEncoding(b)); e != nil && name != "utf-8" {
		if d, err := e.NewDecoder().Bytes(b); err == nil {
			return string(d)
		}
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func declaredEncoding(b []byte) string {
	head := string(b[:min(len(b), 200)])
	end := strings.Index(head, "?>")
	i := strings.Index(head, "encoding")
	if i < 0 || end < i {
		return ""
	}
	head = head[i:end]
	q := strings.IndexAny(head, `"'`)
	if q < 0 {
		return ""
	}
	v, _, _ := strings.Cut(head[q+1:], head[q:q+1])
	return v
}

var errXML = errors.New("fehlerhaftes XML")

// parseXML liest das erste Element eines Dokuments. Bei kaputtem XML kommt neben dem Fehler alles bis dahin Gelesene zurück,
// denn auch das Original übernimmt bei Filmen, Serien und Folgen, was vor dem Fehler stand. Unbekannte oder unvollständige
// Entitäten bleiben als Text stehen; eine DTD wird übersprungen und nie ausgewertet.
func parseXML(s string) (*node, error) {
	p := xmlParser{s: s}
	for {
		i := strings.IndexByte(p.s[p.i:], '<')
		if i < 0 {
			return nil, errXML
		}
		p.i += i
		if skipped, err := p.skipMarkup(); err != nil {
			return nil, err
		} else if skipped {
			continue
		}
		if strings.HasPrefix(p.s[p.i:], "<![CDATA[") {
			return nil, errXML
		}
		root := &node{}
		err := p.element(root, 0)
		if root.name == "" {
			return nil, err
		}
		return root, err
	}
}

type xmlParser struct {
	s     string
	i     int
	count int
}

// skipMarkup überspringt Kommentar, Verarbeitungsanweisung und DOCTYPE.
func (p *xmlParser) skipMarkup() (bool, error) {
	rest := p.s[p.i:]
	end := func(from int, mark string) (bool, error) {
		j := strings.Index(rest[from:], mark)
		if j < 0 {
			p.i = len(p.s)
			return true, errXML
		}
		p.i += from + j + len(mark)
		return true, nil
	}
	switch {
	case strings.HasPrefix(rest, "<!--"):
		return end(4, "-->")
	case strings.HasPrefix(rest, "<?"):
		return end(2, "?>")
	case strings.HasPrefix(rest, "<!") && !strings.HasPrefix(rest, "<![CDATA["):
		if b := strings.IndexAny(rest, "[>"); b >= 0 && rest[b] == '[' {
			j := strings.Index(rest[b:], "]")
			if j < 0 {
				p.i = len(p.s)
				return true, errXML
			}
			return end(b+j, ">")
		}
		return end(2, ">")
	}
	return false, nil
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func (p *xmlParser) space() {
	for p.i < len(p.s) && isSpace(p.s[p.i]) {
		p.i++
	}
}

func (p *xmlParser) nameToken() string {
	start := p.i
	for p.i < len(p.s) {
		if c := p.s[p.i]; isSpace(c) || strings.IndexByte("/>=<\"'&", c) >= 0 {
			break
		}
		p.i++
	}
	return p.s[start:p.i]
}

// element liest ab „<“ ein Element samt Inhalt nach n.
func (p *xmlParser) element(n *node, depth int) error {
	if depth > maxXMLDepth {
		return fmt.Errorf("%w: zu tief verschachtelt", errXML)
	}
	p.i++
	name := p.nameToken()
	if name == "" {
		return errXML
	}
	n.name = name
	for {
		p.space()
		if p.i >= len(p.s) {
			return errXML
		}
		if p.s[p.i] == '>' {
			p.i++
			break
		}
		if strings.HasPrefix(p.s[p.i:], "/>") {
			p.i += 2
			return nil
		}
		a := attr{name: p.nameToken()}
		p.space()
		if a.name == "" || p.i >= len(p.s) || p.s[p.i] != '=' {
			return errXML
		}
		p.i++
		p.space()
		if p.i >= len(p.s) || (p.s[p.i] != '"' && p.s[p.i] != '\'') {
			return errXML
		}
		q := p.s[p.i]
		p.i++
		j := strings.IndexByte(p.s[p.i:], q)
		if j < 0 {
			return errXML
		}
		a.value = unescape(p.s[p.i : p.i+j])
		p.i += j + 1
		n.attrs = append(n.attrs, a)
	}
	for {
		j := strings.IndexByte(p.s[p.i:], '<')
		if j < 0 {
			return fmt.Errorf("%w: <%s> nicht geschlossen", errXML, name)
		}
		if p.count++; p.count > maxXMLNodes {
			return fmt.Errorf("%w: zu viele Elemente", errXML)
		}
		if j > 0 {
			// Einzug zwischen Elementen braucht niemand
			if raw := p.s[p.i : p.i+j]; strings.IndexByte(raw, '\n') < 0 || strings.TrimSpace(raw) != "" {
				n.nodes = append(n.nodes, node{kind: nodeText, text: unescape(raw)})
			}
			p.i += j
		}
		if skipped, err := p.skipMarkup(); err != nil {
			return err
		} else if skipped {
			continue
		}
		rest := p.s[p.i:]
		switch {
		case strings.HasPrefix(rest, "<![CDATA["):
			k := strings.Index(rest, "]]>")
			if k < 0 {
				return errXML
			}
			n.nodes = append(n.nodes, node{kind: nodeCData, text: newlines(rest[9:k])})
			p.i += k + 3
		case strings.HasPrefix(rest, "</"):
			p.i += 2
			end := p.nameToken()
			p.space()
			if end != name || p.i >= len(p.s) || p.s[p.i] != '>' {
				return fmt.Errorf("%w: </%s> statt </%s>", errXML, end, name)
			}
			p.i++
			return nil
		default:
			n.nodes = append(n.nodes, node{})
			if err := p.element(&n.nodes[len(n.nodes)-1], depth+1); err != nil {
				if n.nodes[len(n.nodes)-1].name == "" {
					n.nodes = n.nodes[:len(n.nodes)-1]
				}
				return err
			}
		}
	}
}

func newlines(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func unescape(s string) string {
	s = newlines(s)
	i := strings.IndexByte(s, '&')
	if i < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i >= 0 {
		b.WriteString(s[:i])
		s = s[i:]
		r, n := entity(s)
		if n == 0 {
			b.WriteByte('&')
			n = 1
		} else {
			b.WriteRune(r)
		}
		s = s[n:]
		i = strings.IndexByte(s, '&')
	}
	b.WriteString(s)
	return b.String()
}

// entity liest eine der fünf festen Entitäten oder eine Zeichennummer; 0 = nichts davon.
func entity(s string) (rune, int) {
	end := strings.IndexByte(s[:min(len(s), 12)], ';')
	if end < 2 {
		return 0, 0
	}
	switch name := s[1:end]; name {
	case "amp":
		return '&', end + 1
	case "lt":
		return '<', end + 1
	case "gt":
		return '>', end + 1
	case "quot":
		return '"', end + 1
	case "apos":
		return '\'', end + 1
	default:
		if name[0] != '#' {
			return 0, 0
		}
		num, base := name[1:], 10
		if strings.HasPrefix(num, "x") {
			num, base = num[1:], 16
		}
		v, err := strconv.ParseUint(num, base, 32)
		if err != nil || v == 0 || !utf8.ValidRune(rune(v)) {
			return 0, 0
		}
		return rune(v), end + 1
	}
}
