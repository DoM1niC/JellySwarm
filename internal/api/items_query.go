package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// /Items und die Regeln, was ein Ordner je nach Art enthält (ItemsController, Folder und UserViewBuilder).

// options liest die Angaben zum Umfang der Antwort (DtoOptions samt AddAdditionalDtoOptions).
func (c *Ctx) options() present.Options {
	return present.Options{Fields: Enums[dto.ItemFields](c, "fields"), NoImages: !c.BoolOr("enableImages", true), NoUserData: !c.BoolOr("enableUserData", true),
		ImageTypeLimit: c.Int("imageTypeLimit"), ImageTypes: Enums[dto.ImageType](c, "enableImageTypes")}
}

// orderBy verbindet sortBy und sortOrder (RequestHelpers.GetOrderBy).
func (c *Ctx) orderBy() []store.Order {
	return orderOf(Enums[dto.ItemSortBy](c, "sortBy"), Enums[dto.SortOrder](c, "sortOrder"))
}

func orderOf(by []dto.ItemSortBy, dir []dto.SortOrder) []store.Order {
	l := make([]store.Order, len(by))
	for n, b := range by {
		d := dto.SortOrderAscending
		if n < len(dir) {
			d = dir[n]
		} else if len(dir) > 0 {
			d = dir[0]
		}
		l[n] = store.Order{By: b, Desc: d == dto.SortOrderDescending}
	}
	return l
}

// page liest startIndex und limit.
func (c *Ctx) page(f *store.Query) {
	f.StartIndex = max(0, dto.V(c.Int("startIndex")))
	if n := c.Int("limit"); n != nil {
		f.Limit, f.HasLimit = max(0, *n), true
	}
}

// listing ist eine Abfrage mit Angaben, die nur für die Verteilung auf Ordner zählen.
type listing struct {
	*store.Query
	recursive bool
	collapse  *bool // CollapseBoxSetItems
	direct    bool  // ohne Zusammenklappen (ForceDirect)
	noTotal   bool
}

func (l *listing) clone() *listing {
	f, k := *l.Query, *l
	k.Query = &f
	return &k
}

// filtered ist HasFilters: ob mehr als eine schlichte Auflistung verlangt ist.
func (l *listing) filtered() bool {
	a, f := *l.Query, store.NewQuery(l.User)
	a.StartIndex, a.Limit, a.HasLimit, a.Total, a.OrderBy, a.IncludeOwned, a.IncludeItemsByName, a.IncludeAlternates = 0, 0, false, f.Total, nil, f.IncludeOwned, f.IncludeItemsByName, f.IncludeAlternates
	a.ParentID, a.ParentIDs, a.TopParentIDs, a.GroupByKey, a.CollapseBoxSets, a.CollapseTypes = f.ParentID, nil, nil, f.GroupByKey, false, nil
	a.BlockUnrated = f.BlockUnrated
	return !a.Equal(f)
}

