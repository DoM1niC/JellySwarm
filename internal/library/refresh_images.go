package library

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// singleImages sind die Bildarten, von denen ein Eintrag nur eines hat.
var singleImages = []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeArt, dto.ImageTypeBanner, dto.ImageTypeBox, dto.ImageTypeBoxRear, dto.ImageTypeDisc,
	dto.ImageTypeLogo, dto.ImageTypeMenu, dto.ImageTypeThumb}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// replaces meldet, ob ein vorhandenes Bild dieser Art ersetzt werden soll.
func (o *RefreshOptions) replaces(t dto.ImageType) bool {
	return o.Images == dto.MetadataRefreshModeFullRefresh && (o.ReplaceAllImages || slices.Contains(o.ReplaceImages, t))
}

// keep nimmt Bildarten vom Ersetzen aus.
func (o *RefreshOptions) keep(types []dto.ImageType) {
	if len(types) == 0 {
		return
	}
	l := o.ReplaceImages
	if o.ReplaceAllImages {
		o.ReplaceAllImages, l = false, append([]dto.ImageType{dto.ImageTypeBackdrop}, singleImages...)
	}
	o.ReplaceImages = slices.DeleteFunc(slices.Clone(l), func(t dto.ImageType) bool { return slices.Contains(types, t) })
}

// dropMissingImages entfernt Bilder, deren Datei es nicht mehr gibt.
func dropMissingImages(i *store.Item) bool {
	n := len(i.Images)
	i.Images = slices.DeleteFunc(slices.Clone(i.Images), func(b store.Image) bool {
		if !b.IsLocal() {
			return false
		}
		_, err := os.Stat(b.Path)
		return errors.Is(err, os.ErrNotExist)
	})
	return len(i.Images) < n
}

// removeImages löscht die Bilder, die dem Server gehören: im eigenen Ordner oder neben den Medien, wenn dort gespeichert wird.
func (x *run) removeImages(l []store.Image) bool {
	own := local.InternalMetadataPath(x.s.Config.Metadata(), x.i)
	var gone []store.Image
	for _, b := range l {
		if b.IsLocal() && !probe.Contained(own, b.Path) && !local.SavesLocally(x.i, x.lib.SaveLocalMetadata) {
			continue
		}
		gone = append(gone, b)
		if b.IsLocal() && b.Path != x.i.Path { // ein Foto ist sein eigenes Bild
			x.s.deleteFile(b.Path)
		}
	}
	x.i.Images = slices.DeleteFunc(slices.Clone(x.i.Images), func(b store.Image) bool {
		return slices.ContainsFunc(gone, func(g store.Image) bool { return g.Type == b.Type && g.Path == b.Path })
	})
	return len(gone) > 0
}

func (s *Service) deleteFile(path string) {
	resume := s.PauseWatch(path)
	defer resume()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Log.Warn("Datei lässt sich nicht löschen", "datei", path, "fehler", err)
	}
}

// mergeImages trägt gefundene Bilddateien ein. Liegen sie neben den Medien, werden sie später nicht durch andere ersetzt.
func (x *run) mergeImages(found []local.Image) bool {
	i := x.i
	changed := dropMissingImages(i)
	folder := local.ContainingFolder(i)
	beside := func(b local.Image) bool {
		return folder != "" && strings.Contains(strings.ToLower(folder), strings.ToLower(filepath.Dir(b.Path)))
	}
	var fixed []dto.ImageType
	update := func(b *store.Image, f local.Image) {
		m := dto.At(f.Modified)
		// Auf die Sekunde: PostgreSQL speichert nur Mikrosekunden.
		if d := b.DateModified.Sub(m.Time); (d > time.Second || d < -time.Second) && (b.Width > 0 || b.Height > 0) {
			b.Width, b.Height, b.BlurHash = 0, 0, ""
			changed = true
		}
		b.DateModified = m
	}
	for _, t := range singleImages {
		n := slices.IndexFunc(found, func(b local.Image) bool { return b.Type == t })
		if n < 0 {
			continue
		}
		f := found[n]
		if beside(f) {
			fixed = append(fixed, t)
		}
		if b := i.Image(t, 0); b != nil && strings.EqualFold(b.Path, f.Path) {
			update(b, f)
			continue
		}
		i.SetImage(store.Image{Type: t, Path: f.Path, DateModified: dto.At(f.Modified)})
		changed = true
	}
	for _, f := range found {
		if f.Type != dto.ImageTypeBackdrop {
			continue
		}
		if beside(f) && !slices.Contains(fixed, f.Type) {
			fixed = append(fixed, f.Type)
		}
		if n := slices.IndexFunc(i.Images, func(b store.Image) bool { return b.Type == f.Type && strings.EqualFold(b.Path, f.Path) }); n >= 0 {
			update(&i.Images[n], f)
			continue
		}
		i.Images = append(i.Images, store.Image{Type: f.Type, Path: f.Path, DateModified: dto.At(f.Modified)})
		changed = true
	}
	x.o.keep(fixed)
	return changed
}

