package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	xdraw "golang.org/x/image/draw"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var ffmpegPath = func() string { p, _ := exec.LookPath("ffmpeg"); return p }()

func processor(t testing.TB, ffmpeg bool) *Processor {
	c := Config{CacheDir: t.TempDir()}
	if ffmpeg {
		if ffmpegPath == "" {
			t.Skip("ffmpeg fehlt")
		}
		c.FFmpeg = ffmpegPath
	}
	return New(c)
}

// photo ist ein Testbild mit Verläufen, Kanten und Körnung.
func photo(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(1)
	for y := range h {
		for x := range w {
			seed = seed*1664525 + 1013904223
			n := float64(seed>>28) - 8
			v := 120 + 60*math.Sin(float64(x)/float64(w)*9) + 40*math.Cos(float64(y)/float64(h)*7+float64(x)/float64(w)*3) + n
			c := color.RGBA{clamp8(int32(v)), clamp8(int32(v*.7 + 40)), clamp8(int32(220 - v)), 255}
			if (x*8/w+y*12/h)%5 == 0 {
				c.R, c.B = 230, 30
			}
			m.SetRGBA(x, y, c)
		}
	}
	return m
}

func write(t testing.TB, name string, m image.Image) string {
	t.Helper()
	var b bytes.Buffer
	var err error
	if strings.HasSuffix(name, ".png") {
		err = png.Encode(&b, m)
	} else {
		err = jpeg.Encode(&b, m, &jpeg.Options{Quality: 92})
	}
	if err != nil {
		t.Fatal(err)
	}
	return writeBytes(t, name, b.Bytes())
}

func writeBytes(t testing.TB, name string, b []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// quadrants: rot, grün / blau, weiß.
func quadrants(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i, c := range []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}} {
		x, y := i%2*w/2, i/2*h/2
		draw.Draw(m, image.Rect(x, y, x+w/2, y+h/2), image.NewUniform(c), image.Point{}, draw.Src)
	}
	return m
}

func layout(m image.Image) string {
	b := m.Bounds()
	s := ""
	for i := range 4 {
		r, g, bl, a := m.At(b.Min.X+b.Dx()/4+i%2*b.Dx()/2, b.Min.Y+b.Dy()/4+i/2*b.Dy()/2).RGBA()
		switch hi := func(v uint32) bool { return v > 0xC000 }; {
		case a < 0x4000:
			s += "-"
		case hi(r) && hi(g) && hi(bl):
			s += "W"
		case hi(r):
			s += "R"
		case hi(g):
			s += "G"
		case hi(bl):
			s += "B"
		default:
			s += "?"
		}
	}
	return s
}

func all() []dto.ImageFormat {
	return []dto.ImageFormat{dto.ImageFormatWebp, dto.ImageFormatJpg, dto.ImageFormatPng}
}

func plain() []dto.ImageFormat { return all()[1:] }

func process(t testing.TB, p *Processor, q Request) (*Result, image.Image) {
	t.Helper()
	r, err := p.Process(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var f io.ReadSeeker = bytes.NewReader(r.Data)
	if r.Path != "" {
		o, err := os.Open(r.Path)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		f = o
	}
	if r.ContentType == mimeSVG {
		return r, nil
	}
	h, err := readHeader(f)
	if err != nil {
		t.Fatal(err)
	}
	ra, err := p.decode(context.Background(), f, r.Path, h, Size{})
	if err != nil {
		t.Fatal(err)
	}
	return r, ra.toRGBA()
}

func check[T comparable](t testing.TB, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v statt %v", what, got, want)
	}
}

// Portiert aus ImageHelperTests und DrawingUtilsTests.
func TestNewSize(t *testing.T) {
	t.Parallel()
	src := Size{600, 336}
	i := func(v int) *int { return &v }
	for _, c := range []struct {
		name string
		o    Options
		want Size
	}{
		{"fest, größer als die Vorlage", Options{Width: i(23100), Height: i(23100)}, Size{336, 336}},
		{"breiter als die Vorlage", Options{Width: i(10000)}, Size{600, 336}},
		{"füllen, größer als die Vorlage", Options{FillWidth: i(23100), FillHeight: i(23100)}, Size{600, 336}},
		{"kleiner", Options{MaxWidth: i(300)}, Size{300, 168}},
		{"ohne Angabe", Options{}, src},
		{"füllen", Options{FillWidth: i(100), FillHeight: i(100)}, Size{179, 100}},
		{"füllen, nur Höhe", Options{FillHeight: i(168)}, Size{300, 168}},
		{"beide Grenzen", Options{MaxWidth: i(300), MaxHeight: i(100)}, Size{179, 100}},
		{"unsinnig klein", Options{Width: i(1)}, Size{1, 1}},
		{"negativ", Options{Width: i(-5), MaxHeight: i(-1)}, src},
	} {
		check(t, c.name, c.o.newSize(src), c.want)
	}
	for _, c := range [][6]int{
		{600, 336, 1920, 1080, 600, 336}, {1920, 1080, 1920, 1080, 1920, 1080}, {23100, 23100, 1920, 1080, 1080, 1080}, {3840, 2160, 1920, 1080, 1920, 1080},
		{1200, 400, 600, 336, 600, 200}, {10000, 1, 100, 100, 100, 1}, {600, 336, 0, 0, 600, 336}, {0, 0, 1920, 1080, 0, 0},
	} {
		check(t, fmt.Sprint(c), scaleDownToFit(Size{c[0], c[1]}, Size{c[2], c[3]}), Size{c[4], c[5]})
	}
}

