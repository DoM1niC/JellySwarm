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
	"io"
	"os"
	"regexp"
	"strconv"
)

const (
	maxBookEntries = 100_000
	maxBookBlocks  = 1_000_000 // Köpfe eines RAR-Archivs, auch solche ohne Datei
	maxPDFStreams  = 20_000
	maxPDFUnpacked = 512 << 20 // entpackte Objekte eines PDFs zusammen
	maxPDFSearch   = 1 << 30   // Bytes, in denen nach den Grenzen der Knoten gesucht wird
)

// Pages zählt die Seiten eines Comics (Bilder im ZIP-, TAR- oder RAR-Archiv) oder PDFs. Entscheidend ist der Inhalt, nicht die Endung.
// 7z lässt sich nicht lesen (ErrUnsupported).
func Pages(ctx context.Context, path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	head := make([]byte, 512)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("PK")):
		z, err := zip.NewReader(f, st.Size())
		if err != nil {
			return 0, err
		}
		n := 0
		for _, e := range z.File {
			if !e.FileInfo().IsDir() {
				n++
			}
		}
		return n, nil
	case bytes.HasPrefix(head, []byte("Rar!\x1a\x07\x00")):
		return rar4Entries(ctx, f, st.Size())
	case bytes.HasPrefix(head, []byte("Rar!\x1a\x07\x01\x00")):
		return rar5Entries(ctx, f, st.Size())
	case bytes.Contains(head, []byte("%PDF-")):
		return pdfPages(ctx, f, st.Size())
	case len(head) >= 262 && string(head[257:262]) == "ustar":
		t := tar.NewReader(f)
		for n := 0; ; {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			e, err := t.Next()
			if errors.Is(err, io.EOF) || n >= maxBookEntries {
				return n, nil
			}
			if err != nil {
				return 0, err
			}
			if e.Typeflag == tar.TypeReg {
				n++
			}
		}
	}
	return 0, fmt.Errorf("%w: Seiten zählen", ErrUnsupported)
}

var errArchive = errors.New("beschädigtes oder verschlüsseltes Archiv")

func rar4Entries(ctx context.Context, r io.ReaderAt, size int64) (n int, err error) {
	at := int64(7)
	for blocks := 0; at+7 <= size && n < maxBookEntries && blocks < maxBookBlocks; blocks++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		var h [36]byte
		k, err := r.ReadAt(h[:], at)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		typ, flags, length := h[2], binary.LittleEndian.Uint16(h[3:]), int64(binary.LittleEndian.Uint16(h[5:]))
		if length < 7 || typ == 0x73 && flags&0x80 != 0 {
			return 0, errArchive
		}
		if flags&0x8000 != 0 || typ == 0x74 {
			if k < 32 && typ == 0x74 || k < 11 {
				return 0, errArchive
			}
			length += int64(binary.LittleEndian.Uint32(h[7:]))
		}
		switch typ {
		case 0x74:
			if flags&0x100 != 0 {
				length += int64(binary.LittleEndian.Uint32(h[32:])&0x7fffffff) << 32
			}
			if flags&0xe0 != 0xe0 { // kein Ordner
				n++
			}
		case 0x7b:
			return n, nil
		}
		if length <= 0 {
			return 0, errArchive
		}
		at += length
	}
	return n, nil
}

func rar5Entries(ctx context.Context, r io.ReaderAt, size int64) (n int, err error) {
	at := int64(8)
	for blocks := 0; at+7 <= size && n < maxBookEntries && blocks < maxBookBlocks; blocks++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		b := make([]byte, 64) // reicht für die Felder am Anfang jedes Kopfes
		k, err := r.ReadAt(b, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		b = b[:k]
		pos, bad := 4, false
		number := func() int64 {
			var v uint64
			for shift := 0; shift < 63; shift += 7 {
				if pos >= len(b) {
					break
				}
				c := b[pos]
				pos++
				v |= uint64(c&0x7f) << shift
				if c&0x80 == 0 {
					return int64(v & 0x7fffffffffffffff)
				}
			}
			bad = true
			return 0
		}
		length := number()
		start := int64(pos)
		typ, flags := number(), number()
		if flags&1 != 0 {
			number()
		}
		var data int64
		if flags&2 != 0 {
			data = number()
		}
		if typ == 2 && number()&1 == 0 {
			n++
		}
		switch {
		case typ == 5:
			return n, nil
		case bad || typ == 4 || length <= 0 || length > 2<<20 || data > size:
			return 0, errArchive
		}
		at += start + length + data
	}
	return n, nil
}

