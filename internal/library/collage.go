package library

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// artwork beschreibt, wie das Bild einer Art aus den Titeln darin entsteht.
type artwork struct {
	items func(s *Service, ctx context.Context, i *store.Item) ([]*store.Item, error)
	from  []dto.ImageType // welches Bild ein Titel beiträgt, das liebste zuerst
	size  images.Size     // Nullwert = das erste Bild unverändert übernehmen
}

var (
	wideImage   = []dto.ImageType{dto.ImageTypeBackdrop, dto.ImageTypePrimary, dto.ImageTypeThumb}
	squareImage = []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeThumb}
	folderImage = artwork{items: (*Service).firstBelow, from: []dto.ImageType{dto.ImageTypePrimary}}
)

// artworks sind die Anbieter aus Emby.Server.Implementations/Images. Künstler, Sammlungen und Staffeln bekommen dort kein erzeugtes Bild.
var artworks = map[store.Kind]artwork{
	dto.BaseItemKindCollectionFolder: {(*Service).libraryTitles, wideImage, images.CollageLarge},
	dto.BaseItemKindUserView:         {(*Service).viewTitles, wideImage, images.CollageLarge},
	dto.BaseItemKindGenre:            {genreTitles(dto.BaseItemKindSeries, dto.BaseItemKindMovie), squareImage, images.CollageSquare},
	dto.BaseItemKindMusicGenre: {genreTitles(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo, dto.BaseItemKindAudio), squareImage,
		images.CollageSquare},
	dto.BaseItemKindPlaylist:         {(*Service).playlistTitles, squareImage, images.CollageSquare},
	dto.BaseItemKindFolder:           folderImage,
	dto.BaseItemKindAggregateFolder:  folderImage,
	dto.BaseItemKindUserRootFolder:   folderImage,
	dto.BaseItemKindBasePluginFolder: folderImage,
	dto.BaseItemKindPlaylistsFolder:  folderImage,
	dto.BaseItemKindPhotoAlbum:       folderImage,
	dto.BaseItemKindMusicAlbum:       folderImage,
}

// DynamicImage erzeugt das Bild einer Bibliothek, Ansicht, Wiedergabeliste, eines Genres oder Ordners aus den Titeln darin und trägt es
// ein; gespeichert wird der Eintrag vom Aufrufer. Bilder aus anderer Quelle bleiben unberührt.
func (s *Service) DynamicImage(ctx context.Context, i *store.Item, o RefreshOptions) (changed bool, err error) {
	a, ok := artworks[i.Kind]
	if !ok || s.Images == nil || i.IsLocked || o.Metadata == "" || o.Metadata == dto.MetadataRefreshModeNone {
		return false, nil
	}
	if b := i.Image(dto.ImageTypePrimary, 0); b != nil {
		if !b.IsLocal() || !probe.Contained(local.InternalMetadataPath(s.Config.Metadata(), i), b.Path) {
			return false, nil
		}
		always := o.ReplaceAllMetadata || o.Metadata == dto.MetadataRefreshModeFullRefresh ||
			o.Metadata == dto.MetadataRefreshModeDefault && i.DateLastRefreshed.IsZero()
		if !always && !artworkStale(i.Kind, b) {
			return false, nil
		}
	}
	items, err := a.items(s, ctx, i)
	if err != nil || len(items) == 0 {
		return false, err
	}
	paths := pictures(items, a.from)
	if len(paths) == 0 {
		return false, nil
	}
	var src io.Reader
	if a.size == (images.Size{}) {
		if filepath.Ext(paths[0]) == "" {
			return false, nil
		}
		f, err := os.Open(paths[0])
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		defer f.Close()
		src = f
	} else {
		b, err := s.Images.Collage(ctx, paths, a.size, i.Name)
		if errors.Is(err, images.ErrNoImage) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		src = bytes.NewReader(b)
	}
	_, err = s.imageSaver().Save(ctx, i, local.ImageTarget{Type: dto.ImageTypePrimary, Internal: true}, src)
	if errors.Is(err, images.ErrNoImage) {
		return false, nil
	}
	return err == nil, err
}

// artworkStale meldet, ob ein erzeugtes Bild veraltet ist (HasChangedByDate).
func artworkStale(k store.Kind, b *store.Image) bool {
	switch k {
	case dto.BaseItemKindCollectionFolder:
		return time.Since(b.DateModified.Time) > 7*24*time.Hour
	case dto.BaseItemKindMusicAlbum:
		return false
	}
	return outdated(b)
}

// outdated meldet, dass die Datei fehlt oder seit dem Eintragen geändert wurde. Auf die Sekunde: PostgreSQL speichert nur Mikrosekunden.
func outdated(b *store.Image) bool {
	st, err := os.Stat(b.Path)
	return err != nil || st.ModTime().Sub(b.DateModified.Time).Abs() > time.Second
}

