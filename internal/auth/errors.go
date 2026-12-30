// Package auth prüft Anmeldungen: lokale Passwörter, LDAP, SSO (OpenID Connect) und Quick Connect. LDAP und SSO entsprechen den
// Plugins jellyfin-plugin-ldapauth und 9p4/jellyfin-plugin-sso und lesen und schreiben deren Konfigurationsdateien.
package auth

import (
	"errors"
	"net/http"
)

// Fehler, die der Aufrufer unterscheiden können muss. Einzelheiten (Adressen, Antworten des Verzeichnisses) hängen mit %w daran und
// gehören ins Log, nicht in die Antwort; dafür gibt es Status.
var (
	ErrInvalidCredentials   = errors.New("Benutzername oder Passwort falsch")
	ErrDisabled             = errors.New("Das Konto ist deaktiviert")
	ErrLockedOut            = errors.New("Das Konto wurde nach zu vielen Fehlversuchen gesperrt")
	ErrRemoteDenied         = errors.New("Das Konto darf sich nur aus dem lokalen Netz anmelden")
	ErrScheduleDenied       = errors.New("Das Konto darf sich zu dieser Zeit nicht anmelden")
	ErrNotAllowed           = errors.New("Keine Berechtigung")
	ErrNoAdmin              = errors.New("Dieses Konto darf den Server nicht verwalten")
	ErrNoProvider           = errors.New("Für das Konto ist keine nutzbare Anmeldeart hinterlegt")
	ErrAccountConflict      = errors.New("Es gibt schon ein Konto mit diesem Namen, das sich anders anmeldet")
	ErrCreationDisabled     = errors.New("Für diese Anmeldung gibt es kein Konto, und neue Konten werden nicht automatisch angelegt")
	ErrDirectoryUnavailable = errors.New("Das Verzeichnis (LDAP) ist nicht erreichbar")
	ErrDirectoryBusy        = errors.New("Zu viele Anmeldeversuche, bitte kurz warten und erneut versuchen")
	ErrDirectoryConfig      = errors.New("Die LDAP-Einstellungen sind unvollständig oder falsch")
	ErrPasswordUnsupported  = errors.New("Das Passwort dieses Kontos kann hier nicht geändert werden")
	ErrEmptyAdminPassword   = errors.New("Das Passwort eines Administrators darf nicht leer sein")
	ErrTooManyAttempts      = errors.New("Zu viele falsche PINs, bitte später erneut versuchen")
	ErrQuickConnectDisabled = errors.New("Quick Connect ist auf diesem Server nicht aktiv")
	ErrAlreadyAuthorized    = errors.New("Die Anfrage ist schon freigegeben")
	ErrBadRequest           = errors.New("Ungültige Anfrage")
	ErrNotFound             = errors.New("Nicht gefunden")
	ErrServerBusy           = errors.New("Zu viele offene Anfragen")
)

var statusCodes = []struct {
	err  error
	code int
}{
	{ErrInvalidCredentials, http.StatusUnauthorized},
	{ErrNoProvider, http.StatusUnauthorized},
	{ErrCreationDisabled, http.StatusUnauthorized},
	{ErrQuickConnectDisabled, http.StatusUnauthorized},
	{ErrDisabled, http.StatusForbidden},
	{ErrLockedOut, http.StatusForbidden},
	{ErrRemoteDenied, http.StatusForbidden},
	{ErrScheduleDenied, http.StatusForbidden},
	{ErrNotAllowed, http.StatusForbidden},
	{ErrNoAdmin, http.StatusForbidden},
	{ErrAccountConflict, http.StatusForbidden},
	{ErrPasswordUnsupported, http.StatusForbidden},
	{ErrDirectoryBusy, http.StatusTooManyRequests},
	{ErrTooManyAttempts, http.StatusTooManyRequests},
	{ErrDirectoryUnavailable, http.StatusServiceUnavailable},
	{ErrDirectoryConfig, http.StatusServiceUnavailable},
	{ErrServerBusy, http.StatusServiceUnavailable},
	{ErrEmptyAdminPassword, http.StatusBadRequest},
	{ErrBadRequest, http.StatusBadRequest},
	{ErrAlreadyAuthorized, http.StatusBadRequest},
	{ErrNotFound, http.StatusNotFound},
}

// Status liefert HTTP-Code und einen Text ohne innere Einzelheiten. 401 und 403 wie im Original: die Clients zeigen dafür eigene Texte.
func Status(err error) (code int, message string) {
	for _, s := range statusCodes {
		if errors.Is(err, s.err) {
			return s.code, s.err.Error()
		}
	}
	return http.StatusInternalServerError, "Interner Fehler"
}
