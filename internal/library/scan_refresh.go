package library

import (
	"cmp"
	"context"
	"maps"
	"path"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// bars zählt den Fortschritt insgesamt und je Bibliothek.
type bars struct {
	x        *scanner
	mu       sync.Mutex
	progress func(float64)
	all      bar
	libs     map[string]*bar
}

type bar struct {
	item        *store.Item
	done, total int
	shown       int
}

func (x *scanner) newBars(ctx context.Context, plans []*plan, progress func(float64)) (*bars, error) {
	b := &bars{x: x, progress: progress, libs: map[string]*bar{}}
	for _, p := range plans {
		n := 0
		for _, u := range p.units {
			n += len(u.jobs) + 1
		}
		b.all.total += n
		for _, l := range p.libs {
			if n > 0 && b.libs[l.Path] == nil {
				i, err := x.s.Store.Item(ctx, ItemID(x.s.Config, dto.BaseItemKindCollectionFolder, l.Path))
				if err != nil {
					return nil, err
				}
				b.libs[l.Path] = &bar{item: i}
			}
			if n > 0 {
				b.libs[l.Path].total += n
			}
		}
	}
	return b, nil
}

func (b *bars) step(p *plan) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.all.done++
	b.progress(100 * float64(b.all.done) / float64(b.all.total))
	for _, l := range p.libs {
		if y := b.libs[l.Path]; y != nil {
			y.done++
			if n := 100 * y.done / y.total; n > y.shown && n < 100 && y.item != nil {
				y.shown = n
				b.x.s.Bus.Publish(event.RefreshProgress{Item: y.item, Percent: float64(n)})
			}
		}
	}
}

func (b *bars) finish() {
	for _, y := range b.libs {
		if y.shown > 0 {
			b.x.s.Bus.Publish(event.RefreshProgress{Item: y.item, Percent: -1})
		}
	}
}

// batch sammelt, was beim Auffrischen einer Gruppe herauskam.
type batch struct {
	x       *scanner
	p       *plan
	step    func()
	changed map[dto.ID]*store.Item
	reason  event.Reason
	series  *store.Item
	seasons map[dto.ID]*store.Item
}

func (b *batch) note(r event.Reason, items ...*store.Item) {
	if r != event.ReasonNone {
		for _, i := range items {
			b.changed[i.ID] = i
		}
		b.reason |= r
	}
}

func (x *scanner) refreshUnit(ctx context.Context, p *plan, u *unit, step func()) {
	defer step()
	defer func() {
		if e := recover(); e != nil {
			p.failed.Store(true)
			x.s.Log.Error("Absturz beim Auffrischen", "eintrag", u.head.String(), "fehler", e, "stapel", string(debug.Stack()))
		}
	}()
	b := &batch{x: x, p: p, step: step, changed: map[dto.ID]*store.Item{}, seasons: map[dto.ID]*store.Item{}}
	switch u.kind {
	case dto.BaseItemKindSeries:
		b.refreshSeries(ctx, u)
	case dto.BaseItemKindMusicAlbum:
		b.refreshAlbum(ctx, u)
	default:
		for _, j := range u.jobs {
			b.run(ctx, j, RefreshOptions{})
		}
		b.inherit(ctx, u)
	}
	x.publish(event.ItemsChanged{Updated: slices.Collect(maps.Values(b.changed)), Reason: b.reason})
}

func (b *batch) fail(msg string, i *store.Item, err error) {
	b.p.failed.Store(true)
	b.x.logErr(msg, i, err)
}

