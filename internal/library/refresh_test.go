package library

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// source ist ein Anbieter für Metadaten und Bilder, wie ihn der Test braucht.
type source struct {
	name   string
	kinds  []store.Kind // leer = alle
	get    func(l metadata.Lookup) (*metadata.Result, error)
	images []metadata.RemoteImage
	types  []dto.ImageType
	fails  error // beim Abfragen der Bilder

	mu   sync.Mutex
	seen []metadata.Lookup
}

func (s *source) Name() string { return s.name }
func (s *source) Supports(k store.Kind) bool {
	return s.get != nil && (len(s.kinds) == 0 || slices.Contains(s.kinds, k))
}
func (s *source) Metadata(_ context.Context, l metadata.Lookup) (*metadata.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, l)
	return s.get(l)
}

func (s *source) Search(_ context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, l)
	if s.fails != nil {
		return nil, s.fails
	}
	return []dto.RemoteSearchResult{{Name: s.name + ":" + l.Name, ProviderIds: map[string]string{"Tmdb": "1"}, SearchProviderName: s.name}}, nil
}
func (s *source) SupportsImages(store.Kind) []dto.ImageType { return s.types }
func (s *source) Images(context.Context, metadata.Lookup) ([]metadata.RemoteImage, error) {
	return slices.Clone(s.images), s.fails
}

func (s *source) last() metadata.Lookup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[len(s.seen)-1]
}

func (s *source) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

func answer(i store.Item, people ...store.Person) func(metadata.Lookup) (*metadata.Result, error) {
	return func(l metadata.Lookup) (*metadata.Result, error) {
		c := i // jeder Aufruf bekommt eigene Daten
		c.Kind, c.ProviderIDs = l.Kind, map[string]string{}
		for k, v := range i.ProviderIDs {
			c.ProviderIDs[k] = v
		}
		return &metadata.Result{Item: &c, People: slices.Clone(people)}, nil
	}
}

// online tauscht die Anbieter und alles aus, was ins Netz oder an ffmpeg ginge.
func (b *bed) sources(l ...*source) *bed {
	b.Online = &online.Set{}
	for _, p := range l {
		if p.get != nil {
			b.Online.Metadata = append(b.Online.Metadata, p)
		}
		if len(p.types) > 0 {
			b.Online.Images = append(b.Online.Images, p)
		}
	}
	b.metadata.fetch = func(_ context.Context, url string) ([]byte, error) {
		if strings.Contains(url, "weg") {
			return nil, &online.StatusError{Source: "Test", Status: http.StatusNotFound}
		}
		return append(plainJPEG(20, 10, color.RGBA{uint8(len(url)), 0, 0, 255}), url...), nil // jedes ist anders groß
	}
	b.metadata.extract = func(context.Context, *store.Item, string, dto.ImageType) ([]byte, error) { return nil, nil }
	b.metadata.analyze = func(_ context.Context, i *store.Item, _ RefreshOptions) error {
		i.RunTimeTicks = dto.P(int64(6e10))
		return nil
	}
	return b
}

func (b *bed) refresh(i *store.Item, o RefreshOptions) (*store.Item, event.Reason) {
	b.t.Helper()
	r, err := b.Refresh(b.t.Context(), i, o)
	if err != nil {
		b.t.Fatal(err)
	}
	n, err := b.Store.Item(b.t.Context(), i.ID)
	if err != nil || n == nil {
		b.t.Fatal(n, err)
	}
	return n, r
}

func (b *bed) edit(i *store.Item, do func(i *store.Item)) *store.Item {
	b.t.Helper()
	n, err := b.Edit(b.t.Context(), i.ID, event.ReasonEdit, func(i *store.Item) error { do(i); return nil })
	if err != nil {
		b.t.Fatal(err)
	}
	return n
}

var (
	full    = RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, Images: dto.MetadataRefreshModeFullRefresh}
	gaps    = RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault}
	replace = RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, ReplaceAllMetadata: true, RemoveOldMetadata: true}
)

const film = "Filme/Alpha (2001)/Alpha (2001).mkv"

func movieWith(t *testing.T, l ...*source) (*bed, *store.Item) {
	b := newBed(t, nil).file(film).sources(l...)
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	return b, b.must(film)
}

