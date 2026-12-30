package api

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// uploadedImage liest ein hochgeladenes Bild: Der Client schickt es als Base64, den Content-Type des Bildes in der Kopfzeile. Die Art
// bestimmt der Inhalt; Dateien, die der Server nicht als Bild erkennt oder die etwas nachladen würden, sind nicht erlaubt.
func uploadedImage(c *Ctx, max int64) (data []byte, ext string, err error) {
	if images.ExtensionFromContentType(c.R.Header.Get("Content-Type")) == "" {
		return nil, "", Bad("Incorrect ContentType.")
	}
	body := http.MaxBytesReader(c.W, c.R.Body, max/3*4+max/16) // Platz für Zeilenumbrüche
	data, err = io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, noSpace{body}), max+1))
	var bad base64.CorruptInputError
	switch {
	case errors.As(err, &bad), errors.Is(err, io.ErrUnexpectedEOF):
		return nil, "", Bad("Image is not valid base64.")
	case err != nil:
		return nil, "", err
	case int64(len(data)) > max:
		return nil, "", &Error{Status: http.StatusRequestEntityTooLarge}
	}
	if ext, err = images.Check(data); err != nil {
		c.S.Log.Warn("Hochgeladenes Bild abgelehnt", "fehler", err)
		return nil, "", Bad("Unsupported image.")
	}
	return data, ext, nil
}

// noSpace überspringt Leerzeichen und Tabulatoren, die das Original in Base64 ebenfalls duldet; Zeilenumbrüche kennt der Decoder selbst.
type noSpace struct{ r io.Reader }

func (n noSpace) Read(p []byte) (int, error) {
	for {
		k, err := n.r.Read(p)
		out := 0
		for _, b := range p[:k] {
			if b != ' ' && b != '\t' {
				p[out] = b
				out++
			}
		}
		if out > 0 || err != nil || len(p) == 0 {
			return out, err
		}
	}
}

func imageEditError(err error) error {
	switch {
	case errors.Is(err, library.ErrImageType), errors.Is(err, images.ErrNoImage):
		return &Error{Status: http.StatusBadRequest}
	case errors.Is(err, local.ErrTooLarge):
		return &Error{Status: http.StatusRequestEntityTooLarge}
	}
	return err
}

// setItemImage ersetzt ein Bild; einen Hintergrund hängt es an. Die Nummer im Pfad wertet auch das Original nicht aus.
func (s *Server) setItemImage(c *Ctx) error {
	kind := NeedEnum[dto.ImageType](c, "imageType")
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	data, _, err := uploadedImage(c, local.MaxImageSize)
	if err != nil {
		return err
	}
	if err := s.Library.SetImage(c.R.Context(), i.ID, kind, data); err != nil {
		return imageEditError(err)
	}
	return c.NoContent()
}

func (s *Server) deleteItemImage(c *Ctx) error {
	kind, index := NeedEnum[dto.ImageType](c, "imageType"), dto.V(c.Int("imageIndex"))
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if err := s.Library.DeleteImage(c.R.Context(), i.ID, kind, index); err != nil {
		return imageEditError(err)
	}
	return c.NoContent()
}

func (s *Server) moveItemImage(c *Ctx) error {
	kind, from := NeedEnum[dto.ImageType](c, "imageType"), dto.V(c.Int("imageIndex"))
	c.Need("newIndex")
	to := dto.V(c.Int("newIndex"))
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if err := s.Library.SwapImages(c.R.Context(), i.ID, kind, from, to); err != nil {
		return imageEditError(err)
	}
	return c.NoContent()
}

const maxUserImage = 20 << 20

// imageOwner ist das Konto, dessen Profilbild der Absender ändern will.
func imageOwner(c *Ctx, denied string) (*store.User, error) {
	u, err := c.NeedUser("userId")
	if err != nil {
		return nil, err
	}
	if !c.IsAdmin() && !u.Policy.EnableUserPreferenceAccess {
		return nil, &Error{Status: http.StatusForbidden, Text: denied}
	}
	return u, nil
}

func (s *Server) setUserImage(c *Ctx) error {
	u, err := imageOwner(c, "User is not allowed to update the image.")
	if err != nil {
		return err
	}
	data, ext, err := uploadedImage(c, maxUserImage)
	if err != nil {
		return err
	}
	if err := s.accounts().SetImage(c.R.Context(), u.ID, auth.Image{Data: data, Ext: ext}); errors.Is(err, auth.ErrBadRequest) {
		return Bad("Invalid user.")
	} else if err != nil {
		return authFail(c, err)
	}
	return c.NoContent()
}

func (s *Server) deleteUserImage(c *Ctx) error {
	u, err := imageOwner(c, "User is not allowed to delete the image.")
	if err != nil {
		return err
	}
	if err := s.accounts().DeleteImage(c.R.Context(), u.ID); err != nil {
		return authFail(c, err)
	}
	return c.NoContent()
}

const uploadedSplashscreen = "splashscreen-upload"

func (s *Server) setSplashscreen(c *Ctx) error {
	data, ext, err := uploadedImage(c, local.MaxImageSize)
	if err != nil {
		return err
	}
	path := filepath.Join(s.Config.Data(), uploadedSplashscreen+ext)
	if err := config.WriteFile(path, data); err != nil {
		return err
	}
	return s.saveSplashscreen(c, path)
}

func (s *Server) deleteSplashscreen(c *Ctx) error {
	if s.Config.Branding().SplashscreenLocation == "" {
		return c.NoContent()
	}
	return s.saveSplashscreen(c, "")
}

// saveSplashscreen merkt sich den Ort des Startbildes und entfernt das bisherige, sofern es hier hochgeladen wurde.
func (s *Server) saveSplashscreen(c *Ctx, path string) error {
	b := *s.Config.Branding()
	old := b.SplashscreenLocation
	b.SplashscreenLocation = path
	if err := s.Config.Save("branding", &b); err != nil {
		return err
	}
	s.Bus.Publish(event.ConfigChanged{Key: "branding"})
	if old != path && filepath.Dir(old) == filepath.Clean(s.Config.Data()) && strings.HasPrefix(filepath.Base(old), uploadedSplashscreen+".") {
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.Log.Warn("Bisheriges Startbild lässt sich nicht löschen", "datei", old, "fehler", err)
		}
	}
	return c.NoContent()
}