// readFilters liest alle Filter von /Items aus der Anfrage.
func (s *Server) readFilters(c *Ctx, u *store.User) (*listing, error) {
	f := store.NewQuery(u)
	c.page(f)
	f.OrderBy, f.IncludeTypes, f.ExcludeTypes, f.MediaTypes = c.orderBy(), Enums[dto.BaseItemKind](c, "includeItemTypes"), Enums[dto.BaseItemKind](c, "excludeItemTypes"), Enums[dto.MediaType](c, "mediaTypes")
	for name, ziel := range map[string]**bool{
		"isPlayed": &f.IsPlayed, "isFavorite": &f.IsFavorite, "isMissing": &f.IsMissing, "isUnaired": &f.IsUnaired, "hasImdbId": &f.HasImdbID, "hasTmdbId": &f.HasTmdbID, "hasTvdbId": &f.HasTvdbID,
		"isPlaceHolder": &f.IsPlaceHolder, "isLocked": &f.IsLocked, "is3D": &f.Is3D, "isHd": &f.IsHD, "is4K": &f.Is4K, "isMovie": &f.IsMovie, "isSeries": &f.IsSeries, "isNews": &f.IsNews, "isKids": &f.IsKids,
		"isSports": &f.IsSports, "hasOverview": &f.HasOverview, "hasOfficialRating": &f.HasOfficialRating, "hasParentalRating": &f.HasParentalRating, "hasSpecialFeature": &f.HasSpecialFeature,
		"hasSubtitles": &f.HasSubtitles, "hasThemeSong": &f.HasThemeSong, "hasThemeVideo": &f.HasThemeVideo, "hasTrailer": &f.HasTrailer,
	} {
		*ziel = c.Bool(name)
	}
	for name, ziel := range map[string]**int{"minWidth": &f.MinWidth, "minHeight": &f.MinHeight, "maxWidth": &f.MaxWidth, "maxHeight": &f.MaxHeight, "indexNumber": &f.IndexNumber, "parentIndexNumber": &f.ParentIndexNumber} {
		*ziel = c.Int(name)
	}
	for name, ziel := range map[string]*[]dto.ID{"artistIds": &f.ArtistIDs, "albumArtistIds": &f.AlbumArtistIDs, "contributingArtistIds": &f.ContributingArtistIDs, "genreIds": &f.GenreIDs, "studioIds": &f.StudioIDs,
		"personIds": &f.PersonIDs, "excludeItemIds": &f.ExcludeIDs, "excludeArtistIds": &f.ExcludeArtistIDs, "albumIds": &f.AlbumIDs, "ids": &f.IDs} {
		*ziel = c.IDs(name)
	}
	for name, ziel := range map[string]*dto.Time{"minDateLastSaved": &f.MinDateLastSaved, "minPremiereDate": &f.MinPremiereDate, "maxPremiereDate": &f.MaxPremiereDate} {
		*ziel = dto.V(c.Time(name))
	}
	f.NameLessThan, f.NameStartsWith, f.NameStartsWithOrGreater, f.Person = c.Str("nameLessThan"), c.Str("nameStartsWith"), c.Str("nameStartsWithOrGreater"), c.Str("person")
	f.Tags, f.OfficialRatings, f.Genres = c.Pipe("tags"), c.Pipe("officialRatings"), c.Pipe("genres")
	f.PersonTypes, f.Years, f.ImageTypes, f.VideoTypes = c.List("personTypes"), c.Ints("years"), Enums[dto.ImageType](c, "imageTypes"), Enums[dto.VideoType](c, "videoTypes")
	f.AdjacentTo, f.MinCommunityRating, f.MinCriticRating = c.ID("adjacentTo"), c.Float("minCommunityRating"), c.Float("minCriticRating")
	f.AudioLanguages, f.SubtitleLanguages, f.SeriesStatuses = c.List("audioLanguages"), c.List("subtitleLanguages"), Enums[dto.SeriesStatus](c, "seriesStatus")
	if t := c.Time("minDateLastSavedForUser"); t != nil && t.After(f.MinDateLastSaved.Time) {
		f.MinDateLastSaved = *t
	}
	if len(f.SubtitleLanguages) > 0 && f.HasSubtitles != nil {
		if *f.HasSubtitles {
			f.HasSubtitles = nil
		} else {
			f.SubtitleLanguages = nil
		}
	}
	// Auflösung, Sprachen und Untertitel können auch nur an einer weiteren Fassung stimmen.
	f.IncludeOwned = f.HasSubtitles != nil || len(f.SubtitleLanguages) > 0 || len(f.AudioLanguages) > 0 || f.Is3D != nil || f.IsHD != nil || f.Is4K != nil || len(f.VideoTypes) > 0
	if err := applyFilters(f, Enums[dto.ItemFilter](c, "filters")); err != nil {
		return nil, err
	}
	if slices.Contains(Enums[dto.LocationType](c, "excludeLocationTypes"), dto.LocationTypeVirtual) {
		f.IsVirtual = dto.P(false)
	}
	if l := Enums[dto.LocationType](c, "locationTypes"); len(l) > 0 && len(l) < 4 {
		f.IsVirtual = dto.P(slices.Contains(l, dto.LocationTypeVirtual))
	}
	wertung := func(name string) *store.Rating {
		t := strings.TrimSpace(c.Str(name))
		if t == "" {
			return nil
		}
		if w := localize.RatingScore(t, s.Config.Server().MetadataCountryCode); w != nil {
			return &store.Rating{Score: w.Score, Sub: w.SubScore}
		}
		return nil
	}
	f.MinRating = wertung("minOfficialRating")
	if w := wertung("maxOfficialRating"); w != nil && (f.MaxRating == nil || w.Score < f.MaxRating.Score) { // nie über die Altersgrenze des Benutzers hinaus
		f.MaxRating = w
	}
	ctx := c.R.Context()
	namen := func(name string, kind store.Kind, ziel *[]dto.ID) error {
		l := c.Pipe(name)
		if len(l) == 0 {
			return nil
		}
		m, err := s.Store.ItemsByNames(ctx, kind, l, store.Load{})
		*ziel = nil
		for _, n := range l {
			if i := m[n]; i != nil {
				*ziel = append(*ziel, i.ID)
			}
		}
		if len(*ziel) == 0 { // unbekannter Name: keine Treffer statt aller Titel
			*ziel = []dto.ID{dto.NewID()}
		}
		return err
	}
	if err := cmp.Or(namen("artists", dto.BaseItemKindMusicArtist, &f.ArtistIDs), namen("albums", dto.BaseItemKindMusicAlbum, &f.AlbumIDs), namen("studios", dto.BaseItemKindStudio, &f.StudioIDs)); err != nil {
		return nil, err
	}
	return &listing{Query: f, recursive: c.BoolOr("recursive", false), collapse: c.Bool("collapseBoxSetItems"), noTotal: !c.BoolOr("enableTotalRecordCount", true)}, nil
}

