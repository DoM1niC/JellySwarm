// Package images liefert Bilder in der gewünschten Größe und Form aus, mit Zwischenspeicher auf der Platte. Vorbild sind der ImageController,
// der ImageProcessor und der Skia-Encoder des Originals.
package images

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Config sind die Einstellungen eines Processors.
type Config struct {
	CacheDir   string   // <cache>/images
	FFmpeg     string   // leer = ohne WebP, AVIF und HEIC
	RSVG       string   // rsvg-convert für SVG; leer = ffmpeg, das dafür selten gebaut ist (jellyfin-ffmpeg nicht)
	Parallel   int      // ParallelImageEncodingLimit; 0 = Anzahl der Kerne
	PreferJPEG bool     // deckende Bilder als JPEG statt WebP, wenn der Client beides nimmt: spart je neuem Bild einen Start von ffmpeg
	Fonts      []string // Ordner mit weiteren Schriften für Bibliotheks-Kacheln
	Logger     *slog.Logger
}

// Options sind die Parameter einer Anfrage; nil und leer = nicht angegeben.
type Options struct {
	Width, Height         *int
	MaxWidth, MaxHeight   *int
	FillWidth, FillHeight *int
	Quality               *int // Vorgabe 100
	Blur                  *int
	UnplayedCount         *int
	PercentPlayed         *float64
	BackgroundColor       string
	ForegroundLayer       string
	Formats               []dto.ImageFormat // siehe OutputFormats
}

// Request ist ein Bild mit den Wünschen des Clients. Modified und Source stammen aus der Datenbank; sind beide bekannt, wird für ein schon
// umgerechnetes Bild die Vorlage nicht angefasst und die Medienplatte darf schlafen.
type Request struct {
	Options
	Path     string
	Modified time.Time
	Source   Size
	Tag      string // aus der Adresse: ändert sich mit dem Bild, also darf der Client es ein Jahr behalten
}

// Result ist ein fertiges Bild.
type Result struct {
	Path        string // leer, wenn es nur im Speicher liegt
	Data        []byte // nur ohne Path
	ContentType string
	Modified    time.Time
}

// Processor rechnet Bilder um. Gleiche Anfragen werden zusammengefasst, die Zahl gleichzeitiger Umrechnungen und ihr Speicher sind begrenzt.
type Processor struct {
	cfg   Config
	log   *slog.Logger
	slots chan struct{}
	mem   *semaphore.Weighted
	webp  webPSupport
	fonts fonts
	cache *cache

	mu      sync.Mutex
	flights map[string]*flight
	failed  map[string]time.Time // Vorlagen, die sich nicht umrechnen lassen
}

const memoryBudget = maxDecode + 64<<20

// New legt einen Processor an.
func New(c Config) *Processor {
	if c.Parallel < 1 {
		c.Parallel = runtime.NumCPU()
	}
	p := &Processor{
		cfg: c, log: cmp.Or(c.Logger, slog.Default()), slots: make(chan struct{}, c.Parallel), mem: semaphore.NewWeighted(memoryBudget),
		flights: map[string]*flight{}, failed: map[string]time.Time{},
	}
	p.fonts.extra = c.Fonts
	p.cache = newCache(filepath.Join(c.CacheDir, "resized-images"), p.log)
	return p
}

// CacheTag ist das Kennzeichen eines Bildes in den Antworten (ImageTags): Pfad des Eintrags und Änderungszeit des Bildes.
func CacheTag(itemPath string, modified dto.Time) string {
	const unixEpoch = 62135596800 // Sekunden seit dem Jahr 1, ab dem .NET zählt
	ticks := (modified.Unix()+unixEpoch)*dto.TicksPerSecond + int64(modified.Nanosecond()/100)
	return dto.MD5ID(itemPath + strconv.FormatInt(ticks, 10)).String()
}

// content ist ein geöffnetes Bild.
type content struct {
	io.ReadSeekCloser
	path     string // leer, wenn es nur im Speicher liegt
	mime     string
	modified time.Time
}

type memoryFile struct{ *bytes.Reader }

func (memoryFile) Close() error { return nil }

// Process liefert das fertige Bild: aus dem Zwischenspeicher oder die Vorlage selbst, wenn sie schon passt oder sich nicht umrechnen lässt.
func (p *Processor) Process(ctx context.Context, q Request) (*Result, error) {
	c, err := p.open(ctx, &q)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	r := &Result{Path: c.path, ContentType: c.mime, Modified: c.modified}
	if c.path == "" {
		r.Data, err = io.ReadAll(c)
	}
	return r, err
}

