package images

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"io"
	"os"
	"strings"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"
)

// ErrNoImage meldet eine Datei, die kein unterstütztes Bild ist.
var ErrNoImage = errors.New("kein unterstütztes Bild")

const (
	mimeJPEG = "image/jpeg"
	mimePNG  = "image/png"
	mimeWebP = "image/webp"
	mimeGIF  = "image/gif"
	mimeBMP  = "image/bmp"
	mimeTIFF = "image/tiff"
	mimeICO  = "image/x-icon"
	mimeAVIF = "image/avif"
	mimeHEIC = "image/heic"
	mimeSVG  = "image/svg+xml"
)

// header ist, was sich ohne Dekodieren über ein Bild sagen lässt.
type header struct {
	mime        string
	raw         Size // wie gespeichert
	orientation int  // EXIF, 1–8
	cost        int64
	icc         []byte // nur JPEG mit drei Kanälen, ohne sRGB
}

// size sind die Abmessungen in der Lage, in der das Bild zu sehen ist.
func (h *header) size() Size {
	if h.orientation >= 5 {
		return Size{h.raw.Height, h.raw.Width}
	}
	return h.raw
}

// sniff erkennt das Format am Inhalt; Endungen sind Schall und Rauch (.tbn ist JPEG, .jpg oft WebP).
func sniff(b []byte) string {
	has := func(off int, s string) bool { return len(b) >= off+len(s) && string(b[off:off+len(s)]) == s }
	switch {
	case has(0, "\xFF\xD8\xFF"):
		return mimeJPEG
	case has(0, "\x89PNG\r\n\x1a\n"):
		return mimePNG
	case has(0, "RIFF") && has(8, "WEBP"):
		return mimeWebP
	case has(0, "GIF87a"), has(0, "GIF89a"):
		return mimeGIF
	case has(0, "BM") && has(6, "\x00\x00\x00\x00"):
		return mimeBMP
	case has(4, "ftypavif"), has(4, "ftypavis"):
		return mimeAVIF
	case has(4, "ftyphei"), has(4, "ftyphev"), has(4, "ftypmif1"):
		return mimeHEIC
	case has(0, "II*\x00"), has(0, "MM\x00*"):
		return mimeTIFF
	case has(0, "\x00\x00\x01\x00"):
		return mimeICO
	}
	if isSVG(b) {
		return mimeSVG
	}
	return ""
}

const sniffLen = 4096

// Sniff erkennt am Anfang einer Datei (am besten 4 KiB) den MIME-Typ und die passende Endung; leer = kein unterstütztes Bild.
func Sniff(b []byte) (mime, ext string) {
	mime = sniff(b)
	if mime == mimeHEIC {
		return mime, ".heic"
	}
	return mime, extensions[mime]
}

// sniffFile liest den Anfang und stellt die Datei wieder auf null.
func sniffFile(f io.ReadSeeker) (string, error) {
	b := make([]byte, sniffLen)
	n, err := io.ReadFull(f, b)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return sniff(b[:n]), nil
}

func openRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("%s: %w", path, ErrNoImage)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

// Dimensions liest die Abmessungen eines Bildes, so wie es zu sehen ist (nach EXIF-Ausrichtung).
func Dimensions(path string) (Size, error) {
	f, _, err := openRegular(path)
	if err != nil {
		return Size{}, err
	}
	defer f.Close()
	h, err := readHeader(f)
	if err != nil {
		return Size{}, fmt.Errorf("%s: %w", path, err)
	}
	return h.size(), nil
}

// readHeader liest Format, Abmessungen und Ausrichtung; die Datei steht danach wieder am Anfang.
func readHeader(f io.ReadSeeker) (*header, error) {
	mime, err := sniffFile(f)
	if err != nil {
		return nil, err
	}
	h := &header{mime: mime, orientation: 1}
	var c image.Config
	perPixel := int64(4)
	r := bufio.NewReader(f)
	switch mime {
	case mimeJPEG:
		err = h.readJPEG(r)
	case mimePNG:
		c, err = png.DecodeConfig(r)
		perPixel = 8 // schlimmstenfalls 16 Bit je Kanal
	case mimeWebP:
		c, err = webp.DecodeConfig(r)
	case mimeGIF:
		c, err = gif.DecodeConfig(r)
	case mimeBMP:
		c, err = bmp.DecodeConfig(r)
	case mimeTIFF:
		c, err = tiff.DecodeConfig(r)
		perPixel = 8
	case mimeAVIF, mimeHEIC:
		h.raw, err = readISPE(r)
	case mimeSVG:
		h.raw, err = svgSize(r)
	default:
		return nil, ErrNoImage
	}
	if err != nil {
		return nil, err
	}
	if c.Width != 0 || c.Height != 0 {
		h.raw = Size{c.Width, c.Height}
	}
	if !h.raw.valid() || h.raw.Width > 1<<20 || h.raw.Height > 1<<20 {
		return nil, fmt.Errorf("unbrauchbare Abmessungen %d×%d", h.raw.Width, h.raw.Height)
	}
	if h.cost == 0 {
		h.cost = int64(h.raw.Width) * int64(h.raw.Height) * perPixel
	}
	_, err = f.Seek(0, io.SeekStart)
	return h, err
}

const maxJPEGHeader = 32 << 20

