package store

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Rating ist eine Altersgrenze mit Feinstufe.
type Rating struct {
	Score int
	Sub   *int
}

// Order ist ein Sortierschlüssel.
type Order struct {
	By   dto.ItemSortBy
	Desc bool
}

// Query entspricht InternalItemsQuery. Leere Felder filtern nicht.
type Query struct {
	User *User

	StartIndex, Limit int
	HasLimit          bool
	Total             bool // Gesamtzahl mitzählen
	OrderBy           []Order

	IncludeTypes, ExcludeTypes []Kind
	MediaTypes                 []dto.MediaType
	IDs, ExcludeIDs            []dto.ID
	ParentID                   dto.ID
	ParentIDs                  []dto.ID // einer von mehreren Ordnern
	AncestorIDs, TopParentIDs  []dto.ID
	DescendantOf               dto.ID
	LinkedChildAncestorIDs     []dto.ID
	OwnerIDs                   []dto.ID
	HasOwner                   *bool
	ExtraTypes                 []dto.ExtraType
	IncludeOwned               bool
	IncludeAlternates          bool
	IncludeItemsByName         bool
	AdjacentTo                 dto.ID
	ChannelIDs                 []dto.ID

	Search, Name, NameContains, NameStartsWith, NameStartsWithOrGreater, NameLessThan string
	Path, PresentationKey, SeriesPresentationKey, AncestorWithPresentationKey         string
	ExternalID, ExternalSeriesID                                                      string

	IsFolder, IsLocked, IsMovie, IsSeries, IsSports, IsNews, IsKids, IsAiring *bool
	IsPlayed, IsFavorite, IsFavoriteOrLiked, IsLiked, IsResumable             *bool
	IsVirtual, IsMissing, IsUnaired, IsSpecialSeason, HasAired                *bool
	IsHD, Is4K, Is3D, IsPlaceHolder                                           *bool
	HasSubtitles, HasOverview, HasOfficialRating, HasParentalRating           *bool
	HasSpecialFeature, HasTrailer, HasThemeSong, HasThemeVideo                *bool
	HasImdbID, HasTmdbID, HasTvdbID, HasChapterImages                         *bool
	DeadPerson, DeadStudio, DeadGenre, DeadArtist                             bool

	MinWidth, MaxWidth, MinHeight, MaxHeight                               *int
	MinCommunityRating, MinCriticRating                                    *float64
	IndexNumber, ParentIndexNumber, ParentIndexNumberNot, MinIndexNumber   *int
	AiredDuringSeason                                                      *int
	MinDateCreated, MinDateLastSaved, MinPremiereDate, MaxPremiereDate     dto.Time
	MinStartDate, MaxStartDate, MinEndDate, MaxEndDate                     dto.Time
	Years                                                                  []int
	Genres, Tags, ExcludeTags, OfficialRatings                             []string
	GenreIDs, StudioIDs, ArtistIDs, AlbumArtistIDs, ContributingArtistIDs  []dto.ID
	ExcludeArtistIDs, AlbumIDs, PersonIDs                                  []dto.ID
	Person                                                                 string
	PersonTypes                                                            []string
	ImageTypes                                                             []dto.ImageType
	VideoTypes                                                             []dto.VideoType
	SeriesStatuses                                                         []dto.SeriesStatus
	AudioLanguages, SubtitleLanguages                                      []string
	NoAudioLanguage, NoSubtitleLanguage, NoInternalSubtitle, NoExternalSub string
	AnyProvider, ExcludeProvider                                           [][2]string // Anbieter, Wert (leer = irgendeiner)

	GroupByKey      bool // Einträge mit gleichem PresentationUniqueKey zusammenfassen
	GroupBySeries   bool
	CollapseBoxSets bool
	CollapseTypes   []Kind

	MinRating, MaxRating *Rating
	BlockUnrated         []dto.UnratedItem
	BlockedTags          []string
	AllowedTags          []string
	// Eine Bedingung, die der Aufrufer schon als Baustein hat.
	extra []frag
}

// NewQuery liefert eine Abfrage mit den Beschränkungen des Benutzers (Alter, Schlagworte, ohne Freigabe).
func NewQuery(u *User) *Query {
	f := &Query{User: u, GroupByKey: true}
	if u == nil {
		return f
	}
	if m := u.Policy.MaxParentalRating; m != nil {
		f.MaxRating = &Rating{*m, u.Policy.MaxParentalSubRating}
	}
	for _, x := range u.Policy.BlockUnratedItems {
		if x != dto.UnratedItemOther {
			f.BlockUnrated = append(f.BlockUnrated, x)
		}
	}
	f.BlockedTags, f.AllowedTags = nonBlank(u.Policy.BlockedTags), nonBlank(u.Policy.AllowedTags)
	return f
}

func nonBlank(l []string) (r []string) {
	for _, t := range l {
		if strings.TrimSpace(t) != "" {
			r = append(r, t)
		}
	}
	return r
}

func (f *Query) restricted() bool {
	return len(f.AllowedTags) > 0 || len(f.BlockedTags) > 0 || f.MaxRating != nil || len(f.BlockUnrated) > 0
}

func cleanAll(l []string) []string {
	r := make([]string, len(l))
	for i, t := range l {
		r[i] = CleanValue(t)
	}
	return r
}

func typeList(k []Kind) (l []string) {
	for _, x := range k {
		if n := TypeName(x); n != "" {
			l = append(l, n)
		}
	}
	return l
}

// taggedItems sind Einträge mit einem der Schlagworte.
func (s *Store) taggedItems(tags []string) frag {
	return q(`SELECT m."ItemId" FROM "ItemValuesMap" m JOIN "ItemValues" v ON v."ItemValueId" = m."ItemValueId" WHERE v."Type" = 4 AND ?`, s.inStr(`v."CleanValue"`, cleanAll(tags)))
}

func (s *Store) tagMatch(a string, tags []string) []frag {
	t := s.taggedItems(tags)
	return []frag{
		q(a+`"Id" IN (?)`, t),
		q(`(`+a+`"SeriesId" IS NOT NULL AND `+a+`"SeriesId" IN (?))`, t),
		q(a+`"Id" IN (SELECT an."ItemId" FROM "AncestorIds" an WHERE an."ParentItemId" IN (?))`, t),
		q(`(`+a+`"TopParentId" IS NOT NULL AND `+a+`"TopParentId" IN (?))`, t),
	}
}

func ratingAtMost(a string, r *Rating) frag {
	sub := dto.V(r.Sub)
	return q(`(`+a+`"InheritedParentalRatingValue" IS NULL OR `+a+`"InheritedParentalRatingValue" < ? OR (`+a+`"InheritedParentalRatingValue" = ? AND COALESCE(`+a+`"InheritedParentalRatingSubValue", 0) <= ?))`, r.Score, r.Score, sub)
}

func ratingAtLeast(a string, r *Rating) frag {
	return q(`(`+a+`"InheritedParentalRatingValue" IS NULL OR `+a+`"InheritedParentalRatingValue" > ? OR (`+a+`"InheritedParentalRatingValue" = ? AND COALESCE(`+a+`"InheritedParentalRatingSubValue", 0) >= ?))`, r.Score, r.Score, dto.V(r.Sub))
}

// maxRating: Sammlungen sind nur sichtbar, wenn wenigstens ein Mitglied sichtbar ist.
func maxRating(a string, r *Rating) frag {
	return and(ratingAtMost(a, r), q(`(NOT EXISTS (SELECT 1 FROM "LinkedChildren" lc WHERE lc."ParentId" = `+a+`"Id" AND lc."ChildType" = 0)
		OR EXISTS (SELECT 1 FROM "LinkedChildren" lc JOIN "BaseItems" lm ON lm."Id" = lc."ChildId" WHERE lc."ParentId" = `+a+`"Id" AND lc."ChildType" = 0 AND ?))`, ratingAtMost("lm.", r)))
}

