package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// scanner gleicht die Medienordner mit der Datenbank ab. Ein Scan läuft in drei Schritten: Erst werden alle Ordner
// aufgelöst und neue oder verschobene Einträge gespeichert, dann fehlende entfernt, zuletzt Metadaten geholt. So ist neuer
// Inhalt nach Sekunden sichtbar, auch wenn die Metadaten Stunden brauchen.
type scanner struct {
	s *Service

	// In Tests austauschbar.
	fs          resolve.FS
	refreshItem func(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error)
	now         func() time.Time
	quiet       time.Duration // Ruhezeit der Überwachung; 0 = LibraryMonitorDelay

	busy     chan struct{} // immer nur ein Abgleich
	scanning atomic.Bool

	topMu, rootMu, layoutMu, collectionsMu sync.Mutex
	layout                                 *layout
	defaults                               func() *dto.LibraryOptions

	ctx     context.Context // endet mit Close
	stop    context.CancelFunc
	wg      sync.WaitGroup
	watcher watcher
}

func (x *scanner) init(s *Service) {
	x.s, x.now, x.busy = s, time.Now, make(chan struct{}, 1)
	x.refreshItem = s.Refresh
	x.defaults = sync.OnceValue(config.DefaultLibraryOptions)
	x.ctx, x.stop = context.WithCancel(context.Background())
	if s.Bus != nil {
		event.On(s.Bus, func(e event.ConfigChanged) {
			x.forget()
			x.syncWatches()
		})
	}
}

func (x *scanner) close() {
	x.stop()
	x.closeWatches()
	x.wg.Wait()
}

// background startet Arbeit, auf die Close wartet. Nach Close geschieht nichts mehr.
func (x *scanner) background(f func()) {
	x.watcher.mu.Lock()
	defer x.watcher.mu.Unlock()
	if x.ctx.Err() == nil {
		x.wg.Go(func() { rescue.Do(x.s.Log, "Hintergrundarbeit der Bibliotheken", f) })
	}
}

func (x *scanner) disk() resolve.FS {
	if x.fs != nil {
		return x.fs
	}
	return resolve.Disk{}
}

