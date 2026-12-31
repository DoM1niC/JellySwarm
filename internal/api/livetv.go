package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Live-TV: Sender, Programm und Aufnahmen (LiveTvController). Zeitpläne stehen in livetv_timers.go, Tuner und Programmquellen in livetv_setup.go,
// die Wiedergabe in livetv_play.go. Internetkanäle (ChannelsController) kamen beim Original aus Plugins und bleiben leer.

func (s *Server) registerLiveTV() {
	for op, h := range map[string]Handler{
		"GetLiveTvInfo": s.liveInfo, "GetGuideInfo": func(c *Ctx) error { return c.JSON(s.LiveTV.GuideInfo()) },
		"GetLiveTvChannels": s.liveChannels, "GetChannel": s.liveItem("channelId", dto.BaseItemKindLiveTvChannel),
		"GetLiveTvPrograms": s.livePrograms, "GetPrograms": s.postedPrograms, "GetRecommendedPrograms": s.recommendedPrograms,
		"GetProgram":    s.liveItem("programId", dto.BaseItemKindLiveTvProgram),
		"GetRecordings": s.getRecordings, "GetRecordingFolders": s.recordingFolders, "GetRecording": s.liveItem("recordingId", ""), "DeleteRecording": s.deleteRecording,

		"GetTimers": s.getTimers, "GetTimer": s.getTimer, "CreateTimer": s.createTimer, "UpdateTimer": s.updateTimer, "CancelTimer": s.cancelTimer,
		"GetSeriesTimers": s.getSeriesTimers, "GetSeriesTimer": s.getSeriesTimer, "CreateSeriesTimer": s.createSeriesTimer, "UpdateSeriesTimer": s.updateSeriesTimer,
		"CancelSeriesTimer": s.cancelSeriesTimer, "GetDefaultTimer": s.defaultTimer,

		"GetTunerHostTypes": func(c *Ctx) error { return c.JSON(s.LiveTV.TunerTypes()) }, "AddTunerHost": s.saveTuner, "DeleteTunerHost": s.deleteTuner,
		"DiscoverTuners": s.discoverTuners, "DiscvoverTuners": s.discoverTuners, "ResetTuner": s.resetTuner,
		"GetDefaultListingProvider": s.defaultListings, "AddListingProvider": s.saveListings, "DeleteListingProvider": s.deleteListings, "GetLineups": s.lineups,
		"GetSchedulesDirectCountries": func(c *Ctx) error { return c.JSON(map[string]any{}) },
		"GetChannelMappingOptions":    s.mappingOptions, "SetChannelMapping": s.setMapping,

		"GetLiveRecordingFile": s.liveRecordingFile, "GetLiveStreamFile": s.liveStreamFile,
	} {
		s.on(op, h)
	}
	for _, op := range []string{"GetRecordingsSeries", "GetRecordingGroups", "GetChannels", "GetLatestChannelItems"} {
		s.on(op, func(c *Ctx) error { // die Angabe eines fremden Benutzers bleibt Administratoren vorbehalten
			if _, err := c.UserFor("userId"); err != nil {
				return err
			}
			return c.JSON(dto.BaseItemDtoQueryResult{})
		})
	}
	unknown := func(c *Ctx) error { c.ID("channelId"); return Bad("Unbekannter Kanal") }
	s.on("GetChannelFeatures", unknown)
	s.on("GetChannelItems", unknown)
	s.on("GetAllChannelFeatures", func(c *Ctx) error { return c.JSON([]dto.ChannelFeatures{}) })
}

// asLiveError übersetzt die Fehler von livetv. Belegte Tuner bekommen statt des 500 des Originals einen eigenen Status, damit ein Client den
// Grund nennen kann.
func asLiveError(err error) error {
	switch {
	case errors.Is(err, livetv.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, livetv.ErrInvalid):
		return Bad(err.Error())
	case errors.Is(err, livetv.ErrUnsupported):
		return &Error{Status: http.StatusNotImplemented, Text: "Dieser Server unterstützt nur XMLTV als Programmquelle."}
	case errors.Is(err, livetv.ErrBusy):
		return &Error{Status: http.StatusConflict, Text: "Alle Tuner sind belegt."}
	}
	return err
}

