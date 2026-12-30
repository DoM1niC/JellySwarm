//go:build !linux

package resolve

import (
	"io/fs"
	"time"
)

func sysInfo(fs.FileInfo) (id FileID, changed time.Time) { return }
