package stats

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	topRows = 10
	maxDays = 62  // bis hierher ein Balken je Tag,
	maxWeek = 400 // bis hierher je Woche, darüber je Monat
)

// Totals fasst Wiedergaben zusammen. „Fertig“ und „offen“ zählen Paare aus Benutzer und Titel: Wer einen Film auf drei Abende verteilt und beendet, hat ihn einmal zu Ende
// gesehen. Bei Titeln ohne bekannte Laufzeit lässt sich das nicht sagen, sie fehlen in beiden Zahlen.
type Totals struct {
	Plays, Viewers, Titles int
	Seconds                int64
	Finished, Open         int
}

// Row ist eine Zeile einer Rangliste.
type Row struct {
	Id   dto.ID
	Name string
	Kind store.Kind `json:",omitzero"`
	Totals
	Last dto.Time
}

// Share ist ein Anteil, zum Beispiel ein Client oder ein Wiedergabeweg.
type Share struct {
	Name    string
	Plays   int
	Seconds int64
}

// Bucket ist ein Balken des Verlaufs; Sekunden nach Art.
type Bucket struct {
	Date                           string // erster Tag
	Movies, Episodes, Music, Other int64
	Plays                          int
}

// Overview ist die Übersicht eines Zeitraums.
type Overview struct {
	Totals                                  Totals
	Previous                                *Totals `json:",omitzero"` // gleich langer Zeitraum davor
	Unit                                    string  // day, week oder month
	Buckets                                 dto.List[Bucket]
	Hours                                   dto.List[dto.List[int64]] // Wochentag ab Montag → Stunde → Sekunden
	Methods, Clients, Reasons               dto.List[Share]
	MovieRows, SeriesRows, UserRows, Albums dto.List[Row]
	Since                                   *dto.Time `json:",omitzero"` // älteste Aufzeichnung überhaupt
}

type pairKey struct{ user, item dto.ID }

// tally zählt mit.
type tally struct {
	Totals
	last  dto.Time
	pairs map[pairKey]int8 // 1 offen, 2 fertig
	users map[dto.ID]bool
	items map[dto.ID]bool
}

func newTally() *tally {
	return &tally{pairs: map[pairKey]int8{}, users: map[dto.ID]bool{}, items: map[dto.ID]bool{}}
}

func known(p *store.Playback) bool { return p.Completed || p.RunTimeTicks > 0 }

func (t *tally) add(p *store.Playback) {
	t.Plays++
	t.Seconds += p.Seconds
	t.users[p.UserID], t.items[p.ItemID] = true, true
	if p.Started.After(t.last.Time) {
		t.last = p.Started
	}
	if k := (pairKey{p.UserID, p.ItemID}); p.Completed {
		t.pairs[k] = 2
	} else if known(p) {
		t.pairs[k] = max(t.pairs[k], 1)
	}
}

func (t *tally) sum() Totals {
	r := t.Totals
	r.Viewers, r.Titles = len(t.users), len(t.items)
	for _, x := range t.pairs {
		if x == 2 {
			r.Finished++
		} else {
			r.Open++
		}
	}
	return r
}

// ranking sammelt Zeilen je Titel, Serie oder Benutzer.
type ranking struct {
	rows  map[string]*tally
	named map[string]*Row
}

func newRanking() *ranking { return &ranking{map[string]*tally{}, map[string]*Row{}} }

func (r *ranking) add(key string, p *store.Playback, id dto.ID, name string, kind store.Kind) {
	t := r.rows[key]
	if t == nil {
		t = newTally()
		r.rows[key] = t
		r.named[key] = &Row{}
	}
	t.add(p)
	// Der jüngste Name gilt, auch wenn ein Titel zwischendurch umbenannt wurde.
	*r.named[key] = Row{Id: id, Name: name, Kind: kind}
}