// applyFilters überträgt die Kurzfilter wie IsUnplayed; Widersprüche sind ein Fehler.
func applyFilters(f *store.Query, l []dto.ItemFilter) error {
	hat := func(x dto.ItemFilter) bool { return slices.Contains(l, x) }
	if hat(dto.ItemFilterIsFolder) && hat(dto.ItemFilterIsNotFolder) || hat(dto.ItemFilterIsPlayed) && hat(dto.ItemFilterIsUnplayed) || hat(dto.ItemFilterLikes) && hat(dto.ItemFilterDislikes) {
		return Bad("Error processing request.")
	}
	for _, x := range l {
		switch x {
		case dto.ItemFilterIsFolder, dto.ItemFilterIsNotFolder:
			f.IsFolder = dto.P(x == dto.ItemFilterIsFolder)
		case dto.ItemFilterIsPlayed, dto.ItemFilterIsUnplayed:
			f.IsPlayed = dto.P(x == dto.ItemFilterIsPlayed)
		case dto.ItemFilterIsFavorite:
			f.IsFavorite = dto.P(true)
		case dto.ItemFilterIsResumable:
			f.IsResumable = dto.P(true)
		case dto.ItemFilterLikes, dto.ItemFilterDislikes:
			f.IsLiked = dto.P(x == dto.ItemFilterLikes)
		case dto.ItemFilterIsFavoriteOrLikes:
			f.IsFavoriteOrLiked = dto.P(true)
		}
	}
	return nil
}

func result(l dto.List[dto.BaseItemDto], total, start int) dto.BaseItemDtoQueryResult {
	return dto.BaseItemDtoQueryResult{Items: l, TotalRecordCount: total, StartIndex: start}
}

// parent lädt den Ordner aus parentId; ohne Angabe den Ordner über den Bibliotheken. Eine unbekannte ID ist wie im Original ein Fehler 400.
func (c *Ctx) parent() (*store.Item, error) {
	id := c.ID("parentId")
	if id.IsEmpty() {
		return c.S.userRoot(c.R.Context())
	}
	i, err := c.S.Store.Item(c.R.Context(), id)
	if err == nil && i == nil {
		err = Bad("Error processing request.")
	}
	return i, err
}

func (s *Server) getItems(c *Ctx) error { return s.listItems(c, nil) }

