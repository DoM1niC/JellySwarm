package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Bibliotheken einrichten (LibraryStructureController).

func (s *Server) registerEditLibraries() {
	s.on("GetVirtualFolders", s.virtualFolders)
	s.on("AddVirtualFolder", s.addLibrary)
	s.on("RemoveVirtualFolder", s.removeLibrary)
	s.on("RenameVirtualFolder", s.renameLibrary)
	s.on("AddMediaPath", s.addMediaPath)
	s.on("UpdateMediaPath", s.updateMediaPath)
	s.on("RemoveMediaPath", s.removeMediaPath)
	s.on("UpdateLibraryOptions", s.updateLibraryOptions)
	s.on("GetLibraryOptionsInfo", s.libraryOptionsInfo)
}

func (s *Server) virtualFolders(c *Ctx) error {
	libs, err := s.Config.Libraries()
	if err != nil {
		return err
	}
	ids := make([]dto.ID, len(libs))
	for n, b := range libs {
		ids[n] = library.ItemID(s.Config, dto.BaseItemKindCollectionFolder, b.Path)
	}
	items, err := s.Store.Items(c.R.Context(), ids, store.Load{Images: true})
	if err != nil {
		return err
	}
	l := []dto.VirtualFolderInfo{}
	for n, b := range libs {
		x := dto.VirtualFolderInfo{Name: b.Name, Locations: b.Locations}
		if x.Locations == nil {
			x.Locations = []string{}
		}
		if b.Type != "" {
			x.CollectionType = dto.P(b.Type)
		}
		// Ohne Eintrag (noch nicht eingelesen) fehlen die Angaben wie im Original.
		if k := slices.IndexFunc(items, func(i *store.Item) bool { return i.ID == ids[n] }); k >= 0 {
			x.ItemId, x.LibraryOptions = ids[n].String(), b.Options
			if items[k].Image(dto.ImageTypePrimary, 0) != nil {
				x.PrimaryImageItemId = x.ItemId
			}
			x.RefreshProgress, x.RefreshStatus = s.Library.RefreshProgress(ids[n])
		}
		l = append(l, x)
	}
	return c.JSON(l)
}

// libraryDir ist der Ordner einer Bibliothek. Unbekannte Namen und solche, die aus root/default herausführen, gibt es nicht.
func (s *Server) libraryDir(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", badField("name", "The name field is required.")
	}
	dir, err := s.Config.LibraryDir(name)
	if errors.Is(err, config.ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
		return "", &Error{Status: http.StatusNotFound, Text: "The media collection does not exist."}
	}
	return dir, err
}

// foldersChanged gleicht die obersten Ordner ab und liest auf Wunsch alles neu ein. Die Änderung selbst ist da schon gespeichert.
func (s *Server) foldersChanged(c *Ctx, resume func()) error {
	defer resume()
	if err := s.Library.ScanTop(context.WithoutCancel(c.R.Context())); err != nil {
		return err
	}
	if c.BoolOr("refreshLibrary", false) {
		if err := s.startScan(); err != nil {
			return err
		}
	}
	return c.NoContent()
}

func (s *Server) pauseLibraries(extra ...string) (resume func()) {
	return s.Library.PauseWatch(append(extra, s.Config.Paths.Libraries())...)
}

var libraryName = regexp.MustCompile(`^(?:\S(?:.*\S)?)$`)

