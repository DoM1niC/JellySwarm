package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// ByName liefert Genres, Studios oder Künstler, die in den Titeln aus f vorkommen. types sind die Arten aus ItemValues
// (0 Künstler, 1 Albumkünstler, 2 Genre, 3 Studio), kind die Art der gelieferten Einträge.
func (s *Store) ByName(ctx context.Context, f *Query, types []int, kind Kind, l Load) ([]*Item, int, error) {
	innen := NewQuery(f.User)
	innen.ExcludeTypes, innen.IncludeTypes, innen.MediaTypes, innen.AncestorIDs, innen.IDs = f.ExcludeTypes, f.IncludeTypes, f.MediaTypes, f.AncestorIDs, f.IDs
	innen.TopParentIDs, innen.ParentID, innen.IsAiring, innen.IsMovie = f.TopParentIDs, f.ParentID, f.IsAiring, f.IsMovie
	innen.IsSports, innen.IsKids, innen.IsNews, innen.IsSeries = f.IsSports, f.IsKids, f.IsNews, f.IsSeries

	aussen := NewQuery(f.User)
	aussen.IsPlayed, aussen.IsFavorite, aussen.IsFavoriteOrLiked, aussen.IsLiked, aussen.IsLocked = f.IsPlayed, f.IsFavorite, f.IsFavoriteOrLiked, f.IsLiked, f.IsLocked
	aussen.ImageTypes, aussen.NameLessThan, aussen.NameStartsWith, aussen.NameStartsWithOrGreater = f.ImageTypes, f.NameLessThan, f.NameStartsWith, f.NameStartsWithOrGreater
	aussen.Tags, aussen.OfficialRatings, aussen.StudioIDs, aussen.GenreIDs, aussen.Genres, aussen.Years = f.Tags, f.OfficialRatings, f.StudioIDs, f.GenreIDs, f.Genres, f.Years
	aussen.NameContains, aussen.Search, aussen.ExcludeIDs, aussen.AllowedTags = f.NameContains, f.Search, f.ExcludeIDs, nil
	aussen.extra = []frag{
		q(`e."Type" = ?`, TypeName(kind)),
		q(`EXISTS (SELECT 1 FROM "ItemValues" iv JOIN "ItemValuesMap" im ON im."ItemValueId" = iv."ItemValueId" WHERE ? AND iv."CleanValue" = e."CleanName" AND EXISTS (SELECT 1 FROM "BaseItems" e WHERE e."Id" = im."ItemId" AND ?))`,
			inInts(`iv."Type"`, types), join(" AND ", s.where(innen))),
	}
	wahl := frag{s: s.minID(`e."Id"`)}
	if kind == dto.BaseItemKindMusicArtist && len(f.TopParentIDs) > 0 {
		in := s.in(`e."TopParentId"`, f.TopParentIDs)
		wahl = frag{`COALESCE(` + s.minID(`CASE WHEN `+in.s+` THEN e."Id" END`) + `, ` + s.minID(`e."Id"`) + `)`, in.a}
	}
	c := q(`e."Id" IN (SELECT ? FROM "BaseItems" e WHERE ? GROUP BY e."PresentationUniqueKey")`, wahl, join(" AND ", s.where(aussen)))
	seite := &Query{User: f.User, OrderBy: f.OrderBy, Search: f.Search, StartIndex: f.StartIndex, Limit: f.Limit, HasLimit: f.HasLimit, Total: true}
	joins, by := s.order(seite)
	grenze := 1 << 60
	if f.HasLimit {
		grenze = f.Limit
	}
	ids, total, err := s.idsAndTotal(ctx, c, joins, by, f.StartIndex, grenze)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.Items(ctx, ids, l)
	return items, total, err
}

// relatedKinds sind die Arten, die bei einem Genre, Studio usw. mitzählen (_relatedItemKinds).
func relatedKinds(k Kind) []Kind {
	l := []Kind{dto.BaseItemKindAudio, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo}
	switch k {
	case dto.BaseItemKindMusicArtist:
		return l
	case dto.BaseItemKindMusicGenre:
		return append(l, dto.BaseItemKindMusicArtist)
	case dto.BaseItemKindPerson:
		l = append(l, dto.BaseItemKindAudioBook, dto.BaseItemKindBook)
	}
	return append(l, dto.BaseItemKindMusicArtist, dto.BaseItemKindEpisode, dto.BaseItemKindMovie, dto.BaseItemKindLiveTvProgram, dto.BaseItemKindSeries, dto.BaseItemKindTrailer)
}

