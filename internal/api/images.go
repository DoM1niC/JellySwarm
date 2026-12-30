package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerImages() {
	for op, h := range map[string]Handler{
		// Ausliefern, wie im Original ohne Anmeldung; HEAD nimmt denselben Handler.
		"GetItemImage": s.itemImage, "GetItemImageByIndex": s.itemImage, "GetItemImage2": s.itemImage,
		"GetArtistImage": s.namedImage(dto.BaseItemKindMusicArtist),
		"GetGenreImage":  s.namedImage(dto.BaseItemKindGenre), "GetGenreImageByIndex": s.namedImage(dto.BaseItemKindGenre),
		"GetMusicGenreImage": s.namedImage(dto.BaseItemKindMusicGenre), "GetMusicGenreImageByIndex": s.namedImage(dto.BaseItemKindMusicGenre),
		"GetPersonImage": s.namedImage(dto.BaseItemKindPerson), "GetPersonImageByIndex": s.namedImage(dto.BaseItemKindPerson),
		"GetStudioImage": s.namedImage(dto.BaseItemKindStudio), "GetStudioImageByIndex": s.namedImage(dto.BaseItemKindStudio),
		"GetUserImage": s.userImage, "GetSplashscreen": s.splashscreen,
		"GetItemImageInfos": s.itemImageInfos,
		// Ändern (images_edit.go)
		"SetItemImage": s.setItemImage, "SetItemImageByIndex": s.setItemImage,
		"DeleteItemImage": s.deleteItemImage, "DeleteItemImageByIndex": s.deleteItemImage, "UpdateItemImageIndex": s.moveItemImage,
		"PostUserImage": s.setUserImage, "DeleteUserImage": s.deleteUserImage,
		"UploadCustomSplashscreen": s.setSplashscreen, "DeleteCustomSplashscreen": s.deleteSplashscreen,
	} {
		s.on(op, h)
	}
}

// imageRequest sind die Wünsche des Clients an ein Bild eines Eintrags; bei GetItemImage2 stehen sie im Pfad.
type imageRequest struct {
	images.Request
	kind  dto.ImageType
	index int
}

// formats liest das gewünschte Format. In der Abfrage zählt ein unbekannter Wert als nicht angegeben, im Pfad ist er ein Fehler.
func (c *Ctx) formats() []dto.ImageFormat {
	var f dto.ImageFormat
	if _, ok := c.path["format"]; ok {
		f = NeedEnum[dto.ImageFormat](c, "format")
	} else {
		f, _ = EnumOf[dto.ImageFormat](c, "format")
	}
	return images.OutputFormats(c.R, dto.NonZero(f))
}

func (c *Ctx) imageRequest() imageRequest {
	return imageRequest{
		kind: NeedEnum[dto.ImageType](c, "imageType"), index: dto.V(c.Int("imageIndex")),
		Request: images.Request{Tag: c.Str("tag"), Options: images.Options{
			Width: c.Int("width"), Height: c.Int("height"), MaxWidth: c.Int("maxWidth"), MaxHeight: c.Int("maxHeight"),
			FillWidth: c.Int("fillWidth"), FillHeight: c.Int("fillHeight"), Quality: c.Int("quality"), Blur: c.Int("blur"),
			UnplayedCount: c.Int("unplayedCount"), PercentPlayed: c.Float("percentPlayed"),
			BackgroundColor: c.Str("backgroundColor"), ForegroundLayer: c.Str("foregroundLayer"), Formats: c.formats(),
		}},
	}
}

// serveImage schickt ein Bild; was keines (mehr) ist, gibt es nicht.
func (s *Server) serveImage(c *Ctx, q images.Request) error {
	err := s.Images.Serve(c.W, c.R, q)
	if errors.Is(err, images.ErrNoImage) {
		return ErrNotFound
	}
	return err
}

// itemPicture bestimmt Datei, Stand und Größe eines Bildes; fs.ErrNotExist, wenn der Eintrag es nicht hat.
func (s *Server) itemPicture(ctx context.Context, i *store.Item, q *imageRequest) error {
	if q.kind == dto.ImageTypeChapter {
		m, err := s.Store.Chapters(ctx, i.ID)
		if err != nil {
			return err
		}
		l := m[i.ID]
		if q.index < 0 || q.index >= len(l) || l[q.index].ImagePath == "" {
			return fs.ErrNotExist
		}
		q.Path, q.Modified = l[q.index].ImagePath, l[q.index].ImageDateModified.Time
		return nil
	}
	b := i.Image(q.kind, q.index)
	if q.index < 0 || b == nil {
		return fs.ErrNotExist
	}
	if !b.IsLocal() {
		var err error
		if b, err = s.Library.LocalImage(ctx, i, q.kind, q.index); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fs.ErrNotExist // den Grund nennt das Protokoll
		}
	}
	q.Path, q.Modified, q.Source = b.Path, b.DateModified.Time, images.Size{Width: b.Width, Height: b.Height}
	return nil
}

