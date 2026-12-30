package images

import (
	"image"
	"math"
)

// plane ist eine Ebene mit 8 Bit je Wert: Helligkeit oder Farbe (ch = 1) oder RGBA mit vorgerechneter Deckkraft (ch = 4).
type plane struct {
	pix          []byte
	w, h, stride int
	ch           int
}

func newPlane(w, h, ch int) plane {
	return plane{pix: make([]byte, w*h*ch), w: w, h: h, stride: w * ch, ch: ch}
}

func (p *plane) row(y int) []byte { return p.pix[y*p.stride : y*p.stride+p.w*p.ch] }

// raster ist ein dekodiertes Bild: Graustufen (1 Ebene), RGBA (1 Ebene, ch = 4) oder Y, Cb, Cr (3 Ebenen). JPEG und WebP bleiben so
// bis zur Ausgabe in ihren Ebenen; das spart die Umrechnung und bei halber Farbauflösung die Hälfte der Arbeit.
type raster struct {
	w, h   int
	planes []plane
}

func (r *raster) rgba() bool { return len(r.planes) == 1 && r.planes[0].ch == 4 }

// window ist ein Ausschnitt der Vorlage in Bildpunkten.
type window struct{ x, y, w, h float64 }

// scale verkleinert oder vergrößert einen Ausschnitt (nil = alles) auf w × h. Farbebenen kommen immer in halber Auflösung heraus.
func (r *raster) scale(w, h int, src *window) *raster {
	if src == nil {
		if r.w == w && r.h == h && (len(r.planes) == 1 || r.halfChroma()) {
			return r
		}
		src = &window{0, 0, float64(r.w), float64(r.h)}
	}
	out := &raster{w: w, h: h, planes: make([]plane, len(r.planes))}
	for i, p := range r.planes {
		if i == 0 {
			out.planes[i] = resample(p, *src, w, h, float64(w), float64(h))
			continue
		}
		// Ein Farbwert steht für einen Block von Bildpunkten; bei ungerader Breite ragt der letzte über den Rand
		bx, by := chromaBlock(r.w, p.w), chromaBlock(r.h, p.h)
		s := window{src.x / bx, src.y / by, src.w / bx, src.h / by}
		out.planes[i] = resample(p, s, (w+1)/2, (h+1)/2, float64(w)/2, float64(h)/2)
	}
	return out
}

func chromaBlock(full, part int) float64 {
	for _, n := range []int{1, 2, 4} {
		if (full+n-1)/n == part {
			return float64(n)
		}
	}
	return float64(full) / float64(part)
}

func (r *raster) halfChroma() bool {
	p := r.planes[1]
	return p.w == (r.w+1)/2 && p.h == (r.h+1)/2
}

// resample rechnet einen Ausschnitt in zwei Durchgängen um. extW und extH sind die Zielmaße, auf die sich der Ausschnitt verteilt
// (bei Farbebenen auch halbe Werte). Starkes Verkleinern beginnt mit Mitteln über ganze Blöcke, das ist schnell und flimmert nicht.
func resample(p plane, s window, dw, dh int, extW, extH float64) plane {
	sx, sy := s.w/extW, s.h/extH
	if bx, by := max(int(sx/2), 1), max(int(sy/2), 1); bx > 1 || by > 1 {
		p = box(p, bx, by)
		s.x, s.w, sx = s.x/float64(bx), s.w/float64(bx), sx/float64(bx)
		s.y, s.h, sy = s.y/float64(by), s.h/float64(by), sy/float64(by)
	}
	hor, ver := kernel(p.w, dw, s.x, sx), kernel(p.h, dh, s.y, sy)
	// Nur die Zeilen, die der zweite Durchgang braucht
	first, last := p.h, 0
	for _, c := range ver.at {
		first, last = min(first, c), max(last, c+ver.n)
	}
	n := dw * p.ch
	mid := make([]int16, (last-first)*n)
	for y := first; y < last; y++ {
		horizontal(mid[(y-first)*n:][:n], p.row(y), hor, p.ch)
	}
	out := newPlane(dw, dh, p.ch)
	acc := make([]int32, n)
	for y := range dh {
		clear(acc)
		for k, c := range ver.weights(y) {
			if c == 0 {
				continue
			}
			row := mid[(ver.at[y]-first+k)*n:][:len(acc)]
			for x, v := range row {
				acc[x] += int32(v) * c
			}
		}
		dst := out.row(y)[:len(acc)]
		for x, v := range acc {
			dst[x] = clamp8((v + 1<<19) >> 20)
		}
	}
	if p.ch == 4 {
		limitAlpha(out.pix)
	}
	return out
}

