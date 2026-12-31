package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Options fasst zusammen, was der Dienst von außen braucht.
type Options struct {
	Users Users
	LDAP  *LDAP // darf nil sein
	// DataDir nimmt die PIN-Dateien auf (ProgramDataPath).
	DataDir string
	// IsLocal meldet, ob eine Adresse zum lokalen Netz gehört; ohne Angabe gelten private Adressen und Loopback.
	IsLocal func(remoteIP string) bool
	// PasswordChanged läuft nach jeder gewollten Änderung (nicht beim Umstellen alter Hashes); darf nil sein.
	PasswordChanged func(ctx context.Context, id dto.ID)
	Log             *slog.Logger
}

// Service prüft Anmeldungen mit Name und Passwort (UserManager.AuthenticateUser).
type Service struct {
	Options
	now   func() time.Time
	locks keyLock
	hash  chan struct{} // gleichzeitige Hash-Berechnungen: jede kostet rund 100 ms Rechenzeit
	pins  pinGuard
	tries throttle
	dummy PasswordHash
}

const parallelHashes = 4

// New baut den Dienst.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.IsLocal == nil {
		o.IsLocal = privateAddress
	}
	return &Service{Options: o, now: time.Now, hash: make(chan struct{}, parallelHashes), dummy: unusableHash()}
}

func privateAddress(s string) bool {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// AuthProviders liefert die Anmeldearten für die Nutzerverwaltung (/Auth/Providers): „Default“ zuerst.
func (s *Service) AuthProviders() []dto.NameIdPair {
	list := []dto.NameIdPair{{Id: DefaultProviderID, Name: "Default"}}
	if s.LDAP != nil && s.LDAP.Enabled() {
		list = append(list, dto.NameIdPair{Id: LDAPProviderID, Name: "LDAP-Authentication"})
	}
	return list
}

// PasswordResetProviders entspricht /Auth/PasswordResetProviders.
func (s *Service) PasswordResetProviders() []dto.NameIdPair {
	list := s.AuthProviders()
	list[0] = dto.NameIdPair{Id: DefaultResetID, Name: "Default Password Reset Provider"}
	return list
}

func providerOf(u *User) string {
	if u.AuthProviderID == "" {
		return DefaultProviderID
	}
	return u.AuthProviderID
}

func isProvider(id, want string) bool { return strings.EqualFold(id, want) }

// Authenticate prüft Name und Passwort und liefert das Konto. Fehler lassen sich mit errors.Is unterscheiden; ist das Verzeichnis nicht
// erreichbar oder gebremst, zählt das nicht als Fehlversuch, und lokale Konten sind nicht betroffen.
func (s *Service) Authenticate(ctx context.Context, name, password, remoteIP string) (*User, error) {
	var u *User
	err := s.limited(remoteIP, func() (err error) {
		u, err = s.authenticate(ctx, name, password, remoteIP)
		return err
	})
	switch {
	case err == nil:
		s.Log.Info("Angemeldet", "nutzer", u.Name, "von", remoteIP)
	case ctx.Err() == nil:
		s.Log.Warn("Anmeldung abgelehnt", "nutzer", clip(name), "von", remoteIP, "grund", err)
	}
	return u, err
}

func clip(s string) string {
	if len(s) > 64 {
		return s[:64] + "…"
	}
	return s
}

func (s *Service) authenticate(ctx context.Context, name, password, remoteIP string) (*User, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: kein Benutzername", ErrBadRequest)
	}
	if len(name) > maxNameLen || len(password) > 4096 {
		return nil, ErrInvalidCredentials
	}
	u, err := s.Users.ByName(ctx, name)
	if err != nil {
		return nil, err
	}
	switch {
	case u == nil:
		u, err = s.unknownUser(ctx, name, password)
	case isProvider(providerOf(u), LDAPProviderID):
		u, err = s.ldapUser(ctx, u, name, password)
	case isProvider(providerOf(u), DefaultProviderID):
		u, err = s.localUser(ctx, u, password)
	default:
		// Etwa Konten, die nur per SSO hineindürfen.
		_ = s.burn(ctx, password)
		return nil, fmt.Errorf("%w: %s", ErrNoProvider, u.AuthProviderID)
	}
	if err != nil {
		return nil, err
	}
	// Erst nach geprüftem Passwort: Wer es nicht kennt, erfährt nichts über das Konto.
	if err := s.CheckAccess(u, remoteIP); err != nil {
		return nil, err
	}
	if err := s.Users.LoginSucceeded(ctx, u.ID, true); err != nil {
		return nil, err
	}
	u.InvalidLogins = 0
	return u, nil
}

