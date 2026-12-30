package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// UserData ist der Wiedergabestand eines Eintrags für einen Nutzer.
type UserData struct {
	ItemID                dto.ID
	UserID                dto.ID
	Key                   string
	Rating                *float64
	PlaybackPositionTicks int64
	PlayCount             int
	IsFavorite            bool
	Likes                 *bool
	LastPlayedDate        dto.Time
	Played                bool
	AudioStreamIndex      *int
	SubtitleStreamIndex   *int
}

const userDataColumns = `"ItemId", "UserId", "CustomDataKey", "Rating", "PlaybackPositionTicks", "PlayCount", "IsFavorite", "Likes", "LastPlayedDate", "Played", "AudioStreamIndex", "SubtitleStreamIndex"`

func scanUserData(r *sql.Rows) (UserData, error) {
	var u UserData
	err := r.Scan(&u.ItemID, &u.UserID, &u.Key, &u.Rating, &u.PlaybackPositionTicks, &u.PlayCount, &u.IsFavorite, &u.Likes, &u.LastPlayedDate, &u.Played, &u.AudioStreamIndex, &u.SubtitleStreamIndex)
	return u, err
}

func (u *UserData) values() []any {
	return []any{u.ItemID, u.UserID, u.Key, u.Rating, u.PlaybackPositionTicks, u.PlayCount, u.IsFavorite, u.Likes, u.LastPlayedDate, u.Played, u.AudioStreamIndex, u.SubtitleStreamIndex}
}

const upsertUserData = `INSERT INTO "UserData" (` + userDataColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT ("ItemId", "UserId", "CustomDataKey") DO UPDATE SET "Rating" = excluded."Rating", "PlaybackPositionTicks" = excluded."PlaybackPositionTicks",
	"PlayCount" = excluded."PlayCount", "IsFavorite" = excluded."IsFavorite", "Likes" = excluded."Likes", "LastPlayedDate" = excluded."LastPlayedDate",
	"Played" = excluded."Played", "AudioStreamIndex" = excluded."AudioStreamIndex", "SubtitleStreamIndex" = excluded."SubtitleStreamIndex", "RetentionDate" = NULL`

// seriesOf lädt die Serien, deren Schlüssel für Folgen und Staffeln gebraucht werden.
func (s *Store) seriesOf(ctx context.Context, items []*Item) (map[dto.ID]*Item, error) {
	var ids []dto.ID
	for _, i := range items {
		if i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason) && !i.SeriesID.IsEmpty() && !slices.Contains(ids, i.SeriesID) {
			ids = append(ids, i.SeriesID)
		}
	}
	m := map[dto.ID]*Item{}
	if len(ids) == 0 {
		return m, nil
	}
	l, err := s.Items(ctx, ids, Load{Providers: true})
	for _, i := range l {
		m[i.ID] = i
	}
	return m, err
}

// KeysOf liefert die Schlüssel eines Eintrags und lädt dafür nötigenfalls die Serie.
func (s *Store) KeysOf(ctx context.Context, i *Item) ([]string, error) {
	m, err := s.seriesOf(ctx, []*Item{i})
	if err != nil {
		return nil, err
	}
	return UserDataKeys(i, m[i.SeriesID]), nil
}

// UserDataFor liest die Stände eines Nutzers. Jeder Eintrag bekommt einen Stand, notfalls einen leeren.
func (s *Store) UserDataFor(ctx context.Context, user dto.ID, items []*Item) (map[dto.ID]*UserData, error) {
	m := make(map[dto.ID]*UserData, len(items))
	if len(items) == 0 || user.IsEmpty() {
		return m, nil
	}
	ids := make([]dto.ID, len(items))
	for x, i := range items {
		ids[x] = i.ID
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	zeilen := map[dto.ID][]UserData{}
	if err := s.each(ctx, `SELECT `+userDataColumns+` FROM "UserData" WHERE "UserId" = ? AND `+in, []any{user, arg}, func(r *sql.Rows) error {
		u, err := scanUserData(r)
		zeilen[u.ItemID] = append(zeilen[u.ItemID], u)
		return err
	}); err != nil {
		return nil, err
	}
	serien, err := s.seriesOf(ctx, items)
	if err != nil {
		return nil, err
	}
	for _, i := range items {
		keys := UserDataKeys(i, serien[i.SeriesID])
		m[i.ID] = &UserData{ItemID: i.ID, UserID: user, Key: keys[0]}
		z := zeilen[i.ID]
		if len(z) == 0 {
			continue
		}
		wahl := z[0]
	suche:
		for _, k := range keys {
			for _, u := range z {
				if u.Key == k {
					wahl = u
					break suche
				}
			}
		}
		m[i.ID] = &wahl
	}
	return m, nil
}

// UserData liest den Stand eines Eintrags.
func (s *Store) UserData(ctx context.Context, user dto.ID, i *Item) (*UserData, error) {
	m, err := s.UserDataFor(ctx, user, []*Item{i})
	if err != nil {
		return nil, err
	}
	return m[i.ID], nil
}

// SaveUserData schreibt den Stand unter allen Schlüsseln des Eintrags; ältere Schlüssel werden mitgezogen.
func (s *Store) SaveUserData(ctx context.Context, i *Item, u *UserData) error {
	keys, err := s.KeysOf(ctx, i)
	if err != nil {
		return err
	}
	u.ItemID = i.ID
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		alte := []string{}
		if err := each(ctx, tx, `SELECT "CustomDataKey" FROM "UserData" WHERE "ItemId" = ? AND "UserId" = ?`, []any{i.ID, u.UserID}, func(r *sql.Rows) error {
			var k string
			err := r.Scan(&k)
			alte = append(alte, k)
			return err
		}); err != nil {
			return err
		}
		for _, k := range alte {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		for _, k := range keys {
			z := *u
			z.Key = k
			if _, err := tx.Exec(ctx, upsertUserData, z.values()...); err != nil {
				return err
			}
		}
		u.Key = keys[0]
		return nil
	})
}

func newest(a, b UserData) int {
	return cmp.Or(b.LastPlayedDate.Compare(a.LastPlayedDate.Time), cmp.Compare(b.PlayCount, a.PlayCount), cmp.Compare(b.PlaybackPositionTicks, a.PlaybackPositionTicks))
}

// detachUserData hängt die Stände gelöschter Einträge an den Platzhalter; je Nutzer und Schlüssel bleibt der jüngste.
func detachUserData(ctx context.Context, tx *db.Tx, ids []dto.ID) error {
	in, arg := db.InIDs(tx.Dialect(), `"ItemId"`, ids)
	type schl struct {
		user dto.ID
		key  string
	}
	best := map[schl]UserData{}
	if err := each(ctx, tx, `SELECT `+userDataColumns+` FROM "UserData" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		u, err := scanUserData(r)
		if err != nil {
			return err
		}
		k := schl{u.UserID, u.Key}
		if alt, ok := best[k]; !ok || newest(u, alt) < 0 {
			best[k] = u
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM "UserData" WHERE `+in, arg); err != nil {
		return err
	}
	jetzt := dto.Now()
	for _, u := range best {
		u.ItemID = PlaceholderID
		if _, err := tx.Exec(ctx, upsertUserData, u.values()...); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE "UserData" SET "RetentionDate" = ? WHERE "ItemId" = ? AND "UserId" = ? AND "CustomDataKey" = ?`, jetzt, PlaceholderID, u.UserID, u.Key); err != nil {
			return err
		}
	}
	return nil
}

