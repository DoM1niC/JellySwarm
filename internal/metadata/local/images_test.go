package local

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func touch(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func found(dir string, l []Image) string {
	var s []string
	for _, b := range l {
		s = append(s, string(b.Type)+"="+strings.TrimPrefix(b.Path, dir+"/"))
	}
	return strings.Join(s, " ")
}

func TestFindImages(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		it    store.Item
		files string
		want  string
	}{
		{"Film im eigenen Ordner", store.Item{Kind: kMovie, Path: "Alien.mkv"},
			"Alien.mkv poster.jpg folder.jpg clearlogo.png fanart.jpg fanart-1.jpg extrafanart/a.jpg extrafanart/b.jpg backdrop2.webp landscape.jpg disc.png notes.txt",
			"Primary=poster.jpg Logo=clearlogo.png Disc=disc.png Thumb=landscape.jpg Backdrop=fanart.jpg Backdrop=fanart-1.jpg Backdrop=extrafanart/a.jpg Backdrop=extrafanart/b.jpg Backdrop=backdrop2.webp"},
		{"PNG vor JPG", store.Item{Kind: kMovie, Path: "Alien.mkv"}, "poster.jpg poster.png", "Primary=poster.png"},
		{"gleicher Name geht vor", store.Item{Kind: kMovie, Path: "Alien.mkv"}, "Alien.jpg Alien-poster.jpg", "Primary=Alien.jpg"},
		{"gemischter Ordner", store.Item{Kind: kMovie, Path: "Alien.mkv", IsInMixedFolder: true},
			"poster.jpg fanart.jpg Alien-poster.jpg Alien-fanart.jpg Aliens-poster.jpg", "Primary=Alien-poster.jpg Backdrop=Alien-fanart.jpg"},
		{"Lücken", store.Item{Kind: kMovie, Path: "Alien.mkv"}, "fanart-3.jpg fanart-7.jpg", "Backdrop=fanart-3.jpg"},
		{"Folge", store.Item{Kind: kEpisode, Path: "S01E01.mkv"}, "S01E01-thumb.jpg S01E02-thumb.jpg poster.jpg metadata/S01E01.jpg", "Primary=S01E01-thumb.jpg Primary=metadata/S01E01.jpg"},
		{"Album", store.Item{Kind: kMusicAlbum, IsFolder: true, Path: "."}, "poster.jpg folder.jpg cdart.png", "Primary=folder.jpg Disc=cdart.png"},
		{"Serie", store.Item{Kind: kSeries, IsFolder: true, Path: "."}, "show.jpg banner.jpg season01-poster.jpg", "Primary=show.jpg Banner=banner.jpg"},
		{"Musiktitel", store.Item{Kind: dto.BaseItemKindAudio, Path: "a.mp3"}, "a.jpg folder.jpg", ""},
		{"Foto", store.Item{Kind: kPhoto, Path: "a.jpg"}, "a.jpg", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			touch(t, dir, strings.Fields(c.files)...)
			c.it.ID, c.it.Path = dto.NewID(), filepath.Join(dir, c.it.Path)
			eq(t, "Bilder", found(dir, (&ImageFinder{}).Find(&c.it, nil, true)), c.want)
		})
	}
}