// CheckAccess prüft, ob sich das Konto jetzt und von dieser Adresse anmelden darf. SSO und Quick Connect benutzen es auch.
func (s *Service) CheckAccess(u *User, remoteIP string) error {
	switch {
	case u.IsDisabled && u.MaxInvalidLogins != nil && u.InvalidLogins >= *u.MaxInvalidLogins && *u.MaxInvalidLogins > 0:
		return fmt.Errorf("%w: %s", ErrLockedOut, u.Name)
	case u.IsDisabled:
		return fmt.Errorf("%w: %s", ErrDisabled, u.Name)
	case !u.EnableRemoteAccess && !s.IsLocal(remoteIP):
		return fmt.Errorf("%w: %s", ErrRemoteDenied, u.Name)
	case !scheduleAllowed(u.Schedules, s.now()):
		return fmt.Errorf("%w: %s", ErrScheduleDenied, u.Name)
	}
	return nil
}

// unknownUser: Den Namen gibt es hier nicht. Vielleicht kennt ihn das Verzeichnis (neues Konto oder ein anderes Suchattribut).
func (s *Service) unknownUser(ctx context.Context, name, password string) (*User, error) {
	if s.LDAP == nil || !s.LDAP.Enabled() {
		if err := s.burn(ctx, password); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: unbekannter Name", ErrInvalidCredentials)
	}
	return s.LDAP.Authenticate(ctx, name, password)
}

func (s *Service) ldapUser(ctx context.Context, u *User, name, password string) (*User, error) {
	if s.LDAP == nil {
		return nil, fmt.Errorf("%w: kein Server eingetragen", ErrDirectoryConfig)
	}
	found, err := s.LDAP.Authenticate(ctx, name, password)
	if errors.Is(err, ErrInvalidCredentials) {
		return nil, s.failed(ctx, u, err)
	}
	return found, err
}

