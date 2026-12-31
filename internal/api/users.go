package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerUsers() {
	s.on("GetUsers", s.getUsers)
	s.on("GetPublicUsers", s.getPublicUsers)
	s.on("GetUserById", s.getUserByID)
	s.on("GetCurrentUser", s.getCurrentUser)
	s.on("CreateUserByName", s.createUser)
	s.on("DeleteUser", s.deleteUser)
	s.on("UpdateUser", s.updateUser)
	s.on("UpdateUserPolicy", s.updateUserPolicy)
	s.on("UpdateUserConfiguration", s.updateUserConfiguration)
	s.on("UpdateUserPassword", s.updateUserPassword)
	s.registerLogin()   // users_login.go: Anmeldung, Quick Connect, LDAP, SSO
	s.registerDevices() // users_devices.go: Geräte, Schlüssel, Anzeige-Einstellungen
	s.registerStartup() // users_startup.go: Ersteinrichtung
}

const smallBody = 64 << 10 // Grenze für Anfragen, die schon ohne Anmeldung möglich sind

// limitedBody liest JSON mit einer engeren Grenze als Ctx.Body.
func limitedBody(c *Ctx, max int64, ziel any) error {
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, max)
	return c.Body(ziel)
}

// fieldsRequired meldet fehlende Pflichtfelder in einer Antwort.
func fieldsRequired(namen ...string) error {
	e := &Error{Status: http.StatusBadRequest, fields: map[string][]string{}}
	for _, n := range namen {
		e.fields[n] = []string{"The " + n[strings.LastIndexByte(n, '.')+1:] + " field is required."}
	}
	return e
}

// authFail beantwortet Fehler der Anmeldung. Der Grund steht wie im Original nur im Log.
func authFail(c *Ctx, err error) error {
	code, _ := auth.Status(err)
	if code == http.StatusInternalServerError {
		return err
	}
	if t := (auth.TooManyAttempts{}); errors.As(err, &t) {
		c.W.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(t.Wait.Seconds()))))
	}
	return c.Text(code, "Error processing request.")
}

// authDone beantwortet eine Änderung ohne Inhalt.
func authDone(c *Ctx, err error) error {
	if err != nil {
		return authFail(c, err)
	}
	return c.NoContent()
}

// userDto ist GetUserDto. Die Adresse des Clients (remote) wertet schon das Original nicht mehr aus.
func (s *Server) userDto(u *store.User, _ string) dto.UserDto {
	k, p := u.Config, u.Policy
	apps := s.Config.Server().CastReceiverApplications
	i := slices.IndexFunc(apps, func(a dto.CastReceiverApplication) bool { return a.Id == u.Config.CastReceiverId })
	k.CastReceiverId = ""
	if len(apps) > 0 {
		k.CastReceiverId = apps[max(i, 0)].Id
	}
	p.EnableLyricManagement = false // das Original vergisst dieses Recht in der Antwort; es gilt trotzdem
	d := dto.UserDto{Name: u.Name, DisplayName: u.DisplayName, Id: u.ID, ServerId: s.ID, EnableAutoLogin: dto.P(u.EnableAutoLogin), LastLoginDate: u.LastLoginDate.Ptr(), LastActivityDate: u.LastActivityDate.Ptr(),
		HasPassword: dto.P(true), HasConfiguredPassword: dto.P(true), HasConfiguredEasyPassword: dto.P(false), Configuration: &k, Policy: &p}
	if u.ImagePath != "" {
		d.PrimaryImageTag = images.CacheTag(u.ImagePath, u.ImageModified)
	}
	return d
}

func (s *Server) listUsers(c *Ctx, passt func(u *store.User) bool) error {
	l, err := s.Store.Users(c.R.Context())
	if err != nil {
		return err
	}
	r := dto.List[dto.UserDto]{}
	for _, u := range l {
		if passt(u) {
			d := s.userDto(u, clientIP(c))
			if c.User() == nil && !c.Auth.IsAPIKey {
				d.DisplayName = "" // vor der Anmeldung erfährt niemand die vollen Namen
			}
			r = append(r, d)
		}
	}
	return c.JSON(r)
}

func (s *Server) getUsers(c *Ctx) error {
	hidden, disabled := c.Bool("isHidden"), c.Bool("isDisabled")
	return s.listUsers(c, func(u *store.User) bool {
		return (hidden == nil || u.Policy.IsHidden == *hidden) && (disabled == nil || u.Policy.IsDisabled == *disabled)
	})
}

// getPublicUsers liefert die Konten für die Auswahl vor der Anmeldung.
func (s *Server) getPublicUsers(c *Ctx) error {
	fertig, local := s.Config.Server().IsStartupWizardCompleted, s.Net.IsLocal(c.Client.IP)
	return s.listUsers(c, func(u *store.User) bool {
		if u.Policy.IsHidden || u.Policy.IsDisabled {
			return false
		}
		return !fertig || (local || u.Policy.EnableRemoteAccess) && (!c.Auth.Valid || c.Auth.DeviceID == "" || s.Sessions.CanAccessDevice(u, c.Auth.DeviceID))
	})
}

