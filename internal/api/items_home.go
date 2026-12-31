package api

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type presentOptions = present.Options

// Startseite: Ansichten, „Neueste“ und „Weiterschauen“.

func (s *Server) registerHome() {
	s.on("GetUserViews", s.getUserViews)
	s.on("GetGroupingOptions", s.getGroupingOptions)
	s.on("GetLatestMedia", s.getLatest)
	s.on("GetResumeItems", s.getResume)
	s.on("GetMediaFolders", s.getMediaFolders)
}

func (s *Server) getUserViews(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	l, err := s.userViews(c.R.Context(), u, viewOptions{hidden: c.BoolOr("includeHidden", false), local: !c.BoolOr("includeExternalContent", true), preset: c.List("presetViews")})
	if err != nil {
		return err
	}
	if c.R.Header.Get(remote.PeerHeader) != "" {
		l = slices.DeleteFunc(l, isRemote)
	}
	return s.answer(c, l, len(l), 0, u, present.Full)
}

func (s *Server) getGroupingOptions(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	l, err := s.libraries(c.R.Context(), u, store.Load{})
	if err != nil {
		return err
	}
	r := dto.List[dto.SpecialViewOptionDto]{}
	for _, i := range l {
		if i.Kind == dto.BaseItemKindCollectionFolder && groupable(i.Data.CollectionType) {
			r = append(r, dto.SpecialViewOptionDto{Name: i.Name, Id: i.ID.String()})
		}
	}
	slices.SortStableFunc(r, func(a, b dto.SpecialViewOptionDto) int { return strings.Compare(a.Name, b.Name) })
	return c.JSON(r)
}

func (s *Server) getMediaFolders(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	l, err := s.libraries(c.R.Context(), u, loadAll)
	if err != nil {
		return err
	}
	slices.SortStableFunc(l, func(a, b *store.Item) int { return strings.Compare(a.SortName, b.SortName) })
	return s.answer(c, l, len(l), 0, nil, present.Full)
}

// latestTypes sind die Medientypen, die „Neueste“ je Bibliothek zeigt.
func latestTypes(l []*store.Item) (r []dto.MediaType) {
	for _, i := range l {
		if !isLibrary(i) {
			continue
		}
		t := []dto.MediaType{dto.MediaTypeVideo}
		switch collectionTypeOf(i) {
		case "books":
			t = []dto.MediaType{dto.MediaTypeBook, dto.MediaTypeAudio}
		case "music":
			t = []dto.MediaType{dto.MediaTypeAudio}
		case "photos", "homevideos":
			t = []dto.MediaType{dto.MediaTypePhoto, dto.MediaTypeVideo}
		}
		for _, x := range t {
			if !slices.Contains(r, x) {
				r = append(r, x)
			}
		}
	}
	return r
}

