package api

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Metadaten von Hand ändern (ItemUpdateController).

func (s *Server) registerEditItems() {
	s.on("UpdateItem", s.updateItem)
	s.on("GetMetadataEditorInfo", s.metadataEditor)
	s.on("UpdateItemContentType", s.setContentType)
	s.on("GetExternalIdInfos", func(c *Ctx) error {
		i, err := c.ItemParam("itemId")
		if err != nil {
			return err
		}
		return c.JSON(externalIDs(i))
	})
}

func (s *Server) updateItem(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	var r dto.BaseItemDto
	if err := c.Body(&r); err != nil {
		return err
	}
	if r.Status != "" {
		if _, err := dto.ParseEnum[dto.SeriesStatus](r.Status); err != nil && i.Kind == dto.BaseItemKindSeries {
			return badField("Status", "The value '"+r.Status+"' is not valid.")
		}
	}
	ctx := context.WithoutCancel(c.R.Context()) // die Änderung zieht sich durch Staffeln und Folgen
	if r.People != nil {
		people := make([]store.Person, 0, len(r.People))
		for _, p := range r.People {
			people = append(people, store.Person{Name: p.Name, Role: p.Role, Type: p.Type})
		}
		if err := s.Library.SetPeople(ctx, i, people); err != nil {
			return err
		}
	}
	var before store.Item
	i, err = s.Library.Edit(ctx, i.ID, event.ReasonEdit, func(i *store.Item) error {
		before = *i
		applyEdit(i, &r)
		return nil
	})
	if err != nil {
		return err
	}
	if i == nil {
		return ErrNotFound
	}
	if err := s.spreadEdit(ctx, &before, i, r.Tags != nil); err != nil {
		return err
	}
	if i.Kind == dto.BaseItemKindSeries && !strings.EqualFold(before.Data.DisplayOrder, i.Data.DisplayOrder) {
		s.Library.QueueRefresh(i.ID, library.RefreshOptions{Metadata: modeFull, Images: modeFull, ReplaceAllMetadata: true, Recursive: true})
	}
	return c.NoContent()
}

func distinct(l []string) []string {
	r := []string{}
	for _, t := range l {
		if !slices.ContainsFunc(r, func(x string) bool { return strings.EqualFold(x, t) }) {
			r = append(r, t)
		}
	}
	return r
}

func pairNames(l []dto.NameGuidPair) []string {
	r := make([]string, 0, len(l))
	for _, p := range l {
		if n := strings.TrimSpace(p.Name); n != "" {
			r = append(r, n)
		}
	}
	return distinct(r)
}

