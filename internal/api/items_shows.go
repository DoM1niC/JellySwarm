package api

import (
	"cmp"
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Serien, Staffeln, Folgen und „Als Nächstes“ (TvShowsController, Series, TVSeriesManager).

func (s *Server) registerShows() {
	s.on("GetNextUp", s.getNextUp)
	s.on("GetUpcomingEpisodes", s.getUpcoming)
	s.on("GetEpisodes", s.getEpisodes)
	s.on("GetSeasons", s.getSeasons)
}

// airedSeason ist die Staffel, in der eine Sonderfolge lief.
func airedSeason(i *store.Item) *int {
	if n := cmp.Or(i.Data.AirsAfterSeasonNumber, i.Data.AirsBeforeSeasonNumber); n != nil {
		return n
	}
	return i.ParentIndexNumber
}

func or(n *int, vorgabe int) int {
	if n == nil {
		return vorgabe
	}
	return *n
}

// compareAired ordnet Folgen in der Reihenfolge der Ausstrahlung, Sonderfolgen an ihrer Stelle (AiredEpisodeOrderComparer).
func compareAired(x, y *store.Item) int {
	sx, sy := or(x.ParentIndexNumber, -1) == 0, or(y.ParentIndexNumber, -1) == 0
	switch {
	case sx && sy:
		wert := func(i *store.Item) int {
			d := &i.Data
			n := or(cmp.Or(d.AirsAfterSeasonNumber, d.AirsBeforeSeasonNumber), 0)*1_000_000_000 + or(d.AirsBeforeEpisodeNumber, 0)*1000 + or(i.IndexNumber, 0)
			if d.AirsAfterSeasonNumber != nil {
				n += 1_000_000
			}
			return n
		}
		return cmp.Compare(wert(x), wert(y))
	case sx:
		return -compareSpecial(y, x)
	case sy:
		return compareSpecial(x, y)
	}
	r := cmp.Compare(or(x.ParentIndexNumber, -1)*1000+or(x.IndexNumber, -1), or(y.ParentIndexNumber, -1)*1000+or(y.IndexNumber, -1))
	if r == 0 && !x.PremiereDate.IsZero() && !y.PremiereDate.IsZero() {
		r = x.PremiereDate.Compare(y.PremiereDate.Time)
	}
	return r
}

func compareSpecial(folge, sonder *store.Item) int {
	d := &sonder.Data
	a, b := or(folge.ParentIndexNumber, -1), or(cmp.Or(d.AirsAfterSeasonNumber, d.AirsBeforeSeasonNumber), -1)
	switch {
	case a != b:
		return cmp.Compare(a, b)
	case d.AirsAfterSeasonNumber != nil:
		return -1
	case d.AirsBeforeEpisodeNumber == nil:
		return 1
	case folge.IndexNumber == nil:
		return 0
	case *folge.IndexNumber == *d.AirsBeforeEpisodeNumber:
		return 1
	}
	return cmp.Compare(*folge.IndexNumber, *d.AirsBeforeEpisodeNumber)
}

// seasons sind die Staffeln einer Serie.
func (s *Server) seasonQuery(serie *store.Item, f *store.Query) {
	f.SeriesPresentationKey, f.IncludeTypes, f.OrderBy = serie.PresentationUniqueKey, []store.Kind{dto.BaseItemKindSeason}, []store.Order{{By: dto.ItemSortBySortName}}
	if f.User != nil && !f.User.Config.DisplayMissingEpisodes {
		f.IsMissing = dto.P(false)
	}
}

func (s *Server) seriesItems(ctx context.Context, i *store.Item, l *listing) ([]*store.Item, int, error) {
	if !l.recursive {
		s.seasonQuery(i, l.Query)
		return s.find(ctx, l)
	}
	l.SeriesPresentationKey, l.IsVirtual = i.PresentationUniqueKey, dto.P(false)
	if len(l.OrderBy) == 0 {
		l.OrderBy = []store.Order{{By: dto.ItemSortBySortName}}
	}
	if len(l.IncludeTypes) == 0 {
		l.IncludeTypes = []store.Kind{dto.BaseItemKindEpisode, dto.BaseItemKindSeason}
	}
	return s.find(ctx, l)
}

func (s *Server) episodeQuery(u *store.User, fehlende bool, arten ...store.Kind) *store.Query {
	f := store.NewQuery(u)
	f.IncludeTypes, f.OrderBy = arten, []store.Order{{By: dto.ItemSortBySortName}}
	if !fehlende {
		f.IsMissing = dto.P(false)
	}
	return f
}

// seasonEpisodes sind die Folgen einer Staffel, je nach Einstellung mit den dort gelaufenen Sonderfolgen.
func (s *Server) seasonEpisodes(ctx context.Context, staffel *store.Item, u *store.User, fehlende bool) ([]*store.Item, error) {
	f := s.episodeQuery(u, fehlende, dto.BaseItemKindEpisode)
	if s.Config.Server().DisplaySpecialsWithinSeasons {
		serie, err := s.Store.Item(ctx, cmp.Or(staffel.SeriesID, staffel.ParentID))
		if err != nil || serie == nil {
			return nil, err
		}
		f.SeriesPresentationKey = serie.PresentationUniqueKey
	} else {
		f.AncestorWithPresentationKey = staffel.PresentationUniqueKey
	}
	alle, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return nil, err
	}
	b, err := s.seasonsOf(ctx, alle, staffel)
	return s.pickSeason(alle, staffel, b), err
}

