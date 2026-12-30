package store

import (
	"encoding/binary"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var idCounter atomic.Uint32

// orderedID ist zufällig, sortiert aber nach Entstehung (UUIDv7-artig). Bilder haben keine Reihenfolge-Spalte;
// so bleibt die Reihenfolge mehrerer Hintergrundbilder erhalten.
func orderedID() dto.ID {
	id := dto.NewID()
	binary.BigEndian.PutUint64(id[:8], uint64(time.Now().UnixMilli())<<16)
	binary.BigEndian.PutUint16(id[6:8], 0x7000)
	binary.BigEndian.PutUint32(id[8:12], idCounter.Add(1)&0x3fffffff|0x80000000)
	return id
}