// NameCounts zählt je Genre, Studio, Künstler oder Person die Titel, die der Benutzer sehen darf. In Listen (inScope) zählt der ganze gewählte
// Bereich samt Sammlungen, bei einzelnen Einträgen zählen nur die zugehörigen Arten; so unterscheidet es auch das Original.
func (s *Store) NameCounts(ctx context.Context, scope *Query, items []*Item, inScope bool) (map[dto.ID]dto.ItemCounts, error) {
	r := map[dto.ID]dto.ItemCounts{}
	if len(items) == 0 {
		return r, nil
	}
	var types []int
	for _, n := range byNameValues {
		if n.kind == items[0].Kind {
			types = n.types
		}
	}
	namen := map[string][]dto.ID{}
	var liste []string
	for _, i := range items {
		n := i.CleanName
		if i.Is(dto.BaseItemKindPerson, dto.BaseItemKindYear) {
			n = i.Name
		}
		if namen[n] == nil {
			liste = append(liste, n)
		}
		namen[n] = append(namen[n], i.ID)
	}
	zugang := join(" AND ", s.where(scope))
	if !inScope {
		zugang = join(" AND ", append(s.access("e.", scope), s.inStr(`e."Type"`, typeList(relatedKinds(items[0].Kind)))))
	}
	var z frag
	switch items[0].Kind {
	case dto.BaseItemKindPerson:
		z = q(`SELECT p."Name", e."Type", COUNT(DISTINCT e."Id") FROM "Peoples" p JOIN "PeopleBaseItemMap" m ON m."PeopleId" = p."Id" JOIN "BaseItems" e ON e."Id" = m."ItemId" WHERE ? AND ? GROUP BY p."Name", e."Type"`, s.inStr(`p."Name"`, liste), zugang)
	case dto.BaseItemKindYear:
		var j []int
		for _, n := range liste {
			if x, err := strconv.Atoi(n); err == nil {
				j = append(j, x)
			}
		}
		z = q(`SELECT CAST(e."ProductionYear" AS TEXT), e."Type", COUNT(*) FROM "BaseItems" e WHERE ? AND ? GROUP BY e."ProductionYear", e."Type"`, inInts(`e."ProductionYear"`, j), zugang)
	default:
		if types == nil {
			return r, nil
		}
		// Folgen einer Serie zählen zum Genre/Studio der Serie, auch wenn sie es selbst nicht tragen.
		z = q(`SELECT x.n, x.t, COUNT(DISTINCT x.id) FROM (
			SELECT v."CleanValue" AS n, e."Type" AS t, e."Id" AS id FROM "ItemValues" v JOIN "ItemValuesMap" m ON m."ItemValueId" = v."ItemValueId" JOIN "BaseItems" e ON e."Id" = m."ItemId" WHERE ? AND ? AND ?
			UNION ALL
			SELECT v."CleanValue", e."Type", e."Id" FROM "ItemValues" v JOIN "ItemValuesMap" m ON m."ItemValueId" = v."ItemValueId" JOIN "BaseItems" sr ON sr."Id" = m."ItemId" JOIN "BaseItems" e ON e."SeriesId" = sr."Id"
			WHERE ? AND ? AND sr."Type" = ? AND e."Type" = ? AND ?) x GROUP BY x.n, x.t`,
			inInts(`v."Type"`, types), s.inStr(`v."CleanValue"`, liste), zugang, inInts(`v."Type"`, types), s.inStr(`v."CleanValue"`, liste), TypeName(dto.BaseItemKindSeries), TypeName(dto.BaseItemKindEpisode), zugang)
	}
	err := s.each(ctx, z.s, z.a, func(rows *sql.Rows) error {
		var n, t string
		var c int
		if err := rows.Scan(&n, &t, &c); err != nil {
			return err
		}
		for _, id := range namen[n] {
			x := r[id]
			addCount(&x, KindOf(t), c)
			x.ItemCount = sumCounts(x)
			r[id] = x
		}
		return nil
	})
	return r, err
}

// ValueNames liefert die Namen aller Genres, Studios usw., die Titel tragen (bzw. nicht tragen: exclude).
func (s *Store) ValueNames(ctx context.Context, types []int, only, exclude []Kind) ([]string, error) {
	c := []frag{inInts(`v."Type"`, types)}
	if len(only) > 0 {
		c = append(c, s.inStr(`e."Type"`, typeList(only)))
	}
	if len(exclude) > 0 {
		c = append(c, s.inStr(`e."Type"`, typeList(exclude)).not())
	}
	return s.strings(ctx, q(`SELECT MIN(v."Value") FROM "ItemValues" v JOIN "ItemValuesMap" m ON m."ItemValueId" = v."ItemValueId" JOIN "BaseItems" e ON e."Id" = m."ItemId" WHERE ? GROUP BY v."CleanValue" ORDER BY v."CleanValue"`, join(" AND ", c)))
}

// PeopleNames liefert die Namen aller genannten Personen.
func (s *Store) PeopleNames(ctx context.Context) ([]string, error) {
	return s.strings(ctx, q(`SELECT DISTINCT "Name" FROM "Peoples" ORDER BY "Name"`))
}

func (s *Store) strings(ctx context.Context, z frag) ([]string, error) {
	l := []string{}
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var t string
		err := r.Scan(str{&t})
		l = append(l, t)
		return err
	})
	return l, err
}

// FilterValues sind die Werte, nach denen sich eine Ansicht filtern lässt.
type FilterValues struct {
	Genres, Tags, OfficialRatings     []string
	Years                             []int
	AudioLanguages, SubtitleLanguages []string
}

// FilterPart wählt, welche Filterwerte gelesen werden.
type FilterPart int

