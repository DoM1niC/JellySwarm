package online

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	anilistName      = "AniList"
	anilistMaxGenres = 5
	anilistMaxTags   = 20
)

const (
	anilistTitle  = `id format popularity synonyms title { romaji english native } startDate { year month day } coverImage { large extraLarge }`
	anilistSearch = `query ($query: String) { Page { media(search: $query, type: ANIME) { ` + anilistTitle + ` } } }`
	anilistMedia  = `query ($id: Int!) { Media(id: $id, type: ANIME) { ` + anilistTitle + ` endDate { year month day } bannerImage
status description averageScore genres duration countryOfOrigin trailer { id site } tags { name rank isMediaSpoiler }
studios { edges { node { name } isMain } }
characters(sort: [ROLE, FAVOURITES_DESC]) { edges { node { name { full } } voiceActors { id name { full } image { large } language: languageV2 } } } } }`
	anilistStaff       = `id name { full native } image { large }`
	anilistSearchStaff = `query ($query: String) { Page { staff(search: $query) { ` + anilistStaff + ` } } }`
	anilistGetStaff    = `query ($id: Int!) { Staff(id: $id) { ` + anilistStaff + ` description homeTown
dateOfBirth { year month day } dateOfDeath { year month day } } }`
)

// anilist liefert Anime; Texte gibt es nur auf Englisch.
type anilist struct {
	base string
	src  *source
}

type anilistDate struct{ Year, Month, Day int }

// date verlangt mindestens ein Jahr.
func (d anilistDate) date() (dto.Time, int) {
	if d.Year <= 0 {
		return dto.Time{}, 0
	}
	return date(fmt.Sprintf("%04d-%02d-%02d", d.Year, max(d.Month, 1), max(d.Day, 1)))
}

type anilistPersonName struct{ Full, Native string }
type anilistImage struct{ Large, ExtraLarge string }

type anilistEntry struct {
	ID              int
	Format          string
	Popularity      int
	Synonyms        []string
	Title           struct{ Romaji, English, Native string }
	StartDate       anilistDate
	EndDate         anilistDate
	CoverImage      anilistImage
	BannerImage     string
	Status          string
	Description     string
	AverageScore    float64
	Genres          []string
	Duration        int
	CountryOfOrigin string
	Trailer         struct{ ID, Site string }
	Tags            []struct {
		Name           string
		Rank           int
		IsMediaSpoiler bool
	}
	Studios struct {
		Edges []struct {
			Node   struct{ Name string }
			IsMain bool
		}
	}
	Characters struct {
		Edges []struct {
			Node        struct{ Name anilistPersonName }
			VoiceActors []struct {
				ID       int
				Name     anilistPersonName
				Image    anilistImage
				Language string
			}
		}
	}
}

type anilistPerson struct {
	ID          int
	Name        anilistPersonName
	Image       anilistImage
	Description string
	HomeTown    string
	DateOfBirth anilistDate
	DateOfDeath anilistDate
}

type anilistData struct {
	Media *anilistEntry
	Staff *anilistPerson
	Page  struct {
		Media []anilistEntry
		Staff []anilistPerson
	}
}

func (*anilist) Name() string { return anilistName }

func (*anilist) Supports(k store.Kind) bool {
	return k == dto.BaseItemKindSeries || k == dto.BaseItemKindMovie || k == dto.BaseItemKindPerson
}

func (a *anilist) query(ctx context.Context, q, name string, value any) (*anilistData, error) {
	body, err := json.Marshal(map[string]any{"query": q, "variables": map[string]any{name: value}})
	if err != nil {
		return nil, err
	}
	var r struct{ Data anilistData }
	_, err = a.src.get(ctx, request{url: a.base, body: body, key: string(body), ttl: time.Hour}, &r)
	return &r.Data, err
}

// title ist der Titel in der Vorgabe des Plugins: englisch, sonst in lateinischer Umschrift.
func (e *anilistEntry) title(lang string) string {
	if baseLang(lang) == "ja" && e.Title.Native != "" {
		return e.Title.Native
	}
	return cmp.Or(e.Title.English, e.Title.Romaji, e.Title.Native)
}

func (e *anilistEntry) image() string { return cmp.Or(e.CoverImage.ExtraLarge, e.CoverImage.Large) }

func (a *anilist) search(ctx context.Context, term string, k store.Kind) ([]anilistEntry, error) {
	d, err := a.query(ctx, anilistSearch, "query", term)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(d.Page.Media, func(e anilistEntry) bool {
		tv := e.Format == "TV" || e.Format == "TV_SHORT"
		return e.Format == "MUSIC" || k == dto.BaseItemKindMovie && tv || k == dto.BaseItemKindSeries && e.Format == "MOVIE"
	}), nil
}

