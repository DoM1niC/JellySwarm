package online

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	tvdbName     = "TheTVDB"
	tvdbTTL      = time.Hour
	tvdbTokenTTL = 25 * 24 * time.Hour // gültig ist die Anmeldung einen Monat
)

type tvdb struct {
	cfg  TVDBConfig
	base string
	src  *source

	mu      sync.Mutex
	token   string
	expires time.Time
}

type tvdbTranslations struct {
	Names []struct {
		Name     string `json:"name"`
		Language string `json:"language"`
		IsAlias  bool   `json:"isAlias"`
	} `json:"nameTranslations"`
	Overviews []struct {
		Overview string `json:"overview"`
		Language string `json:"language"`
	} `json:"overviewTranslations"`
}

type tvdbRemoteID struct {
	ID     string `json:"id"`
	Source string `json:"sourceName"`
}

type tvdbArtwork struct {
	Image     string `json:"image"`
	Thumbnail string `json:"thumbnail"`
	Language  string `json:"language"`
	Type      int    `json:"type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

// tvdbEntry fasst Serie, Staffel, Folge, Film und Person zusammen.
type tvdbEntry struct {
	ID               int             `json:"id"`
	Name             string          `json:"name"`
	Slug             string          `json:"slug"`
	Image            string          `json:"image"`
	Overview         string          `json:"overview"`
	Year             string          `json:"year"`
	OriginalLanguage string          `json:"originalLanguage"`
	FirstAired       string          `json:"firstAired"`
	LastAired        string          `json:"lastAired"`
	Aired            string          `json:"aired"`
	AirsTime         string          `json:"airsTime"`
	AirsDays         map[string]bool `json:"airsDays"`
	AverageRuntime   int             `json:"averageRuntime"`
	Runtime          int             `json:"runtime"`
	Number           int             `json:"number"`
	SeasonNumber     int             `json:"seasonNumber"`
	AirsBeforeSeason *int            `json:"airsBeforeSeason"`
	AirsAfterSeason  *int            `json:"airsAfterSeason"`
	AirsBeforeEp     *int            `json:"airsBeforeEpisode"`
	Birth            string          `json:"birth"`
	Death            string          `json:"death"`
	BirthPlace       string          `json:"birthPlace"`
	Status           struct {
		Name string `json:"name"`
	} `json:"status"`
	FirstRelease struct {
		Date string `json:"date"`
	} `json:"first_release"`
	OriginalNetwork struct {
		Name string `json:"name"`
	} `json:"originalNetwork"`
	Genres []struct {
		Name string `json:"name"`
	} `json:"genres"`
	ContentRatings []struct {
		Name    string `json:"name"`
		Country string `json:"country"`
	} `json:"contentRatings"`
	RemoteIDs  []tvdbRemoteID  `json:"remoteIds"`
	Companies  json.RawMessage `json:"companies"` // Filme: Objekt je Art, Serien: Liste
	Lists      json.RawMessage `json:"lists"`     // Liste oder Objekt
	Characters []struct {
		Name       string `json:"name"`
		PeopleID   int    `json:"peopleId"`
		PeopleType string `json:"peopleType"`
		PersonName string `json:"personName"`
		PersonImg  string `json:"personImgURL"`
		Sort       int    `json:"sort"`
	} `json:"characters"`
	Seasons []struct {
		ID     int `json:"id"`
		Number int `json:"number"`
		Type   struct {
			Type string `json:"type"`
		} `json:"type"`
	} `json:"seasons"`
	Artworks     []tvdbArtwork    `json:"artworks"`
	Artwork      []tvdbArtwork    `json:"artwork"` // Staffeln
	Translations tvdbTranslations `json:"translations"`
}

func (*tvdb) Name() string { return tvdbName }

func (*tvdb) Supports(k store.Kind) bool {
	switch k {
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindPerson:
		return true
	}
	return false
}

// authorize meldet sich an und merkt sich das Token im Arbeitsspeicher.
func (t *tvdb) authorize(ctx context.Context, renew bool) (string, error) {
	t.mu.Lock()
	token := t.token
	if renew || time.Now().After(t.expires) {
		token = ""
	}
	t.mu.Unlock()
	if token != "" {
		return "Bearer " + token, nil
	}
	body, _ := json.Marshal(map[string]string{"apikey": t.cfg.APIKey, "pin": t.cfg.PIN})
	var r struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	ok, err := t.src.get(ctx, request{url: t.base + "/login", body: body, key: "login"}, &r)
	if err != nil {
		return "", err
	}
	if !ok || r.Data.Token == "" {
		return "", &StatusError{t.src.name, http.StatusUnauthorized, "/login"}
	}
	t.mu.Lock()
	t.token, t.expires = r.Data.Token, time.Now().Add(tvdbTokenTTL)
	t.mu.Unlock()
	return "Bearer " + r.Data.Token, nil
}

func tvdbGet[T any](ctx context.Context, t *tvdb, path string, ttl time.Duration, pairs ...string) (*T, error) {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var r struct {
		Data *T `json:"data"`
	}
	_, err := t.src.get(ctx, request{url: t.base + path, ttl: ttl, auth: t.authorize}, &r)
	return r.Data, err
}

func (t *tvdb) entry(ctx context.Context, kind, id string) (*tvdbEntry, error) {
	e, err := tvdbGet[tvdbEntry](ctx, t, "/"+kind+"/"+id+"/extended", tvdbTTL, "meta", "translations")
	if e == nil || e.ID == 0 {
		return nil, err
	}
	return e, nil
}

// tvdbLang liefert den Sprachcode von TheTVDB (ISO 639-2 mit Sonderfällen).
func tvdbLang(lang string) string {
	switch strings.ToLower(lang) {
	case "":
		return ""
	case "zh-tw":
		return "zhtw"
	case "pt-br":
		return "pt"
	case "pt-pt":
		return "por"
	}
	return iso3(lang)
}

// tvdbLangBack liefert umgekehrt den in Jellyfin üblichen Code.
func tvdbLangBack(l string) string {
	switch l = strings.ToLower(l); l {
	case "":
		return ""
	case "zhtw":
		return "zh-tw"
	case "pt":
		return "pt-br"
	case "por":
		return "pt-pt"
	}
	return iso2(l)
}

// name liefert den Titel in der gewünschten Sprache, sonst auf Englisch, sonst den Originaltitel.
func (e *tvdbEntry) name(lang string, alias bool) string {
	for _, l := range []string{tvdbLang(lang), "eng"} {
		for _, n := range e.Translations.Names {
			if n.Language == l && n.Name != "" && (alias || !n.IsAlias) {
				return n.Name
			}
		}
		if l != "" && l == e.OriginalLanguage {
			break
		}
	}
	return e.Name
}

func (e *tvdbEntry) overview(lang string) (text, language string) {
	for _, l := range []string{tvdbLang(lang), "eng", e.OriginalLanguage} {
		for _, o := range e.Translations.Overviews {
			if v := strings.TrimSpace(o.Overview); v != "" && o.Language == l && l != "" {
				if l == tvdbLang(lang) {
					return v, lang
				}
				return v, tvdbLangBack(l)
			}
		}
	}
	return strings.TrimSpace(e.Overview), tvdbLangBack(e.OriginalLanguage)
}

func (e *tvdbEntry) remote(sources ...string) string {
	for _, r := range e.RemoteIDs {
		if containsFold(sources, r.Source) {
			// TMDb-IDs stehen manchmal mit Titel da: „603-the-matrix“
			id, _, _ := strings.Cut(r.ID, "-")
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func (e *tvdbEntry) remoteIDs(set func(key, v string)) {
	set(idImdb, e.remote("IMDB"))
	set(idTmdb, e.remote("TheMovieDB.com"))
	set(idZap2It, e.remote("Zap2It", "TMS (Zap2It)"))
}

type tvdbHit struct {
	TvdbID       string            `json:"tvdb_id"`
	Name         string            `json:"name"`
	Year         string            `json:"year"`
	Country      string            `json:"country"`
	ImageURL     string            `json:"image_url"`
	Overview     string            `json:"overview"`
	Aliases      []string          `json:"aliases"`
	Translations map[string]string `json:"translations"`
	Overviews    map[string]string `json:"overviews"`
	FirstAired   string            `json:"first_air_time"`
	RemoteIDs    []tvdbRemoteID    `json:"remote_ids"`
}

func (t *tvdb) search(ctx context.Context, kind, term string, year int) ([]tvdbHit, error) {
	y := ""
	if year > 0 {
		y = itoa(year)
	}
	r, err := tvdbGet[[]tvdbHit](ctx, t, "/search", tvdbTTL, "query", term, "type", kind, "limit", "10", "year", y)
	if r == nil {
		return nil, err
	}
	return *r, nil
}

// byRemote löst eine fremde ID auf. TheTVDB durchsucht dabei alle Quellen zugleich, deshalb muss der Eintrag die ID auch
// wirklich unter der richtigen Quelle führen.
func (t *tvdb) byRemote(ctx context.Context, kind, id string, sources ...string) (*tvdbEntry, error) {
	r, err := tvdbGet[[]map[string]json.RawMessage](ctx, t, "/search/remoteid/"+url.PathEscape(id), tvdbTTL)
	if r == nil {
		return nil, err
	}
	key := map[string]string{"series": "series", "movies": "movie", "people": "people"}[kind]
	n := 0
	for _, x := range *r {
		var e struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(x[key], &e) != nil || e.ID == 0 {
			continue
		}
		if n++; n > 3 {
			break
		}
		full, err := t.entry(ctx, kind, itoa(e.ID))
		if err != nil {
			return nil, err
		}
		if full != nil && slices.ContainsFunc(full.RemoteIDs, func(o tvdbRemoteID) bool {
			v, _, _ := strings.Cut(o.ID, "-")
			return containsFold(sources, o.Source) && strings.EqualFold(v, id)
		}) {
			return full, nil
		}
	}
	return nil, nil
}

func tvdbPath(k store.Kind) string {
	switch k {
	case dto.BaseItemKindMovie:
		return "movies"
	case dto.BaseItemKindPerson:
		return "people"
	}
	return "series"
}

// identify liefert Serie, Film oder Person: über die eigene ID, über fremde IDs, über den Namen.
func (t *tvdb) identify(ctx context.Context, l metadata.Lookup, byName bool) (*tvdbEntry, error) {
	kind := tvdbPath(l.Kind)
	if id := lookupID(l, idTvdb); id != "" {
		if e, err := t.entry(ctx, kind, id); e != nil || err != nil {
			return e, err
		}
	}
	for _, r := range []struct {
		key     string
		sources []string
	}{{idImdb, []string{"IMDB"}}, {idTmdb, []string{"TheMovieDB.com"}}, {idZap2It, []string{"Zap2It", "TMS (Zap2It)"}}} {
		if id := lookupID(l, r.key); id != "" {
			if e, err := t.byRemote(ctx, kind, id, r.sources...); e != nil || err != nil {
				return e, err
			}
		}
	}
	if !byName {
		return nil, nil
	}
	search := map[string]string{"series": "series", "movies": "movie", "people": "person"}[kind]
	if kind == "people" {
		hits, err := t.search(ctx, search, l.Name, 0)
		for _, h := range hits {
			if positive(h.TvdbID) && squash(fold(h.Name)) == squash(fold(l.Name)) {
				return t.entry(ctx, kind, h.TvdbID)
			}
		}
		return nil, err
	}
	f := finder{search: func(ctx context.Context, term string, year int) ([]candidate, error) {
		hits, err := t.search(ctx, search, term, year)
		var cs []candidate
		for _, h := range hits {
			if !positive(h.TvdbID) {
				continue
			}
			c := candidate{id: h.TvdbID, year: atoi(h.Year), titles: append([]string{h.Name}, h.Aliases...)}
			for _, x := range []string{tvdbLang(l.Language), "eng"} {
				c.titles = append(c.titles, h.Translations[x])
			}
			if h.Country != "" {
				c.countries = []string{region2(h.Country)}
			}
			cs = append(cs, c)
		}
		return cs, err
	}}
	c, err := f.find(ctx, guesses(l.Name, l.Path, intOr(l.Year, 0), kind == "series"))
	if c == nil {
		return nil, err
	}
	return t.entry(ctx, kind, c.id)
}

func (t *tvdb) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	l.Language = lookupLang(l)
	switch l.Kind {
	case dto.BaseItemKindEpisode:
		res, err := t.episode(ctx, l)
		if res == nil {
			return nil, err
		}
		r := newSearchResult(tvdbName, res.Item.Name)
		r.IndexNumber, r.ParentIndexNumber, r.IndexNumberEnd = res.Item.IndexNumber, res.Item.ParentIndexNumber, res.Item.Data.IndexNumberEnd
		r.PremiereDate, r.ProductionYear, r.ProviderIds = res.Item.PremiereDate.Ptr(), res.Item.ProductionYear, res.Item.ProviderIDs
		return []dto.RemoteSearchResult{r}, nil
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindPerson:
	default:
		return nil, nil
	}
	e, err := t.identify(ctx, l, false)
	if err != nil {
		return nil, err
	}
	if e != nil {
		r := newSearchResult(tvdbName, e.name(l.Language, false))
		r.Overview, _ = e.overview(l.Language)
		r.ImageUrl = tvdbImage(e.Image)
		setResultDate(&r, cmp.Or(e.FirstAired, e.FirstRelease.Date))
		setResultID(&r, idTvdb, itoa(e.ID))
		setResultID(&r, idTvdbSlug, e.Slug)
		e.remoteIDs(func(k, v string) { setResultID(&r, k, v) })
		return []dto.RemoteSearchResult{r}, nil
	}
	kind := map[store.Kind]string{dto.BaseItemKindMovie: "movie", dto.BaseItemKindSeries: "series", dto.BaseItemKindPerson: "person"}[l.Kind]
	var hits []tvdbHit
	if kind == "person" {
		hits, err = t.search(ctx, kind, l.Name, 0)
	} else {
		for _, g := range guesses(l.Name, "", intOr(l.Year, 0), kind == "series") {
			for _, term := range searchTerms(g) {
				if hits, err = t.search(ctx, kind, term, g.year); err != nil || len(hits) > 0 {
					break
				}
			}
			if err != nil || len(hits) > 0 {
				break
			}
		}
	}
	var out []dto.RemoteSearchResult
	for _, h := range hits {
		lang := tvdbLang(l.Language)
		r := newSearchResult(tvdbName, cmp.Or(h.Translations[lang], h.Name))
		r.Overview = cmp.Or(h.Overviews[lang], h.Overviews["eng"], h.Overview)
		r.ImageUrl = tvdbImage(h.ImageURL)
		setResultDate(&r, h.FirstAired)
		if y := atoi(h.Year); y > 0 {
			r.ProductionYear = &y
		}
		setResultID(&r, idTvdb, h.TvdbID)
		(&tvdbEntry{RemoteIDs: h.RemoteIDs}).remoteIDs(func(k, v string) { setResultID(&r, k, v) })
		out = append(out, r)
	}
	return out, err
}

func (t *tvdb) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	l.Language = lookupLang(l)
	switch l.Kind {
	case dto.BaseItemKindEpisode:
		return t.episode(ctx, l)
	case dto.BaseItemKindSeason:
		return t.season(ctx, l)
	case dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindPerson:
	default:
		return nil, nil
	}
	e, err := t.identify(ctx, l, true)
	if e == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tvdbName}
	it.Overview, res.Language = e.overview(l.Language)
	setID(it, idTvdb, itoa(e.ID))
	e.remoteIDs(func(k, v string) { setID(it, k, v) })
	if l.Kind == dto.BaseItemKindPerson {
		it.Name = cmp.Or(l.Name, e.Name)
		if it.Overview == "" {
			res.Language = l.Language
		}
		it.PremiereDate, _ = date(e.Birth)
		it.EndDate, _ = date(e.Death)
		it.ProductionLocations = distinct([]string{e.BirthPlace})
		return res, nil
	}
	it.Name, it.OriginalTitle = e.name(l.Language, false), e.Name
	it.OriginalLanguage = tvdbLangBack(e.OriginalLanguage)
	setID(it, idTvdbSlug, e.Slug)
	setID(it, idTvdbCollection, e.collections())
	for _, c := range []string{country3(l.Country), "usa"} {
		for _, r := range e.ContentRatings {
			if it.OfficialRating == "" && c != "" && strings.EqualFold(r.Country, c) {
				it.OfficialRating = tvdbRating(c, r.Name)
			}
		}
	}
	for _, g := range e.Genres {
		it.Genres = append(it.Genres, g.Name)
	}
	it.Genres = distinct(it.Genres)
	res.People = e.people()
	if l.Kind == dto.BaseItemKindMovie {
		setDate(it, e.FirstRelease.Date)
		it.RunTimeTicks = minutes(e.Runtime)
		var c struct {
			Studio []tmdbNode `json:"studio"`
		}
		if json.Unmarshal(e.Companies, &c) == nil {
			it.Studios = names(c.Studio)
		}
		return res, nil
	}
	setDate(it, e.FirstAired)
	it.RunTimeTicks = minutes(e.AverageRuntime)
	it.Studios = distinct([]string{e.OriginalNetwork.Name})
	it.Data.AirTime = e.AirsTime
	for d := time.Sunday; d <= time.Saturday; d++ {
		if e.AirsDays[strings.ToLower(d.String())] {
			it.Data.AirDays = append(it.Data.AirDays, d.String())
		}
	}
	switch strings.ToLower(e.Status.Name) {
	case "continuing":
		it.Data.Status = dto.SeriesStatusContinuing
	case "ended":
		it.Data.Status = dto.SeriesStatusEnded
		it.EndDate, _ = date(e.LastAired)
	case "upcoming", "unreleased":
		it.Data.Status = dto.SeriesStatusUnreleased
	}
	return res, nil
}

// tvdbRating bringt deutsche Freigaben („12“, „FSK 12“) in die Form von TMDb.
func tvdbRating(country, v string) string {
	if country != "deu" {
		return v
	}
	return "FSK-" + strings.TrimLeft(strings.TrimPrefix(strings.ToUpper(v), "FSK"), " -")
}

// collections ist die Liste der offiziellen Sammlungen in der Form des Plugins: „12;34;“.
func (e *tvdbEntry) collections() string {
	var lists []struct {
		ID       int  `json:"id"`
		Official bool `json:"isOfficial"`
	}
	if json.Unmarshal(e.Lists, &lists) != nil {
		return ""
	}
	s := ""
	for _, l := range lists {
		if l.Official {
			s += itoa(l.ID) + ";"
		}
	}
	return s
}

func (e *tvdbEntry) people() []store.Person {
	kinds := map[string]dto.PersonKind{"actor": dto.PersonKindActor, "director": dto.PersonKindDirector, "producer": dto.PersonKindProducer,
		"writer": dto.PersonKindWriter, "guest star": dto.PersonKindGuestStar}
	var out []store.Person
	for _, c := range e.Characters {
		k, ok := kinds[strings.ToLower(c.PeopleType)]
		if !ok || strings.TrimSpace(c.PersonName) == "" {
			continue
		}
		p := store.Person{Name: c.PersonName, Type: k, ImageURL: tvdbImage(c.PersonImg), ProviderIDs: personIDs(idTvdb, itoa(c.PeopleID))}
		if k == dto.PersonKindActor || k == dto.PersonKindGuestStar {
			p.Role, p.SortOrder = c.Name, dto.P(c.Sort)
		}
		out = addPerson(out, p)
	}
	return out
}

// tvdbOrder übersetzt die Anzeigereihenfolge in den Staffeltyp von TheTVDB.
func tvdbOrder(order string) string {
	switch o := strings.ToLower(order); o {
	case "dvd", "absolute", "regional", "alternate", "altdvd", "alttwo":
		return o
	}
	return "official"
}

func (t *tvdb) seasonID(ctx context.Context, l metadata.Lookup, order string) (string, error) {
	series := idOf(l.SeriesProviderIDs, idTvdb)
	if series == "" || l.IndexNumber == nil {
		return "", nil
	}
	e, err := t.entry(ctx, "series", series)
	if e == nil {
		return "", err
	}
	for _, s := range e.Seasons {
		if s.Number == *l.IndexNumber && strings.EqualFold(s.Type.Type, order) {
			return itoa(s.ID), nil
		}
	}
	return "", nil
}

func (t *tvdb) season(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id := idOf(l.ProviderIDs, idTvdb)
	if id == "" {
		var err error
		if id, err = t.seasonID(ctx, l, tvdbOrder(l.SeriesDisplayOrder)); id == "" {
			return nil, err
		}
	}
	e, err := t.entry(ctx, "seasons", id)
	if e == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: tvdbName}
	it.IndexNumber = l.IndexNumber
	if it.Overview, res.Language = e.overview(l.Language); it.Overview == "" {
		res.Language = l.Language
	}
	if t.cfg.ImportSeasonName {
		it.Name, it.OriginalTitle = e.name(l.Language, true), e.Name
	}
	setID(it, idTvdb, itoa(e.ID))
	return res, nil
}

// episodeID sucht die Folge in der gewählten Reihenfolge über Nummer oder Sendedatum.
func (t *tvdb) episodeID(ctx context.Context, l metadata.Lookup, n *int) (string, error) {
	series := idOf(l.SeriesProviderIDs, idTvdb)
	if series == "" {
		return "", nil
	}
	order := tvdbOrder(l.SeriesDisplayOrder)
	q := []string{"page", "0"}
	switch {
	case n != nil:
		season := intOr(l.ParentIndexNumber, 1)
		if order == "absolute" { // eine Staffel für alles; Specials gibt es nur in der normalen Zählung
			if season == 0 {
				order = "official"
			} else {
				season = 1
			}
		}
		q = append(q, "season", itoa(season), "episodeNumber", itoa(*n))
	case !l.PremiereDate.IsZero():
		q = append(q, "airDate", l.PremiereDate.Local().Format(time.DateOnly))
	default:
		return "", nil
	}
	r, err := tvdbGet[struct {
		Episodes []tvdbEntry `json:"episodes"`
	}](ctx, t, "/series/"+series+"/episodes/"+order, tvdbTTL, q...)
	if r == nil || len(r.Episodes) == 0 || n == nil && len(r.Episodes) > 1 {
		return "", err
	}
	return itoa(r.Episodes[0].ID), nil
}

func (t *tvdb) episode(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	own := idOf(l.ProviderIDs, idTvdb)
	last := intOr(l.IndexNumber, 0)
	if e := intOr(l.IndexNumberEnd, last); e > last && e-last <= 50 {
		last = e
	}
	var all []*tvdbEntry
	for n := intOr(l.IndexNumber, 0); n <= last; n++ {
		num := &n
		if l.IndexNumber == nil {
			num = nil
		}
		id := own
		if own = ""; id == "" {
			var err error
			if id, err = t.episodeID(ctx, l, num); err != nil {
				return nil, err
			}
		}
		if id == "" {
			continue
		}
		e, err := t.entry(ctx, "episodes", id)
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
	res := &metadata.Result{Item: it, Provider: tvdbName}
	it.IndexNumber, it.ParentIndexNumber, it.Data.IndexNumberEnd = l.IndexNumber, l.ParentIndexNumber, l.IndexNumberEnd
	if it.IndexNumber == nil {
		it.IndexNumber = dto.P(e.Number)
		it.ParentIndexNumber = dto.P(e.SeasonNumber)
	}
	var titles, originals, overviews []string
	for _, x := range all {
		o, lang := x.overview(l.Language)
		titles, originals, overviews = append(titles, x.name(l.Language, false)), append(originals, x.Name), append(overviews, o)
		if o != "" {
			res.Language = cmp.Or(res.Language, lang)
		}
	}
	res.Language = cmp.Or(res.Language, l.Language)
	it.Name, it.OriginalTitle, it.Overview = joinTexts(titles), joinTexts(originals), joinTexts(overviews)
	// Die Einordnung der Specials bezieht sich auf die normale Zählung.
	if o := strings.ToLower(l.SeriesDisplayOrder); o == "" || o == "aired" {
		it.Data.AirsBeforeSeasonNumber, it.Data.AirsAfterSeasonNumber = e.AirsBeforeSeason, e.AirsAfterSeason
		it.Data.AirsBeforeEpisodeNumber = e.AirsBeforeEp
	}
	setDate(it, e.Aired)
	it.RunTimeTicks = minutes(e.Runtime)
	setID(it, idTvdb, itoa(e.ID))
	setID(it, idImdb, e.remote("IMDB"))
	res.People = e.people()
	return res, nil
}

// --- Bilder ---

func tvdbImage(u string) string {
	if strings.HasPrefix(u, "/banners/") {
		return "https://artworks.thetvdb.com" + u
	}
	if p, err := url.Parse(u); err != nil || p.Scheme != "https" && p.Scheme != "http" || strings.HasSuffix(p.Path, "/") || p.Path == "" {
		return ""
	}
	return u
}

func (*tvdb) SupportsImages(k store.Kind) []dto.ImageType {
	switch k {
	case dto.BaseItemKindSeries, dto.BaseItemKindMovie, dto.BaseItemKindSeason:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBanner, dto.ImageTypeBackdrop, dto.ImageTypeLogo, dto.ImageTypeArt}
	case dto.BaseItemKindEpisode, dto.BaseItemKindPerson:
		return []dto.ImageType{dto.ImageTypePrimary}
	}
	return nil
}

func (t *tvdb) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	var e *tvdbEntry
	var err error
	switch l.Kind {
	case dto.BaseItemKindSeries, dto.BaseItemKindMovie, dto.BaseItemKindPerson:
		e, err = t.identify(ctx, l, false)
	case dto.BaseItemKindSeason:
		for _, o := range []string{tvdbOrder(l.SeriesDisplayOrder), "official"} {
			var id string
			if id, err = t.seasonID(ctx, l, o); id == "" {
				continue
			}
			if e, err = t.entry(ctx, "seasons", id); e != nil && len(e.Artwork) > 0 {
				break
			}
		}
	case dto.BaseItemKindEpisode:
		id := idOf(l.ProviderIDs, idTvdb)
		if id == "" {
			if id, err = t.episodeID(ctx, l, l.IndexNumber); id == "" {
				return nil, err
			}
		}
		e, err = t.entry(ctx, "episodes", id)
	}
	if e == nil {
		return nil, err
	}
	if l.Kind == dto.BaseItemKindEpisode || l.Kind == dto.BaseItemKindPerson {
		u := tvdbImage(e.Image)
		if u == "" {
			return nil, nil
		}
		return []metadata.RemoteImage{{Provider: tvdbName, URL: u, Type: dto.ImageTypePrimary}}, nil
	}
	types, err := tvdbGet[[]tmdbNode](ctx, t, "/artwork/types", 7*24*time.Hour)
	if types == nil {
		return nil, err
	}
	kinds := map[int]dto.ImageType{}
	for _, x := range *types {
		if k, ok := map[string]dto.ImageType{"poster": dto.ImageTypePrimary, "banner": dto.ImageTypeBanner, "background": dto.ImageTypeBackdrop,
			"clearlogo": dto.ImageTypeLogo, "clearart": dto.ImageTypeArt}[strings.ToLower(x.Name)]; ok {
			kinds[x.ID] = k
		}
	}
	var out []metadata.RemoteImage
	for _, a := range append(e.Artworks, e.Artwork...) {
		u, k := tvdbImage(a.Image), kinds[a.Type]
		if u == "" || k == "" {
			continue
		}
		out = append(out, metadata.RemoteImage{Provider: tvdbName, URL: u, ThumbURL: tvdbImage(a.Thumbnail), Type: k, Width: a.Width,
			Height: a.Height, Language: tvdbLangBack(a.Language), RatingType: dto.RatingTypeScore})
	}
	sortByLanguage(out, l.Language)
	return out, nil
}