// list ordnet nach sort: plays, viewers, seconds, last, name, finished oder open.
func (r *ranking) list(sort string) dto.List[Row] {
	l := dto.List[Row]{}
	for k, t := range r.rows {
		x := *r.named[k]
		x.Totals, x.Last = t.sum(), t.last
		l = append(l, x)
	}
	by := func(a, b Row) int { return cmp.Or(cmp.Compare(b.Plays, a.Plays), cmp.Compare(b.Seconds, a.Seconds)) }
	switch sort {
	case "viewers":
		by = func(a, b Row) int { return cmp.Or(cmp.Compare(b.Viewers, a.Viewers), cmp.Compare(b.Plays, a.Plays)) }
	case "seconds":
		by = func(a, b Row) int { return cmp.Compare(b.Seconds, a.Seconds) }
	case "last":
		by = func(a, b Row) int { return b.Last.Compare(a.Last.Time) }
	case "finished":
		by = func(a, b Row) int { return cmp.Or(cmp.Compare(b.Finished, a.Finished), cmp.Compare(b.Plays, a.Plays)) }
	case "open":
		by = func(a, b Row) int { return cmp.Or(cmp.Compare(b.Open, a.Open), cmp.Compare(b.Plays, a.Plays)) }
	case "name":
		by = func(a, b Row) int { return 0 }
	}
	slices.SortFunc(l, func(a, b Row) int {
		return cmp.Or(by(a, b), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Id.String(), b.Id.String()))
	})
	return l
}

func first(l dto.List[Row]) dto.List[Row] { return l[:min(len(l), topRows)] }

// titleOf ordnet eine Wiedergabe dem Titel zu, unter dem sie in Ranglisten steht: Folgen der Serie, Musik dem Album. Serien ohne Kennung stammen aus alten Aufzeichnungen
// gelöschter Folgen, sie finden über den Namen zusammen. Bei Alben steht statt ihrer Kennung noch die eines Titels daraus, siehe albumIDs.
func titleOf(p *store.Playback, series map[string]dto.ID) (key string, id dto.ID, name string, kind store.Kind) {
	switch {
	case p.Kind == dto.BaseItemKindEpisode && p.SeriesName != "":
		if id = p.SeriesID; id.IsEmpty() {
			id = series[strings.ToLower(p.SeriesName)]
		}
		return "s" + strings.ToLower(p.SeriesName) + id.String(), id, p.SeriesName, dto.BaseItemKindSeries
	case p.Kind == dto.BaseItemKindAudio && p.SeriesName != "":
		return "a" + strings.ToLower(p.SeriesName), p.ItemID, p.SeriesName, dto.BaseItemKindMusicAlbum
	}
	return "i" + p.ItemID.String(), p.ItemID, p.Name, p.Kind
}

// albumIDs setzt bei Alben die Kennung ein; aufgezeichnet ist nur der Titel. Gibt es ihn nicht mehr, bleibt sie leer.
func (s *Service) albumIDs(ctx context.Context, l dto.List[Row]) error {
	var ids []dto.ID
	for _, r := range l {
		if r.Kind == dto.BaseItemKindMusicAlbum {
			ids = append(ids, r.Id)
		}
	}
	albums := map[dto.ID]dto.ID{} // Titel → Album
	above := map[dto.ID][]dto.ID{}
	for step := 0; len(ids) > 0 && step < 3; step++ { // Album / CD 1 / Titel
		items, err := s.Store.Items(ctx, ids, store.Load{})
		if err != nil {
			return err
		}
		next := map[dto.ID][]dto.ID{}
		for _, i := range items {
			titles := above[i.ID]
			if step == 0 {
				titles = []dto.ID{i.ID}
			}
			if i.Kind == dto.BaseItemKindMusicAlbum {
				for _, t := range titles {
					albums[t] = i.ID
				}
			} else if !i.ParentID.IsEmpty() {
				next[i.ParentID] = append(next[i.ParentID], titles...)
			}
		}
		above, ids = next, slices.Collect(maps.Keys(next))
	}
	for n := range l {
		if l[n].Kind == dto.BaseItemKindMusicAlbum {
			l[n].Id = albums[l[n].Id]
		}
	}
	return nil
}