func TestRefreshMovie(t *testing.T) {
	t.Parallel()
	p := &source{name: "A", kinds: []store.Kind{dto.BaseItemKindMovie}, types: []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop, dto.ImageTypeLogo},
		images: []metadata.RemoteImage{
			{URL: "http://b/weg", Type: dto.ImageTypePrimary, Language: "en", Rating: dto.P(9.0)},
			{URL: "http://b/plakat", Type: dto.ImageTypePrimary, Language: "en"},
			{URL: "http://b/klein", Type: dto.ImageTypeBackdrop, Width: 1279},
			{URL: "http://b/hinten1", Type: dto.ImageTypeBackdrop, Width: 1920},
			{URL: "http://b/hinten22", Type: dto.ImageTypeBackdrop, Width: 1920},
		},
		get: answer(store.Item{Name: "Alpha!", Overview: "Text", OfficialRating: "FSK-16", Genres: []string{"Drama", "Krimi"}, Studios: []string{"Studio"},
			ProviderIDs: map[string]string{"Tmdb": "11", "Imdb": "tt0113375"}, PremiereDate: dto.At(time.Date(2001, 3, 4, 0, 0, 0, 0, time.UTC))},
			store.Person{Name: "Erna Muster", Type: dto.PersonKindActor, Role: "Sie", ProviderIDs: map[string]string{"Tmdb": "7"}, ImageURL: "http://b/erna"},
			store.Person{Name: "Udo Regie", Type: dto.PersonKindDirector})}
	b, i := movieWith(t, p)
	l := p.last()
	same(t, "Suche", []any{l.Name, dto.V(l.Year), l.Language, l.Country, l.Kind}, []any{"Alpha", 2001, "en", "US", dto.BaseItemKindMovie})
	same(t, "Angaben", []any{i.Name, i.Overview, i.OfficialRating, i.Genres, i.Studios, i.ProviderIDs, i.PremiereDate.Format(time.DateOnly), i.IsLocked},
		[]any{"Alpha!", "Text", "FSK-16", []string{"Drama", "Krimi"}, []string{"Studio"}, map[string]string{"Tmdb": "11", "Imdb": "tt0113375"}, "2001-03-04", false})
	if dto.V(i.InheritedParentalRating) != 16 || i.DateLastRefreshed.IsZero() {
		t.Error("Jugendschutz oder Zeitpunkt:", i.InheritedParentalRating, i.DateLastRefreshed)
	}
	same(t, "Bilder", []int{len(i.ImagesOf(dto.ImageTypePrimary)), len(i.ImagesOf(dto.ImageTypeBackdrop)), len(i.ImagesOf(dto.ImageTypeLogo))}, []int{1, 1, 0})
	for _, m := range i.Images {
		if st, err := os.Stat(m.Path); err != nil || st.Size() == 0 || !strings.HasPrefix(m.Path, b.Config.Metadata()) || m.Width == 0 || m.BlurHash == "" {
			t.Errorf("Bild %+v: %v", m, err)
		}
	}
	m, err := b.Store.People(t.Context(), i.ID)
	people := m[i.ID]
	if err != nil || len(people) != 2 || people[0].Name != "Erna Muster" || people[0].Role != "Sie" || people[1].Type != dto.PersonKindDirector {
		t.Fatal(people, err)
	}
	erna, err := b.Store.Item(t.Context(), NameID(b.Config, dto.BaseItemKindPerson, "Erna Muster"))
	if err != nil || erna == nil || erna.Provider("Tmdb") != "7" {
		t.Fatal("Person:", erna, err)
	}
	for _, g := range []struct {
		k    store.Kind
		name string
	}{{dto.BaseItemKindGenre, "Drama"}, {dto.BaseItemKindStudio, "Studio"}} {
		if x, err := b.Store.Item(t.Context(), NameID(b.Config, g.k, g.name)); err != nil || x == nil {
			t.Error(g.name, "fehlt", err)
		}
	}
	// Unverändert: niemand wird gefragt.
	n := p.asked()
	if _, r := b.refresh(i, gaps); r != 0 || p.asked() != n {
		t.Error("unnötig neu geholt:", r, p.asked()-n)
	}
	b.scan()
	if p.asked() != n || len(b.updated) > 0 {
		t.Error("Scan ohne Änderung:", p.asked()-n, b.updated)
	}
}

