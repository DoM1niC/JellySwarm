package probe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf16"
)

const (
	maxTagValue  = 64 << 10 // längere Werte sind Bilder oder Müll
	maxTagHeader = 16 << 20
	maxTagValues = 10_000
)

// MultiTags liest aus Musikdateien (MP3, FLAC, Ogg, MP4) die Angaben, die mehrfach vorkommen: Künstler, Genres, Kennungen. ffprobe
// nennt davon nur die erste oder klebt sie mit „;“ zusammen, und die Kennung im UFID-Feld (Schlüssel „ufid:<Besitzer>“) gar nicht.
// Schlüssel heißen wie bei Tags. Einzelne Angaben fehlen im Ergebnis; andere Formate ergeben nichts.
func MultiTags(path string) (map[string][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return readMultiTags(f, st.Size())
}

type multiTags map[string][]string

func (m multiTags) add(key string, values ...string) {
	key = strings.ToLower(key)
	for _, v := range values {
		if v = strings.TrimSpace(strings.ToValidUTF8(v, "\ufffd")); v != "" && len(v) <= maxTagValue && len(m[key]) < maxTagValues {
			m[key] = append(m[key], v)
		}
	}
}

func readMultiTags(r io.ReaderAt, size int64) (map[string][]string, error) {
	m := multiTags{}
	head := make([]byte, 12)
	if n, err := r.ReadAt(head, 0); n < len(head) {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return nil, err
	}
	var err error
	at := int64(0)
	if string(head[:3]) == "ID3" { // steht manchmal auch vor FLAC
		if at, err = m.id3(r, head); err != nil {
			return nil, err
		}
		if n, _ := r.ReadAt(head, at); n < len(head) {
			head = make([]byte, 12)
		}
	}
	switch {
	case string(head[:4]) == "fLaC":
		err = m.flac(r, at+4)
	case string(head[:4]) == "OggS":
		err = m.ogg(io.NewSectionReader(r, at, size-at))
	case string(head[4:8]) == "ftyp":
		err = m.mp4(r, 0, size, "")
	}
	for k, v := range m {
		if len(v) < 2 && !strings.HasPrefix(k, "ufid:") {
			delete(m, k)
		}
	}
	return m, err
}

var id3Keys = map[string]string{
	"TPE1": "artist", "TPE2": "album_artist", "TCOM": "composer", "TCON": "genre", "TPUB": "publisher",
	"TP1": "artist", "TP2": "album_artist", "TCM": "composer", "TCO": "genre", "TPB": "publisher",
}

func syncSafe(b []byte) int64 {
	return int64(b[0]&0x7f)<<21 | int64(b[1]&0x7f)<<14 | int64(b[2]&0x7f)<<7 | int64(b[3]&0x7f)
}

// id3 liest ein ID3v2-Verzeichnis und liefert die Stelle dahinter.
func (m multiTags) id3(r io.ReaderAt, head []byte) (int64, error) {
	version, flags, size := head[3], head[5], syncSafe(head[6:10])
	end := 10 + size
	if version < 2 || version > 4 || version == 2 && flags&0x40 != 0 {
		return end, nil
	}
	var src io.ReaderAt = io.NewSectionReader(r, 10, size)
	if flags&0x80 != 0 && version < 4 { // 0xFF 0x00 steht für 0xFF
		if size > maxTagHeader {
			return end, nil
		}
		b := make([]byte, size)
		if _, err := src.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
			return end, err
		}
		b = bytes.ReplaceAll(b, []byte{0xff, 0}, []byte{0xff})
		src, size = bytes.NewReader(b), int64(len(b))
	}
	at := int64(0)
	if flags&0x40 != 0 {
		var b [4]byte
		if _, err := src.ReadAt(b[:], 0); err != nil {
			return end, nil
		}
		if version == 4 {
			at = syncSafe(b[:])
		} else {
			at = 4 + int64(binary.BigEndian.Uint32(b[:]))
		}
	}
	idLen, headLen := int64(4), int64(10)
	if version == 2 {
		idLen, headLen = 3, 6
	}
	for range maxTagValues {
		b := make([]byte, headLen)
		if at < 0 || at+headLen > size {
			break
		}
		if _, err := src.ReadAt(b, at); err != nil || b[0] == 0 {
			break
		}
		var n int64
		switch version {
		case 2:
			n = int64(b[3])<<16 | int64(b[4])<<8 | int64(b[5])
		case 3:
			n = int64(binary.BigEndian.Uint32(b[4:]))
		default:
			n = syncSafe(b[4:])
		}
		at += headLen
		id := string(b[:idLen])
		if n > 1 && n <= maxTagValue && at+n <= size && (id3Keys[id] != "" || id == "TXXX" || id == "TXX" || id == "UFID" || id == "UFI") {
			body := make([]byte, n)
			if _, err := src.ReadAt(body, at); err != nil && !errors.Is(err, io.EOF) {
				return end, err
			}
			if version == 4 {
				body = id3v4Body(body, b[9])
			}
			if version < 3 || version == 3 && b[9]&0xc0 == 0 || version == 4 && b[9]&0x0c == 0 { // nicht gepackt oder verschlüsselt
				m.id3Frame(id, version, body)
			}
		}
		at += n
	}
	return end, nil
}

