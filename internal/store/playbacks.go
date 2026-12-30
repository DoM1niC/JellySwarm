package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Playback ist eine aufgezeichnete Wiedergabe. Namen stehen mit in der Zeile, damit die Statistik gelöschte Titel noch nennen kann.
type Playback struct {
	ID, UserID, ItemID, SeriesID dto.ID
	Kind                         Kind
	Name, SeriesName             string
	Season, Episode              *int
	Client, Device               string
	Method, Detail               string // DirectPlay, DirectStream, Transcode; Detail nennt Codecs und Gründe
	Started, Ended               dto.Time
	Seconds                      int64 // tatsächlich gelaufene Zeit ohne Pausen
	Millis                       int64 // dasselbe genauer, nur während des Aufzeichnens
	StartTicks, PositionTicks    int64 // erste und letzte Stelle
	RunTimeTicks                 int64 // 0 = unbekannt
	Completed                    bool
	Source                       string // live, report (Plugin Playback Reporting) oder log (Aktivitätsprotokoll)
}

// PlaybackFilter grenzt Wiedergaben ein; leere Felder gelten nicht.
type PlaybackFilter struct {
	From, To           time.Time
	User, Item, Series dto.ID
	Kinds              []Kind
	Search             string
	Outcome            string // finished, open oder unknown; sonst alles
	Method, Client     string
	Newest             bool // jüngste zuerst
	Start, Limit       int
}

func (f *PlaybackFilter) where(d db.Dialect) (string, []any) {
	w, a := []string{"1 = 1"}, []any{}
	add := func(q string, v ...any) { w, a = append(w, q), append(a, v...) }
	if !f.From.IsZero() {
		add(`"DateStarted" >= ?`, dto.At(f.From))
	}
	if !f.To.IsZero() {
		add(`"DateStarted" < ?`, dto.At(f.To))
	}
	for _, x := range []struct {
		column string
		id     dto.ID
	}{{`"UserId"`, f.User}, {`"ItemId"`, f.Item}, {`"SeriesId"`, f.Series}} {
		if !x.id.IsEmpty() {
			add(x.column+" = ?", x.id)
		}
	}
	if len(f.Kinds) > 0 {
		l := make([]string, len(f.Kinds))
		for n, k := range f.Kinds {
			l[n] = string(k)
		}
		q, v := db.InStrings(d, `"Kind"`, l)
		add(q, v)
	}
	switch f.Outcome {
	case "finished":
		add(`"IsCompleted"`)
	case "open":
		add(`NOT "IsCompleted" AND "RunTimeTicks" > 0`)
	case "unknown":
		add(`NOT "IsCompleted" AND "RunTimeTicks" <= 0`)
	}
	if f.Method != "" {
		add(`"Method" = ?`, f.Method)
	}
	if f.Client != "" {
		add(`"Client" = ?`, f.Client)
	}
	if t := strings.TrimSpace(f.Search); t != "" {
		q, v := contains(t, `"Name"`, `"SeriesName"`)
		add(q, v...)
	}
	return " WHERE " + strings.Join(w, " AND "), a
}