func TestFindSeasonAndInternal(t *testing.T) {
	t.Parallel()
	dir, base := t.TempDir(), t.TempDir()
	touch(t, dir, "season01-poster.jpg", "season-specials-poster.jpg", "poster.jpg", "Season 1/fanart.jpg")
	series := &store.Item{Kind: kSeries, IsFolder: true, Path: dir}
	season := &store.Item{ID: dto.NewID(), Kind: kSeason, IsFolder: true, Path: filepath.Join(dir, "Season 1"), Name: "Season 1", IndexNumber: dto.P(1)}
	f := &ImageFinder{InternalPath: base}
	eq(t, "Staffel", found(dir, f.Find(season, series, true)), "Primary=season01-poster.jpg Backdrop=Season 1/fanart.jpg")
	virtual := &store.Item{ID: dto.NewID(), Kind: kSeason, IsFolder: true, Name: "Specials", IndexNumber: dto.P(0)}
	eq(t, "fehlende Staffel", found(dir, f.Find(virtual, series, true)), "Primary=season-specials-poster.jpg")

	// Intern wird gesucht, wenn dorthin gespeichert wird
	movie := &store.Item{ID: dto.MustID("ab000000000000000000000000000001"), Kind: kMovie, Path: filepath.Join(dir, "x", "x.mkv")}
	touch(t, InternalMetadataPath(base, movie), "poster.jpg", "backdrop.jpg", "backdrop1.jpg")
	in := "library/ab/ab000000000000000000000000000001/"
	eq(t, "intern", found(base, f.Find(movie, nil, false)), "Primary="+in+"poster.jpg Backdrop="+in+"backdrop.jpg Backdrop="+in+"backdrop1.jpg")
	eq(t, "nicht intern", found(base, f.Find(movie, nil, true)), "")

	// Bibliothek: Bilder aus den Medienordnern und dem eigenen Ordner
	own := t.TempDir()
	touch(t, own, "folder.png")
	lib := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindCollectionFolder, IsFolder: true, Path: own}
	lib.Data.PhysicalLocationsList = []string{dir}
	eq(t, "Bibliothek", len(f.Find(lib, nil, false)), 2)
}

var tinyPNG = []byte("\x89PNG\r\n\x1a\n0000")

func TestImageSavePaths(t *testing.T) {
	t.Parallel()
	series := &store.Item{Kind: kSeries, IsFolder: true, Path: "/tv/X"}
	season := &store.Item{ID: dto.NewID(), Kind: kSeason, IsFolder: true, Path: "/tv/X/S1", IndexNumber: dto.P(1)}
	movie := &store.Item{ID: dto.NewID(), Kind: kMovie, Path: "/m/A/A.mkv"}
	mixed := &store.Item{ID: dto.NewID(), Kind: kMovie, Path: "/m/A.mkv", IsInMixedFolder: true}
	episode := &store.Item{ID: dto.NewID(), Kind: kEpisode, Path: "/tv/X/S1/e.mkv"}
	album := &store.Item{ID: dto.NewID(), Kind: kMusicAlbum, IsFolder: true, Path: "/mu/B"}
	have := &store.Item{ID: dto.NewID(), Kind: kMovie, Path: "/m/A/A.mkv", Images: []store.Image{
		{Type: dto.ImageTypeBackdrop, Path: "/m/A/fanart.jpg"}, {Type: dto.ImageTypeBackdrop, Path: "/m/A/extrafanart/fanart1.jpg"},
	}}
	compat, legacy := &ImageSaver{Convention: dto.ImageSavingConventionCompatible, ExtraThumbs: true}, &ImageSaver{}
	for _, c := range []struct {
		s     *ImageSaver
		it    *store.Item
		typ   dto.ImageType
		index int
		want  string
	}{
		{compat, movie, dto.ImageTypePrimary, 0, "/m/A/poster.jpg"},
		{compat, movie, dto.ImageTypeBackdrop, 0, "/m/A/fanart.jpg"},
		{compat, have, dto.ImageTypeBackdrop, 2, "/m/A/extrafanart/fanart2.jpg /m/A/extrathumbs/thumb2.jpg"},
		{compat, movie, dto.ImageTypeThumb, 0, "/m/A/landscape.jpg"},
		{compat, movie, dto.ImageTypeDisc, 0, "/m/A/disc.jpg"},
		{compat, mixed, dto.ImageTypePrimary, 0, "/m/A-poster.jpg"},
		{compat, mixed, dto.ImageTypeBackdrop, 0, "/m/A-fanart.jpg"},
		{compat, mixed, dto.ImageTypeBackdrop, 3, "/m/A-fanart3.jpg"},
		{compat, mixed, dto.ImageTypeLogo, 0, "/m/A-logo.jpg"},
		{compat, season, dto.ImageTypePrimary, 0, "/tv/X/season01-poster.jpg"},
		{compat, season, dto.ImageTypeBackdrop, 0, "/tv/X/season01-fanart.jpg"},
		{compat, season, dto.ImageTypeThumb, 0, "/tv/X/season01-landscape.jpg"},
		{compat, season, dto.ImageTypeBanner, 0, "/tv/X/season01-banner.jpg"},
		{compat, episode, dto.ImageTypePrimary, 0, "/tv/X/S1/e-thumb.jpg"},
		{compat, album, dto.ImageTypePrimary, 0, "/mu/B/folder.jpg"},
		{compat, album, dto.ImageTypeDisc, 0, "/mu/B/cdart.jpg"},
		{legacy, movie, dto.ImageTypePrimary, 0, "/m/A/folder.jpg"},
		{legacy, movie, dto.ImageTypeBackdrop, 0, "/m/A/backdrop.jpg"},
		{legacy, have, dto.ImageTypeBackdrop, 2, "/m/A/backdrop1.jpg"},
		{legacy, mixed, dto.ImageTypePrimary, 0, "/m/A-poster.jpg"},
	} {
		tg := ImageTarget{Type: c.typ, Series: series}
		var got []string
		var err error
		if c.s == compat {
			got, err = c.s.compatiblePaths(c.it, tg, &c.index, ".jpg")
		} else {
			got = make([]string, 1)
			got[0], err = c.s.standardPath(c.it, tg, &c.index, ".jpg", true)
		}
		if err != nil {
			t.Error(err)
		}
		eq(t, string(c.it.Kind)+" "+string(c.typ), strings.Join(got, " "), c.want)
	}
}

