// Package resolve macht aus den Ordnern einer Bibliothek Einträge: Filme, Serien, Staffeln, Folgen, Alben, Bücher,
// Fotos usw. samt Extras und Fassungen. Es ist der Port der Resolver des Originals und kennt keine Datenbank; der
// Scanner vergleicht das Ergebnis mit dem Bestand.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Node ist ein Eintrag mit allem, was zu ihm gehört.
type Node struct {
	Item     *store.Item
	Children []*Node // bei Ordnern, Serien, Staffeln, Alben, Künstlern
	Extras   []*Node // Trailer, Themenmusik usw.; OwnerID zeigt auf Item
	Versions []*Node // andere Fassungen; PrimaryVersionID und OwnerID zeigen auf Item
	Parts    []*Node // weitere Teile eines mehrteiligen Videos; OwnerID zeigt auf Item

	// FileName ist bei Extras der Name aus der Datei; Item.Name kann stattdessen „Trailer 2“ lauten.
	FileName string

	// Touched ist die jüngste Änderung am Ordner des Eintrags: etwas kam hinzu oder verschwand, oder eine Datei, die kein
	// Medium ist (NFO, Bild, Untertitel), wurde geschrieben. Ist sie älter als der letzte Scan, sind die Metadaten aktuell.
	Touched time.Time

	// Unreadable steht nur am obersten Knoten: Pfade, deren Inhalt gerade nicht feststellbar ist (keine Rechte, Fehler
	// der Platte, Verknüpfung ins Leere). Was dort oder darunter liegt, fehlt im Baum und darf nicht gelöscht werden.
	Unreadable []string
}

// Within meldet, ob path einer der Pfade ist oder darunter liegt, z. B. in Node.Unreadable.
func Within(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(r string) bool {
		rest, ok := strings.CutPrefix(path, strings.TrimRight(r, "/"))
		return ok && (rest == "" || rest[0] == '/')
	})
}

var (
	// ErrEmpty meldet einen leeren Bibliotheksordner. Meist ist nur die Platte nicht eingehängt, darum ist es ein Fehler.
	ErrEmpty = errors.New("Bibliotheksordner ist leer oder nicht eingehängt")
	// ErrIgnored meldet, dass die Regeln schon den Bibliotheksordner selbst ausblenden.
	ErrIgnored = errors.New("Bibliotheksordner wird von den Ausschlussregeln übergangen")
)

// Resolver löst Bibliotheken auf. Der Nullwert ist brauchbar; Felder nach dem ersten Aufruf nicht mehr ändern.
type Resolver struct {
	// NewID bildet die ID aus Pfad und Art; nil = MD5 über Typname und Pfad wie im Original.
	NewID func(key string, kind store.Kind) dto.ID
	// FS ist die Sicht auf die Platten; nil = Betriebssystem.
	FS FS
	// Text liefert Texte in der Sprache des Servers (NameSeasonNumber, NameExtraTrailer …); nil = englisch.
	Text func(key string) string
	// ContentTypes ordnet einzelnen Ordnern eine andere Art zu als der Bibliothek (ServerConfiguration.ContentTypes).
	ContentTypes []dto.NameValuePair
	// DataPath ist der Datenordner des Servers. Sammlungen darunter haben keine Kinder, sie stehen in collection.xml.
	DataPath string
	// DateAddedIsScan setzt „Hinzugefügt am“ auf den Scan statt auf das Datum der Datei (UseFileCreationTimeForDateAdded aus).
	DateAddedIsScan bool
	// Secondary meldet Dateien, die bisher nur weitere Fassung eines Videos sind; nil = keine.
	Secondary func(path string) bool
	// Parallel begrenzt gleichzeitig gelesene Ordner; 0 = Vorgabe.
	Parallel int
	Log      *slog.Logger
}

