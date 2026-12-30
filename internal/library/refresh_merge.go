package library

import (
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// gathered ist ein Eintrag samt Mitwirkenden (MetadataResult). People nil heißt unbekannt, nicht „keine“.
type gathered struct {
	Item   *store.Item
	People []store.Person
}

func take[T comparable](to *T, from T, replace bool) {
	var zero T
	if replace || *to == zero {
		*to = from
	}
}

func takeList(to *[]string, from []string, replace bool) {
	if replace || len(*to) == 0 {
		*to = slices.Clone(from)
	} else {
		*to = union(*to, from)
	}
}

// union hängt an, was noch fehlt; Groß- und Kleinschreibung sind gleich.
func union(a, b []string) []string {
	r := make([]string, 0, len(a)+len(b))
	for _, l := range [][]string{a, b} {
		for _, t := range l {
			if !containsFold(r, t) {
				r = append(r, t)
			}
		}
	}
	return r
}

func containsFold(l []string, t string) bool {
	return slices.ContainsFunc(l, func(x string) bool { return strings.EqualFold(x, t) })
}

// merge übernimmt Angaben aus from (MergeData mit MergeBaseItemData). Ohne replace werden nur Lücken gefüllt. settings nimmt auch
// Sperren, Daten und Verknüpfungen mit; links erlaubt das für Sammlungen, die nicht der Server verwaltet.
func merge(from, to *gathered, locked []dto.MetadataField, replace, settings, links bool) {
	s, t := from.Item, to.Item
	free := func(f dto.MetadataField) bool { return !slices.Contains(locked, f) }

	if free(dto.MetadataFieldName) && strings.TrimSpace(s.Name) != "" {
		take(&t.Name, s.Name, replace)
	}
	take(&t.OriginalTitle, s.OriginalTitle, replace)
	take(&t.OriginalLanguage, s.OriginalLanguage, replace)
	take(&t.CommunityRating, s.CommunityRating, replace)
	take(&t.EndDate, s.EndDate, replace)
	if free(dto.MetadataFieldGenres) && (replace || len(t.Genres) == 0) {
		t.Genres = slices.Clone(s.Genres)
	}
	take(&t.IndexNumber, s.IndexNumber, replace)
	if free(dto.MetadataFieldOfficialRating) {
		take(&t.OfficialRating, s.OfficialRating, replace)
	}
	take(&t.CustomRating, s.CustomRating, replace)
	take(&t.Tagline, s.Tagline, replace)
	if free(dto.MetadataFieldOverview) {
		take(&t.Overview, s.Overview, replace)
	}
	take(&t.ParentIndexNumber, s.ParentIndexNumber, replace)
	if free(dto.MetadataFieldCast) {
		mergeCast(from, to, replace)
	}
	take(&t.PremiereDate, s.PremiereDate, replace)
	take(&t.ProductionYear, s.ProductionYear, replace)
	if free(dto.MetadataFieldRuntime) && !t.IsVideo() && !t.IsAudio() && t.Kind != dto.BaseItemKindBook {
		take(&t.RunTimeTicks, s.RunTimeTicks, replace)
	}
	for f, l := range map[dto.MetadataField][2]*[]string{
		dto.MetadataFieldStudios:             {&t.Studios, &s.Studios},
		dto.MetadataFieldTags:                {&t.Tags, &s.Tags},
		dto.MetadataFieldProductionLocations: {&t.ProductionLocations, &s.ProductionLocations},
	} {
		if free(f) {
			takeList(l[0], *l[1], replace)
		}
	}
	mergeProviderIDs(s, t, replace)
	take(&t.CriticRating, s.CriticRating, replace)
	if replace || len(t.Data.RemoteTrailers) == 0 {
		t.Data.RemoteTrailers = slices.Clone(s.Data.RemoteTrailers)
	} else {
		for _, r := range s.Data.RemoteTrailers {
			if !slices.ContainsFunc(t.Data.RemoteTrailers, func(x store.Trailer) bool { return x.Url == r.Url }) {
				t.Data.RemoteTrailers = append(t.Data.RemoteTrailers, r)
			}
		}
	}
	if t.ForcedSortName == "" || replace && s.ForcedSortName != "" {
		t.ForcedSortName = s.ForcedSortName
	}
	mergeKind(s, t, replace)
	if settings {
		mergeSettings(s, t, replace, links)
	}
}

func mergeKind(s, t *store.Item, replace bool) {
	d, f := &t.Data, &s.Data
	if t.IsAudio() || t.Kind == dto.BaseItemKindMusicAlbum {
		takeList(&t.AlbumArtists, s.AlbumArtists, replace)
	}
	if t.IsAudio() || t.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo) {
		takeList(&t.Artists, s.Artists, replace)
	}
	if t.IsAudio() || t.Kind == dto.BaseItemKindMusicVideo {
		take(&t.Album, s.Album, replace)
	}
	if t.IsVideo() && f.Video3DFormat != "" {
		take(&d.Video3DFormat, f.Video3DFormat, replace)
	}
	switch t.Kind {
	case dto.BaseItemKindMovie:
		take(&d.TmdbCollectionName, f.TmdbCollectionName, replace)
	case dto.BaseItemKindBook:
		take(&t.SeriesName, s.SeriesName, replace)
	case dto.BaseItemKindSeries:
		take(&d.AirTime, f.AirTime, replace)
		take(&d.Status, f.Status, replace)
		if replace || len(d.AirDays) == 0 {
			d.AirDays = slices.Clone(f.AirDays)
		}
	case dto.BaseItemKindEpisode:
		take(&d.AirsBeforeSeasonNumber, f.AirsBeforeSeasonNumber, replace)
		take(&d.AirsAfterSeasonNumber, f.AirsAfterSeasonNumber, replace)
		take(&d.AirsBeforeEpisodeNumber, f.AirsBeforeEpisodeNumber, replace)
		take(&d.IndexNumberEnd, f.IndexNumberEnd, replace)
	}
	if t.Is(dto.BaseItemKindSeries, dto.BaseItemKindBoxSet) && strings.TrimSpace(f.DisplayOrder) != "" {
		take(&d.DisplayOrder, f.DisplayOrder, replace)
	}
}

