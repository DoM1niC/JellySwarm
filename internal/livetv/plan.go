package livetv

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Planung von Aufnahmen: der Teil von DefaultLiveTvService, der Einzel- und Serienaufnahmen mit dem Programm abgleicht.

var everyDay = []dto.DayOfWeek{dto.DayOfWeekSunday, dto.DayOfWeekMonday, dto.DayOfWeekTuesday, dto.DayOfWeekWednesday, dto.DayOfWeekThursday, dto.DayOfWeekFriday, dto.DayOfWeekSaturday}

// NewSeriesTimer sind die Vorgaben für eine neue Aufnahme, auf Wunsch passend zu einer Sendung (GetNewTimerDefaultsAsync).
func (s *Service) NewSeriesTimer(p *store.Item) SeriesTimer {
	c := s.Config.LiveTv()
	t := SeriesTimer{ServiceName: ServiceName, PrePaddingSeconds: max(c.PrePaddingSeconds, 0), PostPaddingSeconds: max(c.PostPaddingSeconds, 0),
		RecordAnyTime: true, RecordNewOnly: true, Days: slices.Clone(everyDay), KeepUntil: dto.KeepUntilUntilDeleted}
	if p != nil {
		t.SeriesID, t.ProgramID, t.RecordNewOnly, t.Name = p.ExternalSeriesID, p.ExternalID, !p.IsRepeat, p.Name
	}
	t.SkipEpisodesInLibrary = t.RecordNewOnly
	return t
}

func (s *Service) program(ctx context.Context, external string) (*store.Item, error) {
	if blank(external) {
		return nil, nil
	}
	i, err := s.Store.Item(ctx, s.ProgramID(external))
	if err != nil || i == nil || i.Kind != dto.BaseItemKindLiveTvProgram {
		return nil, err
	}
	return i, nil
}

// findProgram sucht die Sendung einer Aufnahme, zur Not nach Sender und Beginn.
func (s *Service) findProgram(ctx context.Context, t *Timer) (*store.Item, error) {
	i, err := s.program(ctx, t.ProgramID)
	if err != nil || i != nil {
		return i, err
	}
	q := &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindLiveTvProgram}, Limit: 1, OrderBy: []store.Order{{By: dto.ItemSortByStartDate}},
		MinStartDate: dto.At(t.StartDate.Add(-3 * time.Minute)), MaxStartDate: dto.At(t.StartDate.Add(3 * time.Minute))}
	if !blank(t.ChannelID) {
		q.ChannelIDs = []dto.ID{s.ChannelID(t.ChannelID)}
	}
	l, _, err := s.Store.Find(ctx, q, store.LoadAll)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// channelNames ordnet Sendern in der Datenbank ihre Kennung beim Tuner zu.
func (s *Service) channelNames(ctx context.Context, programs ...*store.Item) (map[dto.ID]string, error) {
	r := map[dto.ID]string{}
	for _, p := range programs {
		if !p.ChannelID.IsEmpty() {
			r[p.ChannelID] = ""
		}
	}
	l, err := s.Store.Items(ctx, slices.Collect(maps.Keys(r)), store.Load{})
	for _, c := range l {
		r[c.ID] = c.ExternalID
	}
	return r, err
}

// describe überträgt die Angaben einer Sendung in die Aufnahme (CopyProgramInfoToTimerInfo).
func describe(t *Timer, p *store.Item, channels map[dto.ID]string) {
	if id := channels[p.ChannelID]; !blank(id) {
		t.ChannelID = id
	}
	t.Name, t.StartDate, t.EndDate, t.SeasonNumber, t.EpisodeNumber = p.Name, p.StartDate, p.EndDate, p.ParentIndexNumber, p.IndexNumber
	t.IsMovie, t.ProductionYear, t.EpisodeTitle, t.OriginalAirDate = p.IsMovie, p.ProductionYear, p.EpisodeTitle, p.PremiereDate.Ptr()
	t.IsProgramSeries, t.IsSeries, t.IsRepeat, t.CommunityRating = p.IsSeries, p.IsSeries, p.IsRepeat, p.CommunityRating
	t.Overview, t.OfficialRating, t.SeriesID, t.ProviderIDs, t.Tags = p.Overview, p.OfficialRating, p.ExternalSeriesID, p.ProviderIDs, p.Tags
	t.SeriesProviderIDs = map[string]string{}
	for k, v := range p.ProviderIDs {
		if len(k) > 6 && strings.EqualFold(k[:6], "Series") {
			t.SeriesProviderIDs[k[6:]] = v
		}
	}
}

