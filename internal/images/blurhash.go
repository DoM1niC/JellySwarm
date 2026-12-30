package images

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// BlurHash berechnet die unscharfe Vorschau eines Bildes, mit so vielen Anteilen je Richtung wie das Original.
func (p *Processor) BlurHash(ctx context.Context, path string) (string, error) {
	r, err := p.load(ctx, path, func(s Size) (Size, *window) {
		return scaleDownToFit(s, Size{128, 128}), nil // genauer sieht man nicht
	})
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	x, y := blurComponents(Size{r.w, r.h})
	return blurHash(r, x, y), nil
}

func blurComponents(s Size) (int, int) {
	x := math.Sqrt(16 * float64(s.Width) / float64(s.Height))
	y := x * float64(s.Height) / float64(s.Width)
	return min(int(x)+1, 9), min(int(y)+1, 9)
}

const base83 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"

func appendBase83(b *strings.Builder, v, digits int) {
	for i := digits - 1; i >= 0; i-- {
		n := v
		for range i {
			n /= 83
		}
		b.WriteByte(base83[n%83])
	}
}

var linear = func() (t [256]float64) {
	for i := range t {
		if v := float64(i) / 255; v <= .04045 {
			t[i] = v / 12.92
		} else {
			t[i] = math.Pow((v+.055)/1.055, 2.4)
		}
	}
	return t
}()

func toSRGB(v float64) int {
	if v = min(max(v, 0), 1); v <= .0031308 {
		return int(v*12.92*255 + .5)
	}
	return int((1.055*math.Pow(v, 1/2.4)-.055)*255 + .5)
}

func blurHash(r *raster, nx, ny int) string {
	m := r.toRGBA()
	cosine := func(n, size int) [][]float64 {
		t := make([][]float64, n)
		for i := range t {
			t[i] = make([]float64, size)
			for k := range size {
				t[i][k] = math.Cos(math.Pi * float64(i) * float64(k) / float64(size))
			}
		}
		return t
	}
	cx, cy := cosine(nx, r.w), cosine(ny, r.h)
	factors := make([][3]float64, nx*ny)
	line := make([][3]float64, nx)
	for y := range r.h {
		clear(line)
		row := m.Pix[y*m.Stride:][:r.w*4]
		for x := range r.w {
			red, green, blue := linear[row[x*4]], linear[row[x*4+1]], linear[row[x*4+2]]
			for i := range line {
				c := cx[i][x]
				line[i][0] += c * red
				line[i][1] += c * green
				line[i][2] += c * blue
			}
		}
		for j := range ny {
			for i := range line {
				for c := range 3 {
					factors[j*nx+i][c] += cy[j][y] * line[i][c]
				}
			}
		}
	}
	highest := 0.
	for i := range factors {
		norm := 2.
		if i == 0 {
			norm = 1
		}
		for c := range 3 {
			factors[i][c] *= norm / float64(r.w*r.h)
			if i > 0 {
				highest = max(highest, math.Abs(factors[i][c]))
			}
		}
	}
	var b strings.Builder
	appendBase83(&b, nx-1+(ny-1)*9, 1)
	limit, scale := 0, 1.
	if len(factors) > 1 {
		limit = min(max(int(highest*166-.5), 0), 82)
		scale = float64(limit+1) / 166
	}
	appendBase83(&b, limit, 1)
	appendBase83(&b, toSRGB(factors[0][0])<<16|toSRGB(factors[0][1])<<8|toSRGB(factors[0][2]), 4)
	for _, f := range factors[1:] {
		v := 0
		for c := range 3 {
			q := math.Copysign(math.Sqrt(math.Abs(f[c]/scale)), f[c])
			v = v*19 + min(max(int(math.Floor(q*9+9.5)), 0), 18)
		}
		appendBase83(&b, v, 2)
	}
	return b.String()
}
