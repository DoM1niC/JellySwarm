package local

import (
	"bytes"
	"cmp"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// UpdateType sagt, was sich an einem Eintrag geändert hat (ItemUpdateType).
type UpdateType int

const (
	UpdateNone             UpdateType = 1
	UpdateMetadataImport   UpdateType = 2
	UpdateImage            UpdateType = 4
	UpdateMetadataDownload UpdateType = 8
	UpdateMetadataEdit     UpdateType = 16
)

// SaveData ist, was außer dem Eintrag selbst in die Dateien geschrieben wird. Was fehlt, bleibt weg.
type SaveData struct {
	Item        *store.Item
	People      []store.Person
	PersonImage func(name string) string // Pfad oder Adresse des Personenbildes, leer = keines
	MapPath     func(path string) string // Pfadersetzung aus der Konfiguration (PathSubstitutions)
	Streams     []dto.MediaStream
	Tracks      []*store.Item // Titel eines Albums
	Albums      []*store.Item // Alben eines Künstlers
	LinkedPaths []string      // Pfade der Einträge einer Sammlung oder Wiedergabeliste, in deren Reihenfolge
	UserData    *dto.UserItemDataDto
	Language    string // bevorzugte Sprache des Eintrags, falls er selbst keine nennt
}

// Elemente, die immer neu geschrieben werden; alles andere bleibt aus einer vorhandenen Datei erhalten.
var commonTags = func() map[string]bool {
	m := map[string]bool{}
	for t := range strings.FieldsSeq(`plot customrating lockdata dateadded title rating year sorttitle mpaa aspectratio collectionnumber tmdbid
		rottentomatoesid language tvcomid tagline studio genre tag runtime actor criticrating fileinfo director writer trailer premiered
		releasedate outline id credits originaltitle originallanguage watched playcount lastplayed art resume biography formed review style
		imdbid imdb_id country audiodbalbumid audiodbartistid enddate lockedfields zap2itid tvrageid musicbrainzartistid
		musicbrainzalbumartistid musicbrainzalbumid musicbrainzreleasegroupid tvdbid collectionitem isuserfavorite userrating countrycode`) {
		m[t] = true
	}
	return m
}()

var ownTags = map[store.Kind]string{
	kMovie: "album artist set id", kSeries: "id episodeguide season episode status displayorder", kSeason: "seasonnumber",
	kEpisode:    "aired season episode episodenumberend airsafter_season airsbefore_episode airsbefore_season displayseason displayepisode showtitle",
	kMusicAlbum: "track artist albumartist", kMusicArtist: "album disbanded",
}

func nfoRoot(k store.Kind) string {
	switch k {
	case kMovie, kVideo, kTrailer:
		return "movie"
	case kMusicVideo:
		return "musicvideo"
	case kSeries:
		return "tvshow"
	case kSeason:
		return "season"
	case kEpisode:
		return "episodedetails"
	case kMusicAlbum:
		return "album"
	case kMusicArtist:
		return "artist"
	}
	return ""
}

// NfoSavePath ist die Datei, in die geschrieben wird; leer, wenn es für die Art keine NFO-Datei gibt.
func NfoSavePath(it *store.Item) string {
	if it.Kind == kTrailer {
		return changeExt(it.Path, ".nfo")
	}
	if l := NfoPaths(it); len(l) > 0 {
		return l[0]
	}
	return ""
}

// NfoEnabledFor meldet, ob nach einer Änderung eine NFO-Datei zu schreiben ist (die Bibliotheksoption prüft der Aufrufer).
func NfoEnabledFor(it *store.Item, u UpdateType, o NfoOptions) bool {
	if !SupportsLocalMetadata(it) || nfoRoot(it.Kind) == "" || it.IsVideo() && it.Kind != kEpisode && it.ExtraType != nil {
		return false
	}
	least := UpdateMetadataDownload
	if o.SaveImagePathsInNfo {
		least = UpdateImage
	}
	if u >= least {
		return true
	}
	if it.Kind == kSeason && u >= UpdateMetadataImport {
		_, err := os.Stat(NfoSavePath(it))
		return err == nil
	}
	return false
}

// SaveNfo schreibt die NFO-Datei eines Eintrags. Ist der Inhalt unverändert, bleibt die Datei liegen.
func SaveNfo(d *SaveData, o NfoOptions) error {
	path := NfoSavePath(d.Item)
	if path == "" {
		return errors.New("für diese Art gibt es keine NFO-Datei: " + string(d.Item.Kind))
	}
	old, err := readLimited(path, maxNfoSize)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // eine unlesbare Datei nicht überschreiben
	}
	return replaceFile(path, old, RenderNfo(d, old, o))
}

