package library

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// inherits sagt, was Ordner aus ihrem Inhalt übernehmen (EnableUpdating…FromChildren, SupportsCumulativeRunTimeTicks, SupportsDateLastMediaAdded).
var inherits = map[store.Kind]struct{ premiere, genres, studios, rating, runtime, added bool }{
	dto.BaseItemKindMusicAlbum:  {premiere: true, genres: true, studios: true, runtime: true},
	dto.BaseItemKindMusicArtist: {genres: true, runtime: true},
	dto.BaseItemKindBoxSet:      {premiere: true, genres: true, studios: true, rating: true},
	dto.BaseItemKindPlaylist:    {genres: true, studios: true, rating: true, runtime: true},
	dto.BaseItemKindSeason:      {premiere: true},
	dto.BaseItemKindSeries:      {added: true},
}

// note merkt den Grund einer Änderung.
func (x *run) note(changed bool, r event.Reason) {
	if changed {
		x.reason |= r
	}
}

// contents liefert die Einträge, aus denen ein Ordner seine Angaben bezieht (GetChildrenForMetadataUpdates).
func (x *run) contents(ctx context.Context) ([]*store.Item, error) {
	i, l := x.i, store.Load{Providers: true}
	switch i.Kind {
	case dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist:
		return x.s.Store.Items(ctx, linkedIDs(i), l)
	case dto.BaseItemKindMusicAlbum:
		return x.s.Store.Descendants(ctx, i.ID, l, dto.BaseItemKindAudio, dto.BaseItemKindAudioBook)
	case dto.BaseItemKindMusicArtist:
		if byName(i) {
			q := store.NewQuery(nil)
			q.IncludeTypes, q.ArtistIDs = []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindMusicVideo}, []dto.ID{i.ID}
			items, _, err := x.s.Store.Find(ctx, q, l)
			return items, err
		}
		return x.s.Store.Descendants(ctx, i.ID, l, dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicVideo)
	case dto.BaseItemKindSeason:
		return x.s.Store.Descendants(ctx, i.ID, l, dto.BaseItemKindEpisode)
	}
	return x.s.Store.Descendants(ctx, i.ID, l)
}

func linkedIDs(i *store.Item) []dto.ID {
	ids := make([]dto.ID, len(i.Links))
	for n, l := range i.Links {
		ids[n] = l.ItemID
	}
	return ids
}

// distinctFold fasst ohne Rücksicht auf Groß- und Kleinschreibung zusammen.
func distinctFold(items []*store.Item, of func(*store.Item) []string) []string {
	r, seen := []string{}, map[string]bool{}
	for _, i := range items {
		for _, t := range of(i) {
			if k := strings.ToLower(t); !seen[k] {
				seen[k] = true
				r = append(r, t)
			}
		}
	}
	return r
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.EqualFunc(a, b, strings.EqualFold)
}

// fromContents übernimmt Angaben aus dem Inhalt eines Ordners (UpdateMetadataFromChildren).
func (x *run) fromContents(ctx context.Context, full bool) error {
	i := x.i
	w, ok := inherits[i.Kind]
	if !ok || !full && !w.added {
		return nil
	}
	l, err := x.contents(ctx)
	if err != nil {
		return err
	}
	if w.added {
		var newest dto.Time
		for _, c := range l {
			if !c.IsFolder && !c.IsVirtualItem && c.DateCreated.After(newest.Time) {
				newest = c.DateCreated
			}
		}
		if !i.DateLastMediaAdded.Equal(newest.Time) {
			i.DateLastMediaAdded = newest
			x.reason |= event.ReasonImport
		}
	}
	if !full {
		return nil
	}
	if w.runtime {
		var ticks int64
		for _, c := range l {
			if !c.IsFolder {
				ticks += dto.V(c.RunTimeTicks)
			}
		}
		if i.RunTimeTicks == nil || *i.RunTimeTicks != ticks {
			i.RunTimeTicks = &ticks
			x.reason |= event.ReasonImport
		}
	}
	if i.Kind == dto.BaseItemKindSeason {
		x.note(set(&i.IsVirtualItem, i.Path == "" && !slices.ContainsFunc(l, func(e *store.Item) bool { return e.Path != "" })), event.ReasonEdit)
	}
	if i.IsLocked {
		return nil
	}
	if w.premiere && len(l) > 0 {
		x.premiereFrom(l)
	}
	if w.genres && !i.IsLockedField(dto.MetadataFieldGenres) {
		if g := distinctFold(l, func(c *store.Item) []string { return c.Genres }); !sameNames(i.Genres, g) {
			i.Genres = g
			x.reason |= event.ReasonEdit
		}
	}
	if w.studios && !i.IsLockedField(dto.MetadataFieldStudios) {
		if g := distinctFold(l, func(c *store.Item) []string { return c.Studios }); !sameNames(i.Studios, g) {
			i.Studios = g
			x.reason |= event.ReasonEdit
		}
	}
	if w.rating && !i.IsLockedField(dto.MetadataFieldOfficialRating) {
		if r := x.lowestRating(l); r != "" && !strings.EqualFold(r, i.OfficialRating) {
			i.OfficialRating = r
			x.reason |= event.ReasonEdit
		}
	}
	if i.Kind == dto.BaseItemKindMusicAlbum {
		x.albumFrom(l)
	}
	return nil
}

