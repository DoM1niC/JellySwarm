package online

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// --- MusicBrainz ---

const mbName = "MusicBrainz"

type musicbrainz struct {
	cfg  MusicBrainzConfig
	base string
	src  *source
}

type mbTag struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type mbCredit struct {
	Name   string `json:"name"`
	Artist struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

type mbEntry struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`  // Künstler
	Title        string     `json:"title"` // Veröffentlichung
	Date         string     `json:"date"`
	FirstRelease string     `json:"first-release-date"`
	Credit       []mbCredit `json:"artist-credit"`
	Genres       []mbTag    `json:"genres"`
	Tags         []mbTag    `json:"tags"`
	Country      string     `json:"country"`
	Area         struct {
		Name string `json:"name"`
	} `json:"area"`
	LifeSpan struct {
		Begin string `json:"begin"`
		End   string `json:"end"`
	} `json:"life-span"`
	LabelInfo []struct {
		Label struct {
			Name string `json:"name"`
		} `json:"label"`
	} `json:"label-info"`
	ReleaseGroup *mbEntry  `json:"release-group"`
	Releases     []mbEntry `json:"releases"`
	Artists      []mbEntry `json:"artists"`
	Aliases      []struct {
		Name string `json:"name"`
	} `json:"aliases"`
}

func (*musicbrainz) Name() string { return mbName }

func (*musicbrainz) Supports(k store.Kind) bool {
	return k == dto.BaseItemKindMusicAlbum || k == dto.BaseItemKindMusicArtist
}

func (m *musicbrainz) get(ctx context.Context, path string, q url.Values) (*mbEntry, error) {
	q.Set("fmt", "json")
	var e mbEntry
	ok, err := m.src.get(ctx, request{url: m.base + "/ws/2/" + path + "?" + q.Encode(), ttl: time.Hour}, &e)
	if !ok {
		return nil, err
	}
	return &e, nil
}

func mbQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// mbDate liest auch „1973“ und „1973-03“.
func mbDate(s string) (dto.Time, int) {
	switch len(s) {
	case 4:
		s += "-01-01"
	case 7:
		s += "-01"
	}
	return date(s)
}

func mbTop(in []mbTag) []string {
	in = slices.Clone(in)
	slices.SortStableFunc(in, func(a, b mbTag) int { return b.Count - a.Count })
	var out []string
	for _, t := range in {
		out = append(out, t.Name)
	}
	return distinct(out)
}

func albumName(l metadata.Lookup) string {
	if l.Name == "" && len(l.Album) > 0 {
		return l.Album[0]
	}
	return l.Name
}

func (m *musicbrainz) releases(ctx context.Context, name string, l metadata.Lookup) ([]mbEntry, error) {
	q := mbQuote(name)
	if id := idOf(l.ProviderIDs, idMBAlbumArtist); id != "" {
		q += " AND arid:" + id
	} else if len(l.AlbumArtists) > 0 && l.AlbumArtists[0] != "" {
		q += " AND artist:" + mbQuote(l.AlbumArtists[0])
	} else if l.IsAutomated {
		return nil, nil // nur nach dem Albumtitel zu suchen träfe fast immer daneben
	}
	e, err := m.get(ctx, "release", url.Values{"query": {q}})
	if e == nil {
		return nil, err
	}
	return e.Releases, nil
}

func (m *musicbrainz) artists(ctx context.Context, name string) ([]mbEntry, error) {
	for _, q := range []string{mbQuote(name), "artistaccent:" + mbQuote(name)} {
		e, err := m.get(ctx, "artist", url.Values{"query": {q}})
		if err != nil {
			return nil, err
		}
		if e != nil && len(e.Artists) > 0 {
			return e.Artists, nil
		}
	}
	return nil, nil
}

func (m *musicbrainz) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	var found []mbEntry
	var err error
	switch l.Kind {
	case dto.BaseItemKindMusicArtist:
		if id := idOf(l.ProviderIDs, idMBArtist); id != "" {
			var e *mbEntry
			if e, err = m.get(ctx, "artist/"+id, url.Values{"inc": {"aliases"}}); e != nil {
				found = []mbEntry{*e}
			}
		} else if strings.TrimSpace(l.Name) != "" {
			found, err = m.artists(ctx, l.Name)
		}
	case dto.BaseItemKindMusicAlbum:
		if id := idOf(l.ProviderIDs, idMBAlbum); id != "" {
			var e *mbEntry
			if e, err = m.get(ctx, "release/"+id, url.Values{"inc": {"artists+release-groups"}}); e != nil {
				found = []mbEntry{*e}
			}
		} else if id := idOf(l.ProviderIDs, idMBReleaseGroup); id != "" {
			var e *mbEntry
			if e, err = m.get(ctx, "release", url.Values{"release-group": {id}, "inc": {"artist-credits+release-groups"}}); e != nil {
				found = e.Releases
			}
		} else if name := albumName(l); name != "" {
			found, err = m.releases(ctx, name, l)
		}
	}
	var out []dto.RemoteSearchResult
	for _, e := range found {
		r := newSearchResult(mbName, cmp.Or(e.Title, e.Name))
		if t, y := mbDate(cmp.Or(e.Date, e.LifeSpan.Begin)); y > 0 {
			r.PremiereDate, r.ProductionYear = t.Ptr(), &y
		}
		if l.Kind == dto.BaseItemKindMusicArtist {
			setResultID(&r, idMBArtist, e.ID)
			out = append(out, r)
			continue
		}
		setResultID(&r, idMBAlbum, e.ID)
		if e.ReleaseGroup != nil {
			setResultID(&r, idMBReleaseGroup, e.ReleaseGroup.ID)
		}
		for i, c := range e.Credit {
			a := newSearchResult(mbName, cmp.Or(c.Artist.Name, c.Name))
			setResultID(&a, idMBArtist, c.Artist.ID)
			if i == 0 {
				r.AlbumArtist = &a
				setResultID(&r, idMBAlbumArtist, c.Artist.ID)
			}
			r.Artists = append(r.Artists, a)
		}
		out = append(out, r)
	}
	return out, err
}

func (m *musicbrainz) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	switch l.Kind {
	case dto.BaseItemKindMusicArtist:
		return m.artist(ctx, l)
	case dto.BaseItemKindMusicAlbum:
		return m.album(ctx, l)
	}
	return nil, nil
}

func (m *musicbrainz) artist(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id := idOf(l.ProviderIDs, idMBArtist)
	if id == "" && strings.TrimSpace(l.Name) != "" {
		found, err := m.artists(ctx, l.Name)
		if err != nil {
			return nil, err
		}
		want := squash(fold(l.Name))
		for _, a := range found {
			if !validID(idMBArtist, a.ID) {
				continue
			}
			if want != "" && squash(fold(a.Name)) == want ||
				slices.ContainsFunc(a.Aliases, func(x struct {
					Name string `json:"name"`
				}) bool {
					return want != "" && squash(fold(x.Name)) == want
				}) {
				id = a.ID
				break
			}
		}
	}
	if id == "" {
		return nil, nil
	}
	e, err := m.get(ctx, "artist/"+id, url.Values{"inc": {"genres+tags"}})
	if e == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	if m.cfg.ReplaceArtistName {
		it.Name = e.Name
	}
	if t, y := mbDate(e.LifeSpan.Begin); y > 0 {
		it.PremiereDate, it.ProductionYear = t, &y
	}
	it.EndDate, _ = mbDate(e.LifeSpan.End)
	it.ProductionLocations = distinct([]string{cmp.Or(e.Area.Name, e.Country)})
	it.Genres, it.Tags = mbTop(e.Genres), mbTop(e.Tags)
	setID(it, idMBArtist, e.ID)
	return &metadata.Result{Item: it, Language: l.Language, Provider: mbName}, nil
}

var albumSuffixRe = regexp.MustCompile(`(?i)\s*[(\[][^()\[\]]*[)\]]\s*$`)

func (m *musicbrainz) album(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	id, group := idOf(l.ProviderIDs, idMBAlbum), idOf(l.ProviderIDs, idMBReleaseGroup)
	if id == "" && group != "" {
		g, err := m.get(ctx, "release-group/"+group, url.Values{"inc": {"releases"}})
		if err != nil {
			return nil, err
		}
		if g != nil && len(g.Releases) > 0 {
			id = g.Releases[0].ID
		}
	}
	if name := albumName(l); id == "" && group == "" && name != "" {
		// „Album (Deluxe Edition)“ kennt MusicBrainz oft nur ohne den Zusatz.
		for _, n := range distinct([]string{name, albumSuffixRe.ReplaceAllString(name, "")}) {
			found, err := m.releases(ctx, n, l)
			if err != nil {
				return nil, err
			}
			for _, r := range found {
				if validID(idMBAlbum, r.ID) && titleScore(n, r.Title, false) >= scoreLead {
					id = r.ID
					if r.ReleaseGroup != nil {
						group = r.ReleaseGroup.ID
					}
					break
				}
			}
			if id != "" {
				break
			}
		}
	}
	if id == "" && group == "" {
		return nil, nil
	}
	var rel, rg *mbEntry
	var err error
	if validID(idMBAlbum, id) {
		if rel, err = m.get(ctx, "release/"+id, url.Values{"inc": {"artists+release-groups+labels+genres+tags"}}); err != nil {
			return nil, err
		}
		if rel != nil && group == "" && rel.ReleaseGroup != nil {
			group = rel.ReleaseGroup.ID
		}
	}
	if validID(idMBReleaseGroup, group) {
		if rg, err = m.get(ctx, "release-group/"+group, url.Values{"inc": {"artists+genres+tags"}}); err != nil {
			return nil, err
		}
	}
	if rel == nil && rg == nil {
		return nil, nil
	}
	if rel == nil {
		rel = &mbEntry{}
	}
	if rg == nil {
		rg = &mbEntry{}
	}
	it := newItem(l.Kind)
	it.Name = cmp.Or(rel.Title, rg.Title)
	if t, y := mbDate(cmp.Or(rg.FirstRelease, rel.Date)); y > 0 {
		it.PremiereDate, it.ProductionYear = t, &y
	}
	credit := rel.Credit
	if len(credit) == 0 {
		credit = rg.Credit
	}
	for i, c := range credit {
		it.AlbumArtists = append(it.AlbumArtists, cmp.Or(c.Name, c.Artist.Name))
		if i == 0 {
			setID(it, idMBAlbumArtist, c.Artist.ID)
		}
	}
	it.AlbumArtists = distinct(it.AlbumArtists)
	it.Genres = mbTop(append(slices.Clone(rg.Genres), rel.Genres...))
	it.Tags = mbTop(append(slices.Clone(rg.Tags), rel.Tags...))
	for _, i := range rel.LabelInfo {
		it.Studios = append(it.Studios, i.Label.Name)
	}
	it.Studios = distinct(it.Studios)
	setID(it, idMBAlbum, id)
	setID(it, idMBReleaseGroup, group)
	return &metadata.Result{Item: it, Language: l.Language, Provider: mbName}, nil
}

// --- TheAudioDB ---

const audiodbName = "TheAudioDB"

type audiodb struct {
	cfg  AudioDBConfig
	base string
	src  *source
}

// audiodbEntry ist ein Album oder Künstler; die Felder heißen strDescriptionDE, strBiographyFR, …
type audiodbEntry map[string]any

func (e audiodbEntry) text(key string) string {
	s, _ := e[key].(string)
	return strings.TrimSpace(s)
}

// describe liefert die Beschreibung in der gewünschten Sprache, sonst auf Englisch.
func (e audiodbEntry) describe(prefix, lang string) (string, string) {
	lang = baseLang(lang)
	suffix, ok := map[string]string{"de": "DE", "en": "EN", "es": "ES", "fr": "FR", "he": "IL", "hu": "HU", "it": "IT", "ja": "JP",
		"nl": "NL", "no": "NO", "nb": "NO", "nn": "NO", "pl": "PL", "pt": "PT", "ru": "RU", "sv": "SE", "zh": "CN"}[lang]
	if v := e.text(prefix + suffix); ok && v != "" {
		return stripHTML(v), lang
	}
	return stripHTML(cmp.Or(e.text(prefix+"EN"), e.text(prefix))), "en"
}

func (*audiodb) Name() string { return audiodbName }

func (*audiodb) Supports(k store.Kind) bool {
	return k == dto.BaseItemKindMusicAlbum || k == dto.BaseItemKindMusicArtist
}

func (a *audiodb) get(ctx context.Context, path, key string) (audiodbEntry, error) {
	list, err := a.list(ctx, path, key)
	if len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

func (a *audiodb) list(ctx context.Context, path, key string) ([]audiodbEntry, error) {
	var r map[string]json.RawMessage
	if ok, err := a.src.get(ctx, request{url: a.base + "/" + url.PathEscape(a.cfg.APIKey) + "/" + path, ttl: 48 * time.Hour}, &r); !ok {
		return nil, err
	}
	var list []audiodbEntry
	_ = json.Unmarshal(r[key], &list) // ohne Treffer null
	return list, nil
}

func (a *audiodb) entry(ctx context.Context, l metadata.Lookup) (audiodbEntry, error) {
	if l.Kind == dto.BaseItemKindMusicAlbum {
		if id := idOf(l.ProviderIDs, idMBReleaseGroup); id != "" {
			return a.get(ctx, "album-mb.php?i="+id, "album")
		}
		return nil, nil
	}
	if id := idOf(l.ProviderIDs, idMBArtist); id != "" {
		return a.get(ctx, "artist-mb.php?i="+id, "artists")
	}
	if id := idOf(l.ProviderIDs, idAudioDBArtist); id != "" {
		return a.get(ctx, "artist.php?i="+id, "artists")
	}
	return nil, nil
}

func (a *audiodb) Search(ctx context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	if l.Kind != dto.BaseItemKindMusicArtist {
		return nil, nil // wie im Original: Alben nur über ihre ID
	}
	e, err := a.entry(ctx, l)
	if err != nil {
		return nil, err
	}
	found := []audiodbEntry{e}
	if e == nil {
		if strings.TrimSpace(l.Name) == "" {
			return nil, nil
		}
		if found, err = a.list(ctx, "search.php?s="+url.QueryEscape(l.Name), "artists"); err != nil {
			return nil, err
		}
	}
	var out []dto.RemoteSearchResult
	for _, e := range found {
		r := newSearchResult(audiodbName, e.text("strArtist"))
		r.Overview, _ = e.describe("strBiography", l.Language)
		r.ImageUrl = e.text("strArtistThumb")
		if y := atoi(cmp.Or(e.text("intFormedYear"), e.text("intBornYear"))); y > 0 {
			r.ProductionYear = &y
		}
		setResultID(&r, idAudioDBArtist, e.text("idArtist"))
		setResultID(&r, idMBArtist, e.text("strMusicBrainzID"))
		out = append(out, r)
	}
	return out, nil
}

func (a *audiodb) Metadata(ctx context.Context, l metadata.Lookup) (*metadata.Result, error) {
	e, err := a.entry(ctx, l)
	if e == nil {
		return nil, err
	}
	it := newItem(l.Kind)
	res := &metadata.Result{Item: it, Provider: audiodbName}
	it.Genres = distinct([]string{e.text("strGenre")})
	setID(it, idAudioDBArtist, e.text("idArtist"))
	if l.Kind == dto.BaseItemKindMusicAlbum {
		if a.cfg.ReplaceAlbumName {
			it.Name, it.Album = e.text("strAlbum"), e.text("strAlbum")
		}
		it.AlbumArtists = distinct([]string{e.text("strArtist")})
		it.ProductionYear = dto.NonZero(atoi(e.text("intYearReleased")))
		it.Overview, res.Language = e.describe("strDescription", lookupLang(l))
		setID(it, idAudioDBAlbum, e.text("idAlbum"))
		setID(it, idMBAlbumArtist, e.text("strMusicBrainzArtistID"))
		setID(it, idMBReleaseGroup, e.text("strMusicBrainzID"))
		return res, nil
	}
	it.Overview, res.Language = e.describe("strBiography", lookupLang(l))
	it.ProductionYear = dto.NonZero(atoi(cmp.Or(e.text("intFormedYear"), e.text("intBornYear"))))
	it.ProductionLocations = distinct([]string{e.text("strCountry")})
	setID(it, idMBArtist, e.text("strMusicBrainzID"))
	return res, nil
}

func (*audiodb) SupportsImages(k store.Kind) []dto.ImageType {
	switch k {
	case dto.BaseItemKindMusicAlbum:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeDisc}
	case dto.BaseItemKindMusicArtist:
		return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeLogo, dto.ImageTypeBanner, dto.ImageTypeBackdrop}
	}
	return nil
}

func (a *audiodb) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	e, err := a.entry(ctx, l)
	if e == nil {
		return nil, err
	}
	keys := [][2]string{{"strArtistThumb", "Primary"}, {"strArtistLogo", "Logo"}, {"strArtistBanner", "Banner"},
		{"strArtistFanart", "Backdrop"}, {"strArtistFanart2", "Backdrop"}, {"strArtistFanart3", "Backdrop"}}
	if l.Kind == dto.BaseItemKindMusicAlbum {
		keys = [][2]string{{"strAlbumThumb", "Primary"}, {"strAlbumCDart", "Disc"}}
	}
	var out []metadata.RemoteImage
	for _, k := range keys {
		if u := e.text(k[0]); u != "" {
			out = append(out, metadata.RemoteImage{Provider: audiodbName, URL: u, Type: dto.ImageType(k[1])})
		}
	}
	return out, nil
}

// --- Studio-Bilder ---

const studiosName = "Artwork Repository"

type studios struct {
	base string
	src  *source
}

func (*studios) Name() string { return studiosName }

func (*studios) SupportsImages(k store.Kind) []dto.ImageType {
	if k == dto.BaseItemKindStudio {
		return []dto.ImageType{dto.ImageTypeThumb}
	}
	return nil
}

var studioReplacer = strings.NewReplacer(" ", "", ".", "", "&", "", "!", "", ",", "", "/", "")

func (s *studios) Images(ctx context.Context, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	want := studioReplacer.Replace(strings.ToLower(l.Name))
	if l.Kind != dto.BaseItemKindStudio || want == "" {
		return nil, nil
	}
	var list string
	if ok, err := s.src.get(ctx, request{url: s.base + "/thumbs.txt", ttl: 24 * time.Hour, text: true}, &list); !ok {
		return nil, err
	}
	for line := range strings.Lines(list) {
		if n := strings.TrimSpace(line); n != "" && studioReplacer.Replace(strings.ToLower(n)) == want {
			return []metadata.RemoteImage{{Provider: studiosName, Type: dto.ImageTypeThumb, URL: s.base + "/images/" + url.PathEscape(n) + "/thumb.jpg"}}, nil
		}
	}
	return nil, nil
}