// Portiert aus ImageControllerTests.
func TestExtensionFromContentType(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"image/apng": ".apng", "image/avif": ".avif", "image/bmp": ".bmp", "image/gif": ".gif", "image/x-icon": ".ico", "image/jpeg": ".jpg", "image/png": ".png",
		"image/png; charset=utf-8": ".png", "image/svg+xml": ".svg", "image/tiff": ".tiff", "image/webp": ".webp", "": "", "text/html": "",
	} {
		check(t, in, ExtensionFromContentType(in), want)
	}
}

func TestSniff(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"\xFF\xD8\xFF\xE0": ".jpg", "\x89PNG\r\n\x1a\n0": ".png", "GIF89a": ".gif", "RIFF0000WEBPVP8 ": ".webp", "\x00\x00\x00\x20ftypavif": ".avif",
		"\uFEFF<?xml version='1.0'?><!-- x -->\n<svg\nxmlns='x'>": ".svg", "<svg>": ".svg", "<svg:svg>": ".svg", "<html><svg>": "", "<!DOCTYPE html><html><svg>": "",
		"text <svg>": "", "": "", "<": "", "<!--": "", "<?xml": "", "#EXTM3U": "", "BM wichtige Notizen, kein Bild": "",
	} {
		_, got := Sniff([]byte(in))
		check(t, in, got, want)
	}
}

func TestResampleQuality(t *testing.T) {
	t.Parallel()
	// Eine Fläche bleibt genau gleich hell, in jeder Größe
	for _, v := range []uint8{0, 1, 127, 128, 254, 255} {
		p := newPlane(331, 173, 1)
		for i := range p.pix {
			p.pix[i] = v
		}
		for _, s := range []Size{{100, 52}, {31, 7}, {1, 1}, {331, 173}, {500, 300}} {
			for i, g := range resample(p, window{0, 0, 331, 173}, s.Width, s.Height, float64(s.Width), float64(s.Height)).pix {
				if g != v {
					t.Fatalf("%d wird bei %v an Stelle %d zu %d", v, s, i, g)
				}
			}
		}
	}
	// Gegen den langsamen CatmullRom aus x/image: ohne Blockbildung gleich, mit ihr kaum zu unterscheiden
	src := photo(800, 1200)
	for _, c := range []struct {
		s    Size
		want float64
	}{{Size{400, 600}, 48}, {Size{300, 450}, 48}, {Size{160, 240}, 38}, {Size{80, 120}, 36}} {
		want := image.NewRGBA(image.Rect(0, 0, c.s.Width, c.s.Height))
		xdraw.CatmullRom.Scale(want, want.Rect, src, src.Rect, draw.Src, nil)
		got := fromRGBA(src).scale(c.s.Width, c.s.Height, nil).toRGBA()
		if q := psnr(got, want); q < c.want {
			t.Errorf("%v: %.1f dB statt mindestens %.0f", c.s, q, c.want)
		}
	}
}

func psnr(a, b *image.RGBA) float64 {
	var sum float64
	for i := range a.Pix {
		d := float64(a.Pix[i]) - float64(b.Pix[i])
		sum += d * d
	}
	return 10 * math.Log10(255*255*float64(len(a.Pix))/max(sum, 1e-9))
}

func TestPlanarMatchesRGBA(t *testing.T) {
	t.Parallel()
	// Der Weg über die Ebenen darf Farben weder ändern noch verschieben, auch nicht bei ungeraden Maßen
	for _, s := range []Size{{801, 1201}, {800, 1200}} {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, photo(s.Width, s.Height), &jpeg.Options{Quality: 98}); err != nil {
			t.Fatal(err)
		}
		m, err := jpeg.Decode(&b)
		if err != nil {
			t.Fatal(err)
		}
		r := fromImage(m, false)
		if q := psnr(r.scale(267, 401, nil).toRGBA(), fromRGBA(r.toRGBA()).scale(267, 401, nil).toRGBA()); q < 34 {
			t.Errorf("%v: %.1f dB", s, q)
		}
	}
}

func withEXIF(t testing.TB, m image.Image, orientation byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	app := []byte("Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	app[6+8+2+9] = orientation
	out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1}, binary.BigEndian.AppendUint16(nil, uint16(len(app)+2))...)
	return append(append(out, app...), b.Bytes()[2:]...)
}

func TestOrientation(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	// Gespeichert liegt RG/BW; so muss es nach der Drehung aussehen
	for o, want := range map[byte]string{1: "RGBW", 2: "GRWB", 3: "WBGR", 4: "BWRG", 5: "RBGW", 6: "BRWG", 7: "WGBR", 8: "GWRB"} {
		path := writeBytes(t, "a.jpg", withEXIF(t, quadrants(160, 80), o))
		size := Size{160, 80}
		if o >= 5 {
			size = Size{80, 160}
		}
		got, err := Dimensions(path)
		if err != nil {
			t.Fatal(err)
		}
		check(t, "Maße", got, size)
		_, m := process(t, p, Request{Path: path, Options: Options{Formats: plain()}})
		check(t, fmt.Sprintf("Lage %d", o), layout(m), want)
		check(t, "Größe", m.Bounds().Size(), image.Pt(size.Width, size.Height))
		_, m = process(t, p, Request{Path: path, Options: Options{MaxWidth: dto.P(40), Formats: plain()}})
		check(t, fmt.Sprintf("Lage %d, verkleinert", o), layout(m), want)
		check(t, "Breite", m.Bounds().Dx(), 40)
	}
	// Ausschnitte beziehen sich auf das sichtbare Bild
	for o := range byte(8) {
		path := writeBytes(t, "a.jpg", withEXIF(t, quadrants(160, 80), o+1))
		full, err := p.load(context.Background(), path, func(s Size) (Size, *window) { return s, nil })
		if err != nil {
			t.Fatal(err)
		}
		part, err := p.load(context.Background(), path, func(s Size) (Size, *window) {
			return Size{20, 20}, &window{float64(s.Width) * .55, float64(s.Height) * .05, float64(s.Width) * .4, float64(s.Height) * .4}
		})
		if err != nil {
			t.Fatal(err)
		}
		want := string(layout(full.toRGBA())[1])
		check(t, fmt.Sprintf("Ausschnitt bei Lage %d", o+1), layout(part.toRGBA()), strings.Repeat(want, 4))
	}
}

