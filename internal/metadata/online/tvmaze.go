package online

import (
	"cmp"
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	tvmazeName = "TVmaze"
	tvmazeTTL  = 15 * time.Minute
)

// tvmaze kennt nur englische Texte.
type tvmaze struct {
	base string
	src  *source
}

type tvmazeImage struct {
	Medium   string `json:"medium"`
	Original string `json:"original"`
}

type tvmazeShow struct {
	ID             int      `json:"id"`
	Name           string   `json:"name"`
	Language       string   `json:"language"`
	Genres         []string `json:"genres"`
	Status         string   `json:"status"`
	Premiered      string   `json:"premiered"`
	Ended          string   `json:"ended"`
	Weight         int      `json:"weight"`
	Runtime        int      `json:"runtime"`
	AverageRuntime int      `json:"averageRuntime"`
	Summary        string   `json:"summary"`
	Rating         struct {
		Average float64 `json:"average"`
	} `json:"rating"`
	Schedule struct {
		Time string   `json:"time"`
		Days []string `json:"days"`
	} `json:"schedule"`
	Network    tvmazeNetwork `json:"network"`
	WebChannel tvmazeNetwork `json:"webChannel"`
	Externals  struct {
		TvRage int    `json:"tvrage"`
		Tvdb   int    `json:"thetvdb"`
		Imdb   string `json:"imdb"`
	} `json:"externals"`
	Image tvmazeImage `json:"image"`
}

type tvmazeNetwork struct {
	Name    string `json:"name"`
	Country struct {
		Code string `json:"code"`
	} `json:"country"`
}

type tvmazeEpisode struct {
	ID      int         `json:"id"`
	Name    string      `json:"name"`
	Season  int         `json:"season"`
	Number  int         `json:"number"`
	Type    string      `json:"type"`
	AirDate string      `json:"airdate"`
	Runtime int         `json:"runtime"`
	Summary string      `json:"summary"`
	Image   tvmazeImage `json:"image"`
	Rating  struct {
		Average float64 `json:"average"`
	} `json:"rating"`
}

func (e *tvmazeEpisode) regular() bool { return e.Type == "" || e.Type == "regular" }

type tvmazeSeason struct {
	ID        int         `json:"id"`
	Number    int         `json:"number"`
	Name      string      `json:"name"`
	Premiered string      `json:"premiereDate"`
	Ended     string      `json:"endDate"`
	Summary   string      `json:"summary"`
	Image     tvmazeImage `json:"image"`
}

func (*tvmaze) Name() string { return tvmazeName }

func (*tvmaze) Supports(k store.Kind) bool {
	return k == dto.BaseItemKindSeries || k == dto.BaseItemKindSeason || k == dto.BaseItemKindEpisode
}

func (t *tvmaze) get(ctx context.Context, path string, out any) (bool, error) {
	return t.src.get(ctx, request{url: t.base + path, ttl: tvmazeTTL}, out)
}

// show liefert eine Serie über die eigene ID, über fremde IDs oder den Namen.
func (t *tvmaze) show(ctx context.Context, name, path string, year *int, ids map[string]string, byName bool) (*tvmazeShow, error) {
	l := metadata.Lookup{Kind: dto.BaseItemKindSeries, Path: path, ProviderIDs: ids}
	paths := []string{}
	if id := lookupID(l, idTvMaze); id != "" {
		paths = append(paths, "/shows/"+id)
	}
	for _, k := range [][2]string{{idImdb, "imdb"}, {idTvdb, "thetvdb"}, {idTvRage, "tvrage"}} {
		if id := lookupID(l, k[0]); id != "" {
			paths = append(paths, "/lookup/shows?"+k[1]+"="+url.QueryEscape(id))
		}
	}
	for _, p := range paths {
		var s tvmazeShow
		if ok, err := t.get(ctx, p, &s); err != nil {
			return nil, err
		} else if ok && s.ID > 0 {
			return &s, nil
		}
	}
	if !byName {
		return nil, nil
	}
	shows := map[string]*tvmazeShow{}
	f := finder{search: func(ctx context.Context, term string, _ int) ([]candidate, error) {
		found, err := t.search(ctx, term)
		var cs []candidate
		for _, s := range found {
			id := itoa(s.ID)
			shows[id] = &s
			_, y := date(s.Premiered)
			cs = append(cs, candidate{id: id, titles: []string{s.Name}, year: y,
				countries: []string{cmp.Or(s.Network.Country.Code, s.WebChannel.Country.Code)}})
		}
		return cs, err
	}}
	c, err := f.find(ctx, guesses(name, path, intOr(year, 0), true))
	if c == nil {
		return nil, err
	}
	return shows[c.id], nil
}