func (x *run) premiereFrom(l []*store.Item) {
	i := x.i
	var date dto.Time
	year, unknown := 0, false
	for n, c := range l {
		if !c.PremiereDate.IsZero() && (date.IsZero() || c.PremiereDate.Before(date.Time)) {
			date = c.PremiereDate
		}
		y := dto.V(c.ProductionYear)
		unknown = unknown || y == 0
		if n == 0 || y < year {
			year = y
		}
	}
	if !date.IsZero() {
		if !i.PremiereDate.Equal(date.Time) {
			i.PremiereDate = date
			x.reason |= event.ReasonEdit
		}
		year, unknown = date.Year(), false
	}
	if year > 0 && !unknown {
		x.note(setPtr(&i.ProductionYear, &year), event.ReasonEdit)
	}
}

// lowestRating ist die niedrigste Freigabe im Inhalt; unbekannte gelten als höchste (UpdateRatingToItems).
func (x *run) lowestRating(l []*store.Item) string {
	best, score, sub := "", 0, 0
	country := x.country()
	for _, r := range distinctFold(l, func(c *store.Item) []string { return []string{c.OfficialRating} }) {
		if r == "" {
			continue
		}
		s, u := 1001, 1001
		if v := localize.RatingScore(r, country); v != nil {
			s, u = v.Score, dto.V(v.SubScore)
		}
		if best == "" || cmp.Or(cmp.Compare(s, score), cmp.Compare(u, sub)) < 0 {
			best, score, sub = r, s, u
		}
	}
	return best
}

// mostFrequent zählt Werte und stellt den häufigsten voran.
func mostFrequent(l []*store.Item, of func(*store.Item) []string) []string {
	names, count := []string{}, map[string]int{}
	for _, i := range l {
		for _, t := range of(i) {
			k := strings.ToLower(t)
			if count[k] == 0 {
				names = append(names, t)
			}
			count[k]++
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return count[strings.ToLower(b)] - count[strings.ToLower(a)] })
	return names
}

// albumFrom übernimmt Name, Künstler und Kennungen eines Albums aus seinen Titeln (AlbumMetadataService).
func (x *run) albumFrom(songs []*store.Item) {
	i := x.i
	if !i.IsLockedField(dto.MetadataFieldName) {
		if n := slices.IndexFunc(songs, func(s *store.Item) bool { return s.Album != "" }); n >= 0 {
			x.note(set(&i.Name, songs[n].Album), event.ReasonEdit)
		}
	}
	for to, of := range map[*[]string]func(*store.Item) []string{
		&i.Artists:      func(s *store.Item) []string { return s.Artists },
		&i.AlbumArtists: func(s *store.Item) []string { return s.AlbumArtists },
	} {
		if l := mostFrequent(songs, of); !slices.Equal(*to, l) {
			*to = l
			x.reason |= event.ReasonEdit
		}
	}
	for _, p := range []string{"MusicBrainzAlbumArtist", "MusicBrainzAlbum", "MusicBrainzReleaseGroup"} {
		l := mostFrequent(songs, func(s *store.Item) []string { return []string{s.Provider(p)} })
		if len(l) > 0 && l[0] != "" && !strings.EqualFold(l[0], i.Provider(p)) {
			i.SetProvider(p, l[0])
			x.reason |= event.ReasonEdit
		}
	}
}

