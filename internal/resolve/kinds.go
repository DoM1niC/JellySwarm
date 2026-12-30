package resolve

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// args ist ein aufzulösender Pfad (ItemResolveArgs).
type args struct {
	Entry
	parent   *folder
	ctype    string        // leer = gemischt
	extra    dto.ExtraType // gesetzt: als Extra auflösen
	children []Entry       // bei Ordnern, ohne Übergangenes
	unsure   bool          // ein für die Entscheidung nötiger Unterordner war nicht lesbar
}

var errUnsure = errors.New("Art nicht feststellbar, ein Unterordner ist nicht lesbar")

// resolve fragt die Resolver der Reihe nach; nil, wenn der Pfad nichts ergibt.
func (r *run) resolve(a args) *store.Item {
	if a.ctype == "" && a.parent != nil {
		a.ctype = r.override(a.Path, true)
	}
	if r.ignored(a.Entry, a.parent) {
		return nil
	}
	if a.Err != nil {
		r.miss(a.Path, a.Err)
		return nil
	}
	if a.IsDir {
		if f := a.loop(); f != nil {
			r.log.Warn("Schleife aus Verknüpfungen, Ordner übergangen", "pfad", a.Path, "ziel", f.item.Path)
			return nil
		}
		l := r.read(a.Path)
		if l.err != nil {
			return nil
		}
		a.children = r.visible(l.entries, a.parent)
	}
	it := r.pick(&a)
	if it == nil {
		return nil
	}
	if it.Kind == dto.BaseItemKindFolder && a.unsure {
		r.miss(a.Path, errUnsure) // vielleicht doch ein Künstler, ein Album oder ein Film
		return nil
	}
	if it.Path == "" {
		it.Path = a.Path
	}
	if !r.finish(it, a.Entry, a.parent) {
		return nil
	}
	return it
}

// loop liefert den Ordner weiter oben, auf den a zeigt. Ohne Verknüpfung auf dem Weg gibt es keine Schleife; dann zählen
// auch gleiche Nummern nicht, die manche Netzlaufwerke mehrfach vergeben.
func (a *args) loop() *folder {
	if a.parent == nil || !a.Link && !a.parent.linked || a.ID == (FileID{}) {
		return nil
	}
	f := a.parent
	for f != nil && f.dir != a.ID {
		f = f.parent
	}
	return f
}

func (r *run) pick(a *args) *store.Item {
	switch a.extra {
	case "", dto.ExtraTypeThemeSong:
	case dto.ExtraTypeTrailer:
		return r.video(a, dto.BaseItemKindTrailer, true)
	default:
		return r.video(a, dto.BaseItemKindVideo, true)
	}
	for _, f := range []func(*args) *store.Item{r.book, r.boxSet, r.photo, r.playlist, r.episode, r.season,
		r.photoAlbum, r.artist, r.series, r.album, r.movie, r.audio, r.folder} {
		if it := f(a); it != nil {
			return it
		}
	}
	return nil
}

// resolveMany löst Dateien auf, die sich nur gemeinsam verstehen lassen (mehrteilig, mehrere Fassungen). rest ist
// einzeln aufzulösen.
func (r *run) resolveMany(list []Entry, parent *folder, ctype string) (items []*store.Item, rest []Entry) {
	mixed := false
	switch ctype {
	case "musicvideos":
		items, rest = r.group(list, parent, ctype, dto.BaseItemKindMusicVideo, true, false)
	case "homevideos", "photos":
		items, rest = r.group(list, parent, ctype, dto.BaseItemKindVideo, false, false)
	case "":
		if parent.find(dto.BaseItemKindSeries) == nil {
			items, rest = r.group(list, parent, ctype, dto.BaseItemKindMovie, false, true)
		}
	case "movies":
		items, rest = r.group(list, parent, ctype, dto.BaseItemKindMovie, true, true)
	case "tvshows":
		items, rest = r.group(list, parent, ctype, dto.BaseItemKindEpisode, true, true)
	case "books":
		items, rest, mixed = r.audioBooks(list, true)
		for _, it := range items {
			it.IsInMixedFolder = mixed || parent.isTop()
		}
	}
	if len(items) == 0 {
		return nil, list
	}
	return items, rest
}

func (r *run) folder(a *args) *store.Item {
	if !a.IsDir {
		return nil
	}
	return newItem(dto.BaseItemKindFolder, a.Path)
}

func (a *args) has(name string) bool {
	return slices.ContainsFunc(a.children, func(e Entry) bool { return e.Name == name })
}

