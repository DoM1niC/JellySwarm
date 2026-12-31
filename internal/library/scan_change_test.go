package library

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (b *bed) there(path string) bool {
	_, err := os.Lstat(filepath.Join(b.media, path))
	return err == nil
}

func (b *bed) remove(o DeleteOptions, path string) error {
	b.t.Helper()
	return b.Delete(b.t.Context(), o, b.must(path))
}

func TestDeleteFiles(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Eins (2001)/Eins (2001).mkv", "Filme/Eins (2001)/Eins (2001).nfo", "Filme/Eins (2001)/Extras/Szene.mkv",
		"Filme/Zwei.mkv", "Filme/Zwei.nfo", "Filme/Zwei-poster.jpg", "Filme/Zwei.de.srt", "Filme/Zwei Türme.mkv", "Filme/Zwei Türme.nfo", "Filme/Zwei.doc", "Filme/Drei (2003)/Drei (2003).mkv",
		"Serien/A/Season 1/A S01E01.mkv", "Serien/A/Season 1/A S01E01.nfo", "Serien/A/Season 1/A S01E02.mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()
	ctx := t.Context()
	one := b.must("Filme/Eins (2001)/Eins (2001).mkv")
	c, id := b.Config, one.ID.Dashed()
	data := []string{filepath.Join(c.Metadata(), "library", one.ID.String()[:2], one.ID.String()), filepath.Join(c.Trickplay(), id[:2], id), filepath.Join(c.Data(), "subtitles", id[:2], id),
		filepath.Join(c.Data(), "attachments", id[:2], id)}
	for _, d := range data {
		if err := errors.Join(os.MkdirAll(d, 0o755), os.WriteFile(filepath.Join(d, "x"), nil, 0o644)); err != nil {
			t.Fatal(err)
		}
	}

	if err := b.remove(DeleteOptions{Files: true}, "Filme/Eins (2001)/Eins (2001).mkv"); err != nil {
		t.Fatal(err)
	}
	if b.there("Filme/Eins (2001)") || b.item("Filme/Eins (2001)/Extras/Szene.mkv") != nil {
		t.Error("Film in eigenem Ordner nicht ganz gelöscht")
	}
	for _, d := range data {
		if exists(d) || !exists(filepath.Dir(d)) {
			t.Error("abgelegte Daten", d)
		}
	}

	if err := b.remove(DeleteOptions{Files: true}, "Filme/Zwei.mkv"); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"Zwei.mkv": false, "Zwei.nfo": false, "Zwei-poster.jpg": false, "Zwei.de.srt": false, "Zwei Türme.mkv": true, "Zwei Türme.nfo": true, "Zwei.doc": true} {
		if b.there("Filme/"+p) != want {
			t.Errorf("%s: vorhanden %v", p, !want)
		}
	}

	if err := b.remove(DeleteOptions{Files: true}, "Serien/A/Season 1/A S01E01.mkv"); err != nil {
		t.Fatal(err)
	}
	if b.there("Serien/A/Season 1/A S01E01.mkv") || b.there("Serien/A/Season 1/A S01E01.nfo") || !b.there("Serien/A/Season 1/A S01E02.mkv") {
		t.Error("Folge")
	}
	if err := b.remove(DeleteOptions{Files: true}, "Serien/A"); err != nil {
		t.Fatal(err)
	}
	if b.there("Serien/A") || b.item("Serien/A/Season 1/A S01E02.mkv") != nil || !b.there("Serien") {
		t.Error("Serie")
	}

	if err := b.remove(DeleteOptions{}, "Filme/Drei (2003)/Drei (2003).mkv"); err != nil {
		t.Fatal(err)
	}
	if !b.there("Filme/Drei (2003)/Drei (2003).mkv") || b.item("Filme/Drei (2003)/Drei (2003).mkv") != nil {
		t.Error("ohne Dateien")
	}

	// Ordner der Bibliothek selbst und die obersten Ordner bleiben immer.
	root, err1 := b.Root(ctx)
	user, err2 := b.UserRoot(ctx)
	l, err3 := b.Libraries(ctx)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	for _, i := range []*store.Item{root, user, l[0].Item, b.must("Filme")} {
		if err := b.Delete(ctx, DeleteOptions{Files: true}, i); !errors.Is(err, ErrProtected) {
			t.Error("gelöscht:", i.Path, err)
		}
	}
	if !b.there("Filme") || b.item("Filme") == nil {
		t.Error("Bibliotheksordner weg")
	}
}

