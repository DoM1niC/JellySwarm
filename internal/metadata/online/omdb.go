package online

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const omdbName = "The Open Movie Database"

// omdb kennt nur englische Texte.
type omdb struct {
	cfg  OMDbConfig
	base string
	src  *source
}

// omdbText liest „N/A“ als leer.
type omdbText string

func (t *omdbText) UnmarshalJSON(b []byte) error {
	var s string
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	} else if string(b) != "null" {
		s = string(b)
	}
	if s = strings.TrimSpace(html.UnescapeString(s)); strings.EqualFold(s, "N/A") {
		s = ""
	}
	*t = omdbText(s)
	return nil
}

type omdbEntry struct {
	Title, Year, Rated, Released, Runtime, Genre, Director, Writer, Actors, Plot, Language, Poster, Response omdbText

	ImdbRating omdbText `json:"imdbRating"`
	ImdbVotes  omdbText `json:"imdbVotes"`
	ImdbID     omdbText `json:"imdbID"`
	Episode    omdbText
	Ratings    []struct{ Source, Value omdbText }
	Search     []omdbEntry
	Episodes   []omdbEntry
}

func (*omdb) Name() string { return omdbName }

func (*omdb) Supports(k store.Kind) bool {
	return slices.Contains([]store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindEpisode, dto.BaseItemKindTrailer}, k)
}

func (o *omdb) get(ctx context.Context, q url.Values) (*omdbEntry, error) {
	q.Set("apikey", o.cfg.APIKey)
	q.Set("r", "json")
	var e omdbEntry
	ok, err := o.src.get(ctx, request{url: o.base + "?" + q.Encode(), ttl: 24 * time.Hour}, &e)
	if !ok || !strings.EqualFold(string(e.Response), "true") {
		return nil, err
	}
	return &e, nil
}

func (o *omdb) byID(ctx context.Context, imdb string) (*omdbEntry, error) {
	return o.get(ctx, url.Values{"i": {imdb}, "plot": {"short"}, "tomatoes": {"true"}})
}

func omdbKind(k store.Kind) string {
	if k == dto.BaseItemKindSeries {
		return "series"
	}
	return "movie"
}

func omdbYear(y omdbText) int {
	if len(y) < 4 {
		return 0
	}
	return atoi(string(y[:4]))
}

func omdbDate(v omdbText) dto.Time {
	for _, f := range []string{"02 Jan 2006", time.DateOnly} {
		if t, err := time.ParseInLocation(f, string(v), time.Local); err == nil {
			return dto.At(t)
		}
	}
	return dto.Time{}
}

func (o *omdb) search(ctx context.Context, k store.Kind, term string, year int) ([]omdbEntry, error) {
	q := url.Values{"s": {term}, "type": {omdbKind(k)}}
	if year > 0 {
		q.Set("y", itoa(year))
	}
	e, err := o.get(ctx, q)
	if e == nil {
		return nil, err
	}
	return e.Search, nil
}

func (o *omdb) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	var found []omdbEntry
	id := lookupID(l, idImdb)
	if l.Kind == dto.BaseItemKindEpisode {
		series := idOf(l.SeriesProviderIDs, idImdb)
		if series == "" || l.IndexNumber == nil {
			return nil, nil
		}
		e, err := o.get(ctx, url.Values{"i": {series}, "Season": {itoa(intOr(l.ParentIndexNumber, 1))}, "Episode": {itoa(*l.IndexNumber)}})
		if e == nil {
			return nil, err
		}
		found = []omdbEntry{*e}
	} else if id != "" {
		e, err := o.byID(ctx, id)
		if e == nil {
			return nil, err
		}
		found = []omdbEntry{*e}
	} else {
		for _, g := range guesses(l.Name, "", intOr(l.Year, 0), l.Kind == dto.BaseItemKindSeries) {
			var err error
			if found, err = o.search(ctx, l.Kind, g.name, g.year); err != nil {
				return nil, err
			}
			if len(found) > 0 {
				break
			}
		}
	}
	var out []dto.RemoteSearchResult
	for _, e := range found {
		r := newSearchResult(omdbName, string(e.Title))
		r.IndexNumber, r.ParentIndexNumber, r.IndexNumberEnd = l.IndexNumber, l.ParentIndexNumber, l.IndexNumberEnd
		r.ImageUrl, r.Overview = string(e.Poster), string(e.Plot)
		r.PremiereDate = omdbDate(e.Released).Ptr()
		r.ProductionYear = dto.NonZero(omdbYear(e.Year))
		setResultID(&r, idImdb, string(e.ImdbID))
		out = append(out, r)
	}
	return out, nil
}

