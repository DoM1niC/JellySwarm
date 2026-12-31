package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

func (s *Server) registerLogin() {
	s.on("AuthenticateUserByName", s.authenticateByName)
	s.on("AuthenticateUser", s.authenticateUser)
	s.on("AuthenticateWithQuickConnect", s.authenticateWithQuickConnect)
	s.on("ForgotPassword", s.forgotPassword)
	s.on("ForgotPasswordPin", s.forgotPasswordPin)
	s.on("GetAuthProviders", func(c *Ctx) error { return c.JSON(s.Login.AuthProviders()) })
	s.on("GetPasswordResetProviders", func(c *Ctx) error { return c.JSON(s.Login.PasswordResetProviders()) })
	s.on("GetQuickConnectEnabled", func(c *Ctx) error { return c.JSON(s.QuickConnect.Enabled()) })
	s.on("InitiateQuickConnect", s.initiateQuickConnect)
	s.on("GetQuickConnectState", s.quickConnectState)
	s.on("AuthorizeQuickConnect", s.authorizeQuickConnect)
}

// remoteKey trägt die Adresse des Clients vom SSO-Handler bis zum Anlegen der Sitzung.
type remoteKey struct{}

// BuildAuth setzt Login, LDAP, SSO und QuickConnect in d. Config, Store, Net, Bus, Log und Sessions müssen schon gesetzt sein.
// Die Einstellungen der beiden Plugins bleiben in deren Dateien.
func BuildAuth(d *Deps) error {
	id, err := serverID(filepath.Join(d.Config.Data(), "device.txt"))
	if err != nil {
		return err
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Server{ID: id} // nur für Sitzungen und Absender; Wege hat er keine
	users := d.accounts()
	d.LDAP = auth.NewLDAP(filepath.Join(d.Config.Plugins(), "LDAP-Auth.xml"), users, d.Log)
	d.Login = auth.New(auth.Options{
		Users: users, LDAP: d.LDAP, DataDir: d.Config.Program, Log: d.Log,
		IsLocal: func(ip string) bool {
			a, err := netip.ParseAddr(ip)
			return err == nil && s.Net.IsLocal(a)
		},
		PasswordChanged: func(ctx context.Context, id dto.ID) {
			if u, err := s.Store.User(ctx, id); err == nil && u != nil {
				s.Bus.Publish(event.UserChanged{User: u, Password: true})
			}
		},
	})
	d.QuickConnect = auth.NewQuickConnect(func() bool { return s.Config.Server().QuickConnectAvailable }, s.loginDirect, d.Log)
	d.SSO = auth.NewSSO(filepath.Join(d.Config.Plugins(), "SSO-Auth.xml"), auth.SSOOptions{
		Auth: d.Login, CreateSession: s.loginDirect, Caller: s.caller,
		ClientIP: func(r *http.Request) string { return s.Net.ClientOf(r).IP.String() },
		Origin: func(r *http.Request) (string, string) {
			c := s.Net.ClientOf(r)
			return c.Scheme, c.Host
		},
		BasePath: network.BasePath(d.Config.Network()), WebVersion: Version, Log: d.Log,
	})
	s.Deps = *d
	return nil
}

// authTasks sind die geplanten Aufgaben der Anmeldung.
func (s *Server) authTasks() []tasks.Task {
	return []tasks.Task{{
		Key: "LdapProfileImageSync", Class: "Jellyfin.Plugin.LDAP_Auth.LdapProfileImageSyncTask", Category: "Application",
		Name: "LDAP - Synchronize profile images", Description: "Synchronizes user profile images from LDAP.",
		Triggers: []dto.TaskTriggerInfo{tasks.Every(24 * time.Hour)}, Run: s.LDAP.SyncImages,
	}, {
		Key: "InstantLdapNames", Class: "Instant.Ldap.NamesTask", Category: "Application",
		Name: "Anzeigenamen aus LDAP übernehmen", Description: "Liest die vollen Namen aller LDAP-Konten, auch wenn sich jemand länger nicht angemeldet hat.",
		Triggers: []dto.TaskTriggerInfo{tasks.Startup(), tasks.Every(24 * time.Hour)}, Run: s.LDAP.SyncNames,
	}}
}

// authHandler beantwortet /sso/… und /Ldap/… (die Wege der beiden Plugins, ohne BaseUrl).
func (s *Server) authHandler() http.Handler {
	sso, ldap := s.SSO.Handler(), s.LDAP.Handler(s.caller)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := s.Net.ClientOf(r).IP
		if ok, grund := s.Net.Allowed(ip); !ok {
			s.Log.Warn("Anfrage abgewiesen", "von", ip, "grund", grund)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), remoteKey{}, ip.String()))
		switch p := strings.ToLower(r.URL.Path); {
		case strings.HasPrefix(p, "/sso/"):
			sso.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/ldap/"):
			ldap.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// caller bestimmt den Absender einer Anfrage außerhalb der API mit denselben Regeln wie dort. Karten gelten hier nicht.
func (s *Server) caller(r *http.Request) (auth.Caller, error) {
	c := &Ctx{R: r, S: s, Client: s.Net.ClientOf(r), query: newQuery(r.URL.RawQuery)}
	var err error
	if c.Auth, err = s.identify(r.Context(), r, c.query, false); err != nil {
		return auth.Caller{}, err
	}
	if err = s.allow(c, angemeldet); err != nil {
		return auth.Caller{}, err
	}
	a := auth.Caller{IsAdmin: c.IsAdmin()}
	if u := c.User(); u != nil {
		a.UserID, a.CanEditPreferences = u.ID, u.Policy.EnableUserPreferenceAccess
	}
	return a, nil
}

func clientIP(c *Ctx) string { return c.Client.IP.String() }

// loginDirect meldet ein Konto ohne Kennwort an (AuthenticateDirect); SSO und Quick Connect haben es vorher geprüft.
func (s *Server) loginDirect(ctx context.Context, id dto.ID, app, device, deviceID, version string) (dto.AuthenticationResult, error) {
	u, err := s.Store.User(ctx, id)
	switch {
	case err != nil:
		return dto.AuthenticationResult{}, err
	case u == nil:
		return dto.AuthenticationResult{}, fmt.Errorf("%w: Nutzer", auth.ErrNotFound)
	case u.Policy.IsDisabled:
		return dto.AuthenticationResult{}, fmt.Errorf("%w: %s", auth.ErrDisabled, u.Name)
	}
	remote, _ := ctx.Value(remoteKey{}).(string)
	return s.loginSession(ctx, u, session.Info{Client: app, Version: version, DeviceID: deviceID, Device: device, Remote: remote})
}

func clientComplete(i session.Info) error {
	if i.Client == "" || i.Version == "" || i.DeviceID == "" || i.Device == "" {
		return fmt.Errorf("%w: Angaben zum Gerät fehlen", auth.ErrBadRequest)
	}
	return nil
}

// loginSession legt für ein geprüftes Konto Token und Sitzung an (Rest von AuthenticateNewSessionInternal).
func (s *Server) loginSession(ctx context.Context, u *store.User, i session.Info) (dto.AuthenticationResult, error) {
	if err := clientComplete(i); err != nil {
		return dto.AuthenticationResult{}, err
	}
	r, err := s.Sessions.Login(ctx, u, i)
	switch {
	case errors.Is(err, session.ErrDeviceDenied), errors.Is(err, session.ErrTooManySessions):
		err = fmt.Errorf("%w: %w", auth.ErrNotAllowed, err)
	case errors.Is(err, session.ErrInvalid):
		err = fmt.Errorf("%w: %w", auth.ErrBadRequest, err)
	}
	if err != nil {
		return dto.AuthenticationResult{}, err
	}
	r.User, r.ServerId = dto.P(s.userDto(u, i.Remote)), s.ID
	s.Bus.Publish(event.Login{User: u, Name: u.Name, Client: i.Client, Device: i.Device, DeviceID: i.DeviceID, Version: i.Version, Remote: i.Remote, OK: true})
	return r, nil
}

func (s *Server) authenticateByName(c *Ctx) error {
	var b dto.AuthenticateUserByName
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	return s.authenticate(c, b.Username, b.Pw)
}

func (s *Server) authenticateUser(c *Ctx) error {
	u, err := s.Store.User(c.R.Context(), userID(c))
	if err != nil {
		return err
	}
	if u == nil {
		return &Error{Status: http.StatusNotFound, Text: "User not found"}
	}
	return s.authenticate(c, u.Name, c.Need("pw"))
}

func (s *Server) authenticate(c *Ctx, name, pw string) error {
	ctx, a := c.R.Context(), c.Auth
	i := session.Info{Client: a.Client, Version: a.Version, DeviceID: a.DeviceID, Device: a.Device, Remote: clientIP(c)}
	if err := clientComplete(i); err != nil {
		return authFail(c, err)
	}
	geprueft, err := s.Login.Authenticate(ctx, name, pw, i.Remote)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) || errors.Is(err, auth.ErrNoProvider) {
			u, _ := s.Store.UserByName(ctx, name)
			s.Bus.Publish(event.Login{User: u, Name: name, Client: i.Client, Device: i.Device, DeviceID: i.DeviceID, Version: i.Version, Remote: i.Remote})
		}
		return authFail(c, err)
	}
	u, err := s.Store.User(ctx, geprueft.ID) // samt neuer Zeit der Anmeldung
	if err != nil {
		return err
	}
	if u == nil {
		return authFail(c, auth.ErrInvalidCredentials)
	}
	r, err := s.loginSession(ctx, u, i)
	if err != nil {
		return authFail(c, err)
	}
	return c.JSON(r)
}