func (s *Store) unrated(a string, l []dto.UnratedItem) frag {
	t := make([]string, len(l))
	for i, x := range l {
		t[i] = string(x)
	}
	return q(`(`+a+`"InheritedParentalRatingValue" IS NOT NULL OR NOT (?))`, s.inStr(a+`"UnratedType"`, t))
}

// parental sind die Beschränkungen eines Benutzers für den Alias a (z. B. „e.“).
func (s *Store) parental(a string, f *Query, playlistOnly bool) (l []frag) {
	if f.MaxRating != nil {
		l = append(l, maxRating(a, f.MaxRating))
	}
	if len(f.BlockUnrated) > 0 {
		l = append(l, s.unrated(a, f.BlockUnrated))
	}
	return append(l, s.tagRules(a, f, playlistOnly)...)
}

func (s *Store) tagRules(a string, f *Query, playlistOnly bool) (l []frag) {
	if len(f.BlockedTags) > 0 {
		l = append(l, or(s.tagMatch(a, f.BlockedTags)...).not())
	}
	if len(f.AllowedTags) > 0 {
		m := append(s.tagMatch(a, f.AllowedTags), q(a+`"Type" = ?`, TypeName(dto.BaseItemKindPerson)))
		if playlistOnly && f.User != nil {
			m = append(m, s.contains(a+`"Data"`, `OwnerUserId":"`+f.User.ID.String()+`"`))
		}
		l = append(l, or(m...))
	}
	return l
}

// alternates blendet weitere Versionen aus, solange ihre Hauptversion in derselben Bibliothek liegt.
func alternates(a string) frag {
	return q(`(` + a + `"PrimaryVersionId" IS NULL OR NOT EXISTS (SELECT 1 FROM "BaseItems" pv WHERE pv."Id" = ` + a + `"PrimaryVersionId" AND pv."TopParentId" = ` + a + `"TopParentId"))`)
}

func notOwned(a string) frag {
	return q(`(` + a + `"OwnerId" IS NULL OR ` + a + `"ExtraType" IS NOT NULL)`)
}

// access ist ApplyAccessFiltering.
func (s *Store) access(a string, f *Query) []frag {
	l := s.topParents(a, f)
	l = append(l, s.parental(a, f, false)...)
	if !f.IncludeOwned {
		l = append(l, alternates(a), notOwned(a))
	}
	return l
}

var byNameValues = []struct {
	kind  Kind
	types []int
}{
	{dto.BaseItemKindPerson, nil},
	{dto.BaseItemKindGenre, []int{2}},
	{dto.BaseItemKindMusicGenre, []int{2}},
	{dto.BaseItemKindMusicArtist, []int{0, 1}},
	{dto.BaseItemKindStudio, []int{3}},
}

func (s *Store) topParents(a string, f *Query) []frag {
	if len(f.TopParentIDs) == 0 {
		return nil
	}
	var frei []Kind
	for _, n := range byNameValues {
		inQuery := !slices.Contains(f.ExcludeTypes, n.kind) && (len(f.IncludeTypes) == 0 || slices.Contains(f.IncludeTypes, n.kind))
		if f.IncludeItemsByName && inQuery || slices.Contains(f.IncludeTypes, n.kind) {
			frei = append(frei, n.kind)
		}
	}
	top := s.in(a+`"TopParentId"`, f.TopParentIDs)
	if len(frei) == 0 {
		return []frag{top}
	}
	l := []frag{or(s.inStr(a+`"Type"`, typeList(frei)), top)}
	if f.User == nil || !f.User.Restricted() {
		return l
	}
	// Personen, Genres usw. gehören zu keiner Bibliothek; eingeschränkte Benutzer sehen nur die ihrer Titel.
	zugang := NewQuery(f.User)
	zugang.TopParentIDs, zugang.IncludeOwned = f.TopParentIDs, true
	sichtbar := join(" AND ", s.access("ai.", zugang))
	for _, n := range byNameValues {
		if !slices.Contains(frei, n.kind) {
			continue
		}
		if n.kind == dto.BaseItemKindPerson {
			l = append(l, q(`(`+a+`"Type" <> ? OR EXISTS (SELECT 1 FROM "Peoples" p JOIN "PeopleBaseItemMap" pm ON pm."PeopleId" = p."Id" JOIN "BaseItems" ai ON ai."Id" = pm."ItemId" WHERE p."Name" = `+a+`"Name" AND ?))`, TypeName(n.kind), sichtbar))
			continue
		}
		l = append(l, q(`(`+a+`"Type" <> ? OR EXISTS (SELECT 1 FROM "ItemValues" iv JOIN "ItemValuesMap" im ON im."ItemValueId" = iv."ItemValueId" JOIN "BaseItems" ai ON ai."Id" = im."ItemId" WHERE iv."CleanValue" = `+a+`"CleanName" AND ? AND ?))`, TypeName(n.kind), inInts(`iv."Type"`, n.types), sichtbar))
	}
	return l
}

// Restricted ist HasContentRestrictions: der Benutzer sieht nicht alles.
func (u *User) Restricted() bool {
	p := u.Policy
	return !p.EnableAllFolders || p.MaxParentalRating != nil || len(p.BlockedMediaFolders) > 0 || len(p.BlockUnratedItems) > 0 || len(nonBlank(p.BlockedTags)) > 0 || len(nonBlank(p.AllowedTags)) > 0
}

// leafPlayed: gesehen ist auch, wer eine andere Version desselben Titels gesehen hat.
func leafPlayed(a string, user dto.ID) frag {
	gruppen := q(`SELECT gv."PrimaryVersionId" FROM "BaseItems" gv WHERE gv."PrimaryVersionId" IS NOT NULL AND EXISTS (SELECT 1 FROM "UserData" gu WHERE gu."UserId" = ? AND gu."Played" = TRUE AND gu."ItemId" IN (gv."Id", gv."PrimaryVersionId"))`, user)
	return or(
		q(a+`"Id" IN (SELECT pu."ItemId" FROM "UserData" pu WHERE pu."UserId" = ? AND pu."Played" = TRUE)`, user),
		q(a+`"Id" IN (?)`, gruppen),
		q(`(`+a+`"PrimaryVersionId" IS NOT NULL AND `+a+`"PrimaryVersionId" IN (?))`, gruppen))
}

func leaf(a string) frag { return q(a + `"IsFolder" = FALSE AND ` + a + `"IsVirtualItem" = FALSE`) }

// hasDescendant: der Ordner a enthält (auch über Verknüpfungen) einen Eintrag d, für den cond gilt.
func hasDescendant(a string, cond frag) frag {
	return or(
		q(`EXISTS (SELECT 1 FROM "AncestorIds" da JOIN "BaseItems" d ON d."Id" = da."ItemId" WHERE da."ParentItemId" = `+a+`"Id" AND ?)`, cond),
		q(`EXISTS (SELECT 1 FROM "LinkedChildren" dl JOIN "BaseItems" d ON d."Id" = dl."ChildId" WHERE dl."ParentId" = `+a+`"Id" AND ?)`, cond),
		q(`EXISTS (SELECT 1 FROM "LinkedChildren" dl JOIN "AncestorIds" da ON da."ParentItemId" = dl."ChildId" JOIN "BaseItems" d ON d."Id" = da."ItemId" WHERE dl."ParentId" = `+a+`"Id" AND ?)`, cond))
}

