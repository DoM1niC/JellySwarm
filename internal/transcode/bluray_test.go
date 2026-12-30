package transcode

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// playlist baut eine .mpls-Datei aus Clips mit Anfang und Ende in 45-kHz-Schritten.
func playlist(clips ...[3]any) []byte {
	b := append([]byte("MPLS0200"), make([]byte, 32)...)
	binary.BigEndian.PutUint32(b[8:], 40)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint16(b, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(len(clips)))
	b = binary.BigEndian.AppendUint16(b, 0)
	for _, c := range clips {
		b = binary.BigEndian.AppendUint16(b, 24)
		b = append(b, c[0].(string)+"M2TS\x00\x01\x00"...)
		b = binary.BigEndian.AppendUint32(b, uint32(c[1].(int)*45000))
		b = binary.BigEndian.AppendUint32(b, uint32(c[2].(int)*45000))
		b = append(b, 0, 0, 0, 0)
	}
	return b
}

func TestBluRayFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, b []byte) {
		t.Helper()
		p := filepath.Join(dir, "BDMV", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := BluRayFiles(dir); err == nil {
		t.Error("leerer Ordner")
	}
	write("PLAYLIST/00000.mpls", playlist([3]any{"00009", 0, 10}))
	write("PLAYLIST/00001.mpls", playlist([3]any{"00001", 0, 30}, [3]any{"00001", 0, 30}, [3]any{"00001", 0, 30})) // Schleife
	write("PLAYLIST/00002.mpls", playlist([3]any{"00005", 10, 40}, [3]any{"00003", 0, 25}))
	write("PLAYLIST/00003.mpls", playlist([3]any{"00004", 0, 50}))
	write("PLAYLIST/00004.mpls", playlist([3]any{"../..", 0, 900}))
	write("PLAYLIST/00005.mpls", playlist([3]any{"00004", 0, 900})[:60])
	write("PLAYLIST/00006.mpls", []byte("MPLS"))
	write("STREAM/00003.M2TS", nil)
	write("STREAM/00005.m2ts", nil)
	got, err := BluRayFiles(dir)
	stream := filepath.Join(dir, "BDMV", "STREAM")
	if want := []string{filepath.Join(stream, "00005.m2ts"), filepath.Join(stream, "00003.M2TS")}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v %v statt %v", got, err, want)
	}
}

func FuzzPlaylist(f *testing.F) {
	f.Add(playlist([3]any{"00005", 10, 40}, [3]any{"00003", 0, 25}))
	f.Fuzz(func(t *testing.T, b []byte) {
		clips, length, _, err := parsePlaylist(b)
		if err == nil && (length < 0 || len(clips) > 65535) {
			t.Error(clips, length)
		}
	})
}
