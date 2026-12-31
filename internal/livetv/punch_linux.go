package livetv

import (
	"os"
	"syscall"
)

// punch gibt einen Bereich der Datei frei, ohne ihre Länge zu ändern (FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE).
func punch(f *os.File, from, n int64) error { return syscall.Fallocate(int(f.Fd()), 3, from, n) }
