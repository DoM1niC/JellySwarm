package library

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// layout ist der Aufbau der obersten Ordner, wie er in den Einstellungen steht.
type layout struct {
	libs    []config.Library // nach Namen
	ids     []dto.ID         // Kennungen der Bibliotheken
	folders []*topFolder     // Kinder der Wurzel; keiner liegt in einem anderen
	byID    map[dto.ID]*topFolder
}

// topFolder ist ein Medienordner einer oder mehrerer Bibliotheken.
type topFolder struct {
	id   dto.ID
	path string
	libs []config.Library
}

func (l *layout) add(id dto.ID, path string, libs ...config.Library) {
	f := &topFolder{id: id, path: path, libs: libs}
	l.folders, l.byID[id] = append(l.folders, f), f
}

// at liefert den obersten Ordner, in dem ein Pfad liegt.
func (l *layout) at(path string) *topFolder {
	for _, f := range l.folders {
		if path != "" && resolve.Within(path, []string{f.path}) {
			return f
		}
	}
	return nil
}

// library ist die Bibliothek, deren Einstellungen für den Ordner gelten.
func (f *topFolder) library() config.Library { return f.libs[0] }

// contentType ist die Art der ersten Bibliothek, die eine hat (GetTopFolderContentType).
func (f *topFolder) contentType() string {
	for _, b := range f.libs {
		if t := libraryType(b); t != "" {
			return t
		}
	}
	return ""
}

// libraryType ist die Art wie in der Datenbank: klein, gemischt = leer.
func libraryType(b config.Library) string {
	if b.Type == dto.CollectionTypeOptionsMixed {
		return ""
	}
	return strings.ToLower(string(b.Type))
}