func TestProcess(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	jpg := write(t, "poster.jpg", photo(200, 300))
	r, _ := process(t, p, Request{Path: jpg, Options: Options{Formats: plain()}})
	check(t, "ohne Wünsche das Original", r.Path, jpg)
	r, _ = process(t, p, Request{Path: jpg, Options: Options{MaxWidth: dto.P(400), FillWidth: dto.P(200), Quality: dto.P(90), Formats: plain()}})
	check(t, "passt schon", r.Path, jpg)
	r, _ = process(t, p, Request{Path: jpg, Options: Options{Quality: dto.P(50), Formats: plain()}})
	check(t, "geringere Güte", r.Path == jpg, false)
	r, m := process(t, p, Request{Path: jpg, Options: Options{FillWidth: dto.P(100), Formats: plain()}})
	check(t, "Format", r.ContentType, mimeJPEG)
	check(t, "Größe", m.Bounds().Size(), image.Pt(100, 150))
	again, _ := process(t, p, Request{Path: jpg, Options: Options{MaxWidth: dto.P(100), Formats: plain()}})
	check(t, "gleiches Ergebnis, gleiche Datei", again.Path, r.Path)

	// Sind Maße und Änderungszeit bekannt, reicht der Zwischenspeicher ohne die Vorlage
	st, _ := os.Stat(jpg)
	known := Request{Path: jpg, Modified: st.ModTime(), Source: Size{200, 300}, Options: Options{MaxWidth: dto.P(100), Formats: plain()}}
	r1, _ := process(t, p, known)
	if err := os.Remove(jpg); err != nil {
		t.Fatal(err)
	}
	r2, _ := process(t, p, known)
	check(t, "ohne Vorlage", r2.Path, r1.Path)
	known.MaxWidth = dto.P(50)
	if _, err := p.Process(context.Background(), known); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fehlende Vorlage: %v", err)
	}

	// Durchsichtig bleibt PNG, deckendes PNG wird JPEG
	logo := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	draw.Draw(logo, image.Rect(0, 0, 50, 100), image.NewUniform(color.NRGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	trans := write(t, "logo.png", logo)
	r, m = process(t, p, Request{Path: trans, Options: Options{Width: dto.P(50), Formats: plain()}})
	check(t, "durchsichtig", r.ContentType+" "+layout(m), mimePNG+" R-R-")
	r, _ = process(t, p, Request{Path: write(t, "poster.png", photo(100, 100)), Options: Options{Width: dto.P(50), Formats: plain()}})
	check(t, "deckend", r.ContentType, mimeJPEG)
	r, m = process(t, p, Request{Path: trans, Options: Options{BackgroundColor: "#00ff00", Formats: plain()}})
	check(t, "Hintergrund", r.ContentType+" "+layout(m), mimeJPEG+" RGRG")
	r, _ = process(t, p, Request{Path: trans, Options: Options{Formats: []dto.ImageFormat{dto.ImageFormatPng}, Width: dto.P(50)}})
	check(t, "PNG verlangt", r.ContentType, mimePNG)

	// Endung täuscht
	tbn := write(t, "folder.tbn", photo(60, 60))
	r, _ = process(t, p, Request{Path: tbn, Options: Options{Formats: plain()}})
	check(t, "tbn", r.ContentType, mimeJPEG)
	if _, err := p.Process(context.Background(), Request{Path: writeBytes(t, "x.jpg", []byte("root:x:0:0")), Options: Options{Formats: plain()}}); !errors.Is(err, ErrNoImage) {
		t.Errorf("Textdatei als Bild: %v", err)
	}
	if _, err := p.Process(context.Background(), Request{Path: t.TempDir(), Options: Options{Formats: plain()}}); err == nil {
		t.Error("Ordner als Bild")
	}
}

func TestEffects(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	path := write(t, "a.png", func() image.Image {
		m := image.NewRGBA(image.Rect(0, 0, 200, 300))
		draw.Draw(m, m.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
		return m
	}())
	png := []dto.ImageFormat{dto.ImageFormatPng}
	at := func(o Options, x, y int) color.RGBA {
		o.Formats = png
		_, m := process(t, p, Request{Path: path, Options: o})
		return m.(*image.RGBA).RGBAAt(x, y)
	}
	check(t, "Vordergrund", at(Options{ForegroundLayer: ".6"}, 5, 5), color.RGBA{153, 153, 153, 255})
	check(t, "Vordergrund, Vorgabe", at(Options{ForegroundLayer: "x"}, 5, 5), color.RGBA{102, 102, 102, 255})
	check(t, "Fortschritt links", at(Options{PercentPlayed: dto.P(50.)}, 10, 295), accent)
	check(t, "Fortschritt rechts", at(Options{PercentPlayed: dto.P(50.)}, 150, 295), color.RGBA{102, 102, 102, 255})
	check(t, "ungesehen", at(Options{UnplayedCount: dto.P(7)}, 200-38-16, 38), color.RGBA{51, 182, 227, 255})
	check(t, "Balken verdrängt Zahl", at(Options{UnplayedCount: dto.P(7), PercentPlayed: dto.P(1.)}, 200-38-16, 38), color.RGBA{255, 255, 255, 255})
	check(t, "fertig gesehen", at(Options{PercentPlayed: dto.P(100.)}, 10, 295), color.RGBA{255, 255, 255, 255})

	for in, want := range map[string]color.RGBA{
		"#fff": {255, 255, 255, 255}, "f00": {255, 0, 0, 255}, "#8000ff00": {0, 128, 0, 128}, "00a4dc": accent, "": {}, "rot": {}, "#12345": {},
	} {
		check(t, "Farbe "+in, parseColor(in), want)
	}

	// Unschärfe: Kante wird weich, Helligkeit bleibt
	m := quadrants(100, 100)
	blur(m, 10)
	if c := m.RGBAAt(50, 10); c.R < 100 || c.R > 155 || c.G < 100 || c.G > 155 {
		t.Errorf("Kante: %v", c)
	}
	check(t, "Ecke", m.RGBAAt(0, 0), color.RGBA{255, 0, 0, 255})
	blur(image.NewRGBA(image.Rect(0, 0, 3, 2)), 100) // größer als das Bild
}

// Sinngemäß aus tests/Jellyfin.Server.Integration.Tests/ImageProcessorTests.cs.
func TestCacheKeys(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	path := write(t, "a.jpg", photo(100, 150))
	seen := map[string]int{}
	for i, o := range []Options{
		{Width: dto.P(50)}, {Width: dto.P(51)}, {Width: dto.P(50), Quality: dto.P(80)}, {Width: dto.P(50), PercentPlayed: dto.P(1.)}, {Width: dto.P(50), PercentPlayed: dto.P(12.5)},
		{Width: dto.P(50), PercentPlayed: dto.P(75.5)}, {Width: dto.P(50), UnplayedCount: dto.P(1)}, {Width: dto.P(50), UnplayedCount: dto.P(2)}, {Width: dto.P(50), Blur: dto.P(2)},
		{Width: dto.P(50), BackgroundColor: "000"}, {Width: dto.P(50), ForegroundLayer: ".5"},
	} {
		o.Formats = plain()
		r, _ := process(t, p, Request{Path: path, Options: o})
		if r.Path == "" {
			r.Path = string(r.Data)
		}
		if j, ok := seen[r.Path]; ok {
			t.Errorf("Anfragen %d und %d teilen sich ein Bild", i, j)
		}
		seen[r.Path] = i
	}
	// Neue Vorlage, neue Datei
	r, _ := process(t, p, Request{Path: path, Options: Options{Width: dto.P(50), Formats: plain()}})
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, past, past)
	r2, _ := process(t, p, Request{Path: path, Options: Options{Width: dto.P(50), Formats: plain()}})
	check(t, "geänderte Vorlage", r.Path == r2.Path, false)
	// 0001-01-01 zählt null Ticks, Unix-Beginn 621355968000000000
	check(t, "Kennzeichen", CacheTag("/a", dto.At(time.Unix(0, 100))), dto.MD5ID("/a621355968000000001").String())
}

func hugePNG() []byte {
	b := []byte("\x89PNG\r\n\x1a\n")
	head := binary.BigEndian.AppendUint32([]byte("IHDR"), 60000)
	head = append(binary.BigEndian.AppendUint32(head, 60000), 8, 2, 0, 0, 0)
	b = append(append(binary.BigEndian.AppendUint32(b, 13), head...), 0, 0, 0, 0)
	binary.BigEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(head))
	return b
}