// adopt überträgt die Angaben zur Sendung aus einer frisch geplanten Aufnahme und lässt den Stand (UpdateExistingTimerWithNewMetadata).
func (t *Timer) adopt(n *Timer) {
	t.ChannelID, t.CommunityRating, t.EndDate, t.EpisodeNumber, t.EpisodeTitle, t.Genres = n.ChannelID, n.CommunityRating, n.EndDate, n.EpisodeNumber, n.EpisodeTitle, n.Genres
	t.IsMovie, t.IsSeries, t.Tags, t.IsProgramSeries, t.IsRepeat, t.Name = n.IsMovie, n.IsSeries, n.Tags, n.IsProgramSeries, n.IsRepeat, n.Name
	t.OfficialRating, t.OriginalAirDate, t.Overview, t.ProductionYear, t.ProgramID = n.OfficialRating, n.OriginalAirDate, n.Overview, n.ProductionYear, n.ProgramID
	t.SeasonNumber, t.StartDate, t.ShowID, t.ProviderIDs, t.SeriesProviderIDs = n.SeasonNumber, n.StartDate, n.ShowID, n.ProviderIDs, n.SeriesProviderIDs
}

// CreateTimer plant eine einzelne Aufnahme. Eine abgesagte oder fertige zur selben Sendung lebt wieder auf.
func (s *Service) CreateTimer(ctx context.Context, t Timer) (string, error) {
	s.timers.plan.Lock()
	defer s.timers.plan.Unlock()
	p, err := s.findProgram(ctx, &t)
	if err != nil {
		return "", err
	}
	if p != nil {
		c, err := s.channelNames(ctx, p)
		if err != nil {
			return "", err
		}
		describe(&t, p, c)
		t.ShowID = p.ShowID
	}
	if blank(t.ChannelID) || t.StartDate.IsZero() || !t.EndDate.After(t.StartDate.Time) {
		return "", fmt.Errorf("%w: Sender, Beginn und Ende sind nötig", ErrInvalid)
	}
	if t.stop().Before(time.Now()) {
		return "", fmt.Errorf("%w: die Sendung ist schon vorbei", ErrInvalid)
	}
	t.ID, t.IsManual = dto.NewID().String(), true
	busy := false
	if err := s.changeTimers(func(l []Timer) ([]Timer, bool) {
		n := programIndex(l, t.ProgramID)
		if n < 0 {
			return append(l, t), true
		}
		if busy = l[n].Status != dto.RecordingStatusCancelled && l[n].Status != dto.RecordingStatusCompleted; busy {
			return l, false
		}
		l[n].Status, l[n].IsManual, t.ID = dto.RecordingStatusNew, true, l[n].ID
		return l, true
	}); err != nil {
		return "", err
	}
	if busy {
		return "", fmt.Errorf("%w: A scheduled recording already exists for this program.", ErrInvalid)
	}
	s.notify("TimerCreated", t.ID, t.ProgramID) // das Original verschweigt eine wiederbelebte, andere Geräte zeigten sie dann nicht
	return t.ID, nil
}

