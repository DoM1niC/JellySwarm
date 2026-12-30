package library

import (
	"context"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Namen der Anbieter, die Bilder aus den Mediendateien selbst holen.
const (
	EmbeddedImages = "Embedded Image Extractor"
	ScreenGrabber  = "Screen Grabber"
	AudioImages    = "Image Extractor"
)

func imageOption(t dto.ImageType, limit, width int) dto.ImageOption {
	return dto.ImageOption{Type: t, Limit: limit, MinWidth: width}
}

// DefaultImageOptions sind die Vorgaben je Art, wenn eine Bibliothek nichts anderes festlegt (TypeOptions.DefaultImageOptions).
var DefaultImageOptions = map[store.Kind][]dto.ImageOption{
	dto.BaseItemKindMovie:      videoImageOptions,
	dto.BaseItemKindMusicVideo: videoImageOptions,
	dto.BaseItemKindSeries: {imageOption(dto.ImageTypeBackdrop, 1, 1280), imageOption(dto.ImageTypeArt, 0, 0), imageOption(dto.ImageTypePrimary, 1, 0),
		imageOption(dto.ImageTypeBanner, 1, 0), imageOption(dto.ImageTypeThumb, 1, 0), imageOption(dto.ImageTypeLogo, 1, 0)},
	dto.BaseItemKindMusicAlbum: {imageOption(dto.ImageTypeBackdrop, 0, 1280), imageOption(dto.ImageTypeDisc, 0, 0)},
	dto.BaseItemKindMusicArtist: {imageOption(dto.ImageTypeBackdrop, 1, 1280), imageOption(dto.ImageTypeBanner, 0, 0), imageOption(dto.ImageTypeArt, 0, 0),
		imageOption(dto.ImageTypeLogo, 1, 0)},
	dto.BaseItemKindBoxSet: {imageOption(dto.ImageTypeBackdrop, 1, 1280), imageOption(dto.ImageTypePrimary, 1, 0), imageOption(dto.ImageTypeThumb, 1, 0),
		imageOption(dto.ImageTypeLogo, 1, 0), imageOption(dto.ImageTypeArt, 0, 0), imageOption(dto.ImageTypeDisc, 0, 0), imageOption(dto.ImageTypeBanner, 0, 0)},
	dto.BaseItemKindSeason: {imageOption(dto.ImageTypeBackdrop, 0, 1280), imageOption(dto.ImageTypePrimary, 1, 0), imageOption(dto.ImageTypeBanner, 0, 0),
		imageOption(dto.ImageTypeThumb, 0, 0)},
	dto.BaseItemKindEpisode: {imageOption(dto.ImageTypeBackdrop, 0, 1280), imageOption(dto.ImageTypePrimary, 1, 0)},
}

var videoImageOptions = []dto.ImageOption{imageOption(dto.ImageTypeBackdrop, 1, 1280), imageOption(dto.ImageTypeArt, 0, 0), imageOption(dto.ImageTypeDisc, 0, 0),
	imageOption(dto.ImageTypePrimary, 1, 0), imageOption(dto.ImageTypeBanner, 0, 0), imageOption(dto.ImageTypeThumb, 1, 0), imageOption(dto.ImageTypeLogo, 1, 0)}

// choice ist die Auswahl der Anbieter für eine Art: aus der Bibliothek, sonst aus den Einstellungen des Servers.
type choice struct {
	kind    store.Kind
	library *dto.LibraryOptions
	typ     *dto.TypeOptions     // nil = für diese Art legt die Bibliothek nichts fest
	server  *dto.MetadataOptions // nil = der Server auch nicht
}

func (s *Service) choiceFor(lib *dto.LibraryOptions, k store.Kind) choice {
	c := choice{kind: k, library: lib}
	for x := range lib.TypeOptions {
		if strings.EqualFold(lib.TypeOptions[x].Type, string(k)) {
			c.typ = &lib.TypeOptions[x]
			break
		}
	}
	c.server = s.MetadataOptions(k)
	return c
}

// MetadataOptions sind die Einstellungen des Servers für eine Art; nil, wenn es keine gibt.
func (s *Service) MetadataOptions(k store.Kind) *dto.MetadataOptions {
	l := s.Config.Server().MetadataOptions
	for x := range l {
		if strings.EqualFold(l[x].ItemType, string(k)) {
			return &l[x]
		}
	}
	return nil
}

// libraryOptions liefert nie nil.
func (s *Service) libraryOptions(ctx context.Context, i *store.Item) *dto.LibraryOptions {
	if o := s.LibraryOptions(ctx, i); o != nil {
		return o
	}
	return config.DefaultLibraryOptions()
}

func (c choice) image(t dto.ImageType) dto.ImageOption {
	if c.typ != nil {
		for _, o := range c.typ.ImageOptions {
			if o.Type == t {
				return o
			}
		}
	}
	for _, o := range DefaultImageOptions[c.kind] {
		if o.Type == t {
			return o
		}
	}
	return dto.ImageOption{Type: t, Limit: 1}
}

func (c choice) metadataEnabled(name string) bool {
	if c.typ != nil {
		return containsFold(c.typ.MetadataFetchers, name)
	}
	return c.server == nil || !containsFold(c.server.DisabledMetadataFetchers, name)
}

func (c choice) imagesEnabled(name string) bool {
	if c.typ != nil {
		return containsFold(c.typ.ImageFetchers, name)
	}
	return c.server == nil || !containsFold(c.server.DisabledImageFetchers, name)
}

func (c choice) order(images bool) []string {
	switch {
	case c.typ != nil && images:
		return c.typ.ImageFetcherOrder
	case c.typ != nil:
		return c.typ.MetadataFetcherOrder
	case c.server != nil && images:
		return c.server.ImageFetcherOrder
	case c.server != nil:
		return c.server.MetadataFetcherOrder
	}
	return nil
}

// arrange sortiert nach der eingestellten Reihenfolge; nicht Genanntes folgt danach in der Vorgabe-Reihenfolge.
func arrange[T any](l []T, order []string, name func(T) string) []T {
	at := func(x T) int {
		if n := slices.Index(order, name(x)); n >= 0 {
			return n
		}
		return len(order)
	}
	l = slices.Clone(l)
	slices.SortStableFunc(l, func(a, b T) int { return at(a) - at(b) })
	return l
}

// first setzt den Anbieter voran, den der Benutzer beim Identifizieren gewählt hat.
func first[T any](l []T, name string, nameOf func(T) string) []T {
	if name == "" {
		return l
	}
	l = slices.Clone(l)
	slices.SortStableFunc(l, func(a, b T) int {
		x, y := strings.EqualFold(nameOf(a), name), strings.EqualFold(nameOf(b), name)
		switch {
		case x && !y:
			return -1
		case y && !x:
			return 1
		}
		return 0
	})
	return l
}

// metadataProviders sind die Netz-Anbieter für einen Eintrag in ihrer Reihenfolge; all nimmt auch abgeschaltete mit.
func (s *Service) metadataProviders(i *store.Item, c choice, all bool) []metadata.Provider {
	if s.Online == nil {
		return nil
	}
	var l []metadata.Provider
	for _, p := range s.Online.Metadata {
		if !p.Supports(i.Kind) {
			continue
		}
		if !all {
			// Extras gibt es bei keinem Anbieter; gesucht würde nach dem Ordner, in dem sie liegen.
			if i.IsLocked || i.ExtraType != nil {
				continue
			}
			// Künstler ohne eigenen Ordner gehören zu keiner Bibliothek.
			if !(i.Kind == dto.BaseItemKindMusicArtist && c.typ == nil) && !c.metadataEnabled(p.Name()) {
				continue
			}
		}
		l = append(l, p)
	}
	return arrange(l, c.order(false), metadata.Provider.Name)
}

// imageSource ist ein Anbieter für Bilder: aus dem Netz (remote) oder aus der Mediendatei selbst.
type imageSource struct {
	name   string
	remote metadata.ImageProvider
	types  []dto.ImageType
}

func (p imageSource) Name() string { return p.name }

// extractors sind die Anbieter, die Bilder aus der Mediendatei holen.
func extractors(i *store.Item) []imageSource {
	primary := []dto.ImageType{dto.ImageTypePrimary}
	switch {
	case i.Data.IsShortcut:
	case i.IsAudio():
		return []imageSource{{name: AudioImages, types: primary}}
	case i.IsVideo() && !i.Data.IsPlaceHolder:
		embedded := []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop, dto.ImageTypeLogo}
		if i.Kind == dto.BaseItemKindEpisode {
			embedded = primary
		}
		return []imageSource{{name: EmbeddedImages, types: embedded}, {name: ScreenGrabber, types: primary}}
	}
	return nil
}