// applyEdit überträgt die Angaben aus der Oberfläche (UpdateItem). Listen, die fehlen, bleiben unverändert; alles andere gilt als gelöscht.
func applyEdit(i *store.Item, r *dto.BaseItemDto) {
	utc := func(t *dto.Time) dto.Time {
		if t == nil {
			return dto.Time{}
		}
		return *t
	}
	if strings.TrimSpace(r.Name) != "" { // ohne Namen wäre der Eintrag nicht mehr auffindbar
		i.Name = r.Name
	}
	i.ForcedSortName = r.ForcedSortName
	i.OriginalTitle, i.OriginalLanguage = strings.TrimSpace(r.OriginalTitle), strings.TrimSpace(r.OriginalLanguage)
	i.CriticRating, i.CommunityRating = r.CriticRating, r.CommunityRating
	i.IndexNumber, i.ParentIndexNumber = r.IndexNumber, r.ParentIndexNumber
	i.Overview = r.Overview
	if r.Genres != nil {
		i.Genres = distinct(r.Genres)
	}
	if i.Kind == dto.BaseItemKindEpisode {
		i.Data.AirsAfterSeasonNumber, i.Data.AirsBeforeEpisodeNumber, i.Data.AirsBeforeSeasonNumber = r.AirsAfterSeasonNumber, r.AirsBeforeEpisodeNumber, r.AirsBeforeSeasonNumber
	}
	if r.Taglines != nil {
		i.Tagline = ""
		if len(r.Taglines) > 0 {
			i.Tagline = r.Taglines[0]
		}
	}
	if r.Studios != nil {
		i.Studios = pairNames(r.Studios)
	}
	if r.DateCreated != nil {
		i.DateCreated = *r.DateCreated
	}
	if r.SeriesName != "" && i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason, dto.BaseItemKindBook, dto.BaseItemKindAudioBook) {
		i.SeriesName = r.SeriesName
	}
	i.EndDate, i.PremiereDate, i.ProductionYear = utc(r.EndDate), utc(r.PremiereDate), r.ProductionYear
	i.OfficialRating, i.CustomRating = strings.TrimSpace(r.OfficialRating), r.CustomRating
	if r.Tags != nil {
		tags := make([]string, 0, len(r.Tags))
		for _, t := range r.Tags {
			tags = append(tags, strings.TrimSpace(t))
		}
		i.Tags = distinct(tags)
	}
	if r.ProductionLocations != nil {
		i.ProductionLocations = distinct(r.ProductionLocations)
	}
	i.PreferredMetadataCountryCode, i.PreferredMetadataLanguage = r.PreferredMetadataCountryCode, r.PreferredMetadataLanguage
	if i.Is(dto.BaseItemKindSeries, dto.BaseItemKindBoxSet) {
		i.Data.DisplayOrder = r.DisplayOrder
	}
	if i.IsVideo() {
		i.Data.AspectRatio, i.Data.Video3DFormat = r.AspectRatio, dto.V(r.Video3DFormat)
	}
	i.IsLocked = dto.V(r.LockData)
	if r.LockedFields != nil {
		i.LockedFields = r.LockedFields
	}
	if r.ProviderIds != nil {
		i.ProviderIDs = map[string]string{}
		for k, v := range r.ProviderIds {
			if k = strings.TrimSpace(k); k != "" && strings.TrimSpace(v) != "" {
				i.ProviderIDs[k] = strings.TrimSpace(v)
			}
		}
	}
	music := i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo)
	if r.AlbumArtists != nil && music && i.Kind != dto.BaseItemKindMusicVideo {
		i.AlbumArtists = pairNames(r.AlbumArtists)
	}
	if r.ArtistItems != nil && music {
		i.Artists = pairNames(r.ArtistItems)
	}
	if i.IsAudio() || i.Kind == dto.BaseItemKindMusicVideo {
		i.Album = r.Album
	}
	if i.Kind == dto.BaseItemKindSeries {
		i.RunTimeTicks = r.RunTimeTicks // bei Medien kommt die Dauer aus der Datei
		i.Data.Status, _ = dto.ParseEnum[dto.SeriesStatus](r.Status)
		if r.AirDays != nil {
			i.Data.AirDays, i.Data.AirTime = []string{}, r.AirTime
			for _, d := range r.AirDays {
				i.Data.AirDays = append(i.Data.AirDays, string(d))
			}
		}
	}
}

// followed ist die Einstufung eines Eintrags, wenn sich die darüber ändert: Wer eine eigene hat, behält sie (GetPropagatedRating).
func followed(own, before, now string) string {
	if strings.EqualFold(before, now) || own != "" && !strings.EqualFold(own, before) {
		return own
	}
	return now
}