func (t *tvmaze) search(ctx context.Context, term string) ([]tvmazeShow, error) {
	var r []struct {
		Show tvmazeShow `json:"show"`
	}
	_, err := t.get(ctx, "/search/shows?q="+url.QueryEscape(term), &r)
	out := make([]tvmazeShow, len(r))
	for i := range r {
		out[i] = r[i].Show
	}
	return out, err
}

func (t *tvmaze) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	switch l.Kind {
	case dto.BaseItemKindSeries:
		s, err := t.show(ctx, l.Name, l.Path, l.Year, l.ProviderIDs, false)
		if err != nil {
			return nil, err
		}
		var found []tvmazeShow
		if s != nil {
			found = []tvmazeShow{*s}
		} else {
			for _, g := range guesses(l.Name, "", 0, true) {
				if found, err = t.search(ctx, g.name); err != nil || len(found) > 0 {
					break
				}
			}
		}
		var out []dto.RemoteSearchResult
		for i := range found {
			s := &found[i]
			r := newSearchResult(tvmazeName, s.Name)
			r.Overview, r.ImageUrl = stripHTML(s.Summary), s.Image.Original
			setResultDate(&r, s.Premiered)
			s.ids(func(k, v string) { setResultID(&r, k, v) })
			out = append(out, r)
		}
		return out, err
	case dto.BaseItemKindEpisode:
		res, err := t.Metadata(ctx, l)
		if res == nil {
			return nil, err
		}
		r := newSearchResult(tvmazeName, res.Item.Name)
		r.IndexNumber, r.ParentIndexNumber, r.IndexNumberEnd = res.Item.IndexNumber, res.Item.ParentIndexNumber, l.IndexNumberEnd
		r.PremiereDate, r.ProductionYear, r.ProviderIds = res.Item.PremiereDate.Ptr(), res.Item.ProductionYear, res.Item.ProviderIDs
		return []dto.RemoteSearchResult{r}, nil
	}
	return nil, nil
}

func (s *tvmazeShow) ids(set func(k, v string)) {
	set(idTvMaze, itoa(s.ID))
	set(idImdb, s.Externals.Imdb)
	set(idTvdb, itoa(s.Externals.Tvdb))
	if s.Externals.TvRage > 0 {
		set(idTvRage, itoa(s.Externals.TvRage))
	}
}

