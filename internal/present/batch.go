package present

import (
	"context"
	"errors"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// ErrMissing meldet einen fehlenden Eintrag in der Liste.
var ErrMissing = errors.New("Eintrag fehlt")

// batch hält alles, was die Antworten einer Seite gemeinsam brauchen.
type batch struct {
	p     *Service
	ctx   context.Context
	u     *store.User
	o     *Options
	items []*store.Item

	known    map[dto.ID]*store.Item // Eltern, Serien, Staffeln …; nil = gibt es nicht
	tree     *store.Tree
	stand    map[dto.ID]*store.UserData
	resume   map[dto.ID]*store.UserData // jüngste andere Fassung eines Films
	played   map[dto.ID]store.PlayCount
	children map[dto.ID]int
	names    map[dto.ID]dto.ItemCounts
	artists  map[string]*store.Item // nach bereinigtem Namen
	people   map[dto.ID][]store.Person
	persons  map[string]*store.Item
	sources  map[dto.ID][]dto.MediaSourceInfo
	versions map[dto.ID][]store.Version
	folders  map[dto.ID][]dto.ID // Serien, die auf mehrere Ordner verteilt sind
	extras   map[dto.ID][]store.ExtraCount
	chapters map[dto.ID][]store.Chapter
	trick    map[dto.ID]map[int]dto.TrickplayInfoDto
	lyrics   map[dto.ID]bool
	albums   map[string]dto.ID           // Musikvideos: Album nach Namen
	current  map[dto.ID]*dto.BaseItemDto // Sender: was gerade läuft
	planned  func(program, series string) (timer, status, seriesTimer string)
}

// Bilder und Anbieter-Kennungen reichen für verwandte Einträge.
var related = store.Load{Images: true, Providers: true}

// need lädt fehlende Einträge auf einmal.
func (b *batch) need(ids []dto.ID) error {
	var fehlt []dto.ID
	for _, id := range ids {
		if id.IsEmpty() {
			continue
		}
		if _, ok := b.known[id]; !ok {
			b.known[id] = nil
			fehlt = append(fehlt, id)
		}
	}
	if len(fehlt) == 0 {
		return nil
	}
	l, err := b.p.Store.Items(b.ctx, fehlt, related)
	for _, i := range l {
		b.known[i.ID] = i
	}
	return err
}

// get liefert einen verwandten Eintrag; nil, wenn es ihn nicht gibt.
func (b *batch) get(id dto.ID) (*store.Item, error) {
	if id.IsEmpty() {
		return nil, nil
	}
	if i, ok := b.known[id]; ok {
		return i, nil
	}
	err := b.need([]dto.ID{id})
	return b.known[id], err
}

// displayParent ist DisplayParentId.
func displayParent(i *store.Item) dto.ID {
	switch i.Kind {
	case dto.BaseItemKindEpisode:
		return i.SeasonID
	case dto.BaseItemKindSeason:
		return i.SeriesID
	}
	return i.ParentID
}

// firstParent ist der erste vorhandene unter DisplayParentId, OwnerId und ParentId.
func firstParent(i *store.Item) dto.ID {
	for _, id := range []dto.ID{displayParent(i), i.OwnerID, i.ParentID} {
		if !id.IsEmpty() {
			return id
		}
	}
	return dto.EmptyID
}

func (b *batch) load() error {
	s, o := b.p.Store, b.o
	// Verwandte Einträge ebenenweise: Staffel → Serie, Lied → Album → Künstler.
	var ids []dto.ID
	for _, i := range b.items {
		ids = append(ids, firstParent(i), i.ChannelID)
		if i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason) {
			ids = append(ids, i.SeriesID, i.SeasonID)
		}
	}
	for range 4 {
		if err := b.need(ids); err != nil {
			return err
		}
		var next []dto.ID
		for _, id := range ids {
			if i := b.known[id]; i != nil && (inheritsImages(i) || i.Kind == dto.BaseItemKindFolder) {
				if _, ok := b.known[firstParent(i)]; !ok {
					next = append(next, firstParent(i))
				}
			}
		}
		if len(next) == 0 {
			break
		}
		ids = next
	}

	if err := b.loadUserData(); err != nil {
		return err
	}
	if err := b.loadPrograms(); err != nil {
		return err
	}
	if err := b.loadArtists(); err != nil {
		return err
	}
	var err error
	auswahl := func(f func(*store.Item) bool) (l []*store.Item, ids []dto.ID) {
		for _, i := range b.items {
			if f(i) {
				l, ids = append(l, i), append(ids, i.ID)
			}
		}
		return l, ids
	}
	if b.u != nil && o.has(dto.ItemFieldsChildCount) {
		if err = b.loadChildren(); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsItemCounts) {
		if err = b.loadNameCounts(); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsPeople) {
		if err = b.loadPeople(); err != nil {
			return err
		}
	}
	videos, videoIDs := auswahl((*store.Item).IsVideo)
	if o.has(dto.ItemFieldsMediaSources) || o.has(dto.ItemFieldsMediaStreams) {
		l, _ := auswahl(media.Playable)
		if b.sources, err = b.p.Media.SourcesOf(b.ctx, l, b.u); err != nil {
			return err
		}
	}
	if len(videos) > 0 && b.versions == nil && (o.has(dto.ItemFieldsMediaSourceCount) || o.has(dto.ItemFieldsTrickplay) || o.has(dto.ItemFieldsSpecialFeatureCount) || o.has(dto.ItemFieldsLocalTrailerCount)) {
		if b.versions, err = s.Versions(b.ctx, videos); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsTrickplay) && len(videos) > 0 {
		var l []dto.ID
		for _, id := range videoIDs {
			for _, v := range b.versions[id] {
				l = append(l, v.Item.ID)
			}
		}
		if b.trick, err = s.Trickplay(b.ctx, l...); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsSpecialFeatureCount) || o.has(dto.ItemFieldsLocalTrailerCount) {
		if b.folders, err = s.SeriesFolders(b.ctx, b.items); err != nil {
			return err
		}
		var l []dto.ID
		for _, i := range b.items {
			l = append(l, b.owners(i)...)
		}
		if b.extras, err = s.ExtraCounts(b.ctx, l); err != nil {
			return err
		}
	}
	if o.has(dto.ItemFieldsChapters) {
		_, l := auswahl(func(i *store.Item) bool { return i.IsVideo() || i.Kind == dto.BaseItemKindAudioBook })
		if b.chapters, err = s.Chapters(b.ctx, l...); err != nil {
			return err
		}
	}
	if _, ids := auswahl((*store.Item).IsAudio); len(ids) > 0 {
		if b.lyrics, err = s.WithLyrics(b.ctx, ids); err != nil {
			return err
		}
	}
	var alben []string
	for _, i := range b.items {
		if i.Kind == dto.BaseItemKindMusicVideo && i.Album != "" {
			alben = append(alben, i.Album)
		}
	}
	if len(alben) > 0 {
		l, err := s.ItemsByNames(b.ctx, dto.BaseItemKindMusicAlbum, alben, store.Load{})
		if err != nil {
			return err
		}
		b.albums = map[string]dto.ID{}
		for n, i := range l {
			b.albums[n] = i.ID
		}
	}
	return nil
}