func TestRefreshLocks(t *testing.T) {
	t.Parallel()
	p := &source{name: "A", get: answer(store.Item{Name: "Neu", Overview: "neu", Tagline: "neu", Genres: []string{"Neu"}})}
	b, i := movieWith(t, p)
	i = b.edit(i, func(i *store.Item) {
		i.Name, i.Overview, i.Tagline, i.Genres = "Eigen", "eigen", "eigen", []string{"Eigen"}
		i.LockedFields = []dto.MetadataField{dto.MetadataFieldName, dto.MetadataFieldGenres}
	})
	i, _ = b.refresh(i, full)
	same(t, "nur Lücken", []any{i.Name, i.Overview, i.Tagline, i.Genres}, []any{"Eigen", "eigen", "eigen", []string{"Eigen"}})
	i, _ = b.refresh(i, replace)
	same(t, "gesperrte Felder", []any{i.Name, i.Overview, i.Tagline, i.Genres}, []any{"Eigen", "neu", "neu", []string{"Eigen"}})
	i = b.edit(i, func(i *store.Item) { i.IsLocked, i.Overview = true, "bleibt" })
	n := p.asked()
	i, _ = b.refresh(i, replace)
	same(t, "gesperrter Eintrag", []any{i.Overview, p.asked()}, []any{"bleibt", n})
}

// Nach MetadataServiceRefreshTests.cs. Anders als im Original löscht ein ausgefallener Anbieter auch beim Ersetzen nichts.
func TestRefreshFailures(t *testing.T) {
	t.Parallel()
	down := errors.New("nicht erreichbar")
	a, c := &source{name: "A", get: answer(store.Item{Overview: "alt"})}, &source{name: "B", get: answer(store.Item{Tagline: "alt"})}
	b, i := movieWith(t, a, c)
	same(t, "Ausgang", []string{i.Overview, i.Tagline}, []string{"alt", "alt"})
	stamp := i.DateLastRefreshed
	a.get, c.get = func(metadata.Lookup) (*metadata.Result, error) { return nil, down }, answer(store.Item{Tagline: "neu"})
	i, _ = b.refresh(i, replace)
	same(t, "einer fällt aus", []any{i.Overview, i.Tagline, i.DateLastRefreshed}, []any{"alt", "neu", stamp})
	c.get = a.get
	i, _ = b.refresh(i, replace)
	same(t, "alle fallen aus", []any{i.Overview, i.Tagline, i.DateLastRefreshed}, []any{"alt", "neu", stamp})
	a.get = answer(store.Item{Name: "Anderer"})
	o := replace
	o.Identify = &dto.RemoteSearchResult{Name: "Anderer", ProviderIds: map[string]string{"Tmdb": "5"}, SearchProviderName: "A"}
	i, _ = b.refresh(i, o)
	same(t, "nach Identifizieren", []any{i.Name, i.Overview, i.Tagline}, []any{"Anderer", "", ""})
	c.get = answer(store.Item{Tagline: "neu"})
	i, _ = b.refresh(i, replace)
	same(t, "alle antworten", []any{i.Overview, i.Tagline}, []any{"", "neu"})
	if !i.DateLastRefreshed.After(stamp.Time) {
		t.Error("Zeitpunkt nicht fortgeschrieben")
	}
	// Findet niemand etwas, wird nur bei vollständigem Auffrischen der Zeitpunkt gespeichert.
	none := func(metadata.Lookup) (*metadata.Result, error) { return nil, nil }
	a.get, c.get, stamp = none, none, i.DateLastRefreshed
	if n, _ := b.refresh(i, gaps); !n.DateLastRefreshed.Equal(stamp.Time) {
		t.Error("ohne Fund gespeichert")
	}
	if n, _ := b.refresh(i, full); !n.DateLastRefreshed.After(stamp.Time) || n.Tagline != "neu" {
		t.Error("Zeitpunkt oder Angaben:", n.DateLastRefreshed, n.Tagline)
	}
}

