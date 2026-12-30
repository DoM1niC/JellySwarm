// Package local liest und schreibt Metadaten neben den Medien: NFO-Dateien, collection.xml, playlist.xml und Bilddateien.
// Vorbild sind MediaBrowser.XbmcMetadata, MediaBrowser.LocalMetadata und der ImageSaver aus MediaBrowser.Providers.
package local

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// NfoProvider ist der Name des Anbieters in den Bibliotheksoptionen.
const NfoProvider = "Nfo"

const youTubeWatchURL = "https://www.youtube.com/watch?v="

// Image ist ein Bild, das als Datei gefunden wurde.
type Image struct {
	Type     dto.ImageType
	Path     string
	Size     int64
	Modified time.Time
}

// UserData ist der Wiedergabestand aus einer NFO-Datei; nil = steht nicht drin. Gilt für den Benutzer aus NfoOptions.
type UserData struct {
	Played     *bool
	PlayCount  *int
	LastPlayed *dto.Time
}

// Result ist der Inhalt einer Metadatendatei.
type Result struct {
	metadata.Result
	Path         string
	Images       []Image                // Bilddateien, auf die die Datei verweist (höchstens eine je Art)
	RemoteImages []metadata.RemoteImage // Adressen (höchstens eine je Art)
	UserData     *UserData
	Links        []LinkedChild // nur collection.xml und playlist.xml
}

// NfoOptions sind die Einstellungen aus xbmcmetadata.xml.
type NfoOptions struct {
	UserID                       dto.ID // Benutzer, dessen Wiedergabestand gelesen und geschrieben wird; leer = keiner
	ReleaseDateFormat            string // .NET-Schreibweise, leer = yyyy-MM-dd
	SaveImagePathsInNfo          bool
	EnableExtraThumbsDuplication bool
}

// DefaultNfoOptions sind die Vorgaben des Originals.
func DefaultNfoOptions() NfoOptions {
	return NfoOptions{ReleaseDateFormat: "yyyy-MM-dd", SaveImagePathsInNfo: true}
}

// NfoPaths nennt die Dateien, aus denen die Angaben zu einem Eintrag kommen können, in der Reihenfolge des Originals.
func NfoPaths(it *store.Item) []string {
	if it.Path == "" || !isFile(it.Path) {
		return nil
	}
	switch it.Kind {
	case kMovie, kVideo, kMusicVideo:
		return moviePaths(it)
	case kSeries:
		return []string{filepath.Join(it.Path, "tvshow.nfo")}
	case kSeason:
		return []string{filepath.Join(it.Path, "season.nfo")}
	case kEpisode:
		return []string{changeExt(it.Path, ".nfo")}
	case kMusicAlbum:
		return []string{filepath.Join(it.Path, "album.nfo")}
	case kMusicArtist:
		return []string{filepath.Join(it.Path, "artist.nfo")}
	}
	return nil
}

func moviePaths(it *store.Item) []string {
	var l []string
	dir, disc := ContainingFolder(it), it.Data.VideoType == dto.VideoTypeDvd || it.Data.VideoType == dto.VideoTypeBluRay
	if it.Data.VideoType == dto.VideoTypeDvd && !it.Data.IsPlaceHolder {
		l = append(l, filepath.Join(dir, "VIDEO_TS", "VIDEO_TS.nfo"))
	}
	// movie.nfo gilt nur für den Film selbst, nicht für Extras daneben
	if !it.IsInMixedFolder && it.Kind == kMovie {
		l = append(l, filepath.Join(dir, "movie.nfo"))
	}
	if disc && !it.Data.IsPlaceHolder {
		return append(l, filepath.Join(dir, filepath.Base(dir)+".nfo"))
	}
	return append(l, changeExt(it.Path, ".nfo"))
}