// pictures wählt je Titel ein Bild, das als Datei vorliegt.
func pictures(items []*store.Item, from []dto.ImageType) (l []string) {
	for _, i := range items {
		for _, t := range from {
			if b := i.Image(t, 0); b != nil && b.IsLocal() && b.Path != "" {
				l = append(l, b.Path)
				break
			}
		}
	}
	return l
}

var withImages = store.Load{Images: true}

// randomQuery sucht zufällige Titel mit einem der genannten Bilder.
func randomQuery(u *store.User, limit int, with ...dto.ImageType) *store.Query {
	q := store.NewQuery(u)
	q.ImageTypes, q.Limit, q.HasLimit, q.OrderBy = with, limit, true, []store.Order{{By: dto.ItemSortByRandom}}
	return q
}

const collageTitles = 8 // von so vielen Titeln wird das erste lesbare Bild genommen

// inside beschränkt eine Abfrage auf eine Bibliothek oder einen Ordner. Falsch heißt, dass dort nichts liegen kann.
func inside(q *store.Query, parents ...*store.Item) bool {
	for _, p := range parents {
		if p.Kind == dto.BaseItemKindCollectionFolder {
			q.TopParentIDs = append(q.TopParentIDs, p.Data.PhysicalFolderIds...)
		} else {
			q.AncestorIDs = append(q.AncestorIDs, p.ID)
		}
	}
	return len(q.TopParentIDs)+len(q.AncestorIDs) > 0
}

// libraryTitles wählt Titel einer Bibliothek (CollectionFolderImageProvider).
func (s *Service) libraryTitles(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	q := randomQuery(nil, collageTitles, dto.ImageTypePrimary)
	switch i.Data.CollectionType {
	case "music":
		// Alben haben selten Hintergründe, deshalb Künstler. Diese gehören zu keiner Bibliothek und werden über deren Titel gefunden.
		q.AncestorIDs = []dto.ID{i.ID}
		l, _, err := s.Store.ByName(ctx, q, []int{0, 1}, dto.BaseItemKindMusicArtist, withImages)
		return l, err
	case "movies":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
	case "tvshows":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindSeries}
	case "musicvideos":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindMusicVideo}
	case "books":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindBook, dto.BaseItemKindAudioBook}
	case "boxsets":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindBoxSet}
	case "homevideos", "photos":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindVideo, dto.BaseItemKindPhoto}
	case "folders":
	case "playlists":
		return nil, nil // das Original fragt hier nur die oberste Ebene ab, dort liegen keine Titel
	default:
		q.IncludeTypes = []store.Kind{dto.BaseItemKindVideo, dto.BaseItemKindAudio, dto.BaseItemKindPhoto, dto.BaseItemKindMovie, dto.BaseItemKindSeries}
	}
	if !inside(q, i) {
		return nil, nil
	}
	l, _, err := s.Store.Find(ctx, q, withImages)
	return l, err
}

// viewTitles wählt Titel einer Ansicht (DynamicImageProvider); Folgen zählen dort als ihre Serie.
func (s *Service) viewTitles(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	var u *store.User
	if id := i.Data.UserId; !id.IsEmpty() {
		var err error
		if u, err = s.Store.User(ctx, id); err != nil || u == nil {
			return nil, err
		}
	}
	q := randomQuery(u, collageTitles, dto.ImageTypePrimary, dto.ImageTypeThumb)
	switch i.Data.ViewType {
	case "movies":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
	case "tvshows":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindSeries}
	case "playlists":
		q.IncludeTypes = []store.Kind{dto.BaseItemKindPlaylist}
	default:
		return nil, nil
	}
	var ids []dto.ID
	for _, id := range []dto.ID{i.Data.DisplayParentId, i.ParentID} {
		if !id.IsEmpty() {
			ids = []dto.ID{id}
			break
		}
	}
	if ids == nil && u != nil { // zusammengefasste Ansicht mehrerer Bibliotheken
		ids = u.Config.GroupedFolders
	}
	parents, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return nil, err
	}
	if len(ids) > 1 {
		parents = slices.DeleteFunc(parents, func(p *store.Item) bool {
			return p.Data.CollectionType != "" && p.Data.CollectionType != i.Data.ViewType
		})
	}
	if !inside(q, parents...) {
		return nil, nil
	}
	l, _, err := s.Store.Find(ctx, q, withImages)
	return l, err
}

func genreTitles(kinds ...store.Kind) func(*Service, context.Context, *store.Item) ([]*store.Item, error) {
	return func(s *Service, ctx context.Context, i *store.Item) ([]*store.Item, error) {
		q := randomQuery(nil, 4, dto.ImageTypePrimary)
		q.Genres, q.IncludeTypes = []string{i.Name}, kinds
		l, _, err := s.Store.Find(ctx, q, withImages)
		return l, err
	}
}

