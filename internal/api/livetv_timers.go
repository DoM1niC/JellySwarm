package api

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Geplante Aufnahmen (LiveTvController und LiveTvDtoService). Nach außen haben Aufnahmen eine andere Kennung als in der Datei; angenommen
// werden beide.

func imageTag(i *store.Item, t dto.ImageType) string {
	if i == nil {
		return ""
	}
	b := i.Image(t, 0)
	if b == nil {
		return ""
	}
	return images.CacheTag(i.Path, b.DateModified)
}

// timerDtos ist GetTimerInfoDto für viele Aufnahmen.
func (s *Server) timerDtos(ctx context.Context, l []livetv.Timer) (dto.List[dto.TimerInfoDto], error) {
	var ids []dto.ID
	for _, t := range l {
		ids = append(ids, s.LiveTV.ChannelID(t.ChannelID))
		if t.ProgramID != "" {
			ids = append(ids, s.LiveTV.ProgramID(t.ProgramID))
		}
	}
	items, err := s.Store.Items(ctx, ids, loadAll)
	if err != nil {
		return nil, err
	}
	known, programs := map[dto.ID]*store.Item{}, []*store.Item(nil)
	for _, i := range items {
		if known[i.ID] == nil && i.Kind == dto.BaseItemKindLiveTvProgram {
			programs = append(programs, i)
		}
		known[i.ID] = i
	}
	infos, err := s.Present.Items(ctx, programs, nil, present.Full)
	if err != nil {
		return nil, err
	}
	info := map[dto.ID]*dto.BaseItemDto{}
	for n := range infos {
		info[infos[n].Id] = &infos[n]
	}
	pictures := s.seriesPictures()
	r := make(dto.List[dto.TimerInfoDto], 0, len(l))
	for _, t := range l {
		d := dto.TimerInfoDto{
			Type: "Timer", Id: livetv.TimerID(t.ID), ExternalId: t.ID, ServerId: s.ID, ServiceName: livetv.ServiceName, Name: t.Name, Overview: t.Overview,
			StartDate: t.StartDate, EndDate: t.EndDate, RunTimeTicks: dto.P(int64(t.EndDate.Sub(t.StartDate.Time) / 100)), Status: t.Status, Priority: t.Priority, KeepUntil: t.KeepUntil,
			ChannelId: s.LiveTV.ChannelID(t.ChannelID), ExternalChannelId: t.ChannelID, ExternalProgramId: t.ProgramID, ExternalSeriesTimerId: t.SeriesTimerID,
			PrePaddingSeconds: t.PrePaddingSeconds, PostPaddingSeconds: t.PostPaddingSeconds, IsPrePaddingRequired: t.IsPrePaddingRequired, IsPostPaddingRequired: t.IsPostPaddingRequired,
		}
		if t.SeriesTimerID != "" {
			d.SeriesTimerId = livetv.TimerID(t.SeriesTimerID)
		}
		if c := known[d.ChannelId]; c != nil {
			d.ChannelName, d.ChannelPrimaryImageTag = c.Name, imageTag(c, dto.ImageTypePrimary)
		}
		if t.ProgramID != "" {
			id := s.LiveTV.ProgramID(t.ProgramID)
			d.ProgramId = id.String()
			if p := info[id]; p != nil {
				p := *p // zwei Aufnahmen können dieselbe Sendung meinen
				if t.Status != dto.RecordingStatusCancelled && t.Status != dto.RecordingStatusError {
					p.TimerId, p.Status = d.Id, string(t.Status)
				}
				if p.SeriesTimerId = d.SeriesTimerId; d.SeriesTimerId != "" {
					x, err := pictures(ctx, t.Name, t.SeriesID, false)
					if err != nil {
						return nil, err
					}
					x.fill(&p)
				}
				d.ProgramInfo = &p
			}
		}
		r = append(r, d)
	}
	return r, nil
}

// seriesPicture sind Bilder zu einer Serie.
type seriesPicture struct {
	thumb, primary, backdrop          dto.ID
	thumbTag, primaryTag, backdropTag string
}