// fetchImages holt fehlende oder zu ersetzende Bilder (ItemImageProvider.RefreshImages).
func (x *run) fetchImages(ctx context.Context, sources []imageSource) error {
	var old []store.Image
	if x.o.replaces(dto.ImageTypeBackdrop) {
		old = x.i.ImagesOf(dto.ImageTypeBackdrop)
	}
	// Die bisherigen Hintergründe zählen nicht mit: Sie weichen erst, wenn neue da sind.
	limit := x.choice.image(dto.ImageTypeBackdrop).Limit + len(old)
	var done []dto.ImageType
	for _, p := range sources {
		var err error
		if p.remote != nil {
			err = x.fetchRemote(ctx, p, limit, &done)
		} else {
			err = x.extract(ctx, p, &done)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			x.fail(p.name, err)
		}
	}
	if len(old) > 0 && len(x.i.ImagesOf(dto.ImageTypeBackdrop)) > len(old) {
		x.removeImages(old)
	}
	return nil
}

func (x *run) wants(t dto.ImageType, done []dto.ImageType) bool {
	return x.choice.image(t).Limit > 0 && (x.i.Image(t, 0) == nil || x.o.replaces(t) && !slices.Contains(done, t))
}

// missingAny meldet, ob dem Eintrag etwas fehlt, das der Anbieter liefern könnte.
func (x *run) missingAny(types []dto.ImageType, limit int) bool {
	for _, t := range types {
		if t == dto.ImageTypeBackdrop {
			if len(x.i.ImagesOf(t)) < limit {
				return true
			}
		} else if slices.Contains(singleImages, t) && x.i.Image(t, 0) == nil && x.choice.image(t).Limit > 0 {
			return true
		}
	}
	return false
}

func (x *run) fetchRemote(ctx context.Context, p imageSource, limit int, done *[]dto.ImageType) error {
	if x.i.Kind == dto.BaseItemKindEpisode && x.i.Path == "" { // fehlende Folgen bekommen kein Bild
		return nil
	}
	if !x.o.ReplaceAllImages && len(x.o.ReplaceImages) == 0 && !x.missingAny(p.types, limit) {
		return nil
	}
	list, err := x.s.metadata.remoteImages(ctx, p, x.imageLookup(ctx))
	if err != nil {
		return err
	}
	rank(list, x.language())
	fits := func(b metadata.RemoteImage, t dto.ImageType) bool {
		return b.Type == t && (b.Width == 0 || b.Width >= x.choice.image(t).MinWidth)
	}
	for _, t := range singleImages {
		if !x.wants(t, *done) {
			continue
		}
		for _, b := range list {
			if !fits(b, t) {
				continue
			}
			ok, next := x.download(ctx, b, false)
			if ok {
				*done = append(*done, t)
			}
			if ok || !next {
				break
			}
		}
	}
	slices.SortStableFunc(list, func(a, b metadata.RemoteImage) int { // Hintergründe ohne Text zuerst
		return cmp.Compare(min(len(a.Language), 1), min(len(b.Language), 1))
	})
	for _, b := range list {
		if len(x.i.ImagesOf(dto.ImageTypeBackdrop)) >= limit {
			break
		}
		if fits(b, dto.ImageTypeBackdrop) {
			if _, next := x.download(ctx, b, !x.o.replaces(dto.ImageTypeBackdrop)); !next {
				break
			}
		}
	}
	return ctx.Err()
}

