package resolve

import (
	"io/fs"
	"syscall"
	"time"
)

func sysInfo(info fs.FileInfo) (id FileID, changed time.Time) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	if st.Ino != 0 { // manche Netzlaufwerke kennen keine Nummern
		id = FileID{uint64(st.Dev), st.Ino}
	}
	return id, time.Unix(st.Ctim.Unix())
}
