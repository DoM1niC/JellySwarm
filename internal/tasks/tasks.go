// Package tasks führt geplante Aufgaben aus. Kennungen, Auslöser und Dateien entsprechen Jellyfin, damit Einstellungen und Verlauf erhalten bleiben.
package tasks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
)

// Task beschreibt eine Aufgabe.
type Task struct {
	Key, Name, Description, Category string
	Class                            string // .NET-Klassenname des Originals; daraus entsteht die Kennung
	Hidden                           bool
	HiddenIf                         func() bool           // wie Hidden, wenn es vom Zustand abhängt
	Triggers                         []dto.TaskTriggerInfo // Vorgabe, solange nichts eingestellt ist
	Run                              func(ctx context.Context, progress func(percent float64)) error
}

// Every, Daily und Startup sind Auslöser.
func Every(d time.Duration) dto.TaskTriggerInfo {
	return dto.TaskTriggerInfo{Type: dto.TaskTriggerInfoTypeIntervalTrigger, IntervalTicks: dto.P(dto.Ticks(d))}
}

// Daily löst täglich zur Uhrzeit aus (Ortszeit); max begrenzt die Laufzeit, 0 = unbegrenzt.
func Daily(uhrzeit, max time.Duration) dto.TaskTriggerInfo {
	return dto.TaskTriggerInfo{Type: dto.TaskTriggerInfoTypeDailyTrigger, TimeOfDayTicks: dto.P(dto.Ticks(uhrzeit)), MaxRuntimeTicks: dto.NonZero(dto.Ticks(max))}
}

// Startup löst kurz nach dem Start aus.
func Startup() dto.TaskTriggerInfo {
	return dto.TaskTriggerInfo{Type: dto.TaskTriggerInfoTypeStartupTrigger}
}

var (
	// ErrUnknown meldet eine unbekannte Aufgabe.
	ErrUnknown = errors.New("unbekannte Aufgabe")
	// ErrTrigger meldet einen unvollständigen Auslöser.
	ErrTrigger = errors.New("ungültiger Auslöser")
)

// alarm ist ein scharf geschalteter Auslöser mit seinem einen Timer.
type alarm struct {
	trigger dto.TaskTriggerInfo
	timer   *time.Timer
}

type worker struct {
	Task
	id       string
	triggers []dto.TaskTriggerInfo
	last     *dto.TaskResult
	alarms   []*alarm
	cancel   context.CancelFunc
	stopping bool
	queued   *dto.TaskTriggerInfo // wartet auf das Ende des laufenden Durchgangs
	begin    time.Time
	percent  *float64
	done     chan struct{}
}

// Manager verwaltet die Aufgaben.
type Manager struct {
	paths  *config.Paths
	bus    *event.Bus
	log    *slog.Logger
	mu     sync.Mutex
	l      []*worker
	ctx    context.Context
	stop   context.CancelFunc
	active bool
	wg     sync.WaitGroup
}

// New legt einen leeren Manager an. Auslöser arbeiten erst nach Start.
func New(p *config.Paths, bus *event.Bus, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Manager{paths: p, bus: bus, log: log, ctx: ctx, stop: stop}
}

func (m *Manager) file(dir, id string) string {
	return filepath.Join(dir, "ScheduledTasks", dto.MustID(id).Dashed()+".js")
}

func readJSON(datei string, ziel any) bool {
	f, err := os.Open(datei)
	if err != nil {
		return false
	}
	defer f.Close()
	return dto.Decode(f, ziel) == nil
}

// Add nimmt Aufgaben auf und liest gespeicherte Auslöser und den letzten Lauf ein.
func (m *Manager) Add(l ...Task) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range l {
		w := &worker{Task: t, id: dto.MD5ID(t.Class).String(), triggers: t.Triggers}
		var g []*dto.TaskTriggerInfo
		if readJSON(m.file(m.paths.Config, w.id), &g) {
			w.triggers = nil
			for _, x := range g {
				if x != nil && check(*x) == nil {
					w.triggers = append(w.triggers, *x)
				}
			}
		}
		var r dto.TaskResult
		if readJSON(m.file(m.paths.Data(), w.id), &r) && !r.EndTimeUtc.IsZero() {
			w.last = &r
		}
		m.l = append(m.l, w)
	}
	slices.SortStableFunc(m.l, func(a, b *worker) int { return cmp.Compare(a.Name, b.Name) })
}

func check(t dto.TaskTriggerInfo) error {
	switch t.Type {
	case dto.TaskTriggerInfoTypeStartupTrigger:
		return nil
	case dto.TaskTriggerInfoTypeIntervalTrigger:
		if t.IntervalTicks != nil && *t.IntervalTicks > 0 {
			return nil
		}
	case dto.TaskTriggerInfoTypeWeeklyTrigger:
		if t.TimeOfDayTicks != nil && t.DayOfWeek != nil {
			return nil
		}
	case dto.TaskTriggerInfoTypeDailyTrigger:
		if t.TimeOfDayTicks != nil {
			return nil
		}
	}
	return ErrTrigger
}

