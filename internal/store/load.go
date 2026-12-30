package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// itemColumns: Reihenfolge muss zu scanItem und itemValues passen.
var itemColumns = []string{
	"Id", "Type", "ParentId", "TopParentId", "OwnerId", "ChannelId", "SeriesId", "SeasonId", "PrimaryVersionId",
	"Name", "SortName", "ForcedSortName", "CleanName", "OriginalTitle", "OriginalLanguage", "Path", "Overview", "Tagline",
	"OfficialRating", "CustomRating", "InheritedParentalRatingValue", "InheritedParentalRatingSubValue", "CommunityRating", "CriticRating",
	"Genres", "Studios", "Tags", "ProductionLocations", "Artists", "AlbumArtists", "Album",
	"IndexNumber", "ParentIndexNumber", "ProductionYear", "PremiereDate", "EndDate", "StartDate", "DateCreated", "DateModified",
	"DateLastRefreshed", "DateLastSaved", "DateLastMediaAdded", "RunTimeTicks", "Size", "TotalBitrate", "Width", "Height",
	"MediaType", "ExtraType", "IsFolder", "IsInMixedFolder", "IsLocked", "IsVirtualItem", "IsMovie", "IsSeries", "IsRepeat",
	"SeriesName", "SeasonName", "PresentationUniqueKey", "SeriesPresentationUniqueKey", "PreferredMetadataLanguage",
	"PreferredMetadataCountryCode", "ExternalId", "ExternalSeriesId", "ExternalServiceId", "EpisodeTitle", "ShowId",
	"LUFS", "NormalizationGain", "UnratedType", "Data",
}

func columnList(alias string) string {
	t := make([]string, len(itemColumns))
	for i, c := range itemColumns {
		t[i] = alias + `"` + c + `"`
	}
	return strings.Join(t, ", ")
}

var selectItem = `SELECT ` + columnList("e.") + ` FROM "BaseItems" e `

// str liest NULL als leeren Text.
type str struct{ p *string }

func (s str) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		*s.p = ""
	case string:
		*s.p = x
	case []byte:
		*s.p = string(x)
	default:
		return errors.New("Text erwartet")
	}
	return nil
}

type list struct{ p *[]string }

func (l list) Scan(v any) error {
	var t string
	if err := (str{&t}).Scan(v); err != nil {
		return err
	}
	*l.p = splitList(t)
	return nil
}

// number liest NULL als 0.
type number struct{ p *int }

func (n number) Scan(v any) error {
	var x sql.NullInt64
	if err := x.Scan(v); err != nil {
		return err
	}
	*n.p = int(x.Int64)
	return nil
}

var extraTypes = dto.ExtraType("").Values()

func (s *Store) scanItem(r interface{ Scan(...any) error }) (*Item, error) {
	i := &Item{}
	var typ, media, data string
	var extra *int
	err := r.Scan(&i.ID, &typ, &i.ParentID, &i.TopParentID, &i.OwnerID, &i.ChannelID, &i.SeriesID, &i.SeasonID, &i.PrimaryVersionID,
		str{&i.Name}, str{&i.SortName}, str{&i.ForcedSortName}, str{&i.CleanName}, str{&i.OriginalTitle}, str{&i.OriginalLanguage}, str{&i.Path}, str{&i.Overview}, str{&i.Tagline},
		str{&i.OfficialRating}, str{&i.CustomRating}, &i.InheritedParentalRating, &i.InheritedParentalSubRating, &i.CommunityRating, &i.CriticRating,
		list{&i.Genres}, list{&i.Studios}, list{&i.Tags}, list{&i.ProductionLocations}, list{&i.Artists}, list{&i.AlbumArtists}, str{&i.Album},
		&i.IndexNumber, &i.ParentIndexNumber, &i.ProductionYear, &i.PremiereDate, &i.EndDate, &i.StartDate, &i.DateCreated, &i.DateModified,
		&i.DateLastRefreshed, &i.DateLastSaved, &i.DateLastMediaAdded, &i.RunTimeTicks, &i.Size, &i.TotalBitrate, number{&i.Width}, number{&i.Height},
		str{&media}, &extra, &i.IsFolder, &i.IsInMixedFolder, &i.IsLocked, &i.IsVirtualItem, &i.IsMovie, &i.IsSeries, &i.IsRepeat,
		str{&i.SeriesName}, str{&i.SeasonName}, str{&i.PresentationUniqueKey}, str{&i.SeriesPresentationUniqueKey}, str{&i.PreferredMetadataLanguage},
		str{&i.PreferredMetadataCountryCode}, str{&i.ExternalID}, str{&i.ExternalSeriesID}, str{&i.ExternalServiceID}, str{&i.EpisodeTitle}, str{&i.ShowID},
		&i.LUFS, &i.NormalizationGain, str{&i.UnratedType}, str{&data})
	if err != nil {
		return nil, err
	}
	i.Kind = KindOf(typ)
	i.MediaType = dto.MediaType(media)
	i.Path = s.expandPath(i.Path)
	if extra != nil && *extra >= 0 && *extra < len(extraTypes) {
		i.ExtraType = dto.P(dto.ExtraType(extraTypes[*extra]))
	}
	if data != "" {
		decodeData(data, i)
	}
	return i, nil
}

var dataFields = dto.FieldsOf(reflect.TypeFor[ItemData]())

