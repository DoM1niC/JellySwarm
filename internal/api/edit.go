package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerEdit() {
	s.on("RefreshItem", s.refreshItem)
	s.on("RefreshLibrary", func(c *Ctx) error {
		if err := s.startScan(); err != nil {
			return err
		}
		return c.NoContent()
	})
	s.on("GetPhysicalPaths", s.physicalPaths)
	s.on("DeleteItem", func(c *Ctx) error { return s.deleteItems(c, []dto.ID{c.ID("itemId")}) })
	s.on("DeleteItems", func(c *Ctx) error { return s.deleteItems(c, c.IDs("ids")) })
	s.on("PostUpdatedMedia", s.updatedMedia)
	for _, op := range []string{"PostAddedMovies", "PostUpdatedMovies"} {
		s.on(op, func(c *Ctx) error {
			key, id := "Imdb", c.Str("imdbId")
			if strings.TrimSpace(id) == "" {
				key, id = "Tmdb", c.Str("tmdbId")
			}
			return s.updatedTitles(c, dto.BaseItemKindMovie, key, id)
		})
	}
	for _, op := range []string{"PostAddedSeries", "PostUpdatedSeries"} {
		s.on(op, func(c *Ctx) error { return s.updatedTitles(c, dto.BaseItemKindSeries, "Tvdb", c.Str("tvdbId")) })
	}
	s.on("MergeVersions", s.mergeVersions)
	s.on("DeleteAlternateSources", s.splitVersions)
	s.registerEditItems()
	s.registerEditLookup()
	s.registerEditLibraries()
	s.registerEditCollections()
	s.registerEditPlaylists()
}

const (
	modeNone    = dto.MetadataRefreshModeNone
	modeDefault = dto.MetadataRefreshModeDefault
	modeFull    = dto.MetadataRefreshModeFullRefresh
)

func (s *Server) refreshItem(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	mode := func(name string) dto.MetadataRefreshMode {
		if !c.Has(name) {
			return modeNone
		}
		return NeedEnum[dto.MetadataRefreshMode](c, name)
	}
	o := library.RefreshOptions{Metadata: mode("metadataRefreshMode"), Images: mode("imageRefreshMode"), ReplaceAllMetadata: c.BoolOr("replaceAllMetadata", false),
		ReplaceAllImages: c.BoolOr("replaceAllImages", false), RegenerateTrickplay: c.BoolOr("regenerateTrickplay", false), Recursive: true}
	o.RemoveOldMetadata = o.ReplaceAllMetadata
	o.ForceSave = o.Metadata == modeFull || o.Images == modeFull || o.ReplaceAllImages || o.ReplaceAllMetadata
	s.Library.QueueRefresh(i.ID, o)
	return c.NoContent()
}

// startScan lässt die Bibliotheken als Aufgabe einlesen, damit Fortschritt und Abbruch in der Oberfläche stimmen.
func (s *Server) startScan() error { return s.Tasks.Run("RefreshLibrary") }

func (s *Server) physicalPaths(c *Ctx) error {
	libs, err := s.Config.Libraries()
	if err != nil {
		return err
	}
	l := []string{}
	for _, b := range libs {
		for _, p := range b.Locations {
			if !slices.Contains(l, p) {
				l = append(l, p)
			}
		}
	}
	f, _, err := s.Store.Find(c.R.Context(), &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindPlaylistsFolder}}, store.Load{})
	if err != nil {
		return err
	}
	for _, i := range f {
		l = append(l, i.Path)
	}
	return c.JSON(l)
}

// deleteItems löscht Einträge samt Dateien. Erst wenn alle gelöscht werden dürfen, verschwindet der erste.
func (s *Server) deleteItems(c *Ctx, ids []dto.ID) error {
	ctx, u := c.R.Context(), c.User()
	if u == nil && !c.Auth.IsAPIKey {
		return ErrNotFound
	}
	var l []*store.Item
	for _, id := range ids {
		i, err := s.Item(ctx, id, u)
		if err != nil {
			return err
		}
		if u != nil {
			ok, err := s.mayDelete(ctx, i, u)
			if err != nil {
				return err
			}
			if !ok {
				return &Error{Status: http.StatusUnauthorized, Text: "Unauthorized access"}
			}
		}
		l = append(l, i)
	}
	// Ein abgebrochener Aufruf soll nichts halb Gelöschtes hinterlassen.
	if err := s.Library.Delete(context.WithoutCancel(ctx), library.DeleteOptions{Files: true}, l...); errors.Is(err, library.ErrProtected) {
		return ErrForbidden
	} else if err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) mayDelete(ctx context.Context, i *store.Item, u *store.User) (bool, error) {
	d, err := s.Present.Item(ctx, i, u, present.Options{Fields: []dto.ItemFields{dto.ItemFieldsCanDelete}, NoImages: true, NoUserData: true})
	return err == nil && dto.V(d.CanDelete), err
}

const maxUpdates = 10_000

func (s *Server) updatedMedia(c *Ctx) error {
	var b dto.MediaUpdateInfoDto
	if err := c.Body(&b); err != nil {
		return err
	}
	if len(b.Updates) > maxUpdates {
		return Bad("Zu viele Pfade")
	}
	var l []string
	for _, x := range b.Updates {
		if x.Path == "" {
			return Bad("Item path can't be null.")
		}
		l = append(l, x.Path)
	}
	s.Library.Changed(l...)
	return c.NoContent()
}

// updatedTitles meldet die Ordner aller Titel mit einer Kennung als geändert (Sonarr, Radarr).
func (s *Server) updatedTitles(c *Ctx, k store.Kind, key, id string) error {
	if id = strings.TrimSpace(id); id == "" {
		return c.NoContent()
	}
	q := store.NewQuery(nil)
	q.IncludeTypes, q.AnyProvider = []store.Kind{k}, [][2]string{{key, id}}
	l, _, err := s.Store.Find(c.R.Context(), q, store.Load{})
	if err != nil {
		return err
	}
	for _, i := range l {
		if i.Path != "" {
			s.Library.Changed(i.Path)
		}
	}
	return c.NoContent()
}

func (s *Server) mergeVersions(c *Ctx) error {
	ctx := c.R.Context()
	var ids []dto.ID
	for _, id := range c.IDs("ids") {
		i, err := s.Item(ctx, id, c.User())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if i.IsVideo() {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		return Bad("Please supply at least two videos to merge.")
	}
	if err := s.Library.MergeVersions(context.WithoutCancel(ctx), ids); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) splitVersions(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if !i.IsVideo() {
		return ErrNotFound
	}
	if err := s.Library.SplitVersions(context.WithoutCancel(c.R.Context()), i); err != nil {
		return err
	}
	return c.NoContent()
}