func seriesIDs(l []*store.Playback) map[string]dto.ID {
	m := map[string]dto.ID{}
	for _, p := range l {
		if !p.SeriesID.IsEmpty() {
			m[strings.ToLower(p.SeriesName)] = p.SeriesID
		}
	}
	return m
}

// UserNames liefert die Namen aller Benutzer.
func (s *Service) UserNames(ctx context.Context) (map[dto.ID]string, error) {
	l, err := s.Store.Users(ctx)
	m := map[dto.ID]string{}
	for _, u := range l {
		m[u.ID] = u.Label()
	}
	return m, err
}

const deletedUser = "Gelöschter Benutzer"

// Overview wertet einen Zeitraum aus; loc bestimmt Tage und Stunden.
func (s *Service) Overview(ctx context.Context, f store.PlaybackFilter, loc *time.Location) (*Overview, error) {
	l, err := s.Store.Playbacks(ctx, f)
	if err != nil {
		return nil, err
	}
	names, err := s.UserNames(ctx)
	if err != nil {
		return nil, err
	}
	o := &Overview{Buckets: dto.List[Bucket]{}}
	oldest, err := s.Store.Playbacks(ctx, store.PlaybackFilter{Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(oldest) > 0 {
		o.Since = &oldest[0].Started
	}
	if !f.From.IsZero() && o.Since != nil && o.Since.Before(f.From) {
		b := f
		b.From, b.To = f.From.Add(-f.To.Sub(f.From)), f.From
		before, err := s.Store.Playbacks(ctx, b)
		if err != nil {
			return nil, err
		}
		t := newTally()
		for _, p := range before {
			t.add(p)
		}
		sum := t.sum()
		o.Previous = &sum
	}
	for range 7 {
		o.Hours = append(o.Hours, make(dto.List[int64], 24))
	}
	from := f.From
	if from.IsZero() && len(l) > 0 {
		from = l[0].Started.Time
	}
	bucket := o.frame(from, f.To, loc)
	all, movies, series, users, albums := newTally(), newRanking(), newRanking(), newRanking(), newRanking()
	methods, clients, reasons := map[string]*Share{}, map[string]*Share{}, map[string]*Share{}
	count := func(m map[string]*Share, name string, p *store.Playback) {
		if m[name] == nil {
			m[name] = &Share{Name: name}
		}
		m[name].Plays++
		m[name].Seconds += p.Seconds
	}
	ids := seriesIDs(l)
	for _, p := range l {
		all.add(p)
		if b := bucket(p.Started.Time); b != nil {
			b.Plays++
			switch p.Kind {
			case dto.BaseItemKindMovie:
				b.Movies += p.Seconds
			case dto.BaseItemKindEpisode:
				b.Episodes += p.Seconds
			case dto.BaseItemKindAudio, dto.BaseItemKindAudioBook:
				b.Music += p.Seconds
			default:
				b.Other += p.Seconds
			}
		}
		spread(o.Hours, p, loc)
		if p.Method != "" {
			count(methods, p.Method, p)
		}
		if p.Client != "" {
			count(clients, p.Client, p)
		}
		if _, why, ok := strings.Cut(p.Detail, " a:"); ok && p.Method == string(dto.PlayMethodTranscode) {
			if _, why, ok = strings.Cut(why, " "); ok {
				for r := range strings.SplitSeq(why, ",") {
					count(reasons, r, p)
				}
			}
		}
		key, id, name, kind := titleOf(p, ids)
		switch kind {
		case dto.BaseItemKindSeries:
			series.add(key, p, id, name, kind)
		case dto.BaseItemKindMusicAlbum:
			albums.add(key, p, id, name, kind)
		default:
			movies.add(key, p, id, name, kind)
		}
		users.add(p.UserID.String(), p, p.UserID, cmp.Or(names[p.UserID], deletedUser), "")
	}
	o.Totals = all.sum()
	o.Methods, o.Clients, o.Reasons = shares(methods), shares(clients), shares(reasons)
	o.MovieRows, o.SeriesRows, o.UserRows, o.Albums = first(movies.list("plays")), first(series.list("seconds")), first(users.list("seconds")), first(albums.list("plays"))
	return o, s.albumIDs(ctx, o.Albums)
}

func shares(m map[string]*Share) dto.List[Share] {
	l := dto.List[Share]{}
	for _, x := range m {
		l = append(l, *x)
	}
	slices.SortFunc(l, func(a, b Share) int { return cmp.Or(cmp.Compare(b.Plays, a.Plays), strings.Compare(a.Name, b.Name)) })
	return l
}

// spread verteilt eine Wiedergabe auf die Stunden, in denen sie lief.
func spread(hours dto.List[dto.List[int64]], p *store.Playback, loc *time.Location) {
	at, left := p.Started.In(loc), p.Seconds
	for n := 0; left > 0 && n < 48; n++ {
		part := min(left, int64(3600-at.Minute()*60-at.Second()))
		hours[(int(at.Weekday())+6)%7][at.Hour()] += part
		left -= part
		at = at.Add(time.Duration(part) * time.Second)
	}
}

func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// frame legt die Balken des Zeitraums an, auch die leeren, und liefert die Zuordnung eines Zeitpunkts.
func (o *Overview) frame(from, to time.Time, loc *time.Location) func(time.Time) *Bucket {
	if o.Unit = "day"; from.IsZero() {
		return func(time.Time) *Bucket { return nil }
	}
	from, to = from.In(loc), to.In(loc)
	switch days := to.Sub(from).Hours() / 24; {
	case days > maxWeek:
		o.Unit = "month"
	case days > maxDays:
		o.Unit = "week"
	}
	begin := func(t time.Time) time.Time {
		t = day(t.In(loc))
		switch o.Unit {
		case "week":
			return t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
		case "month":
			return t.AddDate(0, 0, 1-t.Day())
		}
		return t
	}
	at := map[string]int{}
	for t := begin(from); !t.After(to) && len(o.Buckets) < 1000; {
		name := t.Format(time.DateOnly)
		at[name] = len(o.Buckets)
		o.Buckets = append(o.Buckets, Bucket{Date: name})
		switch o.Unit {
		case "week":
			t = t.AddDate(0, 0, 7)
		case "month":
			t = t.AddDate(0, 1, 0)
		default:
			t = t.AddDate(0, 0, 1)
		}
	}
	return func(t time.Time) *Bucket {
		if n, ok := at[begin(t).Format(time.DateOnly)]; ok {
			return &o.Buckets[n]
		}
		return nil
	}
}

// Titles ist die vollständige Rangliste; what ist movies, series, music oder users.
func (s *Service) Titles(ctx context.Context, f store.PlaybackFilter, what, sort string) (dto.List[Row], error) {
	switch what {
	case "series":
		f.Kinds = []store.Kind{dto.BaseItemKindEpisode}
	case "music":
		f.Kinds = []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}
	case "movies":
		f.Kinds = []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindVideo, dto.BaseItemKindMusicVideo}
	}
	person := ""
	if what == "users" { // hier meint die Suche den Benutzer, nicht den Titel
		person, f.Search = strings.ToLower(strings.TrimSpace(f.Search)), ""
	}
	l, err := s.Store.Playbacks(ctx, f)
	if err != nil {
		return nil, err
	}
	r := newRanking()
	if what == "users" {
		names, err := s.UserNames(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			if n := cmp.Or(names[p.UserID], deletedUser); strings.Contains(strings.ToLower(n), person) {
				r.add(p.UserID.String(), p, p.UserID, n, "")
			}
		}
		return r.list(sort), nil
	}
	ids := seriesIDs(l)
	for _, p := range l {
		key, id, name, kind := titleOf(p, ids)
		r.add(key, p, id, name, kind)
	}
	rows := r.list(sort)
	return rows, s.albumIDs(ctx, rows)
}