func (s *Server) listItems(c *Ctx, arten []store.Kind) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	if u == nil && !c.Auth.IsAPIKey {
		return Bad("userId is required")
	}
	l, err := s.readFilters(c, u)
	if err != nil {
		return err
	}
	if arten != nil {
		l.IncludeTypes = arten
	}
	o := c.options()
	if u != nil && len(u.Policy.AllowedTags) > 0 && !slices.Contains(o.Fields, dto.ItemFieldsTags) {
		o.Fields = append(o.Fields, dto.ItemFieldsTags)
	}
	ordner, err := c.parent()
	if err != nil {
		return err
	}
	wurzel := ordner.Kind == dto.BaseItemKindUserRootFolder
	rekursiv := c.Bool("recursive")
	eltern := c.ID("parentId")
	if len(l.IncludeTypes) == 1 && l.IncludeTypes[0] != ordner.Kind && !ordner.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist) {
		// Sammlungen und Wiedergabelisten liegen in eigenen Bibliotheken: in anderen zählen sie über ihren Inhalt.
		if typ, ok := map[store.Kind]string{dto.BaseItemKindBoxSet: "boxsets", dto.BaseItemKindPlaylist: "playlists"}[l.IncludeTypes[0]]; ok {
			if !eltern.IsEmpty() && !wurzel && collectionTypeOf(ordner) != typ {
				l.LinkedChildAncestorIDs = []dto.ID{eltern}
				if u != nil {
					if ok, err := s.Store.Visible(ctx, u, ordner); err != nil {
						return err
					} else if !ok {
						return &Error{Status: http.StatusUnauthorized, Text: u.Name + " is not permitted to access Library " + ordner.Name + "."}
					}
				}
			}
			if ordner, err = s.userRoot(ctx); err != nil {
				return err
			}
			wurzel, eltern = true, dto.EmptyID
		}
	}
	if !folderKind(ordner) {
		gefragt := ordner
		if u != nil {
			if ok, err := s.Store.Visible(ctx, u, gefragt); err != nil {
				return err
			} else if !ok {
				return &Error{Status: http.StatusUnauthorized, Text: u.Name + " is not permitted to access Library " + gefragt.Name + "."}
			}
		}
		if ordner, err = s.userRoot(ctx); err != nil {
			return err
		}
	}
	bibliothek := isLibrary(ordner)
	switch typ := collectionTypeOf(ordner); {
	case typ == "playlists":
		rekursiv, l.IncludeTypes = dto.P(true), []store.Kind{dto.BaseItemKindPlaylist}
	case bibliothek && len(l.IncludeTypes) == 0 && typ == "boxsets":
		l.IncludeTypes = []store.Kind{dto.BaseItemKindBoxSet}
	}
	if bibliothek && len(l.IncludeTypes) > 0 && rekursiv == nil {
		rekursiv = dto.P(true)
	}
	l.recursive = dto.V(rekursiv)
	if u != nil && ordner.Kind != dto.BaseItemKindUserRootFolder {
		if ok, err := s.Store.Visible(ctx, u, ordner); err != nil {
			return err
		} else if !ok {
			return &Error{Status: http.StatusUnauthorized, Text: u.Name + " is not permitted to access Library " + ordner.Name + "."}
		}
	}
	gewuenscht := len(l.IDs) > 0
	var wertung map[dto.ID]int
	suche := c.Str("searchTerm")
	if strings.TrimSpace(suche) != "" {
		grenze := 100
		if l.HasLimit {
			grenze = l.Limit * 3
		}
		treffer, err := s.search(ctx, u, suche, l.IncludeTypes, l.ExcludeTypes, l.MediaTypes, eltern, grenze)
		if err != nil {
			return err
		}
		if len(treffer) > 0 {
			wertung = map[dto.ID]int{}
			for _, t := range treffer {
				wertung[t.ID] = t.Score
				if !slices.Contains(l.IDs, t.ID) {
					l.IDs = append(l.IDs, t.ID)
				}
			}
			l.StartIndex, l.Limit, l.HasLimit = 0, 0, false
		} else {
			l.Search = suche
		}
	}
	if gewuenscht || strings.TrimSpace(suche) != "" {
		l.collapse = dto.P(false)
	}
	if len(l.OrderBy) == 0 && len(l.ArtistIDs) > 0 && slices.Equal(l.IncludeTypes, []store.Kind{dto.BaseItemKindMusicAlbum}) {
		l.OrderBy = []store.Order{{By: dto.ItemSortByProductionYear, Desc: true}, {By: dto.ItemSortBySortName}}
	}
	start := max(0, dto.V(c.Int("startIndex")))
	var items []*store.Item
	var total int
	if l.recursive || gewuenscht || !wurzel || l.filtered() {
		if items, total, err = s.folderItems(ctx, ordner, l); err != nil {
			return err
		}
	} else {
		if items, err = s.libraries(ctx, u, loadAll); err != nil {
			return err
		}
		total = len(items)
	}
	if wertung != nil {
		slices.SortStableFunc(items, func(a, b *store.Item) int {
			return cmp.Or(cmp.Compare(wertung[b.ID], wertung[a.ID]), strings.Compare(a.SortName, b.SortName))
		})
		items = items[min(start, len(items)):]
		if n := c.Int("limit"); n != nil {
			items = items[:min(max(0, *n), len(items))]
		}
	}
	erg, err := s.Present.Items(ctx, items, u, o)
	if err != nil {
		return err
	}
	return c.JSON(result(erg, total, start))
}

// folderKind meldet Einträge, die andere enthalten.
func folderKind(i *store.Item) bool {
	if i.Kind == dto.BaseItemKindMusicArtist {
		return !i.ParentID.IsEmpty()
	}
	return i.IsFolder || isLibrary(i) || i.Is(dto.BaseItemKindUserRootFolder, dto.BaseItemKindUserView, dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist, dto.BaseItemKindSeries, dto.BaseItemKindSeason)
}

// folderItems ist Folder.GetItems: der Inhalt eines Ordners nach seiner Art, gefiltert, sortiert und auf eine Seite gekürzt.
func (s *Server) folderItems(ctx context.Context, i *store.Item, l *listing) ([]*store.Item, int, error) {
	if len(l.IDs) > 0 {
		return s.byIDs(ctx, l)
	}
	switch i.Kind {
	case dto.BaseItemKindUserRootFolder, dto.BaseItemKindAggregateFolder:
		if l.recursive || l.filtered() {
			return s.query(ctx, nil, l)
		}
		if l.User == nil {
			break
		}
		v, err := s.userViews(ctx, l.User, viewOptions{})
		return page(v, l.Query), len(v), err
	case dto.BaseItemKindUserView:
		return s.viewItems(ctx, i, l)
	case dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder:
		l.TopParentIDs, l.IncludeTypes = []dto.ID{i.ID}, []store.Kind{dto.BaseItemKindPlaylist}
		return s.visibleOnly(ctx, l)
	case dto.BaseItemKindSeries:
		return s.seriesItems(ctx, i, l)
	case dto.BaseItemKindSeason:
		if l.User == nil {
			break
		}
		folgen, err := s.seasonEpisodes(ctx, i, l.User, true)
		if err != nil {
			return nil, 0, err
		}
		return s.fixed(ctx, i, l, idsOf(folgen))
	}
	if l.recursive {
		return s.query(ctx, i, l)
	}
	return s.children(ctx, i, l)
}