// beforeSave bringt den Eintrag vor dem ersten Speichern in Ordnung (BeforeSaveInternal).
func (x *run) beforeSave(ctx context.Context, full bool) error {
	i := x.i
	if err := x.fromContents(ctx, full || x.reason != 0); err != nil {
		return err
	}
	if fromFile(i.Path) {
		if e, err := (resolve.Disk{}).Stat(i.Path); err == nil && differs(e.Modified, i.DateModified) {
			i.DateModified = dto.At(e.Modified)
			if x.s.Config.Dates().UseFileCreationTimeForDateAdded && !e.Created.IsZero() {
				i.DateCreated = dto.At(e.Created)
			}
			if i.IsVideo() && x.saved {
				if err := x.s.dropExtracted(ctx, i); err != nil {
					return err
				}
			}
			x.reason |= event.ReasonImport
		}
	}
	switch {
	case x.series == nil:
	case i.Kind == dto.BaseItemKindEpisode:
		x.inSeries()
		var season dto.ID
		name := "Season Unknown"
		if x.season != nil {
			season, name = x.season.ID, x.season.Name
		} else if i.ParentIndexNumber != nil {
			name = localize.Format("NameSeasonNumber", "en-US", *i.ParentIndexNumber)
		}
		x.note(set(&i.SeasonID, season), event.ReasonImport)
		x.note(set(&i.SeasonName, name), event.ReasonImport)
	case i.Kind == dto.BaseItemKindSeason:
		x.inSeries()
	}
	if n := i.Data.IndexNumberEnd; n != nil && (i.IndexNumber == nil || *n < *i.IndexNumber) {
		i.Data.IndexNumberEnd = nil
		x.reason |= event.ReasonImport
	}
	if n := i.IndexNumber; i.Kind == dto.BaseItemKindSeason && n != nil && *n == 0 && !i.IsLocked && !i.IsLockedField(dto.MetadataFieldName) &&
		!strings.EqualFold(i.Name, x.lib.SeasonZeroDisplayName) {
		x.note(set(&i.Name, x.lib.SeasonZeroDisplayName), event.ReasonEdit)
	}
	key, err := x.presentationKey(ctx)
	if err != nil {
		return err
	}
	x.note(set(&i.PresentationUniqueKey, key), event.ReasonImport)
	if x.inheritRating() {
		x.reason |= event.ReasonImport
	}
	return nil
}

func (x *run) inSeries() {
	x.note(set(&x.i.SeriesName, x.series.Name), event.ReasonImport)
	x.note(set(&x.i.SeriesID, x.series.ID), event.ReasonImport)
	x.note(set(&x.i.SeriesPresentationUniqueKey, x.series.PresentationUniqueKey), event.ReasonImport)
}

// dropExtracted entfernt, was aus der alten Fassung einer Mediendatei gewonnen wurde.
func (s *Service) dropExtracted(ctx context.Context, i *store.Item) error {
	if s.Probe != nil {
		for _, dir := range s.Probe.ExtractedPaths(i.ID, i.Path) {
			resume := s.PauseWatch(dir)
			if err := os.RemoveAll(dir); err != nil {
				s.Log.Warn("Abgeleitete Daten nicht gelöscht", "ordner", dir, "fehler", err)
			}
			resume()
		}
	}
	return s.Store.DeleteExtracted(ctx, i.ID)
}

// presentationKey ist CreatePresentationUniqueKey.
func (x *run) presentationKey(ctx context.Context) (string, error) {
	i, group := x.i, x.lib.EnableAutomaticSeriesGrouping
	if _, _, remote := i.Remote(); remote { // Staffeln und Folgen verweisen auf den Schlüssel, den der Abgleich vergibt
		group = false
	}
	if i.Kind != dto.BaseItemKindSeries || !group {
		return store.PresentationKey(i, x.series, false, "", nil), nil
	}
	ids, err := x.s.Store.NewTree(nil).LibrariesOf(ctx, i)
	if err != nil {
		return "", err
	}
	names := make([]string, len(ids))
	for n, id := range ids {
		names[n] = id.String()
	}
	return store.PresentationKey(i, nil, true, x.language(), names), nil
}

