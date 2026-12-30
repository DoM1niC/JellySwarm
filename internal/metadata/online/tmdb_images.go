package online

import (
	"context"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type tmdbPicture struct {
	Path      string  `json:"file_path"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Language  string  `json:"iso_639_1"`
	Region    string  `json:"iso_3166_1"`
	Average   float64 `json:"vote_average"`
	VoteCount int     `json:"vote_count"`
}

type tmdbPictures struct {
	Posters   []tmdbPicture `json:"posters"`
	Backdrops []tmdbPicture `json:"backdrops"`
	Logos     []tmdbPicture `json:"logos"`
	Stills    []tmdbPicture `json:"stills"`
}

func originalSize(s string) bool { return s == "" || strings.EqualFold(s, "original") }

func (*tmdb) image(size, path string) string {
	if path == "" {
		return ""
	}
	if size == "" {
		size = "original"
	}
	// Logos liegen teils nur als SVG vor; TMDb liefert dieselbe Datei auch als PNG.
	if p, ok := strings.CutSuffix(path, ".svg"); ok {
		path = p + ".png"
	}
	return tmdbImage + size + path
}

// tmdbImageLanguage ist TmdbUtils.GetImageLanguage: Das Land steht nur dabei, wenn es der Anfrage widerspricht.
func tmdbImageLanguage(lang, region, request string) string {
	if lang == "" || strings.EqualFold(lang, "xx") {
		return ""
	}
	base, want, ok := strings.Cut(request, "-")
	if !ok || !strings.EqualFold(base, lang) {
		return lang
	}
	if region == "" || strings.EqualFold(region, want) {
		return request
	}
	return lang + "-" + strings.ToUpper(region)
}

func (*tmdb) SupportsImages(k store.Kind) []dto.ImageType {
	switch k {
	case dto.BaseItemKindMovie, dto.BaseItemKindTrailer, dto.BaseItemKindSeries:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop, dto.ImageTypeLogo, dto.ImageTypeThumb}
	case dto.BaseItemKindBoxSet:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop, dto.ImageTypeThumb}
	case dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindPerson:
		return []dto.ImageType{dto.ImageTypePrimary}
	}
	return nil
}

func (t *tmdb) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	var path string
	switch l.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindTrailer, dto.BaseItemKindSeries:
		series := l.Kind == dto.BaseItemKindSeries
		id := lookupID(l, idTmdb)
		if id == "" {
			e, err := t.identify(ctx, l, series, false)
			if e == nil {
				return nil, err
			}
			id = itoa(e.ID)
		}
		path = "/" + searchKind(series) + "/" + id
	case dto.BaseItemKindBoxSet:
		id := lookupID(l, idTmdb)
		if id == "" {
			return nil, nil
		}
		path = "/collection/" + id
	case dto.BaseItemKindSeason:
		id := idOf(l.SeriesProviderIDs, idTmdb)
		if id == "" || l.IndexNumber == nil {
			return nil, nil
		}
		path = "/tv/" + id + "/season/" + itoa(*l.IndexNumber)
	case dto.BaseItemKindEpisode:
		id := idOf(l.SeriesProviderIDs, idTmdb)
		if id == "" || l.IndexNumber == nil {
			return nil, nil
		}
		s, n, err := t.ordered(ctx, id, l.SeriesDisplayOrder, intOr(l.ParentIndexNumber, 1), *l.IndexNumber, l)
		if err != nil {
			return nil, err
		}
		path = "/tv/" + id + "/season/" + itoa(s) + "/episode/" + itoa(n)
	case dto.BaseItemKindPerson:
		p, err := t.person(ctx, l, false)
		if p == nil {
			return nil, err
		}
		return t.pictures(nil, p.Images.Profiles, dto.ImageTypePrimary, t.cfg.ProfileSize, l), nil
	default:
		return nil, nil
	}
	var p tmdbPictures
	if ok, err := t.get(ctx, &p, path+"/images"); !ok {
		return nil, err
	}
	out := t.pictures(nil, p.Posters, dto.ImageTypePrimary, t.cfg.PosterSize, l)
	out = t.pictures(out, p.Stills, dto.ImageTypePrimary, t.cfg.StillSize, l)
	if l.Kind != dto.BaseItemKindSeason && l.Kind != dto.BaseItemKindEpisode {
		out = t.pictures(out, p.Backdrops, dto.ImageTypeBackdrop, t.cfg.BackdropSize, l)
	}
	if l.Kind != dto.BaseItemKindBoxSet {
		out = t.pictures(out, p.Logos, dto.ImageTypeLogo, t.cfg.LogoSize, l)
	}
	return out, nil
}

func (t *tmdb) pictures(out []metadata.RemoteImage, in []tmdbPicture, kind dto.ImageType, size string, l metadata.Lookup) []metadata.RemoteImage {
	for _, p := range in {
		if p.Path == "" {
			continue
		}
		i := metadata.RemoteImage{Provider: tmdbName, URL: t.image(size, p.Path), Type: kind,
			Language: tmdbImageLanguage(p.Language, p.Region, tmdbLanguage(l.Language, l.Country)),
			Rating:   dto.P(p.Average), VoteCount: dto.P(p.VoteCount), RatingType: dto.RatingTypeScore}
		// Hintergründe mit Schrift sind Vorschaubilder.
		if kind == dto.ImageTypeBackdrop && i.Language != "" {
			i.Type = dto.ImageTypeThumb
		}
		if originalSize(size) {
			i.Width, i.Height = p.Width, p.Height
		}
		thumb := "w500"
		if kind == dto.ImageTypeBackdrop {
			thumb = "w780"
		}
		i.ThumbURL = t.image(thumb, p.Path)
		out = append(out, i)
	}
	return out
}
