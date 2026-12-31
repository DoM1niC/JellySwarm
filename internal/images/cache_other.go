//go:build !linux

package images

import (
	"os"
	"time"
)

func lastUsed(st os.FileInfo) time.Time { return st.ModTime() }

func freeSpace(string) (int64, bool) { return 0, false }