// UpdateTimer ändert Vor- und Nachlauf; eine laufende Aufnahme bleibt, wie sie ist.
func (s *Service) UpdateTimer(id string, t Timer) error {
	if _, ok := s.Timer(id); !ok {
		return ErrNotFound
	}
	return s.editTimer(id, func(x *Timer) bool {
		if s.activePath(x.ID) != nil {
			return false
		}
		x.PrePaddingSeconds, x.PostPaddingSeconds, x.IsPrePaddingRequired, x.IsPostPaddingRequired = t.PrePaddingSeconds, t.PostPaddingSeconds, t.IsPrePaddingRequired, t.IsPostPaddingRequired
		return true
	})
}

// CancelTimer sagt eine Aufnahme ab; läuft sie schon, endet sie, und was bis dahin aufgenommen ist, bleibt.
func (s *Service) CancelTimer(id string) error { return s.cancel(id, false, true) }

func (s *Service) cancel(id string, seriesGone, manual bool) error {
	news := false
	err := s.changeTimers(func(l []Timer) ([]Timer, bool) {
		n := timerIndex(l, id)
		if n < 0 {
			return l, false
		}
		t := &l[n]
		news = t.Status != dto.RecordingStatusCancelled
		t.Status, t.IsManual = dto.RecordingStatusCancelled, t.IsManual || manual
		if blank(t.SeriesTimerID) || seriesGone {
			return slices.Delete(l, n, n+1), true
		}
		return l, true // bleibt stehen, sonst plante die Serie sie gleich wieder ein
	})
	if news {
		s.notify("TimerCancelled", id, "")
	}
	s.stopRecording(id)
	return err
}

// CreateSeriesTimer plant eine Serienaufnahme und gleich alle Folgen, die im Programm stehen.
func (s *Service) CreateSeriesTimer(ctx context.Context, t SeriesTimer) (string, error) {
	s.timers.plan.Lock()
	defer s.timers.plan.Unlock()
	p, err := s.program(ctx, t.ProgramID)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", fmt.Errorf("%w: SeriesId for program not found", ErrInvalid)
	}
	t.ID, t.SeriesID, t.ServiceName = dto.NewID().String(), p.ExternalSeriesID, ServiceName
	if blank(t.Name) {
		t.Name = p.Name
	}
	if err := s.changeSeries(func(l []SeriesTimer) ([]SeriesTimer, bool) { return append(l, t), true }); err != nil {
		return "", err
	}
	// Was schon einzeln geplant ist, gehört jetzt dazu, wird aber nicht mehr abgesagt.
	if err := s.changeTimers(func(l []Timer) (_ []Timer, changed bool) {
		for n := range l {
			x := &l[n]
			if x.Status != dto.RecordingStatusCompleted && (strings.EqualFold(x.ProgramID, t.ProgramID) || !blank(t.SeriesID) && strings.EqualFold(x.SeriesID, t.SeriesID)) {
				x.SeriesTimerID, x.IsManual, changed = t.ID, true, true
			}
		}
		return l, changed
	}); err != nil {
		return "", err
	}
	s.notify("SeriesTimerCreated", TimerID(t.ID), t.ProgramID)
	return t.ID, s.planSeries(ctx, &t, true, false)
}

