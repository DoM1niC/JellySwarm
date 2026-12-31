package tasks

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
)

func TestManager(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	p, err := config.NewPaths(filepath.Join(d, "data"), filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	var bus event.Bus
	fertig := make(chan event.TaskDone, 8)
	event.On(&bus, func(e event.TaskDone) { fertig <- e })
	m := New(p, &bus, nil)
	laeuft := make(chan struct{}, 8)
	aufgabe := Task{Key: "RefreshLibrary", Name: "Scan", Class: "Emby.Server.Implementations.ScheduledTasks.Tasks.RefreshMediaLibraryTask", Triggers: []dto.TaskTriggerInfo{Every(12 * time.Hour)},
		Run: func(ctx context.Context, f func(float64)) error {
			f(150)
			laeuft <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}}
	m.Add(aufgabe, Task{Key: "Fehler", Name: "Fehler", Class: "x", Run: func(context.Context, func(float64)) error { return errors.New("kaputt") }},
		Task{Key: "Panik", Name: "Panik", Class: "y", Run: func(context.Context, func(float64)) error { panic("oh") }})
	m.Start()
	const id = "7738148ffcd07979c7ceb148e06b3aed" // Kennung aus einem echten Jellyfin 12.4
	i, ok := m.Info("RefreshLibrary")
	if !ok || i.Id != id || i.State != dto.TaskStateIdle {
		t.Fatalf("%+v", i)
	}
	if err := m.Run(id); err != nil {
		t.Fatal(err)
	}
	<-laeuft
	if i, _ = m.Info(id); i.State != dto.TaskStateRunning || dto.V(i.CurrentProgressPercentage) != 100 {
		t.Errorf("%+v", i)
	}
	_ = m.Run(id) // wird vorgemerkt
	m.mu.Lock()
	vorgemerkt := m.find(id).queued != nil
	m.mu.Unlock()
	if !vorgemerkt {
		t.Error("zweiter Start nicht vorgemerkt")
	}
	_ = m.Cancel(id)
	if e := <-fertig; e.Result.Status != dto.TaskCompletionStatusCancelled {
		t.Errorf("%+v", e.Result)
	}
	for _, k := range []string{"Fehler", "Panik"} {
		_ = m.Run(k)
		if e := <-fertig; e.Result.Status != dto.TaskCompletionStatusFailed || e.Result.ErrorMessage == "" {
			t.Errorf("%+v", e.Result)
		}
	}
	if err := m.SetTriggers(id, []dto.TaskTriggerInfo{{Type: dto.TaskTriggerInfoTypeWeeklyTrigger}}); !errors.Is(err, ErrTrigger) {
		t.Error(err)
	}
	if err := m.SetTriggers(id, []dto.TaskTriggerInfo{Daily(3*time.Hour, time.Hour)}); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if _, err := os.Stat(filepath.Join(p.Config, "ScheduledTasks", "7738148f-fcd0-7979-c7ce-b148e06b3aed.js")); err != nil {
		t.Error(err)
	}
	n := New(p, &bus, nil)
	n.Add(aufgabe)
	if i, _ = n.Info(id); i.LastExecutionResult == nil || i.LastExecutionResult.Status != dto.TaskCompletionStatusCancelled || len(i.Triggers) != 1 || i.Triggers[0].Type != dto.TaskTriggerInfoTypeDailyTrigger {
		t.Errorf("nach Neustart: %+v", i)
	}
}

func TestDue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.Local) // Mittwoch
	tag := dto.DayOfWeekMonday
	for _, x := range []struct {
		t    dto.TaskTriggerInfo
		last *dto.TaskResult
		want time.Duration
	}{
		{Every(time.Hour), nil, time.Hour},
		{Every(2 * time.Hour), &dto.TaskResult{EndTimeUtc: dto.At(now.Add(-time.Hour))}, 2*time.Hour + time.Minute},
		{Every(30 * 24 * time.Hour), &dto.TaskResult{}, 7 * 24 * time.Hour},
		{Daily(11*time.Hour, 0), nil, time.Hour},
		{Daily(9*time.Hour, 0), nil, 23 * time.Hour},
		{dto.TaskTriggerInfo{Type: dto.TaskTriggerInfoTypeWeeklyTrigger, DayOfWeek: &tag, TimeOfDayTicks: dto.P(dto.Ticks(9 * time.Hour))}, nil, 5*24*time.Hour - time.Hour},
	} {
		if d, ok := due(x.t, x.last, time.Time{}, now, false); !ok || d != x.want {
			t.Errorf("%+v: %v", x.t, d)
		}
	}
	if _, ok := due(Startup(), nil, time.Time{}, now, false); ok {
		t.Error("Startauslöser nach dem Start")
	}
}

// Jeder Auslöser hat genau einen Timer; ersetzte lösen nicht mehr aus, und ein beendeter Lauf hinterlässt nichts.
func TestAlarms(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := t.TempDir()
		p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
		if err != nil {
			t.Fatal(err)
		}
		m, runs := New(p, &event.Bus{}, slog.New(slog.DiscardHandler)), 0
		var last context.Context
		every := func(minutes time.Duration) (l []dto.TaskTriggerInfo) {
			for n := range time.Duration(20) {
				x := Every(minutes*time.Minute + n*time.Second)
				x.MaxRuntimeTicks = dto.P(dto.Ticks(time.Hour))
				l = append(l, x)
			}
			return l
		}
		m.Add(Task{Key: "a", Name: "a", Class: "a", Triggers: every(5), Run: func(ctx context.Context, _ func(float64)) error { runs++; last = ctx; return nil }})
		m.Start()
		time.Sleep(10 * time.Hour)
		synctest.Wait()
		if w := m.find("a"); runs < 20 || len(w.alarms) != 20 || last.Err() == nil {
			t.Fatalf("%d Läufe, %d Timer, %v", runs, len(w.alarms), last.Err())
		}
		if err := m.SetTriggers("a", nil); err != nil {
			t.Fatal(err)
		}
		runs = 0
		time.Sleep(10 * 24 * time.Hour)
		synctest.Wait()
		if runs != 0 {
			t.Errorf("%d Läufe durch ersetzte Auslöser", runs)
		}
		m.Close()
	})
}
