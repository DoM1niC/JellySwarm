package present

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// hashes sind die BlurHash-Werte einer Antwort: Art des Bildes → Kennzeichen → Wert.
type hashes map[dto.ImageType]map[string]string

func (h hashes) add(t dto.ImageType, tag, hash string) {
	if hash == "" {
		return
	}
	if h[t] == nil {
		h[t] = map[string]string{}
	}
	h[t][tag] = hash
}

// tag liefert das Kennzeichen eines Bildes und merkt sich den BlurHash.
func (h hashes) tag(i *store.Item, b *store.Image) string {
	if b == nil {
		return ""
	}
	t := images.CacheTag(i.Path, b.DateModified)
	h.add(b.Type, t, b.BlurHash)
	return t
}

func (h hashes) tags(i *store.Item, typ dto.ImageType, grenze int) []string {
	l := i.ImagesOf(typ)
	if len(l) > grenze {
		l = l[:grenze]
	}
	r := make([]string, 0, len(l))
	for n := range l {
		r = append(r, h.tag(i, &l[n]))
	}
	return r
}

func (b *batch) build(d *dto.BaseItemDto, i *store.Item) error {
	o := b.o
	d.ServerId, d.Id, d.Type = b.p.ServerID, i.ID, i.Kind
	if i.Kind == dto.BaseItemKindPlaylistsFolder {
		d.Type = dto.BaseItemKindManualPlaylistsFolder
	}
	h := hashes{}
	d.ImageBlurHashes = h
	if fromChannel(i) {
		d.SourceType = "Channel"
	}
	if o.has(dto.ItemFieldsPeople) {
		b.addPeople(d, i)
	}
	if o.has(dto.ItemFieldsPrimaryImageAspectRatio) {
		d.PrimaryImageAspectRatio = aspectRatio(i)
	}
	if o.has(dto.ItemFieldsDisplayPreferencesId) {
		if i.Is(dto.BaseItemKindFolder, dto.BaseItemKindCollectionFolder) {
			d.DisplayPreferencesId = i.ID.String()
		} else {
			d.DisplayPreferencesId = dto.MD5ID(store.TypeName(i.Kind)).String()
		}
	}
	if b.u != nil {
		b.addUserInfo(d, i)
	}
	if o.has(dto.ItemFieldsMediaSources) && media.Playable(i) {
		d.MediaSources = slices.Clone(b.sources[i.ID])
		for n := range d.MediaSources {
			d.MediaSources[n].Container = singleContainer(&d.MediaSources[n])
		}
	}
	if o.has(dto.ItemFieldsStudios) {
		d.Studios = []dto.NameGuidPair{}
		for _, n := range i.Studios {
			if n == "" {
				continue
			}
			d.Studios = append(d.Studios, dto.NameGuidPair{Name: n, Id: library.NameID(b.p.Config, dto.BaseItemKindStudio, n)})
		}
	}
	if err := b.basics(d, i, h); err != nil {
		return err
	}
	if o.has(dto.ItemFieldsCanDelete) {
		ok, err := b.canDelete(i)
		if err != nil {
			return err
		}
		d.CanDelete = &ok
	}
	if o.has(dto.ItemFieldsCanDownload) {
		d.CanDownload = dto.P(CanDownload(i) && (b.u == nil || b.u.Policy.EnableContentDownloading))
	}
	if o.has(dto.ItemFieldsEtag) {
		d.Etag = dto.MD5ID(strconv.FormatInt(media.NetTicks(i.DateLastSaved), 10)).String()
	}
	if i.IsAudio() {
		d.HasLyrics = dto.P(b.lyrics[i.ID])
	}
	switch i.Kind {
	case dto.BaseItemKindLiveTvChannel:
		b.channel(d, i)
	case dto.BaseItemKindLiveTvProgram:
		if err := b.program(d, i); err != nil {
			return err
		}
	default:
		if err := b.recording(d, i); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsItemCounts) && hasNameCounts(i.Kind) {
		c := b.names[i.ID]
		d.AlbumCount, d.ArtistCount, d.EpisodeCount, d.MovieCount = &c.AlbumCount, &c.ArtistCount, &c.EpisodeCount, &c.MovieCount
		d.MusicVideoCount, d.ProgramCount, d.SeriesCount, d.SongCount, d.TrailerCount = &c.MusicVideoCount, &c.ProgramCount, &c.SeriesCount, &c.SongCount, &c.TrailerCount
		d.ChildCount = dto.P(c.AlbumCount + c.ArtistCount + c.EpisodeCount + c.MovieCount + c.MusicVideoCount + c.ProgramCount + c.SeriesCount + c.SongCount + c.TrailerCount + c.BookCount + c.BoxSetCount)
	}
	return nil
}

