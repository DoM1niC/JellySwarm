package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

var musicKinds = []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindMusicVideo, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist}

// finish erledigt, was nach jedem Scan ansteht (ILibraryPostScanTask). Scheitert ein Schritt, laufen die übrigen trotzdem.
func (x *scanner) finish(ctx context.Context, l *layout, progress func(float64)) error {
	st := x.s.Store
	steps := []struct {
		name string
		do   func() error
	}{
		{"Aufräumen", func() error { return st.CleanUnused(ctx) }}, // zuerst: Was niemand mehr nennt, soll unten nicht als genannt gelten
		{"Künstler", func() error { return x.artists(ctx) }},
		{"Genres", func() error {
			names, err := st.ValueNames(ctx, []int{2}, nil, musicKinds)
			if err != nil {
				return err
			}
			_, err = x.names(ctx, dto.BaseItemKindGenre, names)
			return err
		}},
		{"Musikgenres", func() error {
			names, err := st.ValueNames(ctx, []int{2}, musicKinds, nil)
			if err != nil {
				return err
			}
			if _, err = x.names(ctx, dto.BaseItemKindMusicGenre, names); err != nil {
				return err
			}
			q := store.NewQuery(nil)
			q.IncludeTypes, q.DeadGenre = []store.Kind{dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre}, true
			return x.bury(ctx, q)
		}},
		{"Studios", func() error {
			names, err := st.ValueNames(ctx, []int{3}, nil, nil)
			if err != nil {
				return err
			}
			if _, err = x.names(ctx, dto.BaseItemKindStudio, names); err != nil {
				return err
			}
			q := store.NewQuery(nil)
			q.IncludeTypes, q.DeadStudio = []store.Kind{dto.BaseItemKindStudio}, true
			return x.bury(ctx, q)
		}},
		{"Filmreihen", func() error { return x.collections(ctx, l) }},
		{"Bilder der Bibliotheken", func() error { return x.posters(ctx) }},
		{"Startbild", func() error { return x.s.Splashscreen(ctx) }},
		{"Vererbte Schlagworte", func() error { return st.ClearInheritedTags(ctx) }},
	}
	for n, s := range steps {
		err := s.do()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			x.s.Log.Error("Abschlussarbeit gescheitert", "schritt", s.name, "fehler", err)
		}
		progress(100 * float64(n+1) / float64(len(steps)))
	}
	return nil
}

// names sorgt dafür, dass es zu jedem Namen einen Eintrag gibt, und frischt neue auf. Zurück kommen die Einträge zu den Namen;
// ein Fehler heißt, dass die Liste unvollständig ist. Einträge verbundener Server zählen nicht mit, sie pflegt der Verbund.
func (x *scanner) names(ctx context.Context, kind store.Kind, names []string) (live map[dto.ID]bool, err error) {
	q := store.NewQuery(nil)
	q.IncludeTypes = []store.Kind{kind}
	have, _, err := x.s.Store.Find(ctx, q, store.Load{})
	if err != nil {
		return nil, err
	}
	known, foreign, own := map[string]*store.Item{}, map[string]bool{}, map[string]bool{}
	for _, i := range have {
		k := strings.ToLower(i.Name)
		if isRemote(i) {
			foreign[k] = true
		} else if o := known[k]; o == nil || byName(o) && !byName(i) { // ein Künstler mit eigenem Ordner geht vor
			known[k] = i
		}
	}
	if len(foreign) > 0 {
		if own, err = x.s.Store.OwnArtists(ctx); err != nil {
			return nil, err
		}
	}
	live = map[dto.ID]bool{}
	var mu sync.Mutex
	var errs []error
	fresh := 0
	ensure := func(name string) (i *store.Item, isNew bool, err error) {
		defer rescue.Error(x.s.Log, "Auffrischen von "+name, &err)
		k := strings.ToLower(name)
		i = known[k]
		if i == nil && foreign[k] && !own[k] {
			return nil, false, nil // nur Titel des verbundenen Servers nennen ihn, und dort hat er schon seinen Ordner
		}
		if i == nil {
			i, err = x.named(ctx, kind, name)
			isNew = true
		}
		if err == nil && (isNew || i.DateLastRefreshed.IsZero()) {
			_, err = x.refresh(ctx, i, RefreshOptions{New: isNew})
		} else {
			isNew = false
		}
		return i, isNew, err
	}
	x.each(ctx, names, func(name string) {
		if name = strings.TrimSpace(name); name == "" {
			return
		}
		i, isNew, err := ensure(name)
		mu.Lock()
		defer mu.Unlock()
		if i != nil {
			live[i.ID] = true
		}
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() == nil {
				x.s.Log.Error("Eintrag nicht aufgefrischt", "art", kind, "name", name, "fehler", err)
			}
		} else if isNew {
			fresh++
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fresh > 0 {
		x.s.Log.Info("Neue Einträge angelegt", "art", kind, "neu", fresh, "gesamt", len(names))
	}
	return live, errors.Join(errs...)
}

// named legt einen Eintrag an, der nur aus seinem Namen besteht. Service.Named nähme auch den Künstler eines verbundenen Servers.
func (x *scanner) named(ctx context.Context, kind store.Kind, name string) (*store.Item, error) {
	id := NameID(x.s.Config, kind, name)
	defer x.s.Lock(id)()
	if i, err := x.s.Store.Item(ctx, id); err != nil || i != nil {
		return i, err
	}
	i, err := x.s.newNamed(kind, name)
	if err != nil {
		return nil, err
	}
	return i, x.s.saveNamed(ctx, i)
}

// each verteilt Arbeit auf so viele gleichzeitige Aufrufe, wie für Metadaten erlaubt sind.
func (x *scanner) each(ctx context.Context, l []string, do func(string)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, x.workers())
	for _, v := range l {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			do(v)
		})
	}
	wg.Wait()
}

