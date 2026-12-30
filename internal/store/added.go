package store

import (
	"context"
	"database/sql"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Added ist ein Zugang zur Mediathek.
type Added struct {
	ID, SeriesID, ParentID dto.ID
	Kind                   Kind
	Created                dto.Time
	RunTimeTicks, Size     int64
}

// Added liefert die Treffer von f, jüngste zuerst, nur mit dem, was zum Zählen nötig ist: Eine Mediathek hat schnell Zehntausende davon.
func (s *Store) Added(ctx context.Context, f *Query) (l []Added, err error) {
	z := q(`SELECT e."Id", e."Type", e."DateCreated", e."SeriesId", e."ParentId", e."RunTimeTicks", e."Size" FROM "BaseItems" e WHERE ? ORDER BY e."DateCreated" DESC, e."SortName"`, join(" AND ", s.where(f)))
	err = s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var a Added
		var art string
		var ticks, size sql.NullInt64
		if err := r.Scan(&a.ID, &art, &a.Created, &a.SeriesID, &a.ParentID, &ticks, &size); err != nil {
			return err
		}
		a.Kind, a.RunTimeTicks, a.Size = KindOf(art), ticks.Int64, size.Int64
		l = append(l, a)
		return nil
	})
	return l, err
}