func (t *tvmaze) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Language: "en", Provider: tvmazeName}
	switch l.Kind {
	case dto.BaseItemKindSeries:
		s, err := t.show(ctx, l.Name, l.Path, l.Year, l.ProviderIDs, true)
		if s == nil {
			return nil, err
		}
		it.Name, it.Overview, it.Genres = s.Name, stripHTML(s.Summary), distinct(s.Genres)
		if n := cmp.Or(s.Network.Name, s.WebChannel.Name); n != "" {
			if c := cmp.Or(s.Network.Country.Code, s.WebChannel.Country.Code); c != "" {
				n += " (" + c + ")"
			}
			it.Studios = []string{n}
		}
		it.CommunityRating = rating(s.Rating.Average)
		it.RunTimeTicks = minutes(cmp.Or(s.Runtime, s.AverageRuntime))
		it.Data.AirTime, it.Data.AirDays = s.Schedule.Time, s.Schedule.Days
		setDate(it, s.Premiered)
		switch strings.ToLower(s.Status) {
		case "running", "to be determined":
			it.Data.Status = dto.SeriesStatusContinuing
		case "ended":
			it.Data.Status = dto.SeriesStatusEnded
			it.EndDate, _ = date(s.Ended)
		case "in development":
			it.Data.Status = dto.SeriesStatusUnreleased
		}
		s.ids(func(k, v string) { setID(it, k, v) })
		var cast []struct {
			Person struct {
				ID    int         `json:"id"`
				Name  string      `json:"name"`
				Image tvmazeImage `json:"image"`
			} `json:"person"`
			Character struct {
				Name string `json:"name"`
			} `json:"character"`
		}
		if _, err := t.get(ctx, "/shows/"+itoa(s.ID)+"/cast", &cast); err != nil {
			return nil, err
		}
		for i, c := range cast {
			res.People = addPerson(res.People, store.Person{Name: c.Person.Name, Type: dto.PersonKindActor, Role: c.Character.Name,
				SortOrder: dto.P(i), ImageURL: c.Person.Image.Original, ProviderIDs: personIDs(idTvMaze, itoa(c.Person.ID))})
		}
		return res, nil
	case dto.BaseItemKindSeason:
		s, err := t.season(ctx, l)
		if s == nil {
			return nil, err
		}
		it.IndexNumber, it.Name, it.Overview = l.IndexNumber, s.Name, stripHTML(s.Summary)
		setDate(it, s.Premiered)
		it.EndDate, _ = date(s.Ended)
		setID(it, idTvMaze, itoa(s.ID))
		return res, nil
	case dto.BaseItemKindEpisode:
		all, i, err := t.episode(ctx, l)
		if i < 0 {
			return nil, err
		}
		e := &all[i]
		it.Name, it.Overview = e.Name, stripHTML(e.Summary)
		it.IndexNumber, it.ParentIndexNumber, it.Data.IndexNumberEnd = dto.P(e.Number), dto.P(e.Season), l.IndexNumberEnd
		if !e.regular() {
			// TVmaze zählt Specials nicht; die Nummer ergibt sich wie im Plugin aus der Reihenfolge.
			n := 0
			for _, x := range all[:i] {
				if !x.regular() {
					n++
				}
			}
			it.ParentIndexNumber, it.IndexNumber = dto.P(0), &n
			if e.Type == "significant_special" {
				placeSpecial(it, all, i)
			}
		}
		if end := intOr(l.IndexNumberEnd, 0); e.regular() && end > e.Number {
			names, texts := []string{it.Name}, []string{it.Overview}
			for _, x := range all {
				if x.regular() && x.Season == e.Season && x.Number > e.Number && x.Number <= end {
					names, texts = append(names, x.Name), append(texts, stripHTML(x.Summary))
				}
			}
			it.Name, it.Overview = joinTexts(names), joinTexts(texts)
		}
		it.CommunityRating = rating(e.Rating.Average)
		it.RunTimeTicks = minutes(e.Runtime)
		setDate(it, e.AirDate)
		setID(it, idTvMaze, itoa(e.ID))
		return res, nil
	}
	return nil, nil
}

func placeSpecial(it *store.Item, all []tvmazeEpisode, i int) {
	season := dto.P(all[i].Season)
	if i == 0 || all[i-1].Season != *season {
		it.Data.AirsBeforeSeasonNumber = season
		return
	}
	for _, x := range all[i+1:] {
		if x.regular() {
			if x.Season == *season {
				it.Data.AirsBeforeSeasonNumber, it.Data.AirsBeforeEpisodeNumber = season, dto.P(x.Number)
				return
			}
			break
		}
	}
	it.Data.AirsAfterSeasonNumber = season
}

func (t *tvmaze) season(ctx context.Context, l metadata.Lookup) (*tvmazeSeason, error) {
	if l.IndexNumber == nil {
		return nil, nil
	}
	s, err := t.show(ctx, "", "", nil, l.SeriesProviderIDs, false)
	if s == nil {
		return nil, err
	}
	var all []tvmazeSeason
	if _, err := t.get(ctx, "/shows/"+itoa(s.ID)+"/seasons", &all); err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Number == *l.IndexNumber {
			return &all[i], nil
		}
	}
	return nil, nil
}

var (
	fileDateRe = regexp.MustCompile(`(?:19|20)[0-9]{2}[-.][0-9]{2}[-.][0-9]{2}`)
	fileMazeRe = regexp.MustCompile(`(?i)\[tvmaze(?:id)?[-=]([0-9]+)\]`)
)