func (a *anilist) byID(ctx context.Context, id string) (*anilistEntry, error) {
	d, err := a.query(ctx, anilistMedia, "id", atoi(id))
	if err != nil {
		return nil, err
	}
	return d.Media, nil
}

func (a *anilist) identify(ctx context.Context, l metadata.Lookup, byName bool) (*anilistEntry, error) {
	if id := lookupID(l, idAniList); id != "" {
		return a.byID(ctx, id)
	}
	if !byName {
		return nil, nil
	}
	f := finder{search: func(ctx context.Context, term string, _ int) ([]candidate, error) {
		es, err := a.search(ctx, term, l.Kind)
		var cs []candidate
		for _, e := range es {
			_, y := e.StartDate.date()
			cs = append(cs, candidate{id: itoa(e.ID), year: y, votes: e.Popularity / 100,
				titles: append([]string{e.Title.English, e.Title.Romaji, e.Title.Native}, e.Synonyms...)})
		}
		return cs, err
	}}
	// Staffeln sind bei AniList eigene Einträge, deshalb bleibt „Season 2“ im Namen stehen.
	c, err := f.find(ctx, guesses(l.Name, "", intOr(l.Year, 0), false))
	if c == nil {
		return nil, err
	}
	return a.byID(ctx, c.id)
}

func (a *anilist) person(ctx context.Context, l metadata.Lookup, byName bool) (*anilistPerson, error) {
	id := idOf(l.ProviderIDs, idAniList)
	if id == "" && byName {
		found, err := a.searchPersons(ctx, l.Name)
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			if n := squash(fold(l.Name)); n != "" && (n == squash(fold(p.Name.Full)) || n == squash(fold(p.Name.Native))) {
				id = itoa(p.ID)
				break
			}
		}
	}
	if id == "" {
		return nil, nil
	}
	d, err := a.query(ctx, anilistGetStaff, "id", atoi(id))
	if err != nil {
		return nil, err
	}
	return d.Staff, nil
}

func (a *anilist) searchPersons(ctx context.Context, name string) ([]anilistPerson, error) {
	d, err := a.query(ctx, anilistSearchStaff, "query", name)
	if err != nil {
		return nil, err
	}
	return d.Page.Staff, nil
}

func (a *anilist) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	var out []dto.RemoteSearchResult
	if l.Kind == dto.BaseItemKindPerson {
		p, err := a.person(ctx, l, false)
		if err != nil {
			return nil, err
		}
		var found []anilistPerson
		if p != nil {
			found = []anilistPerson{*p}
		} else if found, err = a.searchPersons(ctx, l.Name); err != nil {
			return nil, err
		}
		for _, p := range found {
			r := newSearchResult(anilistName, p.Name.Full)
			r.ImageUrl = anilistPicture(p.Image.Large)
			setResultID(&r, idAniList, itoa(p.ID))
			out = append(out, r)
		}
		return out, nil
	}
	if !a.Supports(l.Kind) {
		return nil, nil
	}
	e, err := a.identify(ctx, l, false)
	if err != nil {
		return nil, err
	}
	var found []anilistEntry
	if e != nil {
		found = []anilistEntry{*e}
	} else {
		for _, g := range guesses(l.Name, "", 0, false) {
			if found, err = a.search(ctx, g.name, l.Kind); err != nil {
				return nil, err
			}
			if len(found) > 0 {
				break
			}
		}
	}
	for i := range found {
		e := &found[i]
		r := newSearchResult(anilistName, e.title(l.Language))
		r.Overview, r.ImageUrl = stripHTML(e.Description), e.image()
		if t, y := e.StartDate.date(); y > 0 {
			r.PremiereDate, r.ProductionYear = t.Ptr(), &y
		}
		setResultID(&r, idAniList, itoa(e.ID))
		out = append(out, r)
	}
	return out, nil
}