func idsOf(l []*store.Item) []dto.ID {
	r := make([]dto.ID, len(l))
	for n, i := range l {
		r[n] = i.ID
	}
	return r
}

func page[T any](l []T, f *store.Query) []T {
	l = l[min(f.StartIndex, len(l)):]
	if f.HasLimit && f.Limit > 0 {
		l = l[:min(f.Limit, len(l))]
	}
	return l
}

// byIDs liefert die Einträge aus ids, ohne Sortierwunsch in der angefragten Reihenfolge. Das Original prüft hier die Freigabe der Bibliotheken nicht; das holen wir nach.
func (s *Server) byIDs(ctx context.Context, l *listing) ([]*store.Item, int, error) {
	f := *l.Query
	f.GroupByKey, f.Total = l.GroupByKey, false
	f.StartIndex, f.Limit, f.HasLimit = 0, 0, false
	if err := s.hidePlaylists(ctx, &f); err != nil {
		return nil, 0, err
	}
	if u := l.User; u != nil && !u.Policy.EnableLiveTvAccess {
		f.IncludeTypes = slices.DeleteFunc(slices.Clone(f.IncludeTypes), liveKind)
		if len(l.IncludeTypes) > 0 && len(f.IncludeTypes) == 0 {
			return nil, 0, nil
		}
		f.ExcludeTypes = append(slices.Clone(f.ExcludeTypes), dto.BaseItemKindLiveTvChannel, dto.BaseItemKindLiveTvProgram)
	}
	ids, _, err := s.Store.QueryIDs(ctx, &f)
	if err != nil {
		return nil, 0, err
	}
	if len(l.OrderBy) == 0 && len(l.IDs) > 1 {
		platz := make(map[dto.ID]int, len(l.IDs))
		for n, id := range l.IDs {
			if _, ok := platz[id]; !ok {
				platz[id] = n
			}
		}
		slices.SortStableFunc(ids, func(a, b dto.ID) int { return cmp.Compare(platz[a], platz[b]) })
	}
	if l.User != nil && l.User.Restricted() {
		alle, err := s.Store.Items(ctx, ids, store.Load{Links: true})
		if err != nil {
			return nil, 0, err
		}
		if alle, err = s.Store.VisibleItems(ctx, l.User, alle); err != nil {
			return nil, 0, err
		}
		ids = idsOf(alle)
	}
	seite := ids[min(l.StartIndex, len(ids)):]
	if l.HasLimit {
		seite = seite[:min(l.Limit, len(seite))]
	}
	items, err := s.Store.Items(ctx, seite, loadAll)
	total := len(ids)
	if l.noTotal {
		total = len(items)
	}
	return items, total, err
}

// query sucht im Ordner i und allem darunter (Folder.QueryRecursive); i nil heißt überall.
func (s *Server) query(ctx context.Context, i *store.Item, l *listing) ([]*store.Item, int, error) {
	s.collapse(i, l)
	if i != nil {
		if err := s.scope(ctx, l.Query, i); err != nil {
			return nil, 0, err
		}
	}
	if len(l.IncludeTypes) > 0 && !slices.ContainsFunc(l.IncludeTypes, func(k store.Kind) bool { return k != dto.BaseItemKindBoxSet && k != dto.BaseItemKindPlaylist }) {
		return s.visibleOnly(ctx, l)
	}
	return s.find(ctx, l)
}

// find führt eine Abfrage im Bereich des Benutzers aus (GetItemsResult).
func (s *Server) find(ctx context.Context, l *listing) ([]*store.Item, int, error) {
	if err := s.restrict(ctx, l.Query); err != nil {
		return nil, 0, err
	}
	if err := s.hidePlaylists(ctx, l.Query); err != nil {
		return nil, 0, err
	}
	l.Total = !l.noTotal
	items, total, err := s.Store.Find(ctx, l.Query, loadAll)
	if l.noTotal {
		total = len(items)
	}
	return items, total, err
}