func (x *seriesPicture) fill(d *dto.BaseItemDto) {
	if x.thumbTag != "" {
		d.ParentThumbImageTag, d.ParentThumbItemId = x.thumbTag, &x.thumb
	}
	if x.primaryTag != "" {
		d.ParentPrimaryImageTag, d.ParentPrimaryImageItemId = x.primaryTag, &x.primary
	}
	if x.backdropTag != "" {
		d.ParentBackdropImageTags, d.ParentBackdropItemId = []string{x.backdropTag}, &x.backdrop
	}
}

// seriesPictures liefert eine Suche nach Bildern zu einer Serie (FillImages): Querbild und Hintergrund aus der Bibliothek, das Plakat aus dem
// Programm oder, mit library, zuerst aus der Bibliothek. Jede Serie wird nur einmal gesucht.
func (s *Server) seriesPictures() func(ctx context.Context, name, series string, library bool) (*seriesPicture, error) {
	seen := map[[2]string]*seriesPicture{}
	return func(ctx context.Context, name, series string, library bool) (*seriesPicture, error) {
		key := [2]string{name, series}
		if x := seen[key]; x != nil {
			return x, nil
		}
		find := func(kind store.Kind, name, series string, t dto.ImageType) (*store.Item, error) {
			if name == "" && series == "" {
				return nil, nil
			}
			l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{kind}, Name: name, ExternalSeriesID: series, ImageTypes: []dto.ImageType{t}, Limit: 1, HasLimit: true}, store.Load{Images: true})
			if err != nil || len(l) == 0 {
				return nil, err
			}
			return l[0], nil
		}
		x := &seriesPicture{}
		i, err := find(dto.BaseItemKindSeries, name, "", dto.ImageTypeThumb)
		if err != nil {
			return nil, err
		}
		if i != nil {
			x.thumb, x.thumbTag, x.backdrop, x.backdropTag = i.ID, imageTag(i, dto.ImageTypeThumb), i.ID, imageTag(i, dto.ImageTypeBackdrop)
		}
		if i = nil; library {
			if i, err = find(dto.BaseItemKindSeries, name, "", dto.ImageTypePrimary); err != nil {
				return nil, err
			}
		}
		if i == nil {
			if series != "" {
				name = ""
			}
			if i, err = find(dto.BaseItemKindLiveTvProgram, name, series, dto.ImageTypePrimary); err != nil {
				return nil, err
			}
		}
		if i != nil {
			x.primary, x.primaryTag = i.ID, imageTag(i, dto.ImageTypePrimary)
			if x.backdropTag == "" {
				x.backdrop, x.backdropTag = i.ID, imageTag(i, dto.ImageTypeBackdrop)
			}
		}
		seen[key] = x
		return x, nil
	}
}

func dayPattern(days []dto.DayOfWeek) *dto.DayPattern {
	has := func(l ...dto.DayOfWeek) bool {
		return !slices.ContainsFunc(l, func(d dto.DayOfWeek) bool { return !slices.Contains(days, d) })
	}
	switch {
	case len(days) == 7:
		return dto.P(dto.DayPatternDaily)
	case len(days) == 2 && has(dto.DayOfWeekSaturday, dto.DayOfWeekSunday):
		return dto.P(dto.DayPatternWeekends)
	case len(days) == 5 && has(dto.DayOfWeekMonday, dto.DayOfWeekTuesday, dto.DayOfWeekWednesday, dto.DayOfWeekThursday, dto.DayOfWeekFriday):
		return dto.P(dto.DayPatternWeekdays)
	}
	return nil
}

