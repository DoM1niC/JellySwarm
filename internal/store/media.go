package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var streamTypes = dto.MediaStreamType("").Values()

// streamColumns ordnet Spalten von MediaStreamInfos den Feldern von dto.MediaStream zu.
var streamColumns = func() [][2]string {
	l := [][2]string{{"StreamIndex", "Index"}, {"IsAvc", "IsAVC"}}
	for _, c := range strings.Fields(`AspectRatio AverageFrameRate BitDepth BitRate BlPresentFlag ChannelLayout Channels Codec CodecTag CodecTimeBase
		ColorPrimaries ColorSpace ColorTransfer Comment DvBlSignalCompatibilityId DvLevel DvProfile DvVersionMajor DvVersionMinor ElPresentFlag Height
		IsAnamorphic IsDefault IsExternal IsForced IsHearingImpaired IsInterlaced Language Level NalLengthSize Path PixelFormat Profile RealFrameRate
		RefFrames Rotation RpuPresentFlag SampleRate TimeBase Title Width Hdr10PlusPresentFlag IsOriginal`) {
		l = append(l, [2]string{c, c})
	}
	return l
}()

var (
	streamFields = func() []int {
		t := reflect.TypeFor[dto.MediaStream]()
		l := make([]int, len(streamColumns))
		for i, c := range streamColumns {
			f, ok := t.FieldByName(c[1])
			if !ok {
				panic("Feld fehlt: " + c[1])
			}
			l[i] = f.Index[0]
		}
		return l
	}()
	streamColumnList = func() string {
		l := []string{`"ItemId"`, `"StreamType"`}
		for _, c := range streamColumns {
			l = append(l, `"`+c[0]+`"`)
		}
		return strings.Join(l, ", ")
	}()
	insertStream = `INSERT INTO "MediaStreamInfos" (` + streamColumnList + `) VALUES (` + strings.TrimSuffix(strings.Repeat("?, ", len(streamColumns)+2), ", ") + `)`
)

// Streams liest die Spuren mehrerer Einträge, sortiert nach Index. Abgeleitete Felder (DisplayTitle, VideoRange …) füllt der Aufrufer.
func (s *Store) Streams(ctx context.Context, ids ...dto.ID) (map[dto.ID][]dto.MediaStream, error) {
	m := make(map[dto.ID][]dto.MediaStream, len(ids))
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	err := s.each(ctx, `SELECT `+streamColumnList+` FROM "MediaStreamInfos" WHERE `+in+` ORDER BY "ItemId", "StreamIndex"`, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var typ int
		var st dto.MediaStream
		ziele := []any{&id, &typ}
		v := reflect.ValueOf(&st).Elem()
		for _, f := range streamFields {
			switch p := v.Field(f).Addr().Interface().(type) {
			case *string:
				ziele = append(ziele, str{p})
			case *bool:
				ziele = append(ziele, flag{p})
			default:
				ziele = append(ziele, p)
			}
		}
		if err := r.Scan(ziele...); err != nil {
			return err
		}
		if typ < 0 || typ >= len(streamTypes) {
			return nil
		}
		st.Type = dto.MediaStreamType(streamTypes[typ])
		st.Path = s.expandPath(st.Path)
		m[id] = append(m[id], st)
		return nil
	})
	return m, err
}

// flag liest NULL als false.
type flag struct{ p *bool }

func (f flag) Scan(v any) error {
	var b sql.NullBool
	if err := b.Scan(v); err != nil {
		return err
	}
	*f.p = b.Bool
	return nil
}