const (
	FilterTags      FilterPart = 1 << iota
	FilterDetails              // Genres, Freigaben, Jahre
	FilterLanguages            // Ton- und Untertitelsprachen
)

// Filters liefert die Filterwerte der Titel aus f; die Listen hängen nicht voneinander ab und werden gleichzeitig gelesen.
func (s *Store) Filters(ctx context.Context, f *Query, was FilterPart) (r FilterValues, err error) {
	c := join(" AND ", s.where(f))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(3)
	liste := func(ziel *[]string, z frag) {
		g.Go(func() (err error) {
			defer rescue.Error(nil, "Lesen der Filter", &err)
			*ziel, err = s.strings(ctx, z)
			return err
		})
	}
	// Von den Titeln her gesucht: Je Wert nachzusehen, ob ihn ein Titel trägt, dauert bei Tausenden Schlagwörtern viele Sekunden.
	werte := func(typ int) frag {
		return q(`SELECT MIN(v."Value") AS w FROM "ItemValues" v WHERE v."Type" = ? AND v."ItemValueId" IN (SELECT m."ItemValueId" FROM "ItemValuesMap" m JOIN "BaseItems" e ON e."Id" = m."ItemId" WHERE ?) GROUP BY v."CleanValue" ORDER BY w`, typ, c)
	}
	if was&FilterTags != 0 {
		liste(&r.Tags, werte(4))
	}
	if was&FilterDetails != 0 {
		liste(&r.Genres, werte(2))
		liste(&r.OfficialRatings, q(`SELECT DISTINCT e."OfficialRating" FROM "BaseItems" e WHERE ? AND e."OfficialRating" IS NOT NULL AND e."OfficialRating" <> '' ORDER BY e."OfficialRating"`, c))
		r.Years = []int{}
		g.Go(func() (err error) {
			defer rescue.Error(nil, "Lesen der Filter", &err)
			jahre := q(`SELECT DISTINCT e."ProductionYear" FROM "BaseItems" e WHERE ? AND e."ProductionYear" > 0 ORDER BY e."ProductionYear"`, c)
			return s.each(ctx, jahre.s, jahre.a, func(z *sql.Rows) error {
				var n int
				err := z.Scan(&n)
				r.Years = append(r.Years, n)
				return err
			})
		})
	}
	if was&FilterLanguages != 0 {
		sprache := func(typ int) frag {
			return q(`SELECT DISTINCT CASE WHEN ms."Language" IS NULL OR ms."Language" = '' THEN 'und' ELSE ms."Language" END AS w FROM "MediaStreamInfos" ms WHERE ms."StreamType" = ? AND ms."ItemId" IN (SELECT e."Id" FROM "BaseItems" e WHERE ?) ORDER BY w`, typ, c)
		}
		liste(&r.AudioLanguages, sprache(0))
		liste(&r.SubtitleLanguages, sprache(2))
	}
	err = g.Wait()
	return r, err
}

// LatestMixed ist für Bibliotheken ohne Inhaltsart: die neuesten Einzeltitel und Serien zusammen (CollectionType.unknown).
func (s *Store) LatestMixed(ctx context.Context, f *Query, limit int, l Load) ([]*Item, error) {
	single := *f
	single.extra = append(slices.Clone(f.extra), q(`e."SeriesName" IS NULL`))
	r, err := s.LatestMovies(ctx, &single, limit, l)
	if err != nil {
		return nil, err
	}
	shows, _, err := s.LatestShows(ctx, f, limit, l)
	if err != nil {
		return nil, err
	}
	r = append(r, shows...)
	slices.SortStableFunc(r, func(a, b *Item) int {
		return cmp.Or(b.DateCreated.Compare(a.DateCreated.Time), strings.Compare(b.ID.String(), a.ID.String()))
	})
	return r[:min(limit, len(r))], nil
}