func liveKind(k store.Kind) bool {
	return k == dto.BaseItemKindLiveTvChannel || k == dto.BaseItemKindLiveTvProgram
}

// liveTvFor meldet, ob u die Ansicht „Live-TV“ bekommt (IsLiveTvEnabled).
func (s *Server) liveTvFor(u *store.User) bool {
	return u != nil && u.Policy.EnableLiveTvAccess && s.LiveTV != nil && s.LiveTV.Enabled()
}

// liveView ist der Ordner über allen Sendern (GetInternalLiveTvFolder).
func (s *Server) liveView(ctx context.Context) (*store.Item, error) {
	name, path := s.text("HeaderLiveTV"), filepath.Join(s.Config.Metadata(), "views", "livetv")
	return s.namedView(ctx, namedView{name: name, sort: name, typ: "livetv", key: path + "_namedview_livetv", path: path})
}

func (s *Server) liveInfo(c *Ctx) error {
	l, err := s.Store.Users(c.R.Context())
	if err != nil {
		return err
	}
	i := dto.LiveTvInfo{IsEnabled: true, Services: dto.List[dto.LiveTvServiceInfo]{{Name: livetv.ServiceName, Status: dto.LiveTvServiceStatusOk}}}
	for _, u := range l {
		if s.liveTvFor(u) {
			i.EnabledUsers = append(i.EnabledUsers, u.ID.String())
		}
	}
	return c.JSON(i)
}

// liveOptions sind die Angaben zum Umfang ohne Felder, die Listen von Sendern und Sendungen nie enthalten (RemoveFields).
func liveOptions(o present.Options) present.Options {
	o.Fields = slices.DeleteFunc(slices.Clone(o.Fields), func(f dto.ItemFields) bool {
		return f == dto.ItemFieldsCanDelete || f == dto.ItemFieldsCanDownload || f == dto.ItemFieldsDisplayPreferencesId || f == dto.ItemFieldsEtag
	})
	return o
}

// liveQuery sucht in allem, was unter der Ansicht „Live-TV“ liegt.
func (s *Server) liveQuery(ctx context.Context, u *store.User, kind store.Kind) (*store.Query, error) {
	v, err := s.liveView(ctx)
	if err != nil {
		return nil, err
	}
	f := store.NewQuery(u)
	f.TopParentIDs, f.IncludeTypes, f.GroupByKey = []dto.ID{v.ID}, []store.Kind{kind}, false
	return f, nil
}

func (s *Server) liveChannels(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f, err := s.liveQuery(ctx, u, dto.BaseItemKindLiveTvChannel)
	if err != nil {
		return err
	}
	c.page(f)
	f.Total, f.IsFavorite, f.IsLiked = true, c.Bool("isFavorite"), c.Bool("isLiked")
	f.IsMovie, f.IsSeries, f.IsNews, f.IsKids, f.IsSports = c.Bool("isMovie"), c.Bool("isSeries"), c.Bool("isNews"), c.Bool("isKids"), c.Bool("isSports")
	if c.BoolOr("enableFavoriteSorting", false) {
		f.OrderBy = append(f.OrderBy, store.Order{By: dto.ItemSortByIsFavoriteOrLiked, Desc: true})
	}
	dir, _ := EnumOf[dto.SortOrder](c, "sortOrder")
	for _, by := range Enums[dto.ItemSortBy](c, "sortBy") {
		f.OrderBy = append(f.OrderBy, store.Order{By: by, Desc: dir == dto.SortOrderDescending})
	}
	f.OrderBy = append(f.OrderBy, store.Order{By: dto.ItemSortBySortName})
	l, total, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	o := liveOptions(c.options())
	o.NoCurrentProgram = !c.BoolOr("addCurrentProgram", true)
	return s.answer(c, l, total, f.StartIndex, u, o)
}

