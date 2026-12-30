package library

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// refresher hält, was mehrere Aktualisierungen gemeinsam brauchen.
type refresher struct {
	s     *Service
	base  context.Context // endet mit close
	stop  context.CancelFunc
	wg    sync.WaitGroup
	limit chan struct{} // gleichzeitige Anfragen an Anbieter

	queue refreshQueue

	faces   sync.Once // startet das Laden von Personenbildern
	pending chan dto.ID

	// austauschbar für Tests
	fetch   func(ctx context.Context, url string) ([]byte, error)
	extract func(ctx context.Context, i *store.Item, provider string, t dto.ImageType) ([]byte, error)
	analyze func(ctx context.Context, i *store.Item, o RefreshOptions) error
}

func (x *refresher) init(s *Service) {
	x.s = s
	x.base, x.stop = context.WithCancel(context.Background())
	n := runtime.NumCPU()
	if s.Config != nil {
		if v := s.Config.Server().LibraryMetadataRefreshConcurrency; v > 0 {
			n = v
		}
	}
	x.limit = make(chan struct{}, max(n, 1))
	set := s.Online
	if set == nil {
		set = &online.Set{}
	}
	x.fetch, x.extract, x.analyze = set.Download, s.extractImage, s.Analyze
	x.pending = make(chan dto.ID, 10_000)
	x.queue.init()
}

func (x *refresher) close() {
	x.stop()
	x.wg.Wait()
}

// Lock sperrt einen Eintrag gegen gleichzeitige Änderungen. Wer einen Eintrag ändert, sperrt ihn, lädt ihn dann erst und ruft Update auf.
// Refresh sperrt selbst und darf nicht unter der Sperre desselben Eintrags aufgerufen werden.
func (s *Service) Lock(id dto.ID) (unlock func()) { return imageEdits.lock(id) }

// run ist eine laufende Aktualisierung eines Eintrags.
type run struct {
	s              *Service
	i              *store.Item
	o              RefreshOptions
	lib            *dto.LibraryOptions
	choice         choice
	parents        []*store.Item // der nächste zuerst
	season, series *store.Item
	people         []store.Person // nil = unbekannt
	reason         event.Reason
	failed         bool         // ein Anbieter hat nicht geantwortet: später noch einmal versuchen
	saved          bool         // steht schon in der Datenbank
	linked         []store.Link // Inhalt einer Sammlung oder Wiedergabeliste zu Beginn
}

func (s *Service) newRun(ctx context.Context, i *store.Item, o RefreshOptions) (*run, error) {
	x := &run{s: s, i: i, o: o, lib: o.options, season: o.season, series: o.series}
	if x.lib == nil {
		x.lib = s.libraryOptions(ctx, i)
	}
	x.choice = s.choiceFor(x.lib, i.Kind)
	var err error
	if x.parents, err = s.Store.Ancestors(ctx, i.ParentID, store.Load{Providers: true}); err != nil {
		return nil, err
	}
	for _, p := range x.parents {
		switch {
		case p.Kind == dto.BaseItemKindSeason && x.season == nil:
			x.season = p
		case p.Kind == dto.BaseItemKindSeries && x.series == nil:
			x.series = p
		}
	}
	// Folgen ohne Staffelordner gehören zur Staffel mit ihrer Nummer.
	if i.Kind == dto.BaseItemKindEpisode && x.season == nil && x.series != nil && i.ParentIndexNumber != nil {
		l, err := s.Store.ChildrenOf(ctx, x.series.ID, store.Load{})
		if err != nil {
			return nil, err
		}
		for _, c := range l {
			if c.Kind == dto.BaseItemKindSeason && c.IndexNumber != nil && *c.IndexNumber == *i.ParentIndexNumber {
				x.season = c
				break
			}
		}
	}
	return x, nil
}

func (x *run) preferred(of func(*store.Item) string, library, server string) string {
	if v := of(x.i); v != "" {
		return v
	}
	for _, p := range x.parents {
		if v := of(p); v != "" {
			return v
		}
	}
	if library != "" {
		return library
	}
	return server
}

// language ist die gewünschte Sprache: Eintrag, Eltern, Bibliothek, Server.
func (x *run) language() string {
	return x.preferred(func(i *store.Item) string { return i.PreferredMetadataLanguage }, x.lib.PreferredMetadataLanguage, x.s.Config.Server().PreferredMetadataLanguage)
}

