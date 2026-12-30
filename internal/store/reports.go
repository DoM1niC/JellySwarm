package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Stand einer Meldung.
const (
	ReportOpen     = "open"
	ReportWorking  = "working"
	ReportDone     = "done"
	ReportDeclined = "declined"
)

// Report ist ein Problem, das jemand zu einem Titel gemeldet hat. Namen stehen mit in der Zeile, damit die Meldung einen gelöschten Titel noch nennt.
type Report struct {
	ID, UserID, ItemID, SeriesID dto.ID
	Kind                         Kind
	Name, SeriesName             string
	Season, Episode              *int
	Reason, Text                 string
	PositionTicks                *int64 // Stelle im Film, an der es auffiel
	Client, Device, Detail       string // Detail: was beim Abspielen gerade benutzt wurde
	Status, Answer               string
	HandledBy                    dto.ID
	Created, Updated             dto.Time
	Others                       int // weitere unerledigte Meldungen zum selben Titel
}

// ReportFilter grenzt Meldungen ein; leere Felder gelten nicht.
type ReportFilter struct {
	ID, User, Item dto.ID
	Status         []string
	Reason, Search string
	Oldest         bool // älteste zuerst
	Start, Limit   int
}

func (f *ReportFilter) where(d db.Dialect) (string, []any) {
	w, a := []string{"1 = 1"}, []any{}
	add := func(q string, v ...any) { w, a = append(w, q), append(a, v...) }
	for _, x := range []struct {
		column string
		id     dto.ID
	}{{`r."Id"`, f.ID}, {`r."UserId"`, f.User}, {`r."ItemId"`, f.Item}} {
		if !x.id.IsEmpty() {
			add(x.column+" = ?", x.id)
		}
	}
	if len(f.Status) > 0 {
		q, v := db.InStrings(d, `r."Status"`, f.Status)
		add(q, v)
	}
	if f.Reason != "" {
		add(`r."Reason" = ?`, f.Reason)
	}
	if t := strings.ToLower(strings.TrimSpace(f.Search)); t != "" {
		t = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(t) + "%"
		add(`(LOWER(r."Name") LIKE ? ESCAPE '\' OR LOWER(r."SeriesName") LIKE ? ESCAPE '\' OR LOWER(r."Text") LIKE ? ESCAPE '\')`, t, t, t)
	}
	return " WHERE " + strings.Join(w, " AND "), a
}

const reportColumns = `"Id", "UserId", "ItemId", "SeriesId", "Kind", "Name", "SeriesName", "Season", "Episode", "Reason", "Text", "PositionTicks", "Client", "Device", "Detail", "Status", "Answer",
	"HandledById", "DateCreated", "DateUpdated"`

// Reports liefert Meldungen, neueste zuerst.
func (s *Store) Reports(ctx context.Context, f ReportFilter) ([]*Report, error) {
	w, a := f.where(s.DB.Dialect())
	q := `SELECT r."` + strings.ReplaceAll(strings.TrimPrefix(reportColumns, `"`), ` "`, ` r."`) + `,
	(SELECT COUNT(*) FROM "InstantReports" o WHERE o."ItemId" = r."ItemId" AND o."Id" <> r."Id" AND o."Status" IN ('open', 'working')) FROM "InstantReports" r` + w + ` ORDER BY r."DateCreated"`
	if !f.Oldest {
		q += " DESC"
	}
	q += `, r."Id"`
	if f.Limit > 0 {
		q += " LIMIT ? OFFSET ?"
		a = append(a, f.Limit, f.Start)
	}
	var l []*Report
	return l, s.each(ctx, q, a, func(rows *sql.Rows) error {
		r := &Report{}
		l = append(l, r)
		return rows.Scan(&r.ID, &r.UserID, &r.ItemID, &r.SeriesID, &r.Kind, &r.Name, &r.SeriesName, &r.Season, &r.Episode, &r.Reason, &r.Text, &r.PositionTicks, &r.Client, &r.Device, &r.Detail,
			&r.Status, &r.Answer, &r.HandledBy, &r.Created, &r.Updated, &r.Others)
	})
}

// ReportCount zählt Meldungen.
func (s *Store) ReportCount(ctx context.Context, f ReportFilter) (n int, err error) {
	w, a := f.where(s.DB.Dialect())
	return n, s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "InstantReports" r`+w, a...).Scan(&n)
}

// ErrTooManyReports: Jemand hat schon sehr viele unerledigte Meldungen.
var ErrTooManyReports = errors.New("zu viele offene Meldungen")

// AddReport legt eine Meldung an, solange der Benutzer weniger als most unerledigte hat. Meldet er dasselbe zum selben Titel noch einmal, ersetzt
// das seine offene Meldung; r bekommt dann deren ID.
func (s *Store) AddReport(ctx context.Context, r *Report, most int) error {
	return s.DB.Tx(ctx, func(t *db.Tx) error {
		var id dto.ID
		switch err := t.QueryRow(ctx, `SELECT "Id" FROM "InstantReports" WHERE "UserId" = ? AND "ItemId" = ? AND "Reason" = ? AND "Status" = 'open' LIMIT 1`, r.UserID, r.ItemID, r.Reason).Scan(&id); {
		case err == nil:
			r.ID = id
			_, err = t.Exec(ctx, `UPDATE "InstantReports" SET "Text" = ?, "PositionTicks" = ?, "Client" = ?, "Device" = ?, "Detail" = ?, "DateUpdated" = ? WHERE "Id" = ?`,
				r.Text, r.PositionTicks, r.Client, r.Device, r.Detail, r.Updated, r.ID)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var n int
		if err := t.QueryRow(ctx, `SELECT COUNT(*) FROM "InstantReports" WHERE "UserId" = ? AND "Status" IN ('open', 'working')`, r.UserID).Scan(&n); err != nil {
			return err
		}
		if n >= most {
			return ErrTooManyReports
		}
		_, err := t.Exec(ctx, `INSERT INTO "InstantReports" (`+reportColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.UserID, r.ItemID, r.SeriesID, string(r.Kind),
			r.Name, r.SeriesName, r.Season, r.Episode, r.Reason, r.Text, r.PositionTicks, r.Client, r.Device, r.Detail, r.Status, r.Answer, r.HandledBy, r.Created, r.Updated)
		return err
	})
}

// HandleReports setzt Stand und Antwort mehrerer Meldungen und meldet, wie viele es gab.
func (s *Store) HandleReports(ctx context.Context, ids []dto.ID, status, answer string, by dto.ID) (n int64, err error) {
	return n, s.DB.Tx(ctx, func(t *db.Tx) error {
		n = 0
		for _, id := range ids {
			r, err := t.Exec(ctx, `UPDATE "InstantReports" SET "Status" = ?, "Answer" = ?, "HandledById" = ?, "DateUpdated" = ? WHERE "Id" = ?`, status, answer, by, dto.Now(), id)
			if err != nil {
				return err
			}
			k, err := r.RowsAffected()
			if n += k; err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteReport löscht eine Meldung. Mit user nur eine eigene, an der noch niemand arbeitet.
func (s *Store) DeleteReport(ctx context.Context, id, user dto.ID) (bool, error) {
	q, a := `DELETE FROM "InstantReports" WHERE "Id" = ?`, []any{id}
	if !user.IsEmpty() {
		q, a = q+` AND "UserId" = ? AND "Status" = 'open'`, append(a, user)
	}
	r, err := s.DB.Exec(ctx, q, a...)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}