// id3v4Body macht die Kodierung eines Feldes in ID3v2.4 rückgängig.
func id3v4Body(b []byte, flags byte) []byte {
	if flags&0x40 != 0 && len(b) > 0 { // Gruppe
		b = b[1:]
	}
	if flags&0x01 != 0 && len(b) >= 4 { // Länge
		b = b[4:]
	}
	if flags&0x02 != 0 {
		b = bytes.ReplaceAll(b, []byte{0xff, 0}, []byte{0xff})
	}
	return b
}

func (m multiTags) id3Frame(id string, version byte, b []byte) {
	if strings.HasPrefix(id, "UFI") {
		if owner, value, ok := bytes.Cut(b, []byte{0}); ok {
			m.add("ufid:"+string(owner), string(value))
		}
		return
	}
	if len(b) < 2 {
		return
	}
	l := id3Text(b[0], b[1:])
	key := id3Keys[id]
	if key == "" { // TXXX: zuerst der Name
		if len(l) < 2 {
			return
		}
		key, l = l[0], l[1:]
	}
	if version < 4 && len(l) > 1 { // mehrere Werte kennt erst ID3v2.4, vorher ist der Rest Müll
		l = l[:1]
	}
	m.add(key, l...)
}

// id3Text zerlegt einen Text mit Nullzeichen als Trenner.
func id3Text(encoding byte, b []byte) []string {
	switch encoding {
	case 1, 2:
		order := binary.ByteOrder(binary.BigEndian)
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			switch v := order.Uint16(b[i:]); {
			case v == 0xfffe && (len(u) == 0 || u[len(u)-1] == 0): // Kennung der Bytefolge, gilt auch für den nächsten Wert
				if order == binary.BigEndian {
					order = binary.LittleEndian
				} else {
					order = binary.BigEndian
				}
			case v == 0xfeff:
			default:
				u = append(u, v)
			}
		}
		return strings.Split(string(utf16.Decode(u)), "\x00")
	case 0:
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return strings.Split(string(r), "\x00")
	}
	return strings.Split(string(b), "\x00")
}

func (m multiTags) flac(r io.ReaderAt, at int64) error {
	for range 1000 {
		var h [4]byte
		if _, err := r.ReadAt(h[:], at); err != nil {
			return nil // abgeschnitten
		}
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		if h[0]&0x7f == 4 {
			m.vorbis(io.NewSectionReader(r, at+4, n))
		}
		if h[0]&0x80 != 0 {
			return nil
		}
		at += 4 + n
	}
	return nil
}

// oggPacket setzt aus den Seiten des ersten Datenstroms fortlaufende Pakete zusammen.
type oggPacket struct {
	r       io.Reader
	serial  uint32
	started bool
	lacing  []byte
	seg     int64 // Rest des laufenden Abschnitts
	last    bool  // der laufende Abschnitt schließt das Paket ab
	err     error
}

func (o *oggPacket) next() {
	o.last, o.seg = false, 0
}

func (o *oggPacket) Read(p []byte) (int, error) {
	if o.err != nil { // auch mitten in einem Abschnitt: sonst fände ein abgeschnittener Strom kein Ende
		return 0, o.err
	}
	for o.seg == 0 {
		if o.last {
			return 0, io.EOF
		}
		for len(o.lacing) == 0 {
			var h [27]byte
			if _, o.err = io.ReadFull(o.r, h[:]); o.err != nil {
				return 0, o.err
			}
			if string(h[:4]) != "OggS" {
				o.err = io.ErrUnexpectedEOF
				return 0, o.err
			}
			lacing := make([]byte, h[26])
			if _, o.err = io.ReadFull(o.r, lacing); o.err != nil {
				return 0, o.err
			}
			serial := binary.LittleEndian.Uint32(h[14:])
			if !o.started {
				o.serial, o.started = serial, true
			}
			if serial == o.serial {
				o.lacing = lacing // kann leer sein, dann geht es mit der nächsten Seite weiter
				continue
			}
			var n int64
			for _, l := range lacing {
				n += int64(l)
			}
			if _, o.err = io.CopyN(io.Discard, o.r, n); o.err != nil {
				return 0, o.err
			}
		}
		o.seg, o.last = int64(o.lacing[0]), o.lacing[0] < 255
		o.lacing = o.lacing[1:]
	}
	n, err := o.r.Read(p[:min(int64(len(p)), o.seg)])
	o.seg -= int64(n)
	if err != nil {
		o.err = err
		if n == 0 {
			return 0, err
		}
	}
	return n, nil
}