func (s *Server) sendItemImage(c *Ctx, i *store.Item, q imageRequest) error {
	err := s.itemPicture(c.R.Context(), i, &q)
	if errors.Is(err, fs.ErrNotExist) {
		return &Error{Status: http.StatusNotFound, Text: fmt.Sprintf("%s does not have an image of type %s", i.Name, q.kind)}
	}
	if err != nil {
		return err
	}
	return s.serveImage(c, q.Request)
}

var imageLoad = store.Load{Images: true, Links: true} // Links: Sammlungen sind über ihren Inhalt sichtbar

func (s *Server) itemImage(c *Ctx) error {
	id, q := c.ID("itemId"), c.imageRequest()
	l, err := s.Store.Items(c.R.Context(), []dto.ID{id}, imageLoad)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return ErrNotFound
	}
	if u := c.User(); u != nil {
		if ok, err := s.Store.Visible(c.R.Context(), u, l[0]); err != nil {
			return err
		} else if !ok {
			return ErrNotFound
		}
	}
	return s.sendItemImage(c, l[0], q)
}

// namedImage liefert Bilder von Genres, Studios, Personen und Künstlern nach ihrem Namen.
func (s *Server) namedImage(kind store.Kind) Handler {
	return func(c *Ctx) error {
		name, q := c.Need("name"), c.imageRequest()
		i, err := s.named(c.R.Context(), kind, name)
		if err != nil {
			return err
		}
		return s.sendItemImage(c, i, q)
	}
}

func (s *Server) named(ctx context.Context, kind store.Kind, name string) (*store.Item, error) {
	if kind == dto.BaseItemKindMusicArtist { // auch andere Schreibweisen und Künstler mit eigenem Ordner
		if i, err := s.Store.ArtistByName(ctx, name, imageLoad); i != nil || err != nil {
			return i, err
		}
	}
	l, err := s.Store.Items(ctx, []dto.ID{library.NameID(s.Config, kind, name)}, imageLoad)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 || l[0].Kind != kind {
		return nil, ErrNotFound
	}
	return l[0], nil
}

func (s *Server) userImage(c *Ctx) error {
	id, q := c.ID("userId"), images.Request{Tag: c.Str("tag"), Options: images.Options{Quality: dto.P(90), Formats: c.formats()}}
	if id.IsEmpty() {
		if c.User() == nil {
			return Bad("UserId is required if unauthenticated")
		}
		id = c.User().ID
	}
	u, err := s.Store.User(c.R.Context(), id)
	if err != nil {
		return err
	}
	if u == nil || u.ImagePath == "" {
		return ErrNotFound
	}
	q.Path, q.Modified = u.ImagePath, u.ImageModified.Time
	return s.serveImage(c, q)
}

// splashscreen liefert das hochgeladene, sonst das erzeugte Startbild. Ist es abgeschaltet, sehen es nur Administratoren in den Einstellungen.
func (s *Server) splashscreen(c *Ctx) error {
	q := images.Request{Tag: c.Str("tag"), Options: images.Options{Quality: dto.P(90), Formats: c.formats()}}
	b := s.Config.Branding()
	if !b.SplashscreenEnabled && !c.IsAdmin() {
		return ErrNotFound
	}
	q.Path = b.SplashscreenLocation
	if _, err := os.Stat(q.Path); q.Path == "" || err != nil {
		q.Path = filepath.Join(s.Config.Data(), "splashscreen.png")
	}
	return s.serveImage(c, q)
}

func (s *Server) itemImageInfos(c *Ctx) error {
	ctx := c.R.Context()
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if i, err = s.Library.DescribeImages(ctx, i); err != nil {
		return err
	}
	out := dto.List[dto.ImageInfo]{}
	add := func(b store.Image, index *int) {
		x := dto.ImageInfo{ImageType: b.Type, ImageIndex: index, ImageTag: images.CacheTag(i.Path, b.DateModified), Path: b.Path, BlurHash: b.BlurHash}
		if b.IsLocal() {
			if b.Width > 0 && b.Height > 0 {
				x.Width, x.Height = &b.Width, &b.Height
			}
			if st, err := os.Stat(b.Path); err == nil {
				x.Size = st.Size()
			}
		}
		out = append(out, x)
	}
	for _, b := range i.Images {
		if b.Type != dto.ImageTypeBackdrop && b.Type != dto.ImageTypeChapter {
			add(b, nil)
		}
	}
	for n, b := range i.ImagesOf(dto.ImageTypeBackdrop) {
		add(b, dto.P(n))
	}
	return c.JSON(out)
}
