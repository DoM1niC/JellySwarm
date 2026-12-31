package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// ErrImageType meldet eine Bildart, bei der die Änderung nicht vorgesehen ist.
var ErrImageType = errors.New("bei dieser Bildart nicht möglich")

// keyed ist eine Sperre je Schlüssel.
type keyed[K comparable] struct {
	mu sync.Mutex
	m  map[K]*keyLock
}

type keyLock struct {
	mu   sync.Mutex
	wait int
}

func (k *keyed[K]) lock(key K) (unlock func()) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[K]*keyLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyLock{}
		k.m[key] = l
	}
	l.wait++
	k.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		if l.wait--; l.wait == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

// imageEdits ordnet Änderungen an einem Eintrag, siehe Lock: Gespeichert wird immer der ganze Eintrag mit allen Bildern.
var imageEdits keyed[dto.ID]

var errUnchanged = errors.New("nichts geändert")

// editImages lässt f die Bilder eines Eintrags ändern, speichert ihn samt Metadatendatei und meldet die Änderung. Fehlt der Eintrag, ist
// das fs.ErrNotExist.
func (s *Service) editImages(ctx context.Context, id dto.ID, f func(i *store.Item) (changed bool, err error)) (*store.Item, error) {
	var seen *store.Item
	// f ändert Dateien; auch wenn der Client geht, muss die Datenbank dazu passen.
	i, err := s.Edit(context.WithoutCancel(ctx), id, event.ReasonImages, func(i *store.Item) error {
		seen = i
		changed, err := f(i)
		if err == nil && !changed {
			err = errUnchanged
		}
		return err
	})
	switch {
	case errors.Is(err, errUnchanged):
		return seen, nil
	case err == nil && i == nil:
		return nil, fs.ErrNotExist
	}
	return i, err
}

// SetImage ersetzt das Bild einer Art; ein Hintergrund kommt dazu. data muss geprüft sein.
func (s *Service) SetImage(ctx context.Context, id dto.ID, t dto.ImageType, data []byte) error {
	if t == dto.ImageTypeChapter {
		return ErrImageType
	}
	_, err := s.editImages(ctx, id, func(i *store.Item) (bool, error) {
		return true, s.SaveImage(ctx, i, t, nil, bytes.NewReader(data))
	})
	return err
}

// DeleteImage entfernt das n-te Bild einer Art samt Datei. Gibt es das Bild nicht, geschieht nichts.
func (s *Service) DeleteImage(ctx context.Context, id dto.ID, t dto.ImageType, n int) error {
	if t == dto.ImageTypeChapter {
		return s.editChapters(ctx, id, func(l []store.Chapter) (bool, error) {
			if n < 0 || n >= len(l) || l[n].ImagePath == "" {
				return false, nil
			}
			s.deleteFile(l[n].ImagePath)
			l[n].ImagePath, l[n].ImageDateModified = "", dto.Time{}
			return true, nil
		})
	}
	_, err := s.editImages(ctx, id, func(i *store.Item) (bool, error) {
		b := i.Image(t, n)
		if n < 0 || b == nil {
			return false, nil
		}
		old := *b
		i.Images = slices.DeleteFunc(i.Images, func(o store.Image) bool { return o.Type == old.Type && o.Path == old.Path })
		if old.IsLocal() && old.Path != i.Path { // ein Foto ist sein eigenes Bild; „Bild entfernen“ löscht es nicht
			s.deleteFile(old.Path)
		}
		return true, nil
	})
	return err
}

// SwapImages vertauscht zwei Hintergründe oder Kapitelbilder. Wie im Original tauschen die Dateien ihren Inhalt: Die Reihenfolge ergibt sich
// beim nächsten Einlesen aus den Namen. Fehlt eines der Bilder, geschieht nichts.
func (s *Service) SwapImages(ctx context.Context, id dto.ID, t dto.ImageType, a, b int) error {
	if t != dto.ImageTypeBackdrop && t != dto.ImageTypeChapter {
		return ErrImageType
	}
	if a == b || a < 0 || b < 0 {
		return nil
	}
	if t == dto.ImageTypeChapter {
		return s.editChapters(ctx, id, func(l []store.Chapter) (bool, error) {
			if a >= len(l) || b >= len(l) || l[a].ImagePath == "" || l[b].ImagePath == "" {
				return false, nil
			}
			if err := s.swapFiles(l[a].ImagePath, l[b].ImagePath); err != nil {
				return false, err
			}
			for _, n := range []int{a, b} {
				l[n].ImageDateModified = modified(l[n].ImagePath)
			}
			return true, nil
		})
	}
	_, err := s.editImages(ctx, id, func(i *store.Item) (bool, error) {
		x, y := i.Image(t, a), i.Image(t, b)
		if x == nil || y == nil || !x.IsLocal() || !y.IsLocal() {
			return false, nil
		}
		if err := s.swapFiles(x.Path, y.Path); err != nil {
			return false, err
		}
		for _, b := range []*store.Image{x, y} {
			s.FillImage(ctx, b)
		}
		return true, nil
	})
	return err
}

