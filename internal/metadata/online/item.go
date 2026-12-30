package online

import (
	"cmp"
	"html"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Schlüssel in ProviderIds wie im Original (MetadataProvider bzw. die Plugins).
const (
	idTmdb           = "Tmdb"
	idTmdbCollection = "TmdbCollection"
	idImdb           = "Imdb"
	idTvdb           = "Tvdb"
	idTvdbSlug       = "TvdbSlug"
	idTvdbCollection = "TvdbCollection"
	idTvRage         = "TvRage"
	idTvMaze         = "TvMaze"
	idZap2It         = "Zap2It"
	idAniList        = "AniList"
	idMBArtist       = "MusicBrainzArtist"
	idMBAlbum        = "MusicBrainzAlbum"
	idMBAlbumArtist  = "MusicBrainzAlbumArtist"
	idMBReleaseGroup = "MusicBrainzReleaseGroup"
	idAudioDBArtist  = "AudioDbArtist"
	idAudioDBAlbum   = "AudioDbAlbum"
)

var (
	imdbRe  = regexp.MustCompile(`(?i)^(tt|nm|co|ev|ch|ni)?[0-9]+$`)
	guidRe  = regexp.MustCompile(`(?i)^[0-9a-f]{8}-?(?:[0-9a-f]{4}-?){3}[0-9a-f]{12}$`)
	pathID  = regexp.MustCompile(`(?i)[\[({](imdb|tmdb|tvdb|tvmaze|anilist)(?:id)?[-= ](tt[0-9]+|[0-9]+)[\])}]`)
	pathTT  = regexp.MustCompile(`(?i)\btt[0-9]{7,8}\b`)
	pathKey = map[string]string{"imdb": idImdb, "tmdb": idTmdb, "tvdb": idTvdb, "tvmaze": idTvMaze, "anilist": idAniList}
	tagRe   = regexp.MustCompile(`<[^>]*>`)
)

func positive(v string) bool {
	n, err := strconv.ParseInt(v, 10, 32)
	return err == nil && n > 0 && isNumber(v)
}

// validID prüft eine ID wie ProviderIdsExtensions: Manche Anbieter legen fremde IDs unter dem falschen Schlüssel ab.
func validID(key, v string) bool {
	switch key {
	case idImdb:
		return imdbRe.MatchString(v)
	case idTmdb, idTmdbCollection, idTvdb, idTvMaze, idAniList, idAudioDBArtist, idAudioDBAlbum:
		return positive(v)
	case idMBArtist, idMBAlbum, idMBAlbumArtist, idMBReleaseGroup:
		return guidRe.MatchString(v)
	}
	return v != ""
}

// idOf liefert eine gültige ID oder "".
func idOf(m map[string]string, key string) string {
	v, ok := m[key]
	if !ok {
		for k, x := range m {
			if strings.EqualFold(k, key) {
				v = x
				break
			}
		}
	}
	if v = strings.TrimSpace(v); !validID(key, v) {
		return ""
	}
	if key == idImdb && isNumber(v) {
		return "tt" + v
	}
	return v
}

// lookupID liefert die ID aus der Anfrage, sonst aus dem Pfad: „Film (1999) [tmdbid-603]“, „{imdb-tt0133093}“.
func lookupID(l metadata.Lookup, key string) string {
	if v := idOf(l.ProviderIDs, key); v != "" {
		return v
	}
	if l.Path == "" || l.Kind != dto.BaseItemKindMovie && l.Kind != dto.BaseItemKindSeries && l.Kind != dto.BaseItemKindBoxSet {
		return ""
	}
	parts := strings.FieldsFunc(l.Path, func(r rune) bool { return r == '/' || r == '\\' })
	n := 1
	if l.Kind == dto.BaseItemKindMovie {
		n = 2 // Datei und ihr Ordner
	}
	for i := len(parts) - 1; i >= 0 && i >= len(parts)-n; i-- {
		for _, m := range pathID.FindAllStringSubmatch(parts[i], -1) {
			if k := pathKey[strings.ToLower(m[1])]; k == key {
				if v := idOf(map[string]string{k: strings.ToLower(m[2])}, k); v != "" {
					return v
				}
			}
		}
		if m := pathTT.FindString(parts[i]); m != "" && key == idImdb {
			return strings.ToLower(m)
		}
	}
	return ""
}

func setID(it *store.Item, key, v string) {
	if v = strings.TrimSpace(v); v != "" && validID(key, v) {
		it.SetProvider(key, v)
	}
}

func newItem(k store.Kind) *store.Item { return &store.Item{Kind: k, ProviderIDs: map[string]string{}} }

func newSearchResult(provider, name string) dto.RemoteSearchResult {
	return dto.RemoteSearchResult{Name: name, SearchProviderName: provider, ProviderIds: map[string]string{}}
}

func setResultID(r *dto.RemoteSearchResult, key, v string) {
	if v = strings.TrimSpace(v); v != "" && validID(key, v) {
		r.ProviderIds[key] = v
	}
}

// date liest ein Datum als Ortszeit; das Original speichert Mitternacht Ortszeit in UTC.
func date(s string) (t dto.Time, year int) {
	if len(s) >= 10 {
		if v, err := time.ParseInLocation(time.DateOnly, s[:10], time.Local); err == nil && v.Year() > 1 {
			return dto.At(v), v.Year()
		}
	}
	return dto.Time{}, 0
}

func setDate(it *store.Item, s string) {
	if t, y := date(s); y > 0 {
		it.PremiereDate, it.ProductionYear = t, &y
	}
}

func setResultDate(r *dto.RemoteSearchResult, s string) {
	if t, y := date(s); y > 0 {
		r.PremiereDate, r.ProductionYear = t.Ptr(), &y
	}
}

func rating(v float64) *float64 {
	if v <= 0 || math.IsNaN(v) {
		return nil
	}
	return dto.P(math.Round(v*1000) / 1000)
}

func minutes(n int) *int64 {
	if n <= 0 {
		return nil
	}
	return dto.P(int64(n) * 60 * dto.TicksPerSecond)
}

// distinct entfernt leere und (ohne Groß/Klein) doppelte Einträge.
func distinct(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !containsFold(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func containsFold(in []string, s string) bool {
	return slices.ContainsFunc(in, func(x string) bool { return strings.EqualFold(x, s) })
}

func itoa(n int) string { return strconv.Itoa(n) }

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// stripHTML macht aus HTML-Beschreibungen Text.
func stripHTML(s string) string {
	s = regexp.MustCompile(`(?i)<br\s*/?>\s*|</p>\s*<p[^>]*>`).ReplaceAllString(s, "\n")
	return strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(s, "")))
}

// addPerson ist PeopleHelper.AddPerson: fasst doppelte Nennungen zusammen. Darsteller und Gastdarsteller gelten als gleich.
func addPerson(list []store.Person, p store.Person) []store.Person {
	if p.Name = strings.TrimSpace(p.Name); p.Name == "" {
		return list
	}
	p.Role = strings.TrimSpace(p.Role)
	for _, k := range []dto.PersonKind{dto.PersonKindGuestStar, dto.PersonKindDirector, dto.PersonKindProducer, dto.PersonKindWriter} {
		if strings.EqualFold(p.Role, string(k)) {
			p.Type = k
		}
	}
	cast := func(k dto.PersonKind) bool { return k == dto.PersonKindActor || k == dto.PersonKindGuestStar }
	at := func(role func(string) bool) int {
		return slices.IndexFunc(list, func(o store.Person) bool {
			return strings.EqualFold(o.Name, p.Name) && (o.Type == p.Type || cast(o.Type) && cast(p.Type)) && role(o.Role)
		})
	}
	i := at(func(r string) bool { return strings.EqualFold(r, p.Role) })
	if i < 0 && p.Role == "" {
		i = at(func(string) bool { return true })
	} else if i < 0 {
		if i = at(func(r string) bool { return r == "" }); i >= 0 {
			list[i].Role = p.Role
		}
	}
	if i < 0 {
		return append(list, p)
	}
	o := &list[i]
	if p.Type == dto.PersonKindGuestStar {
		o.Type = p.Type
	}
	if p.SortOrder != nil {
		o.SortOrder = p.SortOrder
	}
	o.ImageURL = cmp.Or(p.ImageURL, o.ImageURL)
	if o.ProviderIDs == nil {
		o.ProviderIDs = p.ProviderIDs
	} else {
		maps.Copy(o.ProviderIDs, p.ProviderIDs)
	}
	return list
}

func personIDs(key, v string) map[string]string {
	if !validID(key, v) {
		return nil
	}
	return map[string]string{key: v}
}

// --- Sprachen ---

// baseLang ist der Teil vor dem Bindestrich: „pt-BR“ → „pt“.
func baseLang(s string) string {
	l, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "-")
	return l
}