// Resolve löst einen Bibliotheksordner vollständig auf. collectionType steht klein (movies, tvshows, music,
// homevideos, musicvideos, books, boxsets), leer = gemischt. Ein Fehler heißt: Bestand unverändert lassen.
func (r *Resolver) Resolve(ctx context.Context, root, collectionType string, opts *dto.LibraryOptions) (*Node, error) {
	return r.resolveAll(ctx, root, nil, collectionType, opts)
}

// ResolvePlaylists löst den Ordner der Wiedergabelisten (PlaylistsFolder) auf: Jeder Ordner darin ist eine.
func (r *Resolver) ResolvePlaylists(ctx context.Context, folder *store.Item) (*Node, error) {
	return r.resolveAll(ctx, folder.Path, folder, "playlists", nil)
}

func (r *Resolver) resolveAll(ctx context.Context, root string, as *store.Item, collectionType string, opts *dto.LibraryOptions) (_ *Node, err error) {
	defer rescue.Error(r.Log, "Einlesen von "+root, &err)
	run := r.start(ctx, collectionType, opts)
	top, list, err := run.top(root)
	if err != nil {
		return nil, err
	}
	if as != nil {
		top.item = as
	}
	n := &Node{Item: top.item, Children: run.children(top, list), Touched: run.touched(top.item.Path)}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n.Unreadable = run.unreadablePaths()
	return n, nil
}

// folder ist ein Ordner auf dem Weg von der Bibliothek zum Eintrag.
type folder struct {
	item   *store.Item
	parent *folder // nil beim Ordner der Bibliothek
	dir    FileID
	linked bool // über eine Verknüpfung unterhalb der Bibliothek erreicht
}

func (f *folder) isTop() bool { return f != nil && f.parent == nil }

// find liefert den nächsten Ordner der Arten, angefangen bei f selbst.
func (f *folder) find(kinds ...store.Kind) *store.Item {
	for ; f != nil; f = f.parent {
		if f.item.Is(kinds...) {
			return f.item
		}
	}
	return nil
}

// run ist ein einzelner Durchlauf: Jeder Ordner wird nur einmal gelesen.
type run struct {
	*Resolver
	ctx    context.Context
	names  *naming.Options
	opts   *dto.LibraryOptions
	fs     FS
	log    *slog.Logger
	ctype  string // Art der Bibliothek, leer = gemischt
	now    dto.Time
	ignore ignoreFiles
	dirs   sync.Map // Pfad → func() *listing
	slots  chan struct{}

	mu         sync.Mutex
	unreadable map[string]bool
}

func (r *Resolver) start(ctx context.Context, collectionType string, opts *dto.LibraryOptions) *run {
	if collectionType == "mixed" {
		collectionType = ""
	}
	if opts == nil {
		opts = &dto.LibraryOptions{}
		opts.SetDefaults()
	}
	n := r.Parallel
	if n <= 0 {
		n = max(4, min(runtime.NumCPU(), 16))
	}
	run := &run{Resolver: r, ctx: ctx, names: naming.Default(), opts: opts, fs: r.FS, log: r.Log, ctype: collectionType,
		now: dto.Now(), slots: make(chan struct{}, n), unreadable: map[string]bool{}}
	if run.fs == nil {
		run.fs = Disk{}
	}
	if run.log == nil {
		run.log = slog.Default()
	}
	run.ignore.fs = run.fs
	return run
}

// top liest den Ordner der Bibliothek.
func (r *run) top(root string) (*folder, []Entry, error) {
	if len(root) > 1 {
		root = strings.TrimRight(root, "/")
	}
	e, err := r.fs.Stat(root)
	if err == nil && !e.IsDir {
		err = &fs.PathError{Op: "readdir", Path: root, Err: errors.New("kein Ordner")}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("Bibliotheksordner nicht lesbar: %w", err)
	}
	if r.ignored(e, nil) {
		return nil, nil, fmt.Errorf("%s: %w", root, ErrIgnored)
	}
	l := r.read(root)
	switch {
	case l.err != nil:
		return nil, nil, fmt.Errorf("Bibliotheksordner nicht lesbar: %w", l.err)
	case len(l.entries) == 0:
		return nil, nil, fmt.Errorf("%s: %w", root, ErrEmpty)
	}
	it := newItem(dto.BaseItemKindFolder, root)
	r.describe(it, e, e, nil)
	it.TopParentID = it.ID
	return &folder{item: it, dir: e.ID}, l.entries, nil
}