// spreadEdit gibt Einstufung, Schlagworte und Namen an Staffeln, Folgen und Titel weiter, dazu die Sperre an alles darunter.
func (s *Server) spreadEdit(ctx context.Context, before, now *store.Item, tagged bool) error {
	locked := before.IsLocked != now.IsLocked && now.IsFolder
	kinds := map[store.Kind][]store.Kind{
		dto.BaseItemKindSeries:     {dto.BaseItemKindSeason, dto.BaseItemKindEpisode},
		dto.BaseItemKindSeason:     {dto.BaseItemKindEpisode},
		dto.BaseItemKindMusicAlbum: {dto.BaseItemKindAudio},
	}[now.Kind]
	if len(kinds) == 0 && !locked {
		return nil
	}
	if locked {
		kinds = nil // alle Arten
	}
	l, err := s.Store.Descendants(ctx, now.ID, store.Load{}, kinds...)
	if err != nil {
		return err
	}
	slices.SortStableFunc(l, func(a, b *store.Item) int { // Staffeln vor ihren Folgen
		return cmp.Compare(b2i(a.Kind != dto.BaseItemKindSeason), b2i(b.Kind != dto.BaseItemKindSeason))
	})
	var added, removed []string
	if tagged {
		added = slices.DeleteFunc(slices.Clone(now.Tags), func(t string) bool { return slices.Contains(before.Tags, t) })
		removed = slices.DeleteFunc(slices.Clone(before.Tags), func(t string) bool { return slices.Contains(now.Tags, t) })
	}
	type rating struct{ official, custom string }
	type change struct{ before, now rating }
	top := change{rating{before.OfficialRating, before.CustomRating}, rating{now.OfficialRating, now.CustomRating}}
	seasons := map[dto.ID]change{}
	ids := make([]dto.ID, len(l))
	for n, i := range l {
		ids[n] = i.ID
	}
	return s.Library.EditAll(ctx, ids, event.ReasonEdit, func(i *store.Item) (bool, error) {
		old := *i
		if locked {
			i.IsLocked = now.IsLocked
		}
		if now.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindMusicAlbum) && i.Is(dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindAudio) {
			by := top
			if x, ok := seasons[i.SeasonID]; ok && i.Kind == dto.BaseItemKindEpisode {
				by = x
			}
			if !slices.Contains(i.LockedFields, dto.MetadataFieldOfficialRating) {
				i.OfficialRating = followed(i.OfficialRating, by.before.official, by.now.official)
			}
			i.CustomRating = followed(i.CustomRating, by.before.custom, by.now.custom)
			if !slices.Contains(i.LockedFields, dto.MetadataFieldTags) && len(added)+len(removed) > 0 {
				i.Tags = distinct(slices.DeleteFunc(append(slices.Clone(i.Tags), added...), func(t string) bool { return slices.Contains(removed, t) }))
			}
			switch {
			case now.Kind == dto.BaseItemKindSeries:
				i.SeriesName = now.Name
			case now.Kind == dto.BaseItemKindSeason:
				i.SeasonName = now.Name
			}
			if i.Kind == dto.BaseItemKindSeason {
				seasons[i.ID] = change{rating{old.OfficialRating, old.CustomRating}, rating{i.OfficialRating, i.CustomRating}}
			}
		}
		return old.IsLocked != i.IsLocked || old.OfficialRating != i.OfficialRating || old.CustomRating != i.CustomRating || !slices.Equal(old.Tags, i.Tags) ||
			old.SeriesName != i.SeriesName || old.SeasonName != i.SeasonName, nil
	})
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

type externalID struct {
	name, key string
	typ       dto.ExternalIdMediaType
	kinds     []store.Kind
}