// LatestMovies liefert die zuletzt hinzugefügten Titel, je PresentationUniqueKey einen.
func (s *Store) LatestMovies(ctx context.Context, f *Query, limit int, l Load) ([]*Item, error) {
	c := join(" AND ", s.where(f))
	z := q(`SELECT e."Id", e."PresentationUniqueKey" FROM "BaseItems" e WHERE ? AND e."PresentationUniqueKey" IS NOT NULL ORDER BY e."DateCreated" DESC, e."Id" DESC LIMIT ?`, c, limit*4+50)
	var ids []dto.ID
	gesehen := map[string]bool{}
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var id dto.ID
		var k string
		if err := r.Scan(&id, &k); err != nil {
			return err
		}
		if !gesehen[k] && len(ids) < limit {
			gesehen[k] = true
			ids = append(ids, id)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return s.Items(ctx, ids, l)
}

// LatestShows liefert zu den zuletzt ergänzten Serien je einen Eintrag: Folge, Staffel oder Serie, je nachdem,
// wie viel innerhalb eines Tages dazukam.
func (s *Store) LatestShows(ctx context.Context, f *Query, limit int, l Load) ([]*Item, []dto.Time, error) {
	c := join(" AND ", s.where(f))
	var namen []string
	z := q(`SELECT e."SeriesName", MAX(e."DateCreated") AS d FROM "BaseItems" e WHERE ? AND e."SeriesName" IS NOT NULL GROUP BY e."SeriesName" ORDER BY d DESC LIMIT ?`, c, limit)
	var frueh dto.Time
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var n string
		var t dto.Time
		if err := r.Scan(&n, &t); err != nil {
			return err
		}
		namen = append(namen, n)
		if frueh.IsZero() || !t.IsZero() && t.Before(frueh.Time) {
			frueh = t
		}
		return nil
	}); err != nil || len(namen) == 0 {
		return nil, nil, err
	}
	type gruppe struct {
		datum    dto.Time
		folge    dto.ID
		serie    dto.ID
		staffeln []dto.ID
		anzahl   int
	}
	gruppen := map[string]*gruppe{}
	z = q(`SELECT e."Id", e."SeriesName", e."DateCreated", e."SeasonId", e."SeriesId" FROM "BaseItems" e WHERE ? AND ? AND e."DateCreated" >= ? ORDER BY e."DateCreated" DESC, e."Id" DESC`, c, s.inStr(`e."SeriesName"`, namen), dto.At(frueh.Add(-day)))
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var id, staffel, serie dto.ID
		var n string
		var t dto.Time
		if err := r.Scan(&id, &n, &t, &staffel, &serie); err != nil {
			return err
		}
		g := gruppen[n]
		if g == nil {
			g = &gruppe{datum: t, folge: id}
			gruppen[n] = g
		}
		if t.Before(g.datum.Add(-day)) {
			return nil
		}
		g.anzahl++
		if !staffel.IsEmpty() && !slices.Contains(g.staffeln, staffel) {
			g.staffeln = append(g.staffeln, staffel)
		}
		if g.serie.IsEmpty() {
			g.serie = serie
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	var staffeln, serien []dto.ID
	for _, g := range gruppen {
		staffeln = append(staffeln, g.staffeln...)
		if !g.serie.IsEmpty() {
			serien = append(serien, g.serie)
		}
	}
	folgenJe, err := s.countBy(ctx, "SeasonId", dto.BaseItemKindEpisode, staffeln)
	if err != nil {
		return nil, nil, err
	}
	staffelnJe, err := s.countBy(ctx, "SeriesId", dto.BaseItemKindSeason, serien)
	if err != nil {
		return nil, nil, err
	}
	wahl := map[string]dto.ID{}
	var behaelter []dto.ID
	for n, g := range gruppen {
		if len(g.staffeln) == 1 {
			mehrere := g.anzahl > 1 || g.anzahl == folgenJe[g.staffeln[0]]
			if mehrere && staffelnJe[g.serie] > 1 {
				wahl[n] = g.staffeln[0]
			} else if mehrere && !g.serie.IsEmpty() {
				wahl[n] = g.serie
			}
		} else if len(g.staffeln) > 1 && !g.serie.IsEmpty() {
			wahl[n] = g.serie
		}
		if id, ok := wahl[n]; ok {
			behaelter = append(behaelter, id)
		}
	}
	if f.restricted() && len(behaelter) > 0 {
		z := q(`SELECT e."Id" FROM "BaseItems" e WHERE ? AND ?`, s.in(`e."Id"`, behaelter), join(" AND ", s.parental("e.", f, false)))
		erlaubt, err := s.ids(ctx, z.s, z.a...)
		if err != nil {
			return nil, nil, err
		}
		for n, id := range wahl {
			if !slices.Contains(erlaubt, id) {
				delete(wahl, n)
			}
		}
	}
	type erg struct {
		id    dto.ID
		datum dto.Time
	}
	var e []erg
	for n, g := range gruppen {
		id, ok := wahl[n]
		if !ok {
			id = g.folge
		}
		e = append(e, erg{id, g.datum})
	}
	slices.SortFunc(e, func(a, b erg) int {
		return cmp.Or(b.datum.Compare(a.datum.Time), strings.Compare(b.id.String(), a.id.String()))
	})
	if len(e) > limit {
		e = e[:limit]
	}
	ids := make([]dto.ID, len(e))
	wann := map[dto.ID]dto.Time{}
	for i, x := range e {
		ids[i], wann[x.id] = x.id, x.datum
	}
	items, err := s.Items(ctx, ids, l)
	daten := make([]dto.Time, len(items))
	for i, x := range items {
		daten[i] = wann[x.ID]
	}
	return items, daten, err
}

func (s *Store) countBy(ctx context.Context, col string, kind Kind, ids []dto.ID) (map[dto.ID]int, error) {
	m := map[dto.ID]int{}
	if len(ids) == 0 {
		return m, nil
	}
	z := q(`SELECT e."`+col+`", COUNT(*) FROM "BaseItems" e WHERE ? AND e."Type" = ? GROUP BY e."`+col+`"`, s.in(`e."`+col+`"`, ids), TypeName(kind))
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var id dto.ID
		var n int
		err := r.Scan(&id, &n)
		m[id] = n
		return err
	})
	return m, err
}