func (s *Service) editChapters(ctx context.Context, id dto.ID, f func(l []store.Chapter) (bool, error)) error {
	_, err := s.editImages(ctx, id, func(i *store.Item) (bool, error) {
		m, err := s.Store.Chapters(ctx, id)
		if err != nil {
			return false, err
		}
		changed, err := f(m[id])
		if changed && err == nil {
			err = s.Store.SaveChapters(context.WithoutCancel(ctx), id, m[id])
		}
		return changed, err
	})
	return err
}

// swapFiles vertauscht den Inhalt zweier Dateien; bleibt der zweite Schritt aus, gilt wieder der alte Stand.
func (s *Service) swapFiles(a, b string) error {
	defer s.PauseWatch(a, b)()
	x, err := readImage(a)
	if err != nil {
		return err
	}
	y, err := readImage(b)
	if err != nil {
		return err
	}
	if err := config.WriteFile(a, y); err != nil {
		return err
	}
	if err := config.WriteFile(b, x); err != nil {
		return errors.Join(err, config.WriteFile(a, x))
	}
	return nil
}

func readImage(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxStoredImage {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), images.ErrNoImage)
	}
	return os.ReadFile(path)
}

const maxStoredImage = 256 << 20

func modified(path string) dto.Time {
	st, err := os.Stat(path)
	if err != nil {
		return dto.Time{}
	}
	return dto.At(st.ModTime())
}

// FillImage trägt Änderungszeit, Abmessungen und BlurHash eines Bildes nach; was sich nicht bestimmen lässt, bleibt leer.
func (s *Service) FillImage(ctx context.Context, b *store.Image) {
	if s.Images == nil || !b.IsLocal() || b.Path == "" {
		return
	}
	st, err := os.Stat(b.Path)
	if err != nil {
		s.Log.Warn("Bild fehlt", "bild", b.Path, "fehler", err)
		return
	}
	b.DateModified, b.Width, b.Height, b.BlurHash = dto.At(st.ModTime()), 0, 0, ""
	size, err := images.Dimensions(b.Path)
	if err != nil {
		s.Log.Warn("Abmessungen nicht lesbar", "bild", b.Path, "fehler", err)
		return
	}
	b.Width, b.Height = size.Width, size.Height
	if hashable(b) {
		if b.BlurHash, err = s.Images.BlurHash(ctx, b.Path); err != nil {
			s.Log.Warn("Vorschau lässt sich nicht berechnen", "bild", b.Path, "fehler", err)
		}
	}
}

// hashable: Von SVG-Dateien berechnet das Original keine Vorschau.
func hashable(b *store.Image) bool { return !strings.EqualFold(filepath.Ext(b.Path), ".svg") }