// SaveStreams ersetzt die Spuren eines Eintrags.
func (s *Store) SaveStreams(ctx context.Context, id dto.ID, l []dto.MediaStream) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "MediaStreamInfos" WHERE "ItemId" = ?`, id); err != nil {
			return err
		}
		gesehen := map[int]bool{}
		for x := range l {
			st := l[x]
			typ := slices.Index(streamTypes, string(st.Type))
			if typ < 0 || gesehen[st.Index] {
				continue
			}
			gesehen[st.Index] = true
			st.Path = s.storedPath(st.Path)
			werte := []any{id, typ}
			v := reflect.ValueOf(&st).Elem()
			for _, f := range streamFields {
				w := v.Field(f).Interface()
				if t, ok := w.(string); ok {
					w = nullStr(t)
				}
				werte = append(werte, w)
			}
			if _, err := tx.Exec(ctx, insertStream, werte...); err != nil {
				return err
			}
		}
		return nil
	})
}

// Attachments liest die Anhänge (Schriften usw.) eines Eintrags.
func (s *Store) Attachments(ctx context.Context, id dto.ID) ([]dto.MediaAttachment, error) {
	var l []dto.MediaAttachment
	err := s.each(ctx, `SELECT "Index", "Codec", "CodecTag", "Comment", "Filename", "MimeType" FROM "AttachmentStreamInfos" WHERE "ItemId" = ? ORDER BY "Index"`, []any{id}, func(r *sql.Rows) error {
		var a dto.MediaAttachment
		err := r.Scan(&a.Index, str{&a.Codec}, str{&a.CodecTag}, str{&a.Comment}, str{&a.FileName}, str{&a.MimeType})
		l = append(l, a)
		return err
	})
	return l, err
}

// SaveAttachments ersetzt die Anhänge eines Eintrags.
func (s *Store) SaveAttachments(ctx context.Context, id dto.ID, l []dto.MediaAttachment) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "AttachmentStreamInfos" WHERE "ItemId" = ?`, id); err != nil {
			return err
		}
		for _, a := range l {
			if _, err := tx.Exec(ctx, `INSERT INTO "AttachmentStreamInfos" ("ItemId", "Index", "Codec", "CodecTag", "Comment", "Filename", "MimeType") VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				id, a.Index, nullStr(a.Codec), nullStr(a.CodecTag), nullStr(a.Comment), nullStr(a.FileName), nullStr(a.MimeType)); err != nil {
				return err
			}
		}
		return nil
	})
}

// Chapters liest die Kapitel mehrerer Einträge.
func (s *Store) Chapters(ctx context.Context, ids ...dto.ID) (map[dto.ID][]Chapter, error) {
	m := map[dto.ID][]Chapter{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	err := s.each(ctx, `SELECT "ItemId", "StartPositionTicks", "Name", "ImagePath", "ImageDateModified" FROM "Chapters" WHERE `+in+` ORDER BY "ItemId", "ChapterIndex"`, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var c Chapter
		err := r.Scan(&id, &c.StartPositionTicks, str{&c.Name}, str{&c.ImagePath}, &c.ImageDateModified)
		c.ImagePath = s.expandPath(c.ImagePath)
		m[id] = append(m[id], c)
		return err
	})
	return m, err
}

// SaveChapters ersetzt die Kapitel eines Eintrags.
func (s *Store) SaveChapters(ctx context.Context, id dto.ID, l []Chapter) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "Chapters" WHERE "ItemId" = ?`, id); err != nil {
			return err
		}
		for n, c := range l {
			if _, err := tx.Exec(ctx, `INSERT INTO "Chapters" ("ItemId", "ChapterIndex", "StartPositionTicks", "Name", "ImagePath", "ImageDateModified") VALUES (?, ?, ?, ?, ?, ?)`,
				id, n, c.StartPositionTicks, nullStr(c.Name), nullStr(s.storedPath(c.ImagePath)), c.ImageDateModified); err != nil {
				return err
			}
		}
		return nil
	})
}

// People liest die Mitwirkenden mehrerer Einträge in der Reihenfolge der Anzeige.
func (s *Store) People(ctx context.Context, ids ...dto.ID) (map[dto.ID][]Person, error) {
	m := map[dto.ID][]Person{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `m."ItemId"`, ids)
	err := s.each(ctx, `SELECT m."ItemId", p."Id", p."Name", p."PersonType", m."Role", m."SortOrder" FROM "PeopleBaseItemMap" m JOIN "Peoples" p ON p."Id" = m."PeopleId" WHERE `+in+` ORDER BY m."ItemId", m."ListOrder"`, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var p Person
		var typ string
		err := r.Scan(&id, &p.ID, &p.Name, str{&typ}, str{&p.Role}, &p.SortOrder)
		p.Type = dto.PersonKind(typ)
		m[id] = append(m[id], p)
		return err
	})
	return m, err
}

