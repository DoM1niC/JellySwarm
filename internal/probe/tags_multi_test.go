package probe

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func id3Frame(version byte, id string, body []byte) []byte {
	size := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	if version == 4 {
		n := len(body)
		size = []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
	}
	return slices.Concat([]byte(id), size, []byte{0, 0}, body)
}

func id3Tag(version byte, frames ...[]byte) []byte {
	b := append(slices.Concat(frames...), make([]byte, 64)...)
	n := len(b)
	return append([]byte{'I', 'D', '3', version, 0, 0, byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}, b...)
}

func utf16Text(parts ...string) []byte {
	var b []byte
	for i, p := range parts {
		if i > 0 {
			b = append(b, 0, 0)
		}
		b = append(b, 0xff, 0xfe)
		for _, u := range utf16.Encode([]rune(p)) {
			b = binary.LittleEndian.AppendUint16(b, u)
		}
	}
	return append([]byte{1}, b...)
}

func vorbisComment(l ...string) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 4)
	b = append(b, "test"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(l)))
	for _, v := range l {
		b = append(binary.LittleEndian.AppendUint32(b, uint32(len(v))), v...)
	}
	return b
}

func oggPage(serial uint32, packets ...[]byte) []byte {
	var lacing, body []byte
	for _, p := range packets {
		for n := len(p); ; n -= 255 {
			lacing = append(lacing, byte(min(n, 255)))
			if n < 255 {
				break
			}
		}
		body = append(body, p...)
	}
	h := make([]byte, 27)
	copy(h, "OggS")
	binary.LittleEndian.PutUint32(h[14:], serial)
	h[26] = byte(len(lacing))
	return slices.Concat(h, lacing, body)
}

func atom(name string, body ...[]byte) []byte {
	b := slices.Concat(body...)
	return slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(len(b)+8)), []byte(name), b)
}

