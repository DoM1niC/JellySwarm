// Package stats zeichnet Wiedergaben auf und wertet sie aus: wer was wie oft gesehen hat, ob bis zum Ende und auf welchem Weg.
//
// record.go hört auf die Wiedergabemeldungen, import.go übernimmt einmalig, was das Plugin „Playback Reporting“ und das Aktivitätsprotokoll wissen, report.go rechnet
// die Auswertungen, load.go misst die Auslastung des Rechners.
package stats

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	minSeconds   = 30               // kürzer ist nur durchgeblättert und wird nicht aufgezeichnet
	saveEvery    = time.Minute      // so viel geht bei einem Absturz höchstens verloren
	resumeWindow = 15 * time.Minute // geht es in dieser Zeit an derselben Stelle weiter, ist es dieselbe Wiedergabe (andere Qualität, kurze Unterbrechung)
	resumeSlack  = 2 * time.Minute
	jumpBack     = 15 * time.Second // höchstens so viel zählt für das Stück zwischen zwei Meldungen, in dem zurückgesprungen wurde
	unknownSpan  = time.Minute      // dasselbe, wenn der Client keine Stelle meldet

	settingOptions = "stats.options"
	settingImport  = "stats.imported"
)

// Kinds sind die Arten, die aufgezeichnet werden.
var Kinds = []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindEpisode, dto.BaseItemKindAudio, dto.BaseItemKindMusicVideo, dto.BaseItemKindVideo, dto.BaseItemKindAudioBook}

// Options stellt der Administrator ein.
type Options struct {
	Enabled       bool
	KeepDays      int // 0 = für immer
	ExcludedUsers []dto.ID
}

// Service ist die Wiedergabestatistik.
type Service struct {
	Config *config.Manager
	Store  *store.Store
	Log    *slog.Logger
	Load   Load

	queue chan report
	wg    sync.WaitGroup
	stop  context.CancelFunc
	ctx   context.Context

	mu      sync.Mutex
	options Options
	closed  bool
}

type report struct {
	e  event.Playback
	at time.Time
}

// running ist eine laufende Wiedergabe einer Sitzung, eine Zeile je Benutzer.
type running struct {
	item   dto.ID
	rows   []*store.Playback
	last   time.Time
	pos    int64
	known  bool // der Client meldet Stellen
	paused bool
	saved  time.Time
}

// New beginnt mit dem Aufzeichnen.
func New(ctx context.Context, k *config.Manager, st *store.Store, bus *event.Bus, log *slog.Logger) (*Service, error) {
	s := &Service{Config: k, Store: st, Log: log, queue: make(chan report, 512), options: Options{Enabled: true}}
	s.ctx, s.stop = context.WithCancel(context.WithoutCancel(ctx))
	t, err := st.Setting(ctx, settingOptions)
	if err != nil {
		return nil, err
	}
	if t != "" {
		if err := json.Unmarshal([]byte(t), &s.options); err != nil {
			log.Warn("Einstellungen der Statistik nicht lesbar, es gelten die Vorgaben", "fehler", err)
		}
	}
	event.On(bus, s.hear)
	s.wg.Go(s.work)
	return s, nil
}