// owners sind die Einträge, deren Extras zu i zählen: bei Videos alle Fassungen, bei Serien alle Ordner.
func (b *batch) owners(i *store.Item) []dto.ID {
	if l := b.folders[i.ID]; len(l) > 0 {
		return l
	}
	l := b.versions[i.ID]
	if len(l) == 0 {
		return []dto.ID{i.ID}
	}
	ids := make([]dto.ID, len(l))
	for n, v := range l {
		ids[n] = v.Item.ID
	}
	return ids
}

func byName(i *store.Item) bool {
	return i.Is(dto.BaseItemKindPerson, dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindStudio, dto.BaseItemKindYear) ||
		i.Kind == dto.BaseItemKindMusicArtist && i.ParentID.IsEmpty()
}

// countsBelow ist SupportsUserDataFromChildren.
func countsBelow(i *store.Item) bool {
	return folder(i) && i.ChannelID.IsEmpty() && !byName(i) && !i.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserView, dto.BaseItemKindUserRootFolder, dto.BaseItemKindChannel,
		dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder)
}

// folderKinds sind die Arten, die im Original von Folder abstammen.
var folderKinds = []store.Kind{
	dto.BaseItemKindFolder, dto.BaseItemKindAggregateFolder, dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindUserView,
	dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist, dto.BaseItemKindMusicAlbum, dto.BaseItemKindPhotoAlbum,
	dto.BaseItemKindChannel, dto.BaseItemKindChannelFolderItem, dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindManualPlaylistsFolder,
}

// folder ist IsFolder.
func folder(i *store.Item) bool {
	return i.Is(folderKinds...) || i.Kind == dto.BaseItemKindMusicArtist && !i.ParentID.IsEmpty()
}

// playedStatus ist SupportsPlayedStatus eines Ordners.
func playedStatus(i *store.Item) bool {
	switch i.Kind {
	case dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindUserView, dto.BaseItemKindPhotoAlbum, dto.BaseItemKindAggregateFolder,
		dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist:
		return false
	case dto.BaseItemKindPlaylist:
		return i.MediaType == dto.MediaTypeVideo
	}
	return folder(i)
}