// download holt ein Bild und trägt es ein. next ist falsch, wenn es sich nicht lohnt, weitere vom selben Anbieter zu versuchen.
func (x *run) download(ctx context.Context, b metadata.RemoteImage, unlessSame bool) (ok, next bool) {
	if x.stub() {
		x.i.SetImage(store.Image{Type: b.Type, Path: b.URL}) // die Datei holt persist
		x.reason |= event.ReasonImages
		return true, true
	}
	data, err := x.s.metadata.fetch(ctx, b.URL)
	if err != nil {
		x.s.Log.Debug("Bild nicht geladen", "anbieter", b.Provider, "eintrag", x.i.Name, "fehler", err)
		return false, ctx.Err() == nil && gone(err)
	}
	if unlessSame && slices.ContainsFunc(x.i.ImagesOf(b.Type), func(o store.Image) bool {
		st, err := os.Stat(o.Path)
		return err == nil && st.Size() == int64(len(data))
	}) {
		return false, true
	}
	if err := x.save(ctx, b.Type, nil, data, false); err != nil {
		x.s.Log.Warn("Bild nicht gespeichert", "anbieter", b.Provider, "eintrag", x.i.Name, "fehler", err)
		return false, errors.Is(err, images.ErrNoImage)
	}
	return true, true
}

// gone meldet, dass es ein Bild nicht (mehr) gibt; ein anderes desselben Anbieters kann trotzdem gehen.
func gone(err error) bool {
	var s *online.StatusError
	return errors.As(err, &s) && (s.Status == http.StatusNotFound || s.Status == http.StatusForbidden)
}

// stub: Genres, Studios usw. und fehlende Einträge haben keinen Medienordner, dort wird zuerst nur die Adresse gemerkt.
func (x *run) stub() bool {
	return !fromFile(x.i.Path) || byName(x.i)
}

// byName meldet Einträge, die nur über ihren Namen bestehen und keinen Medienordner haben.
func byName(i *store.Item) bool {
	return i.Is(dto.BaseItemKindPerson, dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindStudio, dto.BaseItemKindYear) ||
		i.Kind == dto.BaseItemKindMusicArtist && i.ParentID.IsEmpty()
}

func (x *run) save(ctx context.Context, t dto.ImageType, index *int, data []byte, internal bool) error {
	_, err := x.s.imageSaver().Save(ctx, x.i, local.ImageTarget{Type: t, Index: index, Series: x.series, SaveLocal: x.lib.SaveLocalMetadata, Internal: internal}, bytes.NewReader(data))
	if err == nil {
		x.reason |= event.ReasonImages
	}
	return err
}

// SaveImage legt ein Bild zu einem Eintrag ab und trägt es dort ein; index nil hängt Hintergründe an. Den Eintrag speichert danach Update.
func (s *Service) SaveImage(ctx context.Context, i *store.Item, t dto.ImageType, index *int, src io.Reader) error {
	x, err := s.newRun(ctx, i, RefreshOptions{})
	if err != nil {
		return err
	}
	_, err = s.imageSaver().Save(ctx, i, local.ImageTarget{Type: t, Index: index, Series: x.series, SaveLocal: x.lib.SaveLocalMetadata}, src)
	return err
}

// DownloadImage lädt ein Bild aus dem Netz zu einem Eintrag (DownloadRemoteImage). Den Eintrag speichert danach Update.
func (s *Service) DownloadImage(ctx context.Context, i *store.Item, t dto.ImageType, url string) error {
	b, err := s.metadata.fetch(ctx, url)
	if err != nil {
		return err
	}
	return s.SaveImage(ctx, i, t, nil, bytes.NewReader(b))
}

// rank ordnet Bilder: gewünschte Sprache, Englisch, ohne Text, Rest; danach nach Bewertung (OrderByLanguageDescending).
func rank(l []metadata.RemoteImage, language string) {
	if strings.TrimSpace(language) == "" {
		language = "en"
	}
	class := func(b metadata.RemoteImage) int {
		switch {
		case strings.EqualFold(b.Language, language):
			return 0
		case strings.EqualFold(b.Language, "en"):
			return 1
		case b.Language == "":
			return 2
		}
		return 3
	}
	score := func(b metadata.RemoteImage) float64 { return math.RoundToEven(dto.V(b.Rating)*10) / 10 }
	slices.SortStableFunc(l, func(a, b metadata.RemoteImage) int {
		return cmp.Or(cmp.Compare(class(a), class(b)), cmp.Compare(score(b), score(a)), cmp.Compare(dto.V(b.VoteCount), dto.V(a.VoteCount)))
	})
}