func (a *anilist) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Language: "en", Provider: anilistName}
	if l.Kind == dto.BaseItemKindPerson {
		p, err := a.person(ctx, l, true)
		if p == nil {
			return nil, err
		}
		it.Name, it.OriginalTitle, it.Overview = cmp.Or(l.Name, p.Name.Full), p.Name.Native, stripHTML(p.Description)
		it.PremiereDate, _ = p.DateOfBirth.date()
		it.EndDate, _ = p.DateOfDeath.date()
		it.ProductionLocations = distinct([]string{p.HomeTown})
		setID(it, idAniList, itoa(p.ID))
		return res, nil
	}
	if !a.Supports(l.Kind) {
		return nil, nil
	}
	e, err := a.identify(ctx, l, true)
	if e == nil {
		return nil, err
	}
	it.Name, it.OriginalTitle, it.Overview = e.title(l.Language), e.Title.Romaji, stripHTML(e.Description)
	it.CommunityRating = rating(e.AverageScore / 10)
	it.RunTimeTicks = minutes(e.Duration)
	if t, y := e.StartDate.date(); y > 0 {
		it.PremiereDate, it.ProductionYear = t, &y
	}
	it.Genres = distinct(append([]string{"Anime"}, e.Genres...))
	it.Genres = it.Genres[:min(len(it.Genres), anilistMaxGenres)]
	slices.Sort(it.Genres)
	slices.SortStableFunc(e.Tags, func(a, b struct {
		Name           string
		Rank           int
		IsMediaSpoiler bool
	}) int {
		return b.Rank - a.Rank
	})
	for _, t := range e.Tags {
		if !t.IsMediaSpoiler && len(it.Tags) < anilistMaxTags {
			it.Tags = append(it.Tags, t.Name)
		}
	}
	for _, s := range e.Studios.Edges {
		if s.IsMain {
			it.Studios = append(it.Studios, s.Node.Name)
		}
	}
	for _, s := range e.Studios.Edges {
		it.Studios = append(it.Studios, s.Node.Name)
	}
	it.Studios = distinct(it.Studios)
	if e.Trailer.ID != "" && strings.EqualFold(e.Trailer.Site, "youtube") {
		it.Data.RemoteTrailers = trailers([]tmdbVideo{{Site: "YouTube", Type: "Trailer", Key: e.Trailer.ID}}, "")
	}
	switch e.Status {
	case "FINISHED", "CANCELLED":
		it.Data.Status = dto.SeriesStatusEnded
		it.EndDate, _ = e.EndDate.date()
	case "RELEASING", "HIATUS":
		it.Data.Status = dto.SeriesStatusContinuing
	case "NOT_YET_RELEASED":
		it.Data.Status = dto.SeriesStatusUnreleased
	}
	if l.Kind == dto.BaseItemKindMovie {
		it.Data.Status = ""
	}
	setID(it, idAniList, itoa(e.ID))
	n := 0
	for _, c := range e.Characters.Edges {
		for _, v := range c.VoiceActors {
			if v.Language != "Japanese" {
				continue // Vorgabe des Plugins
			}
			res.People = addPerson(res.People, store.Person{Name: v.Name.Full, Type: dto.PersonKindActor, Role: c.Node.Name.Full,
				SortOrder: dto.P(n), ImageURL: anilistPicture(v.Image.Large), ProviderIDs: personIDs(idAniList, itoa(v.ID))})
			n++
		}
	}
	return res, nil
}

// anilistPicture lässt das Platzhalterbild weg.
func anilistPicture(u string) string {
	if strings.HasSuffix(u, "/default.jpg") {
		return ""
	}
	return u
}

func (*anilist) SupportsImages(k store.Kind) []dto.ImageType {
	switch k {
	case dto.BaseItemKindSeries, dto.BaseItemKindMovie, dto.BaseItemKindSeason:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBanner}
	case dto.BaseItemKindPerson:
		return []dto.ImageType{dto.ImageTypePrimary}
	}
	return nil
}

func (a *anilist) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	if l.Kind == dto.BaseItemKindPerson {
		p, err := a.person(ctx, l, false)
		if p == nil || anilistPicture(p.Image.Large) == "" {
			return nil, err
		}
		return []metadata.RemoteImage{{Provider: anilistName, URL: p.Image.Large, Type: dto.ImageTypePrimary}}, nil
	}
	if len(a.SupportsImages(l.Kind)) == 0 {
		return nil, nil
	}
	e, err := a.identify(ctx, l, false)
	if e == nil {
		return nil, err
	}
	var out []metadata.RemoteImage
	if u := anilistPicture(e.image()); u != "" {
		out = append(out, metadata.RemoteImage{Provider: anilistName, URL: u, ThumbURL: e.CoverImage.Large, Type: dto.ImageTypePrimary})
	}
	if e.BannerImage != "" {
		out = append(out, metadata.RemoteImage{Provider: anilistName, URL: e.BannerImage, Type: dto.ImageTypeBanner})
	}
	return out, nil
}
