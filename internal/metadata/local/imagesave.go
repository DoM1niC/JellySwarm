package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// MaxImageSize ist die Vorgabe für die Größe eines gespeicherten Bildes.
const MaxImageSize = 64 << 20

// ImageSaver legt Bilder neben dem Medium oder im internen Metadatenordner ab.
type ImageSaver struct {
	InternalPath string                    // <programdata>/metadata
	Convention   dto.ImageSavingConvention // aus system.xml; leer = Legacy wie im Original
	ExtraThumbs  bool                      // NfoOptions.EnableExtraThumbsDuplication
	MaxSize      int64                     // 0 = MaxImageSize
	// Watch wird vor jeder Änderung einer Datei aufgerufen, die Rückgabe danach. Damit übergeht die Überwachung der Ordner eigene Änderungen.
	Watch func(path string) (done func())
}

// ImageTarget sagt, wohin ein Bild gehört.
type ImageTarget struct {
	Type      dto.ImageType
	Index     *int        // bei Hintergründen; nil = anhängen
	Series    *store.Item // nur bei Staffeln
	SaveLocal bool        // Bibliotheksoption SaveLocalMetadata
	Internal  bool        // auf jeden Fall in den internen Ordner (erzeugte Bilder)
}

// Save speichert ein Bild und trägt es im Eintrag ein; ein bisheriges Bild wird gelöscht, wenn der Server es ersetzen darf. Die Endung
// richtet sich nach dem Inhalt, nicht nach der Angabe des Absenders. Zurück kommt der Pfad des Bildes.
func (s *ImageSaver) Save(ctx context.Context, it *store.Item, t ImageTarget, src io.Reader) (string, error) {
	if t.Type == dto.ImageTypeChapter {
		return "", errors.New("Kapitelbilder werden nicht hier gespeichert")
	}
	limit := s.MaxSize
	if limit <= 0 {
		limit = MaxImageSize
	}
	data, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", ErrTooLarge
	}
	ext, err := images.Check(data)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	index := t.Index
	if index == nil && t.Type == dto.ImageTypeBackdrop {
		index = dto.P(len(it.ImagesOf(t.Type)))
	}
	locally := s.locally(it, t)
	internal, err := s.standardPath(it, t, index, ext, false)
	if err != nil {
		return "", err
	}
	paths := []string{internal}
	if locally && s.Convention == dto.ImageSavingConventionCompatible {
		paths, err = s.compatiblePaths(it, t, index, ext)
	} else if locally {
		paths[0], err = s.standardPath(it, t, index, ext, true)
	}
	if err != nil {
		return "", err
	}

	var saved []string
	for _, p := range paths {
		err := s.write(p, data)
		if err != nil && locally && len(paths) == 1 {
			// Medienordner nicht beschreibbar: im eigenen Ordner ablegen
			slog.Warn("Bild lässt sich nicht neben dem Medium speichern", "datei", p, "fehler", err)
			p = internal
			err = s.write(p, data)
		}
		if err != nil {
			return "", err
		}
		saved = append(saved, p)
	}

	var old store.Image
	if cur := it.Image(t.Type, dto.V(index)); cur != nil {
		old = *cur
	}
	if err := setImagePath(it, t.Type, dto.V(index), saved[0]); err != nil {
		return "", err
	}
	if old.Path != "" && old.Path != it.Path && old.IsLocal() && !slices.ContainsFunc(saved, func(p string) bool { return strings.EqualFold(p, old.Path) }) &&
		(locally || inside(s.InternalPath, old.Path)) {
		s.remove(it, old.Path)
	}
	return saved[0], nil
}

// inside meldet, ob path unterhalb von dir liegt.
func inside(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func setImagePath(it *store.Item, t dto.ImageType, index int, path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	b := store.Image{Type: t, Path: path, DateModified: dto.At(st.ModTime())}
	if cur := it.Image(t, index); cur != nil {
		*cur = b
	} else {
		it.Images = append(it.Images, b)
	}
	return nil
}

func (s *ImageSaver) watched(path string, f func() error) error {
	if s.Watch != nil {
		defer s.Watch(path)()
	}
	return f()
}

func (s *ImageSaver) write(path string, data []byte) error {
	return s.watched(path, func() error { return writeAtomic(path, data) })
}

func (s *ImageSaver) remove(it *store.Item, path string) {
	err := s.watched(path, func() error { return os.Remove(path) })
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Bisheriges Bild lässt sich nicht löschen", "datei", path, "fehler", err)
	}
	if dir := filepath.Dir(path); it.Kind == kEpisode && filepath.Base(dir) == "metadata" {
		_ = os.Remove(dir) // alter Bilderordner der Folgen; gelingt nur, wenn er leer ist
	}
}

func (s *ImageSaver) locally(it *store.Item, t ImageTarget) bool {
	if t.Internal || it.Kind == kEpisode && t.Type != dto.ImageTypePrimary {
		return false
	}
	if !isFile(it.Path) {
		// Fehlende Staffel einer vorhandenen Serie
		return it.Kind == kSeason && it.IndexNumber != nil && t.Series != nil && SupportsLocalMetadata(t.Series) && SavesLocally(t.Series, t.SaveLocal)
	}
	return SupportsLocalMetadata(it) && SavesLocally(it, t.SaveLocal) && it.ExtraType == nil && it.Kind != dto.BaseItemKindAudio
}

