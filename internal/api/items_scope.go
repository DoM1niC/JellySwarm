package api

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Bibliotheken, Ansichten und die Frage, in welchen Ordnern eine Abfrage sucht (UserViewManager und Teile des LibraryManager).

// userRoot ist der Ordner über den Bibliotheken.
func (s *Server) userRoot(ctx context.Context) (*store.Item, error) {
	l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindUserRootFolder}, Limit: 1, HasLimit: true}, loadAll)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrNotFound
	}
	return l[0], nil
}

// libraries sind die Bibliotheken, die u sehen darf (UserRootFolder.GetChildren): nach Namen, der Ordner der Wiedergabelisten zuletzt.
func (s *Server) libraries(ctx context.Context, u *store.User, l store.Load) ([]*store.Item, error) {
	alle, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindCollectionFolder, dto.BaseItemKindPlaylistsFolder}}, l)
	if err != nil {
		return nil, err
	}
	alle = slices.DeleteFunc(alle, func(i *store.Item) bool {
		if i.Kind != dto.BaseItemKindCollectionFolder {
			return false
		}
		if u != nil && !u.LibraryAllowed(i.ID) {
			return true
		}
		if s.Library == nil {
			return false
		}
		o := s.Library.LibraryOptions(ctx, i)
		return o != nil && !o.Enabled
	})
	slices.SortStableFunc(alle, func(a, b *store.Item) int {
		return cmp.Compare(b2i(a.Kind == dto.BaseItemKindPlaylistsFolder), b2i(b.Kind == dto.BaseItemKindPlaylistsFolder))
	})
	return alle, nil
}

// collectionTypeOf ist der Inhaltstyp einer Bibliothek oder Ansicht: movies, tvshows, … oder leer.
func collectionTypeOf(i *store.Item) string {
	switch i.Kind {
	case dto.BaseItemKindCollectionFolder:
		return i.Data.CollectionType
	case dto.BaseItemKindUserView:
		return i.Data.ViewType
	case dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder:
		return "playlists"
	}
	return ""
}

// groupable meldet Ansichten, die sich über mehrere Bibliotheken zusammenfassen lassen.
func groupable(typ string) bool { return typ == "" || typ == "movies" || typ == "tvshows" }

func isLibrary(i *store.Item) bool {
	return i.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder)
}

func grouped(u *store.User, i *store.Item) bool {
	return u != nil && slices.Contains(u.Config.GroupedFolders, i.ID)
}

// topParents sind die Ordner auf der Platte, die ein Eintrag umfasst (GetTopParentIdsForQuery).
func (s *Server) topParents(ctx context.Context, i *store.Item, u *store.User) ([]dto.ID, error) {
	switch i.Kind {
	case dto.BaseItemKindCollectionFolder:
		return i.Data.PhysicalFolderIds, nil
	case dto.BaseItemKindUserView:
		if i.Data.ViewType == "livetv" {
			return []dto.ID{i.ID}, nil
		}
		for _, id := range []dto.ID{i.Data.DisplayParentId, i.ParentID} {
			if id.IsEmpty() {
				continue
			}
			p, err := s.Store.Item(ctx, id)
			if err != nil || p == nil || p.Kind == dto.BaseItemKindUserView {
				return nil, err
			}
			return s.topParents(ctx, p, u)
		}
		if u == nil || !groupable(i.Data.ViewType) || len(u.Config.GroupedFolders) == 0 {
			return nil, nil
		}
		l, err := s.libraries(ctx, u, store.Load{})
		var ids []dto.ID
		for _, x := range l {
			if x.Kind == dto.BaseItemKindCollectionFolder && (x.Data.CollectionType == "" || x.Data.CollectionType == i.Data.ViewType) && grouped(u, x) {
				ids = append(ids, x.Data.PhysicalFolderIds...)
			}
		}
		return ids, err
	}
	if i.TopParentID.IsEmpty() {
		return nil, nil
	}
	return []dto.ID{i.TopParentID}, nil
}

// scope beschränkt f auf den Inhalt der Ordner (SetTopParentIdsOrAncestors).
func (s *Server) scope(ctx context.Context, f *store.Query, ordner ...*store.Item) error {
	f.ParentID = dto.EmptyID
	if len(ordner) == 0 {
		return nil
	}
	if !slices.ContainsFunc(ordner, func(i *store.Item) bool { return !isLibrary(i) && i.Kind != dto.BaseItemKindUserView }) {
		var ids []dto.ID
		for _, i := range ordner {
			t, err := s.topParents(ctx, i, f.User)
			if err != nil {
				return err
			}
			ids = append(ids, t...)
		}
		if len(ids) > 0 {
			f.TopParentIDs = ids
			return nil
		}
	} else if i := ordner[0]; len(ordner) == 1 && i.Is(dto.BaseItemKindPlaylist, dto.BaseItemKindBoxSet) {
		n, err := s.Store.LinkedCount(ctx, i.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			f.DescendantOf = i.ID
			return nil
		}
	}
	for _, i := range ordner {
		id := i.ID
		if i.Kind == dto.BaseItemKindUserView {
			id = cmp.Or(i.Data.DisplayParentId, i.ParentID, i.ID)
		}
		f.AncestorIDs = append(f.AncestorIDs, id)
	}
	return nil
}

