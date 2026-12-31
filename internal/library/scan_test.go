package library

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// bed ist ein Server mit eigener Mediathek in einem Wegwerf-Ordner.
type bed struct {
	*Service
	t     *testing.T
	media string
	clock time.Duration // so viel geht die Uhr des Scanners vor

	mu        sync.Mutex
	refreshed []string // Pfade, deren Metadaten geholt wurden
	added     []string
	updated   []string
	removed   []string
}

func newBed(t *testing.T, database []byte) *bed {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d, "data", "jellyfin.db")
	if err := errors.Join(os.MkdirAll(p.Data(), 0o755), os.MkdirAll(p.Libraries(), 0o755)); err != nil {
		t.Fatal(err)
	}
	if database != nil {
		if err := os.WriteFile(file, database, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x, err := db.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	pr := probe.New(probe.Config{FFmpegPath: "ffmpeg", FFprobePath: "ffprobe", DataPath: p.Data(), TrickplayPath: p.Trickplay(), InternalMetadataPath: c.Metadata(),
		TempPath: filepath.Join(d, "temp"), Log: log}, nil)
	ffmpeg, _ := exec.LookPath("ffmpeg")
	b := &bed{t: t, media: filepath.Join(d, "medien")}
	b.Service = New(Deps{Config: c, Store: store.New(x, store.Paths{Data: p.Data(), Metadata: p.Metadata()}), Bus: &event.Bus{}, Probe: pr, Log: log,
		Images: images.New(images.Config{CacheDir: filepath.Join(d, "cache", "images"), FFmpeg: ffmpeg, Logger: log})})
	b.scanner.now = func() time.Time { return time.Now().Add(b.clock) }
	b.scanner.refreshItem = func(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
		b.mu.Lock()
		b.refreshed = append(b.refreshed, cmp.Or(i.Path, i.Name))
		b.mu.Unlock()
		return b.Refresh(ctx, i, o)
	}
	event.On(b.Bus, func(e event.ItemsChanged) {
		b.mu.Lock()
		defer b.mu.Unlock()
		for to, l := range map[*[]string][]*store.Item{&b.added: e.Added, &b.updated: e.Updated, &b.removed: e.Removed} {
			for _, i := range l {
				*to = append(*to, cmp.Or(i.Path, i.Name))
			}
		}
	})
	t.Cleanup(func() {
		b.Close()
		pr.Close()
		x.Close()
	})
	return b
}

// quick ersetzt das Holen von Metadaten: Der Eintrag gilt danach als aktuell.
func (b *bed) quick() *bed {
	b.scanner.refreshItem = func(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
		b.mu.Lock()
		b.refreshed = append(b.refreshed, cmp.Or(i.Path, i.Name))
		b.mu.Unlock()
		if st, err := os.Stat(i.Path); err == nil {
			i.DateModified = dto.At(st.ModTime())
			if !st.IsDir() {
				i.Size = dto.P(st.Size())
			}
		}
		i.DateLastRefreshed, i.DateLastSaved = dto.Now(), dto.Now()
		if o.New || o.changedFile {
			return event.ReasonImport, b.Store.Save(ctx, i)
		}
		return event.ReasonNone, b.Store.Save(ctx, i)
	}
	return b
}

// file legt Mediendateien an; ihre Änderungszeit liegt in der Vergangenheit.
func (b *bed) file(paths ...string) *bed {
	b.t.Helper()
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range paths {
		p = filepath.Join(b.media, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(p), 0o644), os.Chtimes(p, old, old)); err != nil {
			b.t.Fatal(err)
		}
	}
	return b
}

func (b *bed) delete(paths ...string) {
	b.t.Helper()
	for _, p := range paths {
		if err := os.RemoveAll(filepath.Join(b.media, p)); err != nil {
			b.t.Fatal(err)
		}
	}
}

// library richtet eine Bibliothek über Ordnern der Mediathek ein.
func (b *bed) library(name string, typ dto.CollectionTypeOptions, dirs ...string) string {
	b.t.Helper()
	o := config.DefaultLibraryOptions()
	o.EnableRealtimeMonitor = true
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(b.media, d), 0o755); err != nil {
			b.t.Fatal(err)
		}
		o.PathInfos = append(o.PathInfos, dto.MediaPathInfo{Path: filepath.Join(b.media, d)})
	}
	dir, err := b.Config.AddLibrary(name, typ, o)
	if err != nil {
		b.t.Fatal(err)
	}
	return dir
}

func (b *bed) scan() {
	b.t.Helper()
	b.mu.Lock()
	b.refreshed, b.added, b.updated, b.removed = nil, nil, nil, nil
	b.mu.Unlock()
	if err := b.Scan(b.t.Context(), nil); err != nil {
		b.t.Fatal(err)
	}
}

// item sucht einen Eintrag nach seinem Pfad in der Mediathek.
func (b *bed) item(path string) *store.Item {
	b.t.Helper()
	l, err := b.Store.ByPath(b.t.Context(), filepath.Join(b.media, path), store.LoadAll)
	if err != nil {
		b.t.Fatal(err)
	}
	if len(l) == 0 {
		return nil
	}
	if len(l) > 1 {
		b.t.Fatalf("%s ist %d-mal da", path, len(l))
	}
	return l[0]
}

func (b *bed) must(path string) *store.Item {
	b.t.Helper()
	i := b.item(path)
	if i == nil {
		b.t.Fatalf("%s fehlt", path)
	}
	return i
}

func (b *bed) count(where string, args ...any) (n int) {
	b.t.Helper()
	if err := b.Store.DB.QueryRow(b.t.Context(), `SELECT COUNT(*) FROM `+where, args...).Scan(&n); err != nil {
		b.t.Fatal(where, err)
	}
	return n
}