// externalIDTable sind die Kennungen, die sich je Art eintragen lassen (IExternalId), nach Anbieter geordnet wie im Original.
var externalIDTable = []externalID{
	{"AniList", "AniList", "", []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindMovie}},
	{"Comic Vine", "ComicVine", "", []store.Kind{dto.BaseItemKindBook}},
	{"Comic Vine", "ComicVine", dto.ExternalIdMediaTypePerson, []store.Kind{dto.BaseItemKindPerson}},
	{"Google Books", "GoogleBooks", "", []store.Kind{dto.BaseItemKindBook}},
	{"IMDb", "Imdb", "", []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindMusicVideo, dto.BaseItemKindSeries, dto.BaseItemKindEpisode, dto.BaseItemKindTrailer}},
	{"IMDb", "Imdb", dto.ExternalIdMediaTypePerson, []store.Kind{dto.BaseItemKindPerson}},
	{"IMVDb", "IMVDb", "", []store.Kind{dto.BaseItemKindMusicVideo}},
	{"ISBN", "ISBN", "", []store.Kind{dto.BaseItemKindBook}},
	{"MusicBrainz", "MusicBrainzAlbumArtist", dto.ExternalIdMediaTypeAlbumArtist, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}},
	{"MusicBrainz", "MusicBrainzAlbum", dto.ExternalIdMediaTypeAlbum, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicAlbum}},
	{"MusicBrainz", "MusicBrainzArtist", dto.ExternalIdMediaTypeArtist, []store.Kind{dto.BaseItemKindMusicArtist}},
	{"MusicBrainz", "MusicBrainzArtist", dto.ExternalIdMediaTypeOtherArtist, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicAlbum}},
	{"MusicBrainz", "MusicBrainzRecording", dto.ExternalIdMediaTypeRecording, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}},
	{"MusicBrainz", "MusicBrainzReleaseGroup", dto.ExternalIdMediaTypeReleaseGroup, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicAlbum}},
	{"MusicBrainz", "MusicBrainzTrack", dto.ExternalIdMediaTypeTrack, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}},
	{"TheAudioDb", "AudioDbAlbum", "", []store.Kind{dto.BaseItemKindMusicAlbum}},
	{"TheAudioDb", "AudioDbAlbum", dto.ExternalIdMediaTypeAlbum, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}},
	{"TheAudioDb", "AudioDbArtist", dto.ExternalIdMediaTypeArtist, []store.Kind{dto.BaseItemKindMusicArtist}},
	{"TheAudioDb", "AudioDbArtist", dto.ExternalIdMediaTypeOtherArtist, []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicAlbum}},
	{"TheMovieDb", "Tmdb", dto.ExternalIdMediaTypeSeries, []store.Kind{dto.BaseItemKindSeries}},
	{"TheMovieDb", "Tmdb", dto.ExternalIdMediaTypeSeason, []store.Kind{dto.BaseItemKindSeason}},
	{"TheMovieDb", "Tmdb", dto.ExternalIdMediaTypeEpisode, []store.Kind{dto.BaseItemKindEpisode}},
	{"TheMovieDb", "Tmdb", dto.ExternalIdMediaTypePerson, []store.Kind{dto.BaseItemKindPerson}},
	{"TheMovieDb", "Tmdb", dto.ExternalIdMediaTypeMovie, []store.Kind{dto.BaseItemKindMovie}},
	{"TheMovieDb", "TmdbCollection", dto.ExternalIdMediaTypeBoxSet, []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindMusicVideo, dto.BaseItemKindTrailer}},
	{"TheTVDB", "Tvdb", "", []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindMovie}},
	{"TVmaze", "TvMaze", "", []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindEpisode}},
	{"Zap2It", "Zap2It", "", []store.Kind{dto.BaseItemKindSeries}},
}

func externalIDs(i *store.Item) []dto.ExternalIdInfo {
	l := []dto.ExternalIdInfo{}
	for _, x := range externalIDTable {
		if slices.Contains(x.kinds, i.Kind) {
			e := dto.ExternalIdInfo{Name: x.name, Key: x.key}
			if x.typ != "" {
				e.Type = dto.P(x.typ)
			}
			l = append(l, e)
		}
	}
	return l
}

func (s *Server) metadataEditor(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	k := s.Config.Server()
	r := dto.MetadataEditorInfo{ParentalRatingOptions: localize.ParentalRatings(k.MetadataCountryCode), ExternalIdInfos: externalIDs(i), Countries: localize.Countries()}
	seen := map[string]bool{}
	for _, l := range localize.Cultures() {
		if n := strings.ToLower(l.DisplayName); !seen[n] {
			seen[n] = true
			r.Cultures = append(r.Cultures, l)
		}
	}
	order := collate.New(language.Und)
	slices.SortStableFunc(r.Cultures, func(a, b dto.CultureDto) int { return order.CompareString(a.DisplayName, b.DisplayName) })
	if err := s.contentTypes(c.R.Context(), i, &r); err != nil {
		return err
	}
	return c.JSON(r)
}

