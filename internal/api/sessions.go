package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerSessions() {
	s.on("GetSessions", s.getSessions)
	s.on("ReportSessionEnded", func(c *Ctx) error { return done(c, s.Sessions.LogoutToken(c.R.Context(), c.Auth.Token)) })
	s.on("AddUserToSession", s.remoteControl(func(c *Ctx, von, an string) error { return s.Sessions.AddUser(c.R.Context(), von, an, c.ID("userId")) }))
	s.on("RemoveUserFromSession", s.remoteControl(func(c *Ctx, von, an string) error {
		return s.Sessions.RemoveUser(c.R.Context(), von, an, c.ID("userId"))
	}))
	s.on("PostCapabilities", s.postCapabilities)
	s.on("PostFullCapabilities", s.postFullCapabilities)
	s.on("ReportViewing", s.reportViewing)
	s.on("DisplayContent", s.remoteControl(s.displayContent))
	s.on("SendMessageCommand", s.remoteControl(s.sendMessage))
	s.on("SendGeneralCommand", s.remoteControl(s.sendCommand))
	s.on("SendSystemCommand", s.remoteControl(s.sendCommand))
	s.on("SendFullGeneralCommand", s.remoteControl(s.sendFullCommand))
	s.on("Play", s.remoteControl(s.sendPlay))
	s.on("SendPlaystateCommand", s.remoteControl(s.sendPlaystate))
	s.registerReports()
	s.registerUserData()
	s.registerSyncPlay()
}

// sessionError übersetzt Fehler der Sitzungen in Antworten.
func sessionError(err error) error {
	switch {
	case errors.Is(err, session.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, session.ErrForbidden), errors.Is(err, session.ErrDeviceDenied), errors.Is(err, session.ErrTooManySessions):
		return ErrForbidden
	case errors.Is(err, session.ErrInvalid):
		return Bad("Error processing request.")
	}
	return err
}

// done antwortet mit 204 oder dem Fehler einer Sitzung.
func done(c *Ctx, err error) error {
	if err != nil {
		return sessionError(err)
	}
	return c.NoContent()
}

func (c *Ctx) sessionInfo() session.Info {
	return session.Info{Client: c.Auth.Client, Version: c.Auth.Version, DeviceID: c.Auth.DeviceID, Device: c.Auth.Device, Remote: c.Client.IP.String(), Token: c.Auth.Token}
}

// session liefert die ID der Sitzung, zu der die Anfrage gehört, und legt sie bei Bedarf an (RequestHelpers.GetSessionId).
func (s *Server) session(c *Ctx) (string, error) { return s.sessionOf(c, c.User()) }

func (s *Server) sessionOf(c *Ctx, u *store.User) (string, error) {
	if s.Sessions == nil {
		return "", ErrNotFound
	}
	id, err := s.Sessions.Activity(c.R.Context(), c.sessionInfo(), u)
	return id, sessionError(err)
}

// socket nimmt eine WebSocket-Verbindung an; das Token ist schon geprüft.
func (s *Server) socket(c *Ctx) error {
	if s.Sessions == nil {
		return ErrNotFound
	}
	return sessionError(s.Sessions.Socket(c.W, c.R, c.sessionInfo(), c.User()))
}

func (s *Server) getSessions(c *Ctx) error {
	f := session.Filter{User: c.User(), APIKey: c.Auth.IsAPIKey, DeviceID: c.Str("deviceId")}
	if c.Has("controllableByUserId") {
		f.ControllableBy = c.ID("controllableByUserId")
		if u := c.User(); u != nil && f.ControllableBy.IsEmpty() {
			f.ControllableBy = u.ID
		} else if u != nil && f.ControllableBy != u.ID && !c.IsAdmin() {
			return ErrForbidden
		}
	}
	if n := c.Int("activeWithinSeconds"); n != nil {
		f.ActiveWithin = time.Duration(max(0, min(*n, 1<<31-1))) * time.Second
	}
	l, err := s.Sessions.Sessions(c.R.Context(), f)
	if err != nil {
		return sessionError(err)
	}
	return c.JSON(l)
}

// remoteControl ist ein Handler, der von der Sitzung der Anfrage aus etwas mit der Sitzung im Pfad macht.
func (s *Server) remoteControl(f func(c *Ctx, von, an string) error) Handler {
	return func(c *Ctx) error {
		von, err := s.session(c)
		if err != nil {
			return err
		}
		return done(c, f(c, von, c.Need("sessionId")))
	}
}

