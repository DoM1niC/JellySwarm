package store

import (
	"context"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// MediaFilter schränkt MediaIDs auf Dateien ein, denen noch etwas fehlt.
type MediaFilter string

const (
	MediaAll             MediaFilter = ""
	MediaWithoutLoudness MediaFilter = ` AND "LUFS" IS NULL AND "NormalizationGain" IS NULL`
	MediaWithoutKeyframe MediaFilter = ` AND NOT EXISTS (SELECT 1 FROM "KeyframeData" k WHERE k."ItemId" = e."Id")`
	MediaWithTrickplay   MediaFilter = ` AND EXISTS (SELECT 1 FROM "TrickplayInfos" t WHERE t."ItemId" = e."Id")`
)

// MediaIDs nennt alle Einträge der Arten, deren Dateien dieser Server selbst hat, samt Extras und weiteren Fassungen, nach Namen sortiert.
func (s *Store) MediaIDs(ctx context.Context, f MediaFilter, kinds ...Kind) ([]dto.ID, error) {
	args := make([]any, len(kinds))
	for i, k := range kinds {
		args[i] = TypeName(k)
	}
	return s.ids(ctx, `SELECT "Id" FROM "BaseItems" e WHERE "Type" IN (?`+strings.Repeat(", ?", len(kinds)-1)+`) AND "IsVirtualItem" = FALSE AND ("ExternalServiceId" IS NULL OR "ExternalServiceId" NOT LIKE 'instant:%')`+string(f)+` ORDER BY "SortName", "Id"`, args...)
}

// SetLoudness speichert die gemessene Lautheit eines Titels oder Albums.
func (s *Store) SetLoudness(ctx context.Context, id dto.ID, lufs float64) error {
	_, err := s.DB.Exec(ctx, `UPDATE "BaseItems" SET "LUFS" = ? WHERE "Id" = ?`, lufs, id)
	return err
}

// SetAlbumGain trägt den Pegel eines Albums ein, wenn es noch keinen hat.
func (s *Store) SetAlbumGain(ctx context.Context, id dto.ID, gain float64) error {
	_, err := s.DB.Exec(ctx, `UPDATE "BaseItems" SET "NormalizationGain" = ? WHERE "Id" = ? AND "Type" = ? AND "NormalizationGain" IS NULL`, gain, id, TypeName(dto.BaseItemKindMusicAlbum))
	return err
}

// DeleteTrickplayWidth entfernt die Angaben zu einer Kachelbreite.
func (s *Store) DeleteTrickplayWidth(ctx context.Context, id dto.ID, width int) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "TrickplayInfos" WHERE "ItemId" = ? AND "Width" = ?`, id, width)
	return err
}