// fromChannel meldet Einträge aus Internetkanälen (SourceType.Channel); eine Sendung im Fernsehen ist keiner.
func fromChannel(i *store.Item) bool {
	return !i.ChannelID.IsEmpty() && i.Kind != dto.BaseItemKindLiveTvProgram
}

// singleContainer: von „mov,mp4,m4a“ bleibt die Endung der Datei, sonst der erste Teil.
func singleContainer(s *dto.MediaSourceInfo) string {
	erster, _, mehr := strings.Cut(s.Container, ",")
	if !mehr {
		return s.Container
	}
	if n := strings.LastIndexByte(s.Path, '.'); n > strings.LastIndexByte(s.Path, '/') {
		for _, t := range strings.Split(s.Container, ",") {
			if strings.EqualFold(t, s.Path[n+1:]) {
				return s.Path[n+1:]
			}
		}
	}
	return erster
}

// nonNil macht aus einer fehlenden Liste eine leere, wie sie das Original liefert.
func nonNil[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func (b *batch) basics(d *dto.BaseItemDto, i *store.Item, h hashes) error {
	o := b.o
	if o.has(dto.ItemFieldsDateCreated) {
		d.DateCreated = &i.DateCreated
	}
	if o.has(dto.ItemFieldsSettings) {
		d.LockedFields, d.LockData, d.ForcedSortName = nonNil(i.LockedFields), &i.IsLocked, i.ForcedSortName
		d.PreferredMetadataCountryCode, d.PreferredMetadataLanguage = i.PreferredMetadataCountryCode, i.PreferredMetadataLanguage
	}
	d.Container, d.EndDate = i.Data.Container, i.EndDate.Ptr()
	if o.has(dto.ItemFieldsExternalUrls) {
		var err error
		if d.ExternalUrls, err = b.externalURLs(i); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsTags) {
		d.Tags = nonNil(i.Tags)
	}
	if i.IsVideo() {
		d.AspectRatio = i.Data.AspectRatio
	}
	if n := o.imageLimit(dto.ImageTypeBackdrop); n > 0 {
		d.BackdropImageTags = h.tags(i, dto.ImageTypeBackdrop, n)
	}
	if o.has(dto.ItemFieldsGenres) {
		d.Genres, d.GenreItems = nonNil(i.Genres), []dto.NameGuidPair{}
		art := dto.BaseItemKindGenre
		if i.Is(dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo) || i.IsAudio() {
			art = dto.BaseItemKindMusicGenre
		}
		for _, n := range i.Genres {
			d.GenreItems = append(d.GenreItems, dto.NameGuidPair{Name: n, Id: library.NameID(b.p.Config, art, n)})
		}
	}
	if !o.NoImages {
		d.ImageTags = map[string]string{}
		for n := range i.Images {
			x := &i.Images[n]
			if x.Type != dto.ImageTypeBackdrop && x.Type != dto.ImageTypeChapter && o.imageLimit(x.Type) > 0 {
				d.ImageTags[string(x.Type)] = h.tag(i, x)
			}
		}
	}
	d.IndexNumber, d.ParentIndexNumber = i.IndexNumber, i.ParentIndexNumber
	if folder(i) {
		d.IsFolder = dto.P(true)
	} else if media.Playable(i) {
		d.IsFolder = dto.P(false)
	}
	d.MediaType = i.MediaType
	if !i.Is(dto.BaseItemKindLiveTvProgram, dto.BaseItemKindTvProgram, dto.BaseItemKindProgram) {
		d.LocationType = dto.P(locationType(i))
	}
	d.CriticRating = i.CriticRating
	if i.Is(dto.BaseItemKindSeries, dto.BaseItemKindBoxSet) {
		d.DisplayOrder = i.Data.DisplayOrder
	}
	switch i.Kind {
	case dto.BaseItemKindCollectionFolder:
		d.CollectionType = collectionType(i.Data.CollectionType)
	case dto.BaseItemKindUserView:
		d.CollectionType = collectionType(i.Data.ViewType)
	case dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder:
		d.CollectionType = collectionType("playlists")
	}
	if o.has(dto.ItemFieldsRemoteTrailers) {
		d.RemoteTrailers = []dto.MediaUrl{}
		for _, t := range i.Data.RemoteTrailers {
			d.RemoteTrailers = append(d.RemoteTrailers, dto.MediaUrl{Url: t.Url, Name: t.Name})
		}
	}
	d.Name, d.OfficialRating, d.OriginalLanguage = i.Name, i.OfficialRating, i.OriginalLanguage
	if o.has(dto.ItemFieldsOverview) {
		d.Overview = i.Overview
	}
	if o.has(dto.ItemFieldsOriginalTitle) {
		d.OriginalTitle = i.OriginalTitle
	}
	if o.has(dto.ItemFieldsParentId) {
		d.ParentId = dto.P(displayParent(i))
	}
	if err := b.inheritedImages(d, i, h); err != nil {
		return err
	}
	if o.has(dto.ItemFieldsPath) {
		d.Path = i.Path
		if i.Path != "" && media.Protocol(i.Path) == dto.MediaProtocolFile {
			d.Path = b.p.Media.MapPath(i.Path)
		}
	}
	if o.has(dto.ItemFieldsEnableMediaSourceDisplay) {
		d.EnableMediaSourceDisplay = dto.P(true)
	}
	d.PremiereDate, d.ProductionYear = i.PremiereDate.Ptr(), i.ProductionYear
	if o.has(dto.ItemFieldsProviderIds) {
		if d.ProviderIds = i.ProviderIDs; d.ProviderIds == nil {
			d.ProviderIds = map[string]string{}
		}
	}
	d.RunTimeTicks = i.RunTimeTicks
	if o.has(dto.ItemFieldsSortName) {
		d.SortName = i.SortName
	}
	if o.has(dto.ItemFieldsCustomRating) {
		d.CustomRating = i.CustomRating
	}
	if o.has(dto.ItemFieldsTaglines) {
		d.Taglines = []string{}
		if i.Tagline != "" {
			d.Taglines = append(d.Taglines, i.Tagline)
		}
	}
	if dto.V(i.CommunityRating) > 0 {
		d.CommunityRating = i.CommunityRating
	}
	if i.Data.IsPlaceHolder && i.IsVideo() {
		d.IsPlaceHolder = dto.P(true)
	}
	d.NormalizationGain = gain(i)
	if i.IsAudio() {
		if err := b.audio(d, i, h); err != nil {
			return err
		}
	}
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo) {
		d.Artists, d.ArtistItems = nonNil(i.Artists), b.artistItems(i.Artists)
	}
	if i.IsAudio() || i.Kind == dto.BaseItemKindMusicAlbum {
		if len(i.AlbumArtists) > 0 {
			d.AlbumArtist = i.AlbumArtists[0]
		}
		d.AlbumArtists = b.artistItems(i.AlbumArtists)
	}
	if i.IsVideo() {
		b.video(d, i)
	}
	if o.has(dto.ItemFieldsChapters) {
		d.Chapters = []dto.ChapterInfo{}
		for _, k := range b.chapters[i.ID] {
			x := dto.ChapterInfo{StartPositionTicks: k.StartPositionTicks, Name: k.Name, ImagePath: k.ImagePath, ImageDateModified: k.ImageDateModified}
			if k.ImagePath != "" {
				x.ImageTag = images.CacheTag(i.Path, k.ImageDateModified)
			}
			d.Chapters = append(d.Chapters, x)
		}
	}
	if o.has(dto.ItemFieldsMediaStreams) && media.Playable(i) {
		d.MediaStreams = []dto.MediaStream{}
		for _, s := range b.sources[i.ID] {
			if s.Id == i.ID.String() {
				d.MediaStreams = append(d.MediaStreams, s.MediaStreams...)
			}
		}
	}
	b.countExtras(d, i)
	switch i.Kind {
	case dto.BaseItemKindEpisode:
		if err := b.episode(d, i, h); err != nil {
			return err
		}
	case dto.BaseItemKindSeason:
		if err := b.season(d, i, h); err != nil {
			return err
		}
	case dto.BaseItemKindSeries:
		d.AirDays, d.AirTime, d.Status = []dto.DayOfWeek{}, i.Data.AirTime, string(i.Data.Status)
		for _, t := range i.Data.AirDays {
			if w, err := dto.ParseEnum[dto.DayOfWeek](t); err == nil {
				d.AirDays = append(d.AirDays, w)
			}
		}
	case dto.BaseItemKindMusicVideo:
		d.Album = i.Album
		if id, ok := b.albums[i.Album]; ok {
			d.AlbumId = &id
		}
	case dto.BaseItemKindBook, dto.BaseItemKindAudioBook:
		if i.Kind == dto.BaseItemKindBook {
			d.SeriesName = i.SeriesName
		}
	case dto.BaseItemKindPhoto:
		if err := b.photo(d, i); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsProductionLocations) && (len(i.ProductionLocations) > 0 || i.Kind == dto.BaseItemKindMovie) {
		d.ProductionLocations = nonNil(i.ProductionLocations)
	}
	if o.has(dto.ItemFieldsWidth) {
		d.Width = dto.NonZero(max(0, i.Width))
	}
	if o.has(dto.ItemFieldsHeight) {
		d.Height = dto.NonZero(max(0, i.Height))
	}
	if o.has(dto.ItemFieldsIsHD) && i.Height >= 720 {
		d.IsHD = dto.P(true)
	}
	d.ChannelId = &i.ChannelID
	if fromChannel(i) {
		k, err := b.get(i.ChannelID)
		if err != nil {
			return err
		}
		if k != nil {
			d.ChannelName = k.Name
		}
	}
	return nil
}