// Start schaltet die Auslöser scharf.
func (m *Manager) Start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = true
	for _, w := range m.l {
		m.arm(w, true)
	}
}

func due(t dto.TaskTriggerInfo, last *dto.TaskResult, begin, now time.Time, startup bool) (time.Duration, bool) {
	switch t.Type {
	case dto.TaskTriggerInfoTypeStartupTrigger:
		return 3 * time.Second, startup
	case dto.TaskTriggerInfoTypeIntervalTrigger:
		if last == nil {
			return time.Hour, true
		}
		spaet := now.Add(time.Minute)
		for _, x := range []time.Time{last.EndTimeUtc.Time, begin} {
			if x.After(spaet) {
				spaet = x
			}
		}
		return min(spaet.Add(dto.FromTicks(*t.IntervalTicks)).Sub(now), 7*24*time.Hour), true
	}
	uhr := dto.FromTicks(*t.TimeOfDayTicks)
	n := now.Local()
	tag := func(plus int) time.Time {
		return time.Date(n.Year(), n.Month(), n.Day()+plus, 0, 0, 0, 0, time.Local).Add(uhr)
	}
	if t.Type == dto.TaskTriggerInfoTypeDailyTrigger {
		z := tag(0)
		if z.Before(n) {
			z = tag(1)
		}
		return z.Sub(n), true
	}
	plus := (slices.Index(dto.DayOfWeek("").Values(), string(*t.DayOfWeek)) - int(n.Weekday()) + 7) % 7
	z := tag(plus)
	if z.Before(n) {
		z = tag(plus + 7)
	}
	return z.Sub(n), true
}

func (m *Manager) arm(w *worker, startup bool) {
	for _, a := range w.alarms {
		a.timer.Stop()
	}
	w.alarms = nil
	if !m.active {
		return
	}
	for _, t := range w.triggers {
		d, ok := due(t, w.last, w.begin, time.Now(), startup)
		if !ok {
			continue
		}
		a := &alarm{trigger: t}
		a.timer = time.AfterFunc(max(d, 0), func() { m.fire(w, a) })
		w.alarms = append(w.alarms, a)
	}
}

func (m *Manager) fire(w *worker, a *alarm) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || !slices.Contains(w.alarms, a) { // inzwischen gelten andere Auslöser
		return
	}
	m.launch(w, a.trigger)
	if a.trigger.Type == dto.TaskTriggerInfoTypeStartupTrigger {
		return
	}
	// Erneut stellen, aber nicht im selben Augenblick wieder auslösen.
	a.timer = time.AfterFunc(time.Second, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.active || !slices.Contains(w.alarms, a) {
			return
		}
		if d, ok := due(a.trigger, w.last, w.begin, time.Now(), false); ok {
			a.timer = time.AfterFunc(max(d, time.Second), func() { m.fire(w, a) })
		}
	})
}

// launch startet eine Aufgabe oder merkt sie vor, wenn sie gerade läuft. Nur unter mu aufrufen.
func (m *Manager) launch(w *worker, t dto.TaskTriggerInfo) {
	if w.cancel != nil {
		w.queued = &t
		return
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if n := dto.V(t.MaxRuntimeTicks); n > 0 {
		ctx, cancel = context.WithTimeout(m.ctx, dto.FromTicks(n))
	} else {
		ctx, cancel = context.WithCancel(m.ctx)
	}
	w.cancel, w.stopping, w.begin, w.percent, w.done = cancel, false, time.Now(), nil, make(chan struct{})
	m.wg.Go(func() { m.run(ctx, cancel, w) })
}

func (m *Manager) run(ctx context.Context, cancel context.CancelFunc, w *worker) {
	defer cancel()
	m.log.Info("Aufgabe beginnt", "aufgabe", w.Name)
	err := func() (err error) {
		defer func() {
			if x := recover(); x != nil {
				err = fmt.Errorf("Absturz: %v\n%s", x, debug.Stack())
			}
		}()
		return w.Run(ctx, func(p float64) {
			if math.IsNaN(p) {
				return
			}
			m.mu.Lock()
			w.percent = dto.P(min(max(p, 0), 100))
			m.mu.Unlock()
		})
	}()
	r := dto.TaskResult{StartTimeUtc: dto.At(w.begin), EndTimeUtc: dto.Now(), Status: dto.TaskCompletionStatusCompleted, Name: w.Name, Id: w.id, Key: w.Key}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		r.Status = dto.TaskCompletionStatusCancelled
		if m.ctx.Err() != nil {
			r.Status = dto.TaskCompletionStatusAborted
		}
	default:
		r.Status, r.ErrorMessage = dto.TaskCompletionStatusFailed, err.Error()
	}
	m.log.Info("Aufgabe beendet", "aufgabe", w.Name, "ergebnis", r.Status, "dauer", time.Since(w.begin).Round(time.Millisecond), "fehler", r.ErrorMessage)
	if b, err := json.Marshal(r); err == nil {
		if err := config.WriteFile(m.file(m.paths.Data(), w.id), b); err != nil {
			m.log.Error("Ergebnis der Aufgabe nicht gespeichert", "aufgabe", w.Name, "fehler", err)
		}
	}
	m.mu.Lock()
	w.last, w.cancel, w.percent, w.stopping = &r, nil, nil, false
	close(w.done)
	if q := w.queued; q != nil && m.active {
		w.queued = nil
		m.launch(w, *q)
	}
	info := w.info()
	m.mu.Unlock()
	m.bus.Publish(event.TaskDone{Task: info, Result: r})
}