func (x *run) country() string {
	return x.preferred(func(i *store.Item) string { return i.PreferredMetadataCountryCode }, x.lib.MetadataCountryCode, x.s.Config.Server().MetadataCountryCode)
}

func (x *run) name() string {
	if x.i.Path != "" {
		return x.i.Path
	}
	return x.i.Name
}

// fail merkt einen ausgefallenen Anbieter.
func (x *run) fail(provider string, err error) {
	x.failed = true
	x.s.Log.Warn("Anbieter nicht erreichbar oder fehlerhaft", "anbieter", provider, "eintrag", x.name(), "fehler", err)
}

// rankOf ordnet die Betriebsarten: None < ValidationOnly < Default < FullRefresh. Eine leere Angabe heißt None.
func rankOf(m dto.MetadataRefreshMode) int {
	switch m {
	case dto.MetadataRefreshModeValidationOnly:
		return 1
	case dto.MetadataRefreshModeDefault:
		return 2
	case dto.MetadataRefreshModeFullRefresh:
		return 3
	}
	return 0
}

// Refresh aktualisiert Metadaten und Bilder eines Eintrags und speichert ihn (RefreshSingleItem). Das Ergebnis sagt, was sich geändert hat.
// Der Scanner ruft dies für neue und geänderte Einträge auf; ItemsChanged meldet dann er. Hat jemand den Eintrag inzwischen geändert, gilt
// dessen Stand: Änderungen am übergebenen Eintrag also vorher speichern.
func (s *Service) Refresh(ctx context.Context, i *store.Item, o RefreshOptions) (event.Reason, error) {
	if _, _, remote := i.Remote(); remote { // seine Angaben kommen vom verbundenen Server
		return 0, nil
	}
	defer s.Lock(i.ID)()
	at, saved, err := s.Store.SavedAt(ctx, i.ID)
	if err != nil {
		return 0, err
	}
	if saved && at.Sub(i.DateLastSaved.Time) > time.Millisecond {
		fresh, err := s.Store.Item(ctx, i.ID)
		if err != nil {
			return 0, err
		}
		if fresh != nil {
			*i = *fresh
		}
	}
	x, err := s.newRun(ctx, i, o)
	if err != nil {
		return 0, err
	}
	x.saved, x.linked = saved, slices.Clone(i.Links)
	err = x.refresh(ctx)
	return x.reason, err
}

// due meldet, dass die Angaben unabhängig von einzelnen Anbietern neu geholt werden müssen (RequiresRefresh).
func (x *run) due() bool {
	i := x.i
	if d := x.lib.AutomaticRefreshIntervalDays; d > 0 && time.Since(i.DateLastRefreshed.Time) >= time.Duration(d)*24*time.Hour {
		return true
	}
	if rankOf(x.o.Metadata) == 0 {
		return false
	}
	if x.o.changedFile || inherits[i.Kind].runtime && i.RunTimeTicks == nil || byName(i) && i.Path != x.namePath() {
		return true
	}
	if !fromFile(i.Path) || i.DateModified.IsZero() {
		return false
	}
	st, err := os.Stat(i.Path)
	return err == nil && differs(st.ModTime(), i.DateModified)
}

// differs vergleicht auf die Sekunde: Manche Dateisysteme und PostgreSQL speichern Zeiten gröber.
func differs(t time.Time, d dto.Time) bool { return t.Sub(d.Time).Abs() > time.Second }