func (s *Server) getLatest(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	gruppen := c.BoolOr("groupItems", true)
	grenze := 20
	if n := c.Int("limit"); n != nil {
		grenze = max(1, *n)
	}
	gesehen := c.Bool("isPlayed")
	if gesehen == nil && u.Config.HidePlayedInLatest {
		gesehen = dto.P(false)
	}
	var ordner []*store.Item
	if id := c.ID("parentId"); !id.IsEmpty() {
		i, err := s.Store.Item(ctx, id)
		if err != nil {
			return err
		}
		if i != nil && folderKind(i) {
			if ok, err := s.Store.Visible(ctx, u, i); err != nil {
				return err
			} else if !ok {
				return c.JSON(dto.List[dto.BaseItemDto]{})
			}
			ordner = []*store.Item{i}
			if isLibrary(i) && collectionTypeOf(i) == "music" {
				gesehen = nil
			}
		}
	}
	if ordner == nil {
		if ordner, err = s.latestLibraries(ctx, u); err != nil {
			return err
		}
	}
	if len(ordner) == 0 {
		return c.JSON(dto.List[dto.BaseItemDto]{})
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.IsVirtual, f.IsPlayed = Enums[dto.BaseItemKind](c, "includeItemTypes"), dto.P(false), gesehen
	f.OrderBy = []store.Order{{By: dto.ItemSortByDateCreated, Desc: true}, {By: dto.ItemSortBySortName, Desc: true}, {By: dto.ItemSortByProductionYear, Desc: true}}
	if len(f.IncludeTypes) == 0 {
		var typen []string
		for _, i := range ordner {
			if i.Kind == dto.BaseItemKindUserView && !slices.Contains(typen, i.Data.ViewType) {
				typen = append(typen, i.Data.ViewType)
			}
		}
		if slices.Equal(typen, []string{"movies"}) {
			f.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
		} else if slices.Equal(typen, []string{"tvshows"}) {
			f.IncludeTypes = []store.Kind{dto.BaseItemKindEpisode}
		}
	}
	if len(f.IncludeTypes) == 0 {
		f.IsFolder, f.MediaTypes = dto.P(false), latestTypes(ordner)
		if len(f.MediaTypes) == 0 {
			f.ExcludeTypes = []store.Kind{dto.BaseItemKindPerson, dto.BaseItemKindStudio, dto.BaseItemKindYear, dto.BaseItemKindMusicGenre, dto.BaseItemKindGenre}
		}
	}
	if err := s.scope(ctx, f, ordner...); err != nil {
		return err
	}
	if err := s.restrict(ctx, f); err != nil {
		return err
	}
	typ := ""
	for _, i := range ordner {
		if typ = collectionTypeOf(i); typ != "" {
			break
		}
	}
	var items []*store.Item
	switch {
	case gruppen && typ == "tvshows":
		items, _, err = s.Store.LatestShows(ctx, f, grenze, loadAll)
	case gruppen && typ == "music":
		items, err = s.Store.LatestAlbums(ctx, f, grenze, loadAll)
	case gruppen && typ == "movies":
		items, err = s.Store.LatestMovies(ctx, f, grenze, loadAll)
	case gruppen && typ == "":
		items, err = s.Store.LatestMixed(ctx, f, grenze, loadAll)
	default:
		f.Limit, f.HasLimit = grenze*2, true
		items, _, err = s.Store.Find(ctx, f, loadAll)
	}
	if err != nil {
		return err
	}
	items, zahl, err := s.latestContainers(ctx, items, gruppen, grenze)
	if err != nil {
		return err
	}
	l, err := s.Present.Items(ctx, items, u, c.options())
	if err != nil {
		return err
	}
	for i := range l {
		if n := zahl[l[i].Id]; n > 0 {
			l[i].ChildCount = dto.P(n)
		}
	}
	return c.JSON(l)
}

// latestContainers fasst mehrere neue Folgen einer Serie und die Lieder eines Albums zusammen.
func (s *Server) latestContainers(ctx context.Context, items []*store.Item, gruppen bool, grenze int) ([]*store.Item, map[dto.ID]int, error) {
	type zeile struct {
		item   *store.Item
		ordner dto.ID
		anzahl int
	}
	var l []zeile
	alben := map[dto.ID]dto.ID{}
	platz := map[dto.ID]int{}
	for _, i := range items {
		var ordner dto.ID
		if gruppen && !i.IsFolder {
			var err error
			if ordner, err = s.container(ctx, i, alben); err != nil {
				return nil, nil, err
			}
		}
		if n, ok := platz[ordner]; ok && !ordner.IsEmpty() {
			l[n].anzahl++
		} else {
			platz[ordner] = len(l)
			l = append(l, zeile{i, ordner, 1})
		}
		if len(l) >= grenze {
			break
		}
	}
	var ids []dto.ID
	for _, z := range l {
		if !z.ordner.IsEmpty() {
			ids = append(ids, z.ordner)
		}
	}
	da := map[dto.ID]*store.Item{}
	geladen, err := s.Store.Items(ctx, ids, loadAll)
	for _, i := range geladen {
		da[i.ID] = i
	}
	r, zahl := make([]*store.Item, len(l)), map[dto.ID]int{}
	for n, z := range l {
		r[n] = z.item
		if o := da[z.ordner]; o != nil && (z.anzahl > 1 || o.Kind == dto.BaseItemKindMusicAlbum) {
			r[n], zahl[o.ID] = o, z.anzahl
		}
	}
	return r, zahl, err
}

// container ist LatestItemsIndexContainer: die Serie einer Folge, das Album eines Liedes oder Fotos.
func (s *Server) container(ctx context.Context, i *store.Item, alben map[dto.ID]dto.ID) (dto.ID, error) {
	var ziel store.Kind
	switch {
	case i.Kind == dto.BaseItemKindEpisode:
		return i.SeriesID, nil
	case i.IsAudio():
		ziel = dto.BaseItemKindMusicAlbum
	case i.Kind == dto.BaseItemKindPhoto:
		ziel = dto.BaseItemKindPhotoAlbum
	default:
		return dto.EmptyID, nil
	}
	if id, ok := alben[i.ParentID]; ok {
		return id, nil
	}
	oben, err := s.Store.Ancestors(ctx, i.ParentID, store.Load{})
	if err != nil {
		return dto.EmptyID, err
	}
	var id dto.ID
	for _, o := range oben {
		if o.Kind == ziel {
			id = o.ID
			break
		}
	}
	alben[i.ParentID] = id
	return id, nil
}

func (s *Server) getResume(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	c.page(f)
	f.OrderBy, f.IsResumable, f.IsVirtual, f.IncludeOwned, f.Total = []store.Order{{By: dto.ItemSortByDatePlayed, Desc: true}}, dto.P(true), dto.P(false), true, c.BoolOr("enableTotalRecordCount", true)
	f.IncludeTypes, f.ExcludeTypes, f.MediaTypes, f.Search = Enums[dto.BaseItemKind](c, "includeItemTypes"), Enums[dto.BaseItemKind](c, "excludeItemTypes"), Enums[dto.MediaType](c, "mediaTypes"), c.Str("searchTerm")
	eltern := c.ID("parentId")
	if eltern.IsEmpty() && len(u.Config.LatestItemsExcludes) > 0 {
		l, err := s.latestLibraries(ctx, u)
		if err != nil {
			return err
		}
		if err := s.scope(ctx, f, l...); err != nil {
			return err
		}
	}
	if c.BoolOr("excludeActiveSessions", false) && s.Sessions != nil {
		if f.ExcludeIDs, err = s.playingNow(ctx, u); err != nil {
			return err
		}
	}
	if err := s.scopeID(ctx, f, eltern); err != nil {
		return err
	}
	items, total, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	if !f.Total {
		total = len(items)
	}
	return s.answer(c, items, total, f.StartIndex, u, c.options())
}

// playingNow sind alle Fassungen der Titel, die der Benutzer gerade irgendwo abspielt.
func (s *Server) playingNow(ctx context.Context, u *store.User) (ids []dto.ID, err error) {
	l, err := s.Sessions.Sessions(ctx, session.Filter{})
	if err != nil {
		return nil, err
	}
	for _, x := range l {
		if x.UserId == u.ID && x.NowPlayingItem != nil {
			ids = append(ids, x.NowPlayingItem.Id)
		}
	}
	items, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return nil, err
	}
	v, err := s.Store.Versions(ctx, items)
	for _, l := range v {
		for _, x := range l {
			ids = append(ids, x.Item.ID)
		}
	}
	return ids, cmp.Or(err)
}