func (s *Server) displayContent(c *Ctx, von, an string) error {
	return s.Sessions.SendBrowse(c.R.Context(), von, an, NeedEnum[dto.BaseItemKind](c, "itemType"), c.Need("itemId"), c.Need("itemName"))
}

func (s *Server) sendMessage(c *Ctx, von, an string) error {
	var m dto.MessageCommand
	if err := c.Body(&m); err != nil {
		return err
	}
	if strings.TrimSpace(m.Text) == "" {
		return badField("Text", "The Text field is required.")
	}
	if strings.TrimSpace(m.Header) == "" {
		m.Header = "Message from Server"
	}
	return s.Sessions.SendMessage(c.R.Context(), von, an, m)
}

// controller ist der Benutzer der steuernden Sitzung.
func (c *Ctx) controller() (id dto.ID) {
	if u := c.User(); u != nil {
		id = u.ID
	}
	return id
}

func (s *Server) sendCommand(c *Ctx, von, an string) error {
	return s.Sessions.SendGeneralCommand(c.R.Context(), von, an, dto.GeneralCommand{Name: NeedEnum[dto.GeneralCommandType](c, "command"), ControllingUserId: c.controller()})
}

func (s *Server) sendFullCommand(c *Ctx, von, an string) error {
	var b dto.GeneralCommand
	if err := c.Body(&b); err != nil {
		return err
	}
	if b.Name == "" {
		b.Name = dto.GeneralCommandType(b.Name.Values()[0])
	}
	b.ControllingUserId = c.controller()
	return s.Sessions.SendGeneralCommand(c.R.Context(), von, an, b)
}

func (s *Server) sendPlay(c *Ctx, von, an string) error {
	c.Need("itemIds")
	return s.Sessions.SendPlay(c.R.Context(), von, an, dto.PlayRequest{PlayCommand: NeedEnum[dto.PlayCommand](c, "playCommand"), ItemIds: c.IDs("itemIds"),
		StartPositionTicks: c.Int64("startPositionTicks"), MediaSourceId: c.Str("mediaSourceId"), AudioStreamIndex: c.Int("audioStreamIndex"),
		SubtitleStreamIndex: c.Int("subtitleStreamIndex"), StartIndex: c.Int("startIndex")})
}

func (s *Server) sendPlaystate(c *Ctx, von, an string) error {
	return s.Sessions.SendPlaystate(c.R.Context(), von, an, dto.PlaystateRequest{Command: NeedEnum[dto.PlaystateCommand](c, "command"),
		SeekPositionTicks: c.Int64("seekPositionTicks"), ControllingUserId: c.Str("controllingUserId")})
}

func (s *Server) postCapabilities(c *Ctx) error {
	return s.capabilities(c, &dto.ClientCapabilitiesDto{PlayableMediaTypes: Enums[dto.MediaType](c, "playableMediaTypes"), SupportedCommands: Enums[dto.GeneralCommandType](c, "supportedCommands"),
		SupportsMediaControl: c.BoolOr("supportsMediaControl", false), SupportsPersistentIdentifier: c.BoolOr("supportsPersistentIdentifier", true)})
}

func (s *Server) postFullCapabilities(c *Ctx) error {
	// Geräteprofile sind einige zehn KB groß. Sie bleiben im Speicher, darum die engere Grenze.
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, 1<<20)
	var b dto.ClientCapabilitiesDto
	if err := c.Body(&b); err != nil {
		return err
	}
	return s.capabilities(c, &b)
}

func (s *Server) capabilities(c *Ctx, b *dto.ClientCapabilitiesDto) error {
	ich, err := s.session(c)
	if err != nil {
		return err
	}
	id := c.Str("id")
	if strings.TrimSpace(id) == "" {
		id = ich
	}
	return done(c, s.Sessions.ReportCapabilities(c.R.Context(), ich, id, b))
}

func (s *Server) reportViewing(c *Ctx) error {
	c.Need("itemId")
	ich, err := s.session(c)
	if err != nil {
		return err
	}
	id := ich
	if c.Has("sessionId") {
		id = c.Str("sessionId")
	}
	return done(c, s.Sessions.ReportViewing(c.R.Context(), ich, id, c.ID("itemId")))
}
