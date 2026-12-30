package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// itemsWhere liest Einträge mit einer Bedingung über e samt Nebentabellen.
func (s *Store) itemsWhere(ctx context.Context, l Load, cond string, args ...any) ([]*Item, error) {
	items, err := s.queryItems(ctx, `WHERE `+cond, args...)
	if err != nil {
		return nil, err
	}
	m := make(map[dto.ID]*Item, len(items))
	for _, i := range items {
		m[i.ID] = i
	}
	return items, s.fill(ctx, m, l)
}

// Ancestors liefert die Elternkette ab parent, das nächste zuerst.
func (s *Store) Ancestors(ctx context.Context, parent dto.ID, l Load) ([]*Item, error) {
	if parent.IsEmpty() {
		return nil, nil
	}
	items, err := s.itemsWhere(ctx, l, `e."Id" IN (WITH RECURSIVE k("Id", "ParentId", "n") AS (
		SELECT "Id", "ParentId", 1 FROM "BaseItems" WHERE "Id" = ?
		UNION ALL SELECT b."Id", b."ParentId", k."n" + 1 FROM "BaseItems" b JOIN k ON b."Id" = k."ParentId" WHERE k."n" < 32) SELECT "Id" FROM k)`, parent)
	if err != nil {
		return nil, err
	}
	m := make(map[dto.ID]*Item, len(items))
	for _, i := range items {
		m[i.ID] = i
	}
	var r []*Item
	for id := parent; m[id] != nil; {
		i := m[id]
		delete(m, id)
		r = append(r, i)
		id = i.ParentID
	}
	return r, nil
}

// ChildrenOf liefert die direkten Kinder nach Sortiernamen; Extras und andere Versionen gehören nicht dazu.
func (s *Store) ChildrenOf(ctx context.Context, parent dto.ID, l Load) ([]*Item, error) {
	return s.itemsWhere(ctx, l, `e."ParentId" = ? AND e."OwnerId" IS NULL ORDER BY e."SortName", e."Id"`, parent)
}

// Descendants liefert alles unterhalb eines Ordners oder einer Bibliothek, auf Wunsch nur bestimmte Arten.
func (s *Store) Descendants(ctx context.Context, id dto.ID, l Load, kinds ...Kind) ([]*Item, error) {
	cond, args := `e."Id" IN (SELECT "ItemId" FROM "AncestorIds" WHERE "ParentItemId" = ?) AND e."OwnerId" IS NULL`, []any{id}
	if len(kinds) > 0 {
		c := s.inStr(`e."Type"`, typeList(kinds))
		cond, args = cond+` AND `+c.s, append(args, c.a...)
	}
	return s.itemsWhere(ctx, l, cond+` ORDER BY e."SortName", e."Id"`, args...)
}

// LinkParents liefert die Einträge einer Art, die auf id verweisen (Sammlungen, Wiedergabelisten, andere Versionen).
func (s *Store) LinkParents(ctx context.Context, id dto.ID, l Load, kinds ...Kind) ([]*Item, error) {
	c := s.inStr(`e."Type"`, typeList(kinds))
	return s.itemsWhere(ctx, l, `e."Id" IN (SELECT "ParentId" FROM "LinkedChildren" WHERE "ChildId" = ?) AND `+c.s, append([]any{id}, c.a...)...)
}

// ByPath liefert die Einträge mit genau diesem Pfad.
func (s *Store) ByPath(ctx context.Context, path string, l Load) ([]*Item, error) {
	return s.itemsWhere(ctx, l, `e."Path" = ?`, s.storedPath(path))
}

// SavedAt sagt, wann ein Eintrag zuletzt gespeichert wurde; false, wenn es ihn nicht gibt.
func (s *Store) SavedAt(ctx context.Context, id dto.ID) (t dto.Time, ok bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT "DateLastSaved" FROM "BaseItems" WHERE "Id" = ?`, id).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// DeleteExtracted entfernt, was aus einer inzwischen geänderten Mediendatei gewonnen wurde: Schlüsselbilder, Abschnitte, Trickplay, Kapitel.
func (s *Store) DeleteExtracted(ctx context.Context, id dto.ID) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		for _, t := range []string{"KeyframeData", "MediaSegments", "TrickplayInfos", "Chapters"} {
			if _, err := tx.Exec(ctx, `DELETE FROM "`+t+`" WHERE "ItemId" = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// MergeDuplicatePeople führt mehrfach angelegte Personen (gleicher Name, gleiche Art) zusammen und entfernt solche ohne Mitwirkung.
func (s *Store) MergeDuplicatePeople(ctx context.Context) error {
	type key struct{ name, typ string }
	keep, twice := map[key]dto.ID{}, map[dto.ID]dto.ID{}
	if err := s.each(ctx, `SELECT "Id", "Name", "PersonType" FROM "Peoples" ORDER BY "Id"`, nil, func(r *sql.Rows) error {
		var id dto.ID
		var k key
		if err := r.Scan(&id, str{&k.name}, str{&k.typ}); err != nil {
			return err
		}
		k.name = strings.ToLower(k.name)
		if first, ok := keep[k]; ok {
			twice[id] = first
		} else {
			keep[k] = id
		}
		return nil
	}); err != nil {
		return err
	}
	if len(twice) > 0 {
		if err := s.DB.Tx(ctx, func(tx *db.Tx) error {
			for from, to := range twice {
				if _, err := tx.Exec(ctx, `INSERT INTO "PeopleBaseItemMap" ("ItemId", "PeopleId", "Role", "ListOrder", "SortOrder")
					SELECT "ItemId", ?, "Role", "ListOrder", "SortOrder" FROM "PeopleBaseItemMap" WHERE "PeopleId" = ? ON CONFLICT DO NOTHING`, to, from); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM "PeopleBaseItemMap" WHERE "PeopleId" = ?`, from); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM "Peoples" WHERE "Id" = ?`, from); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM "Peoples" WHERE NOT EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m WHERE m."PeopleId" = "Peoples"."Id")`)
	return err
}

// PersonState ist das Nötigste über einen Person-Eintrag.
type PersonState struct{ Refreshed, Locked bool }

// PersonStates liefert alle Person-Einträge.
func (s *Store) PersonStates(ctx context.Context) (map[dto.ID]PersonState, error) {
	m := map[dto.ID]PersonState{}
	err := s.each(ctx, `SELECT "Id", "DateLastRefreshed", "IsLocked" FROM "BaseItems" WHERE "Type" = ?`, []any{TypeName(dto.BaseItemKindPerson)}, func(r *sql.Rows) error {
		var id dto.ID
		var t dto.Time
		var p PersonState
		err := r.Scan(&id, &t, &p.Locked)
		p.Refreshed = !t.IsZero()
		m[id] = p
		return err
	})
	return m, err
}

// StalePeople liefert Personen ohne Bild oder ohne Beschreibung, die seit before nicht aktualisiert wurden.
func (s *Store) StalePeople(ctx context.Context, before dto.Time) ([]dto.ID, error) {
	return s.ids(ctx, `SELECT e."Id" FROM "BaseItems" e WHERE e."Type" = ? AND (e."DateLastRefreshed" IS NULL OR e."DateLastRefreshed" < ?) AND (e."Overview" IS NULL OR e."Overview" = ''
		OR NOT EXISTS (SELECT 1 FROM "BaseItemImageInfos" b WHERE b."ItemId" = e."Id" AND b."ImageType" = 0)) ORDER BY e."Id"`, TypeName(dto.BaseItemKindPerson), before)
}