func TestBrokenImages(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	good, _ := os.ReadFile(write(t, "a.jpg", photo(400, 600)))
	small := Options{Width: dto.P(50), Formats: plain()}
	for name, b := range map[string][]byte{"bombe.png": hugePNG(), "halb.jpg": good[:len(good)/2], "nur kopf.jpg": good[:300], "leer.webp": []byte("RIFF\x00\x00\x00\x00WEBP")} {
		path := writeBytes(t, name, b)
		start := time.Now()
		r, err := p.Process(context.Background(), Request{Path: path, Options: small})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		check(t, name, r.Path, path) // wie im Original: lieber das Original als nichts
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: %v", name, d)
		}
	}
	if _, err := p.BlurHash(context.Background(), writeBytes(t, "bombe.png", hugePNG())); !errors.Is(err, errTooBig) {
		t.Errorf("Bombe: %v", err)
	}
	// Mit ffmpeg wird auch ein abgeschnittenes Bild noch klein
	if ffmpegPath != "" {
		q := processor(t, true)
		r, m := process(t, q, Request{Path: writeBytes(t, "halb.jpg", good[:len(good)*3/4]), Options: small})
		check(t, "abgeschnitten", r.ContentType+fmt.Sprint(m.Bounds().Size()), mimeJPEG+"(50,75)")
	}
}