// visibleLeaf sind die Einträge, die für „gesehen“ zählen, aus Sicht des Benutzers.
func (s *Store) visibleLeaf(a string, u *User, owned bool) []frag {
	z := NewQuery(u)
	z.IncludeOwned = owned
	return append([]frag{leaf(a)}, s.access(a, z)...)
}

func (s *Store) isPlayed(a string, u *User) frag {
	offen := join(" AND ", append(s.visibleLeaf("d.", u, false), leafPlayed("d.", u.ID).not()))
	return or(
		and(q(a+`"IsFolder" = TRUE`), hasDescendant(a, offen).not()),
		and(q(a+`"IsFolder" = FALSE`), leafPlayed(a, u.ID)))
}

func (s *Store) resumable(a string, u *User, want bool) []frag {
	laufend := q(`SELECT ru."ItemId" FROM "UserData" ru WHERE ru."UserId" = ? AND ru."PlaybackPositionTicks" > 0`, u.ID)
	blatt := s.visibleLeaf("d.", u, false)
	ordner := and(
		q(a+`"IsFolder" = TRUE`),
		s.inStr(a+`"Type"`, typeList([]Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason})),
		or(
			hasDescendant(a, join(" AND ", append(s.visibleLeaf("d.", u, true), q(`d."Id" IN (?)`, laufend)))),
			and(hasDescendant(a, join(" AND ", append(slices.Clone(blatt), leafPlayed("d.", u.ID)))),
				hasDescendant(a, join(" AND ", append(slices.Clone(blatt), leafPlayed("d.", u.ID).not()))))))
	if !want {
		return []frag{or(
			and(q(a+`"IsFolder" = TRUE`), ordner.not()),
			q(`(`+a+`"IsFolder" = FALSE AND `+a+`"Id" NOT IN (SELECT COALESCE(rb."PrimaryVersionId", rb."Id") FROM "BaseItems" rb WHERE rb."Id" IN (?)))`, laufend))}
	}
	zuletzt := func(x string) frag {
		return q(`(SELECT MAX(lu."LastPlayedDate") FROM "UserData" lu WHERE lu."UserId" = ? AND lu."PlaybackPositionTicks" > 0 AND lu."ItemId" = `+x+`"Id")`, u.ID)
	}
	return []frag{
		or(ordner, q(`(`+a+`"IsFolder" = FALSE AND `+a+`"Id" IN (?))`, laufend)),
		// Von mehreren angefangenen Versionen zählt nur die zuletzt gesehene.
		or(q(a+`"IsFolder" = TRUE`),
			q(`(`+a+`"PrimaryVersionId" IS NULL AND NOT EXISTS (SELECT 1 FROM "BaseItems" gv WHERE gv."PrimaryVersionId" = `+a+`"Id"))`),
			q(`NOT EXISTS (SELECT 1 FROM "BaseItems" sv WHERE sv."Id" IN (?) AND sv."Id" <> `+a+`"Id" AND COALESCE(sv."PrimaryVersionId", sv."Id") = COALESCE(`+a+`"PrimaryVersionId", `+a+`"Id") AND (? > ? OR (? = ? AND sv."Id" < `+a+`"Id")))`,
				laufend, zuletzt("sv."), zuletzt(a), zuletzt("sv."), zuletzt(a))),
	}
}

// referenced: Einträge, die eines der benannten Dinge (Genre, Studio, Künstler) tragen; verglichen wird der bereinigte Name.
func (s *Store) referenced(types []int, ids []dto.ID) frag {
	return q(`e."Id" IN (SELECT m."ItemId" FROM "ItemValuesMap" m JOIN "ItemValues" v ON v."ItemValueId" = m."ItemValueId" WHERE ? AND v."CleanValue" IN (SELECT r."CleanName" FROM "BaseItems" r WHERE ?))`, inInts(`v."Type"`, types), s.in(`r."Id"`, ids))
}

func (s *Store) hasValue(typ int, werte []string) frag {
	return q(`e."Id" IN (SELECT m."ItemId" FROM "ItemValuesMap" m JOIN "ItemValues" v ON v."ItemValueId" = m."ItemValueId" WHERE v."Type" = ? AND ?)`, typ, s.inStr(`v."CleanValue"`, cleanAll(werte)))
}

// itemOrDescendant: cond gilt (mit Alias x) für den Eintrag selbst oder etwas darunter.
func itemOrDescendant(cond frag) frag {
	direkt := q(`SELECT x."Id" FROM "BaseItems" x WHERE ?`, cond)
	return q(`e."Id" IN (? UNION SELECT xa."ParentItemId" FROM "AncestorIds" xa WHERE xa."ItemId" IN (?) UNION SELECT xl."ParentId" FROM "LinkedChildren" xl WHERE xl."ChildId" IN (?))`, direkt, direkt, direkt)
}

// media: Einträge, deren Spuren (oder Kapitel) passen, samt Hauptversionen und Ordnern darüber (DescendantQueryHelper.GetFolderIdsMatching).
// Ordner sind dabei auch Sammlungen und Wiedergabelisten mit einem Treffer sowie das, worin sie selbst liegen.
func media(treffer frag) frag {
	mitHaupt := q(`? UNION SELECT mv."PrimaryVersionId" FROM "BaseItems" mv WHERE mv."PrimaryVersionId" IS NOT NULL AND mv."Id" IN (?)`, treffer, treffer)
	return or(
		q(`(e."IsFolder" = FALSE AND e."Id" IN (?))`, mitHaupt),
		q(`(e."IsFolder" = TRUE AND e."Id" IN (WITH mt(i) AS (?),
			mo(i) AS (SELECT DISTINCT a."ParentItemId" FROM "AncestorIds" a WHERE a."ItemId" IN (SELECT i FROM mt)),
			ml(i) AS (SELECT DISTINCT l."ParentId" FROM "LinkedChildren" l WHERE l."ChildType" IN (0, 1) AND l."ChildId" IN (SELECT i FROM mt UNION SELECT i FROM mo)),
			mx(i) AS (SELECT i FROM ml UNION SELECT l."ParentId" FROM "LinkedChildren" l WHERE l."ChildType" IN (0, 1) AND l."ChildId" IN (SELECT i FROM ml)),
			my(i) AS (SELECT i FROM mo UNION SELECT a."ParentItemId" FROM "AncestorIds" a WHERE a."ItemId" IN (SELECT i FROM mx))
			SELECT i FROM mx UNION SELECT i FROM my UNION SELECT a."ParentItemId" FROM "AncestorIds" a WHERE a."ItemId" IN (SELECT i FROM my)))`, mitHaupt))
}

func (s *Store) streamsWith(typ int, sprachen []string, external *bool) frag {
	l := []frag{q(`ms."StreamType" = ?`, typ)}
	if len(sprachen) > 0 {
		und := slices.ContainsFunc(sprachen, func(t string) bool { return strings.EqualFold(t, "und") })
		x := s.inStr(`ms."Language"`, sprachen)
		if und {
			x = or(x, q(`ms."Language" IS NULL`), q(`ms."Language" = ''`))
		}
		l = append(l, x)
	}
	if external != nil {
		l = append(l, q(`ms."IsExternal" = ?`, *external))
	}
	return q(`SELECT ms."ItemId" FROM "MediaStreamInfos" ms WHERE ?`, join(" AND ", l))
}

func (s *Store) hasExtra(cond frag) frag {
	eigner := q(`SELECT x2."OwnerId" FROM "BaseItems" x2 WHERE x2."OwnerId" IS NOT NULL AND ?`, cond)
	return q(`x."Id" IN (? UNION SELECT v2."PrimaryVersionId" FROM "BaseItems" v2 WHERE v2."PrimaryVersionId" IS NOT NULL AND v2."Id" IN (?))`, eigner, eigner)
}