// hidePlaylists nimmt fremde private Wiedergabelisten aus einer Abfrage. Das Original zeigt ihre Namen in Suche und gemischten Listen.
func (s *Server) hidePlaylists(ctx context.Context, f *store.Query) error {
	const k = dto.BaseItemKindPlaylist
	if f.User == nil || len(f.IncludeTypes) > 0 && !slices.Contains(f.IncludeTypes, k) || slices.Contains(f.ExcludeTypes, k) || f.IsFolder != nil && !*f.IsFolder {
		return nil
	}
	l, err := s.Store.HiddenPlaylists(ctx, f.User)
	f.ExcludeIDs = append(slices.Clone(f.ExcludeIDs), l...)
	return err
}

// visibleOnly prüft Sammlungen und Wiedergabelisten einzeln, weil ihre Freigaben nicht in der Datenbankabfrage stehen.
func (s *Server) visibleOnly(ctx context.Context, l *listing) ([]*store.Item, int, error) {
	if err := s.restrict(ctx, l.Query); err != nil {
		return nil, 0, err
	}
	f := *l.Query
	f.StartIndex, f.Limit, f.HasLimit = 0, 0, false
	alle, _, err := s.Store.Find(ctx, &f, loadAll)
	if err == nil {
		alle, err = s.Store.VisibleItems(ctx, l.User, alle)
	}
	seite := alle[min(l.StartIndex, len(alle)):]
	if l.HasLimit {
		seite = seite[:min(l.Limit, len(seite))]
	}
	total := len(alle)
	if l.noTotal {
		total = 0
	}
	return seite, total, err
}

// children sind die unmittelbaren Kinder eines Ordners samt Verknüpfungen.
func (s *Server) children(ctx context.Context, i *store.Item, l *listing) ([]*store.Item, int, error) {
	if i.Kind == dto.BaseItemKindPlaylist {
		l.IsFolder = dto.P(false)
	}
	if len(i.Links) == 0 {
		l.ParentIDs = []dto.ID{i.ID}
		if i.Kind == dto.BaseItemKindCollectionFolder {
			if l.ParentIDs = i.Data.PhysicalFolderIds; len(l.ParentIDs) == 0 {
				return nil, 0, nil
			}
		}
		s.collapse(i, l)
		l.GroupByKey, l.Total = false, true
		if l.HasLimit && l.Limit == 0 { // im Speicher gefilterte Listen lesen limit=0 als unbegrenzt
			l.HasLimit = false
		}
		return s.Store.Find(ctx, l.Query, loadAll)
	}
	eigene, _, err := s.Store.QueryIDs(ctx, &store.Query{ParentID: i.ID})
	if err != nil {
		return nil, 0, err
	}
	for _, x := range i.Links {
		if !x.ItemID.IsEmpty() && !slices.Contains(eigene, x.ItemID) {
			eigene = append(eigene, x.ItemID)
		}
	}
	if len(eigene) == 0 {
		return nil, 0, nil
	}
	if l.User != nil && l.User.Restricted() {
		if err := s.allLibraries(ctx, l.Query); err != nil {
			return nil, 0, err
		}
	}
	if i.Kind == dto.BaseItemKindBoxSet && len(l.OrderBy) == 0 {
		by, err := dto.ParseEnum[dto.ItemSortBy](i.Data.DisplayOrder)
		if err != nil {
			by = dto.ItemSortByPremiereDate
		}
		if by != dto.ItemSortByDefault {
			l.OrderBy = []store.Order{{By: by}}
		}
	}
	return s.fixed(ctx, i, l, eigene)
}

// fixed filtert eine feststehende Liste; ohne Sortierwunsch bleibt ihre Reihenfolge.
func (s *Server) fixed(ctx context.Context, i *store.Item, l *listing, ids []dto.ID) ([]*store.Item, int, error) {
	if len(ids) == 0 {
		return nil, 0, nil
	}
	s.collapse(i, l)
	f := *l.Query
	f.IDs, f.GroupByKey, f.AdjacentTo = ids, false, dto.EmptyID
	f.StartIndex, f.Limit, f.HasLimit = 0, 0, false
	alle, _, err := s.Store.QueryIDs(ctx, &f)
	if err != nil {
		return nil, 0, err
	}
	if len(l.OrderBy) == 0 {
		slices.SortStableFunc(alle, func(a, b dto.ID) int { return cmp.Compare(slices.Index(ids, a), slices.Index(ids, b)) })
	}
	if !l.AdjacentTo.IsEmpty() {
		alle = adjacent(alle, l.AdjacentTo)
	}
	items, err := s.Store.Items(ctx, page(alle, l.Query), loadAll)
	return items, len(alle), err
}

// adjacent sind ein Eintrag und seine beiden Nachbarn.
func adjacent(l []dto.ID, id dto.ID) []dto.ID {
	n := slices.Index(l, id)
	if n < 0 {
		return nil
	}
	return l[max(n-1, 0):min(n+2, len(l))]
}