// Fotos mit ähnlichem Namen sind eigene Fotos und bleiben, auch wenn das erste oder ein Video gleichen Namens verschwindet.
func TestDeletePhoto(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Fotos/IMG_1.jpg", "Fotos/IMG_1_1.jpg", "Fotos/IMG_1 (2).jpg", "Fotos/IMG_1.png", "Fotos/IMG_10.jpg", "Fotos/Clip.mkv", "Fotos/Clip.srt", "Fotos/Clip-1.jpg")
	b.library("Fotos", dto.CollectionTypeOptionsHomevideos, "Fotos")
	b.scan()
	if err := b.remove(DeleteOptions{Files: true}, "Fotos/IMG_1.jpg"); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"IMG_1.jpg": false, "IMG_1_1.jpg": true, "IMG_1 (2).jpg": true, "IMG_1.png": true, "IMG_10.jpg": true} {
		if b.there("Fotos/"+p) != want {
			t.Errorf("%s: vorhanden %v", p, !want)
		}
	}
	own := b.item("Fotos/Clip-1.jpg") != nil // gehört es nicht zum Video, ist es ein eigener Eintrag
	if err := b.remove(DeleteOptions{Files: true}, "Fotos/Clip.mkv"); err != nil {
		t.Fatal(err)
	}
	if b.there("Fotos/Clip.srt") || b.there("Fotos/Clip-1.jpg") != own {
		t.Error("Beilagen des Videos", own)
	}
}

// Verknüpfungen führen nie aus der Bibliothek hinaus, und Pfade außerhalb rührt Delete nicht an.
func TestDeleteStaysInside(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Film (2001)/Film (2001).mkv", "Fremd/Wichtig (1999)/Wichtig (1999).mkv", "Fremd/Datei.mkv")
	link := func(target, path string) {
		if err := os.Symlink(filepath.Join(b.media, target), filepath.Join(b.media, path)); err != nil {
			t.Fatal(err)
		}
	}
	link("Fremd/Wichtig (1999)", "Filme/Wichtig (1999)")
	link("Fremd/Datei.mkv", "Filme/Datei.mkv")
	link("Fremd", "Filme/Ordner")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	if err := b.remove(DeleteOptions{Files: true}, "Filme/Wichtig (1999)/Wichtig (1999).mkv"); err != nil {
		t.Fatal(err)
	}
	if err := b.remove(DeleteOptions{Files: true}, "Filme/Datei.mkv"); err != nil {
		t.Fatal(err)
	}
	if b.there("Filme/Wichtig (1999)") || b.there("Filme/Datei.mkv") {
		t.Error("Verknüpfung selbst nicht gelöscht")
	}
	if err := b.remove(DeleteOptions{Files: true}, "Filme/Ordner/Datei.mkv"); err == nil {
		t.Error("Datei hinter einer Verknüpfung gelöscht")
	}
	if !b.there("Fremd/Wichtig (1999)/Wichtig (1999).mkv") || !b.there("Fremd/Datei.mkv") {
		t.Fatal("fremde Dateien gelöscht")
	}

	base := filepath.Join(b.media, "Filme")
	for _, p := range []string{base, base + "/", base + "/../Fremd/Datei.mkv", b.media, "/", "", filepath.Join(b.media, "Fremd"), base + "x"} {
		if err := removeBelow(base, p); !errors.Is(err, ErrProtected) {
			t.Errorf("%q: %v", p, err)
		}
	}
	ctx := t.Context()
	for _, p := range []string{filepath.Join(b.media, "Fremd/Datei.mkv"), b.media, base + "/../Fremd/Datei.mkv", "/etc/passwd", "relativ.mkv"} {
		i := &store.Item{ID: dto.MD5ID(p), Kind: dto.BaseItemKindMovie, Name: p, Path: p}
		if err := b.Store.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		if err := b.Delete(ctx, DeleteOptions{Files: true}, i); !errors.Is(err, ErrProtected) {
			t.Errorf("%q: %v", p, err)
		}
		if g, err := b.Store.Item(ctx, i.ID); err != nil || g == nil {
			t.Errorf("%q: Eintrag trotz Fehler gelöscht", p)
		}
	}
	if !b.there("Fremd/Datei.mkv") {
		t.Error("fremde Datei gelöscht")
	}
}