func TestSaveImage(t *testing.T) {
	t.Parallel()
	dir, base := t.TempDir(), t.TempDir()
	touch(t, dir, "poster.jpg", "A.mkv")
	it := &store.Item{ID: dto.NewID(), Kind: kMovie, Path: filepath.Join(dir, "A.mkv"), Images: []store.Image{{Type: dto.ImageTypePrimary, Path: filepath.Join(dir, "poster.jpg")}}}
	var watched []string
	s := &ImageSaver{InternalPath: base, Convention: dto.ImageSavingConventionCompatible, MaxSize: 100, Watch: func(p string) func() {
		watched = append(watched, filepath.Base(p))
		return func() {}
	}}
	ctx := context.Background()
	p, err := s.Save(ctx, it, ImageTarget{Type: dto.ImageTypePrimary, SaveLocal: true}, bytes.NewReader(tinyPNG))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "Pfad", p, filepath.Join(dir, "poster.png"))
	eq(t, "Eintrag", it.Images[0].Path, p)
	eq(t, "beobachtet", strings.Join(watched, " "), "poster.png poster.jpg")
	if _, err := os.Stat(filepath.Join(dir, "poster.jpg")); err == nil {
		t.Error("bisheriges Bild ist noch da")
	}

	// Intern speichern lässt Bilder neben dem Medium in Ruhe
	if p, err = s.Save(ctx, it, ImageTarget{Type: dto.ImageTypePrimary}, bytes.NewReader(tinyPNG)); err != nil {
		t.Fatal(err)
	}
	eq(t, "intern", p, filepath.Join(InternalMetadataPath(base, it), "poster.png"))
	if _, err := os.Stat(filepath.Join(dir, "poster.png")); err != nil {
		t.Error("Bild neben dem Medium wurde gelöscht")
	}
	// Hintergründe werden angehängt
	for range 3 {
		if _, err = s.Save(ctx, it, ImageTarget{Type: dto.ImageTypeBackdrop}, bytes.NewReader(tinyPNG)); err != nil {
			t.Fatal(err)
		}
	}
	eq(t, "Hintergründe", len(it.ImagesOf(dto.ImageTypeBackdrop)), 3)
	eq(t, "dritter", filepath.Base(it.ImagesOf(dto.ImageTypeBackdrop)[2].Path), "backdrop2.png")

	if _, err = s.Save(ctx, it, ImageTarget{Type: dto.ImageTypeLogo}, strings.NewReader("<html>Fehler 404</html>")); !errors.Is(err, images.ErrNoImage) {
		t.Errorf("kein Bild: %v", err)
	}
	if _, err = s.Save(ctx, it, ImageTarget{Type: dto.ImageTypeLogo}, strings.NewReader(string(tinyPNG)+strings.Repeat("x", 100))); !errors.Is(err, ErrTooLarge) {
		t.Errorf("zu groß: %v", err)
	}
	if _, err = s.Save(ctx, it, ImageTarget{Type: dto.ImageTypeChapter}, bytes.NewReader(tinyPNG)); err == nil {
		t.Error("Kapitelbild wurde angenommen")
	}
}