// contentTypes füllt die Auswahl der Inhaltsart. Sie steht nur Ordnern offen, deren Bibliothek keine hat.
func (s *Server) contentTypes(ctx context.Context, i *store.Item, r *dto.MetadataEditorInfo) error {
	byName := i.Is(dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindStudio, dto.BaseItemKindPerson, dto.BaseItemKindYear, dto.BaseItemKindMusicArtist)
	if i.IsVirtualItem || byName || !i.ChannelID.IsEmpty() || i.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserView, dto.BaseItemKindAggregateFolder,
		dto.BaseItemKindUserRootFolder, dto.BaseItemKindLiveTvChannel, dto.BaseItemKindLiveTvProgram) {
		return nil
	}
	own := s.configuredType(local.ContainingFolder(i))
	inherited, err := s.inheritedType(ctx, i)
	if err != nil {
		return err
	}
	if inherited != nil && own == nil {
		return nil
	}
	r.ContentType = own
	narrow := inherited == nil || *inherited == dto.CollectionTypeTvshows || *inherited == dto.CollectionTypeMovies
	lang := s.Config.Server().UICulture
	for _, o := range [][2]string{{"Inherit", ""}, {"Movies", "movies"}, {"Music", "music"}, {"Shows", "tvshows"}, {"HomeVideos", "homevideos"}, {"MusicVideos", "musicvideos"}, {"Photos", "photos"}} {
		if !narrow || o[1] == "" || o[1] == "tvshows" || o[1] == "movies" {
			r.ContentTypeOptions = append(r.ContentTypeOptions, dto.NameValuePair{Name: localize.Text(o[0], lang), Value: o[1]})
		}
	}
	return nil
}

func (s *Server) configuredType(path string) *dto.CollectionType {
	for _, p := range s.Config.Server().ContentTypes {
		if p.Name != "" && path != "" && strings.EqualFold(strings.TrimRight(p.Name, "/"), path) {
			if t, err := dto.ParseEnum[dto.CollectionType](p.Value); err == nil {
				return &t
			}
			return nil
		}
	}
	return nil
}

func (s *Server) inheritedType(ctx context.Context, i *store.Item) (*dto.CollectionType, error) {
	l, err := s.Store.Ancestors(ctx, i.ParentID, store.Load{})
	if err != nil {
		return nil, err
	}
	libs, err := s.Config.Libraries()
	if err != nil {
		return nil, err
	}
	var last *dto.CollectionType
	for _, p := range append([]*store.Item{i}, l...) {
		for _, b := range libs {
			if slices.Contains(b.Locations, p.Path) && b.Type != "" && b.Type != dto.CollectionTypeOptionsMixed {
				if t, err := dto.ParseEnum[dto.CollectionType](string(b.Type)); err == nil {
					return &t, nil
				}
			}
		}
		if p != i {
			if t := s.configuredType(local.ContainingFolder(p)); t != nil {
				last = t
			}
		}
	}
	return last, nil
}

func (s *Server) setContentType(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	path, typ := local.ContainingFolder(i), strings.TrimSpace(c.Str("contentType"))
	if path == "" {
		return Bad("Der Eintrag hat keinen Ordner")
	}
	if typ != "" {
		t, err := dto.ParseEnum[dto.CollectionType](typ)
		if err != nil {
			return badField("contentType", "The value '"+typ+"' is not valid.")
		}
		typ = string(t)
	}
	if err := s.editConfig(func(k *dto.ServerConfiguration) bool {
		k.ContentTypes = slices.DeleteFunc(k.ContentTypes, func(p dto.NameValuePair) bool {
			return strings.TrimSpace(p.Name) == "" || strings.EqualFold(p.Name, path)
		})
		if typ != "" {
			k.ContentTypes = append(k.ContentTypes, dto.NameValuePair{Name: path, Value: typ})
		}
		return true
	}); err != nil {
		return err
	}
	return c.NoContent()
}

var configMu sync.Mutex

// editConfig ändert die Servereinstellungen; do meldet, ob es etwas zu speichern gibt.
func (s *Server) editConfig(do func(k *dto.ServerConfiguration) bool) error {
	configMu.Lock()
	defer configMu.Unlock()
	k := config.Clone(s.Config.Server())
	if !do(k) {
		return nil
	}
	return s.Config.Save("system", k)
}
