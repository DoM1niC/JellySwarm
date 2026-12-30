package local

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Kurznamen der Arten, die hier ständig vorkommen.
const (
	kMovie       = dto.BaseItemKindMovie
	kVideo       = dto.BaseItemKindVideo
	kTrailer     = dto.BaseItemKindTrailer
	kMusicVideo  = dto.BaseItemKindMusicVideo
	kSeries      = dto.BaseItemKindSeries
	kSeason      = dto.BaseItemKindSeason
	kEpisode     = dto.BaseItemKindEpisode
	kMusicAlbum  = dto.BaseItemKindMusicAlbum
	kMusicArtist = dto.BaseItemKindMusicArtist
	kBoxSet      = dto.BaseItemKindBoxSet
	kPlaylist    = dto.BaseItemKindPlaylist
	kPerson      = dto.BaseItemKindPerson
	kPhoto       = dto.BaseItemKindPhoto
)

// parseInt liest wie int.TryParse mit NumberStyles.Integer.
func parseInt(s string) (int, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int(v), err == nil
}

// parseDecimal liest wie float.TryParse mit AllowDecimalPoint: nur Ziffern und ein Punkt.
func parseDecimal(s string) (float64, bool) {
	if s = strings.TrimSpace(s); s == "" || strings.Trim(s, "0123456789.") != "" {
		return 0, false
	}
	return parseFloat(s)
}

// parseFloat liest eine endliche Zahl mit Punkt; Tausenderkommas sind wie im Original erlaubt.
func parseFloat(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if strings.ContainsAny(s, "xXpP_") {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 32)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	v, _ = strconv.ParseFloat(s, 64) // ohne den Umweg über float32, damit 7.6 auch 7.6 bleibt
	return v, true
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 32) }

var dateTimeLayouts = []string{
	"2006-01-02 15:04:05", "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04:05Z07:00",
	"01/02/2006 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02T15:04Z07:00", "2006-01-02",
	"1/2/2006 15:04:05", "1/2/2006 3:04:05 PM", "1/2/2006 3:04 PM", "1/2/2006 15:04", "1/2/2006",
	"2006/01/02 15:04:05", "2006/01/02", "2 Jan 2006 15:04:05", "2 Jan 2006", "2 January 2006", "Jan 2, 2006", "January 2, 2006",
	time.RFC1123, time.RFC1123Z,
}

// parseDateTime entspricht DateTime.TryParse mit InvariantCulture; ohne Zone gilt UTC.
func parseDateTime(s string) (dto.Time, bool) {
	s = strings.TrimSpace(s)
	for _, l := range dateTimeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return dto.At(t), true
		}
	}
	return dto.Time{}, false
}

var dotnetTokens = strings.NewReplacer("yyyy", "2006", "yy", "06", "MMMM", "January", "MMM", "Jan", "MM", "01", "M", "1", "dddd", "Monday",
	"ddd", "Mon", "dd", "02", "d", "2", "HH", "15", "hh", "03", "h", "3", "mm", "04", "m", "4", "ss", "05", "s", "5", "tt", "PM")

// dateLayout übersetzt ein .NET-Datumsformat aus der Konfiguration.
func dateLayout(format string) string {
	if format == "" || format == "yyyy-MM-dd" {
		return time.DateOnly
	}
	return dotnetTokens.Replace(format)
}

// Obergrenzen je Liste. Jeder neue Wert wird mit allen vorhandenen verglichen; ohne Grenze beschäftigt eine präparierte Datei den Server
// minutenlang.
const (
	maxValues    = 2000
	maxPeople    = 5000
	maxProviders = 200
)

func addUnique(list []string, name string) []string {
	if name == "" || len(list) >= maxValues || slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, name) }) {
		return list
	}
	return append(list, name)
}

func addTrailer(it *store.Item, url string) {
	if url == "" || len(it.Data.RemoteTrailers) >= maxValues || slices.ContainsFunc(it.Data.RemoteTrailers, func(t store.Trailer) bool { return strings.EqualFold(t.Url, url) }) {
		return
	}
	it.Data.RemoteTrailers = append(it.Data.RemoteTrailers, store.Trailer{Url: url})
}

