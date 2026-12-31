package library

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	afterWrite   = 45 * time.Second // so lange kommen nach eigenem Schreiben noch Meldungen, besonders von Netzlaufwerken
	manySiblings = 8                // ab mehr Änderungen in einem Ordner wird er als Ganzes gelesen
	manyPaths    = 50               // ab mehr Änderungen die ganze Bibliothek
	manyEvents   = 500              // so viele Pfade merkt sich eine Gruppe höchstens
)

// watcher sammelt Änderungen, bis es eine Weile ruhig ist, und lässt dann nur das Betroffene neu lesen (LibraryMonitor, FileRefresher).
type watcher struct {
	mu      sync.Mutex
	groups  map[string]*changes // Ordner der obersten Ebene → Änderungen darin
	ready   map[dto.ID][]string // abgelaufene Ruhezeit, wartet auf Bearbeitung
	working bool

	paused, around map[string]*pause // eigene Schreibvorgänge und die Ordner darum
	cleaned        time.Time

	syncMu sync.Mutex // nur ein Abgleich der überwachten Ordner
	on     bool
	notify *fsnotify.Watcher
	roots  map[string]bool
}

type changes struct {
	folder dto.ID
	paths  map[string]bool
	timer  *time.Timer
}

type pause struct {
	active int
	until  time.Time
}

// Changed meldet Pfade, an denen sich etwas geändert hat (ReportFileSystemChanged). Gelesen werden sie, wenn es dort
// LibraryMonitorDelay Sekunden ruhig war. Pfade außerhalb der Bibliotheken bleiben unbeachtet.
func (s *Service) Changed(paths ...string) {
	x := &s.scanner
	l, err := x.current()
	if err != nil {
		s.Log.Error("Bibliotheken nicht lesbar", "fehler", err)
		return
	}
	for _, p := range paths {
		if p = filepath.Clean(p); !filepath.IsAbs(p) || resolve.IgnoredByName(p) || x.watcher.isPaused(p, x.now()) {
			continue
		}
		if f := l.at(p); f != nil {
			x.collect(f, p)
		} else {
			s.Log.Debug("Änderung außerhalb der Bibliotheken", "pfad", p)
		}
	}
}

func (x *scanner) collect(f *topFolder, p string) {
	key := f.path
	if rest, ok := strings.CutPrefix(p, f.path+"/"); ok {
		name, _, _ := strings.Cut(rest, "/")
		key += "/" + name
	}
	wait := x.quiet
	if wait == 0 {
		wait = time.Duration(max(x.s.Config.Server().LibraryMonitorDelay, 1)) * time.Second
	}
	w := &x.watcher
	w.mu.Lock()
	defer w.mu.Unlock()
	if x.ctx.Err() != nil {
		return
	}
	g := w.groups[key]
	if g == nil {
		if w.groups == nil {
			w.groups = map[string]*changes{}
		}
		g = &changes{folder: f.id, paths: map[string]bool{}, timer: time.AfterFunc(wait, func() { x.settled(key) })}
		w.groups[key] = g
	} else {
		g.timer.Reset(wait)
	}
	if g.paths[p] = true; len(g.paths) > manyEvents {
		g.paths = map[string]bool{key: true}
	}
}

// settled: In einem Ordner ist Ruhe eingekehrt. Bearbeitet wird immer nur eine Bibliothek zugleich.
func (x *scanner) settled(key string) {
	w := &x.watcher
	w.mu.Lock()
	defer w.mu.Unlock()
	g := w.groups[key]
	if g == nil || x.ctx.Err() != nil {
		return
	}
	delete(w.groups, key)
	if w.ready == nil {
		w.ready = map[dto.ID][]string{}
	}
	for p := range g.paths {
		w.ready[g.folder] = append(w.ready[g.folder], p)
	}
	if !w.working {
		w.working = true
		x.wg.Go(x.workChanges)
	}
}

func (x *scanner) workChanges() {
	for x.workChange() {
	}
}