// SavePeople ersetzt die Mitwirkenden eines Eintrags; doppelte Nennungen entfallen.
func (s *Store) SavePeople(ctx context.Context, id dto.ID, l []Person) error {
	type schl struct{ name, typ, role string }
	gesehen := map[schl]bool{}
	var neu []Person
	for _, p := range l {
		p.Name, p.Role = strings.TrimSpace(p.Name), strings.TrimSpace(p.Role)
		if p.Type == "" {
			p.Type = dto.PersonKindUnknown
		}
		k := schl{strings.ToLower(p.Name), string(p.Type), strings.ToLower(p.Role)}
		if p.Name == "" || gesehen[k] {
			continue
		}
		gesehen[k] = true
		neu = append(neu, p)
	}
	alte, err := s.People(ctx, id)
	if err != nil {
		return err
	}
	if slices.EqualFunc(alte[id], neu, func(a, b Person) bool {
		return strings.EqualFold(a.Name, b.Name) && a.Type == b.Type && strings.EqualFold(a.Role, b.Role) && ptrEqual(a.SortOrder, b.SortOrder)
	}) {
		return nil
	}
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		var weg []dto.ID
		for _, p := range alte[id] {
			weg = append(weg, p.ID)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "PeopleBaseItemMap" WHERE "ItemId" = ?`, id); err != nil {
			return err
		}
		for n, p := range neu {
			pid, err := personID(ctx, tx, p)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO "PeopleBaseItemMap" ("ItemId", "PeopleId", "Role", "ListOrder", "SortOrder") VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, id, pid, p.Role, n, p.SortOrder); err != nil {
				return err
			}
		}
		return deleteUnusedPeople(ctx, tx, weg)
	})
}

// personID sucht über den Index auf lower(Name); SQLite kann nur ASCII kleinschreiben, daher zusätzlich der genaue Name.
func personID(ctx context.Context, tx *db.Tx, p Person) (dto.ID, error) {
	var id dto.ID
	err := tx.QueryRow(ctx, `SELECT "Id" FROM "Peoples" WHERE lower("Name") = lower(?) AND "PersonType" = ? LIMIT 1`, p.Name, string(p.Type)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id = dto.NewID()
		_, err = tx.Exec(ctx, `INSERT INTO "Peoples" ("Id", "Name", "PersonType") VALUES (?, ?, ?)`, id, nullStr(p.Name), string(p.Type))
	}
	return id, err
}

func ptrEqual[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

var segmentTypes = dto.MediaSegmentType("").Values()

// Segment ist ein Abschnitt (Vorspann, Abspann …) samt Herkunft.
type Segment struct {
	dto.MediaSegmentDto
	Provider string
}

// Segments liest die Abschnitte eines Eintrags.
func (s *Store) Segments(ctx context.Context, id dto.ID) ([]Segment, error) {
	var l []Segment
	err := s.each(ctx, `SELECT "Id", "ItemId", "StartTicks", "EndTicks", "Type", "SegmentProviderId" FROM "MediaSegments" WHERE "ItemId" = ? ORDER BY "StartTicks"`, []any{id}, func(r *sql.Rows) error {
		var g Segment
		var t int
		if err := r.Scan(&g.Id, &g.ItemId, &g.StartTicks, &g.EndTicks, &t, &g.Provider); err != nil {
			return err
		}
		if t >= 0 && t < len(segmentTypes) {
			g.Type = dto.MediaSegmentType(segmentTypes[t])
			l = append(l, g)
		}
		return nil
	})
	return l, err
}

// SaveSegments ersetzt die Abschnitte eines Anbieters.
func (s *Store) SaveSegments(ctx context.Context, id dto.ID, provider string, l []dto.MediaSegmentDto) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "MediaSegments" WHERE "ItemId" = ? AND "SegmentProviderId" = ?`, id, provider); err != nil {
			return err
		}
		for _, g := range l {
			if _, err := tx.Exec(ctx, `INSERT INTO "MediaSegments" ("Id", "ItemId", "StartTicks", "EndTicks", "Type", "SegmentProviderId") VALUES (?, ?, ?, ?, ?, ?)`,
				dto.NewID(), id, g.StartTicks, g.EndTicks, max(0, slices.Index(segmentTypes, string(g.Type))), provider); err != nil {
				return err
			}
		}
		return nil
	})
}