func collectionType(t string) *dto.CollectionType {
	if k, err := dto.ParseEnum[dto.CollectionType](t); err == nil && t != "" {
		return &k
	}
	return nil
}

func locationType(i *store.Item) dto.LocationType {
	switch {
	case i.Is(dto.BaseItemKindLiveTvChannel, dto.BaseItemKindTvChannel):
		return dto.LocationTypeRemote
	case i.Path == "" && !i.ChannelID.IsEmpty():
		return dto.LocationTypeRemote
	case i.Path == "":
		return dto.LocationTypeVirtual
	case media.IsFile(i.Path), media.Elsewhere(i):
		return dto.LocationTypeFileSystem
	}
	return dto.LocationTypeRemote
}

// gain ist die Lautstärke-Anpassung, bezogen auf -18 LUFS wie bei ReplayGain 2.0.
func gain(i *store.Item) *float64 {
	if i.LUFS != nil {
		return dto.P(-18 - *i.LUFS)
	}
	return i.NormalizationGain
}

func (b *batch) artistItems(namen []string) []dto.NameGuidPair {
	l := []dto.NameGuidPair{}
	for n, name := range namen {
		if strings.TrimSpace(name) == "" || slices.Contains(namen[:n], name) {
			continue
		}
		if a := b.artist(name); a != nil {
			l = append(l, dto.NameGuidPair{Name: name, Id: a.ID})
		}
	}
	return l
}