func TestDeleteVersion(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Up (2009)/Up (2009) - 1080p.mkv", "Filme/Up (2009)/Up (2009) - 720p.mkv", "Filme/Up (2009)/Up (2009) - 480p.mkv", "Filme/Up (2009)/trailers/Trailer.mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	ctx := t.Context()
	head := b.must("Filme/Up (2009)/Up (2009) - 1080p.mkv")
	box, err := b.CreateCollection(ctx, "Pixar", false, nil, head.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.remove(DeleteOptions{Files: true}, "Filme/Up (2009)/Up (2009) - 1080p.mkv"); err != nil {
		t.Fatal(err)
	}
	if b.there("Filme/Up (2009)/Up (2009) - 1080p.mkv") || !b.there("Filme/Up (2009)/Up (2009) - 720p.mkv") || !b.there("Filme/Up (2009)/trailers/Trailer.mkv") {
		t.Fatal("falsche Dateien gelöscht")
	}
	x, y, trailer := b.must("Filme/Up (2009)/Up (2009) - 720p.mkv"), b.must("Filme/Up (2009)/Up (2009) - 480p.mkv"), b.must("Filme/Up (2009)/trailers/Trailer.mkv")
	if y.PrimaryVersionID.IsEmpty() {
		x, y = y, x
	}
	if !x.PrimaryVersionID.IsEmpty() || y.PrimaryVersionID != x.ID || y.OwnerID != x.ID || trailer.OwnerID != x.ID || y.PresentationUniqueKey != x.ID.String() {
		t.Errorf("nicht nachgerückt: %v, %v, Trailer %v", x.PrimaryVersionID, y.PrimaryVersionID, trailer.OwnerID)
	}
	if box, err = b.Store.Item(ctx, box.ID); err != nil || len(box.Links) != 1 || box.Links[0].ItemID != x.ID {
		t.Error("Sammlung", box.Links, err)
	}
	if err := b.Delete(ctx, DeleteOptions{Files: true}, y); err != nil {
		t.Fatal(err)
	}
	if x = b.must(x.Path[len(b.media):]); len(x.Data.LocalAlternateVersions) > 0 || b.count(`"LinkedChildren" WHERE "ParentId" = ?`, x.ID) != 0 {
		t.Error("gelöschte Fassung noch verknüpft", x.Data.LocalAlternateVersions)
	}
}

// Wird eine Sammlung gerade aufgefrischt, speichert das ihre alten Verweise; der neue darf dabei nicht verloren gehen.
func TestDeleteWhileCollectionBusy(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Up (2009)/Up (2009) - 1080p.mkv", "Filme/Up (2009)/Up (2009) - 720p.mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	ctx := t.Context()
	head := b.must("Filme/Up (2009)/Up (2009) - 1080p.mkv")
	box, err := b.CreateCollection(ctx, "Pixar", false, nil, head.ID)
	if err != nil {
		t.Fatal(err)
	}
	links := func() []store.Link {
		t.Helper()
		i, err := b.Store.Item(ctx, box.ID)
		if err != nil || i == nil {
			t.Fatal("Sammlung", err)
		}
		return i.Links
	}
	unlock := b.Lock(box.ID)
	busy, err := b.Store.Item(ctx, box.ID)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.remove(DeleteOptions{Files: true}, "Filme/Up (2009)/Up (2009) - 1080p.mkv") }()
	for range 30 { // so weit das Löschen ohne die Sperre kommt
		if !slices.Equal(links(), busy.Links) {
			t.Error("Verweise trotz Sperre geändert")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	err = b.Store.Save(ctx, busy)
	unlock()
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
	if l := links(); len(l) != 1 || l[0].ItemID != b.must("Filme/Up (2009)/Up (2009) - 720p.mkv").ID {
		t.Error("Sammlung", l)
	}
}

func TestReplaceLink(t *testing.T) {
	t.Parallel()
	x, y, z := dto.MD5ID("x"), dto.MD5ID("y"), dto.MD5ID("z")
	list := func(ids ...dto.ID) (l []store.Link) {
		for _, id := range ids {
			l = append(l, store.Link{ItemID: id})
		}
		return l
	}
	version := []store.Link{{ItemID: x, Type: store.LinkLocalAlternateVersion}}
	for _, c := range []struct {
		name    string
		in, out []store.Link
		changed bool
	}{
		{"an derselben Stelle", list(z, x, z), list(z, y, z), true},
		{"schon enthalten", list(y, x, z), list(y, z), true},
		{"mehrfach in einer Wiedergabeliste", list(x, z, x), list(y, z, y), true},
		{"nicht enthalten", list(z), list(z), false},
		{"andere Verknüpfung", version, version, false},
	} {
		i := &store.Item{Links: slices.Clone(c.in)}
		if changed := replaceLink(i, x, y); changed != c.changed || !slices.Equal(i.Links, c.out) {
			t.Errorf("%s: %v %v", c.name, changed, i.Links)
		}
	}
}

func TestDeleteKeepChildren(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Ordner/Eins (2001)/Eins (2001).mkv", "Filme/Ordner/Zwei (2002)/Zwei (2002).mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	if err := b.remove(DeleteOptions{KeepChildren: true}, "Filme/Ordner"); err != nil {
		t.Fatal(err)
	}
	if i := b.item("Filme/Ordner/Eins (2001)/Eins (2001).mkv"); i == nil || i.ParentID != b.must("Filme").ID || b.item("Filme/Ordner") != nil {
		t.Error("Inhalt nicht aufgerückt")
	}
}

// ---- Änderungen einzelner Pfade ----

func (b *bed) change(paths ...string) {
	b.t.Helper()
	b.mu.Lock()
	b.refreshed, b.added, b.updated, b.removed = nil, nil, nil, nil
	b.mu.Unlock()
	l, err := b.scanner.current()
	if err != nil {
		b.t.Fatal(err)
	}
	for n := range paths {
		paths[n] = filepath.Join(b.media, paths[n])
	}
	if err := b.scanner.changed(b.t.Context(), l.at(paths[0]).id, paths); err != nil {
		b.t.Fatal(err)
	}
}

func TestChangedPaths(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Serien/A/Season 1/A S01E01.mkv", "Serien/A/Season 1/A S01E02.mkv", "Serien/B/Season 1/B S01E01.mkv")
	b.library("Serien", dto.CollectionTypeOptionsTvshows, "Serien")
	b.scan()

	b.file("Serien/A/Season 1/A S01E03.mkv")
	b.delete("Serien/A/Season 1/A S01E01.mkv", "Serien/B/Season 1/B S01E01.mkv")
	b.change("Serien/A/Season 1/A S01E03.mkv")
	if len(b.added) != 1 || len(b.removed) != 1 || b.item("Serien/B/Season 1/B S01E01.mkv") == nil {
		t.Error("nur der betroffene Ordner zählt", b.added, b.removed)
	}
	if e := b.must("Serien/A/Season 1/A S01E03.mkv"); e.SeasonID != b.must("Serien/A/Season 1").ID || e.SeriesID != b.must("Serien/A").ID {
		t.Error("Folge falsch eingehängt")
	}

	// Eine ganz neue Serie, gemeldet durch eine Datei tief darin
	b.file("Serien/C/Season 1/C S01E01.mkv")
	b.change("Serien/C/Season 1/C S01E01.mkv")
	if b.item("Serien/C") == nil || b.item("Serien/C/Season 1") == nil || b.must("Serien/C/Season 1/C S01E01.mkv").SeriesID != b.must("Serien/C").ID {
		t.Error("neue Serie")
	}

	b.delete("Serien/B")
	b.change("Serien/B")
	if b.item("Serien/B") != nil || b.item("Serien/B/Season 1") != nil {
		t.Error("gelöschte Serie noch da")
	}

	before := b.dump()
	b.change("Serien/A/Season 1/A S01E03.mkv", "Serien/C")
	sameDump(t, before, b.dump())
	b.scan()
	sameDump(t, before, b.dump())
}

// Ein Fehler bei einem Pfad hält die übrigen nicht auf (ProcessPathChanges_PathLookupThrows_StillRefreshesRemainingPaths).
func TestChangedPathFails(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/A (2001)/A (2001).mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	b.file("Filme/A-Ordner/X (2000)/X (2000).mkv", "Filme/B (2002)/B (2002).mkv")
	b.scanner.fs = failing{path: filepath.Join(b.media, "Filme/A-Ordner"), err: fs.ErrPermission}
	b.change("Filme/A-Ordner/X (2000)/X (2000).mkv", "Filme/B (2002)/B (2002).mkv")
	if b.item("Filme/B (2002)/B (2002).mkv") == nil {
		t.Error("übrige Pfade nicht gelesen")
	}

	// Auch nach einem Absturz geht es mit der nächsten Änderung weiter.
	b.file("Filme/C (2003)/C (2003).mkv")
	path := filepath.Join(b.media, "Filme/C (2003)/C (2003).mkv")
	b.scanner.fs = crashing{}
	b.ReadNow(path)
	b.wait("die Schlange läuft nach dem Absturz leer", func() bool {
		b.scanner.watcher.mu.Lock()
		defer b.scanner.watcher.mu.Unlock()
		return !b.scanner.watcher.working
	})
	b.scanner.fs = nil
	b.ReadNow(path)
	b.wait("Änderung nach dem Absturz", func() bool { return b.item("Filme/C (2003)/C (2003).mkv") != nil })
}

type crashing struct{ resolve.Disk }

func (crashing) ReadDir(string) ([]resolve.Entry, error) { panic("ReadDir") }
func (crashing) Stat(string) (resolve.Entry, error)      { panic("Stat") }

func TestReduce(t *testing.T) {
	t.Parallel()
	many := func(dir string, n int) (l []string) {
		for k := range n {
			l = append(l, dir+"/"+string(rune('a'+k)))
		}
		return l
	}
	for _, c := range []struct{ in, want []string }{
		{[]string{"/m/a/b", "/m/a", "/m/ab"}, []string{"/m/a", "/m/ab"}},
		{[]string{"/m/a", "/m/a"}, []string{"/m/a"}},
		{many("/m/x", 8), many("/m/x", 8)},
		{append(many("/m/x", 9), "/m/y"), []string{"/m/x", "/m/y"}},
	} {
		same(t, "reduce", reduce(c.in), c.want)
	}
}

func TestPauseWatch(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil)
	w, now := &b.scanner.watcher, b.scanner.now
	resume := b.PauseWatch("/m/Film/film.nfo", "/m/Serie")
	for p, want := range map[string]bool{"/m/Film/film.nfo": true, "/m/Film": true, "/m/Film/film.mkv": false, "/m/Serie/S1/x.jpg": true, "/m/Serien": false, "/m": true, "/": false} {
		if w.isPaused(p, now()) != want {
			t.Error(p, !want)
		}
	}
	again := b.PauseWatch("/m/Serie")
	resume()
	resume() // zählt nur einmal
	b.clock = 46 * time.Second
	if w.isPaused("/m/Film/film.nfo", now()) || !w.isPaused("/m/Serie", now()) {
		t.Error("Nachlaufzeit")
	}
	again()
	if !w.isPaused("/m/Serie/x", now()) {
		t.Error("sofort beendet")
	}
	b.clock += 46 * time.Second
	if w.isPaused("/m/Serie/x", now()) {
		t.Error("nie beendet")
	}
}

func (b *bed) wait(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			b.t.Fatal("wartet vergeblich:", what)
		}
	}
}