// ---- Lesen ----

type listing struct {
	entries []Entry
	index   map[string]int
	err     error

	sidecars func() *sidecars // Untertitel usw., erst bei Bedarf geordnet
	touched  func() time.Time
	videos   func() []string // Namen der Videos ohne Endung, klein
}

// read liest einen Ordner; Fehler werden gemeldet, damit dort nichts gelöscht wird.
func (r *run) read(path string) *listing {
	load, ok := r.dirs.Load(path)
	if !ok {
		load, _ = r.dirs.LoadOrStore(path, sync.OnceValue(func() *listing {
			l := &listing{}
			if l.err = r.ctx.Err(); l.err != nil {
				return l
			}
			if l.entries, l.err = r.fs.ReadDir(path); l.err != nil {
				r.miss(path, l.err)
				return l
			}
			l.index = make(map[string]int, len(l.entries))
			for i, e := range l.entries {
				l.index[e.Path] = i
			}
			l.sidecars = sync.OnceValue(func() *sidecars { return r.newSidecars(l) })
			l.touched = sync.OnceValue(func() (t time.Time) {
				if e, err := r.fs.Stat(path); err == nil {
					t = e.Modified
				}
				for _, e := range l.entries {
					if !e.IsDir && e.Modified.After(t) && !r.names.IsVideoFile(e.Path) && !r.names.IsAudioFile(e.Path) {
						t = e.Modified
					}
				}
				return t
			})
			l.videos = sync.OnceValue(func() (stems []string) {
				for _, e := range l.entries {
					if !e.IsDir && r.names.IsVideoFile(e.Path) {
						stems = append(stems, strings.ToLower(naming.Stem(e.Path)))
					}
				}
				return stems
			})
			return l
		}))
	}
	return load.(func() *listing)()
}

func (r *run) touched(dir string) time.Time {
	if l := r.read(dir); l.err == nil {
		return l.touched()
	}
	return time.Time{}
}

// entry sucht einen Pfad im Inhalt seines Ordners.
func (r *run) entry(path string) (Entry, bool) {
	l := r.read(naming.Dir(path))
	if i, ok := l.index[path]; ok {
		return l.entries[i], true
	}
	return Entry{}, false
}

func (r *run) miss(path string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.unreadable[path] {
		r.unreadable[path] = true
		r.log.Warn("nicht lesbar, Einträge darunter bleiben unverändert", "pfad", path, "fehler", err)
	}
}

func (r *run) unreadablePaths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for p := range r.unreadable {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// ignored fasst CoreResolutionIgnoreRule und DotIgnoreIgnoreRule zusammen.
func (r *run) ignored(e Entry, parent *folder) bool {
	if IgnoredByName(e.Path) {
		return true
	}
	if parent != nil {
		if e.IsDir {
			if _, extras := r.names.ExtraFolderType(e.Name); extras && !parent.isTop() {
				return true
			}
		} else if naming.Stem(e.Name) == "theme" && r.names.IsAudioFile(e.Name) {
			return true
		}
	}
	return r.dotIgnored(e)
}

func (r *run) dotIgnored(e Entry) bool {
	dir := e.Path
	if !e.IsDir {
		dir = naming.Dir(e.Path)
	}
	rules, err := r.ignore.find(dir)
	if err != nil {
		r.miss(dir, fmt.Errorf(".ignore: %w", err))
		return true
	}
	return rules != nil && rules.ignores(e.Path, e.IsDir)
}

func (r *run) visible(entries []Entry, parent *folder) []Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return r.ignored(e, parent) })
}