// readJPEG läuft über die Segmente bis zu den Abmessungen (SOF) und sammelt Ausrichtung und Farbprofil ein.
func (h *header) readJPEG(r *bufio.Reader) error {
	bad := errors.New("JPEG-Kopf ist fehlerhaft")
	if _, err := r.Discard(2); err != nil {
		return err
	}
	var icc [][]byte
	for read := 0; read < maxJPEGHeader; {
		// Zwischen Segmenten dürfen Füllbytes stehen
		c, err := r.ReadByte()
		if err != nil {
			return err
		}
		if read++; c != 0xFF {
			continue
		}
		for c == 0xFF {
			if c, err = r.ReadByte(); err != nil {
				return err
			}
			read++
		}
		if c == 0 || c == 1 || c >= 0xD0 && c <= 0xD8 {
			continue
		}
		if c == 0xD9 || c == 0xDA {
			return bad
		}
		var l [2]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint16(l[:])) - 2
		if n < 0 {
			return bad
		}
		read += n + 2
		sof := c >= 0xC0 && c <= 0xCF && c != 0xC4 && c != 0xC8 && c != 0xCC
		if !sof && c != 0xE1 && c != 0xE2 {
			if _, err := r.Discard(n); err != nil {
				return err
			}
			continue
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		switch {
		case c == 0xE1 && bytes.HasPrefix(b, []byte("Exif\x00\x00")):
			if o := exifOrientation(b[6:]); o != 0 {
				h.orientation = o
			}
		case c == 0xE2 && bytes.HasPrefix(b, []byte("ICC_PROFILE\x00")) && len(b) > 14:
			icc = append(icc, b)
		case sof:
			if len(b) < 6 || len(b) < 6+3*int(b[5]) {
				return bad
			}
			h.raw = Size{int(binary.BigEndian.Uint16(b[3:])), int(binary.BigEndian.Uint16(b[1:]))}
			comps := int(b[5])
			// Speicherbedarf beim Dekodieren: alle Kanäle in ihrer Auflösung, bei progressiven Bildern dazu die Koeffizienten
			var part, most int64
			for i := range comps {
				s := b[6+3*i+1]
				part += int64(s>>4) * int64(s&15)
				most = max(most, int64(s>>4)*int64(s&15))
			}
			h.cost = int64(h.raw.Width) * int64(h.raw.Height) * part / max(most, 1)
			if c != 0xC0 && c != 0xC1 {
				h.cost *= 5
			}
			h.cost = max(h.cost, 1)
			if comps == 3 {
				h.icc = joinICC(icc)
			}
			return nil
		}
	}
	return bad
}

// joinICC fügt ein Farbprofil zusammen; sRGB ist die Vorgabe und braucht keines.
func joinICC(parts [][]byte) []byte {
	if len(parts) == 0 || len(parts) != int(parts[0][13]) {
		return nil
	}
	sorted := make([][]byte, len(parts)+1)
	size := 0
	for _, p := range parts {
		n := int(p[12])
		if n < 1 || n > len(parts) || sorted[n] != nil {
			return nil
		}
		sorted[n] = p[14:]
		size += len(p) - 14
	}
	b := bytes.Join(sorted[1:], nil)
	if size < 128 || size > 1<<20 || string(b[16:20]) != "RGB " || bytes.Contains(b, []byte("sRGB")) || bytes.Contains(b, []byte("s\x00R\x00G\x00B")) {
		return nil
	}
	return b
}

// exifOrientation liest den Eintrag 0x0112 aus dem ersten Verzeichnis; 0 = nicht vorhanden.
func exifOrientation(b []byte) int {
	if len(b) < 8 {
		return 0
	}
	var o binary.ByteOrder
	switch string(b[:4]) {
	case "II*\x00":
		o = binary.LittleEndian
	case "MM\x00*":
		o = binary.BigEndian
	default:
		return 0
	}
	off := int64(o.Uint32(b[4:]))
	if off+2 > int64(len(b)) {
		return 0
	}
	n := int(o.Uint16(b[off:]))
	for i := range n {
		e := off + 2 + int64(i)*12
		if e+12 > int64(len(b)) {
			return 0
		}
		if o.Uint16(b[e:]) == 0x0112 {
			if v := int(o.Uint16(b[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 0
		}
	}
	return 0
}

// readISPE sucht in einer AVIF-/HEIC-Datei die größte Angabe „ispe“ (Image Spatial Extents). Einzelne Kacheln sind kleiner als das Bild.
func readISPE(r io.Reader) (Size, error) {
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return Size{}, err
	}
	var s Size
	for {
		i := bytes.Index(b, []byte("ispe"))
		if i < 0 || len(b) < i+16 {
			break
		}
		w, h := binary.BigEndian.Uint32(b[i+8:]), binary.BigEndian.Uint32(b[i+12:])
		if w < 1<<16 && h < 1<<16 && int(w)*int(h) > s.Width*s.Height {
			s = Size{int(w), int(h)}
		}
		b = b[i+4:]
	}
	if !s.valid() {
		return s, errors.New("Abmessungen fehlen")
	}
	return s, nil
}

// extensions nennt die Endungen zu den MIME-Typen, die sich hochladen lassen.
var extensions = map[string]string{
	"image/apng": ".apng", mimeAVIF: ".avif", mimeBMP: ".bmp", mimeGIF: ".gif", mimeICO: ".ico", "image/vnd.microsoft.icon": ".ico",
	mimeJPEG: ".jpg", "image/jpg": ".jpg", mimePNG: ".png", "image/x-png": ".png", mimeSVG: ".svg", mimeTIFF: ".tiff", mimeWebP: ".webp",
}

// ExtensionFromContentType liefert die Dateiendung zu einem Content-Type; leer, wenn es kein Bild ist.
func ExtensionFromContentType(contentType string) string {
	t, _, _ := strings.Cut(contentType, ";")
	return extensions[strings.ToLower(strings.TrimSpace(t))]
}