func (x *run) refresh(ctx context.Context) error {
	i, o := x.i, &x.o
	isFirst, due := i.DateLastRefreshed.IsZero(), x.due()
	mode, imageMode := rankOf(o.Metadata), rankOf(o.Images)
	mediaChanged := o.changedFile || mode > 0 && x.s.MediaChanged(i) // vor beforeSave, das die Änderungszeit übernimmt

	if o.RemoveOldMetadata && o.ReplaceAllImages && x.removeImages(i.Images) {
		x.reason |= event.ReasonImages
	}
	if o.ReplaceAllImages && local.SavesLocally(i, x.lib.SaveLocalMetadata) {
		dropMissingImages(i)
	} else if x.mergeImages((&local.ImageFinder{InternalPath: x.s.Config.Metadata()}).Find(i, x.series, x.lib.SaveLocalMetadata)) {
		x.reason |= event.ReasonImages
	}
	if err := x.beforeSave(ctx, isFirst || due || o.ReplaceAllMetadata || o.ForceSave || mode == rankOf(dto.MetadataRefreshModeFullRefresh)); err != nil {
		return err
	}
	if !x.saved {
		x.reason |= event.ReasonImport
	}
	if isFirst || !x.saved { // Spuren und Personen brauchen den Eintrag in der Datenbank
		i.DateLastSaved = dto.Now()
		if err := x.s.Store.Save(ctx, i); err != nil {
			return err
		}
		x.saved = true
	}
	if mode > 0 {
		p := x.plan(isFirst || due, mediaChanged)
		if p.any() || isFirst || due {
			if x.prepare() {
				x.reason |= event.ReasonImport
			}
		}
		if p.any() {
			if err := x.metadata(ctx, p); err != nil {
				return err
			}
		}
	}
	if imageMode > rankOf(dto.MetadataRefreshModeValidationOnly) && (isFirst || o.Images == dto.MetadataRefreshModeFullRefresh) {
		l := x.s.imageSources(i, x.choice, o.Images == dto.MetadataRefreshModeFullRefresh, false)
		if o.Identify != nil {
			l = first(l, o.Identify.SearchProviderName, imageSource.Name)
		}
		if err := x.fetchImages(ctx, l); err != nil {
			return err
		}
	}
	stamp := false
	if !x.failed && max(mode, imageMode) > rankOf(dto.MetadataRefreshModeValidationOnly) {
		i.DateLastRefreshed = dto.Now()
		stamp = max(mode, imageMode) == rankOf(dto.MetadataRefreshModeFullRefresh)
	}
	if o.ForceSave || x.reason != 0 || isFirst || o.ReplaceAllMetadata || due || stamp {
		return x.finish(ctx, isFirst)
	}
	return nil
}

func (x *run) finish(ctx context.Context, isFirst bool) error {
	i := x.i
	if fromFile(i.Path) {
		if st, err := os.Stat(i.Path); err == nil {
			i.DateModified = dto.At(st.ModTime())
			if !st.IsDir() {
				i.Size = dto.P(st.Size())
			}
		}
	}
	if x.o.ForceSave || x.o.ReplaceAllMetadata {
		x.reason |= event.ReasonDownload
	}
	if i.Kind == dto.BaseItemKindMusicAlbum {
		if l := albumPeople(i); len(l) > 0 {
			x.people = l
		}
	}
	// Mitwirkende zuerst, damit sie in der NFO-Datei stehen.
	if x.people != nil && supportsPeople(i) {
		if err := x.s.savePeople(ctx, i, x.people); err != nil {
			return err
		}
	}
	// Das Holen dauert; der Scanner kann inzwischen einen Titel durch einen anderen ersetzt haben.
	if i.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist) && slices.Equal(i.Links, x.linked) {
		if fresh, err := x.s.Store.Item(ctx, i.ID); err != nil {
			return err
		} else if fresh != nil {
			i.Links = fresh.Links
		}
	}
	if err := x.persist(ctx, x.reason); err != nil {
		return err
	}
	if isFirst {
		return x.s.Store.Reattach(ctx, i)
	}
	return nil
}

// supportsPeople ist SupportsPeople.
func supportsPeople(i *store.Item) bool {
	return i.IsVideo() || i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindBook, dto.BaseItemKindBoxSet, dto.BaseItemKindSeason, dto.BaseItemKindSeries)
}

// sourceSet sagt, welche Quellen befragt werden.
type sourceSet struct {
	analyze, local, artwork bool
	remote                  []metadata.Provider
}

func (p sourceSet) any() bool { return p.analyze || p.local || p.artwork || len(p.remote) > 0 }

// analyzable meldet Arten, deren Mediendatei ausgelesen wird.
func analyzable(i *store.Item) bool {
	return (i.IsVideo() || i.IsAudio() || i.Is(dto.BaseItemKindBook, dto.BaseItemKindPhoto)) && !i.IsVirtualItem && i.Path != ""
}

// plan wählt die Quellen (GetProviders): alle beim ersten Mal, auf Wunsch oder wenn etwas veraltet ist, sonst nur geänderte Dateien.
func (x *run) plan(renew, mediaChanged bool) sourceSet {
	i, o := x.i, &x.o
	_, artwork := artworks[i.Kind]
	hasLocal := local.SupportsLocalMetadata(i) && (len(local.NfoPaths(i)) > 0 || local.ListPath(i) != "")
	if o.ReplaceAllMetadata || o.Metadata == dto.MetadataRefreshModeFullRefresh || renew && rankOf(o.Metadata) >= rankOf(dto.MetadataRefreshModeDefault) {
		return sourceSet{analyzable(i), hasLocal, artwork, x.s.metadataProviders(i, x.choice, false)}
	}
	p := sourceSet{analyze: mediaChanged && analyzable(i), artwork: artwork}
	p.local = hasLocal && (p.analyze || local.NfoChanged(i) || local.ListPath(i) != "" && local.ListChanged(i))
	return p
}