// LatestAlbums liefert die zuletzt hinzugefügten Alben.
func (s *Store) LatestAlbums(ctx context.Context, f *Query, limit int, l Load) ([]*Item, error) {
	c := append([]frag{q(`e."Type" = ? AND e."IsVirtualItem" = FALSE`, TypeName(dto.BaseItemKindMusicAlbum))}, s.parental("e.", f, false)...)
	if len(f.TopParentIDs) > 0 {
		c = append(c, s.in(`e."TopParentId"`, f.TopParentIDs))
	} else {
		c = append(c, q(`e."Id" IN (SELECT an."ParentItemId" FROM "AncestorIds" an WHERE an."ItemId" IN (SELECT e."Id" FROM "BaseItems" e WHERE ?))`, join(" AND ", s.where(f))))
	}
	z := q(`SELECT e."Id" FROM "BaseItems" e WHERE ? ORDER BY e."DateCreated" DESC, e."Id" DESC LIMIT ?`, join(" AND ", c), limit)
	ids, err := s.ids(ctx, z.s, z.a...)
	if err != nil {
		return nil, err
	}
	return s.Items(ctx, ids, l)
}

// NextUpSeries liefert die Schlüssel der zuletzt gesehenen Serien, jüngste zuerst.
func (s *Store) NextUpSeries(ctx context.Context, f *Query, seit time.Time) ([]string, error) {
	c := []frag{q(`e."Type" = ?`, TypeName(dto.BaseItemKindEpisode)), q(`e."SeriesPresentationUniqueKey" IS NOT NULL`), q(`u."UserId" = ?`, f.User.ID), q(`u."ItemId" <> ?`, PlaceholderID)}
	if len(f.TopParentIDs) > 0 {
		c = append(c, s.in(`e."TopParentId"`, f.TopParentIDs))
	}
	z := q(`SELECT e."SeriesPresentationUniqueKey", MAX(u."LastPlayedDate") AS d FROM "UserData" u JOIN "BaseItems" e ON e."Id" = u."ItemId" WHERE ? GROUP BY e."SeriesPresentationUniqueKey" HAVING MAX(u."LastPlayedDate") >= ? ORDER BY d DESC`, join(" AND ", c), dto.At(seit))
	if seit.IsZero() {
		z = q(`SELECT e."SeriesPresentationUniqueKey", MAX(u."LastPlayedDate") AS d FROM "UserData" u JOIN "BaseItems" e ON e."Id" = u."ItemId" WHERE ? GROUP BY e."SeriesPresentationUniqueKey" HAVING MAX(u."LastPlayedDate") IS NOT NULL ORDER BY d DESC`, join(" AND ", c))
	}
	if f.HasLimit {
		z = q(`? LIMIT ?`, z, f.Limit)
	}
	var l []string
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var k string
		var d dto.Time
		err := r.Scan(&k, &d)
		l = append(l, k)
		return err
	})
	return l, err
}

// NextUpEntry ist das Ergebnis für eine Serie.
type NextUpEntry struct {
	LastWatched, Next         *Item
	LastRewatched, NextPlayed *Item
	Specials                  []*Item
}

