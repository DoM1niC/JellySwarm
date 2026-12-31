package livetv

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// Timer ist eine geplante, laufende oder fertige Aufnahme (TimerInfo), so wie sie in timers.json steht. Listen und Tabellen darin werden nie
// verändert, nur ersetzt; Kopien sind deshalb flach.
type Timer struct {
	ProviderIDs           map[string]string   `json:"ProviderIds"`
	SeriesProviderIDs     map[string]string   `json:"SeriesProviderIds"`
	Tags                  []string            `json:"Tags"`
	ID                    string              `json:"Id,omitempty"`
	SeriesTimerID         string              `json:"SeriesTimerId,omitempty"`
	ChannelID             string              `json:"ChannelId,omitempty"`
	ProgramID             string              `json:"ProgramId,omitempty"`
	ShowID                string              `json:"ShowId,omitempty"`
	Name                  string              `json:"Name,omitempty"`
	Overview              string              `json:"Overview,omitempty"`
	SeriesID              string              `json:"SeriesId,omitempty"`
	StartDate             dto.Time            `json:"StartDate"`
	EndDate               dto.Time            `json:"EndDate"`
	Status                dto.RecordingStatus `json:"Status"`
	PrePaddingSeconds     int                 `json:"PrePaddingSeconds"`
	PostPaddingSeconds    int                 `json:"PostPaddingSeconds"`
	IsPrePaddingRequired  bool                `json:"IsPrePaddingRequired"`
	IsPostPaddingRequired bool                `json:"IsPostPaddingRequired"`
	IsManual              bool                `json:"IsManual"`
	Priority              int                 `json:"Priority"`
	RetryCount            int                 `json:"RetryCount"`
	SeasonNumber          *int                `json:"SeasonNumber,omitempty"`
	EpisodeNumber         *int                `json:"EpisodeNumber,omitempty"`
	IsMovie               bool                `json:"IsMovie"`
	IsKids                bool                `json:"IsKids"` // diese drei folgen aus Tags
	IsSports              bool                `json:"IsSports"`
	IsNews                bool                `json:"IsNews"`
	IsSeries              bool                `json:"IsSeries"`
	ProductionYear        *int                `json:"ProductionYear,omitempty"`
	EpisodeTitle          string              `json:"EpisodeTitle,omitempty"`
	OriginalAirDate       *dto.Time           `json:"OriginalAirDate,omitempty"`
	IsProgramSeries       bool                `json:"IsProgramSeries"`
	IsRepeat              bool                `json:"IsRepeat"`
	HomePageURL           string              `json:"HomePageUrl,omitempty"`
	CommunityRating       *float64            `json:"CommunityRating,omitempty"`
	OfficialRating        string              `json:"OfficialRating,omitempty"`
	Genres                []string            `json:"Genres"`
	RecordingPath         string              `json:"RecordingPath,omitempty"`
	KeepUntil             dto.KeepUntil       `json:"KeepUntil"`
}

func (t *Timer) fix() {
	if t.ProviderIDs == nil {
		t.ProviderIDs = map[string]string{}
	}
	if t.SeriesProviderIDs == nil {
		t.SeriesProviderIDs = map[string]string{}
	}
	if t.Tags == nil {
		t.Tags = []string{}
	}
	if t.Genres == nil {
		t.Genres = []string{}
	}
	if t.Status == "" {
		t.Status = dto.RecordingStatusNew
	}
	if t.KeepUntil == "" {
		t.KeepUntil = dto.KeepUntilUntilDeleted
	}
	t.IsKids, t.IsSports, t.IsNews = t.tagged("Kids"), t.tagged("Sports"), t.tagged("News")
}

func (t *Timer) tagged(name string) bool {
	return slices.ContainsFunc(t.Tags, func(x string) bool { return strings.EqualFold(x, name) })
}

// begin und stop sind die Zeiten samt Vor- und Nachlauf.
func (t *Timer) begin() time.Time {
	return t.StartDate.Add(-time.Duration(t.PrePaddingSeconds) * time.Second)
}
func (t *Timer) stop() time.Time {
	return t.EndDate.Add(time.Duration(t.PostPaddingSeconds) * time.Second)
}