// metadata befragt die Quellen und führt ihre Angaben zusammen (RefreshWithProviders).
func (x *run) metadata(ctx context.Context, p sourceSet) error {
	i, o := x.i, &x.o
	before := x.reason
	x.reason = 0
	defer func() { x.reason |= before }()
	if p.analyze {
		switch err := x.s.metadata.analyze(ctx, i, *o); {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			x.fail("ffprobe", err)
		default:
			x.reason |= event.ReasonImport
		}
	}
	if i.IsLocked {
		return nil
	}
	temp := &gathered{Item: &store.Item{ID: i.ID, Kind: i.Kind, Path: i.Path, ParentIndexNumber: i.ParentIndexNumber,
		PreferredMetadataCountryCode: i.PreferredMetadataCountryCode, PreferredMetadataLanguage: i.PreferredMetadataLanguage}}
	// Ersetzen heißt bei eingeschaltetem Speichern auch, dass die eigenen Dateien neu entstehen.
	if p.local && o.Identify == nil && !(o.ReplaceAllMetadata && len(x.savers(event.ReasonEdit)) > 0) {
		if err := x.readLocal(ctx, temp); err != nil {
			return err
		}
	}
	keepLocal, hasRemote, lost := temp.Item.IsLocked, false, x.failed
	if !keepLocal && len(p.remote) > 0 && (o.ReplaceAllMetadata || rankOf(o.Metadata) > rankOf(dto.MetadataRefreshModeValidationOnly)) {
		var err error
		if hasRemote, lost, err = x.askRemote(ctx, temp, p.remote); err != nil {
			return err
		}
	}
	if (p.local || len(p.remote) > 0) && x.reason != 0 {
		existing, links := &gathered{Item: i, People: x.people}, x.links()
		// Fällt ein Anbieter aus, bleiben die bisherigen Angaben. Nur nach „Identifizieren“ sind sie sicher falsch, sobald einer geantwortet hat.
		if !o.RemoveOldMetadata || lost && (!hasRemote || o.Identify == nil) {
			merge(existing, temp, nil, false, false, links)
		}
		replace := keepLocal || o.ReplaceAllMetadata && rankOf(o.Metadata) > rankOf(dto.MetadataRefreshModeValidationOnly) ||
			!o.ReplaceAllMetadata && o.Metadata == dto.MetadataRefreshModeDefault
		merge(temp, existing, slices.Clone(i.LockedFields), replace, true, links)
		x.people = existing.People
	}
	if p.artwork {
		switch changed, err := x.s.DynamicImage(ctx, i, *o); {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			x.fail("Sammelbild", err)
		case changed:
			x.reason |= event.ReasonImages
		}
	}
	return nil
}

// askRemote fragt die Anbieter nacheinander, weil jeder mit den Kennungen der vorigen sicherer findet (ExecuteRemoteProviders).
func (x *run) askRemote(ctx context.Context, temp *gathered, providers []metadata.Provider) (hasRemote, lost bool, err error) {
	l := x.lookup(ctx)
	if r := x.o.Identify; r != nil {
		identify(&l, r)
		providers = first(providers, r.SearchProviderName, metadata.Provider.Name)
	}
	l.IsAutomated = x.o.Automated
	if l.ProviderIDs == nil {
		l.ProviderIDs = map[string]string{}
	}
	addIDs(l.ProviderIDs, temp.Item.ProviderIDs)
	var foreignOverview, foreignTagline bool
	for _, p := range providers {
		r, err := x.s.metadata.ask(ctx, p, l)
		if ctx.Err() != nil {
			return hasRemote, lost, ctx.Err()
		}
		if err != nil {
			lost = true
			x.fail(p.Name(), err)
			continue
		}
		if r == nil || r.Item == nil {
			continue
		}
		// Texte in einer anderen Sprache weichen, wenn ein späterer Anbieter sie in der gewünschten hat.
		t, n := temp.Item, r.Item
		if sameLanguage(r.Language, l.Language) {
			if foreignOverview && n.Overview != "" {
				t.Overview, foreignOverview = "", false
			}
			if foreignTagline && n.Tagline != "" {
				t.Tagline, foreignTagline = "", false
			}
		} else {
			foreignOverview = foreignOverview || t.Overview == "" && n.Overview != ""
			foreignTagline = foreignTagline || t.Tagline == "" && n.Tagline != ""
		}
		merge(&gathered{Item: n, People: r.People}, temp, nil, false, false, false)
		addIDs(l.ProviderIDs, t.ProviderIDs)
		x.reason |= event.ReasonDownload
		hasRemote = true
	}
	return hasRemote, lost, nil
}