// Reattach ordnet Stände vom Platzhalter einem (wieder) angelegten Eintrag zu.
func (s *Store) Reattach(ctx context.Context, i *Item) error {
	keys, err := s.KeysOf(ctx, i)
	if err != nil {
		return err
	}
	in, arg := db.InStrings(s.DB.Dialect(), `"CustomDataKey"`, keys)
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "UserData" WHERE "ItemId" = ? AND `+in, PlaceholderID, arg).Scan(&n); err != nil || n == 0 {
		return err
	}
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		nutzer := map[dto.ID][]UserData{}
		if err := each(ctx, tx, `SELECT `+userDataColumns+` FROM "UserData" WHERE ("ItemId" = ? AND `+in+`) OR "ItemId" = ?`, []any{PlaceholderID, arg, i.ID}, func(r *sql.Rows) error {
			u, err := scanUserData(r)
			nutzer[u.UserID] = append(nutzer[u.UserID], u)
			return err
		}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "UserData" WHERE ("ItemId" = ? AND `+in+`) OR "ItemId" = ?`, PlaceholderID, arg, i.ID); err != nil {
			return err
		}
		for _, z := range nutzer {
			slices.SortStableFunc(z, newest)
			sieger := z[0]
			sieger.ItemID = i.ID
			alle := slices.Clone(keys)
			for _, u := range z {
				if !slices.Contains(alle, u.Key) {
					alle = append(alle, u.Key)
				}
			}
			for _, k := range alle {
				sieger.Key = k
				if _, err := tx.Exec(ctx, upsertUserData, sieger.values()...); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