func (s *Store) dataContains(a string, werte ...string) frag {
	var l []frag
	for _, w := range werte {
		l = append(l, s.contains(a+`"Data"`, w))
	}
	return or(l...)
}

func boolCond(c frag, want bool) frag {
	if want {
		return c
	}
	return c.not()
}

// where übersetzt die Abfrage in Bedingungen über e (BaseItems). Entspricht TranslateQuery.
func (s *Store) where(f *Query) []frag {
	l := []frag{q(`e."Id" <> ?`, PlaceholderID)}
	add := func(t string, w ...any) { l = append(l, q(t, w...)) }
	eq := func(col string, v *bool) {
		if v != nil {
			add(`e."`+col+`" = ?`, *v)
		}
	}
	jetzt := dto.Now()

	if f.IsHD != nil || f.Is4K != nil {
		l = append(l, resolution(f))
	}
	version := func(cond frag) frag {
		return q(`e."Id" IN (SELECT v."PrimaryVersionId" FROM "BaseItems" v WHERE v."PrimaryVersionId" IS NOT NULL AND ?)`, cond)
	}
	for _, g := range []struct {
		col  string
		wert *int
		min  bool
	}{{"Width", f.MinWidth, true}, {"Height", f.MinHeight, true}, {"Width", f.MaxWidth, false}, {"Height", f.MaxHeight, false}} {
		if g.wert == nil {
			continue
		}
		if g.min {
			l = append(l, or(q(`e."`+g.col+`" >= ?`, *g.wert), version(q(`v."`+g.col+`" >= ?`, *g.wert))))
		} else {
			l = append(l, q(`e."`+g.col+`" <= ?`, *g.wert), version(q(`v."`+g.col+`" > ?`, *g.wert)).not())
		}
	}
	eq("IsLocked", f.IsLocked)
	tags, ohne := slices.Clone(f.Tags), slices.Clone(f.ExcludeTags)
	if f.IsMovie != nil && !(*f.IsMovie && (len(f.IncludeTypes) == 0 || slices.Contains(f.IncludeTypes, dto.BaseItemKindMovie) || slices.Contains(f.IncludeTypes, dto.BaseItemKindTrailer))) {
		eq("IsMovie", f.IsMovie)
	}
	eq("IsSeries", f.IsSeries)
	for _, t := range []struct {
		v    *bool
		name string
	}{{f.IsSports, "Sports"}, {f.IsNews, "News"}, {f.IsKids, "Kids"}} {
		if t.v == nil {
			continue
		}
		if *t.v {
			tags = append(tags, t.name)
		} else {
			ohne = append(ohne, t.name)
		}
	}
	if f.Search != "" {
		rein := CleanValue(f.Search)
		// Platzhalter kommen nach dem Bereinigen nicht mehr vor, daher genügt die einfache Suche.
		l = append(l, or(s.contains(`e."CleanName"`, rein), s.like(`e."OriginalTitle"`, "%"+f.Search+"%")))
	}
	eq("IsFolder", f.IsFolder)
	if len(f.IncludeTypes) > 0 {
		l = append(l, s.inStr(`e."Type"`, typeList(f.IncludeTypes)))
	} else if t := typeList(f.ExcludeTypes); len(t) > 0 {
		l = append(l, s.inStr(`e."Type"`, t).not())
	}
	if len(f.ChannelIDs) > 0 {
		l = append(l, s.in(`e."ChannelId"`, f.ChannelIDs))
	}
	if !f.ParentID.IsEmpty() {
		add(`e."ParentId" = ?`, f.ParentID)
	}
	if len(f.ParentIDs) > 0 {
		l = append(l, s.in(`e."ParentId"`, f.ParentIDs))
	}
	if f.Path != "" {
		add(`e."Path" = ?`, s.storedPath(f.Path))
	}
	for _, t := range [][2]string{{"PresentationUniqueKey", f.PresentationKey}, {"SeriesPresentationUniqueKey", f.SeriesPresentationKey}, {"ExternalSeriesId", f.ExternalSeriesID}, {"ExternalId", f.ExternalID}} {
		if strings.TrimSpace(t[1]) != "" {
			add(`e."`+t[0]+`" = ?`, t[1])
		}
	}
	if f.MinCommunityRating != nil {
		add(`e."CommunityRating" >= ?`, *f.MinCommunityRating)
	}
	if f.MinCriticRating != nil {
		add(`e."CriticRating" >= ?`, *f.MinCriticRating)
	}
	for _, t := range []struct {
		cond string
		v    *int
	}{{`e."IndexNumber" >= ?`, f.MinIndexNumber}, {`e."IndexNumber" = ?`, f.IndexNumber}, {`e."ParentIndexNumber" = ?`, f.ParentIndexNumber}, {`(e."ParentIndexNumber" <> ? OR e."ParentIndexNumber" IS NULL)`, f.ParentIndexNumberNot}} {
		if t.v != nil {
			add(t.cond, *t.v)
		}
	}
	minEnd, maxEnd := f.MinEndDate, f.MaxEndDate
	if f.HasAired != nil {
		if *f.HasAired {
			maxEnd = jetzt
		} else {
			minEnd = jetzt
		}
	}
	for _, t := range []struct {
		cond string
		v    dto.Time
	}{{`e."DateCreated" >= ?`, f.MinDateCreated}, {`e."DateLastSaved" >= ?`, f.MinDateLastSaved}, {`e."EndDate" >= ?`, minEnd}, {`e."EndDate" <= ?`, maxEnd},
		{`e."StartDate" >= ?`, f.MinStartDate}, {`e."StartDate" <= ?`, f.MaxStartDate}, {`e."PremiereDate" >= ?`, f.MinPremiereDate}, {`e."PremiereDate" <= ?`, f.MaxPremiereDate}} {
		if !t.v.IsZero() {
			add(t.cond, t.v)
		}
	}
	if f.IsAiring != nil {
		if *f.IsAiring {
			add(`(e."StartDate" <= ? AND e."EndDate" >= ?)`, jetzt, jetzt)
		} else {
			add(`(e."StartDate" > ? OR e."EndDate" < ?)`, jetzt, jetzt)
		}
	}
	personTyp := frag{s: "1 = 1"}
	if len(f.PersonTypes) > 0 {
		personTyp = s.inStr(`p."PersonType"`, f.PersonTypes)
	}
	if len(f.PersonIDs) > 0 {
		add(`e."Id" IN (SELECT m."ItemId" FROM "PeopleBaseItemMap" m JOIN "Peoples" p ON p."Id" = m."PeopleId" WHERE p."Name" IN (SELECT b."Name" FROM "BaseItems" b WHERE ?) AND ?)`, s.in(`b."Id"`, f.PersonIDs), personTyp)
	}
	if strings.TrimSpace(f.Person) != "" {
		add(`e."Id" IN (SELECT m."ItemId" FROM "PeopleBaseItemMap" m JOIN "Peoples" p ON p."Id" = m."PeopleId" WHERE p."Name" = ? AND ?)`, f.Person, personTyp)
	}
	if strings.TrimSpace(f.Name) != "" {
		add(`e."CleanName" = ?`, CleanValue(f.Name))
	}
	if n := f.NameContains; strings.TrimSpace(n) != "" {
		if strings.ContainsAny(n, "%_[]^") {
			l = append(l, or(s.like(`e."CleanName"`, likeText(n)), s.like(`e."OriginalTitle"`, likeText(n))))
		} else {
			l = append(l, or(s.contains(`e."CleanName"`, n), s.like(`e."OriginalTitle"`, "%"+n+"%")))
		}
	}
	if !f.CollapseBoxSets {
		l = append(l, nameFilters(f)...)
	}
	if len(f.ImageTypes) > 0 {
		var t []int
		for _, x := range f.ImageTypes {
			t = append(t, slices.Index(imageTypes, string(x)))
		}
		add(`EXISTS (SELECT 1 FROM "BaseItemImageInfos" im WHERE im."ItemId" = e."Id" AND ?)`, inInts(`im."ImageType"`, t))
	}
	if u := f.User; u != nil {
		if f.IsLiked != nil {
			l = append(l, boolCond(q(`e."Id" IN (SELECT lu."ItemId" FROM "UserData" lu WHERE lu."UserId" = ? AND lu."Rating" >= 6.5)`, u.ID), *f.IsLiked))
		}
		for _, v := range []*bool{f.IsFavoriteOrLiked, f.IsFavorite} {
			if v != nil {
				l = append(l, boolCond(q(`e."Id" IN (SELECT fu."ItemId" FROM "UserData" fu WHERE fu."UserId" = ? AND fu."IsFavorite" = TRUE)`, u.ID), *v))
			}
		}
		if f.IsPlayed != nil {
			l = append(l, boolCond(s.isPlayed("e.", u), *f.IsPlayed))
		}
		if f.IsResumable != nil {
			l = append(l, s.resumable("e.", u, *f.IsResumable)...)
		}
	}
	if len(f.ArtistIDs) > 0 {
		l = append(l, s.referenced([]int{0, 1}, f.ArtistIDs))
	}
	if len(f.AlbumArtistIDs) > 0 {
		l = append(l, s.referenced([]int{1}, f.AlbumArtistIDs))
	}
	if len(f.ContributingArtistIDs) > 0 {
		l = append(l, s.referenced([]int{0}, f.ContributingArtistIDs), s.referenced([]int{1}, f.ContributingArtistIDs).not())
	}
	if len(f.AlbumIDs) > 0 {
		l = append(l, s.in(`e."ParentId"`, f.AlbumIDs))
	}
	if len(f.ExcludeArtistIDs) > 0 {
		l = append(l, s.referenced([]int{0, 1}, f.ExcludeArtistIDs).not())
	}
	if len(f.GenreIDs) > 0 {
		l = append(l, s.referenced([]int{2}, f.GenreIDs))
	}
	if len(f.Genres) > 0 {
		l = append(l, s.hasValue(2, f.Genres))
	}
	if len(tags) > 0 {
		l = append(l, s.hasValue(4, tags))
	}
	if len(ohne) > 0 {
		l = append(l, s.hasValue(4, ohne).not())
	}
	if len(f.StudioIDs) > 0 {
		l = append(l, s.referenced([]int{3}, f.StudioIDs))
	}
	if len(f.OfficialRatings) > 0 {
		l = append(l, itemOrDescendant(s.inStr(`x."OfficialRating"`, f.OfficialRatings)))
	}
	// Altersgrenzen
	hat := dto.V(f.HasParentalRating)
	if f.MinRating != nil {
		l = append(l, ratingAtLeast("e.", f.MinRating))
	}
	if f.MaxRating != nil {
		l = append(l, maxRating("e.", f.MaxRating))
	}
	if !hat && len(f.BlockUnrated) > 0 {
		l = append(l, s.unrated("e.", f.BlockUnrated))
	} else if f.HasParentalRating != nil && !hat && f.MinRating == nil && f.MaxRating == nil {
		add(`e."InheritedParentalRatingValue" IS NULL`)
	}
	if f.HasOfficialRating != nil {
		l = append(l, boolCond(itemOrDescendant(q(`x."OfficialRating" IS NOT NULL AND x."OfficialRating" <> ''`)), *f.HasOfficialRating))
	}
	if f.HasOverview != nil {
		l = append(l, boolCond(q(`(e."Overview" IS NOT NULL AND e."Overview" <> '')`), *f.HasOverview))
	}
	if f.HasOwner != nil {
		l = append(l, boolCond(q(`e."OwnerId" IS NOT NULL`), *f.HasOwner))
	} else if len(f.OwnerIDs) == 0 && len(f.ExtraTypes) == 0 && !f.IncludeOwned {
		l = append(l, notOwned("e."))
		if !dto.V(f.IsResumable) && !f.IncludeAlternates {
			l = append(l, alternates("e."))
		}
	}
	if len(f.OwnerIDs) > 0 {
		l = append(l, s.in(`e."OwnerId"`, f.OwnerIDs))
	}
	if len(f.ExtraTypes) > 0 {
		var t []int
		for _, x := range f.ExtraTypes {
			t = append(t, slices.Index(extraTypes, string(x)))
		}
		l = append(l, inInts(`e."ExtraType"`, t))
	}
	for _, t := range []struct {
		sprache  string
		typ      int
		external *bool
	}{{f.NoAudioLanguage, 0, nil}, {f.NoInternalSubtitle, 2, dto.P(false)}, {f.NoExternalSub, 2, dto.P(true)}, {f.NoSubtitleLanguage, 2, nil}} {
		if strings.TrimSpace(t.sprache) != "" {
			l = append(l, media(s.streamsWith(t.typ, []string{t.sprache}, t.external)).not())
		}
	}
	if f.HasSubtitles != nil {
		l = append(l, boolCond(media(s.streamsWith(2, nil, nil)), *f.HasSubtitles))
	}
	if len(f.SubtitleLanguages) > 0 {
		l = append(l, media(s.streamsWith(2, f.SubtitleLanguages, nil)))
	}
	if len(f.AudioLanguages) > 0 {
		l = append(l, media(s.streamsWith(0, f.AudioLanguages, nil)))
	}
	if f.HasChapterImages != nil {
		l = append(l, boolCond(media(q(`SELECT ch."ItemId" FROM "Chapters" ch WHERE ch."ImagePath" IS NOT NULL`)), *f.HasChapterImages))
	}
	tot := func(types string) {
		add(`NOT EXISTS (SELECT 1 FROM "ItemValues" dv WHERE dv."Type" IN (` + types + `) AND dv."Value" = e."Name")`)
	}
	if f.DeadArtist {
		tot("0, 1")
	}
	if f.DeadStudio {
		tot("3")
	}
	if f.DeadGenre {
		tot("2")
	}
	if f.DeadPerson {
		add(`NOT EXISTS (SELECT 1 FROM "Peoples" dp WHERE dp."Name" = e."Name")`)
	}
	if len(f.Years) > 0 {
		l = append(l, inInts(`e."ProductionYear"`, f.Years))
	}
	if f.IsVirtual != nil {
		eq("IsVirtualItem", f.IsVirtual)
	} else if dto.V(f.IsResumable) {
		add(`e."IsVirtualItem" = FALSE`)
	} else {
		eq("IsVirtualItem", f.IsMissing)
	}
	if f.IsSpecialSeason != nil {
		if *f.IsSpecialSeason {
			add(`e."IndexNumber" = 0`)
		} else {
			add(`(e."IndexNumber" <> 0 OR e."IndexNumber" IS NULL)`)
		}
	}
	if f.IsUnaired != nil {
		if *f.IsUnaired {
			add(`e."PremiereDate" >= ?`, jetzt)
		} else {
			add(`e."PremiereDate" < ?`, jetzt)
		}
	}
	if len(f.MediaTypes) > 0 {
		var t []string
		for _, x := range f.MediaTypes {
			t = append(t, string(x))
		}
		l = append(l, s.inStr(`e."MediaType"`, t))
	}
	if len(f.IDs) > 0 {
		l = append(l, s.in(`e."Id"`, f.IDs))
	}
	if len(f.ExcludeIDs) > 0 {
		l = append(l, s.in(`e."Id"`, f.ExcludeIDs).not())
	}
	if len(f.ExcludeProvider) > 0 {
		l = append(l, providerMatch(f.ExcludeProvider).not())
	}
	if len(f.AnyProvider) > 0 {
		l = append(l, providerMatch(f.AnyProvider))
	}
	for _, t := range []struct {
		v    *bool
		name string
	}{{f.HasImdbID, "imdb"}, {f.HasTmdbID, "tmdb"}, {f.HasTvdbID, "tvdb"}} {
		if t.v != nil {
			l = append(l, boolCond(q(`EXISTS (SELECT 1 FROM "BaseItemProviders" bp WHERE bp."ItemId" = e."Id" AND lower(bp."ProviderId") = ?)`, t.name), *t.v))
		}
	}
	l = append(l, s.topParents("e.", f)...)
	if len(f.AncestorIDs) > 0 {
		add(`e."Id" IN (SELECT an."ItemId" FROM "AncestorIds" an WHERE ?)`, s.in(`an."ParentItemId"`, f.AncestorIDs))
	}
	if !f.DescendantOf.IsEmpty() {
		l = append(l, or(
			q(`e."Id" IN (SELECT an."ItemId" FROM "AncestorIds" an WHERE an."ParentItemId" = ?)`, f.DescendantOf),
			q(`e."Id" IN (SELECT lk."ChildId" FROM "LinkedChildren" lk WHERE lk."ParentId" = ?)`, f.DescendantOf),
			q(`e."Id" IN (SELECT an."ItemId" FROM "AncestorIds" an JOIN "LinkedChildren" lk ON lk."ChildId" = an."ParentItemId" WHERE lk."ParentId" = ?)`, f.DescendantOf)))
	}
	if len(f.LinkedChildAncestorIDs) > 0 {
		add(`e."Id" IN (SELECT lk."ParentId" FROM "LinkedChildren" lk JOIN "AncestorIds" an ON an."ItemId" = lk."ChildId" WHERE ?)`, s.in(`an."ParentItemId"`, f.LinkedChildAncestorIDs))
	}
	if f.AncestorWithPresentationKey != "" {
		add(`e."Id" IN (SELECT an."ItemId" FROM "AncestorIds" an JOIN "BaseItems" ap ON ap."Id" = an."ParentItemId" WHERE ap."PresentationUniqueKey" = ?)`, f.AncestorWithPresentationKey)
	}
	l = append(l, s.tagRules("e.", f, len(f.IncludeTypes) == 1 && f.IncludeTypes[0] == dto.BaseItemKindPlaylist)...)
	if len(f.SeriesStatuses) > 0 {
		var t []string
		for _, x := range f.SeriesStatuses {
			t = append(t, `"Status":"`+string(x)+`"`)
		}
		l = append(l, s.dataContains("e.", t...))
	}
	if len(f.VideoTypes) > 0 {
		var t []string
		for _, x := range f.VideoTypes {
			t = append(t, `"VideoType":"`+string(x)+`"`, `"IsoType":"`+string(x)+`"`)
		}
		l = append(l, itemOrDescendant(s.dataContains("x.", t...)))
	}
	if f.Is3D != nil {
		l = append(l, boolCond(itemOrDescendant(s.dataContains("x.", "Video3DFormat")), *f.Is3D))
	}
	if f.IsPlaceHolder != nil {
		l = append(l, boolCond(itemOrDescendant(s.dataContains("x.", `IsPlaceHolder":true`)), *f.IsPlaceHolder))
	}
	for _, t := range []struct {
		v    *bool
		cond string
	}{{f.HasSpecialFeature, `x2."ExtraType" IS NOT NULL AND x2."ExtraType" NOT IN (0, 2, 8, 9)`}, {f.HasTrailer, `x2."ExtraType" = 2`}, {f.HasThemeSong, `x2."ExtraType" = 8`}, {f.HasThemeVideo, `x2."ExtraType" = 9`}} {
		if t.v != nil {
			l = append(l, boolCond(itemOrDescendant(s.hasExtra(frag{s: t.cond})), *t.v))
		}
	}
	if n := f.AiredDuringSeason; n != nil {
		if *n < 1 {
			add(`e."ParentIndexNumber" = ?`, *n)
		} else {
			nr := strconv.Itoa(*n)
			var t []string
			for _, k := range []string{`"AirsAfterSeasonNumber":`, `"AirsBeforeSeasonNumber":`} {
				t = append(t, k+nr+`,`, k+nr+`}`)
			}
			l = append(l, or(q(`e."ParentIndexNumber" = ?`, *n), s.dataContains("e.", t...)))
		}
	}
	return append(l, f.extra...)
}