// ancestor sucht den nächsten Eintrag einer Art in der Elternkette (FindParent).
func (b *batch) ancestor(i *store.Item, art store.Kind) (*store.Item, error) {
	for range 32 {
		p, err := b.get(i.ParentID)
		if err != nil || p == nil || p.Kind == art {
			return p, err
		}
		i = p
	}
	return nil, nil
}

func (b *batch) audio(d *dto.BaseItemDto, i *store.Item, h hashes) error {
	d.Album, d.ExtraType = i.Album, i.ExtraType
	a, err := b.ancestor(i, dto.BaseItemKindMusicAlbum)
	if err != nil || a == nil {
		return err
	}
	d.AlbumId, d.AlbumPrimaryImageTag, d.AlbumNormalizationGain = &a.ID, h.tag(a, a.Image(dto.ImageTypePrimary, 0)), gain(a)
	return nil
}

func (b *batch) video(d *dto.BaseItemDto, i *store.Item) {
	o := b.o
	d.VideoType = dto.P(cmp.Or(i.Data.VideoType, dto.VideoTypeVideoFile))
	d.Video3DFormat, d.IsoType = dto.NonZero(i.Data.Video3DFormat), dto.NonZero(i.Data.IsoType)
	if i.Data.HasSubtitles {
		d.HasSubtitles = dto.P(true)
	}
	if n := len(i.Data.AdditionalParts); n > 0 {
		d.PartCount = dto.P(n + 1)
	}
	if o.has(dto.ItemFieldsMediaSourceCount) {
		if l, err := b.p.Store.VisibleVersions(b.ctx, b.u, b.versions[i.ID]); err == nil && len(l) > 1 {
			d.MediaSourceCount = dto.P(len(l))
		}
	}
	if o.has(dto.ItemFieldsTrickplay) {
		d.Trickplay = map[string]map[string]dto.TrickplayInfoDto{}
		for _, id := range b.owners(i) {
			if t := b.trick[id]; len(t) > 0 {
				m := make(map[string]dto.TrickplayInfoDto, len(t))
				for breite, x := range t {
					m[strconv.Itoa(breite)] = x
				}
				d.Trickplay[id.String()] = m
			}
		}
	}
	d.ExtraType = i.ExtraType
}