// episode sucht eine Folge über Nummer, Datum, ID im Dateinamen oder Titel; -1 = nicht eindeutig gefunden.
func (t *tvmaze) episode(ctx context.Context, l metadata.Lookup) ([]tvmazeEpisode, int, error) {
	s, err := t.show(ctx, "", "", nil, l.SeriesProviderIDs, false)
	if s == nil {
		return nil, -1, err
	}
	var all []tvmazeEpisode
	if _, err := t.get(ctx, "/shows/"+itoa(s.ID)+"/episodes?specials=1", &all); err != nil {
		return nil, -1, err
	}
	own := atoi(idOf(l.ProviderIDs, idTvMaze))
	file := strings.TrimSuffix(filepath.Base(l.Path), filepath.Ext(l.Path))
	if m := fileMazeRe.FindStringSubmatch(file); m != nil && own == 0 {
		own = atoi(m[1])
	}
	if own > 0 {
		if i := slices.IndexFunc(all, func(e tvmazeEpisode) bool { return e.ID == own }); i >= 0 {
			return all, i, nil
		}
	}
	season := intOr(l.ParentIndexNumber, 1)
	if season != 0 && l.IndexNumber != nil {
		return all, slices.IndexFunc(all, func(e tvmazeEpisode) bool {
			return e.regular() && e.Season == season && e.Number == *l.IndexNumber
		}), nil
	}
	only := func(ok func(tvmazeEpisode) bool) int {
		at := -1
		for i, e := range all {
			if ok(e) {
				if at >= 0 {
					return -2
				}
				at = i
			}
		}
		return at
	}
	day := strings.ReplaceAll(fileDateRe.FindString(file), ".", "-")
	if day == "" && !l.PremiereDate.IsZero() {
		day = l.PremiereDate.Local().Format(time.DateOnly)
	}
	if day != "" {
		if i := only(func(e tvmazeEpisode) bool { return e.AirDate == day }); i >= 0 {
			return all, i, nil
		}
	}
	name := " " + fold(file) + " "
	i := only(func(e tvmazeEpisode) bool {
		n := fold(e.Name)
		return len(n) > 3 && strings.Contains(name, " "+n+" ") && (season != 0 || !e.regular()) && (day == "" || e.AirDate == day)
	})
	return all, max(i, -1), nil
}

func (*tvmaze) SupportsImages(k store.Kind) []dto.ImageType {
	switch k {
	case dto.BaseItemKindSeries:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBanner, dto.ImageTypeBackdrop, dto.ImageTypeLogo}
	case dto.BaseItemKindSeason, dto.BaseItemKindEpisode:
		return []dto.ImageType{dto.ImageTypePrimary}
	}
	return nil
}

func (t *tvmaze) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	one := func(i tvmazeImage, lang string) []metadata.RemoteImage {
		if u := cmp.Or(i.Original, i.Medium); u != "" {
			return []metadata.RemoteImage{{Provider: tvmazeName, URL: u, ThumbURL: i.Medium, Type: dto.ImageTypePrimary, Language: lang}}
		}
		return nil
	}
	switch l.Kind {
	case dto.BaseItemKindSeries:
		s, err := t.show(ctx, "", l.Path, nil, l.ProviderIDs, false)
		if s == nil {
			return nil, err
		}
		var all []struct {
			Type        string `json:"type"`
			Main        bool   `json:"main"`
			Resolutions map[string]struct {
				URL    string `json:"url"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			} `json:"resolutions"`
		}
		if _, err := t.get(ctx, "/shows/"+itoa(s.ID)+"/images", &all); err != nil {
			return nil, err
		}
		kinds := map[string]dto.ImageType{"poster": dto.ImageTypePrimary, "banner": dto.ImageTypeBanner,
			"background": dto.ImageTypeBackdrop, "typography": dto.ImageTypeLogo}
		var out []metadata.RemoteImage
		for _, i := range all {
			o, k := i.Resolutions["original"], kinds[i.Type]
			if o.URL == "" || k == "" {
				continue
			}
			r := metadata.RemoteImage{Provider: tvmazeName, URL: o.URL, ThumbURL: i.Resolutions["medium"].URL, Type: k,
				Width: o.Width, Height: o.Height, Language: "en"}
			if k == dto.ImageTypeBackdrop {
				r.Language = ""
			}
			if i.Main {
				out = append([]metadata.RemoteImage{r}, out...)
			} else {
				out = append(out, r)
			}
		}
		return out, nil
	case dto.BaseItemKindSeason:
		s, err := t.season(ctx, l)
		if s == nil {
			return nil, err
		}
		return one(s.Image, "en"), nil
	case dto.BaseItemKindEpisode:
		all, i, err := t.episode(ctx, l)
		if i < 0 {
			return nil, err
		}
		return one(all[i].Image, ""), nil
	}
	return nil, nil
}
