package remote

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// kinds sind die Arten, die übernommen werden. Genres, Personen und Studios entstehen hier aus den Einträgen selbst.
var kinds = []store.Kind{
	dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindVideo, dto.BaseItemKindTrailer, dto.BaseItemKindMusicVideo,
	dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindBook, dto.BaseItemKindBoxSet,
	dto.BaseItemKindFolder, dto.BaseItemKindPhotoAlbum, dto.BaseItemKindPhoto,
}

var folders = []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindBoxSet, dto.BaseItemKindFolder, dto.BaseItemKindPhotoAlbum}

// localID ist die Kennung eines übernommenen Eintrags. Sie hängt am anderen Server, nicht an der Verbindung, und ist dadurch dauerhaft.
func localID(x *store.RemoteServer, key string) dto.ID {
	return dto.MD5ID("instant:" + x.ServerID + ":" + key)
}

func list(l []string) (r []string) {
	for _, t := range l {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(r, t) {
			r = append(r, t)
		}
	}
	return r
}

func names(l []dto.NameGuidPair) []string {
	r := make([]string, len(l))
	for n, p := range l {
		r[n] = p.Name
	}
	return list(r)
}

func plus[T int | float64](p *T) *T {
	if p == nil || *p < 0 {
		return nil
	}
	return p
}