// displayExtras sind die Extras, die als besondere Inhalte zählen.
var displayExtras = []dto.ExtraType{dto.ExtraTypeUnknown, dto.ExtraTypeBehindTheScenes, dto.ExtraTypeClip, dto.ExtraTypeDeletedScene, dto.ExtraTypeInterview,
	dto.ExtraTypeSample, dto.ExtraTypeScene, dto.ExtraTypeFeaturette, dto.ExtraTypeShort}

func (b *batch) countExtras(d *dto.BaseItemDto, i *store.Item) {
	besondere, trailer := 0, 0
	for _, id := range b.owners(i) {
		for _, e := range b.extras[id] {
			if slices.Contains(displayExtras, e.Type) {
				besondere += e.N
			}
			if e.Type == dto.ExtraTypeTrailer {
				trailer += e.N
			}
		}
	}
	if b.o.has(dto.ItemFieldsSpecialFeatureCount) {
		d.SpecialFeatureCount = &besondere
	}
	if b.o.has(dto.ItemFieldsLocalTrailerCount) {
		d.LocalTrailerCount = &trailer
	}
}

// seriesPoster ergänzt das Poster der Serie; ohne eigenes Bild gilt auch dessen Seitenverhältnis.
func seriesPoster(d *dto.BaseItemDto, serie *store.Item, h hashes) {
	d.SeriesPrimaryImageTag = h.tag(serie, serie.Image(dto.ImageTypePrimary, 0))
	if _, ok := d.ImageTags[string(dto.ImageTypePrimary)]; !ok {
		d.PrimaryImageAspectRatio = aspectRatio(serie)
	}
}

func (b *batch) episode(d *dto.BaseItemDto, i *store.Item, h hashes) error {
	d.IndexNumberEnd, d.SeriesName, d.SeasonName = i.Data.IndexNumberEnd, i.SeriesName, i.SeasonName
	d.SeasonId, d.SeriesId = &i.SeasonID, &i.SeriesID
	if b.o.has(dto.ItemFieldsSpecialEpisodeNumbers) {
		d.AirsAfterSeasonNumber, d.AirsBeforeEpisodeNumber, d.AirsBeforeSeasonNumber = i.Data.AirsAfterSeasonNumber, i.Data.AirsBeforeEpisodeNumber, i.Data.AirsBeforeSeasonNumber
	}
	serie, err := b.get(i.SeriesID)
	if err != nil {
		return err
	}
	if serie != nil {
		seriesPoster(d, serie, h)
		if b.o.has(dto.ItemFieldsSeriesStudio) && len(serie.Studios) > 0 {
			d.SeriesStudio = serie.Studios[0]
		}
	}
	if b.o.imageLimit(dto.ImageTypePrimary) == 0 {
		return nil
	}
	staffel, err := b.get(i.SeasonID)
	if err != nil {
		return err
	}
	if staffel != nil {
		if t := h.tag(staffel, staffel.Image(dto.ImageTypePrimary, 0)); t != "" {
			d.ParentPrimaryImageItemId, d.ParentPrimaryImageTag = &staffel.ID, t
			return nil
		}
	}
	if serie != nil && d.SeriesPrimaryImageTag != "" {
		d.ParentPrimaryImageItemId, d.ParentPrimaryImageTag = &serie.ID, d.SeriesPrimaryImageTag
	}
	return nil
}

func (b *batch) season(d *dto.BaseItemDto, i *store.Item, h hashes) error {
	d.SeriesName, d.SeriesId = i.SeriesName, &i.SeriesID
	serie, err := b.get(i.SeriesID)
	if err != nil || serie == nil {
		return err
	}
	if b.o.has(dto.ItemFieldsSeriesStudio) && len(serie.Studios) > 0 {
		d.SeriesStudio = serie.Studios[0]
	}
	seriesPoster(d, serie, h)
	return nil
}

