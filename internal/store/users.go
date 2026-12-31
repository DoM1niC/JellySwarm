package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// User ist ein Benutzer mit Rechten und Einstellungen.
type User struct {
	ID                 dto.ID
	InternalID         int64
	Name               string // zum Anmelden
	DisplayName        string // aus LDAP, SSO oder von Hand (InstantUsers); leer = keiner
	Password           string // Hash, leer = kein Kennwort
	MustUpdatePassword bool
	EnableAutoLogin    bool
	LastActivityDate   dto.Time
	LastLoginDate      dto.Time
	ImagePath          string
	ImageModified      dto.Time
	Policy             dto.UserPolicy
	Config             dto.UserConfiguration
	rowVersion         int64
}

// Label ist der Name, unter dem andere den Benutzer sehen.
func (u *User) Label() string { return cmp.Or(u.DisplayName, u.Name) }

const (
	// DefaultAuthProvider und LDAPAuthProvider sind die Namen, unter denen das Original die Anbieter speichert.
	DefaultAuthProvider  = "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider"
	LDAPAuthProvider     = "Jellyfin.Plugin.LDAP_Auth.LdapAuthenticationProviderPlugin"
	DefaultPasswordReset = "Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider"
)

var (
	subtitleModes  = dto.SubtitlePlaybackMode("").Values()
	syncPlayAccess = dto.SyncPlayUserAccessType("").Values()
	weekDays       = dto.DynamicDayOfWeek("").Values()
)

func enumAt[T ~string](l []string, n int) T {
	if n < 0 || n >= len(l) {
		n = 0
	}
	return T(l[n])
}

// permissions ist die Reihenfolge von PermissionKind.
func permissions(p *dto.UserPolicy) []*bool {
	return []*bool{&p.IsAdministrator, &p.IsHidden, &p.IsDisabled, &p.EnableSharedDeviceControl, &p.EnableRemoteAccess, &p.EnableLiveTvManagement,
		&p.EnableLiveTvAccess, &p.EnableMediaPlayback, &p.EnableAudioPlaybackTranscoding, &p.EnableVideoPlaybackTranscoding, &p.EnableContentDeletion,
		&p.EnableContentDownloading, &p.EnableSyncTranscoding, &p.EnableMediaConversion, &p.EnableAllDevices, &p.EnableAllChannels, &p.EnableAllFolders,
		&p.EnablePublicSharing, &p.EnableRemoteControlOfOtherUsers, &p.EnablePlaybackRemuxing, &p.ForceRemoteSourceTranscoding,
		&p.EnableCollectionManagement, &p.EnableSubtitleManagement, &p.EnableLyricManagement}
}

type preference struct {
	get func() []string
	set func([]string)
}

func textPref(p *[]string) preference {
	return preference{func() []string { return *p }, func(l []string) { *p = append([]string{}, l...) }}
}

func idPref[L ~[]dto.ID](p *L) preference {
	return preference{func() []string {
		l := make([]string, len(*p))
		for i, id := range *p {
			l[i] = id.Dashed()
		}
		return l
	}, func(l []string) {
		*p = L{}
		for _, t := range l {
			if id, err := dto.ParseID(t); err == nil {
				*p = append(*p, id)
			}
		}
	}}
}

// preferences ist die Reihenfolge von PreferenceKind.
func preferences(u *User) []preference {
	p, c := &u.Policy, &u.Config
	return []preference{textPref(&p.BlockedTags), idPref(&p.BlockedChannels), idPref(&p.BlockedMediaFolders), textPref(&p.EnabledDevices), idPref(&p.EnabledChannels),
		idPref(&p.EnabledFolders), textPref(&p.EnableContentDeletionFromFolders), idPref(&c.LatestItemsExcludes), idPref(&c.MyMediaExcludes), idPref(&c.GroupedFolders),
		{func() []string {
			var l []string
			for _, x := range p.BlockUnratedItems {
				l = append(l, string(x))
			}
			return l
		}, func(l []string) {
			p.BlockUnratedItems = []dto.UnratedItem{}
			for _, t := range l {
				if x, err := dto.ParseEnum[dto.UnratedItem](t); err == nil {
					p.BlockUnratedItems = append(p.BlockUnratedItems, x)
				}
			}
		}}, idPref(&c.OrderedViews), textPref(&p.AllowedTags)}
}

