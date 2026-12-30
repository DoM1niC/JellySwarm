package images

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Photo sind die Angaben, die eine Kamera in ein Foto schreibt (EXIF). Was fehlt, ist leer.
type Photo struct {
	Size                                         Size // wie gespeichert, vor dem Drehen
	Orientation                                  int  // 1–8, 0 = keine Angabe
	Make, Model, Software, Comment               string
	Taken                                        time.Time // Ortszeit der Kamera ohne Zeitzone
	ExposureTime, FocalLength, Aperture, Shutter *float64
	Latitude, Longitude, Altitude                *float64
	ISO                                          *int
}

const maxExif = 4 << 20

// ReadPhoto liest Abmessungen und Aufnahmedaten eines Fotos (JPEG und TIFF samt CR2; bei anderen Formaten nur die Abmessungen).
func ReadPhoto(path string) (*Photo, error) {
	f, _, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h, err := readHeader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p := &Photo{Size: h.raw}
	switch h.mime {
	case mimeJPEG:
		exif, comment := jpegNotes(bufio.NewReader(f))
		p.readExif(exif)
		if p.Comment == "" {
			p.Comment = comment
		}
	case mimeTIFF:
		b, err := io.ReadAll(io.LimitReader(f, maxExif))
		if err != nil {
			return nil, err
		}
		p.readExif(b)
	default:
		p.Size = h.size()
	}
	return p, nil
}

// jpegNotes sucht das EXIF-Segment und den Kommentar vor den Bilddaten. Den Aufbau hat readJPEG schon geprüft.
func jpegNotes(r *bufio.Reader) (exif []byte, comment string) {
	_, _ = r.Discard(2)
	for read := 0; read < maxJPEGHeader; {
		c, err := r.ReadByte()
		if read++; err != nil {
			return
		}
		if c != 0xFF {
			continue
		}
		for c == 0xFF {
			if c, err = r.ReadByte(); err != nil {
				return
			}
			read++
		}
		if c <= 1 || c >= 0xD0 && c <= 0xD8 {
			continue
		}
		var l [2]byte
		if _, err := io.ReadFull(r, l[:]); err != nil || c == 0xD9 || c == 0xDA {
			return
		}
		n := int(binary.BigEndian.Uint16(l[:])) - 2
		if n < 0 {
			return
		}
		read += n + 2
		if c != 0xE1 && c != 0xFE {
			if _, err := r.Discard(n); err != nil {
				return
			}
			continue
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		if c == 0xFE && comment == "" {
			comment = exifText(b)
		} else if c == 0xE1 && exif == nil && bytes.HasPrefix(b, []byte("Exif\x00\x00")) {
			exif = b[6:]
		}
	}
	return
}

// exifText macht aus einem Textfeld lesbaren Text: bis zum ersten Nullbyte, ohne Steuerzeichen.
func exifText(b []byte) string {
	if n := bytes.IndexByte(b, 0); n >= 0 {
		b = b[:n]
	}
	s := string(b)
	if !utf8.ValidString(s) { // ältere Programme schreiben Latin-1
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		s = string(r)
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7F {
			return -1
		}
		return r
	}, s))
}

// exifDir ist ein Verzeichnis (IFD): Kennung → Rohwert.
type exifDir struct {
	o binary.ByteOrder
	m map[uint16]exifValue
}

type exifValue struct {
	kind uint16
	b    []byte
}

func readExifDir(b []byte, o binary.ByteOrder, off int64) exifDir {
	d := exifDir{o, map[uint16]exifValue{}}
	if off < 8 || off+2 > int64(len(b)) {
		return d
	}
	for i := range int64(o.Uint16(b[off:])) {
		e := off + 2 + i*12
		if e+12 > int64(len(b)) {
			break
		}
		kind := o.Uint16(b[e+2:])
		width := map[uint16]int64{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 7: 1, 9: 4, 10: 8}[kind]
		n := int64(o.Uint32(b[e+4:])) * width
		if n == 0 {
			continue
		}
		at := e + 8
		if n > 4 {
			at = int64(o.Uint32(b[at:]))
		}
		if at+n <= int64(len(b)) {
			d.m[o.Uint16(b[e:])] = exifValue{kind, b[at : at+n]}
		}
	}
	return d
}