// FindNfo liefert die erste vorhandene NFO-Datei oder "".
func FindNfo(it *store.Item) string {
	for _, p := range NfoPaths(it) {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// NfoChanged meldet, ob die NFO-Datei nach dem letzten Speichern des Eintrags geändert wurde (eine Minute Spielraum für eigene Schreibvorgänge).
func NfoChanged(it *store.Item) bool {
	for _, p := range NfoPaths(it) {
		if st, err := os.Stat(p); err == nil {
			return st.ModTime().Sub(it.DateLastSaved.Time) > time.Minute
		}
	}
	return false
}

// ReadNfo sucht und liest die NFO-Datei eines Eintrags. Ohne Datei: (nil, nil). Bei Staffeln zählt für den Namen auch <namedseason> aus der
// tvshow.nfo im Staffelordner oder im Ordner der Serie (seriesPath, sonst leer).
func ReadNfo(ctx context.Context, it *store.Item, seriesPath string, o NfoOptions) (*Result, error) {
	var res *Result
	if p := FindNfo(it); p != "" {
		r, err := ReadNfoFile(ctx, p, it.Kind, it.IndexNumber, o)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		res = r
	}
	if it.Kind != kSeason || it.IndexNumber == nil || res != nil && res.Item.Name != "" {
		return res, nil
	}
	for _, dir := range []string{it.Path, seriesPath} {
		if dir == "" || !isFile(dir) {
			continue
		}
		p := filepath.Join(dir, "tvshow.nfo")
		b, err := readLimited(p, maxNfoSize)
		if err != nil {
			continue
		}
		if name := namedSeason(decodeText(b), *it.IndexNumber); name != "" {
			if res == nil {
				res = &Result{Path: p}
				res.Provider = NfoProvider
				res.Item = &store.Item{Kind: kSeason, IndexNumber: it.IndexNumber}
			}
			res.Item.Name = name
		}
		break
	}
	return res, nil
}

func namedSeason(xml string, number int) (name string) {
	root, _ := parseXML(cutAfterXML(xml))
	if root == nil {
		return ""
	}
	for e := range root.elements {
		if e.name != "namedseason" {
			continue
		}
		if n, ok := parseInt(e.attr("number")); ok && n == number && e.trimmed() != "" {
			name = e.content()
		}
	}
	return name
}

// cutAfterXML schneidet alles nach dem letzten schließenden Element ab; ohne ein solches ist das Ergebnis leer.
func cutAfterXML(xml string) string {
	if i := lastCloseTag(xml); i >= 0 {
		return xml[:i+1]
	}
	return ""
}

func lastCloseTag(xml string) int {
	i := strings.LastIndex(xml, "</")
	if i < 0 {
		return -1
	}
	j := strings.IndexByte(xml[i:], '>')
	if j < 0 {
		return -1
	}
	return i + j
}

// ReadNfoFile liest eine NFO-Datei für einen Eintrag der angegebenen Art. indexNumber ist die schon bekannte Nummer (Staffel, Folge).
// Kaputtes XML ist kein Fehler: es zählt, was bis zur Fehlerstelle dasteht.
func ReadNfoFile(ctx context.Context, path string, kind store.Kind, indexNumber *int, o NfoOptions) (*Result, error) {
	p := nfoParser{o: o, stat: os.Stat, layout: dateLayout(o.ReleaseDateFormat)}
	return p.file(ctx, path, kind, indexNumber)
}

type nfoParser struct {
	o      NfoOptions
	layout string
	stat   func(string) (fs.FileInfo, error)
}

func (p *nfoParser) file(ctx context.Context, path string, kind store.Kind, indexNumber *int) (*Result, error) {
	if kind == "" || path == "" {
		return nil, errors.New("Art und Datei müssen angegeben sein")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := readLimited(path, maxNfoSize)
	if err != nil {
		return nil, err
	}
	res := p.parse(decodeText(b), kind, indexNumber)
	res.Path = path
	return res, nil
}

func newResult(kind store.Kind, indexNumber *int) *Result {
	r := &Result{}
	r.Provider = NfoProvider
	r.Item = &store.Item{Kind: kind, IndexNumber: indexNumber}
	return r
}

func (p *nfoParser) parse(xml string, kind store.Kind, indexNumber *int) *Result {
	res := newResult(kind, indexNumber)
	switch kind {
	case kEpisode:
		p.episodes(xml, res)
	case kMovie, kVideo, kTrailer, kMusicVideo, kSeries:
		// Hinter dem XML darf eine Adresse stehen, oder die Datei besteht nur aus Adressen: http://kodi.wiki/view/NFO_files/movies
		end := lastCloseTag(xml)
		links(res.Item, xml[max(end, 0):])
		if end > 0 {
			p.root(xml[:end+1], res)
		}
	default:
		p.root(xml, res)
	}
	return res
}

// links sucht Anbieter-IDs in Adressen.
func links(it *store.Item, s string) {
	set := func(name, id string) {
		if id != "" {
			trySetProvider(it, name, id)
		}
	}
	set("Imdb", findImdbID(s))
	switch it.Kind {
	case kMovie:
		set("Tmdb", findIDAfter(s, "themoviedb.org/movie/"))
	case kSeries:
		set("Tmdb", findIDAfter(s, "themoviedb.org/tv/"))
		set("Tvdb", findIDAfter(s, "thetvdb.com/?tab=series&id="))
	}
}

func (p *nfoParser) root(xml string, res *Result) {
	root, err := parseXML(xml)
	if root == nil {
		return
	}
	if err != nil {
		slog.Debug("NFO-Datei ist kein gültiges XML", "fehler", err)
	}
	for e := range root.elements {
		p.element(e, res)
	}
}

// episodes liest eine Datei mit einem oder mehreren <episodedetails>-Blöcken. Kodi schreibt bei Dateien mit mehreren Folgen
// einen Block je Folge; die Reihenfolge ist nicht festgelegt.
func (p *nfoParser) episodes(xml string, res *Result) {
	const mark = "</episodedetails>"
	var blocks []string
	for {
		i := indexFold(xml, mark)
		if i < 0 {
			break
		}
		blocks = append(blocks, xml[:i+len(mark)])
		xml = xml[i+len(mark):]
	}
	if len(blocks) == 0 {
		blocks = []string{xml}
	}
	if len(blocks) == 1 {
		p.root(blocks[0], res)
		return
	}
	if len(blocks) > 1000 {
		blocks = blocks[:1000]
	}
	type part struct {
		xml string
		res *Result
	}
	parts := make([]part, len(blocks))
	for i, b := range blocks {
		parts[i] = part{b, newResult(kEpisode, nil)}
		p.root(b, parts[i].res)
	}
	slices.SortStableFunc(parts, func(a, b part) int {
		x, y := a.res.Item.IndexNumber, b.res.Item.IndexNumber
		if x == nil || y == nil {
			return cmp.Compare(btoi(x == nil), btoi(y == nil))
		}
		return cmp.Compare(*x, *y)
	})
	// Die Folge mit der kleinsten Nummer gibt den Ton an, die anderen steuern Titel, Beschreibung und die letzte Nummer bei
	it := res.Item
	p.root(parts[0].xml, res)
	for _, e := range parts[1:] {
		more := e.res.Item
		for _, f := range []struct{ to, from *string }{
			{&it.Name, &more.Name}, {&it.OriginalTitle, &more.OriginalTitle}, {&it.Overview, &more.Overview},
		} {
			if *f.from != "" {
				*f.to += " / " + *f.from
			}
		}
		if n := more.IndexNumber; n != nil {
			it.Data.IndexNumberEnd = dto.P(max(*n, cmp.Or(dto.V(it.Data.IndexNumberEnd), *n)))
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// indexFold sucht ein kleingeschriebenes ASCII-Wort ohne Rücksicht auf Groß-/Kleinschreibung.
func indexFold(s, low string) int {
	for from := 0; ; {
		i := strings.IndexByte(s[from:], low[0])
		if i < 0 || from+i+len(low) > len(s) {
			return -1
		}
		if from += i; strings.EqualFold(s[from:from+len(low)], low) {
			return from
		}
		from++
	}
}

func (p *nfoParser) element(e *node, res *Result) {
	it := res.Item
	switch it.Kind {
	case kMovie, kVideo, kTrailer, kMusicVideo:
		switch e.name {
		case "id":
			idElement(e, it)
			return
		case "set":
			if it.Kind == kMovie {
				trySetProvider(it, "TmdbCollection", e.attr("tmdbcolid"))
				setElement(e, it)
			}
			return
		case "artist":
			if v := e.trimmed(); v != "" && it.Kind == kMusicVideo {
				it.Artists = append(it.Artists, v)
			}
			return
		case "album":
			if v := e.trimmed(); v != "" && it.Kind == kMusicVideo {
				it.Album = v
			}
			return
		}
	case kSeries:
		switch e.name {
		case "id":
			idElement(e, it)
			return
		case "airs_dayofweek":
			it.Data.AirDays = airDays(e.content())
			return
		case "airs_time":
			it.Data.AirTime = e.trimmed()
			return
		case "status":
			if s := seriesStatus(e.trimmed()); s != "" {
				it.Data.Status = s
			}
			return
		case "namedseason":
			return
		}
	case kSeason:
		switch e.name {
		case "seasonnumber":
			setInt(&it.IndexNumber, e)
			return
		case "seasonname":
			it.Name = e.trimmed()
			return
		}
	case kEpisode:
		switch e.name {
		case "season":
			setInt(&it.ParentIndexNumber, e)
			return
		case "episode":
			setInt(&it.IndexNumber, e)
			return
		case "episodenumberend":
			setInt(&it.Data.IndexNumberEnd, e)
			return
		case "airsbefore_episode", "displayepisode":
			setInt(&it.Data.AirsBeforeEpisodeNumber, e)
			return
		case "airsafter_season", "displayafterseason":
			setInt(&it.Data.AirsAfterSeasonNumber, e)
			return
		case "airsbefore_season", "displayseason":
			setInt(&it.Data.AirsBeforeSeasonNumber, e)
			return
		case "showtitle":
			it.SeriesName = e.trimmed()
			return
		}
	}
	p.common(e, res)
}

func setInt(to **int, e *node) {
	if v, ok := parseInt(e.content()); ok {
		*to = &v
	}
}

// idElement liest <id>: Attribute TMDB, TVDB und IMDB, sonst der Inhalt, wenn er wie eine IMDb-ID aussieht.
func idElement(e *node, it *store.Item) {
	trySetProvider(it, "Tmdb", e.attr("TMDB"))
	trySetProvider(it, "Tvdb", e.attr("TVDB"))
	imdb := e.attr("IMDB")
	if v := e.content(); imdb == "" && strings.HasPrefix(v, "tt") {
		imdb = v
	}
	trySetProvider(it, "Imdb", imdb)
}

// setElement liest die Filmreihe: <set>Name</set> oder <set><name>Name</name></set>.
func setElement(e *node, it *store.Item) {
	for i := range e.nodes {
		switch n := &e.nodes[i]; n.kind {
		case nodeText:
			if v := strings.TrimSpace(n.text); v != "" {
				it.Data.TmdbCollectionName = v
				return
			}
		case nodeElement:
			if n.name == "name" {
				it.Data.TmdbCollectionName = n.trimmed()
			}
		}
	}
}

func airDays(s string) []string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	if strings.EqualFold(s, "Daily") {
		return dto.DayOfWeek("").Values()
	}
	if d, err := dto.ParseEnum[dto.DayOfWeek](s); err == nil {
		return []string{string(d)}
	}
	return []string{}
}

func seriesStatus(s string) dto.SeriesStatus {
	switch strings.ToLower(s) {
	case "":
		return ""
	case "pilot", "returning series", "returning":
		return dto.SeriesStatusContinuing
	case "cancelled", "canceled":
		return dto.SeriesStatusEnded
	}
	v, err := dto.ParseEnum[dto.SeriesStatus](s)
	if err != nil {
		slog.Info("Unbekannter Serienstatus in NFO-Datei", "status", s)
	}
	return v
}

func (r *Result) userData() *UserData {
	if r.UserData == nil {
		r.UserData = &UserData{}
	}
	return r.UserData
}

func (p *nfoParser) common(e *node, res *Result) {
	it := res.Item
	withUser := !p.o.UserID.IsEmpty()
	switch e.name {
	case "dateadded":
		if t, ok := parseDateTime(e.content()); ok {
			it.DateCreated = t
		}
	case "originaltitle":
		it.OriginalTitle = e.trimmed()
	case "name", "title", "localtitle":
		it.Name = e.trimmed()
	case "sortname":
		it.SortName = e.trimmed()
	case "criticrating":
		if v, ok := parseFloat(e.content()); ok {
			it.CriticRating = &v
		}
	case "sorttitle":
		it.ForcedSortName = e.trimmed()
	case "biography", "plot", "review":
		it.Overview = e.trimmed()
	case "language":
		it.PreferredMetadataLanguage = e.trimmed()
	case "watched":
		if v := strings.ToLower(e.trimmed()); withUser && (v == "true" || v == "1" || v == "false" || v == "0") {
			res.userData().Played = dto.P(v == "true" || v == "1")
		}
	case "playcount":
		if v, ok := parseInt(e.content()); ok && withUser {
			res.userData().PlayCount = &v
		}
	case "lastplayed":
		if t, ok := parseDateTime(e.content()); ok && withUser {
			res.userData().LastPlayed = &t
		}
	case "countrycode":
		it.PreferredMetadataCountryCode = e.trimmed()
	case "lockedfields":
		if v := e.trimmed(); v != "" {
			it.LockedFields = parseLockedFields(v)
		}
	case "tagline":
		it.Tagline = e.trimmed()
	case "country":
		if v := e.trimmed(); v != "" {
			it.ProductionLocations = splitTrimmed(v, "/")
		}
	case "mpaa":
		it.OfficialRating = e.trimmed()
	case "customrating":
		it.CustomRating = e.trimmed()
	case "runtime":
		setRuntimeMinutes(it, e.content())
	case "aspectratio":
		if v := e.trimmed(); v != "" && it.IsVideo() {
			it.Data.AspectRatio = v
		}
	case "lockdata":
		it.IsLocked = strings.EqualFold(e.trimmed(), "true")
	case "studio":
		it.Studios = addUnique(it.Studios, e.trimmed())
	case "director":
		for _, n := range splitNames(e.content()) {
			res.People = AddPerson(res.People, store.Person{Name: n, Type: dto.PersonKindDirector})
		}
	case "credits":
		for _, n := range splitTrimmed(e.content(), "/") {
			res.People = AddPerson(res.People, store.Person{Name: n, Type: dto.PersonKindWriter})
		}
	case "writer":
		for _, n := range splitNames(e.content()) {
			res.People = AddPerson(res.People, store.Person{Name: n, Type: dto.PersonKindWriter})
		}
	case "actor":
		res.People = AddPerson(res.People, personElement(e))
	case "trailer":
		addTrailer(it, trailerURL(e.trimmed()))
	case "displayorder":
		if v := e.trimmed(); v != "" && it.Is(kSeries, kBoxSet) {
			it.Data.DisplayOrder = v
		}
	case "year":
		if v, ok := parseInt(e.content()); ok && v > 1850 {
			it.ProductionYear = &v
		}
	case "rating":
		if v, ok := parseDecimal(strings.ReplaceAll(e.content(), ",", ".")); ok {
			it.CommunityRating = &v
		}
	case "ratings":
		ratingsElement(e, it)
	case "communityrating":
		if v, ok := parseDecimal(strings.ReplaceAll(e.content(), ",", ".")); ok && v <= 10 {
			it.CommunityRating = &v
		}
	case "aired", "formed", "premiered", "releasedate":
		if t, err := time.Parse(p.layout, e.trimmed()); err == nil {
			it.PremiereDate = dto.At(t)
			if it.ProductionYear == nil {
				it.ProductionYear = dto.P(it.PremiereDate.Year())
			}
		}
	case "enddate":
		if t, err := time.Parse(p.layout, e.trimmed()); err == nil {
			it.EndDate = dto.At(t)
		}
	case "genre":
		for _, g := range splitTrimmed(e.content(), "/") {
			it.Genres = addUnique(it.Genres, g)
		}
	case "style", "tag":
		it.Tags = addUnique(it.Tags, e.trimmed())
	case "fileinfo":
		if s := e.child("streamdetails"); s != nil && it.IsVideo() {
			streamDetails(s, it)
		}
	case "uniqueid":
		name := e.attr("type")
		trySetProvider(it, cmp.Or(providerForTag(it.Kind, name), name), e.content())
	case "thumb":
		p.thumb(e, res, false)
	case "fanart":
		if t := e.child("thumb"); t != nil {
			p.thumb(t, res, true)
		}
	default:
		if name := providerForTag(it.Kind, e.name); name != "" {
			trySetProvider(it, name, e.content())
		}
	}
}

func trailerURL(s string) string {
	for _, old := range []string{
		"plugin://plugin.video.youtube/?action=play_video&videoid=", "plugin://plugin.video.youtube/play/?video_id=",
	} {
		if len(s) > len(old) && strings.EqualFold(s[:len(old)], old) {
			return youTubeWatchURL + s[len(old):]
		}
	}
	return ""
}

// personElement liest <actor> (NFO) und <Person> (XML).
func personElement(e *node) store.Person {
	p := store.Person{Type: dto.PersonKindActor}
	for c := range e.elements {
		switch c.name {
		case "name", "Name":
			p.Name = c.trimmed()
		case "role", "Role":
			p.Role = c.trimmed()
		case "type", "Type":
			k, err := dto.ParseEnum[dto.PersonKind](c.trimmed())
			if err != nil {
				k = dto.PersonKindUnknown
			}
			p.Type = k
		case "order", "sortorder", "SortOrder":
			setInt(&p.SortOrder, c)
		case "thumb":
			p.ImageURL = c.trimmed()
		}
	}
	return p
}

// ratingsElement liest <ratings><rating name="…"><value>: Tomatometer gilt als Kritikerwertung, alles andere als Zuschauerwertung.
func ratingsElement(e *node, it *store.Item) {
	for r := range e.elements {
		if r.name != "rating" {
			continue
		}
		name := strings.ToLower(r.attr("name"))
		for v := range r.elements {
			if v.name != "value" {
				continue
			}
			f, ok := parseDecimal(v.content())
			if !ok {
				continue
			}
			if strings.Contains(name, "tomato") && !strings.Contains(name, "audience") {
				if !strings.Contains(name, "avg") {
					it.CriticRating = &f
				}
			} else {
				it.CommunityRating = &f
			}
		}
	}
}

func streamDetails(e *node, it *store.Item) {
	for s := range e.elements {
		for v := range s.elements {
			if s.name == "subtitle" && v.name == "language" {
				it.Data.HasSubtitles = true
			}
			if s.name != "video" {
				continue
			}
			switch v.name {
			case "format3d":
				set3DFormat(it, v.trimmed())
			case "aspect":
				it.Data.AspectRatio = v.trimmed()
			case "width":
				if n, ok := parseInt(v.content()); ok {
					it.Width = n
				}
			case "height":
				if n, ok := parseInt(v.content()); ok {
					it.Height = n
				}
			case "durationinseconds":
				if n, ok := parseInt(v.content()); ok {
					it.RunTimeTicks = dto.P(int64(n) * dto.TicksPerSecond)
				}
			}
		}
	}
}

func aspectType(s string) dto.ImageType {
	switch s {
	case "banner":
		return dto.ImageTypeBanner
	case "clearlogo":
		return dto.ImageTypeLogo
	case "discart":
		return dto.ImageTypeDisc
	case "landscape":
		return dto.ImageTypeThumb
	case "clearart":
		return dto.ImageTypeArt
	case "fanart":
		return dto.ImageTypeBackdrop
	}
	return dto.ImageTypePrimary
}

// thumb übernimmt ein Bild aus <thumb>. Anders als im Original zählen nur http(s)-Adressen und Dateien mit Bildendung: eine NFO-Datei
// könnte sonst jede für den Server lesbare Datei als Bild ausliefern lassen.
func (p *nfoParser) thumb(e *node, res *Result, fanart bool) {
	aspect := e.attr("aspect")
	if strings.TrimSpace(aspect) == "" {
		if aspect = "poster"; fanart { // Sonarr schreibt Poster ohne aspect
			aspect = "fanart"
		}
	}
	val := e.trimmed()
	if val == "" || strings.Contains(aspect, ".") { // „season01.poster“ gehört nicht zum Eintrag selbst
		return
	}
	t := aspectType(aspect)
	if filepath.IsAbs(val) {
		if slices.ContainsFunc(res.Images, func(b Image) bool { return b.Type == t }) || !IsImageFile(val) {
			return
		}
		st, err := p.stat(val)
		if err != nil || !st.Mode().IsRegular() {
			slog.Warn("Bild aus NFO-Datei fehlt", "bild", val, "eintrag", res.Item.Name)
			return
		}
		res.Images = append(res.Images, Image{Type: t, Path: val, Size: st.Size(), Modified: st.ModTime()})
		return
	}
	u, err := url.Parse(val)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return
	}
	if !slices.ContainsFunc(res.RemoteImages, func(b metadata.RemoteImage) bool { return b.Type == t }) {
		res.RemoteImages = append(res.RemoteImages, metadata.RemoteImage{Provider: NfoProvider, URL: val, Type: t})
	}
}
