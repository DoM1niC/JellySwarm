package images

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"math"
	"testing"
	"time"
)

type tag struct {
	id, kind uint16
	data     []byte
}

// exifBlock baut die Verzeichnisse Hauptteil, Exif und GPS hintereinander.
func exifBlock(o binary.AppendByteOrder, order string, main, exif, gps []tag) []byte {
	b := append([]byte(order), 0, 0, 0, 0, 0, 0)
	put := func(l []tag, links ...uint16) (at uint32, slots map[uint16]int) {
		at, slots = uint32(len(b)), map[uint16]int{}
		for _, x := range links {
			l = append(l, tag{x, 4, make([]byte, 4)})
		}
		b = o.AppendUint16(b, uint16(len(l)))
		fields := len(b)
		b = append(b, make([]byte, 12*len(l)+4)...)
		for i, x := range l {
			e, width := fields+12*i, map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 7: 1, 10: 8}[x.kind]
			copy(b[e:], o.AppendUint32(o.AppendUint16(o.AppendUint16(nil, x.id), x.kind), uint32(len(x.data)/width)))
			if slots[x.id] = e + 8; len(x.data) <= 4 {
				copy(b[e+8:], x.data)
			} else {
				copy(b[e+8:], o.AppendUint32(nil, uint32(len(b))))
				b = append(b, x.data...)
			}
		}
		return
	}
	copy(b[2:], o.AppendUint16(nil, 42))
	copy(b[4:], o.AppendUint32(nil, 8))
	_, slots := put(main, 0x8769, 0x8825)
	at, _ := put(exif)
	copy(b[slots[0x8769]:], o.AppendUint32(nil, at))
	at, _ = put(gps)
	copy(b[slots[0x8825]:], o.AppendUint32(nil, at))
	return b
}

func TestReadPhoto(t *testing.T) {
	t.Parallel()
	var pic bytes.Buffer
	if err := jpeg.Encode(&pic, quadrants(160, 80), nil); err != nil {
		t.Fatal(err)
	}
	with := func(kind byte, data []byte) []byte {
		b := append([]byte{0xFF, 0xD8, 0xFF, kind}, binary.BigEndian.AppendUint16(nil, uint16(len(data)+2))...)
		return append(append(b, data...), pic.Bytes()[2:]...)
	}
	near := func(what string, got *float64, want float64) {
		t.Helper()
		if got == nil || math.Abs(*got-want) > 1e-6 {
			t.Errorf("%s: %v statt %v", what, got, want)
		}
	}
	for name, o := range map[string]binary.AppendByteOrder{"II": binary.LittleEndian, "MM": binary.BigEndian} {
		short := func(v uint16) []byte { return o.AppendUint16(nil, v) }
		ratio := func(l ...uint32) (b []byte) {
			for _, v := range l {
				b = o.AppendUint32(b, v)
			}
			return b
		}
		block := exifBlock(o, name,
			[]tag{{0x010F, 2, []byte("Canon\x00")}, {0x0110, 2, []byte("EOS R5\x00")}, {0x0112, 3, short(6)}, {0x0131, 2, []byte("GIMP\x00")}, {0x0132, 2, []byte("2024:05:06 07:08:09\x00")}},
			[]tag{{0x829A, 5, ratio(1, 250)}, {0x920A, 5, ratio(50, 1)}, {0x9202, 5, ratio(4, 1)}, {0x9201, 10, ratio(uint32(0xFFFFFFFE), 1)}, {0x8827, 3, short(400)},
				{0x9003, 2, []byte("2023:08:01 18:30:00\x00")}, {0x9286, 7, []byte("ASCII\x00\x00\x00Am See\x00\x07")}},
			[]tag{{1, 2, []byte("N\x00")}, {2, 5, ratio(48, 1, 30, 1, 0, 1)}, {3, 2, []byte("W\x00")}, {4, 5, ratio(11, 1, 15, 1, 36, 1)}, {5, 1, []byte{1}}, {6, 5, ratio(25, 2)}})
		p, err := ReadPhoto(writeBytes(t, "a.jpg", with(0xE1, append([]byte("Exif\x00\x00"), block...))))
		if err != nil {
			t.Fatal(err)
		}
		if p.Size != (Size{160, 80}) || p.Orientation != 6 || p.Make != "Canon" || p.Model != "EOS R5" || p.Software != "GIMP" || p.Comment != "Am See" ||
			!p.Taken.Equal(time.Date(2023, 8, 1, 18, 30, 0, 0, time.UTC)) || p.ISO == nil || *p.ISO != 400 {
			t.Errorf("%s: %+v", name, p)
		}
		near("Belichtung", p.ExposureTime, 1.0/250)
		near("Brennweite", p.FocalLength, 50)
		near("Blende", p.Aperture, 4)
		near("Verschluss", p.Shutter, -2)
		near("Breite", p.Latitude, 48.5)
		near("Länge", p.Longitude, -11.26)
		near("Höhe", p.Altitude, -12.5)
		// Abgeschnittene und verdrehte Angaben dürfen nie abstürzen.
		for n := range block {
			(&Photo{}).readExif(block[:n])
			bad := bytes.Clone(block)
			bad[n] ^= 0xFF
			(&Photo{}).readExif(bad)
		}
	}
	p, err := ReadPhoto(writeBytes(t, "b.jpg", with(0xFE, []byte("Lavc62.28.103\x00"))))
	if err != nil || p.Comment != "Lavc62.28.103" || p.Orientation != 0 || p.Make != "" || !p.Taken.IsZero() || p.ISO != nil {
		t.Errorf("%+v %v", p, err)
	}
	if _, err := ReadPhoto(writeBytes(t, "c.jpg", []byte("kein Bild"))); err == nil {
		t.Error("kein Fehler")
	}
}