func TestRefreshProviderIDs(t *testing.T) {
	t.Parallel()
	a := &source{name: "A", get: answer(store.Item{ProviderIDs: map[string]string{"Tmdb": "nm0000123", "Imdb": "tt0113375"}})}
	c := &source{name: "B", get: func(metadata.Lookup) (*metadata.Result, error) { return nil, nil }}
	b, i := movieWith(t, a, c)
	same(t, "fremde Kennung", i.ProviderIDs, map[string]string{"Imdb": "tt0113375"})
	same(t, "weitergereicht", c.last().ProviderIDs, map[string]string{"Imdb": "tt0113375"})
	a.get = answer(store.Item{ProviderIDs: map[string]string{"Tmdb": "12345"}})
	x := &metadata.Lookup{ProviderIDs: map[string]string{"Tmdb": "nm0000123"}}
	addIDs(x.ProviderIDs, map[string]string{"tmdb": "12345"})
	same(t, "unbrauchbare ersetzt", x.ProviderIDs, map[string]string{"tmdb": "12345"})
	b.refresh(i, full)
	same(t, "für den nächsten", c.last().ProviderIDs["Tmdb"], "12345")
}

func TestRefreshLanguage(t *testing.T) {
	t.Parallel()
	in := func(lang, text string) func(metadata.Lookup) (*metadata.Result, error) {
		return func(metadata.Lookup) (*metadata.Result, error) {
			return &metadata.Result{Item: &store.Item{Overview: text}, Language: lang}, nil
		}
	}
	a, c := &source{name: "A", get: in("en", "english")}, &source{name: "B", get: in("de", "deutsch")}
	b := newBed(t, nil).file(film).sources(a, c)
	dir := b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	o, err := b.Config.LibraryOptions(dir)
	if err != nil {
		t.Fatal(err)
	}
	o = config.Clone(o)
	o.PreferredMetadataLanguage, o.MetadataCountryCode = "de", "AT"
	if err := b.Config.SaveLibraryOptions(dir, o); err != nil {
		t.Fatal(err)
	}
	b.scan()
	i := b.must(film)
	same(t, "Sprache der Bibliothek", []string{a.last().Language, a.last().Country, i.Overview}, []string{"de", "AT", "deutsch"})
	i = b.edit(i, func(i *store.Item) { i.PreferredMetadataLanguage = "en" })
	i, _ = b.refresh(i, replace)
	same(t, "Sprache des Eintrags", []string{a.last().Language, a.last().Country, i.Overview}, []string{"en", "AT", "english"})
}

func TestRefreshWhenDue(t *testing.T) {
	t.Parallel()
	p := &source{name: "A", get: answer(store.Item{Overview: "x"})}
	b, i := movieWith(t, p)
	n := p.asked()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(i.Path, later, later); err != nil {
		t.Fatal(err)
	}
	i, _ = b.refresh(i, gaps)
	if p.asked() != n+1 || i.DateModified.Sub(later).Abs() > time.Second {
		t.Error("geänderte Datei:", p.asked()-n, i.DateModified)
	}
	o := gaps
	o.options = config.DefaultLibraryOptions()
	o.options.AutomaticRefreshIntervalDays = 30
	b.refresh(i, o)
	same(t, "noch frisch", p.asked(), n+1)
	i.DateLastRefreshed, i.DateLastSaved = dto.At(time.Now().AddDate(0, 0, -31)), dto.Now()
	if err := b.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	b.refresh(i, o)
	same(t, "nach 31 Tagen", p.asked(), n+2)
}

func TestRefreshNfo(t *testing.T) {
	t.Parallel()
	p := &source{name: "A", get: answer(store.Item{Name: "Netz", Overview: "Netz", Tagline: "Netz"})}
	b := newBed(t, nil).file(film).sources(p)
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	nfo := filepath.Join(b.media, filepath.Dir(film), "movie.nfo")
	writeText(t, nfo, `<movie><title>Datei</title><plot>Datei</plot></movie>`)
	b.scan()
	i := b.must(film)
	same(t, "NFO vor Netz", []string{i.Name, i.Overview, i.Tagline}, []string{"Datei", "Datei", "Netz"})
	n := p.asked()
	writeText(t, nfo, `<movie><title>Geändert</title><plot>Datei</plot><lockdata>true</lockdata></movie>`)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(nfo, later, later); err != nil {
		t.Fatal(err)
	}
	i, _ = b.refresh(i, gaps)
	same(t, "geänderte NFO", []any{i.Name, i.IsLocked, p.asked()}, []any{"Geändert", true, n})
	// Nach einer Änderung von Hand wird eine vorhandene Datei nachgeführt.
	b.edit(i, func(i *store.Item) { i.Overview = "Von Hand" })
	if text, err := os.ReadFile(nfo); err != nil || !strings.Contains(string(text), "Von Hand") {
		t.Errorf("NFO nicht nachgeführt: %s %v", text, err)
	}
}

