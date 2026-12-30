package images

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"strings"
)

// Übliche Größen der Collagen im Original.
var (
	CollageThumb  = Size{640, 360} // Kachel mit Namen
	CollageLarge  = Size{960, 540} // Bibliotheken
	CollagePoster = Size{400, 600}
	CollageSquare = Size{600, 600}
)

const collageQuality = 90

// cover schneidet einen Ausschnitt mit dem Seitenverhältnis von to aus der Mitte; oben hält stattdessen den oberen Rand fest.
func cover(s, to Size, top bool) *window {
	w, h := float64(s.Width), float64(s.Height)
	if k := float64(to.Width) / float64(to.Height); w > h*k {
		return &window{(w - h*k) / 2, 0, h * k, h}
	} else if top {
		return &window{0, 0, w, w / k}
	} else {
		return &window{0, (h - w/k) / 2, w, w / k}
	}
}

// picker geht reihum durch eine Liste von Bildern und lässt unbrauchbare aus.
type picker struct {
	p     *Processor
	paths []string
	next  int
	cache map[string]*raster
}

func (k *picker) image(ctx context.Context, fit func(Size) (Size, *window)) (*raster, error) {
	for range len(k.paths) {
		path := k.paths[k.next%len(k.paths)]
		k.next++
		if r, ok := k.cache[path]; ok {
			if r != nil {
				return r, nil
			}
			continue
		}
		r, err := k.p.load(ctx, path, fit)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			k.p.log.Debug("Bild fehlt in der Collage", "bild", path, "fehler", err)
			r = nil
		}
		if k.cache != nil {
			k.cache[path] = r
		}
		if r != nil {
			return r, nil
		}
	}
	return nil, ErrNoImage
}

// Collage fasst Bilder zu einem JPEG zusammen: im Breitformat das erste Bild abgedunkelt mit Titel, sonst vier Bilder im Quadrat. Anders als im
// Original werden Bilder zugeschnitten statt verzerrt. Lässt sich keines lesen, kommt ErrNoImage zurück.
func (p *Processor) Collage(ctx context.Context, paths []string, size Size, title string) ([]byte, error) {
	if !size.valid() || size.Width > 8192 || size.Height > 8192 {
		return nil, errors.New("unbrauchbare Größe für eine Collage")
	}
	k := &picker{p: p, paths: paths}
	if float64(size.Width)/float64(size.Height) >= 1.4 {
		r, err := k.image(ctx, func(s Size) (Size, *window) { return size, cover(s, size, true) })
		if err != nil {
			return nil, err
		}
		m := onBlack(r)
		fill(m, m.Rect, color.RGBA{A: 0x78})
		p.drawTitle(m, title)
		return encodeJPEG(fromRGBA(m), collageQuality, nil)
	}
	out := image.NewRGBA(image.Rect(0, 0, size.Width, size.Height))
	fill(out, out.Rect, color.RGBA{A: 255})
	for i := range 4 {
		// Spaltenweise: links oben, links unten, rechts oben, rechts unten
		x, y := i/2, i%2
		cell := image.Rect(x*(size.Width/2), y*(size.Height/2), size.Width/2, size.Height/2)
		if x == 1 {
			cell.Max.X = size.Width
		}
		if y == 1 {
			cell.Max.Y = size.Height
		}
		at := Size{cell.Dx(), cell.Dy()}
		r, err := k.image(ctx, func(s Size) (Size, *window) { return at, cover(s, at, false) })
		if err != nil {
			return nil, err
		}
		paste(out, onBlack(r), cell.Min.X, cell.Min.Y)
	}
	return encodeJPEG(fromRGBA(out), collageQuality, nil)
}

func onBlack(r *raster) *image.RGBA {
	m := r.toRGBA()
	for i := 3; i < len(m.Pix); i += 4 {
		m.Pix[i] = 255 // Farben sind schon mit der Deckkraft malgenommen
	}
	return m
}

func paste(dst, src *image.RGBA, x, y int) {
	to := src.Rect.Add(image.Pt(x, y)).Intersect(dst.Rect)
	for v := to.Min.Y; v < to.Max.Y; v++ {
		copy(dst.Pix[dst.PixOffset(to.Min.X, v):][:to.Dx()*4], src.Pix[src.PixOffset(to.Min.X-x, v-y):])
	}
}