// imageLookup beschreibt den Eintrag für Bild-Anbieter; diese brauchen Bilder in allen Sprachen.
func (x *run) imageLookup(ctx context.Context) metadata.Lookup {
	l := x.lookup(ctx)
	l.ProviderIDs = x.i.ProviderIDs
	return l
}

// ImageQuery wählt Bilder aus dem Netz aus.
type ImageQuery struct {
	Provider     string        // leer = alle
	Type         dto.ImageType // leer = alle
	AllLanguages bool          // sonst nur die Sprache des Eintrags, Englisch und Bilder ohne Text
}

// RemoteImages fragt alle Bild-Anbieter eines Eintrags, auch abgeschaltete (GetAvailableRemoteImages). Wer nicht antwortet, fehlt im Ergebnis.
func (s *Service) RemoteImages(ctx context.Context, i *store.Item, q ImageQuery) ([]metadata.RemoteImage, error) {
	x, err := s.newRun(ctx, i, RefreshOptions{})
	if err != nil {
		return nil, err
	}
	var sources []imageSource
	for _, p := range s.imageSources(i, x.choice, true, true) {
		if p.remote != nil && (q.Provider == "" || strings.EqualFold(p.name, q.Provider)) && (q.Type == "" || slices.Contains(p.types, q.Type)) {
			sources = append(sources, p)
		}
	}
	l, language := x.imageLookup(ctx), x.language()
	parts := make([][]metadata.RemoteImage, len(sources))
	var wg sync.WaitGroup
	for n, p := range sources {
		wg.Go(func() {
			defer rescue.Log(s.Log, "Bilder von "+p.name)
			list, err := s.metadata.remoteImages(ctx, p, l)
			if err != nil {
				s.Log.Warn("Bild-Anbieter antwortet nicht", "anbieter", p.name, "eintrag", i.Name, "fehler", err)
				return
			}
			list = slices.DeleteFunc(list, func(b metadata.RemoteImage) bool {
				return q.Type != "" && b.Type != q.Type ||
					!q.AllLanguages && language != "" && b.Language != "" && !strings.EqualFold(b.Language, language) && !strings.EqualFold(b.Language, "en")
			})
			rank(list, language)
			parts[n] = list
		})
	}
	wg.Wait()
	return slices.Concat(parts...), ctx.Err()
}

// ImageProviders nennt die Netz-Anbieter für Bilder eines Eintrags.
func (s *Service) ImageProviders(ctx context.Context, i *store.Item) []dto.ImageProviderInfo {
	l := []dto.ImageProviderInfo{}
	for _, p := range s.imageSources(i, s.choiceFor(s.libraryOptions(ctx, i), i.Kind), true, true) {
		if p.remote != nil {
			l = append(l, dto.ImageProviderInfo{Name: p.name, SupportedImages: p.types})
		}
	}
	return l
}

// extract holt Bilder aus der Mediendatei selbst: eingebettete Titelbilder und Standbilder.
func (x *run) extract(ctx context.Context, p imageSource, done *[]dto.ImageType) error {
	for _, t := range p.types {
		if !x.wants(t, *done) {
			continue
		}
		b, err := x.s.metadata.extract(ctx, x.i, p.name, t)
		if err != nil {
			return err
		}
		if b == nil {
			continue
		}
		if err := x.save(ctx, t, nil, b, false); err != nil {
			return err
		}
		*done = append(*done, t)
	}
	return nil
}

var embeddedNames = map[dto.ImageType][]string{
	dto.ImageTypePrimary:  {"poster", "folder", "cover", "default", "movie", "show"},
	dto.ImageTypeBackdrop: {"backdrop", "background", "art"},
	dto.ImageTypeLogo:     {"logo"},
}