func (d exifDir) text(tag uint16) string {
	if v := d.m[tag]; v.kind == 2 {
		return exifText(v.b)
	}
	return ""
}

func (d exifDir) number(tag uint16) (int64, bool) {
	switch v := d.m[tag]; v.kind {
	case 1:
		return int64(v.b[0]), true
	case 3:
		return int64(d.o.Uint16(v.b)), true
	case 4:
		return int64(d.o.Uint32(v.b)), true
	}
	return 0, false
}

// ratios liest Brüche; ein Nenner 0 macht den ganzen Wert ungültig.
func (d exifDir) ratios(tag uint16) (l []float64) {
	v := d.m[tag]
	if v.kind != 5 && v.kind != 10 {
		return nil
	}
	for b := v.b; len(b) >= 8; b = b[8:] {
		x, y := d.o.Uint32(b), d.o.Uint32(b[4:])
		if y == 0 {
			return nil
		}
		if v.kind == 10 {
			l = append(l, float64(int32(x))/float64(int32(y)))
		} else {
			l = append(l, float64(x)/float64(y))
		}
	}
	return l
}

func (d exifDir) ratio(tag uint16) *float64 {
	if l := d.ratios(tag); len(l) > 0 {
		return &l[0]
	}
	return nil
}

// degrees rechnet Grad, Minuten und Sekunden um; ref ist die Himmelsrichtung, die negativ zählt.
func (d exifDir) degrees(tag uint16, negative string, limit float64) *float64 {
	l := d.ratios(tag)
	if len(l) != 3 {
		return nil
	}
	v := l[0] + l[1]/60 + l[2]/3600
	if math.Abs(v) > limit {
		return nil
	}
	if d.text(tag-1) == negative {
		v = -v
	}
	return &v
}

func (p *Photo) readExif(b []byte) {
	if len(b) < 8 {
		return
	}
	var o binary.ByteOrder = binary.LittleEndian
	if string(b[:2]) == "MM" {
		o = binary.BigEndian
	}
	if o.Uint16(b[2:]) != 42 {
		return
	}
	d := readExifDir(b, o, int64(o.Uint32(b[4:])))
	p.Make, p.Model, p.Software, p.Comment = d.text(0x010F), d.text(0x0110), d.text(0x0131), d.text(0x010E)
	if v, ok := d.number(0x0112); ok && v >= 1 && v <= 8 {
		p.Orientation = int(v)
	}
	taken := []string{d.text(0x0132)}
	if off, ok := d.number(0x8769); ok {
		e := readExifDir(b, o, off)
		p.ExposureTime, p.FocalLength, p.Aperture, p.Shutter = e.ratio(0x829A), e.ratio(0x920A), e.ratio(0x9202), e.ratio(0x9201)
		if v, ok := e.number(0x8827); ok {
			p.ISO = new(int(v))
		}
		if v := e.m[0x9286].b; len(v) > 8 && string(v[:8]) == "ASCII\x00\x00\x00" {
			if s := exifText(v[8:]); s != "" {
				p.Comment = s
			}
		}
		taken = []string{e.text(0x9003), e.text(0x9004), taken[0]}
	}
	for _, s := range taken {
		if t, err := time.Parse("2006:01:02 15:04:05", s); err == nil && t.Year() > 1800 {
			p.Taken = t
			break
		}
	}
	if off, ok := d.number(0x8825); ok {
		g := readExifDir(b, o, off)
		p.Latitude, p.Longitude, p.Altitude = g.degrees(2, "S", 90), g.degrees(4, "W", 180), g.ratio(6)
		if v, ok := g.number(5); ok && v == 1 && p.Altitude != nil { // unter dem Meeresspiegel
			*p.Altitude = -*p.Altitude
		}
	}
}