// ratingOf ist CustomRatingForComparison bzw. OfficialRatingForComparison: die eigene Freigabe, sonst die des nächsten Elternteils.
func (x *run) ratingOf(of func(*store.Item) string) string {
	chain := []*store.Item{x.i}
	if x.i.Kind == dto.BaseItemKindEpisode && x.season != nil {
		chain = append(chain, x.season)
	}
	if x.i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason) && x.series != nil {
		chain = append(chain, x.series)
	}
	for _, p := range append(chain, x.parents...) {
		if r := of(p); r != "" {
			return r
		}
	}
	return ""
}

// inheritRating rechnet die Freigabe in den Wert um, nach dem Kinderkonten filtern (OnMetadataChanged).
func (x *run) inheritRating() (changed bool) {
	r := x.ratingOf(func(i *store.Item) string { return i.CustomRating })
	if r == "" {
		r = x.ratingOf(func(i *store.Item) string { return i.OfficialRating })
	}
	var score, sub *int
	if r != "" {
		if v := localize.RatingScore(r, x.country()); v != nil {
			score, sub = &v.Score, v.SubScore
		}
	}
	same := func(a, b *int) bool { return (a == nil) == (b == nil) && dto.V(a) == dto.V(b) }
	i := x.i
	if same(i.InheritedParentalRating, score) && same(i.InheritedParentalSubRating, sub) {
		return false
	}
	i.InheritedParentalRating, i.InheritedParentalSubRating = score, sub
	return true
}

func (x *run) namePath() string { return NamePath(x.s.Config, x.i.Kind, filepath.Base(x.i.Path)) }

// prepare ergänzt vor der Suche, was sich aus Dateinamen ergibt (BeforeMetadataRefresh).
func (x *run) prepare() (changed bool) {
	i := x.i
	if i.Name == "" && i.Path != "" {
		i.Name = naming.Stem(filepath.Base(i.Path))
		changed = true
	}
	switch {
	case i.Is(dto.BaseItemKindMovie, dto.BaseItemKindTrailer, dto.BaseItemKindMusicVideo, dto.BaseItemKindSeries) && i.ProductionYear == nil:
		_, year := naming.Default().CleanDateTime(i.Name)
		if year == nil && i.Kind != dto.BaseItemKindSeries && !i.IsInMixedFolder && i.Path != "" {
			_, year = naming.Default().CleanDateTime(filepath.Base(local.ContainingFolder(i)))
		}
		if year != nil {
			i.ProductionYear = year
			changed = true
		}
	case i.Kind == dto.BaseItemKindSeason && i.IndexNumber == nil && i.Path != "":
		parent := ""
		if len(x.parents) > 0 {
			parent = x.parents[0].Path
		}
		i.IndexNumber = naming.ParseSeason(i.Path, parent, true, true)
		changed = changed || i.IndexNumber != nil
	case i.Kind == dto.BaseItemKindEpisode && !i.IsLocked && i.Path != "":
		changed = x.episodeNumbers(x.o.ReplaceAllMetadata) || changed
	case byName(i) && i.Path != "":
		if p := x.namePath(); p != i.Path {
			i.Path = p
			changed = true
		}
	}
	return changed
}

func (x *run) episodeNumbers(force bool) bool {
	i := x.i
	n := func(p *int) int {
		if p == nil {
			return -1
		}
		return *p
	}
	state := func() [5]int {
		return [5]int{n(i.IndexNumber), n(i.ParentIndexNumber), n(i.Data.IndexNumberEnd), n(i.ProductionYear), int(i.PremiereDate.Unix())}
	}
	before := state()
	var parent *store.Item
	if len(x.parents) > 0 {
		parent = x.parents[0]
	}
	resolve.FillEpisodeNumbers(i, parent, x.season, x.series, force)
	return state() != before
}

func (x *run) links() bool {
	return x.i.Path != "" && !probe.Contained(x.s.Config.Data(), x.i.Path)
}