// list liest einen Unterordner, von dem die Entscheidung abhängt.
func (r *run) list(a *args, path string) []Entry {
	l := r.read(path)
	a.unsure = a.unsure || l.err != nil
	return l.entries
}

// ---- Videos ----

var sampleName = regexp.MustCompile(`(?i)(^|[^\pL\p{Nd}\p{Mn}\p{Pc}])sample($|[^\pL\p{Nd}\p{Mn}\p{Pc}])`)

var movieTypes = []string{"", "movies", "homevideos", "musicvideos", "tvshows", "photos"}

// movie erkennt einzelne Videos und Ordner, die genau einen Film enthalten.
func (r *run) movie(a *args) *store.Item {
	if !slices.Contains(movieTypes, a.ctype) {
		return nil
	}
	if a.IsDir {
		switch a.ctype {
		case "musicvideos":
			return r.movieFolder(a, dto.BaseItemKindMusicVideo, false)
		case "homevideos":
			return r.movieFolder(a, dto.BaseItemKindVideo, false)
		case "movies":
			return r.movieFolder(a, dto.BaseItemKindMovie, true)
		case "":
			if a.parent != nil && a.parent.find(dto.BaseItemKindSeries) == nil {
				return r.movieFolder(a, dto.BaseItemKindMovie, true)
			}
		}
		return nil
	}
	if a.parent == nil {
		return r.video(a, dto.BaseItemKindVideo, false)
	}
	var it *store.Item
	switch a.ctype {
	case "musicvideos":
		it = r.video(a, dto.BaseItemKindMusicVideo, false)
	case "movies":
		it = r.video(a, dto.BaseItemKindMovie, true)
	case "homevideos", "photos":
		it = r.video(a, dto.BaseItemKindVideo, false)
	case "":
		if a.parent.find(dto.BaseItemKindSeries) == nil {
			it = r.video(a, dto.BaseItemKindVideo, false)
		}
	}
	if it == nil || it.ExtraType != nil {
		return nil
	}
	it.IsInMixedFolder = true
	return it
}

func (r *run) movieFolder(a *args, kind store.Kind, parseName bool) *store.Item {
	var sub []Entry
	for _, c := range a.children {
		disc := dto.VideoType("")
		if c.IsDir {
			if _, extras := r.names.ExtraFolderType(c.Name); extras {
				continue
			}
			if disc = r.discFolder(a, c); disc == "" {
				sub = append(sub, c)
			}
		} else if isDvdFile(c.Name) {
			disc = dto.VideoTypeDvd
		}
		if disc != "" {
			return r.disc(a.Path, kind, disc)
		}
	}
	items, _ := r.group(a.children, a.parent, a.ctype, kind, true, parseName)
	switch {
	case len(items) == 1 && a.ctype != "homevideos":
		if len(sub) > 0 {
			return nil
		}
		it := items[0]
		it.IsInMixedFolder = false
		if a.ctype == "movies" || a.ctype == "" {
			it.Name = naming.Base(containing(it))
		}
		return it
	case len(items) == 0 && len(sub) > 0:
		return r.multiDisc(a, sub, kind)
	}
	return nil
}

func (r *run) disc(path string, kind store.Kind, t dto.VideoType) *store.Item {
	it := newItem(kind, path)
	it.Data.VideoType = t
	it.Data.Video3DFormat = format3D[r.names.Format3D(path)]
	return it
}

// multiDisc erkennt einen Film, dessen Discs in eigenen Ordnern liegen („Film cd1“, „Film cd2“).
func (r *run) multiDisc(a *args, sub []Entry, kind store.Kind) *store.Item {
	var found dto.VideoType
	var folders []naming.Entry
	for _, s := range sub {
		var t dto.VideoType
		for _, c := range r.list(a, s.Path) {
			if c.IsDir {
				if d := r.discFolder(a, c); t == "" || d == dto.VideoTypeDvd {
					t = d
				}
			} else if t == "" && isDvdFile(c.Name) {
				t = dto.VideoTypeDvd
			}
		}
		if t == "" {
			continue
		}
		if found != "" && found != t {
			return nil
		}
		found = t
		folders = append(folders, naming.Entry{Path: s.Path, IsDir: true})
	}
	stacks := r.names.Stacks(folders)
	if len(stacks) != 1 {
		return nil
	}
	naming.SortBy(folders, false, func(e naming.Entry) string { return e.Path })
	it := newItem(kind, folders[0].Path)
	it.Name, it.Data.VideoType = stacks[0].Name, found
	for _, f := range folders[1:] {
		it.Data.AdditionalParts = append(it.Data.AdditionalParts, f.Path)
	}
	return it
}

