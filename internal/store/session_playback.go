package store

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ClearStreamSelections vergisst die gewählten Ton- und Untertitelspuren eines Nutzers für einen Eintrag (ResetPlaybackStreamSelections).
func (s *Store) ClearStreamSelections(ctx context.Context, user, item dto.ID) error {
	_, err := s.DB.Exec(ctx, `UPDATE "UserData" SET "AudioStreamIndex" = NULL, "SubtitleStreamIndex" = NULL WHERE "ItemId" = ? AND "UserId" = ? AND ("AudioStreamIndex" IS NOT NULL OR "SubtitleStreamIndex" IS NOT NULL)`, item, user)
	return err
}

// VisibleAmong sind die Einträge aus ids, die u sehen darf. Es ist die schnelle Fassung von Visible für viele Einträge; Sammlungen und
// Wiedergabelisten, deren Sichtbarkeit am Inhalt oder an Freigaben hängt, sind nur mit Visible genau zu prüfen.
func (s *Store) VisibleAmong(ctx context.Context, u *User, ids []dto.ID, folders []dto.ID) (map[dto.ID]bool, error) {
	m := make(map[dto.ID]bool, len(ids))
	if len(ids) == 0 {
		return m, nil
	}
	f := NewQuery(u)
	f.IDs, f.TopParentIDs = ids, folders
	f.GroupByKey, f.IncludeOwned, f.IncludeAlternates, f.IncludeItemsByName = false, true, true, true
	l, _, err := s.QueryIDs(ctx, f)
	for _, id := range l {
		m[id] = true
	}
	return m, err
}

// SeriesEpisodes sind die Folgen einer Serie in der Reihenfolge von Series.GetEpisodes: Staffel für Staffel. Mit specials stehen Specials in der
// Staffel, zu der sie gehören, und dann nicht noch einmal unter den Specials; missing nimmt fehlende Folgen auf.
func (s *Store) SeriesEpisodes(ctx context.Context, u *User, series *Item, specials, missing bool) ([]*Item, error) {
	f := NewQuery(u)
	f.SeriesPresentationKey = series.PresentationUniqueKey
	f.IncludeTypes = []Kind{dto.BaseItemKindEpisode, dto.BaseItemKindSeason}
	f.OrderBy = []Order{{By: dto.ItemSortBySortName}}
	if !missing {
		f.IsMissing = dto.P(false)
	}
	l, _, err := s.Find(ctx, f, Load{})
	if err != nil {
		return nil, err
	}
	staffel := map[dto.ID]*Item{}
	var staffeln, folgen []*Item
	for _, i := range l {
		if i.Kind == dto.BaseItemKindSeason {
			staffeln, staffel[i.ID] = append(staffeln, i), i
		} else {
			folgen = append(folgen, i)
		}
	}
	var fehlt []dto.ID
	for _, e := range folgen {
		if id := e.SeasonID; !id.IsEmpty() && staffel[id] == nil && !slices.Contains(fehlt, id) {
			fehlt = append(fehlt, id)
		}
	}
	weitere, err := s.Items(ctx, fehlt, Load{})
	if err != nil {
		return nil, err
	}
	for _, i := range weitere {
		staffel[i.ID] = i
	}
	var r []*Item
	for _, st := range staffeln {
		n := len(r)
		for _, e := range folgen {
			if inSeason(e, st, staffel[e.SeasonID], specials) {
				r = append(r, e)
			}
		}
		if dto.V(st.IndexNumber) != 0 || st.IndexNumber == nil { // Specials bleiben nach Namen sortiert
			slices.SortStableFunc(r[n:], airedOrder)
		}
	}
	// Doppelte: das letzte Vorkommen zählt.
	gesehen := map[dto.ID]bool{}
	slices.Reverse(r)
	r = slices.DeleteFunc(r, func(e *Item) bool {
		if gesehen[e.ID] {
			return true
		}
		gesehen[e.ID] = true
		return false
	})
	slices.Reverse(r)
	return r, nil
}

// inSeason ist FilterEpisodesBySeason; eigene ist die Staffel, in der die Folge liegt.
func inSeason(e, st, eigene *Item, specials bool) bool {
	n := e.ParentIndexNumber
	if specials && dto.V(st.IndexNumber) != 0 {
		n = cmp.Or(e.Data.AirsAfterSeasonNumber, e.Data.AirsBeforeSeasonNumber, n)
	}
	if n != nil && st.IndexNumber != nil && *n == *st.IndexNumber {
		return true
	}
	if n == nil && st.IndexNumber == nil && st.Path == "" {
		return eigene == nil || eigene.Path == ""
	}
	return eigene != nil && strings.EqualFold(eigene.PresentationUniqueKey, st.PresentationUniqueKey)
}

func or0(p *int, sonst int) int {
	if p == nil {
		return sonst
	}
	return *p
}

// airedOrder ist AiredEpisodeOrderComparer.
func airedOrder(x, y *Item) int {
	xs, ys := or0(x.ParentIndexNumber, -1) == 0, or0(y.ParentIndexNumber, -1) == 0
	switch {
	case xs && ys:
		return cmp.Compare(specialValue(x), specialValue(y))
	case !xs && !ys:
		c := cmp.Compare(or0(x.ParentIndexNumber, -1)*1000+or0(x.IndexNumber, -1), or0(y.ParentIndexNumber, -1)*1000+or0(y.IndexNumber, -1))
		if c == 0 && !x.PremiereDate.IsZero() && !y.PremiereDate.IsZero() {
			c = x.PremiereDate.Compare(y.PremiereDate.Time)
		}
		return c
	case !xs:
		return episodeToSpecial(x, y)
	}
	return -episodeToSpecial(y, x)
}

func episodeToSpecial(e, special *Item) int {
	a, b := or0(e.ParentIndexNumber, -1), or0(cmp.Or(special.Data.AirsAfterSeasonNumber, special.Data.AirsBeforeSeasonNumber), -1)
	switch vor := special.Data.AirsBeforeEpisodeNumber; {
	case a != b:
		return cmp.Compare(a, b)
	case special.Data.AirsAfterSeasonNumber != nil:
		return -1
	case vor == nil:
		return 1
	case e.IndexNumber == nil:
		return 0
	case *e.IndexNumber == *vor:
		return 1
	default:
		return cmp.Compare(*e.IndexNumber, *vor)
	}
}

func specialValue(e *Item) int64 {
	v := int64(or0(cmp.Or(e.Data.AirsAfterSeasonNumber, e.Data.AirsBeforeSeasonNumber), 0)) * 1_000_000_000
	if e.Data.AirsAfterSeasonNumber != nil {
		v += 1_000_000
	}
	return v + int64(or0(e.Data.AirsBeforeEpisodeNumber, 0))*1000 + int64(or0(e.IndexNumber, 0))
}