// addIDs ergänzt gültige Kennungen, wo keine oder eine unbrauchbare steht (MergeNewData).
func addIDs(to, from map[string]string) {
	for k, v := range from {
		if !local.ValidProviderID(k, v) {
			continue
		}
		have := k
		for o := range to {
			if strings.EqualFold(o, k) {
				have = o
			}
		}
		if !local.ValidProviderID(have, to[have]) {
			delete(to, have)
			to[k] = v
		}
	}
}

func identify(l *metadata.Lookup, r *dto.RemoteSearchResult) {
	ids := map[string]string{}
	addIDs(ids, r.ProviderIds)
	if l.Kind == dto.BaseItemKindEpisode || l.Kind == dto.BaseItemKindSeason { // die Auswahl galt der Serie
		l.SeriesProviderIDs, l.ProviderIDs = ids, map[string]string{}
		return
	}
	l.ProviderIDs, l.Name, l.Year = ids, r.Name, r.ProductionYear
}

// ask fragt einen Anbieter; höchstens so viele gleichzeitig wie eingestellt.
func (x *refresher) ask(ctx context.Context, p metadata.Provider, l metadata.Lookup) (*metadata.Result, error) {
	release, err := x.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return p.Metadata(ctx, l)
}

func (x *refresher) remoteImages(ctx context.Context, p imageSource, l metadata.Lookup) ([]metadata.RemoteImage, error) {
	release, err := x.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	list, err := p.remote.Images(ctx, l)
	for n := range list {
		list[n].Provider = p.name
	}
	return list, err
}

func (x *refresher) acquire(ctx context.Context) (release func(), err error) {
	select {
	case x.limit <- struct{}{}:
		return func() { <-x.limit }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readLocal liest NFO- oder XML-Datei. Ein Fehler darin zählt nicht als Ausfall: Er bliebe sonst bei jedem Lauf.
func (x *run) readLocal(ctx context.Context, temp *gathered) error {
	i := x.i
	var r *local.Result
	var err error
	if playlistFile(i) != "" {
		if l, err := x.s.readPlaylist(ctx, i); err != nil {
			x.s.Log.Warn("Wiedergabeliste nicht lesbar", "datei", i.Path, "fehler", err)
		} else if len(l) > 0 {
			temp.Item.Links = l
			x.reason |= event.ReasonImport
		}
	}
	if local.ListPath(i) != "" {
		r, err = local.ReadList(ctx, i)
	} else {
		path := ""
		if x.series != nil {
			path = x.series.Path
		}
		r, err = local.ReadNfo(ctx, i, path, x.s.nfoOptions())
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		x.s.Log.Warn("Metadatendatei nicht lesbar", "eintrag", x.name(), "fehler", err)
		return nil
	}
	if r == nil || r.Item == nil {
		return nil
	}
	var loaded []dto.ImageType
	for _, b := range r.RemoteImages {
		if i.Image(b.Type, 0) == nil || x.o.replaces(b.Type) {
			if ok, _ := x.download(ctx, b, false); ok {
				loaded = append(loaded, b.Type)
			}
		}
	}
	x.o.keep(loaded)
	if x.mergeImages(r.Images) {
		x.reason |= event.ReasonImages
	}
	if len(r.Links) > 0 {
		if r.Item.Links, err = x.s.resolveLinks(ctx, i.Kind, r.Links); err != nil {
			return err
		}
	}
	merge(&gathered{Item: r.Item, People: r.People}, temp, nil, false, true, x.links())
	x.reason |= event.ReasonImport
	if err := x.s.importUserData(ctx, i, r.UserData); err != nil && !errors.Is(err, context.Canceled) {
		x.s.Log.Warn("Wiedergabestand aus NFO nicht übernommen", "eintrag", x.name(), "fehler", err)
	}
	return nil
}