func (p *Processor) open(ctx context.Context, q *Request) (*content, error) {
	// GIF bleibt wie im Original immer unverändert, sonst stünden Animationen still
	if q.Path == "" {
		return nil, fs.ErrNotExist
	}
	if strings.EqualFold(filepath.Ext(q.Path), ".gif") {
		return openOriginal(q.Path)
	}
	src, modified, e := q.Source, q.Modified, q.effects()
	orientation, mime := 0, ""
	inspect := func() error {
		if mime != "" {
			return nil
		}
		f, st, err := openRegular(q.Path)
		if err != nil {
			return err
		}
		defer f.Close()
		h, err := readHeader(f)
		if err != nil {
			return err
		}
		src, orientation, mime = h.size(), h.orientation, h.mime
		if modified.IsZero() {
			modified = st.ModTime()
		}
		return nil
	}
	if !src.valid() || modified.IsZero() {
		if err := inspect(); errors.Is(err, fs.ErrNotExist) {
			return nil, err
		} else if err != nil {
			return openOriginal(q.Path)
		}
	}
	quality := 100
	if q.Quality != nil {
		quality = *q.Quality
	}
	if e.none() && quality >= 90 && q.fits(src) {
		if err := inspect(); err != nil {
			return openOriginal(q.Path)
		}
		if orientation == 1 && q.fits(src) && slices.Contains(q.Formats, formatOf(mime)) {
			return openOriginal(q.Path)
		}
	}

	quality = min(max(quality, 1), maxQuality)
	formats := outputs(q.Formats)
	out := q.newSize(src)
	id := fmt.Sprintf("%s|%d", q.Path, modified.UnixNano())
	key := dto.MD5ID(fmt.Sprintf("%s|%d×%d|q%d|%v|%+v|%v|1", id, out.Width, out.Height, quality, formats, e, p.cfg.PreferJPEG)).String()
	path := "" // Bilder mit Balken, Zahl oder Unschärfe ruft kaum ein Client ab, es gibt sie aber in beliebig vielen Spielarten: Sie bleiben im Speicher
	if e.none() {
		path = filepath.Join(p.cache.dir, key[:1], key)
		if c, err := openOriginal(path); err == nil {
			p.cache.touch(path)
			return c, nil
		}
	}
	if p.hasFailed(id) {
		return openOriginal(q.Path)
	}
	data, err := p.share(ctx, key, func(ctx context.Context) ([]byte, error) { return p.render(ctx, q, &e, quality, formats, path) })
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, fs.ErrNotExist):
		return nil, err
	default:
		p.log.Warn("Bild lässt sich nicht umrechnen, das Original wird ausgeliefert", "bild", q.Path, "fehler", err)
		p.setFailed(id)
		return openOriginal(q.Path)
	}
	if path != "" {
		if c, err := openOriginal(path); err == nil {
			return c, nil
		}
	}
	return &content{memoryFile{bytes.NewReader(data)}, "", sniff(data), time.Now()}, nil
}