// restrict beschränkt eine Abfrage ohne eigenen Bereich auf die Bibliotheken des Benutzers (AddUserToQuery).
func (s *Server) restrict(ctx context.Context, f *store.Query) error {
	if f.User == nil || len(f.AncestorIDs) > 0 || !f.ParentID.IsEmpty() || len(f.ParentIDs) > 0 || len(f.ChannelIDs) > 0 || len(f.TopParentIDs) > 0 || f.AncestorWithPresentationKey != "" ||
		f.SeriesPresentationKey != "" || len(f.IDs) > 0 || len(f.OwnerIDs) > 0 {
		return nil
	}
	return s.allLibraries(ctx, f)
}

func (s *Server) allLibraries(ctx context.Context, f *store.Query) error {
	l, err := s.libraries(ctx, f.User, store.Load{})
	if err != nil {
		return err
	}
	for _, i := range l {
		if k, ok := linkedKind(i); ok {
			if da, err := s.anyVisible(ctx, k, l, f.User); err != nil {
				return err
			} else if !da {
				continue
			}
		}
		t, err := s.topParents(ctx, i, f.User)
		if err != nil {
			return err
		}
		f.TopParentIDs = append(f.TopParentIDs, t...)
	}
	if s.liveTvFor(f.User) {
		v, err := s.liveView(ctx)
		if err != nil {
			return err
		}
		f.TopParentIDs = append(f.TopParentIDs, v.ID)
	}
	if len(f.TopParentIDs) == 0 { // ohne Bereich würde überall gesucht
		f.TopParentIDs = []dto.ID{dto.NewID()}
	}
	return nil
}

// linkedKind: Bibliotheken für Sammlungen und Wiedergabelisten erscheinen nur, wenn es dort etwas zu sehen gibt.
func linkedKind(i *store.Item) (store.Kind, bool) {
	switch collectionTypeOf(i) {
	case "playlists":
		return dto.BaseItemKindPlaylist, true
	case "boxsets":
		return dto.BaseItemKindBoxSet, true
	}
	return "", false
}