// Trickplay liest die Vorschau-Kacheln mehrerer Einträge (Breite → Angaben).
func (s *Store) Trickplay(ctx context.Context, ids ...dto.ID) (map[dto.ID]map[int]dto.TrickplayInfoDto, error) {
	m := map[dto.ID]map[int]dto.TrickplayInfoDto{}
	if len(ids) == 0 {
		return m, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"ItemId"`, ids)
	err := s.each(ctx, `SELECT "ItemId", "Width", "Height", "TileWidth", "TileHeight", "ThumbnailCount", "Interval", "Bandwidth" FROM "TrickplayInfos" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var t dto.TrickplayInfoDto
		err := r.Scan(&id, &t.Width, &t.Height, &t.TileWidth, &t.TileHeight, &t.ThumbnailCount, &t.Interval, &t.Bandwidth)
		if m[id] == nil {
			m[id] = map[int]dto.TrickplayInfoDto{}
		}
		m[id][t.Width] = t
		return err
	})
	return m, err
}

// SaveTrickplay schreibt die Angaben zu einer Kachelbreite.
func (s *Store) SaveTrickplay(ctx context.Context, id dto.ID, t dto.TrickplayInfoDto) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO "TrickplayInfos" ("ItemId", "Width", "Height", "TileWidth", "TileHeight", "ThumbnailCount", "Interval", "Bandwidth") VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT ("ItemId", "Width") DO UPDATE SET "Height" = excluded."Height", "TileWidth" = excluded."TileWidth", "TileHeight" = excluded."TileHeight",
		"ThumbnailCount" = excluded."ThumbnailCount", "Interval" = excluded."Interval", "Bandwidth" = excluded."Bandwidth"`,
		id, t.Width, t.Height, t.TileWidth, t.TileHeight, t.ThumbnailCount, t.Interval, t.Bandwidth)
	return err
}

// DeleteTrickplay entfernt alle Angaben eines Eintrags.
func (s *Store) DeleteTrickplay(ctx context.Context, id dto.ID) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "TrickplayInfos" WHERE "ItemId" = ?`, id)
	return err
}

// Keyframes liest die gespeicherten Schlüsselbilder; ok ist false, wenn es keine gibt.
func (s *Store) Keyframes(ctx context.Context, id dto.ID) (duration int64, ticks []int64, ok bool) {
	var t string
	if s.DB.QueryRow(ctx, `SELECT "TotalDuration", "KeyframeTicks" FROM "KeyframeData" WHERE "ItemId" = ?`, id).Scan(&duration, str{&t}) != nil {
		return 0, nil, false
	}
	return duration, ticks, json.Unmarshal([]byte(t), &ticks) == nil
}

// SaveKeyframes speichert die Schlüsselbilder.
func (s *Store) SaveKeyframes(ctx context.Context, id dto.ID, duration int64, ticks []int64) error {
	b, err := json.Marshal(ticks)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO "KeyframeData" ("ItemId", "TotalDuration", "KeyframeTicks") VALUES (?, ?, ?) ON CONFLICT ("ItemId") DO UPDATE SET "TotalDuration" = excluded."TotalDuration", "KeyframeTicks" = excluded."KeyframeTicks"`, id, duration, string(b))
	return err
}
