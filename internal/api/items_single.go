package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Einzelne Einträge und was dazugehört: Extras, Trailer, Titelmusik, übergeordnete Ordner, Sammlungen.

func (s *Server) registerSingle() {
	s.on("GetItem", s.getItem)
	s.on("GetRootFolder", func(c *Ctx) error {
		u, err := c.NeedUser("userId")
		if err != nil {
			return err
		}
		i, err := s.userRoot(c.R.Context())
		if err != nil {
			return err
		}
		return s.sendItem(c, i, u)
	})
	s.on("GetIntros", func(c *Ctx) error { // Vorspänne liefern nur Erweiterungen
		if _, _, err := s.itemOrRoot(c, true); err != nil {
			return err
		}
		return c.JSON(result(nil, 0, 0))
	})
	s.on("GetLocalTrailers", func(c *Ctx) error { return s.sendExtras(c, []dto.ExtraType{dto.ExtraTypeTrailer}) })
	s.on("GetSpecialFeatures", func(c *Ctx) error {
		return s.sendExtras(c, []dto.ExtraType{dto.ExtraTypeUnknown, dto.ExtraTypeBehindTheScenes, dto.ExtraTypeClip, dto.ExtraTypeDeletedScene, dto.ExtraTypeInterview, dto.ExtraTypeSample, dto.ExtraTypeScene, dto.ExtraTypeFeaturette, dto.ExtraTypeShort})
	})
	thema := func(t dto.ExtraType) Handler {
		return func(c *Ctx) error {
			r, err := s.themes(c, t)
			if err != nil {
				return err
			}
			return c.JSON(r)
		}
	}
	s.on("GetThemeSongs", thema(dto.ExtraTypeThemeSong))
	s.on("GetThemeVideos", thema(dto.ExtraTypeThemeVideo))
	s.on("GetThemeMedia", func(c *Ctx) error {
		lieder, err := s.themes(c, dto.ExtraTypeThemeSong)
		if err != nil {
			return err
		}
		videos, err := s.themes(c, dto.ExtraTypeThemeVideo)
		if err != nil {
			return err
		}
		return c.JSON(dto.AllThemeMediaResult{ThemeSongsResult: lieder, ThemeVideosResult: videos, SoundtrackSongsResult: &dto.ThemeMediaResult{}})
	})
	s.on("GetAncestors", s.getAncestors)
	s.on("GetItemCollections", s.getItemCollections)
	s.on("GetItemCounts", s.getCounts)
}

// itemOrRoot lädt den Eintrag aus itemId; die leere ID meint den Ordner über den Bibliotheken.
func (s *Server) itemOrRoot(c *Ctx, mitBenutzer bool) (i *store.Item, u *store.User, err error) {
	if mitBenutzer {
		u, err = c.NeedUser("userId")
	} else {
		u, err = c.UserFor("userId")
	}
	if err != nil {
		return nil, nil, err
	}
	id := c.ID("itemId")
	if id.IsEmpty() {
		i, err = s.userRoot(c.R.Context())
	} else {
		i, err = s.Item(c.R.Context(), id, u)
	}
	return i, u, err
}

func (s *Server) sendItem(c *Ctx, i *store.Item, u *store.User) error {
	d, err := s.Present.Item(c.R.Context(), i, u, present.Full)
	if err != nil {
		return err
	}
	return c.JSON(d)
}

func (s *Server) getItem(c *Ctx) error {
	i, u, err := s.itemOrRoot(c, true)
	if err != nil {
		return err
	}
	if i.Kind == dto.BaseItemKindPerson && (strings.TrimSpace(i.Overview) == "" || i.Image(dto.ImageTypePrimary, 0) == nil) && time.Since(i.DateLastRefreshed.Time) >= personRefresh && s.Library != nil {
		i = s.refreshPerson(c.R.Context(), i)
	}
	return s.sendItem(c, i, u)
}

// refreshPerson holt Lebenslauf und Bild einer Person beim ersten Ansehen; dauert es zu lange, geht es im Hintergrund weiter.
func (s *Server) refreshPerson(ctx context.Context, i *store.Item) *store.Item {
	o := library.RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, Images: dto.MetadataRefreshModeFullRefresh, ForceSave: true}
	kurz, fertig := context.WithTimeout(ctx, 3*time.Second)
	defer fertig()
	if _, err := s.Library.Refresh(kurz, i, o); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || kurz.Err() != nil && ctx.Err() == nil {
			s.Library.QueueRefresh(i.ID, o)
		} else if ctx.Err() == nil {
			s.Log.Warn("Person nicht aktualisiert", "name", i.Name, "fehler", err)
		}
	}
	if neu, err := s.Store.Item(ctx, i.ID); err == nil && neu != nil {
		return neu
	}
	return i
}