func (s *Server) addLibrary(c *Ctx) error {
	name := c.Str("name")
	if !libraryName.MatchString(name) {
		return badField("name", "Library name cannot be empty or have leading/trailing spaces.")
	}
	if strings.HasPrefix(name, ".") { // versteckte Ordner liest niemand
		return badField("name", "Library name cannot start with a dot.")
	}
	var typ dto.CollectionTypeOptions
	if c.Str("collectionType") != "" {
		typ = NeedEnum[dto.CollectionTypeOptions](c, "collectionType")
	}
	var b dto.AddVirtualFolderDto
	if err := c.BodyOptional(&b); err != nil {
		return err
	}
	o := b.LibraryOptions
	if o == nil {
		o = config.DefaultLibraryOptions()
	}
	if l := c.List("paths"); len(l) > 0 {
		o.PathInfos = nil
		for _, p := range l {
			o.PathInfos = append(o.PathInfos, dto.MediaPathInfo{Path: p})
		}
	}
	for n := range o.PathInfos {
		p := &o.PathInfos[n].Path
		if !filepath.IsAbs(*p) {
			return Bad("The specified path does not exist: " + *p + ".")
		}
		*p = filepath.Clean(*p)
	}
	resume := s.pauseLibraries()
	if _, err := s.Config.AddLibrary(name, typ, o); err != nil {
		resume()
		return err
	}
	if err := s.dropContentTypes(o.PathInfos); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

// dropContentTypes: Für Ordner, die zu einer Bibliothek werden, gilt deren Art (RemoveContentTypeOverrides).
func (s *Server) dropContentTypes(l []dto.MediaPathInfo) error {
	return s.editConfig(func(k *dto.ServerConfiguration) bool {
		n := len(k.ContentTypes)
		k.ContentTypes = slices.DeleteFunc(k.ContentTypes, func(t dto.NameValuePair) bool {
			return t.Name != "" && slices.ContainsFunc(l, func(p dto.MediaPathInfo) bool { return p.Path != "" && resolve.Within(t.Name, []string{p.Path}) })
		})
		return len(k.ContentTypes) != n
	})
}

func (s *Server) removeLibrary(c *Ctx) error {
	name := c.Str("name")
	if _, err := s.libraryDir(name); err != nil {
		return err
	}
	resume := s.pauseLibraries()
	if err := s.Config.RemoveLibrary(name); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

func (s *Server) renameLibrary(c *Ctx) error {
	name, neu := c.Str("name"), strings.TrimSpace(c.Str("newName"))
	if strings.TrimSpace(name) == "" || neu == "" {
		return badField("newName", "The name and newName fields are required.")
	}
	if strings.ContainsAny(neu, "/\x00") || strings.HasPrefix(neu, ".") {
		return Bad("The new name is not a valid library name.")
	}
	dir, err := s.libraryDir(name)
	if err != nil {
		return err
	}
	ctx := context.WithoutCancel(c.R.Context())
	old, err := s.Store.Item(ctx, library.ItemID(s.Config, dto.BaseItemKindCollectionFolder, dir))
	if err != nil {
		return err
	}
	resume := s.pauseLibraries()
	if err := s.Config.RenameLibrary(name, neu); err != nil {
		resume()
		if errors.Is(err, fs.ErrExist) {
			return &Error{Status: http.StatusConflict, Text: "The media library already exists."}
		}
		return err
	}
	typ := ""
	if old != nil {
		typ = old.Data.CollectionType
	}
	if err := s.moveLibraryIDs(ctx, dir, filepath.Join(filepath.Dir(dir), neu), typ); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

// moveLibraryIDs ersetzt in den Einstellungen der Benutzer die Kennung einer umbenannten Bibliothek und ihrer Ansichten; sie hängen am Pfad
// (ReplaceLibraryIdInUserPreferencesAsync).
func (s *Server) moveLibraryIDs(ctx context.Context, from, to, typ string) error {
	id := func(dir string) dto.ID { return library.ItemID(s.Config, dto.BaseItemKindCollectionFolder, dir) }
	view := func(key string) dto.ID {
		return library.ItemID(s.Config, dto.BaseItemKindUserView, "38_namedview_"+key+typ)
	}
	old, neu := id(from), id(to)
	users, err := s.Store.Users(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		libs := map[dto.ID]dto.ID{old: neu}
		views := map[dto.ID]dto.ID{old: neu,
			view(filepath.Base(from) + old.Dashed()): view(filepath.Base(to) + neu.Dashed()),
			view(u.ID.String() + old.String()):       view(u.ID.String() + neu.String()),
		}
		p, k, changed := &u.Policy, &u.Config, false
		for _, x := range []struct {
			list *[]dto.ID
			ids  map[dto.ID]dto.ID
		}{{(*[]dto.ID)(&p.EnabledFolders), libs}, {(*[]dto.ID)(&p.BlockedMediaFolders), libs}, {(*[]dto.ID)(&k.LatestItemsExcludes), libs},
			{(*[]dto.ID)(&k.GroupedFolders), libs}, {(*[]dto.ID)(&k.MyMediaExcludes), views}, {(*[]dto.ID)(&k.OrderedViews), views}} {
			changed = moveIDs(x.list, x.ids) || changed
		}
		var texts []string
		for _, t := range p.EnableContentDeletionFromFolders {
			if v, err := dto.ParseID(t); err == nil && v == old {
				t, changed = neu.String(), true
			}
			if !slices.Contains(texts, t) {
				texts = append(texts, t)
			}
		}
		if !changed {
			continue
		}
		p.EnableContentDeletionFromFolders = texts
		if err := s.Store.SaveUser(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

func moveIDs(l *[]dto.ID, ids map[dto.ID]dto.ID) bool {
	var r []dto.ID
	changed := false
	for _, id := range *l {
		if n, ok := ids[id]; ok && n != id {
			id, changed = n, true
		}
		if !slices.Contains(r, id) {
			r = append(r, id)
		}
	}
	if changed {
		*l = r
	}
	return changed
}

func (s *Server) addMediaPath(c *Ctx) error {
	var b dto.MediaPathDto
	if err := c.Body(&b); err != nil {
		return err
	}
	p := b.Path
	if b.PathInfo != nil {
		p = b.PathInfo.Path
	}
	if strings.TrimSpace(p) == "" {
		return Bad("PathInfo and Path can't both be null.")
	}
	if _, err := s.libraryDir(b.Name); err != nil {
		return err
	}
	resume := s.pauseLibraries()
	if err := s.Config.AddPath(b.Name, p); err != nil {
		resume()
		return err
	}
	if err := s.dropContentTypes([]dto.MediaPathInfo{{Path: filepath.Clean(p)}}); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

// updateMediaPath: Zu einem Ordner gibt es außer dem Pfad nichts mehr einzustellen; gespeichert werden nur die abgeglichenen Pfade.
func (s *Server) updateMediaPath(c *Ctx) error {
	var b dto.UpdateMediaPathRequestDto
	if err := c.Body(&b); err != nil {
		return err
	}
	dir, err := s.libraryDir(b.Name)
	if err != nil {
		return err
	}
	o, err := s.Config.LibraryOptions(dir)
	if err != nil {
		return err
	}
	if err := s.Config.SaveLibraryOptions(dir, config.Clone(o)); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) removeMediaPath(c *Ctx) error {
	name, p := c.Str("name"), c.Str("path")
	if strings.TrimSpace(name) == "" || strings.TrimSpace(p) == "" {
		return badField("path", "The name and path fields are required.")
	}
	if _, err := s.libraryDir(name); err != nil {
		return err
	}
	resume := s.pauseLibraries()
	if err := s.Config.RemovePath(name, p); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

func (s *Server) updateLibraryOptions(c *Ctx) error {
	var b dto.UpdateLibraryOptionsDto
	if err := c.Body(&b); err != nil {
		return err
	}
	libs, err := s.Config.Libraries()
	if err != nil {
		return err
	}
	n := slices.IndexFunc(libs, func(l config.Library) bool {
		return library.ItemID(s.Config, dto.BaseItemKindCollectionFolder, l.Path) == b.Id
	})
	if n < 0 {
		return ErrNotFound
	}
	if b.LibraryOptions == nil {
		return badField("LibraryOptions", "The LibraryOptions field is required.")
	}
	resume := s.pauseLibraries()
	for _, p := range b.LibraryOptions.PathInfos {
		if !slices.Contains(libs[n].Locations, p.Path) {
			if err := s.Config.AddPath(libs[n].Name, p.Path); err != nil {
				resume()
				return err
			}
		}
	}
	if err := s.Config.SaveLibraryOptions(libs[n].Path, b.LibraryOptions); err != nil {
		resume()
		return err
	}
	return s.foldersChanged(c, resume)
}

// ---- Auswahl für den Dialog „Bibliothek hinzufügen“ ----

// representative sind die Arten, für die sich in einer Bibliothek etwas einstellen lässt (GetRepresentativeItemTypes).
func representative(t dto.CollectionType) []store.Kind {
	switch t {
	case dto.CollectionTypeBoxsets:
		return []store.Kind{dto.BaseItemKindBoxSet}
	case dto.CollectionTypePlaylists:
		return []store.Kind{dto.BaseItemKindPlaylist}
	case dto.CollectionTypeMovies:
		return []store.Kind{dto.BaseItemKindMovie}
	case dto.CollectionTypeTvshows:
		return []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode}
	case dto.CollectionTypeBooks:
		return []store.Kind{dto.BaseItemKindBook, dto.BaseItemKindAudioBook}
	case dto.CollectionTypeMusic:
		return []store.Kind{dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio, dto.BaseItemKindMusicVideo}
	case dto.CollectionTypeHomevideos, dto.CollectionTypePhotos:
		return []store.Kind{dto.BaseItemKindVideo, dto.BaseItemKindPhoto}
	case dto.CollectionTypeMusicvideos:
		return []store.Kind{dto.BaseItemKindMusicVideo}
	}
	return []store.Kind{dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode, dto.BaseItemKindMovie}
}

// fresh sagt, welche Anbieter für eine neue Bibliothek angekreuzt sind (Is…EnabledByDefault). Eigene zusätzliche bleiben aus.
func fresh(name string, k store.Kind, images bool) bool {
	switch name {
	case "TheMovieDb":
		return !(k == dto.BaseItemKindSeason || k == dto.BaseItemKindEpisode || k == dto.BaseItemKindMusicVideo || images && k == dto.BaseItemKindSeries)
	case "TheTVDB", "TheAudioDB":
		return true
	case "MusicBrainz":
		return !images
	case library.ScreenGrabber, library.AudioImages:
		return images
	}
	return false
}

func containsFold(l []string, t string) bool {
	return slices.ContainsFunc(l, func(x string) bool { return strings.EqualFold(x, t) })
}

func (s *Server) libraryOptionsInfo(c *Ctx) error {
	typ, _ := EnumOf[dto.CollectionType](c, "libraryContentType")
	isNew := c.BoolOr("isNewLibrary", false)
	kinds := representative(typ)
	var r dto.LibraryOptionsResultDto
	infos := func(names []string, on func(name string) bool) (l []dto.LibraryOptionInfoDto) {
		for _, n := range names {
			l = append(l, dto.LibraryOptionInfoDto{Name: n, DefaultEnabled: on(n)})
		}
		return l
	}
	always := func(string) bool { return true }

	// Wer Dateien neben den Medien liest und schreibt.
	switch kinds[0] {
	case dto.BaseItemKindBook:
		r.MetadataReaders = infos([]string{"Comic Provider", "EPUB Metadata", "Open Packaging Format"}, always)
	default:
		name := "Nfo"
		if kinds[0] == dto.BaseItemKindBoxSet || kinds[0] == dto.BaseItemKindPlaylist {
			name = "Emby Xml"
		}
		r.MetadataReaders = infos([]string{name}, always)
		r.MetadataSavers = infos([]string{name}, func(name string) bool {
			if isNew {
				return false
			}
			known, on := false, false
			for _, k := range kinds {
				if o := s.Library.MetadataOptions(k); o != nil {
					known, on = true, on || !containsFold(o.DisabledMetadataSavers, name)
				}
			}
			return !known || on
		})
	}

	for _, k := range kinds {
		fetchers, images, types := s.Library.Sources(k)
		if k == dto.BaseItemKindBook {
			images, types = append(images, "Comic Book Archive Cover Extractor", "EPUB Metadata"), []dto.ImageType{dto.ImageTypePrimary}
		}
		o := s.Library.MetadataOptions(k)
		if o == nil {
			o = &dto.MetadataOptions{}
		}
		t := dto.LibraryTypeOptionsDto{Type: string(k), SupportedImageTypes: types, DefaultImageOptions: library.DefaultImageOptions[k]}
		t.MetadataFetchers = infos(fetchers, func(n string) bool {
			return isNew && fresh(n, k, false) || !isNew && !containsFold(o.DisabledMetadataFetchers, n)
		})
		t.ImageFetchers = infos(images, func(n string) bool {
			return isNew && fresh(n, k, true) || !isNew && !containsFold(o.DisabledImageFetchers, n)
		})
		var similar []string
		switch k {
		case dto.BaseItemKindMovie, dto.BaseItemKindSeries:
			similar = []string{providerTMDb, providerLocal}
		case dto.BaseItemKindMusicArtist:
			similar = []string{"ListenBrainz", providerLocal}
		case dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio, dto.BaseItemKindAudioBook:
			similar = []string{providerLocal}
		}
		t.SimilarItemProviders = infos(similar, func(n string) bool { return n == providerLocal })
		r.TypeOptions = append(r.TypeOptions, t)
	}
	return c.JSON(r)
}
