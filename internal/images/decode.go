package images

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"
)

// maxDecode begrenzt den Speicher für ein dekodiertes Bild. Das reicht für 100 Megapixel; was darüber liegt, wird im Original ausgeliefert.
const maxDecode = 400 << 20

var errTooBig = errors.New("Bild hat zu viele Bildpunkte")

// decode liest ein ganzes Bild. Die Abmessungen aus h sind geprüft, bevor ein Dekodierer Speicher anlegt.
func (p *Processor) decode(ctx context.Context, f io.ReadSeeker, path string, h *header, target Size) (*raster, error) {
	if h.cost > maxDecode {
		return nil, errTooBig
	}
	r := bufio.NewReaderSize(f, 64<<10)
	var m image.Image
	var err error
	switch h.mime {
	case mimeJPEG:
		m, err = jpeg.Decode(r)
	case mimePNG:
		m, err = png.Decode(r)
	case mimeWebP:
		m, err = webp.Decode(r)
	case mimeGIF:
		m, err = gif.Decode(r)
	case mimeBMP:
		m, err = bmp.Decode(r)
	case mimeTIFF:
		m, err = tiff.Decode(r)
	case mimeSVG:
		return p.decodeSVG(ctx, f, h, target)
	case mimeAVIF, mimeHEIC:
		return p.ffmpegDecode(ctx, h.raw, nil, "-f", "mov", "-i", "file:"+path)
	default:
		return nil, ErrNoImage
	}
	if err == nil {
		return fromImage(m, h.mime == mimeWebP), nil
	}
	// ffmpeg ist nachsichtiger: abgeschnittene Dateien, arithmetische Kodierung, 12 Bit
	demuxer := map[string]string{mimeJPEG: "jpeg_pipe", mimePNG: "png_pipe", mimeWebP: "webp_pipe", mimeBMP: "bmp_pipe", mimeTIFF: "tiff_pipe"}[h.mime]
	if demuxer == "" {
		return nil, err
	}
	if _, e := f.Seek(0, io.SeekStart); e != nil {
		return nil, e
	}
	// jpeg_pipe und die anderen werten EXIF nicht aus, gedreht wird erst danach
	out, e := p.ffmpegDecode(ctx, h.raw, f, "-noautorotate", "-f", demuxer, "-i", "pipe:0")
	if e != nil {
		return nil, fmt.Errorf("%w (ffmpeg: %w)", err, e)
	}
	return out, nil
}

// fromImage übernimmt ein Bild aus der Go-Bibliothek, möglichst ohne Umrechnung.
func fromImage(m image.Image, studio bool) *raster {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	switch m := m.(type) {
	case *image.Gray:
		return &raster{w: w, h: h, planes: []plane{{pix: m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], w: w, h: h, stride: m.Stride, ch: 1}}}
	case *image.YCbCr:
		return fromYCbCr(m, studio)
	case *image.NYCbCrA:
		base := fromYCbCr(&m.YCbCr, studio)
		out := base.toRGBA()
		for y := range h {
			alpha := m.A[m.AOffset(b.Min.X, b.Min.Y+y):][:w]
			row := out.Pix[y*out.Stride:][:w*4]
			for x, a := range alpha {
				premultiply(row[x*4:x*4+4:x*4+4], a)
			}
		}
		return fromRGBA(out)
	case *image.RGBA:
		return fromRGBA(m)
	case *image.NRGBA:
		// An Ort und Stelle umrechnen; das Bild gehört uns
		for y := range h {
			row := m.Pix[m.PixOffset(b.Min.X, b.Min.Y+y):][:w*4]
			for i := 0; i < len(row); i += 4 {
				premultiply(row[i:i+4:i+4], row[i+3])
			}
		}
		return fromRGBA(&image.RGBA{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect})
	case *image.Paletted:
		var pal [256][4]byte
		for i, c := range m.Palette[:min(len(m.Palette), 256)] {
			r, g, b, a := c.RGBA()
			pal[i] = [4]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8), byte(a >> 8)}
		}
		out := newPlane(w, h, 4)
		for y := range h {
			dst := out.row(y)
			for x, v := range m.Pix[m.PixOffset(b.Min.X, b.Min.Y+y):][:w] {
				copy(dst[x*4:x*4+4], pal[v][:])
			}
		}
		return &raster{w: w, h: h, planes: []plane{out}}
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Rect, m, b.Min, draw.Src)
	return fromRGBA(out)
}