// contains sucht text ohne Rücksicht auf Groß- und Kleinschreibung in einer der Spalten. SQLite kennt mit LOWER nur ASCII, deshalb werden die
// übrigen Buchstaben, die im Suchtext vorkommen, einzeln umgesetzt.
func contains(text string, cols ...string) (string, []any) {
	text = strings.ToLower(text)
	head, tail := "LOWER(", ")"
	for n, r := range []rune(text) {
		if u := unicode.ToUpper(r); r > unicode.MaxASCII && u != r && !strings.ContainsRune(string([]rune(text)[:n]), r) && len(head) < 1000 {
			head, tail = "REPLACE("+head, tail+", '"+string(u)+"', '"+string(r)+"')"
		}
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
	var l []string
	var a []any
	for _, c := range cols {
		l, a = append(l, head+c+tail+` LIKE ? ESCAPE '\'`), append(a, like)
	}
	return "(" + strings.Join(l, " OR ") + ")", a
}

const playbackColumns = `"Id", "UserId", "ItemId", "SeriesId", "Kind", "Name", "SeriesName", "Season", "Episode", "Client", "Device", "Method", "Detail", "DateStarted", "DateEnded",
	"PlaySeconds", "StartTicks", "PositionTicks", "RunTimeTicks", "IsCompleted", "Source"`

func scanPlayback(r interface{ Scan(...any) error }) (*Playback, error) {
	p := &Playback{}
	err := r.Scan(&p.ID, &p.UserID, &p.ItemID, &p.SeriesID, &p.Kind, &p.Name, &p.SeriesName, &p.Season, &p.Episode, &p.Client, &p.Device, &p.Method, &p.Detail, &p.Started, &p.Ended,
		&p.Seconds, &p.StartTicks, &p.PositionTicks, &p.RunTimeTicks, &p.Completed, &p.Source)
	p.Millis = p.Seconds * 1000
	return p, err
}

// Playbacks liefert Wiedergaben in zeitlicher Reihenfolge.
func (s *Store) Playbacks(ctx context.Context, f PlaybackFilter) ([]*Playback, error) {
	w, a := f.where(s.DB.Dialect())
	q := `SELECT ` + playbackColumns + ` FROM "InstantPlaybacks"` + w + ` ORDER BY "DateStarted"`
	if f.Newest {
		q += " DESC"
	}
	q += `, "Id"`
	if f.Limit > 0 {
		q += " LIMIT ? OFFSET ?"
		a = append(a, f.Limit, f.Start)
	}
	var l []*Playback
	return l, s.each(ctx, q, a, func(r *sql.Rows) error {
		p, err := scanPlayback(r)
		l = append(l, p)
		return err
	})
}

// PlaybackCount zählt Wiedergaben.
func (s *Store) PlaybackCount(ctx context.Context, f PlaybackFilter) (n int, err error) {
	w, a := f.where(s.DB.Dialect())
	return n, s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "InstantPlaybacks"`+w, a...).Scan(&n)
}

// PlaybackClients nennt alle Programme, mit denen etwas gesehen wurde.
func (s *Store) PlaybackClients(ctx context.Context) ([]string, error) {
	var l []string
	return l, s.each(ctx, `SELECT DISTINCT "Client" FROM "InstantPlaybacks" WHERE "Client" <> '' ORDER BY "Client"`, nil, func(r *sql.Rows) error {
		var n string
		err := r.Scan(&n)
		l = append(l, n)
		return err
	})
}

// LastPlayback liefert die jüngste Wiedergabe eines Titels durch einen Benutzer, wenn sie nicht vor since endete; sonst nil.
func (s *Store) LastPlayback(ctx context.Context, user, item dto.ID, since time.Time) (*Playback, error) {
	p, err := scanPlayback(s.DB.QueryRow(ctx, `SELECT `+playbackColumns+` FROM "InstantPlaybacks" WHERE "ItemId" = ? AND "UserId" = ? AND "DateEnded" >= ? ORDER BY "DateEnded" DESC LIMIT 1`,
		item, user, dto.At(since)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

const savePlayback = `INSERT INTO "InstantPlaybacks" (` + playbackColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT ("Id") DO UPDATE SET "Client" = excluded."Client", "Device" = excluded."Device", "Method" = excluded."Method", "Detail" = excluded."Detail", "DateEnded" = excluded."DateEnded",
	"PlaySeconds" = excluded."PlaySeconds", "PositionTicks" = excluded."PositionTicks", "RunTimeTicks" = excluded."RunTimeTicks", "IsCompleted" = excluded."IsCompleted"`

// SavePlaybacks legt Wiedergaben an oder schreibt sie fort, alle oder keine.
func (s *Store) SavePlaybacks(ctx context.Context, l ...*Playback) error {
	return s.DB.Tx(ctx, func(t *db.Tx) error {
		for _, p := range l {
			if _, err := t.Exec(ctx, savePlayback, p.ID, p.UserID, p.ItemID, p.SeriesID, string(p.Kind), p.Name, p.SeriesName, p.Season, p.Episode, p.Client, p.Device, p.Method, p.Detail,
				p.Started, p.Ended, p.Seconds, p.StartTicks, p.PositionTicks, p.RunTimeTicks, p.Completed, p.Source); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeletePlaybacks löscht Wiedergaben: eine bestimmte, alle vor einem Zeitpunkt oder (beides leer) sämtliche.
func (s *Store) DeletePlaybacks(ctx context.Context, id dto.ID, before time.Time) (int64, error) {
	q, a := `DELETE FROM "InstantPlaybacks"`, []any{}
	switch {
	case !id.IsEmpty():
		q, a = q+` WHERE "Id" = ?`, append(a, id)
	case !before.IsZero():
		q, a = q+` WHERE "DateEnded" < ?`, append(a, dto.At(before))
	}
	r, err := s.DB.Exec(ctx, q, a...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// LoggedPlayback ist der Beginn oder das Ende einer Wiedergabe im Aktivitätsprotokoll.
type LoggedPlayback struct {
	Date       dto.Time
	User, Item dto.ID
	Stop       bool
}

// LoggedPlaybacks liest Wiedergaben aus dem Aktivitätsprotokoll, älteste zuerst.
func (s *Store) LoggedPlaybacks(ctx context.Context, after time.Time) (l []LoggedPlayback, err error) {
	return l, s.each(ctx, `SELECT "DateCreated", "UserId", "ItemId", "Type" FROM "ActivityLogs" WHERE "Type" IN ('VideoPlayback', 'VideoPlaybackStopped', 'AudioPlayback', 'AudioPlaybackStopped')
		AND "ItemId" IS NOT NULL AND "DateCreated" > ? ORDER BY "DateCreated", "Id"`, []any{dto.At(after)}, func(r *sql.Rows) error {
		var p LoggedPlayback
		var item, kind string
		if err := r.Scan(&p.Date, &p.User, &item, &kind); err != nil {
			return err
		}
		id, err := dto.ParseID(item)
		if err != nil {
			return nil
		}
		p.Item, p.Stop = id, strings.HasSuffix(kind, "Stopped")
		l = append(l, p)
		return nil
	})
}

// PlayState ist der Stand eines Titels bei einem Benutzer, wie Jellyfin ihn führt.
type PlayState struct {
	Item, User dto.ID
	Position   int64
	Plays      int
	Played     bool
	Last       dto.Time
}

// PlayStates liefert die Stände, an denen etwas gesehen wurde: eines Titels oder (leer) aller seit since.
func (s *Store) PlayStates(ctx context.Context, item dto.ID, since time.Time) (l []PlayState, err error) {
	q, a := `"LastPlayedDate" >= ?`, []any{dto.At(since)}
	if !item.IsEmpty() {
		q, a = `"ItemId" = ? AND ("Played" OR "PlayCount" > 0 OR "PlaybackPositionTicks" > 0)`, []any{item}
	}
	return l, s.each(ctx, `SELECT "ItemId", "UserId", "PlaybackPositionTicks", "PlayCount", "Played", "LastPlayedDate" FROM "UserData" WHERE `+q, a, func(r *sql.Rows) error {
		var p PlayState
		if err := r.Scan(&p.Item, &p.User, &p.Position, &p.Plays, &p.Played, &p.Last); err != nil {
			return err
		}
		l = append(l, p)
		return nil
	})
}

// Untouched ist ein Film oder eine Serie, die noch nie jemand angefangen hat.
type Untouched struct {
	ID      dto.ID
	Name    string
	Year    *int
	Files   int
	Size    int64
	Created dto.Time
}

// Untouched sucht nie gesehene Titel einer Art (Movie oder Series). Bei Serien zählt jede Folge.
func (s *Store) Untouched(ctx context.Context, kind Kind) ([]*Untouched, error) {
	seen := map[dto.ID]bool{}
	for _, q := range []string{`SELECT DISTINCT "ItemId" FROM "UserData" WHERE "Played" OR "PlayCount" > 0 OR "PlaybackPositionTicks" > 0`, `SELECT DISTINCT "ItemId" FROM "InstantPlaybacks"`,
		`SELECT DISTINCT "SeriesId" FROM "InstantPlaybacks"`} {
		if err := s.each(ctx, q, nil, func(r *sql.Rows) error {
			var id dto.ID
			err := r.Scan(&id)
			seen[id] = true
			return err
		}); err != nil {
			return nil, err
		}
	}
	m := map[dto.ID]*Untouched{}
	var order []dto.ID
	if err := s.each(ctx, `SELECT "Id", "Name", "ProductionYear", "Size", "DateCreated" FROM "BaseItems" WHERE "Type" = ? AND "PrimaryVersionId" IS NULL AND "OwnerId" IS NULL ORDER BY "SortName"`,
		[]any{TypeName(kind)}, func(r *sql.Rows) error {
			u := &Untouched{Files: 1}
			var name sql.NullString
			var size sql.NullInt64
			if err := r.Scan(&u.ID, &name, &u.Year, &size, &u.Created); err != nil {
				return err
			}
			if u.Name, u.Size = name.String, size.Int64; seen[u.ID] {
				return nil
			}
			m[u.ID] = u
			order = append(order, u.ID)
			return nil
		}); err != nil {
		return nil, err
	}
	if kind == dto.BaseItemKindSeries {
		for _, u := range m {
			u.Files, u.Size = 0, 0
		}
		if err := s.each(ctx, `SELECT "Id", "SeriesId", "Size" FROM "BaseItems" WHERE "Type" = ? AND "SeriesId" IS NOT NULL AND NOT "IsVirtualItem"`, []any{TypeName(dto.BaseItemKindEpisode)}, func(r *sql.Rows) error {
			var id, series dto.ID
			var size sql.NullInt64
			if err := r.Scan(&id, &series, &size); err != nil {
				return err
			}
			if u := m[series]; u != nil && seen[id] {
				delete(m, series)
			} else if u != nil {
				u.Files++
				u.Size += size.Int64
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	l := make([]*Untouched, 0, len(m))
	for _, id := range order {
		if u := m[id]; u != nil && u.Files > 0 {
			l = append(l, u)
		}
	}
	return l, nil
}