// collapse entscheidet, ob Titel durch ihre Sammlung ersetzt werden (CollapseBoxSetItems).
func (s *Server) collapse(i *store.Item, l *listing) {
	if l.direct || i != nil && i.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindSeason, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist) || !collapsible(l.Query) {
		return
	}
	k := s.Config.Server()
	filme, serien := k.EnableGroupingMoviesIntoCollections, k.EnableGroupingShowsIntoCollections
	if l.collapse != nil {
		if !*l.collapse {
			return
		}
	} else {
		hat := func(a store.Kind) bool { return len(l.IncludeTypes) == 0 || slices.Contains(l.IncludeTypes, a) }
		if l.User != nil && !(hat(dto.BaseItemKindMovie) && filme || hat(dto.BaseItemKindSeries) && serien) || !hat(dto.BaseItemKindMovie) && !hat(dto.BaseItemKindSeries) {
			return
		}
	}
	l.CollapseBoxSets, l.CollapseTypes = true, nil
	if filme && !serien {
		l.CollapseTypes = []store.Kind{dto.BaseItemKindMovie}
	} else if serien && !filme {
		l.CollapseTypes = []store.Kind{dto.BaseItemKindSeries}
	}
}

// collapsible ist AllowBoxSetCollapsing: bei gezielten Filtern bleiben die Titel einzeln.
func collapsible(f *store.Query) bool {
	for _, b := range []*bool{f.IsFavorite, f.IsFavoriteOrLiked, f.IsLiked, f.IsPlayed, f.IsResumable, f.IsFolder, f.HasImdbID, f.HasOfficialRating, f.HasOverview, f.HasParentalRating, f.HasSpecialFeature,
		f.HasSubtitles, f.HasThemeSong, f.HasThemeVideo, f.HasTmdbID, f.HasTrailer, f.Is3D, f.Is4K, f.IsHD, f.IsLocked, f.IsPlaceHolder} {
		if b != nil {
			return false
		}
	}
	for _, n := range []int{len(f.Genres), len(f.GenreIDs), len(f.ImageTypes), len(strings.TrimSpace(f.Person)), len(f.PersonIDs), len(f.IDs), len(f.StudioIDs), len(f.VideoTypes), len(f.Years), len(f.Tags), len(f.OfficialRatings)} {
		if n > 0 {
			return false
		}
	}
	return f.MinIndexNumber == nil && !slices.ContainsFunc(f.OrderBy, func(o store.Order) bool {
		return o.By == dto.ItemSortByCommunityRating || o.By == dto.ItemSortByCriticRating || o.By == dto.ItemSortByRuntime
	})
}

// subViews sind die Unteransichten der zusammengefassten Ansichten „Filme“ und „Serien“.
var subViews = map[string][][2]string{
	"movies": {{"movieresume", "HeaderContinueWatching"}, {"movielatest", "Latest"}, {"moviemovies", "Movies"}, {"moviecollection", "Collections"}, {"moviefavorites", "Favorites"}, {"moviegenres", "Genres"}},
	"tvshows": {{"tvresume", "HeaderContinueWatching"}, {"tvnextup", "HeaderNextUp"}, {"tvlatest", "Latest"}, {"tvshowseries", "Shows"}, {"tvfavoriteseries", "HeaderFavoriteShows"},
		{"tvfavoriteepisodes", "HeaderFavoriteEpisodes"}, {"tvgenres", "Genres"}},
}

