package images

import (
	"bytes"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCard(t *testing.T) {
	t.Parallel()
	p := New(Config{CacheDir: t.TempDir()})
	out := os.Getenv("KARTEN") // Ordner zum Ansehen
	icon := filepath.Join("testdata", "fehlt.png")
	if x := os.Getenv("KARTE_ICON"); x != "" {
		icon = x
	}
	for name, k := range map[string][2]string{
		"kurz": {"Kino", "Filme, Serien und Musik streamen."}, "mittel": {"Heimkino - Instant Streaming", "Filme, Serien und Musik streamen."},
		"lang": {strings.Repeat("Donaudampfschifffahrt ", 9), strings.Repeat("Sehr viel Text ", 30)}, "wort": {strings.Repeat("W", 200), ""}, "leer": {"", ""}, "arabisch": {"سينما", "Кино Ελλάδα"},
	} {
		b, err := p.Card(t.Context(), os.Getenv("KARTE_GRUND"), icon, k[0], k[1])
		if err != nil {
			t.Fatal(name, err)
		}
		c, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || c.Width != CardSize.Width || c.Height != CardSize.Height || len(b) > 300_000 {
			t.Error(name, c.Width, c.Height, len(b), err)
		}
		if out != "" {
			_ = os.WriteFile(filepath.Join(out, name+".jpg"), b, 0o644)
		}
	}
	width := float64(CardSize.Width - 176)
	for _, s := range []string{strings.Repeat("Donaudampfschifffahrt ", 9), strings.Repeat("W", 200)} {
		l := p.lines(cardFonts()[0], s, 88, 60, width, 2)
		if len(l) == 0 || len(l) > 2 {
			t.Fatal(len(l))
		}
		for _, x := range l {
			if x.width > width*1.001 {
				t.Error("zu breit:", x.width)
			}
		}
	}
}