// group fasst die Videos einer Liste zu Einträgen zusammen (MovieResolver.ResolveVideos).
func (r *run) group(list []Entry, parent *folder, ctype string, kind store.Kind, versions, parseName bool) (items []*store.Item, rest []Entry) {
	if ctype == "" && slices.ContainsFunc(list, func(e Entry) bool {
		return strings.EqualFold(e.Name, "tvshow.nfo") || strings.EqualFold(e.Name, "season.nfo")
	}) {
		return nil, nil
	}
	root := parent.item.Path
	var files []Entry
	var infos []*naming.VideoFile
	for _, e := range list {
		if e.IsDir {
			rest = append(rest, e)
		} else if !sampleName.MatchString(e.Name) {
			files = append(files, e)
			if f := r.names.ResolveVideo(e.Path, false, parseName, root); f != nil {
				infos = append(infos, f)
			}
		}
	}
	videos := r.names.GroupVideos(infos, versions, parseName, root, ctype, r.Secondary)
	used := map[string]bool{}
	use := func(files []*naming.VideoFile) {
		for _, f := range files {
			used[strings.ToLower(f.Path)] = true
		}
	}
	for _, v := range videos {
		if v.ExtraType != "" {
			continue // Extras sucht ihr Besitzer selbst
		}
		use(v.Files)
		first := v.Files[0]
		it := newItem(kind, first.Path)
		it.IsInMixedFolder = len(videos) > 1 || parent.isTop()
		it.ProductionYear, it.Name = v.Year, v.Name
		if !parseName {
			it.Name = first.Name
		}
		for _, f := range v.Files[1:] {
			it.Data.AdditionalParts = append(it.Data.AdditionalParts, f.Path)
		}
		for _, alt := range v.Alternate {
			use(alt.Files)
			it.Data.LocalAlternateVersions = append(it.Data.LocalAlternateVersions, alt.Files[0].Path)
		}
		r.setVideo(it, first)
		items = append(items, it)
	}
	for _, f := range files {
		if !used[strings.ToLower(f.Path)] {
			rest = append(rest, f)
		}
	}
	return items, rest
}

// video löst eine Videodatei oder einen Disc-Ordner auf (BaseVideoResolver.ResolveVideo).
func (r *run) video(a *args, kind store.Kind, parseName bool) *store.Item {
	dvd := false
	for _, c := range a.children {
		if c.IsDir {
			if t := r.discFolder(a, c); t != "" {
				return r.disc(a.Path, kind, t)
			}
		} else if dvd = isDvdFile(c.Name); dvd {
			break
		}
	}
	if a.IsDir && !dvd {
		return nil
	}
	f := r.names.ResolveVideo(a.Path, a.IsDir, parseName, "")
	if f == nil || !f.IsStub && !r.names.IsVideoFile(a.Path) {
		return nil
	}
	it := newItem(kind, a.Path)
	it.Name, it.ProductionYear = f.Name, f.Year
	if f.Extra != nil {
		it.ExtraType = dto.P(f.Extra.Type)
	}
	r.setVideo(it, f)
	if dvd {
		it.Data.VideoType = dto.VideoTypeDvd
	}
	return it
}

var format3D = map[string]dto.Video3DFormat{
	"fsbs": dto.Video3DFormatFullSideBySide, "ftab": dto.Video3DFormatFullTopAndBottom,
	"hsbs": dto.Video3DFormatHalfSideBySide, "sbs": dto.Video3DFormatHalfSideBySide, "sbs3d": dto.Video3DFormatHalfSideBySide,
	"htab": dto.Video3DFormatHalfTopAndBottom, "tab": dto.Video3DFormatHalfTopAndBottom, "mvc": dto.Video3DFormatMVC,
}

func (r *run) setVideo(it *store.Item, f *naming.VideoFile) {
	d := &it.Data
	switch strings.ToLower(naming.Ext(it.Path)) {
	case ".iso", ".img":
		d.VideoType = dto.VideoTypeIso
	case ".strm":
		d.IsShortcut = true
	}
	if d.IsPlaceHolder = f.IsStub; f.IsStub {
		switch strings.ToLower(f.StubType) {
		case "dvd":
			d.VideoType = dto.VideoTypeDvd
		case "bluray":
			d.VideoType = dto.VideoTypeBluRay
		}
	}
	if d.VideoType == dto.VideoTypeIso {
		if indexASCII(it.Path, "dvd") >= 0 {
			d.IsoType = dto.IsoTypeDvd
		} else if indexASCII(it.Path, "bluray") >= 0 {
			d.IsoType = dto.IsoTypeBluRay
		}
	}
	d.Video3DFormat = format3D[f.Format3D]
}