// UpdateSeriesTimer ändert eine Serienaufnahme und plant ihre Folgen neu. Name, Sendung und Serie bleiben.
func (s *Service) UpdateSeriesTimer(ctx context.Context, id string, t SeriesTimer) error {
	s.timers.plan.Lock()
	defer s.timers.plan.Unlock()
	found := false
	err := s.changeSeries(func(l []SeriesTimer) ([]SeriesTimer, bool) {
		n := seriesIndex(l, id)
		if found = n >= 0; !found {
			return l, false
		}
		o := l[n]
		t.ID, t.ProgramID, t.Name, t.ServiceName, t.Overview, t.SeriesID = o.ID, o.ProgramID, o.Name, o.ServiceName, o.Overview, o.SeriesID
		l[n] = t
		return l, true
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return s.planSeries(ctx, &t, true, true)
}

// CancelSeriesTimer löscht eine Serienaufnahme samt allen geplanten Folgen.
func (s *Service) CancelSeriesTimer(id string) error {
	s.timers.plan.Lock()
	defer s.timers.plan.Unlock()
	for _, t := range s.allTimers() {
		if strings.EqualFold(t.SeriesTimerID, id) {
			if err := s.cancel(t.ID, true, true); err != nil {
				return err
			}
		}
	}
	gone := false
	err := s.changeSeries(func(l []SeriesTimer) ([]SeriesTimer, bool) {
		n := len(l)
		l = slices.DeleteFunc(l, func(t SeriesTimer) bool { return strings.EqualFold(t.ID, id) })
		gone = len(l) != n
		return l, gone
	})
	if gone {
		s.notify("SeriesTimerCancelled", TimerID(id), "")
	}
	return err
}

// refreshTimers gleicht alle Aufnahmen mit dem neuen Programm ab (RefreshSeriesTimers, RefreshTimers).
func (s *Service) refreshTimers(ctx context.Context) error {
	s.timers.plan.Lock()
	defer s.timers.plan.Unlock()
	for _, t := range s.SeriesTimers() {
		if err := s.planSeries(ctx, &t, false, true); err != nil {
			return err
		}
	}
	l := s.Timers()
	var ids []dto.ID
	bound := func(t *Timer) bool { return !blank(t.ProgramID) && !blank(t.ChannelID) }
	for n := range l {
		if bound(&l[n]) {
			ids = append(ids, s.ProgramID(l[n].ProgramID))
		}
	}
	programs, err := s.Store.Items(ctx, ids, store.LoadAll)
	if err != nil {
		return err
	}
	known := make(map[string]*store.Item, len(programs))
	for _, p := range programs {
		known[strings.ToLower(p.ExternalID)] = p
	}
	// Verschiebt sich eine Sendung, bekommt sie eine neue Kennung. Das Original löscht dann die Aufnahme; hier wandert sie mit.
	moved := map[string]*store.Item{}
	for n := range l {
		t := &l[n]
		if !bound(t) || known[strings.ToLower(t.ProgramID)] != nil || t.Status == dto.RecordingStatusCancelled || t.Name == "" {
			continue
		}
		f, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindLiveTvProgram}, ChannelIDs: []dto.ID{s.ChannelID(t.ChannelID)}, Name: t.Name,
			MinStartDate: dto.At(t.StartDate.Add(-2 * time.Hour)), MaxStartDate: dto.At(t.StartDate.Add(2 * time.Hour)), MinEndDate: dto.Now()}, store.LoadAll)
		if err != nil {
			return err
		}
		if len(f) > 0 {
			away := func(p *store.Item) time.Duration { return p.StartDate.Sub(t.StartDate.Time).Abs() }
			moved[t.ID] = slices.MinFunc(f, func(a, b *store.Item) int { return cmp.Compare(away(a), away(b)) })
			programs = append(programs, moved[t.ID])
		}
	}
	channels, err := s.channelNames(ctx, programs...)
	if err != nil {
		return err
	}
	now := time.Now()
	return s.changeTimers(func(l []Timer) (r []Timer, changed bool) {
		for n := range l {
			t := l[n]
			if t.Status == dto.RecordingStatusCompleted || s.activePath(t.ID) != nil {
				r = append(r, t)
				continue
			}
			p := known[strings.ToLower(t.ProgramID)]
			if m := moved[t.ID]; m != nil && programIndex(l, m.ExternalID) < 0 {
				p, t.ProgramID, t.ShowID = m, m.ExternalID, m.ShowID
			}
			changed = true
			if now.After(t.EndDate.Time) || bound(&t) && p == nil {
				continue
			}
			if bound(&t) && t.RetryCount == 0 { // nach einem Fehlversuch steht der neue Beginn in der Aufnahme selbst
				describe(&t, p, channels)
			}
			r = append(r, t)
		}
		return r, changed
	})
}

