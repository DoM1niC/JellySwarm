package transcode

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxPlaylists     = 2000
	maxPlaylistBytes = 4 << 20
	shortPlaylist    = 20 * time.Second // kürzere sind Menüs und Logos (Vorgabe von BDInfo)
)

var errPlaylist = errors.New("Blu-ray-Spielliste nicht lesbar")

// BluRayFiles nennt die .m2ts-Dateien des Hauptfilms in Abspielreihenfolge: die der längsten Spielliste ohne Schleifen (BdInfoExaminer).
func BluRayFiles(dir string) ([]string, error) {
	if d := filepath.Join(dir, "BDMV"); isDir(d) {
		dir = d
	}
	entries, err := os.ReadDir(filepath.Join(dir, "PLAYLIST"))
	if err != nil {
		return nil, err
	}
	var best []string
	var longest time.Duration
	for n, e := range entries {
		if n == maxPlaylists {
			break
		}
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".mpls") {
			continue
		}
		b, err := readLimited(filepath.Join(dir, "PLAYLIST", e.Name()), maxPlaylistBytes)
		if err != nil {
			continue
		}
		clips, length, loops, err := parsePlaylist(b)
		if err == nil && !loops && length >= shortPlaylist && length > longest {
			best, longest = clips, length
		}
	}
	if len(best) == 0 {
		return nil, fmt.Errorf("%w: keine Spielliste mit Hauptfilm", errPlaylist)
	}
	files := make([]string, len(best))
	for i, c := range best {
		files[i] = filepath.Join(dir, "STREAM", c+".m2ts")
		if !fileExists(files[i]) {
			files[i] = filepath.Join(dir, "STREAM", c+".M2TS")
		}
	}
	return files, nil
}

func isDir(p string) bool { i, err := os.Stat(p); return err == nil && i.IsDir() }

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// parsePlaylist liest eine .mpls-Datei: Clips, Laufzeit und ob ein Clip mehrfach von derselben Stelle an läuft. Weitere Blickwinkel zählen nicht.
func parsePlaylist(b []byte) (clips []string, length time.Duration, loops bool, err error) {
	if len(b) < 20 || string(b[:4]) != "MPLS" {
		return nil, 0, false, errPlaylist
	}
	at := int64(binary.BigEndian.Uint32(b[8:]))
	if at+10 > int64(len(b)) {
		return nil, 0, false, errPlaylist
	}
	count := int(binary.BigEndian.Uint16(b[at+6:]))
	b = b[at+10:]
	var seen []string
	for range count {
		if len(b) < 2 {
			return nil, 0, false, errPlaylist
		}
		size := int(binary.BigEndian.Uint16(b))
		if size < 20 || len(b) < 2+size {
			return nil, 0, false, errPlaylist
		}
		item := b[2 : 2+size]
		b = b[2+size:]
		name := string(item[:5])
		if strings.Trim(name, "0123456789") != "" { // wird Teil eines Pfads
			return nil, 0, false, errPlaylist
		}
		in, out := binary.BigEndian.Uint32(item[12:])&0x7FFFFFFF, binary.BigEndian.Uint32(item[16:])&0x7FFFFFFF
		if out > in {
			length += time.Duration(out-in) * time.Second / 45000
		}
		key := fmt.Sprint(name, in)
		loops = loops || slices.Contains(seen, key)
		seen, clips = append(seen, key), append(clips, name)
	}
	return clips, length, loops, nil
}