func nameFilters(f *Query) (l []frag) {
	n := `lower(e."SortName")`
	if t := strings.ToLower(f.NameStartsWith); strings.TrimSpace(t) != "" {
		l = append(l, hasPrefix(n, t))
	}
	if t := strings.ToLower(f.NameStartsWithOrGreater); strings.TrimSpace(t) != "" {
		l = append(l, q(n+` >= ?`, t))
	}
	if t := strings.ToLower(f.NameLessThan); strings.TrimSpace(t) != "" {
		l = append(l, q(n+` < ?`, t))
	}
	return l
}

func providerMatch(l [][2]string) frag {
	var c []frag
	for _, p := range l {
		if p[1] == "" {
			c = append(c, q(`lower(bp."ProviderId") = ?`, strings.ToLower(p[0])))
		} else {
			c = append(c, q(`(bp."ProviderValue" = ? AND lower(bp."ProviderId") = ?)`, p[1], strings.ToLower(p[0])))
		}
	}
	return q(`EXISTS (SELECT 1 FROM "BaseItemProviders" bp WHERE bp."ItemId" = e."Id" AND ?)`, or(c...))
}

func resolution(f *Query) frag {
	const hd, uhdW, uhdH = "1200", "3800", "2100"
	version := func(a, cond string) string {
		return a + `"Id" IN (SELECT v."PrimaryVersionId" FROM "BaseItems" v WHERE v."PrimaryVersionId" IS NOT NULL AND ` + cond + `)`
	}
	cond := func(a string) string {
		ist4K := `(` + a + `"Width" >= ` + uhdW + ` OR ` + a + `"Height" >= ` + uhdH + `)`
		v4K := version(a, `(v."Width" >= `+uhdW+` OR v."Height" >= `+uhdH+`)`)
		vHD := version(a, `v."Width" >= `+hd)
		var l []string
		if f.IsHD != nil && !*f.IsHD {
			l = append(l, `(((`+a+`"Width" > 0 AND `+a+`"Width" < `+hd+`) OR `+version(a, `v."Width" > 0 AND v."Width" < `+hd)+`) AND NOT `+vHD+` AND NOT `+v4K+`)`)
		}
		if dto.V(f.IsHD) {
			l = append(l, `((`+a+`"Width" >= `+hd+` OR `+vHD+`) AND NOT `+ist4K+` AND NOT `+v4K+`)`)
		}
		if dto.V(f.Is4K) {
			l = append(l, `(`+ist4K+` OR `+v4K+`)`)
		}
		if len(l) == 0 {
			return "1 = 0"
		}
		return "(" + strings.Join(l, " OR ") + ")"
	}
	return frag{s: `((e."IsFolder" = FALSE AND ` + cond("e.") + `) OR (e."IsFolder" = TRUE AND (EXISTS (SELECT 1 FROM "AncestorIds" ra JOIN "BaseItems" rx ON rx."Id" = ra."ItemId" WHERE ra."ParentItemId" = e."Id" AND ` + cond("rx.") +
		`) OR EXISTS (SELECT 1 FROM "LinkedChildren" rl JOIN "BaseItems" rx ON rx."Id" = rl."ChildId" WHERE rl."ParentId" = e."Id" AND ` + cond("rx.") + `))))`}
}