func (b *batch) photo(d *dto.BaseItemDto, i *store.Item) error {
	x := &i.Data
	d.CameraMake, d.CameraModel, d.Software = x.CameraMake, x.CameraModel, x.Software
	d.ExposureTime, d.FocalLength, d.Aperture, d.ShutterSpeed = x.ExposureTime, x.FocalLength, x.Aperture, x.ShutterSpeed
	d.Latitude, d.Longitude, d.Altitude, d.IsoSpeedRating = x.Latitude, x.Longitude, x.Altitude, x.IsoSpeed
	if x.Orientation != "" {
		if t, err := dto.ParseEnum[dto.ImageOrientation](x.Orientation); err == nil {
			d.ImageOrientation = &t
		}
	}
	a, err := b.ancestor(i, dto.BaseItemKindPhotoAlbum)
	if err == nil && a != nil {
		d.Album, d.AlbumId = a.Name, &a.ID
	}
	return err
}

// aspectRatio ist GetPrimaryImageAspectRatio.
func aspectRatio(i *store.Item) *float64 {
	x := i.Image(dto.ImageTypePrimary, 0)
	if x == nil {
		return nil
	}
	if x.IsLocal() {
		if x.Width > 0 && x.Height > 0 {
			return dto.P(float64(x.Width) / float64(x.Height))
		}
		if g, err := images.Dimensions(x.Path); err == nil && g.Width > 0 && g.Height > 0 {
			return dto.P(float64(g.Width) / float64(g.Height))
		}
	}
	if i.Kind == dto.BaseItemKindLiveTvChannel { // Logos haben jede Form, und noch hat sie niemand geholt
		return nil
	}
	return dto.P(defaultAspectRatio(i))
}

// defaultAspectRatio ist GetDefaultPrimaryImageAspectRatio.
func defaultAspectRatio(i *store.Item) float64 {
	switch i.Kind {
	case dto.BaseItemKindPhoto:
		if i.Width == 0 || i.Height == 0 {
			return 0
		}
		w, h := float64(i.Width), float64(i.Height)
		switch dto.ImageOrientation(i.Data.Orientation) {
		case dto.ImageOrientationLeftBottom, dto.ImageOrientationLeftTop, dto.ImageOrientationRightBottom, dto.ImageOrientationRightTop:
			w, h = h, w
		}
		return w / h
	case dto.BaseItemKindEpisode, dto.BaseItemKindMovie:
		if !i.ChannelID.IsEmpty() {
			return 0
		}
		if i.Kind == dto.BaseItemKindEpisode {
			return 16.0 / 9
		}
		return 2.0 / 3
	case dto.BaseItemKindStudio, dto.BaseItemKindLiveTvProgram:
		return 16.0 / 9
	case dto.BaseItemKindPerson, dto.BaseItemKindYear, dto.BaseItemKindSeason, dto.BaseItemKindSeries, dto.BaseItemKindTrailer, dto.BaseItemKindBoxSet:
		return 2.0 / 3
	case dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio, dto.BaseItemKindPlaylist:
		return 1
	}
	return 0
}

// imageParent ist GetImageDisplayParent: woher ein Eintrag fehlende Bilder erbt.
func (b *batch) imageParent(i, original *store.Item) (*store.Item, error) {
	if i.Kind == dto.BaseItemKindMusicAlbum {
		if len(i.AlbumArtists) > 0 {
			if a := b.artist(i.AlbumArtists[0]); a != nil {
				return a, nil
			}
		}
		if a, err := b.ancestor(i, dto.BaseItemKindMusicArtist); a != nil || err != nil {
			return a, err
		}
	}
	for _, id := range []dto.ID{displayParent(i), i.OwnerID, i.ParentID} {
		if p, err := b.get(id); p != nil || err != nil {
			return p, err
		}
	}
	if original.Is(dto.BaseItemKindUserRootFolder, dto.BaseItemKindUserView, dto.BaseItemKindAggregateFolder, dto.BaseItemKindCollectionFolder, dto.BaseItemKindChannel,
		dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder) {
		return nil, nil
	}
	l, err := b.tree.LibrariesOf(b.ctx, original)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return b.get(l[0])
}