// liveItem liefert einen einzelnen Sender, eine Sendung oder Aufnahme. kind leer nimmt alles.
func (s *Server) liveItem(param string, kind store.Kind) Handler {
	return func(c *Ctx) error {
		u, err := c.UserFor("userId")
		if err != nil {
			return err
		}
		id := c.ID(param)
		if id.IsEmpty() && kind != dto.BaseItemKindLiveTvProgram {
			i, err := s.userRoot(c.R.Context())
			if err != nil {
				return err
			}
			return s.sendItem(c, i, u)
		}
		i, err := s.Item(c.R.Context(), id, u)
		if err != nil {
			return err
		}
		if kind != "" && i.Kind != kind {
			return ErrNotFound
		}
		return s.sendItem(c, i, u)
	}
}

func (s *Server) livePrograms(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	return s.sendPrograms(c, u, &dto.GetProgramsDto{
		ChannelIds: c.IDs("channelIds"), HasAired: c.Bool("hasAired"), IsAiring: c.Bool("isAiring"), EnableTotalRecordCount: c.BoolOr("enableTotalRecordCount", true),
		MinStartDate: c.Time("minStartDate"), MinEndDate: c.Time("minEndDate"), MaxStartDate: c.Time("maxStartDate"), MaxEndDate: c.Time("maxEndDate"),
		StartIndex: c.Int("startIndex"), Limit: c.Int("limit"), SortBy: Enums[dto.ItemSortBy](c, "sortBy"), SortOrder: Enums[dto.SortOrder](c, "sortOrder"),
		IsNews: c.Bool("isNews"), IsMovie: c.Bool("isMovie"), IsSeries: c.Bool("isSeries"), IsKids: c.Bool("isKids"), IsSports: c.Bool("isSports"),
		SeriesTimerId: c.Str("seriesTimerId"), Genres: c.Pipe("genres"), GenreIds: c.IDs("genreIds"), LibrarySeriesId: dto.P(c.ID("librarySeriesId")),
	}, c.options())
}

func (s *Server) postedPrograms(c *Ctx) error {
	var b dto.GetProgramsDto
	if err := c.Body(&b); err != nil {
		return err
	}
	u, err := c.playbackUser(dto.V(b.UserId))
	if err != nil {
		return err
	}
	yes := func(p *bool) bool { return p == nil || *p }
	return s.sendPrograms(c, u, &b, present.Options{Fields: b.Fields, NoImages: !yes(b.EnableImages), NoUserData: !yes(b.EnableUserData), ImageTypeLimit: b.ImageTypeLimit, ImageTypes: b.EnableImageTypes})
}