func TestFFmpegFormats(t *testing.T) {
	t.Parallel()
	p := processor(t, true)
	if !p.canWebP() {
		t.Fatal("ffmpeg ohne libwebp")
	}
	q := write(t, "a.png", quadrants(400, 200))
	r, m := process(t, p, Request{Path: q, Options: Options{Width: dto.P(200), Quality: dto.P(90), Formats: all()}})
	check(t, "WebP", r.ContentType+" "+layout(m), mimeWebP+" RGBW")
	check(t, "Größe", m.Bounds().Size(), image.Pt(200, 100))
	r, m = process(t, p, Request{Path: write(t, "a.jpg", quadrants(401, 201)), Options: Options{MaxWidth: dto.P(201), Formats: all()}})
	check(t, "WebP aus JPEG", r.ContentType+" "+layout(m), mimeWebP+" RGBW")
	if c := m.(*image.RGBA).RGBAAt(150, 75); min(c.R, c.G, c.B) < 253 {
		t.Errorf("Weiß wird zu %v", c) // Wertebereich 16–235 gegen 0–255
	}

	logo := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	draw.Draw(logo, image.Rect(0, 0, 50, 100), image.NewUniform(color.NRGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	r, m = process(t, p, Request{Path: write(t, "logo.png", logo), Options: Options{Width: dto.P(50), Formats: all()}})
	check(t, "WebP, durchsichtig", r.ContentType+" "+layout(m), mimeWebP+" R-R-")
	gray := image.NewGray(image.Rect(0, 0, 100, 100))
	draw.Draw(gray, gray.Rect, image.White, image.Point{}, draw.Src)
	r, m = process(t, p, Request{Path: write(t, "grau.jpg", gray), Options: Options{Width: dto.P(51), Formats: all()}})
	check(t, "WebP, grau", r.ContentType+" "+layout(m), mimeWebP+" WWWW")

	pj := New(Config{CacheDir: t.TempDir(), FFmpeg: ffmpegPath, PreferJPEG: true})
	r, _ = process(t, pj, Request{Path: q, Options: Options{Width: dto.P(200), Formats: all()}})
	check(t, "PreferJPEG", r.ContentType, mimeJPEG)
	r, _ = process(t, pj, Request{Path: q, Options: Options{Width: dto.P(200), Formats: all()[:1]}})
	check(t, "PreferJPEG, WebP verlangt", r.ContentType, mimeWebP)

	// AVIF, falls dieses ffmpeg es schreiben kann
	avif := filepath.Join(t.TempDir(), "a.avif")
	if out, err := exec.Command(ffmpegPath, "-v", "error", "-i", q, "-c:v", "libaom-av1", "-still-picture", "1", "-cpu-used", "8", "-crf", "20", avif).CombinedOutput(); err != nil {
		t.Logf("AVIF übersprungen: %v %s", err, out)
	} else {
		r, m = process(t, p, Request{Path: avif, Options: Options{Width: dto.P(100), Formats: plain()}})
		check(t, "AVIF", r.ContentType+" "+layout(m), mimeJPEG+" RGBW")
		s, err := Dimensions(avif)
		check(t, "AVIF-Maße", fmt.Sprint(s, err), "{400 200} <nil>")
	}

	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100"><rect width="100" height="50" fill="#f00"/><rect x="100" width="100" height="50" fill="#0f0"/><rect y="50" width="100" height="50" fill="#00f"/></svg>`
	path := writeBytes(t, "a.svg", []byte(svg))
	rsvg, err := exec.LookPath("rsvg-convert")
	if err != nil {
		t.Fatal(err)
	}
	withRSVG := New(Config{CacheDir: t.TempDir(), RSVG: rsvg})
	ways := []*Processor{withRSVG}
	if out, _ := exec.Command(ffmpegPath, "-v", "error", "-decoders").Output(); bytes.Contains(out, []byte("librsvg")) {
		ways = append(ways, p)
	}
	for _, p := range ways {
		r, m = process(t, p, Request{Path: path, Options: Options{Width: dto.P(100), Formats: plain()}})
		check(t, "SVG", r.ContentType+" "+layout(m), mimePNG+" RGB-")
		check(t, "SVG-Größe", m.Bounds().Size(), image.Pt(100, 50))
		long := writeBytes(t, "lang.svg", []byte(strings.Replace(svg, "<rect", "<!--"+strings.Repeat("x", 20000)+"--><rect", 1)))
		r, m = process(t, p, Request{Path: long, Options: Options{Width: dto.P(100), Formats: plain()}})
		check(t, "langes SVG", r.ContentType+" "+layout(m), mimePNG+" RGB-")
	}
	r, m = process(t, withRSVG, Request{Path: path, Options: Options{Width: dto.P(400), Height: dto.P(50), Formats: plain()}})
	check(t, "SVG gestreckt", layout(m), "RGB-")
	evil := writeBytes(t, "b.svg", []byte(strings.Replace(svg, "<rect", `<image href="file:///etc/passwd"/><rect`, 1)))
	r, _ = process(t, p, Request{Path: evil, Options: Options{Width: dto.P(100), Formats: plain()}})
	check(t, "SVG mit Verweis wird nicht gezeichnet", r.Path, evil)
}

func TestICC(t *testing.T) {
	t.Parallel()
	profile := make([]byte, 70000)
	copy(profile[16:], "RGB ")
	copy(profile[200:], "Display P3")
	b, err := encodeJPEG(fromRGBA(photo(100, 100)), 90, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := jpeg.Decode(bytes.NewReader(b))
	if b, err = encodeJPEG(fromImage(m, false), 90, profile); err != nil {
		t.Fatal(err)
	}
	h, err := readHeader(bytes.NewReader(b))
	if err != nil || !bytes.Equal(h.icc, profile) {
		t.Fatalf("Farbprofil geht verloren: %v", err)
	}
	r, _ := process(t, processor(t, false), Request{Path: writeBytes(t, "p3.jpg", b), Options: Options{Width: dto.P(50), Formats: all()}})
	out, _ := os.ReadFile(r.Path)
	check(t, "Profil im kleinen Bild", bytes.Contains(out, []byte("Display P3")), true)
}

func TestSharing(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	var runs atomic.Int32
	release := make(chan struct{})
	work := func(ctx context.Context) ([]byte, error) {
		runs.Add(1)
		select {
		case <-release:
			return []byte("fertig"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	waiting := func(n int) {
		for range 1000 {
			p.mu.Lock()
			f := p.flights["a"]
			ok := f != nil && f.waiting == n || f == nil && n == 0
			p.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("es warten nicht %d", n)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if b, err := p.share(context.Background(), "a", work); err != nil || string(b) != "fertig" {
				t.Errorf("%s, %v", b, err)
			}
		})
	}
	waiting(20)
	close(release)
	wg.Wait()
	check(t, "Läufe", runs.Load(), 1)

	// Gehen alle, bricht die Arbeit ab
	release = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	for range 2 {
		wg.Go(func() {
			_, err := p.share(ctx, "a", func(c context.Context) ([]byte, error) { _, err := work(c); stopped <- err; return nil, err })
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		})
	}
	waiting(2)
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	wg.Wait()
	waiting(0)
	if _, err := p.share(context.Background(), "b", func(context.Context) ([]byte, error) { panic("kaputt") }); err == nil {
		t.Error("Absturz ohne Fehler")
	}
}

func TestCacheLimit(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	path := write(t, "a.jpg", photo(300, 450))
	get := func(o Options) *Result {
		o.Formats = plain()
		r, _ := process(t, p, Request{Path: path, Options: o})
		return r
	}
	if r := get(Options{Width: dto.P(100), PercentPlayed: dto.P(5.)}); r.Path != "" || len(r.Data) == 0 {
		t.Errorf("Bild mit Balken liegt auf der Platte: %q", r.Path)
	}
	var l []*Result
	total := int64(0)
	for n := range 10 {
		r := get(Options{Width: dto.P(100 + n)})
		st, err := os.Stat(r.Path)
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
		old := time.Now().Add(-time.Duration(100-n) * 24 * time.Hour)
		_ = os.Chtimes(r.Path, old, old)
		l = append(l, r)
	}
	get(Options{Width: dto.P(100)})                        // gerade abgerufen, also bleibt es
	for busy := true; busy; time.Sleep(time.Millisecond) { // der erste Durchlauf beginnt von selbst
		p.cache.mu.Lock()
		busy = p.cache.busy
		p.cache.mu.Unlock()
	}
	p.cache.max = total / 2
	p.cache.sweep()
	left := ""
	for n, r := range l {
		if _, err := os.Stat(r.Path); err == nil {
			left += strconv.Itoa(n)
		}
	}
	if !strings.HasPrefix(left, "0") || !strings.HasSuffix(left, "789") || strings.Contains(left, "1") || p.cache.size > p.cache.max || p.cache.size <= 0 {
		t.Errorf("übrig: %s, %d Bytes", left, p.cache.size)
	}
	p.cache.max = p.cache.size
	if r := get(Options{Width: dto.P(200)}); r.Path != "" || len(r.Data) == 0 {
		t.Error("über der Grenze abgelegt")
	}
	q := processor(t, false)
	q.cache.free = 1 << 60
	_ = os.MkdirAll(q.cache.dir, 0o755)
	if r, _ := process(t, q, Request{Path: path, Options: Options{Width: dto.P(100), Formats: plain()}}); r.Path != "" || len(r.Data) == 0 {
		t.Error("bei voller Platte abgelegt")
	}
}

func TestParallelRequests(t *testing.T) {
	t.Parallel()
	p := New(Config{CacheDir: t.TempDir(), Parallel: 2})
	var paths []string
	for range 5 {
		paths = append(paths, write(t, "a.jpg", photo(300, 450)))
	}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			r, err := p.Process(context.Background(), Request{Path: paths[i%5], Options: Options{Width: dto.P(100 + i%2), Formats: plain()}})
			if err != nil || r.ContentType != mimeJPEG {
				t.Error(r, err)
			}
		})
	}
	wg.Wait()
	n := 0
	_ = filepath.WalkDir(p.cfg.CacheDir, func(_ string, d fs.DirEntry, _ error) error {
		if !d.IsDir() {
			n++
		}
		return nil
	})
	check(t, "Dateien im Zwischenspeicher", n, 10)
}

func TestServe(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	path := write(t, "a.jpg", photo(100, 150))
	old := time.Date(2020, 1, 2, 3, 4, 5, 600, time.UTC)
	_ = os.Chtimes(path, old, old)
	get := func(tag string, head ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/Items/1/Images/Primary", nil)
		for i := 0; i < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		w := httptest.NewRecorder()
		if err := p.Serve(w, r, Request{Path: path, Tag: tag, Options: Options{Formats: OutputFormats(r, nil)}}); err != nil {
			t.Fatal(err)
		}
		return w
	}
	h := func(w *httptest.ResponseRecorder, names ...string) string {
		var l []string
		for _, n := range names {
			l = append(l, w.Header().Get(n))
		}
		return strings.Join(l, " | ")
	}
	w := get("abc")
	check(t, "Status", w.Code, 200)
	check(t, "Kopf", h(w, "Content-Type", "Cache-Control", "Last-Modified", "ETag", "Vary", "Content-Disposition"),
		`image/jpeg | public, max-age=31536000, immutable | Thu, 02 Jan 2020 03:04:05 GMT | "abc" | Accept | attachment`)
	check(t, "Alter", h(w, "Age"), "15768000")
	check(t, "ohne Kennzeichen", h(get(""), "Cache-Control", "ETag"), "public | ")
	check(t, "ETag", get("abc", "If-None-Match", `"abc"`).Code, 304)
	check(t, "ETag ohne Anführungszeichen", get("abc", "If-None-Match", "abc").Code, 304)
	check(t, "anderer ETag", get("abc", "If-None-Match", `"x"`, "If-Modified-Since", "Thu, 02 Jan 2020 03:04:05 GMT").Code, 200)
	check(t, "nicht geändert", get("", "If-Modified-Since", "Thu, 02 Jan 2020 03:04:05 GMT").Code, 304)
	check(t, "geändert", get("", "If-Modified-Since", "Thu, 02 Jan 2020 03:04:04 GMT").Code, 200)
	w = get("abc", "Cache-Control", "no-cache", "If-None-Match", `"abc"`, "If-Modified-Since", "Thu, 02 Jan 2020 03:04:05 GMT")
	check(t, "no-cache", fmt.Sprint(w.Code, h(w, "Cache-Control", "Last-Modified", "ETag")), "200no-cache, no-store, must-revalidate |  | ")
	check(t, "Kennzeichen mit Zeilenumbruch", h(get("a\r\nX: 1"), "ETag"), "")

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	err := p.Serve(httptest.NewRecorder(), r, Request{Path: filepath.Join(t.TempDir(), "fehlt.jpg")})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fehlendes Bild: %v", err)
	}
	// Zwischenspeicher nicht beschreibbar: trotzdem ausliefern
	q := New(Config{CacheDir: path})
	rec := httptest.NewRecorder()
	if err := q.Serve(rec, r, Request{Path: path, Options: Options{Width: dto.P(20), Formats: plain()}}); err != nil {
		t.Fatal(err)
	}
	if c, err := jpeg.DecodeConfig(rec.Body); err != nil || c.Width != 20 {
		t.Errorf("ohne Zwischenspeicher: %v %v", c, err)
	}
}

func TestOutputFormats(t *testing.T) {
	t.Parallel()
	formats := func(target, accept, agent string, want *dto.ImageFormat) string {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("Accept", accept)
		r.Header.Set("User-Agent", agent)
		return fmt.Sprint(OutputFormats(r, want))
	}
	check(t, "Kopfzeile", formats("/", "image/avif,image/webp;q=0.8,*/*;q=0.5", "", nil), "[Webp Jpg Png Gif]")
	check(t, "nichts", formats("/", "", "", nil), "[Jpg Png]")
	check(t, "Parameter accept", formats("/?accept=webp", "", "", nil), "[Webp Jpg Png]")
	check(t, "Crosswalk", formats("/", "", "Android 4 Crosswalk/22", nil), "[Webp Jpg Png]")
	check(t, "Format", formats("/", "image/webp", "", dto.P(dto.ImageFormatPng)), "[Png]")
}

func TestBlurHash(t *testing.T) {
	t.Parallel()
	black := fromRGBA(func() *image.RGBA {
		m := image.NewRGBA(image.Rect(0, 0, 32, 32))
		draw.Draw(m, m.Rect, image.Black, image.Point{}, draw.Src)
		return m
	}())
	check(t, "schwarz", blurHash(black, 4, 3), "L00000fQfQfQfQfQfQfQfQfQfQfQ")
	x, y := blurComponents(Size{1000, 1500})
	check(t, "Poster", [2]int{x, y}, [2]int{4, 5})
	x, y = blurComponents(Size{1920, 1080})
	check(t, "Hintergrund", [2]int{x, y}, [2]int{6, 4})
	x, y = blurComponents(Size{4000, 100})
	check(t, "Banner", [2]int{x, y}, [2]int{9, 1})

	h, err := processor(t, false).BlurHash(context.Background(), write(t, "a.jpg", quadrants(400, 400)))
	if err != nil {
		t.Fatal(err)
	}
	check(t, "Länge", len(h), 4+2*5*5)
	// Zurückgerechnet müssen die Farben wieder an ihren Ecken liegen
	m := decodeBlurHash(h, 40, 40)
	for i, want := range []func(c color.RGBA) bool{
		func(c color.RGBA) bool { return c.R > 200 && c.G < 130 && c.B < 130 }, func(c color.RGBA) bool { return c.G > 200 && c.R < 130 && c.B < 130 },
		func(c color.RGBA) bool { return c.B > 200 && c.G < 130 && c.R < 130 }, func(c color.RGBA) bool { return min(c.R, c.G, c.B) > 200 },
	} {
		if c := m.RGBAAt(8+i%2*24, 8+i/2*24); !want(c) {
			t.Errorf("Ecke %d: %v", i, c)
		}
	}
}

func decodeBlurHash(s string, w, h int) *image.RGBA {
	num := func(s string) (v int) {
		for _, c := range s {
			v = v*83 + strings.IndexRune(base83, c)
		}
		return v
	}
	size, scale := num(s[:1]), float64(num(s[1:2])+1)/166
	nx, ny := size%9+1, size/9+1
	f := make([][3]float64, nx*ny)
	dc := num(s[2:6])
	f[0] = [3]float64{linear[dc>>16], linear[dc>>8&255], linear[dc&255]}
	for i := 1; i < len(f); i++ {
		v := num(s[4+2*i : 6+2*i])
		for c, q := range []int{v / 361, v / 19 % 19, v % 19} {
			d := (float64(q) - 9) / 9
			f[i][c] = math.Copysign(d*d, d) * scale
		}
	}
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			var p [3]float64
			for i := range f {
				b := math.Cos(math.Pi*float64(i%nx*x)/float64(w)) * math.Cos(math.Pi*float64(i/nx*y)/float64(h))
				for c := range p {
					p[c] += f[i][c] * b
				}
			}
			m.SetRGBA(x, y, color.RGBA{uint8(toSRGB(p[0])), uint8(toSRGB(p[1])), uint8(toSRGB(p[2])), 255})
		}
	}
	return m
}