// NewUser legt einen Benutzer mit den Vorgaben des Originals an (noch nicht gespeichert).
func NewUser(name string) *User {
	u := &User{ID: dto.NewID(), Name: name}
	u.Policy.SetDefaults()
	u.Policy.EnableLiveTvManagement = false // so legt das Original neue Benutzer an
	u.Policy.AuthenticationProviderId, u.Policy.PasswordResetProviderId = DefaultAuthProvider, DefaultPasswordReset
	u.Config.SetDefaults()
	u.Config.SubtitleMode = dto.SubtitlePlaybackModeDefault
	for _, p := range preferences(u) {
		p.set(nil)
	}
	u.Policy.AccessSchedules = []dto.AccessSchedule{}
	return u
}

const userColumns = `"Id", "InternalId", "Username", "Password", "MustUpdatePassword", "EnableAutoLogin", "LastActivityDate", "LastLoginDate", "RowVersion",
	"AudioLanguagePreference", "SubtitleLanguagePreference", "SubtitleMode", "CastReceiverId", "DisplayCollectionsView", "DisplayMissingEpisodes",
	"EnableLocalPassword", "EnableNextEpisodeAutoPlay", "HidePlayedInLatest", "PlayDefaultAudioTrack", "RememberAudioSelections", "RememberSubtitleSelections",
	"AuthenticationProviderId", "PasswordResetProviderId", "EnableUserPreferenceAccess", "InvalidLoginAttemptCount", "LoginAttemptsBeforeLockout",
	"MaxActiveSessions", "MaxParentalRatingScore", "MaxParentalRatingSubScore", "RemoteClientBitrateLimit", "SyncPlayAccess"`