// sendPrograms ist LiveTvManager.GetPrograms.
func (s *Server) sendPrograms(c *Ctx, u *store.User, b *dto.GetProgramsDto, o present.Options) error {
	ctx := c.R.Context()
	f, err := s.liveQuery(ctx, u, dto.BaseItemKindLiveTvProgram)
	if err != nil {
		return err
	}
	f.StartIndex, f.Total = max(0, dto.V(b.StartIndex)), b.EnableTotalRecordCount
	if b.Limit != nil {
		f.Limit, f.HasLimit = max(0, *b.Limit), true
	}
	f.ChannelIDs, f.HasAired, f.IsAiring, f.Genres, f.GenreIDs = b.ChannelIds, b.HasAired, b.IsAiring, b.Genres, b.GenreIds
	f.MinStartDate, f.MinEndDate, f.MaxStartDate, f.MaxEndDate = dto.V(b.MinStartDate), dto.V(b.MinEndDate), dto.V(b.MaxStartDate), dto.V(b.MaxEndDate)
	f.IsMovie, f.IsSeries, f.IsNews, f.IsKids, f.IsSports = b.IsMovie, b.IsSeries, b.IsNews, b.IsKids, b.IsSports
	if f.OrderBy = orderOf(b.SortBy, b.SortOrder); len(f.OrderBy) == 0 {
		f.OrderBy = []store.Order{{By: dto.ItemSortByStartDate}}
	}
	if id := dto.V(b.LibrarySeriesId); !id.IsEmpty() {
		f.IsSeries = dto.P(true)
		if i, err := s.Item(ctx, id, u); err == nil && i.Kind == dto.BaseItemKindSeries {
			f.Name = i.Name
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	if id := strings.TrimSpace(b.SeriesTimerId); id != "" {
		t, ok := s.LiveTV.SeriesTimer(id)
		if !ok || strings.TrimSpace(t.SeriesID) == "" {
			return c.JSON(dto.BaseItemDtoQueryResult{}) // lieber nichts als alle Sendungen
		}
		f.ExternalSeriesID = t.SeriesID
	}
	l, total, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	return s.answer(c, l, total, f.StartIndex, u, liveOptions(o))
}

// recommendedPrograms sortiert, was gerade läuft, nach Vorliebe (GetRecommendedProgramsInternal). Ohne isAiring=true ist es eine gewöhnliche Abfrage.
func (s *Server) recommendedPrograms(c *Ctx) error {
	ctx := c.R.Context()
	if !c.BoolOr("isAiring", false) {
		return s.livePrograms(c)
	}
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f, err := s.liveQuery(ctx, u, dto.BaseItemKindLiveTvProgram)
	if err != nil {
		return err
	}
	f.IsAiring, f.HasAired, f.GenreIDs, f.OrderBy = dto.P(true), c.Bool("hasAired"), c.IDs("genreIds"), []store.Order{{By: dto.ItemSortByStartDate}}
	f.IsMovie, f.IsSeries, f.IsNews, f.IsKids, f.IsSports = c.Bool("isMovie"), c.Bool("isSeries"), c.Bool("isNews"), c.Bool("isKids"), c.Bool("isSports")
	limit := max(0, dto.V(c.Int("limit")))
	if limit > 0 {
		f.Limit, f.HasLimit = max(limit*4, 200), true
	}
	l, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	score, err := s.recommend(ctx, u, l)
	if err != nil {
		return err
	}
	total := len(l)
	slices.SortStableFunc(l, func(a, b *store.Item) int {
		return cmp.Or(a.StartDate.UTC().Truncate(24*time.Hour).Compare(b.StartDate.UTC().Truncate(24*time.Hour)), score[b.ID]-score[a.ID])
	})
	if limit > 0 {
		l = l[:min(limit, len(l))]
	}
	return s.answer(c, l, total, max(0, dto.V(c.Int("startIndex"))), u, liveOptions(c.options()))
}

// recommend ist GetRecommendationScore für alle Sendungen.
func (s *Server) recommend(ctx context.Context, u *store.User, programs []*store.Item) (map[dto.ID]int, error) {
	r := map[dto.ID]int{}
	seen := map[dto.ID]*store.UserData{}
	if u != nil {
		var ids []dto.ID
		for _, p := range programs {
			if _, ok := seen[p.ChannelID]; !ok {
				seen[p.ChannelID] = nil
				ids = append(ids, p.ChannelID)
			}
		}
		channels, err := s.Store.Items(ctx, ids, store.Load{})
		if err != nil {
			return nil, err
		}
		if seen, err = s.Store.UserDataFor(ctx, u.ID, channels); err != nil {
			return nil, err
		}
	}
	for _, p := range programs {
		n := b2i(slices.Contains(p.Tags, "Live")) + b2i(p.IsSeries && !p.IsRepeat)
		if d := seen[p.ChannelID]; d != nil {
			if d.Likes != nil {
				n += 4*b2i(*d.Likes) - 2
			}
			n += 3*b2i(d.IsFavorite) + d.PlayCount
		}
		r[p.ID] = n
	}
	return r, nil
}

// recordingLibraries sind die Bibliotheken über den Aufnahmeordnern, die u sehen darf (GetRecordingFoldersAsync).
func (s *Server) recordingLibraries(ctx context.Context, u *store.User) ([]*store.Item, error) {
	var places []string
	for _, f := range s.LiveTV.RecordingFolders() {
		places = append(places, f.Locations...)
	}
	l, err := s.libraries(ctx, u, loadAll)
	if err != nil {
		return nil, err
	}
	l = slices.DeleteFunc(l, func(i *store.Item) bool {
		return i.Kind != dto.BaseItemKindCollectionFolder || !slices.ContainsFunc(places, func(p string) bool {
			return slices.ContainsFunc(i.Data.PhysicalLocationsList, func(o string) bool {
				o = filepath.Clean(o)
				return p == o || strings.HasPrefix(p, strings.TrimRight(o, "/")+"/")
			})
		})
	})
	slices.SortStableFunc(l, func(a, b *store.Item) int { return strings.Compare(a.SortName, b.SortName) })
	return l, nil
}

func (s *Server) recordingFolders(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	l, err := s.recordingLibraries(c.R.Context(), u)
	if err != nil {
		return err
	}
	return s.answer(c, l, len(l), 0, u, present.Full)
}

// getRecordings listet die Aufnahmen, die neuesten zuerst (GetEmbyRecordingsAsync). Aufnahmen sind gewöhnliche Videos in den Aufnahmeordnern.
func (s *Server) getRecordings(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	c.page(f)
	nothing := func() error { return c.JSON(result(dto.List[dto.BaseItemDto]{}, 0, f.StartIndex)) }
	if u == nil {
		return nothing()
	}
	folders, err := s.recordingLibraries(ctx, u)
	if err != nil {
		return err
	}
	if len(folders) == 0 {
		return nothing()
	}
	if err := s.scope(ctx, f, folders...); err != nil {
		return err
	}
	f.MediaTypes, f.IsFolder, f.IsVirtual, f.Total = []dto.MediaType{dto.MediaTypeVideo}, dto.P(false), dto.P(false), c.BoolOr("enableTotalRecordCount", true)
	f.OrderBy = []store.Order{{By: dto.ItemSortByDateCreated, Desc: true}}
	for name, kind := range map[string]store.Kind{"isMovie": dto.BaseItemKindMovie, "isSeries": dto.BaseItemKindEpisode} {
		if v := c.Bool(name); v != nil && *v {
			f.IncludeTypes = append(f.IncludeTypes, kind)
		} else if v != nil {
			f.ExcludeTypes = append(f.ExcludeTypes, kind)
		}
	}
	if c.BoolOr("isSports", false) {
		f.Genres = append(f.Genres, "Sports")
	}
	if c.BoolOr("isKids", false) {
		f.Genres = append(f.Genres, "Kids", "Children", "Family")
	}
	o := liveOptions(c.options())
	if !c.BoolOr("isInProgress", false) {
		l, total, err := s.Store.Find(ctx, f, loadAll)
		if err != nil {
			return err
		}
		return s.answer(c, l, total, f.StartIndex, u, o)
	}
	start := f.StartIndex
	f.StartIndex, f.Limit, f.HasLimit, f.Total, f.GroupByKey = 0, 0, false, false, false
	var l []*store.Item
	for _, p := range s.LiveTV.RecordingPaths() {
		g := *f
		g.Path = p
		x, _, err := s.Store.Find(ctx, &g, loadAll)
		if err != nil {
			return err
		}
		l = append(l, x...)
	}
	slices.SortStableFunc(l, func(a, b *store.Item) int { return b.DateCreated.Compare(a.DateCreated.Time) })
	return s.answer(c, l, len(l), start, u, o)
}

// deleteRecording nimmt eine Aufnahme aus der Bibliothek; die Datei bleibt wie im Original liegen. Anders als dort gilt der Weg nur für
// Aufnahmen, sonst könnte jeder mit dem Recht auf Aufnahmen beliebige Titel austragen.
func (s *Server) deleteRecording(c *Ctx) error {
	i, err := c.ItemParam("recordingId")
	if err != nil {
		return err
	}
	inside := func(dir string) bool { return strings.HasPrefix(i.Path, strings.TrimRight(dir, "/")+"/") }
	if i.IsFolder || !slices.ContainsFunc(s.LiveTV.RecordingFolders(), func(f dto.VirtualFolderInfo) bool { return slices.ContainsFunc(f.Locations, inside) }) {
		return ErrNotFound
	}
	if s.LiveTV.Recording(i.Path) != nil {
		return &Error{Status: http.StatusConflict, Text: "Die Aufnahme läuft noch."}
	}
	if err := s.Library.Delete(c.R.Context(), library.DeleteOptions{}, i); err != nil {
		return err
	}
	return c.NoContent()
}