// SeriesTimer ist eine Serienaufnahme (SeriesTimerInfo), so wie sie in seriestimers.json steht.
type SeriesTimer struct {
	ID                    string          `json:"Id,omitempty"`
	ChannelID             string          `json:"ChannelId,omitempty"`
	ProgramID             string          `json:"ProgramId,omitempty"`
	Name                  string          `json:"Name,omitempty"`
	ServiceName           string          `json:"ServiceName,omitempty"`
	Overview              string          `json:"Overview,omitempty"`
	StartDate             dto.Time        `json:"StartDate"`
	EndDate               dto.Time        `json:"EndDate"`
	RecordAnyTime         bool            `json:"RecordAnyTime"`
	RecordAnyChannel      bool            `json:"RecordAnyChannel"`
	KeepUpTo              int             `json:"KeepUpTo"`
	KeepUntil             dto.KeepUntil   `json:"KeepUntil"`
	SkipEpisodesInLibrary bool            `json:"SkipEpisodesInLibrary"`
	RecordNewOnly         bool            `json:"RecordNewOnly"`
	Days                  []dto.DayOfWeek `json:"Days"`
	Priority              int             `json:"Priority"`
	PrePaddingSeconds     int             `json:"PrePaddingSeconds"`
	PostPaddingSeconds    int             `json:"PostPaddingSeconds"`
	IsPrePaddingRequired  bool            `json:"IsPrePaddingRequired"`
	IsPostPaddingRequired bool            `json:"IsPostPaddingRequired"`
	SeriesID              string          `json:"SeriesId,omitempty"`
}

func (t *SeriesTimer) fix() {
	if t.KeepUntil == "" {
		t.KeepUntil = dto.KeepUntilUntilDeleted
	}
	if t.Days == nil {
		t.Days = []dto.DayOfWeek{}
	}
}

// list ist eine der beiden Dateien. Geschrieben wird sie bei jeder Änderung und immer ganz.
type list[T any] struct {
	mu     sync.Mutex
	loaded bool
	items  []T
}

func (l *list[T]) load(s *Service, file string, fix func(*T)) {
	if l.loaded {
		return
	}
	l.loaded = true
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(b, &l.items)
	}
	if err != nil { // Das Original überschreibt eine unlesbare Datei mit einer leeren; hier bleibt sie daneben liegen.
		s.log.Error("Aufnahmen nicht lesbar, es beginnt eine neue Liste", "datei", file, "fehler", err)
		l.items = nil
		_ = os.Rename(file, file+".unlesbar")
	}
	for n := range l.items {
		fix(&l.items[n])
	}
}

// change lässt do die Liste ändern und speichert sie. Gelingt das Speichern nicht, bleibt alles beim Alten.
func (l *list[T]) change(s *Service, name string, fix func(*T), do func(l []T) ([]T, bool)) error {
	file := filepath.Join(s.Config.Data(), "livetv", name)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load(s, file, fix)
	items, changed := do(slices.Clone(l.items))
	if !changed {
		return nil
	}
	for n := range items {
		fix(&items[n])
	}
	if items == nil {
		items = []T{}
	}
	b, err := json.Marshal(items)
	if err == nil {
		err = config.WriteFile(file, b)
	}
	if err != nil {
		s.log.Error("Aufnahmen nicht gespeichert", "datei", file, "fehler", err)
		return err
	}
	l.items = items
	return nil
}

type timers struct {
	single list[Timer]
	series list[SeriesTimer]
	plan   sync.Mutex    // immer nur eine Planung zugleich
	wake   chan struct{} // der Zeitplan hat sich geändert
}

// changeTimers ändert die Liste der Aufnahmen in einem Stück und weckt danach den Zeitplan.
func (s *Service) changeTimers(do func(l []Timer) ([]Timer, bool)) error {
	changed := false
	err := s.timers.single.change(s, "timers.json", (*Timer).fix, func(l []Timer) ([]Timer, bool) {
		l, changed = do(l)
		return l, changed
	})
	if changed {
		s.wakeTimers()
	}
	return err
}

func (s *Service) wakeTimers() {
	select {
	case s.timers.wake <- struct{}{}:
	default:
	}
}

func (s *Service) changeSeries(do func(l []SeriesTimer) ([]SeriesTimer, bool)) error {
	return s.timers.series.change(s, "seriestimers.json", (*SeriesTimer).fix, do)
}