// all liefert alle Einträge, auch Fassungen und Extras.
func (b *bed) all() (l []*store.Item) {
	b.t.Helper()
	r, err := b.Store.DB.Query(b.t.Context(), `SELECT "Id" FROM "BaseItems" WHERE "Id" <> ? ORDER BY "Path", "Id"`, store.PlaceholderID)
	if err != nil {
		b.t.Fatal(err)
	}
	defer r.Close()
	var ids []dto.ID
	for r.Next() {
		var id dto.ID
		if err := r.Scan(&id); err != nil {
			b.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if l, err = b.Store.Items(b.t.Context(), ids, store.LoadAll); err != nil {
		b.t.Fatal(err)
	}
	return l
}

func same[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if g, w := fmt.Sprintf("%v", got), fmt.Sprintf("%v", want); g != w {
		t.Errorf("%s: %s statt %s", what, g, w)
	}
}

// dump liest alle Tabellen; Zeitstempel und die eigene Merkliste bleiben außen vor.
func (b *bed) dump() map[string][]string {
	b.t.Helper()
	read := func(q string) (cols []string, rows [][]any) {
		r, err := b.Store.DB.Query(b.t.Context(), q)
		if err != nil {
			b.t.Fatal(q, err)
		}
		defer r.Close()
		cols, _ = r.Columns()
		for r.Next() {
			v := make([]any, len(cols))
			for n := range v {
				v[n] = new(any)
			}
			if err := r.Scan(v...); err != nil {
				b.t.Fatal(err)
			}
			rows = append(rows, v)
		}
		if err := r.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
			b.t.Fatal(err)
		}
		return cols, rows
	}
	m := map[string][]string{}
	_, tables := read(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'InstantSettings'`)
	for _, table := range tables {
		name := fmt.Sprint(*table[0].(*any))
		cols, rows := read(`SELECT * FROM "` + name + `"`)
		for _, r := range rows {
			var l []string
			for n, c := range cols {
				if !strings.HasPrefix(c, "Date") {
					l = append(l, fmt.Sprintf("%s=%v", c, *r[n].(*any)))
				}
			}
			m[name] = append(m[name], strings.Join(l, " | "))
		}
		slices.Sort(m[name])
	}
	return m
}

func sameDump(t *testing.T, before, after map[string][]string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(before)) {
		for _, r := range before[name] {
			if !slices.Contains(after[name], r) {
				t.Errorf("%s vorher: %s", name, r)
			}
		}
		for _, r := range after[name] {
			if !slices.Contains(before[name], r) {
				t.Errorf("%s danach: %s", name, r)
			}
		}
	}
}

// ---- Gegen die Datenbank eines echten Jellyfin 12.4 ----

// split liest /medien aus einem Wegwerf-Ordner und alles andere von der Platte.
type split struct{ resolve.Disk }

func (d split) at(p string) resolve.Disk {
	if strings.HasPrefix(p, "/medien") {
		return d.Disk
	}
	return resolve.Disk{}
}
func (d split) ReadDir(p string) ([]resolve.Entry, error)      { return d.at(p).ReadDir(p) }
func (d split) Stat(p string) (resolve.Entry, error)           { return d.at(p).Stat(p) }
func (d split) ReadFile(p string, limit int64) ([]byte, error) { return d.at(p).ReadFile(p, limit) }

var referenceLibraries = map[string]dto.CollectionTypeOptions{"Filme": "movies", "Serien": "tvshows", "Musik": "music", "Fotos": "homevideos"}

// referenceBed bildet den Referenzserver nach: seine Datenbank, seine Bibliotheken und Dateien gleicher Größe und Zeit ohne Inhalt.
func referenceBed(t *testing.T, empty bool) (*bed, []*store.Item) {
	t.Helper()
	data, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	b := newBed(t, data)
	ctx := t.Context()
	for _, q := range []string{
		`UPDATE "BaseItems" SET "Path" = replace("Path", '/config/', ?), "Data" = replace("Data", '"/config/', '"' || ?)`,
		`UPDATE "BaseItemImageInfos" SET "Path" = replace("Path", '/config/', ?) WHERE '' <> ?`,
	} {
		if _, err := b.Store.DB.Exec(ctx, q, b.Config.Program+"/", b.Config.Program+"/"); err != nil {
			t.Fatal(err)
		}
	}
	all := b.all()
	create := func(path string, size int64) {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(size), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Date(2026, 12, 30, 8, 26, 15, 0, time.UTC)
	var dirs []string
	for _, i := range all {
		if strings.HasPrefix(i.Path, "/medien/") {
			p := b.Config.Program + i.Path
			if i.IsFolder || i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason) {
				dirs = append(dirs, p)
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				dirs = append(dirs, filepath.Dir(p))
				create(p, *i.Size)
				if err := os.Chtimes(p, i.DateModified.Time, i.DateModified.Time); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, x := range i.Images {
			if strings.HasPrefix(x.Path, b.Config.Program) {
				if err := os.MkdirAll(filepath.Dir(x.Path), 0o755); err != nil {
					t.Fatal(err)
				}
				create(x.Path, 1)
				if err := os.Chtimes(x.Path, x.DateModified.Time, x.DateModified.Time); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, p := range []string{"Filme/Heat (1995)/Heat (1995).nfo", "Filme/Heat (1995)/Heat (1995).fr.srt", "Filme/Heat (1995)/poster.jpg", "Filme/Heat (1995)/fanart.jpg",
		"Musik/Testkünstler/Erstes Album (2001)/cover.jpg"} {
		p = filepath.Join(b.media, p)
		create(p, 5)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range dirs {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for name, typ := range referenceLibraries {
		dir := filepath.Join(b.Config.Paths.Libraries(), name)
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, string(typ)+".collection"), nil, 0o644),
			os.WriteFile(filepath.Join(dir, name+".mblink"), []byte("/medien/"+name), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	b.scanner.fs = split{resolve.Disk{Root: b.Config.Program}}
	if empty {
		ids := make([]dto.ID, len(all))
		for n, i := range all {
			ids[n] = i.ID
		}
		if _, err := b.Store.Delete(ctx, ids...); err != nil {
			t.Fatal(err)
		}
	}
	return b, all
}

// Das Wichtigste: Hat sich nichts geändert, ändert auch ein Scan nichts.
func TestScanUnchanged(t *testing.T) {
	t.Parallel()
	b, _ := referenceBed(t, false)
	if err := b.Store.CleanUnused(t.Context()); err != nil { // das täte auch das Original beim nächsten Scan
		t.Fatal(err)
	}
	// Aus alten Versionen stehen gerundete Größen in der Datenbank; auch das ist keine Änderung.
	if _, err := b.Store.DB.Exec(t.Context(), `UPDATE "BaseItems" SET "Size" = "Size" + 30 WHERE "Size" IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	before := b.dump()
	for range 2 {
		b.scan()
		sameDump(t, before, b.dump())
		if len(b.added)+len(b.removed)+len(b.updated)+len(b.refreshed) > 0 {
			t.Errorf("neu %v, entfernt %v, geändert %v, aufgefrischt %v", b.added, b.removed, b.updated, b.refreshed)
		}
	}
}

// Ein leerer Bestand ergibt dieselben Einträge wie beim Original.
func TestScanEmpty(t *testing.T) {
	t.Parallel()
	b, want := referenceBed(t, true)
	b.quick()
	compareReference(t, b, want, false)
}

// Dasselbe mit den echten Medien und echtem Auslesen, wenn sie eingehängt sind.
func TestScanMedia(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/medien/fertig"); err != nil {
		t.Skip("Medien des Referenzservers fehlen")
	}
	b, want := referenceBed(t, true)
	b.scanner.fs = nil
	compareReference(t, b, want, true)
	before := b.dump()
	b.scan() // die eigenen Einträge überstehen den nächsten Scan ebenso
	sameDump(t, before, b.dump())
}

// compareReference vergleicht nach einem Scan mit dem Bestand des Originals; ohne tags fehlen Angaben, die in den Musikdateien stehen.
func compareReference(t *testing.T, b *bed, want []*store.Item, tags bool) {
	t.Helper()
	ctx := t.Context()
	k := config.Clone(b.Config.Server())
	k.UICulture = "en-US" // Der Referenzserver hat die virtuelle Staffel vor der Spracheinstellung angelegt
	if err := b.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	b.scan()
	got := b.all()
	named := func(i *store.Item) bool { return nameFolders[i.Kind] != "" && byName(i) }
	number := func(n *int) string {
		if n == nil {
			return "-"
		}
		return fmt.Sprint(*n)
	}
	shape := func(i *store.Item) string {
		if i.IsAudio() && !tags {
			i.IndexNumber, i.ParentIndexNumber = nil, nil
		}
		l := []any{i.Kind, i.Path, i.ParentID, i.OwnerID, i.PrimaryVersionID, i.SeriesID, i.SeasonID, i.TopParentID, i.IsFolder, i.IsInMixedFolder, i.IsVirtualItem,
			dto.V(i.ExtraType), number(i.IndexNumber), number(i.ParentIndexNumber), i.MediaType, dto.V(i.Size), i.Data.PhysicalLocationsList, i.Data.PhysicalFolderIds,
			i.Data.CollectionType, i.Data.IsRoot, i.Data.AdditionalParts, i.Data.LocalAlternateVersions, i.Data.VideoType, dto.V(i.Data.IndexNumberEnd)}
		if i.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindCollectionFolder, dto.BaseItemKindFolder, dto.BaseItemKindPlaylistsFolder) {
			l = append(l, i.Name)
		}
		// Der Schlüssel einer Serie hängt an ihrer Kennung aus dem Netz; beim Ordner der Wiedergabelisten lässt das Original ihn leer.
		if !i.Is(dto.BaseItemKindSeries, dto.BaseItemKindPlaylistsFolder) && i.SeriesID.IsEmpty() {
			l = append(l, i.PresentationUniqueKey)
		}
		return fmt.Sprintf("%v", l)
	}
	have := map[dto.ID]*store.Item{}
	for _, i := range got {
		have[i.ID] = i
	}
	n := 0
	for _, w := range want {
		if named(w) {
			continue
		}
		n++
		g := have[w.ID]
		if g == nil {
			t.Errorf("%s fehlt: %s %s", w.Kind, w.Path, w.ID)
			continue
		}
		delete(have, w.ID)
		if w.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindCollectionFolder) { // die Reihenfolge ist im Original die des Dateisystems
			slices.Sort(g.Data.PhysicalLocationsList)
			slices.Sort(w.Data.PhysicalLocationsList)
		}
		if a, c := shape(g), shape(w); a != c {
			t.Errorf("Original %s\n hier     %s", c, a)
		}
	}
	if n < 40 {
		t.Errorf("nur %d Einträge verglichen", n)
	}
	for _, g := range have {
		if !named(g) {
			t.Errorf("zu viel: %s %s", g.Kind, g.Path)
		}
	}
	if b.count(`"LinkedChildren" WHERE "ChildType" = 2`) != 1 {
		t.Error("Verknüpfung der Fassungen fehlt")
	}
	l, err := b.Libraries(ctx)
	if err != nil || len(l) != 4 {
		t.Fatal(l, err)
	}
	for _, x := range l {
		if x.Item.Name != x.Name || x.Item.Data.CollectionType != string(referenceLibraries[x.Name]) {
			t.Errorf("%s: %s %s", x.Name, x.Item.Name, x.Item.Data.CollectionType)
		}
	}
}