func (s *Server) anyVisible(ctx context.Context, k store.Kind, bibliotheken []*store.Item, u *store.User) (bool, error) {
	f := store.NewQuery(u)
	f.IncludeTypes, f.GroupByKey = []store.Kind{k}, false
	for _, i := range bibliotheken {
		if len(i.Data.PhysicalFolderIds) > 0 {
			f.TopParentIDs = append(f.TopParentIDs, i.Data.PhysicalFolderIds...)
		} else {
			f.TopParentIDs = append(f.TopParentIDs, i.ID)
		}
	}
	if len(f.TopParentIDs) == 0 {
		return false, nil
	}
	l, _, err := s.Store.Find(ctx, f, store.Load{Links: true})
	if err != nil {
		return false, err
	}
	for _, i := range l {
		if ok, err := s.Store.Visible(ctx, u, i); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

type viewOptions struct {
	hidden bool     // auch ausgeblendete
	local  bool     // ohne Live-TV
	preset []string // Inhaltstypen, die eine eigene Ansicht bekommen
}

// userViews sind die Ansichten auf der Startseite (UserViewManager.GetUserViews).
func (s *Server) userViews(ctx context.Context, u *store.User, o viewOptions) ([]*store.Item, error) {
	alle, err := s.libraries(ctx, u, loadAll)
	if err != nil {
		return nil, err
	}
	var liste, gruppe []*store.Item
	for _, i := range alle {
		typ := collectionTypeOf(i)
		if k, ok := linkedKind(i); ok {
			if da, err := s.anyVisible(ctx, k, alle, u); err != nil {
				return nil, err
			} else if !da {
				continue
			}
		}
		switch {
		case typ == "playlists":
			v, err := s.namedView(ctx, namedView{user: u.ID, name: i.Name, parent: i, typ: typ, key: "38_namedview_" + u.ID.String() + i.ID.String() + typ})
			if err != nil {
				return nil, err
			}
			liste = append(liste, v)
		case i.Kind == dto.BaseItemKindCollectionFolder && groupable(typ) && grouped(u, i):
			gruppe = append(gruppe, i)
		case slices.Contains(o.preset, typ):
			v, err := s.shadowView(ctx, i, typ)
			if err != nil {
				return nil, err
			}
			liste = append(liste, v)
		default:
			liste = append(liste, i)
		}
	}
	for _, typ := range []string{"movies", "tvshows"} {
		var l []*store.Item
		for _, i := range gruppe {
			if t := i.Data.CollectionType; t == typ || t == "" {
				l = append(l, i)
			}
		}
		if len(l) == 0 {
			continue
		}
		var v *store.Item
		switch {
		case len(l) == 1 && l[0].Data.CollectionType == typ && !slices.Contains(o.preset, typ):
			v = l[0]
		case len(l) == 1 && l[0].Data.CollectionType == typ:
			v, err = s.shadowView(ctx, l[0], typ)
		default:
			name := map[string]string{"movies": "Movies", "tvshows": "TvShows"}[typ]
			v, err = s.namedView(ctx, namedView{user: u.ID, name: s.text(name), typ: typ, key: "38_namedview_" + u.ID.String() + typ})
		}
		if err != nil {
			return nil, err
		}
		liste = append(liste, v)
	}
	if s.Config.Server().EnableFolderView {
		pfad := filepath.Join(s.Config.Metadata(), "views", "folders")
		v, err := s.namedView(ctx, namedView{name: s.text("Folders"), typ: "folders", key: pfad + "_namedview_folders", path: pfad})
		if err != nil {
			return nil, err
		}
		liste = append(liste, v)
	}
	if !o.local && s.liveTvFor(u) {
		v, err := s.liveView(ctx)
		if err != nil {
			return nil, err
		}
		liste = append(liste, v)
	}
	if !o.hidden {
		liste = slices.DeleteFunc(liste, func(i *store.Item) bool { return slices.Contains(u.Config.MyMediaExcludes, i.ID) })
	}
	platz := func(i *store.Item) int {
		n := slices.Index(u.Config.OrderedViews, i.ID)
		if n < 0 && !i.Data.DisplayParentId.IsEmpty() {
			n = slices.Index(u.Config.OrderedViews, i.Data.DisplayParentId)
		}
		if n < 0 {
			return 1 << 30
		}
		return n
	}
	slices.SortStableFunc(liste, func(a, b *store.Item) int {
		return cmp.Or(cmp.Compare(platz(a), platz(b)), strings.Compare(strings.ToLower(a.SortName), strings.ToLower(b.SortName)))
	})
	return liste, nil
}

// text ist ein Text in der Sprache des Servers.
func (s *Server) text(key string) string { return localize.Text(key, s.Config.Server().UICulture) }

type namedView struct {
	user            dto.ID
	name, typ, sort string
	parent          *store.Item
	key, path       string
}

// viewRefresh ist der Abstand, in dem das Bild einer Ansicht neu entsteht.
const viewRefresh = 24 * time.Hour

// namedView liefert eine Ansicht und legt sie beim ersten Mal an, mit derselben Kennung wie im Original (GetNamedView).
func (s *Server) namedView(ctx context.Context, n namedView) (*store.Item, error) {
	id := library.ItemID(s.Config, dto.BaseItemKindUserView, n.key)
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	neu := i == nil
	if neu {
		if n.path == "" {
			n.path = filepath.Join(s.Config.Metadata(), "views", id.String())
		}
		jetzt := dto.Now()
		i = &store.Item{ID: id, Kind: dto.BaseItemKindUserView, IsFolder: true, Path: n.path, ForcedSortName: n.sort, DateCreated: jetzt, DateModified: jetzt, MediaType: dto.MediaTypeUnknown}
		i.Data.UserId, i.Data.ViewType = n.user, n.typ
		if n.parent != nil {
			i.Data.DisplayParentId = n.parent.ID
		}
	}
	if neu || i.Name != n.name {
		i.Name, i.SortName, i.DateLastSaved = n.name, "", dto.Now()
		if err := s.Store.Save(ctx, i); err != nil {
			return nil, err
		}
	}
	if s.Library != nil && (neu || time.Since(i.DateLastRefreshed.Time) >= viewRefresh || n.parent != nil && n.parent.DateLastSaved.After(i.DateLastRefreshed.Time)) {
		s.Library.QueueRefresh(id, library.RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault, ForceSave: true})
	}
	return i, nil
}

func (s *Server) shadowView(ctx context.Context, i *store.Item, typ string) (*store.Item, error) {
	return s.namedView(ctx, namedView{name: i.Name, parent: i, typ: typ, path: i.Path, key: "38_namedview_" + i.Name + i.ID.Dashed() + typ})
}

// subView ist eine Unteransicht wie „Weiterschauen“ innerhalb einer zusammengefassten Ansicht (GetUserSubView).
func (s *Server) subView(ctx context.Context, parent *store.Item, typ, name, sort string) (*store.Item, error) {
	return s.namedView(ctx, namedView{name: name, parent: parent, typ: typ, sort: sort, key: "37_namedview_" + parent.ID.String() + typ + parent.ID.Dashed() + "subview" + typ})
}