func (f *Query) groups() bool {
	if !f.GroupByKey || dto.V(f.IsResumable) || f.GroupBySeries || strings.TrimSpace(f.PresentationKey) != "" || f.User == nil {
		return false
	}
	if len(f.IncludeTypes) == 0 {
		return true
	}
	return slices.ContainsFunc(f.IncludeTypes, func(k Kind) bool {
		return slices.Contains([]Kind{dto.BaseItemKindEpisode, dto.BaseItemKindVideo, dto.BaseItemKindMovie, dto.BaseItemKindMusicVideo, dto.BaseItemKindSeries, dto.BaseItemKindSeason}, k)
	})
}

// filter ist die fertige Bedingung samt Zusammenfassen und Zusammenklappen von Sammlungen.
func (s *Store) filter(f *Query) frag {
	c := join(" AND ", s.where(f))
	grp := func(key, id string) frag {
		return q(`e."Id" IN (SELECT `+id+` FROM "BaseItems" e WHERE ? GROUP BY `+key+`)`, c)
	}
	switch {
	case f.groups():
		c = grp(`e."PresentationUniqueKey"`, `COALESCE(`+s.minID(`CASE WHEN e."PrimaryVersionId" IS NULL THEN e."Id" END`)+`, `+s.minID(`e."Id"`)+`)`)
	case f.GroupBySeries:
		c = grp(`e."SeriesPresentationUniqueKey"`, s.minID(`e."Id"`))
	}
	if !f.CollapseBoxSets {
		return c
	}
	box := TypeName(dto.BaseItemKindBoxSet)
	jetzt := q(`SELECT e."Id" FROM "BaseItems" e WHERE ?`, c)
	klappbar, rest := frag{s: "1 = 1"}, q(`c."Type" = ? AND 1 = 0`, box)
	if len(f.CollapseTypes) > 0 {
		klappbar = s.inStr(`c."Type"`, typeList(f.CollapseTypes))
		rest = klappbar.not()
	}
	link := q(`FROM "LinkedChildren" lc JOIN "BaseItems" bs ON bs."Id" = lc."ParentId" WHERE lc."ChildType" = 0 AND bs."Type" = ?`, box)
	l := []frag{q(`(e."Id" IN (SELECT c."Id" FROM "BaseItems" c WHERE c."Id" IN (?) AND (? OR (? AND c."Type" <> ? AND NOT EXISTS (SELECT 1 ? AND lc."ChildId" = c."Id"))))
		OR e."Id" IN (SELECT lc."ParentId" ? AND EXISTS (SELECT 1 FROM "BaseItems" c WHERE c."Id" = lc."ChildId" AND ? AND c."Id" IN (?))))`,
		jetzt, rest, klappbar, box, link, link, klappbar, jetzt)}
	return join(" AND ", append(l, nameFilters(f)...))
}