func splitTrimmed(s, sep string) []string {
	var l []string
	for p := range strings.SplitSeq(s, sep) {
		if p = strings.TrimSpace(p); p != "" {
			l = append(l, p)
		}
	}
	return l
}

// splitNames trennt an „|“ und „;“, am Komma nur, wenn beide fehlen („Matthew, Jr.“).
func splitNames(s string) []string {
	if !strings.ContainsAny(s, "|;") {
		return splitTrimmed(s, ",")
	}
	return splitTrimmed(strings.ReplaceAll(s, ";", "|"), "|")
}

func parseLockedFields(s string) []dto.MetadataField {
	var l []dto.MetadataField
	for _, p := range splitTrimmed(s, "|") {
		if f, err := dto.ParseEnum[dto.MetadataField](p); err == nil {
			l = append(l, f)
		}
	}
	return l
}

var formats3D = map[string]dto.Video3DFormat{
	"HSBS": dto.Video3DFormatHalfSideBySide, "HTAB": dto.Video3DFormatHalfTopAndBottom, "FTAB": dto.Video3DFormatFullTopAndBottom,
	"FSBS": dto.Video3DFormatFullSideBySide, "MVC": dto.Video3DFormatMVC,
}

func set3DFormat(it *store.Item, s string) {
	if f, ok := formats3D[strings.ToUpper(s)]; ok && it.IsVideo() {
		it.Data.Video3DFormat = f
	}
}

func name3DFormat(f dto.Video3DFormat) string {
	for k, v := range formats3D {
		if v == f {
			return k
		}
	}
	return ""
}

func setRuntimeMinutes(it *store.Item, s string) {
	s, _, _ = strings.Cut(s, " ")
	if m, ok := parseInt(s); ok {
		it.RunTimeTicks = dto.P(int64(m) * 60 * dto.TicksPerSecond)
	}
}

// Anbieter, deren Namen in fester Schreibweise abgelegt werden: MetadataProvider des Originals und die Anbieter seiner üblichen Plugins.
var providerNames = func() map[string]string {
	m := map[string]string{}
	for _, n := range []string{
		"Custom", "Imdb", "Tmdb", "Tvdb", "Tvcom", "TmdbCollection", "MusicBrainzAlbum", "MusicBrainzAlbumArtist", "MusicBrainzArtist",
		"MusicBrainzReleaseGroup", "Zap2It", "TvRage", "AudioDbArtist", "AudioDbAlbum", "MusicBrainzTrack", "TvMaze", "MusicBrainzRecording",
		"AniList", "AniDB", "IMVDb", "ISBN", "GoogleBooks", "ComicVine",
	} {
		m[strings.ToLower(n)] = n
	}
	return m
}()

// idTags nennt je Art die Anbieter, deren Element „<name>id“ gelesen wird (GetExternalIdInfos).
var idTags = map[store.Kind][]string{
	kMovie:       {"Imdb", "Tmdb", "TmdbCollection", "Tvdb", "AniList", "AniDB"},
	kVideo:       {"Imdb", "Tmdb", "Tvdb"},
	kTrailer:     {"Imdb", "Tmdb", "TmdbCollection"},
	kMusicVideo:  {"Imdb", "IMVDb", "TmdbCollection"},
	kSeries:      {"Imdb", "Tmdb", "Tvdb", "Zap2It", "TvRage", "TvMaze", "AniList", "AniDB"},
	kSeason:      {"Tmdb", "Tvdb", "TvMaze", "AniList", "AniDB"},
	kEpisode:     {"Imdb", "Tmdb", "Tvdb", "TvMaze", "TvRage", "AniDB"},
	kMusicAlbum:  {"AudioDbAlbum", "AudioDbArtist", "MusicBrainzAlbum", "MusicBrainzAlbumArtist", "MusicBrainzArtist", "MusicBrainzReleaseGroup"},
	kMusicArtist: {"AudioDbArtist", "MusicBrainzArtist"},
	kBoxSet:      {"Imdb", "Tmdb", "TmdbCollection", "Tvdb"},
}

var idAliases = map[string]string{"collectionnumber": "TmdbCollection", "tmdbcolid": "TmdbCollection", "tmdbcol": "TmdbCollection", "imdb_id": "Imdb"}

