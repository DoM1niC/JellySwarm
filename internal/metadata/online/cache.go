package online

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	memoryLimit   = 32 << 20
	sweepInterval = 6 * time.Hour
)

// cache hält Antworten im Arbeitsspeicher (zuletzt benutzte zuerst) und als JSON-Dateien. Das Änderungsdatum
// einer Datei ist ihr Ablaufdatum, eine leere Datei heißt „gibt es beim Anbieter nicht“.
type cache struct {
	dir string
	now func() time.Time

	mu    sync.Mutex
	items map[string]*list.Element
	order *list.List
	size  int
	swept time.Time
}

type cacheEntry struct {
	key     string
	body    []byte
	expires time.Time
}

func newCache(dir string) *cache {
	return &cache{dir: dir, now: time.Now, items: map[string]*list.Element{}, order: list.New()}
}

func (c *cache) path(source, key string) string {
	h := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, source, hex.EncodeToString(h[:16])+".json")
}

// get liefert (nil, true) für „gibt es nicht“.
func (c *cache) get(source, key string) ([]byte, bool) {
	k := source + "\x00" + key
	c.mu.Lock()
	if e, ok := c.items[k]; ok {
		v := e.Value.(*cacheEntry)
		if c.now().Before(v.expires) {
			c.order.MoveToFront(e)
			c.mu.Unlock()
			return v.body, true
		}
		c.drop(e)
	}
	c.mu.Unlock()
	if c.dir == "" {
		return nil, false
	}
	p := c.path(source, key)
	st, err := os.Stat(p)
	if err != nil || !c.now().Before(st.ModTime()) || st.Size() > maxBody {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	if len(b) == 0 {
		b = nil
	}
	c.remember(k, b, st.ModTime())
	return b, true
}

func (c *cache) put(source, key string, body []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	expires := c.now().Add(ttl)
	c.remember(source+"\x00"+key, body, expires)
	if c.dir == "" {
		return nil
	}
	c.sweep()
	p := c.path(source, key)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), "neu-*")
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chtimes(f.Name(), expires, expires)
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func (c *cache) remember(k string, body []byte, expires time.Time) {
	if len(body) > memoryLimit/8 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[k]; ok {
		c.drop(e)
	}
	c.items[k] = c.order.PushFront(&cacheEntry{k, body, expires})
	c.size += len(k) + len(body)
	for c.size > memoryLimit {
		c.drop(c.order.Back())
	}
}

func (c *cache) drop(e *list.Element) {
	v := c.order.Remove(e).(*cacheEntry)
	delete(c.items, v.key)
	c.size -= len(v.key) + len(v.body)
}

// sweep löscht ab und zu abgelaufene Dateien.
func (c *cache) sweep() {
	c.mu.Lock()
	now := c.now()
	due := now.Sub(c.swept) > sweepInterval
	if due {
		c.swept = now
	}
	c.mu.Unlock()
	if !due {
		return
	}
	go func() {
		defer rescue.Log(nil, "Aufräumen des Zwischenspeichers")
		_ = filepath.WalkDir(c.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			// Eine Stunde Abstand, damit angefangene Dateien eines anderen Aufrufs nicht verschwinden.
			if st, err := d.Info(); err == nil && now.Sub(st.ModTime()) > time.Hour {
				_ = os.Remove(p)
			}
			return nil
		})
	}()
}
