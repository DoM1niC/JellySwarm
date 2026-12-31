package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Scored ist ein Treffer mit Wertung.
type Scored struct {
	ID    dto.ID
	Score int
}

// Search sucht Titel nach Namen, beste Treffer zuerst (SqlSearchProvider). f enthält Arten, Medientypen und die Rechte des Benutzers.
func (s *Store) Search(ctx context.Context, f *Query, text string, parent dto.ID, limit int) ([]Scored, error) {
	roh := RemoveDiacritics(strings.TrimSpace(text))
	rein := CleanValue(roh)
	if rein == "" {
		return nil, nil
	}
	treffer := []frag{s.contains(`e."CleanName"`, rein), s.contains(`lower(e."OriginalTitle")`, strings.ToLower(roh))}
	if n := DefaultSortRules.Clean(roh); strings.TrimSpace(n) != "" {
		treffer = append(treffer, s.contains(`e."SortName"`, n))
	}
	l := []frag{q(`e."Id" <> ?`, PlaceholderID), q(`e."IsVirtualItem" = FALSE`), or(treffer...)}
	if len(f.IncludeTypes) > 0 {
		l = append(l, s.inStr(`e."Type"`, typeList(f.IncludeTypes)))
	} else if t := typeList(f.ExcludeTypes); len(t) > 0 {
		l = append(l, s.inStr(`e."Type"`, t).not())
	}
	if len(f.MediaTypes) > 0 {
		var t []string
		for _, m := range f.MediaTypes {
			t = append(t, string(m))
		}
		l = append(l, s.inStr(`e."MediaType"`, t))
	}
	if !parent.IsEmpty() {
		l = append(l, q(`(e."ParentId" = ? OR EXISTS (SELECT 1 FROM "AncestorIds" a WHERE a."ItemId" = e."Id" AND a."ParentItemId" = ?))`, parent, parent))
	}
	if f.User != nil {
		l = append(l, s.access("e.", f)...)
	}
	wert := q(`CASE WHEN e."CleanName" = ? THEN 100 WHEN ? THEN 80 WHEN ? THEN 75 ELSE 50 END`, rein, hasPrefix(`e."CleanName"`, rein), s.contains(`e."CleanName"`, rein+" "))
	// Weitere Fassungen eines Titels fallen weg, wenn die Hauptfassung selbst ein Treffer ist.
	z := q(`SELECT e."Id", ? AS w, e."PrimaryVersionId" FROM "BaseItems" e WHERE ? ORDER BY w DESC, e."Id" LIMIT ?`, wert, join(" AND ", l), limit*2+50)
	var r []Scored
	haupt, da := map[dto.ID]dto.ID{}, map[dto.ID]bool{}
	err := s.each(ctx, z.s, z.a, func(x *sql.Rows) error {
		var t Scored
		var p dto.ID
		if err := x.Scan(&t.ID, &t.Score, &p); err != nil {
			return err
		}
		r = append(r, t)
		da[t.ID] = true
		if !p.IsEmpty() {
			haupt[t.ID] = p
		}
		return nil
	})
	r = slices.DeleteFunc(r, func(t Scored) bool { p, ok := haupt[t.ID]; return ok && da[p] })
	return r[:min(len(r), limit)], err
}

// SimilarScores wertet je Titel, wie viel andere mit ihm gemeinsam haben: Genre 10, Schlagwort und Studio 5, Regie 50, Darsteller 15.
func (s *Store) SimilarScores(ctx context.Context, id dto.ID) (map[dto.ID]int, error) {
	r := map[dto.ID]int{}
	add := func(x *sql.Rows) error {
		var i dto.ID
		var n int
		err := x.Scan(&i, &n)
		r[i] += n
		return err
	}
	z := q(`SELECT m."ItemId", SUM(k.w) FROM (SELECT DISTINCT v."ItemValueId" AS i, CASE WHEN v."Type" = 2 THEN 10 ELSE 5 END AS w FROM "ItemValuesMap" qm JOIN "ItemValues" qv ON qv."ItemValueId" = qm."ItemValueId"
		JOIN "ItemValues" v ON v."Type" = qv."Type" AND v."CleanValue" = qv."CleanValue" WHERE qm."ItemId" = ? AND qv."Type" IN (2, 3, 4)) k JOIN "ItemValuesMap" m ON m."ItemValueId" = k.i GROUP BY m."ItemId"`, id)
	if err := s.each(ctx, z.s, z.a, add); err != nil {
		return nil, err
	}
	z = q(`SELECT x.i, SUM(x.w) FROM (SELECT DISTINCT m."ItemId" AS i, m."PeopleId" AS p, k.w AS w FROM "PeopleBaseItemMap" m
		JOIN (SELECT DISTINCT qm."PeopleId" AS p, CASE WHEN qp."PersonType" = 'Director' THEN 50 ELSE 15 END AS w FROM "PeopleBaseItemMap" qm JOIN "Peoples" qp ON qp."Id" = qm."PeopleId" WHERE qm."ItemId" = ? AND qp."PersonType" IN ('Director', 'Actor', 'GuestStar')) k ON k.p = m."PeopleId") x GROUP BY x.i`, id)
	if err := s.each(ctx, z.s, z.a, add); err != nil {
		return nil, err
	}
	delete(r, id)
	return r, nil
}

