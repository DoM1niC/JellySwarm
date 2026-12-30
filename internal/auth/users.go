package auth

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Kennungen in der Spalte AuthenticationProviderId bzw. PasswordResetProviderId (Klassennamen des Originals und der Plugins).
const (
	DefaultProviderID = "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider"
	DefaultResetID    = "Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider"
	LDAPProviderID    = "Jellyfin.Plugin.LDAP_Auth.LdapAuthenticationProviderPlugin"
	SSOProviderID     = "Jellyfin.Plugin.SSO_Auth.Api.SSOController"
)

// User ist der Teil eines Nutzers, den die Anmeldung braucht.
type User struct {
	ID                                      dto.ID
	Name                                    string
	DisplayName                             string
	Password                                string // Hash; leer = kein Passwort (NULL)
	AuthProviderID, PasswordResetProviderID string
	IsAdmin, IsDisabled, HasImage           bool
	EnableRemoteAccess                      bool
	InvalidLogins                           int  // InvalidLoginAttemptCount
	MaxInvalidLogins                        *int // LoginAttemptsBeforeLockout; nil = keine Sperre
	Schedules                               []dto.AccessSchedule
}

// NewUser beschreibt ein neues Konto; es muss in einem Schritt vollständig entstehen.
type NewUser struct {
	Name, Password                          string
	AuthProviderID, PasswordResetProviderID string
	Access                                  Access
}

// Access sind Rechte, die LDAP und SSO setzen. nil = unverändert (bei neuen Konten: Vorgabe des Originals).
type Access struct {
	Admin, AllFolders, LiveTV, LiveTVManagement *bool
	Folders                                     []dto.ID // EnabledFolders; gilt nur, wenn AllFolders gesetzt und false ist
}

// Image ist ein geprüftes Profilbild.
type Image struct {
	Data        []byte
	ContentType string
	Ext         string // mit Punkt
}

// Users ist die Sicht der Anmeldung auf die Nutzer in der Datenbank.
type Users interface {
	// ByID und ByName liefern nil ohne Fehler, wenn es den Nutzer nicht gibt. ByName vergleicht NormalizedUsername.
	ByID(ctx context.Context, id dto.ID) (*User, error)
	ByName(ctx context.Context, name string) (*User, error)
	Create(ctx context.Context, u NewUser) (*User, error)
	Rename(ctx context.Context, id dto.ID, name string) error
	// All liefert alle Nutzer.
	All(ctx context.Context) ([]*User, error)
	// SetDisplayName übernimmt den Anzeigenamen von LDAP oder SSO; einen von Hand gesetzten lässt es stehen.
	SetDisplayName(ctx context.Context, id dto.ID, name string) error
	// SavePassword speichert den Hash; leer = NULL.
	SavePassword(ctx context.Context, id dto.ID, hash string) error
	SetAuthProvider(ctx context.Context, id dto.ID, providerID string) error
	SetAccess(ctx context.Context, id dto.ID, a Access) error
	SetImage(ctx context.Context, id dto.ID, img Image) error
	DeleteImage(ctx context.Context, id dto.ID) error
	// LoginSucceeded setzt den Fehlversuchszähler zurück und, wenn session gesetzt ist, LastLoginDate und LastActivityDate.
	LoginSucceeded(ctx context.Context, id dto.ID, session bool) error
	// LoginFailed erhöht den Zähler in einem Schritt und liefert den neuen Stand.
	LoginFailed(ctx context.Context, id dto.ID) (int, error)
	// Lock deaktiviert das Konto nach zu vielen Fehlversuchen (IsDisabled, Ereignis UserLockedOut).
	Lock(ctx context.Context, id dto.ID) error
}

// SessionFunc legt eine Sitzung an (SessionManager.AuthenticateDirect).
type SessionFunc func(ctx context.Context, userID dto.ID, app, device, deviceID, version string) (dto.AuthenticationResult, error)

// Caller ist der angemeldete Absender einer Anfrage.
type Caller struct {
	UserID             dto.ID
	IsAdmin            bool // auch API-Schlüssel
	CanEditPreferences bool // EnableUserPreferenceAccess
}

// CallerFunc bestimmt den Absender aus dem Token; ohne gültiges Token ein Fehler.
type CallerFunc func(r *http.Request) (Caller, error)

// displayName macht aus Angaben eines Verzeichnisses einen Anzeigenamen; leer, wenn er nichts über username hinaus sagt.
func displayName(username, full, given, family string) string {
	name := full
	if name = strings.TrimSpace(name); name == "" || strings.EqualFold(name, username) {
		if n := strings.TrimSpace(given + " " + family); n != "" {
			name = n
		}
	}
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	if r := []rune(name); len(r) > 100 {
		name = strings.TrimSpace(string(r[:100]))
	}
	if name = single(name); name == username {
		return ""
	}
	return name
}

// single kürzt „Alex Alex“ auf „Alex“: Wer im Verzeichnis nur einen Namen hat, steht dort oft mit gleichem Vor- und Nachnamen.
func single(name string) string {
	w := strings.Fields(name)
	if n := len(w) / 2; n > 0 && len(w) == 2*n && slices.EqualFunc(w[:n], w[n:], strings.EqualFold) {
		return strings.Join(w[:n], " ")
	}
	return name
}

// takeDisplayName speichert einen Anzeigenamen, wenn er neu ist. Fehlt er im Verzeichnis, bleibt der bisherige.
func takeDisplayName(ctx context.Context, users Users, log *slog.Logger, u *User, name string) {
	if name == "" {
		name = single(u.DisplayName) // von einer älteren Fassung doppelt gespeichert
	}
	if name == u.DisplayName {
		return
	}
	if err := users.SetDisplayName(ctx, u.ID, name); err != nil {
		log.Warn("Anzeigename nicht übernommen", "nutzer", u.Name, "err", err)
		return
	}
	u.DisplayName = name
}

// ValidUsername entspricht ThrowIfInvalidUsername: Wortzeichen, Leerzeichen und - ' . _ @ +, außen kein Leerraum.
func ValidUsername(name string) bool {
	if name == "" || name == "." || name == ".." || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.Mn, unicode.Nd, unicode.Pc) && !strings.ContainsRune(" -'.@+", r) || r == unicode.ReplacementChar
	})
}

// scheduleAllowed entspricht IsParentalScheduleAllowed; now in der Ortszeit des Servers.
func scheduleAllowed(list []dto.AccessSchedule, now time.Time) bool {
	h, m, s := now.Clock()
	hour := float64(h) + float64(m)/60 + float64(s)/3600
	day := now.Weekday()
	weekend := day == time.Saturday || day == time.Sunday
	for _, a := range list {
		match := string(a.DayOfWeek) == day.String()
		switch a.DayOfWeek {
		case dto.DynamicDayOfWeekEveryday:
			match = true
		case dto.DynamicDayOfWeekWeekday:
			match = !weekend
		case dto.DynamicDayOfWeekWeekend:
			match = weekend
		}
		if match && hour >= a.StartHour && hour <= a.EndHour {
			return true
		}
	}
	return len(list) == 0
}