// userID liest eine ID aus dem Pfad; die leere ID ist wie im Original eine ungültige Anfrage.
func userID(c *Ctx) dto.ID {
	id := c.ID("userId")
	if id.IsEmpty() {
		c.invalid("userId", c.Str("userId"))
	}
	return id
}

func (s *Server) getUserByID(c *Ctx) error {
	u, err := s.Store.User(c.R.Context(), userID(c))
	if err != nil {
		return err
	}
	if u == nil {
		return &Error{Status: http.StatusNotFound, Text: "User not found"}
	}
	return c.JSON(s.userDto(u, clientIP(c)))
}

func (s *Server) getCurrentUser(c *Ctx) error {
	if c.User() == nil {
		return &Error{Status: http.StatusBadRequest}
	}
	return c.JSON(s.userDto(c.User(), clientIP(c)))
}

func (s *Server) createUser(c *Ctx) error {
	var b dto.CreateUserByName
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if b.Name == "" {
		return fieldsRequired("Name")
	}
	hash := ""
	if b.Password != "" {
		var err error
		if hash, err = auth.HashPassword(b.Password); err != nil {
			return authFail(c, err)
		}
	}
	u, err := s.accounts().create(c.R.Context(), auth.NewUser{Name: b.Name, Password: hash})
	if err != nil {
		return authFail(c, err)
	}
	if hash != "" {
		s.Bus.Publish(event.UserChanged{User: u, Password: true})
	}
	return c.JSON(s.userDto(u, clientIP(c)))
}

func countUsers(l []*store.User, f func(p *dto.UserPolicy) bool) (n int) {
	for _, u := range l {
		if f(&u.Policy) {
			n++
		}
	}
	return n
}

func policyAdmin(p *dto.UserPolicy) bool   { return p.IsAdministrator }
func policyEnabled(p *dto.UserPolicy) bool { return !p.IsDisabled }

// mayDelete lässt weder das letzte Konto noch den letzten Administrator löschen.
func mayDelete(u *store.User, all []*store.User) error {
	if len(all) == 1 || u.Policy.IsAdministrator && countUsers(all, policyAdmin) == 1 {
		return auth.ErrBadRequest
	}
	return nil
}

func (s *Server) deleteUser(c *Ctx) error {
	switch err := s.removeUser(c.R.Context(), userID(c)); {
	case err == ErrNotFound:
		return err
	case err != nil:
		return authFail(c, err)
	}
	return c.NoContent()
}