// seasonsOf lädt die Staffeln der Folgen.
func (s *Server) seasonsOf(ctx context.Context, folgen []*store.Item, bekannt ...*store.Item) (map[dto.ID]*store.Item, error) {
	m := map[dto.ID]*store.Item{}
	for _, i := range bekannt {
		m[i.ID] = i
	}
	var ids []dto.ID
	for _, i := range folgen {
		if _, ok := m[i.SeasonID]; !ok && !i.SeasonID.IsEmpty() {
			m[i.SeasonID] = nil
			ids = append(ids, i.SeasonID)
		}
	}
	l, err := s.Store.Items(ctx, ids, store.Load{})
	for _, i := range l {
		m[i.ID] = i
	}
	return m, err
}

// pickSeason ist FilterEpisodesBySeason samt Sortierung.
func (s *Server) pickSeason(folgen []*store.Item, staffel *store.Item, staffeln map[dto.ID]*store.Item) []*store.Item {
	nr := staffel.IndexNumber
	sonder := s.Config.Server().DisplaySpecialsWithinSeasons && nr != nil && *nr != 0
	var r []*store.Item
	for _, i := range folgen {
		n := i.ParentIndexNumber
		if sonder {
			n = airedSeason(i)
		}
		eigene := staffeln[i.SeasonID]
		var passt bool
		switch {
		case n != nil && nr != nil && *n == *nr:
			passt = true
		case n == nil && nr == nil && staffel.Path == "":
			passt = eigene == nil || eigene.Path == ""
		default:
			passt = eigene != nil && strings.EqualFold(eigene.PresentationUniqueKey, staffel.PresentationUniqueKey)
		}
		if passt {
			r = append(r, i)
		}
	}
	if or(nr, -1) != 0 {
		slices.SortStableFunc(r, compareAired)
	}
	return r
}

// allEpisodes sind alle Folgen einer Serie, Staffel für Staffel; eine Sonderfolge steht nur dort, wo sie lief.
func (s *Server) allEpisodes(ctx context.Context, serie *store.Item, u *store.User, fehlende bool) ([]*store.Item, error) {
	f := s.episodeQuery(u, fehlende, dto.BaseItemKindEpisode, dto.BaseItemKindSeason)
	f.SeriesPresentationKey = serie.PresentationUniqueKey
	alle, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return nil, err
	}
	var folgen, staffeln []*store.Item
	for _, i := range alle {
		if i.Kind == dto.BaseItemKindSeason {
			staffeln = append(staffeln, i)
		} else {
			folgen = append(folgen, i)
		}
	}
	m, err := s.seasonsOf(ctx, folgen, staffeln...)
	if err != nil {
		return nil, err
	}
	var r []*store.Item
	for _, st := range staffeln {
		r = append(r, s.pickSeason(folgen, st, m)...)
	}
	// Von mehreren Nennungen zählt die letzte.
	da := map[dto.ID]bool{}
	slices.Reverse(r)
	r = slices.DeleteFunc(r, func(i *store.Item) bool { doppelt := da[i.ID]; da[i.ID] = true; return doppelt })
	slices.Reverse(r)
	return r, nil
}

