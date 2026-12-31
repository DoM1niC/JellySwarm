package api

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
)

// Tuner und Programmquellen. Alles, was hier etwas ändert oder Adressen nennt, ist Administratoren vorbehalten (routes_gen.go).

// withoutSecrets sind die Einstellungen ohne das, was nur Administratoren angeht. Adressen von Tunern enthalten oft Zugangsdaten; das Original
// zeigt sie jedem angemeldeten Benutzer.
func withoutSecrets(o *dto.LiveTvOptions) *dto.LiveTvOptions {
	c := config.Clone(o)
	for n := range c.TunerHosts {
		t := &c.TunerHosts[n]
		t.Url, t.DeviceId, t.Source, t.UserAgent = "", "", "", ""
	}
	for n := range c.ListingProviders {
		p := &c.ListingProviders[n]
		p.Path, p.Username, p.Password, p.UserAgent, p.ZipCode, p.ListingsId = "", "", "", "", "", ""
	}
	c.RecordingPostProcessor, c.RecordingPostProcessorArguments = "", ""
	return c
}

// sourceError nennt dem Administrator, warum eine Quelle nicht angenommen wird. Adressen stehen in diesen Fehlern nicht, nur der Rechner.
func (s *Server) sourceError(c *Ctx, err error) error {
	if e := asError(err); e.Status != http.StatusInternalServerError {
		if e.Status == http.StatusNotFound {
			return Bad("Die Datei oder Quelle gibt es nicht.")
		}
		return e
	}
	s.Log.Warn("Quelle für Live-TV nicht angenommen", "fehler", err)
	return Bad("Die Quelle antwortet nicht wie erwartet: " + err.Error())
}

func (s *Server) saveTuner(c *Ctx) error {
	var t dto.TunerHostInfo
	if err := c.Body(&t); err != nil {
		return err
	}
	r, err := s.LiveTV.SaveTuner(c.R.Context(), t)
	if err != nil {
		return s.sourceError(c, err)
	}
	return c.JSON(r)
}

func (s *Server) deleteTuner(c *Ctx) error {
	if err := s.LiveTV.DeleteTuner(c.Str("id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) discoverTuners(c *Ctx) error {
	return c.JSON(s.LiveTV.Discover(c.R.Context(), c.BoolOr("newDevicesOnly", false)))
}

// resetTuner tut auch im Original nichts, prüft aber die Kennung.
func (s *Server) resetTuner(c *Ctx) error {
	service, _, _ := strings.Cut(c.Need("tunerId"), "_")
	if !strings.EqualFold(service, livetv.ServiceID) {
		return Bad("Unbekannter Dienst")
	}
	return c.NoContent()
}

func (s *Server) defaultListings(c *Ctx) error {
	p := dto.ListingsProviderInfo{EnabledTuners: []string{}, ChannelMappings: []dto.NameValuePair{}}
	p.SetDefaults()
	return c.JSON(p)
}

func (s *Server) saveListings(c *Ctx) error {
	var p dto.ListingsProviderInfo
	if err := c.Body(&p); err != nil {
		return err
	}
	if pw := c.Str("pw"); pw != "" {
		h := sha1.Sum([]byte(pw)) // so erwartet es der Anbieter
		p.Password = hex.EncodeToString(h[:])
	}
	r, err := s.LiveTV.SaveListings(p)
	if err != nil {
		return s.sourceError(c, err)
	}
	return c.JSON(r)
}

func (s *Server) deleteListings(c *Ctx) error {
	if err := s.LiveTV.DeleteListings(c.Str("id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) lineups(c *Ctx) error {
	if c.Str("id") == "" {
		return c.JSON([]dto.NameIdPair{})
	}
	l, err := s.LiveTV.Lineups(c.R.Context(), c.Str("id"))
	if err != nil {
		return err
	}
	return c.JSON(l)
}

func (s *Server) mappingOptions(c *Ctx) error {
	r, err := s.LiveTV.MappingOptions(c.R.Context(), c.Str("providerId"))
	if err != nil {
		return s.sourceError(c, err)
	}
	return c.JSON(r)
}

func (s *Server) setMapping(c *Ctx) error {
	var b dto.SetChannelMappingDto
	if err := c.Body(&b); err != nil {
		return err
	}
	r, err := s.LiveTV.SetMapping(c.R.Context(), b.ProviderId, b.TunerChannelId, b.ProviderChannelId)
	if err != nil {
		return err
	}
	return c.JSON(r)
}
