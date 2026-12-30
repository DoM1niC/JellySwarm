package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os/user"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerStartup() {
	s.on("CompleteWizard", s.completeWizard)
	s.on("GetStartupConfiguration", s.getStartupConfiguration)
	s.on("UpdateInitialConfiguration", s.updateInitialConfiguration)
	s.on("SetRemoteAccess", s.setRemoteAccess)
	s.on("GetFirstUser", s.getFirstUser)
	s.on("GetFirstUser_2", s.getFirstUser)
	s.on("UpdateStartupUser", s.updateStartupUser)
}

func (s *Server) changeServer(c *Ctx, f func(k *dto.ServerConfiguration)) error {
	k := config.Clone(s.Config.Server())
	f(k)
	if err := s.Config.Save("system", k); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) completeWizard(c *Ctx) error {
	return s.changeServer(c, func(k *dto.ServerConfiguration) { k.IsStartupWizardCompleted = true })
}

func (s *Server) getStartupConfiguration(c *Ctx) error {
	k := s.Config.Server()
	return c.JSON(dto.StartupConfigurationDto{ServerName: k.ServerName, UICulture: k.UICulture, MetadataCountryCode: k.MetadataCountryCode, PreferredMetadataLanguage: k.PreferredMetadataLanguage})
}

func (s *Server) updateInitialConfiguration(c *Ctx) error {
	var b dto.StartupConfigurationDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	return s.changeServer(c, func(k *dto.ServerConfiguration) {
		k.ServerName, k.UICulture, k.MetadataCountryCode, k.PreferredMetadataLanguage = b.ServerName, b.UICulture, b.MetadataCountryCode, b.PreferredMetadataLanguage
	})
}

func (s *Server) setRemoteAccess(c *Ctx) error {
	var b dto.StartupRemoteAccessDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	k := config.Clone(s.Config.Network())
	k.EnableRemoteAccess = b.EnableRemoteAccess
	if err := s.Config.Save("network", k); err != nil {
		return err
	}
	return c.NoContent()
}

// firstUser ist das älteste Konto; nil, wenn es noch keins gibt.
func (s *Server) firstUser(ctx context.Context) (*store.User, error) {
	l, err := s.Store.Users(ctx)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return slices.MinFunc(l, func(a, b *store.User) int { return cmp.Compare(a.InternalID, b.InternalID) }), nil
}

// ensureUser legt für die Einrichtung einen Administrator ohne Kennwort an, wenn es noch kein Konto gibt (InitializeAsync).
func (s *Server) ensureUser(ctx context.Context) (*store.User, error) {
	u, err := s.firstUser(ctx)
	if err != nil || u != nil {
		return u, err
	}
	name := "MyJellyfinUser"
	if o, err := user.Current(); err == nil && auth.ValidUsername(o.Username) {
		name = o.Username
	}
	s.Log.Warn("Noch kein Benutzer vorhanden, lege einen an", "nutzer", name)
	u = store.NewUser(name)
	u.Policy.IsAdministrator, u.Policy.EnableContentDeletion, u.Policy.EnableRemoteControlOfOtherUsers = true, true, true
	if err := s.Store.AddUser(ctx, u); errors.Is(err, store.ErrNameTaken) { // eine zweite Anfrage war schneller
		return s.firstUser(ctx)
	} else if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Server) getFirstUser(c *Ctx) error {
	u, err := s.ensureUser(c.R.Context())
	if err != nil {
		return err
	}
	return c.JSON(dto.StartupUserDto{Name: u.Name})
}

// updateStartupUser gibt dem ersten Konto Namen und Kennwort, aber nie einem, das schon ein Kennwort hat.
func (s *Server) updateStartupUser(c *Ctx) error {
	ctx := c.R.Context()
	erster, err := s.firstUser(ctx)
	if err != nil {
		return err
	}
	if erster == nil {
		return ErrNotFound
	}
	verboten := &Error{Status: http.StatusForbidden, leer: true}
	if erster.Password != "" {
		return verboten
	}
	var b dto.StartupUserDto
	if err := limitedBody(c, smallBody, &b); err != nil {
		return err
	}
	if strings.TrimSpace(b.Password) == "" {
		return Bad("Password must not be empty")
	}
	umbenennen := b.Name != "" && !strings.EqualFold(b.Name, erster.Name)
	if umbenennen {
		if err := checkName(b.Name); err != nil {
			return authFail(c, err)
		}
	}
	hash, err := auth.HashPassword(b.Password)
	if err != nil {
		return err
	}
	u, err := s.accounts().update(ctx, erster.ID, func(u *store.User) error {
		if u.Password != "" {
			return verboten
		}
		if umbenennen {
			u.Name = b.Name
		}
		u.Password = hash
		return nil
	})
	if errors.Is(err, verboten) {
		return verboten
	}
	if err != nil {
		return authFail(c, err)
	}
	if umbenennen {
		s.Bus.Publish(event.UserChanged{User: u})
	}
	s.Bus.Publish(event.UserChanged{User: u, Password: true})
	return c.NoContent()
}