// ---- Eigene Bibliotheken ----

func movies(from, to int) (l []string) {
	for n := from; n < to; n++ {
		l = append(l, fmt.Sprintf("Filme/Film %03d (2001)/Film %03d (2001).mkv", n, n))
	}
	return l
}

func movieBed(t *testing.T, n int) *bed {
	b := newBed(t, nil).quick().file(movies(0, n)...)
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	return b
}

const movieRows = `"BaseItems" WHERE "Type" = 'MediaBrowser.Controller.Entities.Movies.Movie'`

func TestScanChanges(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 20)
	same(t, "Filme", b.count(movieRows), 20)
	same(t, "aufgefrischt", len(b.refreshed), 22) // dazu Medien- und Bibliotheksordner
	b.scan()
	if len(b.refreshed)+len(b.added)+len(b.updated)+len(b.removed) > 0 {
		t.Error("ohne Änderung", b.refreshed, b.added, b.updated, b.removed)
	}

	first := b.must(movies(0, 1)[0])
	b.file("Filme/Neu (2020)/Neu (2020).mkv")
	b.delete("Filme/Film 003 (2001)")
	p := filepath.Join(b.media, movies(0, 1)[0])
	if err := errors.Join(os.WriteFile(p, []byte("jetzt ein anderer Inhalt"), 0o644)); err != nil {
		t.Fatal(err)
	}
	b.scan()
	same(t, "neu", b.added, []string{filepath.Join(b.media, "Filme/Neu (2020)/Neu (2020).mkv")})
	same(t, "entfernt", b.removed, []string{filepath.Join(b.media, movies(3, 4)[0])})
	if !slices.Contains(b.refreshed, p) || b.must(movies(0, 1)[0]).ID != first.ID {
		t.Error("geänderte Datei nicht aufgefrischt", b.refreshed)
	}
	same(t, "Filme", b.count(movieRows), 20)
}