// drawTitle schreibt den Namen einer Bibliothek weiß in die Mitte, höchstens 90 % breit.
func (p *Processor) drawTitle(m *image.RGBA, title string) {
	if title = strings.Join(strings.Fields(title), " "); title == "" || len(title) > 400 {
		return
	}
	runs := p.fonts.layout(title)
	if runs == nil {
		return
	}
	w, h := float64(m.Rect.Dx()), float64(m.Rect.Dy())
	t := measure(runs, 112)
	if t.width > w*.95 {
		t = measure(runs, .9*w*t.size/t.width)
	}
	t.draw(m, (w-t.width)/2, h/2+t.xHeight/2, white)
}

// Splashscreen setzt Poster und Querformate zu einer schräg stehenden Wand zusammen (1920 × 1080, PNG).
func (p *Processor) Splashscreen(ctx context.Context, posters, backdrops []string) ([]byte, error) {
	if len(posters) == 0 || len(backdrops) == 0 {
		return nil, fs.ErrNotExist
	}
	// Die Wand entsteht in halber Größe des Originals (5760 × 2160): am Ende ist sie ohnehin auf ein Drittel gestaucht
	const wallWidth, wallHeight, rows, spacing = 2880, 1080, 6, 10
	const height = wallHeight / rows
	fit := func(s Size) (Size, *window) {
		return Size{min(max(height*s.Width/s.Height, 1), wallWidth), height}, nil
	}
	wall := image.NewRGBA(image.Rect(0, 0, wallWidth, wallHeight))
	fill(wall, wall.Rect, color.RGBA{A: 255})
	tall := &picker{p: p, paths: posters, cache: map[string]*raster{}}
	wide := &picker{p: p, paths: backdrops, cache: map[string]*raster{}}
	for i := range rows {
		for x, n := i*75/2, i*3; x < wallWidth; n++ {
			k := tall
			if n%5 == 1 || n%5 == 4 {
				k = wide
			}
			r, err := k.image(ctx, fit)
			if err != nil {
				return nil, err
			}
			paste(wall, onBlack(r), x, i*(height+spacing))
			x += r.w + spacing
		}
	}
	var b bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, perspective(wall, 1920, 1080, [9]float64{
		0.324108899 * 2, -0.244337708 * 2, 42.0407715, 0.0377609022 * 2, 0.563934922 * 2, -198.104706, -9.08959337e-05 * 2, 6.85242048e-05 * 2, 0.988209724,
	}))
	return b.Bytes(), err
}

// perspective zeichnet src mit der Matrix m (zeilenweise, Quelle → Ziel) auf schwarzen Grund.
func perspective(src *image.RGBA, w, h int, m [9]float64) *image.RGBA {
	// Adjunkte statt Kehrmatrix: der gemeinsame Teiler kürzt sich beim Teilen durch die dritte Koordinate weg
	a := [9]float64{
		m[4]*m[8] - m[5]*m[7], m[2]*m[7] - m[1]*m[8], m[1]*m[5] - m[2]*m[4],
		m[5]*m[6] - m[3]*m[8], m[0]*m[8] - m[2]*m[6], m[2]*m[3] - m[0]*m[5],
		m[3]*m[7] - m[4]*m[6], m[1]*m[6] - m[0]*m[7], m[0]*m[4] - m[1]*m[3],
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	for y := range h {
		row := out.Pix[y*out.Stride:][:w*4]
		for x := range w {
			d := row[x*4 : x*4+4 : x*4+4]
			d[3] = 255
			fx, fy := float64(x)+.5, float64(y)+.5
			q := a[6]*fx + a[7]*fy + a[8]
			if q == 0 {
				continue
			}
			u, v := (a[0]*fx+a[1]*fy+a[2])/q-.5, (a[3]*fx+a[4]*fy+a[5])/q-.5
			if !(u >= 0 && v >= 0 && u < float64(sw-1) && v < float64(sh-1)) {
				continue
			}
			ix, iy := int(u), int(v)
			tx, ty := uint32((u-float64(ix))*256), uint32((v-float64(iy))*256)
			p, n := src.Pix[iy*src.Stride+ix*4:][:7], src.Pix[(iy+1)*src.Stride+ix*4:][:7]
			for c := range 3 {
				top := uint32(p[c])*(256-tx) + uint32(p[c+4])*tx
				bottom := uint32(n[c])*(256-tx) + uint32(n[c+4])*tx
				d[c] = byte((top*(256-ty) + bottom*ty) >> 16)
			}
		}
	}
	return out
}
