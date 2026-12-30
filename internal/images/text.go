package images

import (
	"image"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/bidi"
)

// Die Go-Schrift ist eingebaut und reicht für Latein, Griechisch und Kyrillisch. Für alles andere werden die Schriften des Systems durchsucht.
var boldFont = sync.OnceValue(func() *sfnt.Font {
	f, err := opentype.Parse(gobold.TTF)
	if err != nil {
		panic(err) // eingebaute Daten
	}
	return f
})

type fontRun struct {
	font *sfnt.Font
	text string
}

// text ist eine gemessene Zeile.
type text struct {
	runs    []fontRun
	size    float64
	width   float64
	xHeight float64
}

func defaultText(s string, size float64) *text { return measure([]fontRun{{boldFont(), s}}, size) }

func measure(runs []fontRun, size float64) *text {
	t := &text{runs: runs, size: size}
	for i, r := range runs {
		face, err := opentype.NewFace(r.font, &opentype.FaceOptions{Size: size, DPI: 72})
		if err != nil {
			continue
		}
		t.width += float64(font.MeasureString(face, r.text)) / 64
		if i == 0 {
			t.xHeight = float64(face.Metrics().XHeight) / 64
		}
		face.Close()
	}
	return t
}

func (t *text) draw(m *image.RGBA, x, y float64, c color.RGBA) {
	d := font.Drawer{Dst: m, Src: image.NewUniform(c), Dot: fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}}
	for _, r := range t.runs {
		face, err := opentype.NewFace(r.font, &opentype.FaceOptions{Size: t.size, DPI: 72})
		if err != nil {
			continue
		}
		d.Face = face
		d.DrawString(r.text)
		face.Close()
	}
}

// fonts sucht Schriften, die ein Zeichen enthalten.
type fonts struct {
	extra []string
	mu    sync.Mutex
	files []string
	open  []*sfnt.Font
	seen  bool
}

const maxFonts = 400

func (f *fonts) load() {
	f.seen = true
	for _, dir := range append(slices.Clone(f.extra), "/usr/share/fonts", "/usr/local/share/fonts", "/System/Library/Fonts", `C:\Windows\Fonts`) {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || len(f.files) >= maxFonts {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".ttf", ".otf", ".ttc", ".otc":
				if !d.IsDir() {
					f.files = append(f.files, path)
				}
			}
			return nil
		})
	}
	// Fette Schnitte zuerst, kursive zuletzt
	rank := func(p string) int {
		switch n := strings.ToLower(filepath.Base(p)); {
		case strings.Contains(n, "italic") || strings.Contains(n, "oblique"):
			return 2
		case strings.Contains(n, "bold"):
			return 0
		}
		return 1
	}
	slices.SortStableFunc(f.files, func(a, b string) int { return rank(a) - rank(b) })
}

// find liefert die erste Schrift mit diesem Zeichen oder nil.
func (f *fonts) find(r rune) *sfnt.Font {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.seen {
		f.load()
	}
	for _, o := range f.open {
		if hasGlyph(o, r) {
			return o
		}
	}
	for len(f.files) > 0 {
		path := f.files[0]
		f.files = f.files[1:]
		file, err := os.Open(path) // bleibt offen: die Schrift liest bei Bedarf nach
		if err != nil {
			continue
		}
		var o *sfnt.Font
		if c, err := sfnt.ParseCollectionReaderAt(file); err == nil {
			o, _ = c.Font(0)
		}
		if o == nil {
			file.Close()
			continue
		}
		if f.open = append(f.open, o); hasGlyph(o, r) {
			return o
		}
	}
	return nil
}

func hasGlyph(f *sfnt.Font, r rune) bool {
	i, err := f.GlyphIndex(nil, r)
	return err == nil && i != 0
}

// layout teilt eine Zeile nach Schriften auf. Schriften, deren Buchstaben sich verbinden (Arabisch, Syrisch, N’Ko, Mongolisch), bräuchten
// mehr als einzelne Zeichen; dafür kommt nil zurück.
func (f *fonts) layout(s string) []fontRun { return f.layoutWith(boldFont(), s) }

// layoutWith nimmt own, wo es die Zeichen hat.
func (f *fonts) layoutWith(own *sfnt.Font, s string) []fontRun {
	rtl := false
	for _, r := range s {
		if unicode.In(r, unicode.Arabic, unicode.Syriac, unicode.Nko, unicode.Mongolian) {
			return nil
		}
		rtl = rtl || unicode.In(r, unicode.Hebrew, unicode.Thaana)
	}
	if rtl {
		var p bidi.Paragraph
		if _, err := p.SetString(s); err == nil {
			if o, err := p.Order(); err == nil {
				var b strings.Builder
				for i := range o.NumRuns() {
					if r := o.Run(i); r.Direction() == bidi.RightToLeft {
						b.WriteString(bidi.ReverseString(r.String()))
					} else {
						b.WriteString(r.String())
					}
				}
				s = b.String()
			}
		}
	}
	var runs []fontRun
	for _, r := range s {
		use := own
		if last := len(runs) - 1; !hasGlyph(use, r) {
			if last >= 0 && hasGlyph(runs[last].font, r) {
				use = runs[last].font
			} else if o := f.find(r); o != nil {
				use = o
			}
		}
		if last := len(runs) - 1; last >= 0 && runs[last].font == use {
			runs[last].text += string(r)
		} else {
			runs = append(runs, fontRun{use, string(r)})
		}
	}
	return runs
}