func (s *Store) loadUsers(ctx context.Context, where string, args ...any) ([]*User, error) {
	var l []*User
	m := map[dto.ID]*User{}
	if err := s.each(ctx, `SELECT `+userColumns+` FROM "Users" `+where, args, func(r *sql.Rows) error {
		u := &User{}
		p, c := &u.Policy, &u.Config
		var mode, sync int
		var sperre, bitrate *int
		if err := r.Scan(&u.ID, &u.InternalID, &u.Name, str{&u.Password}, &u.MustUpdatePassword, &u.EnableAutoLogin, &u.LastActivityDate, &u.LastLoginDate, &u.rowVersion,
			str{&c.AudioLanguagePreference}, str{&c.SubtitleLanguagePreference}, &mode, str{&c.CastReceiverId}, &c.DisplayCollectionsView, &c.DisplayMissingEpisodes,
			&c.EnableLocalPassword, &c.EnableNextEpisodeAutoPlay, &c.HidePlayedInLatest, &c.PlayDefaultAudioTrack, &c.RememberAudioSelections, &c.RememberSubtitleSelections,
			&p.AuthenticationProviderId, &p.PasswordResetProviderId, &p.EnableUserPreferenceAccess, &p.InvalidLoginAttemptCount, &sperre,
			&p.MaxActiveSessions, &p.MaxParentalRating, &p.MaxParentalSubRating, &bitrate, &sync); err != nil {
			return err
		}
		c.SubtitleMode, p.SyncPlayAccess = enumAt[dto.SubtitlePlaybackMode](subtitleModes, mode), enumAt[dto.SyncPlayUserAccessType](syncPlayAccess, sync)
		p.LoginAttemptsBeforeLockout = -1
		if sperre != nil {
			p.LoginAttemptsBeforeLockout = *sperre
		}
		p.RemoteClientBitrateLimit = dto.V(bitrate)
		p.AccessSchedules = []dto.AccessSchedule{}
		for _, e := range preferences(u) {
			e.set(nil)
		}
		m[u.ID] = u
		l = append(l, u)
		return nil
	}); err != nil || len(l) == 0 {
		return nil, err
	}
	ids := make([]dto.ID, len(l))
	for i, u := range l {
		ids[i] = u.ID
	}
	in, arg := db.InIDs(s.DB.Dialect(), `"UserId"`, ids)
	if err := s.each(ctx, `SELECT "UserId", "Kind", "Value" FROM "Permissions" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var k int
		var v bool
		if err := r.Scan(&id, &k, &v); err != nil {
			return err
		}
		if f := permissions(&m[id].Policy); k >= 0 && k < len(f) {
			*f[k] = v
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.each(ctx, `SELECT "UserId", "Kind", "Value" FROM "Preferences" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var k int
		var v string
		if err := r.Scan(&id, &k, str{&v}); err != nil {
			return err
		}
		if f := preferences(m[id]); k >= 0 && k < len(f) && v != "" {
			f[k].set(slices.DeleteFunc(strings.Split(v, ","), func(t string) bool { return t == "" }))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.each(ctx, `SELECT "UserId", "Id", "DayOfWeek", "StartHour", "EndHour" FROM "AccessSchedules" WHERE `+in+` ORDER BY "Id"`, []any{arg}, func(r *sql.Rows) error {
		var a dto.AccessSchedule
		var d int
		if err := r.Scan(&a.UserId, &a.Id, &d, &a.StartHour, &a.EndHour); err != nil {
			return err
		}
		a.DayOfWeek = enumAt[dto.DynamicDayOfWeek](weekDays, d)
		p := &m[a.UserId].Policy
		p.AccessSchedules = append(p.AccessSchedules, a)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.each(ctx, `SELECT "UserId", "DisplayName", "IsManual" FROM "InstantUsers" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var name string
		var manual bool
		if err := r.Scan(&id, &name, &manual); err != nil {
			return err
		}
		if !manual {
			name = dto.PersonName(name, m[id].Name) // frühere Fassungen haben ihn so gespeichert, wie er im Verzeichnis steht
		}
		m[id].DisplayName = name
		return nil
	}); err != nil {
		return nil, err
	}
	return l, s.each(ctx, `SELECT "UserId", "Path", "LastModified" FROM "ImageInfos" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
		var id dto.ID
		var p string
		var t dto.Time
		if err := r.Scan(&id, &p, &t); err != nil {
			return err
		}
		m[id].ImagePath, m[id].ImageModified = p, t
		return nil
	})
}

// Users liest alle Benutzer, nach Namen sortiert.
func (s *Store) Users(ctx context.Context) ([]*User, error) {
	return s.loadUsers(ctx, `ORDER BY "NormalizedUsername"`)
}

func one[T any](l []*T, err error) (*T, error) {
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// User liest einen Benutzer; nil, wenn es ihn nicht gibt.
func (s *Store) User(ctx context.Context, id dto.ID) (*User, error) {
	if id.IsEmpty() {
		return nil, nil
	}
	return one(s.loadUsers(ctx, `WHERE "Id" = ?`, id))
}

// UserByName sucht ohne Rücksicht auf Groß-/Kleinschreibung.
func (s *Store) UserByName(ctx context.Context, name string) (*User, error) {
	return one(s.loadUsers(ctx, `WHERE "NormalizedUsername" = ?`, strings.ToUpper(name)))
}

// SaveUser legt einen Benutzer an oder überschreibt ihn vollständig.
func (s *Store) SaveUser(ctx context.Context, u *User) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if u.InternalID == 0 {
			if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX("InternalId"), 0) + 1 FROM "Users"`).Scan(&u.InternalID); err != nil {
				return err
			}
		}
		p, c := &u.Policy, &u.Config
		var sperre, bitrate any
		if p.LoginAttemptsBeforeLockout >= 0 {
			sperre = p.LoginAttemptsBeforeLockout
		}
		if p.RemoteClientBitrateLimit != 0 {
			bitrate = p.RemoteClientBitrateLimit
		}
		w := []any{u.ID, u.InternalID, u.Name, nullStr(u.Password), u.MustUpdatePassword, u.EnableAutoLogin, u.LastActivityDate, u.LastLoginDate, u.rowVersion + 1,
			nullStr(c.AudioLanguagePreference), nullStr(c.SubtitleLanguagePreference), max(0, slices.Index(subtitleModes, string(c.SubtitleMode))), nullStr(c.CastReceiverId), c.DisplayCollectionsView, c.DisplayMissingEpisodes,
			c.EnableLocalPassword, c.EnableNextEpisodeAutoPlay, c.HidePlayedInLatest, c.PlayDefaultAudioTrack, c.RememberAudioSelections, c.RememberSubtitleSelections,
			p.AuthenticationProviderId, p.PasswordResetProviderId, p.EnableUserPreferenceAccess, p.InvalidLoginAttemptCount, sperre,
			p.MaxActiveSessions, p.MaxParentalRating, p.MaxParentalSubRating, bitrate, max(0, slices.Index(syncPlayAccess, string(p.SyncPlayAccess))), strings.ToUpper(u.Name)}
		namen := strings.FieldsFunc(userColumns, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
		namen = append(namen, `"NormalizedUsername"`)
		var set []string
		for _, n := range namen[1:] {
			set = append(set, n+" = excluded."+n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO "Users" (`+strings.Join(namen, ", ")+`) VALUES (`+strings.TrimSuffix(strings.Repeat("?, ", len(namen)), ", ")+`) ON CONFLICT ("Id") DO UPDATE SET `+strings.Join(set, ", "), w...); err != nil {
			return err
		}
		for k, v := range permissions(p) {
			if _, err := tx.Exec(ctx, `INSERT INTO "Permissions" ("UserId", "Kind", "Value", "RowVersion") VALUES (?, ?, ?, 0) ON CONFLICT ("UserId", "Kind") DO UPDATE SET "Value" = excluded."Value", "RowVersion" = "Permissions"."RowVersion" + 1 WHERE "Permissions"."Value" <> excluded."Value"`, u.ID, k, *v); err != nil {
				return err
			}
		}
		for k, v := range preferences(u) {
			if _, err := tx.Exec(ctx, `INSERT INTO "Preferences" ("UserId", "Kind", "Value", "RowVersion") VALUES (?, ?, ?, 0) ON CONFLICT ("UserId", "Kind") DO UPDATE SET "Value" = excluded."Value", "RowVersion" = "Preferences"."RowVersion" + 1 WHERE "Preferences"."Value" <> excluded."Value"`, u.ID, k, strings.Join(v.get(), ",")); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "AccessSchedules" WHERE "UserId" = ?`, u.ID); err != nil {
			return err
		}
		for _, a := range p.AccessSchedules {
			if _, err := tx.Exec(ctx, `INSERT INTO "AccessSchedules" ("UserId", "DayOfWeek", "StartHour", "EndHour") VALUES (?, ?, ?, ?)`, u.ID, max(0, slices.Index(weekDays, string(a.DayOfWeek))), a.StartHour, a.EndHour); err != nil {
				return err
			}
		}
		if u.ImagePath == "" {
			_, err := tx.Exec(ctx, `DELETE FROM "ImageInfos" WHERE "UserId" = ?`, u.ID)
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO "ImageInfos" ("UserId", "Path", "LastModified") VALUES (?, ?, ?) ON CONFLICT ("UserId") DO UPDATE SET "Path" = excluded."Path", "LastModified" = excluded."LastModified"`, u.ID, u.ImagePath, u.ImageModified); err != nil {
			return err
		}
		return nil
	})
}

