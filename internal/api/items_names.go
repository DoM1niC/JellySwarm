package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Genres, Studios, Künstler, Personen, Jahre und die Werte der Filterauswahl.

const (
	valueArtist = iota
	valueAlbumArtist
	valueGenre
	valueStudio
)

func (s *Server) registerNames() {
	namen := func(art store.Kind, werte ...int) Handler {
		return func(c *Ctx) error { return s.listNames(c, art, werte) }
	}
	s.on("GetGenres", namen(dto.BaseItemKindGenre, valueGenre))
	s.on("GetMusicGenres", namen(dto.BaseItemKindMusicGenre, valueGenre))
	s.on("GetStudios", namen(dto.BaseItemKindStudio, valueStudio))
	s.on("GetArtists", namen(dto.BaseItemKindMusicArtist, valueArtist))
	s.on("GetAlbumArtists", namen(dto.BaseItemKindMusicArtist, valueAlbumArtist))
	name := func(art store.Kind, param string) Handler {
		return func(c *Ctx) error { return s.getNamed(c, art, c.Need(param)) }
	}
	s.on("GetGenre", name(dto.BaseItemKindGenre, "genreName"))
	s.on("GetMusicGenre", name(dto.BaseItemKindMusicGenre, "genreName"))
	s.on("GetStudio", name(dto.BaseItemKindStudio, "name"))
	s.on("GetArtistByName", name(dto.BaseItemKindMusicArtist, "name"))
	s.on("GetPerson", name(dto.BaseItemKindPerson, "name"))
	s.on("GetYear", func(c *Ctx) error {
		n := c.Int("year")
		if n == nil || *n <= 0 {
			return &Error{Status: http.StatusInternalServerError}
		}
		return s.getNamed(c, dto.BaseItemKindYear, strconv.Itoa(*n))
	})
	s.on("GetPersons", s.getPersons)
	s.on("GetYears", s.getYears)
	s.on("GetQueryFiltersLegacy", s.getFiltersLegacy)
	s.on("GetQueryFilters", s.getFilters)
}

func (s *Server) listNames(c *Ctx, art store.Kind, werte []int) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	o := c.options()
	if art != dto.BaseItemKindMusicArtist && art != dto.BaseItemKindStudio {
		o.NoUserData = true
	}
	l, err := s.readFilters(c, u)
	if err != nil {
		return err
	}
	f := l.Query
	// Wer nach Arten fragt, will deren Anzahl. Unsere Oberflächen zeigen sie nicht und bestellen das teure Zählen mit enableItemCounts=false ab.
	if len(f.IncludeTypes) > 0 && !slices.Contains(o.Fields, dto.ItemFieldsItemCounts) && !strings.EqualFold(c.Str("enableItemCounts"), "false") {
		o.Fields = append(o.Fields, dto.ItemFieldsItemCounts)
	}
	f.Search, f.IDs, f.IncludeOwned, f.Total = c.Str("searchTerm"), nil, false, !l.noTotal
	if id := c.ID("parentId"); !id.IsEmpty() {
		ordner, err := c.parent()
		if err != nil {
			return err
		}
		if folderKind(ordner) {
			f.AncestorIDs = []dto.ID{id}
			if t := collectionTypeOf(ordner); art == dto.BaseItemKindGenre && isLibrary(ordner) && (t == "music" || t == "musicvideos") {
				art = dto.BaseItemKindMusicGenre
			}
		} else {
			f.IDs = []dto.ID{id}
		}
	}
	if err := s.restrictNames(ctx, f); err != nil {
		return err
	}
	items, total, err := s.Store.ByName(ctx, f, werte, art, loadAll)
	if err != nil {
		return err
	}
	if l.noTotal {
		total = 0
	}
	k := store.NewQuery(u)
	k.ExcludeTypes, k.MediaTypes, k.AncestorIDs, k.ExcludeIDs, k.IDs, k.TopParentIDs, k.IsPlayed = f.ExcludeTypes, f.MediaTypes, f.AncestorIDs, f.ExcludeIDs, f.IDs, f.TopParentIDs, f.IsPlayed
	o.Counted = k
	return s.answer(c, items, total, f.StartIndex, u, o)
}

// restrictNames beschränkt auf die Bibliotheken des Benutzers, auch wenn schon ein Ordner gewählt ist, sofern er nicht alles sehen darf.
func (s *Server) restrictNames(ctx context.Context, f *store.Query) error {
	if f.User != nil && f.User.Restricted() && len(f.TopParentIDs) == 0 {
		return s.allLibraries(ctx, f)
	}
	return s.restrict(ctx, f)
}

