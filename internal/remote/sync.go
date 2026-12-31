package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

const (
	revision  = "1"  // erhöhen, wenn sich die Übersetzung ändert: Dann wird alles neu geholt
	pageSize  = 1000 // Einträge je Seite der Bestandsliste
	batchSize = 100  // Einträge je Abruf der Einzelheiten
	parallel  = 2    // gleichzeitige Abrufe, damit der andere Server nicht leidet
	massCount = 50   // verschwinden so viele Einträge und mehr als ein Fünftel, muss der nächste Abgleich es bestätigen
	massPart  = 5
)

const detailFields = "AirTime,CustomRating,Chapters,DateCreated,DateLastMediaAdded,DisplayOrder,Genres,Height,LocalTrailerCount,MediaSources,MediaStreams,OriginalTitle,Overview,ParentId," +
	"Path,People,PrimaryImageAspectRatio,ProductionLocations,ProviderIds,RemoteTrailers,Settings,SortName,SpecialFeatureCount,Studios,Taglines,Tags,Trickplay,Width"

// Tasks sind die geplanten Aufgaben des Verbunds.
func (s *Service) Tasks() []tasks.Task {
	return []tasks.Task{{
		Key: "InstantRemoteSync", Class: "Instant.Remote.SyncTask", Category: "Library",
		Name: "Verbundene Server abgleichen", Description: "Übernimmt neue, geänderte und entfernte Titel verbundener Server.",
		Triggers: []dto.TaskTriggerInfo{tasks.Startup(), tasks.Every(30 * time.Minute)},
		Run:      s.SyncAll,
	}}
}

// SyncAll gleicht alle verbundenen Server nacheinander ab.
func (s *Service) SyncAll(ctx context.Context, progress func(percent float64)) error {
	if err := s.tend(ctx); err != nil {
		return err
	}
	l := s.Servers()
	if len(l) == 0 {
		return nil
	}
	if err := s.Store.ForgetRemoteLinks(ctx); err != nil {
		return err
	}
	for n, x := range l {
		if err := s.Sync(ctx, x.ID, func(p float64) { progress((float64(n)*100 + p) / float64(len(l))) }); ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil {
			s.Log.Warn("Server nicht abgeglichen", "server", x.Name, "fehler", err)
		}
	}
	return nil
}

// SyncLater gleicht einen Server im Hintergrund ab.
func (s *Service) SyncLater(id dto.ID) {
	s.background(func(ctx context.Context) {
		if err := s.Sync(ctx, id, func(float64) {}); err != nil && ctx.Err() == nil {
			s.Log.Warn("Server nicht abgeglichen", "server", id, "fehler", err)
		}
	})
}

