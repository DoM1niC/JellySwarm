package store

import (
	"context"
	"database/sql"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Version ist eine Fassung eines Titels.
type Version struct {
	Item    *Item
	Grouped bool // von Hand zusammengelegt und wieder trennbar
}

// Versions liefert zu jedem Video alle Fassungen, die angefragte zuerst (Video.GetAllItemsForMediaSources). Andere Einträge haben genau eine.
func (s *Store) Versions(ctx context.Context, items []*Item) (map[dto.ID][]Version, error) {
	bekannt := map[dto.ID]*Item{}
	links := map[dto.ID][]Link{}
	laden := func(ids []dto.ID) error { // fehlende Einträge
		var fehlt []dto.ID
		for _, id := range ids {
			if bekannt[id] == nil && !id.IsEmpty() && !slices.Contains(fehlt, id) {
				fehlt = append(fehlt, id)
			}
		}
		l, err := s.Items(ctx, fehlt, Load{Images: true, Providers: true})
		for _, i := range l {
			bekannt[i.ID] = i
		}
		return err
	}
	verknuepfen := func(ids []dto.ID) error {
		var neu []dto.ID
		for _, id := range ids {
			if _, ok := links[id]; !ok && !id.IsEmpty() {
				links[id] = nil
				neu = append(neu, id)
			}
		}
		if len(neu) == 0 {
			return nil
		}
		in, arg := db.InIDs(s.DB.Dialect(), `"ParentId"`, neu)
		return s.each(ctx, `SELECT "ParentId", "ChildId", "ChildType" FROM "LinkedChildren" WHERE `+in+` AND "ChildType" IN (2, 3) ORDER BY "ParentId", "SortOrder"`, []any{arg}, func(r *sql.Rows) error {
			var p dto.ID
			var l Link
			err := r.Scan(&p, &l.ItemID, &l.Type)
			links[p] = append(links[p], l)
			return err
		})
	}
	ziele := func(id dto.ID, t LinkType) (l []dto.ID) {
		for _, x := range links[id] {
			if x.Type == t {
				l = append(l, x.ItemID)
			}
		}
		return l
	}

	var videos, erste []dto.ID
	for _, i := range items {
		bekannt[i.ID] = i
		if i.IsVideo() {
			videos = append(videos, i.ID)
			erste = append(erste, i.PrimaryVersionID)
		}
	}
	if err := verknuepfen(append(slices.Clone(videos), erste...)); err != nil {
		return nil, err
	}
	var weitere []dto.ID
	for _, l := range links {
		for _, x := range l {
			weitere = append(weitere, x.ItemID)
		}
	}
	if err := verknuepfen(weitere); err != nil {
		return nil, err
	}
	var alle []dto.ID
	for _, l := range links {
		for _, x := range l {
			alle = append(alle, x.ItemID)
		}
	}
	if err := laden(append(alle, erste...)); err != nil {
		return nil, err
	}

	erg := make(map[dto.ID][]Version, len(items))
	for _, i := range items {
		l := []Version{{Item: i}}
		add := func(id dto.ID, grouped bool) {
			if v := bekannt[id]; v != nil && v.IsVideo() && !slices.ContainsFunc(l, func(x Version) bool { return x.Item.ID == id }) {
				l = append(l, Version{v, grouped})
			}
		}
		if i.IsVideo() {
			for _, id := range ziele(i.ID, LinkLinkedAlternateVersion) {
				add(id, true)
			}
			if p := i.PrimaryVersionID; !p.IsEmpty() {
				v := ziele(p, LinkLinkedAlternateVersion)
				add(p, slices.Contains(v, i.ID))
				for _, id := range v {
					add(id, true)
				}
			}
			for _, g := range slices.Clone(l) {
				for _, id := range ziele(g.Item.ID, LinkLocalAlternateVersion) {
					add(id, false)
				}
			}
		}
		erg[i.ID] = l
	}
	return erg, nil
}

// VisibleVersions lässt Fassungen weg, die u nicht sehen darf; die angefragte bleibt immer.
func (s *Store) VisibleVersions(ctx context.Context, u *User, l []Version) ([]Version, error) {
	if u == nil || len(l) < 2 || !u.Restricted() {
		return l, nil
	}
	erg := l[:1:1]
	for _, v := range l[1:] {
		ok, err := s.Visible(ctx, u, v.Item)
		if err != nil {
			return nil, err
		}
		if ok {
			erg = append(erg, v)
		}
	}
	return erg, nil
}

// AttachmentsOf liest die Anhänge mehrerer Einträge.
func (s *Store) AttachmentsOf(ctx context.Context, ids ...dto.ID) (map[dto.ID][]dto.MediaAttachment, error) {
	m := map[dto.ID][]dto.MediaAttachment{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	return m, s.each(ctx, `SELECT "ItemId", "Index", "Codec", "CodecTag", "Comment", "Filename", "MimeType" FROM "AttachmentStreamInfos" WHERE `+in+` ORDER BY "ItemId", "Index"`, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var a dto.MediaAttachment
		err := r.Scan(&id, &a.Index, str{&a.Codec}, str{&a.CodecTag}, str{&a.Comment}, str{&a.FileName}, str{&a.MimeType})
		m[id] = append(m[id], a)
		return err
	})
}

// WithSegments meldet, zu welchen Einträgen es Abschnitte (Vorspann, Abspann …) gibt.
func (s *Store) WithSegments(ctx context.Context, ids ...dto.ID) (map[dto.ID]bool, error) {
	m := map[dto.ID]bool{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	return m, s.each(ctx, `SELECT DISTINCT "ItemId" FROM "MediaSegments" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		err := r.Scan(&id)
		m[id] = true
		return err
	})
}

// MostRecentlyPlayed ist VersionPlaybackSelector: die Fassung mit der jüngsten Wiedergabe unter denen, die passen; -1 ohne Treffer.
func MostRecentlyPlayed(l []Version, stand map[dto.ID]*UserData, passt func(*UserData) bool) int {
	n := -1
	for i, v := range l {
		d := stand[v.Item.ID]
		if d == nil || !passt(d) {
			continue
		}
		if n < 0 || d.LastPlayedDate.After(stand[l[n].Item.ID].LastPlayedDate.Time) {
			n = i
		}
	}
	return n
}

// SeriesFolders liefert zu Serien alle Einträge, die zusammen als eine erscheinen, weil sie auf mehrere Ordner verteilt ist
// (Series.GetExtraOwnerIds). Ohne automatisches Zusammenfassen hat jede ihren eigenen Schlüssel.
func (s *Store) SeriesFolders(ctx context.Context, items []*Item) (map[dto.ID][]dto.ID, error) {
	m := map[dto.ID][]dto.ID{}
	byKey := map[string][]dto.ID{}
	var keys []string
	for _, i := range items {
		if i.Kind == dto.BaseItemKindSeries && i.PresentationUniqueKey != "" {
			if byKey[i.PresentationUniqueKey] == nil {
				keys = append(keys, i.PresentationUniqueKey)
			}
			byKey[i.PresentationUniqueKey] = append(byKey[i.PresentationUniqueKey], i.ID)
		}
	}
	if len(keys) == 0 {
		return m, nil
	}
	z := q(`SELECT e."Id", e."PresentationUniqueKey" FROM "BaseItems" e WHERE e."Type" = ? AND ? ORDER BY e."Id"`, TypeName(dto.BaseItemKindSeries), s.inStr(`e."PresentationUniqueKey"`, keys))
	return m, s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var id dto.ID
		var k string
		err := r.Scan(&id, &k)
		for _, i := range byKey[k] {
			m[i] = append(m[i], id)
		}
		return err
	})
}

// SecondaryPaths sind die Dateien, die nur weitere Fassung eines anderen Videos sind.
func (s *Store) SecondaryPaths(ctx context.Context) (map[string]bool, error) {
	m := map[string]bool{}
	err := s.each(ctx, `SELECT "Path" FROM "BaseItems" WHERE "PrimaryVersionId" IS NOT NULL AND "Path" IS NOT NULL`, nil, func(r *sql.Rows) error {
		var p string
		err := r.Scan(&p)
		m[p] = true
		return err
	})
	return m, err
}