func clamp8(v int32) byte {
	if uint32(v) > 255 {
		if v < 0 {
			return 0
		}
		return 255
	}
	return byte(v)
}

// limitAlpha: Überschwinger dürfen die Farbe nicht über die Deckkraft heben.
func limitAlpha(pix []byte) {
	for i := 0; i+3 < len(pix); i += 4 {
		if a := pix[i+3]; a != 255 {
			pix[i], pix[i+1], pix[i+2] = min(pix[i], a), min(pix[i+1], a), min(pix[i+2], a)
		}
	}
}

// box mittelt über Blöcke von bx × by Werten; angebrochene Blöcke am Rand zählen mit.
func box(p plane, bx, by int) plane {
	out := newPlane((p.w+bx-1)/bx, (p.h+by-1)/by, p.ch)
	sum := make([]uint32, out.w*p.ch)
	for y := range out.h {
		clear(sum)
		rows := min(by, p.h-y*by)
		for j := range rows {
			row := p.row(y*by + j)
			switch {
			case p.ch == 1 && bx == 1:
				for i, v := range row {
					sum[i] += uint32(v)
				}
			case p.ch == 1 && bx == 2:
				i := 0
				for ; i+1 < len(row); i += 2 {
					sum[i>>1] += uint32(row[i]) + uint32(row[i+1])
				}
				if i < len(row) {
					sum[i>>1] += 2 * uint32(row[i])
				}
			case p.ch == 1:
				for i := range out.w {
					part := row[i*bx : min((i+1)*bx, len(row))]
					var s uint32
					for _, v := range part {
						s += uint32(v)
					}
					if len(part) < bx {
						s = s * uint32(bx) / uint32(len(part))
					}
					sum[i] += s
				}
			default:
				for i := range out.w {
					part := row[i*bx*4 : min((i+1)*bx*4, len(row))]
					var r, g, b, a uint32
					for k := 0; k+3 < len(part); k += 4 {
						r, g, b, a = r+uint32(part[k]), g+uint32(part[k+1]), b+uint32(part[k+2]), a+uint32(part[k+3])
					}
					if n := uint32(len(part) / 4); int(n) < bx {
						r, g, b, a = r*uint32(bx)/n, g*uint32(bx)/n, b*uint32(bx)/n, a*uint32(bx)/n
					}
					t := sum[i*4 : i*4+4]
					t[0], t[1], t[2], t[3] = t[0]+r, t[1]+g, t[2]+b, t[3]+a
				}
			}
		}
		n := uint32(bx * rows)
		dst := out.row(y)
		if m := (uint64(1)<<32 + uint64(n) - 1) / uint64(n); n < 1<<12 {
			// Teilen als Malnehmen mit dem Kehrwert
			for i, v := range sum {
				dst[i] = byte(uint64(v+n/2) * m >> 32)
			}
		} else {
			for i, v := range sum {
				dst[i] = byte((v + n/2) / n)
			}
		}
	}
	return out
}

// weights sind die Gewichte eines Durchgangs: je Zielwert n Stück (Summe 1<<14) ab der Stelle at.
type kernels struct {
	n  int
	at []int
	c  []int32
}

func (k *kernels) weights(i int) []int32 { return k.c[i*k.n : (i+1)*k.n] }

// kernel berechnet Catmull-Rom-Gewichte. offset ist der Beginn des Ausschnitts, scale die Schrittweite in der Vorlage.
func kernel(srcLen, dstLen int, offset, scale float64) *kernels {
	width := max(scale, 1)
	n := min(int(math.Ceil(4*width))+1, srcLen)
	k := &kernels{n: n, at: make([]int, dstLen), c: make([]int32, dstLen*n)}
	f := make([]float64, n)
	for i := range dstLen {
		center := offset + (float64(i)+0.5)*scale - 0.5
		center = min(max(center, 0), float64(srcLen-1))
		start := min(max(int(math.Ceil(center-2*width)), 0), srcLen-n)
		var sum float64
		for j := range n {
			f[j] = catmullRom((float64(start+j) - center) / width)
			sum += f[j]
		}
		k.at[i] = start
		w, rest, best := k.weights(i), int32(1<<14), 0
		for j := range n {
			w[j] = int32(math.Round(f[j] / sum * (1 << 14)))
			rest -= w[j]
			if w[j] > w[best] {
				best = j
			}
		}
		w[best] += rest // Rundungsfehler ausgleichen, sonst verschiebt sich die Helligkeit
	}
	return k
}

func catmullRom(x float64) float64 {
	switch x = math.Abs(x); {
	case x < 1:
		return (1.5*x-2.5)*x*x + 1
	case x < 2:
		return ((-0.5*x+2.5)*x-4)*x + 2
	}
	return 0
}