func (s *Server) getEpisodes(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	fehlende := u != nil && u.Config.DisplayMissingEpisodes || c.Auth.IsAPIKey
	lade := func(id dto.ID, art store.Kind, text string) (*store.Item, error) {
		i, err := s.Item(ctx, id, u)
		if err == ErrNotFound || err == nil && i.Kind != art {
			return nil, &Error{Status: http.StatusNotFound, Text: text}
		}
		return i, err
	}
	var folgen []*store.Item
	switch {
	case c.Has("seasonId"):
		staffel, err := lade(c.ID("seasonId"), dto.BaseItemKindSeason, "No season exists with Id "+c.ID("seasonId").Dashed())
		if err != nil {
			return err
		}
		if folgen, err = s.seasonEpisodes(ctx, staffel, u, fehlende); err != nil {
			return err
		}
	default:
		serie, err := lade(c.ID("seriesId"), dto.BaseItemKindSeries, "Series not found")
		if err != nil {
			return err
		}
		nr := c.Int("season")
		if nr == nil {
			if folgen, err = s.allEpisodes(ctx, serie, u, fehlende); err != nil {
				return err
			}
			break
		}
		f := store.NewQuery(u)
		s.seasonQuery(serie, f)
		staffeln, _, err := s.Store.Find(ctx, f, loadAll)
		if err != nil {
			return err
		}
		if n := slices.IndexFunc(staffeln, func(i *store.Item) bool { return i.IndexNumber != nil && *i.IndexNumber == *nr }); n >= 0 {
			if folgen, err = s.seasonEpisodes(ctx, staffeln[n], u, fehlende); err != nil {
				return err
			}
		}
	}
	if b := c.Bool("isMissing"); b != nil {
		folgen = slices.DeleteFunc(folgen, func(i *store.Item) bool { return (i.Path == "" || i.IsVirtualItem) != *b })
	}
	if id := c.ID("startItemId"); c.Has("startItemId") {
		if i, err := s.Store.Item(ctx, id); err != nil {
			return err
		} else if i != nil && !i.PrimaryVersionID.IsEmpty() { // weitere Fassungen stehen nicht in der Liste
			id = i.PrimaryVersionID
		}
		n := slices.IndexFunc(folgen, func(i *store.Item) bool { return i.ID == id })
		if n < 0 {
			n = len(folgen)
		}
		folgen = folgen[n:]
	}
	if id := c.ID("adjacentTo"); !id.IsEmpty() {
		neben := adjacent(idsOf(folgen), id)
		folgen = slices.DeleteFunc(folgen, func(i *store.Item) bool { return !slices.Contains(neben, i.ID) })
	}
	if by, ok := EnumOf[dto.ItemSortBy](c, "sortBy"); ok && by == dto.ItemSortByRandom {
		rand.Shuffle(len(folgen), func(a, b int) { folgen[a], folgen[b] = folgen[b], folgen[a] })
	}
	total, start := len(folgen), max(0, dto.V(c.Int("startIndex")))
	folgen = folgen[min(start, len(folgen)):]
	if n := c.Int("limit"); n != nil {
		folgen = folgen[:min(max(0, *n), len(folgen))]
	}
	return s.answer(c, folgen, total, start, u, c.options())
}

// answer schickt eine Liste von Einträgen.
func (s *Server) answer(c *Ctx, items []*store.Item, total, start int, u *store.User, o presentOptions) error {
	l, err := s.Present.Items(c.R.Context(), items, u, o)
	if err != nil {
		return err
	}
	return c.JSON(result(l, total, start))
}

func (s *Server) getSeasons(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	serie, err := s.Item(ctx, c.ID("seriesId"), u)
	if err != nil {
		return err
	}
	if serie.Kind != dto.BaseItemKindSeries {
		return ErrNotFound
	}
	f := store.NewQuery(u)
	f.IsMissing, f.IsSpecialSeason, f.AdjacentTo = c.Bool("isMissing"), c.Bool("isSpecialSeason"), c.ID("adjacentTo")
	s.seasonQuery(serie, f)
	staffeln, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	return s.answer(c, staffeln, len(staffeln), 0, u, c.options())
}

func (s *Server) getUpcoming(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	c.page(f)
	f.IncludeTypes, f.OrderBy = []store.Kind{dto.BaseItemKindEpisode}, []store.Order{{By: dto.ItemSortByPremiereDate}, {By: dto.ItemSortBySortName}}
	f.MinPremiereDate = dto.At(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1))
	if err := s.scopeID(ctx, f, c.ID("parentId")); err != nil {
		return err
	}
	items, _, err := s.Store.Find(ctx, f, loadAll)
	if err != nil {
		return err
	}
	return s.answer(c, items, len(items), f.StartIndex, u, c.options())
}