// seasonPath liefert „<Serie>/season01-poster.jpg“.
func seasonPath(it *store.Item, t ImageTarget, name, ext string) (string, error) {
	dir := filepath.Dir(it.Path)
	if t.Series != nil && isFile(t.Series.Path) {
		dir = t.Series.Path
	} else if !isFile(it.Path) {
		return "", fmt.Errorf("Ordner der Serie zu %q ist unbekannt", it.Name)
	}
	return filepath.Join(dir, seasonMarker(*it.IndexNumber)+"-"+name+ext), nil
}

func mixedPath(it *store.Item, name, ext string) string {
	return filepath.Join(filepath.Dir(it.Path), stem(it.Path)+"-"+name+ext)
}

// standardPath entspricht GetStandardSavePath.
func (s *ImageSaver) standardPath(it *store.Item, t ImageTarget, index *int, ext string, locally bool) (string, error) {
	if locally && it.Kind == kSeason && it.IndexNumber != nil {
		switch t.Type {
		case dto.ImageTypePrimary:
			return seasonPath(it, t, "poster", ext)
		case dto.ImageTypeBackdrop:
			if dto.V(index) == 0 {
				return seasonPath(it, t, "fanart", ext)
			}
		case dto.ImageTypeThumb:
			return seasonPath(it, t, "landscape", ext)
		case dto.ImageTypeBanner:
			return seasonPath(it, t, "banner", ext)
		case dto.ImageTypeLogo:
			return seasonPath(it, t, "logo", ext)
		}
	}
	var name string
	switch t.Type {
	case dto.ImageTypeArt:
		name = "clearart"
	case dto.ImageTypeBoxRear:
		name = "back"
	case dto.ImageTypeThumb:
		name = "landscape"
	case dto.ImageTypeDisc:
		if name = "disc"; it.Kind == kMusicAlbum {
			name = "cdart"
		}
	case dto.ImageTypePrimary:
		name = "poster"
		if it.Is(kMusicAlbum, kMusicArtist, dto.BaseItemKindPhotoAlbum, kPerson) || locally && s.Convention != dto.ImageSavingConventionCompatible {
			name = "folder"
		}
		if locally && it.Kind == kEpisode {
			return mixedPath(it, "thumb", ext), nil
		}
	case dto.ImageTypeBackdrop:
		name = backdropName(it, "backdrop", index)
	default:
		name = strings.ToLower(string(t.Type))
	}
	if !locally {
		return filepath.Join(InternalMetadataPath(s.InternalPath, it), name+ext), nil
	}
	if it.IsInMixedFolder {
		if t.Type == dto.ImageTypePrimary {
			name = "poster"
		}
		return mixedPath(it, name, ext), nil
	}
	dir := ContainingFolder(it)
	if dir == "" {
		return "", fmt.Errorf("Ordner zu %q ist unbekannt", it.Name)
	}
	return filepath.Join(dir, name+ext), nil
}

// backdropName: das erste Bild heißt wie base, danach die kleinste freie Nummer.
func backdropName(it *store.Item, base string, index *int) string {
	if index != nil && *index == 0 {
		return base
	}
	used := it.ImagesOf(dto.ImageTypeBackdrop)
	for n := 1; ; n++ {
		name := base + strconv.Itoa(n)
		if !slices.ContainsFunc(used, func(b store.Image) bool { return strings.EqualFold(stem(b.Path), name) }) {
			return name
		}
	}
}

// compatiblePaths entspricht GetCompatibleSavePaths (Namen, die auch Kodi versteht).
func (s *ImageSaver) compatiblePaths(it *store.Item, t ImageTarget, index *int, ext string) ([]string, error) {
	dir, season := ContainingFolder(it), it.Kind == kSeason && it.IndexNumber != nil
	one := func(p string, err error) ([]string, error) { return []string{p}, err }
	switch t.Type {
	case dto.ImageTypeBackdrop:
		n := dto.V(index)
		switch {
		case it.IsInMixedFolder && n == 0:
			return one(mixedPath(it, "fanart", ext), nil)
		case it.IsInMixedFolder:
			return one(mixedPath(it, "fanart"+strconv.Itoa(n), ext), nil)
		case season && n == 0:
			return one(seasonPath(it, t, "fanart", ext))
		case dir == "":
			return nil, fmt.Errorf("Ordner zu %q ist unbekannt", it.Name)
		case n == 0:
			return one(filepath.Join(dir, "fanart"+ext), nil)
		}
		l := []string{filepath.Join(dir, "extrafanart", backdropName(it, "fanart", index)+ext)}
		if s.ExtraThumbs {
			l = append(l, filepath.Join(dir, "extrathumbs", "thumb"+strconv.Itoa(n)+ext))
		}
		return l, nil
	case dto.ImageTypePrimary:
		switch {
		case season:
			return one(seasonPath(it, t, "poster", ext))
		case it.Kind == kEpisode:
			return one(mixedPath(it, "thumb", ext), nil)
		case it.IsInMixedFolder || it.Kind == kMusicVideo:
			return one(mixedPath(it, "poster", ext), nil)
		case dir == "":
			return nil, fmt.Errorf("Ordner zu %q ist unbekannt", it.Name)
		case it.Is(kMusicAlbum, kMusicArtist):
			return one(filepath.Join(dir, "folder"+ext), nil)
		}
		return one(filepath.Join(dir, "poster"+ext), nil)
	}
	return one(s.standardPath(it, t, index, ext, true))
}
