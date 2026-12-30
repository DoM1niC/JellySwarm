package api

import (
	"path/filepath"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
)

func (s *Server) lyrics(c *Ctx) error {
	i, err := c.audioParam("itemId")
	if err != nil {
		return err
	}
	l, err := s.Library.Lyrics(c.R.Context(), i)
	if err != nil {
		return err
	}
	if l == nil {
		return ErrNotFound
	}
	return c.JSON(l)
}

func (s *Server) uploadLyrics(c *Ctx) error {
	name := c.Need("fileName")
	i, err := c.audioParam("itemId")
	if err != nil {
		return err
	}
	if c.R.ContentLength <= 0 {
		return Bad("No lyrics uploaded")
	}
	format := strings.TrimPrefix(filepath.Ext(name), ".")
	if format == "" {
		return Bad("Extension is required on filename")
	}
	b, err := c.bodyBytes(library.MaxLyrics)
	if err != nil {
		return err
	}
	l, err := s.Library.SaveLyrics(c.R.Context(), i, format, b)
	if err != nil {
		return err
	}
	if l == nil {
		return Bad("")
	}
	s.refreshLater(i)
	return c.JSON(l)
}

func (s *Server) deleteLyrics(c *Ctx) error {
	i, err := c.audioParam("itemId")
	if err != nil {
		return err
	}
	if err := s.Library.DeleteLyrics(c.R.Context(), i); err != nil {
		return trackError(err)
	}
	return c.NoContent()
}

func (s *Server) searchRemoteLyrics(c *Ctx) error {
	if _, err := c.audioParam("itemId"); err != nil {
		return err
	}
	return c.JSON([]dto.RemoteLyricInfoDto{})
}

func (s *Server) trickplayPlaylist(c *Ctx) error {
	width := dto.V(c.Int("width"))
	i, err := s.Item(c.R.Context(), c.firstID("mediaSourceId", "itemId"), c.User())
	if err != nil {
		return err
	}
	rows, err := s.Store.Trickplay(c.R.Context(), i.ID)
	if err != nil {
		return err
	}
	t := probe.TrickplayPlaylist(rows[i.ID][width], i.ID, c.Auth.Token)
	if t == "" {
		return ErrNotFound
	}
	return c.Bytes(200, playlistType, []byte(t))
}

func (s *Server) trickplayTile(c *Ctx) error {
	width, index := dto.V(c.Int("width")), dto.V(c.Int("index"))
	i, err := s.Item(c.R.Context(), c.firstID("mediaSourceId", "itemId"), c.User())
	if err != nil {
		return err
	}
	path, err := s.Library.TrickplayTile(c.R.Context(), i, width, index)
	if err != nil {
		return trackError(err)
	}
	c.W.Header().Set("Content-Disposition", "attachment")
	return c.sendFile(path, "image/jpeg")
}