// run frischt einen Eintrag auf. nil heißt, dass es ihn nicht mehr gibt oder etwas schiefging.
func (b *batch) run(ctx context.Context, j job, o RefreshOptions) *store.Item {
	defer b.step()
	if ctx.Err() != nil {
		return nil
	}
	i, err := b.x.s.Store.Item(ctx, j.id)
	if err != nil {
		b.fail("Eintrag nicht lesbar", &store.Item{Name: j.id.String()}, err)
	}
	if err != nil || i == nil {
		return nil
	}
	o.New, o.changedFile, o.options = j.isNew, j.file, b.p.opts
	r, err := b.x.refresh(ctx, i, o)
	if err != nil {
		b.fail("Metadaten nicht aufgefrischt", i, err)
	}
	b.note(r, i)
	return i
}

// refreshAlbum: erst die Titel, dann das Album, das sich aus ihnen ergibt (MusicAlbum.RefreshAllMetadata).
func (b *batch) refreshAlbum(ctx context.Context, u *unit) {
	head, own := job{id: u.head, kind: u.kind}, u.moved
	for _, j := range u.jobs {
		if j.id == u.head {
			head, own = j, true
			continue
		}
		b.run(ctx, j, RefreshOptions{})
	}
	b.inherit(ctx, u)
	o := RefreshOptions{}
	if len(b.changed) > 0 {
		own, o.Metadata = true, dto.MetadataRefreshModeFullRefresh
	}
	if own {
		if !slices.ContainsFunc(u.jobs, func(j job) bool { return j.id == u.head }) {
			b.step = func() {}
		}
		b.run(ctx, head, o)
	}
}

