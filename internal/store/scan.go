package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ScanRow ist das Nötigste eines Eintrags, um ihn mit den Dateien auf der Platte zu vergleichen.
type ScanRow struct {
	ID, ParentID, OwnerID, PrimaryVersionID        dto.ID
	SeriesID, SeasonID                             dto.ID
	Kind                                           Kind // leer bei Arten, die dieser Server nicht kennt
	Path, Name                                     string
	DateModified, DateLastRefreshed, DateLastSaved dto.Time
	Size                                           *int64
	IndexNumber, ParentIndexNumber                 *int
	ExtraType                                      *dto.ExtraType
	IsFolder, IsInMixedFolder, IsVirtualItem       bool
	Remote                                         bool // stammt von einem anderen Server, nicht von der Platte
	Data                                           ScanData
}

// ScanData sind die Felder aus Data, die der Scanner vergleicht.
type ScanData struct {
	AdditionalParts, LocalAlternateVersions []string
	SubtitleFiles, AudioFiles, LyricFiles   []string
	VideoType                               dto.VideoType
}

const scanColumns = `SELECT e."Id", e."ParentId", e."OwnerId", e."PrimaryVersionId", e."SeriesId", e."SeasonId", e."Type", e."Path", e."Name",
	e."DateModified", e."DateLastRefreshed", e."DateLastSaved", e."Size", e."IndexNumber", e."ParentIndexNumber", e."ExtraType",
	e."IsFolder", e."IsInMixedFolder", e."IsVirtualItem", EXISTS (SELECT 1 FROM "InstantRemoteItems" r WHERE r."ItemId" = e."Id"),
	CASE WHEN e."IsFolder" = FALSE THEN e."Data" END FROM "BaseItems" e WHERE `

func (s *Store) scanRows(ctx context.Context, where string, args ...any) ([]*ScanRow, error) {
	var l []*ScanRow
	err := s.each(ctx, scanColumns+where, args, func(r *sql.Rows) error {
		x := &ScanRow{}
		var typ, data string
		var extra *int
		if err := r.Scan(&x.ID, &x.ParentID, &x.OwnerID, &x.PrimaryVersionID, &x.SeriesID, &x.SeasonID, &typ, str{&x.Path}, str{&x.Name},
			&x.DateModified, &x.DateLastRefreshed, &x.DateLastSaved, &x.Size, &x.IndexNumber, &x.ParentIndexNumber, &extra,
			&x.IsFolder, &x.IsInMixedFolder, &x.IsVirtualItem, &x.Remote, str{&data}); err != nil {
			return err
		}
		x.Kind, x.Path = KindOf(typ), s.expandPath(x.Path)
		if extra != nil && *extra >= 0 && *extra < len(extraTypes) {
			x.ExtraType = dto.P(dto.ExtraType(extraTypes[*extra]))
		}
		if data != "" {
			_ = json.Unmarshal([]byte(data), &x.Data)
		}
		l = append(l, x)
		return nil
	})
	return l, err
}

// ScanRows liefert alles unter einem obersten Ordner: ihn selbst, seinen Inhalt und was diesem gehört (Extras, Teile, Fassungen).
func (s *Store) ScanRows(ctx context.Context, top dto.ID) (map[dto.ID]*ScanRow, error) {
	m := map[dto.ID]*ScanRow{}
	l, err := s.scanRows(ctx, `e."TopParentId" = ? OR e."Id" = ?`, top, top)
	for tiefe := 0; err == nil && len(l) > 0 && tiefe < 8; tiefe++ {
		var neu []dto.ID
		for _, x := range l {
			if m[x.ID] == nil {
				m[x.ID] = x
				neu = append(neu, x.ID)
			}
		}
		if len(neu) == 0 {
			break
		}
		c := s.in(`e."OwnerId"`, neu)
		l, err = s.scanRows(ctx, c.s, c.a...)
	}
	return m, err
}

// ScanRowsByID liefert einzelne Einträge.
func (s *Store) ScanRowsByID(ctx context.Context, ids []dto.ID) ([]*ScanRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	c := s.in(`e."Id"`, ids)
	return s.scanRows(ctx, c.s, c.a...)
}

