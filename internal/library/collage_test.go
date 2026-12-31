package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// imageService ist ein Dienst über der Datenbank eines echten Jellyfin 12.4.
func imageService(t testing.TB) *Service {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d, "referenz.db")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	ffmpeg, _ := exec.LookPath("ffmpeg")
	log := slog.New(slog.DiscardHandler)
	s := New(Deps{Config: c, Store: store.New(x, store.Paths{Data: p.Program, Metadata: p.Metadata()}), Bus: &event.Bus{}, Log: log,
		Images: images.New(images.Config{CacheDir: filepath.Join(d, "cache", "images"), FFmpeg: ffmpeg, Logger: log})})
	t.Cleanup(func() {
		s.Close()
		x.Close()
	})
	return s
}

func plainJPEG(w, h int, c color.Color) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		m.Set(i%w, i/w, c)
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

func findItem(t testing.TB, s *Service, k store.Kind, name string) *store.Item {
	t.Helper()
	m, err := s.Store.ItemsByNames(t.Context(), k, []string{name}, store.LoadAll)
	if err != nil || m[name] == nil {
		t.Fatal(k, name, err)
	}
	return m[name]
}

// picture gibt einem Eintrag ein Bild im Metadaten-Ordner.
func picture(t testing.TB, s *Service, i *store.Item, kind dto.ImageType, c color.Color) string {
	t.Helper()
	path := filepath.Join(s.Config.Metadata(), "library", i.ID.String()[:2], i.ID.String(), strings.ToLower(string(kind))+".jpg")
	if err := config.WriteFile(path, plainJPEG(60, 90, c)); err != nil {
		t.Fatal(err)
	}
	i.Images = slices.DeleteFunc(i.Images, func(b store.Image) bool { return b.Type == kind })
	i.Images = append(i.Images, store.Image{Type: kind, Path: path, DateModified: modified(path)})
	if err := s.Store.SaveImages(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	return path
}

// clearImages entfernt alle Bilder der Datenbank: Deren Dateien gibt es hier nicht.
func clearImages(t testing.TB, s *Service) {
	t.Helper()
	if _, err := s.Store.DB.Exec(t.Context(), `DELETE FROM "BaseItemImageInfos"`); err != nil {
		t.Fatal(err)
	}
}

var firstRefresh = RefreshOptions{Metadata: dto.MetadataRefreshModeDefault}

// dynamic erzeugt das Bild eines Eintrags und nennt dessen Maße und Farbe in der Mitte des linken oberen Viertels.
func dynamic(t testing.TB, s *Service, i *store.Item, o RefreshOptions) string {
	t.Helper()
	changed, err := s.DynamicImage(t.Context(), i, o)
	if err != nil {
		t.Fatal(i.Name, err)
	}
	if !changed {
		return "nichts"
	}
	b := i.Image(dto.ImageTypePrimary, 0)
	if b == nil || !strings.HasPrefix(b.Path, s.Config.Metadata()) {
		t.Fatalf("%s: %+v", i.Name, b)
	}
	f, err := os.Open(b.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, _, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	r, g, bl, _ := m.At(m.Bounds().Dx()/8, m.Bounds().Dy()/8).RGBA()
	name := "?"
	switch {
	case r > 2*g && r > 2*bl:
		name = "rot"
	case g > 2*r && g > 2*bl:
		name = "grün"
	case bl > 2*r && bl > 2*g:
		name = "blau"
	}
	return fmt.Sprintf("%d×%d %s", m.Bounds().Dx(), m.Bounds().Dy(), name)
}

var (
	red   = color.RGBA{220, 20, 20, 255}
	green = color.RGBA{20, 200, 20, 255}
	blue  = color.RGBA{20, 20, 220, 255}
)

func TestDynamicImage(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	kindFolder, kindLibrary := dto.BaseItemKindFolder, dto.BaseItemKindCollectionFolder
	expect := func(k store.Kind, name, want string) *store.Item {
		t.Helper()
		i := findItem(t, s, k, name)
		if got := dynamic(t, s, i, firstRefresh); got != want {
			t.Errorf("%s %s: %s, erwartet %s", k, name, got, want)
		}
		return i
	}
	for _, n := range []string{"Filme", "Serien", "Musik", "Fotos"} {
		expect(kindLibrary, n, "nichts")
	}

	movie, series := findItem(t, s, dto.BaseItemKindMovie, "Interstellar"), findItem(t, s, dto.BaseItemKindSeries, "Dark")
	picture(t, s, movie, dto.ImageTypePrimary, red)
	picture(t, s, series, dto.ImageTypePrimary, green)
	picture(t, s, findItem(t, s, dto.BaseItemKindMusicArtist, "Testkünstler"), dto.ImageTypePrimary, blue)
	expect(kindLibrary, "Filme", "960×540 rot")
	expect(kindLibrary, "Serien", "960×540 grün")
	expect(kindLibrary, "Musik", "960×540 blau") // Künstler dieser Bibliothek, nicht deren Alben
	expect(kindLibrary, "Fotos", "nichts")
	picture(t, s, movie, dto.ImageTypeBackdrop, green)
	expect(kindLibrary, "Filme", "960×540 grün") // Hintergrund geht vor

	tested := 0
	for _, g := range movie.Genres {
		if !slices.Contains(series.Genres, g) { // sonst entscheidet der Zufall
			expect(dto.BaseItemKindGenre, g, "600×600 rot")
			tested++
		}
	}
	if tested == 0 {
		t.Error("kein Genre geprüft")
	}
	expect(dto.BaseItemKindMusicGenre, "Rock", "nichts")
	picture(t, s, findItem(t, s, dto.BaseItemKindAudio, "Lied 2"), dto.ImageTypePrimary, green)
	expect(dto.BaseItemKindMusicGenre, "Rock", "600×600 grün")

	// Ordner und Alben übernehmen das erste Bild darin unverändert, der Medienordner einer Bibliothek bekommt keines.
	expect(dto.BaseItemKindMusicAlbum, "Erstes Album", "60×90 grün")
	picture(t, s, findItem(t, s, dto.BaseItemKindPhoto, "bild2"), dto.ImageTypePrimary, blue)
	expect(dto.BaseItemKindPhotoAlbum, "Urlaub", "60×90 blau")
	expect(kindLibrary, "Fotos", "960×540 blau")
	expect(kindFolder, "Fotos", "nichts")
	sub := &store.Item{ID: findItem(t, s, dto.BaseItemKindPhotoAlbum, "Urlaub").ID, Kind: kindFolder, Name: "Urlaub", ParentID: findItem(t, s, kindFolder, "Fotos").ID}
	if got := dynamic(t, s, sub, firstRefresh); got != "60×90 blau" {
		t.Error("gewöhnlicher Ordner:", got)
	}

	// Für diese Arten erzeugt das Original nichts.
	expect(dto.BaseItemKindSeason, "Specials", "nichts")
	expect(dto.BaseItemKindMovie, "Matrix", "nichts")
}

func TestDynamicImageViews(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	users, err := s.Store.Users(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	u := users[0]
	movie := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	series := findItem(t, s, dto.BaseItemKindSeries, "Dark")
	picture(t, s, movie, dto.ImageTypePrimary, red)
	picture(t, s, series, dto.ImageTypeThumb, green)
	library := findItem(t, s, dto.BaseItemKindCollectionFolder, "Filme")
	view := func(kind string, change ...func(*store.Item)) *store.Item {
		i := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindUserView, Name: "Ansicht", Data: store.ItemData{ViewType: kind, UserId: u.ID}}
		for _, f := range change {
			f(i)
		}
		return i
	}
	expect := func(what string, i *store.Item, want string) {
		t.Helper()
		if got := dynamic(t, s, i, firstRefresh); got != want {
			t.Errorf("%s: %s, erwartet %s", what, got, want)
		}
	}
	of := func(i *store.Item) { i.Data.DisplayParentId = library.ID }
	expect("Filme einer Bibliothek", view("movies", of), "960×540 rot")
	expect("Serien in der Filmbibliothek", view("tvshows", of), "nichts")
	expect("Musik", view("music", of), "nichts")
	expect("ohne zusammengefasste Bibliotheken", view("tvshows"), "nichts")
	u.Config.GroupedFolders = []dto.ID{library.ID, findItem(t, s, dto.BaseItemKindCollectionFolder, "Serien").ID}
	if err := s.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	expect("zusammengefasste Serien", view("tvshows"), "960×540 grün")

	episode := findItem(t, s, dto.BaseItemKindEpisode, "Geheimnisse") // gehört zu Dark
	track, album := findItem(t, s, dto.BaseItemKindAudio, "Lied 1"), findItem(t, s, dto.BaseItemKindMusicAlbum, "Erstes Album")
	list := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindPlaylist, Name: "Liste", Links: []store.Link{{ItemID: episode.ID}, {ItemID: dto.NewID()}, {ItemID: track.ID}}}
	expect("Wiedergabeliste ohne Bilder", list, "nichts")
	picture(t, s, album, dto.ImageTypePrimary, blue)
	expect("Lied zählt als Album", list, "600×600 blau")
	picture(t, s, series, dto.ImageTypePrimary, green)
	if i, err := s.playlistTitles(t.Context(), list); err != nil || len(i) != 2 || i[0].ID != series.ID || i[1].ID != album.ID {
		t.Errorf("Reihenfolge der Wiedergabeliste: %v %v", i, err)
	}
}

// Wann ein vorhandenes Bild ersetzt wird.
func TestDynamicImageRenewal(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	picture(t, s, findItem(t, s, dto.BaseItemKindMovie, "Interstellar"), dto.ImageTypePrimary, red)
	i := findItem(t, s, dto.BaseItemKindCollectionFolder, "Filme")
	i.DateLastRefreshed = dto.Now()
	later := RefreshOptions{Metadata: dto.MetadataRefreshModeDefault}
	expect := func(what string, o RefreshOptions, want bool) {
		t.Helper()
		if got := dynamic(t, s, i, o); (got != "nichts") != want {
			t.Errorf("%s: %s", what, got)
		}
	}
	expect("ohne Metadaten", RefreshOptions{}, false)
	expect("ausdrücklich ohne", RefreshOptions{Metadata: dto.MetadataRefreshModeNone}, false)
	i.IsLocked = true
	expect("gesperrt", RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh}, false)
	i.IsLocked = false
	expect("noch keines", later, true)
	expect("frisch", later, false)
	expect("alles neu", RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh}, true)
	i.Images[0].DateModified = dto.At(time.Now().Add(-8 * 24 * time.Hour))
	expect("nach einer Woche", later, true)

	own := i.Images[0]
	i.Images[0].Path = filepath.Join(t.TempDir(), "eigenes.jpg")
	expect("eigenes Bild", RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh}, false)
	i.Images[0].Path = "https://example.org/bild.jpg"
	expect("Bild aus dem Netz", RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh}, false)

	g := findItem(t, s, dto.BaseItemKindGenre, "Science Fiction")
	g.DateLastRefreshed = dto.Now()
	i = g
	expect("Genre", later, true)
	expect("Genre unverändert", later, false)
	g.Images[0].DateModified = dto.At(g.Images[0].DateModified.Add(-time.Minute))
	expect("Datei geändert", later, true)
	if own.Path == g.Images[0].Path {
		t.Error("gleicher Ort für zwei Einträge")
	}
}