// lookup beschreibt den Eintrag für die Anbieter (GetLookupInfo). Hinaus gehen davon nur Titel, Jahr, Nummern und Kennungen.
func (x *run) lookup(ctx context.Context) metadata.Lookup {
	i := x.i
	l := metadata.Lookup{Kind: i.Kind, Name: i.Name, Year: i.ProductionYear, Path: i.Path, Language: x.language(), Country: x.country(),
		IndexNumber: i.IndexNumber, ParentIndexNumber: i.ParentIndexNumber, PremiereDate: i.PremiereDate, ProviderIDs: map[string]string{}}
	addIDs(l.ProviderIDs, i.ProviderIDs)
	switch i.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindTrailer:
		if folder := local.ContainingFolder(i); !i.IsInMixedFolder && folder != "" {
			l.Name = filepath.Base(folder)
			if t := i.Data.VideoType; (t == "" || t == dto.VideoTypeVideoFile || t == dto.VideoTypeIso) && strings.EqualFold(l.Name, filepath.Base(i.Path)) {
				l.Name = naming.Stem(l.Name)
			}
		}
	case dto.BaseItemKindEpisode, dto.BaseItemKindSeason:
		l.IndexNumberEnd, l.SeriesName = i.Data.IndexNumberEnd, i.SeriesName
		if x.series != nil {
			l.SeriesProviderIDs, l.SeriesDisplayOrder = map[string]string{}, x.series.Data.DisplayOrder
			addIDs(l.SeriesProviderIDs, x.series.ProviderIDs)
		}
	case dto.BaseItemKindMusicVideo:
		l.AlbumArtists = i.Artists
	case dto.BaseItemKindBook:
		if l.SeriesName = i.SeriesName; l.SeriesName == "" && len(x.parents) > 0 {
			l.SeriesName = x.parents[0].Name
		}
	case dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist:
		x.fromSongs(ctx, &l)
	}
	switch i.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindTrailer, dto.BaseItemKindSeries, dto.BaseItemKindMusicVideo:
		name, year := naming.Default().CleanDateTime(l.Name)
		if c, ok := naming.Default().CleanString(name); ok {
			name = c
		}
		if strings.TrimSpace(name) != "" {
			l.Name = name
		}
		if l.Year == nil {
			l.Year = year
		}
	}
	return l
}

// fromSongs nimmt Name und Kennungen aus den Titeln, solange Album oder Künstler selbst keine haben.
func (x *run) fromSongs(ctx context.Context, l *metadata.Lookup) {
	songs, err := x.contents(ctx)
	if err != nil {
		x.s.Log.Warn("Titel nicht lesbar", "eintrag", x.name(), "fehler", err)
		return
	}
	id := func(own, song string) {
		if l.ProviderIDs[own] == "" {
			if n := slices.IndexFunc(songs, func(s *store.Item) bool { return s.Provider(song) != "" }); n >= 0 {
				addIDs(l.ProviderIDs, map[string]string{own: songs[n].Provider(song)})
			}
		}
	}
	if x.i.Kind == dto.BaseItemKindMusicArtist {
		id("MusicBrainzArtist", "MusicBrainzAlbumArtist")
		return
	}
	l.AlbumArtists = x.i.AlbumArtists
	if n := slices.IndexFunc(songs, func(s *store.Item) bool { return s.Album != "" }); n >= 0 {
		l.Name = songs[n].Album
	}
	for _, p := range []string{"MusicBrainzAlbumArtist", "MusicBrainzAlbum", "MusicBrainzReleaseGroup"} {
		id(p, p)
	}
}

// albumPeople macht die Künstler eines Albums zu seinen Mitwirkenden (AlbumMetadataService.SetPeople).
func albumPeople(i *store.Item) (l []store.Person) {
	for _, g := range []struct {
		names []string
		kind  dto.PersonKind
	}{{i.AlbumArtists, dto.PersonKindAlbumArtist}, {i.Artists, dto.PersonKindArtist}} {
		for _, n := range g.names {
			if strings.TrimSpace(n) != "" {
				l = local.AddPerson(l, store.Person{Name: n, Type: g.kind})
			}
		}
	}
	return l
}