// Viewer ist, wie ein Benutzer einen Titel gesehen hat.
type Viewer struct {
	Row
	Progress int // weiteste Stelle in Prozent; bei Serien 0
}

// EpisodeRow ist eine Folge einer Serie.
type EpisodeRow struct {
	Row
	Season, Episode *int
}

// Title ist die Auswertung eines Films oder einer Serie.
type Title struct {
	Row
	Viewers  dto.List[Viewer]
	Episodes dto.List[EpisodeRow]
	Stops    dto.List[int] // wo abgebrochen wurde: je zehn Prozent der Laufzeit, nur offene Paare
	// Was Jellyfin selbst über alle Zeit weiß, auch von vor der Aufzeichnung.
	Known struct{ Played, Started, Plays int }
}

func percent(p *store.Playback) int {
	if p.Completed {
		return 100
	}
	if p.RunTimeTicks <= 0 {
		return 0
	}
	return int(max(0, min(100, p.PositionTicks*100/p.RunTimeTicks)))
}

// Title wertet einen Titel aus; nil, wenn ihn niemand gesehen hat.
func (s *Service) Title(ctx context.Context, id dto.ID, f store.PlaybackFilter) (*Title, error) {
	f.Item, f.Series = id, dto.EmptyID
	l, err := s.Store.Playbacks(ctx, f)
	if err != nil {
		return nil, err
	}
	series := len(l) == 0
	if series {
		f.Item, f.Series = dto.EmptyID, id
		if l, err = s.Store.Playbacks(ctx, f); err != nil || len(l) == 0 {
			return nil, err
		}
	}
	names, err := s.UserNames(ctx)
	if err != nil {
		return nil, err
	}
	r := &Title{Viewers: dto.List[Viewer]{}, Episodes: dto.List[EpisodeRow]{}, Stops: make(dto.List[int], 10)}
	users, episodes := newRanking(), newRanking()
	far, best, numbers := map[dto.ID]int{}, map[pairKey]int{}, map[dto.ID]*store.Playback{}
	all := newTally()
	for _, p := range l {
		all.add(p)
		users.add(p.UserID.String(), p, p.UserID, cmp.Or(names[p.UserID], deletedUser), "")
		if series {
			episodes.add(p.ItemID.String(), p, p.ItemID, p.Name, p.Kind)
			numbers[p.ItemID] = p
			r.Row = Row{Id: id, Name: p.SeriesName, Kind: dto.BaseItemKindSeries}
		} else {
			r.Row = Row{Id: id, Name: p.Name, Kind: p.Kind}
			if p.Kind == dto.BaseItemKindEpisode && p.SeriesName != "" {
				r.Name = p.SeriesName + " · " + p.Name
			}
			far[p.UserID] = max(far[p.UserID], percent(p))
		}
		if k := (pairKey{p.UserID, p.ItemID}); known(p) {
			best[k] = max(best[k], percent(p))
		}
	}
	for k, x := range all.pairs {
		if x == 1 {
			r.Stops[min(9, best[k]/10)]++
		}
	}
	r.Totals, r.Last = all.sum(), all.last
	for _, x := range users.list("seconds") {
		r.Viewers = append(r.Viewers, Viewer{x, far[x.Id]})
	}
	for _, x := range episodes.list("name") {
		p := numbers[x.Id]
		r.Episodes = append(r.Episodes, EpisodeRow{x, p.Season, p.Episode})
	}
	slices.SortStableFunc(r.Episodes, func(a, b EpisodeRow) int {
		return cmp.Or(cmp.Compare(dto.V(a.Season), dto.V(b.Season)), cmp.Compare(dto.V(a.Episode), dto.V(b.Episode)))
	})
	if !series {
		states, err := s.Store.PlayStates(ctx, id, time.Time{})
		if err != nil {
			return nil, err
		}
		for _, x := range states {
			if r.Known.Plays += x.Plays; x.Played {
				r.Known.Played++
			} else {
				r.Known.Started++
			}
		}
	}
	return r, nil
}