// inheritsImages ist SupportsInheritedParentImages.
func inheritsImages(i *store.Item) bool {
	switch i.Kind {
	case dto.BaseItemKindFolder, dto.BaseItemKindSeason, dto.BaseItemKindMusicAlbum, dto.BaseItemKindAggregateFolder, dto.BaseItemKindChannelFolderItem:
		return true
	}
	return i.IsVideo() || i.IsAudio()
}

// supportsPeople ist SupportsPeople.
func supportsPeople(i *store.Item) bool {
	return i.IsVideo() || i.IsAudio() || i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindBoxSet, dto.BaseItemKindBook, dto.BaseItemKindMusicAlbum)
}

func (b *batch) loadUserData() error {
	if b.u == nil || b.o.NoUserData {
		return nil
	}
	s := b.p.Store
	var err error
	if b.stand, err = s.UserDataFor(b.ctx, b.u.ID, b.items); err != nil {
		return err
	}
	var ordner, filme []*store.Item
	for _, i := range b.items {
		if countsBelow(i) && (playedStatus(i) || b.o.has(dto.ItemFieldsRecursiveItemCount)) {
			ordner = append(ordner, i)
		}
		if i.IsVideo() && i.PrimaryVersionID.IsEmpty() {
			filme = append(filme, i)
		}
	}
	if len(ordner) > 0 {
		if b.played, err = s.PlayCounts(b.ctx, b.u, ordner); err != nil {
			return err
		}
	}
	if len(filme) == 0 {
		return nil
	}
	versionen, err := s.Versions(b.ctx, filme)
	if err != nil {
		return err
	}
	var weitere []*store.Item
	for _, l := range versionen {
		for _, v := range l[1:] {
			weitere = append(weitere, v.Item)
		}
	}
	if len(weitere) == 0 {
		return nil
	}
	stand, err := s.UserDataFor(b.ctx, b.u.ID, weitere)
	if err != nil {
		return err
	}
	b.resume = map[dto.ID]*store.UserData{}
	for _, i := range filme {
		stand[i.ID] = b.stand[i.ID]
	}
	for id, l := range versionen {
		if len(l) < 2 {
			continue
		}
		if n := store.MostRecentlyPlayed(l, stand, func(d *store.UserData) bool { return d.PlaybackPositionTicks > 0 || d.Played }); n >= 0 {
			b.resume[id] = stand[l[n].Item.ID]
		}
	}
	return nil
}

func (b *batch) loadArtists() error {
	var namen []string
	for _, i := range b.items {
		namen = append(append(namen, i.Artists...), i.AlbumArtists...)
	}
	for _, i := range b.known { // Alben als Bildquelle ihrer Lieder
		if i != nil && i.Kind == dto.BaseItemKindMusicAlbum {
			namen = append(namen, i.AlbumArtists...)
		}
	}
	var err error
	b.artists, err = b.p.Store.ArtistsByName(b.ctx, namen, related)
	return err
}

func (b *batch) artist(name string) *store.Item { return b.artists[store.CleanValue(name)] }

