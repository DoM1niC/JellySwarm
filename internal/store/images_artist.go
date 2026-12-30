package store

import (
	"context"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ArtistByName sucht einen Künstler nach bereinigtem Namen; einer mit eigenem Ordner geht dem vor, den es nur dem Namen nach gibt.
// Ohne Treffer ist das Ergebnis nil.
func (s *Store) ArtistByName(ctx context.Context, name string, l Load) (*Item, error) {
	items, err := s.queryItems(ctx, `WHERE e."Type" = ? AND e."CleanName" = ? ORDER BY CASE WHEN e."ParentId" IS NULL THEN 1 ELSE 0 END, e."Id"`,
		TypeName(dto.BaseItemKindMusicArtist), CleanValue(name))
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return items[0], s.fill(ctx, map[dto.ID]*Item{items[0].ID: items[0]}, l)
}
