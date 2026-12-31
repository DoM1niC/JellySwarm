package images

import (
	"os"
	"syscall"
	"time"
)

// lastUsed ist der letzte Zugriff auf eine Datei, soweit das Dateisystem ihn vermerkt.
func lastUsed(st os.FileInfo) time.Time {
	t := st.ModTime()
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		if a := time.Unix(s.Atim.Unix()); a.After(t) {
			return a
		}
	}
	return t
}

// freeSpace liefert die freien Bytes auf der Platte unter dir.
func freeSpace(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