func mergeSettings(s, t *store.Item, replace, links bool) {
	t.IsLocked = t.IsLocked || s.IsLocked
	for _, f := range s.LockedFields {
		if !t.IsLockedField(f) {
			t.LockedFields = append(slices.Clip(t.LockedFields), f)
		}
	}
	if !s.DateCreated.IsZero() {
		t.DateCreated = s.DateCreated
	}
	if !s.DateModified.IsZero() {
		t.DateModified = s.DateModified
	}
	take(&t.PreferredMetadataCountryCode, s.PreferredMetadataCountryCode, replace)
	take(&t.PreferredMetadataLanguage, s.PreferredMetadataLanguage, replace)
	switch t.Kind {
	case dto.BaseItemKindEpisode:
		// Die Staffel kann aus dem Pfad stammen; was ein Anbieter ausdrücklich nennt, geht vor.
		if s.ParentIndexNumber != nil {
			t.ParentIndexNumber = s.ParentIndexNumber
		}
	case dto.BaseItemKindBoxSet:
		if links {
			t.Links = mergeLinks(s.Links, t.Links)
		}
	case dto.BaseItemKindPlaylist:
		if s.Data.PlaylistMediaType != "" {
			t.Data.PlaylistMediaType = s.Data.PlaylistMediaType
		}
		if links && (replace || len(t.Links) == 0) {
			t.Links = slices.Clone(s.Links)
		} else if links {
			t.Links = mergeLinks(s.Links, t.Links)
		}
		shares := slices.Clone(s.Data.Shares)
		if !replace {
			for _, x := range t.Data.Shares {
				if !slices.ContainsFunc(shares, func(y store.PlaylistShare) bool { return x.UserId == y.UserId }) {
					shares = append(shares, x)
				}
			}
		}
		t.Data.Shares = shares
	}
}

func mergeLinks(first, second []store.Link) []store.Link {
	r := make([]store.Link, 0, len(first)+len(second))
	for _, l := range append(slices.Clone(first), second...) {
		if !slices.ContainsFunc(r, func(x store.Link) bool { return x.ItemID == l.ItemID }) {
			r = append(r, l)
		}
	}
	return r
}

// mergeProviderIDs: eine Kennung, die nicht zum Anbieter passt, kommt nicht hinein und fliegt aus dem Bestand; sonst scheitert dieser
// Anbieter bei jeder Aktualisierung wieder.
func mergeProviderIDs(s, t *store.Item, replace bool) {
	for k, v := range s.ProviderIDs {
		if local.ValidProviderID(k, v) && (replace || !local.ValidProviderID(k, t.Provider(k))) {
			t.SetProvider(k, v)
		}
	}
	for k, v := range t.ProviderIDs {
		if !local.ValidProviderID(k, v) {
			delete(t.ProviderIDs, k)
		}
	}
}

func mergeCast(from, to *gathered, replace bool) {
	for _, l := range [][]store.Person{from.People, to.People} {
		for _, p := range l {
			for k, v := range p.ProviderIDs {
				if !local.ValidProviderID(k, v) {
					delete(p.ProviderIDs, k)
				}
			}
		}
	}
	if replace || len(to.People) == 0 {
		to.People = from.People
		return
	}
	mergePeople(from.People, to.People)
}

func nameKey(name string) string { return strings.ToLower(store.RemoveDiacritics(name)) }

// mergePeople ergänzt bekannte Mitwirkende; neue kommen nicht dazu. Mehrere mit demselben Namen gehören der Reihe nach zusammen.
func mergePeople(from, to []store.Person) {
	byName := map[string][]*store.Person{}
	for x := range from {
		k := nameKey(from[x].Name)
		byName[k] = append(byName[k], &from[x])
	}
	seen := map[string]int{}
	for x := range to {
		p := &to[x]
		k := nameKey(p.Name)
		l := byName[k]
		if len(l) == 0 {
			continue
		}
		s := l[0]
		if n := seen[k]; n < len(l) {
			s = l[n]
		}
		seen[k]++
		for id, v := range s.ProviderIDs {
			if _, ok := p.ProviderIDs[id]; !ok {
				if p.ProviderIDs == nil {
					p.ProviderIDs = map[string]string{}
				}
				p.ProviderIDs[id] = v
			}
		}
		if strings.TrimSpace(p.ImageURL) == "" {
			p.ImageURL = s.ImageURL
		}
		if strings.TrimSpace(p.Role) == "" && strings.TrimSpace(s.Role) != "" {
			p.Role = s.Role
		}
		if p.SortOrder == nil {
			p.SortOrder = s.SortOrder
		}
	}
}

// sameLanguage vergleicht nur die Sprache, nicht die Region: „es“ passt zu „es-ES“. Ohne Angabe gilt die gewünschte Sprache als geliefert.
func sameLanguage(got, want string) bool {
	if got == "" || want == "" {
		return true
	}
	return languageTag(got) == languageTag(want)
}

func languageTag(l string) string {
	l, _, _ = strings.Cut(l, "-")
	return strings.ToLower(l)
}
