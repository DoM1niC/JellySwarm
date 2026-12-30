package api

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// backupTables beschreibt die Tabellen in der Reihenfolge des Originals (Eigenschaften von JellyfinDbContext): Eltern stehen nicht immer vor
// Kindern. Die Felder folgen den Klassen; nach dem Doppelpunkt steht die Art (ohne Angabe Text):
// i Ganzzahl oder Aufzählung, b Wahrheitswert, g GUID, t Zeit, f float, d double, x Bytes, k Liste von Zahlen, 0 und l Verweise auf
// andere Klassen, die das Original immer leer schreibt (null bzw. []) und beim Lesen verlangt.
var backupTables = [][2]string{
	{"AccessSchedules", "Id:i UserId:g DayOfWeek:i StartHour:d EndHour:d"},
	{"ActivityLogs", "Id:i Name Overview ShortOverview Type UserId:g ItemId DateCreated:t LogSeverity:i RowVersion:i"},
	{"ApiKeys", "Id:i DateCreated:t DateLastActivity:t Name AccessToken"},
	{"Devices", "Id:i UserId:g AccessToken AppName AppVersion DeviceName DeviceId IsActive:b DateCreated:t DateModified:t DateLastActivity:t User:0"},
	{"DeviceOptions", "Id:i DeviceId CustomName"},
	{"DisplayPreferences", "Id:i UserId:g ItemId:g Client ShowSidebar:b ShowBackdrop:b ScrollDirection:i IndexBy:i SkipForwardLength:i SkipBackwardLength:i ChromecastVersion:i EnableNextVideoInfoOverlay:b DashboardTheme TvHome HomeSections:l"},
	{"ImageInfos", "Id:i UserId:g Path LastModified:t"},
	{"ItemDisplayPreferences", "Id:i UserId:g ItemId:g Client ViewType:i RememberIndexing:b IndexBy:i RememberSorting:b SortBy SortOrder:i"},
	{"CustomItemDisplayPreferences", "Id:i UserId:g ItemId:g Client Key Value"},
	{"Permissions", "Id:i UserId:g Kind:i Value:b RowVersion:i"},
	{"Preferences", "Id:i UserId:g Kind:i Value RowVersion:i"},
	{"Users", "Id:g Username NormalizedUsername Password MustUpdatePassword:b AudioLanguagePreference AuthenticationProviderId PasswordResetProviderId InvalidLoginAttemptCount:i LastActivityDate:t LastLoginDate:t LoginAttemptsBeforeLockout:i MaxActiveSessions:i SubtitleMode:i PlayDefaultAudioTrack:b SubtitleLanguagePreference DisplayMissingEpisodes:b DisplayCollectionsView:b EnableLocalPassword:b HidePlayedInLatest:b RememberAudioSelections:b RememberSubtitleSelections:b EnableNextEpisodeAutoPlay:b EnableAutoLogin:b EnableUserPreferenceAccess:b MaxParentalRatingScore:i MaxParentalRatingSubScore:i RemoteClientBitrateLimit:i InternalId:i ProfileImage:0 DisplayPreferences:l SyncPlayAccess:i CastReceiverId RowVersion:i AccessSchedules:l ItemDisplayPreferences:l Permissions:l Preferences:l"},
	{"TrickplayInfos", "ItemId:g Width:i Height:i TileWidth:i TileHeight:i ThumbnailCount:i Interval:i Bandwidth:i"},
	{"MediaSegments", "Id:g ItemId:g Type:i EndTicks:i StartTicks:i SegmentProviderId"},
	{"UserData", "CustomDataKey Rating:d PlaybackPositionTicks:i PlayCount:i IsFavorite:b LastPlayedDate:t Played:b AudioStreamIndex:i SubtitleStreamIndex:i Likes:b RetentionDate:t ItemId:g Item:0 UserId:g User:0"},
	{"AncestorIds", "ParentItemId:g ItemId:g ParentItem:0 Item:0"},
	{"AttachmentStreamInfos", "ItemId:g Item:0 Index:i Codec CodecTag Comment Filename MimeType"},
	{"BaseItems", "Id:g Type Data Path StartDate:t EndDate:t ChannelId:g IsMovie:b CommunityRating:f CustomRating IndexNumber:i IsLocked:b Name OfficialRating MediaType Overview ParentIndexNumber:i PremiereDate:t ProductionYear:i Genres SortName ForcedSortName RunTimeTicks:i DateCreated:t DateModified:t IsSeries:b EpisodeTitle IsRepeat:b PreferredMetadataLanguage PreferredMetadataCountryCode DateLastRefreshed:t DateLastSaved:t IsInMixedFolder:b Studios ExternalServiceId Tags IsFolder:b InheritedParentalRatingValue:i InheritedParentalRatingSubValue:i UnratedType CriticRating:f CleanName PresentationUniqueKey OriginalTitle OriginalLanguage PrimaryVersionId:g DateLastMediaAdded:t Album LUFS:f NormalizationGain:f IsVirtualItem:b SeriesName SeasonName ExternalSeriesId Tagline ProductionLocations TotalBitrate:i ExtraType:i Artists AlbumArtists ExternalId SeriesPresentationUniqueKey ShowId OwnerId:g Owner:0 Extras:0 Width:i Height:i Size:i Audio:i ParentId:g DirectParent:0 TopParentId:g SeasonId:g SeriesId:g Peoples:0 UserData:0 ItemValues:0 MediaStreams:0 Chapters:0 Provider:0 Parents:0 Children:0 DirectChildren:0 LockedFields:0 TrailerTypes:0 Images:0 LinkedChildEntities:0 LinkedChildOfEntities:0"},
	{"Chapters", "ItemId:g Item:0 ChapterIndex:i StartPositionTicks:i Name ImagePath ImageDateModified:t"},
	{"ItemValues", "ItemValueId:g Type:i Value CleanValue BaseItemsMap:0"},
	{"ItemValuesMap", "ItemId:g ItemValueId:g Item:0 ItemValue:0"},
	{"MediaStreamInfos", "ItemId:g Item:0 StreamIndex:i StreamType:i Codec Language ChannelLayout Profile AspectRatio Path IsInterlaced:b BitRate:i Channels:i SampleRate:i IsDefault:b IsForced:b IsExternal:b IsOriginal:b Height:i Width:i AverageFrameRate:f RealFrameRate:f Level:f PixelFormat BitDepth:i IsAnamorphic:b RefFrames:i CodecTag Comment NalLengthSize IsAvc:b Title TimeBase CodecTimeBase ColorPrimaries ColorSpace ColorTransfer DvVersionMajor:i DvVersionMinor:i DvProfile:i DvLevel:i RpuPresentFlag:i ElPresentFlag:i BlPresentFlag:i DvBlSignalCompatibilityId:i IsHearingImpaired:b Rotation:i KeyFrames Hdr10PlusPresentFlag:b"},
	{"Peoples", "Id:g Name PersonType BaseItems:0"},
	{"PeopleBaseItemMap", "SortOrder:i ListOrder:i Role ItemId:g Item:0 PeopleId:g People:0"},
	{"LinkedChildren", "ParentId:g ChildId:g ChildType:i SortOrder:i Parent:0 Child:0"},
	{"BaseItemProviders", "ItemId:g Item:0 ProviderId ProviderValue"},
	{"BaseItemImageInfos", "Id:g Path DateModified:t ImageType:i Width:i Height:i Blurhash:x ItemId:g Item:0"},
	{"BaseItemMetadataFields", "Id:i ItemId:g Item:0"},
	{"BaseItemTrailerTypes", "Id:i ItemId:g Item:0"},
	{"KeyframeData", "ItemId:g TotalDuration:i KeyframeTicks:k Item:0"},
}