// viewItems ist der Inhalt einer Ansicht (UserViewBuilder.GetUserItems).
func (s *Server) viewItems(ctx context.Context, v *store.Item, l *listing) ([]*store.Item, int, error) {
	oben := v
	for _, id := range []dto.ID{v.Data.DisplayParentId, v.ParentID} {
		if !id.IsEmpty() {
			p, err := s.Store.Item(ctx, id)
			if err != nil {
				return nil, 0, err
			}
			if p != nil {
				oben = p
			}
			break
		}
	}
	suche := func(arten ...store.Kind) ([]*store.Item, int, error) {
		l.IncludeTypes, l.recursive = arten, true
		if err := s.scope(ctx, l.Query, oben); err != nil {
			return nil, 0, err
		}
		return s.find(ctx, l)
	}
	neueste := func(by dto.ItemSortBy, art store.Kind) ([]*store.Item, int, error) {
		l.OrderBy = []store.Order{{By: by, Desc: true}, {By: dto.ItemSortBySortName, Desc: true}}
		l.StartIndex, l.Limit, l.HasLimit, l.noTotal = 0, 50, true, true
		return suche(art)
	}
	ja := dto.P(true)
	switch typ := v.Data.ViewType; typ {
	case "folders":
		b, err := s.libraries(ctx, l.User, store.Load{})
		if err != nil {
			return nil, 0, err
		}
		return s.fixed(ctx, v, l, idsOf(b))
	case "livetv":
		if l.recursive || len(l.IncludeTypes) > 0 {
			return s.query(ctx, v, l)
		}
		return suche(dto.BaseItemKindLiveTvChannel)
	case "books":
		return suche(dto.BaseItemKindBook, dto.BaseItemKindAudioBook)
	case "movies", "tvshows":
		if l.recursive {
			if len(l.IncludeTypes) == 0 {
				l.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
				if typ == "tvshows" {
					l.IncludeTypes = []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode}
				}
			}
			return s.query(ctx, oben, l)
		}
		var ids []dto.ID
		for n, x := range subViews[typ] {
			u, err := s.subView(ctx, oben, x[0], s.text(x[1]), string(rune('0'+n)))
			if err != nil {
				return nil, 0, err
			}
			ids = append(ids, u.ID)
		}
		return s.fixed(ctx, v, l, ids)
	case "tvshowseries":
		return suche(dto.BaseItemKindSeries)
	case "moviemovies":
		return suche(dto.BaseItemKindMovie)
	case "moviecollection":
		l.IncludeTypes, l.recursive = []store.Kind{dto.BaseItemKindBoxSet}, true
		return s.visibleOnly(ctx, l)
	case "moviefavorites", "tvfavoriteseries", "tvfavoriteepisodes":
		l.IsFavorite = ja
		return suche(map[string]store.Kind{"moviefavorites": dto.BaseItemKindMovie, "tvfavoriteseries": dto.BaseItemKindSeries, "tvfavoriteepisodes": dto.BaseItemKindEpisode}[typ])
	case "movielatest":
		return neueste(dto.ItemSortByDateCreated, dto.BaseItemKindMovie)
	case "tvlatest":
		l.IsVirtual = dto.P(false)
		return neueste(dto.ItemSortByDateCreated, dto.BaseItemKindEpisode)
	case "movieresume":
		l.IsResumable = ja
		return neueste(dto.ItemSortByDatePlayed, dto.BaseItemKindMovie)
	case "tvresume":
		l.IsResumable = ja
		return neueste(dto.ItemSortByDatePlayed, dto.BaseItemKindEpisode)
	case "tvnextup":
		var ordner []*store.Item
		if oben.Kind != dto.BaseItemKindUserView {
			ordner = []*store.Item{oben}
		} else if b, err := s.libraries(ctx, l.User, loadAll); err != nil {
			return nil, 0, err
		} else {
			for _, x := range b {
				if grouped(l.User, x) && x.Data.CollectionType == "tvshows" {
					ordner = append(ordner, x)
				}
			}
		}
		folgen, err := s.nextUp(ctx, nextUpQuery{user: l.User, parents: ordner})
		return page(folgen, l.Query), len(folgen), err
	case "moviegenres", "tvgenres":
		f := store.NewQuery(l.User)
		f.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
		if typ == "tvgenres" {
			f.IncludeTypes = []store.Kind{dto.BaseItemKindSeries}
		}
		if err := s.scope(ctx, f, oben); err != nil {
			return nil, 0, err
		}
		if err := s.restrict(ctx, f); err != nil {
			return nil, 0, err
		}
		genres, _, err := s.Store.ByName(ctx, f, []int{2}, dto.BaseItemKindGenre, loadAll)
		return page(genres, l.Query), len(genres), err
	}
	if oben.Kind != dto.BaseItemKindUserView {
		return s.folderItems(ctx, oben, l)
	}
	// Ansicht ohne eigenen Ordner: die zusammengefassten Bibliotheken
	b, err := s.libraries(ctx, l.User, store.Load{})
	if err != nil {
		return nil, 0, err
	}
	for _, x := range b {
		if grouped(l.User, x) && groupable(collectionTypeOf(x)) {
			l.ParentIDs = append(l.ParentIDs, x.Data.PhysicalFolderIds...)
		}
	}
	if len(l.ParentIDs) == 0 {
		return nil, 0, nil
	}
	l.GroupByKey, l.Total = false, true
	return s.Store.Find(ctx, l.Query, loadAll)
}

// search sucht nach Namen in den Bibliotheken des Benutzers.
func (s *Server) search(ctx context.Context, u *store.User, text string, arten, ohne []store.Kind, medien []dto.MediaType, eltern dto.ID, grenze int) ([]store.Scored, error) {
	f := store.NewQuery(u)
	f.IncludeTypes, f.ExcludeTypes, f.MediaTypes, f.IncludeItemsByName = arten, ohne, medien, eltern.IsEmpty()
	if u != nil {
		if err := s.allLibraries(ctx, f); err != nil {
			return nil, err
		}
	}
	return s.Store.Search(ctx, f, text, eltern, grenze)
}