// NextUp sucht je Serie die zuletzt gesehene und die nächste ungesehene Folge.
func (s *Store) NextUp(ctx context.Context, f *Query, serien []string, specials, rewatch bool, l Load) (map[string]*NextUpEntry, error) {
	erg := map[string]*NextUpEntry{}
	if len(serien) == 0 {
		return erg, nil
	}
	type folge struct {
		id              dto.ID
		staffel, nummer int
		hatStaffel      bool
		hatNummer       bool
		gesehen         bool
		virtuell        bool
	}
	gesehen := or(
		q(`EXISTS (SELECT 1 FROM "UserData" pu WHERE pu."ItemId" = e."Id" AND pu."UserId" = ? AND pu."Played" = TRUE)`, f.User.ID),
		q(`EXISTS (SELECT 1 FROM "LinkedChildren" pl JOIN "UserData" pu ON pu."ItemId" = pl."ChildId" WHERE pl."ParentId" = e."Id" AND pl."ChildType" IN (2, 3) AND pu."UserId" = ? AND pu."Played" = TRUE)`, f.User.ID))
	c := append([]frag{q(`e."Type" = ?`, TypeName(dto.BaseItemKindEpisode)), s.inStr(`e."SeriesPresentationUniqueKey"`, serien)}, s.access("e.", f)...)
	z := q(`SELECT e."Id", e."SeriesPresentationUniqueKey", e."ParentIndexNumber", e."IndexNumber", e."IsVirtualItem", CASE WHEN ? THEN TRUE ELSE FALSE END FROM "BaseItems" e WHERE ?`, gesehen, join(" AND ", c))
	folgen := map[string][]folge{}
	sonder := map[string][]dto.ID{}
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var x folge
		var k string
		var st, nr *int
		if err := r.Scan(&x.id, &k, &st, &nr, &x.virtuell, &x.gesehen); err != nil {
			return err
		}
		x.hatStaffel, x.hatNummer, x.staffel, x.nummer = st != nil, nr != nil, dto.V(st), dto.V(nr)
		if x.hatStaffel && x.staffel == 0 {
			if specials && !x.virtuell {
				sonder[k] = append(sonder[k], x.id)
			}
			return nil
		}
		folgen[k] = append(folgen[k], x)
		return nil
	}); err != nil {
		return nil, err
	}
	datum := map[string]dto.ID{}
	if rewatch {
		z := q(`SELECT e."Id", e."SeriesPresentationUniqueKey", MAX(u."LastPlayedDate") AS d FROM "UserData" u JOIN "BaseItems" b ON b."Id" = u."ItemId" JOIN "BaseItems" e ON e."Id" = COALESCE(b."PrimaryVersionId", b."Id")
			WHERE u."UserId" = ? AND u."Played" = TRUE AND (e."ParentIndexNumber" <> 0 OR e."ParentIndexNumber" IS NULL) AND ? GROUP BY e."Id", e."SeriesPresentationUniqueKey" ORDER BY d DESC`, f.User.ID, join(" AND ", c))
		if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
			var id dto.ID
			var k string
			var d dto.Time
			err := r.Scan(&id, &k, &d)
			if _, ok := datum[k]; !ok && !d.IsZero() {
				datum[k] = id
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	reihe := func(a, b folge) int {
		b2i := func(x bool) int {
			if x {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(b2i(a.hatStaffel), b2i(b.hatStaffel)), cmp.Compare(a.staffel, b.staffel), cmp.Compare(b2i(a.hatNummer), b2i(b.hatNummer)), cmp.Compare(a.nummer, b.nummer))
	}
	type ziel struct{ letzte, naechste, letzteDatum, naechsteGesehen dto.ID }
	ziele := map[string]ziel{}
	var ids []dto.ID
	for _, k := range serien {
		l := folgen[k]
		slices.SortStableFunc(l, reihe)
		nach := func(ab *folge, gesehen bool) dto.ID {
			for _, x := range l {
				if x.gesehen != gesehen || x.virtuell {
					continue
				}
				if ab != nil && ab.hatStaffel && ab.hatNummer && !(x.hatStaffel && (x.staffel > ab.staffel || x.staffel == ab.staffel && x.hatNummer && x.nummer > ab.nummer)) {
					continue
				}
				return x.id
			}
			return dto.EmptyID
		}
		var g ziel
		var letzte, letzteDatum *folge
		for i := range l {
			if l[i].gesehen {
				letzte = &l[i]
			}
			if l[i].id == datum[k] {
				letzteDatum = &l[i]
			}
		}
		if letzte != nil {
			g.letzte = letzte.id
		}
		g.naechste = nach(letzte, false)
		if letzteDatum != nil {
			g.letzteDatum, g.naechsteGesehen = letzteDatum.id, nach(letzteDatum, true)
		}
		ziele[k] = g
		ids = append(ids, g.letzte, g.naechste, g.letzteDatum, g.naechsteGesehen)
		ids = append(ids, sonder[k]...)
	}
	ids = slices.DeleteFunc(ids, dto.ID.IsEmpty)
	items, err := s.Items(ctx, ids, l)
	if err != nil {
		return nil, err
	}
	m := map[dto.ID]*Item{}
	for _, i := range items {
		m[i.ID] = i
	}
	for _, k := range serien {
		g := ziele[k]
		e := &NextUpEntry{LastWatched: m[g.letzte], Next: m[g.naechste], LastRewatched: m[g.letzteDatum], NextPlayed: m[g.naechsteGesehen]}
		for _, id := range sonder[k] {
			if i := m[id]; i != nil {
				e.Specials = append(e.Specials, i)
			}
		}
		erg[k] = e
	}
	return erg, nil
}

// PlayCount ist die Zahl gesehener und vorhandener Titel unter einem Ordner.
type PlayCount struct{ Played, Total int }

// members: Serien und Staffeln, die als eine angezeigt werden, zählen gemeinsam.
func (s *Store) members(ctx context.Context, items []*Item) (map[dto.ID][]dto.ID, []dto.ID, error) {
	m := map[dto.ID][]dto.ID{}
	key := map[string][]dto.ID{}
	var keys []string
	var alle []dto.ID
	for _, i := range items {
		m[i.ID] = []dto.ID{i.ID}
		alle = append(alle, i.ID)
		if i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason) && i.PresentationUniqueKey != "" {
			if key[i.PresentationUniqueKey] == nil {
				keys = append(keys, i.PresentationUniqueKey)
			}
			key[i.PresentationUniqueKey] = append(key[i.PresentationUniqueKey], i.ID)
		}
	}
	if len(keys) == 0 {
		return m, alle, nil
	}
	z := q(`SELECT e."PresentationUniqueKey", e."Id" FROM "BaseItems" e WHERE ? AND e."Type" IN (?, ?)`, s.inStr(`e."PresentationUniqueKey"`, keys), TypeName(dto.BaseItemKindSeries), TypeName(dto.BaseItemKindSeason))
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var k string
		var id dto.ID
		if err := r.Scan(&k, &id); err != nil {
			return err
		}
		for _, i := range key[k] {
			if !slices.Contains(m[i], id) {
				m[i] = append(m[i], id)
				alle = append(alle, id)
			}
		}
		return nil
	})
	return m, alle, err
}

