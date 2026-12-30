package online

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const fanartName = "Fanart"

type fanart struct {
	cfg  FanartConfig
	base string
	src  *source
}

type fanartImage struct {
	URL    string   `json:"url"`
	Lang   string   `json:"lang"`
	Likes  omdbText `json:"likes"`
	Season string   `json:"season"`
	Width  omdbText `json:"width"`
	Height omdbText `json:"height"`
}

// fanartType ordnet einen Schlüssel der Antwort einer Bildart zu; die Maße gelten, wenn die Antwort keine nennt.
type fanartType struct {
	key           string
	kind          dto.ImageType
	width, height int
}

var (
	fanartMovie = []fanartType{
		{"hdmovieclearart", dto.ImageTypeArt, 1000, 562}, {"hdmovielogo", dto.ImageTypeLogo, 800, 310},
		{"moviedisc", dto.ImageTypeDisc, 1000, 1000}, {"movieposter", dto.ImageTypePrimary, 1000, 1426},
		{"movielogo", dto.ImageTypeLogo, 400, 155}, {"movieart", dto.ImageTypeArt, 500, 281},
		{"moviethumb", dto.ImageTypeThumb, 1000, 562}, {"moviebanner", dto.ImageTypeBanner, 1000, 185},
		{"moviebackground", dto.ImageTypeBackdrop, 1920, 1080},
	}
	fanartSeries = []fanartType{
		{"hdtvlogo", dto.ImageTypeLogo, 800, 310}, {"hdclearart", dto.ImageTypeArt, 1000, 562},
		{"clearlogo", dto.ImageTypeLogo, 400, 155}, {"clearart", dto.ImageTypeArt, 500, 281},
		{"showbackground", dto.ImageTypeBackdrop, 1920, 1080}, {"tvthumb", dto.ImageTypeThumb, 1000, 562},
		{"tvbanner", dto.ImageTypeBanner, 1000, 185}, {"tvposter", dto.ImageTypePrimary, 1000, 1426},
	}
	fanartSeason = []fanartType{
		{"seasonposter", dto.ImageTypePrimary, 1000, 1426}, {"seasonbanner", dto.ImageTypeBanner, 1000, 185},
		{"seasonthumb", dto.ImageTypeThumb, 1000, 562}, {"showbackground", dto.ImageTypeBackdrop, 1920, 1080},
	}
	fanartArtist = []fanartType{
		{"artistbackground", dto.ImageTypeBackdrop, 1920, 1080}, {"artistthumb", dto.ImageTypePrimary, 1000, 1000},
		{"hdmusiclogo", dto.ImageTypeLogo, 800, 310}, {"musicbanner", dto.ImageTypeBanner, 1000, 185},
		{"musiclogo", dto.ImageTypeLogo, 400, 155}, {"hdmusicarts", dto.ImageTypeArt, 1000, 562}, {"musicarts", dto.ImageTypeArt, 500, 281},
	}
	fanartAlbum = []fanartType{{"albumcover", dto.ImageTypePrimary, 1000, 1000}, {"cdart", dto.ImageTypeDisc, 1000, 1000}}
)

func fanartTypes(k store.Kind) []fanartType {
	switch k {
	case dto.BaseItemKindMovie, dto.BaseItemKindBoxSet, dto.BaseItemKindMusicVideo:
		return fanartMovie
	case dto.BaseItemKindSeries:
		return fanartSeries
	case dto.BaseItemKindSeason:
		return fanartSeason
	case dto.BaseItemKindMusicArtist:
		return fanartArtist
	case dto.BaseItemKindMusicAlbum:
		return fanartAlbum
	}
	return nil
}

func (*fanart) Name() string { return fanartName }

func (*fanart) SupportsImages(k store.Kind) []dto.ImageType {
	var out []dto.ImageType
	for _, t := range fanartTypes(k) {
		if !slices.Contains(out, t.kind) {
			out = append(out, t.kind)
		}
	}
	return out
}

