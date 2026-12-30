package local

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// ImageFinder sucht vorhandene Bilddateien zu einem Eintrag.
type ImageFinder struct {
	InternalPath string // <programdata>/metadata; leer = dort nicht suchen
	List         Lister // nil = ListDir
}

// Find liefert alle Bilder in der Reihenfolge der Anbieter des Originals: neben dem Medium, bei Bibliotheken in ihren Ordnern, zuletzt im
// internen Metadatenordner. Bei einmaligen Arten zählt der erste Treffer. series ist nur bei Staffeln nötig, saveLocal ist die
// Bibliotheksoption SaveLocalMetadata.
func (f *ImageFinder) Find(it, series *store.Item, saveLocal bool) []Image {
	if it.Kind == kPhoto {
		return nil
	}
	list := f.List
	if list == nil {
		list = ListDir
	}
	s := imageSearch{it: it, list: list, seen: map[string]bool{}}
	local := SupportsLocalMetadata(it)
	switch {
	case it.Kind == kEpisode:
		if local {
			s.episode()
		}
	case it.Kind == dto.BaseItemKindAudio:
	case local || it.Kind == kSeason && series != nil && isFile(series.Path):
		if it.Kind == kSeason && series != nil {
			s.seasonFromSeries(series)
		}
		if isFile(it.Path) {
			s.files = s.dir(ContainingFolder(it))
			s.populate()
		}
	}
	if it.Kind == dto.BaseItemKindCollectionFolder && local {
		s.files = nil
		for _, p := range it.Data.PhysicalLocationsList {
			s.files = append(s.files, s.dir(p)...)
		}
		sortImages(s.files)
		s.populate()
	}
	if f.InternalPath != "" && usesInternalImages(it, local, saveLocal) {
		s.files = s.dir(InternalMetadataPath(f.InternalPath, it))
		s.populate()
	}
	return s.found
}

func usesInternalImages(it *store.Item, local, saveLocal bool) bool {
	return !SavesLocally(it, saveLocal) || it.IsAudio() || !local || it.Is(kPlaylist, dto.BaseItemKindPhotoAlbum)
}

type imageSearch struct {
	it    *store.Item
	list  Lister
	files []File
	found []Image
	seen  map[string]bool
}

func (s *imageSearch) dir(path string) []File {
	if path == "" {
		return nil
	}
	l, err := s.list(path)
	if err != nil {
		return nil
	}
	files := make([]File, 0, 16)
	for _, f := range l {
		if f.IsDir || IsImageFile(f.Path) {
			files = append(files, f)
		}
	}
	sortImages(files)
	return files
}

func sortImages(l []File) {
	slices.SortStableFunc(l, func(a, b File) int { return cmp.Compare(imageExtIndex(a.Path), imageExtIndex(b.Path)) })
}

func (s *imageSearch) take(f File, t dto.ImageType) {
	if key := string(t) + f.Path; !s.seen[key] { // dieselbe Datei nicht zweimal melden
		s.seen[key] = true
		s.found = append(s.found, Image{Type: t, Path: f.Path, Size: f.Size, Modified: f.Modified})
	}
}

// add nimmt die erste Datei mit diesem Namen (ohne Endung).
func (s *imageSearch) add(name string, t dto.ImageType) bool {
	for _, f := range s.files {
		if !f.IsDir && f.Size > 0 && strings.EqualFold(stem(f.Path), name) {
			s.take(f, t)
			return true
		}
	}
	return false
}

// addBoth sucht „<Datei>-name“ und, wenn der Eintrag einen eigenen Ordner hat, auch „name“.
func (s *imageSearch) addBoth(name string, t dto.ImageType) bool {
	ok := s.add(s.prefix()+name, t)
	if !s.it.IsInMixedFolder && s.add(name, t) {
		ok = true
	}
	return ok
}

func (s *imageSearch) prefix() string { return fileStem(s.it) + "-" }

func (s *imageSearch) firstOf(t dto.ImageType, names ...string) {
	for _, n := range names {
		if s.addBoth(n, t) {
			return
		}
	}
}

