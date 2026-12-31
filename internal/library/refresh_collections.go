package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

var playlistMu sync.Mutex // Der Ordnername wird erst gesucht und dann belegt

// folderName macht aus einem Namen einen Ordnernamen (GetValidFilename).
func folderName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`"<>|:*?\/`, r) {
			return ' '
		}
		return r
	}, name)
}

// createFolderItem legt Ordner und Eintrag einer Wiedergabeliste an; einen vorhandenen Eintrag lässt es, wie er ist.
func (s *Service) createFolderItem(ctx context.Context, parent, i *store.Item) (*store.Item, error) {
	defer s.PauseWatch(i.Path)()
	if err := os.MkdirAll(i.Path, 0o755); err != nil {
		return nil, err
	}
	unlock := s.Lock(i.ID)
	defer unlock()
	if have, err := s.Store.Item(ctx, i.ID); err != nil || have != nil {
		return have, err
	}
	i.IsFolder, i.ParentID, i.TopParentID = true, parent.ID, parent.TopParentID
	i.DateCreated, i.DateModified = dto.Now(), modified(i.Path)
	if err := s.persist(ctx, event.ReasonNone, i); err != nil {
		return nil, err
	}
	s.Bus.Publish(event.ItemsChanged{Added: []*store.Item{i}, Reason: event.ReasonImport})
	return i, nil
}

// allExist meldet config.ErrInvalid, wenn es einen der Einträge nicht gibt.
func (s *Service) allExist(ctx context.Context, ids []dto.ID) error {
	l, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return err
	}
	there := make(map[dto.ID]bool, len(l))
	for _, i := range l {
		there[i.ID] = true
	}
	for _, id := range ids {
		if !there[id] {
			return fmt.Errorf("%w: Eintrag %s gibt es nicht", config.ErrInvalid, id)
		}
	}
	return nil
}

// RemoveFromCollection nimmt Einträge aus einer Sammlung heraus.
func (s *Service) RemoveFromCollection(ctx context.Context, id dto.ID, items []dto.ID) error {
	i, err := s.Edit(ctx, id, event.ReasonEdit, func(i *store.Item) error {
		if i.Kind != dto.BaseItemKindBoxSet {
			return fmt.Errorf("%w: %s ist keine Sammlung", config.ErrInvalid, id)
		}
		i.Links = slices.DeleteFunc(slices.Clone(i.Links), func(l store.Link) bool { return slices.Contains(items, l.ItemID) })
		return nil
	})
	if err != nil {
		return err
	}
	if i == nil {
		return fmt.Errorf("%w: Sammlung %s gibt es nicht", config.ErrInvalid, id)
	}
	s.QueueRefresh(id, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault, ForceSave: true})
	return nil
}

// PlaylistOptions beschreibt eine neue Wiedergabeliste.
type PlaylistOptions struct {
	Name      string
	Owner     *store.User
	Items     []dto.ID
	MediaType dto.MediaType // leer = nach den Einträgen
	Shares    []store.PlaylistShare
	Public    bool
}

// CreatePlaylist legt eine Wiedergabeliste an (PlaylistManager.CreatePlaylist).
func (s *Service) CreatePlaylist(ctx context.Context, o PlaylistOptions) (*store.Item, error) {
	if strings.TrimSpace(o.Name) == "" {
		return nil, fmt.Errorf("%w: Name der Wiedergabeliste", config.ErrInvalid)
	}
	if len(o.Items) > maxPlaylistTitles {
		return nil, errPlaylistFull
	}
	if err := s.allExist(ctx, o.Items); err != nil {
		return nil, err
	}
	items, err := s.playlistItems(ctx, dto.EmptyID, o.Items, o.Owner)
	if err != nil {
		return nil, err
	}
	if o.MediaType == "" || o.MediaType == dto.MediaTypeUnknown {
		o.MediaType = dto.MediaTypeAudio
		if len(items) > 0 && items[0].MediaType == dto.MediaTypeVideo {
			o.MediaType = dto.MediaTypeVideo
		}
	}
	root, err := s.Root(ctx)
	if err != nil {
		return nil, err
	}
	playlistMu.Lock()
	defer playlistMu.Unlock()
	parent, err := s.scanner.playlists(ctx, root)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(folderName(o.Name))
	if name == "" || name == "." || name == ".." {
		name = "Playlist"
	}
	path := filepath.Join(parent.Path, name)
	for exists(path) {
		path += "1"
	}
	i := &store.Item{ID: ItemID(s.Config, dto.BaseItemKindPlaylist, path), Kind: dto.BaseItemKindPlaylist, Name: o.Name, Path: path}
	i.Data.OwnerUserId, i.Data.Shares, i.Data.OpenAccess, i.Data.PlaylistMediaType = o.Owner.ID, o.Shares, o.Public, string(o.MediaType)
	i.Links = addLinks(nil, items, nil)
	i.DateLastMediaAdded = dto.Now()
	if i, err = s.createFolderItem(ctx, parent, i); err != nil {
		return nil, err
	}
	s.QueueRefresh(i.ID, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault, ForceSave: true})
	return i, nil
}