// replaceFile schreibt atomar und nur bei geändertem Inhalt.
func replaceFile(path string, old, content []byte) error {
	if old != nil && bytes.Equal(old, content) {
		return nil
	}
	return writeAtomic(path, content)
}

// writeAtomic schreibt über eine Hilfsdatei im selben Ordner. Rechte einer vorhandenen Datei bleiben, Verweise werden nicht ersetzt.
func writeAtomic(path string, content []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	dir, mode := filepath.Dir(path), fs.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".instant-*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

var htmlTag = regexp.MustCompile(`<(.|\n)*?>`)

// RenderNfo erzeugt den Inhalt der NFO-Datei; unbekannte Elemente aus old bleiben erhalten.
func RenderNfo(d *SaveData, old []byte, o NfoOptions) []byte {
	it := d.Item
	w := newXMLWriter(nfoRoot(it.Kind))
	r := &nfoRenderer{xmlWriter: w, d: d, it: it, o: o, order: collate.New(language.Und).CompareString, layout: dateLayout(o.ReleaseDateFormat)}
	r.common()
	r.custom()
	if it.IsVideo() {
		r.mediaInfo()
	}
	if len(old) > 0 {
		r.keepUnknown(old)
	}
	return w.bytes()
}

type nfoRenderer struct {
	*xmlWriter
	d      *SaveData
	it     *store.Item
	o      NfoOptions
	order  func(a, b string) int
	layout string
}

func (r *nfoRenderer) optional(name, value string) {
	if strings.TrimSpace(value) != "" {
		r.element(name, value)
	}
}

func (r *nfoRenderer) date(name string, t dto.Time) {
	if !t.IsZero() {
		r.element(name, t.Format(r.layout))
	}
}

func (r *nfoRenderer) list(name string, values []string) {
	l := make([]string, len(values))
	for i, v := range values {
		l[i] = strings.TrimSpace(v)
	}
	slices.SortStableFunc(l, r.order)
	for _, v := range l {
		r.element(name, v)
	}
}

func (r *nfoRenderer) names(k dto.PersonKind) []string {
	var l []string
	for _, p := range r.d.People {
		if isPersonType(p, k) {
			l = addUnique(l, strings.TrimSpace(p.Name))
		}
	}
	return l
}

func isPersonType(p store.Person, k dto.PersonKind) bool {
	return p.Type == k || strings.EqualFold(p.Role, string(k))
}

func lowerBool(v bool) string { return strconv.FormatBool(v) }

func titleBool(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

func (r *nfoRenderer) common() {
	it := r.it
	overview := strings.ReplaceAll(strings.TrimSpace(htmlTag.ReplaceAllString(it.Overview, "")), "&quot;", "'")
	switch it.Kind {
	case kMusicArtist:
		r.element("biography", overview)
	case kMusicAlbum:
		r.element("review", overview)
	default:
		r.element("plot", overview)
	}
	if !it.IsVideo() {
		r.element("outline", overview)
	}
	r.optional("customrating", it.CustomRating)
	r.element("lockdata", lowerBool(it.IsLocked))
	if len(it.LockedFields) > 0 {
		r.element("lockedfields", joinFields(it.LockedFields))
	}
	created := it.DateCreated
	if created.IsZero() {
		r.element("dateadded", "0001-01-01 00:00:00")
	} else {
		r.element("dateadded", created.Format("2006-01-02 15:04:05"))
	}
	r.element("title", it.Name)
	r.optional("originaltitle", it.OriginalTitle)
	r.optional("originallanguage", it.OriginalLanguage)
	r.list("director", r.names(dto.PersonKindDirector))
	writers := r.names(dto.PersonKindWriter)
	r.list("writer", writers)
	r.list("credits", writers)
	trailers := slices.Clone(it.Data.RemoteTrailers)
	slices.SortStableFunc(trailers, func(a, b store.Trailer) int { return r.order(strings.TrimSpace(a.Url), strings.TrimSpace(b.Url)) })
	for _, t := range trailers {
		url := t.Url
		if len(url) >= len(youTubeWatchURL) && strings.EqualFold(url[:len(youTubeWatchURL)], youTubeWatchURL) {
			url = "plugin://plugin.video.youtube/play/?video_id=" + url[len(youTubeWatchURL):] // so erwartet es Kodi
		}
		r.element("trailer", url)
	}
	if it.CommunityRating != nil {
		r.element("rating", formatFloat(*it.CommunityRating))
	}
	if it.ProductionYear != nil {
		r.integer("year", *it.ProductionYear)
	}
	r.optional("sorttitle", it.ForcedSortName)
	r.optional("mpaa", it.OfficialRating)
	if it.IsVideo() {
		r.optional("aspectratio", it.Data.AspectRatio)
	}

	written := map[string]bool{}
	id := func(tag, provider string) {
		if v := it.Provider(provider); v != "" {
			r.element(tag, v)
			written[strings.ToLower(provider)] = true
		}
	}
	id("collectionnumber", "TmdbCollection")
	if it.Kind == kSeries {
		id("imdb_id", "Imdb")
	} else {
		id("imdbid", "Imdb")
		id("tvdbid", "Tvdb")
	}
	id("tmdbid", "Tmdb")
	r.optional("language", it.PreferredMetadataLanguage)
	r.optional("countrycode", it.PreferredMetadataCountryCode)
	switch it.Kind {
	case kEpisode: // steht als <aired> weiter unten
	case kMusicArtist:
		r.date("formed", it.PremiereDate)
	default:
		r.date("premiered", it.PremiereDate)
		r.date("releasedate", it.PremiereDate)
	}
	if it.Kind != kEpisode {
		r.date("enddate", it.EndDate)
	}
	if it.CriticRating != nil {
		r.element("criticrating", formatFloat(*it.CriticRating))
	}
	if it.Is(kSeries, kBoxSet) {
		r.optional("displayorder", it.Data.DisplayOrder)
	}
	if t := it.RunTimeTicks; t != nil {
		r.integer("runtime", int(math.RoundToEven(dto.FromTicks(*t).Minutes())))
	}
	r.optional("tagline", it.Tagline)
	r.list("country", it.ProductionLocations)
	r.list("genre", it.Genres)
	r.list("studio", it.Studios)
	if it.Is(kMusicAlbum, kMusicArtist) {
		r.list("style", it.Tags)
	} else {
		r.list("tag", it.Tags)
	}
	for _, p := range []string{"AudioDbArtist", "AudioDbAlbum", "Zap2It", "MusicBrainzAlbum", "MusicBrainzAlbumArtist", "MusicBrainzArtist",
		"MusicBrainzReleaseGroup", "TvRage"} {
		id(strings.ToLower(p)+"id", p)
	}
	for _, k := range slices.SortedFunc(maps.Keys(it.ProviderIDs), r.order) {
		if tag := strings.ToLower(k) + "id"; !written[strings.ToLower(k)] && it.ProviderIDs[k] != "" && validName(tag) {
			r.element(tag, it.ProviderIDs[k])
		}
	}
	if r.o.SaveImagePathsInNfo {
		r.images()
	}
	r.userData()
	if !it.Is(kMusicAlbum, kMusicArtist) {
		r.actors()
	}
}

func joinFields(l []dto.MetadataField) string {
	s := make([]string, len(l))
	for i, f := range l {
		s[i] = string(f)
	}
	return strings.Join(s, "|")
}

func (r *nfoRenderer) mapPath(p string) string {
	if r.d.MapPath != nil && isFile(p) {
		return r.d.MapPath(p)
	}
	return p
}

func (r *nfoRenderer) images() {
	r.start("art")
	if b := r.it.Image(dto.ImageTypePrimary, 0); b != nil {
		r.element("poster", r.mapPath(b.Path))
	}
	backdrops := r.it.ImagesOf(dto.ImageTypeBackdrop)
	slices.SortStableFunc(backdrops, func(a, b store.Image) int { return r.order(strings.TrimSpace(a.Path), strings.TrimSpace(b.Path)) })
	for _, b := range backdrops {
		r.element("fanart", r.mapPath(b.Path))
	}
	r.end()
}

func (r *nfoRenderer) userData() {
	u := r.d.UserData
	if u == nil || r.o.UserID.IsEmpty() || r.it.IsFolder || r.it.Is(kSeries, kSeason, kMusicAlbum) {
		return
	}
	r.element("isuserfavorite", lowerBool(u.IsFavorite))
	if u.Rating != nil {
		r.element("userrating", strconv.FormatFloat(*u.Rating, 'f', -1, 64))
	}
	r.integer("playcount", u.PlayCount)
	r.element("watched", lowerBool(u.Played))
	if u.LastPlayedDate != nil && !u.LastPlayedDate.IsZero() {
		r.element("lastplayed", u.LastPlayedDate.Format("2006-01-02 15:04:05"))
	}
	seconds := func(ticks int64) string {
		return strconv.FormatFloat(float64(ticks)/float64(dto.TicksPerSecond), 'f', -1, 64)
	}
	r.start("resume")
	r.element("position", seconds(u.PlaybackPositionTicks))
	r.element("total", seconds(dto.V(r.it.RunTimeTicks)))
	r.end()
}

func (r *nfoRenderer) actors() {
	people := slices.Clone(r.d.People)
	slices.SortStableFunc(people, func(a, b store.Person) int {
		return cmp.Or(cmp.Compare(dto.V(a.SortOrder), dto.V(b.SortOrder)), r.order(strings.TrimSpace(a.Name), strings.TrimSpace(b.Name)))
	})
	for _, p := range people {
		if isPersonType(p, dto.PersonKindDirector) || isPersonType(p, dto.PersonKindWriter) {
			continue
		}
		r.start("actor")
		r.optional("name", p.Name)
		r.optional("role", p.Role)
		if p.Type != "" && p.Type != dto.PersonKindUnknown {
			r.element("type", string(p.Type))
		}
		if p.SortOrder != nil {
			r.integer("sortorder", *p.SortOrder)
		}
		if r.o.SaveImagePathsInNfo && r.d.PersonImage != nil {
			if b := r.d.PersonImage(p.Name); b != "" {
				r.element("thumb", r.mapPath(b))
			}
		}
		r.end()
	}
}

func (r *nfoRenderer) optInt(name string, v *int) {
	if v != nil {
		r.integer(name, *v)
	}
}

func (r *nfoRenderer) custom() {
	it := r.it
	switch it.Kind {
	case kMovie, kVideo, kTrailer, kMusicVideo:
		r.optional("id", it.Provider("Imdb"))
		if it.Kind == kMusicVideo {
			r.list("artist", it.Artists)
			r.optional("album", it.Album)
		}
		if it.Kind == kMovie && it.Data.TmdbCollectionName != "" {
			r.start("set")
			r.element("name", it.Data.TmdbCollectionName)
			r.end()
		}
	case kSeries:
		if id := it.Provider("Tvdb"); id != "" {
			r.element("id", id)
			lang := cmp.Or(it.PreferredMetadataLanguage, r.d.Language, "en")
			r.start("episodeguide")
			r.element("url", "http://www.thetvdb.com/api/1D62F2F90030C444/series/"+id+"/all/"+lang+".zip", attr{"cache", id + ".xml"})
			r.end()
		}
		r.element("season", "-1")
		r.element("episode", "-1")
		r.optional("status", string(it.Data.Status))
	case kSeason:
		r.optInt("seasonnumber", it.IndexNumber)
	case kEpisode:
		r.episode()
	case kMusicAlbum:
		r.list("artist", it.Artists)
		r.list("albumartist", it.AlbumArtists)
		r.tracks()
	case kMusicArtist:
		r.date("disbanded", it.EndDate)
		r.albums()
	}
}

func (r *nfoRenderer) episode() {
	it, d := r.it, &r.it.Data
	r.element("showtitle", it.SeriesName)
	r.optInt("episode", it.IndexNumber)
	r.optInt("episodenumberend", d.IndexNumberEnd)
	r.optInt("season", it.ParentIndexNumber)
	r.date("aired", it.PremiereDate)
	if dto.V(it.ParentIndexNumber) != 0 {
		return
	}
	set := func(name string, v *int) {
		if v != nil && *v != -1 {
			r.integer(name, *v)
		}
	}
	set("airsafter_season", d.AirsAfterSeasonNumber)
	set("airsbefore_episode", d.AirsBeforeEpisodeNumber)
	set("airsbefore_season", d.AirsBeforeSeasonNumber)
	set("displayepisode", d.AirsBeforeEpisodeNumber)
	set("displayseason", cmp.Or(d.AirsAfterSeasonNumber, d.AirsBeforeSeasonNumber, it.ParentIndexNumber))
}

func sortNameOrName(it *store.Item) string {
	return strings.TrimSpace(cmp.Or(strings.TrimSpace(it.SortName), it.Name))
}

func (r *nfoRenderer) tracks() {
	l := slices.Clone(r.d.Tracks)
	slices.SortStableFunc(l, func(a, b *store.Item) int {
		return cmp.Or(cmp.Compare(dto.V(a.ParentIndexNumber), dto.V(b.ParentIndexNumber)), cmp.Compare(dto.V(a.IndexNumber), dto.V(b.IndexNumber)),
			r.order(sortNameOrName(a), sortNameOrName(b)))
	})
	for _, t := range l {
		r.start("track")
		r.optInt("disc", dto.NonZero(dto.V(t.ParentIndexNumber)))
		r.optInt("position", dto.NonZero(dto.V(t.IndexNumber)))
		r.optional("title", t.Name)
		if t.RunTimeTicks != nil {
			s := *t.RunTimeTicks / dto.TicksPerSecond
			r.element("duration", pad2(s/60%60)+":"+pad2(s%60))
		}
		r.end()
	}
}

func pad2(v int64) string {
	if v < 10 {
		return "0" + strconv.FormatInt(v, 10)
	}
	return strconv.FormatInt(v, 10)
}

func (r *nfoRenderer) albums() {
	l := slices.Clone(r.d.Albums)
	slices.SortStableFunc(l, func(a, b *store.Item) int {
		return cmp.Or(cmp.Compare(dto.V(a.ProductionYear), dto.V(b.ProductionYear)), r.order(sortNameOrName(a), sortNameOrName(b)))
	})
	for _, a := range l {
		r.start("album")
		r.optional("title", a.Name)
		r.optInt("year", a.ProductionYear)
		r.end()
	}
}

func (r *nfoRenderer) mediaInfo() {
	r.start("fileinfo")
	r.start("streamdetails")
	for i := range r.d.Streams {
		r.stream(&r.d.Streams[i])
	}
	r.end()
	r.end()
}

func (r *nfoRenderer) stream(s *dto.MediaStream) {
	r.start(strings.ToLower(string(s.Type)))
	if codec := s.Codec; codec != "" {
		tag := strings.ToLower(s.CodecTag)
		for _, c := range []string{"divx", "xvid"} {
			if strings.Contains(tag, c) {
				codec = c
			}
		}
		r.element("codec", codec)
		r.element("micodec", codec)
	}
	r.optInt("bitrate", s.BitRate)
	r.optInt("width", s.Width)
	r.optInt("height", s.Height)
	if s.AspectRatio != "" {
		r.element("aspect", s.AspectRatio)
		r.element("aspectratio", s.AspectRatio)
	}
	rate := s.RealFrameRate
	if s.AverageFrameRate != nil && *s.AverageFrameRate < 1000 {
		rate = s.AverageFrameRate
	}
	if rate != nil {
		r.element("framerate", formatFloat(*rate))
	}
	if s.Language != "" {
		language := s.Language // in der Datenbank steht ger, das Original rechnet es beim Lesen in deu um
		if t, ok := localize.ISO6392T(language); ok {
			language = t
		}
		r.element("language", language)
	}
	if s.IsInterlaced {
		r.element("scantype", "interlaced")
	} else {
		r.element("scantype", "progressive")
	}
	r.optInt("channels", s.Channels)
	r.optInt("samplingrate", s.SampleRate)
	r.element("default", titleBool(s.IsDefault))
	r.element("forced", titleBool(s.IsForced))
	if s.IsOriginal {
		r.element("original", "True")
	}
	if s.Type == dto.MediaStreamTypeVideo {
		if t := r.it.RunTimeTicks; t != nil {
			sec := *t / dto.TicksPerSecond
			r.element("duration", strconv.FormatInt(sec/60, 10))
			r.element("durationinseconds", strconv.FormatInt(sec, 10))
		}
		if f := name3DFormat(r.it.Data.Video3DFormat); f != "" {
			r.element("format3d", f)
		}
	}
	r.end()
}

// keepUnknown übernimmt Elemente, die dieser Server nicht selbst schreibt.
func (r *nfoRenderer) keepUnknown(old []byte) {
	root, err := parseXML(decodeText(old))
	if err != nil {
		slog.Error("Vorhandene NFO-Datei ist fehlerhaft", "eintrag", r.it.Path, "fehler", err)
	}
	if root == nil {
		return
	}
	root.tidy()
	kind := r.it.Kind
	if r.it.IsVideo() && kind != kEpisode {
		kind = kMovie
	}
	used := map[string]bool{}
	for t := range strings.FieldsSeq(ownTags[kind]) {
		used[t] = true
	}
	for k := range r.it.ProviderIDs {
		used[strings.ToLower(k)+"id"] = true
	}
	for e := range root.elements {
		if n := strings.ToLower(e.name); !commonTags[n] && !used[n] {
			r.copyNode(e)
		}
	}
}