type backupColumn struct {
	name string
	kind byte
}

func backupColumns(spec string) (l []backupColumn) {
	for _, t := range strings.Fields(spec) {
		n, k, ok := strings.Cut(t, ":")
		if !ok {
			k = "s"
		}
		l = append(l, backupColumn{n, k[0]})
	}
	return l
}

func columnList(l []backupColumn) string {
	var b strings.Builder
	for _, c := range l {
		if c.kind == '0' || c.kind == 'l' {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(", ")
		}
		b.WriteString(`"` + c.name + `"`)
	}
	return b.String()
}

// extraTables sind Tabellen, die das Original nicht sichert: seine Startseiten-Abschnitte und die eigenen dieses Servers.
// Sie liegen als zusätzliche Dateien in der Sicherung, das Original übergeht sie.
func extraTables(ctx context.Context, t *db.Tx) ([]string, error) {
	q := `SELECT name FROM sqlite_master WHERE type = 'table' AND (name = 'HomeSection' OR name LIKE 'Instant%') ORDER BY name`
	if t.Dialect() == db.Postgres {
		q = `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND (table_name = 'HomeSection' OR table_name LIKE 'Instant%') ORDER BY table_name`
	}
	rows, err := t.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		l = append(l, n)
	}
	return l, rows.Err()
}

