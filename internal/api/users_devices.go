package api

import (
	"context"
	"net/http"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerDevices() {
	s.on("GetDevices", s.getDevices)
	s.on("GetDeviceInfo", s.getDeviceInfo)
	s.on("GetDeviceOptions", s.getDeviceOptions)
	s.on("UpdateDeviceOptions", s.updateDeviceOptions)
	s.on("DeleteDevice", s.deleteDevice)
	s.on("GetKeys", s.getKeys)
	s.on("CreateKey", s.createKey)
	s.on("RevokeKey", s.revokeKey)
	s.on("GetDisplayPreferences", s.getDisplayPreferences)
	s.on("UpdateDisplayPreferences", s.updateDisplayPreferences)
}

// dropDevices meldet Geräte ab, die ein Konto nicht mehr benutzen darf (DeviceAccessHost).
func (s *Server) dropDevices(ctx context.Context, u *store.User) error {
	if u.Policy.EnableAllDevices {
		return nil
	}
	l, err := s.Store.Devices(ctx, u.ID, "")
	if err != nil {
		return err
	}
	for _, d := range l {
		if d.DeviceID != "" && !s.Sessions.CanAccessDevice(u, d.DeviceID) {
			if err := s.Sessions.Logout(ctx, d); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) deviceDtos(ctx context.Context, l []*store.Device) (dto.List[dto.DeviceInfoDto], error) {
	all, err := s.Store.Users(ctx)
	if err != nil {
		return nil, err
	}
	namen := map[dto.ID]string{}
	for _, u := range all {
		namen[u.ID] = u.Label()
	}
	r := dto.List[dto.DeviceInfoDto]{}
	for _, d := range l {
		r = append(r, dto.DeviceInfoDto{Name: d.DeviceName, CustomName: d.CustomName, Id: d.DeviceID, LastUserName: namen[d.UserID], LastUserId: &d.UserID, AppName: d.AppName, AppVersion: d.AppVersion,
			DateLastActivity: d.LastActivity.Ptr(), IconUrl: s.Sessions.Capabilities(d.DeviceID).IconUrl,
			Capabilities: dto.ClientCapabilitiesDto{SupportsPersistentIdentifier: true}}) // die echten Fähigkeiten nennt auch das Original hier nicht
	}
	return r, nil
}

func (s *Server) getDevices(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	l, err := s.Store.Devices(c.R.Context(), dto.EmptyID, "")
	if err != nil {
		return err
	}
	if u != nil {
		l = slices.DeleteFunc(l, func(d *store.Device) bool { return !s.Sessions.CanAccessDevice(u, d.DeviceID) })
	}
	r, err := s.deviceDtos(c.R.Context(), l)
	if err != nil {
		return err
	}
	return c.JSON(dto.DeviceInfoDtoQueryResult{Items: r, TotalRecordCount: len(r)})
}

func (s *Server) getDeviceInfo(c *Ctx) error {
	l, err := s.Store.Devices(c.R.Context(), dto.EmptyID, c.Need("id"))
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return ErrNotFound
	}
	r, err := s.deviceDtos(c.R.Context(), l[:1])
	if err != nil {
		return err
	}
	return c.JSON(r[0])
}

func (s *Server) getDeviceOptions(c *Ctx) error {
	o, err := s.Store.DeviceOptions(c.R.Context(), c.Need("id"))
	if err != nil {
		return err
	}
	if o == nil {
		return ErrNotFound
	}
	return c.JSON(o)
}

func (s *Server) updateDeviceOptions(c *Ctx) error {
	id := c.Need("id")
	var b dto.DeviceOptionsDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if err := s.Sessions.SetDeviceName(c.R.Context(), id, b.CustomName); err != nil {
		return err
	}
	return c.NoContent()
}

// deleteDevice meldet alle Konten von den genannten Geräten ab. Ist eins unbekannt, geschieht nichts.
func (s *Server) deleteDevice(c *Ctx) error {
	var alle []*store.Device
	for _, id := range c.Query()["id"] {
		if id == "" { // hieße für Devices: alle Geräte
			return &Error{Status: http.StatusBadRequest}
		}
		l, err := s.Store.Devices(c.R.Context(), dto.EmptyID, id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return &Error{Status: http.StatusBadRequest}
		}
		alle = append(alle, l...)
	}
	for _, d := range alle {
		if err := s.Sessions.Logout(c.R.Context(), d); err != nil {
			return err
		}
	}
	return c.NoContent()
}

func (s *Server) getKeys(c *Ctx) error {
	l, err := s.Store.APIKeys(c.R.Context())
	if err != nil {
		return err
	}
	r := dto.List[dto.AuthenticationInfo]{}
	for _, k := range l {
		r = append(r, dto.AuthenticationInfo{AppName: k.Name, AccessToken: k.AccessToken, DateCreated: k.DateCreated})
	}
	return c.JSON(dto.AuthenticationInfoQueryResult{Items: r, TotalRecordCount: len(r)})
}

func (s *Server) createKey(c *Ctx) error {
	if _, err := s.Store.CreateAPIKey(c.R.Context(), c.Need("app")); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) revokeKey(c *Ctx) error {
	key := c.Str("key")
	if err := s.Store.DeleteAPIKey(c.R.Context(), key); err != nil {
		return err
	}
	s.Sessions.EndToken(key)
	return c.NoContent()
}

// preferencesFor liest Konto, Ansicht und Client einer Anfrage nach Anzeige-Einstellungen.
func preferencesFor(c *Ctx) (*store.User, dto.ID, string, error) {
	client := c.Need("client")
	u, err := c.UserFor("userId")
	if err == nil && u == nil { // ein API-Schlüssel ohne userId; das Original scheitert hier mit 500
		err = fieldsRequired("userId")
	}
	return u, store.PreferenceID(c.Str("displayPreferencesId")), client, err
}

func (s *Server) getDisplayPreferences(c *Ctx) error {
	u, item, client, err := preferencesFor(c)
	if err != nil {
		return err
	}
	d, err := s.Store.DisplayPreferences(c.R.Context(), u.ID, item, client)
	if err != nil {
		return err
	}
	if d.PrimaryImageHeight == 0 && d.PrimaryImageWidth == 0 {
		d.PrimaryImageHeight, d.PrimaryImageWidth = 250, 250 // speichert auch das Original nicht
	}
	return c.JSON(d)
}

func (s *Server) updateDisplayPreferences(c *Ctx) error {
	u, item, client, err := preferencesFor(c)
	if err != nil {
		return err
	}
	var b dto.DisplayPreferencesDto
	if err := limitedBody(c, 1<<20, &b); err != nil {
		return err
	}
	if err := s.Store.SaveDisplayPreferences(c.R.Context(), u.ID, item, client, &b); err != nil {
		return err
	}
	return c.NoContent()
}
