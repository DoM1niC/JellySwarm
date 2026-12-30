package images

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// effects sind die geprüften Zusätze zu einem Bild.
type effects struct {
	blur       int
	background color.RGBA // vorgerechnete Deckkraft; Nullwert = keine
	foreground uint8      // Deckkraft der schwarzen Schicht
	percent    float64    // 0–100
	unplayed   int
}

const (
	maxBlur     = 100
	maxUnplayed = 9999
)

func (o *Options) effects() effects {
	e := effects{blur: min(max(dto.V(o.Blur), 0), maxBlur), background: parseColor(o.BackgroundColor)}
	if s := strings.TrimSpace(o.ForegroundLayer); s != "" {
		opacity, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(opacity) {
			opacity = .4
		}
		e.foreground = uint8((1 - min(max(opacity, 0), 1)) * 255)
	}
	// Ein Fortschrittsbalken verdrängt die Zahl der ungesehenen Folgen. Eine Stelle hinter dem Komma genügt und schont den Cache.
	if v := dto.V(o.PercentPlayed); v > 0 && v < 100 {
		e.percent = max(math.Round(v*10)/10, .1)
	} else {
		e.unplayed = min(max(dto.V(o.UnplayedCount), 0), maxUnplayed)
	}
	return e
}

// parseColor liest RGB, ARGB, RRGGBB und AARRGGBB mit und ohne #; Unbrauchbares zählt als nicht angegeben.
func parseColor(s string) color.RGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 || len(s) == 4 {
		var b strings.Builder
		for i := range len(s) {
			b.WriteByte(s[i])
			b.WriteByte(s[i])
		}
		s = b.String()
	}
	v, err := strconv.ParseUint(s, 16, 32)
	switch {
	case err != nil || len(s) != 6 && len(s) != 8:
		return color.RGBA{}
	case len(s) == 6:
		v |= 0xFF000000
	}
	return color.RGBAModel.Convert(color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), uint8(v >> 24)}).(color.RGBA)
}

func (e *effects) none() bool { return *e == effects{} }

func (e *effects) apply(r *raster) *raster {
	if e.none() {
		return r
	}
	m := r.toRGBA()
	if e.blur > 0 {
		blur(m, float64(e.blur))
	}
	if bg := e.background; bg.A > 0 {
		for i := 0; i < len(m.Pix); i += 4 {
			p := m.Pix[i : i+4 : i+4]
			if rest := 255 - uint32(p[3]); rest > 0 {
				p[0], p[1], p[2], p[3] = p[0]+mul(bg.R, rest), p[1]+mul(bg.G, rest), p[2]+mul(bg.B, rest), p[3]+mul(bg.A, rest)
			}
		}
	}
	if e.foreground > 0 {
		fill(m, m.Rect, color.RGBA{A: e.foreground})
	}
	switch {
	case e.percent > 0:
		drawPercentPlayed(m, e.percent)
	case e.unplayed > 0:
		drawUnplayedCount(m, e.unplayed)
	}
	return fromRGBA(m)
}

func mul(v uint8, a uint32) uint8 { return uint8((uint32(v)*a + 127) / 255) }

// blend legt eine Farbe (vorgerechnete Deckkraft) mit der Abdeckung cover über einen Bildpunkt.
func blend(p []byte, c color.RGBA, cover uint32) {
	a := 255 - uint32(mul(c.A, cover))
	p[0], p[1], p[2], p[3] = mul(c.R, cover)+mul(p[0], a), mul(c.G, cover)+mul(p[1], a), mul(c.B, cover)+mul(p[2], a), mul(c.A, cover)+mul(p[3], a)
}

func fill(m *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(m.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := m.Pix[m.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			blend(row[i:i+4:i+4], c, 255)
		}
	}
}

// Farben der Anzeigen: #00A4DC, halb durchsichtiges Schwarz.
var (
	accent      = color.RGBA{0x00, 0xA4, 0xDC, 0xFF}
	accentLight = color.RGBA{0x00, 0x83, 0xB0, 0xCC}
	shade       = color.RGBA{A: 0x99}
	white       = color.RGBA{255, 255, 255, 255}
)

func drawPercentPlayed(m *image.RGBA, percent float64) {
	right, bottom := m.Rect.Dx()-1, m.Rect.Dy()-1
	fill(m, image.Rect(0, bottom-8, right, bottom+1), shade)
	fill(m, image.Rect(0, bottom-8, round(float64(right)*percent/100), bottom+1), accent)
}

func drawUnplayedCount(m *image.RGBA, count int) {
	const offset, radius = 38, 20.
	cx := m.Rect.Dx() - offset
	for y := offset - 21; y <= offset+21 && y < m.Rect.Dy(); y++ {
		for x := max(cx-21, 0); x <= cx+21 && x < m.Rect.Dx(); x++ {
			d := math.Hypot(float64(x)+.5-float64(cx), float64(y)+.5-offset)
			if cover := min(max(radius+.5-d, 0), 1); cover > 0 {
				blend(m.Pix[m.PixOffset(x, y):][:4:4], accentLight, uint32(cover*255))
			}
		}
	}
	text, size, y := strconv.Itoa(count), 24., offset+9
	if len(text) >= 3 {
		size, y = 18, offset+7
	}
	t := defaultText(text, size)
	t.draw(m, float64(cx)-t.width/2, float64(y), white)
}

// blur zeichnet weich: drei Durchgänge mit gleitendem Mittel kommen einer Gauß-Kurve mit der Streuung sigma nahe und kosten immer gleich viel.
// Am Rand zählt der letzte Bildpunkt weiter; das Original blendet dort ins Durchsichtige aus.
func blur(m *image.RGBA, sigma float64) {
	const n = 3
	ideal := math.Sqrt(12*sigma*sigma/n + 1)
	low := int(ideal)
	if low%2 == 0 {
		low--
	}
	l := float64(low)
	small := int(math.Round((12*sigma*sigma - n*l*l - 4*n*l - 3*n) / (-4*l - 4)))
	w, h := m.Rect.Dx(), m.Rect.Dy()
	tmp := make([]byte, len(m.Pix))
	for i := range n {
		size := low
		if i >= small {
			size += 2
		}
		blurRows(tmp, m.Pix, w, h, m.Stride, size/2)
		blurColumns(m.Pix, tmp, w, h, m.Stride, size/2)
	}
}

func blurRows(dst, src []byte, w, h, stride, r int) {
	n := uint32(2*r + 1)
	for y := range h {
		s, d := src[y*stride:][:w*4], dst[y*stride:][:w*4]
		for c := range 4 {
			at := func(x int) uint32 { return uint32(s[min(max(x, 0), w-1)*4+c]) }
			var sum uint32
			for x := -r; x <= r; x++ {
				sum += at(x)
			}
			for x := range w {
				d[x*4+c] = byte((sum + n/2) / n)
				sum += at(x+r+1) - at(x-r)
			}
		}
	}
}

func blurColumns(dst, src []byte, w, h, stride, r int) {
	n := uint32(2*r + 1)
	row := func(y int) []byte { return src[min(max(y, 0), h-1)*stride:][:w*4] }
	sum := make([]uint32, w*4)
	for y := -r; y <= r; y++ {
		for i, v := range row(y) {
			sum[i] += uint32(v)
		}
	}
	for y := range h {
		d, in, out := dst[y*stride:][:w*4], row(y+r+1), row(y-r)
		for i, s := range sum {
			d[i] = byte((s + n/2) / n)
			sum[i] = s + uint32(in[i]) - uint32(out[i])
		}
	}
}