// extraColumns leitet die Arten aus dem Schema ab, denn die eigenen Tabellen ändern sich noch.
func extraColumns(ctx context.Context, t *db.Tx, table string) ([]backupColumn, error) {
	m, err := t.Columns(ctx, table)
	if err != nil {
		return nil, err
	}
	var l []backupColumn
	for n, typ := range m {
		k := byte('s')
		switch {
		case typ == "boolean", typ == "integer" && strings.HasPrefix(n, "Is"):
			k = 'b'
		case typ == "integer", typ == "bigint":
			k = 'i'
		case typ == "real", typ == "double precision":
			k = 'd'
		case typ == "blob", typ == "bytea":
			k = 'x'
		case strings.HasPrefix(typ, "timestamp"):
			k = 't'
		case typ == "uuid":
			k = 'g'
		}
		l = append(l, backupColumn{n, k})
	}
	slices.SortFunc(l, func(a, b backupColumn) int { return strings.Compare(a.name, b.name) })
	return l, nil
}

// database schreibt alle Tabellen auf einem gemeinsamen Stand und liefert die Liste fürs Manifest.
func (w *backupWriter) database(ctx context.Context, d *db.DB, log *slog.Logger) (namen []string, err error) {
	err = d.Snapshot(ctx, func(t *db.Tx) error {
		for _, x := range backupTables {
			if err := w.table(ctx, t, x[0], backupColumns(x[1]), log); err != nil {
				return fmt.Errorf("%s: %w", x[0], err)
			}
			namen = append(namen, "DbSet`1")
		}
		namen = append(namen, "HistoryRow")
		rows, err := t.Query(ctx, `SELECT "MigrationId", "ProductVersion" FROM "__EFMigrationsHistory" ORDER BY "MigrationId"`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var l []historyRow
		for rows.Next() {
			var z historyRow
			if err := rows.Scan(&z.MigrationId, &z.ProductVersion); err != nil {
				return err
			}
			l = append(l, z)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if err := w.file("Database/HistoryRow.json", b); err != nil {
			return err
		}
		extra, err := extraTables(ctx, t)
		if err != nil {
			return err
		}
		for _, n := range extra {
			spalten, err := extraColumns(ctx, t, n)
			if err == nil {
				err = w.table(ctx, t, n, spalten, log)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
		}
		return nil
	})
	return namen, err
}

type historyRow struct{ MigrationId, ProductVersion string }

func (w *backupWriter) table(ctx context.Context, t *db.Tx, name string, spalten []backupColumn, log *slog.Logger) error {
	e, err := w.entry("Database/" + name + ".json")
	if err != nil {
		return err
	}
	rows, err := t.Query(ctx, "SELECT "+columnList(spalten)+` FROM "`+name+`"`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var werte, ziele []any
	for _, c := range spalten {
		if c.kind != '0' && c.kind != 'l' {
			werte = append(werte, nil)
		}
	}
	for i := range werte {
		ziele = append(ziele, &werte[i])
	}
	a := bufio.NewWriterSize(e, 64<<10)
	_ = a.WriteByte('[')
	var b []byte
	erste := true
	for rows.Next() {
		if err := rows.Scan(ziele...); err != nil {
			return err
		}
		b = append(b[:0], '{')
		n := 0
		var fehler error
		for i, c := range spalten {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(append(append(b, '"'), c.name...), `":`...)
			switch c.kind {
			case '0':
				b = append(b, "null"...)
			case 'l':
				b = append(b, "[]"...)
			default:
				if b, err = appendColumn(b, c.kind, werte[n]); err != nil && fehler == nil {
					fehler = fmt.Errorf("%s: %w", c.name, err)
				}
				n++
			}
		}
		if fehler != nil { // wie im Original: eine kaputte Zeile verhindert nicht die ganze Sicherung
			log.Error("Zeile nicht gesichert", "tabelle", name, "fehler", fehler)
			continue
		}
		if !erste {
			_ = a.WriteByte(',')
		}
		erste = false
		if _, err := a.Write(append(b, '}')); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = a.WriteByte(']')
	return a.Flush()
}

const backupTime = "2006-01-02T15:04:05.9999999Z"

// appendColumn schreibt einen Wert so, wie System.Text.Json ihn für die Klassen des Originals schreibt.
func appendColumn(b []byte, kind byte, v any) ([]byte, error) {
	if v == nil {
		return append(b, "null"...), nil
	}
	if x, ok := v.([]byte); ok && kind != 'x' && kind != 'g' {
		v = string(x)
	}
	switch kind {
	case 'g':
		var id dto.ID
		if err := id.Scan(v); err != nil {
			return b, err
		}
		return append(append(append(b, '"'), id.Dashed()...), '"'), nil
	case 't':
		var z dto.Time
		if err := z.Scan(v); err != nil {
			return b, err
		}
		return z.UTC().AppendFormat(append(b, '"'), backupTime+`"`), nil
	case 'b':
		switch x := v.(type) {
		case bool:
			return strconv.AppendBool(b, x), nil
		case int64:
			return strconv.AppendBool(b, x != 0), nil
		}
	case 'i':
		switch x := v.(type) {
		case int64:
			return strconv.AppendInt(b, x, 10), nil
		case float64:
			if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
				return strconv.AppendInt(b, int64(x), 10), nil
			}
		}
	case 'f', 'd':
		x, ok := v.(float64)
		if i, ganz := v.(int64); ganz {
			x, ok = float64(i), true
		}
		if ok && !math.IsNaN(x) && !math.IsInf(x, 0) {
			if kind == 'f' {
				return strconv.AppendFloat(b, float64(float32(x)), 'g', -1, 32), nil
			}
			return strconv.AppendFloat(b, x, 'g', -1, 64), nil
		}
	case 'x':
		if x, ok := v.(string); ok {
			v = []byte(x)
		}
		if x, ok := v.([]byte); ok {
			return append(base64.StdEncoding.AppendEncode(append(b, '"'), x), '"'), nil
		}
	case 'k':
		var l []int64
		if x, ok := v.(string); ok && json.Unmarshal([]byte(x), &l) == nil {
			x, err := json.Marshal(l)
			return append(b, x...), err
		}
	default:
		if z, ok := v.(time.Time); ok {
			v = z.UTC().Format(backupTime)
		}
		x, err := json.Marshal(fmt.Sprint(v))
		return append(b, x...), err
	}
	return b, fmt.Errorf("unerwarteter Wert der Art %T", v)
}

// columnValue ist die Umkehrung von appendColumn: der Wert für die Datenbank. asBool sagt, dass die Spalte wirklich ein Wahrheitswert ist (PostgreSQL).
func columnValue(kind byte, roh json.RawMessage, asBool bool) (any, error) {
	if len(roh) == 0 || string(roh) == "null" {
		return nil, nil
	}
	switch kind {
	case 'i':
		n, err := strconv.ParseInt(string(roh), 10, 64)
		return n, err
	case 'f', 'd':
		return strconv.ParseFloat(string(roh), 64)
	case 'b':
		b, err := strconv.ParseBool(string(roh))
		if asBool {
			return b, err
		}
		if b {
			return int64(1), err
		}
		return int64(0), err
	case 'k':
		var l []int64
		if err := json.Unmarshal(roh, &l); err != nil {
			return nil, err
		}
		b, err := json.Marshal(l)
		return string(b), err
	}
	var t string
	if err := json.Unmarshal(roh, &t); err != nil {
		return nil, err
	}
	switch kind {
	case 'g':
		id, err := dto.ParseID(t)
		if err != nil {
			return nil, err
		}
		return id, nil
	case 't':
		z, err := dto.ParseTime(t)
		if err != nil {
			return nil, err
		}
		return z.UTC().Format("2006-01-02 15:04:05.9999999"), nil // nicht über dto.Time: das Jahr 1 ist hier ein Wert, nicht NULL
	case 'x':
		return base64.StdEncoding.DecodeString(t)
	}
	return t, nil
}

// restoreDatabase ersetzt den Inhalt der Datenbank durch den der Sicherung. danach läuft vor dem Abschluss; scheitert es, bleibt der alte Stand.
func restoreDatabase(ctx context.Context, d *db.DB, z *zip.Reader, log *slog.Logger, danach func() error) error {
	var stand []historyRow
	f, err := z.Open("Database/HistoryRow.json")
	if err != nil {
		return errors.New("in der Sicherung fehlt der Stand der Datenbank")
	}
	err = json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&stand)
	f.Close()
	if err != nil {
		return fmt.Errorf("HistoryRow: %w", err)
	}
	ids := make([]string, len(stand))
	for i, x := range stand {
		ids[i] = x.MigrationId
	}
	if err := db.CheckMigrations(ids); err != nil {
		return err
	}
	da := map[string]bool{}
	for _, x := range z.File {
		da[x.Name] = true
	}
	type tabelle struct {
		name    string
		spalten []backupColumn
	}
	var l []tabelle
	for _, x := range backupTables {
		l = append(l, tabelle{x[0], backupColumns(x[1])})
	}
	var abschnitte [][4]int64
	err = d.Snapshot(ctx, func(t *db.Tx) error {
		if !da["Database/HomeSection.json"] { // Sicherungen des Originals enthalten sie nicht; sie bleiben dann wie dort stehen
			rows, err := t.Query(ctx, `SELECT "Id", "DisplayPreferencesId", "Order", "Type" FROM "HomeSection" ORDER BY "Id"`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var x [4]int64
				if err := rows.Scan(&x[0], &x[1], &x[2], &x[3]); err != nil {
					return err
				}
				abschnitte = append(abschnitte, x)
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		extra, err := extraTables(ctx, t)
		if err != nil {
			return err
		}
		for _, n := range extra { // eigene Tabellen nur ersetzen, wenn die Sicherung sie enthält
			if !da["Database/"+n+".json"] {
				continue
			}
			s, err := extraColumns(ctx, t, n)
			if err != nil {
				return err
			}
			l = append(l, tabelle{n, s})
		}
		return nil
	})
	if err != nil {
		return err
	}
	var namen []string
	for _, x := range l {
		namen = append(namen, x.name)
	}
	return d.Replace(ctx, namen, func(t *db.Tx) error {
		if _, err := t.Exec(ctx, `DELETE FROM "__EFMigrationsHistory"`); err != nil {
			return err
		}
		for _, x := range stand {
			if _, err := t.Exec(ctx, `INSERT INTO "__EFMigrationsHistory" ("MigrationId", "ProductVersion") VALUES (?, ?)`, x.MigrationId, x.ProductVersion); err != nil {
				return err
			}
		}
		for _, x := range l {
			if !da["Database/"+x.name+".json"] {
				log.Warn("Tabelle fehlt in der Sicherung", "tabelle", x.name)
				continue
			}
			n, err := restoreTable(ctx, t, z, x.name, x.spalten)
			if err != nil {
				return fmt.Errorf("%s: %w", x.name, err)
			}
			log.Info("Tabelle eingespielt", "tabelle", x.name, "zeilen", n)
		}
		for _, x := range abschnitte {
			if _, err := t.Exec(ctx, `INSERT INTO "HomeSection" ("Id", "DisplayPreferencesId", "Order", "Type") SELECT CAST(? AS bigint), "Id", CAST(? AS bigint), CAST(? AS bigint)
				FROM "DisplayPreferences" WHERE "Id" = ?`, x[0], x[2], x[3], x[1]); err != nil {
				return err
			}
		}
		return nil
	}, danach)
}

func restoreTable(ctx context.Context, t *db.Tx, z *zip.Reader, name string, spalten []backupColumn) (n int, err error) {
	typen, err := t.Columns(ctx, name)
	if err != nil {
		return 0, err
	}
	spalten = slices.DeleteFunc(slices.Clone(spalten), func(c backupColumn) bool { return c.kind == '0' || c.kind == 'l' })
	q := `INSERT INTO "` + name + `" (` + columnList(spalten) + ") VALUES (?" + strings.Repeat(", ?", len(spalten)-1) + ")"
	f, err := z.Open("Database/" + name + ".json")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	d := json.NewDecoder(bufio.NewReaderSize(f, 64<<10))
	if a, err := d.Token(); err != nil || a != json.Delim('[') {
		return 0, errors.New("keine Liste")
	}
	werte := make([]any, len(spalten))
	for d.More() {
		var zeile map[string]json.RawMessage
		if err := d.Decode(&zeile); err != nil {
			return n, err
		}
		for i, c := range spalten {
			if werte[i], err = columnValue(c.kind, zeile[c.name], typen[c.name] == "boolean"); err != nil {
				return n, fmt.Errorf("Zeile %d, %s: %w", n+1, c.name, err)
			}
		}
		if _, err := t.Exec(ctx, q, werte...); err != nil {
			return n, fmt.Errorf("Zeile %d: %w", n+1, err)
		}
		n++
	}
	_, err = d.Token()
	return n, err
}
