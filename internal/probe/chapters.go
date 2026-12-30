package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	maxDummyRuntime = 12 * time.Hour // längere Laufzeiten sind meist kaputte Angaben
	firstChapter    = 15 * time.Second
)

// NameChapters ersetzt fehlende Kapitelnamen und solche, die nur eine Uhrzeit sind, durch pattern („Kapitel {0}“).
func NameChapters(chapters []store.Chapter, pattern string) {
	for i := range chapters {
		if _, isTime := parseTimeSpan(chapters[i].Name); isTime || isSpace(chapters[i].Name) {
			chapters[i].Name = strings.ReplaceAll(pattern, "{0}", strconv.Itoa(i+1))
		}
	}
}

// DummyChapters teilt ein Medium ohne Kapitel gleichmäßig auf (ServerConfiguration.DummyChapterDuration).
func DummyChapters(runtimeTicks int64, every time.Duration) ([]store.Chapter, error) {
	if runtimeTicks < 0 || runtimeTicks > dto.Ticks(maxDummyRuntime) {
		return nil, fmt.Errorf("ungültige Laufzeit für Kapitel: %d", runtimeTicks)
	}
	if runtimeTicks == 0 || every < time.Second {
		return nil, nil
	}
	step := dto.Ticks(every)
	out := make([]store.Chapter, max(1, runtimeTicks/step))
	for i := range out {
		out[i].StartPositionTicks = int64(i) * step
	}
	return out, nil
}

// TrimChapters lässt Kapitel hinter dem Ende weg, wie das Original vor dem Speichern.
func TrimChapters(chapters []store.Chapter, runtimeTicks int64) []store.Chapter {
	return slices.DeleteFunc(slices.Clone(chapters), func(c store.Chapter) bool { return c.StartPositionTicks >= runtimeTicks })
}

// ChapterImages beschreibt, wozu Kapitelbilder gehören.
type ChapterImages struct {
	ItemID       dto.ID
	Modified     time.Time // Änderungszeit des Mediums, Teil des Dateinamens
	RuntimeTicks int64
	Source       *dto.MediaSourceInfo // wie bei ImageRequest
	Stream       *dto.MediaStream     // Bildspur; nil = keine Bilder
	Enabled      bool                 // LibraryOptions.EnableChapterImageExtraction
	Extract      bool                 // fehlende Bilder jetzt erzeugen
}

// RefreshChapterImages gleicht die Bilder mit den Kapiteln ab: vorhandene zuordnen, fehlende erzeugen, verwaiste löschen. Die Kapitel
// werden dabei geändert; changed sagt, ob sie zu speichern sind. Bei einem Fehler bleiben die bis dahin erzeugten Bilder.
func (s *Service) RefreshChapterImages(ctx context.Context, r ChapterImages, chapters []store.Chapter) (changed bool, err error) {
	if len(chapters) == 0 {
		return false, nil
	}
	extract := r.Extract && r.Enabled && r.Stream != nil
	if n := len(chapters); n > 1 && (chapters[n-1].StartPositionTicks-chapters[0].StartPositionTicks)/int64(n) < dto.TicksPerSecond {
		extract = false // unsinnig dicht
	}
	folder := s.ChapterImageFolder(r.ItemID)
	existing := map[string]bool{}
	if entries, err := os.ReadDir(folder); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				existing[filepath.Join(folder, e.Name())] = true
			}
		}
	}
	for i := range chapters {
		c := &chapters[i]
		if c.StartPositionTicks >= r.RuntimeTicks {
			break
		}
		path := s.ChapterImagePath(r.ItemID, r.Modified, c.StartPositionTicks)
		switch {
		case r.Enabled && existing[path] && c.ImagePath != path:
			c.ImagePath, c.ImageDateModified = path, modTime(path)
		case c.ImagePath != "" && (!r.Enabled || !existing[path] && !extract):
			c.ImagePath = ""
		case !existing[path] && extract:
			// Der Anfang ist oft schwarz, daher beim ersten Kapitel etwas später, bei kurzen Videos aus der Mitte.
			at := dto.FromTicks(c.StartPositionTicks)
			if at == 0 {
				at = min(firstChapter, dto.FromTicks(r.RuntimeTicks)/2)
			}
			var img []byte
			if img, err = s.ExtractImage(ctx, ImageRequest{Source: r.Source, Stream: r.Stream, Offset: &at}); err == nil {
				err = writeFile(path, img)
			}
			if err != nil {
				err = fmt.Errorf("Kapitelbild bei %s: %w", at, err)
			} else {
				c.ImagePath, c.ImageDateModified = path, modTime(path)
			}
		default:
			continue
		}
		if err != nil {
			break
		}
		changed = true
	}
	if err != nil {
		return changed, err // die übrigen Kapitel sind noch nicht zugeordnet, ihre Bilder dürfen nicht als verwaist gelten
	}
	for path := range existing {
		dead := !slices.ContainsFunc(chapters, func(c store.Chapter) bool { return c.ImagePath == path })
		if dead && imageExtension.MatchString(strings.ToLower(filepath.Ext(path))) {
			if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				s.log.Warn("Verwaistes Kapitelbild nicht gelöscht", "datei", path, "fehler", rerr)
			}
		}
	}
	return changed, nil
}

func modTime(path string) dto.Time {
	st, err := os.Stat(path)
	if err != nil {
		return dto.Now()
	}
	return dto.At(st.ModTime())
}