func (f *fanart) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	path := ""
	first := func(prefix string, ids ...string) {
		for _, id := range ids {
			if id != "" && path == "" {
				path = prefix + id
			}
		}
	}
	switch l.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindBoxSet, dto.BaseItemKindMusicVideo:
		first("/movies/", lookupID(l, idTmdb), lookupID(l, idImdb))
	case dto.BaseItemKindSeries:
		first("/tv/", lookupID(l, idTvdb))
	case dto.BaseItemKindSeason:
		if l.IndexNumber != nil {
			first("/tv/", idOf(l.SeriesProviderIDs, idTvdb))
		}
	case dto.BaseItemKindMusicArtist:
		first("/music/", idOf(l.ProviderIDs, idMBArtist))
	case dto.BaseItemKindMusicAlbum:
		first("/music/", idOf(l.ProviderIDs, idMBAlbumArtist))
	}
	if path == "" {
		return nil, nil
	}
	q := url.Values{"api_key": {f.cfg.APIKey}}
	if f.cfg.PersonalKey != "" {
		q.Set("client_key", f.cfg.PersonalKey)
	}
	var root map[string]json.RawMessage
	if ok, err := f.src.get(ctx, request{url: f.base + path + "?" + q.Encode(), ttl: 48 * time.Hour}, &root); !ok {
		return nil, err
	}
	if l.Kind == dto.BaseItemKindMusicAlbum {
		root = fanartAlbumOf(root["albums"], idOf(l.ProviderIDs, idMBReleaseGroup))
	}
	var out []metadata.RemoteImage
	for _, t := range fanartTypes(l.Kind) {
		var in []fanartImage
		if json.Unmarshal(root[t.key], &in) != nil {
			continue
		}
		for _, i := range in {
			whole := i.Season == "" || i.Season == "0" && l.Kind == dto.BaseItemKindSeries || strings.EqualFold(i.Season, "all")
			if l.Kind == dto.BaseItemKindSeason {
				if i.Season != itoa(*l.IndexNumber) {
					continue
				}
			} else if !whole {
				continue
			}
			if i.URL == "" {
				continue
			}
			r := metadata.RemoteImage{Provider: fanartName, URL: strings.Replace(i.URL, "http://", "https://", 1), Type: t.kind,
				Width: atoi(string(i.Width)), Height: atoi(string(i.Height)), Language: i.Lang, RatingType: dto.RatingTypeLikes}
			if r.Width == 0 || r.Height == 0 {
				r.Width, r.Height = t.width, t.height
			}
			if r.Language == "00" {
				r.Language = ""
			}
			r.ThumbURL = strings.Replace(r.URL, "/fanart/", "/bigpreview/", 1)
			r.Rating = dto.P(float64(atoi(string(i.Likes))))
			out = append(out, r)
		}
	}
	rank := func(i metadata.RemoteImage) int {
		n := languageRank(i.Language, l.Language)
		if i.Language == "" { // ohne Text ist besser als eine fremde Sprache
			n = 2
			if baseLang(l.Language) == "en" {
				n = 3
			}
		}
		return n
	}
	slices.SortStableFunc(out, func(a, b metadata.RemoteImage) int {
		if d := b.Width - a.Width; d != 0 {
			return d
		}
		if d := rank(b) - rank(a); d != 0 {
			return d
		}
		return int(*b.Rating - *a.Rating)
	})
	return out, nil
}

// fanartAlbumOf sucht das Album eines Künstlers; v3.2 liefert eine Liste, ältere Fassungen ein Objekt nach ID.
func fanartAlbumOf(raw json.RawMessage, group string) map[string]json.RawMessage {
	if group == "" {
		return nil
	}
	var list []map[string]json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		for _, a := range list {
			var id string
			if json.Unmarshal(a["release_group_id"], &id) == nil && strings.EqualFold(id, group) {
				return a
			}
		}
		return nil
	}
	var byID map[string]map[string]json.RawMessage
	_ = json.Unmarshal(raw, &byID)
	return byID[strings.ToLower(group)]
}