func TestScanProgressAndCancel(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file(movies(0, 10)...)
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	last := 0.0
	if err := b.Scan(t.Context(), func(p float64) {
		if p < last || p > 100 {
			t.Errorf("Fortschritt springt von %v auf %v", last, p)
		}
		last = p
		if !b.Scanning() {
			t.Error("Scan nicht gemeldet")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if last != 100 || b.Scanning() {
		t.Error("Ende bei", last)
	}
	b.file(movies(10, 20)...)
	ctx, stop := context.WithCancel(t.Context())
	refresh := b.scanner.refreshItem
	b.scanner.refreshItem = func(c context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
		stop()
		return refresh(c, i, o)
	}
	if err := b.Scan(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Error("nicht abgebrochen", err)
	}
	b.quick()
	b.scan() // Der nächste Scan holt nach, was fehlte
	same(t, "offen", b.count(movieRows+` AND "DateLastRefreshed" IS NULL`), 0)
}

func TestScanMassDeletion(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 200)
	for _, p := range movies(0, 60) {
		b.delete(filepath.Dir(p))
	}
	b.scan()
	same(t, "nach dem ersten Scan", b.count(movieRows), 200)
	same(t, "Protokoll", b.count(`"ActivityLogs" WHERE "Type" = 'LibraryScanDeletionHeld'`), 1)
	b.scan()
	same(t, "zu früh", b.count(movieRows), 200)
	same(t, "Protokoll", b.count(`"ActivityLogs" WHERE "Type" = 'LibraryScanDeletionHeld'`), 1)

	// Zehn sind wieder da, eine einzelne Löschung geht sofort durch, der Rest nach einer Stunde.
	b.file(movies(0, 10)...)
	b.delete("Filme/Film 199 (2001)")
	b.scan()
	same(t, "einzelne", b.count(movieRows), 199)
	b.clock = 61 * time.Minute
	b.scan()
	same(t, "nach einer Stunde", b.count(movieRows), 149)
	same(t, "entfernt", len(b.removed), 50)
	f := b.must("Filme")
	if held, err := b.scanner.loadHeld(t.Context(), f.ID); err != nil || len(held) != 0 {
		t.Error("Merkliste", held, err)
	}
}

func TestIsMass(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		gone, total int
		want        bool
	}{{49, 49, false}, {50, 249, true}, {50, 250, false}, {2000, 9000, true}, {0, 0, false}} {
		if isMass(c.gone, c.total) != c.want {
			t.Error(c)
		}
	}
}

// Fehlt die ganze Platte oder ist sie leer, bleibt alles.
func TestScanMissingDisk(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 12)
	b.file("Serien/A/Season 1/A S01E01.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	dir := filepath.Join(b.media, "Filme")
	if err := os.Rename(dir, dir+"-weg"); err != nil {
		t.Fatal(err)
	}
	for _, empty := range []bool{false, true} {
		if empty {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			b.clock += 2 * time.Hour
			b.scan()
			same(t, "Filme", b.count(movieRows), 12)
		}
	}
	if b.item("Serien/A/Season 1/A S01E01.mkv") == nil {
		t.Error("die andere Bibliothek wurde nicht eingelesen")
	}
}

// Auch ein eingehängter Ordner innerhalb einer Bibliothek kann fehlen.
func TestScanEmptiedFolder(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Film (2001)/Film (2001).mkv")
	for n := range 15 {
		b.file(fmt.Sprintf("Filme/Platte 2/F%02d (2001)/F%02d (2001).mkv", n, n))
	}
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	same(t, "Filme", b.count(movieRows), 16)
	for n := range 15 {
		b.delete(fmt.Sprintf("Filme/Platte 2/F%02d (2001)", n))
	}
	b.scan()
	same(t, "Filme", b.count(movieRows), 16)
	b.clock = 2 * time.Hour
	b.scan()
	same(t, "eine Stunde später", b.count(movieRows), 1)
}

// failing meldet für einen Ordner Fehler (ValidateChildren_FailedEnumeration_DoesNotReconcileOrDeleteChildren); ohne err stürzt das Lesen ab.
type failing struct {
	resolve.Disk
	path string
	err  error
}

func (f failing) ReadDir(p string) ([]resolve.Entry, error) {
	if p == f.path {
		if f.err == nil {
			panic("Lesen abgestürzt")
		}
		return nil, &fs.PathError{Op: "readdir", Path: p, Err: f.err}
	}
	return f.Disk.ReadDir(p)
}

func TestScanUnreadable(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Serien/A/Season 1/A S01E01.mkv", "Serien/A/Season 1/A S01E02.mkv", "Serien/B/Season 1/B S01E01.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	before := b.dump()
	b.delete("Serien/A/Season 1/A S01E02.mkv")
	for _, dir := range []string{"Serien", "Serien/A", "Serien/A/Season 1"} {
		for _, err := range []error{fs.ErrPermission, errors.New("Ein-/Ausgabefehler"), nil} {
			b.scanner.fs = failing{path: filepath.Join(b.media, dir), err: err}
			b.clock += 2 * time.Hour
			b.scan()
			sameDump(t, before, b.dump())
		}
	}
	b.scanner.fs = nil
	b.scan()
	if b.item("Serien/A/Season 1/A S01E02.mkv") != nil {
		t.Error("gelöschte Folge noch da")
	}
}

func TestScanSeries(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Serien/Dark/Dark S01E01.mkv", "Serien/Dark/Dark S01E02.mkv", "Serien/Dark/Dark S02E01.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	ctx := t.Context()
	series := b.must("Serien/Dark")
	seasons := func() (r []string) {
		l, err := b.Store.SeriesItems(ctx, series.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range l {
			if i.Kind == dto.BaseItemKindSeason {
				r = append(r, fmt.Sprintf("%d %v %q", dto.V(i.IndexNumber), i.IsVirtualItem, strings.TrimPrefix(i.Path, b.media)))
			}
		}
		slices.Sort(r)
		return r
	}
	same(t, "Staffeln", seasons(), []string{`1 false ""`, `2 false ""`})
	e := b.must("Serien/Dark/Dark S02E01.mkv")
	if e.SeriesID != series.ID || e.SeasonID.IsEmpty() || e.SeasonName == "" || e.SeriesName != "Dark" || e.ParentID != series.ID {
		t.Errorf("Folge falsch zugeordnet: %+v", e)
	}

	// Bekommt eine Staffel einen eigenen Ordner, weicht die virtuelle.
	b.delete("Serien/Dark/Dark S02E01.mkv")
	b.file("Serien/Dark/Season 2/Dark S02E01.mkv")
	b.scan()
	same(t, "Staffeln", seasons(), []string{`1 false ""`, `2 false "/Serien/Dark/Season 2"`})
	if e := b.must("Serien/Dark/Season 2/Dark S02E01.mkv"); e.SeasonID != b.must("Serien/Dark/Season 2").ID {
		t.Error("Folge nicht in der neuen Staffel")
	}

	// Ohne Folgen verschwindet sie.
	b.delete("Serien/Dark/Dark S01E01.mkv", "Serien/Dark/Dark S01E02.mkv")
	b.scan()
	same(t, "Staffeln", seasons(), []string{`2 false "/Serien/Dark/Season 2"`})
	b.scan()
	if len(b.refreshed)+len(b.updated) > 0 {
		t.Error("ohne Änderung", b.refreshed, b.updated)
	}
}

func TestObsoleteEpisodes(t *testing.T) {
	t.Parallel()
	ep := func(name, path string, season, number int, ids map[string]string) *store.Item {
		e := &store.Item{ID: dto.MD5ID(name), Name: name, Kind: dto.BaseItemKindEpisode, Path: path, IsVirtualItem: path == "", ParentIndexNumber: &season, ProviderIDs: ids}
		if number > 0 {
			e.IndexNumber = &number
		}
		return e
	}
	double := ep("doppelt", "/a", 1, 2, nil)
	double.Data.IndexNumberEnd = dto.P(3)
	l := []*store.Item{double, ep("mit ID", "/b", 1, 9, map[string]string{"Tvdb": "7"}), ep("drei", "", 1, 3, nil), ep("vier", "", 1, 4, nil), ep("ohne", "", 1, 0, nil),
		ep("anders gezählt", "", 2, 1, map[string]string{"tvdb": "7"}), ep("zweite Staffel", "", 2, 3, nil)}
	var got []string
	for _, i := range obsoleteEpisodes(l) {
		got = append(got, i.Name)
	}
	same(t, "überholt", got, []string{"drei", "ohne", "anders gezählt"})
}

func TestScanVersions(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Up (2009)/Up (2009) - 1080p.mkv", "Filme/Up (2009)/Up (2009) - 720p.mkv", "Filme/Cars (2006)/Cars (2006).mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	ctx := t.Context()
	hd, sd := b.must("Filme/Up (2009)/Up (2009) - 1080p.mkv"), b.must("Filme/Up (2009)/Up (2009) - 720p.mkv")
	if sd.PrimaryVersionID != hd.ID || sd.OwnerID != hd.ID || sd.PresentationUniqueKey != hd.PresentationUniqueKey {
		t.Fatalf("Fassungen nicht verbunden: %v %v", sd.PrimaryVersionID, sd.PresentationUniqueKey)
	}
	box, err := b.CreateCollection(ctx, "Pixar", false, nil, hd.ID)
	if err != nil {
		t.Fatal(err)
	}
	u := store.NewUser("anna")
	if err := b.Store.AddUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.SaveUserData(ctx, hd, &store.UserData{UserID: u.ID, Played: true, PlayCount: 3}); err != nil {
		t.Fatal(err)
	}

	// Verschwindet die Hauptfassung, tritt die andere an ihre Stelle – auch in der Sammlung.
	b.delete("Filme/Up (2009)/Up (2009) - 1080p.mkv")
	b.scan()
	sd = b.must("Filme/Up (2009)/Up (2009) - 720p.mkv")
	if !sd.PrimaryVersionID.IsEmpty() || !sd.OwnerID.IsEmpty() || sd.PresentationUniqueKey != sd.ID.String() {
		t.Errorf("nicht nachgerückt: %v %v %v", sd.PrimaryVersionID, sd.OwnerID, sd.PresentationUniqueKey)
	}
	if box, err = b.Store.Item(ctx, box.ID); err != nil || len(box.Links) != 1 || box.Links[0].ItemID != sd.ID {
		t.Error("Sammlung", box.Links, err)
	}

	// Von Hand verbundene Fassungen lässt ein Scan in Ruhe.
	cars := b.must("Filme/Cars (2006)/Cars (2006).mkv")
	cars.PrimaryVersionID = sd.ID
	if err := errors.Join(b.Store.Save(ctx, cars), b.scanner.relink(ctx, sd.ID)); err != nil {
		t.Fatal(err)
	}
	b.file("Filme/Up (2009)/Up (2009) - 1080p.mkv")
	b.scan()
	hd, cars = b.must("Filme/Up (2009)/Up (2009) - 1080p.mkv"), b.must("Filme/Cars (2006)/Cars (2006).mkv")
	if cars.PrimaryVersionID != hd.ID {
		t.Error("verbundene Fassung nicht übergeben", cars.PrimaryVersionID)
	}
	same(t, "Verknüpfungen", b.count(`"LinkedChildren" WHERE "ParentId" = ? AND "ChildType" IN (2, 3)`, hd.ID), 2)
}

// Dieselbe Datei als andere Art gespeichert (ResolveAlternateVersion_StaleWrongTypeItem_DropsRow…).
func TestScanWrongKind(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 3)
	ctx := t.Context()
	i := b.must(movies(0, 1)[0])
	wrong := *i
	wrong.Kind, wrong.ID = dto.BaseItemKindVideo, ItemID(b.Config, dto.BaseItemKindVideo, i.Path)
	if _, err := b.Store.Delete(ctx, i.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.Save(ctx, &wrong); err != nil {
		t.Fatal(err)
	}
	box, err := b.CreateCollection(ctx, "Reihe", false, nil, wrong.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.scan()
	if g := b.must(movies(0, 1)[0]); g.ID != i.ID || g.Kind != dto.BaseItemKindMovie {
		t.Error("falsche Art blieb", g.Kind)
	}
	if box, err = b.Store.Item(ctx, box.ID); err != nil || len(box.Links) != 1 || box.Links[0].ItemID != i.ID {
		t.Error("Sammlung", box.Links, err)
	}
}

// FindExtras_ExtraNamedByLocalMetadata_KeepsItsNameOnRescan, FindExtras_ExtraKeptItsGeneratedName_IsRenumberedOnRescan
func TestScanExtraNames(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Up (2009)/Up (2009).mkv", "Filme/Up (2009)/Up (2009)-trailer2.mkv", "Filme/Cars (2006)/Cars (2006).mkv", "Filme/Cars (2006)/Cars (2006)-trailer2.mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	up, cars := b.must("Filme/Up (2009)/Up (2009)-trailer2.mkv"), b.must("Filme/Cars (2006)/Cars (2006)-trailer2.mkv")
	same(t, "Name", up.Name, "Trailer")
	if up.OwnerID != b.must("Filme/Up (2009)/Up (2009).mkv").ID || !up.ParentID.IsEmpty() {
		t.Error("Besitzer", up.OwnerID, up.ParentID)
	}
	cars.Name = "Cannes Teaser"
	if err := b.Store.Save(t.Context(), cars); err != nil {
		t.Fatal(err)
	}
	b.file("Filme/Up (2009)/Up (2009)-trailer1.mkv", "Filme/Cars (2006)/Cars (2006)-trailer1.mkv")
	b.scan()
	for p, want := range map[string]string{"Up (2009)/Up (2009)-trailer1": "Trailer", "Up (2009)/Up (2009)-trailer2": "Trailer 2", "Cars (2006)/Cars (2006)-trailer2": "Cannes Teaser"} {
		same(t, p, b.must("Filme/"+p+".mkv").Name, want)
	}
}

func TestInheritFromOwner(t *testing.T) {
	t.Parallel()
	day := dto.At(time.Date(1982, 6, 25, 0, 0, 0, 0, time.UTC))
	owner := &store.Item{ProductionYear: dto.P(1982), PremiereDate: day}
	for name, c := range map[string]struct {
		owner, extra, want *store.Item
		changed            bool
	}{
		"Besitzer hat Daten":        {owner, &store.Item{ProductionYear: dto.P(2016), PremiereDate: dto.At(day.AddDate(34, 0, 0))}, owner, true},
		"Besitzer hat keine":        {&store.Item{}, &store.Item{ProductionYear: dto.P(1982), PremiereDate: day}, owner, false},
		"gleich":                    {owner, &store.Item{ProductionYear: dto.P(1982), PremiereDate: day}, owner, false},
		"Extra hat keine":           {owner, &store.Item{}, owner, true},
		"übernimmt Genres und Text": {&store.Item{Genres: []string{"Drama"}, Overview: "x"}, &store.Item{}, &store.Item{Genres: []string{"Drama"}, Overview: "x"}, true},
	} {
		if copyToOwned(c.owner, c.extra) != c.changed {
			t.Error(name, "Änderung falsch gemeldet")
		}
		if dto.V(c.extra.ProductionYear) != dto.V(c.want.ProductionYear) || !c.extra.PremiereDate.Equal(c.want.PremiereDate.Time) || c.extra.Overview != c.want.Overview || !slices.Equal(c.extra.Genres, c.want.Genres) {
			t.Errorf("%s: %+v", name, c.extra)
		}
	}
	from, to := &store.Item{Images: []store.Image{{Type: dto.ImageTypePrimary, Path: "/a"}}, ProviderIDs: map[string]string{"Tmdb": "1"}}, &store.Item{Name: "bleibt"}
	if !copyToVersion(from, to) || copyToVersion(from, to) || len(to.Images) != 1 || to.ProviderIDs["Tmdb"] != "1" || to.Name != "bleibt" {
		t.Errorf("Fassung: %+v", to)
	}
}

// ---- Oberste Ordner ----

func TestLibraries(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("A/Eins (2001)/Eins (2001).mkv", "A/Kinder/Zwei (2002)/Zwei (2002).mkv", "B/Drei (2003)/Drei (2003).mkv")
	ctx := t.Context()
	dir := b.library("Filme", dto.CollectionTypeOptionsMovies, "A", "B")
	l, err := b.Libraries(ctx)
	if err != nil || len(l) != 1 || l[0].Item == nil || l[0].Item.Data.CollectionType != "movies" {
		t.Fatal(l, err)
	}
	if err := b.ScanTop(ctx); err != nil {
		t.Fatal(err)
	}
	if b.item("A") == nil || b.item("B") == nil || b.count(movieRows) != 0 {
		t.Error("oberste Ordner")
	}
	b.scan()
	two := b.must("A/Kinder/Zwei (2002)/Zwei (2002).mkv")
	created := two.DateCreated

	// Eine eigene Bibliothek für einen Ordner innerhalb einer anderen ändert den Aufbau nicht, sie zeigt nur auf ihn.
	kids := b.library("Kinder", dto.CollectionTypeOptionsMovies, "A/Kinder")
	b.scan()
	same(t, "Filme", b.count(movieRows), 3)
	if b.must("A/Kinder").ParentID != b.must("A").ID {
		t.Error("Unterordner wurde herausgelöst")
	}

	// Fällt der äußere Ordner weg, wird der innere zum obersten; seine Filme behalten ihre Angaben.
	if err := b.Config.RemovePath("Filme", filepath.Join(b.media, "A")); err != nil {
		t.Fatal(err)
	}
	b.scan()
	two = b.must("A/Kinder/Zwei (2002)/Zwei (2002).mkv")
	if b.item("A") != nil || b.item("A/Eins (2001)/Eins (2001).mkv") != nil {
		t.Error("alter Ordner noch da")
	}
	if two.TopParentID != b.must("A/Kinder").ID || !two.DateCreated.Equal(created.Time) || slices.Contains(b.refreshed, two.Path) {
		t.Error("Film nicht umgezogen", two.TopParentID, two.DateCreated, b.refreshed)
	}
	kidsID := ItemID(b.Config, dto.BaseItemKindCollectionFolder, kids)
	if n := b.count(`"AncestorIds" WHERE "ItemId" = ? AND "ParentItemId" = ?`, two.ID, kidsID); n != 1 {
		t.Error("Bibliothek nicht als Vorfahr eingetragen")
	}

	// Eine entfernte Bibliothek verschwindet sofort.
	if err := b.Config.RemoveLibrary("Filme"); err != nil {
		t.Fatal(err)
	}
	if err := b.ScanTop(ctx); err != nil {
		t.Fatal(err)
	}
	if b.item("B") != nil || b.item("B/Drei (2003)/Drei (2003).mkv") != nil {
		t.Error("Inhalt der entfernten Bibliothek noch da")
	}
	if i, err := b.Store.Item(ctx, ItemID(b.Config, dto.BaseItemKindCollectionFolder, dir)); err != nil || i != nil {
		t.Error("Bibliothek noch da", err)
	}
	if _, err := os.Stat(filepath.Join(b.media, "B/Drei (2003)/Drei (2003).mkv")); err != nil {
		t.Error("Mediendatei wurde gelöscht!", err)
	}
}

// Fehlt der Ordner mit den Bibliotheken, etwa weil der Datenordner nicht eingehängt ist, bleibt der Bestand.
func TestLibrariesVanished(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 5)
	b.file("Serien/A/Season 1/A S01E01.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	for _, n := range []string{"Filme", "Serien"} {
		if err := b.Config.RemoveLibrary(n); err != nil {
			t.Fatal(err)
		}
	}
	b.scan()
	same(t, "Filme", b.count(movieRows), 5)
	b.clock = 2 * time.Hour
	b.scan()
	same(t, "nach zwei Stunden", b.count(movieRows), 0)
}

func TestLibraryOptionsAndContentType(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Eins (2001)/Eins (2001).mkv", "Gemischt/Zwei (2002)/Zwei (2002).mkv", "Gemischt/Serien/A/A S01E01.mkv")
	ctx := t.Context()
	dir := b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.library("Alles", dto.CollectionTypeOptionsMixed, "Gemischt")
	k := config.Clone(b.Config.Server())
	k.ContentTypes = []dto.NameValuePair{{Name: filepath.Join(b.media, "Gemischt/Serien"), Value: "tvshows"}}
	if err := b.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	b.scan()
	one, two := b.must("Filme/Eins (2001)/Eins (2001).mkv"), b.must("Gemischt/Zwei (2002)/Zwei (2002).mkv")
	same(t, "Art", b.ContentType(ctx, one), "movies")
	same(t, "gemischt", b.ContentType(ctx, two), "")
	same(t, "eigene Angabe", b.ContentType(ctx, b.must("Gemischt/Serien/A/A S01E01.mkv")), "tvshows")
	if b.must("Gemischt/Serien/A").Kind != dto.BaseItemKindSeries {
		t.Error("eigene Angabe beim Auflösen nicht beachtet")
	}

	o := config.DefaultLibraryOptions()
	o.PathInfos, o.PreferredMetadataLanguage = []dto.MediaPathInfo{{Path: filepath.Join(b.media, "Filme")}}, "fr"
	if err := b.Config.SaveLibraryOptions(dir, o); err != nil {
		t.Fatal(err)
	}
	same(t, "Sprache", b.LibraryOptions(ctx, one).PreferredMetadataLanguage, "fr")
	same(t, "andere", b.LibraryOptions(ctx, two).PreferredMetadataLanguage, "")
	if b.LibraryOptions(ctx, nil) == nil || b.LibraryOptions(ctx, &store.Item{Kind: dto.BaseItemKindPerson}) == nil {
		t.Error("Vorgaben fehlen")
	}
	b.library("Neu", dto.CollectionTypeOptionsBooks, "Neu")
	b.scanner.forget()
	if g := b.ContentType(ctx, &store.Item{Kind: dto.BaseItemKindBook, Path: filepath.Join(b.media, "Neu/x.epub")}); g != "books" {
		t.Error("neue Bibliothek unbekannt", g)
	}
}

// ---- Abschlussarbeiten ----

func TestFinishNames(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 3)
	ctx := t.Context()
	i := b.must(movies(0, 1)[0])
	i.Genres, i.Studios, i.Data.TmdbCollectionName = []string{"Drama", "Krimi"}, []string{"A24"}, "Reihe"
	j := b.must(movies(1, 2)[0])
	j.Data.TmdbCollectionName = "Reihe"
	if err := b.Store.Save(ctx, i, j); err != nil {
		t.Fatal(err)
	}
	b.scan()
	names := func(k store.Kind) (l []string) {
		q := store.NewQuery(nil)
		q.IncludeTypes = []store.Kind{k}
		r, _, err := b.Store.Find(ctx, q, store.LoadAll)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range r {
			l = append(l, i.Name)
		}
		slices.Sort(l)
		return l
	}
	same(t, "Genres", names(dto.BaseItemKindGenre), []string{"Drama", "Krimi"})
	same(t, "Studios", names(dto.BaseItemKindStudio), []string{"A24"})

	// Stürzt das Auffrischen eines Namens ab, ist die Liste unvollständig: Sonst würde entfernt, was fehlt.
	refresh := b.scanner.refreshItem
	b.scanner.refreshItem = func(context.Context, *store.Item, RefreshOptions) (event.Reason, error) { panic("oh") }
	if _, err := b.scanner.names(ctx, dto.BaseItemKindGenre, []string{"Drama", "Kaputt", "Krimi"}); err == nil {
		t.Error("kein Fehler")
	}
	b.scanner.refreshItem = refresh
	if _, err := b.scanner.names(ctx, dto.BaseItemKindGenre, []string{"Kaputt"}); err != nil {
		t.Error("nach dem Absturz:", err)
	}
	same(t, "Reihen", names(dto.BaseItemKindBoxSet), []string{}) // nur wenn eingeschaltet
	dir := NamePath(b.Config, dto.BaseItemKindGenre, "Krimi")
	if _, err := os.Stat(dir); err != nil {
		t.Error(err)
	}

	l, err := b.Libraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	o := *l[0].Options
	o.AutomaticallyAddToCollection = true
	if err := b.Config.SaveLibraryOptions(l[0].Path, &o); err != nil {
		t.Fatal(err)
	}
	i = b.must(movies(0, 1)[0])
	i.Genres = []string{"Drama"}
	if err := b.Store.Save(ctx, i); err != nil {
		t.Fatal(err)
	}
	b.scan()
	same(t, "Genres", names(dto.BaseItemKindGenre), []string{"Drama"})
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error("Ordner des Genres noch da", err)
	}
	same(t, "Reihen", names(dto.BaseItemKindBoxSet), []string{"Reihe"})
	q := store.NewQuery(nil)
	q.IncludeTypes = []store.Kind{dto.BaseItemKindBoxSet}
	box, _, err := b.Store.Find(ctx, q, store.LoadAll)
	if err != nil || len(box) != 1 || len(box[0].Links) != 2 {
		t.Fatal(box, err)
	}
	if _, err := b.AddToCollection(ctx, box[0].ID, dto.MD5ID("gibt es nicht")); !errors.Is(err, config.ErrInvalid) {
		t.Error("unbekannter Film angenommen", err)
	}
	b.scan() // die Sammlung und ihre Bibliothek überstehen den nächsten Scan
	same(t, "Reihen", names(dto.BaseItemKindBoxSet), []string{"Reihe"})
}

