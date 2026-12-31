package session

import (
	"context"
	"errors"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// defaultCaps gelten für Geräte, die sich noch nicht beschrieben haben.
var defaultCaps = &dto.ClientCapabilitiesDto{SupportsPersistentIdentifier: true}

// capabilities: mu ist gehalten.
func (m *Manager) capabilities(deviceID string) *dto.ClientCapabilitiesDto {
	if c := m.caps[deviceID]; c != nil {
		return c
	}
	return defaultCaps
}

// Capabilities liefert die zuletzt gemeldeten Fähigkeiten eines Geräts, sonst die Vorgaben. Das Ergebnis nicht verändern.
func (m *Manager) Capabilities(deviceID string) dto.ClientCapabilitiesDto {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.capabilities(deviceID)
}

// deviceAllowed: mu ist gehalten.
func (m *Manager) deviceAllowed(u *store.User, deviceID string) bool {
	return u.Policy.EnableAllDevices || u.Policy.IsAdministrator || strings.TrimSpace(deviceID) == "" ||
		slices.ContainsFunc(u.Policy.EnabledDevices, func(d string) bool { return strings.EqualFold(d, deviceID) }) ||
		!m.capabilities(deviceID).SupportsPersistentIdentifier
}

// CanAccessDevice meldet, ob u sich von diesem Gerät aus anmelden darf.
func (m *Manager) CanAccessDevice(u *store.User, deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deviceAllowed(u, deviceID)
}

// Login legt Token und Sitzung für einen schon geprüften Benutzer an (GetAuthorizationToken + LogSessionActivity). User und ServerId ergänzt der
// Aufrufer, und er meldet auch event.Login: Erfolg erst, wenn Login gelungen ist. ErrDeviceDenied und ErrTooManySessions zählen im Original nicht
// als gescheiterter Anmeldeversuch.
func (m *Manager) Login(ctx context.Context, u *store.User, i Info) (dto.AuthenticationResult, error) {
	var r dto.AuthenticationResult
	if u == nil || i.Client == "" || i.DeviceID == "" || i.Device == "" || i.Version == "" || max(len(i.Client), len(i.DeviceID), len(i.Device), len(i.Version)) > maxField {
		return r, ErrInvalid
	}
	m.login.Lock() // sonst kämen gleichzeitige Anmeldungen über MaxActiveSessions hinaus
	defer m.login.Unlock()
	if !m.CanAccessDevice(u, i.DeviceID) {
		return r, ErrDeviceDenied
	}
	if grenze := u.Policy.MaxActiveSessions; grenze >= 1 {
		n := 0
		m.mu.Lock()
		for _, s := range m.sessions {
			if s.user == u.ID {
				n++
			}
		}
		m.mu.Unlock()
		if n >= grenze {
			return r, ErrTooManySessions
		}
	}
	alte, err := m.Store.Devices(ctx, u.ID, i.DeviceID)
	if err != nil {
		return r, err
	}
	for _, d := range alte {
		if err := m.Logout(ctx, d); err != nil {
			m.Log.Error("Altes Token des Geräts nicht gelöscht", "fehler", err)
		}
	}
	jetzt := dto.Now()
	d := &store.Device{UserID: u.ID, AccessToken: dto.NewID().String(), AppName: i.Client, AppVersion: i.Version, DeviceName: i.Device, DeviceID: i.DeviceID,
		DateCreated: jetzt, DateModified: jetzt, LastActivity: jetzt}
	if err := m.Store.SaveDevice(ctx, d); err != nil {
		return r, err
	}
	i.Token = d.AccessToken
	id, err := m.Activity(ctx, i, u)
	if err != nil {
		return r, err
	}
	if s, ok := m.Get(id); ok {
		r.SessionInfo = &s
	}
	r.AccessToken, r.ServerId = d.AccessToken, m.ServerID
	return r, nil
}

// Logout macht ein Token ungültig und beendet seine Sitzungen. Anders als im Original bleiben Sitzungen anderer Benutzer unberührt, die dieselbe
// Gerätekennung nennen: die Kennung ist nur eine Behauptung des Clients.
func (m *Manager) Logout(ctx context.Context, d *store.Device) error {
	if err := m.Store.DeleteDevices(context.WithoutCancel(ctx), d); err != nil {
		return err
	}
	m.Log.Info("Token abgemeldet", "benutzer", d.UserID, "programm", d.AppName)
	m.endWhere(func(s *sess) bool { return s.user == d.UserID && strings.EqualFold(s.deviceID, d.DeviceID) })
	m.EndToken(d.AccessToken)
	return nil
}

// EndToken trennt alle Verbindungen, die mit diesem Zugang geöffnet wurden, gleich welche Gerätekennung sie nennen. Sitzungen enden mit ihrer
// letzten Verbindung.
func (m *Manager) EndToken(token string) {
	if token == "" {
		return
	}
	m.mu.Lock()
	var l []*conn
	for _, s := range m.sessions {
		for _, c := range s.socks {
			if c.token == token {
				l = append(l, c)
			}
		}
	}
	m.mu.Unlock()
	for _, c := range l {
		c.close(byeCode, byeText)
	}
	m.endWhere(func(s *sess) bool { return s.token == token && len(s.socks) == 0 })
}

// LogoutToken ist Logout zu einem Token; ein unbekanntes ist kein Fehler.
func (m *Manager) LogoutToken(ctx context.Context, token string) error {
	if token == "" {
		return ErrInvalid
	}
	d, err := m.Store.DeviceByToken(ctx, token)
	if err != nil || d == nil {
		return err
	}
	return m.Logout(ctx, d)
}

// RevokeUser macht alle Token eines Benutzers ungültig, außer except.
func (m *Manager) RevokeUser(ctx context.Context, user dto.ID, except string) error {
	if user.IsEmpty() {
		return ErrInvalid
	}
	l, err := m.Store.Devices(ctx, user, "")
	if err != nil {
		return err
	}
	var fehler []error
	for _, d := range l {
		if except == "" || !strings.EqualFold(d.AccessToken, except) {
			fehler = append(fehler, m.Logout(ctx, d))
		}
	}
	return errors.Join(fehler...)
}

// SetDeviceName gibt einem Gerät einen eigenen Namen und übernimmt ihn in laufende Sitzungen; leer hebt ihn auf.
func (m *Manager) SetDeviceName(ctx context.Context, deviceID, name string) error {
	if err := m.Store.SetDeviceName(ctx, deviceID, name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.deviceID == deviceID {
			if s.customName = strings.TrimSpace(name) != ""; s.customName {
				s.name = name
			}
		}
	}
	return nil
}

// checkDevices ist DeviceAccessHost: Nach einer Änderung der Rechte verlieren Geräte ihr Token, die der Benutzer nicht mehr verwenden darf.
func (m *Manager) checkDevices(ctx context.Context, u *store.User) {
	l, err := m.Store.Devices(ctx, u.ID, "")
	for _, d := range l {
		if d.DeviceID != "" && !m.CanAccessDevice(u, d.DeviceID) {
			err = errors.Join(err, m.Logout(ctx, d))
		}
	}
	if err != nil {
		m.Log.Error("Gerätefreigaben nicht vollständig durchgesetzt", "benutzer", u.ID, "fehler", err)
	}
}