// loadChildren ist GetChildCountBatch: Ansichten zählen die Ordner, für die sie stehen.
func (b *batch) loadChildren() error {
	quellen := map[dto.ID][]dto.ID{}
	var libs []library.Library
	physisch := func(i *store.Item) []dto.ID { return i.Data.PhysicalFolderIds }
	for _, i := range b.items {
		switch {
		case !folder(i):
		case i.Kind == dto.BaseItemKindCollectionFolder:
			quellen[i.ID] = physisch(i)
		case i.Kind != dto.BaseItemKindUserView:
			quellen[i.ID] = []dto.ID{i.ID}
		case originalFolder(i.Data.ViewType) || i.Data.ViewType == "movies" || i.Data.ViewType == "tvshows":
			oben := i.Data.DisplayParentId
			if oben.IsEmpty() {
				oben = i.ParentID
			}
			p, err := b.get(oben)
			if err != nil {
				return err
			}
			if p != nil && p.ID != i.ID && p.Kind != dto.BaseItemKindUserView {
				if p.Kind == dto.BaseItemKindCollectionFolder {
					quellen[i.ID] = physisch(p)
				} else {
					quellen[i.ID] = []dto.ID{p.ID}
				}
				continue
			}
			if originalFolder(i.Data.ViewType) {
				continue
			}
			if libs == nil {
				if libs, err = b.p.Library.Libraries(b.ctx); err != nil {
					return err
				}
			}
			for _, l := range libs {
				if t := l.Item.Data.CollectionType; slices.Contains(b.u.Config.GroupedFolders, l.Item.ID) && (t == i.Data.ViewType || t == "") && b.u.LibraryAllowed(l.Item.ID) {
					quellen[i.ID] = append(quellen[i.ID], physisch(l.Item)...)
				}
			}
		}
	}
	var l []*store.Item
	eigene := map[dto.ID]*store.Item{}
	for _, i := range b.items {
		eigene[i.ID] = i
	}
	fertig := map[dto.ID]bool{}
	for _, ids := range quellen {
		for _, id := range ids {
			if fertig[id] {
				continue
			}
			fertig[id] = true
			if i := eigene[id]; i != nil {
				l = append(l, i)
			} else {
				l = append(l, &store.Item{ID: id})
			}
		}
	}
	zahl, err := b.p.Store.ChildCounts(b.ctx, b.u, l)
	if err != nil {
		return err
	}
	b.children = make(map[dto.ID]int, len(quellen))
	for _, i := range b.items {
		if i.Kind == dto.BaseItemKindUserView && i.Data.ViewType == "playlists" {
			f := store.NewQuery(b.u)
			f.IncludeTypes = []store.Kind{dto.BaseItemKindPlaylist}
			l, _, err := b.p.Store.Find(b.ctx, f, store.Load{})
			if err == nil {
				l, err = b.p.Store.VisibleItems(b.ctx, b.u, l)
			}
			if err != nil {
				return err
			}
			b.children[i.ID] = len(l)
		}
	}
	for id, ids := range quellen {
		n := 0
		for _, q := range ids {
			n += zahl[q]
		}
		b.children[id] = n
	}
	return nil
}

// originalFolder ist UserView.EnableOriginalFolder.
func originalFolder(t string) bool {
	return slices.Contains([]string{"books", "musicvideos", "homevideos", "photos", "music", "boxsets"}, t)
}

// hasNameCounts: Arten, die ihre Titel zählen.
func hasNameCounts(k store.Kind) bool {
	return slices.Contains([]store.Kind{dto.BaseItemKindGenre, dto.BaseItemKindMusicArtist, dto.BaseItemKindMusicGenre, dto.BaseItemKindPerson, dto.BaseItemKindStudio, dto.BaseItemKindYear}, k)
}

func (b *batch) loadNameCounts() error {
	gruppen := map[store.Kind][]*store.Item{}
	for _, i := range b.items {
		if hasNameCounts(i.Kind) {
			gruppen[i.Kind] = append(gruppen[i.Kind], i)
		}
	}
	b.names = map[dto.ID]dto.ItemCounts{}
	f := b.o.Counted
	if f == nil {
		f = store.NewQuery(b.u)
	}
	if b.o.Counted == nil && b.u != nil && b.p.Scope != nil && len(gruppen) > 0 {
		var err error
		if f.TopParentIDs, err = b.p.Scope(b.ctx, b.u); err != nil {
			return err
		}
	}
	for _, l := range gruppen {
		m, err := b.p.Store.NameCounts(b.ctx, f, l, b.o.Counted != nil)
		if err != nil {
			return err
		}
		for id, c := range m {
			b.names[id] = c
		}
	}
	return nil
}

func (b *batch) loadPeople() error {
	var ids []dto.ID
	for _, i := range b.items {
		if supportsPeople(i) {
			ids = append(ids, i.ID)
		}
	}
	var err error
	if b.people, err = b.p.Store.People(b.ctx, ids...); err != nil {
		return err
	}
	gesehen := map[string]bool{}
	var namen []string
	for _, l := range b.people {
		for _, x := range l {
			if !gesehen[x.Name] {
				gesehen[x.Name] = true
				namen = append(namen, x.Name)
			}
		}
	}
	// Gesucht wird wie im Original über die Kennung aus dem Namen; so treffen auch andere Schreibweisen.
	kennung := make(map[dto.ID][]string, len(namen))
	var l []dto.ID
	for _, n := range namen {
		id := library.NameID(b.p.Config, dto.BaseItemKindPerson, n)
		kennung[id] = append(kennung[id], n)
		l = append(l, id)
	}
	personen, err := b.p.Store.Items(b.ctx, l, store.Load{Images: true})
	if err != nil {
		return err
	}
	b.persons = make(map[string]*store.Item, len(namen))
	for _, i := range personen {
		if b.u != nil && len(b.u.Policy.BlockedTags) > 0 && slices.ContainsFunc(i.Tags, func(t string) bool {
			return slices.ContainsFunc(b.u.Policy.BlockedTags, func(x string) bool { return strings.EqualFold(x, t) })
		}) {
			continue
		}
		for _, n := range kennung[i.ID] {
			b.persons[n] = i
		}
	}
	return nil
}