// extractImage liefert ein Bild aus der Mediendatei; nil, wenn es keines gibt.
func (s *Service) extractImage(ctx context.Context, i *store.Item, provider string, t dto.ImageType) ([]byte, error) {
	if s.Probe == nil || i.Data.IsPlaceHolder || i.Data.VideoType == dto.VideoTypeDvd {
		return nil, nil
	}
	m, err := s.Store.Streams(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	streams := m[i.ID]
	var embedded []dto.MediaStream
	for _, st := range streams {
		if st.Type == dto.MediaStreamTypeEmbeddedImage {
			embedded = append(embedded, st)
		}
	}
	r := probe.ImageRequest{Source: &dto.MediaSourceInfo{Path: i.Path, Protocol: dto.MediaProtocolFile, Container: i.Data.Container,
		VideoType: dto.NonZero(i.Data.VideoType), IsoType: dto.NonZero(i.Data.IsoType)}}
	switch provider {
	case AudioImages:
		if len(embedded) == 0 {
			return nil, nil
		}
		return s.audioImage(ctx, i, embedded, r)
	case EmbeddedImages:
		names := embeddedNames[t]
		attached, err := s.Store.Attachments(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range attached {
			if a.FileName != "" && containsAny(a.FileName, names) {
				r.MapIndex, r.Extension = &a.Index, attachmentExtension(a)
				return s.Probe.ExtractImage(ctx, r)
			}
		}
		n := slices.IndexFunc(embedded, func(st dto.MediaStream) bool { return st.Comment != "" && containsAny(st.Comment, names) })
		if n < 0 {
			if t != dto.ImageTypePrimary || len(embedded) == 0 {
				return nil, nil
			}
			n = 0
		}
		st := embedded[n]
		r.Stream, r.MapIndex = &st, &st.Index
		if e := "." + strings.ToLower(st.Codec); slices.Contains([]string{".png", ".gif", ".bmp", ".webp"}, e) {
			r.Extension = e
		}
		return s.Probe.ExtractImage(ctx, r)
	case ScreenGrabber:
		if i.Data.DefaultVideoStreamIndex == nil {
			return nil, nil
		}
		n := slices.IndexFunc(streams, func(st dto.MediaStream) bool { return st.Index == *i.Data.DefaultVideoStreamIndex })
		if n < 0 {
			n = slices.IndexFunc(streams, func(st dto.MediaStream) bool { return st.Type == dto.MediaStreamTypeVideo })
		}
		if n < 0 {
			return nil, nil
		}
		r.Stream = &streams[n]
		at := 10 * time.Second
		if d := dto.V(i.RunTimeTicks); d > 0 {
			at = dto.FromTicks(d / 10)
		}
		r.Offset = &at
		return s.Probe.ExtractImage(ctx, r)
	}
	return nil, nil
}

func containsAny(t string, names []string) bool {
	t = strings.ToLower(t)
	return slices.ContainsFunc(names, func(n string) bool { return strings.Contains(t, n) })
}

func attachmentExtension(a dto.MediaAttachment) string {
	e := strings.ToLower(filepath.Ext(a.FileName))
	if a.MimeType != "" {
		e = images.ExtensionFromContentType(a.MimeType)
	}
	if slices.Contains([]string{".bmp", ".gif", ".png", ".webp"}, e) {
		return e
	}
	return ".jpg"
}

// audioImage holt das Titelbild einer Musikdatei; alle Titel eines Albums teilen sich eine Datei im Zwischenspeicher.
func (s *Service) audioImage(ctx context.Context, i *store.Item, embedded []dto.MediaStream, r probe.ImageRequest) ([]byte, error) {
	name := i.ID.String()
	if i.Kind == dto.BaseItemKindAudio && strings.TrimSpace(i.Album) != "" && len(i.AlbumArtists) > 0 && strings.TrimSpace(i.AlbumArtists[0]) != "" {
		name = dto.MD5ID(i.Album + "-" + i.AlbumArtists[0]).String()
	}
	path := filepath.Join(s.Config.Cache(), "extracted-audio-images", name[:1], name+".jpg")
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		return b, nil
	}
	st := embedded[0]
	for _, word := range []string{"front", "cover"} {
		if n := slices.IndexFunc(embedded, func(e dto.MediaStream) bool { return strings.Contains(strings.ToLower(e.Comment), word) }); n >= 0 {
			st = embedded[n]
			break
		}
	}
	r.Audio, r.Stream, r.MapIndex = true, &st, &st.Index
	b, err := s.Probe.ExtractImage(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := config.WriteFile(path, b); err != nil {
		s.Log.Warn("Titelbild nicht zwischengespeichert", "datei", path, "fehler", err)
	}
	return b, nil
}