// Start übernimmt ältere Aufzeichnungen und räumt täglich auf.
func (s *Service) Start(streams func() (all, transcoding int)) {
	s.wg.Go(func() { s.Load.run(s.ctx, streams) })
	s.wg.Go(func() {
		if err := rescue.Call(s.Log, "Übernehmen früherer Wiedergaben", func() error { return s.importOnce(s.ctx) }); err != nil && s.ctx.Err() == nil {
			s.Log.Error("Frühere Wiedergaben nicht übernommen", "fehler", err)
		}
		for t := time.NewTicker(24 * time.Hour); ; {
			if err := rescue.Call(s.Log, "Aufräumen der Statistik", func() error { return s.tidy(s.ctx) }); err != nil && s.ctx.Err() == nil {
				s.Log.Error("Wiedergabestatistik nicht aufgeräumt", "fehler", err)
			}
			select {
			case <-s.ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	})
}

// Close schreibt, was noch läuft, und endet.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.queue)
	s.mu.Unlock()
	s.stop()
	s.wg.Wait()
}

// Options liefert die Einstellungen.
func (s *Service) Options() Options {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.options
	o.ExcludedUsers = slices.Clone(o.ExcludedUsers)
	return o
}

// SetOptions ändert die Einstellungen und löscht, was danach nicht mehr bleiben soll.
func (s *Service) SetOptions(ctx context.Context, o Options) error {
	o.KeepDays = max(0, o.KeepDays)
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if err := s.Store.SetSetting(ctx, settingOptions, string(b)); err != nil {
		return err
	}
	s.mu.Lock()
	s.options = o
	s.mu.Unlock()
	return s.tidy(ctx)
}

func (s *Service) tidy(ctx context.Context) error {
	o := s.Options()
	if o.KeepDays <= 0 {
		return nil
	}
	n, err := s.Store.DeletePlaybacks(ctx, dto.EmptyID, time.Now().AddDate(0, 0, -o.KeepDays))
	if n > 0 {
		s.Log.Info("Alte Wiedergaben aus der Statistik gelöscht", "anzahl", n)
	}
	return err
}

// hear läuft beim Absender und reiht nur ein. Fortgeschriebene Stellen stammen nicht vom Client und sagen nichts Neues.
func (s *Service) hear(e event.Playback) {
	if e.IsAutomated {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.queue <- report{e, time.Now()}:
	default:
		s.Log.Warn("Zu viele Wiedergabemeldungen auf einmal, eine fehlt in der Statistik")
	}
}

func (s *Service) work() {
	live := map[string]*running{}
	for r := range s.queue {
		s.handle(live, r)
	}
	for _, x := range live {
		s.end(x, time.Now())
	}
}

func countable(i *store.Item) bool {
	return i != nil && (i.ExtraType == nil || *i.ExtraType == dto.ExtraTypeUnknown) && slices.Contains(Kinds, i.Kind)
}

func (s *Service) handle(live map[string]*running, r report) {
	defer rescue.Log(s.Log, "Wiedergabestatistik")
	e, id := r.e, r.e.Session.Id
	x := live[id]
	if x != nil && (e.Item == nil || e.Item.ID != x.item) { // etwas anderes läuft, ohne dass ein Ende gemeldet wurde
		s.end(x, r.at)
		delete(live, id)
		x = nil
	}
	if x == nil {
		if e.Kind == event.PlaybackStopped || !countable(e.Item) {
			return
		}
		if x = s.begin(e, r.at); x == nil {
			return
		}
		live[id] = x
	} else {
		x.count(e.PositionTicks, r.at, e.Kind == event.PlaybackStopped)
	}
	x.describe(e)
	x.paused = e.IsPaused
	if e.Kind == event.PlaybackStopped {
		s.finish(x, e)
		s.save(x, r.at)
		delete(live, id)
		return
	}
	if r.at.Sub(x.saved) >= saveEvery {
		s.save(x, r.at)
	}
}

func (s *Service) begin(e event.Playback, at time.Time) *running {
	o := s.Options()
	if !o.Enabled {
		return nil
	}
	x := &running{item: e.Item.ID, last: at, saved: at, pos: dto.V(e.PositionTicks), known: e.PositionTicks != nil}
	for _, u := range e.Users {
		if slices.Contains(o.ExcludedUsers, u.ID) {
			continue
		}
		old, err := s.Store.LastPlayback(s.context(), u.ID, e.Item.ID, at.Add(-resumeWindow))
		if err != nil {
			s.Log.Error("Letzte Wiedergabe nicht lesbar", "fehler", err)
		}
		if old != nil && old.Source == "live" && !old.Completed && abs(old.PositionTicks-x.pos) <= int64(resumeSlack/100) {
			x.rows = append(x.rows, old)
			continue
		}
		i := e.Item
		x.rows = append(x.rows, &store.Playback{ID: dto.NewID(), UserID: u.ID, ItemID: i.ID, SeriesID: i.SeriesID, Kind: i.Kind, Name: i.Name, SeriesName: cmp.Or(i.SeriesName, i.Album),
			Season: i.ParentIndexNumber, Episode: i.IndexNumber, Started: dto.At(at), Ended: dto.At(at), StartTicks: x.pos, PositionTicks: x.pos, Source: "live"})
	}
	if len(x.rows) == 0 {
		return nil
	}
	return x
}

func abs(n int64) int64 { return max(n, -n) }

// count rechnet die Zeit seit der letzten Meldung an. Verglichen wird mit dem Vorrücken der Stelle: Wer vorspringt, hat nicht länger gesehen, und wessen Client
// verstummt ist, gar nicht.
func (x *running) count(pos *int64, at time.Time, stop bool) {
	wall := max(0, at.Sub(x.last))
	span := wall
	switch {
	case x.paused:
		span = 0
	case pos == nil && stop: // bis zum Ende, die Stelle nennt der Client nicht
		if x.known {
			span = min(wall, 2*unknownSpan)
		}
	case pos == nil || !x.known:
		span = min(wall, unknownSpan)
	default:
		if step := time.Duration(*pos-x.pos) * 100; step < 0 {
			span = min(wall, jumpBack)
		} else {
			span = min(wall, step)
		}
	}
	x.last = at
	if pos != nil {
		x.pos, x.known = *pos, true
	}
	for _, p := range x.rows {
		// Bruchteile gehen nicht verloren: Gezählt wird in Millisekunden, gespeichert in Sekunden.
		x.add(p, span)
		p.Ended, p.PositionTicks = dto.At(at), x.pos
	}
}

func (x *running) add(p *store.Playback, d time.Duration) {
	p.Millis += d.Milliseconds()
	p.Seconds = p.Millis / 1000
}

// describe hält Gerät, Weg und Laufzeit fest.
func (x *running) describe(e event.Playback) {
	method, detail := "", ""
	if s := e.Session.PlayState; s != nil && s.PlayMethod != nil && e.Kind != event.PlaybackStopped {
		method = string(*s.PlayMethod)
	}
	if t := e.Session.TranscodingInfo; t != nil && method == string(dto.PlayMethodTranscode) {
		codec := func(direct bool, name string) string {
			if direct {
				return "direct"
			}
			return name
		}
		detail = "v:" + codec(t.IsVideoDirect, t.VideoCodec) + " a:" + codec(t.IsAudioDirect, t.AudioCodec)
		var why []string
		for _, r := range t.TranscodeReasons {
			why = append(why, string(r))
		}
		if len(why) > 0 {
			detail += " " + strings.Join(why, ",")
		}
	}
	var run int64
	if d := e.Session.NowPlayingItem; d != nil {
		run = dto.V(d.RunTimeTicks)
	}
	if run <= 0 && e.Item != nil {
		run = dto.V(e.Item.RunTimeTicks)
	}
	for _, p := range x.rows {
		p.Client, p.Device = cmp.Or(e.Session.Client, p.Client), cmp.Or(e.Session.DeviceName, p.Device)
		if method != "" && method != p.Method {
			p.Method, p.Detail = method, ""
		}
		p.Detail = cmp.Or(detail, p.Detail)
		if run > 0 {
			p.RunTimeTicks = run
		}
	}
}

// finish entscheidet, ob der Titel zu Ende gesehen wurde: Das Ende ist erreicht, und der Weg dorthin wurde nicht im Wesentlichen übersprungen.
func (s *Service) finish(x *running, e event.Playback) {
	for _, p := range x.rows {
		end := e.PlayedToCompletion || reached(p.PositionTicks, p.RunTimeTicks, s.Config.Server().MaxResumePct)
		if end && e.PositionTicks == nil && p.RunTimeTicks > 0 {
			p.PositionTicks = p.RunTimeTicks
		}
		way := time.Duration(p.PositionTicks-p.StartTicks) * 100
		p.Completed = end && time.Duration(p.Seconds)*time.Second >= way*2/5
	}
}

// end schließt eine Wiedergabe ab, deren Ende niemand gemeldet hat; es zählt die letzte bekannte Stelle.
func (s *Service) end(x *running, at time.Time) {
	s.finish(x, event.Playback{PositionTicks: &x.pos})
	s.save(x, at)
}

func reached(pos, run int64, percent int) bool {
	if percent <= 0 || percent > 100 {
		percent = 90
	}
	return run > 0 && pos >= run/100*int64(percent)
}

func (s *Service) context() context.Context { return context.WithoutCancel(s.ctx) }

func (s *Service) save(x *running, at time.Time) {
	var l []*store.Playback
	for _, p := range x.rows {
		if p.Seconds >= minSeconds || p.Completed {
			l = append(l, p)
		}
	}
	if len(l) == 0 {
		return
	}
	x.saved = at
	ctx, cancel := context.WithTimeout(s.context(), 30*time.Second)
	defer cancel()
	if err := s.Store.SavePlaybacks(ctx, l...); err != nil {
		s.Log.Error("Wiedergabe nicht aufgezeichnet", "fehler", err)
	}
}