// refreshSeries: erst die Serie, dann Staffeln, dann Folgen; zuletzt wird geordnet, was erst durch die Metadaten feststeht.
func (b *batch) refreshSeries(ctx context.Context, u *unit) {
	rank := func(j job) int {
		switch {
		case j.id == u.head:
			return 0
		case j.kind == dto.BaseItemKindSeason && j.role == roleChild:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(u.jobs, func(a, c job) int { return cmp.Compare(rank(a), rank(c)) })
	for _, j := range u.jobs {
		o := RefreshOptions{}
		if j.id != u.head && j.role == roleChild {
			if b.series == nil {
				b.series, _ = b.x.s.Store.Item(ctx, u.head)
			}
			o.series = b.series
			if j.kind == dto.BaseItemKindEpisode {
				o.season = b.seasonOf(ctx, j.id)
			}
		}
		i := b.run(ctx, j, o)
		switch {
		case i == nil:
		case j.id == u.head:
			b.series = i
		case i.Kind == dto.BaseItemKindSeason:
			b.seasons[i.ID] = i
		}
	}
	b.inherit(ctx, u)
	if (u.moved || len(b.changed) > 0) && ctx.Err() == nil {
		if err := b.finishSeries(ctx, u.head); err != nil {
			b.fail("Staffeln nicht geordnet", &store.Item{Name: u.head.String()}, err)
		}
	}
}

func (b *batch) seasonOf(ctx context.Context, episode dto.ID) *store.Item {
	l, err := b.x.s.Store.ScanRowsByID(ctx, []dto.ID{episode})
	if err != nil || len(l) == 0 || l[0].SeasonID.IsEmpty() {
		return nil
	}
	i, ok := b.seasons[l[0].SeasonID]
	if !ok {
		i, _ = b.x.s.Store.Item(ctx, l[0].SeasonID)
		b.seasons[l[0].SeasonID] = i
	}
	return i
}

// inherit gibt Extras, Teilen und Fassungen, was sie von ihrem Besitzer übernehmen (RefreshMetadataForOwnedItem,
// Video.UpdateToRepository), wenn sich an einem von beiden etwas geändert hat.
func (b *batch) inherit(ctx context.Context, u *unit) {
	var owners []dto.ID
	for _, j := range u.jobs {
		if o := j.owner; !o.IsEmpty() && (j.isNew || b.changed[j.id] != nil) && !slices.Contains(owners, o) {
			owners = append(owners, o)
		}
		if b.changed[j.id] != nil && !slices.Contains(owners, j.id) {
			owners = append(owners, j.id)
		}
	}
	changed, err := b.x.inherit(ctx, owners)
	if err != nil {
		b.fail("Extras nicht abgeglichen", &store.Item{Name: u.head.String()}, err)
	}
	b.note(event.ReasonImport, changed...)
}

func (x *scanner) inherit(ctx context.Context, owners []dto.ID) ([]*store.Item, error) {
	var changed []*store.Item
	for level := 0; len(owners) > 0 && level < 4; level++ {
		owned, err := x.s.Store.Owned(ctx, owners...)
		if err != nil || len(owned) == 0 {
			return changed, err
		}
		l, err := x.s.Store.Items(ctx, owners, store.LoadAll)
		if err != nil {
			return changed, err
		}
		by := map[dto.ID]*store.Item{}
		for _, o := range l {
			by[o.ID] = o
		}
		owners = nil
		var dirty []*store.Item
		for _, i := range owned {
			o, differs := by[i.OwnerID], false
			if o == nil {
				continue
			}
			if i.ExtraType == nil && i.PrimaryVersionID == o.ID {
				differs = copyToVersion(o, i)
			} else {
				differs = copyToOwned(o, i)
			}
			if differs {
				i.DateLastSaved = dto.At(x.now())
				dirty, owners = append(dirty, i), append(owners, i.ID)
			}
		}
		if err := x.s.Store.Save(ctx, dirty...); err != nil {
			return changed, err
		}
		changed = append(changed, dirty...)
	}
	return changed, nil
}

func set[T comparable](to *T, v T) bool {
	differs := *to != v
	*to = v
	return differs
}

func setPtr[T comparable](to **T, v *T) bool {
	differs := (*to == nil) != (v == nil) || v != nil && **to != *v
	*to = v
	return differs
}

func setList[T comparable](to *[]T, v []T) bool {
	differs := !slices.Equal(*to, v)
	*to = v
	return differs
}

func setDate(to *dto.Time, v dto.Time) bool {
	differs := !to.Equal(v.Time)
	*to = v
	return differs
}

func copyToOwned(from, to *store.Item) bool {
	d := setList(&to.Genres, from.Genres)
	d = setList(&to.Studios, from.Studios) || d
	d = setList(&to.ProductionLocations, from.ProductionLocations) || d
	d = setPtr(&to.CommunityRating, from.CommunityRating) || d
	d = setPtr(&to.CriticRating, from.CriticRating) || d
	d = set(&to.Overview, from.Overview) || d
	d = set(&to.OfficialRating, from.OfficialRating) || d
	d = set(&to.CustomRating, from.CustomRating) || d
	d = setPtr(&to.InheritedParentalRating, from.InheritedParentalRating) || d
	d = setPtr(&to.InheritedParentalSubRating, from.InheritedParentalSubRating) || d
	if from.ProductionYear != nil {
		d = setPtr(&to.ProductionYear, from.ProductionYear) || d
	}
	if !from.PremiereDate.IsZero() {
		d = setDate(&to.PremiereDate, from.PremiereDate) || d
	}
	return d
}

func copyToVersion(from, to *store.Item) bool {
	d := set(&to.Overview, from.Overview)
	d = setPtr(&to.ProductionYear, from.ProductionYear) || d
	d = setDate(&to.PremiereDate, from.PremiereDate) || d
	d = setPtr(&to.CommunityRating, from.CommunityRating) || d
	d = set(&to.OfficialRating, from.OfficialRating) || d
	d = setPtr(&to.InheritedParentalRating, from.InheritedParentalRating) || d
	d = setPtr(&to.InheritedParentalSubRating, from.InheritedParentalSubRating) || d
	d = setList(&to.Genres, from.Genres) || d
	if !maps.Equal(to.ProviderIDs, from.ProviderIDs) {
		to.ProviderIDs, d = maps.Clone(from.ProviderIDs), true
	}
	if !slices.EqualFunc(to.Images, from.Images, func(a, b store.Image) bool { return a.Type == b.Type && a.Path == b.Path }) {
		to.Images, d = slices.Clone(from.Images), true
	}
	return d
}

// finishSeries ordnet Staffeln und Folgen, wenn die Metadaten da sind (SeriesMetadataService.AfterMetadataRefresh): fehlende
// Nummern ergänzen, überholte virtuelle Folgen und Staffeln entfernen, fehlende Staffeln anlegen, Folgen zuordnen.
func (b *batch) finishSeries(ctx context.Context, id dto.ID) error {
	x := b.x
	series, err := x.s.Store.Item(ctx, id)
	if err != nil || series == nil {
		return err
	}
	all, err := x.s.Store.SeriesItems(ctx, id)
	if err != nil {
		return err
	}
	var seasons, episodes, obsolete []*store.Item
	for _, i := range all {
		if i.Kind == dto.BaseItemKindSeason {
			seasons = append(seasons, i)
		} else {
			episodes = append(episodes, i)
		}
	}
	dirty := map[dto.ID]*store.Item{}
	physical, byID := map[int]bool{}, map[dto.ID]*store.Item{}
	dirs := map[string]bool{}
	for _, s := range seasons {
		byID[s.ID] = s
		if s.Path != "" {
			dirs[strings.ToLower(s.Path)] = true
			if s.IndexNumber != nil {
				physical[*s.IndexNumber] = true
			}
		}
	}

	for _, e := range episodes {
		if e.ParentIndexNumber != nil || e.Path == "" {
			continue
		}
		var folder *store.Item
		if byID[e.ParentID] == nil && e.ParentID != id {
			if folder, err = x.s.Store.Item(ctx, e.ParentID); err != nil {
				return err
			}
		}
		number, last := e.IndexNumber, e.Data.IndexNumberEnd
		resolve.FillEpisodeNumbers(e, folder, byID[e.ParentID], series, false)
		if e.ParentIndexNumber != nil || dto.V(number) != dto.V(e.IndexNumber) || dto.V(last) != dto.V(e.Data.IndexNumberEnd) {
			e.SortName, dirty[e.ID] = "", e
		}
	}

	obsolete = obsoleteEpisodes(episodes)
	episodes = without(episodes, obsolete)
	for _, s := range seasons {
		if s.Path != "" {
			continue
		}
		if s.IndexNumber != nil && physical[*s.IndexNumber] || !slices.ContainsFunc(episodes, func(e *store.Item) bool {
			return e.SeasonID == s.ID || s.IndexNumber != nil && dto.V(e.ParentIndexNumber) == *s.IndexNumber && e.ParentIndexNumber != nil
		}) {
			obsolete = append(obsolete, s)
			delete(byID, s.ID)
		}
	}
	seasons = without(seasons, obsolete)

	// Fehlende Staffeln
	numbered := func(n *int) *store.Item {
		if k := slices.IndexFunc(seasons, func(s *store.Item) bool {
			return (s.IndexNumber == nil) == (n == nil) && dto.V(s.IndexNumber) == dto.V(n)
		}); k >= 0 {
			return seasons[k]
		}
		return nil
	}
	for _, e := range episodes {
		inFolder := dirs[strings.ToLower(path.Dir(e.Path))]
		if e.ParentIndexNumber == nil && (inFolder || !e.SeasonID.IsEmpty() && byID[e.SeasonID] != nil && byID[e.SeasonID].Path != "") {
			continue
		}
		n := e.ParentIndexNumber
		if n != nil && *n < 0 {
			n = nil
		}
		s := numbered(n)
		if s == nil {
			s = x.resolver().VirtualSeason(series, n, b.p.opts)
			s.SeriesPresentationUniqueKey = series.PresentationUniqueKey
			s.PresentationUniqueKey = store.PresentationKey(s, series, false, "", nil)
			s.DateLastSaved = dto.At(x.now())
			x.s.Log.Info("Staffel angelegt", "serie", series.Name, "staffel", s.Name)
			if err := x.s.Store.Save(ctx, s); err != nil {
				return err
			}
			x.publish(event.ItemsChanged{Added: []*store.Item{s}, Reason: event.ReasonImport})
			if _, err := x.refresh(ctx, s, RefreshOptions{New: true, series: series, options: b.p.opts}); err != nil {
				b.fail("Staffel nicht aufgefrischt", s, err)
			}
			if err := x.s.Store.Reattach(ctx, s); err != nil {
				return err
			}
			seasons, byID[s.ID] = append(seasons, s), s
			b.note(event.ReasonImport, s)
		} else if s.IsVirtualItem && !e.IsVirtualItem && e.Path != "" {
			s.IsVirtualItem, dirty[s.ID] = false, s
		}
	}

	// Folgen und Staffeln tragen Namen und Schlüssel ihrer Eltern.
	for _, s := range seasons {
		d := set(&s.SeriesID, id)
		d = set(&s.SeriesName, series.Name) || d
		if set(&s.SeriesPresentationUniqueKey, series.PresentationUniqueKey) || d {
			s.PresentationUniqueKey, dirty[s.ID] = store.PresentationKey(s, series, false, "", nil), s
		}
	}
	for _, e := range episodes {
		s := byID[e.ParentID]
		if s == nil {
			s = numbered(e.ParentIndexNumber)
		}
		d := set(&e.SeriesID, id)
		d = set(&e.SeriesName, series.Name) || d
		d = set(&e.SeriesPresentationUniqueKey, series.PresentationUniqueKey) || d
		if s != nil {
			d = set(&e.SeasonID, s.ID) || d
			d = set(&e.SeasonName, s.Name) || d
		}
		if d {
			dirty[e.ID] = e
		}
	}

	l := slices.Collect(maps.Values(dirty))
	if err := x.save(ctx, l...); err != nil {
		return err
	}
	b.note(event.ReasonImport, l...)
	for _, i := range obsolete {
		x.s.Log.Info("Überholten Eintrag entfernt", "serie", series.Name, "art", i.Kind, "name", i.Name)
		delete(b.changed, i.ID)
	}
	return x.remove(ctx, obsolete)
}

func without(l, gone []*store.Item) []*store.Item {
	return slices.DeleteFunc(slices.Clone(l), func(i *store.Item) bool { return slices.Contains(gone, i) })
}

// obsoleteEpisodes sind fehlende Folgen, die inzwischen vorliegen oder keine Nummer haben (RemoveObsoleteEpisodes).
func obsoleteEpisodes(episodes []*store.Item) (gone []*store.Item) {
	missing := func(e *store.Item) bool { return e.IsVirtualItem || e.Path == "" }
	count := map[string]int{}
	keys := func(e *store.Item) (l []string) {
		for k, v := range e.ProviderIDs {
			if v = strings.TrimSpace(v); v != "" {
				l = append(l, strings.ToLower(k+"="+v))
			}
		}
		return l
	}
	for _, e := range episodes {
		if !missing(e) {
			for _, k := range keys(e) {
				count[k]++
			}
		}
	}
	for _, e := range episodes {
		if !missing(e) {
			continue
		}
		present := e.IndexNumber == nil || slices.ContainsFunc(episodes, func(o *store.Item) bool {
			return !missing(o) && (o.ParentIndexNumber == nil) == (e.ParentIndexNumber == nil) && dto.V(o.ParentIndexNumber) == dto.V(e.ParentIndexNumber) &&
				o.IndexNumber != nil && *o.IndexNumber <= *e.IndexNumber && *e.IndexNumber <= max(*o.IndexNumber, dto.V(o.Data.IndexNumberEnd))
		}) || slices.ContainsFunc(keys(e), func(k string) bool { return count[k] == 1 })
		if present {
			gone = append(gone, e)
		}
	}
	return gone
}