func TestCollage(t *testing.T) {
	t.Parallel()
	p := processor(t, false)
	solid := func(c color.Color) string {
		m := image.NewRGBA(image.Rect(0, 0, 200, 300))
		draw.Draw(m, m.Rect, image.NewUniform(c), image.Point{}, draw.Src)
		return write(t, "a.jpg", m)
	}
	broken := writeBytes(t, "x.jpg", []byte("kaputt"))
	paths := []string{solid(color.RGBA{255, 0, 0, 255}), broken, solid(color.RGBA{0, 0, 255, 255}), solid(color.RGBA{0, 255, 0, 255}), solid(color.White)}
	b, err := p.Collage(context.Background(), paths, CollagePoster, "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	check(t, "Viertel", layout(m), "RGBW")
	check(t, "Größe", m.Bounds().Size(), image.Pt(400, 600))
	// Weniger als vier Bilder wiederholen sich
	if b, err = p.Collage(context.Background(), paths[:3], CollageSquare, ""); err != nil {
		t.Fatal(err)
	}
	m, _ = jpeg.Decode(bytes.NewReader(b))
	check(t, "zwei Bilder", layout(m), "RRBB")

	b, err = p.Collage(context.Background(), []string{write(t, "b.jpg", photo(1920, 1080))}, CollageLarge, "Fernsehserien & Dokumentationen Übersicht")
	if err != nil {
		t.Fatal(err)
	}
	m, _ = jpeg.Decode(bytes.NewReader(b))
	bright := 0
	for x := range 960 {
		if r, g, bl, _ := m.At(x, 270).RGBA(); min(r, g, bl) > 0xF000 {
			bright++
		}
	}
	if bright < 40 {
		t.Errorf("Titel fehlt: %d helle Punkte", bright)
	}
	save(t, "kachel.jpg", b)
	for _, title := range []string{"映画", "סרטים 2024", "أفلام", "🎬 Filme", ""} {
		if _, err := p.Collage(context.Background(), paths, CollageThumb, title); err != nil {
			t.Errorf("%s: %v", title, err)
		}
	}
	if _, err := p.Collage(context.Background(), []string{broken}, CollageThumb, "x"); !errors.Is(err, ErrNoImage) {
		t.Errorf("nur kaputte Bilder: %v", err)
	}

	b, err = p.Splashscreen(context.Background(), []string{write(t, "p.jpg", photo(400, 600))}, []string{write(t, "q.jpg", photo(960, 540))})
	if err != nil {
		t.Fatal(err)
	}
	c, err := png.DecodeConfig(bytes.NewReader(b))
	check(t, "Startbild", fmt.Sprint(c.Width, c.Height, err), "1920 1080 <nil>")
	save(t, "start.png", b)
}

// save legt Bilder zum Ansehen ab, wenn BILDER einen Ordner nennt.
func save(t testing.TB, name string, b []byte) {
	if dir := os.Getenv("BILDER"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Error(err)
		}
	}
}