// maxPlaylistTitles begrenzt die Titel einer Wiedergabeliste. Längere, die schon da sind oder aus einer Datei stammen, bleiben; sie wachsen nur nicht mehr.
const maxPlaylistTitles = 20_000

var errPlaylistFull = fmt.Errorf("%w: Eine Wiedergabeliste fasst höchstens %d Titel", config.ErrInvalid, maxPlaylistTitles)

// playlistItems löst Alben, Serien, Künstler, Ordner usw. in einzelne Titel auf und lässt weg, was der Benutzer nicht sehen darf. list ist die
// Wiedergabeliste, in die sie sollen; sie selbst darf nicht dabei sein.
func (s *Service) playlistItems(ctx context.Context, list dto.ID, ids []dto.ID, u *store.User) ([]*store.Item, error) {
	if !list.IsEmpty() && slices.Contains(ids, list) {
		return nil, fmt.Errorf("%w: Eine Wiedergabeliste lässt sich nicht in sich selbst aufnehmen", config.ErrInvalid)
	}
	x := expansion{s: s, u: u, done: map[dto.ID][]*store.Item{}}
	return x.expand(ctx, ids, 0)
}

// expansion löst Einträge auf, jeden nur einmal, auch wenn er mehrmals verlangt ist oder Sammlungen einander enthalten.
type expansion struct {
	s    *Service
	u    *store.User
	done map[dto.ID][]*store.Item
}

func (x *expansion) expand(ctx context.Context, ids []dto.ID, depth int) ([]*store.Item, error) {
	if depth > 8 {
		return nil, nil
	}
	if len(ids) > maxPlaylistTitles {
		return nil, errPlaylistFull
	}
	l, err := x.s.Store.Items(ctx, ids, store.LoadAll)
	if err != nil {
		return nil, err
	}
	var r []*store.Item
	for _, i := range l {
		c, ok := x.done[i.ID]
		if !ok {
			x.done[i.ID] = nil // gilt, solange er selbst noch aufgelöst wird
			if c, err = x.titles(ctx, i, depth); err != nil {
				return nil, err
			}
			x.done[i.ID] = c
		}
		if len(r)+len(c) > maxPlaylistTitles {
			return nil, errPlaylistFull
		}
		r = append(r, c...)
	}
	return r, nil
}

// titles sind die Titel, für die ein Eintrag steht.
func (x *expansion) titles(ctx context.Context, i *store.Item, depth int) ([]*store.Item, error) {
	if x.u != nil {
		if ok, err := x.s.Store.Visible(ctx, x.u, i); err != nil || !ok {
			return nil, err
		}
	}
	byAlbum := []store.Order{{By: dto.ItemSortByAlbumArtist}, {By: dto.ItemSortByAlbum}, {By: dto.ItemSortBySortName}}
	q := store.NewQuery(x.u)
	switch {
	case i.Kind == dto.BaseItemKindMusicGenre:
		q.IncludeTypes, q.GenreIDs, q.OrderBy = []store.Kind{dto.BaseItemKindAudio}, []dto.ID{i.ID}, byAlbum
	case i.Kind == dto.BaseItemKindMusicArtist:
		q.IncludeTypes, q.ArtistIDs, q.OrderBy = []store.Kind{dto.BaseItemKindAudio}, []dto.ID{i.ID}, byAlbum
	case i.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist):
		return x.expand(ctx, linkedIDs(i), depth+1)
	case i.IsFolder || i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindMusicAlbum):
		q.IsFolder, q.MediaTypes, q.OrderBy = dto.P(false), []dto.MediaType{dto.MediaTypeAudio, dto.MediaTypeVideo}, []store.Order{{By: dto.ItemSortBySortName}}
		if !inside(q, i) {
			return nil, nil
		}
	case i.IsVideo() || i.IsAudio():
		return []*store.Item{i}, nil
	default:
		return nil, nil
	}
	q.Limit, q.HasLimit = maxPlaylistTitles+1, true
	c, _, err := x.s.Store.Find(ctx, q, store.Load{})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(c, func(i *store.Item) bool { return !i.IsVideo() && !i.IsAudio() }), nil
}

// addLinks fügt Titel an einer Stelle ein; at nil hängt sie an. Ein Titel darf mehrmals vorkommen.
func addLinks(l []store.Link, items []*store.Item, at *int) []store.Link {
	fresh := make([]store.Link, len(items))
	for n, i := range items {
		fresh[n].ItemID = i.ID
	}
	n := len(l)
	if at != nil {
		n = min(max(*at, 0), n)
	}
	return slices.Insert(slices.Clone(l), n, fresh...)
}

