package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// accounts ist die Kontenverwaltung über dem Bestand (UserManager) und zugleich die Sicht der Anmeldung darauf (auth.Users).
type accounts struct {
	store *store.Store
	bus   *event.Bus
	dir   string // Ordner der Profilbilder, je Konto ein Unterordner
}

var _ auth.Users = accounts{}

func (d *Deps) accounts() accounts { return accounts{d.Store, d.Bus, d.Config.Users()} }

// errUnchanged bricht UpdateUser ab, wenn es nichts zu speichern gibt.
var errUnchanged = errors.New("unverändert")

func authUser(u *store.User) *auth.User {
	if u == nil {
		return nil
	}
	p := &u.Policy
	a := &auth.User{ID: u.ID, Name: u.Name, DisplayName: u.DisplayName, Password: u.Password, AuthProviderID: p.AuthenticationProviderId, PasswordResetProviderID: p.PasswordResetProviderId,
		IsAdmin: p.IsAdministrator, IsDisabled: p.IsDisabled, HasImage: u.ImagePath != "", EnableRemoteAccess: p.EnableRemoteAccess,
		InvalidLogins: p.InvalidLoginAttemptCount, Schedules: p.AccessSchedules}
	if n := p.LoginAttemptsBeforeLockout; n >= 0 {
		a.MaxInvalidLogins = &n
	}
	return a
}

func (a accounts) ByID(ctx context.Context, id dto.ID) (*auth.User, error) {
	u, err := a.store.User(ctx, id)
	return authUser(u), err
}

func (a accounts) ByName(ctx context.Context, name string) (*auth.User, error) {
	u, err := a.store.UserByName(ctx, name)
	return authUser(u), err
}

// nameError macht aus einem vergebenen Namen eine ungültige Anfrage wie im Original.
func nameError(err error) error {
	if errors.Is(err, store.ErrNameTaken) {
		return fmt.Errorf("%w: %w", auth.ErrBadRequest, err)
	}
	return err
}

func checkName(name string) error {
	if !auth.ValidUsername(name) {
		return fmt.Errorf("%w: unzulässiger Benutzername", auth.ErrBadRequest)
	}
	return nil
}

// Create legt ein Konto mit allen Angaben in einem Schritt an.
func (a accounts) Create(ctx context.Context, n auth.NewUser) (*auth.User, error) {
	u, err := a.create(ctx, n)
	return authUser(u), err
}

func (a accounts) create(ctx context.Context, n auth.NewUser) (*store.User, error) {
	if err := checkName(n.Name); err != nil {
		return nil, err
	}
	u := store.NewUser(n.Name)
	u.Password = n.Password
	if n.AuthProviderID != "" {
		u.Policy.AuthenticationProviderId = n.AuthProviderID
	}
	if n.PasswordResetProviderID != "" {
		u.Policy.PasswordResetProviderId = n.PasswordResetProviderID
	}
	setAccess(&u.Policy, n.Access)
	if err := a.store.AddUser(ctx, u); err != nil {
		return nil, nameError(err)
	}
	a.bus.Publish(event.UserChanged{User: u, Created: true})
	return u, nil
}

// update ändert ein Konto; fehlt es, ist das auth.ErrNotFound. Ohne Änderung ist das Ergebnis nil.
func (a accounts) update(ctx context.Context, id dto.ID, f func(u *store.User) error) (*store.User, error) {
	u, err := a.store.UpdateUser(ctx, id, f)
	switch {
	case errors.Is(err, errUnchanged):
		return nil, nil
	case err != nil:
		return nil, nameError(err)
	case u == nil:
		return nil, fmt.Errorf("%w: Nutzer", auth.ErrNotFound)
	}
	return u, nil
}

func (a accounts) Rename(ctx context.Context, id dto.ID, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	u, err := a.update(ctx, id, func(u *store.User) error {
		if u.Name == name {
			return errUnchanged
		}
		u.Name = name
		return nil
	})
	if u != nil {
		a.bus.Publish(event.UserChanged{User: u})
	}
	return err
}

func (a accounts) All(ctx context.Context) ([]*auth.User, error) {
	all, err := a.store.Users(ctx)
	l := make([]*auth.User, len(all))
	for i, u := range all {
		l[i] = authUser(u)
	}
	return l, err
}

func (a accounts) SetDisplayName(ctx context.Context, id dto.ID, name string) error {
	return a.setDisplayName(ctx, id, name, false)
}

func (a accounts) setDisplayName(ctx context.Context, id dto.ID, name string, manual bool) error {
	if err := a.store.SetDisplayName(ctx, id, name, manual); err != nil {
		return err
	}
	u, err := a.store.User(ctx, id)
	if u != nil {
		a.bus.Publish(event.UserChanged{User: u})
	}
	return err
}

func (a accounts) SavePassword(ctx context.Context, id dto.ID, hash string) error {
	_, err := a.update(ctx, id, func(u *store.User) error { u.Password = hash; return nil })
	return err
}

