package online

import (
	"cmp"
	"context"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	tmdbName  = "TheMovieDb"
	tmdbTTL   = time.Hour
	tmdbImage = "https://image.tmdb.org/t/p/"
)

type tmdb struct {
	cfg  TMDbConfig
	base string
	src  *source
}

// tmdbEntry fasst Film, Serie, Staffel und Folge zusammen; jede Antwort füllt nur ihre Felder.
type tmdbEntry struct {
	ID               int        `json:"id"`
	Title            string     `json:"title"`
	Name             string     `json:"name"`
	OriginalTitle    string     `json:"original_title"`
	OriginalName     string     `json:"original_name"`
	OriginalLanguage string     `json:"original_language"`
	Overview         string     `json:"overview"`
	Tagline          string     `json:"tagline"`
	ReleaseDate      string     `json:"release_date"`
	FirstAirDate     string     `json:"first_air_date"`
	LastAirDate      string     `json:"last_air_date"`
	AirDate          string     `json:"air_date"`
	Status           string     `json:"status"`
	ImdbID           string     `json:"imdb_id"`
	VoteAverage      float64    `json:"vote_average"`
	VoteCount        int        `json:"vote_count"`
	EpisodeRunTime   []int      `json:"episode_run_time"`
	OriginCountry    []string   `json:"origin_country"`
	PosterPath       string     `json:"poster_path"`
	SeasonNumber     int        `json:"season_number"`
	EpisodeNumber    int        `json:"episode_number"`
	Genres           []tmdbNode `json:"genres"`
	Networks         []tmdbNode `json:"networks"`
	Companies        []tmdbNode `json:"production_companies"`
	Countries        []tmdbNode `json:"production_countries"`
	CreatedBy        []tmdbCast `json:"created_by"`
	Collection       *tmdbNode  `json:"belongs_to_collection"`
	Credits          struct {
		Cast       []tmdbCast `json:"cast"`
		Crew       []tmdbCrew `json:"crew"`
		GuestStars []tmdbCast `json:"guest_stars"`
	} `json:"credits"`
	AggregateCredits struct {
		Cast []tmdbCast `json:"cast"`
	} `json:"aggregate_credits"`
	Releases struct {
		Countries []struct {
			Country       string `json:"iso_3166_1"`
			Certification string `json:"certification"`
		} `json:"countries"`
	} `json:"releases"`
	ContentRatings struct {
		Results []struct {
			Country string `json:"iso_3166_1"`
			Rating  string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
	Videos struct {
		Results []tmdbVideo `json:"results"`
	} `json:"videos"`
	Keywords struct { // Filme: keywords, Serien: results
		Keywords []tmdbNode `json:"keywords"`
		Results  []tmdbNode `json:"results"`
	} `json:"keywords"`
	ExternalIDs struct {
		Imdb   string `json:"imdb_id"`
		Tvdb   int    `json:"tvdb_id"`
		TvRage int    `json:"tvrage_id"`
	} `json:"external_ids"`
	Translations struct {
		Translations []tmdbTranslation `json:"translations"`
	} `json:"translations"`
	AlternativeTitles struct { // Filme: titles, Serien: results
		Titles  []tmdbAlt `json:"titles"`
		Results []tmdbAlt `json:"results"`
	} `json:"alternative_titles"`
	EpisodeGroups struct {
		Results []struct {
			ID   string `json:"id"`
			Type int    `json:"type"`
		} `json:"results"`
	} `json:"episode_groups"`
}

type tmdbNode struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbAlt struct {
	Title string `json:"title"`
}

type tmdbVideo struct {
	Site     string `json:"site"`
	Type     string `json:"type"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	Language string `json:"iso_639_1"`
}

type tmdbTranslation struct {
	Language string `json:"iso_639_1"`
	Country  string `json:"iso_3166_1"`
	Data     struct {
		Title    string `json:"title"`
		Name     string `json:"name"`
		Overview string `json:"overview"`
		Tagline  string `json:"tagline"`
	} `json:"data"`
}

type tmdbCast struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Character   string `json:"character"`
	Order       int    `json:"order"`
	ProfilePath string `json:"profile_path"`
	Roles       []struct {
		Character    string `json:"character"`
		EpisodeCount int    `json:"episode_count"`
	} `json:"roles"`
}

type tmdbCrew struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Department  string `json:"department"`
	Job         string `json:"job"`
	ProfilePath string `json:"profile_path"`
}

func (e *tmdbEntry) title() string    { return cmp.Or(e.Title, e.Name) }
func (e *tmdbEntry) original() string { return cmp.Or(e.OriginalTitle, e.OriginalName) }
func (e *tmdbEntry) date() string     { return cmp.Or(e.ReleaseDate, e.FirstAirDate, e.AirDate) }

func (*tmdb) Name() string { return tmdbName }

func (*tmdb) Supports(k store.Kind) bool {
	switch k {
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode,
		dto.BaseItemKindPerson, dto.BaseItemKindBoxSet:
		return true
	}
	return false
}

// get fragt die API ab; pairs sind Name und Wert im Wechsel, leere Werte fallen weg.
func (t *tmdb) get(ctx context.Context, out any, path string, pairs ...string) (bool, error) {
	q := url.Values{"api_key": {t.cfg.APIKey}}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	return t.src.get(ctx, request{url: t.base + path + "?" + q.Encode(), ttl: tmdbTTL}, out)
}

// tmdbLanguage ist TmdbUtils.NormalizeLanguage.
func tmdbLanguage(lang, country string) string {
	if strings.EqualFold(lang, "es-419") && country != "" {
		lang = "es-MX"
		if strings.EqualFold(country, "AR") {
			lang = "es-AR"
		}
	}
	if p := strings.Split(lang, "-"); len(p) == 2 {
		if strings.EqualFold(p[1], "CH") { // de-CH, fr-CH und it-CH kennt TMDb nicht
			return p[0]
		}
		return p[0] + "-" + strings.ToUpper(p[1])
	}
	return lang
}

func (t *tmdb) entry(ctx context.Context, path, lang, country, extra string) (*tmdbEntry, error) {
	lang = tmdbLanguage(lang, country)
	videos := "null,en"
	if b := baseLang(lang); b != "" && b != "en" {
		videos = b + "," + videos
	}
	var e tmdbEntry
	_, err := t.get(ctx, &e, path, "language", lang, "append_to_response", extra, "include_video_language", videos)
	if err != nil || e.ID == 0 {
		return nil, err
	}
	return &e, nil
}

func (t *tmdb) movie(ctx context.Context, id, lang, country string) (*tmdbEntry, error) {
	return t.entry(ctx, "/movie/"+id, lang, country, "credits,releases,videos,keywords,translations,alternative_titles")
}

func (t *tmdb) series(ctx context.Context, id, lang, country string) (*tmdbEntry, error) {
	return t.entry(ctx, "/tv/"+id, lang, country,
		"credits,aggregate_credits,external_ids,videos,keywords,content_ratings,episode_groups,translations,alternative_titles")
}

func (t *tmdb) title(ctx context.Context, series bool, id, lang, country string) (*tmdbEntry, error) {
	if series {
		return t.series(ctx, id, lang, country)
	}
	return t.movie(ctx, id, lang, country)
}

// --- Texte in der gewünschten Sprache, einzeln ergänzt ---

func latin(s string) bool {
	n, l := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
			if unicode.Is(unicode.Latin, r) {
				l++
			}
		}
	}
	return l*2 >= n
}

// translated sucht ein Feld in der Sprache lang, das passende Land zuerst.
func (e *tmdbEntry) translated(lang, country string, field func(*tmdbTranslation) string) (value string, known bool) {
	base, region, _ := strings.Cut(lang, "-")
	region = strings.ToUpper(cmp.Or(region, country))
	for i := range e.Translations.Translations {
		t := &e.Translations.Translations[i]
		if !strings.EqualFold(t.Language, base) {
			continue
		}
		known = true
		if v := strings.TrimSpace(field(t)); v != "" && (value == "" || t.Country == region) {
			value = v
		}
	}
	return value, known
}

func trName(t *tmdbTranslation) string     { return cmp.Or(t.Data.Title, t.Data.Name) }
func trOverview(t *tmdbTranslation) string { return t.Data.Overview }
func trTagline(t *tmdbTranslation) string  { return t.Data.Tagline }

// text liefert ein Feld in der gewünschten Sprache, sonst auf Englisch, sonst in der Originalsprache.
func (e *tmdbEntry) text(value, lang, country string, field func(*tmdbTranslation) string) (string, string) {
	if v := strings.TrimSpace(value); v != "" {
		return v, lang
	}
	for _, l := range []string{lang, "en", e.OriginalLanguage} {
		if v, _ := e.translated(l, country, field); v != "" {
			return v, l
		}
	}
	return "", ""
}

// localTitle liefert den Titel. TMDb gibt ohne Übersetzung den Originaltitel zurück; ist der nicht in lateinischer
// Schrift, hilft der englische Titel mehr.
func (e *tmdbEntry) localTitle(lang, country string) string {
	title := strings.TrimSpace(cmp.Or(e.title(), e.original()))
	if v, _ := e.translated(lang, country, trName); v != "" {
		return v
	}
	if title != e.original() || latin(title) || strings.EqualFold(baseLang(lang), e.OriginalLanguage) {
		return title
	}
	if v, _ := e.translated("en", "US", trName); v != "" {
		return v
	}
	return title
}

var placeholderRe = regexp.MustCompile(`(?i)^(?:folge|episode|épisode|episodio|episódio|aflevering|afsnit|avsnitt|odcinek|\S+)\s+[0-9]+$|^第\s*[0-9]+\s*[話话集回]$|^$`)

// episodeName ersetzt Platzhalter wie „Folge 3“ durch den englischen Titel, wenn es einen gibt.
func (e *tmdbEntry) episodeName(lang string) string {
	name := strings.TrimSpace(e.Name)
	generic := func(s string) bool {
		return placeholderRe.MatchString(s) && strings.HasSuffix(s, itoa(e.EpisodeNumber)) || s == ""
	}
	if !generic(name) {
		return name
	}
	for _, l := range []string{lang, "en"} {
		if v, _ := e.translated(l, "", trName); !generic(v) {
			return v
		}
	}
	if v, _ := e.translated("en", "US", trName); name == "" {
		return v
	}
	return name
}

// cleanOverview nimmt doppelte Leerzeilen heraus und löst HTML-Zeichen auf, die bei TMDb manchmal in Texten stehen.
func cleanOverview(s string) string { return strings.ReplaceAll(html.UnescapeString(s), "\n\n", "\n") }

// allTitles sind alle Namen, unter denen TMDb den Titel kennt.
func (e *tmdbEntry) allTitles() []string {
	t := []string{e.title(), e.original()}
	for i := range e.Translations.Translations {
		t = append(t, trName(&e.Translations.Translations[i]))
	}
	for _, a := range append(e.AlternativeTitles.Titles, e.AlternativeTitles.Results...) {
		t = append(t, a.Title)
	}
	return distinct(t)
}

// --- Suche ---

type tmdbFound struct {
	Movies  []tmdbEntry `json:"movie_results"`
	Series  []tmdbEntry `json:"tv_results"`
	Persons []tmdbEntry `json:"person_results"`
}

func (t *tmdb) find(ctx context.Context, id, source, lang string) (*tmdbFound, error) {
	var f tmdbFound
	_, err := t.get(ctx, &f, "/find/"+url.PathEscape(id), "external_source", source, "language", lang)
	return &f, err
}

func (t *tmdb) search(ctx context.Context, kind, term string, year int, l metadata.Lookup) ([]tmdbEntry, error) {
	adult, yearKey, y := "false", "year", ""
	if t.cfg.IncludeAdult {
		adult = "true"
	}
	if kind == "tv" {
		yearKey = "first_air_date_year"
	}
	if year > 0 {
		y = itoa(year)
	}
	var res struct {
		Results []tmdbEntry `json:"results"`
	}
	_, err := t.get(ctx, &res, "/search/"+kind, "query", term, "include_adult", adult, yearKey, y,
		"language", tmdbLanguage(l.Language, l.Country))
	return res.Results, err
}

func (t *tmdb) candidates(es []tmdbEntry) []candidate {
	out := make([]candidate, len(es))
	for i := range es {
		e := &es[i]
		_, y := date(e.date())
		out[i] = candidate{id: itoa(e.ID), titles: []string{e.title(), e.original()}, year: y, votes: e.VoteCount, countries: e.OriginCountry}
	}
	return out
}

func searchKind(series bool) string {
	if series {
		return "tv"
	}
	return "movie"
}

// identify liefert die TMDb-ID eines Films oder einer Serie: aus der Anfrage, über fremde IDs, über den Namen.
// Der bereits geladene Eintrag kommt mit zurück.
func (t *tmdb) identify(ctx context.Context, l metadata.Lookup, series, byName bool) (*tmdbEntry, error) {
	if id := lookupID(l, idTmdb); id != "" {
		if e, err := t.title(ctx, series, id, l.Language, l.Country); e != nil || err != nil {
			return e, err
		}
	}
	keys := [][2]string{{idImdb, "imdb_id"}}
	if series {
		keys = append(keys, [2]string{idTvdb, "tvdb_id"})
	}
	for _, k := range keys {
		id := lookupID(l, k[0])
		if id == "" {
			continue
		}
		f, err := t.find(ctx, id, k[1], tmdbLanguage(l.Language, l.Country))
		if err != nil {
			return nil, err
		}
		found := f.Movies
		if series {
			found = f.Series
		}
		if len(found) > 0 {
			return t.title(ctx, series, itoa(found[0].ID), l.Language, l.Country)
		}
	}
	if !byName {
		return nil, nil
	}
	f := finder{
		search: func(ctx context.Context, term string, year int) ([]candidate, error) {
			es, err := t.search(ctx, searchKind(series), term, year, l)
			return t.candidates(es), err
		},
		titles: func(ctx context.Context, id string) ([]string, error) {
			e, err := t.title(ctx, series, id, l.Language, l.Country)
			if e == nil {
				return nil, err
			}
			return e.allTitles(), nil
		},
	}
	c, err := f.find(ctx, guesses(l.Name, l.Path, intOr(l.Year, 0), series))
	if c == nil {
		return nil, err
	}
	return t.title(ctx, series, c.id, l.Language, l.Country)
}

// Search liefert Treffer für „Identifizieren“.
func (t *tmdb) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	l.Language = lookupLang(l)
	switch l.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries:
		series := l.Kind == dto.BaseItemKindSeries
		e, err := t.identify(ctx, l, series, false)
		if err != nil {
			return nil, err
		}
		if e != nil {
			r := t.searchResult(e)
			r.Name = e.localTitle(l.Language, l.Country)
			r.Overview, _ = e.text(e.Overview, l.Language, l.Country, trOverview)
			setResultID(&r, idImdb, cmp.Or(e.ImdbID, e.ExternalIDs.Imdb))
			setResultID(&r, idTvdb, itoa(e.ExternalIDs.Tvdb))
			return []dto.RemoteSearchResult{r}, nil
		}
		return t.searchByName(ctx, searchKind(series), l)
	case dto.BaseItemKindBoxSet:
		if id := lookupID(l, idTmdb); id != "" {
			var e tmdbEntry
			if ok, err := t.get(ctx, &e, "/collection/"+id, "language", tmdbLanguage(l.Language, l.Country)); ok || err != nil {
				return []dto.RemoteSearchResult{t.searchResult(&e)}, err
			}
		}
		return t.searchByName(ctx, "collection", l)
	case dto.BaseItemKindPerson:
		p, err := t.person(ctx, l, false)
		if err != nil {
			return nil, err
		}
		if p != nil {
			r := newSearchResult(tmdbName, p.Name)
			r.Overview, r.ImageUrl = p.Biography, t.image(t.cfg.ProfileSize, p.ProfilePath)
			setResultID(&r, idTmdb, itoa(p.ID))
			setResultID(&r, idImdb, p.ExternalIDs.Imdb)
			return []dto.RemoteSearchResult{r}, nil
		}
		hits, err := t.searchPersons(ctx, l)
		var out []dto.RemoteSearchResult
		for _, h := range hits {
			r := newSearchResult(tmdbName, h.Name)
			r.ImageUrl = t.image(t.cfg.ProfileSize, h.ProfilePath)
			setResultID(&r, idTmdb, itoa(h.ID))
			out = append(out, r)
		}
		return out, err
	case dto.BaseItemKindEpisode:
		// Wie im Original: der eine Treffer, der sich aus Serie und Nummer ergibt.
		res, err := t.Metadata(ctx, l)
		if res == nil {
			return nil, err
		}
		r := newSearchResult(tmdbName, res.Item.Name)
		r.IndexNumber, r.ParentIndexNumber, r.IndexNumberEnd = res.Item.IndexNumber, res.Item.ParentIndexNumber, res.Item.Data.IndexNumberEnd
		r.Overview, r.ProductionYear, r.PremiereDate = res.Item.Overview, res.Item.ProductionYear, res.Item.PremiereDate.Ptr()
		r.ProviderIds = res.Item.ProviderIDs
		return []dto.RemoteSearchResult{r}, nil
	}
	return nil, nil
}

func (t *tmdb) searchByName(ctx context.Context, kind string, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	var out []dto.RemoteSearchResult
	collect := func(term string, year int) error {
		es, err := t.search(ctx, kind, term, year, l)
		for i := range es {
			out = append(out, t.searchResult(&es[i]))
		}
		return err
	}
	if term := cleanName(l.Name); term != "" {
		if err := collect(term, intOr(l.Year, 0)); err != nil || len(out) > 0 {
			return out, err
		}
	}
	for _, g := range guesses(l.Name, "", intOr(l.Year, 0), kind == "tv") {
		for _, term := range searchTerms(g) {
			if err := collect(term, 0); err != nil || len(out) > 0 {
				return out, err
			}
		}
	}
	return out, nil
}

func (t *tmdb) searchResult(e *tmdbEntry) dto.RemoteSearchResult {
	r := newSearchResult(tmdbName, cmp.Or(e.title(), e.original()))
	r.Overview, r.ImageUrl = e.Overview, t.image(t.cfg.PosterSize, e.PosterPath)
	setResultDate(&r, e.date())
	setResultID(&r, idTmdb, itoa(e.ID))
	return r
}

// --- Metadaten ---

func (t *tmdb) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	l.Language = lookupLang(l)
	switch l.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries:
		series := l.Kind == dto.BaseItemKindSeries
		e, err := t.identify(ctx, l, series, true)
		if e == nil {
			return nil, err
		}
		if series {
			return t.seriesResult(e, l), nil
		}
		return t.movieResult(e, l), nil
	case dto.BaseItemKindSeason:
		return t.season(ctx, l)
	case dto.BaseItemKindEpisode:
		return t.episode(ctx, l)
	case dto.BaseItemKindPerson:
		return t.personResult(ctx, l)
	case dto.BaseItemKindBoxSet:
		return t.boxSet(ctx, l)
	}
	return nil, nil
}

func names(n []tmdbNode) []string {
	out := make([]string, len(n))
	for i := range n {
		out[i] = n[i].Name
	}
	return distinct(out)
}

// common füllt, was Film und Serie gemeinsam haben.
func (t *tmdb) common(e *tmdbEntry, l metadata.Lookup) *metadata.Result {
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tmdbName}
	it.Name = e.localTitle(l.Language, l.Country)
	it.OriginalTitle, it.OriginalLanguage = e.original(), e.OriginalLanguage
	it.Overview, res.Language = e.text(e.Overview, l.Language, l.Country, trOverview)
	it.Overview = cleanOverview(it.Overview)
	it.Tagline, _ = e.text(e.Tagline, l.Language, l.Country, trTagline)
	res.Language = cmp.Or(res.Language, l.Language)
	it.CommunityRating = rating(e.VoteAverage)
	it.Genres = names(e.Genres)
	it.Data.RemoteTrailers = trailers(e.Videos.Results, l.Language)
	setDate(it, e.date())
	setID(it, idTmdb, itoa(e.ID))
	setID(it, idImdb, cmp.Or(e.ImdbID, e.ExternalIDs.Imdb))
	return res
}

func (t *tmdb) movieResult(e *tmdbEntry, l metadata.Lookup) *metadata.Result {
	res := t.common(e, l)
	it := res.Item
	it.ProductionLocations = names(e.Countries)
	it.Studios = names(e.Companies)
	if c := e.Collection; c != nil && c.ID > 0 {
		setID(it, idTmdbCollection, itoa(c.ID))
		it.Data.TmdbCollectionName = c.Name
	}
	if !t.cfg.ExcludeTagsMovies {
		it.Tags = names(e.Keywords.Keywords)
	}
	certs := map[string]string{}
	for _, c := range e.Releases.Countries {
		if v := strings.TrimSpace(c.Certification); v != "" && certs[strings.ToUpper(c.Country)] == "" {
			certs[strings.ToUpper(c.Country)] = v
		}
	}
	for _, c := range []string{strings.ToUpper(l.Country), "US"} {
		if v := certs[c]; v != "" {
			it.OfficialRating = parentalRating(c, v)
			break
		}
	}
	res.People = t.crew(t.cast(nil, e.Credits.Cast, dto.PersonKindActor), e.Credits.Crew)
	return res
}

func (t *tmdb) seriesResult(e *tmdbEntry, l metadata.Lookup) *metadata.Result {
	res := t.common(e, l)
	it := res.Item
	it.Studios = distinct(append(names(e.Networks), names(e.Companies)...))
	if !t.cfg.ExcludeTagsSeries {
		it.Tags = names(e.Keywords.Results)
	}
	if len(e.EpisodeRunTime) > 0 {
		it.RunTimeTicks = minutes(e.EpisodeRunTime[0])
	}
	switch strings.ToLower(e.Status) {
	case "returning series", "pilot", "returning", "continuing":
		it.Data.Status = dto.SeriesStatusContinuing
	case "canceled", "cancelled", "ended":
		it.Data.Status = dto.SeriesStatusEnded
		it.EndDate, _ = date(e.LastAirDate)
	case "planned", "in production", "unreleased":
		it.Data.Status = dto.SeriesStatusUnreleased
	}
	setID(it, idTvdb, itoa(e.ExternalIDs.Tvdb))
	if e.ExternalIDs.TvRage > 0 {
		setID(it, idTvRage, itoa(e.ExternalIDs.TvRage))
	}
	first, us := "", ""
	for _, r := range e.ContentRatings.Results {
		if r.Rating == "" {
			continue
		}
		v := parentalRating(r.Country, r.Rating)
		if strings.EqualFold(r.Country, l.Country) {
			it.OfficialRating = v
			break
		}
		if strings.EqualFold(r.Country, "US") {
			us = v
		}
		first = cmp.Or(first, v)
	}
	it.OfficialRating = cmp.Or(it.OfficialRating, us, first)
	cast := e.AggregateCredits.Cast
	if len(cast) == 0 {
		cast = e.Credits.Cast
	}
	res.People = t.crew(t.cast(nil, cast, dto.PersonKindActor), e.Credits.Crew)
	for _, c := range e.CreatedBy {
		res.People = addPerson(res.People, store.Person{Name: c.Name, Type: dto.PersonKindCreator,
			ImageURL: t.image(t.cfg.ProfileSize, c.ProfilePath), ProviderIDs: personIDs(idTmdb, itoa(c.ID))})
	}
	return res
}

// cast ist TmdbUtils.MapCast/MapAggregateCast: je Rolle eine Nennung, die am längsten gespielte zuerst.
func (t *tmdb) cast(people []store.Person, cast []tmdbCast, kind dto.PersonKind) []store.Person {
	cast = slices.DeleteFunc(slices.Clone(cast), func(c tmdbCast) bool {
		return strings.TrimSpace(c.Name) == "" || t.cfg.HideMissingCast && c.ProfilePath == ""
	})
	slices.SortStableFunc(cast, func(a, b tmdbCast) int { return a.Order - b.Order })
	for _, c := range cast[:min(len(cast), t.cfg.MaxCast)] {
		roles := []string{strings.TrimSpace(c.Character)}
		if len(c.Roles) > 0 {
			r := slices.Clone(c.Roles)
			slices.SortStableFunc(r, func(a, b struct {
				Character    string `json:"character"`
				EpisodeCount int    `json:"episode_count"`
			}) int {
				return b.EpisodeCount - a.EpisodeCount
			})
			var n []string
			for _, x := range r {
				n = append(n, x.Character)
			}
			if n = distinct(n); len(n) > 0 {
				roles = n
			}
		}
		for _, role := range roles {
			people = addPerson(people, store.Person{Name: c.Name, Type: kind, Role: role, SortOrder: dto.P(c.Order),
				ImageURL: t.image(t.cfg.ProfileSize, c.ProfilePath), ProviderIDs: personIDs(idTmdb, itoa(c.ID))})
		}
	}
	return people
}

// crewKind ist TmdbUtils.MapCrewToPersonType.
func crewKind(department, job string) dto.PersonKind {
	job = strings.ToLower(job)
	switch strings.ToLower(department) + "/" + job {
	case "directing/director":
		return dto.PersonKindDirector
	case "production/producer":
		return dto.PersonKindProducer
	case "writing/writer", "writing/screenplay", "writing/novel":
		return dto.PersonKindWriter
	}
	return dto.PersonKindUnknown
}

func (t *tmdb) crew(people []store.Person, crew []tmdbCrew) []store.Person {
	n := 0
	for _, c := range crew {
		kind := crewKind(c.Department, c.Job)
		if kind == dto.PersonKindUnknown || t.cfg.HideMissingCrew && c.ProfilePath == "" {
			continue
		}
		if n++; n > t.cfg.MaxCrew {
			break
		}
		people = addPerson(people, store.Person{Name: c.Name, Type: kind, Role: c.Job,
			ImageURL: t.image(t.cfg.ProfileSize, c.ProfilePath), ProviderIDs: personIDs(idTmdb, itoa(c.ID))})
	}
	return people
}

// trailers liefert die YouTube-Trailer in der gewünschten Sprache, sonst die übrigen; Trailer vor Teasern.
func trailers(videos []tmdbVideo, lang string) []store.Trailer {
	var out []store.Trailer
	for _, want := range []bool{true, false} {
		for _, kind := range []string{"trailer", "teaser"} {
			for _, v := range videos {
				if strings.EqualFold(v.Site, "youtube") && strings.EqualFold(v.Type, kind) && v.Key != "" &&
					want == strings.EqualFold(v.Language, baseLang(lang)) {
					out = append(out, store.Trailer{Url: "https://www.youtube.com/watch?v=" + url.QueryEscape(v.Key), Name: v.Name})
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func (t *tmdb) season(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id := idOf(l.SeriesProviderIDs, idTmdb)
	if id == "" || l.IndexNumber == nil {
		return nil, nil
	}
	e, err := t.entry(ctx, "/tv/"+id+"/season/"+itoa(*l.IndexNumber), l.Language, l.Country, "credits,external_ids,translations")
	if e == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tmdbName}
	it.IndexNumber = l.IndexNumber
	it.Overview, res.Language = e.text(e.Overview, l.Language, l.Country, trOverview)
	it.Overview = cleanOverview(it.Overview)
	res.Language = cmp.Or(res.Language, l.Language)
	if t.cfg.ImportSeasonName {
		it.Name = e.Name
	}
	setDate(it, e.AirDate)
	setID(it, idTmdb, itoa(e.ID))
	setID(it, idTvdb, itoa(e.ExternalIDs.Tvdb))
	res.People = t.crew(t.cast(nil, e.Credits.Cast, dto.PersonKindActor), e.Credits.Crew)
	return res, nil
}

// Art der Episodengruppe je Anzeigereihenfolge (TvGroupType)
var tmdbGroupTypes = map[string]int{"originalairdate": 1, "absolute": 2, "dvd": 3, "digital": 4, "storyarc": 5, "production": 6, "tv": 7}

// ordered übersetzt Staffel und Folge aus der gewählten Reihenfolge in die Zählung von TMDb.
func (t *tmdb) ordered(ctx context.Context, id, order string, season, episode int, l metadata.Lookup) (int, int, error) {
	kind := tmdbGroupTypes[strings.ToLower(order)]
	if kind == 0 {
		return season, episode, nil
	}
	e, err := t.series(ctx, id, l.Language, l.Country)
	if e == nil {
		return season, episode, err
	}
	group := ""
	for _, g := range e.EpisodeGroups.Results {
		if g.Type == kind {
			group = g.ID
			break
		}
	}
	if group == "" {
		return season, episode, nil
	}
	var g struct {
		Groups []struct {
			Order    int `json:"order"`
			Episodes []struct {
				Order         int `json:"order"`
				SeasonNumber  int `json:"season_number"`
				EpisodeNumber int `json:"episode_number"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	if _, err := t.get(ctx, &g, "/tv/episode_group/"+url.PathEscape(group), "language", tmdbLanguage(l.Language, l.Country)); err != nil {
		return season, episode, err
	}
	for _, s := range g.Groups {
		if s.Order != season {
			continue
		}
		for _, x := range s.Episodes {
			if x.Order == episode-1 {
				return x.SeasonNumber, x.EpisodeNumber, nil
			}
		}
	}
	return season, episode, nil
}

func (t *tmdb) episodeEntry(ctx context.Context, id string, n int, l metadata.Lookup) (*tmdbEntry, error) {
	s, n, err := t.ordered(ctx, id, l.SeriesDisplayOrder, intOr(l.ParentIndexNumber, 1), n, l)
	if err != nil {
		return nil, err
	}
	return t.entry(ctx, "/tv/"+id+"/season/"+itoa(s)+"/episode/"+itoa(n), l.Language, l.Country, "credits,external_ids,videos,translations")
}

func (t *tmdb) episode(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id := idOf(l.SeriesProviderIDs, idTmdb)
	if id == "" || l.IndexNumber == nil || *l.IndexNumber < 0 {
		return nil, nil
	}
	first, last := *l.IndexNumber, intOr(l.IndexNumberEnd, *l.IndexNumber)
	if last < first || last-first > 50 {
		last = first
	}
	var all []*tmdbEntry
	for n := first; n <= last; n++ {
		e, err := t.episodeEntry(ctx, id, n, l)
		if err != nil {
			return nil, err
		}
		if e != nil {
			all = append(all, e)
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	e := all[0]
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tmdbName}
	it.IndexNumber, it.ParentIndexNumber, it.Data.IndexNumberEnd = l.IndexNumber, dto.P(intOr(l.ParentIndexNumber, 1)), l.IndexNumberEnd
	var titles, overviews []string
	for _, x := range all {
		titles = append(titles, x.episodeName(l.Language))
		o, lang := x.text(x.Overview, l.Language, l.Country, trOverview)
		overviews = append(overviews, cleanOverview(o))
		res.Language = cmp.Or(res.Language, lang)
	}
	res.Language = cmp.Or(res.Language, l.Language)
	it.Name, it.Overview = joinTexts(titles), joinTexts(overviews)
	it.CommunityRating = rating(e.VoteAverage)
	it.Data.RemoteTrailers = trailers(e.Videos.Results, l.Language)
	setDate(it, e.AirDate)
	setID(it, idTmdb, itoa(e.ID))
	setID(it, idTvdb, itoa(e.ExternalIDs.Tvdb))
	setID(it, idImdb, e.ExternalIDs.Imdb)
	if e.ExternalIDs.TvRage > 0 {
		setID(it, idTvRage, itoa(e.ExternalIDs.TvRage))
	}
	res.People = t.cast(nil, e.Credits.Cast, dto.PersonKindActor)
	res.People = t.crew(t.cast(res.People, e.Credits.GuestStars, dto.PersonKindGuestStar), e.Credits.Crew)
	return res, nil
}

// joinTexts verbindet die Texte einer Mehrfachfolge.
func joinTexts(in []string) string {
	return strings.Join(slices.DeleteFunc(in, func(s string) bool { return strings.TrimSpace(s) == "" }), " / ")
}

// --- Personen und Sammlungen ---

type tmdbPerson struct {
	ID           int      `json:"id"`
	Name         string   `json:"name"`
	OriginalName string   `json:"original_name"`
	Biography    string   `json:"biography"`
	Birthday     string   `json:"birthday"`
	Deathday     string   `json:"deathday"`
	PlaceOfBirth string   `json:"place_of_birth"`
	ProfilePath  string   `json:"profile_path"`
	AlsoKnownAs  []string `json:"also_known_as"`
	ExternalIDs  struct {
		Imdb string `json:"imdb_id"`
	} `json:"external_ids"`
	Translations struct {
		Translations []struct {
			Language string `json:"iso_639_1"`
			Data     struct {
				Biography string `json:"biography"`
			} `json:"data"`
		} `json:"translations"`
	} `json:"translations"`
	Images struct {
		Profiles []tmdbPicture `json:"profiles"`
	} `json:"images"`
}

func (t *tmdb) searchPersons(ctx context.Context, l metadata.Lookup) ([]tmdbPerson, error) {
	var res struct {
		Results []tmdbPerson `json:"results"`
	}
	term := cleanName(l.Name)
	if term == "" {
		return nil, nil
	}
	adult := "false"
	if t.cfg.IncludeAdult {
		adult = "true"
	}
	_, err := t.get(ctx, &res, "/search/person", "query", term, "include_adult", adult, "language", tmdbLanguage(l.Language, l.Country))
	return res.Results, err
}

func (t *tmdb) person(ctx context.Context, l metadata.Lookup, byName bool) (*tmdbPerson, error) {
	id := idOf(l.ProviderIDs, idTmdb)
	if imdb := idOf(l.ProviderIDs, idImdb); id == "" && imdb != "" {
		f, err := t.find(ctx, imdb, "imdb_id", "")
		if err != nil {
			return nil, err
		}
		if len(f.Persons) > 0 {
			id = itoa(f.Persons[0].ID)
		}
	}
	if id == "" && byName {
		hits, err := t.searchPersons(ctx, l)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if n := squash(fold(l.Name)); n != "" && (n == squash(fold(h.Name)) || n == squash(fold(h.OriginalName))) {
				id = itoa(h.ID)
				break
			}
		}
	}
	if id == "" {
		return nil, nil
	}
	var p tmdbPerson
	ok, err := t.get(ctx, &p, "/person/"+id, "language", tmdbLanguage(l.Language, l.Country), "append_to_response", "external_ids,images,translations")
	if !ok {
		return nil, err
	}
	return &p, nil
}

func (t *tmdb) personResult(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	p, err := t.person(ctx, l, true)
	if p == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Language: l.Language, Provider: tmdbName}
	// Der Name bleibt, wie er in den Besetzungslisten steht; sonst entstünde eine zweite Person.
	it.Name = cmp.Or(l.Name, p.Name)
	it.Overview = strings.TrimSpace(p.Biography)
	for _, x := range p.Translations.Translations {
		if it.Overview == "" && x.Language == "en" && x.Data.Biography != "" {
			it.Overview, res.Language = strings.TrimSpace(x.Data.Biography), "en"
		}
	}
	it.PremiereDate, _ = date(p.Birthday)
	it.EndDate, _ = date(p.Deathday)
	if v := strings.TrimSpace(p.PlaceOfBirth); v != "" {
		it.ProductionLocations = []string{v}
	}
	setID(it, idTmdb, itoa(p.ID))
	setID(it, idImdb, p.ExternalIDs.Imdb)
	return res, nil
}

var collectionRe = regexp.MustCompile(`(?i)[\s:\-–(\[]+(?:the\s+)?(?:film)?(?:collection|filmreihe|reihe|sammlung|saga|trilog(?:y|ie)|quadrilog(?:y|ie)|kollektion|box-?set|filme)[)\]]?\s*$`)

func (t *tmdb) boxSet(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id := lookupID(l, idTmdb)
	if id == "" {
		bare := func(s string) string { return collectionRe.ReplaceAllString(s, "") }
		f := finder{search: func(ctx context.Context, term string, _ int) ([]candidate, error) {
			es, err := t.search(ctx, "collection", term, 0, l)
			cs := t.candidates(es)
			for i := range cs {
				cs[i].titles = append(cs[i].titles, bare(cs[i].titles[0]), bare(cs[i].titles[1]))
			}
			return cs, err
		}}
		c, err := f.find(ctx, []guess{{name: bare(idTagRe.ReplaceAllString(l.Name, ""))}})
		if c == nil {
			return nil, err
		}
		id = c.id
	}
	var e tmdbEntry
	ok, err := t.get(ctx, &e, "/collection/"+id, "language", tmdbLanguage(l.Language, l.Country), "append_to_response", "translations")
	if !ok {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tmdbName}
	it.Name = e.Name
	it.Overview, res.Language = e.text(e.Overview, l.Language, l.Country, trOverview)
	res.Language = cmp.Or(res.Language, l.Language)
	setID(it, idTmdb, itoa(e.ID))
	return res, nil
}

// --- Ähnliche Titel ---

func (t *tmdb) similar(ctx context.Context, l metadata.Lookup, limit int) ([]Similar, error) {
	id := lookupID(l, idTmdb)
	if id == "" || limit <= 0 || l.Kind != dto.BaseItemKindMovie && l.Kind != dto.BaseItemKindSeries {
		return nil, nil
	}
	var out []Similar
	for page := 1; page <= 25; page++ {
		var r struct {
			Pages   int         `json:"total_pages"`
			Results []tmdbEntry `json:"results"`
		}
		ok, err := t.get(ctx, &r, "/"+searchKind(l.Kind == dto.BaseItemKindSeries)+"/"+id+"/recommendations", "page", itoa(page))
		if err != nil {
			return out, err
		}
		for _, e := range r.Results {
			if e.ID > 0 {
				out = append(out, Similar{idTmdb, itoa(e.ID)})
			}
			if len(out) == limit {
				return out, nil
			}
		}
		if !ok || len(r.Results) == 0 || page >= r.Pages {
			break
		}
	}
	return out, nil
}