func (s *Service) lock(id dto.ID) (unlock func()) {
	m, _ := s.busy.LoadOrStore(id, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}

// Sync gleicht einen Server ab. Der Stand der Verbindung steht danach in LastSync und LastError.
func (s *Service) Sync(ctx context.Context, id dto.ID, progress func(percent float64)) error {
	defer s.lock(id)()
	x := s.Server(id)
	if x == nil {
		return nil // inzwischen getrennt
	}
	err := rescue.Call(s.Log, "Abgleich mit "+x.Name, func() error { return (&run{s: s, x: x, progress: progress}).all(ctx) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e := s.change(ctx, id, func(x *store.RemoteServer) {
		if x.LastError = ""; err != nil {
			x.LastError = err.Error()
		} else {
			x.LastSync = dto.Now()
		}
	}); e != nil && !errors.Is(e, ErrUnknown) {
		return e
	}
	return err
}

// libraries fragt die Bibliotheken ab, die der Benutzer dort sieht. Eigene Namen und Ausblendungen bleiben.
func (s *Service) libraries(ctx context.Context, x *store.RemoteServer) ([]store.RemoteLibrary, error) {
	views, err := s.views(ctx, x)
	if err != nil {
		return nil, err
	}
	var l []store.RemoteLibrary
	for _, v := range views {
		b := store.RemoteLibrary{ID: v.Id, Name: v.Name, Type: string(dto.V(v.CollectionType))}
		if n := slices.IndexFunc(x.Libraries, func(o store.RemoteLibrary) bool { return o.ID == v.Id }); n >= 0 {
			b.Title, b.Hidden = x.Libraries[n].Title, x.Libraries[n].Hidden
		}
		l = append(l, b)
	}
	return l, nil
}

func (s *Service) views(ctx context.Context, x *store.RemoteServer) ([]dto.BaseItemDto, error) {
	var r dto.BaseItemDtoQueryResult
	if err := s.call(ctx, x, "GET", "/UserViews", url.Values{"userId": {x.UserID.String()}, "includeHidden": {"true"}}, nil, &r, ""); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(r.Items, func(d dto.BaseItemDto) bool { return d.Type != dto.BaseItemKindCollectionFolder }), nil
}

// run ist ein laufender Abgleich.
type run struct {
	s        *Service
	x        *store.RemoteServer
	progress func(float64)

	mu      sync.Mutex
	have    map[string]store.RemoteLink // Kennung dort → was hier schon ist
	seen    map[string]bool             // was es dort noch gibt
	partial bool                        // eine Liste war unvollständig, also nichts entfernen
	fresh   int                         // neu oder geändert
	added   []*store.Item
	updated []*store.Item
	named   map[store.Kind]map[string]bool
	scores  map[dto.ID]*store.Item // Serien und Staffeln, von denen Folgen die Altersfreigabe erben
	sets    []dto.ID               // Sammlungen (Kennung dort)
	stale   bool                   // Sammlungen neu verknüpfen
}

func (r *run) all(ctx context.Context) error {
	s := r.s
	links, err := s.Store.RemoteLinks(ctx, r.x.ID)
	if err != nil {
		return err
	}
	r.have, r.seen, r.scores = make(map[string]store.RemoteLink, len(links)), map[string]bool{}, map[dto.ID]*store.Item{}
	r.named = map[store.Kind]map[string]bool{}
	for _, l := range links {
		r.have[l.Key] = l
	}
	if !r.x.Enabled {
		return s.drop(ctx, r.x, func(string) bool { return true })
	}
	if err := s.Store.FixRemoteKeys(ctx, r.x.ID); err != nil {
		return err
	}
	c := *r.x
	i, err := s.identify(ctx, &c)
	if err != nil {
		return err
	}
	if id, _ := dto.ParseID(i.Id); id.String() != r.x.ServerID {
		return errors.New("Unter der Adresse antwortet ein anderer Server als bisher")
	}
	libs, err := s.libraries(ctx, r.x)
	if err != nil {
		return err
	}
	if err := s.change(ctx, r.x.ID, func(x *store.RemoteServer) { x.Libraries, x.Version, x.Instant = libs, i.Version, c.Instant }); err != nil {
		return err
	}
	r.x = s.Server(r.x.ID)
	views, err := s.views(ctx, r.x)
	if err != nil {
		return err
	}
	libs = slices.DeleteFunc(slices.Clone(libs), func(b store.RemoteLibrary) bool { return b.Hidden })
	for n, b := range libs {
		step := func(p float64) { r.progress((float64(n) + p) * 95 / float64(len(libs))) }
		k := slices.IndexFunc(views, func(d dto.BaseItemDto) bool { return d.Id == b.ID })
		if k < 0 {
			continue
		}
		if err := r.library(ctx, b, &views[k], step); err != nil {
			return fmt.Errorf("Bibliothek „%s“: %w", b.Name, err)
		}
	}
	if err := r.collections(ctx); err != nil {
		return err
	}
	if err := r.addNames(ctx); err != nil {
		return err
	}
	if err := r.prune(ctx); err != nil {
		return err
	}
	r.publish()
	r.progress(100)
	if r.fresh > 0 {
		s.Log.Info("Server abgeglichen", "server", r.x.Name, "neu_oder_geändert", r.fresh)
	}
	return nil
}

// publish meldet den Clients, was sich geändert hat, bei großen Mengen nur die Bibliotheken.
func (r *run) publish() {
	few := func(l []*store.Item) []*store.Item {
		if len(l) <= 500 {
			return l
		}
		return slices.DeleteFunc(slices.Clone(l), func(i *store.Item) bool { return i.Kind != dto.BaseItemKindCollectionFolder })
	}
	if e := (event.ItemsChanged{Added: few(r.added), Updated: few(r.updated), Reason: event.ReasonImport}); len(e.Added)+len(e.Updated) > 0 {
		r.s.Bus.Publish(e)
	}
}

const (
	libraryKey = "library:"
	folderKey  = "folder:"
)

// top legt Bibliothek und Medienordner an. Beide sehen aus wie die eines eigenen Ordners, damit Rechte und Ansichten ohne Sonderfälle gelten.
func (r *run) top(ctx context.Context, b store.RemoteLibrary, view *dto.BaseItemDto) (folder dto.ID, err error) {
	s, x := r.s, r.x
	root, err := s.Library.Root(ctx)
	if err != nil {
		return folder, err
	}
	user, err := s.Library.UserRoot(ctx)
	if err != nil {
		return folder, err
	}
	name := cmp.Or(b.Title, b.Name)
	if b.Title == "" { // Gleichnamige Bibliotheken unterscheiden
		all, err := s.Store.Children(ctx, user.ID)
		if err != nil {
			return folder, err
		}
		own := localID(x, libraryKey+b.ID.String())
		if slices.ContainsFunc(all, func(i *store.Item) bool { return i.ID != own && strings.EqualFold(i.Name, b.Name) }) {
			name = b.Name + " (" + x.Name + ")"
		}
	}
	// Reihenfolge wie beim Anlegen: Der Medienordner findet seine Bibliothek über die Pfade.
	make := func(key string, kind store.Kind, parent dto.ID) *store.Item {
		return &store.Item{ID: localID(x, key+b.ID.String()), Kind: kind, ParentID: parent, Name: name, Path: address(x, "/"+strings.TrimSuffix(key, ":")+"/"+b.ID.String()),
			IsFolder: true, MediaType: dto.MediaTypeUnknown}
	}
	c, f := make(libraryKey, dto.BaseItemKindCollectionFolder, user.ID), make(folderKey, dto.BaseItemKindFolder, root.ID)
	c.Data.CollectionType, c.Data.PhysicalLocationsList, c.Data.PhysicalFolderIds = b.Type, []string{c.Path, f.Path}, []dto.ID{f.ID}
	c.Images = images(x, view)
	for _, i := range []*store.Item{c, f} {
		key := libraryKey
		if i == f {
			key = folderKey
		}
		i.SetRemote(x.ID, key+b.ID.String())
		r.seen[key+b.ID.String()] = true
		etag := revision + dto.MD5ID(name+b.Type+view.ImageTags["Primary"]).String()
		old, ok := r.have[key+b.ID.String()]
		if ok && old.Etag == etag {
			continue
		}
		i.DateCreated, i.DateModified, i.DateLastSaved, i.DateLastRefreshed = dto.Now(), dto.Now(), dto.Now(), dto.Now()
		if prev, err := s.Store.Item(ctx, i.ID); err != nil {
			return folder, err
		} else if prev != nil {
			i.DateCreated = prev.DateCreated
			r.updated = append(r.updated, i)
		} else {
			r.added = append(r.added, i)
		}
		if err := s.Store.Save(ctx, i); err != nil {
			return folder, err
		}
		if err := s.Store.SaveRemoteLinks(ctx, store.RemoteLink{ItemID: i.ID, Server: x.ID, Key: key + b.ID.String(), Etag: etag}); err != nil {
			return folder, err
		}
	}
	return f.ID, nil
}

// entry ist eine Zeile der Bestandsliste.
type entry struct {
	Id       dto.ID
	Etag     string
	Type     dto.BaseItemKind
	ParentId *dto.ID
}

// library gleicht eine Bibliothek ab: erst eine schlanke Liste mit Prüfwerten, dann Einzelheiten nur zu dem, was neu oder anders ist.
func (r *run) library(ctx context.Context, b store.RemoteLibrary, view *dto.BaseItemDto, step func(float64)) error {
	folder, err := r.top(ctx, b, view)
	if err != nil {
		return err
	}
	all := map[dto.ID]entry{}
	total := 0
	for start := 0; ; {
		var page struct {
			Items            []entry
			TotalRecordCount int
		}
		q := url.Values{"userId": {r.x.UserID.String()}, "parentId": {b.ID.String()}, "recursive": {"true"}, "fields": {"Etag,ParentId"}, "enableImages": {"false"},
			"enableUserData": {"false"}, "collapseBoxSetItems": {"false"}, "sortBy": {"DateCreated,SortName"}, "startIndex": {strconv.Itoa(start)}, "limit": {strconv.Itoa(pageSize)}}
		if err := r.s.call(ctx, r.x, "GET", "/Items", q, nil, &page, ""); err != nil {
			return err
		}
		for _, e := range page.Items {
			all[e.Id] = e
		}
		start += len(page.Items)
		total = page.TotalRecordCount
		if len(page.Items) == 0 || start >= total {
			break
		}
	}
	if len(all) < total { // beim Blättern verrutscht, weil sich der Bestand gerade ändert
		r.partial = true
	}

	dropRoots(all)
	prefix := revision + b.ID.String()[:8] + ":"
	var changed []entry
	for id, e := range all {
		if !slices.Contains(kinds, e.Type) {
			continue
		}
		r.seen[id.String()] = true
		if e.Type == dto.BaseItemKindBoxSet {
			r.sets = append(r.sets, id)
		}
		if old, ok := r.have[id.String()]; !ok || old.Etag != prefix+e.Etag || e.Etag == "" {
			changed = append(changed, e)
		}
	}
	// Eltern vor Kindern, denn ein Eintrag verweist auf seinen Ordner.
	depth := func(e entry) (n int) {
		for n < 32 && e.ParentId != nil {
			p, ok := all[*e.ParentId]
			if !ok {
				break
			}
			e, n = p, n+1
		}
		return n
	}
	levels := map[int][]entry{}
	for _, e := range changed {
		n := depth(e)
		levels[n] = append(levels[n], e)
	}
	known := func(id *dto.ID) dto.ID {
		if id == nil {
			return dto.EmptyID
		}
		if _, ok := all[*id]; !ok {
			return dto.EmptyID
		}
		return localID(r.x, id.String())
	}
	done := 0
	for n := range 33 {
		l := levels[n]
		slices.SortFunc(l, func(a, b entry) int { return cmp.Compare(a.Id.String(), b.Id.String()) })
		if err := each(ctx, slices.Collect(slices.Chunk(l, batchSize)), func(ctx context.Context, part []entry) error {
			if err := r.batch(ctx, part, folder, prefix, known); err != nil {
				return err
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			done += len(part)
			step(float64(done) / float64(len(changed)))
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// dropRoots nimmt die Medienordner der Bibliothek heraus: Sie stehen mit in der Liste, an ihre Stelle tritt aber der eigene Ordner aus top.
// Zu erkennen sind sie daran, dass über ihnen nichts aus der Bibliothek liegt; stünden sie nicht in der Liste, träfe das auch auf Titel zu.
func dropRoots(all map[dto.ID]entry) {
	var roots []dto.ID
	for id, e := range all {
		if e.ParentId != nil {
			if _, ok := all[*e.ParentId]; ok {
				continue
			}
			if e.Type != dto.BaseItemKindFolder {
				return
			}
			roots = append(roots, id)
		}
	}
	for _, id := range roots {
		delete(all, id)
	}
}

// each arbeitet Teile begrenzt gleichzeitig ab und hört beim ersten Fehler auf.
func each[T any](ctx context.Context, l []T, do func(context.Context, T) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for _, t := range l {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			if err := rescue.Call(nil, "Abgleich", func() error { return do(ctx, t) }); err != nil {
				cancel(err)
			}
		}()
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (r *run) details(ctx context.Context, ids []string) ([]dto.BaseItemDto, error) {
	var page struct{ Items []dto.BaseItemDto }
	q := url.Values{"userId": {r.x.UserID.String()}, "ids": {strings.Join(ids, ",")}, "recursive": {"true"}, "fields": {detailFields}, "enableUserData": {"false"},
		"collapseBoxSetItems": {"false"}, "enableTotalRecordCount": {"false"}, "limit": {strconv.Itoa(len(ids))}}
	err := r.s.call(ctx, r.x, "GET", "/Items", q, nil, &page, "")
	return page.Items, err
}

// part ist ein Eintrag mit dem, was in Nebentabellen gehört.
type part struct {
	item *store.Item
	d    *dto.BaseItemDto
	q    *dto.MediaSourceInfo
	etag string
}

func (r *run) batch(ctx context.Context, l []entry, folder dto.ID, prefix string, known func(*dto.ID) dto.ID) error {
	s := r.s
	ids, etags := make([]string, len(l)), map[dto.ID]string{}
	for n, e := range l {
		ids[n], etags[e.Id] = e.Id.String(), e.Etag
	}
	details, err := r.details(ctx, ids)
	if err != nil {
		return err
	}
	var parts, owned []part
	for n := range details {
		d := &details[n]
		if _, ok := etags[d.Id]; !ok || !slices.Contains(kinds, d.Type) || d.Type != dto.BaseItemKindSeason && virtual(d) {
			continue
		}
		p := part{item: convert(r.x, d, folder, known), d: d, q: mainSource(d), etag: prefix + etags[d.Id]}
		parts = append(parts, p)
		for k := range d.MediaSources {
			if q := &d.MediaSources[k]; q != p.q && p.item.IsVideo() {
				if v := version(r.x, p.item, q); v != nil {
					owned = append(owned, part{item: v, d: d, q: q, etag: ownedBy + d.Id.String()})
				}
			}
		}
		if dto.V(d.LocalTrailerCount) > 0 || dto.V(d.SpecialFeatureCount) > 0 {
			extras, err := r.extras(ctx, d, p.item)
			if err != nil {
				return err
			}
			owned = append(owned, extras...)
		}
	}
	if err := r.inheritRating(ctx, parts); err != nil {
		return err
	}
	for _, p := range owned {
		s.Library.Score(p.item)
	}
	if err := r.save(ctx, slices.Concat(parts, owned)); err != nil {
		return err
	}
	// Die Hauptfassung verweist auf die übrigen; das geht erst, wenn alle gespeichert sind.
	var mains []*store.Item
	for _, p := range parts {
		for _, o := range owned {
			if o.item.PrimaryVersionID == p.item.ID {
				p.item.Links = append(p.item.Links, store.Link{ItemID: o.item.ID, Type: store.LinkLocalAlternateVersion})
			}
		}
		if p.item.IsVideo() && len(p.item.Links) > 0 {
			mains = append(mains, p.item)
		}
	}
	return s.Store.Save(ctx, mains...)
}

// ownedBy kennzeichnet Fassungen und Extras. Sie stehen nicht in der Bestandsliste, sondern gehen mit ihrem Eintrag.
const ownedBy = "of:"

func (r *run) extras(ctx context.Context, d *dto.BaseItemDto, owner *store.Item) (l []part, err error) {
	for _, w := range []struct {
		path  string
		count *int
	}{{"LocalTrailers", d.LocalTrailerCount}, {"SpecialFeatures", d.SpecialFeatureCount}} {
		if dto.V(w.count) == 0 {
			continue
		}
		var items []dto.BaseItemDto
		err := r.s.call(ctx, r.x, "GET", "/Items/"+d.Id.String()+"/"+w.path, url.Values{"userId": {r.x.UserID.String()}}, nil, &items, "")
		var e *StatusError
		if errors.As(err, &e) {
			continue // ohne Extras ist der Titel trotzdem vollständig
		}
		if err != nil {
			return nil, err
		}
		for n := range items {
			x := &items[n]
			if !slices.Contains(kinds, x.Type) || x.ExtraType == nil {
				continue
			}
			i := convert(r.x, x, dto.EmptyID, func(*dto.ID) dto.ID { return dto.EmptyID })
			i.OwnerID = owner.ID
			l = append(l, part{item: i, d: x, q: mainSource(x), etag: ownedBy + d.Id.String()})
		}
	}
	return l, nil
}

// inheritRating setzt die Stufe der Altersfreigabe. Folgen und Staffeln ohne eigene übernehmen die ihrer Serie.
func (r *run) inheritRating(ctx context.Context, l []part) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var need []dto.ID
	for _, p := range l {
		if i := p.item; !i.SeriesID.IsEmpty() && r.scores[i.SeriesID] == nil && !slices.Contains(need, i.SeriesID) {
			need = append(need, i.SeriesID)
		}
	}
	items, err := r.s.Store.Items(ctx, need, store.Load{})
	if err != nil {
		return err
	}
	for _, i := range items {
		r.scores[i.ID] = i
	}
	for _, p := range l {
		i := p.item
		r.s.Library.Score(i)
		if s := r.scores[i.SeriesID]; s != nil && i.OfficialRating == "" && i.CustomRating == "" {
			i.InheritedParentalRating, i.InheritedParentalSubRating = s.InheritedParentalRating, s.InheritedParentalSubRating
		}
		if s := r.scores[i.SeriesID]; s != nil {
			i.SeriesPresentationUniqueKey = s.PresentationUniqueKey
			if i.Kind == dto.BaseItemKindSeason {
				i.PresentationUniqueKey = store.PresentationKey(i, s, false, "", nil)
			}
		}
	}
	return nil
}

// save schreibt Einträge samt Spuren, Kapiteln, Vorschaubildern und Mitwirkenden. Ihren Prüfwert bekommen sie erst zum Schluss:
// Bricht der Abgleich vorher ab, holt der nächste sie noch einmal.
func (r *run) save(ctx context.Context, l []part) error {
	s := r.s
	items := make([]*store.Item, len(l))
	ids := make([]dto.ID, len(l))
	for n, p := range l {
		items[n], ids[n] = p.item, p.item.ID
	}
	old, err := s.Store.Items(ctx, ids, store.LoadAll)
	if err != nil {
		return err
	}
	before := map[dto.ID]*store.Item{}
	for _, i := range old {
		before[i.ID] = i
		if i.Kind == dto.BaseItemKindBoxSet { // Verknüpfungen erneuert collections
			if n := slices.Index(ids, i.ID); n >= 0 {
				items[n].Links = i.Links
			}
		}
	}
	for n, i := range items {
		if b := before[i.ID]; b != nil {
			keepImages(r.x, l[n].d, b, i)
		}
	}
	if err := s.Store.Save(ctx, items...); err != nil {
		return err
	}
	links := make([]store.RemoteLink, 0, len(l))
	for _, p := range l {
		if err := r.saveParts(ctx, p); err != nil {
			return err
		}
		if before[p.item.ID] == nil {
			if err := s.Store.Reattach(ctx, p.item); err != nil {
				return err
			}
		} else if b := before[p.item.ID]; p.item.Kind == dto.BaseItemKindSeries && (dto.V(b.InheritedParentalRating) != dto.V(p.item.InheritedParentalRating) ||
			dto.V(b.InheritedParentalSubRating) != dto.V(p.item.InheritedParentalSubRating)) {
			if err := r.passRating(ctx, p.item); err != nil {
				return err
			}
		}
		_, key, _ := p.item.Remote()
		links = append(links, store.RemoteLink{ItemID: p.item.ID, Server: r.x.ID, Key: key, Etag: p.etag})
	}
	if err := s.Store.SaveRemoteLinks(ctx, links...); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fresh += len(l)
	r.stale = true
	for n, i := range items {
		if strings.HasPrefix(l[n].etag, ownedBy) {
			r.seen[links[n].Key] = true
			continue
		}
		if before[i.ID] == nil {
			r.added = append(r.added, i)
		} else {
			r.updated = append(r.updated, i)
		}
		if i.Is(dto.BaseItemKindSeries) {
			r.scores[i.ID] = i
		}
		r.note(dto.BaseItemKindGenre, i)
	}
	return nil
}

// keepImages behält schon geladene Bilder, die sich dort nicht geändert haben.
func keepImages(x *store.RemoteServer, d *dto.BaseItemDto, before, now *store.Item) {
	if d.Id.String() != now.ExternalID {
		return // weitere Fassung ohne eigene Bilder
	}
	if len(now.Images) != len(before.Images) {
		return
	}
	for n := range now.Images {
		a, b := now.Images[n], before.Images[n]
		if a.Type != b.Type || a.BlurHash == "" || a.BlurHash != b.BlurHash {
			return
		}
	}
	now.Images = before.Images
}

// passRating gibt eine geänderte Altersfreigabe an Staffeln und Folgen ohne eigene weiter.
func (r *run) passRating(ctx context.Context, series *store.Item) error {
	l, err := r.s.Store.SeriesItems(ctx, series.ID)
	if err != nil {
		return err
	}
	l = slices.DeleteFunc(l, func(i *store.Item) bool { return i.OfficialRating != "" || i.CustomRating != "" })
	for _, i := range l {
		i.InheritedParentalRating, i.InheritedParentalSubRating = series.InheritedParentalRating, series.InheritedParentalSubRating
	}
	return r.s.Store.Save(ctx, l...)
}

func (r *run) saveParts(ctx context.Context, p part) error {
	st, i := r.s.Store, p.item
	_, key, _ := i.Remote()
	id := dto.MustID(key)
	if p.q != nil && (i.IsVideo() || i.IsAudio()) {
		if err := st.SaveStreams(ctx, i.ID, streams(r.x, id, p.q.MediaStreams)); err != nil {
			return err
		}
		a := slices.Clone(p.q.MediaAttachments)
		for n := range a {
			a[n].DeliveryUrl = ""
		}
		if err := st.SaveAttachments(ctx, i.ID, a); err != nil {
			return err
		}
	}
	if !i.IsVideo() {
		return r.s.Library.SetPeople(ctx, i, people(r.x, p.d.People))
	}
	if i.PrimaryVersionID.IsEmpty() {
		if err := st.SaveChapters(ctx, i.ID, chapters(r.x, id, p.d.Chapters)); err != nil {
			return err
		}
		if err := r.s.Library.SetPeople(ctx, i, people(r.x, p.d.People)); err != nil {
			return err
		}
	}
	if err := st.DeleteTrickplay(ctx, i.ID); err != nil {
		return err
	}
	for source, sizes := range p.d.Trickplay {
		if !sameID(source, id) {
			continue
		}
		for _, t := range sizes {
			if t.Width > 0 && t.TileWidth > 0 && t.TileHeight > 0 {
				if err := st.SaveTrickplay(ctx, i.ID, t); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// note merkt sich Namen, zu denen es hier einen Eintrag geben muss.
func (r *run) note(_ store.Kind, i *store.Item) {
	add := func(k store.Kind, l ...string) {
		if r.named[k] == nil {
			r.named[k] = map[string]bool{}
		}
		for _, n := range l {
			r.named[k][n] = true
		}
	}
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo, dto.BaseItemKindMusicArtist) {
		add(dto.BaseItemKindMusicGenre, i.Genres...)
		add(dto.BaseItemKindMusicArtist, append(slices.Clone(i.Artists), i.AlbumArtists...)...)
	} else {
		add(dto.BaseItemKindGenre, i.Genres...)
	}
	add(dto.BaseItemKindStudio, i.Studios...)
}

func (r *run) addNames(ctx context.Context) error {
	for kind, m := range r.named {
		l := make([]string, 0, len(m))
		for n := range m {
			l = append(l, n)
		}
		known, err := r.s.Store.ItemsByNames(ctx, kind, l, store.Load{})
		if err != nil {
			return err
		}
		for _, n := range l {
			if known[n] != nil {
				continue
			}
			if _, err := r.s.Library.Named(ctx, kind, n); ctx.Err() != nil {
				return ctx.Err()
			} else if err != nil {
				r.s.Log.Warn("Name nicht angelegt", "art", kind, "name", n, "fehler", err)
			}
		}
	}
	return nil
}

// collections verknüpft Sammlungen mit ihrem Inhalt. Das geht erst, wenn alle Bibliotheken da sind.
func (r *run) collections(ctx context.Context) error {
	if !r.stale || len(r.sets) == 0 {
		return nil
	}
	return each(ctx, r.sets, func(ctx context.Context, id dto.ID) error {
		var page struct{ Items []entry }
		q := url.Values{"userId": {r.x.UserID.String()}, "parentId": {id.String()}, "enableImages": {"false"}, "enableUserData": {"false"}, "collapseBoxSetItems": {"false"}}
		if err := r.s.call(ctx, r.x, "GET", "/Items", q, nil, &page, ""); err != nil {
			return err
		}
		i, err := r.s.Store.Item(ctx, localID(r.x, id.String()))
		if err != nil || i == nil {
			return err
		}
		var links []store.Link
		for _, e := range page.Items {
			if r.seen[e.Id.String()] {
				links = append(links, store.Link{ItemID: localID(r.x, e.Id.String()), Type: store.LinkManual})
			}
		}
		if slices.Equal(links, i.Links) {
			return nil
		}
		i.Links, i.DateLastSaved = links, dto.Now()
		return r.s.Store.Save(ctx, i)
	})
}

// prune entfernt, was es dort nicht mehr gibt.
func (r *run) prune(ctx context.Context) error {
	if r.partial {
		return nil
	}
	gone := func(key string) bool {
		if r.seen[key] {
			return false
		}
		owner, ok := strings.CutPrefix(r.have[key].Etag, ownedBy)
		// Extras und Fassungen eines unveränderten Eintrags wurden nicht neu gelesen. Wurde er es, stehen die noch vorhandenen in seen.
		return !ok || !r.seen[owner] || r.reread(owner)
	}
	n := 0
	for k := range r.have {
		if gone(k) && r.enabled(k) {
			n++
		}
	}
	if n >= massCount && n*massPart > len(r.have) {
		if _, twice := r.s.held.LoadAndDelete(r.x.ID); !twice {
			r.s.held.Store(r.x.ID, true)
			r.s.Log.Warn("Beim verbundenen Server fehlen sehr viele Titel auf einmal; sie verschwinden hier erst, wenn der nächste Abgleich das bestätigt", "server", r.x.Name, "titel", n)
			return nil
		}
	}
	r.s.held.Delete(r.x.ID)
	return r.s.drop(ctx, r.x, gone)
}

// reread meldet, ob ein Eintrag in diesem Lauf neu gelesen wurde.
func (r *run) reread(key string) bool {
	id := localID(r.x, key)
	in := func(l []*store.Item) bool {
		return slices.ContainsFunc(l, func(i *store.Item) bool { return i.ID == id })
	}
	return in(r.updated) || in(r.added)
}

// enabled: Ausgeblendete Bibliotheken zählen nicht als verdächtig verschwunden.
func (r *run) enabled(key string) bool {
	etag := strings.TrimPrefix(r.have[key].Etag, revision)
	return !slices.ContainsFunc(r.x.Libraries, func(b store.RemoteLibrary) bool { return b.Hidden && strings.HasPrefix(etag, b.ID.String()[:8]+":") })
}

// drop entfernt übernommene Einträge, deren Kennung which bejaht.
func (s *Service) drop(ctx context.Context, x *store.RemoteServer, which func(key string) bool) error {
	links, err := s.Store.RemoteLinks(ctx, x.ID)
	if err != nil {
		return err
	}
	var ids []dto.ID
	for _, l := range links {
		if which(l.Key) {
			ids = append(ids, l.ItemID)
		}
	}
	for part := range slices.Chunk(ids, 500) {
		items, err := s.Store.Items(ctx, part, store.Load{})
		if err != nil {
			return err
		}
		if _, err := s.Store.Delete(ctx, part...); err != nil {
			return err
		}
		if s.Library != nil {
			s.Library.ForgetFiles(items)
		}
		if len(ids) <= 500 {
			s.Bus.Publish(event.ItemsChanged{Removed: items})
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if len(ids) > 0 {
		s.Log.Info("Titel eines verbundenen Servers entfernt", "server", x.Name, "anzahl", len(ids))
	}
	return nil
}

const maxPicture = 32 << 20

// picture holt ein Bild zu einer Platzhalter-Adresse.
func (s *Service) picture(ctx context.Context, address string) ([]byte, error) {
	x, u := s.resolve(address)
	if x == nil || !strings.HasPrefix(u.Path, "/Items/") || !strings.Contains(u.Path, "/Images/") {
		return nil, &online.StatusError{Source: "Verbund", Status: http.StatusNotFound, Path: ""}
	}
	r, err := s.request(ctx, x, "GET", u.EscapedPath(), u.Query(), nil, "")
	if err != nil {
		return nil, err
	}
	res, err := s.api.Do(r)
	if err != nil {
		return nil, netError(err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, &online.StatusError{Source: x.Name, Status: res.StatusCode, Path: u.Path}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxPicture+1))
	if err == nil && len(b) > maxPicture {
		err = errors.New("Bild ist zu groß")
	}
	return b, err
}
