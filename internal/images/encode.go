package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"strconv"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Darüber wachsen die Dateien stark, ohne dass man es sieht. Das Original schreibt bei 100 sogar verlustfreies WebP.
const maxQuality = 95

const maxWebPSide = 16383

// encode wählt das Format nach Wunsch und Inhalt: WebP, wenn der Client es kennt und ffmpeg es kann, sonst PNG für durchsichtige und
// JPEG für deckende Bilder. Anders als im Original zählt die echte Deckkraft, nicht die Endung der Vorlage.
func (p *Processor) encode(ctx context.Context, r *raster, formats []dto.ImageFormat, quality int, icc []byte) ([]byte, error) {
	quality = min(max(quality, 1), maxQuality)
	opaque := r.opaque()
	has := func(f dto.ImageFormat) bool { return slices.Contains(formats, f) }
	webP := has(dto.ImageFormatWebp) && r.w <= maxWebPSide && r.h <= maxWebPSide
	if webP && opaque && len(formats) > 1 {
		webP = !p.cfg.PreferJPEG && icc == nil // ein Farbprofil gäbe es in WebP über ffmpeg nicht
	}
	if webP && p.canWebP() {
		b, err := p.encodeWebP(ctx, r, quality, opaque)
		if err == nil || ctx.Err() != nil {
			return b, err
		}
		p.log.Warn("WebP lässt sich nicht schreiben, weiche aus", "fehler", err)
	}
	if !opaque && (has(dto.ImageFormatPng) || !has(dto.ImageFormatJpg)) || has(dto.ImageFormatPng) && !has(dto.ImageFormatJpg) {
		return encodePNG(r)
	}
	return encodeJPEG(r, quality, icc)
}

func (r *raster) ycbcr() *image.YCbCr {
	y, cb, cr := r.planes[0], r.planes[1], r.planes[2]
	return &image.YCbCr{Y: y.pix, Cb: cb.pix, Cr: cr.pix, YStride: y.stride, CStride: cb.stride, SubsampleRatio: image.YCbCrSubsampleRatio420, Rect: image.Rect(0, 0, r.w, r.h)}
}

func encodeJPEG(r *raster, quality int, icc []byte) ([]byte, error) {
	var m image.Image
	switch {
	case r.rgba():
		m = r.toRGBA() // vorgerechnete Deckkraft: durchsichtige Stellen werden schwarz wie im Original
	case len(r.planes) == 1:
		m = &image.Gray{Pix: r.planes[0].pix, Stride: r.planes[0].stride, Rect: image.Rect(0, 0, r.w, r.h)}
	default:
		if !r.halfChroma() {
			r = r.scale(r.w, r.h, nil)
		}
		m = r.ycbcr()
	}
	var b bytes.Buffer
	b.Grow(r.w * r.h / 4)
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	if len(icc) == 0 || r.rgba() {
		return b.Bytes(), nil
	}
	// Farbprofil gleich hinter den Dateianfang setzen
	const part = 65519
	n := (len(icc) + part - 1) / part
	if n > 255 {
		return b.Bytes(), nil
	}
	out := append(make([]byte, 0, b.Len()+len(icc)+n*18), 0xFF, 0xD8)
	i := 0
	for chunk := range slices.Chunk(icc, part) {
		i++
		out = binary.BigEndian.AppendUint16(append(out, 0xFF, 0xE2), uint16(len(chunk)+16))
		out = append(append(append(out, "ICC_PROFILE\x00"...), byte(i), byte(n)), chunk...)
	}
	return append(out, b.Bytes()[2:]...), nil
}

type pngBuffers struct{ sync.Pool }

func (p *pngBuffers) Get() *png.EncoderBuffer  { b, _ := p.Pool.Get().(*png.EncoderBuffer); return b }
func (p *pngBuffers) Put(b *png.EncoderBuffer) { p.Pool.Put(b) }

var pngEncoder = png.Encoder{BufferPool: &pngBuffers{}}

func encodePNG(r *raster) ([]byte, error) {
	var m image.Image
	if len(r.planes) == 1 && !r.rgba() {
		m = &image.Gray{Pix: r.planes[0].pix, Stride: r.planes[0].stride, Rect: image.Rect(0, 0, r.w, r.h)}
	} else if m = r.toRGBA(); !r.opaque() {
		m = &image.NRGBA{Pix: straight(r, false), Stride: r.w * 4, Rect: image.Rect(0, 0, r.w, r.h)}
	}
	var b bytes.Buffer
	err := pngEncoder.Encode(&b, m)
	return b.Bytes(), err
}

// straight liefert RGBA oder BGRA ohne vorgerechnete Deckkraft.
func straight(r *raster, bgr bool) []byte {
	p := &r.planes[0]
	out := make([]byte, 0, p.w*p.h*4)
	for y := range p.h {
		row := p.row(y)
		for i := 0; i+3 < len(row); i += 4 {
			c0, c1, c2, a := uint32(row[i]), uint32(row[i+1]), uint32(row[i+2]), uint32(row[i+3])
			if a != 0 && a != 255 {
				c0, c1, c2 = (c0*255+a/2)/a, (c1*255+a/2)/a, (c2*255+a/2)/a
			}
			if bgr {
				c0, c2 = c2, c0
			}
			out = append(out, byte(c0), byte(c1), byte(c2), byte(a))
		}
	}
	return out
}

func (p *Processor) encodeWebP(ctx context.Context, r *raster, quality int, opaque bool) ([]byte, error) {
	var in []byte
	format := "yuv420p"
	switch {
	case r.rgba():
		format, in = "bgra", straight(r, true)
		if opaque {
			format = "bgr0"
		}
	case len(r.planes) == 1:
		in = make([]byte, 0, r.w*r.h*3/2+r.w+r.h+2)
		for y := range r.h {
			for _, v := range r.planes[0].row(y) {
				in = append(in, lumaToStudio[v])
			}
		}
		in = append(in, bytes.Repeat([]byte{128}, 2*((r.w+1)/2)*((r.h+1)/2))...)
	default:
		if !r.halfChroma() {
			r = r.scale(r.w, r.h, nil)
		}
		in = make([]byte, 0, r.w*r.h*3/2+r.w+r.h+2)
		for i := range r.planes {
			t := &chromaToStudio
			if i == 0 {
				t = &lumaToStudio
			}
			for y := range r.planes[i].h {
				for _, v := range r.planes[i].row(y) {
					in = append(in, t[v])
				}
			}
		}
	}
	return p.ffmpeg(ctx, bytes.NewReader(in), 64<<20, "-f", "rawvideo", "-pixel_format", format, "-video_size", strconv.Itoa(r.w)+"x"+strconv.Itoa(r.h), "-i", "pipe:0",
		"-frames:v", "1", "-c:v", "libwebp", "-quality", strconv.Itoa(quality), "-f", "image2pipe", "pipe:1")
}