// workChange liest die Änderungen einer Bibliothek ein; false, wenn keine mehr warten.
func (x *scanner) workChange() (more bool) {
	w := &x.watcher
	unlock, err := x.lock(x.ctx) // wartet auch das Ende eines Scans ab
	if err == nil {
		defer unlock()
	}
	w.mu.Lock()
	var id dto.ID
	var paths []string
	for id, paths = range w.ready {
		break
	}
	if err != nil || len(w.ready) == 0 {
		w.working = false
		w.mu.Unlock()
		return false
	}
	delete(w.ready, id)
	w.mu.Unlock()
	if err := rescue.Call(x.s.Log, "Einlesen von Änderungen", func() error { return x.changed(x.ctx, id, paths) }); err != nil && x.ctx.Err() == nil {
		x.s.Log.Error("Änderungen nicht übernommen", "fehler", err)
	}
	return true
}

// reduce lässt weg, was in einem anderen Pfad liegt, und fasst viele Änderungen in einem Ordner zusammen.
func reduce(paths []string) []string {
	nested := func(l []string) (r []string) {
		slices.SortFunc(l, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })
		for _, p := range l {
			if !resolve.Within(p, r) {
				r = append(r, p)
			}
		}
		return r
	}
	paths = nested(slices.Clone(paths))
	count := map[string]int{}
	for _, p := range paths {
		count[path.Dir(p)]++
	}
	for n, p := range paths {
		if dir := path.Dir(p); count[dir] > manySiblings {
			paths[n] = dir
		}
	}
	return nested(paths)
}

// changed liest neu, was sich in einer Bibliothek geändert hat. Scheitert ein Pfad, werden die übrigen trotzdem übernommen.
func (x *scanner) changed(ctx context.Context, folder dto.ID, paths []string) error {
	l, err := x.current()
	if err != nil {
		return err
	}
	f := l.byID[folder]
	if f == nil {
		return nil
	}
	if i, err := x.s.Store.Item(ctx, f.id); err != nil {
		return err
	} else if i == nil {
		if _, err := x.top(ctx); err != nil {
			return err
		}
	}
	paths = reduce(paths)
	x.s.Log.Info("Änderungen werden eingelesen", "ordner", f.path, "pfade", len(paths), "beispiel", paths[0])
	var plans []*plan
	if len(paths) > manyPaths || !resolve.Within(paths[0], []string{f.path}) || paths[0] == f.path {
		p, err := x.plan(ctx, f, nil)
		if err != nil {
			return err
		}
		plans = append(plans, p)
	} else {
		for _, path := range paths {
			p, err := x.part(ctx, f, path)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				x.s.Log.Error("Änderung nicht eingelesen, der Bestand bleibt unverändert", "pfad", path, "fehler", err)
				continue
			}
			plans = append(plans, p)
		}
	}
	if err := x.prune(ctx, plans); err != nil {
		return err
	}
	return x.refreshAll(ctx, plans, func(float64) {})
}

// part gleicht nur ab, was sich durch eine Änderung an path geändert haben kann.
func (x *scanner) part(ctx context.Context, f *topFolder, path string) (*plan, error) {
	rows, err := x.s.Store.ScanRows(ctx, f.id)
	if err != nil {
		return nil, err
	}
	p := x.newPlan(f)
	p.partial = true
	r := x.resolver()
	for {
		c, err := r.ResolvePath(ctx, f.path, path, p.ctype, p.opts)
		if err != nil {
			return nil, err
		}
		c.Parents[0].Item.ParentID = ItemID(x.s.Config, dto.BaseItemKindAggregateFolder, x.s.Config.Root())
		n := slices.IndexFunc(c.Parents, func(n *resolve.Node) bool { return rows[n.Item.ID] == nil })
		if n == 0 {
			return x.plan(ctx, f, rows)
		}
		if n > 0 && c.Parents[n].Item.Path != path {
			path = c.Parents[n].Item.Path // der Ordner ist neu oder hat jetzt eine andere Art
			continue
		}
		var within *unit
		for _, n := range c.Parents {
			if n.Item.Is(dto.BaseItemKindSeries, dto.BaseItemKindMusicAlbum) && within == nil {
				within = &unit{head: n.Item.ID, kind: n.Item.Kind}
			}
		}
		nodes := append([]*resolve.Node{c.Parents[len(c.Parents)-1]}, c.Nodes...)
		return p, x.apply(ctx, p, rows, within, nodes, func(r *store.ScanRow) bool { return c.Covers(r.Path) })
	}
}