// providerForTag ordnet einem Element- oder uniqueid-Namen den Anbieter zu; leer = kein ID-Element.
func providerForTag(k store.Kind, tag string) string {
	tag = strings.ToLower(tag)
	if p := idAliases[tag]; p != "" {
		return p
	}
	if key, ok := strings.CutSuffix(tag, "id"); ok {
		for _, p := range idTags[k] {
			if strings.EqualFold(p, key) {
				return p
			}
		}
	}
	return ""
}

var imdbID = regexp.MustCompile(`(?i)^(tt|nm|co|ev|ch|ni)?[0-9]+$`)

// ValidProviderID entspricht ProviderIdsExtensions.IsValidProviderId.
func ValidProviderID(name, value string) bool {
	value = strings.TrimSpace(value)
	if strings.TrimSpace(name) == "" || value == "" {
		return false
	}
	switch strings.ToLower(name) {
	case "imdb":
		return imdbID.MatchString(value)
	case "tmdb", "tmdbcollection", "audiodbartist", "audiodbalbum":
		v, err := strconv.ParseUint(value, 10, 31)
		return err == nil && v > 0
	case "musicbrainzalbum", "musicbrainzalbumartist", "musicbrainzartist", "musicbrainzreleasegroup", "musicbrainzrecording", "musicbrainztrack":
		_, err := dto.ParseID(value)
		return err == nil
	}
	return true
}

// trySetProvider übernimmt eine Anbieter-ID, wenn sie zum Anbieter passt.
func trySetProvider(it *store.Item, name, value string) {
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)
	if strings.Contains(name, "=") || !ValidProviderID(name, value) {
		return
	}
	if n := providerNames[strings.ToLower(name)]; n != "" {
		name = n
	}
	if len(it.ProviderIDs) < maxProviders || it.Provider(name) != "" {
		it.SetProvider(name, value)
	}
}

// findImdbID entspricht ProviderIdParsers.TryFindImdbId: tt und 7 bis 8 Ziffern.
func findImdbID(s string) string {
	for len(s) >= 9 {
		p := strings.Index(s, "tt")
		if p < 0 {
			return ""
		}
		s = s[p:]
		i := 2
		for i < min(len(s), 10) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i >= 9 {
			return s[:i]
		}
		s = s[i:]
	}
	return ""
}

func findIDAfter(s, mark string) string {
	_, s, ok := strings.Cut(s, mark)
	if !ok {
		return ""
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

// AddPerson nimmt eine Mitwirkung auf und fasst Doppelte zusammen (PeopleHelper.AddPerson).
func AddPerson(people []store.Person, p store.Person) []store.Person {
	if p.Name = strings.TrimSpace(p.Name); p.Name == "" || len(people) >= maxPeople {
		return people
	}
	for _, k := range []dto.PersonKind{dto.PersonKindGuestStar, dto.PersonKindDirector, dto.PersonKindProducer, dto.PersonKindWriter} {
		if strings.EqualFold(p.Role, string(k)) {
			p.Type = k
			break
		}
	}
	cast := func(k dto.PersonKind) bool { return k == dto.PersonKindActor || k == dto.PersonKindGuestStar }
	find := func(ok func(*store.Person) bool) *store.Person {
		for i := range people {
			e := &people[i]
			if strings.EqualFold(e.Name, p.Name) && (e.Type == p.Type || cast(e.Type) && cast(p.Type)) && ok(e) {
				return e
			}
		}
		return nil
	}
	old := find(func(e *store.Person) bool { return strings.EqualFold(e.Role, p.Role) })
	if old == nil && p.Role == "" {
		old = find(func(*store.Person) bool { return true })
	} else if old == nil {
		// Ohne Rolle schon bekannt: die Rolle nachtragen
		if old = find(func(e *store.Person) bool { return e.Role == "" }); old != nil {
			old.Role = p.Role
		}
	}
	if old == nil {
		return append(people, p)
	}
	if p.Type == dto.PersonKindGuestStar {
		old.Type = p.Type
	}
	if p.SortOrder != nil {
		old.SortOrder = p.SortOrder
	}
	if p.ImageURL != "" {
		old.ImageURL = p.ImageURL
	}
	for k, v := range p.ProviderIDs {
		if old.ProviderIDs == nil {
			old.ProviderIDs = map[string]string{}
		}
		old.ProviderIDs[k] = v
	}
	return people
}