// seriesTimerDtos ist GetSeriesTimerInfoDto für viele Serienaufnahmen.
func (s *Server) seriesTimerDtos(ctx context.Context, l []livetv.SeriesTimer) (dto.List[dto.SeriesTimerInfoDto], error) {
	var ids []dto.ID
	for _, t := range l {
		if t.ChannelID != "" {
			ids = append(ids, s.LiveTV.ChannelID(t.ChannelID))
		}
	}
	items, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return nil, err
	}
	names := map[dto.ID]string{}
	for _, i := range items {
		names[i.ID] = i.Name
	}
	pictures := s.seriesPictures()
	r := make(dto.List[dto.SeriesTimerInfoDto], 0, len(l))
	for _, t := range l {
		d := dto.SeriesTimerInfoDto{
			Type: "SeriesTimer", ExternalId: t.ID, ServerId: s.ID, ServiceName: livetv.ServiceName, Name: t.Name, Overview: t.Overview, StartDate: t.StartDate, EndDate: t.EndDate,
			PrePaddingSeconds: t.PrePaddingSeconds, PostPaddingSeconds: t.PostPaddingSeconds, IsPrePaddingRequired: t.IsPrePaddingRequired, IsPostPaddingRequired: t.IsPostPaddingRequired,
			Days: t.Days, DayPattern: dayPattern(t.Days), Priority: t.Priority, RecordAnyChannel: t.RecordAnyChannel, RecordAnyTime: t.RecordAnyTime, RecordNewOnly: t.RecordNewOnly,
			SkipEpisodesInLibrary: t.SkipEpisodesInLibrary, KeepUpTo: t.KeepUpTo, KeepUntil: t.KeepUntil, ExternalChannelId: t.ChannelID, ExternalProgramId: t.ProgramID, ImageTags: map[string]string{},
			Id: livetv.TimerID(t.ID),
		}
		if t.ChannelID != "" {
			d.ChannelId = s.LiveTV.ChannelID(t.ChannelID)
			d.ChannelName = names[d.ChannelId]
		}
		if t.ProgramID != "" {
			d.ProgramId = s.LiveTV.ProgramID(t.ProgramID).String()
		}
		x, err := pictures(ctx, t.Name, t.SeriesID, true)
		if err != nil {
			return nil, err
		}
		if x.thumbTag != "" {
			d.ParentThumbImageTag, d.ParentThumbItemId = x.thumbTag, x.thumb.String()
		}
		if x.primaryTag != "" {
			d.ParentPrimaryImageTag, d.ParentPrimaryImageItemId = x.primaryTag, &x.primary
		}
		if x.backdropTag != "" {
			d.ParentBackdropImageTags, d.ParentBackdropItemId = []string{x.backdropTag}, x.backdrop.String()
		}
		r = append(r, d)
	}
	return r, nil
}

func (s *Server) getTimers(c *Ctx) error {
	l := s.LiveTV.Timers()
	keep := func(ok func(t *livetv.Timer) bool) {
		l = slices.DeleteFunc(l, func(t livetv.Timer) bool { return !ok(&t) })
	}
	if v := c.Bool("isActive"); v != nil {
		keep(func(t *livetv.Timer) bool { return (t.Status == dto.RecordingStatusInProgress) == *v })
	}
	if v := c.Bool("isScheduled"); v != nil {
		keep(func(t *livetv.Timer) bool { return (t.Status == dto.RecordingStatusNew) == *v })
	}
	if id := c.ID("channelId"); !id.IsEmpty() {
		keep(func(t *livetv.Timer) bool { return s.LiveTV.ChannelID(t.ChannelID) == id })
	}
	if id := c.ID("seriesTimerId"); !id.IsEmpty() {
		keep(func(t *livetv.Timer) bool {
			return t.SeriesTimerID != "" && livetv.TimerID(t.SeriesTimerID) == id.String()
		})
	}
	slices.SortStableFunc(l, func(a, b livetv.Timer) int { return a.StartDate.Compare(b.StartDate.Time) })
	r, err := s.timerDtos(c.R.Context(), l)
	if err != nil {
		return err
	}
	return c.JSON(dto.TimerInfoDtoQueryResult{Items: r, TotalRecordCount: len(r)})
}

func (s *Server) getTimer(c *Ctx) error {
	t, ok := s.LiveTV.Timer(c.Need("timerId"))
	if !ok || t.Status == dto.RecordingStatusCompleted {
		return c.NoContent() // so antwortet das Original auf eine unbekannte Kennung
	}
	l, err := s.timerDtos(c.R.Context(), []livetv.Timer{t})
	if err != nil {
		return err
	}
	return c.JSON(l[0])
}