// order liefert Verknüpfungen und ORDER BY.
func (s *Store) order(f *Query) (joins, by frag) {
	var l []frag
	var js []frag
	dir := func(x frag, desc bool) {
		r := " ASC"
		if desc {
			r = " DESC"
		}
		if s.pg() { // SQLite sortiert NULL von sich aus so
			if desc {
				r += " NULLS LAST"
			} else {
				r += " NULLS FIRST"
			}
		}
		l = append(l, frag{x.s + r, x.a})
	}
	var ord []Order
	for _, o := range f.OrderBy {
		if o.By != dto.ItemSortByDefault && o.By != "" {
			ord = append(ord, o)
		}
	}
	if f.Search != "" {
		rein := strings.ToLower(RemoveDiacritics(f.Search))
		alt := strings.ToLower(f.Search)
		dir(q(`CASE WHEN e."CleanName" = ? OR lower(e."OriginalTitle") = ? THEN 0 WHEN ? OR ? THEN 1 WHEN ? OR ? THEN 2 ELSE 3 END`, rein, alt,
			hasPrefix(`e."CleanName"`, rein+" "), hasPrefix(`lower(e."OriginalTitle")`, alt+" "), hasPrefix(`e."CleanName"`, rein), hasPrefix(`lower(e."OriginalTitle")`, alt)), false)
	} else if n := slices.IndexFunc(ord, func(o Order) bool { return o.By == dto.ItemSortBySeriesDatePlayed }); n >= 0 {
		wer := frag{s: "1 = 1"}
		if f.User != nil {
			wer = q(`su."UserId" = ?`, f.User.ID)
		}
		js = append(js, q(` LEFT JOIN (SELECT sb."SeriesPresentationUniqueKey" AS k, MAX(su."LastPlayedDate") AS d FROM "UserData" su JOIN "BaseItems" sb ON sb."Id" = su."ItemId" WHERE su."Played" = TRUE AND sb."SeriesPresentationUniqueKey" IS NOT NULL AND ? GROUP BY sb."SeriesPresentationUniqueKey") sp ON sp.k = e."PresentationUniqueKey"`, wer))
		dir(q(`sp.d`), ord[n].Desc)
		dir(q(`e."SortName"`), false)
		return join("", js), join(", ", append(l, q(`e."Id"`)))
	}
	name := false
	for n, o := range ord {
		x, jn := s.orderBy(o.By, f, n)
		if jn.s != "" {
			js = append(js, jn)
		}
		dir(x, o.Desc)
		if o.By == dto.ItemSortBySortName || o.By == dto.ItemSortByName {
			name = true
		}
		if n == 0 && o.By == dto.ItemSortBySortName {
			dir(q(`e."Name"`), o.Desc)
		}
	}
	if len(ord) == 0 && f.Search == "" || f.Search == "" && !name {
		dir(q(`e."SortName"`), false)
	}
	return join("", js), join(", ", append(l, q(`e."Id"`)))
}

func (s *Store) orderBy(by dto.ItemSortBy, f *Query, n int) (x, joins frag) {
	col := func(c string) (frag, frag) { return frag{s: `e."` + c + `"`}, frag{} }
	uid := dto.EmptyID
	if f.User != nil {
		uid = f.User.ID
	}
	ud := func(c string) (frag, frag) {
		return q(`COALESCE((SELECT uo."`+c+`" FROM "UserData" uo WHERE uo."ItemId" = e."Id" AND uo."UserId" = ? ORDER BY uo."CustomDataKey" LIMIT 1), ?)`, uid, frag{s: map[string]string{"PlayCount": "0"}[c] + map[string]string{"IsFavorite": "FALSE"}[c]}), frag{}
	}
	val := func(t int) (frag, frag) {
		return q(`(SELECT MIN(ov."CleanValue") FROM "ItemValuesMap" om JOIN "ItemValues" ov ON ov."ItemValueId" = om."ItemValueId" WHERE om."ItemId" = e."Id" AND ov."Type" = ?)`, t), frag{}
	}
	switch by {
	case dto.ItemSortByRuntime:
		return col("RunTimeTicks")
	case dto.ItemSortByRandom:
		return frag{s: "RANDOM()"}, frag{}
	case dto.ItemSortByPlayCount:
		return ud("PlayCount")
	case dto.ItemSortByIsFavoriteOrLiked:
		return ud("IsFavorite")
	case dto.ItemSortByIsFolder:
		return col("IsFolder")
	case dto.ItemSortByIsPlayed, dto.ItemSortByIsUnplayed:
		if f.User == nil {
			return col("SortName")
		}
		return q(`CASE WHEN ? THEN 1 ELSE 0 END`, boolCond(s.isPlayed("e.", f.User), by == dto.ItemSortByIsPlayed)), frag{}
	case dto.ItemSortByDatePlayed:
		wer := frag{s: "1 = 1"}
		if f.User != nil {
			wer = q(`du."UserId" = ?`, uid)
		}
		a := "dp" + strconv.Itoa(n)
		return frag{s: a + ".d"}, q(` LEFT JOIN (SELECT x.k AS k, MAX(x.d) AS d FROM (SELECT du."ItemId" AS k, du."LastPlayedDate" AS d FROM "UserData" du WHERE ?
			UNION ALL SELECT db."PrimaryVersionId", du."LastPlayedDate" FROM "UserData" du JOIN "BaseItems" db ON db."Id" = du."ItemId" WHERE db."PrimaryVersionId" IS NOT NULL AND ?) x GROUP BY x.k) `+a+` ON `+a+`.k = e."Id"`, wer, wer)
	case dto.ItemSortByDateLastContentAdded:
		return col("DateLastMediaAdded")
	case dto.ItemSortByArtist:
		return val(0)
	case dto.ItemSortByAlbumArtist:
		return val(1)
	case dto.ItemSortByStudio:
		return val(3)
	case dto.ItemSortByOfficialRating:
		return col("InheritedParentalRatingValue")
	case dto.ItemSortBySeriesSortName:
		return col("SeriesName")
	case dto.ItemSortByPremiereDate:
		if s.pg() {
			return frag{s: `COALESCE(e."PremiereDate", make_timestamptz(CAST(e."ProductionYear" AS int), 1, 1, 0, 0, 0, 'UTC'))`}, frag{}
		}
		return frag{s: `COALESCE(e."PremiereDate", printf('%04d-01-01 00:00:00', e."ProductionYear"))`}, frag{}
	case dto.ItemSortByName:
		return col("CleanName")
	case dto.ItemSortByVideoBitRate:
		return col("TotalBitrate")
	case dto.ItemSortByAlbum, dto.ItemSortByDateCreated, dto.ItemSortByStartDate, dto.ItemSortByCommunityRating, dto.ItemSortByProductionYear,
		dto.ItemSortByCriticRating, dto.ItemSortByParentIndexNumber, dto.ItemSortByIndexNumber:
		return col(string(by))
	}
	return col("SortName")
}