// artists legt Künstler ohne eigenen Ordner an und entfernt solche, die kein Titel mehr nennt. Konnte ein Name nicht zugeordnet
// werden, wird nichts entfernt: Es könnte der Künstler sein, der noch gebraucht wird.
func (x *scanner) artists(ctx context.Context) error {
	names, err := x.s.Store.ValueNames(ctx, []int{0, 1}, nil, nil)
	if err != nil {
		return err
	}
	live, err := x.names(ctx, dto.BaseItemKindMusicArtist, names)
	if err != nil {
		return err
	}
	q := store.NewQuery(nil)
	q.IncludeTypes, q.IsLocked = []store.Kind{dto.BaseItemKindMusicArtist}, dto.P(false)
	l, _, err := x.s.Store.Find(ctx, q, store.LoadAll)
	if err != nil {
		return err
	}
	return x.buryAll(ctx, slices.DeleteFunc(l, func(i *store.Item) bool { return !byName(i) || live[i.ID] }))
}

// bury entfernt, was kein Eintrag mehr nennt.
func (x *scanner) bury(ctx context.Context, q *store.Query) error {
	q.IsLocked = dto.P(false)
	l, _, err := x.s.Store.Find(ctx, q, store.LoadAll)
	if err != nil {
		return err
	}
	return x.buryAll(ctx, l)
}

func isRemote(i *store.Item) bool {
	_, _, ok := i.Remote()
	return ok
}

func (x *scanner) buryAll(ctx context.Context, l []*store.Item) error {
	l = slices.DeleteFunc(l, isRemote)
	for _, i := range l {
		x.s.Log.Info("Nicht mehr genannt, wird entfernt", "art", i.Kind, "name", i.Name)
	}
	if err := x.remove(ctx, l); err != nil {
		return err
	}
	for _, i := range l {
		x.removeNamed(i)
	}
	return nil
}

// posters holt das Bild von Bibliotheken nach, die noch keines haben (CollectionPosterVerifyPostScanTask).
func (x *scanner) posters(ctx context.Context) error {
	l, err := x.s.Libraries(ctx)
	if err != nil {
		return err
	}
	for _, b := range l {
		if b.Item.Image(dto.ImageTypePrimary, 0) != nil {
			continue
		}
		// Aus dem Inhalt entsteht es erst jetzt; beim Anlegen der Bibliothek war sie noch leer.
		_, err := x.s.Edit(ctx, b.Item.ID, event.ReasonImages, func(i *store.Item) error {
			changed, err := x.s.DynamicImage(ctx, i, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault})
			if err == nil && !changed {
				err = errUnchanged
			}
			return err
		})
		if err != nil && !errors.Is(err, errUnchanged) {
			return err
		}
	}
	return nil
}

// ---- Sammlungen ----