// openOriginal öffnet eine Datei zum Ausliefern, aber nur, wenn ihr Inhalt ein Bild ist: Pfade können aus NFO-Dateien und Datenbanken stammen.
func openOriginal(path string) (*content, error) {
	f, st, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	mime, err := sniffFile(f)
	if err == nil && mime == "" {
		err = fmt.Errorf("%s: %w", path, ErrNoImage)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &content{f, path, mime, st.ModTime()}, nil
}

func formatOf(mime string) dto.ImageFormat {
	switch mime {
	case mimeJPEG:
		return dto.ImageFormatJpg
	case mimePNG:
		return dto.ImageFormatPng
	case mimeWebP:
		return dto.ImageFormatWebp
	case mimeGIF:
		return dto.ImageFormatGif
	case mimeSVG:
		return dto.ImageFormatSvg
	}
	return ""
}

// outputs beschränkt die Wünsche auf Formate, die sich schreiben lassen; ohne Treffer gilt JPEG.
func outputs(l []dto.ImageFormat) []dto.ImageFormat {
	var out []dto.ImageFormat
	for _, f := range []dto.ImageFormat{dto.ImageFormatWebp, dto.ImageFormatJpg, dto.ImageFormatPng} {
		if slices.Contains(l, f) {
			out = append(out, f)
		}
	}
	if out == nil {
		out = []dto.ImageFormat{dto.ImageFormatJpg}
	}
	return out
}

func (p *Processor) render(ctx context.Context, q *Request, e *effects, quality int, formats []dto.ImageFormat, path string) ([]byte, error) {
	var icc []byte
	var data []byte
	err := p.work(ctx, q.Path, func(f io.ReadSeeker, h *header) error {
		if h.mime == mimeGIF {
			return errors.New("GIF bleibt unverändert")
		}
		r, err := p.scaled(ctx, f, q.Path, h, func(s Size) (Size, *window) { return q.newSize(s), nil })
		if err != nil {
			return err
		}
		if len(r.planes) == 3 {
			icc = h.icc
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err = p.encode(ctx, e.apply(r), formats, quality, icc)
		return err
	})
	if err != nil {
		return nil, err
	}
	if path == "" {
		return data, nil
	}
	if err := p.cache.store(path, data); err != nil {
		p.log.Warn("Zwischenspeicher für Bilder ist nicht beschreibbar", "fehler", err)
	}
	return data, nil
}

// load liest ein Bild für Collagen und Vorschauen in der gewünschten Größe.
func (p *Processor) load(ctx context.Context, path string, fit func(Size) (Size, *window)) (r *raster, err error) {
	err = p.work(ctx, path, func(f io.ReadSeeker, h *header) error {
		r, err = p.scaled(ctx, f, path, h, fit)
		return err
	})
	return r, err
}

// work wartet auf einen freien Platz und genug Speicher für das Bild.
func (p *Processor) work(ctx context.Context, path string, do func(io.ReadSeeker, *header) error) error {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	f, _, err := openRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h, err := readHeader(f)
	if err != nil {
		return err
	}
	if h.cost > maxDecode {
		return errTooBig
	}
	if err := p.mem.Acquire(ctx, h.cost); err != nil {
		return err
	}
	defer p.mem.Release(h.cost)
	return do(f, h)
}

// scaled dekodiert, bringt auf die Zielgröße und dreht zuletzt, dann ist am wenigsten zu drehen. fit bekommt die Größe, in der das Bild zu
// sehen ist, und liefert Zielgröße und Ausschnitt.
func (p *Processor) scaled(ctx context.Context, f io.ReadSeeker, path string, h *header, fit func(Size) (Size, *window)) (*raster, error) {
	size := h.size()
	target, win := fit(size)
	whole := target
	if win != nil {
		whole = Size{}
	}
	r, err := p.decode(ctx, f, path, h, whole)
	if err != nil {
		return nil, err
	}
	if h.mime == mimeHEIC || h.mime == mimeAVIF { // ffmpeg hat schon gedreht
		size = Size{r.w, r.h}
		target, win = fit(size)
	}
	if h.orientation >= 5 {
		target = Size{target.Height, target.Width}
	}
	if win != nil {
		v := unorient(*win, size, h.orientation)
		win = &v
	}
	return r.scale(target.Width, target.Height, win).orient(h.orientation), nil
}

// unorient rechnet einen Ausschnitt des sichtbaren Bildes in die gespeicherte Lage um.
func unorient(w window, s Size, o int) window {
	right, bottom := float64(s.Width)-w.x-w.w, float64(s.Height)-w.y-w.h
	switch o {
	case 2:
		w.x = right
	case 3:
		w.x, w.y = right, bottom
	case 4:
		w.y = bottom
	case 5:
		return window{w.y, w.x, w.h, w.w}
	case 6:
		return window{w.y, right, w.h, w.w}
	case 7:
		return window{bottom, right, w.h, w.w}
	case 8:
		return window{bottom, w.x, w.h, w.w}
	}
	return w
}

func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "neu-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

const retryFailed = 10 * time.Minute

func (p *Processor) hasFailed(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.failed[id]
	return ok && time.Since(t) < retryFailed
}

func (p *Processor) setFailed(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.failed) > 1000 {
		clear(p.failed)
	}
	p.failed[id] = time.Now()
}

// flight ist eine laufende Umrechnung, auf die mehrere Anfragen warten können.
type flight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiting int
	data    []byte
	err     error
}

// share führt do je Schlüssel nur einmal zur selben Zeit aus. Geht der letzte Wartende, wird abgebrochen – beim schnellen Blättern
// sollen Bilder, die keiner mehr sieht, die sichtbaren nicht aufhalten.
func (p *Processor) share(ctx context.Context, key string, do func(context.Context) ([]byte, error)) ([]byte, error) {
	p.mu.Lock()
	f := p.flights[key]
	if f == nil {
		run, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{done: make(chan struct{}), cancel: cancel}
		p.flights[key] = f
		go func() {
			defer cancel()
			defer func() {
				if v := recover(); v != nil { // ein kaputtes Bild darf den Server nicht mitreißen
					f.err = fmt.Errorf("Absturz beim Umrechnen: %v", v)
				}
				p.mu.Lock()
				if p.flights[key] == f {
					delete(p.flights, key)
				}
				p.mu.Unlock()
				close(f.done)
			}()
			f.data, f.err = do(run)
		}()
	}
	f.waiting++
	p.mu.Unlock()
	select {
	case <-f.done:
		return f.data, f.err
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.waiting--; f.waiting == 0 {
		f.cancel()
		if p.flights[key] == f { // wer jetzt noch kommt, fängt neu an
			delete(p.flights, key)
		}
	}
	return nil, ctx.Err()
}