func (s *Server) forgotPassword(c *Ctx) error {
	var b dto.ForgotPasswordDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if b.EnteredUsername == "" {
		return fieldsRequired("EnteredUsername")
	}
	local := s.Net.IsLocal(c.Client.IP)
	if !local {
		s.Log.Warn("Kennwort vergessen: Anfrage von außerhalb des lokalen Netzes", "von", c.Client.IP)
	}
	r, err := s.Login.ForgotPassword(c.R.Context(), b.EnteredUsername, local)
	if err != nil {
		return authFail(c, err)
	}
	return c.JSON(r)
}

func (s *Server) forgotPasswordPin(c *Ctx) error {
	var b dto.ForgotPasswordPinDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if b.Pin == "" {
		return fieldsRequired("Pin")
	}
	r, err := s.Login.RedeemPin(c.R.Context(), b.Pin, clientIP(c))
	if err != nil {
		return authFail(c, err)
	}
	return c.JSON(r)
}

// quickFail nennt die beiden Fälle, die das Original im Klartext beantwortet.
func quickFail(c *Ctx, err error, unknown string) error {
	switch {
	case errors.Is(err, auth.ErrQuickConnectDisabled):
		return &Error{Status: http.StatusUnauthorized, Text: "Quick connect is disabled"}
	case unknown != "" && errors.Is(err, auth.ErrNotFound):
		return &Error{Status: http.StatusNotFound, Text: unknown}
	}
	return authFail(c, err)
}

func (s *Server) initiateQuickConnect(c *Ctx) error {
	a := c.Auth
	r, err := s.QuickConnect.TryConnect(auth.ClientInfo{App: a.Client, Device: a.Device, DeviceID: a.DeviceID, Version: a.Version}, clientIP(c))
	if err != nil {
		return quickFail(c, err, "")
	}
	return c.JSON(r)
}

func (s *Server) quickConnectState(c *Ctx) error {
	r, err := s.QuickConnect.CheckRequestStatus(c.Need("secret"))
	if err != nil {
		return quickFail(c, err, "Unknown secret")
	}
	return c.JSON(r)
}

func (s *Server) authorizeQuickConnect(c *Ctx) error {
	code := c.Need("code")
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	if err := s.QuickConnect.AuthorizeRequest(c.R.Context(), u.ID, code); err != nil {
		return quickFail(c, err, "")
	}
	return c.JSON(true)
}

func (s *Server) authenticateWithQuickConnect(c *Ctx) error {
	var b dto.QuickConnectDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if b.Secret == "" {
		return fieldsRequired("Secret")
	}
	r, err := s.QuickConnect.AuthorizedRequest(b.Secret)
	if err != nil {
		return authFail(c, err)
	}
	return c.JSON(r)
}