// QueryIDs liefert die IDs einer Seite in der gewünschten Reihenfolge und (mit Total) die Gesamtzahl.
func (s *Store) QueryIDs(ctx context.Context, f *Query) ([]dto.ID, int, error) {
	c := s.filter(f)
	joins, by := s.order(f)
	voll := q(`SELECT e."Id" FROM "BaseItems" e? WHERE ? ORDER BY ?`, joins, c, by)
	if !f.AdjacentTo.IsEmpty() {
		ids, err := s.ids(ctx, voll.s, voll.a...)
		n := slices.Index(ids, f.AdjacentTo)
		if err != nil || n < 0 {
			return nil, 0, err
		}
		ids = ids[max(n-1, 0):min(n+2, len(ids))]
		return ids, len(ids), nil
	}
	seite := voll
	if f.HasLimit || f.StartIndex > 0 {
		grenze := int64(1) << 60
		if f.HasLimit {
			grenze = int64(max(0, f.Limit))
		}
		seite = q(`? LIMIT ? OFFSET ?`, voll, grenze, max(0, f.StartIndex))
	}
	if f.Total && f.HasLimit {
		return s.idsAndTotal(ctx, c, joins, by, f.StartIndex, f.Limit)
	}
	ids, err := s.ids(ctx, seite.s, seite.a...)
	if err != nil {
		return nil, 0, err
	}
	total := f.StartIndex + len(ids)
	if f.Total && f.StartIndex > 0 && len(ids) == 0 {
		if total, err = s.count(ctx, c); err != nil {
			return nil, 0, err
		}
	}
	return ids, total, nil
}

// idsAndTotal liefert eine Seite samt Gesamtzahl, ohne die Bedingung zweimal auszuwerten.
func (s *Store) idsAndTotal(ctx context.Context, c, joins, by frag, start, limit int) (ids []dto.ID, total int, err error) {
	start = max(0, start)
	if limit > 0 {
		z := q(`WITH t AS MATERIALIZED (SELECT e."Id" FROM "BaseItems" e WHERE ?) SELECT e."Id", (SELECT COUNT(*) FROM t) FROM t JOIN "BaseItems" e ON e."Id" = t."Id"? ORDER BY ? LIMIT ? OFFSET ?`, c, joins, by, limit, start)
		if err = s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
			var id dto.ID
			err := r.Scan(&id, &total)
			ids = append(ids, id)
			return err
		}); err != nil || len(ids) > 0 {
			return ids, total, err
		}
	}
	if limit <= 0 || start > 0 {
		total, err = s.count(ctx, c)
	}
	return ids, total, err
}

func (s *Store) count(ctx context.Context, c frag) (n int, err error) {
	z := q(`SELECT COUNT(*) FROM "BaseItems" e WHERE ?`, c)
	err = s.DB.QueryRow(ctx, z.s, z.a...).Scan(&n)
	return n, err
}

// Find liefert die Einträge einer Seite und die Gesamtzahl.
func (s *Store) Find(ctx context.Context, f *Query, l Load) ([]*Item, int, error) {
	ids, total, err := s.QueryIDs(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.Items(ctx, ids, l)
	return items, total, err
}

// Count zählt die Treffer (ohne Zusammenfassen, wie das Original).
func (s *Store) Count(ctx context.Context, f *Query) (int, error) {
	return s.count(ctx, join(" AND ", s.where(f)))
}

// Counts zählt die Treffer je Art.
func (s *Store) Counts(ctx context.Context, f *Query) (dto.ItemCounts, error) {
	z := q(`SELECT e."Type", COUNT(*) FROM "BaseItems" e WHERE ? GROUP BY e."Type"`, join(" AND ", s.where(f)))
	var c dto.ItemCounts
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var t string
		var n int
		err := r.Scan(&t, &n)
		addCount(&c, KindOf(t), n)
		c.ItemCount += n
		return err
	})
	return c, err
}

func addCount(c *dto.ItemCounts, k Kind, n int) {
	switch k {
	case dto.BaseItemKindMusicAlbum:
		c.AlbumCount += n
	case dto.BaseItemKindMusicArtist:
		c.ArtistCount += n
	case dto.BaseItemKindEpisode:
		c.EpisodeCount += n
	case dto.BaseItemKindMovie:
		c.MovieCount += n
	case dto.BaseItemKindMusicVideo:
		c.MusicVideoCount += n
	case dto.BaseItemKindLiveTvProgram:
		c.ProgramCount += n
	case dto.BaseItemKindSeries:
		c.SeriesCount += n
	case dto.BaseItemKindAudio:
		c.SongCount += n
	case dto.BaseItemKindTrailer:
		c.TrailerCount += n
	case dto.BaseItemKindBoxSet:
		c.BoxSetCount += n
	case dto.BaseItemKindBook:
		c.BookCount += n
	}
}

func sumCounts(c dto.ItemCounts) int {
	return c.AlbumCount + c.ArtistCount + c.EpisodeCount + c.MovieCount + c.MusicVideoCount + c.ProgramCount + c.SeriesCount + c.SongCount + c.TrailerCount + c.BoxSetCount + c.BookCount
}

const day = 24 * time.Hour

// Equal vergleicht zwei Abfragen; leere und fehlende Listen gelten als gleich.
func (f *Query) Equal(g *Query) bool {
	a, b := reflect.ValueOf(*f), reflect.ValueOf(*g)
	for n := range a.NumField() {
		x, y := a.Field(n), b.Field(n)
		if x.Kind() == reflect.Slice && x.Len() == 0 && y.Len() == 0 || !a.Type().Field(n).IsExported() || a.Type().Field(n).Name == "User" {
			continue
		}
		if !reflect.DeepEqual(x.Interface(), y.Interface()) {
			return false
		}
	}
	return true
}
