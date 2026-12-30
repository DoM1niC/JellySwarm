package images

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

const (
	maxSVG         = 8 << 20
	maxSVGEntities = 1 << 20 // höchstens so viel Text darf aus Entitäten entstehen
	maxDataURI     = 4       // Verschachtelungstiefe
)

// isSVG verlangt <svg> als äußerstes Element; eine HTML-Seite mit eingebettetem SVG zählt nicht.
func isSVG(b []byte) bool {
	s := strings.TrimLeft(string(b[:min(len(b), sniffLen)]), "\uFEFF \t\r\n")
	for strings.HasPrefix(s, "<") {
		end := ">"
		switch {
		case strings.HasPrefix(s, "<!--"):
			end = "-->"
		case strings.HasPrefix(s, "<?"):
			end = "?>"
		case strings.HasPrefix(s, "<!"):
			if i := strings.IndexAny(s, "[>"); i >= 0 && s[i] == '[' { // Liste von Entitäten; bei Illustrator länger als der gelesene Anfang
				j := strings.IndexByte(s, ']')
				if j < 0 {
					return strings.Contains(s[:i], "svg")
				}
				s = s[j:]
			}
		default:
			name := s[1 : 1+strings.IndexAny(s[1:]+">", " \t\r\n/>")]
			return name == "svg" || strings.HasSuffix(name, ":svg")
		}
		i := strings.Index(s, end)
		if i < 0 {
			return false
		}
		s = strings.TrimLeft(s[i+len(end):], " \t\r\n")
	}
	return false
}

func svgDecoder(b []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.CharsetReader = charset.NewReaderLabel
	return d
}

func readSVG(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxSVG+1))
	if err == nil && len(b) > maxSVG {
		err = errors.New("SVG-Datei ist zu groß")
	}
	return b, err
}

// svgSize liest width und height, ersatzweise die viewBox.
func svgSize(r io.Reader) (Size, error) {
	b, err := readSVG(r)
	if err != nil {
		return Size{}, err
	}
	d := svgDecoder(b)
	d.Strict = false
	for {
		t, err := d.Token()
		if err != nil {
			return Size{}, err
		}
		e, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		var w, h float64
		var box []float64
		for _, a := range e.Attr {
			switch a.Name.Local {
			case "width":
				w = svgLength(a.Value)
			case "height":
				h = svgLength(a.Value)
			case "viewBox":
				for _, f := range strings.FieldsFunc(a.Value, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' }) {
					v, _ := strconv.ParseFloat(f, 64)
					box = append(box, v)
				}
			}
		}
		if len(box) == 4 && box[2] > 0 && box[3] > 0 {
			switch {
			case w <= 0 && h <= 0:
				w, h = box[2], box[3]
			case w <= 0:
				w = h * box[2] / box[3]
			case h <= 0:
				h = w * box[3] / box[2]
			}
		}
		s := Size{round(w), round(h)}
		if !s.valid() {
			return s, errors.New("SVG ohne Abmessungen")
		}
		return s, nil
	}
}

func svgLength(s string) float64 {
	s = strings.TrimSpace(s)
	i := strings.LastIndexAny(s, "0123456789.") + 1
	v, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || strings.HasSuffix(s, "%") {
		return 0
	}
	switch s[i:] {
	case "pt":
		v *= 4. / 3
	case "pc":
		v *= 16
	case "mm":
		v *= 96 / 25.4
	case "cm":
		v *= 96 / 2.54
	case "in":
		v *= 96
	}
	return v
}

// CheckSVG lehnt SVG-Dateien ab, die beim Zeichnen etwas nachladen würden: Adressen, Dateien, externe Entitäten, Stylesheets
// (SvgSecurityValidator im Original). Ein Fehler nennt den Grund.
func CheckSVG(b []byte) error { return validateSVG(b, 0) }

// Check prüft den Inhalt eines fremden Bildes und nennt die passende Endung. Der Fehler ist immer ErrNoImage.
func Check(b []byte) (ext string, err error) {
	if _, ext = Sniff(b); ext == "" {
		return "", ErrNoImage
	}
	if ext == ".svg" {
		if err := CheckSVG(b); err != nil {
			return "", fmt.Errorf("%w: %w", ErrNoImage, err)
		}
	}
	return ext, nil
}

var entityDecl = regexp.MustCompile(`(?s)<!ENTITY\s+([^\s%]+)\s+(?:"([^"]*)"|'([^']*)')\s*>`)