func (w *worker) info() dto.TaskInfo {
	i := dto.TaskInfo{Name: w.Name, State: dto.TaskStateIdle, Id: w.id, Key: w.Key, Description: w.Description, Category: w.Category, IsHidden: w.Hidden || w.HiddenIf != nil && w.HiddenIf(),
		Triggers: append([]dto.TaskTriggerInfo{}, w.triggers...)}
	if w.last != nil {
		r := *w.last
		i.LastExecutionResult = &r
	}
	if w.cancel != nil {
		if i.State = dto.TaskStateRunning; w.stopping {
			i.State = dto.TaskStateCancelling
		}
		if w.percent != nil {
			i.CurrentProgressPercentage = dto.P(*w.percent)
		}
	}
	return i
}

// List liefert alle Aufgaben nach Namen sortiert.
func (m *Manager) List() []dto.TaskInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := make([]dto.TaskInfo, len(m.l))
	for i, w := range m.l {
		l[i] = w.info()
	}
	return l
}

// find sucht nach Kennung oder Schlüssel.
func (m *Manager) find(id string) *worker {
	k, _ := dto.ParseID(id)
	for _, w := range m.l {
		if w.Key == id || w.id == id || !k.IsEmpty() && w.id == k.String() {
			return w
		}
	}
	return nil
}

// Info liefert eine Aufgabe nach Kennung oder Schlüssel.
func (m *Manager) Info(id string) (dto.TaskInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.find(id); w != nil {
		return w.info(), true
	}
	return dto.TaskInfo{}, false
}

// Run startet eine Aufgabe; läuft sie schon, folgt danach ein weiterer Durchgang.
func (m *Manager) Run(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.find(id)
	if w == nil {
		return ErrUnknown
	}
	m.launch(w, dto.TaskTriggerInfo{})
	return nil
}

// Cancel bricht eine laufende Aufgabe ab.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.find(id)
	if w == nil {
		return ErrUnknown
	}
	if w.cancel != nil {
		w.stopping, w.queued = true, nil
		w.cancel()
	}
	return nil
}

// Wait wartet auf das Ende eines laufenden Durchgangs.
func (m *Manager) Wait(ctx context.Context, id string) error {
	m.mu.Lock()
	w := m.find(id)
	if w == nil || w.cancel == nil {
		m.mu.Unlock()
		return nil
	}
	fertig := w.done
	m.mu.Unlock()
	select {
	case <-fertig:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetTriggers speichert neue Auslöser.
func (m *Manager) SetTriggers(id string, l []dto.TaskTriggerInfo) error {
	for _, t := range l {
		if err := check(t); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.find(id)
	if w == nil {
		return ErrUnknown
	}
	if l == nil {
		l = []dto.TaskTriggerInfo{}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := config.WriteFile(m.file(m.paths.Config, w.id), b); err != nil {
		return err
	}
	w.triggers = l
	m.arm(w, false)
	return nil
}

// Close hält alle Auslöser an, bricht laufende Aufgaben ab und wartet kurz auf ihr Ende.
func (m *Manager) Close() {
	m.mu.Lock()
	m.active = false
	for _, w := range m.l {
		for _, a := range w.alarms {
			a.timer.Stop()
		}
		w.queued = nil
	}
	m.mu.Unlock()
	m.stop()
	fertig := make(chan struct{})
	go func() { m.wg.Wait(); close(fertig) }()
	select {
	case <-fertig:
	case <-time.After(10 * time.Second):
		m.log.Warn("Aufgaben haben sich nicht rechtzeitig beendet")
	}
}