func TestRefreshCollectionFromTmdb(t *testing.T) {
	t.Parallel()
	i := store.Item{ProviderIDs: map[string]string{"TmdbCollection": "99"}}
	i.Data.TmdbCollectionName = "Alpha-Reihe"
	b := newBed(t, nil).file(film, "Filme/Beta (2002)/Beta (2002).mkv").sources(&source{name: "A", get: answer(i)})
	dir := b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	o, _ := b.Config.LibraryOptions(dir)
	o = config.Clone(o)
	o.AutomaticallyAddToCollection = true
	if err := b.Config.SaveLibraryOptions(dir, o); err != nil {
		t.Fatal(err)
	}
	b.scan()
	set := findItem(t, b.Service, dto.BaseItemKindBoxSet, "Alpha-Reihe")
	if set, err := b.Store.Item(t.Context(), set.ID); err != nil || len(set.Links) != 2 {
		t.Error("Sammlung:", set, err)
	}
}

func TestRefreshImages(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		kind            dto.ImageType
		have, limit, on int // vorhanden, Höchstzahl, angeboten
		force           bool
		want            int
		changed         bool
	}{
		{dto.ImageTypePrimary, 0, 1, 2, false, 1, true},
		{dto.ImageTypeBackdrop, 0, 2, 4, false, 2, true},
		{dto.ImageTypePrimary, 1, 1, 1, false, 1, false},
		{dto.ImageTypeBackdrop, 2, 2, 2, false, 2, false},
		{dto.ImageTypeBackdrop, 1, 2, 2, false, 2, true},
		{dto.ImageTypePrimary, 1, 1, 1, true, 1, true},
		{dto.ImageTypeBackdrop, 2, 2, 2, true, 2, true},
		{dto.ImageTypePrimary, 1, 1, 0, true, 1, false}, // ohne neue Bilder bleiben die alten
		{dto.ImageTypeBackdrop, 2, 2, 0, true, 2, false},
		{dto.ImageTypeLogo, 0, 0, 1, false, 0, false},
	} {
		t.Run(fmt.Sprintf("%s/%d/%d/%d/%v", x.kind, x.have, x.limit, x.on, x.force), func(t *testing.T) {
			t.Parallel()
			p := &source{name: "P", types: []dto.ImageType{x.kind}}
			b, i := movieWith(t, p)
			dir := filepath.Join(b.Config.Metadata(), "library", i.ID.String()[:2], i.ID.String())
			for n := range x.have {
				f := filepath.Join(dir, fmt.Sprintf("%s%s.jpg", map[dto.ImageType]string{dto.ImageTypePrimary: "poster", dto.ImageTypeBackdrop: "backdrop"}[x.kind], []string{"", "1"}[n]))
				if err := config.WriteFile(f, plainJPEG(3+n, 3, color.White)); err != nil {
					t.Fatal(err)
				}
			}
			for n := range x.on {
				p.images = append(p.images, metadata.RemoteImage{URL: "http://b/" + strings.Repeat("x", n), Type: x.kind, Width: 5000})
			}
			i, _ = b.refresh(i, gaps) // trägt die Bilder im Ordner ein
			same(t, "vorhanden", len(i.ImagesOf(x.kind)), x.have)
			o := RefreshOptions{Images: dto.MetadataRefreshModeFullRefresh, ReplaceAllImages: x.force, options: config.DefaultLibraryOptions()}
			o.options.TypeOptions = []dto.TypeOptions{{Type: "Movie", ImageFetchers: []string{"P"}, ImageOptions: []dto.ImageOption{{Type: x.kind, Limit: x.limit, MinWidth: 10}}}}
			before := i.Images
			i, _ = b.refresh(i, o)
			l := i.ImagesOf(x.kind)
			same(t, "Anzahl", len(l), x.want)
			changed := !slices.EqualFunc(before, i.Images, func(a, b store.Image) bool { return a.Path == b.Path && a.Width == b.Width })
			same(t, "geändert", changed, x.changed)
			for _, m := range l {
				if _, err := os.Stat(m.Path); err != nil {
					t.Error(err)
				}
				if x.force && x.on > 0 && m.Width < 10 {
					t.Error("altes Bild geblieben:", m.Path)
				}
			}
		})
	}
}