func TestMultiTags(t *testing.T) {
	t.Parallel()
	data := func(v string) []byte { return atom("data", make([]byte, 8), []byte(v)) }
	long := strings.Repeat("x", 700)
	for name, c := range map[string]struct {
		file []byte
		want map[string][]string
	}{
		"ID3v2.4": {id3Tag(4, id3Frame(4, "TPE1", []byte("\x03Aé\x00B/C")), id3Frame(4, "TCON", utf16Text("Röck", "Pop")), id3Frame(4, "TPE2", []byte("\x03Einer")),
			id3Frame(4, "TXXX", []byte("\x03ARTISTS\x00A\x00B")), id3Frame(4, "UFID", []byte("http://musicbrainz.org\x00abc"))),
			map[string][]string{"artist": {"Aé", "B/C"}, "genre": {"Röck", "Pop"}, "artists": {"A", "B"}, "ufid:http://musicbrainz.org": {"abc"}}},
		"ID3v2.3 kennt nur einen Wert": {id3Tag(3, id3Frame(3, "TPE1", []byte("\x00A\x00B"))), map[string][]string{}},
		"FLAC": {slices.Concat([]byte("fLaC"), []byte{0x84, 0, 0, byte(len(vorbisComment("ARTIST=A", "artist=B", "ALBUMARTIST=X", "TITLE=T")))}, vorbisComment("ARTIST=A", "artist=B", "ALBUMARTIST=X", "TITLE=T")),
			map[string][]string{"artist": {"A", "B"}}},
		"Ogg": {slices.Concat(oggPage(7, []byte("\x01vorbis....")), oggPage(9, []byte("fremd")), oggPage(7, append([]byte("\x03vorbis"), vorbisComment("GENRE=A", "X="+long, "GENRE=B")...))),
			map[string][]string{"genre": {"A", "B"}}},
		"Ogg mit leeren Seiten": {slices.Concat(oggPage(7), oggPage(7, []byte("\x01vorbis....")), oggPage(7), oggPage(7, append([]byte("\x03vorbis"), vorbisComment("GENRE=A", "GENRE=B")...))),
			map[string][]string{"genre": {"A", "B"}}},
		"MP4": {slices.Concat(atom("ftyp", []byte("M4A \x00\x00\x00\x00")), atom("moov", atom("udta", atom("meta", make([]byte, 4), atom("ilst",
			atom("\xa9ART", data("A"), data("B")), atom("----", atom("mean", make([]byte, 4)), atom("name", make([]byte, 4), []byte("ARTISTS")), data("C"), data("D"))))))),
			map[string][]string{"artist": {"A", "B"}, "artists": {"C", "D"}}},
		"zu kurz": {[]byte("ID3"), map[string][]string{}},
	} {
		path := filepath.Join(t.TempDir(), "datei")
		if err := os.WriteFile(path, c.file, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := MultiTags(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) && len(got)+len(c.want) > 0 {
			t.Errorf("%s: %v, erwartet %v", name, got, c.want)
		}
	}
}

// Übernommen aus AtlFlacRegressionTests: Die Längenangabe im Kommentar ist größer als die Datei.
func TestMultiTagsMalformedFlac(t *testing.T) {
	t.Parallel()
	b := slices.Concat([]byte("fLaC"), []byte{0, 0, 0, 34}, make([]byte, 34), []byte{0x84, 0, 1, 200}, []byte{0, 4, 0, 0}, make([]byte, 452))
	if m, err := readMultiTags(bytes.NewReader(b), int64(len(b))); err != nil || len(m) != 0 {
		t.Errorf("%v, %v", m, err)
	}
	huge := slices.Concat([]byte("fLaC"), []byte{0x84, 0xff, 0xff, 0xff}, bytes.Repeat([]byte{0xff}, 100))
	if m, err := readMultiTags(bytes.NewReader(huge), int64(len(huge))); err != nil || len(m) != 0 {
		t.Errorf("%v, %v", m, err)
	}
}

// Ein abgebrochener Download darf das Einlesen nicht aufhalten: Jede Länge muss ein Ende finden.
func TestMultiTagsTruncated(t *testing.T) {
	t.Parallel()
	for name, b := range map[string][]byte{
		"Ogg":  slices.Concat(oggPage(7, []byte("\x01vorbis....")), oggPage(9, []byte("fremd")), oggPage(7, append([]byte("\x03vorbis"), vorbisComment("GENRE=A", "GENRE=B")...))),
		"FLAC": slices.Concat([]byte("fLaC"), []byte{0x84, 0, 0, 40}, vorbisComment("ARTIST=A", "ARTIST=B")),
		"ID3":  id3Tag(4, id3Frame(4, "TPE1", []byte("\x03A\x00B"))),
		"MP4":  slices.Concat(atom("ftyp", make([]byte, 8)), atom("moov", atom("udta", atom("meta", make([]byte, 4), atom("ilst", atom("\xa9ART", atom("data", make([]byte, 8), []byte("A")))))))),
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for n := range b {
				_, _ = readMultiTags(bytes.NewReader(b[:n]), int64(n))
				_, _ = readMultiTags(bytes.NewReader(b[:n]), int64(len(b))) // Datei schrumpft während des Lesens
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: hängt", name)
		}
	}
}

func FuzzMultiTags(f *testing.F) {
	f.Add(id3Tag(4, id3Frame(4, "TPE1", []byte("\x03A\x00B"))))
	f.Add(slices.Concat([]byte("fLaC"), []byte{0x84, 0, 0, 40}, vorbisComment("ARTIST=A", "ARTIST=B")))
	f.Add(oggPage(1))
	f.Add(oggPage(1, []byte("\x01vorbis"), append([]byte("\x03vorbis"), vorbisComment("A=B")...)))
	f.Add(slices.Concat(atom("ftyp", make([]byte, 8)), atom("moov", atom("udta", atom("meta", make([]byte, 4), atom("ilst"))))))
	f.Fuzz(func(t *testing.T, b []byte) {
		defer time.AfterFunc(5*time.Second, func() { panic("hängt") }).Stop() // einen Hänger meldet der Fuzzer sonst nicht
		_, _ = readMultiTags(bytes.NewReader(b), int64(len(b)))
	})
}

func rar4Block(typ byte, flags uint16, size uint16, rest []byte) []byte {
	b := binary.LittleEndian.AppendUint16([]byte{0, 0, typ}, flags)
	return append(binary.LittleEndian.AppendUint16(b, size), rest...)
}

func TestPages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	for _, n := range []string{"a/", "a/1.jpg", "a/2.jpg"} {
		if _, err := zw.Create(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = zw.Close()
	var a bytes.Buffer
	tw := tar.NewWriter(&a)
	for _, n := range []string{"1.jpg", "2.jpg", "3.jpg"} {
		_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: 1, Format: tar.FormatUSTAR})
		_, _ = tw.Write([]byte("x"))
	}
	_ = tw.Close()

	file := func(flags uint16) []byte { // Kopf 32 Byte, danach 5 Byte Inhalt
		rest := make([]byte, 25)
		binary.LittleEndian.PutUint32(rest, 5)
		return append(rar4Block(0x74, 0x8000|flags, 32, rest), "inhal"...)
	}
	rar4 := slices.Concat([]byte("Rar!\x1a\x07\x00"), rar4Block(0x73, 0, 13, make([]byte, 6)), file(0), file(0xe0), file(0), rar4Block(0x7b, 0x4000, 7, nil))
	block5 := func(body ...byte) []byte { return append([]byte{0, 0, 0, 0, byte(len(body))}, body...) }
	rar5 := slices.Concat([]byte("Rar!\x1a\x07\x01\x00"), block5(1, 0, 0), append(block5(2, 2, 3, 0, 0), "abc"...), block5(2, 0, 1), block5(5, 0, 0))

	var packed bytes.Buffer
	pw := zlib.NewWriter(&packed)
	_, _ = pw.Write([]byte("1 0 <</Type/Catalog>> 2 40 <</Kids[3 0 R]/Type /Pages/Count 12>>"))
	_ = pw.Close()
	for name, c := range map[string]struct {
		path string
		want int
	}{
		"zip":  {write("a.cbz", z.Bytes()), 2},
		"tar":  {write("a.cbt", a.Bytes()), 3},
		"rar4": {write("a.cbr", rar4), 2},
		"rar5": {write("b.cbr", rar5), 1},
		"pdf":  {write("a.pdf", []byte("%PDF-1.4\n1 0 obj<</Type/Pages/Count 7/Kids[<</X<</Count 99>>>>]>>endobj 2 0 obj<</Type/Pages /Parent 1 0 R/Count 3>>endobj")), 7},
		"pdf5": {write("b.pdf", append([]byte("%PDF-1.5\n5 0 obj<</Type/ObjStm/N 2/First 9/Length 80>>stream\r\n"), packed.Bytes()...)), 12},
	} {
		if n, err := Pages(t.Context(), c.path); err != nil || n != c.want {
			t.Errorf("%s: %d Seiten, erwartet %d (%v)", name, n, c.want, err)
		}
	}
	for name, b := range map[string][]byte{"7z": []byte("7z\xbc\xaf\x27\x1c rest"), "leer": nil, "pdf": []byte("%PDF-1.4 nichts")} {
		if _, err := Pages(t.Context(), write("x", b)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Pages(t.Context(), write("y", append([]byte("Rar!\x1a\x07\x00"), rar4Block(0x73, 0x80, 13, make([]byte, 6))...))); err == nil {
		t.Error("verschlüsseltes Archiv ohne Fehler")
	}

	// Viele Verweise auf denselben gepackten Inhalt: Er wird nur einmal gelesen.
	packed.Reset()
	pw = zlib.NewWriter(&packed)
	_, _ = pw.Write(append([]byte("<</Type/Pages/Count 5>>"), make([]byte, 4<<20)...))
	_ = pw.Close()
	group := strings.Repeat("/Type/ObjStm ", 300) + "stream\n" + packed.String()
	path, at := write("c.pdf", []byte("%PDF-1.5\n"+strings.Repeat(group, 10))), time.Now()
	if n, err := Pages(t.Context(), path); n != 5 || err != nil || time.Since(at) > 3*time.Second {
		t.Errorf("gleiche Inhalte: %d Seiten nach %v, %v", n, time.Since(at), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Pages(ctx, path); !errors.Is(err, context.Canceled) {
		t.Errorf("abgebrochen: %v", err)
	}
}

func FuzzPages(f *testing.F) {
	f.Add([]byte("Rar!\x1a\x07\x00\x00\x00\x73\x00\x00\x0d\x00"))
	f.Add([]byte("Rar!\x1a\x07\x01\x00\x00\x00\x00\x00\x03\x01\x00\x00"))
	f.Add([]byte("%PDF-1.4\n<</Type/Pages/Count 7>>"))
	f.Fuzz(func(t *testing.T, b []byte) {
		defer time.AfterFunc(5*time.Second, func() { panic("hängt") }).Stop()
		_, _ = rar4Entries(t.Context(), bytes.NewReader(b), int64(len(b)))
		_, _ = rar5Entries(t.Context(), bytes.NewReader(b), int64(len(b)))
		_, _ = pdfPages(t.Context(), bytes.NewReader(b), int64(len(b)))
	})
}

func TestLoudness(t *testing.T) {
	t.Parallel()
	needFFmpeg(t)
	s := newService(t, nil)
	dir := t.TempDir()
	loud, quiet := filepath.Join(dir, "a'b.flac"), filepath.Join(dir, "leise.flac")
	for p, volume := range map[string]string{loud: "0dB", quiet: "-20dB"} {
		if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=1000:duration=5,volume="+volume, "file:"+p); err != nil {
			t.Fatal(err)
		}
	}
	a, err := s.Loudness(t.Context(), loud)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Loudness(t.Context(), quiet)
	if err != nil || math.Abs(a-b-20) > 0.5 {
		t.Errorf("laut %v, leise %v (%v)", a, b, err)
	}
	if both, err := s.Loudness(t.Context(), loud, quiet); err != nil || both > a || both < b {
		t.Errorf("zusammen %v zwischen %v und %v (%v)", both, a, b, err)
	}
	if _, err := s.Loudness(t.Context(), dir+"/x\nfile '/etc/passwd'", loud); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Zeilenumbruch im Pfad: %v", err)
	}
	if _, err := s.Loudness(t.Context(), filepath.Join(dir, "fehlt.flac")); err == nil {
		t.Error("fehlende Datei ohne Fehler")
	}
}