// Below liefert alles, was unter Einträgen hängt oder ihnen gehört, von oben nach unten; die Einträge selbst nicht.
func (s *Store) Below(ctx context.Context, l Load, ids ...dto.ID) ([]*Item, error) {
	gesehen := map[dto.ID]bool{}
	for _, id := range ids {
		gesehen[id] = true
	}
	var alle []dto.ID
	for len(ids) > 0 {
		eltern, besitzer := s.in(`"ParentId"`, ids), s.in(`"OwnerId"`, ids)
		stufe, err := s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE `+eltern.s+` UNION SELECT "Id" FROM "BaseItems" WHERE `+besitzer.s, append(eltern.a, besitzer.a...)...)
		if err != nil {
			return nil, err
		}
		ids = nil
		for _, id := range stufe {
			if !gesehen[id] {
				gesehen[id] = true
				ids = append(ids, id)
			}
		}
		alle = append(alle, ids...)
	}
	return s.Items(ctx, alle, l)
}

// Owned liefert, was Einträgen unmittelbar gehört: Extras, Fassungen und Teile.
func (s *Store) Owned(ctx context.Context, owners ...dto.ID) ([]*Item, error) {
	if len(owners) == 0 {
		return nil, nil
	}
	c := s.in(`"OwnerId"`, owners)
	ids, err := s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE `+c.s+` ORDER BY "Path"`, c.a...)
	if err != nil {
		return nil, err
	}
	return s.Items(ctx, ids, LoadAll)
}

// Children liefert die unmittelbaren Kinder eines Ordners vollständig.
func (s *Store) Children(ctx context.Context, parent dto.ID) ([]*Item, error) {
	ids, err := s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE "ParentId" = ?`, parent)
	if err != nil {
		return nil, err
	}
	return s.Items(ctx, ids, LoadAll)
}

// SeriesItems liefert Staffeln und Folgen einer Serie vollständig, ohne Extras.
func (s *Store) SeriesItems(ctx context.Context, series dto.ID) ([]*Item, error) {
	ids, err := s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE ("ParentId" = ? OR "SeriesId" = ?) AND "Type" IN (?, ?) AND "ExtraType" IS NULL ORDER BY "Path", "Id"`,
		series, series, TypeName(dto.BaseItemKindSeason), TypeName(dto.BaseItemKindEpisode))
	if err != nil {
		return nil, err
	}
	return s.Items(ctx, ids, LoadAll)
}

// LinkedVersions sind Fassungen, die von Hand mit einem Video verbunden wurden und in keinem gemeinsamen Ordner liegen.
func (s *Store) LinkedVersions(ctx context.Context, primary dto.ID) ([]dto.ID, error) {
	return s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE "PrimaryVersionId" = ? AND ("OwnerId" IS NULL OR "OwnerId" <> "PrimaryVersionId") ORDER BY "SortName", "Id"`, primary)
}

// LocalVersions sind die Fassungen aus demselben Ordner; sie gehören der Hauptfassung.
func (s *Store) LocalVersions(ctx context.Context, primary dto.ID) ([]dto.ID, error) {
	return s.ids(ctx, `SELECT "Id" FROM "BaseItems" WHERE "PrimaryVersionId" = ? AND "OwnerId" = ? AND "ExtraType" IS NULL ORDER BY "Path", "Id"`, primary, primary)
}

// SetVersions ersetzt die Verknüpfungen einer Hauptfassung mit anderen Fassungen. Bei eigenen Videos geht das über die Sperre des
// Eintrags (scanner.relink), sonst schreibt ein laufendes Auffrischen die alten zurück.
func (s *Store) SetVersions(ctx context.Context, primary dto.ID, local, linked []dto.ID) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "LinkedChildren" WHERE "ParentId" = ? AND "ChildType" IN (2, 3)`, primary); err != nil {
			return err
		}
		n := 0
		for _, x := range []struct {
			typ LinkType
			ids []dto.ID
		}{{LinkLocalAlternateVersion, local}, {LinkLinkedAlternateVersion, linked}} {
			for _, id := range x.ids {
				if _, err := tx.Exec(ctx, `INSERT INTO "LinkedChildren" ("ParentId", "ChildId", "ChildType", "SortOrder") SELECT ?, "Id", CAST(? AS INTEGER), CAST(? AS INTEGER) FROM "BaseItems" WHERE "Id" = ?`, primary, int(x.typ), n, id); err != nil {
					return err
				}
				n++
			}
		}
		return nil
	})
}