// iso3 liefert den dreibuchstabigen Sprachcode (de → deu).
func iso3(lang string) string {
	if b, err := language.ParseBase(baseLang(lang)); err == nil {
		return b.ISO3()
	}
	return ""
}

// iso2 liefert den zweibuchstabigen Sprachcode (deu → de).
func iso2(lang string) string {
	if b, err := language.ParseBase(baseLang(lang)); err == nil {
		return b.String()
	}
	return lang
}

// country3 liefert den dreibuchstabigen Ländercode (DE → deu).
func country3(c string) string {
	if r, err := language.ParseRegion(c); err == nil {
		return strings.ToLower(r.ISO3())
	}
	return ""
}

// parentalRating ist TmdbUtils.BuildParentalRating: „FSK-16“, bei den USA ohne Länderkürzel.
func parentalRating(country, value string) string {
	country = strings.ToUpper(country)
	switch country {
	case "US", "":
		return value
	case "DE":
		return "FSK-" + value
	}
	return country + "-" + value
}

func lookupLang(l metadata.Lookup) string { return cmp.Or(strings.TrimSpace(l.Language), "en") }

func intOr(p *int, d int) int {
	if p == nil {
		return d
	}
	return *p
}

// region2 liefert den zweibuchstabigen Ländercode (usa → US).
func region2(c string) string {
	if r, err := language.ParseRegion(c); err == nil {
		return r.String()
	}
	return strings.ToUpper(c)
}

// languageRank ordnet Bilder: gewünschte Sprache, Englisch, andere, ohne Text.
func languageRank(have, want string) int {
	switch {
	case have == "":
		return 0
	case strings.EqualFold(have, want) || strings.EqualFold(baseLang(have), baseLang(want)):
		return 3
	case strings.EqualFold(baseLang(have), "en"):
		return 2
	}
	return 1
}

func sortByLanguage(in []metadata.RemoteImage, want string) {
	slices.SortStableFunc(in, func(a, b metadata.RemoteImage) int {
		return languageRank(b.Language, want) - languageRank(a.Language, want)
	})
}