// Was der Verbund von anderen Servern übernimmt, übersteht einen Scan unverändert und verdrängt nichts Eigenes.
func TestScanKeepsRemote(t *testing.T) {
	t.Parallel()
	b := movieBed(t, 3)
	b.file("Musik/Sampler/01 Lied.mp3", "Musik/Sampler/02 Lied.mp3")
	b.library("Musik", dto.CollectionTypeOptionsMusic, "Musik")
	l, err := b.Libraries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l {
		o := *x.Options
		o.AutomaticallyAddToCollection = true
		if err := b.Config.SaveLibraryOptions(x.Path, &o); err != nil {
			t.Fatal(err)
		}
	}
	b.scan()
	ctx := t.Context()
	root, err := b.Root(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user, err := b.UserRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	server := dto.MD5ID("anderer Server")
	var links []store.RemoteLink
	remote := func(kind store.Kind, parent dto.ID, name string, change func(*store.Item)) *store.Item {
		t.Helper()
		key := string(kind) + name
		i := &store.Item{ID: dto.MD5ID(key), Kind: kind, ParentID: parent, Name: name, Path: "https://" + server.String() + ".instant.invalid/Items/" + key, DateCreated: dto.Now(),
			IsFolder: kind != dto.BaseItemKindMovie && kind != dto.BaseItemKindAudio}
		i.SetRemote(server, key)
		if change != nil {
			change(i)
		}
		if err := b.Store.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		links = append(links, store.RemoteLink{ItemID: i.ID, Server: server, Key: key})
		return i
	}
	folder := remote(dto.BaseItemKindFolder, root.ID, "Fremd", nil)
	remote(dto.BaseItemKindCollectionFolder, user.ID, "Fremd", func(i *store.Item) {
		i.Data.PhysicalFolderIds, i.Data.CollectionType = []dto.ID{folder.ID}, "music"
	})
	under := func(i *store.Item) { i.TopParentID = folder.ID }
	for _, n := range []string{"Queen", "Abba"} {
		remote(dto.BaseItemKindMusicArtist, folder.ID, n, under)
		remote(dto.BaseItemKindAudio, folder.ID, "Lied von "+n, func(i *store.Item) {
			under(i)
			i.Artists, i.Genres = []string{n}, []string{"Rock"}
		})
	}
	film := remote(dto.BaseItemKindMovie, folder.ID, "Fremder Film", under)
	box := remote(dto.BaseItemKindBoxSet, folder.ID, "Reihe", func(i *store.Item) {
		under(i)
		i.Links = []store.Link{{ItemID: film.ID}}
	})
	if err := b.Store.SaveRemoteLinks(ctx, links...); err != nil {
		t.Fatal(err)
	}
	// Eigenes mit denselben Namen: ein Lied von Queen ohne Künstlerordner und eine Filmreihe.
	song := b.must("Musik/Sampler/01 Lied.mp3")
	song.Artists = []string{"Queen"}
	a, c := b.must(movies(0, 1)[0]), b.must(movies(1, 2)[0])
	a.Data.TmdbCollectionName, c.Data.TmdbCollectionName = "Reihe", "Reihe"
	if err := b.Store.Save(ctx, song, a, c); err != nil {
		t.Fatal(err)
	}

	rows := func() (l []string) {
		t.Helper()
		for _, i := range b.all() {
			if isRemote(i) {
				l = append(l, fmt.Sprint(i.Kind, i.Name, i.ParentID, i.DateLastSaved, i.DateLastRefreshed, i.Links))
			}
		}
		return l
	}
	before := rows()
	same(t, "übernommen", len(before), 8)
	for range 2 {
		b.scan()
		same(t, "Einträge des anderen Servers", rows(), before)
		for _, p := range b.refreshed {
			if strings.Contains(p, "instant.invalid") {
				t.Error("aufgefrischt", p)
			}
		}
		own := map[string]int{}
		for _, i := range b.all() {
			if !isRemote(i) && i.Is(dto.BaseItemKindMusicArtist, dto.BaseItemKindBoxSet, dto.BaseItemKindMusicGenre) {
				own[i.Name] += 1 + len(i.Links)
			}
		}
		// Abba nennen nur fremde Lieder, und dort gibt es den Künstler schon.
		same(t, "eigene Namen", own, map[string]int{"Queen": 1, "Reihe": 3, "Rock": 1})
	}
	if err := b.ScanTop(ctx); err != nil {
		t.Fatal(err)
	}
	same(t, "nach dem Abgleich der Bibliotheken", rows(), before)
	if err := b.Delete(ctx, DeleteOptions{Files: true}, film); !errors.Is(err, ErrProtected) {
		t.Error("Datei eines anderen Servers angefasst", err)
	}
	same(t, "nach dem Löschversuch", rows(), before)
	if i, err := b.Store.Item(ctx, box.ID); err != nil || len(i.Links) != 1 {
		t.Error("fremde Sammlung verändert", err)
	}
}