// current liefert den zwischengespeicherten Aufbau; forget verwirft ihn.
func (x *scanner) current() (*layout, error) {
	x.layoutMu.Lock()
	defer x.layoutMu.Unlock()
	if x.layout != nil {
		return x.layout, nil
	}
	libs, err := x.s.Config.Libraries()
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(libs, func(a, b config.Library) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	l := &layout{libs: libs, byID: map[dto.ID]*topFolder{}}
	var all []string
	for _, b := range libs {
		l.ids = append(l.ids, ItemID(x.s.Config, dto.BaseItemKindCollectionFolder, b.Path))
		for _, p := range b.Locations {
			if p = trimSlash(p); filepath.IsAbs(p) && !slices.Contains(all, p) {
				all = append(all, p)
			}
		}
	}
	for _, p := range all {
		// NormalizeRootPathList: Ordner in anderen Ordnern gehören zu diesen.
		if slices.ContainsFunc(all, func(o string) bool { return o != p && resolve.Within(p, []string{o}) }) {
			continue
		}
		var of []config.Library
		for _, b := range libs {
			if slices.ContainsFunc(b.Locations, func(o string) bool { return strings.EqualFold(trimSlash(o), p) }) {
				of = append(of, b)
			}
		}
		l.add(ItemID(x.s.Config, dto.BaseItemKindFolder, p), p, of...)
	}
	x.layout = l
	return l, nil
}

func (x *scanner) forget() {
	x.layoutMu.Lock()
	x.layout = nil
	x.layoutMu.Unlock()
}

func trimSlash(p string) string {
	if len(p) > 1 {
		return strings.TrimRight(p, "/")
	}
	return p
}

// folderOf findet den obersten Ordner eines Eintrags: über die Datenbank-Spalte, den Pfad oder zuletzt die Eltern.
func (x *scanner) folderOf(ctx context.Context, l *layout, i *store.Item) *topFolder {
	if f := l.byID[i.TopParentID]; f != nil {
		return f
	}
	if f := l.byID[i.ID]; f != nil {
		return f
	}
	if f := l.at(i.Path); f != nil {
		return f
	}
	if i.ParentID.IsEmpty() && i.OwnerID.IsEmpty() || !i.TopParentID.IsEmpty() {
		return nil
	}
	ids, err := x.s.Store.NewTree(nil).LibrariesOf(ctx, i)
	if err != nil || len(ids) == 0 {
		return nil
	}
	for _, f := range l.folders {
		if slices.ContainsFunc(f.libs, func(b config.Library) bool {
			return ItemID(x.s.Config, dto.BaseItemKindCollectionFolder, b.Path) == ids[0]
		}) {
			return f
		}
	}
	return nil
}

// options liest die Einstellungen frisch, damit Änderungen sofort gelten; config hält sie selbst im Speicher.
func (x *scanner) options(b config.Library) *dto.LibraryOptions {
	if o, err := x.s.Config.LibraryOptions(b.Path); err == nil {
		return o
	}
	return b.Options
}

// LibraryOptions sind die Einstellungen der Bibliothek, zu der ein Eintrag gehört, sonst die Vorgaben. Das Ergebnis nicht verändern.
func (s *Service) LibraryOptions(ctx context.Context, i *store.Item) *dto.LibraryOptions {
	x := &s.scanner
	if l, err := x.current(); err != nil {
		s.Log.Error("Bibliotheken nicht lesbar", "fehler", err)
	} else if i != nil {
		if i.Kind == dto.BaseItemKindCollectionFolder {
			if n := slices.Index(l.ids, i.ID); n >= 0 {
				return x.options(l.libs[n])
			}
		} else if f := x.folderOf(ctx, l, i); f != nil && len(f.libs) > 0 {
			return x.options(f.library())
		}
	}
	return x.defaults()
}

// ContentType ist die Art der Bibliothek eines Eintrags (GetContentType): movies, tvshows, music, … oder leer.
func (s *Service) ContentType(ctx context.Context, i *store.Item) string {
	if i == nil {
		return ""
	}
	if i.Kind == dto.BaseItemKindCollectionFolder {
		return i.Data.CollectionType
	}
	if dir := local.ContainingFolder(i); dir != "" {
		own := s.Config.Server().ContentTypes
		for _, inherit := range []bool{false, true} {
			for _, c := range own {
				if c.Name != "" && (strings.EqualFold(trimSlash(c.Name), dir) || inherit && resolve.Within(dir, []string{c.Name})) && c.Value != "" {
					return c.Value
				}
			}
		}
	}
	x := &s.scanner
	l, err := x.current()
	if err != nil {
		return ""
	}
	if f := x.folderOf(ctx, l, i); f != nil {
		return f.contentType()
	}
	return ""
}

// Libraries liefert alle eingerichteten Bibliotheken nach Namen sortiert. Item steht erst nach ScanTop in der Datenbank.
func (s *Service) Libraries(ctx context.Context) ([]Library, error) {
	s.scanner.forget()
	l, err := s.scanner.current()
	if err != nil {
		return nil, err
	}
	items, err := s.Store.Items(ctx, l.ids, store.LoadAll)
	if err != nil {
		return nil, err
	}
	r := make([]Library, len(l.libs))
	for n, b := range l.libs {
		b.Options = s.scanner.options(b)
		r[n].Library = b
		if k := slices.IndexFunc(items, func(i *store.Item) bool { return i.ID == l.ids[n] }); k >= 0 {
			r[n].Item = items[k]
		} else {
			r[n].Item = s.scanner.newLibrary(l, b)
		}
	}
	return r, nil
}

func (x *scanner) newFolder(kind store.Kind, path, name string) *store.Item {
	return &store.Item{ID: ItemID(x.s.Config, kind, path), Kind: kind, Path: path, Name: name, IsFolder: true, MediaType: dto.MediaTypeUnknown, DateCreated: dto.Now()}
}

func (x *scanner) newLibrary(l *layout, b config.Library) *store.Item {
	i := x.newFolder(dto.BaseItemKindCollectionFolder, b.Path, b.Name)
	i.ParentID = ItemID(x.s.Config, dto.BaseItemKindUserRootFolder, x.s.Config.Paths.Libraries())
	i.Data.PhysicalLocationsList, i.Data.PhysicalFolderIds, i.Data.CollectionType = x.physical(l, b)
	return i
}

// physical sind die Angaben eines CollectionFolder zu seinen Medienordnern.
func (x *scanner) physical(l *layout, b config.Library) (locations []string, ids []dto.ID, typ string) {
	locations = append([]string{b.Path}, b.Locations...)
	ids = []dto.ID{}
	for _, p := range b.Locations {
		// Auch ein Ordner innerhalb eines anderen ist als Eintrag vorhanden (FindByPath).
		if id := ItemID(x.s.Config, dto.BaseItemKindFolder, trimSlash(p)); !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return locations, ids, libraryType(b)
}

// Root ist der oberste Ordner der physischen Ordner (AggregateFolder); er wird bei Bedarf angelegt.
func (s *Service) Root(ctx context.Context) (*store.Item, error) {
	return s.scanner.root(ctx, dto.BaseItemKindAggregateFolder, s.Config.Root(), filepath.Base(s.Config.Root()))
}

// UserRoot ist der oberste Ordner der Bibliotheken (UserRootFolder, „Media Folders“); er wird bei Bedarf angelegt.
func (s *Service) UserRoot(ctx context.Context) (*store.Item, error) {
	return s.scanner.root(ctx, dto.BaseItemKindUserRootFolder, s.Config.Paths.Libraries(), "Media Folders")
}

func (x *scanner) root(ctx context.Context, kind store.Kind, path, name string) (*store.Item, error) {
	x.rootMu.Lock()
	defer x.rootMu.Unlock()
	i, err := x.s.Store.Item(ctx, ItemID(x.s.Config, kind, path))
	if err != nil || i != nil && i.Path == path {
		return i, err
	}
	if i == nil {
		i = x.newFolder(kind, path, name)
		i.Data.IsRoot = true
		i.DateLastRefreshed = i.DateCreated
		if kind == dto.BaseItemKindAggregateFolder {
			l, err := x.current()
			if err != nil {
				return nil, err
			}
			i.Data.PhysicalLocationsList = l.locations(path)
		}
	}
	i.Path, i.DateLastSaved = path, dto.Now() // der Datenordner kann umgezogen sein
	return i, x.s.Store.Save(ctx, i)
}

func (l *layout) locations(root string) []string {
	r := []string{root}
	for _, b := range l.libs {
		for _, p := range b.Locations {
			if !slices.Contains(r, p) {
				r = append(r, p)
			}
		}
	}
	return r
}

// playlists ist der Ordner der Wiedergabelisten, ein festes Kind der Wurzel.
func (x *scanner) playlists(ctx context.Context, root *store.Item) (*store.Item, error) {
	path := filepath.Join(x.s.Config.Data(), "playlists")
	i, err := x.s.Store.Item(ctx, ItemID(x.s.Config, dto.BaseItemKindPlaylistsFolder, path))
	if err != nil || i != nil && i.Path == path && i.ParentID == root.ID {
		return i, err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	if i == nil {
		i = x.newFolder(dto.BaseItemKindPlaylistsFolder, path, "Playlists")
		if st, err := os.Stat(path); err == nil {
			i.DateCreated, i.DateModified = dto.At(st.ModTime()), dto.At(st.ModTime())
		}
	}
	i.Path, i.ParentID, i.DateLastSaved = path, root.ID, dto.Now()
	return i, x.s.Store.Save(ctx, i)
}

// sameSet vergleicht ohne Reihenfolge: Das Original übernimmt die des Dateisystems.
func sameSet[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(v T) bool { return !slices.Contains(b, v) }) && !slices.ContainsFunc(b, func(v T) bool { return !slices.Contains(a, v) })
}

// ScanTop gleicht nur die obersten Ordner mit den eingerichteten Bibliotheken ab (ValidateTopLibraryFolders).
func (s *Service) ScanTop(ctx context.Context) error {
	x := &s.scanner
	t, err := x.top(ctx)
	if err != nil {
		return err
	}
	x.syncWatches()
	select {
	case x.busy <- struct{}{}:
		defer func() { <-x.busy }()
		return x.removeTops(ctx, t, false)
	default:
	}
	// Ein Scan läuft und kann Stunden brauchen: Neue Bibliotheken sind schon da, alte gehen nach ihm.
	if len(t.gone) > 0 {
		x.background(func() {
			unlock, err := x.lock(x.ctx)
			if err != nil {
				return
			}
			defer unlock()
			if t, err = x.top(x.ctx); err == nil {
				err = x.removeTops(x.ctx, t, false)
			}
			if err != nil && x.ctx.Err() == nil {
				s.Log.Error("Alte Bibliotheksordner nicht entfernt", "fehler", err)
			}
		})
	}
	return nil
}

// tops ist das Ergebnis des Abgleichs der obersten Ordner.
type tops struct {
	*layout
	playlists *store.Item
	gone      []*store.Item // Ordner, die zu keiner Bibliothek mehr gehören
}

func (x *scanner) top(ctx context.Context) (*tops, error) {
	x.topMu.Lock()
	defer x.topMu.Unlock()
	x.forget()
	l, err := x.current()
	if err != nil {
		return nil, fmt.Errorf("Bibliotheken nicht lesbar: %w", err)
	}
	root, err := x.s.Root(ctx)
	if err != nil {
		return nil, err
	}
	if want := l.locations(root.Path); !sameSet(root.Data.PhysicalLocationsList, want) {
		root.Data.PhysicalLocationsList, root.DateLastSaved = want, dto.Now()
		if err := x.s.Store.Save(ctx, root); err != nil {
			return nil, err
		}
	}
	user, err := x.s.UserRoot(ctx)
	if err != nil {
		return nil, err
	}
	t := &tops{layout: l}
	if t.playlists, err = x.playlists(ctx, root); err != nil {
		return nil, err
	}
	var added, changed []*store.Item

	// Medienordner
	ids := make([]dto.ID, len(l.folders))
	for n, f := range l.folders {
		ids[n] = f.id
	}
	have, err := x.s.Store.Items(ctx, ids, store.LoadAll)
	if err != nil {
		return nil, err
	}
	for _, f := range l.folders {
		if n := slices.IndexFunc(have, func(i *store.Item) bool { return i.ID == f.id }); n >= 0 {
			if have[n].ParentID != root.ID { // lag bisher in einem anderen Ordner
				have[n].ParentID = root.ID
				changed = append(changed, have[n])
			}
			continue
		}
		if e, err := x.disk().Stat(f.path); err != nil || !e.IsDir {
			x.s.Log.Warn("Bibliotheksordner nicht vorhanden", "pfad", f.path, "fehler", err)
			continue
		}
		i := x.newFolder(dto.BaseItemKindFolder, f.path, filepath.Base(f.path))
		i.ParentID = root.ID
		added = append(added, i)
	}
	children, err := x.s.Store.Children(ctx, root.ID)
	if err != nil {
		return nil, err
	}
	for _, i := range children {
		if i.Kind == dto.BaseItemKindFolder && l.byID[i.ID] == nil && i.ChannelID.IsEmpty() {
			t.gone = append(t.gone, i)
		}
	}
	t.gone = slices.DeleteFunc(t.gone, func(i *store.Item) bool {
		rows, err := x.s.Store.ScanRowsByID(ctx, []dto.ID{i.ID})
		return err != nil || len(rows) != 1 || rows[0].Remote
	})

	// Bibliotheken
	if children, err = x.s.Store.Children(ctx, user.ID); err != nil {
		return nil, err
	}
	relink := map[dto.ID][]dto.ID{}
	for k, b := range l.libs {
		id := l.ids[k]
		n := slices.IndexFunc(children, func(i *store.Item) bool { return i.ID == id })
		if n < 0 {
			i := x.newLibrary(l, b)
			added, relink[id] = append(added, i), i.Data.PhysicalFolderIds
			continue
		}
		i := children[n]
		if locations, folders, typ := x.physical(l, b); !sameSet(i.Data.PhysicalLocationsList, locations) || !sameSet(i.Data.PhysicalFolderIds, folders) || i.Data.CollectionType != typ || i.Path != b.Path {
			i.Path = b.Path
			i.Data.PhysicalLocationsList, i.Data.PhysicalFolderIds, i.Data.CollectionType = locations, folders, typ
			changed, relink[id] = append(changed, i), folders
		}
	}
	var lost []*store.Item
	for _, i := range children {
		if !isRemote(i) && i.Kind == dto.BaseItemKindCollectionFolder && !slices.Contains(l.ids, i.ID) {
			if _, err := os.Stat(i.Path); os.IsNotExist(err) {
				lost = append(lost, i)
			}
		}
	}
	for _, i := range slices.Concat(added, changed) {
		i.DateLastSaved = dto.Now()
	}
	if err := x.s.Store.Save(ctx, slices.Concat(added, changed)...); err != nil {
		return nil, err
	}
	for id, folders := range relink {
		if err := x.s.Store.LinkLibrary(ctx, id, folders); err != nil {
			return nil, err
		}
	}
	if hold, err := x.emptyLibraries(ctx, len(lost), len(l.libs) == 0); err != nil {
		return nil, err
	} else if hold {
		lost, t.gone = nil, nil
	}
	if err := x.remove(ctx, lost); err != nil {
		return nil, err
	}
	x.publish(event.ItemsChanged{Added: added, Updated: changed, Reason: event.ReasonImport})
	for _, i := range slices.Concat(added, changed) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := x.refresh(ctx, i, RefreshOptions{New: i.DateLastRefreshed.IsZero()}); err != nil {
			x.s.Log.Error("Ordner nicht aufgefrischt", "pfad", i.Path, "fehler", err)
		}
	}
	return t, ctx.Err()
}

// removeTops entfernt Ordner, die zu keiner Bibliothek mehr gehören. Überschneidet sich einer mit einem eingerichteten,
// wechselt sein Inhalt nur den Platz; dann geht er erst, wenn der neue eingelesen ist.
func (x *scanner) removeTops(ctx context.Context, t *tops, scanned bool) error {
	var l []*store.Item
	for _, i := range t.gone {
		moving := slices.ContainsFunc(t.folders, func(f *topFolder) bool {
			return resolve.Within(i.Path, []string{f.path}) || resolve.Within(f.path, []string{i.Path})
		})
		if moving && scanned {
			// Liegt er jetzt in einem anderen Ordner, hat der Scan ihn dort eingehängt.
			rows, err := x.s.Store.ScanRowsByID(ctx, []dto.ID{i.ID})
			if err != nil {
				return err
			}
			if len(rows) == 0 || rows[0].ParentID != i.ParentID {
				continue
			}
		}
		if scanned || !moving {
			x.s.Log.Info("Ordner gehört zu keiner Bibliothek mehr", "pfad", i.Path)
			l = append(l, i)
		}
	}
	return x.remove(ctx, l)
}