// scopeID beschränkt f auf den Ordner id, ohne Angabe auf die Bibliotheken des Benutzers.
func (s *Server) scopeID(ctx context.Context, f *store.Query, id dto.ID) error {
	if !id.IsEmpty() {
		i, err := s.Store.Item(ctx, id)
		if err != nil {
			return err
		}
		if i != nil {
			if err := s.scope(ctx, f, i); err != nil {
				return err
			}
			if len(f.TopParentIDs) > 0 && f.User != nil && f.User.Restricted() { // eine gesperrte Bibliothek bleibt auch über parentId gesperrt
				ok, err := s.Store.Visible(ctx, f.User, i)
				if err != nil {
					return err
				}
				if !ok {
					f.TopParentIDs = []dto.ID{dto.NewID()}
				}
			}
		} else {
			f.ParentID = id
		}
	}
	return s.restrict(ctx, f)
}

type nextUpQuery struct {
	user               *store.User
	series, parent     dto.ID
	parents            []*store.Item
	since              time.Time
	resumable, rewatch bool
}

// visibleOrNil liefert nil, wenn es den Eintrag für den Benutzer nicht gibt.
func (s *Server) visibleOrNil(ctx context.Context, id dto.ID, u *store.User) (*store.Item, error) {
	i, err := s.Item(ctx, id, u)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return i, err
}

// nextUp sind die nächsten Folgen der Serien, die der Benutzer gerade schaut, zuletzt gesehene Serie zuerst.
func (s *Server) nextUp(ctx context.Context, q nextUpQuery) ([]*store.Item, error) {
	f := store.NewQuery(q.user)
	var keys []string
	if !q.series.IsEmpty() {
		i, err := s.visibleOrNil(ctx, q.series, q.user)
		if err != nil {
			return nil, err
		}
		if i != nil && i.Kind == dto.BaseItemKindSeries {
			keys = []string{i.PresentationUniqueKey}
		}
	}
	if keys == nil {
		if q.parents == nil {
			if !q.parent.IsEmpty() {
				i, err := s.visibleOrNil(ctx, q.parent, q.user)
				if err != nil {
					return nil, err
				}
				if i != nil {
					q.parents = []*store.Item{i}
				}
			} else {
				l, err := s.latestLibraries(ctx, q.user)
				if err != nil {
					return nil, err
				}
				q.parents = l
			}
		}
		if err := s.scope(ctx, f, q.parents...); err != nil {
			return nil, err
		}
		if len(f.AncestorIDs) == 0 && len(f.TopParentIDs) == 0 {
			if err := s.restrict(ctx, f); err != nil {
				return nil, err
			}
		}
		var err error
		if keys, err = s.Store.NextUpSeries(ctx, f, q.since); err != nil {
			return nil, err
		}
	}
	sonder := s.Config.Server().DisplaySpecialsWithinSeasons
	e, err := s.Store.NextUp(ctx, store.NewQuery(q.user), keys, sonder, q.rewatch, loadAll)
	if err != nil {
		return nil, err
	}
	n := &nextUpState{s: s, u: q.user, sonder: sonder}
	if err := n.load(ctx, e); err != nil {
		return nil, err
	}
	type treffer struct {
		wann  time.Time
		folge *store.Item
	}
	var l []treffer
	nimm := func(x *store.NextUpEntry, letzte, naechste *store.Item, fortgesetzt, gesehen bool) error {
		folge := n.next(x, letzte, naechste, fortgesetzt, gesehen)
		if folge == nil {
			return nil
		}
		t := treffer{folge: folge}
		if letzte != nil {
			t.wann = time.Time{}.AddDate(0, 0, 1)
			v := n.versions[letzte.ID]
			if k := store.MostRecentlyPlayed(v, n.data, func(d *store.UserData) bool { return !d.LastPlayedDate.IsZero() }); k >= 0 {
				t.wann = n.data[v[k].Item.ID].LastPlayedDate.Time
				if !v[k].Item.PrimaryVersionID.IsEmpty() {
					var err error
					if t.folge, err = s.sameVersion(ctx, folge, letzte, v[k].Item); err != nil {
						return err
					}
				}
			}
		}
		l = append(l, t)
		return nil
	}
	for _, k := range keys {
		x := e[k]
		if x == nil {
			continue
		}
		if err := nimm(x, x.LastWatched, x.Next, q.resumable, false); err != nil {
			return nil, err
		}
		if q.rewatch {
			if err := nimm(x, x.LastRewatched, x.NextPlayed, false, true); err != nil {
				return nil, err
			}
		}
	}
	slices.SortStableFunc(l, func(a, b treffer) int { return b.wann.Compare(a.wann) })
	r := make([]*store.Item, len(l))
	for i, t := range l {
		r[i] = t.folge
	}
	return r, nil
}