// planSeries gleicht die Folgen einer Serienaufnahme mit dem Programm ab (UpdateTimersForSeriesTimer).
func (s *Service) planSeries(ctx context.Context, st *SeriesTimer, settings, deleteInvalid bool) error {
	wanted, err := s.episodes(ctx, st)
	if err != nil {
		return err
	}
	have := make([]bool, len(wanted))
	if st.SkipEpisodesInLibrary {
		if have, err = s.inLibrary(ctx, wanted); err != nil {
			return err
		}
	}
	var created, cancelled []Timer
	now := time.Now()
	err = s.changeTimers(func(l []Timer) ([]Timer, bool) {
		var enabled []string
		for n := range wanted {
			w := wanted[n]
			at := timerIndex(l, w.ID)
			if at < 0 {
				at = programIndex(l, w.ProgramID)
			}
			if at < 0 {
				if st.skips(&w) || have[n] {
					w.Status = dto.RecordingStatusCancelled
				} else {
					enabled = append(enabled, w.ID)
				}
				l, created = append(l, w), append(created, w)
				continue
			}
			t := &l[at]
			if s.activePath(t.ID) != nil {
				continue
			}
			if t.RetryCount == 0 {
				t.adopt(&w)
			}
			w.IsManual = t.IsManual
			if !w.IsManual {
				t.Status = dto.RecordingStatusNew
				if st.skips(&w) || have[n] {
					t.Status = dto.RecordingStatusCancelled
				}
			}
			if t.Status != dto.RecordingStatusCancelled && t.Status != dto.RecordingStatusCompleted {
				enabled = append(enabled, t.ID)
			}
			if settings {
				t.KeepUntil, t.Priority = st.KeepUntil, st.Priority
				t.IsPrePaddingRequired, t.IsPostPaddingRequired, t.PrePaddingSeconds, t.PostPaddingSeconds = st.IsPrePaddingRequired, st.IsPostPaddingRequired, st.PrePaddingSeconds, st.PostPaddingSeconds
			}
			t.SeriesTimerID = st.ID
		}
		if st.SkipEpisodesInLibrary {
			cancelDuplicates(l, enabled)
		}
		if deleteInvalid {
			for n := range l {
				t := &l[n]
				if strings.EqualFold(t.SeriesTimerID, st.ID) && t.Status == dto.RecordingStatusNew && t.StartDate.After(now) && timerIndex(wanted, t.ID) < 0 && programIndex(wanted, t.ProgramID) < 0 {
					t.Status = dto.RecordingStatusCancelled
					cancelled = append(cancelled, *t)
				}
			}
		}
		return l, len(wanted) > 0 || len(cancelled) > 0
	})
	if err != nil {
		return err
	}
	for _, t := range created {
		s.notify("TimerCreated", t.ID, t.ProgramID)
	}
	for _, t := range cancelled {
		s.notify("TimerCancelled", t.ID, "")
	}
	return nil
}

// episodes sind die Aufnahmen, die sich aus dem Programm für eine Serie ergeben (GetTimersForSeries).
func (s *Service) episodes(ctx context.Context, st *SeriesTimer) ([]Timer, error) {
	q := &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindLiveTvProgram}, ExternalSeriesID: st.SeriesID, MinEndDate: dto.Now(), OrderBy: []store.Order{{By: dto.ItemSortByStartDate}}}
	if st.SeriesID == "" {
		if blank(st.Name) { // sonst wäre es jede Sendung
			return nil, nil
		}
		q.Name = st.Name
	}
	if !st.RecordAnyChannel {
		q.ChannelIDs = []dto.ID{s.ChannelID(st.ChannelID)}
	}
	programs, _, err := s.Store.Find(ctx, q, store.LoadAll)
	if err != nil {
		return nil, err
	}
	channels, err := s.channelNames(ctx, programs...)
	if err != nil {
		return nil, err
	}
	r := make([]Timer, 0, len(programs))
	for _, p := range programs {
		t := Timer{ID: md5(st.ID + p.ExternalID), ProgramID: p.ExternalID, SeriesTimerID: st.ID, ShowID: p.ShowID, Priority: st.Priority, KeepUntil: st.KeepUntil, Status: dto.RecordingStatusNew,
			PrePaddingSeconds: st.PrePaddingSeconds, PostPaddingSeconds: st.PostPaddingSeconds, IsPrePaddingRequired: st.IsPrePaddingRequired, IsPostPaddingRequired: st.IsPostPaddingRequired}
		if !st.RecordAnyChannel {
			t.ChannelID = st.ChannelID
		}
		describe(&t, p, channels)
		t.fix()
		r = append(r, t)
	}
	return r, nil
}