// PlayCounts zählt für mehrere Ordner auf einmal gesehene und vorhandene Titel darunter.
func (s *Store) PlayCounts(ctx context.Context, u *User, items []*Item) (map[dto.ID]PlayCount, error) {
	erg := map[dto.ID]PlayCount{}
	if len(items) == 0 || u == nil {
		return erg, nil
	}
	gruppen, alle, err := s.members(ctx, items)
	if err != nil {
		return nil, err
	}
	blatt := join(" AND ", s.visibleLeaf("e.", u, false))
	var verknuepft []dto.ID
	for _, i := range items {
		if i.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist) {
			verknuepft = append(verknuepft, i.ID)
		}
	}
	je := map[dto.ID]PlayCount{}
	z := q(`SELECT a."ParentItemId", COUNT(*), SUM(CASE WHEN ? THEN 1 ELSE 0 END) FROM "AncestorIds" a JOIN "BaseItems" e ON e."Id" = a."ItemId" WHERE ? AND ? GROUP BY a."ParentItemId"`, leafPlayed("e.", u.ID), s.in(`a."ParentItemId"`, alle), blatt)
	if len(verknuepft) > 0 {
		p := s.in(`l."ParentId"`, verknuepft)
		z = q(`? UNION ALL SELECT x.p, COUNT(*), SUM(CASE WHEN ? THEN 1 ELSE 0 END) FROM (SELECT l."ParentId" AS p, l."ChildId" AS c FROM "LinkedChildren" l WHERE ?
			UNION SELECT l."ParentId", a."ItemId" FROM "LinkedChildren" l JOIN "AncestorIds" a ON a."ParentItemId" = l."ChildId" WHERE ?) x JOIN "BaseItems" e ON e."Id" = x.c WHERE ? GROUP BY x.p`, z, leafPlayed("e.", u.ID), p, p, blatt)
	}
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var id dto.ID
		var c PlayCount
		if err := r.Scan(&id, &c.Total, &c.Played); err != nil {
			return err
		}
		x := je[id]
		je[id] = PlayCount{x.Played + c.Played, x.Total + c.Total}
		return nil
	}); err != nil {
		return nil, err
	}
	for id, l := range gruppen {
		var c PlayCount
		for _, m := range l {
			c.Played += je[m].Played
			c.Total += je[m].Total
		}
		erg[id] = c
	}
	// Der Ordner der Sammlungen enthält selbst nichts Abspielbares; dort zählt, was in den Sammlungen verknüpft ist.
	for _, i := range items {
		if i.Kind != dto.BaseItemKindFolder || erg[i.ID].Total > 0 {
			continue
		}
		links := q(`SELECT l."ChildId" FROM "LinkedChildren" l JOIN "AncestorIds" a ON a."ItemId" = l."ParentId" WHERE a."ParentItemId" = ?`, i.ID)
		z := q(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN ? THEN 1 ELSE 0 END), 0) FROM "BaseItems" e WHERE e."Id" IN (? UNION SELECT a."ItemId" FROM "AncestorIds" a WHERE a."ParentItemId" IN (?)) AND ?`,
			leafPlayed("e.", u.ID), links, links, blatt)
		var c PlayCount
		if err := s.DB.QueryRow(ctx, z.s, z.a...).Scan(&c.Total, &c.Played); err != nil {
			return nil, err
		}
		erg[i.ID] = c
	}
	return erg, nil
}

// ChildCounts zählt die unmittelbaren Kinder mehrerer Ordner (bei Staffeln die Folgen, bei Sammlungen die Verknüpfungen).
func (s *Store) ChildCounts(ctx context.Context, u *User, items []*Item) (map[dto.ID]int, error) {
	erg := map[dto.ID]int{}
	if len(items) == 0 {
		return erg, nil
	}
	gruppen, alle, err := s.members(ctx, items)
	if err != nil {
		return nil, err
	}
	c := []frag{q(`e."PrimaryVersionId" IS NULL`), notOwned("e.")}
	if u != nil {
		c = s.access("e.", NewQuery(u))
		if !u.Config.DisplayMissingEpisodes {
			c = append(c, q(`e."IsVirtualItem" = FALSE`))
		}
	}
	zugang := join(" AND ", c)
	z := q(`SELECT e."ParentId", e."Id", e."PresentationUniqueKey", 0 FROM "BaseItems" e WHERE ? AND e."SeasonId" IS NULL AND ?
		UNION ALL SELECT e."SeasonId", e."Id", e."PresentationUniqueKey", 0 FROM "BaseItems" e WHERE ? AND ?
		UNION ALL SELECT l."ParentId", e."Id", e."PresentationUniqueKey", 1 FROM "LinkedChildren" l JOIN "BaseItems" e ON e."Id" = l."ChildId" WHERE ? AND ?`,
		s.in(`e."ParentId"`, alle), zugang, s.in(`e."SeasonId"`, alle), zugang, s.in(`l."ParentId"`, alle), zugang)
	kinder, links := map[dto.ID][]string{}, map[dto.ID]int{}
	if err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var p, id dto.ID
		var k string
		var link int
		if err := r.Scan(&p, &id, str{&k}, &link); err != nil {
			return err
		}
		if link == 1 {
			links[p]++
			return nil
		}
		if k == "" {
			k = id.String()
		}
		kinder[p] = append(kinder[p], k)
		return nil
	}); err != nil {
		return nil, err
	}
	for id, l := range gruppen {
		if links[id] > 0 && len(l) == 1 {
			erg[id] = links[id]
			continue
		}
		if len(l) == 1 {
			erg[id] = len(kinder[id])
			continue
		}
		m := map[string]bool{}
		for _, x := range l {
			for _, k := range kinder[x] {
				m[k] = true
			}
		}
		erg[id] = len(m)
	}
	return erg, nil
}

// PeopleQuery sucht Personen.
type PeopleQuery struct {
	Access                                               *Query // Benutzerrechte und TopParentIDs
	User                                                 *User  // für IsFavorite
	AppearsIn, ParentID                                  dto.ID
	Types, ExcludeTypes                                  []string
	NameContains, NameStartsWith, NameFrom, NameLessThan string
	IsFavorite                                           *bool
	StartIndex, Limit                                    int
}

// FindPeople liefert die Person-Einträge zur Suche.
func (s *Store) FindPeople(ctx context.Context, f PeopleQuery, l Load) ([]*Item, int, error) {
	c := []frag{q(`e."Type" = ?`, TypeName(dto.BaseItemKindPerson))}
	p := []frag{q(`p."Name" = e."Name"`)}
	if f.Access != nil {
		p = append(p, q(`EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m JOIN "BaseItems" i ON i."Id" = m."ItemId" WHERE m."PeopleId" = p."Id" AND ?)`, andOrTrue(s.access("i.", f.Access))))
	}
	if f.User != nil && f.IsFavorite != nil {
		c = append(c, boolCond(q(`e."Id" IN (SELECT fu."ItemId" FROM "UserData" fu WHERE fu."UserId" = ? AND fu."IsFavorite" = TRUE)`, f.User.ID), *f.IsFavorite))
	}
	if !f.AppearsIn.IsEmpty() {
		p = append(p, q(`EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m WHERE m."PeopleId" = p."Id" AND m."ItemId" = ?)`, f.AppearsIn))
	}
	if !f.ParentID.IsEmpty() {
		p = append(p, q(`EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m JOIN "AncestorIds" a ON a."ItemId" = m."ItemId" WHERE m."PeopleId" = p."Id" AND a."ParentItemId" = ?)`, f.ParentID))
	}
	if len(f.Types) > 0 {
		p = append(p, s.inStr(`p."PersonType"`, f.Types))
	}
	if len(f.ExcludeTypes) > 0 {
		p = append(p, s.inStr(`p."PersonType"`, f.ExcludeTypes).not())
	}
	if n := CleanValue(f.NameContains); strings.TrimSpace(n) != "" {
		c = append(c, s.contains(`e."CleanName"`, n))
	}
	if n := strings.ToLower(f.NameStartsWith); n != "" {
		c = append(c, hasPrefix(`lower(e."Name")`, n))
	}
	if n := strings.ToLower(f.NameFrom); n != "" {
		c = append(c, q(`lower(e."Name") >= ?`, n))
	}
	if n := strings.ToLower(f.NameLessThan); n != "" {
		c = append(c, q(`lower(e."Name") < ?`, n))
	}
	c = append(c, q(`EXISTS (SELECT 1 FROM "Peoples" p WHERE ?)`, join(" AND ", p)))
	bed := join(" AND ", c)
	z := q(`SELECT e."Id" FROM "BaseItems" e WHERE ? ORDER BY e."Name", e."Id"`, bed)
	if f.Limit > 0 || f.StartIndex > 0 {
		g := f.Limit
		if g <= 0 {
			g = 1 << 30
		}
		z = q(`? LIMIT ? OFFSET ?`, z, g, f.StartIndex)
	}
	ids, err := s.ids(ctx, z.s, z.a...)
	if err != nil {
		return nil, 0, err
	}
	total := f.StartIndex + len(ids)
	if f.Limit > 0 && len(ids) == f.Limit {
		if total, err = s.count(ctx, bed); err != nil {
			return nil, 0, err
		}
	}
	items, err := s.Items(ctx, ids, l)
	return items, total, err
}

func andOrTrue(l []frag) frag {
	if len(l) == 0 {
		return frag{s: "1 = 1"}
	}
	return join(" AND ", l)
}

// ItemsByNames liest Einträge einer Art nach genauem Namen (Personen, Genres …).
func (s *Store) ItemsByNames(ctx context.Context, kind Kind, namen []string, l Load) (map[string]*Item, error) {
	m := map[string]*Item{}
	if len(namen) == 0 {
		return m, nil
	}
	c := s.inStr(`e."Name"`, namen)
	items, err := s.queryItems(ctx, `WHERE e."Type" = ? AND `+c.s, append([]any{TypeName(kind)}, c.a...)...)
	if err != nil {
		return nil, err
	}
	ids := map[dto.ID]*Item{}
	for _, i := range items {
		ids[i.ID] = i
		if _, _, elsewhere := i.Remote(); m[i.Name] == nil || !elsewhere { // Eigenes geht vor
			m[i.Name] = i
		}
	}
	return m, s.fill(ctx, ids, l)
}