func (m multiTags) ogg(r io.Reader) error {
	o := &oggPacket{r: io.LimitReader(r, maxTagHeader)}
	if _, err := io.Copy(io.Discard, o); err != nil {
		return nil
	}
	o.next()
	var h [8]byte
	if _, err := io.ReadFull(o, h[:7]); err != nil {
		return nil
	}
	switch {
	case string(h[:7]) == "\x03vorbis":
	case string(h[:7]) == "OpusTag":
		if _, err := io.ReadFull(o, h[7:]); err != nil {
			return nil
		}
	default:
		return nil
	}
	m.vorbis(o)
	return nil
}

// vorbis liest einen Vorbis-Kommentar. Längen stammen aus der Datei und werden nur übersprungen, nie auf Verdacht angelegt.
func (m multiTags) vorbis(r io.Reader) {
	number := func() (int64, bool) {
		var b [4]byte
		_, err := io.ReadFull(r, b[:])
		return int64(binary.LittleEndian.Uint32(b[:])), err == nil
	}
	skip := func(n int64) bool {
		k, err := io.CopyN(io.Discard, r, n)
		return err == nil && k == n
	}
	n, ok := number()
	if !ok || !skip(n) {
		return
	}
	count, ok := number()
	for i := int64(0); ok && i < min(count, maxTagValues); i++ {
		if n, ok = number(); !ok {
			return
		}
		if n > maxTagValue {
			ok = skip(n)
			continue
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		key, value, _ := strings.Cut(string(b), "=")
		if key = strings.ToLower(key); key == "albumartist" || key == "album artist" {
			key = "album_artist"
		}
		m.add(key, value)
	}
}

var mp4Keys = map[string]string{"\xa9ART": "artist", "aART": "album_artist", "\xa9wrt": "composer", "\xa9gen": "genre"}

// mp4 steigt über moov/udta/meta/ilst zu den Angaben hinab.
func (m multiTags) mp4(r io.ReaderAt, at, end int64, parent string) error {
	for range maxTagValues {
		var h [16]byte
		if at+8 > end {
			return nil
		}
		if _, err := r.ReadAt(h[:8], at); err != nil {
			return nil
		}
		n, head := int64(binary.BigEndian.Uint32(h[:])), int64(8)
		switch n {
		case 0:
			n = end - at
		case 1:
			if _, err := r.ReadAt(h[8:], at+8); err != nil {
				return nil
			}
			n, head = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if n < head || n > end-at {
			return nil
		}
		typ := string(h[4:8])
		switch {
		case typ == "moov" && parent == "", typ == "udta" && parent == "moov", typ == "ilst" && parent == "meta":
			return m.mp4(r, at+head, at+n, typ)
		case typ == "meta" && parent == "udta":
			return m.mp4(r, at+head+4, at+n, typ) // mit Version und Schaltern
		case parent == "ilst" && (mp4Keys[typ] != "" || typ == "----") && n <= maxTagHeader:
			m.mp4Item(r, at+head, at+n, mp4Keys[typ])
		}
		at += n
	}
	return nil
}

func (m multiTags) mp4Item(r io.ReaderAt, at, end int64, key string) {
	for range maxTagValues {
		if at+8 > end {
			return
		}
		var h [8]byte
		if _, err := r.ReadAt(h[:], at); err != nil {
			return
		}
		n := int64(binary.BigEndian.Uint32(h[:]))
		if n < 8 || n > end-at {
			return
		}
		typ := string(h[4:])
		if skip := map[string]int64{"name": 4, "data": 8}[typ]; skip > 0 && n >= 8+skip && n <= maxTagValue {
			b := make([]byte, n-8-skip)
			if _, err := r.ReadAt(b, at+8+skip); err != nil && !errors.Is(err, io.EOF) {
				return
			}
			if typ == "name" {
				key = string(b)
			} else if key != "" {
				m.add(key, string(b))
			}
		}
		at += n
	}
}