func TestRefreshImageRules(t *testing.T) {
	t.Parallel()
	pic := func(w int, name string) metadata.RemoteImage {
		return metadata.RemoteImage{URL: "http://b/" + name, Type: dto.ImageTypePrimary, Width: w}
	}
	p := &source{name: "P", types: []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeLogo}, images: []metadata.RemoteImage{pic(9, "schmal")}}
	b, i := movieWith(t)
	b.sources(p)
	o := RefreshOptions{Images: dto.MetadataRefreshModeFullRefresh, options: config.DefaultLibraryOptions()}
	o.options.TypeOptions = []dto.TypeOptions{{Type: "Movie", ImageFetchers: []string{"P"}, ImageOptions: []dto.ImageOption{{Type: dto.ImageTypePrimary, Limit: 1, MinWidth: 10}}}}
	i, _ = b.refresh(i, o)
	same(t, "zu schmal", len(i.Images), 0)
	p.images = []metadata.RemoteImage{pic(0, "unbekannt")}
	i, _ = b.refresh(i, o)
	same(t, "Breite unbekannt", len(i.Images), 1)
	// Ein Bild neben dem Film geht vor und wird nie ersetzt.
	mine := filepath.Join(filepath.Dir(i.Path), "poster.jpg")
	if err := os.WriteFile(mine, plainJPEG(5, 5, color.Black), 0o644); err != nil {
		t.Fatal(err)
	}
	o.ReplaceAllImages = true
	i, _ = b.refresh(i, o)
	if m := i.Image(dto.ImageTypePrimary, 0); m == nil || m.Path != mine {
		t.Fatalf("eigenes Bild: %+v", m)
	}
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	// Ein ausgefallener Anbieter nimmt nichts weg und schreibt den Zeitpunkt nicht fort.
	p.fails, p.images = errors.New("nicht erreichbar"), nil
	stamp := i.DateLastRefreshed
	i, _ = b.refresh(i, RefreshOptions{Images: dto.MetadataRefreshModeFullRefresh, options: o.options})
	same(t, "Ausfall", i.DateLastRefreshed, stamp)
	// Gesperrte Einträge bekommen nur auf ausdrücklichen Wunsch Bilder.
	p.fails, p.images = nil, []metadata.RemoteImage{pic(0, "x")}
	c := b.choiceFor(o.options, i.Kind)
	i.IsLocked = true
	same(t, "gesperrt", []int{len(b.imageSources(i, c, false, false)), len(b.imageSources(i, c, true, false))}, []int{0, 1})
}

func TestRankImages(t *testing.T) {
	t.Parallel()
	l := []metadata.RemoteImage{{URL: "fr", Language: "fr", Rating: dto.P(10.0)}, {URL: "ohne"}, {URL: "en", Language: "en"}, {URL: "de1", Language: "de", Rating: dto.P(5.0), VoteCount: dto.P(1)},
		{URL: "de2", Language: "de", Rating: dto.P(5.04), VoteCount: dto.P(9)}, {URL: "de3", Language: "de", Rating: dto.P(7.0)}}
	rank(l, "de")
	var got []string
	for _, b := range l {
		got = append(got, b.URL)
	}
	same(t, "Reihenfolge", got, []string{"de3", "de2", "de1", "en", "ohne", "fr"})
}