func premultiply(p []byte, a byte) {
	switch a {
	case 255:
	case 0:
		p[0], p[1], p[2] = 0, 0, 0
	default:
		n := uint32(a)
		p[0], p[1], p[2] = byte((uint32(p[0])*n+127)/255), byte((uint32(p[1])*n+127)/255), byte((uint32(p[2])*n+127)/255)
	}
	p[3] = a
}

// WebP speichert Helligkeit in 16–235 und Farbe in 16–240, JPEG und Go rechnen mit 0–255.
var lumaToFull, chromaToFull, lumaToStudio, chromaToStudio = func() (a, b, c, d [256]byte) {
	for i := range 256 {
		v := int32(i)
		a[i] = clamp8(((v-16)*255*2 + 219) / (219 * 2))
		b[i] = clamp8(128 + roundDiv((v-128)*255, 224))
		c[i] = clamp8(16 + (v*219+127)/255)
		d[i] = clamp8(128 + roundDiv((v-128)*224, 255))
	}
	return
}()

func roundDiv(a, b int32) int32 {
	if a < 0 {
		return -((-a + b/2) / b)
	}
	return (a + b/2) / b
}

func fromYCbCr(m *image.YCbCr, studio bool) *raster {
	b := m.Rect
	w, h := b.Dx(), b.Dy()
	cw, ch := w, h
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio422:
		cw = (w + 1) / 2
	case image.YCbCrSubsampleRatio420:
		cw, ch = (w+1)/2, (h+1)/2
	case image.YCbCrSubsampleRatio440:
		ch = (h + 1) / 2
	case image.YCbCrSubsampleRatio411:
		cw = (w + 3) / 4
	case image.YCbCrSubsampleRatio410:
		cw, ch = (w+3)/4, (h+1)/2
	}
	co := m.COffset(b.Min.X, b.Min.Y)
	r := &raster{w: w, h: h, planes: []plane{
		{pix: m.Y[m.YOffset(b.Min.X, b.Min.Y):], w: w, h: h, stride: m.YStride, ch: 1},
		{pix: m.Cb[co:], w: cw, h: ch, stride: m.CStride, ch: 1},
		{pix: m.Cr[co:], w: cw, h: ch, stride: m.CStride, ch: 1},
	}}
	if studio {
		for i := range r.planes {
			t := &chromaToFull
			if i == 0 {
				t = &lumaToFull
			}
			for y := range r.planes[i].h {
				row := r.planes[i].row(y)
				for x, v := range row {
					row[x] = t[v]
				}
			}
		}
	}
	return r
}

func (p *Processor) decodeSVG(ctx context.Context, f io.Reader, h *header, target Size) (*raster, error) {
	b, err := readSVG(f)
	if err != nil {
		return nil, err
	}
	if err := CheckSVG(b); err != nil {
		return nil, err
	}
	// Vektoren gleich in der Zielgröße zeichnen
	if !target.valid() {
		target = h.raw
	}
	if int64(target.Width)*int64(target.Height)*4 > maxDecode {
		return nil, errTooBig
	}
	if p.cfg.RSVG != "" {
		out, err := p.run(ctx, bytes.NewReader(b), int64(target.Width)*int64(target.Height)*5+1<<20, p.cfg.RSVG, "-f", "png", "-w", strconv.Itoa(target.Width), "-h", strconv.Itoa(target.Height))
		if err != nil {
			return nil, err
		}
		m, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			return nil, err
		}
		if s := m.Bounds().Size(); s != image.Pt(target.Width, target.Height) {
			return nil, fmt.Errorf("rsvg-convert liefert %v statt %d×%d", s, target.Width, target.Height)
		}
		return fromImage(m, false), nil
	}
	// Ohne frame_size zerlegt svg_pipe die Datei in Stücke von 4 KiB, die sich einzeln nicht zeichnen lassen
	return p.ffmpegDecode(ctx, target, bytes.NewReader(b), "-f", "svg_pipe", "-frame_size", strconv.Itoa(len(b)+1), "-width", strconv.Itoa(target.Width), "-height", strconv.Itoa(target.Height),
		"-keep_ar", "0", "-i", "pipe:0")
}