// AddToPlaylist nimmt Einträge in eine Wiedergabeliste auf, auf Wunsch an einer bestimmten Stelle.
func (s *Service) AddToPlaylist(ctx context.Context, id dto.ID, items []dto.ID, at *int, u *store.User) error {
	l, err := s.playlistItems(ctx, id, items, u)
	if err != nil || len(l) == 0 {
		return err
	}
	return s.EditPlaylist(ctx, id, func(i *store.Item) error {
		if len(i.Links)+len(l) > maxPlaylistTitles {
			return errPlaylistFull
		}
		i.Links = addLinks(i.Links, l, at)
		i.DateLastMediaAdded = dto.Now()
		return nil
	})
}

// EditPlaylist ändert eine Wiedergabeliste und schreibt sie in ihre Datei zurück, wenn sie aus einer stammt.
func (s *Service) EditPlaylist(ctx context.Context, id dto.ID, do func(i *store.Item) error) error {
	i, err := s.Edit(ctx, id, event.ReasonEdit, func(i *store.Item) error {
		if i.Kind != dto.BaseItemKindPlaylist {
			return fmt.Errorf("%w: %s ist keine Wiedergabeliste", config.ErrInvalid, id)
		}
		before := linkedIDs(i)
		if err := do(i); err != nil {
			return err
		}
		if !slices.Equal(before, linkedIDs(i)) {
			return s.writePlaylist(ctx, i)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if i == nil {
		return fmt.Errorf("%w: Wiedergabeliste %s gibt es nicht", config.ErrInvalid, id)
	}
	s.QueueRefresh(id, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault, ForceSave: true})
	return nil
}

// PlaylistChange ändert eine Wiedergabeliste; was leer oder nil ist, bleibt.
type PlaylistChange struct {
	Name      string
	Items     []dto.ID // nicht nil: ersetzt den Inhalt
	Shares    []store.PlaylistShare
	SetShares bool
	Public    *bool
}

// UpdatePlaylist ändert eine Wiedergabeliste im Namen von u.
func (s *Service) UpdatePlaylist(ctx context.Context, id dto.ID, u *store.User, c PlaylistChange) error {
	items, err := s.playlistItems(ctx, id, c.Items, u)
	if err != nil {
		return err
	}
	return s.EditPlaylist(ctx, id, func(i *store.Item) error {
		if c.Items != nil {
			i.Links = addLinks(nil, items, nil)
			i.DateLastMediaAdded = dto.Now()
		}
		if strings.TrimSpace(c.Name) != "" {
			i.Name = c.Name
		}
		if c.SetShares {
			i.Data.Shares = c.Shares
		}
		if c.Public != nil {
			i.Data.OpenAccess = *c.Public
		}
		return nil
	})
}

// MoveInPlaylist verschiebt einen Titel (MoveItemAsync). at zählt nur die Titel, die der Benutzer sieht.
func (s *Service) MoveInPlaylist(ctx context.Context, id, entry dto.ID, at int, u *store.User) error {
	return s.EditPlaylist(ctx, id, func(i *store.Item) error {
		l, err := s.Store.Items(ctx, linkedIDs(i), store.LoadAll)
		if err != nil {
			return err
		}
		visible := map[dto.ID]bool{}
		for _, c := range l {
			ok := true
			if u != nil {
				if ok, err = s.Store.Visible(ctx, u, c); err != nil {
					return err
				}
			}
			visible[c.ID] = ok
		}
		all := linkedIDs(i)
		seen := slices.DeleteFunc(slices.Clone(all), func(id dto.ID) bool { return !visible[id] })
		from := slices.IndexFunc(i.Links, func(l store.Link) bool { return l.ItemID == entry })
		if from < 0 || len(seen) == 0 || slices.Index(seen, entry) == at {
			return nil
		}
		prior := slices.Index(all, seen[min(max(at-1, 0), len(seen)-1)])
		to := adjustedIndex(prior, at)
		moved := i.Links[from]
		i.Links = slices.Delete(slices.Clone(i.Links), from, from+1)
		if at >= len(i.Links) {
			i.Links = append(i.Links, moved)
		} else {
			i.Links = slices.Insert(i.Links, min(to, len(i.Links)), moved)
		}
		return nil
	})
}

// adjustedIndex ist DetermineAdjustedIndex: prior ist die Stelle des Vorgängers unter allen Titeln, auch den unsichtbaren.
func adjustedIndex(prior, at int) int {
	if at == 0 {
		return max(prior-1, 0)
	}
	return prior + 1
}