func validateSVG(b []byte, depth int) error {
	d := svgDecoder(b)
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("SVG lässt sich nicht sicher lesen: %w", err)
		}
		switch t := t.(type) {
		case xml.Directive:
			if d.Entity, err = svgEntities(string(t), bytes.Count(b, []byte("&"))); err != nil {
				return err
			}
		case xml.StartElement:
			for _, a := range t.Attr {
				if strings.EqualFold(a.Name.Local, "href") {
					err = checkReference(a.Value, depth, "href")
				} else {
					err = checkCSS(a.Value, depth)
				}
				if err != nil {
					return err
				}
			}
		case xml.CharData:
			if err := checkCSS(string(t), depth); err != nil {
				return err
			}
		}
	}
}

// svgEntities liest die internen Entitäten einer DTD. Verschachtelte und solche mit Markup sind nicht erlaubt.
func svgEntities(doctype string, uses int) (map[string]string, error) {
	i := strings.IndexByte(doctype, '[')
	if i < 0 {
		return nil, nil
	}
	subset := doctype[i:]
	if up := strings.ToUpper(subset); strings.Contains(up, "SYSTEM") || strings.Contains(up, "PUBLIC") {
		return nil, errors.New("SVG verweist auf eine externe Entität")
	}
	m := map[string]string{}
	for _, e := range entityDecl.FindAllStringSubmatch(subset, -1) {
		v := e[2] + e[3]
		if strings.ContainsAny(v, "&<%") {
			return nil, errors.New("SVG enthält verschachtelte Entitäten")
		}
		if len(v)*uses > maxSVGEntities {
			return nil, errors.New("SVG enthält zu lange Entitäten")
		}
		m[e[1]] = v
	}
	return m, nil
}

func checkReference(v string, depth int, where string) error {
	v = strings.TrimSpace(v)
	if v == "" || v[0] == '#' {
		return nil
	}
	if len(v) < 5 || !strings.EqualFold(v[:5], "data:") {
		return errors.New("SVG verweist nach außen über " + where)
	}
	head, data, ok := strings.Cut(v[5:], ",")
	if !ok {
		return errors.New("SVG enthält eine kaputte data-Adresse in " + where)
	}
	params := strings.Split(head, ";")
	if !strings.EqualFold(strings.TrimSpace(params[0]), "image/svg+xml") {
		return nil // Rasterbild
	}
	if depth >= maxDataURI {
		return errors.New("SVG ist zu tief verschachtelt")
	}
	data = strings.TrimSpace(data)
	var b []byte
	var err error
	if strings.EqualFold(strings.TrimSpace(params[len(params)-1]), "base64") {
		b, err = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(data), ""))
	} else {
		data, err = url.PathUnescape(data)
		b = []byte(data)
	}
	if err != nil {
		return fmt.Errorf("SVG enthält eine kaputte data-Adresse: %w", err)
	}
	if bytes.HasPrefix(b, []byte{0x1F, 0x8B}) {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return err
		}
		if b, err = readSVG(z); err != nil {
			return err
		}
	}
	return validateSVG(b, depth+1)
}

func checkCSS(v string, depth int) error {
	low := strings.ToLower(v)
	if len(low) != len(v) { // Buchstaben, deren Kleinform länger ist; dann stimmt die Stelle nicht mehr
		v = low
	}
	for at := 0; ; {
		i := strings.Index(low[at:], "url(")
		if i < 0 {
			break
		}
		at += i + 4
		end := strings.IndexByte(v[at:], ')')
		if end < 0 {
			break
		}
		target := strings.TrimSpace(strings.Trim(strings.Trim(strings.TrimSpace(v[at:at+end]), "'"), `"`))
		if err := checkReference(target, depth, "url()"); err != nil {
			return err
		}
		at += end + 1
	}
	for at := 0; ; {
		i := strings.Index(low[at:], "@import")
		if i < 0 {
			return nil
		}
		at += i + 7
		q := strings.IndexAny(v[at:], `'"`)
		if q < 0 {
			return nil
		}
		at += q + 1 // weitere @import vor dieser Stelle meinen dieselbe Adresse
		if end := strings.IndexAny(v[at:], `'"`); end >= 0 {
			if err := checkReference(v[at:at+end], depth, "@import"); err != nil {
				return err
			}
		}
	}
}
