package images

import (
	"context"
	_ "embed"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

// CardSize ist die Größe, die Messenger und soziale Netze für Linkvorschauen erwarten.
var CardSize = Size{1200, 630}

//go:embed font/inter-bold.ttf
var interBold []byte

//go:embed font/inter-medium.ttf
var interMedium []byte

var cardFonts = sync.OnceValue(func() (f [2]*sfnt.Font) {
	for i, b := range [][]byte{interBold, interMedium} {
		var err error
		if f[i], err = opentype.Parse(b); err != nil {
			panic(err) // eingebaute Daten
		}
	}
	return f
})

// Card zeichnet das Bild für Linkvorschauen: Zeichen, Name und Beschreibung auf dunklem Grund oder auf einem abgedunkelten Bild. Fehlt eine der
// beiden Dateien oder ist sie unlesbar, geht es ohne sie.
func (p *Processor) Card(ctx context.Context, background, icon, title, sub string) ([]byte, error) {
	const left, right, side, gap = 88, 88, 124, 40
	m := image.NewRGBA(image.Rect(0, 0, CardSize.Width, CardSize.Height))
	painted := false
	if background != "" {
		r, err := p.load(ctx, background, func(s Size) (Size, *window) { return CardSize, cover(s, CardSize, false) })
		if err == nil {
			paste(m, onBlack(r), 0, 0)
			darken(m)
			painted = true
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if !painted {
		glow(m)
	}
	var logo *image.RGBA
	if r, err := p.load(ctx, icon, func(s Size) (Size, *window) { return Size{side, side}, cover(s, Size{side, side}, false) }); err == nil {
		logo = r.toRGBA()
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	width := float64(CardSize.Width - left - right)
	f := cardFonts()
	head := p.lines(f[0], title, 88, 60, width, 2)
	foot := p.lines(f[1], sub, 34, 34, width, 2)
	high := 0.0
	if logo != nil {
		high = side + gap
	}
	for _, t := range head {
		high += t.size * 1.14
	}
	if len(foot) > 0 {
		high += 20
	}
	for _, t := range foot {
		high += t.size * 1.4
	}
	y := (float64(CardSize.Height) - high) / 2
	if logo != nil {
		overlay(m, logo, left, int(y))
		y += side + gap
	}
	for _, t := range head {
		t.draw(m, left, y+t.size*.93, white)
		y += t.size * 1.14
	}
	y += 20
	for _, t := range foot {
		t.draw(m, left, y+t.size*1.02, color.RGBA{0xc4, 0xc4, 0xcc, 0xff})
		y += t.size * 1.4
	}
	return encodeJPEG(fromRGBA(m), collageQuality, nil)
}

// lines setzt einen Text in höchstens n Zeilen: zuerst kleiner, dann umbrochen, zuletzt gekürzt.
func (p *Processor) lines(f *sfnt.Font, s string, size, least, width float64, n int) (l []*text) {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if s = string(r[:min(len(r), 300)]); s == "" {
		return nil
	}
	set := func(s string, size float64) *text {
		runs := p.fonts.layoutWith(f, s)
		if runs == nil { // verbundene Schriften: ohne Text statt mit falschem
			return nil
		}
		return measure(runs, size)
	}
	t := set(s, size)
	if t == nil {
		return nil
	}
	if t.width > width {
		size = max(least, size*width/t.width)
		if t = set(s, size); t.width > width*1.001 {
			t = nil
		}
	}
	if t != nil {
		return []*text{t}
	}
	words := strings.Split(s, " ")
	for len(words) > 0 && len(l) < n {
		k := len(words)
		for k > 1 && set(strings.Join(words[:k], " "), size).width > width {
			k--
		}
		line := []rune(strings.Join(words[:k], " "))
		if len(l) == n-1 {
			line = []rune(strings.Join(words, " "))
		}
		t = set(string(line), size)
		for cut := line; t.width > width && len(cut) > 1; {
			cut = cut[:len(cut)-1]
			t = set(strings.TrimRight(string(cut), " ,.;:–-")+"…", size)
		}
		l, words = append(l, t), words[k:]
	}
	return l
}

// overlay legt src mit seiner Deckkraft auf m; die Farben sind schon damit malgenommen.
func overlay(m, src *image.RGBA, x, y int) {
	for v := range src.Rect.Dy() {
		for u := range src.Rect.Dx() {
			s, d := src.Pix[src.PixOffset(u, v):][:4], m.Pix[m.PixOffset(x+u, y+v):][:4]
			for c := range 3 {
				d[c] = byte(min(255, uint32(s[c])+uint32(d[c])*uint32(255-s[3])/255))
			}
		}
	}
}

// darken dunkelt ein Bild ab, links stärker, damit Schrift darauf lesbar bleibt.
func darken(m *image.RGBA) {
	w := m.Rect.Dx()
	for y := range m.Rect.Dy() {
		row := m.Pix[y*m.Stride:][:w*4]
		for x := range w {
			k := uint32(256 * (.2 + .32*float64(x)/float64(w)))
			for c := range 3 {
				row[x*4+c] = byte((uint32(row[x*4+c])*k + 9*(256-k)) >> 8)
			}
		}
	}
}

// glow malt den Grund: fast schwarz mit zwei weichen Lichtern in den Farben des Zeichens. Ein leichtes Rauschen verhindert Stufen im Verlauf.
func glow(m *image.RGBA) {
	lights := [...]struct{ x, y, r, red, green, blue, a float64 }{
		{1080, 40, 620, 0x8b, 0x5c, 0xf6, .5}, {1180, 640, 520, 0xe0, 0x55, 0x9d, .34}, {60, 700, 560, 0x5b, 0x8c, 0xff, .2},
	}
	noise := uint32(1)
	for y := range m.Rect.Dy() {
		for x := range m.Rect.Dx() {
			c := [3]float64{9, 9, 13}
			for _, l := range lights {
				d := math.Hypot(float64(x)-l.x, float64(y)-l.y) / l.r
				if d >= 1 {
					continue
				}
				k := (1 - d) * (1 - d) * (1 + 2*d) * l.a
				c[0], c[1], c[2] = c[0]+(l.red-c[0])*k, c[1]+(l.green-c[1])*k, c[2]+(l.blue-c[2])*k
			}
			noise ^= noise << 13
			noise ^= noise >> 17
			noise ^= noise << 5
			n := float64(noise&255) / 255
			d := m.Pix[m.PixOffset(x, y):][:4]
			d[0], d[1], d[2], d[3] = byte(c[0]+n), byte(c[1]+n), byte(c[2]+n), 255
		}
	}
}