// horizontal rechnet eine Zeile um; die Werte sind mit 64 malgenommen, damit beim Zwischenschritt nichts verloren geht.
func horizontal(dst []int16, src []byte, k *kernels, ch int) {
	n := k.n
	if ch == 1 {
		for i, at := range k.at {
			w := k.c[i*n:][:n]
			s := src[at:][:len(w)]
			var v int32
			for j, c := range w {
				v += int32(s[j]) * c
			}
			dst[i] = int16((v + 1<<7) >> 8)
		}
		return
	}
	for i, at := range k.at {
		w := k.c[i*n:][:n]
		s := src[at*4:][:len(w)*4]
		var r, g, b, a int32
		for _, c := range w {
			q := s[:4:4]
			r, g, b, a = r+int32(q[0])*c, g+int32(q[1])*c, b+int32(q[2])*c, a+int32(q[3])*c
			s = s[4:]
		}
		d := dst[i*4:][:4]
		d[0], d[1], d[2], d[3] = int16((r+1<<7)>>8), int16((g+1<<7)>>8), int16((b+1<<7)>>8), int16((a+1<<7)>>8)
	}
}

// orient dreht und spiegelt nach EXIF: 1 = richtig herum, 3 = 180°, 6 = 90° im Uhrzeigersinn, 8 = 90° dagegen, gerade 2/4/5/7 gespiegelt.
func (r *raster) orient(o int) *raster {
	if o <= 1 || o > 8 {
		return r
	}
	out := &raster{w: r.w, h: r.h, planes: make([]plane, len(r.planes))}
	if o >= 5 {
		out.w, out.h = r.h, r.w
	}
	for i := range r.planes {
		out.planes[i] = orientPlane(&r.planes[i], o)
	}
	return out
}

func orientPlane(p *plane, o int) plane {
	w, h := p.w, p.h
	if o >= 5 {
		w, h = h, w
	}
	out := newPlane(w, h, p.ch)
	for y := range h {
		dst := out.row(y)
		for x := range w {
			sx, sy := x, y
			switch o {
			case 2:
				sx = w - 1 - x
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sy = h - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, w-1-x
			case 7:
				sx, sy = h-1-y, w-1-x
			case 8:
				sx, sy = h-1-y, x
			}
			copy(dst[x*p.ch:(x+1)*p.ch], p.pix[sy*p.stride+sx*p.ch:])
		}
	}
	return out
}

// toRGBA wandelt für Effekte und Collagen nach RGBA.
func (r *raster) toRGBA() *image.RGBA {
	if r.rgba() {
		p := r.planes[0]
		return &image.RGBA{Pix: p.pix, Stride: p.stride, Rect: image.Rect(0, 0, p.w, p.h)}
	}
	m := image.NewRGBA(image.Rect(0, 0, r.w, r.h))
	if len(r.planes) == 1 {
		for y := range r.h {
			dst := m.Pix[y*m.Stride:]
			for x, v := range r.planes[0].row(y) {
				d := dst[x*4 : x*4+4 : x*4+4]
				d[0], d[1], d[2], d[3] = v, v, v, 255
			}
		}
		return m
	}
	bx, by := r.planes[1].w, r.planes[1].h
	for y := range r.h {
		cy := min(int(float64(y)/chromaBlock(r.h, by)), by-1)
		luma, cb, cr := r.planes[0].row(y), r.planes[1].row(cy), r.planes[2].row(cy)
		step := chromaBlock(r.w, bx)
		dst := m.Pix[y*m.Stride:]
		for x, v := range luma {
			cx := min(int(float64(x)/step), bx-1)
			yy, u, w := int32(v)*0x10101, int32(cb[cx])-128, int32(cr[cx])-128
			d := dst[x*4 : x*4+4 : x*4+4]
			d[0], d[1], d[2], d[3] = clamp8((yy+91881*w)>>16), clamp8((yy-22554*u-46802*w)>>16), clamp8((yy+116130*u)>>16), 255
		}
	}
	return m
}

func fromRGBA(m *image.RGBA) *raster {
	b := m.Bounds()
	return &raster{w: b.Dx(), h: b.Dy(), planes: []plane{{pix: m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], w: b.Dx(), h: b.Dy(), stride: m.Stride, ch: 4}}}
}

func (r *raster) opaque() bool {
	if !r.rgba() {
		return true
	}
	p := &r.planes[0]
	for y := range p.h {
		row := p.row(y)
		for i := 3; i < len(row); i += 4 {
			if row[i] != 255 {
				return false
			}
		}
	}
	return true
}