// byName sucht einen Eintrag nach Namen. Fehlt er, entsteht wie im Original einer mit derselben Kennung, aber nur für diese Antwort; ein Abruf ändert die Datenbank nicht.
func (s *Server) byName(ctx context.Context, art store.Kind, name string) (*store.Item, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrNotFound
	}
	if art == dto.BaseItemKindMusicArtist {
		if m, err := s.Store.ArtistsByName(ctx, []string{name}, loadAll); err != nil {
			return nil, err
		} else if i := m[store.CleanValue(name)]; i != nil {
			return i, nil
		}
	}
	versuche := []string{name}
	if strings.Contains(name, "-") && art != dto.BaseItemKindPerson && art != dto.BaseItemKindYear {
		// Adressen ersetzen &, / und ? durch einen Strich.
		for _, x := range []string{"&", "/", "?"} {
			versuche = append(versuche, strings.ReplaceAll(name, "-", x))
		}
	}
	m, err := s.Store.ItemsByNames(ctx, art, versuche, loadAll)
	if err != nil {
		return nil, err
	}
	for _, v := range versuche {
		if i := m[v]; i != nil {
			return i, nil
		}
	}
	id := library.NameID(s.Config, art, name)
	i, err := s.Store.Item(ctx, id)
	if i != nil || err != nil {
		return i, err
	}
	if art == dto.BaseItemKindPerson {
		return nil, ErrNotFound
	}
	i = &store.Item{ID: id, Kind: art, Name: name, Path: library.NamePath(s.Config, art, name), DateCreated: dto.Now(), DateModified: dto.Now(), MediaType: dto.MediaTypeUnknown, PresentationUniqueKey: id.String()}
	i.SortName, i.IsFolder = store.DefaultSortRules.SortNameOf(i), art == dto.BaseItemKindMusicArtist
	if art == dto.BaseItemKindYear {
		n, _ := strconv.Atoi(name)
		i.ProductionYear = &n
	}
	return i, nil
}

func (s *Server) getNamed(c *Ctx, art store.Kind, name string) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	i, err := s.byName(ctx, art, name)
	if err != nil {
		return err
	}
	d, err := s.Present.Item(ctx, i, u, present.Full)
	if err != nil {
		return err
	}
	return c.JSON(d)
}

func (s *Server) getPersons(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f := store.PeopleQuery{User: u, AppearsIn: c.ID("appearsInItemId"), ParentID: c.ID("parentId"), Types: c.List("personTypes"), ExcludeTypes: c.List("excludePersonTypes"), NameContains: c.Str("searchTerm"),
		NameStartsWith: c.Str("nameStartsWith"), NameFrom: c.Str("nameStartsWithOrGreater"), NameLessThan: c.Str("nameLessThan"), IsFavorite: c.Bool("isFavorite"),
		StartIndex: max(0, dto.V(c.Int("startIndex"))), Limit: max(0, dto.V(c.Int("limit")))}
	if f.IsFavorite == nil && slices.Contains(Enums[dto.ItemFilter](c, "filters"), dto.ItemFilterIsFavorite) {
		f.IsFavorite = dto.P(true)
	}
	if u != nil && u.Restricted() { // wer nicht alles sehen darf, sieht nur Personen aus Titeln, die er sehen darf
		f.Access = store.NewQuery(u)
		f.Access.IncludeOwned = true
		if err := s.allLibraries(ctx, f.Access); err != nil {
			return err
		}
	}
	l, total, err := s.Store.FindPeople(ctx, f, loadAll)
	if err != nil {
		return err
	}
	return s.answer(c, l, total, f.StartIndex, u, c.options())
}

func (s *Server) getYears(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	ordner, err := c.parent()
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.ExcludeTypes, f.MediaTypes, f.GroupByKey = Enums[dto.BaseItemKind](c, "includeItemTypes"), Enums[dto.BaseItemKind](c, "excludeItemTypes"), Enums[dto.MediaType](c, "mediaTypes"), false
	switch {
	case !folderKind(ordner):
		f.IDs = []dto.ID{ordner.ID}
	case ordner.Kind == dto.BaseItemKindUserRootFolder:
	case c.BoolOr("recursive", true):
		err = s.scope(ctx, f, ordner)
	case ordner.Kind == dto.BaseItemKindCollectionFolder:
		f.ParentIDs = append([]dto.ID{dto.NewID()}, ordner.Data.PhysicalFolderIds...)
	default:
		f.ParentID = ordner.ID
	}
	if err = cmp.Or(err, s.restrictNames(ctx, f)); err != nil {
		return err
	}
	w, err := s.Store.Filters(ctx, f, store.FilterDetails)
	if err != nil {
		return err
	}
	// Das Original liefert die Jahre ohne sortBy ungeordnet und zählt Titel statt Jahre; hier sind es geordnete Jahre und ihre Anzahl.
	if o := Enums[dto.SortOrder](c, "sortOrder"); len(o) > 0 && o[0] == dto.SortOrderDescending {
		slices.Reverse(w.Years)
	}
	total := len(w.Years)
	seite := store.NewQuery(u)
	c.page(seite)
	jahre := w.Years[min(seite.StartIndex, total):]
	if seite.HasLimit {
		jahre = jahre[:min(seite.Limit, len(jahre))]
	}
	items := make([]*store.Item, len(jahre))
	for n, j := range jahre {
		if items[n], err = s.byName(ctx, dto.BaseItemKindYear, strconv.Itoa(j)); err != nil {
			return err
		}
	}
	return s.answer(c, items, total, seite.StartIndex, u, c.options())
}