// allTimers sind alle Aufnahmen, auch die fertigen.
func (s *Service) allTimers() (r []Timer) {
	_ = s.timers.single.change(s, "timers.json", (*Timer).fix, func(l []Timer) ([]Timer, bool) { r = l; return l, false })
	return r
}

// Timers sind alle Aufnahmen, die noch nicht fertig sind (GetTimersAsync).
func (s *Service) Timers() []Timer {
	return slices.DeleteFunc(s.allTimers(), func(t Timer) bool { return t.Status == dto.RecordingStatusCompleted })
}

// SeriesTimers sind alle Serienaufnahmen.
func (s *Service) SeriesTimers() (r []SeriesTimer) {
	_ = s.changeSeries(func(l []SeriesTimer) ([]SeriesTimer, bool) { r = l; return l, false })
	return r
}

func timerIndex(l []Timer, id string) int {
	return slices.IndexFunc(l, func(t Timer) bool { return strings.EqualFold(t.ID, id) })
}

// programIndex sucht die Aufnahme einer Sendung.
func programIndex(l []Timer, program string) int {
	if blank(program) {
		return -1
	}
	return slices.IndexFunc(l, func(t Timer) bool { return strings.EqualFold(t.ProgramID, program) })
}

func seriesIndex(l []SeriesTimer, id string) int {
	return slices.IndexFunc(l, func(t SeriesTimer) bool { return strings.EqualFold(t.ID, id) })
}

// Timer liefert eine Aufnahme nach ihrer Kennung in der Datei oder nach außen.
func (s *Service) Timer(id string) (Timer, bool) {
	for _, t := range s.allTimers() {
		if strings.EqualFold(t.ID, id) || strings.EqualFold(TimerID(t.ID), id) {
			return t, true
		}
	}
	return Timer{}, false
}

// SeriesTimer liefert eine Serienaufnahme nach ihrer Kennung in der Datei oder nach außen.
func (s *Service) SeriesTimer(id string) (SeriesTimer, bool) {
	for _, t := range s.SeriesTimers() {
		if strings.EqualFold(t.ID, id) || strings.EqualFold(TimerID(t.ID), id) {
			return t, true
		}
	}
	return SeriesTimer{}, false
}

// editTimer ändert eine Aufnahme; do meldet, ob sich etwas geändert hat. Fehlt sie, geschieht nichts.
func (s *Service) editTimer(id string, do func(t *Timer) bool) error {
	return s.changeTimers(func(l []Timer) ([]Timer, bool) {
		n := timerIndex(l, id)
		return l, n >= 0 && do(&l[n])
	})
}

func (s *Service) deleteTimer(id string) error {
	return s.changeTimers(func(l []Timer) ([]Timer, bool) {
		n := len(l)
		l = slices.DeleteFunc(l, func(t Timer) bool { return strings.EqualFold(t.ID, id) })
		return l, len(l) != n
	})
}

// notify meldet angelegte und abgesagte Aufnahmen an alle, die Live-TV sehen dürfen (RecordingNotifier).
func (s *Service) notify(kind, id string, program string) {
	e := event.LiveTV{Kind: kind, Timer: id}
	if !blank(program) {
		e.Program = dto.P(s.ProgramID(program))
	}
	s.Bus.Publish(e)
}

// schedule startet Aufnahmen, sobald sie fällig sind. Ein einziger Takt statt eines Weckers je Aufnahme übersteht auch, dass die Uhr
// gestellt wird oder der Rechner schläft.
func (s *Service) schedule() {
	for {
		wait := time.Minute
		rescue.Do(s.log, "Starten von Aufnahmen", func() {
			now := time.Now()
			for _, t := range s.allTimers() {
				if t.Status == dto.RecordingStatusCompleted || t.Status == dto.RecordingStatusCancelled || s.activePath(t.ID) != nil {
					continue
				}
				if d := t.begin().Sub(now); d > 0 {
					wait = min(wait, d)
				} else {
					s.fire(t)
				}
			}
		})
		clock := time.NewTimer(wait)
		select {
		case <-s.base.Done():
			clock.Stop()
			return
		case <-s.timers.wake:
			clock.Stop()
		case <-clock.C:
		}
	}
}