func (b *batch) inheritedImages(d *dto.BaseItemDto, i *store.Item, h hashes) error {
	o := b.o
	if i.Kind == dto.BaseItemKindUserView && i.Data.ViewType == "playlists" && o.imageLimit(dto.ImageTypePrimary) > 0 && !i.Data.DisplayParentId.IsEmpty() {
		p, err := b.get(i.Data.DisplayParentId)
		if err != nil {
			return err
		}
		if p != nil {
			if x := p.Image(dto.ImageTypePrimary, 0); x != nil {
				delete(d.ImageTags, string(dto.ImageTypePrimary))
				d.ParentPrimaryImageItemId, d.ParentPrimaryImageTag = &p.ID, h.tag(p, x)
			}
		}
	}
	if !inheritsImages(i) {
		return nil
	}
	fehlt := func(t dto.ImageType) bool {
		_, ok := d.ImageTags[string(t)]
		return !ok && o.imageLimit(t) > 0
	}
	hintergrund := o.imageLimit(dto.ImageTypeBackdrop)
	if o.imageLimit(dto.ImageTypeLogo) == 0 && o.imageLimit(dto.ImageTypeThumb) == 0 && hintergrund == 0 {
		return nil
	}
	var p *store.Item
	for n := range 32 {
		if !fehlt(dto.ImageTypeLogo) && !fehlt(dto.ImageTypeThumb) && (p == nil || p.Kind != dto.BaseItemKindSeries) {
			return nil
		}
		if n == 0 {
			var err error
			if p, err = b.imageParent(i, i); err != nil {
				return err
			}
		}
		if p == nil {
			return nil
		}
		if fehlt(dto.ImageTypeLogo) && d.ParentLogoItemId == nil {
			if x := p.Image(dto.ImageTypeLogo, 0); x != nil {
				d.ParentLogoItemId, d.ParentLogoImageTag = &p.ID, h.tag(p, x)
			}
		}
		if fehlt(dto.ImageTypeThumb) && (d.ParentThumbItemId == nil || p.Kind == dto.BaseItemKindSeries) && !p.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserView) {
			if x := p.Image(dto.ImageTypeThumb, 0); x != nil {
				d.ParentThumbItemId, d.ParentThumbImageTag = &p.ID, h.tag(p, x)
			}
		}
		if hintergrund > 0 && len(d.BackdropImageTags) == 0 && len(d.ParentBackdropImageTags) == 0 {
			if l := h.tags(p, dto.ImageTypeBackdrop, hintergrund); len(l) > 0 {
				d.ParentBackdropItemId, d.ParentBackdropImageTags = &p.ID, l
			}
		}
		if !inheritsImages(p) {
			return nil
		}
		var err error
		if p, err = b.imageParent(p, i); err != nil {
			return err
		}
	}
	return nil
}

func personRank(k dto.PersonKind) int {
	switch k {
	case dto.PersonKindActor:
		return 0
	case dto.PersonKindGuestStar:
		return 1
	case dto.PersonKindDirector:
		return 2
	case dto.PersonKindWriter:
		return 3
	case dto.PersonKindProducer, dto.PersonKindComposer:
		return 4
	}
	return 10
}

func (b *batch) addPeople(d *dto.BaseItemDto, i *store.Item) {
	d.People = []dto.BaseItemPerson{}
	l := slices.Clone(b.people[i.ID])
	slices.SortStableFunc(l, func(x, y store.Person) int {
		platz := func(p *int) int {
			if p == nil {
				return 1 << 31
			}
			return *p
		}
		return cmp.Or(cmp.Compare(platz(x.SortOrder), platz(y.SortOrder)), cmp.Compare(personRank(x.Type), personRank(y.Type)))
	})
	irgendein := false // ab der ersten Person mit BlurHash trägt jede weitere wenigstens ein leeres Primary
	for _, x := range l {
		p := b.persons[x.Name]
		if p == nil {
			continue
		}
		h := hashes{}
		e := dto.BaseItemPerson{Name: x.Name, Role: x.Role, Type: x.Type, Id: p.ID, PrimaryImageTag: h.tag(p, p.Image(dto.ImageTypePrimary, 0))}
		if irgendein = irgendein || len(h) > 0; irgendein {
			if h[dto.ImageTypePrimary] == nil {
				h[dto.ImageTypePrimary] = map[string]string{}
			}
			e.ImageBlurHashes = h
		}
		d.People = append(d.People, e)
	}
}

