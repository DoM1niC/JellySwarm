package api

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Suche, ähnliche Titel, Empfehlungen, Vorschläge und Sofort-Mix.

func (s *Server) registerSearch() {
	s.on("GetSearchHints", s.getSearchHints)
	for _, op := range []string{"GetSimilarItems", "GetSimilarArtists", "GetSimilarAlbums", "GetSimilarShows", "GetSimilarMovies", "GetSimilarTrailers"} {
		s.on(op, s.getSimilar)
	}
	s.on("GetMovieRecommendations", s.getRecommendations)
	s.on("GetSuggestions", s.getSuggestions)
	mix := func(param string, arten ...store.Kind) Handler {
		return func(c *Ctx) error {
			u, err := c.UserFor("userId")
			if err != nil {
				return err
			}
			i, err := s.Item(c.R.Context(), c.ID(param), u)
			if err != nil {
				return err
			}
			if len(arten) > 0 && !i.Is(arten...) {
				return ErrNotFound
			}
			return s.sendMix(c, i, u)
		}
	}
	for _, op := range []string{"GetInstantMixFromSong", "GetInstantMixFromAlbum", "GetInstantMixFromArtists", "GetInstantMixFromItem"} {
		s.on(op, mix("itemId"))
	}
	s.on("GetInstantMixFromPlaylist", mix("itemId", dto.BaseItemKindPlaylist))
	s.on("GetInstantMixFromArtists2", mix("id"))
	s.on("GetInstantMixFromMusicGenreById", mix("id"))
	s.on("GetInstantMixFromMusicGenreByName", func(c *Ctx) error {
		u, err := c.UserFor("userId")
		if err != nil {
			return err
		}
		i, err := s.byName(c.R.Context(), dto.BaseItemKindMusicGenre, c.Need("name"))
		if err != nil {
			return err
		}
		return s.sendMix(c, i, u)
	})
}