func TestQueueRefresh(t *testing.T) {
	t.Parallel()
	p := &source{name: "A", get: answer(store.Item{})}
	b := newBed(t, nil).sources(p)
	b.file("Serien/Eins/Season 01/Eins S01E01.mkv", "Serien/Eins/Season 01/Eins S01E02.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	s := b.must("Serien/Eins")
	var mu sync.Mutex
	var percent []float64
	done := make(chan bool, 8)
	event.On(b.Bus, func(e event.RefreshProgress) {
		mu.Lock()
		defer mu.Unlock()
		if e.Item.ID == s.ID {
			if percent = append(percent, e.Percent); e.Percent < 0 {
				done <- true
			}
		}
	})
	p.mu.Lock()
	p.seen, p.get = nil, answer(store.Item{Overview: "neu"})
	p.mu.Unlock()
	b.file("Serien/Eins/Season 01/Eins S01E03.mkv") // Neues gehört dazu
	o := replace
	o.Recursive = true
	b.QueueRefresh(s.ID, o)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("nicht fertig geworden")
	}
	for _, path := range []string{"Serien/Eins", "Serien/Eins/Season 01", "Serien/Eins/Season 01/Eins S01E01.mkv", "Serien/Eins/Season 01/Eins S01E03.mkv"} {
		if i := b.must(path); i.Overview != "neu" {
			t.Error(path, "nicht aufgefrischt")
		}
	}
	mu.Lock()
	if len(percent) < 3 || percent[0] != 0 || !slices.IsSortedFunc(percent[:len(percent)-1], func(a, b float64) int { return cmp.Compare(a, b) }) {
		t.Error("Fortschritt:", percent)
	}
	mu.Unlock()
	b.wait("Ende", func() bool { _, st := b.RefreshProgress(s.ID); return st == "Idle" })
	e := b.must("Serien/Eins/Season 01/Eins S01E01.mkv")
	l := p.last()
	if e.SeriesName != "Eins" || l.SeriesName != "Eins" && l.Kind == dto.BaseItemKindEpisode {
		t.Error("Angaben der Serie:", e.SeriesName, l)
	}

	// Stürzt ein Anbieter bei einer Folge ab, geht es mit den anderen und dem nächsten Auftrag weiter.
	p.mu.Lock()
	p.get = func(l metadata.Lookup) (*metadata.Result, error) {
		if l.Kind == dto.BaseItemKindEpisode && dto.V(l.IndexNumber) == 1 {
			panic("oh")
		}
		return answer(store.Item{Overview: "noch neuer"})(l)
	}
	p.mu.Unlock()
	b.QueueRefresh(s.ID, o)
	b.QueueRefresh(e.ID, o)
	b.QueueRefresh(b.must("Serien/Eins/Season 01/Eins S01E02.mkv").ID, o)
	b.wait("Schlange nach Abstürzen", func() bool {
		q := &b.metadata.queue
		q.mu.Lock()
		defer q.mu.Unlock()
		return !q.running && len(q.active) == 0
	})
	for n, want := range []string{"neu", "noch neuer", "noch neuer"} {
		if i := b.must(fmt.Sprintf("Serien/Eins/Season 01/Eins S01E%02d.mkv", n+1)); i.Overview != want {
			t.Errorf("Folge %d: %q, erwartet %q", n+1, i.Overview, want)
		}
	}
}

func TestIdentify(t *testing.T) {
	t.Parallel()
	a, c := &source{name: "A", get: answer(store.Item{Overview: "a"})}, &source{name: "B", get: answer(store.Item{Overview: "b"})}
	b, i := movieWith(t, a, c)
	b.edit(i, func(i *store.Item) { i.ProviderIDs = map[string]string{"Tvdb": "3"} })
	r := dto.RemoteSearchResult{Name: "Gewählt", ProductionYear: dto.P(1990), ProviderIds: map[string]string{"Tmdb": "42"}, SearchProviderName: "B"}
	if err := b.Identify(t.Context(), i.ID, r, false); err != nil {
		t.Fatal(err)
	}
	i = b.must(film)
	same(t, "Ergebnis", []any{i.Overview, i.ProviderIDs}, []any{"b", map[string]string{"Tmdb": "42"}})
	l := c.last()
	same(t, "Anfrage", []any{l.Name, dto.V(l.Year), l.ProviderIDs, l.IsAutomated}, []any{"Gewählt", 1990, map[string]string{"Tmdb": "42"}, false})
}

func TestSearch(t *testing.T) {
	t.Parallel()
	get := answer(store.Item{})
	a, c := &source{name: "A", get: get}, &source{name: "B", get: get}
	b, i := movieWith(t, a, c)
	q := SearchQuery{Item: i, Lookup: metadata.Lookup{Kind: dto.BaseItemKindMovie, Name: "Suche", Path: "/geheim/pfad"}}
	l, err := b.Search(t.Context(), q)
	if err != nil || len(l) != 1 || l[0].Name != "A:Suche" { // derselbe Titel bei beiden
		t.Fatal(l, err)
	}
	if x := a.last(); x.Path != "" || x.Language != "en" {
		t.Errorf("Pfad oder Sprache: %+v", x)
	}
	a.fails = errors.New("nicht erreichbar")
	if l, err = b.Search(t.Context(), q); err != nil || len(l) != 1 || l[0].Name != "B:Suche" {
		t.Error("Ausfall:", l, err)
	}
	q.Provider = "A"
	if l, err = b.Search(t.Context(), q); err != nil || len(l) != 0 {
		t.Error("ein Anbieter:", l, err)
	}
}