func (s *Server) getSeriesTimers(c *Ctx) error {
	l := s.LiveTV.SeriesTimers()
	dir, _ := EnumOf[dto.SortOrder](c, "sortOrder")
	sign, priority := 1, strings.EqualFold(c.Str("sortBy"), "Priority")
	if dir == dto.SortOrderDescending {
		sign = -1
	}
	slices.SortStableFunc(l, func(a, b livetv.SeriesTimer) int {
		n := sign * strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		if priority { // aufsteigend heißt hier: das Wichtigste zuerst
			return cmp.Or(sign*cmp.Compare(b.Priority, a.Priority), n)
		}
		return n
	})
	r, err := s.seriesTimerDtos(c.R.Context(), l)
	if err != nil {
		return err
	}
	return c.JSON(dto.SeriesTimerInfoDtoQueryResult{Items: r, TotalRecordCount: len(r)})
}

func (s *Server) getSeriesTimer(c *Ctx) error {
	t, ok := s.LiveTV.SeriesTimer(c.Need("timerId"))
	if !ok {
		return ErrNotFound
	}
	l, err := s.seriesTimerDtos(c.R.Context(), []livetv.SeriesTimer{t})
	if err != nil {
		return err
	}
	return c.JSON(l[0])
}

// defaultTimer sind die Vorgaben für eine neue Aufnahme, mit programId passend zu dieser Sendung.
func (s *Server) defaultTimer(c *Ctx) error {
	ctx := c.R.Context()
	var p *store.Item
	if id := c.ID("programId"); !id.IsEmpty() {
		var err error
		if p, err = s.Item(ctx, id, c.User()); err != nil {
			return err
		}
		if p.Kind != dto.BaseItemKindLiveTvProgram {
			return ErrNotFound
		}
	}
	l, err := s.seriesTimerDtos(ctx, []livetv.SeriesTimer{s.LiveTV.NewSeriesTimer(p)})
	if err != nil {
		return err
	}
	d := &l[0]
	d.Id = ""
	if p != nil {
		d.Name, d.Overview, d.StartDate, d.EndDate, d.ChannelId, d.ProgramId, d.ExternalProgramId = p.Name, p.Overview, p.StartDate, p.EndDate, p.ChannelID, p.ID.String(), p.ExternalID
		if x, err := s.Store.Item(ctx, p.ChannelID); err != nil {
			return err
		} else if x != nil {
			d.ChannelName = x.Name
		}
	}
	return c.JSON(d)
}

func checkService(name string) error {
	if name != "" && !strings.EqualFold(name, livetv.ServiceName) {
		return Bad("Unbekannter Dienst")
	}
	return nil
}

// external übersetzt die Kennung eines Senders oder einer Sendung in die des Tuners oder der Programmquelle.
func (s *Server) external(ctx context.Context, given string, id dto.ID, kind store.Kind) (string, error) {
	if given != "" || id.IsEmpty() {
		return given, nil
	}
	i, err := s.Store.Item(ctx, id)
	if err != nil || i == nil || i.Kind != kind {
		return "", err
	}
	return i.ExternalID, nil
}

// readTimer ist GetTimerInfo.
func (s *Server) readTimer(c *Ctx) (t livetv.Timer, d dto.TimerInfoDto, err error) {
	if err = c.Body(&d); err != nil {
		return t, d, err
	}
	if err = checkService(d.ServiceName); err != nil {
		return t, d, err
	}
	t = livetv.Timer{Name: d.Name, Overview: d.Overview, StartDate: d.StartDate, EndDate: d.EndDate, Status: dto.RecordingStatusNew, KeepUntil: d.KeepUntil, SeriesTimerID: d.ExternalSeriesTimerId,
		PrePaddingSeconds: max(d.PrePaddingSeconds, 0), PostPaddingSeconds: max(d.PostPaddingSeconds, 0), IsPrePaddingRequired: d.IsPrePaddingRequired, IsPostPaddingRequired: d.IsPostPaddingRequired}
	if t.ChannelID, err = s.external(c.R.Context(), d.ExternalChannelId, d.ChannelId, dto.BaseItemKindLiveTvChannel); err != nil {
		return t, d, err
	}
	program, _ := dto.ParseID(d.ProgramId)
	if t.ProgramID, err = s.external(c.R.Context(), d.ExternalProgramId, program, dto.BaseItemKindLiveTvProgram); err != nil {
		return t, d, err
	}
	if t.SeriesTimerID == "" && d.SeriesTimerId != "" {
		if x, ok := s.LiveTV.SeriesTimer(d.SeriesTimerId); ok {
			t.SeriesTimerID = x.ID
		}
	}
	return t, d, nil
}