// OwnArtists sind die Künstler (klein geschrieben), die Titel dieses Servers nennen, nicht nur solche verbundener Server.
func (s *Store) OwnArtists(ctx context.Context) (map[string]bool, error) {
	l, err := s.strings(ctx, q(`SELECT DISTINCT v."Value" FROM "ItemValues" v JOIN "ItemValuesMap" m ON m."ItemValueId" = v."ItemValueId" WHERE v."Type" IN (0, 1)
		AND NOT EXISTS (SELECT 1 FROM "InstantRemoteItems" r WHERE r."ItemId" = m."ItemId")`))
	names := make(map[string]bool, len(l))
	for _, n := range l {
		names[strings.ToLower(n)] = true
	}
	return names, err
}

// HasDetached meldet, ob Wiedergabestände auf einen Eintrag warten, der wieder auftaucht.
func (s *Store) HasDetached(ctx context.Context) (bool, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "UserData" WHERE "ItemId" = ?`, PlaceholderID).Scan(&n)
	return n > 0, err
}

// ClearInheritedTags entfernt vererbte Schlagworte; das Original berechnet sie bei Bedarf (UpdateInheritedValues).
func (s *Store) ClearInheritedTags(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "ItemValuesMap" WHERE "ItemValueId" IN (SELECT "ItemValueId" FROM "ItemValues" WHERE "Type" = 6)`)
	return err
}

// ImageFiles liefert die Bilder unterhalb eines Ordners auf der Platte (prefix), je Eintrag unter einem obersten Ordner.
func (s *Store) ImageFiles(ctx context.Context, top dto.ID, prefix string) (map[dto.ID][]string, error) {
	m := map[dto.ID][]string{}
	err := s.each(ctx, `SELECT i."ItemId", i."Path" FROM "BaseItemImageInfos" i JOIN "BaseItems" e ON e."Id" = i."ItemId" WHERE e."TopParentId" = ?`, []any{top}, func(r *sql.Rows) error {
		var id dto.ID
		var p string
		if err := r.Scan(&id, str{&p}); err != nil {
			return err
		}
		if _, ok := cutDir(s.expandPath(p), prefix); ok {
			m[id] = append(m[id], s.expandPath(p))
		}
		return nil
	})
	return m, err
}

// KeysFor liefert die Schlüssel der Wiedergabestände mehrerer Einträge.
func (s *Store) KeysFor(ctx context.Context, items []*Item) (map[dto.ID][]string, error) {
	serien, err := s.seriesOf(ctx, items)
	if err != nil {
		return nil, err
	}
	m := make(map[dto.ID][]string, len(items))
	for _, i := range items {
		m[i.ID] = UserDataKeys(i, serien[i.SeriesID])
	}
	return m, nil
}

// LinkLibrary trägt eine Bibliothek bei allem als Vorfahren ein, was unter ihren Ordnern liegt, und nimmt sie woanders heraus.
func (s *Store) LinkLibrary(ctx context.Context, library dto.ID, folders []dto.ID) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		drin := frag{s: `1 = 0`}
		if len(folders) > 0 {
			drin = s.in(`"TopParentId"`, folders)
		}
		zeilen := `SELECT "Id" FROM "BaseItems" WHERE (` + drin.s + ` OR "OwnerId" IN (SELECT "Id" FROM "BaseItems" WHERE ` + drin.s + `))`
		args := append(append([]any{}, drin.a...), drin.a...)
		if _, err := tx.Exec(ctx, `DELETE FROM "AncestorIds" WHERE "ParentItemId" = ? AND "ItemId" NOT IN (`+zeilen+`)`, append([]any{library}, args...)...); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO "AncestorIds" ("ItemId", "ParentItemId") SELECT x."Id", b."Id" FROM (`+zeilen+` AND ("TopParentId" IS NULL OR "Id" <> "TopParentId")) x, "BaseItems" b WHERE b."Id" = ? ON CONFLICT DO NOTHING`, append(args, library)...)
		return err
	})
}