// each verteilt Arbeit auf freie Plätze; ist keiner frei, erledigt sie der Aufrufer selbst.
func (r *run) each(n int, do func(int)) {
	var wg sync.WaitGroup
	for i := range n {
		if r.ctx.Err() != nil {
			break
		}
		select {
		case r.slots <- struct{}{}:
			wg.Go(func() {
				defer func() { <-r.slots }()
				do(i)
			})
		default:
			do(i)
		}
	}
	wg.Wait()
}

// ---- Baum ----

// children löst den Inhalt eines Ordners auf (LibraryManager.ResolvePaths) und steigt in Unterordner hinab.
func (r *run) children(parent *folder, entries []Entry) []*Node {
	ctype := r.contentType(parent.item.Path)
	list := r.visible(entries, parent)
	items, rest := r.resolveMany(list, parent, ctype)
	nodes := make([]*Node, len(items)+len(rest))
	r.each(len(nodes), func(i int) {
		var err error
		defer func() {
			if err != nil { // was der Eintrag wäre, ist offen: Der ganze Ordner bleibt, wie er ist
				r.miss(parent.item.Path, err)
			}
		}()
		defer rescue.Error(r.log, "Einlesen von "+parent.item.Path, &err)
		if i < len(items) {
			if it := items[i]; r.finish(it, Entry{Path: it.Path}, parent) {
				nodes[i] = r.node(it, parent)
			}
		} else if it := r.resolve(args{Entry: rest[i-len(items)], parent: parent, ctype: ctype}); it != nil {
			nodes[i] = r.node(it, parent)
		}
	})
	return slices.DeleteFunc(nodes, func(n *Node) bool { return n == nil })
}

// node ergänzt einen Eintrag um alles, was an ihm hängt.
func (r *run) node(it *store.Item, parent *folder) *Node {
	n := r.shallow(it, parent)
	if !it.IsFolder || it.Is(dto.BaseItemKindPlaylist) || it.Is(dto.BaseItemKindBoxSet) && r.DataPath != "" && Within(it.Path, []string{r.DataPath}) {
		return n
	}
	if l := r.read(it.Path); l.err == nil {
		n.Children = r.children(r.enter(it, parent), l.entries)
	}
	return n
}

// shallow ist node ohne Kinder.
func (r *run) shallow(it *store.Item, parent *folder) *Node {
	n := &Node{Item: it, Touched: r.touched(containing(it))}
	if it.Kind == dto.BaseItemKindSeason && parent != nil { // season01-poster.jpg liegt bei der Serie
		if t := r.touched(parent.item.Path); t.After(n.Touched) {
			n.Touched = t
		}
	}
	r.enrich(it, parent)
	if it.IsVideo() {
		n.Versions = r.versions(it, parent)
		n.Parts = r.parts(it)
	}
	r.addExtras(n, parent)
	return n
}

func (r *run) enter(it *store.Item, parent *folder) *folder {
	e, _ := r.entry(it.Path)
	return &folder{item: it, parent: parent, dir: e.ID, linked: e.Link || parent.linked}
}

// contentType ist die Art, nach der der Inhalt eines Ordners aufgelöst wird.
func (r *run) contentType(path string) string {
	for _, inherit := range []bool{false, true} {
		if t := r.override(path, inherit); t != "" {
			return t
		}
	}
	return r.ctype
}

func (r *run) override(path string, inherit bool) string {
	for _, c := range r.ContentTypes {
		if c.Name != "" && (strings.EqualFold(strings.TrimRight(c.Name, "/"), path) || inherit && Within(path, []string{c.Name})) {
			return c.Value
		}
	}
	return ""
}

