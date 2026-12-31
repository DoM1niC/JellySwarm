package images

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	maxCache = 5 << 30 // Bytes, die umgerechnete Bilder zusammen belegen dürfen
	minFree  = 2 << 30 // so viel bleibt auf der Platte frei; darunter wird nur noch ausgeliefert
)

// cache begrenzt den Ordner mit den umgerechneten Bildern. Seine Größe wird mitgezählt; durchlaufen wird er nur einmal nach dem Start und wenn die
// Grenze erreicht ist. Dann verschwindet zuerst, was am längsten niemand abgerufen hat.
type cache struct {
	dir       string
	max, free int64
	log       *slog.Logger

	mu    sync.Mutex
	size  int64
	busy  bool
	swept time.Time
}

func newCache(dir string, log *slog.Logger) *cache {
	return &cache{dir: dir, max: maxCache, free: minFree, log: log}
}

// store legt ein Bild ab, solange dafür Platz ist.
func (c *cache) store(path string, data []byte) error {
	n := int64(len(data))
	if !c.reserve(n) {
		return nil
	}
	err := writeFile(path, data)
	if err != nil {
		c.mu.Lock()
		c.size -= n
		c.mu.Unlock()
	}
	return err
}

func (c *cache) reserve(n int64) bool {
	if left, ok := freeSpace(c.dir); ok && left < c.free+n {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	full := c.size+n > c.max
	if !c.busy && (c.swept.IsZero() || full && time.Since(c.swept) > time.Minute) {
		c.busy = true
		go rescue.Do(c.log, "Aufräumen der Bilder", c.sweep)
	}
	if full {
		return false
	}
	c.size += n
	return true
}

// sweep misst den Ordner und macht ein Zehntel frei, wenn er fast voll ist.
func (c *cache) sweep() {
	c.mu.Lock()
	before := c.size
	c.mu.Unlock()
	type file struct {
		path string
		size int64
		used time.Time
	}
	var l []file
	sum := int64(0)
	_ = filepath.WalkDir(c.dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		if st, err := e.Info(); err == nil {
			l = append(l, file{p, st.Size(), lastUsed(st)})
			sum += st.Size()
		}
		return nil
	})
	if most := c.max / 10 * 9; sum > most {
		slices.SortFunc(l, func(a, b file) int { return a.used.Compare(b.used) })
		n, err := 0, error(nil)
		for _, f := range l {
			if sum <= most {
				break
			}
			if e := os.Remove(f.path); e != nil {
				err = e
				continue
			}
			sum -= f.size
			n++
		}
		c.log.Info("Zwischenspeicher für Bilder verkleinert", "gelöscht", n, "fehler", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.size, c.busy, c.swept = sum+c.size-before, false, time.Now()
}

// touch vermerkt höchstens einmal am Tag, dass ein Bild abgerufen wurde. Die Änderungszeit bleibt, denn sie steht in den Antworten.
func (c *cache) touch(path string) {
	if st, err := os.Stat(path); err == nil && time.Since(lastUsed(st)) > 24*time.Hour {
		_ = os.Chtimes(path, time.Now(), st.ModTime())
	}
}