func (a accounts) SetAuthProvider(ctx context.Context, id dto.ID, provider string) error {
	_, err := a.update(ctx, id, func(u *store.User) error {
		if u.Policy.AuthenticationProviderId == provider {
			return errUnchanged
		}
		u.Policy.AuthenticationProviderId = provider
		return nil
	})
	return err
}

func setAccess(p *dto.UserPolicy, a auth.Access) (changed bool) {
	for _, x := range []struct {
		ziel *bool
		wert *bool
	}{{&p.IsAdministrator, a.Admin}, {&p.EnableAllFolders, a.AllFolders}, {&p.EnableLiveTvAccess, a.LiveTV}, {&p.EnableLiveTvManagement, a.LiveTVManagement}} {
		if x.wert != nil && *x.ziel != *x.wert {
			*x.ziel, changed = *x.wert, true
		}
	}
	if a.AllFolders != nil && !*a.AllFolders && !slices.Equal(p.EnabledFolders, a.Folders) {
		p.EnabledFolders, changed = slices.Clone(a.Folders), true
	}
	return changed
}

// SetAccess übernimmt Rechte von LDAP oder SSO. Das geschieht bei jeder Anmeldung; gemeldet wird nur eine wirkliche Änderung.
func (a accounts) SetAccess(ctx context.Context, id dto.ID, access auth.Access) error {
	u, err := a.update(ctx, id, func(u *store.User) error {
		if !setAccess(&u.Policy, access) {
			return errUnchanged
		}
		return nil
	})
	if u != nil {
		a.bus.Publish(event.UserChanged{User: u, Policy: true})
	}
	return err
}

func (a accounts) LoginSucceeded(ctx context.Context, id dto.ID, session bool) error {
	return a.store.LoginDone(ctx, id, session)
}

func (a accounts) LoginFailed(ctx context.Context, id dto.ID) (int, error) {
	return a.store.LoginFailed(ctx, id)
}

// Lock sperrt ein Konto nach zu vielen Fehlversuchen.
func (a accounts) Lock(ctx context.Context, id dto.ID) error {
	u, err := a.update(ctx, id, func(u *store.User) error {
		if u.Policy.IsDisabled {
			return errUnchanged
		}
		u.Policy.IsDisabled = true
		return nil
	})
	if u != nil {
		a.bus.Publish(event.UserChanged{User: u, Lockout: true})
	}
	return err
}

var reImageExt = regexp.MustCompile(`^\.[a-z0-9]{2,5}$`)

// SetImage legt das Profilbild unter <Ordner>/<Name>/profile.<Endung> ab.
func (a accounts) SetImage(ctx context.Context, id dto.ID, img auth.Image) error {
	if !reImageExt.MatchString(img.Ext) {
		return fmt.Errorf("%w: Bildart", auth.ErrBadRequest)
	}
	old := ""
	u, err := a.update(ctx, id, func(u *store.User) error {
		dir := filepath.Join(a.dir, u.Name)
		if filepath.Dir(dir) != filepath.Clean(a.dir) { // Namen prüft schon das Anlegen; hier geht es um einen Pfad
			return fmt.Errorf("%w: Benutzername taugt nicht als Ordner", auth.ErrBadRequest)
		}
		path := filepath.Join(dir, "profile"+img.Ext)
		if err := config.WriteFile(path, img.Data); err != nil {
			return err
		}
		old, u.ImagePath, u.ImageModified = u.ImagePath, path, dto.Now()
		return nil
	})
	if err == nil && old != u.ImagePath {
		a.removeImage(ctx, old)
	}
	return err
}

// DeleteImage entfernt das Profilbild samt Datei.
func (a accounts) DeleteImage(ctx context.Context, id dto.ID) error {
	old := ""
	u, err := a.update(ctx, id, func(u *store.User) error {
		if u.ImagePath == "" {
			return errUnchanged
		}
		old, u.ImagePath, u.ImageModified = u.ImagePath, "", dto.Time{}
		return nil
	})
	if u != nil {
		a.removeImage(ctx, old)
	}
	return err
}

// removeImage löscht eine Bilddatei, aber nur im Ordner der Profilbilder und nur, wenn kein anderes Konto sie benutzt: Nach einer
// Umbenennung kann der Ordner einem neuen Konto mit dem alten Namen gehören.
func (a accounts) removeImage(ctx context.Context, path string) {
	rel, err := filepath.Rel(a.dir, path)
	if path == "" || err != nil || rel == "." || !filepath.IsLocal(rel) {
		return
	}
	l, err := a.store.Users(ctx)
	if err != nil || slices.ContainsFunc(l, func(u *store.User) bool { return u.ImagePath == path }) {
		return
	}
	if err := os.Remove(path); err == nil || errors.Is(err, fs.ErrNotExist) {
		if d := filepath.Dir(path); strings.HasPrefix(d, filepath.Clean(a.dir)+string(filepath.Separator)) {
			_ = os.Remove(d) // klappt nur, wenn der Ordner leer ist
		}
	}
}