func isDvdFile(name string) bool { return strings.EqualFold(name, "video_ts.ifo") }

// discFolder erkennt den Inhalt einer DVD oder Blu-ray, sonst leer.
func (r *run) discFolder(a *args, e Entry) dto.VideoType {
	switch strings.ToLower(e.Name) {
	case "bdmv":
		return dto.VideoTypeBluRay
	case "video_ts":
		if slices.ContainsFunc(r.list(a, e.Path), func(c Entry) bool { return !c.IsDir && strings.EqualFold(naming.Ext(c.Path), ".vob") }) {
			return dto.VideoTypeDvd
		}
	}
	return ""
}

// ---- Serien ----

func (r *run) episode(a *args) *store.Item {
	if a.parent == nil || a.ctype != "tvshows" && a.parent.find(dto.BaseItemKindSeason, dto.BaseItemKindSeries) == nil {
		return nil
	}
	it := r.video(a, dto.BaseItemKindEpisode, false)
	if it == nil || it.ExtraType != nil {
		return nil
	}
	return it
}

func (r *run) season(a *args) *store.Item {
	if !a.IsDir || a.parent == nil || a.parent.item.Kind != dto.BaseItemKindSeries {
		return nil
	}
	n := naming.ParseSeason(a.Path, a.parent.item.Path, true, true)
	if n == nil {
		e := r.names.ResolveEpisode(`\\test\`+a.Name, true, naming.EpisodeFilter{})
		if e != nil && e.Episode != nil && e.Season != nil || !r.containsVideo(a, a.Path, a.Link || a.parent.linked, map[FileID]bool{a.ID: true}) {
			return nil
		}
	}
	it := newItem(dto.BaseItemKindSeason, a.Path)
	if it.IndexNumber = n; n != nil {
		it.Name = r.seasonName(n, r.opts)
	}
	return it
}

// containsVideo sucht in allen Unterordnern. Wie im Original zählen nur klein geschriebene Endungen.
func (r *run) containsVideo(a *args, dir string, linked bool, seen map[FileID]bool) bool {
	for _, e := range r.list(a, dir) {
		if !e.IsDir {
			if ext := naming.Ext(e.Path); r.names.IsVideoFile(e.Path) && ext == strings.ToLower(ext) {
				return true
			}
			continue
		}
		linked := linked || e.Link
		if linked && seen[e.ID] {
			continue
		}
		if seen[e.ID] = e.ID != (FileID{}); r.containsVideo(a, e.Path, linked, seen) {
			return true
		}
	}
	return false
}

func (r *run) series(a *args) *store.Item {
	if !a.IsDir || a.parent.find(dto.BaseItemKindSeries, dto.BaseItemKindSeason) != nil {
		return nil
	}
	switch a.ctype {
	case "tvshows":
		if r.override(a.Path, false) == "tvshows" {
			return nil // ein Ordner voller Serien
		}
	case "":
		if !a.has("tvshow.nfo") && !r.isSeriesFolder(a) {
			return nil
		}
	default:
		return nil
	}
	s := r.names.ResolveSeries(a.Path)
	it := newItem(dto.BaseItemKindSeries, a.Path)
	it.Name = s.Name
	if a.ctype == "tvshows" {
		it.ProductionYear = s.Year
	}
	return it
}

func (r *run) isSeriesFolder(a *args) bool {
	yes, no := true, false
	for _, c := range a.children {
		if c.IsDir {
			if naming.ParseSeason(c.Path, a.Path, false, false) != nil {
				return true
			}
		} else if r.names.IsVideoFile(a.Path) { // das Original prüft hier den Ordner statt der Datei, also fast nie erfüllt
			e := r.names.ResolveEpisode(c.Path, false, naming.EpisodeFilter{Named: &yes, Optimistic: &no, Quick: true})
			if e != nil && e.Episode != nil {
				return true
			}
		}
	}
	return false
}

// ---- Musik ----

func (r *run) album(a *args) *store.Item {
	if !a.IsDir || a.ctype != "music" || a.parent.find(dto.BaseItemKindMusicAlbum) != nil || !r.containsMusic(a, a.children, true) {
		return nil
	}
	return newItem(dto.BaseItemKindMusicAlbum, a.Path)
}

// containsMusic: Musik liegt im Ordner selbst oder nur in Ordnern wie „CD 1“.
func (r *run) containsMusic(a *args, list []Entry, subfolders bool) bool {
	if slices.ContainsFunc(list, func(e Entry) bool { return !e.IsDir && r.names.IsAudioFile(e.Path) }) {
		return true
	}
	if !subfolders {
		return false
	}
	discs := false
	for _, e := range list {
		if e.IsDir && r.containsMusic(a, r.list(a, e.Path), false) {
			if !r.names.IsMultiPartAlbum(e.Path) {
				return false
			}
			discs = true
		}
	}
	return discs
}

func (r *run) artist(a *args) *store.Item {
	if !a.IsDir || a.ctype != "music" || a.parent.find(dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicAlbum) != nil {
		return nil
	}
	isAlbum := func(e Entry) bool {
		return e.IsDir && (r.names.IsArtistSubfolder(e.Name) ||
			!r.names.IsMultiPartAlbum(e.Path) && r.containsMusic(a, r.list(a, e.Path), true))
	}
	if !a.has("artist.nfo") && !slices.ContainsFunc(a.children, isAlbum) {
		return nil
	}
	return newItem(dto.BaseItemKindMusicArtist, a.Path)
}

func (r *run) audio(a *args) *store.Item {
	if a.IsDir {
		if a.ctype != "books" {
			return nil
		}
		items, _, _ := r.audioBooks(a.children, false)
		if len(items) != 1 {
			return nil
		}
		items[0].Name = naming.Base(naming.Dir(items[0].Path))
		return items[0]
	}
	ext := strings.ToLower(naming.Ext(a.Path))
	if !r.names.IsAudioFile(a.Path) || ext == ".cue" || a.ctype == "" && r.names.IsVideoFile(a.Path) {
		return nil
	}
	kind := dto.BaseItemKindAudio
	if a.ctype != "" && a.ctype != "music" && a.parent != nil {
		if a.ctype != "books" {
			return nil
		}
		kind = dto.BaseItemKindAudioBook
	}
	it := newItem(kind, "")
	it.Data.IsShortcut = ext == ".strm"
	it.IsInMixedFolder = true
	return it
}

// audioBooks liefert Hörbücher aus genau einer Datei; mehrteilige kennt das Original noch nicht als einen Eintrag.
func (r *run) audioBooks(list []Entry, parseName bool) (items []*store.Item, rest []Entry, mixed bool) {
	var files []Entry
	var paths []string
	for _, e := range list {
		if e.IsDir {
			rest = append(rest, e)
		} else {
			files, paths = append(files, e), append(paths, e.Path)
		}
	}
	books := r.names.GroupAudioBooks(paths)
	used := map[string]bool{}
	for _, b := range books {
		for _, f := range slices.Concat(b.Files, b.Extras, b.Alternate) {
			used[f.Path] = true
		}
		if len(b.Files) != 1 || len(b.Extras) > 0 || len(b.Alternate) > 0 {
			continue
		}
		it := newItem(dto.BaseItemKindAudioBook, b.Files[0].Path)
		it.ProductionYear, it.Name = b.Year, b.Name
		if !parseName {
			it.Name = naming.Stem(it.Path)
		}
		items = append(items, it)
	}
	for _, f := range files {
		if !used[f.Path] {
			rest = append(rest, f)
		}
	}
	return items, rest, len(books) > 1
}

// ---- Bücher, Fotos, Listen ----

var bookExtensions = []string{".azw", ".azw3", ".cb7", ".cbr", ".cbt", ".cbz", ".epub", ".mobi", ".pdf"}

func isBook(path string) bool {
	return slices.Contains(bookExtensions, strings.ToLower(naming.Ext(path)))
}

func (r *run) book(a *args) *store.Item {
	if a.ctype != "books" {
		return nil
	}
	path, name, series := a.Path, naming.Stem(a.Path), naming.Base(naming.Dir(a.Path))
	if a.IsDir { // ein Ordner mit genau einem Buch
		name, series, path = a.Name, "", ""
		for _, c := range a.children {
			if !isBook(c.Path) {
				continue
			}
			if path != "" {
				return nil
			}
			path = c.Path
		}
	}
	if !isBook(path) {
		return nil
	}
	b := naming.ParseBook(name)
	it := newItem(dto.BaseItemKindBook, path)
	it.Name, it.IndexNumber, it.ParentIndexNumber, it.ProductionYear = b.Name, b.Index, b.Volume, b.Year
	if it.SeriesName = b.Series; b.Series == "" {
		it.SeriesName = series
	}
	it.IsInMixedFolder = !a.IsDir
	return it
}

var (
	imageExtensions = []string{".jpeg", ".jpg", ".png", ".dng", ".webp", ".gif", ".bmp", ".ico", ".astc", ".ktx", ".pkm",
		".wbmp", ".cr2", ".nef", ".arw", ".svg"}
	artworkNames = []string{"folder", "thumb", "landscape", "fanart", "backdrop", "poster", "cover", "logo", "default"}
)

func isPhoto(path string) bool {
	return slices.Contains(imageExtensions, strings.ToLower(naming.Ext(path))) &&
		!slices.ContainsFunc(artworkNames, func(n string) bool { return hasPrefixFold(naming.Stem(path), n) })
}

func (r *run) wantsPhotos(ctype string) bool {
	return ctype == "photos" || ctype == "homevideos" && r.opts.EnablePhotos
}

// ownedByVideo: „Urlaub.jpg“ und „Urlaub-poster.jpg“ gehören zu „Urlaub.mkv“.
func ownedByVideo(stems []string, image string) bool {
	image = strings.ToLower(image)
	return slices.ContainsFunc(stems, func(s string) bool { return strings.HasPrefix(image, s) })
}

func (r *run) photo(a *args) *store.Item {
	if a.IsDir || !r.wantsPhotos(a.ctype) || !isPhoto(a.Path) {
		return nil
	}
	if l := r.read(naming.Dir(a.Path)); l.err == nil && ownedByVideo(l.videos(), naming.Stem(a.Path)) {
		return nil
	}
	return newItem(dto.BaseItemKindPhoto, a.Path)
}

func (r *run) photoAlbum(a *args) *store.Item {
	if !a.IsDir || !r.wantsPhotos(a.ctype) {
		return nil
	}
	var stems []string
	for _, c := range a.children {
		if r.names.IsVideoFile(c.Path) {
			stems = append(stems, strings.ToLower(naming.Stem(c.Path)))
		}
	}
	if !slices.ContainsFunc(a.children, func(c Entry) bool { return !c.IsDir && isPhoto(c.Path) && !ownedByVideo(stems, c.Name) }) {
		return nil
	}
	return newItem(dto.BaseItemKindPhotoAlbum, a.Path)
}

func (r *run) boxSet(a *args) *store.Item {
	if !a.IsDir || indexASCII(a.Name, "[boxset]") < 0 && !a.has("collection.xml") {
		return nil
	}
	it := newItem(dto.BaseItemKindBoxSet, a.Path)
	it.Name = without(a.Name, "[boxset]")
	return it
}

func (r *run) playlist(a *args) *store.Item {
	name := a.Name
	if a.IsDir {
		if indexASCII(name, "[playlist]") >= 0 {
			name = without(name, "[playlist]")
		} else if a.parent != nil && a.parent.item.Kind == dto.BaseItemKindPlaylistsFolder {
			// Hier ist jeder Ordner eine Wiedergabeliste, auch wenn ihre playlist.xml fehlt.
		} else if !slices.ContainsFunc(r.read(a.Path).entries, func(e Entry) bool { return !e.IsDir && hasSuffixFold(e.Name, "playlist.xml") }) {
			return nil
		}
	} else {
		if a.ctype != "" && a.ctype != "music" {
			return nil
		}
		switch strings.ToLower(naming.Ext(name)) {
		case ".m3u", ".m3u8", ".pls", ".wpl", ".zpl":
		default:
			return nil
		}
		name = naming.Stem(name)
	}
	it := newItem(dto.BaseItemKindPlaylist, a.Path)
	it.Name, it.Data.OpenAccess = name, true
	if !a.IsDir {
		it.IsInMixedFolder = true
		it.MediaType, it.Data.PlaylistMediaType = dto.MediaTypeAudio, string(dto.MediaTypeAudio)
	}
	return it
}

func without(s, tag string) string {
	for i := indexASCII(s, tag); i >= 0; i = indexASCII(s, tag) {
		s = s[:i] + s[i+len(tag):]
	}
	return strings.TrimSpace(s)
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}