// localUser prüft das gespeicherte Passwort. Je Konto läuft nur eine Prüfung: Sonst ließen sich mit gleichzeitigen Anfragen mehr
// Passwörter probieren, als die Sperre zulässt.
func (s *Service) localUser(ctx context.Context, u *User, password string) (*User, error) {
	unlock, err := s.locks.lock(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if u, err = s.Users.ByID(ctx, u.ID); err != nil {
		return nil, err
	}
	if u == nil || !isProvider(providerOf(u), DefaultProviderID) {
		return nil, ErrInvalidCredentials
	}
	if u.Password == "" && password == "" {
		return u, nil // Konten ohne Passwort lässt das Original zu
	}
	if u.Password == "" {
		_ = s.burn(ctx, password)
		return nil, s.failed(ctx, u, ErrInvalidCredentials)
	}
	h, err := ParsePasswordHash(u.Password)
	if err != nil {
		return nil, fmt.Errorf("Passwort von %s: %w", u.Name, err)
	}
	ok, err := s.verify(ctx, h, password)
	if err != nil {
		return nil, fmt.Errorf("Passwort von %s: %w", u.Name, err)
	}
	if !ok {
		return nil, s.failed(ctx, u, ErrInvalidCredentials)
	}
	if h.outdated() && !u.IsDisabled {
		if err := s.savePassword(ctx, u, password); err != nil {
			s.Log.Warn("Passwort-Hash nicht auf das heutige Verfahren umgestellt", "nutzer", u.Name, "err", err)
		}
	}
	return u, nil
}

// failed zählt den Fehlversuch und sperrt das Konto, wenn die Grenze erreicht ist.
func (s *Service) failed(ctx context.Context, u *User, cause error) error {
	// Der Fehlversuch zählt auch, wenn der Client inzwischen aufgelegt hat.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	n, err := s.Users.LoginFailed(ctx, u.ID)
	if err == nil && u.MaxInvalidLogins != nil && *u.MaxInvalidLogins > 0 && n >= *u.MaxInvalidLogins && !u.IsDisabled {
		s.Log.Warn("Konto nach Fehlversuchen gesperrt", "nutzer", u.Name, "versuche", n)
		err = s.Users.Lock(ctx, u.ID)
	}
	if err != nil {
		s.Log.Error("Fehlversuch nicht gespeichert", "nutzer", u.Name, "err", err)
	}
	return cause
}

func (s *Service) withHashSlot(ctx context.Context, fn func() error) error {
	select {
	case s.hash <- struct{}{}:
		defer func() { <-s.hash }()
		return fn()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) verify(ctx context.Context, h PasswordHash, password string) (ok bool, err error) {
	err = s.withHashSlot(ctx, func() error { ok, err = h.Verify(password); return err })
	return ok, err
}

// burn rechnet einen Hash ohne Ergebnis, damit unbekannte Namen nicht an der Antwortzeit zu erkennen sind.
func (s *Service) burn(ctx context.Context, password string) error {
	_, err := s.verify(ctx, s.dummy, password)
	return err
}

func (s *Service) savePassword(ctx context.Context, u *User, password string) error {
	hash := ""
	if password != "" {
		err := s.withHashSlot(ctx, func() (err error) { hash, err = HashPassword(password); return err })
		if err != nil {
			return err
		}
	}
	if err := s.Users.SavePassword(ctx, u.ID, hash); err != nil {
		return err
	}
	u.Password = hash
	return nil
}

// CheckPassword prüft das heutige Passwort eines angemeldeten Nutzers, bevor er es ändert; Fehlversuche zählen mit.
func (s *Service) CheckPassword(ctx context.Context, id dto.ID, password, remoteIP string) error {
	return s.limited(remoteIP, func() error { return s.checkPassword(ctx, id, password) })
}

func (s *Service) checkPassword(ctx context.Context, id dto.ID, password string) error {
	u, err := s.Users.ByID(ctx, id)
	if err != nil {
		return err
	}
	switch {
	case u == nil:
		return fmt.Errorf("%w: Nutzer", ErrNotFound)
	case isProvider(providerOf(u), DefaultProviderID):
		_, err = s.localUser(ctx, u, password)
	case isProvider(providerOf(u), LDAPProviderID):
		_, err = s.ldapUser(ctx, u, u.Name, password)
	default:
		err = fmt.Errorf("%w: %s", ErrNoProvider, u.AuthProviderID)
	}
	return err
}

// ChangePassword setzt ein neues Passwort dort, wo sich das Konto anmeldet. Leer entfernt es (nur lokale Konten, nie Administratoren).
// Ob der Aufrufer das darf, prüft er vorher selbst (siehe CheckPassword).
func (s *Service) ChangePassword(ctx context.Context, id dto.ID, password string) error {
	u, err := s.Users.ByID(ctx, id)
	if err != nil {
		return err
	}
	if u == nil {
		return fmt.Errorf("%w: Nutzer", ErrNotFound)
	}
	if u.IsAdmin && strings.TrimSpace(password) == "" {
		return ErrEmptyAdminPassword
	}
	switch p := providerOf(u); {
	case isProvider(p, DefaultProviderID):
		err = s.savePassword(ctx, u, password)
	case isProvider(p, LDAPProviderID) && s.LDAP != nil:
		err = s.LDAP.ChangePassword(ctx, u, password)
	default:
		err = ErrPasswordUnsupported
	}
	if err == nil && s.PasswordChanged != nil {
		s.PasswordChanged(ctx, u.ID)
	}
	return err
}