var (
	pdfTree    = regexp.MustCompile(`/Type\s*/Pages\b`)
	pdfCount   = regexp.MustCompile(`/Count\s+(\d{1,7})\b`)
	pdfStream  = regexp.MustCompile(`/Type\s*/ObjStm\b`)
	pdfContent = regexp.MustCompile(`stream\r?\n`)
)

// pdfPages sucht den obersten Knoten des Seitenbaums: Er hat die größte Zahl. Neuere PDFs verstecken ihn in gepackten Objekten. Sind die Grenzen
// erreicht, gilt das bis dahin Gefundene.
func pdfPages(ctx context.Context, r io.ReaderAt, size int64) (int, error) {
	const window, overlap = 4 << 20, 512 << 10 // ein Knoten kann viele Verweise enthalten
	best, search, unpacked := 0, maxPDFSearch, int64(0)
	seen := map[int64]bool{} // Anfänge schon entpackter Objekte
	buf := make([]byte, window)
	var obj bytes.Buffer
	for at := int64(0); at < size; at += window - overlap {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.ReadAt(buf, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		b := buf[:n]
		best = max(best, pdfTreeCount(b, &search))
		for _, m := range pdfStream.FindAllIndex(b, -1) {
			if len(seen) >= maxPDFStreams || unpacked >= maxPDFUnpacked {
				break
			}
			c := pdfContent.FindIndex(b[m[1]:min(len(b), m[1]+4096)])
			if c == nil {
				continue
			}
			start := at + int64(m[1]+c[1])
			if seen[start] {
				continue
			}
			seen[start] = true
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			z, err := zlib.NewReader(io.NewSectionReader(r, start, size))
			if err != nil {
				continue
			}
			obj.Reset()
			n, _ := io.Copy(&obj, io.LimitReader(z, window))
			unpacked += n
			best = max(best, pdfTreeCount(obj.Bytes(), &search))
		}
	}
	if best == 0 {
		return 0, fmt.Errorf("%w: PDF ohne lesbaren Seitenbaum", ErrUnsupported)
	}
	return best, nil
}

// pdfTreeCount liefert die größte Seitenzahl in b; search zählt herunter, wie viel dafür noch durchsucht werden darf.
func pdfTreeCount(b []byte, search *int) (best int) {
	for _, m := range pdfTree.FindAllIndex(b, 10_000) {
		if *search <= 0 {
			break
		}
		start, end := pdfDict(b, m[0])
		*search -= end - start
		if c := pdfCount.FindSubmatch(b[start:end]); c != nil {
			n, _ := strconv.Atoi(string(c[1]))
			best = max(best, n)
		}
	}
	return best
}

// pdfDict liefert die Grenzen des Verzeichnisses um die Stelle i.
func pdfDict(b []byte, i int) (start, end int) {
	const limit = 512 << 10
	start, end = max(0, i-limit), min(len(b), i+limit)
	depth := 0
	for p := i; p > start+1; p-- {
		if b[p-1] == '>' && b[p-2] == '>' {
			depth++
			p--
		} else if b[p-1] == '<' && b[p-2] == '<' {
			if depth == 0 {
				start = p - 2
				break
			}
			depth--
			p--
		}
	}
	depth = 0
	for p := i; p+1 < end; p++ {
		if b[p] == '<' && b[p+1] == '<' {
			depth++
			p++
		} else if b[p] == '>' && b[p+1] == '>' {
			if depth == 0 {
				end = p
				break
			}
			depth--
			p++
		}
	}
	return start, end
}
