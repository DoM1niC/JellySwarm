package charset

import (
	"archive/zip"
	"io"
	"path"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// CharsetDetectorTestBatch aus UTF.Unknown; der Ordnername ist der erwartete Zeichensatz.
func TestSamples(t *testing.T) {
	t.Parallel()
	z, err := zip.OpenReader("testdata/samples.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := Detect(data), path.Dir(f.Name); got != want {
			t.Errorf("%s: %s", f.Name, got)
			continue
		}
		out, name, ok := ToUTF8(data)
		if !ok && name != "iso-2022-kr" || ok && !utf8.Valid(out) {
			t.Errorf("%s: Umwandlung aus %s schlägt fehl", f.Name, name)
		}
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ in, want string }{
		"leer":          {"", ""},
		"ascii":         {"1\n00:00:01,000 --> 00:00:02,000\nHello\n", "ascii"},
		"utf-8":         {"Größe und Übermut tun selten gut, äußerst schön", "utf-8"},
		"utf-8 Marke":   {"\xEF\xBB\xBFx", "utf-8"},
		"utf-16 Marke":  {"\xFF\xFEa\x00", "utf-16le"},
		"utf-32 Marke":  {"\xFF\xFE\x00\x00a\x00\x00\x00", "utf-32le"},
		"iso-2022-jp":   {"\x1b$B$3$s\x1b(B", "iso-2022-jp"},
		"utf-16be Mark": {"\xFE\xFF\x00a", "utf-16be"},
	} {
		if got := Detect([]byte(c.in)); got != c.want {
			t.Errorf("%s: %q, erwartet %q", name, got, c.want)
		}
	}
}

// Untertitel in alten Zeichensätzen müssen lesbar bleiben, auch wenn ein verwandter erkannt wird.
func TestLegacySubtitles(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		enc  *charmap.Charmap
		text string
	}{
		"Griechisch":   {charmap.Windows1253, "Καλημέρα κόσμε, αυτό είναι ένας υπότιτλος. Η γρήγορη καφέ αλεπού πηδάει πάνω από το τεμπέλικο σκυλί."},
		"Griechisch 7": {charmap.ISO8859_7, "Καλημέρα κόσμε, αυτό είναι ένας υπότιτλος. Η γρήγορη καφέ αλεπού πηδάει πάνω από το τεμπέλικο σκυλί."},
		"Russisch":     {charmap.Windows1251, "Доброе утро, это субтитры к фильму. Быстрая лиса перепрыгнула через ленивую собаку."},
		"Deutsch":      {charmap.Windows1252, "Schöne Grüße aus Köln. Wir müssen über das Gespräch reden, bevor es zu spät für uns wäre."},
		"Polnisch":     {charmap.Windows1250, "Dzień dobry, to są napisy do filmu. Szybki lis przeskoczył nad leniwym psem, więc zrób coś."},
	} {
		in, err := c.enc.NewEncoder().String(strings.Repeat(c.text+"\n", 8))
		if err != nil {
			t.Fatal(name, err)
		}
		out, charset, ok := ToUTF8([]byte(in))
		if !ok || !strings.Contains(string(out), c.text) {
			t.Errorf("%s: %s: %.80q", name, charset, out)
		}
	}
}

func TestDecodeUnknown(t *testing.T) {
	t.Parallel()
	in := []byte("abc\xF5")
	if out, ok := Decode(in, "viscii"); ok || string(out) != string(in) {
		t.Errorf("%q %v", out, ok)
	}
	if out, ok := Decode([]byte("\xDEmaz"), "x-mac-ce"); !ok || string(out) != "řmaz" {
		t.Errorf("%q %v", out, ok)
	}
}

func FuzzDetect(f *testing.F) {
	f.Add([]byte("\x1b$B$3~{\x81\x82\xFF"))
	f.Fuzz(func(_ *testing.T, b []byte) { ToUTF8(b) })
}