func (b *batch) addUserInfo(d *dto.BaseItemDto, i *store.Item) {
	o := b.o
	if !o.NoUserData {
		b.userData(d, i)
	}
	if folder(i) {
		if i.ChannelID.IsEmpty() {
			if i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindSeason, dto.BaseItemKindPlaylist) {
				if dto.V(d.RecursiveItemCount) > 0 {
					d.ChildCount = dto.P(*d.RecursiveItemCount)
				} else if len(i.Links) > 0 {
					d.ChildCount = dto.P(len(i.Links))
				}
			}
			if d.ChildCount == nil && o.has(dto.ItemFieldsChildCount) {
				d.ChildCount = dto.P(b.children[i.ID])
			}
		}
		if o.has(dto.ItemFieldsCumulativeRunTimeTicks) {
			d.CumulativeRunTimeTicks = i.RunTimeTicks
		}
		if o.has(dto.ItemFieldsDateLastMediaAdded) && i.Kind != dto.BaseItemKindUserView {
			d.DateLastMediaAdded = &i.DateLastMediaAdded
		}
	}
	if o.has(dto.ItemFieldsPlayAccess) {
		d.PlayAccess = dto.P(dto.PlayAccessNone)
		if b.u.Policy.EnableMediaPlayback {
			d.PlayAccess = dto.P(dto.PlayAccessFull)
		}
	}
}

// userData trägt die Nutzerdaten ein (GetUserDataDto und FillUserDataDtoValues).
func (b *batch) userData(d *dto.BaseItemDto, i *store.Item) {
	s := b.stand[i.ID]
	if s == nil {
		return
	}
	u := &dto.UserItemDataDto{ItemId: i.ID, Key: s.Key, IsFavorite: s.IsFavorite, Likes: s.Likes, PlaybackPositionTicks: s.PlaybackPositionTicks, PlayCount: s.PlayCount, Rating: s.Rating,
		Played: s.Played, LastPlayedDate: s.LastPlayedDate.Ptr()}
	d.UserData = u
	if folder(i) {
		c, ok := b.played[i.ID]
		if !ok {
			return
		}
		if b.o.has(dto.ItemFieldsRecursiveItemCount) {
			d.RecursiveItemCount = dto.P(c.Total)
		}
		if playedStatus(i) {
			u.UnplayedItemCount, u.Played = dto.P(c.Total-c.Played), true
			if c.Total > 0 {
				u.PlayedPercentage, u.Played = dto.P(float64(c.Played)/float64(c.Total)*100), c.Played >= c.Total
			}
		}
		return
	}
	if t := dto.V(i.RunTimeTicks); t > 0 && s.PlaybackPositionTicks > 0 {
		u.PlayedPercentage = dto.P(100 * (float64(s.PlaybackPositionTicks) / float64(t)))
	}
	if r := b.resume[i.ID]; r != nil { // VersionResumeData.ApplyTo
		u.Played = u.Played || r.Played
		if r.LastPlayedDate.After(dto.V(u.LastPlayedDate).Time) {
			u.LastPlayedDate = r.LastPlayedDate.Ptr()
		}
		if r.ItemID != i.ID && r.Played && r.PlaybackPositionTicks <= 0 {
			u.PlaybackPositionTicks, u.PlayedPercentage = 0, nil
		}
	}
}

// CanDownload meldet, ob sich ein Eintrag als Datei herunterladen lässt.
func CanDownload(i *store.Item) bool {
	datei := i.Path != "" && media.Protocol(i.Path) == dto.MediaProtocolFile || media.Elsewhere(i)
	switch {
	case i.Kind == dto.BaseItemKindPhoto:
		return true
	case i.IsVideo():
		return datei && i.Data.VideoType != dto.VideoTypeDvd && i.Data.VideoType != dto.VideoTypeBluRay
	case i.IsAudio() || i.Kind == dto.BaseItemKindBook:
		return datei
	}
	return false
}

func (b *batch) canDelete(i *store.Item) (bool, error) {
	if i.Path == "" || media.Protocol(i.Path) != dto.MediaProtocolFile || byName(i) ||
		i.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindUserView, dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindBasePluginFolder,
			dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder) {
		return false, nil
	}
	if b.u == nil {
		return true, nil
	}
	pol := &b.u.Policy
	if i.Kind == dto.BaseItemKindBoxSet {
		return pol.IsAdministrator || pol.EnableCollectionManagement, nil
	}
	if i.Kind == dto.BaseItemKindPlaylist { // die eigenen darf jeder löschen (Playlist.CanDelete)
		return pol.IsAdministrator || i.Data.OwnerUserId == b.u.ID, nil
	}
	if pol.EnableContentDeletion {
		return true, nil
	}
	if len(pol.EnableContentDeletionFromFolders) == 0 {
		return false, nil
	}
	l, err := b.tree.LibrariesOf(b.ctx, i)
	return slices.ContainsFunc(l, func(id dto.ID) bool {
		return slices.ContainsFunc(pol.EnableContentDeletionFromFolders, func(t string) bool { return strings.EqualFold(strings.ReplaceAll(t, "-", ""), id.String()) })
	}), err
}