// decodeData trennt bekannte Felder von solchen, die nur aufbewahrt werden. Ein einzelnes unlesbares Feld
// verdirbt nicht den ganzen Eintrag.
func decodeData(data string, i *Item) {
	var roh map[string]json.RawMessage
	if json.Unmarshal([]byte(data), &roh) != nil {
		return
	}
	v := reflect.ValueOf(&i.Data).Elem()
	for k, w := range roh {
		if n, ok := dataFields[strings.ToLower(k)]; ok {
			if json.Unmarshal(w, v.Field(n).Addr().Interface()) == nil {
				continue
			}
		}
		if i.Extra == nil {
			i.Extra = map[string]json.RawMessage{}
		}
		i.Extra[k] = w
	}
}

// Load beschreibt, welche Nebentabellen mitgelesen werden.
type Load struct {
	Providers, Images, Locked, Links bool
}

// LoadAll liest alles, was zum Speichern eines Eintrags nötig ist.
var LoadAll = Load{true, true, true, true}

// Item liest einen Eintrag samt Nebentabellen; nil, wenn es ihn nicht gibt.
func (s *Store) Item(ctx context.Context, id dto.ID) (*Item, error) {
	if id.IsEmpty() || id == PlaceholderID {
		return nil, nil
	}
	l, err := s.Items(ctx, []dto.ID{id}, LoadAll)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// Items liest Einträge in der Reihenfolge der IDs; fehlende werden ausgelassen.
func (s *Store) Items(ctx context.Context, ids []dto.ID, l Load) ([]*Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	in, arg := db.InIDs(s.DB.Dialect(), `e."Id"`, ids)
	gefunden, err := s.queryItems(ctx, `WHERE `+in, arg)
	if err != nil {
		return nil, err
	}
	m := make(map[dto.ID]*Item, len(gefunden))
	for _, i := range gefunden {
		m[i.ID] = i
	}
	r := make([]*Item, 0, len(gefunden))
	for _, id := range ids {
		if i := m[id]; i != nil {
			r = append(r, i)
		}
	}
	return r, s.fill(ctx, m, l)
}

// queryItems liest Einträge mit einer Bedingung über e (BaseItems); Einträge unbekannter Art entfallen.
func (s *Store) queryItems(ctx context.Context, where string, args ...any) ([]*Item, error) {
	rows, err := s.DB.Query(ctx, selectItem+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var r []*Item
	for rows.Next() {
		i, err := s.scanItem(rows)
		if err != nil {
			return nil, err
		}
		if i.Kind != "" {
			r = append(r, i)
		}
	}
	return r, rows.Err()
}

// fill ergänzt die Nebentabellen mit je einer Abfrage für alle Einträge.
func (s *Store) fill(ctx context.Context, m map[dto.ID]*Item, l Load) error {
	if len(m) == 0 {
		return nil
	}
	ids := make([]dto.ID, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	d := s.DB.Dialect()
	in, arg := db.InIDs(d, `"ItemId"`, ids)
	if l.Providers {
		if err := s.each(ctx, `SELECT "ItemId", "ProviderId", "ProviderValue" FROM "BaseItemProviders" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
			var id dto.ID
			var k, v string
			if err := r.Scan(&id, &k, &v); err != nil {
				return err
			}
			i := m[id]
			if i.ProviderIDs == nil {
				i.ProviderIDs = map[string]string{}
			}
			i.ProviderIDs[k] = v
			return nil
		}); err != nil {
			return err
		}
	}
	if l.Images {
		if err := s.each(ctx, `SELECT "ItemId", "ImageType", "Path", "DateModified", "Width", "Height", "Blurhash" FROM "BaseItemImageInfos" WHERE `+in+` ORDER BY "ItemId", "ImageType", "Id"`, []any{arg}, func(r *sql.Rows) error {
			var id dto.ID
			var b Image
			var t int
			var hash []byte
			if err := r.Scan(&id, &t, &b.Path, &b.DateModified, &b.Width, &b.Height, &hash); err != nil {
				return err
			}
			if t < 0 || t >= len(imageTypes) {
				return nil
			}
			b.Type, b.Path, b.BlurHash = dto.ImageType(imageTypes[t]), s.expandPath(b.Path), string(hash)
			m[id].Images = append(m[id].Images, b)
			return nil
		}); err != nil {
			return err
		}
	}
	if l.Locked {
		if err := s.each(ctx, `SELECT "ItemId", "Id" FROM "BaseItemMetadataFields" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
			var id dto.ID
			var f int
			if err := r.Scan(&id, &f); err != nil {
				return err
			}
			if f >= 0 && f < len(metadataFields) {
				m[id].LockedFields = append(m[id].LockedFields, dto.MetadataField(metadataFields[f]))
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if l.Links {
		inP, argP := db.InIDs(d, `"ParentId"`, ids)
		if err := s.each(ctx, `SELECT "ParentId", "ChildId", "ChildType" FROM "LinkedChildren" WHERE `+inP+` ORDER BY "ParentId", "SortOrder"`, []any{argP}, func(r *sql.Rows) error {
			var id dto.ID
			var k Link
			if err := r.Scan(&id, &k.ItemID, &k.Type); err != nil {
				return err
			}
			m[id].Links = append(m[id].Links, k)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) each(ctx context.Context, q string, args []any, f func(*sql.Rows) error) error {
	defer s.DB.Slow(q, time.Now())
	return each(ctx, s.DB, q, args, f)
}

func each(ctx context.Context, d db.Querier, q string, args []any, f func(*sql.Rows) error) error {
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) ids(ctx context.Context, q string, args ...any) ([]dto.ID, error) {
	var l []dto.ID
	err := s.each(ctx, q, args, func(r *sql.Rows) error {
		var id dto.ID
		if err := r.Scan(&id); err != nil {
			return err
		}
		l = append(l, id)
		return nil
	})
	return l, err
}