// DescribeImages lädt einen Eintrag und ergänzt vorher, was an seinen Bildern fehlt (UpdateImagesAsync): Netzadressen werden geholt,
// Abmessungen und Vorschau berechnet.
func (s *Service) DescribeImages(ctx context.Context, i *store.Item) (*store.Item, error) {
	incomplete := func(b *store.Image) bool {
		return b.IsLocal() && (b.Width == 0 || b.Height == 0 || b.BlurHash == "" && hashable(b) || outdated(b))
	}
	if !slices.ContainsFunc(i.Images, func(b store.Image) bool { return !b.IsLocal() || incomplete(&b) }) {
		return i, nil
	}
	for _, t := range imageTypesOf(i) {
		for n, b := range i.ImagesOf(t) {
			if !b.IsLocal() {
				if _, err := s.LocalImage(ctx, i, t, n); err != nil && ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
		}
	}
	defer s.Lock(i.ID)()
	fresh, err := s.Store.Item(ctx, i.ID)
	if err != nil || fresh == nil {
		return i, err
	}
	before := slices.Clone(fresh.Images)
	for n := range fresh.Images {
		if b := &fresh.Images[n]; incomplete(b) {
			s.FillImage(ctx, b)
		}
	}
	if slices.EqualFunc(before, fresh.Images, func(a, b store.Image) bool {
		return a.Width == b.Width && a.Height == b.Height && a.BlurHash == b.BlurHash && a.DateModified.Equal(b.DateModified.Time)
	}) {
		return fresh, ctx.Err()
	}
	if err := s.Store.SaveImages(ctx, fresh); err != nil {
		return nil, err
	}
	s.Bus.Publish(event.ItemsChanged{Updated: []*store.Item{fresh}, Reason: event.ReasonImages})
	return fresh, nil
}

func imageTypesOf(i *store.Item) (l []dto.ImageType) {
	for _, b := range i.Images {
		if !slices.Contains(l, b.Type) {
			l = append(l, b.Type)
		}
	}
	return l
}

// fetches fasst gleichzeitige Anfragen nach demselben Netzbild zusammen; missing merkt sich kurz, was nicht zu holen war.
var fetches struct {
	flight  singleflight.Group
	mu      sync.Mutex
	missing map[string]time.Time
}

const (
	fetchTimeout = time.Minute
	fetchPause   = 5 * time.Minute // so lange wird ein gescheiterter Abruf nicht wiederholt
)

// errRecently: Der letzte Versuch ist gerade erst gescheitert.
var errRecently = fmt.Errorf("vor Kurzem nicht erreichbar: %w", fs.ErrNotExist)

// LocalImage liefert das n-te Bild einer Art als Datei. Ist bisher nur seine Netzadresse bekannt, wird es einmal geholt, abgelegt und
// eingetragen (ConvertImageToLocal). Fehlt es, ist das fs.ErrNotExist.
func (s *Service) LocalImage(ctx context.Context, i *store.Item, t dto.ImageType, n int) (*store.Image, error) {
	b := i.Image(t, n)
	if n < 0 || b == nil {
		return nil, fs.ErrNotExist
	}
	if b.IsLocal() {
		return b, nil
	}
	key := fmt.Sprintf("%p|%s|%s|%d|%s", s, i.ID, t, n, b.Path)
	if recentlyMissing(key) {
		return nil, errRecently
	}
	// Bricht der erste Client ab, warten womöglich noch andere: Der Abruf läuft deshalb für sich, bis der Dienst endet.
	c := fetches.flight.DoChan(key, func() (any, error) {
		s.metadata.wg.Add(1)
		defer s.metadata.wg.Done()
		ctx, cancel := context.WithTimeout(s.metadata.base, fetchTimeout)
		defer cancel()
		var r store.Image
		err := rescue.Call(s.Log, "Holen eines Bildes", func() (err error) { r, err = s.convertImage(ctx, i.ID, t, n, b.Path); return err })
		if err != nil {
			setMissing(key)
			level := slog.LevelWarn
			if errors.Is(err, fs.ErrNotExist) { // Bild gelöscht oder Server getrennt: nichts, worum sich jemand kümmern müsste
				level = slog.LevelDebug
			}
			s.Log.Log(ctx, level, "Bild lässt sich nicht holen", "eintrag", i.Name, "art", t, "fehler", err)
		}
		return r, err
	})
	select {
	case r := <-c:
		if r.Err != nil {
			return nil, r.Err
		}
		out := r.Val.(store.Image)
		return &out, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func recentlyMissing(key string) bool {
	fetches.mu.Lock()
	defer fetches.mu.Unlock()
	return time.Now().Before(fetches.missing[key])
}

func setMissing(key string) {
	fetches.mu.Lock()
	defer fetches.mu.Unlock()
	now := time.Now()
	for k, until := range fetches.missing {
		if now.After(until) {
			delete(fetches.missing, k)
		}
	}
	if fetches.missing == nil {
		fetches.missing = map[string]time.Time{}
	}
	fetches.missing[key] = now.Add(fetchPause)
}

// convertImage holt das Bild. Gibt es keine der Adressen mehr, entfällt es wie im Original aus dem Eintrag.
func (s *Service) convertImage(ctx context.Context, id dto.ID, t dto.ImageType, n int, address string) (r store.Image, err error) {
	var data []byte
	lost := false
	for u := range strings.SplitSeq(address, "|") { // mehrere Adressen, die nächste gilt, wenn es die vorige nicht mehr gibt
		if data, err = s.metadata.fetch(ctx, u); err == nil {
			_, err = images.Check(data)
		}
		if lost = gone(err) || errors.Is(err, images.ErrNoImage); !lost {
			break
		}
	}
	if err != nil && !lost {
		return r, err
	}
	path := ""
	i, e := s.editImages(ctx, id, func(i *store.Item) (bool, error) {
		b := i.Image(t, n)
		switch {
		case b == nil:
			return false, fs.ErrNotExist
		case b.IsLocal(): // inzwischen auf anderem Weg geholt
			path = b.Path
			return false, nil
		case b.Path != address:
			return false, fmt.Errorf("Bild wurde inzwischen geändert: %w", fs.ErrNotExist)
		case lost:
			i.Images = slices.DeleteFunc(i.Images, func(o store.Image) bool { return o.Type == t && o.Path == address })
			return true, nil
		}
		if err := s.SaveImage(ctx, i, t, &n, bytes.NewReader(data)); err != nil {
			return false, err
		}
		if b = i.Image(t, n); b == nil {
			return false, fs.ErrNotExist
		}
		path = b.Path
		return true, nil
	})
	if e != nil {
		return r, e
	}
	for _, b := range i.ImagesOf(t) {
		if b.Path == path {
			return b, nil
		}
	}
	return r, errors.Join(err, fs.ErrNotExist)
}