func TestPeople(t *testing.T) {
	t.Parallel()
	b, i := movieWith(t)
	set := func(l ...store.Person) []store.Person {
		t.Helper()
		if err := b.SetPeople(t.Context(), i, l); err != nil {
			t.Fatal(err)
		}
		r, err := b.Store.People(t.Context(), i.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r[i.ID]
	}
	l := set(store.Person{Name: " Erna  ", Type: dto.PersonKindActor, Role: "A"}, store.Person{Name: "", Type: dto.PersonKindActor}, store.Person{Name: "Udo", Type: dto.PersonKindWriter})
	if len(l) != 2 || l[0].Name != "Erna" || l[1].Name != "Udo" {
		t.Error(l)
	}
	person := func(name string) *store.Item {
		t.Helper()
		p, err := b.Store.Item(t.Context(), NameID(b.Config, dto.BaseItemKindPerson, name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if person("Erna") == nil || person("Udo") == nil {
		t.Error("Personen ohne Eintrag")
	}
	set(store.Person{Name: "Udo", Type: dto.PersonKindWriter})
	var last float64
	if err := b.RefreshPeople(t.Context(), func(p float64) { last = p }); err != nil {
		t.Fatal(err)
	}
	if person("Erna") != nil || person("Udo") == nil || last != 100 {
		t.Error("aufgeräumt:", person("Erna"), person("Udo"), last)
	}
	same(t, "Aufgabe", b.PeopleTask().Key, "RefreshPeople")
}

func TestVersions(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).sources().file("Filme/A (2001)/A (2001).mkv", "Filme/B (2001)/B (2001).mkv", "Filme/C (2001)/C (2001).mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	path := func(n string) string { return "Filme/" + n + " (2001)/" + n + " (2001).mkv" }
	for n, w := range map[string]int{"A": 1280, "B": 3840, "C": 1920} {
		if err := b.Store.SaveStreams(t.Context(), b.must(path(n)).ID, []dto.MediaStream{{Type: dto.MediaStreamTypeVideo, Width: &w, Height: &w}}); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(l ...string) (r []dto.ID) {
		for _, n := range l {
			r = append(r, b.must(path(n)).ID)
		}
		return r
	}
	if err := b.MergeVersions(t.Context(), ids("A")); !errors.Is(err, config.ErrInvalid) {
		t.Error("ein Video:", err)
	}
	check := func(what string, a, c string) {
		t.Helper()
		x := []string{b.must(path("A")).PrimaryVersionID.String(), b.must(path("C")).PrimaryVersionID.String(), b.must(path("B")).PrimaryVersionID.String()}
		want := []string{dto.EmptyID.String(), dto.EmptyID.String(), dto.EmptyID.String()}
		for n, p := range []string{a, c} {
			if p != "" {
				want[n] = b.must(path(p)).ID.String()
			}
		}
		same(t, what, x, want)
	}
	if err := b.MergeVersions(t.Context(), ids("A", "B")); err != nil {
		t.Fatal(err)
	}
	check("das breiteste wird Hauptfassung", "B", "")
	if err := b.MergeVersions(t.Context(), ids("C", "B")); err != nil {
		t.Fatal(err)
	}
	check("kommt zur bestehenden Hauptfassung", "B", "B")
	l, err := b.Store.LinkedVersions(t.Context(), b.must(path("B")).ID)
	if err != nil || len(l) != 2 {
		t.Error("Verknüpfungen:", l, err)
	}
	b.scan()
	check("überlebt den Scan", "B", "B")
	if err := b.SplitVersions(t.Context(), b.must(path("A"))); err != nil {
		t.Fatal(err)
	}
	check("getrennt", "", "")
	if l, err = b.Store.LinkedVersions(t.Context(), b.must(path("B")).ID); err != nil || len(l) != 0 {
		t.Error("Verknüpfungen nach dem Trennen:", l, err)
	}
}