func TestLibrarySplashscreen(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	if err := s.Splashscreen(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.SplashscreenPath()); err == nil {
		t.Fatal("ohne Titel darf nichts entstehen")
	}
	movie := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	picture(t, s, movie, dto.ImageTypePrimary, red)
	picture(t, s, movie, dto.ImageTypeBackdrop, blue)
	movie.InheritedParentalRating = dto.P(18)
	if err := s.Store.Save(t.Context(), movie); err != nil {
		t.Fatal(err)
	}
	if err := s.Splashscreen(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.SplashscreenPath()); err == nil {
		t.Fatal("Titel ab 18 gehören nicht auf das Startbild")
	}
	movie.InheritedParentalRating = dto.P(12)
	if err := s.Store.Save(t.Context(), movie); err != nil {
		t.Fatal(err)
	}
	if err := s.Splashscreen(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d, err := images.Dimensions(s.SplashscreenPath()); err != nil || d != (images.Size{Width: 1920, Height: 1080}) {
		t.Error(d, err)
	}
}

// remote trägt bei einem Eintrag eine Netzadresse ein.
func remote(t testing.TB, s *Service, i *store.Item, address string) {
	t.Helper()
	i.Images = []store.Image{{Type: dto.ImageTypePrimary, Path: address}}
	if err := s.Store.SaveImages(t.Context(), i); err != nil {
		t.Fatal(err)
	}
}

func TestLocalImage(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	i := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	remote(t, s, i, "https://example.org/fehlt.jpg|https://example.org/poster.jpg")
	var calls, events atomic.Int32
	event.On(s.Bus, func(event.ItemsChanged) { events.Add(1) })
	ctx := t.Context()
	s.metadata.fetch = func(_ context.Context, u string) ([]byte, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		if strings.HasSuffix(u, "fehlt.jpg") {
			return nil, &online.StatusError{Source: "example.org", Status: http.StatusNotFound}
		}
		return plainJPEG(60, 90, red), nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			b, err := s.LocalImage(ctx, i, dto.ImageTypePrimary, 0)
			if err != nil || !b.IsLocal() || b.Width != 60 || b.Height != 90 || b.BlurHash == "" {
				t.Errorf("%+v %v", b, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 2 || events.Load() != 1 {
		t.Errorf("%d Abrufe, %d Ereignisse", calls.Load(), events.Load())
	}
	saved := findItem(t, s, dto.BaseItemKindMovie, "Interstellar").Image(dto.ImageTypePrimary, 0)
	if saved == nil || !saved.IsLocal() || saved.Width != 60 {
		t.Errorf("nicht gespeichert: %+v", saved)
	}
	// Ein alter Stand des Eintrags holt das Bild nicht noch einmal.
	if b, err := s.LocalImage(ctx, i, dto.ImageTypePrimary, 0); err != nil || b.Path != saved.Path {
		t.Errorf("%+v %v", b, err)
	}
	for _, n := range []int{-1, 1} {
		if _, err := s.LocalImage(ctx, i, dto.ImageTypePrimary, n); !errors.Is(err, fs.ErrNotExist) {
			t.Error(n, err)
		}
	}

	// Bei einer Störung bleibt die Adresse, wird aber nicht ständig neu versucht. Was es nicht (mehr) gibt oder unbrauchbar ist, entfällt.
	for n, c := range []struct {
		body   string
		status int
		stays  bool
	}{
		{status: http.StatusBadGateway, stays: true},
		{status: http.StatusNotFound},
		{body: "<html>Fehler</html>"},
		{body: `<svg xmlns="http://www.w3.org/2000/svg"><image href="file:///etc/passwd"/></svg>`},
	} {
		remote(t, s, i, "https://example.org/"+fmt.Sprint(n))
		calls.Store(0)
		s.metadata.fetch = func(context.Context, string) ([]byte, error) {
			calls.Add(1)
			if c.status != 0 {
				return nil, &online.StatusError{Source: "example.org", Status: c.status}
			}
			return []byte(c.body), nil
		}
		for range 3 {
			if _, err := s.LocalImage(ctx, i, dto.ImageTypePrimary, 0); err == nil {
				t.Error(n, "angenommen")
			}
		}
		if calls.Load() != 1 {
			t.Error(n, calls.Load(), "Versuche")
		}
		if b := findItem(t, s, dto.BaseItemKindMovie, "Interstellar").Images; c.stays != (len(b) == 1 && !b[0].IsLocal()) || !c.stays && len(b) > 0 {
			t.Errorf("%d: %+v", n, b)
		}
	}
}

// Bildadressen stammen auch aus NFO-Dateien: Der Server darf darüber nicht ins eigene Netz greifen.
// Stürzt der Abruf ab, bekommen alle Wartenden einen Fehler, und der Eintrag bleibt nicht gesperrt.
func TestLocalImagePanic(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	i := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	remote(t, s, i, "https://example.org/kaputt.jpg")
	s.metadata.fetch = func(context.Context, string) ([]byte, error) {
		time.Sleep(50 * time.Millisecond)
		panic("oh")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if b, err := s.LocalImage(t.Context(), i, dto.ImageTypePrimary, 0); err == nil {
				t.Error("kein Fehler", b)
			}
		})
	}
	wg.Wait()
	unlocked := make(chan bool)
	go func() { s.Lock(i.ID)(); imageEdits.lock(i.ID)(); close(unlocked) }()
	select {
	case <-unlocked:
	case <-time.After(10 * time.Second):
		t.Error("der Eintrag bleibt gesperrt")
	}
}

func TestLocalImageBlocked(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	var hits atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(plainJPEG(10, 10, red))
	}))
	defer h.Close()
	i := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	remote(t, s, i, h.URL+"/poster.jpg")
	if _, err := s.LocalImage(t.Context(), i, dto.ImageTypePrimary, 0); err == nil || hits.Load() > 0 {
		t.Error("Abruf aus dem eigenen Netz:", err, hits.Load())
	}
}