// MoviesByPerson liefert je Name die Filme, an denen jemand (in einer der Rollenarten) mitgewirkt hat.
func (s *Store) MoviesByPerson(ctx context.Context, namen, arten []string) (map[string][]dto.ID, error) {
	r := map[string][]dto.ID{}
	art := frag{s: "1 = 1"}
	if len(arten) > 0 {
		art = s.inStr(`p."PersonType"`, arten)
	}
	z := q(`SELECT p."Name", e."Id" FROM "Peoples" p JOIN "PeopleBaseItemMap" m ON m."PeopleId" = p."Id" JOIN "BaseItems" e ON e."Id" = m."ItemId" WHERE ? AND ? AND e."Type" = ?`,
		s.inStr(`p."Name"`, namen), art, TypeName(dto.BaseItemKindMovie))
	err := s.each(ctx, z.s, z.a, func(x *sql.Rows) error {
		var n string
		var id dto.ID
		err := x.Scan(&n, &id)
		r[n] = append(r[n], id)
		return err
	})
	return r, err
}

// HiddenPlaylists sind die Wiedergabelisten anderer Benutzer, die u nicht sehen darf. Freigaben stehen nicht in Spalten, danach suchen kann die
// Datenbank also nicht.
func (s *Store) HiddenPlaylists(ctx context.Context, u *User) ([]dto.ID, error) {
	l, err := s.itemsWhere(ctx, Load{}, `e."Type" = ?`, TypeName(dto.BaseItemKindPlaylist))
	if err != nil {
		return nil, err
	}
	var r []dto.ID
	for _, i := range l {
		if ok, _ := i.PlaylistAccess(u.ID); !ok && !i.Data.OwnerUserId.IsEmpty() {
			r = append(r, i.ID)
		}
	}
	return r, nil
}

// VisibleItems lässt nur Einträge übrig, die u sehen darf.
func (s *Store) VisibleItems(ctx context.Context, u *User, l []*Item) ([]*Item, error) {
	if u == nil {
		return l, nil
	}
	frei := !u.Restricted()
	r := make([]*Item, 0, len(l))
	for _, i := range l {
		if frei && !i.Is(dto.BaseItemKindPlaylist, dto.BaseItemKindUserView, dto.BaseItemKindLiveTvChannel, dto.BaseItemKindLiveTvProgram) {
			r = append(r, i)
			continue
		}
		ok, err := s.Visible(ctx, u, i)
		if err != nil {
			return nil, err
		}
		if ok {
			r = append(r, i)
		}
	}
	return r, nil
}

// LinkedCount zählt die Verknüpfungen einer Sammlung oder Wiedergabeliste.
func (s *Store) LinkedCount(ctx context.Context, id dto.ID) (n int, err error) {
	err = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "LinkedChildren" WHERE "ParentId" = ? AND "ChildType" IN (0, 1)`, id).Scan(&n)
	return n, err
}

// ManualParents sind die Sammlungen oder Wiedergabelisten, in die jemand den Eintrag gelegt hat.
func (s *Store) ManualParents(ctx context.Context, id dto.ID, kind Kind) ([]dto.ID, error) {
	return s.ids(ctx, `SELECT DISTINCT b."Id" FROM "LinkedChildren" l JOIN "BaseItems" b ON b."Id" = l."ParentId" WHERE l."ChildId" = ? AND l."ChildType" = 0 AND b."Type" = ?`, id, TypeName(kind))
}