// skips meldet, ob die Serienaufnahme diese Folge auslässt (ShouldCancelTimerForSeriesTimer ohne den Blick in die Bibliothek). Das Original
// vergleicht Uhrzeiten in UTC und verliert so jede Serie, sobald die Uhren umgestellt werden; hier zählt die Ortszeit.
func (st *SeriesTimer) skips(t *Timer) bool {
	if t.IsManual {
		return false
	}
	if !st.RecordAnyTime {
		clock := func(x dto.Time) time.Duration {
			h, m, s := x.Local().Clock()
			return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second
		}
		d := (clock(st.StartDate) - clock(t.StartDate)).Abs()
		if min(d, 24*time.Hour-d) >= 10*time.Minute {
			return true
		}
	}
	return st.RecordNewOnly && t.IsRepeat || !st.RecordAnyChannel && !strings.EqualFold(t.ChannelID, st.ChannelID)
}

// inLibrary sieht nach, welche Folgen es schon gibt (IsProgramAlreadyInLibrary).
func (s *Service) inLibrary(ctx context.Context, l []Timer) ([]bool, error) {
	r := make([]bool, len(l))
	series := map[string][]dto.ID{}
	type episode struct {
		name            string
		season, episode int
	}
	seen := map[episode]bool{}
	for n, t := range l {
		if t.SeasonNumber == nil || t.EpisodeNumber == nil || t.Name == "" {
			continue
		}
		e := episode{t.Name, *t.SeasonNumber, *t.EpisodeNumber}
		have, known := seen[e]
		if !known {
			ids, ok := series[t.Name]
			if !ok {
				var err error
				if ids, _, err = s.Store.QueryIDs(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindSeries}, Name: t.Name}); err != nil {
					return nil, err
				}
				series[t.Name] = ids
			}
			if len(ids) > 0 {
				f, _, err := s.Store.QueryIDs(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindEpisode}, AncestorIDs: ids, ParentIndexNumber: t.SeasonNumber, IndexNumber: t.EpisodeNumber, IsVirtual: dto.P(false), Limit: 1})
				if err != nil {
					return nil, err
				}
				have = len(f) > 0
			}
			seen[e] = have
		}
		r[n] = have
	}
	return r, nil
}

// cancelDuplicates lässt von mehreren Ausstrahlungen derselben Folge nur die früheste stehen (SearchForDuplicateShowIds). In der ShowId aus
// XMLTV steckt nur die Folge, nicht die Staffel; das Original hält deshalb S1E5 und S2E5 für dasselbe. Hier zählen beide Nummern mit.
func cancelDuplicates(l []Timer, enabled []string) {
	groups := map[string][]*Timer{}
	for n := range l {
		t := &l[n]
		if !slices.ContainsFunc(enabled, func(id string) bool { return strings.EqualFold(id, t.ID) }) || blank(t.ShowID) || strings.HasSuffix(t.ShowID, "0000") {
			continue
		}
		key := fmt.Sprint(t.ShowID, "|", dto.V(t.SeasonNumber), "|", dto.V(t.EpisodeNumber))
		groups[key] = append(groups[key], t)
	}
	for _, g := range groups {
		slices.SortStableFunc(g, func(a, b *Timer) int { return cmp.Or(a.StartDate.Compare(b.StartDate.Time), cmp.Compare(a.ID, b.ID)) })
		for _, t := range g[1:] {
			t.Status = dto.RecordingStatusCancelled
		}
	}
}