// playlistTitles nimmt die ersten Titel einer Wiedergabeliste mit Bild: bei Folgen das der Serie, bei Musik ersatzweise das des Albums.
func (s *Service) playlistTitles(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	ids := make([]dto.ID, len(i.Links))
	for n, l := range i.Links {
		ids[n] = l.ItemID
	}
	load := func(ids []dto.ID) (map[dto.ID]*store.Item, error) {
		l, err := s.Store.Items(ctx, ids, withImages)
		m := make(map[dto.ID]*store.Item, len(l))
		for _, i := range l {
			m[i.ID] = i
		}
		return m, err
	}
	hasImage := func(i *store.Item) bool { return i != nil && i.Image(dto.ImageTypePrimary, 0) != nil }
	var out []*store.Item
	for part := range slices.Chunk(ids, 50) {
		items, err := load(part)
		if err != nil {
			return nil, err
		}
		var related []dto.ID
		for _, x := range items {
			if x.Kind == dto.BaseItemKindEpisode {
				related = append(related, x.SeriesID)
			} else if !hasImage(x) {
				related = append(related, x.OwnerID, x.ParentID)
			}
		}
		related = slices.DeleteFunc(related, dto.ID.IsEmpty)
		others, err := load(related)
		if err != nil {
			return nil, err
		}
		for _, id := range part {
			x := items[id]
			if x == nil {
				continue
			}
			parent := others[x.ParentID]
			if !x.OwnerID.IsEmpty() {
				parent = others[x.OwnerID]
			}
			switch series := others[x.SeriesID]; {
			case x.Kind == dto.BaseItemKindEpisode && hasImage(series):
				x = series
			case hasImage(x):
			case hasImage(parent) && parent.Kind == dto.BaseItemKindMusicAlbum:
				x = parent
			default:
				continue
			}
			if !slices.ContainsFunc(out, func(o *store.Item) bool { return o.ID == x.ID }) {
				out = append(out, x)
			}
		}
		if len(out) >= collageTitles {
			break
		}
	}
	return out, nil
}

// firstBelow liefert den ersten Titel mit Bild unterhalb eines Ordners (BaseFolderImageProvider), außer bei den obersten Ordnern: Die
// Medienordner einer Bibliothek sieht niemand.
func (s *Service) firstBelow(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	if i.Is(dto.BaseItemKindFolder, dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder) && !i.ParentID.IsEmpty() {
		l, err := s.Store.Items(ctx, []dto.ID{i.ParentID}, store.Load{})
		if err != nil || len(l) == 0 || l[0].Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder) {
			return nil, err
		}
	}
	q := store.NewQuery(nil)
	q.AncestorIDs, q.ImageTypes, q.Limit, q.HasLimit = []dto.ID{i.ID}, []dto.ImageType{dto.ImageTypePrimary}, 1, true
	q.OrderBy = []store.Order{{By: dto.ItemSortByIsFolder}, {By: dto.ItemSortBySortName}}
	if i.Kind == dto.BaseItemKindMusicAlbum {
		q.IsFolder = dto.P(false)
	}
	l, _, err := s.Store.Find(ctx, q, withImages)
	return l, err
}

// SplashscreenPath ist die Datei des erzeugten Startbildes.
func (s *Service) SplashscreenPath() string {
	return filepath.Join(s.Config.Data(), "splashscreen.png")
}

// Splashscreen erzeugt das Startbild aus zufälligen Filmen und Serien (SplashscreenPostScanTask, läuft nach jedem Einlesen). Ohne passende
// Titel bleibt alles, wie es ist.
func (s *Service) Splashscreen(ctx context.Context) error {
	if s.Images == nil {
		return nil
	}
	pick := func(t dto.ImageType) ([]string, error) {
		q := randomQuery(nil, 30, t)
		q.IncludeTypes, q.MaxRating = []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindSeries}, &store.Rating{Score: 13}
		l, _, err := s.Store.Find(ctx, q, withImages)
		return pictures(l, []dto.ImageType{t}), err
	}
	posters, err := pick(dto.ImageTypePrimary)
	if err != nil {
		return err
	}
	wide, err := pick(dto.ImageTypeThumb) // mit Titel im Bild, passt besser
	if err == nil && len(wide) == 0 {
		wide, err = pick(dto.ImageTypeBackdrop)
	}
	if err != nil {
		return err
	}
	b, err := s.Images.Splashscreen(ctx, posters, wide)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, images.ErrNoImage) {
		return nil
	} else if err != nil {
		return err
	}
	return config.WriteFile(s.SplashscreenPath(), b)
}