func FuzzHeader(f *testing.F) {
	f.Add(withEXIF(f, quadrants(16, 8), 6))
	f.Add(hugePNG())
	f.Add([]byte(safeSVG[0]))
	f.Fuzz(func(t *testing.T, b []byte) {
		start := time.Now()
		h, err := readHeader(bytes.NewReader(b))
		if d := time.Since(start); d > time.Second {
			t.Errorf("Kopf lesen dauert %v", d)
		}
		if err == nil && !h.size().valid() {
			t.Error("unbrauchbare Abmessungen")
		}
	})
}

func BenchmarkPoster(b *testing.B) {
	path := write(b, "poster.jpg", photo(2000, 3000))
	for _, c := range []struct {
		name   string
		ffmpeg bool
		width  int
	}{{"JPEG400", false, 400}, {"WebP400", true, 400}, {"JPEG200", false, 200}} {
		b.Run(c.name, func(b *testing.B) {
			p := processor(b, c.ffmpeg)
			q := Request{Path: path, Options: Options{MaxWidth: dto.P(c.width), Quality: dto.P(90), Formats: all()}}
			e := q.effects()
			p.canWebP()
			var n int
			for b.Loop() {
				d, err := p.render(context.Background(), &q, &e, 90, all(), filepath.Join(p.cfg.CacheDir, "x"))
				if err != nil {
					b.Fatal(err)
				}
				n = len(d)
			}
			b.ReportMetric(float64(n), "Bytes/Bild")
		})
	}
	b.Run("Cache", func(b *testing.B) {
		p := processor(b, false)
		q := Request{Path: path, Modified: time.Unix(1, 0), Source: Size{2000, 3000}, Options: Options{MaxWidth: dto.P(400), Formats: plain()}}
		for b.Loop() {
			w := httptest.NewRecorder()
			if err := p.Serve(w, httptest.NewRequest(http.MethodGet, "/", nil), q); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkWall: eine Seite mit 100 neuen Postern (2000 × 3000 → 400), alle gleichzeitig angefragt.
func BenchmarkWall(b *testing.B) {
	data, _ := os.ReadFile(write(b, "poster.jpg", photo(2000, 3000)))
	dir := b.TempDir()
	for i := range 100 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.jpg", i)), data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	for _, name := range []string{"JPEG", "WebP"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				p := processor(b, name == "WebP")
				var wg sync.WaitGroup
				for i := range 100 {
					wg.Go(func() {
						if _, err := p.Process(context.Background(), Request{Path: filepath.Join(dir, fmt.Sprintf("%d.jpg", i)), Options: Options{MaxWidth: dto.P(400), Quality: dto.P(90), Formats: all()}}); err != nil {
							b.Error(err)
						}
					})
				}
				wg.Wait()
			}
		})
	}
}

func BenchmarkSteps(b *testing.B) {
	data, _ := os.ReadFile(write(b, "poster.jpg", photo(2000, 3000)))
	m, _ := jpeg.Decode(bytes.NewReader(data))
	r := fromImage(m, false)
	small := r.scale(400, 600, nil)
	b.Run("Dekodieren", func(b *testing.B) {
		for b.Loop() {
			_, _ = jpeg.Decode(bytes.NewReader(data))
		}
	})
	b.Run("Skalieren", func(b *testing.B) {
		for b.Loop() {
			r.scale(400, 600, nil)
		}
	})
	b.Run("Skalieren_ximage", func(b *testing.B) {
		dst := image.NewRGBA(image.Rect(0, 0, 400, 600))
		for b.Loop() {
			xdraw.CatmullRom.Scale(dst, dst.Rect, m, m.Bounds(), draw.Src, nil)
		}
	})
	b.Run("Kodieren", func(b *testing.B) {
		for b.Loop() {
			_, _ = encodeJPEG(small, 90, nil)
		}
	})
}