func (s *Server) getFiltersLegacy(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	arten := Enums[dto.BaseItemKind](c, "includeItemTypes")
	if len(arten) == 1 && (arten[0] == dto.BaseItemKindTrailer || arten[0] == dto.BaseItemKindProgram) {
		return c.JSON(emptyFilters)
	}
	ordner, err := c.parent()
	if err != nil {
		return err
	}
	if !folderKind(ordner) {
		return c.JSON(emptyFilters)
	}
	f := store.NewQuery(u)
	f.IncludeTypes, f.MediaTypes, f.AncestorIDs, f.GroupByKey = arten, Enums[dto.MediaType](c, "mediaTypes"), []dto.ID{ordner.ID}, false
	if ordner.Kind == dto.BaseItemKindUserRootFolder { // auf der Platte liegen die Titel nicht unter diesem Ordner
		f.AncestorIDs = nil
	}
	if err := s.restrictNames(ctx, f); err != nil {
		return err
	}
	w, err := s.Store.Filters(ctx, f, store.FilterTags|store.FilterDetails)
	if err != nil {
		return err
	}
	return c.JSON(dto.QueryFiltersLegacy{Genres: list(w.Genres), Tags: list(w.Tags), OfficialRatings: list(w.OfficialRatings), Years: list(w.Years)})
}

var emptyFilters = dto.QueryFiltersLegacy{Genres: []string{}, Tags: []string{}, OfficialRatings: []string{}, Years: []int{}}

func list[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func (s *Server) getFilters(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	arten := Enums[dto.BaseItemKind](c, "includeItemTypes")
	var ordner *store.Item
	if id := c.ID("parentId"); !id.IsEmpty() && !(len(arten) == 1 && (arten[0] == dto.BaseItemKindTrailer || arten[0] == dto.BaseItemKindProgram)) {
		if ordner, err = s.Store.Item(ctx, id); err != nil {
			return err
		}
	}
	hat := func(k store.Kind) bool { return slices.Contains(arten, k) }
	frage := func(owned bool) (*store.Query, error) {
		f := store.NewQuery(u)
		f.IncludeTypes, f.IncludeOwned, f.GroupByKey = arten, owned, false
		f.IsAiring, f.IsMovie, f.IsSports, f.IsKids, f.IsNews, f.IsSeries = c.Bool("isAiring"), c.Bool("isMovie"), c.Bool("isSports"), c.Bool("isKids"), c.Bool("isNews"), c.Bool("isSeries")
		if ordner != nil {
			if c.BoolOr("recursive", true) || ordner.Kind == dto.BaseItemKindUserView || isLibrary(ordner) {
				f.AncestorIDs = []dto.ID{ordner.ID}
			} else {
				f.ParentID = ordner.ID
			}
		}
		if owned && (hat(dto.BaseItemKindSeries) || hat(dto.BaseItemKindSeason)) && !hat(dto.BaseItemKindEpisode) { // Tonspuren hängen an den Folgen
			f.IncludeTypes = append(slices.Clone(arten), dto.BaseItemKindEpisode)
		}
		return f, s.restrictNames(ctx, f)
	}
	f, err := frage(false)
	if err != nil {
		return err
	}
	art := dto.BaseItemKindGenre
	if len(arten) == 1 && slices.Contains([]store.Kind{dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo, dto.BaseItemKindMusicArtist, dto.BaseItemKindAudio}, arten[0]) {
		art = dto.BaseItemKindMusicGenre
	}
	genres, _, err := s.Store.ByName(ctx, f, []int{valueGenre}, art, store.Load{})
	if err != nil {
		return err
	}
	w, err := s.Store.Filters(ctx, f, store.FilterTags)
	if err != nil {
		return err
	}
	r := dto.QueryFilters{Genres: []dto.NameGuidPair{}, Tags: list(w.Tags), AudioLanguages: []dto.NameValuePair{}, SubtitleLanguages: []dto.NameValuePair{}}
	for _, g := range genres {
		r.Genres = append(r.Genres, dto.NameGuidPair{Name: g.Name, Id: g.ID})
	}
	if hat(dto.BaseItemKindMovie) || hat(dto.BaseItemKindSeries) || hat(dto.BaseItemKindSeason) || hat(dto.BaseItemKindEpisode) {
		if f, err = frage(true); err != nil {
			return err
		}
		if w, err = s.Store.Filters(ctx, f, store.FilterLanguages); err != nil {
			return err
		}
		r.AudioLanguages, r.SubtitleLanguages = languageNames(w.AudioLanguages), languageNames(w.SubtitleLanguages)
	}
	return c.JSON(r)
}

func languageNames(l []string) []dto.NameValuePair {
	r := make([]dto.NameValuePair, len(l))
	for n, code := range l {
		r[n] = dto.NameValuePair{Name: code, Value: code}
		if k := localize.Culture(code); k != nil {
			r[n].Name = k.DisplayName + " (" + code + ")"
		}
	}
	slices.SortStableFunc(r, func(a, b dto.NameValuePair) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return r
}

// personRefresh: ohne Text oder Bild lohnt nach drei Tagen ein neuer Versuch.
const personRefresh = 3 * 24 * time.Hour