// TouchUser hält Anmeldung oder Aktivität fest, ohne den übrigen Datensatz anzufassen.
func (s *Store) TouchUser(ctx context.Context, id dto.ID, login bool) error {
	q := `UPDATE "Users" SET "LastActivityDate" = ? WHERE "Id" = ?`
	args := []any{dto.Now(), id}
	if login {
		q = `UPDATE "Users" SET "LastActivityDate" = ?, "LastLoginDate" = ?, "InvalidLoginAttemptCount" = 0 WHERE "Id" = ?`
		args = []any{dto.Now(), dto.Now(), id}
	}
	_, err := s.DB.Exec(ctx, q, args...)
	return err
}

// SetDisplayName speichert den Anzeigenamen. Einen von Hand eingetragenen ersetzt nur wieder jemand von Hand; leer nimmt ihn zurück.
func (s *Store) SetDisplayName(ctx context.Context, id dto.ID, name string, manual bool) error {
	if name == "" && manual {
		_, err := s.DB.Exec(ctx, `DELETE FROM "InstantUsers" WHERE "UserId" = ?`, id)
		return err
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO "InstantUsers" ("UserId", "DisplayName", "IsManual") VALUES (?, ?, ?)
		ON CONFLICT ("UserId") DO UPDATE SET "DisplayName" = excluded."DisplayName", "IsManual" = excluded."IsManual" WHERE excluded."IsManual" OR NOT "InstantUsers"."IsManual"`, id, name, manual)
	return err
}

// FailedLogin zählt einen Fehlversuch und liefert den neuen Stand.
func (s *Store) FailedLogin(ctx context.Context, id dto.ID) (int, error) {
	var n int
	err := s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE "Users" SET "InvalidLoginAttemptCount" = "InvalidLoginAttemptCount" + 1 WHERE "Id" = ?`, id); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT "InvalidLoginAttemptCount" FROM "Users" WHERE "Id" = ?`, id).Scan(&n)
	})
	return n, err
}

// DeleteUser entfernt einen Benutzer; Rechte, Stände und Geräte hängen per Fremdschlüssel daran.
func (s *Store) DeleteUser(ctx context.Context, id dto.ID) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		for _, t := range []string{"CustomItemDisplayPreferences", "InstantUsers"} {
			if _, err := tx.Exec(ctx, `DELETE FROM "`+t+`" WHERE "UserId" = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM "Users" WHERE "Id" = ?`, id)
		return err
	})
}

// Allowed meldet, ob der Zeitplan des Benutzers den Zugriff jetzt erlaubt (Ortszeit).
func (u *User) Allowed(now time.Time) bool {
	if len(u.Policy.AccessSchedules) == 0 {
		return true
	}
	h := float64(now.Hour()) + float64(now.Minute())/60 + float64(now.Second())/3600
	tag := now.Weekday()
	for _, a := range u.Policy.AccessSchedules {
		passt := string(a.DayOfWeek) == tag.String() || a.DayOfWeek == dto.DynamicDayOfWeekEveryday ||
			a.DayOfWeek == dto.DynamicDayOfWeekWeekday && tag != time.Saturday && tag != time.Sunday ||
			a.DayOfWeek == dto.DynamicDayOfWeekWeekend && (tag == time.Saturday || tag == time.Sunday)
		if passt && h >= a.StartHour && h <= a.EndHour {
			return true
		}
	}
	return false
}

// Device ist eine Anmeldung (Zugriffstoken) auf einem Gerät.
type Device struct {
	ID                                        int64
	UserID                                    dto.ID
	AccessToken                               string
	AppName, AppVersion, DeviceName, DeviceID string
	IsActive                                  bool
	DateCreated, DateModified, LastActivity   dto.Time
	CustomName                                string
}

const deviceSelect = `SELECT d."Id", d."UserId", d."AccessToken", d."AppName", d."AppVersion", d."DeviceName", d."DeviceId", d."IsActive", d."DateCreated", d."DateModified", d."DateLastActivity", o."CustomName"
	FROM "Devices" d LEFT JOIN "DeviceOptions" o ON o."DeviceId" = d."DeviceId" `

func (s *Store) devices(ctx context.Context, where string, args ...any) ([]*Device, error) {
	var l []*Device
	err := s.each(ctx, deviceSelect+where, args, func(r *sql.Rows) error {
		d := &Device{}
		err := r.Scan(&d.ID, &d.UserID, &d.AccessToken, &d.AppName, &d.AppVersion, &d.DeviceName, &d.DeviceID, &d.IsActive, &d.DateCreated, &d.DateModified, &d.LastActivity, str{&d.CustomName})
		l = append(l, d)
		return err
	})
	return l, err
}

// DeviceByToken sucht eine Anmeldung.
func (s *Store) DeviceByToken(ctx context.Context, token string) (*Device, error) {
	return one(s.devices(ctx, `WHERE d."AccessToken" = ?`, token))
}

// DeviceByID sucht die Anmeldung einer Zeile.
func (s *Store) DeviceByID(ctx context.Context, id int64) (*Device, error) {
	return one(s.devices(ctx, `WHERE d."Id" = ?`, id))
}

// Devices liest Anmeldungen, jüngste zuerst; leere Angaben filtern nicht.
func (s *Store) Devices(ctx context.Context, user dto.ID, deviceID string) ([]*Device, error) {
	q, args := `WHERE 1 = 1`, []any{}
	if !user.IsEmpty() {
		q, args = q+` AND d."UserId" = ?`, append(args, user)
	}
	if deviceID != "" {
		q, args = q+` AND d."DeviceId" = ?`, append(args, deviceID)
	}
	return s.devices(ctx, q+` ORDER BY d."DateLastActivity" DESC, d."Id" DESC`, args...)
}

// SaveDevice legt eine Anmeldung an (ID 0) oder ändert sie.
func (s *Store) SaveDevice(ctx context.Context, d *Device) error {
	if d.ID != 0 {
		_, err := s.DB.Exec(ctx, `UPDATE "Devices" SET "AppName" = ?, "AppVersion" = ?, "DeviceName" = ?, "IsActive" = ?, "DateModified" = ?, "DateLastActivity" = ? WHERE "Id" = ?`,
			d.AppName, d.AppVersion, d.DeviceName, d.IsActive, d.DateModified, d.LastActivity, d.ID)
		return err
	}
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO "Devices" ("UserId", "AccessToken", "AppName", "AppVersion", "DeviceName", "DeviceId", "IsActive", "DateCreated", "DateModified", "DateLastActivity") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING "Id"`,
			d.UserID, d.AccessToken, d.AppName, d.AppVersion, d.DeviceName, d.DeviceID, d.IsActive, d.DateCreated, d.DateModified, d.LastActivity).Scan(&d.ID)
	})
}