// collections fasst Filmreihen zu Sammlungen zusammen, wo die Bibliothek das vorsieht (CollectionPostScanTask).
func (x *scanner) collections(ctx context.Context, l *layout) error {
	var names []string
	movies := map[string][]dto.ID{}
	for _, f := range l.folders {
		if !x.options(f.library()).AutomaticallyAddToCollection {
			continue
		}
		items, err := x.s.Store.Descendants(ctx, f.id, store.Load{}, dto.BaseItemKindMovie)
		if err != nil {
			return err
		}
		for _, i := range items {
			if n := i.Data.TmdbCollectionName; n != "" && i.PrimaryVersionID.IsEmpty() && !i.IsVirtualItem {
				if movies[n] == nil {
					names = append(names, n)
				}
				movies[n] = append(movies[n], i.ID)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	q := store.NewQuery(nil)
	q.IncludeTypes = []store.Kind{dto.BaseItemKindBoxSet}
	boxes, _, err := x.s.Store.Find(ctx, q, store.Load{})
	if err != nil {
		return err
	}
	have := map[string]*store.Item{}
	for _, b := range boxes {
		if !isRemote(b) { // eine gleichnamige Sammlung eines verbundenen Servers gehört nicht uns
			have[b.Name] = b
		}
	}
	var errs []error
	for _, n := range names {
		if b := have[n]; b != nil {
			_, err = x.s.AddToCollection(ctx, b.ID, movies[n]...)
		} else if len(movies[n]) > 1 { // für einen einzelnen Film entsteht keine
			_, err = x.s.CreateCollection(ctx, n, false, nil, movies[n]...)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// CollectionsFolder ist der Ordner der Sammlungen; nil, wenn es ihn nicht gibt. Mit create entsteht dafür eine Bibliothek.
func (s *Service) CollectionsFolder(ctx context.Context, create bool) (*store.Item, error) {
	path := filepath.Join(s.Config.Data(), "collections")
	find := func() (*store.Item, error) {
		l, err := s.scanner.current()
		if err != nil {
			return nil, err
		}
		if f := l.at(path); f != nil {
			return s.Store.Item(ctx, f.id)
		}
		return nil, nil
	}
	if i, err := find(); err != nil || i != nil || !create {
		return i, err
	}
	s.scanner.collectionsMu.Lock()
	defer s.scanner.collectionsMu.Unlock()
	if i, err := find(); err != nil || i != nil {
		return i, err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	l, err := s.scanner.current()
	if err != nil {
		return nil, err
	}
	if l.at(path) == nil {
		o := &dto.LibraryOptions{}
		o.SetDefaults()
		o.PathInfos, o.EnableRealtimeMonitor, o.SaveLocalMetadata = []dto.MediaPathInfo{{Path: path}}, false, true
		if _, err := s.Config.AddLibrary(localize.Text("Collections", s.Config.Server().UICulture), dto.CollectionTypeOptionsBoxsets, o); err != nil {
			return nil, err
		}
	}
	if _, err := s.scanner.top(ctx); err != nil {
		return nil, err
	}
	i, err := find()
	if err == nil && i == nil {
		err = errors.New("Ordner der Sammlungen nicht angelegt")
	}
	return i, err
}

// CreateCollection legt eine Sammlung an (CreateCollectionAsync). Ihr Ordner endet auf „[boxset]“, damit er auch ohne collection.xml erkannt wird.
func (s *Service) CreateCollection(ctx context.Context, name string, locked bool, providers map[string]string, items ...dto.ID) (*store.Item, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: Name der Sammlung", config.ErrInvalid)
	}
	if err := s.allExist(ctx, items); err != nil {
		return nil, err
	}
	folder, err := s.CollectionsFolder(ctx, true)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(folder.Path, folderName(name)+" [boxset]")
	i, err := s.createFolderItem(ctx, folder, &store.Item{ID: ItemID(s.Config, dto.BaseItemKindBoxSet, path), Kind: dto.BaseItemKindBoxSet, Name: name, Path: path,
		IsLocked: locked, ProviderIDs: providers})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		s.QueueRefresh(i.ID, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault})
		return i, nil
	}
	// Mit den ersten Titeln entsteht collection.xml; ohne vollständige Suche kämen dann keine Angaben aus dem Netz mehr.
	return s.fillCollection(ctx, i.ID, dto.MetadataRefreshModeFullRefresh, items)
}

// AddToCollection nimmt Titel in eine Sammlung auf; was schon darin ist, bleibt einfach.
func (s *Service) AddToCollection(ctx context.Context, collection dto.ID, items ...dto.ID) (*store.Item, error) {
	if err := s.allExist(ctx, items); err != nil {
		return nil, err
	}
	return s.fillCollection(ctx, collection, dto.MetadataRefreshModeDefault, items)
}

func (s *Service) fillCollection(ctx context.Context, id dto.ID, mode dto.MetadataRefreshMode, items []dto.ID) (*store.Item, error) {
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	if i == nil || i.Kind != dto.BaseItemKindBoxSet {
		return nil, fmt.Errorf("%w: %s ist keine Sammlung", config.ErrInvalid, id)
	}
	missing := func(i *store.Item) (l []store.Link) {
		for _, id := range items {
			same := func(o store.Link) bool { return o.ItemID == id }
			if !slices.ContainsFunc(i.Links, same) && !slices.ContainsFunc(l, same) {
				l = append(l, store.Link{ItemID: id})
			}
		}
		return l
	}
	if len(missing(i)) == 0 {
		return i, nil
	}
	i, err = s.Edit(ctx, id, event.ReasonEdit, func(i *store.Item) error {
		i.Links = append(i.Links, missing(i)...)
		return nil
	})
	if err == nil {
		s.QueueRefresh(id, RefreshOptions{Metadata: mode, Images: mode, ForceSave: true})
	}
	return i, err
}