func (s *Server) getSearchHints(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	text := c.Need("searchTerm")
	if strings.TrimSpace(text) == "" {
		return Bad("Error processing request.")
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.MediaTypes = Enums[dto.BaseItemKind](c, "includeItemTypes"), Enums[dto.MediaType](c, "mediaTypes")
	f.ExcludeTypes = append(Enums[dto.BaseItemKind](c, "excludeItemTypes"), dto.BaseItemKindYear, dto.BaseItemKindFolder, dto.BaseItemKindCollectionFolder)
	medien, leer := c.BoolOr("includeMedia", true), len(f.IncludeTypes) == 0
	for _, x := range []struct {
		name  string
		arten []store.Kind
	}{{"includeGenres", []store.Kind{dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre}}, {"includePeople", []store.Kind{dto.BaseItemKindPerson}},
		{"includeStudios", []store.Kind{dto.BaseItemKindStudio}}, {"includeArtists", []store.Kind{dto.BaseItemKindMusicArtist}}} {
		if !c.BoolOr(x.name, true) {
			f.ExcludeTypes = append(f.ExcludeTypes, x.arten...)
		} else if !medien && (leer || slices.Contains(f.IncludeTypes, x.arten[0])) {
			f.IncludeTypes = append(f.IncludeTypes, x.arten...)
		}
	}
	verlangt := len(f.IncludeTypes) > 0
	f.IncludeTypes = slices.DeleteFunc(f.IncludeTypes, func(k store.Kind) bool { return slices.Contains(f.ExcludeTypes, k) })
	if verlangt && len(f.IncludeTypes) == 0 {
		return c.JSON(dto.SearchHintResult{})
	}
	grenze := 100
	if n := c.Int("limit"); n != nil {
		grenze = max(0, *n)
	}
	eltern := c.ID("parentId")
	treffer, err := s.search(ctx, u, text, f.IncludeTypes, f.ExcludeTypes, f.MediaTypes, eltern, grenze)
	if err != nil {
		return err
	}
	if len(treffer) == 0 {
		return c.JSON(dto.SearchHintResult{})
	}
	wertung := map[dto.ID]int{}
	for _, t := range treffer {
		wertung[t.ID] = t.Score
		f.IDs = append(f.IDs, t.ID)
	}
	f.IncludeItemsByName, f.GroupByKey = eltern.IsEmpty(), false
	f.IsMovie, f.IsSeries, f.IsNews, f.IsKids, f.IsSports = c.Bool("isMovie"), c.Bool("isSeries"), c.Bool("isNews"), c.Bool("isKids"), c.Bool("isSports")
	if err := s.hidePlaylists(ctx, f); err != nil {
		return err
	}
	items, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	slices.SortStableFunc(items, func(a, b *store.Item) int { // bei gleicher Wertung nach Sortiernamen
		return cmp.Or(cmp.Compare(wertung[b.ID], wertung[a.ID]), cmp.Compare(a.SortName, b.SortName))
	})
	r := dto.SearchHintResult{TotalRecordCount: len(items)}
	items = items[min(max(0, dto.V(c.Int("startIndex"))), len(items)):]
	d, err := s.Present.Items(ctx, items, u, present.Options{Fields: []dto.ItemFields{dto.ItemFieldsPrimaryImageAspectRatio, dto.ItemFieldsParentId}})
	if err != nil {
		return err
	}
	for n, i := range items {
		h, err := s.searchHint(ctx, i, &d[n])
		if err != nil {
			return err
		}
		r.SearchHints = append(r.SearchHints, h)
	}
	return c.JSON(r)
}

func (s *Server) searchHint(ctx context.Context, i *store.Item, d *dto.BaseItemDto) (dto.SearchHint, error) {
	h := dto.SearchHint{Name: i.Name, IndexNumber: i.IndexNumber, ParentIndexNumber: i.ParentIndexNumber, Id: i.ID, ItemId: i.ID, Type: d.Type, MediaType: i.MediaType, RunTimeTicks: i.RunTimeTicks,
		ProductionYear: i.ProductionYear, ChannelId: &i.ChannelID}
	if h.MediaType == "" {
		h.MediaType = dto.MediaTypeUnknown
	}
	if !i.EndDate.IsZero() {
		h.EndDate = &i.EndDate
	}
	if i.IsFolder {
		h.IsFolder = dto.P(true)
	}
	if b := i.Image(dto.ImageTypePrimary, 0); b != nil {
		h.PrimaryImageTag, h.PrimaryImageAspectRatio = images.CacheTag(i.Path, b.DateModified), d.PrimaryImageAspectRatio
	}
	// Vorschaubild und Hintergrund kommen notfalls aus dem nächsten Ordner darüber, der eines hat.
	var oben []*store.Item
	bild := func(t dto.ImageType) (string, string, error) {
		kette := []*store.Item{i}
		if i.Image(t, 0) == nil {
			if oben == nil {
				var err error
				if oben, err = s.Store.Ancestors(ctx, i.ParentID, store.Load{Images: true}); err != nil {
					return "", "", err
				}
			}
			kette = oben
		}
		for _, o := range kette {
			if b := o.Image(t, 0); b != nil {
				return images.CacheTag(o.Path, b.DateModified), o.ID.String(), nil
			}
		}
		return "", "", nil
	}
	var err error
	if h.ThumbImageTag, h.ThumbImageItemId, err = bild(dto.ImageTypeThumb); err != nil {
		return h, err
	}
	if h.BackdropImageTag, h.BackdropImageItemId, err = bild(dto.ImageTypeBackdrop); err != nil {
		return h, err
	}
	switch i.Kind {
	case dto.BaseItemKindEpisode, dto.BaseItemKindSeason:
		h.Series = i.SeriesName
	case dto.BaseItemKindSeries:
		h.Status = string(i.Data.Status)
	case dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio, dto.BaseItemKindAudioBook:
		h.Artists = i.Artists
		if len(i.AlbumArtists) > 0 {
			h.AlbumArtist = i.AlbumArtists[0]
		}
		if i.Kind != dto.BaseItemKindMusicAlbum {
			h.Album, h.AlbumId = d.Album, d.AlbumId
		}
	}
	return h, nil
}

func (s *Server) getSuggestions(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f := store.NewQuery(u) // Rechte gelten immer, auch wenn die Antwort ohne userId keine Nutzerdaten trägt
	if c.ID("userId").IsEmpty() {
		u = nil
	}
	c.page(f)
	f.OrderBy, f.IsVirtual, f.Total = []store.Order{{By: dto.ItemSortByRandom, Desc: true}}, dto.P(false), c.BoolOr("enableTotalRecordCount", false)
	f.MediaTypes, f.IncludeTypes = Enums[dto.MediaType](c, "mediaType"), Enums[dto.BaseItemKind](c, "type")
	if err := s.restrict(ctx, f); err != nil {
		return err
	}
	l, total, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	if !f.Total {
		total = len(l)
	}
	return s.answer(c, l, total, f.StartIndex, u, present.Full)
}

// mix liefert bis zu 200 zufällige Lieder aus denselben Genres (MusicManager); ein Lied steht selbst vorn.
func (s *Server) mix(ctx context.Context, i *store.Item, u *store.User) ([]*store.Item, error) {
	f := store.NewQuery(u)
	f.IncludeTypes, f.OrderBy, f.Limit, f.HasLimit = []store.Kind{dto.BaseItemKindAudio}, []store.Order{{By: dto.ItemSortByRandom}}, 200, true
	genres := i.Genres
	switch {
	case i.Kind == dto.BaseItemKindMusicGenre:
		f.GenreIDs = []dto.ID{i.ID}
	case i.Is(dto.BaseItemKindAudio, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist, dto.BaseItemKindPlaylist):
	case folderKind(i):
		k := store.NewQuery(u)
		k.IncludeTypes, k.GroupByKey = []store.Kind{dto.BaseItemKindAudio}, false
		if err := s.scope(ctx, k, i); err != nil {
			return nil, err
		}
		w, err := s.Store.Filters(ctx, k, store.FilterDetails)
		if err != nil {
			return nil, err
		}
		genres = append(w.Genres, genres...)
	default:
		return nil, nil
	}
	if len(genres) > 0 {
		m, err := s.Store.ItemsByNames(ctx, dto.BaseItemKindMusicGenre, genres, store.Load{})
		if err != nil {
			return nil, err
		}
		for _, g := range m {
			f.GenreIDs = append(f.GenreIDs, g.ID)
		}
	}
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	l, _, err := s.Store.Find(ctx, f, loadAll)
	if err == nil && i.Kind == dto.BaseItemKindAudio {
		l = append([]*store.Item{i}, slices.DeleteFunc(l, func(x *store.Item) bool { return x.ID == i.ID })...)
	}
	return l, err
}

func (s *Server) sendMix(c *Ctx, i *store.Item, u *store.User) error {
	l, err := s.mix(c.R.Context(), i, u)
	if err != nil {
		return err
	}
	total := len(l)
	if n := c.Int("limit"); n != nil {
		l = l[:min(max(0, *n), len(l))]
	}
	return s.answer(c, l, total, 0, u, c.options())
}

func (s *Server) getSimilar(c *Ctx) error {
	ctx := c.R.Context()
	i, u, err := s.itemOrRoot(c, false)
	if err != nil {
		return err
	}
	grenze := 50
	if n := c.Int("limit"); n != nil {
		grenze = max(0, *n)
	}
	l, err := s.similar(ctx, i, u, c.IDs("excludeArtistIds"), grenze)
	if err != nil {
		return err
	}
	o := present.Options{Fields: append(Enums[dto.ItemFields](c, "fields"), dto.ItemFieldsProviderIds)}
	return s.answer(c, l, len(l), 0, u, o)
}

const providerTMDb, providerLocal = "TheMovieDb", "Local Genre/Tag"

// similar sind ähnliche Titel aus den eigenen Bibliotheken, je nach Bibliotheksoption zuerst nach Empfehlungen von TMDb.
func (s *Server) similar(ctx context.Context, i *store.Item, u *store.User, ohneKuenstler []dto.ID, grenze int) ([]*store.Item, error) {
	if grenze == 0 {
		return nil, nil
	}
	var fremd []*store.Item
	fremdZuerst := true
	if i.Is(dto.BaseItemKindMovie, dto.BaseItemKindTrailer, dto.BaseItemKindSeries) && s.Library != nil && s.Online != nil {
		if o := s.Library.LibraryOptions(ctx, i); o != nil {
			for _, t := range o.TypeOptions {
				if t.Type == string(i.Kind) && slices.Contains(t.SimilarItemProviders, providerTMDb) {
					folge := t.SimilarItemProviderOrder
					if len(folge) == 0 {
						folge = t.SimilarItemProviders
					}
					a, b := slices.Index(folge, providerTMDb), slices.Index(folge, providerLocal)
					fremdZuerst = b < 0 || a >= 0 && a < b
					var err error
					if fremd, err = s.similarOnline(ctx, i, u, grenze); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	var lokal []*store.Item
	if len(fremd) < grenze || !fremdZuerst {
		var err error
		if lokal, err = s.similarLocal(ctx, i, u, ohneKuenstler, grenze); err != nil {
			return nil, err
		}
	}
	l := append(slices.Clone(fremd), lokal...)
	if !fremdZuerst {
		l = append(slices.Clone(lokal), fremd...)
	}
	ids, keys := map[dto.ID]bool{i.ID: true}, map[string]bool{i.PresentationUniqueKey: true}
	l = slices.DeleteFunc(l, func(x *store.Item) bool {
		doppelt := ids[x.ID] || keys[x.PresentationUniqueKey]
		ids[x.ID], keys[x.PresentationUniqueKey] = true, true
		return doppelt
	})
	return l[:min(grenze, len(l))], nil
}

func (s *Server) similarLocal(ctx context.Context, i *store.Item, u *store.User, ohneKuenstler []dto.ID, grenze int) ([]*store.Item, error) {
	f := store.NewQuery(u)
	f.ExcludeIDs, f.GroupByKey = []dto.ID{i.ID}, false
	switch i.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindTrailer:
		return s.similarMovies(ctx, i, u, grenze)
	case dto.BaseItemKindSeries:
	case dto.BaseItemKindAudio, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist:
		f.ExcludeArtistIDs = ohneKuenstler
	default:
		return nil, nil
	}
	f.IncludeTypes, f.Genres, f.Tags = []store.Kind{i.Kind}, i.Genres, i.Tags
	f.OrderBy, f.Limit, f.HasLimit = []store.Order{{By: dto.ItemSortByRandom}}, grenze, true
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	l, _, err := s.Store.Find(ctx, f, loadAll)
	return l, err
}

// similarMovies ordnet ungesehene Filme danach, wie viele Genres, Schlagworte, Studios und Mitwirkende sie teilen.
func (s *Server) similarMovies(ctx context.Context, i *store.Item, u *store.User, grenze int) ([]*store.Item, error) {
	wertung, err := s.Store.SimilarScores(ctx, i.ID)
	if err != nil || len(wertung) == 0 {
		return nil, err
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.IsMovie, f.GroupByKey = []store.Kind{dto.BaseItemKindMovie}, dto.P(true), false
	if u != nil {
		f.IsPlayed = dto.P(false)
	}
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	// Bei gleicher Punktzahl steht wie beim Original die kleinere ID vorn.
	besser := func(a, b dto.ID) int {
		return cmp.Or(cmp.Compare(wertung[b], wertung[a]), bytes.Compare(a[:], b[:]))
	}
	// Geprüft werden nur die besten Kandidaten: Rechte und Gesehenes für alle Filme zu ermitteln wäre teuer.
	beste := slices.SortedFunc(maps.Keys(wertung), besser)
	f.IDs = beste[:min(len(beste), max(grenze*6, 300))]
	alle, _, err := s.Store.QueryIDs(ctx, f)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(alle, besser)
	l, err := s.Store.Items(ctx, alle[:min(len(alle), grenze*2+10)], loadAll)
	da := map[string]bool{}
	l = slices.DeleteFunc(l, func(x *store.Item) bool {
		doppelt := da[x.PresentationUniqueKey]
		da[x.PresentationUniqueKey] = true
		return doppelt
	})
	return l[:min(grenze, len(l))], err
}

// similarCache merkt sich die Empfehlungen von TMDb.
type similarCache struct {
	mu sync.Mutex
	m  map[dto.ID]similarEntry
}

type similarEntry struct {
	bis time.Time
	l   []string
}

const (
	similarFor = 14 * 24 * time.Hour
	similarMax = 2000
)

func (s *Server) similarOnline(ctx context.Context, i *store.Item, u *store.User, grenze int) ([]*store.Item, error) {
	k := &s.similarSeen
	k.mu.Lock()
	e, ok := k.m[i.ID]
	k.mu.Unlock()
	if !ok || time.Now().After(e.bis) {
		kurz, fertig := context.WithTimeout(ctx, 8*time.Second)
		defer fertig()
		refs, err := s.Online.Similar(kurz, metadata.Lookup{Kind: i.Kind, Name: i.Name, Year: i.ProductionYear, ProviderIDs: i.ProviderIDs}, 200)
		if err != nil {
			s.Log.Warn("Ähnliche Titel nicht abrufbar", "titel", i.Name, "fehler", err)
		}
		e = similarEntry{bis: time.Now().Add(similarFor)}
		if err != nil {
			e.bis = time.Now().Add(10 * time.Minute)
		}
		for _, r := range refs {
			e.l = append(e.l, r.ID)
		}
		k.mu.Lock()
		if k.m == nil || len(k.m) >= similarMax {
			k.m = map[dto.ID]similarEntry{}
		}
		k.m[i.ID] = e
		k.mu.Unlock()
	}
	if len(e.l) == 0 {
		return nil, nil
	}
	f := store.NewQuery(u)
	f.IncludeTypes = []store.Kind{i.Kind}
	platz := map[string]int{}
	for n, id := range e.l {
		platz[id] = n
		f.AnyProvider = append(f.AnyProvider, [2]string{"Tmdb", id})
	}
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	l, _, err := s.Store.Find(ctx, f, loadAll)
	slices.SortStableFunc(l, func(a, b *store.Item) int { return cmp.Compare(platz[a.Provider("Tmdb")], platz[b.Provider("Tmdb")]) })
	return l[:min(grenze, len(l))], err
}

// unseenWith liefert je Person ihre noch nicht gesehenen Filme nach Namen sortiert.
func (s *Server) unseenWith(ctx context.Context, u *store.User, namen, arten []string) (map[string][]dto.ID, error) {
	r, err := s.Store.MoviesByPerson(ctx, namen, arten)
	if err != nil || len(r) == 0 {
		return r, err
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.IsMovie, f.IsPlayed = []store.Kind{dto.BaseItemKindMovie}, dto.P(true), dto.P(false)
	for _, l := range r {
		f.IDs = append(f.IDs, l...)
	}
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	l, _, err := s.Store.QueryIDs(ctx, f)
	platz := make(map[dto.ID]int, len(l))
	for n, id := range l {
		platz[id] = n
	}
	for n, x := range r {
		x = slices.DeleteFunc(x, func(id dto.ID) bool { _, ok := platz[id]; return !ok })
		slices.SortFunc(x, func(a, b dto.ID) int { return platz[a] - platz[b] })
		r[n] = slices.Compact(x)
	}
	return r, err
}

// getRecommendations sind Empfehlungen für Filme: ähnlich wie zuletzt gesehene und gemochte, von denselben Regisseuren und Darstellern.
func (s *Server) getRecommendations(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	eltern, kategorien, grenze := c.ID("parentId"), 5, 8
	if n := c.Int("categoryLimit"); n != nil {
		kategorien = min(max(0, *n), 100)
	}
	if n := c.Int("itemLimit"); n != nil {
		grenze = min(max(0, *n), 1000)
	}
	finde := func(f *store.Query, id dto.ID) ([]*store.Item, error) {
		f.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
		if err := s.scopeID(ctx, f, id); err != nil {
			return nil, err
		}
		l, _, err := s.Store.Find(ctx, f, loadAll)
		return l, err
	}
	zufall := store.Order{By: dto.ItemSortByRandom, Desc: true}
	f := store.NewQuery(u)
	f.IsPlayed, f.OrderBy, f.Limit, f.HasLimit = dto.P(true), []store.Order{{By: dto.ItemSortByDatePlayed, Desc: true}, zufall}, 7, true
	gesehen, err := finde(f, eltern)
	if err != nil {
		return err
	}
	f = store.NewQuery(u)
	f.IsMovie, f.IsFavoriteOrLiked, f.OrderBy, f.Limit, f.HasLimit, f.ExcludeIDs = dto.P(true), dto.P(true), []store.Order{zufall}, 10, true, idsOf(gesehen)
	gemocht, err := finde(f, eltern)
	if err != nil {
		return err
	}
	personen, err := s.Store.People(ctx, idsOf(gesehen[:min(6, len(gesehen))])...)
	if err != nil {
		return err
	}
	namen := func(typen ...dto.PersonKind) (l []string) {
		for _, i := range gesehen[:min(6, len(gesehen))] {
			for _, p := range personen[i.ID] {
				if slices.Contains(typen, p.Type) && !slices.Contains(l, p.Name) {
					l = append(l, p.Name)
				}
			}
		}
		return l
	}
	type quelle func() (*dto.RecommendationDto, error)
	fuelle := func(d dto.RecommendationDto, l []*store.Item) (*dto.RecommendationDto, error) {
		items, err := s.Present.Items(ctx, l, u, present.Options{Fields: Enums[dto.ItemFields](c, "fields")})
		d.Items = items
		return &d, err
	}
	aehnlich := func(l []*store.Item, typ dto.RecommendationType) quelle {
		l = l[:min(kategorien, len(l))]
		return func() (*dto.RecommendationDto, error) {
			for len(l) > 0 {
				i := l[0]
				l = l[1:]
				t, err := s.similarMovies(ctx, i, u, grenze)
				if err != nil {
					return nil, err
				}
				if len(t) > 0 {
					return fuelle(dto.RecommendationDto{BaselineItemName: i.Name, CategoryId: i.ID, RecommendationType: typ}, t)
				}
			}
			return nil, nil
		}
	}
	mit := func(l []string, typ dto.RecommendationType, arten ...string) quelle {
		var filme map[string][]dto.ID // je Person die ungesehenen Filme; für alle auf einmal ermittelt
		return func() (*dto.RecommendationDto, error) {
			if filme == nil && len(l) > 0 && grenze > 0 {
				var err error
				if filme, err = s.unseenWith(ctx, u, l, arten); err != nil {
					return nil, err
				}
			}
			for len(l) > 0 {
				n := l[0]
				l = l[1:]
				t, err := s.Store.Items(ctx, filme[n][:min(grenze, len(filme[n]))], loadAll)
				if err != nil {
					return nil, err
				}
				if len(t) > 0 {
					return fuelle(dto.RecommendationDto{BaselineItemName: n, CategoryId: dto.MD5ID(n), RecommendationType: typ}, t)
				}
			}
			return nil, nil
		}
	}
	a, b := aehnlich(gesehen, dto.RecommendationTypeSimilarToRecentlyPlayed), aehnlich(gemocht, dto.RecommendationTypeSimilarToLikedItem)
	reihe := []quelle{a, a, b, b, mit(namen(dto.PersonKindDirector), dto.RecommendationTypeHasDirectorFromRecentlyPlayed, "Director"),
		mit(namen(dto.PersonKindActor, dto.PersonKindGuestStar), dto.RecommendationTypeHasActorFromRecentlyPlayed)}
	r := dto.List[dto.RecommendationDto]{}
	for leer := false; !leer && len(r) < kategorien; {
		leer = true
		for _, q := range reihe {
			if len(r) >= kategorien {
				break
			}
			d, err := q()
			if err != nil {
				return err
			}
			if d != nil {
				r, leer = append(r, *d), false
			}
		}
	}
	rang := []dto.RecommendationType{dto.RecommendationTypeSimilarToRecentlyPlayed, dto.RecommendationTypeSimilarToLikedItem, dto.RecommendationTypeHasDirectorFromRecentlyPlayed, dto.RecommendationTypeHasActorFromRecentlyPlayed}
	slices.SortStableFunc(r, func(a, b dto.RecommendationDto) int {
		return cmp.Compare(slices.Index(rang, a.RecommendationType), slices.Index(rang, b.RecommendationType))
	})
	return c.JSON(r)
}