func TestWatch(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/A (2001)/A (2001).mkv")
	b.scanner.quiet = 100 * time.Millisecond
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	b.Watch()
	w := &b.scanner.watcher
	watched := func(path string) func() bool {
		return func() bool {
			w.syncMu.Lock()
			defer w.syncMu.Unlock()
			return w.notify != nil && slices.Contains(w.notify.WatchList(), filepath.Join(b.media, path))
		}
	}
	b.wait("Überwachung", watched("Filme/A (2001)"))

	// Ein neuer Ordner wird gefunden und selbst überwacht.
	b.file("Filme/B (2002)/B (2002).mkv")
	b.wait("neuer Film", func() bool { return b.item("Filme/B (2002)/B (2002).mkv") != nil })
	b.wait("neuer Ordner", watched("Filme/B (2002)"))
	b.file("Filme/B (2002)/B (2002)-trailer.mkv")
	b.wait("Trailer", func() bool { return b.item("Filme/B (2002)/B (2002)-trailer.mkv") != nil })
	b.delete("Filme/B (2002)")
	b.wait("gelöscht", func() bool { return b.item("Filme/B (2002)/B (2002).mkv") == nil })

	// Eigene Änderungen und Ausgeblendetes zählen nicht.
	resume := b.PauseWatch(filepath.Join(b.media, "Filme/C (2003)"))
	b.file("Filme/C (2003)/C (2003).mkv", "Filme/.versteckt/x.mkv")
	resume()
	b.file("Filme/D (2004)/D (2004).mkv")
	b.wait("vierter Film", func() bool { return b.item("Filme/D (2004)/D (2004).mkv") != nil })
	if b.item("Filme/C (2003)/C (2003).mkv") != nil {
		t.Error("eigene Änderung gelesen")
	}

	// Gingen Meldungen verloren, wird der ganze Ordner gelesen.
	b.scanner.overflow()
	b.wait("nach Überlauf", func() bool { return b.item("Filme/C (2003)/C (2003).mkv") != nil })

	l, err := b.Libraries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o := *l[0].Options
	o.EnableRealtimeMonitor = false
	if err := b.Config.SaveLibraryOptions(l[0].Path, &o); err != nil {
		t.Fatal(err)
	}
	if err := b.ScanTop(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.wait("abgeschaltet", func() bool { return !watched("Filme")() })
}

// Während eines Scans gemeldete Änderungen kommen danach an die Reihe.
func TestChangedDuringScan(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/A (2001)/A (2001).mkv")
	b.scanner.quiet = time.Millisecond
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	refresh, hold, inside := b.scanner.refreshItem, make(chan bool), make(chan bool, 100)
	b.scanner.refreshItem = func(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
		if i.Kind == dto.BaseItemKindMovie {
			inside <- true
			<-hold
		}
		return refresh(ctx, i, o)
	}
	done := make(chan error)
	go func() { done <- b.Scan(t.Context(), nil) }()
	<-inside
	b.file("Filme/B (2002)/B (2002).mkv")
	b.Changed(filepath.Join(b.media, "Filme/B (2002)"), "/nirgends/x.mkv", "relativ")
	time.Sleep(50 * time.Millisecond)
	if b.item("Filme/B (2002)/B (2002).mkv") != nil {
		t.Error("Änderung lief in den Scan hinein")
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	b.wait("Änderung", func() bool { return b.item("Filme/B (2002)/B (2002).mkv") != nil })
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).quick().file("Filme/Up (2009)/Up (2009) - 1080p.mkv", "Filme/Up (2009)/Up (2009) - 720p.mkv", "Filme/Up (2009)/trailers/Trailer.mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	i := b.must("Filme/Up (2009)/Up (2009) - 1080p.mkv")
	i.Overview, i.Genres = "Ein Haus fliegt", []string{"Animation"}
	b.updated = nil
	if err := b.Update(t.Context(), event.ReasonEdit, i); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Up (2009) - 720p.mkv", "trailers/Trailer.mkv"} {
		if g := b.must("Filme/Up (2009)/" + p); g.Overview != i.Overview || !slices.Equal(g.Genres, i.Genres) {
			t.Error(p, "nicht angeglichen", g.Overview, g.Genres)
		}
	}
	same(t, "gemeldet", len(b.updated), 3)
	if err := b.Update(t.Context(), event.ReasonEdit); err != nil {
		t.Error(err)
	}
}

var _ resolve.FS = failing{}
