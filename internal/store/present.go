package store

import (
	"context"
	"database/sql"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ExtraCount zählt Extras einer Art.
type ExtraCount struct {
	Type dto.ExtraType
	N    int
}

// ExtraCounts zählt die Extras (Trailer, Szenen …) mehrerer Einträge je Art.
func (s *Store) ExtraCounts(ctx context.Context, ids []dto.ID) (map[dto.ID][]ExtraCount, error) {
	m := map[dto.ID][]ExtraCount{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"OwnerId"`, ids)
	return m, s.each(ctx, `SELECT "OwnerId", "ExtraType", COUNT(*) FROM "BaseItems" WHERE `+in+` AND "ExtraType" IS NOT NULL GROUP BY "OwnerId", "ExtraType" ORDER BY 1, 2`, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var typ, n int
		if err := r.Scan(&id, &typ, &n); err != nil {
			return err
		}
		if typ >= 0 && typ < len(extraTypes) {
			m[id] = append(m[id], ExtraCount{dto.ExtraType(extraTypes[typ]), n})
		}
		return nil
	})
}

var lyricStream = slices.Index(streamTypes, string(dto.MediaStreamTypeLyric))

// WithLyrics meldet, zu welchen Liedern es Liedtexte gibt.
func (s *Store) WithLyrics(ctx context.Context, ids []dto.ID) (map[dto.ID]bool, error) {
	m := map[dto.ID]bool{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	return m, s.each(ctx, `SELECT DISTINCT "ItemId" FROM "MediaStreamInfos" WHERE `+in+` AND "StreamType" = ?`, []any{arg, lyricStream}, func(r *sql.Rows) error {
		var id dto.ID
		err := r.Scan(&id)
		m[id] = true
		return err
	})
}

// ArtistsByName sucht Künstler nach bereinigtem Namen (FindArtists).
func (s *Store) ArtistsByName(ctx context.Context, namen []string, l Load) (map[string]*Item, error) {
	m := map[string]*Item{}
	namen = cleanAll(namen)
	if len(namen) == 0 {
		return m, nil
	}
	c := s.inStr(`e."CleanName"`, namen)
	items, err := s.queryItems(ctx, `WHERE e."Type" = ? AND `+c.s, append([]any{TypeName(dto.BaseItemKindMusicArtist)}, c.a...)...)
	if err != nil {
		return nil, err
	}
	ids := map[dto.ID]*Item{}
	for _, i := range items {
		ids[i.ID] = i
		if m[i.CleanName] == nil {
			m[i.CleanName] = i
		}
	}
	return m, s.fill(ctx, ids, l)
}