func newItem(kind store.Kind, path string) *store.Item {
	it := &store.Item{Kind: kind, Path: path, MediaType: dto.MediaTypeUnknown}
	switch {
	case it.IsVideo():
		it.MediaType = dto.MediaTypeVideo
		it.Data.VideoType = dto.VideoTypeVideoFile
		it.Data.AdditionalParts, it.Data.LocalAlternateVersions = []string{}, []string{}
		it.Data.SubtitleFiles, it.Data.AudioFiles = []string{}, []string{}
	case it.IsAudio():
		it.MediaType = dto.MediaTypeAudio
		it.Data.LyricFiles = []string{}
	case kind == dto.BaseItemKindPhoto:
		it.MediaType = dto.MediaTypePhoto
	case kind == dto.BaseItemKindBook:
		it.MediaType = dto.MediaTypeBook
	default:
		it.IsFolder = true
	}
	return it
}

// finish setzt, was jeder Eintrag hat (ResolverHelper.SetInitialItemValues). from ist das, woraus er entstand; false,
// wenn seine Datei nicht lesbar ist.
func (r *run) finish(it *store.Item, from Entry, parent *folder) bool {
	own, ok := from, from.Name != ""
	if !ok || it.Path != from.Path {
		if own, ok = r.entry(it.Path); !ok {
			own.Err = fs.ErrNotExist
		}
	}
	if own.Err != nil {
		r.miss(it.Path, own.Err)
		return false
	}
	if from.Name == "" {
		from = own
	}
	r.describe(it, from, own, parent)
	return true
}

func (r *run) describe(it *store.Item, from, own Entry, parent *folder) {
	it.ID = r.newID(it.Path, it.Kind)
	if parent != nil {
		it.ParentID, it.TopParentID = parent.item.ID, parent.item.TopParentID
	}
	if it.Name == "" {
		if it.Name = from.Name; !from.IsDir {
			it.Name = naming.Stem(from.Name)
		}
	}
	it.IsLocked = indexASCII(it.Path, "[dontfetchmeta]") >= 0 || parent != nil && parent.item.IsLocked
	it.DateCreated = r.now
	if !own.IsDir { // das Original liest bei Ordnern keine Zeiten
		it.Size = dto.P(own.Size)
		it.DateModified = dto.At(own.Modified)
		if !r.DateAddedIsScan {
			it.DateCreated = dto.At(own.Created)
		}
	}
	switch it.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindMusicVideo:
		if it.IsInMixedFolder {
			setProviders(it, movieIDs, naming.Base(it.Path))
		} else {
			setProviders(it, movieIDs, naming.Base(containing(it)), naming.Base(it.Path))
		}
		setProviders(it, [][2]string{{"Imdb", "imdbid"}}, it.Path)
	case dto.BaseItemKindEpisode:
		setProviders(it, episodeIDs, naming.Stem(it.Path))
	case dto.BaseItemKindSeason:
		setProviders(it, seasonIDs, naming.Base(it.Path))
	case dto.BaseItemKindSeries:
		setProviders(it, seriesIDs, naming.Base(it.Path))
	case dto.BaseItemKindBoxSet:
		setProviders(it, boxSetIDs, naming.Base(it.Path))
	}
}

func (r *Resolver) newID(key string, kind store.Kind) dto.ID {
	if r.NewID != nil {
		return r.NewID(key, kind)
	}
	return dto.MD5ID(store.TypeName(kind) + key)
}

// containing ist der Ordner, in dem ein Eintrag wohnt; bei Ordnern und Disc-Ordnern er selbst.
func containing(it *store.Item) string {
	if it.IsFolder || len(it.Data.AdditionalParts) == 0 && isDisc(it) && !it.Data.IsPlaceHolder {
		return it.Path
	}
	return naming.Dir(it.Path)
}

func isDisc(it *store.Item) bool {
	return it.Data.VideoType == dto.VideoTypeDvd || it.Data.VideoType == dto.VideoTypeBluRay
}