// ---- Eigene Schreibvorgänge ----

// PauseWatch lässt Änderungen an den Pfaden und darunter unbeachtet, die der Server selbst vornimmt. resume beendet das nach einer
// kurzen Nachlaufzeit.
func (s *Service) PauseWatch(paths ...string) (resume func()) {
	w, now := &s.scanner.watcher, s.scanner.now
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.paused == nil {
		w.paused, w.around = map[string]*pause{}, map[string]*pause{}
	}
	if len(w.paused) > 1000 && now().Sub(w.cleaned) > afterWrite {
		w.cleaned = now()
		for _, m := range []map[string]*pause{w.paused, w.around} {
			for k, p := range m {
				if !p.holds(now()) {
					delete(m, k)
				}
			}
		}
	}
	var l []*pause
	add := func(m map[string]*pause, k string) {
		p := m[k]
		if p == nil {
			p = &pause{}
			m[k] = p
		}
		p.active++
		l = append(l, p)
	}
	for _, p := range paths {
		p = filepath.Clean(p)
		add(w.paused, p)
		add(w.around, filepath.Dir(p))
	}
	return sync.OnceFunc(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, p := range l {
			p.active--
			p.until = now().Add(afterWrite)
		}
	})
}

func (p *pause) holds(now time.Time) bool { return p != nil && (p.active > 0 || now.Before(p.until)) }

func (w *watcher) isPaused(path string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.paused) == 0 {
		return false
	}
	if w.around[path].holds(now) {
		return true
	}
	for p := path; ; p = filepath.Dir(p) {
		if w.paused[p].holds(now) {
			return true
		}
		if p == "/" || p == "." {
			return false
		}
	}
}

// ---- Überwachung mit inotify ----

// Watch beginnt, die Ordner aller Bibliotheken zu überwachen, bei denen es eingeschaltet ist (EnableRealtimeMonitor).
func (s *Service) Watch() {
	w := &s.scanner.watcher
	w.syncMu.Lock()
	w.on = true
	w.syncMu.Unlock()
	s.scanner.syncWatches()
}

// syncWatches gleicht im Hintergrund ab, welche Ordner überwacht werden: Große Bibliotheken durchzugehen dauert.
func (x *scanner) syncWatches() {
	if x.s.Config != nil {
		x.background(x.watchFolders)
	}
}

func (x *scanner) watchFolders() {
	w := &x.watcher
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	if !w.on || x.ctx.Err() != nil {
		return
	}
	l, err := x.current()
	if err != nil {
		x.s.Log.Error("Ordnerüberwachung: Bibliotheken nicht lesbar", "fehler", err)
		return
	}
	want := map[string]bool{}
	for _, f := range l.folders {
		if slices.ContainsFunc(f.libs, func(b config.Library) bool { return x.options(b).EnableRealtimeMonitor }) {
			want[f.path] = true
		}
	}
	if w.notify == nil {
		if len(want) == 0 {
			return
		}
		n, err := fsnotify.NewWatcher()
		if err != nil {
			x.s.Log.Error("Ordnerüberwachung nicht möglich", "fehler", err, "abhilfe", "fs.inotify.max_user_instances erhöhen")
			return
		}
		w.notify, w.roots = n, map[string]bool{}
		x.wg.Go(func() { x.listen(n) })
	}
	for r := range w.roots {
		if !want[r] {
			delete(w.roots, r)
			for _, d := range w.notify.WatchList() {
				if resolve.Within(d, []string{r}) {
					_ = w.notify.Remove(d)
				}
			}
			x.s.Log.Info("Ordner wird nicht mehr überwacht", "pfad", r)
		}
	}
	for r := range want {
		if w.roots[r] {
			continue
		}
		if st, err := os.Stat(r); err != nil || !st.IsDir() {
			x.s.Log.Info("Ordner nicht vorhanden, wird nicht überwacht", "pfad", r)
			continue
		}
		if n, ok := x.addWatches(w.notify, r); ok {
			w.roots[r] = true
			x.s.Log.Info("Ordner wird überwacht", "pfad", r, "unterordner", n)
		}
	}
}