// imageSources sind alle Bild-Anbieter für einen Eintrag in ihrer Reihenfolge. full hebt die Sperre des Eintrags auf.
func (s *Service) imageSources(i *store.Item, c choice, full, all bool) []imageSource {
	var l []imageSource
	if s.Online != nil {
		for _, p := range s.Online.Images {
			if t := p.SupportsImages(i.Kind); len(t) > 0 && (all || i.ExtraType == nil) {
				l = append(l, imageSource{p.Name(), p, t})
			}
		}
	}
	if fromFile(i.Path) {
		l = append(l, extractors(i)...)
	}
	if !all {
		if i.IsLocked && !full {
			return nil
		}
		l = slices.DeleteFunc(l, func(p imageSource) bool { return !c.imagesEnabled(p.name) })
	}
	return arrange(l, c.order(true), imageSource.Name)
}

// fromFile meldet, ob ein Pfad im Dateisystem liegt.
func fromFile(path string) bool {
	return path != "" && !strings.Contains(path[:min(len(path), 8)], "://")
}

// saves sagt, ob NFO- bzw. XML-Dateien geschrieben werden (IsSaverEnabledForItem). name ist der des Speicherers, path seine Datei.
func (c choice) saves(i *store.Item, name, path string, u local.UpdateType) bool {
	if c.library.MetadataSavers != nil {
		return containsFold(c.library.MetadataSavers, name)
	}
	if c.server != nil && containsFold(c.server.DisabledMetadataSavers, name) {
		return false
	}
	// Ist das Speichern neben den Medien aus, wird nach einer Änderung von Hand nur eine schon vorhandene Datei nachgeführt.
	return local.SavesLocally(i, c.library.SaveLocalMetadata) || u >= local.UpdateMetadataEdit && exists(path)
}

func (s *Service) nfoOptions() local.NfoOptions {
	n, o := s.Config.Nfo(), local.DefaultNfoOptions()
	o.UserID, _ = dto.ParseID(n.UserId)
	o.ReleaseDateFormat, o.SaveImagePathsInNfo, o.EnableExtraThumbsDuplication = n.ReleaseDateFormat, n.SaveImagePathsInNfo, n.EnableExtraThumbsDuplication
	return o
}

// updateType übersetzt den Grund einer Änderung in den der Speicherer: Dort zählt nur die höchste Stufe.
func updateType(r event.Reason) local.UpdateType {
	switch {
	case r&event.ReasonEdit != 0:
		return local.UpdateMetadataEdit
	case r&event.ReasonDownload != 0:
		return local.UpdateMetadataDownload
	case r&event.ReasonImages != 0:
		return local.UpdateImage
	case r&event.ReasonImport != 0:
		return local.UpdateMetadataImport
	}
	return local.UpdateNone
}
