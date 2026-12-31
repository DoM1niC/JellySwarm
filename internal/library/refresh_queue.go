package library

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// refreshQueue ist die Warteschlange für Aktualisierungen; ein Eintrag nach dem anderen, von Hand Angefordertes zuerst.
type refreshQueue struct {
	mu      sync.Mutex
	items   []queued
	running bool
	active  map[dto.ID]float64 // Fortschritt laufender Einträge
}

type queued struct {
	id dto.ID
	o  RefreshOptions
}

func (q *refreshQueue) init() { q.active = map[dto.ID]float64{} }

func (q *refreshQueue) add(n queued) (start bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	at := len(q.items)
	if !n.o.Automated {
		if k := slices.IndexFunc(q.items, func(o queued) bool { return o.o.Automated }); k >= 0 {
			at = k
		}
	}
	q.items = slices.Insert(q.items, at, n)
	start = !q.running
	q.running = true
	return start
}

func (q *refreshQueue) next() (queued, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		q.running = false
		return queued{}, false
	}
	n := q.items[0]
	q.items = slices.Delete(q.items, 0, 1)
	q.active[n.id] = 0
	return n, true
}

// QueueRefresh stellt eine Aktualisierung in die Warteschlange (QueueRefresh); bei Ordnern mit allem darunter, wenn o.Recursive gesetzt ist.
func (s *Service) QueueRefresh(id dto.ID, o RefreshOptions) {
	x := &s.metadata
	if x.base.Err() != nil || !x.queue.add(queued{id, o}) {
		return
	}
	x.wg.Go(func() {
		for {
			n, ok := x.queue.next()
			if !ok {
				return
			}
			if x.base.Err() == nil {
				s.work(x.base, n)
			}
			x.queue.mu.Lock()
			delete(x.queue.active, n.id)
			x.queue.mu.Unlock()
		}
	})
}

// RefreshProgress liefert den Stand der Aktualisierung eines Eintrags: Prozent (nil = keine) und „Active“, „Queued“ oder „Idle“.
func (s *Service) RefreshProgress(id dto.ID) (percent *float64, status string) {
	q := &s.metadata.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if p, ok := q.active[id]; ok {
		return &p, "Active"
	}
	if slices.ContainsFunc(q.items, func(n queued) bool { return n.id == id }) {
		return nil, "Queued"
	}
	return nil, "Idle"
}

func (s *Service) work(ctx context.Context, n queued) {
	defer rescue.Log(s.Log, "Aktualisieren von "+n.id.String())
	i, err := s.Store.Item(ctx, n.id)
	if err != nil || i == nil {
		if err != nil && ctx.Err() == nil {
			s.Log.Warn("Eintrag nicht lesbar", "eintrag", n.id.String(), "fehler", err)
		}
		return
	}
	q, shown := &s.metadata.queue, 0.0
	defer func() { s.Bus.Publish(event.RefreshProgress{Item: i, Percent: -1}) }()
	s.Bus.Publish(event.RefreshProgress{Item: i})
	t := &treeRefresh{s: s, o: n.o, progress: func(p float64) {
		q.mu.Lock()
		more := p >= shown+1 && p < 100
		if more {
			shown, q.active[i.ID] = p, p
		}
		q.mu.Unlock()
		if more {
			s.Bus.Publish(event.RefreshProgress{Item: i, Percent: p})
		}
	}}
	if n.o.Recursive && s.look(ctx, i) { // Neues und Verschwundenes zuerst
		now, err := s.Store.Item(ctx, n.id)
		if err != nil || now == nil {
			return
		}
		i = now
	}
	t.run(ctx, i, 0, 100)
}

// look liest einen Ordner neu ein (ValidateChildren). Läuft gerade ein Scan, bemerkt er Änderungen selbst.
func (s *Service) look(ctx context.Context, i *store.Item) bool {
	x := &s.scanner
	l, err := x.current()
	if err != nil {
		return false
	}
	type part struct {
		folder dto.ID
		path   string
	}
	var parts []part
	if i.Kind == dto.BaseItemKindCollectionFolder {
		for _, f := range l.folders {
			if slices.Contains(i.Data.PhysicalFolderIds, f.id) {
				parts = append(parts, part{f.id, f.path})
			}
		}
	} else if f := l.at(i.Path); i.IsFolder && fromFile(i.Path) && f != nil {
		parts = append(parts, part{f.id, i.Path})
	}
	if len(parts) == 0 {
		return false
	}
	select {
	case x.busy <- struct{}{}:
	default:
		return false
	}
	defer func() { <-x.busy }()
	for _, p := range parts {
		if err := x.changed(ctx, p.folder, []string{p.path}); err != nil && ctx.Err() == nil {
			s.Log.Error("Ordner nicht eingelesen, der Bestand bleibt unverändert", "pfad", p.path, "fehler", err)
		}
	}
	return true
}

// treeRefresh aktualisiert einen Eintrag und, wenn gewünscht, alles darunter.
type treeRefresh struct {
	s        *Service
	o        RefreshOptions
	mu       sync.Mutex
	at       float64
	progress func(float64)
}

func (t *treeRefresh) step(part float64) {
	t.mu.Lock()
	t.at += part
	at := t.at
	t.mu.Unlock()
	t.progress(at)
}

// one aktualisiert einen einzelnen Eintrag und meldet, was sich geändert hat.
func (t *treeRefresh) one(ctx context.Context, i *store.Item, o RefreshOptions) event.Reason {
	if ctx.Err() != nil {
		return 0
	}
	r, err := t.s.Refresh(ctx, i, o)
	if err != nil {
		if ctx.Err() == nil {
			t.s.Log.Error("Metadaten nicht aktualisiert", "eintrag", i.Name, "pfad", i.Path, "fehler", err)
		}
		return 0
	}
	if r != 0 {
		t.s.updated(ctx, r, i)
	}
	return r
}