func TestDescribeImages(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	i := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	picture(t, s, i, dto.ImageTypePrimary, red)
	picture(t, s, i, dto.ImageTypeBackdrop, green)
	i.Images[1].Path += ".fehlt"
	if err := s.Store.SaveImages(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	var events int
	event.On(s.Bus, func(event.ItemsChanged) { events++ })
	for range 2 {
		var err error
		if i, err = s.DescribeImages(t.Context(), i); err != nil {
			t.Fatal(err)
		}
		if b := i.Images[0]; b.Width != 60 || b.Height != 90 || b.BlurHash == "" || len(i.Images) != 2 {
			t.Errorf("%+v", i.Images)
		}
	}
	if events != 1 {
		t.Errorf("%d Ereignisse, gemeldet wird nur eine Änderung", events)
	}
}

// Gleichzeitige Änderungen an einem Eintrag dürfen einander nicht überschreiben.
func TestEditImagesParallel(t *testing.T) {
	t.Parallel()
	s := imageService(t)
	clearImages(t, s)
	stale := findItem(t, s, dto.BaseItemKindMovie, "Interstellar")
	id := stale.ID
	var wg sync.WaitGroup
	for n := range 6 {
		wg.Go(func() {
			if err := s.SetImage(t.Context(), id, dto.ImageTypeBackdrop, plainJPEG(20+n, 20, blue)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	// Auch eine Aktualisierung, die den Eintrag schon vorher geladen hatte, lässt die neuen Bilder stehen.
	if _, err := s.Refresh(t.Context(), stale, RefreshOptions{ForceSave: true}); err != nil {
		t.Error(err)
	}
	l := findItem(t, s, dto.BaseItemKindMovie, "Interstellar").Images
	paths := map[string]bool{}
	for _, b := range l {
		paths[b.Path] = true
	}
	if len(l) != 6 || len(paths) != 6 {
		t.Errorf("%d Bilder, %d Dateien", len(l), len(paths))
	}
	if err := s.SetImage(t.Context(), dto.NewID(), dto.ImageTypePrimary, plainJPEG(5, 5, red)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("unbekannter Eintrag:", err)
	}
}