// fileName ist der Name einer Datei auf dem anderen Server ohne ihren Ordner.
func fileName(p string) string {
	p = p[strings.LastIndexAny(p, `/\`)+1:]
	if p == "" || p == "." || p == ".." {
		return ""
	}
	return p
}

// itemAddress steht als Pfad im Eintrag. Datei- und Ordnername zählen, denn aus ihnen entstehen die Namen mehrerer Fassungen.
func itemAddress(x *store.RemoteServer, id dto.ID, file, container string) string {
	folder := ""
	if n := strings.LastIndexAny(file, "/\\"); n > 0 {
		if folder = fileName(file[:n]); folder != "" {
			folder += "/"
		}
	}
	if file = fileName(file); file == "" {
		file = id.String()
		if c, _, _ := strings.Cut(container, ","); c != "" {
			file += "." + c
		}
	}
	return address(x, "/Items/"+id.String()+"/"+strings.NewReplacer("?", "_", "#", "_").Replace(folder+file))
}

func imageAddress(x *store.RemoteServer, id dto.ID, t dto.ImageType, n int, tag string) string {
	p := "/Items/" + id.String() + "/Images/" + string(t)
	if n > 0 {
		p += "/" + strconv.Itoa(n)
	}
	return address(x, p+"?tag="+url.QueryEscape(tag))
}

// blurHash liest aus {Art: {Kennzeichen: Hash}}.
func blurHash(all any, t dto.ImageType, tag string) string {
	m, _ := all.(map[string]any)
	h, _ := m[string(t)].(map[string]any)
	v, _ := h[tag].(string)
	return v
}

// convert übersetzt einen Eintrag. parent nennt die Kennung hier zu einer dort, leer, wenn sie nicht übernommen ist.
func convert(x *store.RemoteServer, d *dto.BaseItemDto, library dto.ID, known func(id *dto.ID) dto.ID) *store.Item {
	i := &store.Item{
		ID: localID(x, d.Id.String()), Kind: d.Type, Name: cmp.Or(d.Name, "?"), IsFolder: slices.Contains(folders, d.Type),
		OriginalTitle: d.OriginalTitle, OriginalLanguage: d.OriginalLanguage, SortName: d.SortName, ForcedSortName: d.ForcedSortName,
		Overview: d.Overview, OfficialRating: d.OfficialRating, CustomRating: d.CustomRating, CommunityRating: d.CommunityRating, CriticRating: d.CriticRating,
		Genres: list(d.Genres), Studios: names(d.Studios), Tags: list(d.Tags), ProductionLocations: list(d.ProductionLocations),
		Artists: list(d.Artists), AlbumArtists: names(d.AlbumArtists), Album: d.Album,
		IndexNumber: d.IndexNumber, ParentIndexNumber: d.ParentIndexNumber, ProductionYear: d.ProductionYear,
		RunTimeTicks: d.RunTimeTicks, MediaType: d.MediaType, SeriesName: d.SeriesName, SeasonName: d.SeasonName,
		Width: dto.V(d.Width), Height: dto.V(d.Height), NormalizationGain: d.NormalizationGain,
		PreferredMetadataLanguage: d.PreferredMetadataLanguage, PreferredMetadataCountryCode: d.PreferredMetadataCountryCode,
		ExtraType: d.ExtraType, ProviderIDs: map[string]string{},
		PremiereDate: dto.V(d.PremiereDate), EndDate: dto.V(d.EndDate), DateLastMediaAdded: dto.V(d.DateLastMediaAdded), DateCreated: dto.V(d.DateCreated),
	}
	if len(d.Taglines) > 0 {
		i.Tagline = d.Taglines[0]
	}
	for k, v := range d.ProviderIds {
		i.SetProvider(k, v)
	}
	if i.ParentID = known(d.ParentId); i.ParentID.IsEmpty() {
		i.ParentID = library
	}
	i.SeriesID, i.SeasonID = known(d.SeriesId), known(d.SeasonId)
	if i.DateCreated.IsZero() {
		i.DateCreated = dto.Now()
	}
	i.DateLastSaved, i.DateLastRefreshed, i.DateModified = dto.Now(), dto.Now(), i.DateCreated
	i.SetRemote(x.ID, d.Id.String())

	file, container := d.Path, d.Container
	if q := mainSource(d); q != nil {
		file = cmp.Or(q.Path, file)
		fillSource(i, q)
	}
	if !virtual(d) { // Staffeln ohne eigenen Ordner haben auch hier keinen Pfad
		i.Path = itemAddress(x, d.Id, file, container)
	}

	i.Data.Container, i.Data.AspectRatio = container, d.AspectRatio
	i.Data.VideoType, i.Data.IsoType, i.Data.Video3DFormat = dto.V(d.VideoType), dto.V(d.IsoType), dto.V(d.Video3DFormat)
	i.Data.HasSubtitles, i.Data.HasLyrics = dto.V(d.HasSubtitles), dto.V(d.HasLyrics)
	i.Data.IsPlaceHolder, i.Data.IndexNumberEnd = dto.V(d.IsPlaceHolder), d.IndexNumberEnd
	i.Data.AirsAfterSeasonNumber, i.Data.AirsBeforeSeasonNumber, i.Data.AirsBeforeEpisodeNumber = d.AirsAfterSeasonNumber, d.AirsBeforeSeasonNumber, d.AirsBeforeEpisodeNumber
	i.Data.AirTime, i.Data.DisplayOrder, i.Data.Status = d.AirTime, d.DisplayOrder, dto.SeriesStatus(d.Status)
	for _, t := range d.AirDays {
		i.Data.AirDays = append(i.Data.AirDays, string(t))
	}
	for _, t := range d.RemoteTrailers {
		if strings.HasPrefix(t.Url, "https://") || strings.HasPrefix(t.Url, "http://") {
			i.Data.RemoteTrailers = append(i.Data.RemoteTrailers, store.Trailer{Url: t.Url, Name: t.Name})
		}
	}
	i.Data.CameraMake, i.Data.CameraModel, i.Data.Software, i.Data.Orientation = d.CameraMake, d.CameraModel, d.Software, string(dto.V(d.ImageOrientation))
	i.Data.ExposureTime, i.Data.FocalLength, i.Data.Aperture, i.Data.ShutterSpeed = d.ExposureTime, d.FocalLength, d.Aperture, d.ShutterSpeed
	i.Data.Latitude, i.Data.Longitude, i.Data.Altitude, i.Data.IsoSpeed = d.Latitude, d.Longitude, d.Altitude, d.IsoSpeedRating

	i.Images = images(x, d)
	return i
}

func virtual(d *dto.BaseItemDto) bool {
	return d.LocationType != nil && *d.LocationType == dto.LocationTypeVirtual
}

func images(x *store.RemoteServer, d *dto.BaseItemDto) (l []store.Image) {
	add := func(t dto.ImageType, n int, tag string) {
		b := store.Image{Type: t, Path: imageAddress(x, d.Id, t, n, tag), BlurHash: blurHash(d.ImageBlurHashes, t, tag), DateModified: dto.Now()}
		if r := dto.V(d.PrimaryImageAspectRatio); t == dto.ImageTypePrimary && r > 0.05 && r < 20 { // bis das Bild geladen ist, kennt der Server nur sein Seitenverhältnis
			b.Width, b.Height = int(1000*r+0.5), 1000
		}
		l = append(l, b)
	}
	for _, t := range dto.ImageType("").Values() { // feste Reihenfolge
		if tag := d.ImageTags[t]; tag != "" {
			add(dto.ImageType(t), 0, tag)
		}
	}
	for n, tag := range d.BackdropImageTags {
		add(dto.ImageTypeBackdrop, n, tag)
	}
	return l
}

// mainSource ist die Fassung, die dem Eintrag selbst entspricht.
func mainSource(d *dto.BaseItemDto) *dto.MediaSourceInfo {
	if n := slices.IndexFunc(d.MediaSources, func(q dto.MediaSourceInfo) bool { return sameID(q.Id, d.Id) }); n >= 0 {
		return &d.MediaSources[n]
	}
	if len(d.MediaSources) > 0 {
		return &d.MediaSources[0]
	}
	return nil
}

func sameID(t string, id dto.ID) bool {
	v, err := dto.ParseID(t)
	return err == nil && v == id
}

func fillSource(i *store.Item, q *dto.MediaSourceInfo) {
	i.Size, i.TotalBitrate = q.Size, plus(q.Bitrate)
	if q.RunTimeTicks != nil {
		i.RunTimeTicks = q.RunTimeTicks
	}
	for _, st := range q.MediaStreams {
		if st.Type == dto.MediaStreamTypeVideo {
			i.Width, i.Height = cmp.Or(dto.V(st.Width), i.Width), cmp.Or(dto.V(st.Height), i.Height)
			i.Data.DefaultVideoStreamIndex = dto.P(st.Index)
			break
		}
	}
}

// version macht aus einer weiteren Fassung einen eigenen Eintrag, der zur Hauptfassung gehört.
func version(x *store.RemoteServer, main *store.Item, q *dto.MediaSourceInfo) *store.Item {
	id, err := dto.ParseID(q.Id)
	if err != nil {
		return nil
	}
	i := *main
	i.ID, i.OwnerID, i.PrimaryVersionID = localID(x, id.String()), main.ID, main.ID
	i.ParentID, i.PresentationUniqueKey, i.Images, i.Links = dto.EmptyID, "", nil, nil
	i.Path = itemAddress(x, id, q.Path, q.Container)
	i.Data.Container, i.Data.VideoType, i.Data.IsoType, i.Data.Video3DFormat = q.Container, dto.V(q.VideoType), dto.V(q.IsoType), dto.V(q.Video3DFormat)
	i.Data.HasSubtitles = slices.ContainsFunc(q.MediaStreams, func(s dto.MediaStream) bool { return s.Type == dto.MediaStreamTypeSubtitle })
	i.Data.RemoteTrailers = nil
	i.SetRemote(x.ID, id.String())
	fillSource(&i, q)
	return &i
}

// streams sind die Spuren einer Fassung ohne die Pfade des anderen Servers.
func streams(x *store.RemoteServer, id dto.ID, l []dto.MediaStream) []dto.MediaStream {
	r := slices.Clone(l)
	for n := range r {
		r[n].DeliveryUrl, r[n].DeliveryMethod = "", nil
		if r[n].Path != "" {
			r[n].Path = address(x, "/Items/"+id.String()+"/"+strings.NewReplacer("?", "_", "#", "_").Replace(cmp.Or(fileName(r[n].Path), "spur")))
		}
	}
	return r
}

func chapters(x *store.RemoteServer, id dto.ID, l []dto.ChapterInfo) []store.Chapter {
	r := make([]store.Chapter, len(l))
	for n, k := range l {
		r[n] = store.Chapter{StartPositionTicks: k.StartPositionTicks, Name: k.Name}
		if k.ImageTag != "" {
			r[n].ImagePath, r[n].ImageDateModified = address(x, path.Join("/Items", id.String(), "Images/Chapter", strconv.Itoa(n))+"?tag="+url.QueryEscape(k.ImageTag)), k.ImageDateModified
		}
	}
	return r
}

func people(x *store.RemoteServer, l []dto.BaseItemPerson) []store.Person {
	var r []store.Person
	for n, p := range l {
		if strings.TrimSpace(p.Name) == "" {
			continue
		}
		q := store.Person{Name: p.Name, Role: p.Role, Type: p.Type, SortOrder: dto.P(n)}
		if p.PrimaryImageTag != "" {
			q.ImageURL = imageAddress(x, p.Id, dto.ImageTypePrimary, 0, p.PrimaryImageTag)
		}
		r = append(r, q)
	}
	return r
}