// addWatches überwacht einen Ordner und alle darunter; inotify kennt keine Unterordner. Verknüpfungen wird nicht gefolgt.
func (x *scanner) addWatches(n *fsnotify.Watcher, dir string) (count int, ok bool) {
	if x.ctx.Err() != nil {
		return 0, false
	}
	switch err := n.Add(dir); {
	case errors.Is(err, syscall.ENOSPC):
		limit, _ := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
		x.s.Log.Error("Ordnerüberwachung unvollständig: Das System lässt nicht mehr überwachte Ordner zu. Änderungen im Rest findet erst der nächste Scan.",
			"pfad", dir, "grenze", strings.TrimSpace(string(limit)), "abhilfe", "sysctl fs.inotify.max_user_watches=524288")
		return 0, false
	case errors.Is(err, fsnotify.ErrClosed):
		return 0, false
	case err != nil:
		if !errors.Is(err, fs.ErrNotExist) {
			x.s.Log.Warn("Ordner nicht überwachbar", "pfad", dir, "fehler", err)
		}
		return 0, true
	}
	count = 1
	l, err := os.ReadDir(dir) // erst nach Add: Was dazwischen entsteht, wird gemeldet
	if err != nil {
		return count, true
	}
	for _, e := range l {
		if p := filepath.Join(dir, e.Name()); e.IsDir() && !resolve.IgnoredByName(p) {
			c, ok := x.addWatches(n, p)
			if count += c; !ok {
				return count, false
			}
		}
	}
	return count, true
}

func (x *scanner) listen(n *fsnotify.Watcher) {
	for {
		select {
		case <-x.ctx.Done():
			return
		case e, ok := <-n.Events:
			if !ok {
				return
			}
			if e.Op != fsnotify.Chmod {
				rescue.Do(x.s.Log, "Ordnerüberwachung", func() { x.heard(n, e) })
			}
		case err, ok := <-n.Errors:
			if !ok {
				return
			}
			if !errors.Is(err, fsnotify.ErrEventOverflow) {
				x.s.Log.Error("Fehler der Ordnerüberwachung", "fehler", err)
				continue
			}
			x.s.Log.Warn("Zu viele Änderungen auf einmal, die überwachten Ordner werden ganz gelesen")
			rescue.Do(x.s.Log, "Ordnerüberwachung", x.overflow)
		}
	}
}

func (x *scanner) heard(n *fsnotify.Watcher, e fsnotify.Event) {
	if e.Has(fsnotify.Create) && !resolve.IgnoredByName(e.Name) {
		if st, err := os.Lstat(e.Name); err == nil && st.IsDir() {
			x.wg.Go(func() { rescue.Do(x.s.Log, "Ordnerüberwachung", func() { x.addWatches(n, e.Name) }) })
		}
	}
	x.s.Changed(e.Name)
}

// overflow: Meldungen gingen verloren. Welche, ist unbekannt.
func (x *scanner) overflow() {
	l, err := x.current()
	if err != nil {
		return
	}
	for _, f := range l.folders {
		if x.options(f.library()).EnableRealtimeMonitor {
			x.collect(f, f.path) // nicht über Changed: Ein eigener Schreibvorgang im Ordner darf das nicht unterdrücken
		}
	}
}

func (x *scanner) closeWatches() {
	w := &x.watcher
	w.mu.Lock()
	for _, g := range w.groups {
		g.timer.Stop()
	}
	w.groups = nil
	w.mu.Unlock()
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	if w.notify != nil {
		_ = w.notify.Close()
		w.notify = nil
	}
}

// ReadNow liest Pfade sofort neu ein, auch solche, an denen der Server gerade selbst schreibt.
func (s *Service) ReadNow(paths ...string) {
	x := &s.scanner
	l, err := x.current()
	if err != nil {
		s.Log.Error("Bibliotheken nicht lesbar", "fehler", err)
		return
	}
	w := &x.watcher
	w.mu.Lock()
	defer w.mu.Unlock()
	if x.ctx.Err() != nil {
		return
	}
	if w.ready == nil {
		w.ready = map[dto.ID][]string{}
	}
	for _, p := range paths {
		if f := l.at(filepath.Clean(p)); f != nil {
			w.ready[f.id] = append(w.ready[f.id], filepath.Clean(p))
		}
	}
	if len(w.ready) > 0 && !w.working {
		w.working = true
		x.wg.Go(x.workChanges)
	}
}