type nextUpState struct {
	s        *Server
	u        *store.User
	sonder   bool
	versions map[dto.ID][]store.Version
	data     map[dto.ID]*store.UserData
}

// load liest Fassungen und Wiedergabestände aller Folgen, die in Frage kommen, auf einmal.
func (n *nextUpState) load(ctx context.Context, e map[string]*store.NextUpEntry) (err error) {
	da := map[dto.ID]bool{}
	var l []*store.Item
	for _, x := range e {
		for _, i := range append([]*store.Item{x.LastWatched, x.Next, x.LastRewatched, x.NextPlayed}, x.Specials...) {
			if i != nil && !da[i.ID] {
				da[i.ID] = true
				l = append(l, i)
			}
		}
	}
	if n.versions, err = n.s.Store.Versions(ctx, l); err != nil {
		return err
	}
	for _, v := range n.versions {
		for _, x := range v {
			if !da[x.Item.ID] {
				da[x.Item.ID] = true
				l = append(l, x.Item)
			}
		}
	}
	n.data, err = n.s.Store.UserDataFor(ctx, n.u.ID, l)
	return err
}

// next ist DetermineNextEpisode.
func (n *nextUpState) next(x *store.NextUpEntry, letzte, folge *store.Item, fortgesetzt, gesehen bool) *store.Item {
	if n.sonder && len(x.Specials) > 0 {
		var l []*store.Item
		for _, i := range x.Specials {
			if i.Data.AirsBeforeSeasonNumber != nil || i.Data.AirsAfterSeasonNumber != nil {
				l = append(l, i)
			}
		}
		for _, i := range []*store.Item{letzte, folge} {
			if i != nil {
				l = append(l, i)
			}
		}
		if len(l) > 0 {
			slices.SortStableFunc(l, compareAired)
			if letzte != nil {
				l = l[slices.IndexFunc(l, func(i *store.Item) bool { return i.ID == letzte.ID })+1:]
			}
			folge = nil
			for _, i := range l {
				if d := n.data[i.ID]; gesehen || d == nil || !d.Played {
					folge = i
					break
				}
			}
		}
	}
	if folge != nil && !fortgesetzt {
		for _, v := range n.versions[folge.ID] {
			if d := n.data[v.Item.ID]; d != nil && d.PlaybackPositionTicks > 0 {
				return nil
			}
		}
	}
	return folge
}

// sameVersion wählt von folge die Fassung mit demselben Namen wie die zuletzt gespielte (etwa „4K“).
func (s *Server) sameVersion(ctx context.Context, folge, letzte, gespielt *store.Item) (*store.Item, error) {
	q, err := s.Media.SourcesOf(ctx, []*store.Item{letzte, folge}, nil)
	if err != nil {
		return nil, err
	}
	var name string
	for _, x := range q[letzte.ID] {
		if strings.EqualFold(x.Id, gespielt.ID.String()) {
			name = x.Name
		}
	}
	if name == "" {
		return folge, nil
	}
	for _, x := range q[folge.ID] {
		if strings.EqualFold(x.Name, name) {
			id, err := dto.ParseID(x.Id)
			if err != nil || id == folge.ID {
				return folge, nil
			}
			i, err := s.Store.Item(ctx, id)
			if i == nil {
				i = folge
			}
			return i, err
		}
	}
	return folge, nil
}

func (s *Server) getNextUp(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	folgen, err := s.nextUp(c.R.Context(), nextUpQuery{user: u, series: c.ID("seriesId"), parent: c.ID("parentId"), since: dto.V(c.Time("nextUpDateCutoff")).Time,
		resumable: c.BoolOr("enableResumable", true), rewatch: c.BoolOr("enableRewatching", false)})
	if err != nil {
		return err
	}
	f := store.NewQuery(u)
	c.page(f)
	total := 0
	if c.BoolOr("enableTotalRecordCount", true) {
		total = len(folgen)
	}
	return s.answer(c, page(folgen, f), total, f.StartIndex, u, c.options())
}

// latestLibraries sind die Bibliotheken ohne die, die der Benutzer aus „Neueste“ ausgenommen hat.
func (s *Server) latestLibraries(ctx context.Context, u *store.User) ([]*store.Item, error) {
	l, err := s.libraries(ctx, u, loadAll)
	return slices.DeleteFunc(l, func(i *store.Item) bool { return slices.Contains(u.Config.LatestItemsExcludes, i.ID) }), err
}