func (s *Server) createTimer(c *Ctx) error {
	t, _, err := s.readTimer(c)
	if err != nil {
		return err
	}
	if _, err := s.LiveTV.CreateTimer(c.R.Context(), t); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) updateTimer(c *Ctx) error {
	t, d, err := s.readTimer(c)
	if err != nil {
		return err
	}
	x, ok := s.LiveTV.Timer(cmp.Or(d.ExternalId, d.Id, c.Need("timerId")))
	if !ok {
		return ErrNotFound
	}
	if err := s.LiveTV.UpdateTimer(x.ID, t); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) cancelTimer(c *Ctx) error {
	t, ok := s.LiveTV.Timer(c.Need("timerId"))
	if !ok {
		return ErrNotFound
	}
	if err := s.LiveTV.CancelTimer(t.ID); err != nil {
		return err
	}
	return c.NoContent()
}

// readSeriesTimer ist GetSeriesTimerInfo.
func (s *Server) readSeriesTimer(c *Ctx) (t livetv.SeriesTimer, d dto.SeriesTimerInfoDto, err error) {
	if err = c.Body(&d); err != nil {
		return t, d, err
	}
	if err = checkService(d.ServiceName); err != nil {
		return t, d, err
	}
	t = livetv.SeriesTimer{Name: d.Name, Overview: d.Overview, StartDate: d.StartDate, EndDate: d.EndDate, PrePaddingSeconds: max(d.PrePaddingSeconds, 0), PostPaddingSeconds: max(d.PostPaddingSeconds, 0),
		IsPrePaddingRequired: d.IsPrePaddingRequired, IsPostPaddingRequired: d.IsPostPaddingRequired, Days: d.Days, Priority: d.Priority, RecordAnyChannel: d.RecordAnyChannel, RecordAnyTime: d.RecordAnyTime,
		RecordNewOnly: d.RecordNewOnly, SkipEpisodesInLibrary: d.SkipEpisodesInLibrary, KeepUpTo: max(d.KeepUpTo, 0), KeepUntil: d.KeepUntil}
	if t.ChannelID, err = s.external(c.R.Context(), d.ExternalChannelId, d.ChannelId, dto.BaseItemKindLiveTvChannel); err != nil {
		return t, d, err
	}
	program, _ := dto.ParseID(d.ProgramId)
	t.ProgramID, err = s.external(c.R.Context(), d.ExternalProgramId, program, dto.BaseItemKindLiveTvProgram)
	return t, d, err
}

func (s *Server) createSeriesTimer(c *Ctx) error {
	t, _, err := s.readSeriesTimer(c)
	if err != nil {
		return err
	}
	t.Priority = 0 // wie bei einzelnen Aufnahmen gilt anfangs die Vorgabe
	if _, err := s.LiveTV.CreateSeriesTimer(c.R.Context(), t); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) updateSeriesTimer(c *Ctx) error {
	t, d, err := s.readSeriesTimer(c)
	if err != nil {
		return err
	}
	x, ok := s.LiveTV.SeriesTimer(cmp.Or(d.ExternalId, d.Id, c.Need("timerId")))
	if !ok {
		return ErrNotFound
	}
	if err := s.LiveTV.UpdateSeriesTimer(c.R.Context(), x.ID, t); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) cancelSeriesTimer(c *Ctx) error {
	t, ok := s.LiveTV.SeriesTimer(c.Need("timerId"))
	if !ok {
		return ErrNotFound
	}
	if err := s.LiveTV.CancelSeriesTimer(t.ID); err != nil {
		return err
	}
	return c.NoContent()
}