// ffmpegDecode lässt ffmpeg ein Einzelbild als RGBA ausgeben. Weichen die Abmessungen von size ab, ist das ein Fehler: ältere Fassungen
// liefern bei HEIC nur eine Kachel des Bildes.
func (p *Processor) ffmpegDecode(ctx context.Context, size Size, in io.Reader, input ...string) (*raster, error) {
	args := append([]string{"-max_pixels", strconv.Itoa(maxDecode / 4)}, input...)
	args = append(args, "-map", "0:v:0", "-frames:v", "1", "-pix_fmt", "rgba", "-c:v", "pam", "-f", "image2pipe", "pipe:1")
	want := int64(size.Width) * int64(size.Height) * 4
	out, err := p.ffmpeg(ctx, in, want+1024, args...)
	if err != nil {
		return nil, err
	}
	head, pix, ok := bytes.Cut(out, []byte("ENDHDR\n"))
	if !ok || !bytes.HasPrefix(head, []byte("P7\n")) {
		return nil, errors.New("ffmpeg liefert kein Bild")
	}
	var w, h int
	for l := range strings.Lines(string(head)) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch n, _ := strconv.Atoi(v); k {
		case "WIDTH":
			w = n
		case "HEIGHT":
			h = n
		}
	}
	if w == size.Height && h == size.Width { // gedrehtes HEIC
		size = Size{w, h}
	}
	if w != size.Width || h != size.Height || int64(len(pix)) != want {
		return nil, fmt.Errorf("ffmpeg liefert %d×%d statt %d×%d", w, h, size.Width, size.Height)
	}
	return fromImage(&image.NRGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}, false), nil
}

const ffmpegTimeout = 30 * time.Second

// ffmpeg startet das Programm mit einer Argumentliste und liefert höchstens limit Bytes seiner Ausgabe.
func (p *Processor) ffmpeg(ctx context.Context, in io.Reader, limit int64, args ...string) ([]byte, error) {
	if p.cfg.FFmpeg == "" {
		return nil, errors.New("ffmpeg ist nicht eingerichtet")
	}
	// Einstellungen für die Eingabe stehen vor -i, deshalb kommt der gemeinsame Teil zuerst
	return p.run(ctx, in, limit, p.cfg.FFmpeg, append([]string{"-hide_banner", "-nostdin", "-v", "error", "-threads", "1", "-protocol_whitelist", "file,pipe"}, args...)...)
}

// run startet ein Programm mit einer Argumentliste; Zeit und Ausgabe sind begrenzt.
func (p *Processor) run(ctx context.Context, in io.Reader, limit int64, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ffmpegTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin = in
	c.Env = append(os.Environ(), "AV_LOG_FORCE_NOCOLOR=1")
	c.WaitDelay = 2 * time.Second
	out, stderr := &limitedBuffer{limit: limit}, &limitedBuffer{limit: 4 << 10, drop: true}
	c.Stdout, c.Stderr = out, stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out.Bytes(), nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int64
	drop  bool // Überschuss verwerfen statt abbrechen
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if rest := b.limit - int64(b.Len()); int64(len(p)) > rest {
		if !b.drop {
			return 0, errors.New("Ausgabe ist zu groß")
		}
		b.Buffer.Write(p[:max(rest, 0)])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// webPSupport fragt einmal nach, ob ffmpeg WebP schreiben kann.
type webPSupport struct {
	once sync.Once
	ok   bool
}

func (p *Processor) canWebP() bool {
	p.webp.once.Do(func() {
		if p.cfg.FFmpeg == "" {
			return
		}
		out, err := p.ffmpeg(context.Background(), nil, 1<<20, "-encoders")
		p.webp.ok = err == nil && bytes.Contains(out, []byte(" libwebp "))
		if !p.webp.ok {
			p.log.Warn("ffmpeg kann kein WebP schreiben, Bilder werden als JPEG oder PNG ausgeliefert", "fehler", err)
		}
	})
	return p.webp.ok
}