// extras sind die Extras eines Eintrags und seiner weiteren Fassungen, bei Serien aus allen ihren Ordnern.
func (s *Server) extras(ctx context.Context, i *store.Item, u *store.User, arten []dto.ExtraType, by []store.Order) ([]*store.Item, error) {
	v, err := s.Store.Versions(ctx, []*store.Item{i})
	if err != nil {
		return nil, err
	}
	f := store.NewQuery(u)
	f.OwnerIDs, f.ExtraTypes, f.OrderBy = []dto.ID{i.ID}, arten, by
	if len(by) == 0 {
		f.OrderBy = []store.Order{{By: dto.ItemSortBySortName}}
	}
	for _, x := range v[i.ID] {
		if !slices.Contains(f.OwnerIDs, x.Item.ID) {
			f.OwnerIDs = append(f.OwnerIDs, x.Item.ID)
		}
	}
	folders, err := s.Store.SeriesFolders(ctx, []*store.Item{i})
	if err != nil {
		return nil, err
	}
	for _, id := range folders[i.ID] {
		if !slices.Contains(f.OwnerIDs, id) {
			f.OwnerIDs = append(f.OwnerIDs, id)
		}
	}
	l, _, err := s.Store.Find(ctx, f, loadAll)
	return l, err
}

func (s *Server) sendExtras(c *Ctx, arten []dto.ExtraType) error {
	i, u, err := s.itemOrRoot(c, true)
	if err != nil {
		return err
	}
	l, err := s.extras(c.R.Context(), i, u, arten, nil)
	if err != nil {
		return err
	}
	d, err := s.Present.Items(c.R.Context(), l, u, present.Full)
	if err != nil {
		return err
	}
	return c.JSON(d)
}

// themes sucht Titelmusik oder -videos, auf Wunsch auch in den Ordnern darüber.
func (s *Server) themes(c *Ctx, art dto.ExtraType) (*dto.ThemeMediaResult, error) {
	ctx := c.R.Context()
	i, u, err := s.itemOrRoot(c, false)
	if err != nil {
		return nil, err
	}
	kette := []*store.Item{i}
	if c.BoolOr("inheritFromParent", false) {
		oben, err := s.Store.Ancestors(ctx, i.ParentID, loadAll)
		if err != nil {
			return nil, err
		}
		kette = append(kette, oben...)
	}
	var l []*store.Item
	for _, i = range kette {
		if l, err = s.extras(ctx, i, u, []dto.ExtraType{art}, c.orderBy()); err != nil {
			return nil, err
		}
		if len(l) > 0 {
			break
		}
	}
	d, err := s.Present.Items(ctx, l, u, present.Full)
	return &dto.ThemeMediaResult{Items: d, TotalRecordCount: len(d), OwnerId: i.ID}, err
}

func (s *Server) getAncestors(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	i, err := s.Item(ctx, c.ID("itemId"), u)
	if err != nil {
		return err
	}
	oben, err := s.Store.Ancestors(ctx, i.ParentID, loadAll)
	if err != nil {
		return err
	}
	var l []*store.Item
	if u == nil {
		l = oben
	} else {
		bib, err := s.libraries(ctx, u, loadAll)
		if err != nil {
			return err
		}
		for n, o := range oben {
			if n+1 < len(oben) && oben[n+1].Kind == dto.BaseItemKindAggregateFolder {
				// Der oberste Ordner steht für die Bibliothek, zu der er gehört; darüber kommt der Ordner aller Bibliotheken.
				k := slices.IndexFunc(bib, func(b *store.Item) bool {
					return b.ID == o.ID || slices.Contains(b.Data.PhysicalFolderIds, o.ID) || slices.Contains(b.Data.PhysicalLocationsList, o.Path)
				})
				if k < 0 {
					break
				}
				l = append(l, bib[k])
				if bib[k].ID != o.ID {
					w, err := s.userRoot(ctx)
					if err != nil {
						return err
					}
					l = append(l, w)
				}
				break
			}
			l = append(l, o)
		}
	}
	d, err := s.Present.Items(ctx, l, u, present.Full)
	if err != nil {
		return err
	}
	return c.JSON(d)
}

func (s *Server) getItemCollections(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	if u == nil {
		return ErrUnauthorized
	}
	i, err := s.Item(ctx, c.ID("itemId"), u)
	if err != nil {
		return err
	}
	ids, err := s.Store.ManualParents(ctx, i.ID, dto.BaseItemKindBoxSet)
	if err != nil {
		return err
	}
	l, err := s.Store.Items(ctx, ids, loadAll)
	if err == nil {
		l, err = s.Store.VisibleItems(ctx, u, l)
	}
	if err != nil {
		return err
	}
	slices.SortStableFunc(l, func(a, b *store.Item) int {
		return strings.Compare(strings.ToLower(a.SortName), strings.ToLower(b.SortName))
	})
	start, total := max(0, dto.V(c.Int("startIndex"))), len(l)
	l = l[min(start, len(l)):]
	if n := c.Int("limit"); n != nil {
		l = l[:min(max(0, *n), len(l))]
	}
	return s.answer(c, l, total, start, u, present.Options{Fields: Enums[dto.ItemFields](c, "fields")})
}

func (s *Server) getCounts(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	f.IsVirtual, f.IsFavorite = dto.P(false), c.Bool("isFavorite")
	if err := s.restrict(c.R.Context(), f); err != nil {
		return err
	}
	n, err := s.Store.Counts(c.R.Context(), f)
	if err != nil {
		return err
	}
	return c.JSON(n)
}