func (o *omdb) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	if l.Kind == dto.BaseItemKindEpisode {
		return o.episode(ctx, l)
	}
	if !o.Supports(l.Kind) {
		return nil, nil
	}
	id := lookupID(l, idImdb)
	if id == "" {
		f := finder{search: func(ctx context.Context, term string, year int) ([]candidate, error) {
			es, err := o.search(ctx, l.Kind, term, year)
			var cs []candidate
			for _, e := range es {
				cs = append(cs, candidate{id: string(e.ImdbID), titles: []string{string(e.Title)}, year: omdbYear(e.Year)})
			}
			return cs, err
		}}
		c, err := f.find(ctx, guesses(l.Name, l.Path, intOr(l.Year, 0), l.Kind == dto.BaseItemKindSeries))
		if c == nil {
			return nil, err
		}
		id = c.id
	}
	e, err := o.byID(ctx, id)
	if e == nil {
		return nil, err
	}
	return o.result(e, l), nil
}

func (o *omdb) episode(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	series := idOf(l.SeriesProviderIDs, idImdb)
	if series == "" || l.IndexNumber == nil || l.ParentIndexNumber == nil {
		return nil, nil
	}
	s, err := o.get(ctx, url.Values{"i": {series}, "season": {itoa(*l.ParentIndexNumber)}, "detail": {"full"}})
	if s == nil {
		return nil, err
	}
	own := idOf(l.ProviderIDs, idImdb)
	i := slices.IndexFunc(s.Episodes, func(e omdbEntry) bool { return own != "" && strings.EqualFold(string(e.ImdbID), own) })
	if i < 0 {
		i = slices.IndexFunc(s.Episodes, func(e omdbEntry) bool { return atoi(string(e.Episode)) == *l.IndexNumber && e.Episode != "" })
	}
	if i < 0 {
		return nil, nil
	}
	res := o.result(&s.Episodes[i], l)
	res.Item.IndexNumber, res.Item.ParentIndexNumber, res.Item.Data.IndexNumberEnd = l.IndexNumber, l.ParentIndexNumber, l.IndexNumberEnd
	return res, nil
}

func (o *omdb) result(e *omdbEntry, l metadata.Lookup) *metadata.Result {
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Language: "en", Provider: omdbName}
	// Titel, Freigabe und Genres gibt es nicht übersetzt; sie zählen nur, wenn Englisch gewünscht ist.
	if strings.EqualFold(lookupLang(l), "en") {
		it.Name = string(e.Title)
		if strings.EqualFold(l.Country, "us") {
			it.OfficialRating = string(e.Rated)
		}
		it.Genres = distinct(strings.Split(string(e.Genre), ","))
	}
	it.ProductionYear = dto.NonZero(omdbYear(e.Year))
	for _, r := range e.Ratings {
		if r.Source == "Rotten Tomatoes" {
			if n, err := strconv.ParseFloat(strings.TrimSuffix(string(r.Value), "%"), 64); err == nil {
				it.CriticRating = &n
			}
		}
	}
	if n, err := strconv.ParseFloat(string(e.ImdbRating), 64); err == nil {
		it.CommunityRating = rating(n)
	}
	it.Overview = string(e.Plot)
	lang, _, _ := strings.Cut(string(e.Language), ",")
	it.OriginalLanguage = strings.TrimSpace(lang)
	setID(it, idImdb, string(e.ImdbID))
	if o.cfg.CastAndCrew {
		res.People = omdbPeople(res.People, string(e.Director), dto.PersonKindDirector)
		res.People = omdbPeople(res.People, string(e.Writer), dto.PersonKindWriter)
		res.People = omdbPeople(res.People, string(e.Actors), dto.PersonKindActor)
	}
	return res
}

// omdbPeople zerlegt „Mari Okada (screenplay), Jack Salvatore, Jr.“ in einzelne Personen.
func omdbPeople(people []store.Person, credits string, kind dto.PersonKind) []store.Person {
	var names []string
	depth, start := 0, 0
	add := func(s string) {
		s, _, _ = strings.Cut(s, "(")
		if s = strings.TrimSpace(s); s == "" {
			return
		}
		if len(names) > 0 && containsFold([]string{"Jr", "Jnr", "Sr", "Snr", "II", "III", "IV", "V"}, strings.TrimSuffix(s, ".")) {
			names[len(names)-1] += ", " + s
			return
		}
		names = append(names, s)
	}
	for i := range len(credits) {
		switch credits[i] {
		case '(':
			depth++
		case ')':
			depth = max(0, depth-1)
		case ',':
			if depth == 0 {
				add(credits[start:i])
				start = i + 1
			}
		}
	}
	add(credits[start:])
	for _, n := range names {
		people = addPerson(people, store.Person{Name: n, Type: kind})
	}
	return people
}

func (*omdb) SupportsImages(k store.Kind) []dto.ImageType {
	if k == dto.BaseItemKindMovie || k == dto.BaseItemKindTrailer || k == dto.BaseItemKindEpisode {
		return []dto.ImageType{dto.ImageTypePrimary}
	}
	return nil
}

func (o *omdb) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	id := lookupID(l, idImdb)
	if id == "" || len(o.SupportsImages(l.Kind)) == 0 {
		return nil, nil
	}
	e, err := o.byID(ctx, id)
	if e == nil || e.Poster == "" {
		return nil, err
	}
	return []metadata.RemoteImage{{Provider: omdbName, URL: string(e.Poster), Type: dto.ImageTypePrimary}}, nil
}