// lock wartet, bis kein anderer Abgleich mehr läuft.
func (x *scanner) lock(ctx context.Context) (unlock func(), err error) {
	select {
	case x.busy <- struct{}{}:
		return func() { <-x.busy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (x *scanner) resolver() *resolve.Resolver {
	c := x.s.Config
	k := c.Server()
	return &resolve.Resolver{
		NewID:        func(key string, kind store.Kind) dto.ID { return ItemID(c, kind, key) },
		FS:           x.disk(),
		Text:         func(key string) string { return localize.Text(key, k.UICulture) },
		ContentTypes: k.ContentTypes, DataPath: c.Data(), DateAddedIsScan: !c.Dates().UseFileCreationTimeForDateAdded,
		Parallel: k.LibraryScanFanoutConcurrency, Log: x.s.Log, Secondary: x.secondary(),
	}
}

func (x *scanner) secondary() func(string) bool {
	paths := sync.OnceValue(func() map[string]bool {
		m, err := x.s.Store.SecondaryPaths(x.ctx)
		if err != nil {
			x.s.Log.Warn("Fassungen nicht lesbar", "fehler", err)
		}
		return m
	})
	return func(path string) bool { return paths()[path] }
}

func (x *scanner) publish(e event.ItemsChanged) {
	if len(e.Added)+len(e.Updated)+len(e.Removed) > 0 {
		x.s.Bus.Publish(e)
	}
}

// workers ist die Zahl der Einträge, deren Metadaten gleichzeitig geholt werden (LibraryMetadataRefreshConcurrency).
func (x *scanner) workers() int {
	if n := x.s.Config.Server().LibraryMetadataRefreshConcurrency; n > 0 {
		return n
	}
	return runtime.NumCPU()
}

// refresh ruft Refresh mit den Vorgaben eines Scans auf.
func (x *scanner) refresh(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
	if o.Metadata == "" {
		o.Metadata = dto.MetadataRefreshModeDefault
	}
	if o.Images == "" {
		o.Images = dto.MetadataRefreshModeDefault
	}
	o.Automated = true
	return x.refreshItem(ctx, i, o)
}

// save speichert Einträge, deren Zuordnung der Abgleich geändert hat. Hat sie seit dem Laden jemand anders gespeichert, gilt dessen Stand und
// nur die Zuordnung kommt hinzu; inzwischen gelöschte bleiben gelöscht. Es ist nie mehr als ein Eintrag gesperrt.
func (x *scanner) save(ctx context.Context, items ...*store.Item) error {
	for _, i := range items {
		if err := func() error {
			defer x.s.Lock(i.ID)()
			at, ok, err := x.s.Store.SavedAt(ctx, i.ID)
			if err != nil || !ok {
				return err
			}
			if at.Sub(i.DateLastSaved.Time) > time.Millisecond {
				fresh, err := x.s.Store.Item(ctx, i.ID)
				if err != nil || fresh == nil {
					return err
				}
				assign(i, fresh)
				*i = *fresh
			}
			i.DateLastSaved = dto.At(x.now())
			return x.s.Store.Save(ctx, i)
		}(); err != nil {
			return err
		}
	}
	return nil
}

// assign überträgt, was der Abgleich an einem Eintrag bestimmt.
func assign(from, to *store.Item) {
	to.ParentID, to.OwnerID, to.PrimaryVersionID, to.ExtraType = from.ParentID, from.OwnerID, from.PrimaryVersionID, from.ExtraType
	to.SeriesID, to.SeriesName, to.SeasonID, to.SeasonName = from.SeriesID, from.SeriesName, from.SeasonID, from.SeasonName
	to.SeriesPresentationUniqueKey, to.PresentationUniqueKey = from.SeriesPresentationUniqueKey, from.PresentationUniqueKey
	to.IndexNumber, to.ParentIndexNumber, to.Data.IndexNumberEnd = from.IndexNumber, from.ParentIndexNumber, from.Data.IndexNumberEnd
	to.IsInMixedFolder, to.IsVirtualItem = from.IsInMixedFolder, from.IsVirtualItem
	to.Data.AdditionalParts, to.Data.LocalAlternateVersions, to.Data.VideoType = from.Data.AdditionalParts, from.Data.LocalAlternateVersions, from.Data.VideoType
}

// Scanning meldet, ob gerade ein vollständiger Scan läuft.
func (s *Service) Scanning() bool { return s.scanner.scanning.Load() }

// Scan liest alle Bibliotheken neu ein (ValidateMediaLibrary).
func (s *Service) Scan(ctx context.Context, progress func(percent float64)) error {
	x := &s.scanner
	unlock, err := x.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	x.scanning.Store(true)
	defer x.scanning.Store(false)
	if progress == nil {
		progress = func(float64) {}
	}
	start := time.Now()
	s.Log.Info("Bibliotheken werden eingelesen")

	t, err := x.top(ctx)
	if err != nil {
		return err
	}
	defer x.syncWatches()
	progress(1)

	// 1. Ordner auflösen, Neues und Verschobenes speichern
	var plans []*plan
	complete := true
	for n, f := range t.folders {
		p, err := x.plan(ctx, f, nil)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			complete = false
			s.Log.Error("Bibliotheksordner nicht eingelesen, der Bestand bleibt unverändert", "pfad", f.path, "fehler", err)
		} else {
			plans = append(plans, p)
		}
		progress(1 + 14*float64(n+1)/float64(len(t.folders)))
	}
	if p, err := x.playlistPlan(ctx, t.playlists); err != nil {
		s.Log.Error("Wiedergabelisten nicht eingelesen", "fehler", err)
	} else if p != nil {
		plans = append(plans, p)
	}

	// 2. Verschwundenes entfernen
	if err := x.prune(ctx, plans); err != nil {
		return err
	}
	if complete { // sonst könnte Inhalt verloren gehen, der nur umgezogen ist
		if err := x.removeTops(ctx, t, true); err != nil {
			return err
		}
	}

	// 3. Metadaten
	if err := x.refreshAll(ctx, plans, func(p float64) { progress(15 + p*0.81) }); err != nil {
		return err
	}
	progress(96)
	if err := x.finish(ctx, t.layout, func(p float64) { progress(96 + p*0.04) }); err != nil {
		return err
	}
	progress(100)
	s.Log.Info("Bibliotheken eingelesen", "dauer", time.Since(start).Round(time.Millisecond))
	return ctx.Err()
}

// role sagt, wie ein Eintrag an seinem Besitzer hängt.
type role int

const (
	roleChild role = iota
	roleExtra
	roleVersion
	rolePart
)

// found ist ein Eintrag, der jetzt auf der Platte liegt.
type found struct {
	node  *resolve.Node
	owner *resolve.Node // bei Extras, Fassungen und Teilen
	role  role
	unit  *unit
	names []string // bei Extras: Namen, die dieser Server vergeben haben kann
}

// unit wird am Stück aufgefrischt: eine Serie samt Folgen, ein Album samt Titeln oder ein einzelner Eintrag samt Extras.
type unit struct {
	head  dto.ID
	kind  store.Kind
	jobs  []job
	moved bool // etwas kam hinzu, verschwand oder hängt woanders
	late  bool // Ordner, deren Bild aus dem Inhalt entsteht
}

type job struct {
	id, owner dto.ID
	kind      store.Kind
	role      role
	isNew     bool
	file      bool // Mediendatei hat sich geändert
}

// plan ist das Ergebnis der Auflösung eines obersten Ordners oder eines Teils davon.
type plan struct {
	id        dto.ID
	path      string
	libs      []config.Library
	ctype     string
	opts      *dto.LibraryOptions
	partial   bool
	start     time.Time
	since     time.Time // alles, was sich davor änderte, hat schon ein früherer Scan aufgefrischt
	units     []*unit
	missing   []*store.ScanRow
	successor map[dto.ID]dto.ID // verschwundene Datei → was an derselben Stelle liegt
	total     int               // Einträge vorher
	rows      map[dto.ID]*store.ScanRow
	added     []*store.Item
	held      map[dto.ID]time.Time // zurückgehaltene Löschungen
	failed    atomic.Bool
}

func (x *scanner) newPlan(f *topFolder) *plan {
	p := &plan{id: f.id, path: f.path, libs: f.libs, opts: x.defaults(), start: x.now(), successor: map[dto.ID]dto.ID{}}
	if len(f.libs) > 0 {
		p.opts, p.ctype = x.options(f.library()), f.contentType()
	}
	return p
}

// plan löst einen Ordner auf und speichert, was neu ist oder woanders hängt. rows ist der Bestand, wenn er schon geladen ist.
func (x *scanner) plan(ctx context.Context, f *topFolder, rows map[dto.ID]*store.ScanRow) (*plan, error) {
	p := x.newPlan(f)
	n, err := x.resolver().Resolve(ctx, f.path, p.ctype, p.opts)
	if err != nil {
		return nil, err
	}
	n.Item.ParentID = ItemID(x.s.Config, dto.BaseItemKindAggregateFolder, x.s.Config.Root())
	return p, x.apply(ctx, p, rows, nil, []*resolve.Node{n}, func(r *store.ScanRow) bool { return !resolve.Within(r.Path, n.Unreadable) })
}

func (x *scanner) playlistPlan(ctx context.Context, folder *store.Item) (*plan, error) {
	n, err := x.resolver().ResolvePlaylists(ctx, folder)
	if errors.Is(err, resolve.ErrEmpty) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p := x.newPlan(&topFolder{id: folder.ID, path: folder.Path})
	return p, x.apply(ctx, p, nil, nil, []*resolve.Node{n}, func(r *store.ScanRow) bool { return !resolve.Within(r.Path, n.Unreadable) })
}

// flatten ordnet den Baum: Eltern vor Kindern, Besitzer vor dem, was ihnen gehört.
func (p *plan) flatten(nodes []*resolve.Node, u *unit, extraName func(dto.ExtraType, int) string) []*found {
	var all []*found
	var visit func(n *resolve.Node, u *unit)
	owned := func(l []*resolve.Node, owner *resolve.Node, r role, u *unit) {
		for _, n := range l {
			if n.Touched.IsZero() {
				n.Touched = owner.Touched
			}
			all = append(all, &found{node: n, owner: owner, role: r, unit: u})
		}
	}
	visit = func(n *resolve.Node, u *unit) {
		i := n.Item
		if u == nil {
			u = &unit{head: i.ID, kind: i.Kind, late: i.Is(dto.BaseItemKindFolder, dto.BaseItemKindMusicArtist, dto.BaseItemKindPhotoAlbum, dto.BaseItemKindBoxSet)}
			p.units = append(p.units, u)
		}
		all = append(all, &found{node: n, unit: u})
		first := len(all)
		for _, v := range n.Versions {
			owned([]*resolve.Node{v}, n, roleVersion, u)
			owned(v.Parts, v, rolePart, u)
			owned(v.Extras, v, roleExtra, u)
		}
		owned(n.Parts, n, rolePart, u)
		owned(n.Extras, n, roleExtra, u)
		count := map[dto.ExtraType]int{}
		for _, f := range all[first:] {
			if t := f.node.Item.ExtraType; f.role == roleExtra && t != nil {
				count[*t]++
			}
		}
		for _, f := range all[first:] {
			if t := f.node.Item.ExtraType; f.role == roleExtra && t != nil {
				f.names = append(f.names, f.node.FileName)
				for k := range count[*t] {
					f.names = append(f.names, extraName(*t, k))
				}
			}
		}
		below := u
		if !i.Is(dto.BaseItemKindSeries, dto.BaseItemKindMusicAlbum) && u.head == i.ID {
			below = nil
		}
		for _, c := range n.Children {
			visit(c, below)
		}
	}
	for _, n := range nodes {
		visit(n, u)
	}
	return all
}

// apply vergleicht mit dem Bestand. covers sagt, für welche Einträge das Ergebnis vollständig ist: Fehlt einer davon, gibt es
// ihn nicht mehr. within ist der Ordner, in dem nodes liegen, wenn nur ein Teil aufgelöst wurde.
func (x *scanner) apply(ctx context.Context, p *plan, rows map[dto.ID]*store.ScanRow, within *unit, nodes []*resolve.Node, covers func(*store.ScanRow) bool) error {
	var err error
	if rows == nil {
		if rows, err = x.s.Store.ScanRows(ctx, p.id); err != nil {
			return err
		}
	}
	p.rows, p.total = rows, len(rows)
	if within != nil {
		p.units = append(p.units, within)
	}
	if p.since, err = x.lastScan(ctx, p.id); err != nil {
		return err
	}
	all := p.flatten(nodes, within, x.resolver().ExtraName)

	// Was unter einem anderen obersten Ordner lag, behält seine Metadaten.
	now := make(map[dto.ID]*found, len(all))
	var unknown []dto.ID
	for _, f := range all {
		id := f.node.Item.ID
		now[id] = f
		if rows[id] == nil {
			unknown = append(unknown, id)
		}
	}
	elsewhere, err := x.s.Store.ScanRowsByID(ctx, unknown)
	if err != nil {
		return err
	}
	moved := map[dto.ID]bool{}
	for _, r := range elsewhere {
		rows[r.ID], moved[r.ID] = r, true
	}
	images, err := x.s.Store.ImageFiles(ctx, p.id, x.s.Config.Metadata())
	if err != nil {
		return err
	}

	var changed []*found
	versions := map[dto.ID]*found{} // Hauptfassungen, deren Verknüpfungen neu zu schreiben sind
	stamp := dto.At(p.start)
	for _, f := range all {
		i, r := f.node.Item, rows[f.node.Item.ID]
		j := job{id: i.ID, kind: i.Kind, role: f.role}
		if f.owner != nil {
			j.owner = f.owner.Item.ID
		}
		if r == nil {
			i.DateLastSaved, j.isNew, f.unit.moved = stamp, true, true
			p.added = append(p.added, i)
			f.unit.jobs = append(f.unit.jobs, j)
		} else {
			if moved[i.ID] || !x.shape(r).same(f.want(r)) {
				changed, f.unit.moved = append(changed, f), true
			}
			var need bool
			if need, j.file = x.stale(p, f, r, images[i.ID]); need {
				f.unit.jobs = append(f.unit.jobs, j)
			}
			if i.Kind == dto.BaseItemKindEpisode && f.role == roleChild && r.SeasonID.IsEmpty() && i.SeasonID.IsEmpty() {
				f.unit.moved = true
			}
		}
		if f.role == roleVersion && (r == nil || r.PrimaryVersionID != i.PrimaryVersionID || r.OwnerID != i.OwnerID) ||
			f.role == roleChild && r != nil && len(r.Data.LocalAlternateVersions)+len(i.Data.LocalAlternateVersions) > 0 && !slices.Equal(r.Data.LocalAlternateVersions, i.Data.LocalAlternateVersions) {
			head := f
			if f.role == roleVersion {
				head = now[f.owner.Item.ID]
			}
			versions[head.node.Item.ID] = head
		}
	}
	if p.held, err = x.loadHeld(ctx, p.id); err != nil {
		return err
	}
	maps.DeleteFunc(p.held, func(id dto.ID, _ time.Time) bool { return now[id] != nil || rows[id] == nil })
	for _, r := range rows {
		if now[r.ID] == nil && r.ID != p.id && x.onDisk(r) && covers(r) {
			p.missing = append(p.missing, r)
		}
	}
	slices.SortFunc(p.missing, func(a, b *store.ScanRow) int { return strings.Compare(a.Path, b.Path) })

	if err := x.s.Store.Save(ctx, p.added...); err != nil {
		return fmt.Errorf("neue Einträge nicht gespeichert: %w", err)
	}
	updated, err := x.reshape(ctx, changed)
	if err != nil {
		return err
	}
	if err := x.settleVersions(ctx, p, versions); err != nil {
		return err
	}
	x.publish(event.ItemsChanged{Added: p.added, Updated: updated, Reason: event.ReasonImport})
	if len(p.added)+len(changed)+len(p.missing) > 0 {
		x.s.Log.Info("Ordner abgeglichen", "pfad", p.path, "neu", len(p.added), "geändert", len(changed), "verschwunden", len(p.missing), "gesamt", len(all))
	}
	p.successors(now)
	p.units = slices.DeleteFunc(p.units, func(u *unit) bool { return len(u.jobs) == 0 && !u.moved })
	return nil
}

// onDisk: Nur was eine Datei oder ein Ordner war, kann von der Platte verschwinden. Virtuelle Staffeln, fehlende Folgen,
// Einträge anderer Server und Arten, die dieser Server nicht kennt, bleiben unberührt.
func (x *scanner) onDisk(r *store.ScanRow) bool {
	return r.Path != "" && fromFile(r.Path) && !r.Remote && r.Kind != "" &&
		!slices.Contains([]store.Kind{dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserView, dto.BaseItemKindChannel}, r.Kind)
}

// shape ist, was die Auflösung an einem vorhandenen Eintrag bestimmt (UpdateFromResolvedItem und die Verwandtschaft).
type shape struct {
	parent, owner, primary, series, season dto.ID
	extra                                  dto.ExtraType
	name                                   string
	mixed                                  bool
	parts, versions                        []string
	video                                  dto.VideoType
}

func (a shape) same(b shape) bool {
	return a.parent == b.parent && a.owner == b.owner && a.primary == b.primary && a.series == b.series && a.season == b.season && a.extra == b.extra &&
		a.name == b.name && a.mixed == b.mixed && a.video == b.video && slices.Equal(a.parts, b.parts) && slices.Equal(a.versions, b.versions)
}

func (x *scanner) shape(r *store.ScanRow) shape {
	return shape{parent: r.ParentID, owner: r.OwnerID, primary: r.PrimaryVersionID, series: r.SeriesID, season: r.SeasonID, extra: dto.V(r.ExtraType),
		name: r.Name, mixed: r.IsInMixedFolder, parts: r.Data.AdditionalParts, versions: r.Data.LocalAlternateVersions, video: r.Data.VideoType}
}

// want ist die Gestalt, die der Eintrag haben soll.
func (f *found) want(r *store.ScanRow) shape {
	i := f.node.Item
	w := shape{parent: i.ParentID, owner: i.OwnerID, primary: i.PrimaryVersionID, series: i.SeriesID, season: i.SeasonID, extra: dto.V(i.ExtraType),
		name: r.Name, mixed: i.IsInMixedFolder, parts: i.Data.AdditionalParts, versions: i.Data.LocalAlternateVersions, video: i.Data.VideoType}
	if w.primary.IsEmpty() && r.PrimaryVersionID != r.OwnerID {
		w.primary = r.PrimaryVersionID // von Hand verbunden
	}
	if w.series.IsEmpty() {
		w.series = r.SeriesID
	}
	if w.season.IsEmpty() {
		w.season = r.SeasonID // virtuelle Staffel
	}
	if f.role == roleExtra {
		if w.extra == dto.ExtraTypeUnknown && r.ExtraType != nil {
			w.extra = *r.ExtraType
		}
		// Nur Namen, die der Server selbst vergeben hat, darf er ändern.
		if i.Name != "" && slices.Contains(f.names, r.Name) {
			w.name = i.Name
		}
	}
	return w
}

func (x *scanner) reshape(ctx context.Context, changed []*found) ([]*store.Item, error) {
	var all []*store.Item
	for part := range slices.Chunk(changed, 200) {
		ids, by := make([]dto.ID, len(part)), make(map[dto.ID]*found, len(part))
		for n, f := range part {
			ids[n], by[f.node.Item.ID] = f.node.Item.ID, f
		}
		items, err := x.s.Store.Items(ctx, ids, store.LoadAll)
		if err != nil {
			return nil, err
		}
		for _, i := range items {
			f := by[i.ID]
			w := f.want(&store.ScanRow{Name: i.Name, PrimaryVersionID: i.PrimaryVersionID, OwnerID: i.OwnerID, SeriesID: i.SeriesID, SeasonID: i.SeasonID, ExtraType: i.ExtraType})
			if i.PrimaryVersionID != w.primary {
				i.PresentationUniqueKey = "" // eine Fassung erscheint als ihre Hauptfassung
			}
			i.ParentID, i.OwnerID, i.PrimaryVersionID, i.SeriesID, i.SeasonID, i.IsInMixedFolder = w.parent, w.owner, w.primary, w.series, w.season, w.mixed
			i.ExtraType = dto.NonZero(w.extra)
			if w.name != i.Name && !i.IsLockedField(dto.MetadataFieldName) {
				i.Name, i.SortName = w.name, ""
			}
			if i.IsVideo() {
				i.Data.AdditionalParts, i.Data.LocalAlternateVersions, i.Data.VideoType = w.parts, w.versions, w.video
			}
		}
		if err := x.save(ctx, items...); err != nil {
			return nil, err
		}
		all = append(all, items...)
	}
	return all, nil
}

// stale prüft, ob Metadaten zu holen sind: nie geholt, Mediendatei oder Beilagen geändert, Bild verschwunden, Frist abgelaufen.
func (x *scanner) stale(p *plan, f *found, r *store.ScanRow, images []string) (need, file bool) {
	i := f.node.Item
	if i.Kind == dto.BaseItemKindPlaylistsFolder {
		return false, false
	}
	if !i.IsFolder && !i.DateModified.IsZero() {
		file = i.DateModified.Sub(r.DateModified.Time).Abs() > time.Second // die Größe zählt nicht: aus alten Versionen steht sie gerundet in der Datenbank
	}
	if file || r.DateLastRefreshed.IsZero() {
		return true, file
	}
	meta := []string{x.s.Config.Metadata()}
	beside := func(have, want []string) bool {
		have = slices.DeleteFunc(slices.Clone(have), func(p string) bool { return resolve.Within(p, meta) })
		return !sameSet(have, want)
	}
	switch {
	case i.IsVideo() && (beside(r.Data.SubtitleFiles, i.Data.SubtitleFiles) || beside(r.Data.AudioFiles, i.Data.AudioFiles)),
		i.IsAudio() && beside(r.Data.LyricFiles, i.Data.LyricFiles):
		return true, false
	}
	// Die Uhr eines Netzlaufwerks darf etwas nachgehen.
	if t := f.node.Touched; t.After(r.DateLastSaved.Time) && t.After(p.since.Add(-5*time.Minute)) {
		return true, false
	}
	if d := p.opts.AutomaticRefreshIntervalDays; d > 0 && p.start.Sub(r.DateLastRefreshed.Time) >= time.Duration(d)*24*time.Hour {
		return true, false
	}
	return slices.ContainsFunc(images, func(b string) bool { _, err := os.Stat(b); return errors.Is(err, fs.ErrNotExist) }), false
}

// successors merkt sich, welcher Eintrag an die Stelle eines verschwundenen tritt, damit Sammlungen und Wiedergabelisten
// weiter stimmen: derselbe Pfad mit anderer Art oder die Fassung, die jetzt Hauptfassung ist.
func (p *plan) successors(now map[dto.ID]*found) {
	if len(p.missing) == 0 {
		return
	}
	gone, byPath := map[dto.ID]*store.ScanRow{}, map[string]dto.ID{}
	for _, r := range p.missing {
		gone[r.ID] = r
	}
	for id, f := range now {
		if f.role == roleChild {
			byPath[f.node.Item.Path] = id
		}
	}
	for _, r := range p.missing {
		if id, ok := byPath[r.Path]; ok {
			p.successor[r.ID] = id
		} else if !r.PrimaryVersionID.IsEmpty() && gone[r.PrimaryVersionID] == nil {
			p.successor[r.ID] = r.PrimaryVersionID
		}
		// Auch Folgen einer verkürzten Serie sind neu zu ordnen.
		if !r.SeriesID.IsEmpty() && gone[r.SeriesID] == nil {
			p.unitOf(r.SeriesID, dto.BaseItemKindSeries).moved = true
		}
	}
	for _, r := range p.rows {
		if old := gone[r.PrimaryVersionID]; old != nil && r.OwnerID == old.ID && now[r.ID] != nil {
			head := now[r.ID].node.Item
			if _, ok := p.successor[old.ID]; !ok {
				p.successor[old.ID] = head.ID
				if !head.PrimaryVersionID.IsEmpty() {
					p.successor[old.ID] = head.PrimaryVersionID
				}
			}
		}
	}
}

func (p *plan) unitOf(head dto.ID, kind store.Kind) *unit {
	if n := slices.IndexFunc(p.units, func(u *unit) bool { return u.head == head }); n >= 0 {
		return p.units[n]
	}
	u := &unit{head: head, kind: kind}
	p.units = append(p.units, u)
	return u
}

// settleVersions verknüpft Hauptfassungen mit ihren Fassungen. Wer bisher selbst Hauptfassung war, tritt zurück.
func (x *scanner) settleVersions(ctx context.Context, p *plan, heads map[dto.ID]*found) error {
	for id, f := range heads {
		for _, v := range f.node.Versions {
			if r := p.rows[v.Item.ID]; r != nil && r.PrimaryVersionID.IsEmpty() {
				if err := x.handOver(ctx, r.ID, id); err != nil {
					return err
				}
			}
		}
		if err := x.relink(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// relink schreibt die Verknüpfungen einer Hauptfassung nach dem Stand der Fassungen.
func (x *scanner) relink(ctx context.Context, primary dto.ID) error {
	return x.link(ctx, primary, func() ([]store.Link, error) {
		local, err := x.s.Store.LocalVersions(ctx, primary)
		if err != nil {
			return nil, err
		}
		linked, err := x.s.Store.LinkedVersions(ctx, primary)
		if err != nil {
			return nil, err
		}
		var l []store.Link
		for _, id := range local {
			l = append(l, store.Link{ItemID: id, Type: store.LinkLocalAlternateVersion})
		}
		for _, id := range linked {
			l = append(l, store.Link{ItemID: id, Type: store.LinkLinkedAlternateVersion})
		}
		return l, nil
	})
}

// link ersetzt die Verknüpfungen eines Videos unter seiner Sperre: Wer es gerade auffrischt, speichert sonst die alten zurück.
func (x *scanner) link(ctx context.Context, id dto.ID, want func() ([]store.Link, error)) error {
	defer x.s.Lock(id)()
	l, err := want()
	if err != nil {
		return err
	}
	i, err := x.s.Store.Item(ctx, id)
	if err != nil || i == nil || slices.Equal(i.Links, l) {
		return err
	}
	i.Links, i.DateLastSaved = l, dto.At(x.now())
	return x.s.Store.Save(ctx, i)
}

// handOver übergibt an einen anderen Eintrag, was an einem hängt: von Hand verbundene Fassungen, Sammlungen und Wiedergabelisten.
func (x *scanner) handOver(ctx context.Context, from, to dto.ID) error {
	linked, err := x.s.Store.LinkedVersions(ctx, from)
	if err != nil {
		return err
	}
	if len(linked) > 0 {
		items, err := x.s.Store.Items(ctx, linked, store.LoadAll)
		if err != nil {
			return err
		}
		for _, i := range items {
			i.PrimaryVersionID, i.PresentationUniqueKey = to, ""
			if i.ID == to {
				i.PrimaryVersionID = dto.EmptyID
			}
		}
		if err := x.save(ctx, items...); err != nil {
			return err
		}
		if err := x.relink(ctx, to); err != nil {
			return err
		}
	}
	if err := x.link(ctx, from, func() ([]store.Link, error) { return nil, nil }); err != nil {
		return err
	}
	return x.reroute(ctx, from, to)
}

// reroute lässt Sammlungen und Wiedergabelisten auf einen anderen Eintrag zeigen (RerouteLinkedChildren) und speichert sie, damit
// auch ihre Dateien stimmen. Das geschieht unter ihrer Sperre: Wer sie gerade auffrischt, speichert sonst die alten Verweise zurück.
func (x *scanner) reroute(ctx context.Context, from, to dto.ID) error {
	if from == to || from.IsEmpty() || to.IsEmpty() {
		return nil
	}
	parents, err := x.s.Store.LinkParents(ctx, from, store.Load{}, dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist)
	if err != nil {
		return err
	}
	return x.s.EditAll(ctx, idsOf(parents), event.ReasonEdit, func(i *store.Item) (bool, error) { return replaceLink(i, from, to), nil })
}

// replaceLink ersetzt einen Verweis. Steht das neue Ziel schon in der Liste, fällt der alte weg.
func replaceLink(i *store.Item, from, to dto.ID) bool {
	is := func(id dto.ID) func(store.Link) bool {
		return func(l store.Link) bool { return l.ItemID == id && l.Type == store.LinkManual }
	}
	if !slices.ContainsFunc(i.Links, is(from)) {
		return false
	}
	i.Links = slices.Clone(i.Links)
	if slices.ContainsFunc(i.Links, is(to)) {
		i.Links = slices.DeleteFunc(i.Links, is(from))
		return true
	}
	for n := range i.Links {
		if is(from)(i.Links[n]) {
			i.Links[n].ItemID = to
		}
	}
	return true
}

// refreshAll frischt auf, was plan gefunden hat, begrenzt gleichzeitig (LibraryMetadataRefreshConcurrency).
func (x *scanner) refreshAll(ctx context.Context, plans []*plan, progress func(float64)) error {
	b, err := x.newBars(ctx, plans, progress)
	if err != nil {
		return err
	}
	defer b.finish()
	for _, late := range []bool{false, true} {
		var wg sync.WaitGroup
		slots := make(chan struct{}, x.workers())
		for _, p := range plans {
			for _, u := range p.units {
				if u.late != late || ctx.Err() != nil {
					continue
				}
				slots <- struct{}{}
				wg.Go(func() {
					defer func() { <-slots }()
					defer rescue.Log(x.s.Log, "Auffrischen") // refreshUnit fängt das meiste selbst
					x.refreshUnit(ctx, p, u, func() { b.step(p) })
				})
			}
		}
		wg.Wait()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, p := range plans {
		if !p.partial && !p.failed.Load() {
			if err := x.scanned(ctx, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// lastScan ist der Beginn des letzten vollständigen Scans eines Ordners.
func (x *scanner) lastScan(ctx context.Context, top dto.ID) (time.Time, error) {
	v, err := x.s.Store.Setting(ctx, "scan.last:"+top.String())
	if err != nil || v == "" {
		return time.Time{}, err
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t, nil
}

func (x *scanner) scanned(ctx context.Context, p *plan) error {
	return x.s.Store.SetSetting(ctx, "scan.last:"+p.id.String(), p.start.UTC().Format(time.RFC3339))
}

func (x *scanner) logErr(msg string, i *store.Item, err error) {
	if !errors.Is(err, context.Canceled) {
		x.s.Log.Error(msg, slog.String("name", i.Name), slog.String("pfad", i.Path), slog.Any("fehler", err))
	}
}