// DeleteDevices meldet Geräte ab.
func (s *Store) DeleteDevices(ctx context.Context, l ...*Device) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		for _, d := range l {
			if _, err := tx.Exec(ctx, `DELETE FROM "Devices" WHERE "Id" = ?`, d.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetDeviceName vergibt einen eigenen Namen für ein Gerät.
func (s *Store) SetDeviceName(ctx context.Context, deviceID, name string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO "DeviceOptions" ("DeviceId", "CustomName") VALUES (?, ?) ON CONFLICT ("DeviceId") DO UPDATE SET "CustomName" = excluded."CustomName"`, deviceID, nullStr(name))
	return err
}

// APIKey ist ein Schlüssel für Dienste.
type APIKey struct {
	ID                        int64
	Name, AccessToken         string
	DateCreated, LastActivity dto.Time
}

// APIKeys liest alle Schlüssel.
func (s *Store) APIKeys(ctx context.Context) ([]*APIKey, error) {
	return s.apiKeys(ctx, `ORDER BY "Id"`)
}

func (s *Store) apiKeys(ctx context.Context, where string, args ...any) ([]*APIKey, error) {
	var l []*APIKey
	err := s.each(ctx, `SELECT "Id", "Name", "AccessToken", "DateCreated", "DateLastActivity" FROM "ApiKeys" `+where, args, func(r *sql.Rows) error {
		k := &APIKey{}
		err := r.Scan(&k.ID, &k.Name, &k.AccessToken, &k.DateCreated, &k.LastActivity)
		l = append(l, k)
		return err
	})
	return l, err
}

// APIKeyByToken sucht einen Schlüssel.
func (s *Store) APIKeyByToken(ctx context.Context, token string) (*APIKey, error) {
	return one(s.apiKeys(ctx, `WHERE "AccessToken" = ?`, token))
}

// APIKeyByID sucht den Schlüssel einer Zeile.
func (s *Store) APIKeyByID(ctx context.Context, id int64) (*APIKey, error) {
	return one(s.apiKeys(ctx, `WHERE "Id" = ?`, id))
}

// CreateAPIKey legt einen Schlüssel an.
func (s *Store) CreateAPIKey(ctx context.Context, name string) (string, error) {
	t := dto.NewID().String()
	_, err := s.DB.Exec(ctx, `INSERT INTO "ApiKeys" ("Name", "AccessToken", "DateCreated", "DateLastActivity") VALUES (?, ?, ?, ?)`, name, t, dto.Now(), dto.Now())
	return t, err
}

// DeleteAPIKey entfernt einen Schlüssel.
func (s *Store) DeleteAPIKey(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "ApiKeys" WHERE "AccessToken" = ?`, token)
	return err
}

// TouchAPIKey hält die letzte Nutzung fest.
func (s *Store) TouchAPIKey(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE "ApiKeys" SET "DateLastActivity" = ? WHERE "Id" = ?`, dto.Now(), id)
	return err
}

// Setting liest eine eigene Einstellung dieses Servers.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRow(ctx, `SELECT "Value" FROM "InstantSettings" WHERE "Key" = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting schreibt eine eigene Einstellung.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO "InstantSettings" ("Key", "Value") VALUES (?, ?) ON CONFLICT ("Key") DO UPDATE SET "Value" = excluded."Value"`, key, value)
	return err
}