// removeUser meldet ein Konto ab und löscht es mit allem, was nur ihm gehört.
func (s *Server) removeUser(ctx context.Context, id dto.ID) error {
	all, err := s.Store.Users(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(u *store.User) bool { return u.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if err := mayDelete(all[i], all); err != nil { // vor dem Abmelden prüfen, beim Löschen noch einmal
		return err
	}
	if err := s.Sessions.RevokeUser(ctx, id, ""); err != nil {
		return err
	}
	if err := s.releasePlaylists(ctx, id); err != nil {
		return err
	}
	u, err := s.Store.RemoveUser(ctx, id, mayDelete)
	if err != nil {
		return err
	}
	if u != nil {
		s.accounts().removeImage(ctx, u.ImagePath)
		s.Bus.Publish(event.UserChanged{User: u, Deleted: true})
	}
	return nil
}

// releasePlaylists gibt die Wiedergabelisten eines Kontos an den weiter, der sie mit bearbeiten darf, und entfernt nicht geteilte
// (RemovePlaylistsAsync). Anders als dort bleiben Listen unberührt, die anderen gehören und nur mit dem Konto geteilt sind.
func (s *Server) releasePlaylists(ctx context.Context, user dto.ID) error {
	l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindPlaylist}}, store.LoadAll)
	if err != nil {
		return err
	}
	for _, p := range l {
		if p.Data.OwnerUserId != user {
			continue
		}
		erben := slices.DeleteFunc(slices.Clone(p.Data.Shares), func(x store.PlaylistShare) bool { return x.UserId == user })
		slices.SortStableFunc(erben, func(a, b store.PlaylistShare) int {
			switch {
			case a.CanEdit == b.CanEdit:
				return 0
			case a.CanEdit:
				return -1
			}
			return 1
		})
		switch {
		case len(erben) > 0:
			p.Data.OwnerUserId, p.Data.Shares = erben[0].UserId, erben[1:]
			err = s.Library.Update(ctx, event.ReasonEdit, p)
		case !p.Data.OpenAccess:
			err = s.Library.Delete(ctx, library.DeleteOptions{}, p)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// editTarget ist das Konto aus userId, sonst das eigene, sofern der Absender es ändern darf (AssertCanUpdateUser).
func editTarget(c *Ctx, denied string) (*store.User, error) {
	var id dto.ID
	if c.Str("userId") != "" || c.User() == nil {
		id = userID(c)
	} else {
		id = c.User().ID
	}
	u, err := c.S.Store.User(c.R.Context(), id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrNotFound
	}
	if !c.IsAdmin() && (c.User().ID != id || !u.Policy.EnableUserPreferenceAccess) {
		return nil, &Error{Status: http.StatusForbidden, Text: denied}
	}
	return u, nil
}

func (s *Server) updateUser(c *Ctx) error {
	u, err := editTarget(c, "User update not allowed.")
	if err != nil {
		return err
	}
	var b dto.UserDto
	if err := limitedBody(c, 1<<20, &b); err != nil {
		return err
	}
	if b.Name != u.Name {
		if err := s.accounts().Rename(c.R.Context(), u.ID, b.Name); err != nil {
			return authFail(c, err)
		}
	}
	if b.Configuration != nil {
		err = s.saveConfiguration(c.R.Context(), u.ID, b.Configuration)
	}
	return authDone(c, err)
}

func (s *Server) updateUserConfiguration(c *Ctx) error {
	u, err := editTarget(c, "User configuration update not allowed")
	if err != nil {
		return err
	}
	var b dto.UserConfiguration
	if err := limitedBody(c, 1<<20, &b); err != nil {
		return err
	}
	return authDone(c, s.saveConfiguration(c.R.Context(), u.ID, &b))
}

// saveConfiguration ist UpdateConfigurationAsync; ein Ereignis gibt es dafür im Original nicht.
func (s *Server) saveConfiguration(ctx context.Context, id dto.ID, k *dto.UserConfiguration) error {
	apps := s.Config.Server().CastReceiverApplications
	_, err := s.accounts().update(ctx, id, func(u *store.User) error {
		n := *k
		if n.CastReceiverId == "" || !slices.ContainsFunc(apps, func(a dto.CastReceiverApplication) bool { return a.Id == n.CastReceiverId }) {
			n.CastReceiverId = u.Config.CastReceiverId
		}
		u.Config = n
		return nil
	})
	return err
}

func (s *Server) updateUserPolicy(c *Ctx) error {
	id, ctx := userID(c), c.R.Context()
	var n dto.UserPolicy
	if err := limitedBody(c, 1<<20, &n); err != nil {
		return err
	}
	var fehlt []string
	for _, x := range [][2]string{{"PasswordResetProviderId", n.PasswordResetProviderId}, {"AuthenticationProviderId", n.AuthenticationProviderId}} {
		if strings.TrimSpace(x[1]) == "" {
			fehlt = append(fehlt, x[0])
		}
	}
	if len(fehlt) > 0 {
		return fieldsRequired(fehlt...)
	}
	nein := func(text string) error { return &Error{Status: http.StatusForbidden, Text: text} }
	sperren := false
	u, err := s.accounts().update(ctx, id, func(u *store.User) error {
		alt := u.Policy
		all, err := s.Store.Users(ctx)
		if err != nil {
			return err
		}
		sperren = n.IsDisabled && !alt.IsDisabled
		switch {
		case !n.IsAdministrator && alt.IsAdministrator && countUsers(all, policyAdmin) == 1:
			return nein("There must be at least one user in the system with administrative access.")
		case n.IsDisabled && alt.IsAdministrator:
			return nein("Administrators cannot be disabled.")
		case sperren && countUsers(all, policyEnabled) == 1:
			return nein("There must be at least one enabled user in the system.")
		}
		if n.LoginAttemptsBeforeLockout == 0 { // Clients schicken 0, wenn die Vorgabe gemeint ist
			n.LoginAttemptsBeforeLockout = 3
		}
		// Diese beiden nimmt das Original nicht entgegen.
		n.BlockedChannels, n.BlockedMediaFolders = alt.BlockedChannels, alt.BlockedMediaFolders
		u.Policy = n
		return nil
	})
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, auth.ErrNotFound):
		return ErrNotFound
	case err != nil:
		return err
	}
	if sperren {
		if err := s.Sessions.RevokeUser(ctx, id, c.Auth.Token); err != nil {
			return err
		}
	}
	s.Bus.Publish(event.UserChanged{User: u, Policy: true})
	if err := s.dropDevices(ctx, u); err != nil {
		s.Log.Error("Nicht mehr erlaubte Geräte nicht abgemeldet", "nutzer", u.Name, "fehler", err)
	}
	return c.NoContent()
}

func (s *Server) updateUserPassword(c *Ctx) error {
	u, err := editTarget(c, "User is not allowed to update the password.")
	if err != nil {
		return err
	}
	var b dto.UpdateUserPassword
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	ctx := c.R.Context()
	if b.ResetPassword {
		return authDone(c, s.Login.ChangePassword(ctx, u.ID, ""))
	}
	if !c.IsAdmin() || c.User() != nil && c.Str("userId") != "" && c.User().ID == u.ID {
		err := s.Login.CheckPassword(ctx, u.ID, b.CurrentPw, clientIP(c))
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return &Error{Status: http.StatusForbidden, Text: "Invalid user or password entered."}
		}
		if err != nil {
			return authFail(c, err)
		}
	}
	if err := s.Login.ChangePassword(ctx, u.ID, b.NewPw); err != nil {
		return authFail(c, err)
	}
	return authDone(c, s.Sessions.RevokeUser(ctx, u.ID, c.Auth.Token))
}
