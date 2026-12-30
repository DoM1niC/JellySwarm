package images

import (
	"math"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Size sind Abmessungen in Bildpunkten.
type Size struct{ Width, Height int }

func (s Size) valid() bool { return s.Width > 0 && s.Height > 0 }

// round rundet wie Convert.ToInt32 (halbe zur geraden Zahl) und begrenzt auf einen handhabbaren Bereich.
func round(v float64) int { return int(math.RoundToEven(min(v, math.MaxInt32))) }

// resize entspricht DrawingUtils.Resize: feste Maße, dann Obergrenzen. 0 = nicht angegeben.
func resize(s Size, width, height, maxWidth, maxHeight int) Size {
	w, h := s.Width, s.Height
	byHeight := func(v int) { w, h = round(float64(v)/float64(h)*float64(w)), v }
	byWidth := func(v int) { w, h = v, round(float64(v)/float64(w)*float64(h)) }
	switch {
	case width > 0 && height > 0:
		w, h = width, height
	case height > 0:
		byHeight(height)
	case width > 0:
		byWidth(width)
	}
	if maxHeight > 0 && maxHeight < h {
		byHeight(maxHeight)
	}
	if maxWidth > 0 && maxWidth < w {
		byWidth(maxWidth)
	}
	return Size{w, h}
}

// resizeFill verkleinert so, dass die Fläche ganz bedeckt ist; beschnitten wird nicht.
func resizeFill(s Size, width, height int) Size {
	if width <= 0 && height <= 0 {
		return s
	}
	scale := min(float64(s.Width)/float64(max(width, 1)), float64(s.Height)/float64(max(height, 1)))
	if scale < 1 {
		return s
	}
	return Size{round(math.Ceil(float64(s.Width) / scale)), round(math.Ceil(float64(s.Height) / scale))}
}

// scaleDownToFit verkleinert gleichmäßig, bis das Bild in den Rahmen passt.
func scaleDownToFit(s, box Size) Size {
	if !s.valid() || !box.valid() {
		return s
	}
	scale := max(float64(s.Width)/float64(box.Width), float64(s.Height)/float64(box.Height))
	if scale <= 1 {
		return s
	}
	return Size{min(max(round(float64(s.Width)/scale), 1), box.Width), min(max(round(float64(s.Height)/scale), 1), box.Height)}
}

// newSize ist die Ausgabegröße (ImageHelper.GetNewImageSize); sie ist nie größer als die Vorlage.
func (o *Options) newSize(src Size) Size {
	s := resize(src, dto.V(o.Width), dto.V(o.Height), dto.V(o.MaxWidth), dto.V(o.MaxHeight))
	s = resizeFill(s, dto.V(o.FillWidth), dto.V(o.FillHeight))
	s = scaleDownToFit(s, src)
	return Size{max(s.Width, 1), max(s.Height, 1)}
}

// fits meldet, ob eine Vorlage dieser Größe schon passt.
func (o *Options) fits(s Size) bool {
	over := func(v int, limit *int) bool { return limit != nil && v > *limit }
	return (o.Width == nil || *o.Width == s.Width) && (o.Height == nil || *o.Height == s.Height) &&
		!over(s.Width, o.MaxWidth) && !over(s.Height, o.MaxHeight) && !over(s.Width, o.FillWidth) && !over(s.Height, o.FillHeight)
}