// run verteilt den Anteil part am Fortschritt auf den Eintrag und seinen Inhalt.
func (t *treeRefresh) run(ctx context.Context, i *store.Item, depth int, part float64) {
	o := t.o
	if depth > 0 {
		o.Identify, o.inside = nil, false
	}
	if !o.Recursive || depth > 32 || !i.IsFolder && !i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason) {
		t.one(ctx, i, o)
		t.owned(ctx, i, o)
		t.step(part)
		return
	}
	own := part * 0.05
	album, done := i.Kind == dto.BaseItemKindMusicAlbum, o.inside && depth == 0
	if !album && !done { // ein Album ergibt sich aus seinen Titeln
		t.one(ctx, i, o)
		t.owned(ctx, i, o)
	}
	t.step(own)
	children, err := t.children(ctx, i)
	if err != nil {
		if ctx.Err() == nil {
			t.s.Log.Error("Inhalt nicht lesbar", "eintrag", i.Name, "fehler", err)
		}
		t.step(part - own)
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(cap(t.s.metadata.limit), 1))
	if depth > 1 {
		slots = make(chan struct{}, 2)
	}
	each := (part - own) / float64(max(len(children), 1))
	if len(children) == 0 {
		t.step(part - own)
	}
	for _, c := range children {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			defer rescue.Log(t.s.Log, "Aktualisieren von "+c.ID.String())
			t.run(ctx, c, depth+1, each)
		})
	}
	wg.Wait()
	switch i.Kind {
	case dto.BaseItemKindMusicAlbum:
		if done { // nur noch, was sich aus den Titeln ergibt
			o.Metadata, o.Images, o.ReplaceAllMetadata, o.ReplaceAllImages, o.RemoveOldMetadata = dto.MetadataRefreshModeDefault, dto.MetadataRefreshModeDefault, false, false, false
		}
		t.one(ctx, i, o)
		t.owned(ctx, i, o)
	case dto.BaseItemKindSeries:
		lib := t.s.libraryOptions(ctx, i)
		b := &batch{x: &t.s.scanner, p: &plan{opts: lib}, step: func() {}, changed: map[dto.ID]*store.Item{}, seasons: map[dto.ID]*store.Item{}}
		if err := b.finishSeries(ctx, i.ID); err != nil && ctx.Err() == nil {
			t.s.Log.Error("Staffeln nicht geordnet", "serie", i.Name, "fehler", err)
		}
		if len(b.changed) > 0 {
			l := make([]*store.Item, 0, len(b.changed))
			for _, c := range b.changed {
				l = append(l, c)
			}
			t.s.Bus.Publish(event.ItemsChanged{Updated: l, Reason: b.reason})
		}
		t.one(ctx, i, RefreshOptions{Metadata: dto.MetadataRefreshModeValidationOnly, Images: dto.MetadataRefreshModeValidationOnly, Automated: true})
	}
}

// children liefert, was mit einem Ordner aktualisiert wird; bei Serien zuerst die Staffeln. Fehlende Folgen, die länger als 30 Tage her sind,
// ändern sich nicht mehr.
func (t *treeRefresh) children(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	switch i.Kind {
	case dto.BaseItemKindCollectionFolder:
		return t.s.Store.Items(ctx, i.Data.PhysicalFolderIds, store.LoadAll)
	case dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist:
		return nil, nil
	case dto.BaseItemKindMusicArtist:
		if byName(i) { // die Ordner-Künstler seiner Alben
			q := store.NewQuery(nil)
			q.IncludeTypes, q.ArtistIDs = []store.Kind{dto.BaseItemKindMusicAlbum}, []dto.ID{i.ID}
			l, _, err := t.s.Store.Find(ctx, q, store.LoadAll)
			return l, err
		}
	}
	l, err := t.s.Store.ChildrenOf(ctx, i.ID, store.LoadAll)
	if err != nil {
		return nil, err
	}
	all := t.o.ReplaceAllMetadata || t.o.Metadata == dto.MetadataRefreshModeFullRefresh
	l = slices.DeleteFunc(l, func(c *store.Item) bool {
		return !all && c.Kind == dto.BaseItemKindEpisode && c.Path == "" && !c.PremiereDate.IsZero() && time.Since(c.PremiereDate.Time) > 30*24*time.Hour
	})
	rank := func(c *store.Item) int {
		if c.Kind == dto.BaseItemKindSeason {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(l, func(a, b *store.Item) int { return cmp.Compare(rank(a), rank(b)) })
	return l, nil
}

// owned aktualisiert Extras, Teile und Fassungen, wenn alles neu geholt werden soll; sonst reicht, was updated weitergibt.
func (t *treeRefresh) owned(ctx context.Context, i *store.Item, o RefreshOptions) {
	if i.IsFolder && i.Kind != dto.BaseItemKindSeries && i.Kind != dto.BaseItemKindSeason || !i.OwnerID.IsEmpty() {
		return
	}
	l, err := t.s.Store.Owned(ctx, i.ID)
	if err != nil {
		if ctx.Err() == nil {
			t.s.Log.Warn("Extras nicht lesbar", "eintrag", i.Name, "fehler", err)
		}
		return
	}
	o.Identify = nil
	for _, c := range l {
		t.one(ctx, c, o)
	}
}
