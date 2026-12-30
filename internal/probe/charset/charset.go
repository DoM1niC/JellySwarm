// Package charset erkennt den Zeichensatz von Untertiteldateien und wandelt sie nach UTF-8 um. Übertragung von
// UTF.Unknown (github.com/CharsetDetector/UTF-unknown, Mozilla Universal Charset Detector; MPL 1.1/GPL 2/LGPL 2.1),
// die das Original dafür benutzt. Die Sprachmodelle in tables.json.gz stammen unverändert von dort.
package charset

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/encoding/unicode/utf32"
)

const (
	maxInput  = 1 << 20 // mehr braucht die Erkennung nicht
	chunkSize = 1024    // das Original liest in Blöcken dieser Größe; die Wortgrenzen hängen daran
	minimum   = 0.20
)

var decoders = map[string]encoding.Encoding{
	"utf-16le": unicode.UTF16(unicode.LittleEndian, unicode.UseBOM), "utf-16be": unicode.UTF16(unicode.BigEndian, unicode.UseBOM),
	"utf-32le": utf32.UTF32(utf32.LittleEndian, utf32.UseBOM), "utf-32be": utf32.UTF32(utf32.BigEndian, utf32.UseBOM),
	"euc-jp": japanese.EUCJP, "shift-jis": japanese.ShiftJIS, "iso-2022-jp": japanese.ISO2022JP,
	"euc-kr": korean.EUCKR, "cp949": korean.EUCKR,
	"big5": traditionalchinese.Big5, "gb18030": simplifiedchinese.GB18030, "hz-gb-2312": simplifiedchinese.HZGB2312,
	"ibm850": charmap.CodePage850, "ibm852": charmap.CodePage852, "ibm855": charmap.CodePage855, "ibm866": charmap.CodePage866,
	"iso-8859-1": charmap.ISO8859_1, "iso-8859-2": charmap.ISO8859_2, "iso-8859-3": charmap.ISO8859_3, "iso-8859-4": charmap.ISO8859_4,
	"iso-8859-5": charmap.ISO8859_5, "iso-8859-6": charmap.ISO8859_6, "iso-8859-7": charmap.ISO8859_7, "iso-8859-8": charmap.ISO8859_8,
	"iso-8859-9": charmap.ISO8859_9, "iso-8859-10": charmap.ISO8859_10, "iso-8859-11": charmap.Windows874, "tis-620": charmap.Windows874,
	"iso-8859-13": charmap.ISO8859_13, "iso-8859-15": charmap.ISO8859_15, "iso-8859-16": charmap.ISO8859_16,
	"windows-1250": charmap.Windows1250, "windows-1251": charmap.Windows1251, "windows-1252": charmap.Windows1252,
	"windows-1253": charmap.Windows1253, "windows-1255": charmap.Windows1255, "windows-1256": charmap.Windows1256,
	"windows-1257": charmap.Windows1257, "windows-1258": charmap.Windows1258,
	"x-mac-cyrillic": charmap.MacintoshCyrillic, "koi8-r": charmap.KOI8R,
}

// macCE ist die obere Hälfte von x-mac-ce, das golang.org/x/text nicht kennt.
var macCE = []rune("ÄĀāÉĄÖÜáąČäčĆćéŹźĎíďĒēĖóėôöõúĚěü†°Ę£§•¶ß®©™ę¨≠ģĮįĪ≤≥īĶ∂∑łĻļĽľĹĺŅņŃ¬√ńŇ∆«»…\u00a0ňŐÕőŌ–—“”‘’÷◊ōŔŕŘ‹›řŖŗŠ‚„šŚśÁŤťÍŽžŪÓÔūŮÚůŰűŲųÝýķŻŁżĢˇ")

// Detect nennt den Zeichensatz in der Schreibweise von UTF.Unknown (klein, z. B. „windows-1252“); „“ = unbekannt.
func Detect(data []byte) string {
	data = data[:min(len(data), maxInput)]
	if len(data) == 0 {
		return ""
	}
	if name := byBOM(data); name != "" {
		return name
	}
	var esc, high []prober
	last := byte(0)
	for len(data) > 0 {
		chunk := data[:min(len(data), chunkSize)]
		data = data[len(chunk):]
		for _, b := range chunk {
			if b&0x80 != 0 && b != 0xA0 {
				if high == nil {
					esc, high = nil, []prober{newMultiByte(), newSingleByte(), newLatin1()}
				}
				continue
			}
			if high == nil && esc == nil && (b == 0x1B || b == '{' && last == '~') {
				esc = []prober{newEscape()}
			}
			last = b
		}
		probers := esc
		if high != nil {
			probers = high
		}
		for _, p := range probers {
			if p.feed(chunk) == found {
				return p.name()
			}
		}
	}
	if high == nil {
		return "ascii"
	}
	name, best := "", float32(minimum)
	for _, p := range high {
		if c := p.confidence(); c > best {
			name, best = p.name(), c
		}
	}
	return name
}

func byBOM(b []byte) string {
	for _, m := range []struct{ mark, name string }{
		{"\xFF\xFE\x00\x00", "utf-32le"}, {"\x00\x00\xFE\xFF", "utf-32be"}, {"\xFE\xFF", "utf-16be"}, {"\xFF\xFE", "utf-16le"},
		{"\xEF\xBB\xBF", "utf-8"}, {"\x84\x31\x95\x33", "gb18030"},
	} {
		if bytes.HasPrefix(b, []byte(m.mark)) {
			return m.name
		}
	}
	return ""
}

// Decode wandelt nach UTF-8 um. Kennt Go den Zeichensatz nicht, kommen die Daten unverändert mit false zurück.
func Decode(data []byte, name string) ([]byte, bool) {
	switch name {
	case "", "ascii", "us-ascii", "utf-8":
		return data, true
	case "x-mac-ce":
		var b strings.Builder
		for _, c := range data {
			if c < 0x80 {
				b.WriteByte(c)
			} else {
				b.WriteRune(macCE[c-0x80])
			}
		}
		return []byte(b.String()), true
	}
	enc := decoders[name]
	if enc == nil {
		return data, false
	}
	out, err := enc.NewDecoder().Bytes(data)
	if err != nil {
		return data, false
	}
	return bytes.TrimPrefix(out, []byte("\uFEFF")), true
}

// ToUTF8 erkennt den Zeichensatz und wandelt um; name ist das Ergebnis der Erkennung.
func ToUTF8(data []byte) (out []byte, name string, ok bool) {
	name = Detect(data)
	if name == "" && !utf8.Valid(data) {
		return data, "", false
	}
	out, ok = Decode(data, name)
	return out, name, ok
}