func (s *imageSearch) populate() {
	if len(s.files) == 0 {
		return
	}
	s.primary()
	if s.it.Is(kEpisode, dto.BaseItemKindAudio, kPerson) {
		return
	}
	s.firstOf(dto.ImageTypeLogo, "logo", "clearlogo")
	s.firstOf(dto.ImageTypeArt, "clearart")
	switch {
	case s.it.Kind == kMusicAlbum:
		s.firstOf(dto.ImageTypeDisc, "cdart", "disc")
	case s.it.IsVideo() || s.it.Kind == kBoxSet:
		s.firstOf(dto.ImageTypeDisc, "disc", "cdart", "discart")
	}
	s.firstOf(dto.ImageTypeBanner, "banner")
	s.firstOf(dto.ImageTypeThumb, "landscape", "thumb")
	s.backdrops()
}

func (s *imageSearch) primary() {
	names := []string{"poster", "folder", "cover", "default"}
	switch {
	case s.it.Is(kMusicAlbum, kMusicArtist, dto.BaseItemKindPhotoAlbum):
		names = []string{"folder", "poster", "cover", "jacket", "default", "albumart"}
	case s.it.Kind == kPerson:
		names = []string{"folder", "poster"}
	case s.it.Kind == kSeries:
		names = append(names, "show")
	case s.it.IsVideo() && s.it.Kind != kEpisode:
		names = append(names, "movie")
	}
	if n := fileStem(s.it); n != "" && s.add(n, dto.ImageTypePrimary) {
		return
	}
	for _, n := range names {
		if s.add(s.prefix()+n, dto.ImageTypePrimary) {
			return
		}
	}
	if s.it.IsInMixedFolder {
		return
	}
	for _, n := range names {
		if s.add(n, dto.ImageTypePrimary) {
			return
		}
	}
}

func (s *imageSearch) backdrops() {
	const t = dto.ImageTypeBackdrop
	if n := fileStem(s.it); n != "" {
		s.add(s.prefix()+n+"-fanart", t)
		if !s.it.IsInMixedFolder {
			s.add(n+"-fanart", t)
		}
	}
	s.numbered("fanart", "fanart-")
	s.numbered("background", "background-")
	s.numbered("art", "art-")
	for _, f := range s.files {
		if !f.IsDir || !strings.EqualFold(filepath.Base(f.Path), "extrafanart") {
			continue
		}
		for _, e := range s.dir(f.Path) {
			if !e.IsDir && e.Size > 0 {
				s.take(e, t)
			}
		}
		break
	}
	s.numbered("backdrop", "backdrop")
}

// numbered sucht name, prefix1 … prefix20 und hört nach drei Lücken auf.
func (s *imageSearch) numbered(name, prefix string) {
	scan := func(before string) {
		s.add(before+name, dto.ImageTypeBackdrop)
		for i, missing := 1, 0; i <= 20 && missing < 3; i++ {
			if !s.add(before+prefix+strconv.Itoa(i), dto.ImageTypeBackdrop) {
				missing++
			}
		}
	}
	scan(s.prefix())
	if !s.it.IsInMixedFolder {
		scan("")
	}
}

func seasonMarker(n int) string {
	if n == 0 {
		return "season-specials"
	}
	return fmt.Sprintf("season%02d", n)
}

func (s *imageSearch) seasonFromSeries(series *store.Item) {
	if s.it.IndexNumber == nil || !isFile(series.Path) {
		return
	}
	s.files = s.dir(ContainingFolder(series))
	names := []string{strings.ToLower(strings.ReplaceAll(s.it.Name, " ", "")), seasonMarker(*s.it.IndexNumber)}
	for i, n := range names {
		if n == "" || i == 1 && n == names[0] {
			continue
		}
		s.add(n+"-poster", dto.ImageTypePrimary)
		s.add(n+"-fanart", dto.ImageTypeBackdrop)
		s.add(n+"-banner", dto.ImageTypeBanner)
		s.add(n+"-landscape", dto.ImageTypeThumb)
	}
	s.files = nil
}

// episode sucht „<Folge>“ und „<Folge>-thumb“ im Ordner der Folge und in dessen Unterordner metadata.
func (s *imageSearch) episode() {
	dir, name := filepath.Dir(s.it.Path), stem(s.it.Path)
	scan := func(files []File) {
		for _, f := range files {
			if n := stem(f.Path); !f.IsDir && (strings.EqualFold(n, name) || strings.EqualFold(n, name+"-thumb")) {
				s.take(f, dto.ImageTypePrimary)
			}
		}
	}
	files := s.dir(dir)
	scan(files)
	for _, f := range files {
		if f.IsDir && filepath.Base(f.Path) == "metadata" {
			scan(s.dir(f.Path))
		}
	}
}
