package store

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var (
	homeSections  = []string{"none", "smalllibrarytiles", "librarybuttons", "activerecordings", "resume", "resumeaudio", "latestmedia", "nextup", "livetv", "resumebook"}
	homeDefaults  = []int{1, 4, 5, 9, 8, 7, 6, 0}
	indexingKinds = []string{"PremiereDate", "ProductionYear", "CommunityRating"}
	viewTypes     = []string{"albums", "albumartists", "artists", "channels", "collections", "episodes", "favorites", "genres", "guide", "movies", "networks", "playlists",
		"programs", "recordings", "schedule", "series", "shows", "songs", "suggestions", "trailers", "upcoming", "authors", "books", "folders", "mixed", "photos",
		"photoalbums", "seriestimers", "studios", "videos"}
	scrollDirections = dto.ScrollDirection("").Values()
	sortOrders       = dto.SortOrder("").Values()
)

// PreferenceID macht aus dem Pfadteil der Adresse die ID, unter der Anzeige-Einstellungen gespeichert sind.
func PreferenceID(t string) dto.ID {
	if id, err := dto.ParseID(t); err == nil {
		return id
	}
	return dto.MD5ID(t)
}

// DisplayPreferences liest die Anzeige-Einstellungen eines Benutzers für eine Ansicht und einen Client.
func (s *Store) DisplayPreferences(ctx context.Context, user, item dto.ID, client string) (*dto.DisplayPreferencesDto, error) {
	d := &dto.DisplayPreferencesDto{Client: client, Id: item.Dashed(), SortBy: "SortName", SortOrder: dto.SortOrderAscending, ScrollDirection: dto.ScrollDirectionHorizontal, ShowBackdrop: true, CustomPrefs: map[string]string{}}
	var pref int64
	var scroll, vor, zurueck, cast int
	var index *int
	overlay, theme, tv := false, "", ""
	vor, zurueck = 30000, 10000
	err := s.DB.QueryRow(ctx, `SELECT "Id", "ShowSidebar", "ShowBackdrop", "ScrollDirection", "IndexBy", "SkipForwardLength", "SkipBackwardLength", "ChromecastVersion", "EnableNextVideoInfoOverlay", "DashboardTheme", "TvHome"
		FROM "DisplayPreferences" WHERE "UserId" = ? AND "ItemId" = ? AND "Client" = ?`, user, item, client).
		Scan(&pref, &d.ShowSidebar, &d.ShowBackdrop, &scroll, &index, &vor, &zurueck, &cast, &overlay, str{&theme}, str{&tv})
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	d.ScrollDirection = enumAt[dto.ScrollDirection](scrollDirections, scroll)
	if index != nil && *index >= 0 && *index < len(indexingKinds) {
		d.IndexBy = indexingKinds[*index]
	}
	if pref != 0 {
		if err := s.each(ctx, `SELECT "Order", "Type" FROM "HomeSection" WHERE "DisplayPreferencesId" = ?`, []any{pref}, func(r *sql.Rows) error {
			var o, t int
			err := r.Scan(&o, &t)
			if t >= 0 && t < len(homeSections) {
				d.CustomPrefs["homesection"+strconv.Itoa(o)] = homeSections[t]
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	c := d.CustomPrefs
	c["chromecastVersion"] = "stable"
	if cast == 1 {
		c["chromecastVersion"] = "unstable"
	}
	c["skipForwardLength"], c["skipBackLength"] = strconv.Itoa(vor), strconv.Itoa(zurueck)
	c["enableNextVideoInfoOverlay"] = map[bool]string{true: "True", false: "False"}[overlay]
	c["tvhome"], c["dashboardTheme"] = tv, theme
	var ord int
	err = s.DB.QueryRow(ctx, `SELECT "RememberIndexing", "RememberSorting", "SortBy", "SortOrder" FROM "ItemDisplayPreferences" WHERE "UserId" = ? AND "ItemId" = ? AND "Client" = ? ORDER BY "Id" LIMIT 1`, user, item, client).
		Scan(&d.RememberIndexing, &d.RememberSorting, str{&d.SortBy}, &ord)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	d.SortOrder = enumAt[dto.SortOrder](sortOrders, ord)
	return d, s.each(ctx, `SELECT "Key", "Value" FROM "CustomItemDisplayPreferences" WHERE "UserId" = ? AND "ItemId" = ? AND "Client" = ?`, []any{user, item, client}, func(r *sql.Rows) error {
		var k, v string
		err := r.Scan(&k, str{&v})
		if _, da := c[k]; !da {
			c[k] = v
		}
		return err
	})
}

// SaveDisplayPreferences schreibt die Anzeige-Einstellungen.
func (s *Store) SaveDisplayPreferences(ctx context.Context, user, item dto.ID, client string, d *dto.DisplayPreferencesDto) error {
	c := map[string]string{}
	for k, v := range d.CustomPrefs {
		c[k] = v
	}
	nimm := func(k string) string { v := c[k]; delete(c, k); return v }
	zahl := func(k string) int {
		if n, err := strconv.Atoi(nimm(k)); err == nil {
			return n
		}
		return 15000
	}
	cast := 0
	if strings.EqualFold(nimm("chromecastVersion"), "unstable") {
		cast = 1
	}
	overlay := !strings.EqualFold(nimm("enableNextVideoInfoOverlay"), "false")
	zurueck, vor := zahl("skipBackLength"), zahl("skipForwardLength")
	theme, tv := nimm("dashboardTheme"), nimm("tvhome")
	heim := map[int]int{}
	for k, v := range c {
		if o, ok := strings.CutPrefix(strings.ToLower(k), "homesection"); ok {
			n, err := strconv.Atoi(o)
			delete(c, k)
			if err != nil || n < 0 || n > 100 {
				continue
			}
			t := slices.Index(homeSections, strings.ToLower(v))
			if t < 0 {
				t = 0
				if n < len(homeDefaults) {
					t = homeDefaults[n]
				}
			}
			heim[n] = t
		} else if strings.HasPrefix(strings.ToLower(k), "landing-") && !slices.Contains(viewTypes, strings.ToLower(v)) {
			delete(c, k)
		}
	}
	var index any
	if n := slices.IndexFunc(indexingKinds, func(t string) bool { return strings.EqualFold(t, d.IndexBy) }); n >= 0 {
		index = n
	}
	sortBy := d.SortBy
	if sortBy == "" {
		sortBy = "SortName"
	}
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO "DisplayPreferences" ("UserId", "ItemId", "Client", "ShowSidebar", "ShowBackdrop", "ScrollDirection", "IndexBy", "SkipForwardLength", "SkipBackwardLength", "ChromecastVersion", "EnableNextVideoInfoOverlay", "DashboardTheme", "TvHome")
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT ("UserId", "ItemId", "Client") DO UPDATE SET "ShowSidebar" = excluded."ShowSidebar", "ShowBackdrop" = excluded."ShowBackdrop", "ScrollDirection" = excluded."ScrollDirection",
			"IndexBy" = excluded."IndexBy", "SkipForwardLength" = excluded."SkipForwardLength", "SkipBackwardLength" = excluded."SkipBackwardLength", "ChromecastVersion" = excluded."ChromecastVersion",
			"EnableNextVideoInfoOverlay" = excluded."EnableNextVideoInfoOverlay", "DashboardTheme" = excluded."DashboardTheme", "TvHome" = excluded."TvHome" RETURNING "Id"`,
			user, item, client, d.ShowSidebar, d.ShowBackdrop, max(0, slices.Index(scrollDirections, string(d.ScrollDirection))), index, vor, zurueck, cast, overlay, theme, tv).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "HomeSection" WHERE "DisplayPreferencesId" = ?`, id); err != nil {
			return err
		}
		for o, t := range heim {
			if _, err := tx.Exec(ctx, `INSERT INTO "HomeSection" ("DisplayPreferencesId", "Order", "Type") VALUES (?, ?, ?)`, id, o, t); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "ItemDisplayPreferences" WHERE "UserId" = ? AND "ItemId" = ? AND "Client" = ?`, user, item, client); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO "ItemDisplayPreferences" ("UserId", "ItemId", "Client", "ViewType", "RememberIndexing", "RememberSorting", "SortBy", "SortOrder") VALUES (?, ?, ?, 0, ?, ?, ?, ?)`,
			user, item, client, d.RememberIndexing, d.RememberSorting, sortBy, max(0, slices.Index(sortOrders, string(d.SortOrder)))); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "CustomItemDisplayPreferences" WHERE "UserId" = ? AND "ItemId" = ? AND "Client" = ?`, user, item, client); err != nil {
			return err
		}
		for k, v := range c {
			if _, err := tx.Exec(ctx, `INSERT INTO "CustomItemDisplayPreferences" ("UserId", "ItemId", "Client", "Key", "Value") VALUES (?, ?, ?, ?, ?)`, user, item, client, k, nullStr(v)); err != nil {
				return err
			}
		}
		return nil
	})
}

var logLevels = dto.LogLevel("").Values()

// Log schreibt einen Eintrag ins Aktivitätsprotokoll.
func (s *Store) Log(ctx context.Context, e dto.ActivityLogEntry) error {
	if e.Date.IsZero() {
		e.Date = dto.Now()
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO "ActivityLogs" ("Name", "Overview", "ShortOverview", "Type", "UserId", "ItemId", "DateCreated", "LogSeverity", "RowVersion") VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		nullStr(e.Name), nullStr(e.Overview), nullStr(e.ShortOverview), e.Type, e.UserId, nullStr(e.ItemId), e.Date, max(0, slices.Index(logLevels, string(e.Severity))))
	return err
}

// ActivityQuery filtert das Aktivitätsprotokoll.
type ActivityQuery struct {
	StartIndex, Limit                                 int
	MinDate, MaxDate                                  dto.Time
	HasUser                                           *bool
	Name, Overview, ShortOverview, Type, ItemID, User string
	Severity                                          dto.LogLevel
	SortBy                                            []dto.ActivityLogSortBy
	Desc                                              []bool
}

// Activity liest das Aktivitätsprotokoll, jüngste Einträge zuerst.
func (s *Store) Activity(ctx context.Context, f ActivityQuery) ([]dto.ActivityLogEntry, int, error) {
	c := []frag{{s: "1 = 1"}}
	if f.HasUser != nil {
		c = append(c, boolCond(q(`a."UserId" <> ?`, dto.EmptyID), *f.HasUser))
	}
	if !f.MinDate.IsZero() {
		c = append(c, q(`a."DateCreated" >= ?`, f.MinDate))
	}
	if !f.MaxDate.IsZero() {
		c = append(c, q(`a."DateCreated" <= ?`, f.MaxDate))
	}
	for _, t := range [][2]string{{`a."Name"`, f.Name}, {`a."Overview"`, f.Overview}, {`a."ShortOverview"`, f.ShortOverview}, {`a."Type"`, f.Type}, {`u."Username"`, f.User}} {
		if t[1] != "" {
			c = append(c, s.like(t[0], "%"+t[1]+"%"))
		}
	}
	if f.ItemID != "" {
		c = append(c, q(`a."ItemId" = ?`, f.ItemID))
	}
	if n := slices.Index(logLevels, string(f.Severity)); n >= 0 {
		c = append(c, q(`a."LogSeverity" = ?`, n))
	}
	bed := join(" AND ", c)
	const von = ` FROM "ActivityLogs" a LEFT JOIN "Users" u ON u."Id" = a."UserId" WHERE ?`
	var n int
	z := q(`SELECT COUNT(*)`+von, bed)
	if err := s.DB.QueryRow(ctx, z.s, z.a...).Scan(&n); err != nil {
		return nil, 0, err
	}
	var ord []string
	for i, b := range f.SortBy {
		sp := map[dto.ActivityLogSortBy]string{dto.ActivityLogSortByName: `a."Name"`, dto.ActivityLogSortByOveriew: `a."Overview"`, dto.ActivityLogSortByShortOverview: `a."ShortOverview"`,
			dto.ActivityLogSortByType: `a."Type"`, dto.ActivityLogSortByDateCreated: `a."DateCreated"`, dto.ActivityLogSortByUsername: `u."Username"`, dto.ActivityLogSortByLogSeverity: `a."LogSeverity"`}[b]
		if sp == "" {
			continue
		}
		if i < len(f.Desc) && f.Desc[i] || len(f.Desc) == 1 && f.Desc[0] {
			sp += " DESC"
		}
		ord = append(ord, sp)
	}
	if len(ord) == 0 {
		ord = []string{`a."DateCreated" DESC`}
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	l := []dto.ActivityLogEntry{}
	z = q(`SELECT a."Id", a."Name", a."Overview", a."ShortOverview", a."Type", a."UserId", a."ItemId", a."DateCreated", a."LogSeverity"`+von+` ORDER BY `+strings.Join(ord, ", ")+`, a."Id" DESC LIMIT ? OFFSET ?`, bed, f.Limit, max(0, f.StartIndex))
	err := s.each(ctx, z.s, z.a, func(r *sql.Rows) error {
		var e dto.ActivityLogEntry
		var sev int
		err := r.Scan(&e.Id, &e.Name, str{&e.Overview}, str{&e.ShortOverview}, &e.Type, &e.UserId, str{&e.ItemId}, &e.Date, &sev)
		e.Severity = enumAt[dto.LogLevel](logLevels, sev)
		l = append(l, e)
		return err
	})
	return l, n, err
}

// TrimActivity entfernt Protokolleinträge vor einem Zeitpunkt.
func (s *Store) TrimActivity(ctx context.Context, vor dto.Time) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "ActivityLogs" WHERE "DateCreated" < ?`, vor)
	return err
}
