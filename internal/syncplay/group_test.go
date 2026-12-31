package syncplay

import (
	"log/slog"
	"math"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const minute = 60 * dto.TicksPerSecond

type sent struct {
	to   string
	data any
}

// groupTest entspricht GroupHarness aus WaitingGroupStateTests.cs: zwei Mitglieder, ein Eintrag von zwei Stunden.
// Der Test hält die Sperre der Gruppe durchgehend; nur in sleep kommt der Zeitgeber zum Zug.
type groupTest struct {
	*group
	t             *testing.T
	first, second Session
	sent          []sent
}

func newGroupTest(t *testing.T) *groupTest {
	id := dto.NewID()
	h := &groupTest{t: t, first: Session{"first", id, "first"}, second: Session{"second", id, "second"}}
	h.group = &group{
		id: dto.NewID(), log: slog.New(slog.DiscardHandler), state: idle{}, queue: newPlayQueue(), waitTimeout: defaultWaitTimeout,
		deps: &Deps{
			RunTimeTicks: func(dto.ID) (int64, bool) { return 120 * minute, true },
			CanAccess:    func(dto.ID, []dto.ID) bool { return true },
		},
		send: func(to string, _ dto.SessionMessageType, data any) { h.sent = append(h.sent, sent{to, data}) },
	}
	h.mu.Lock()
	h.create(h.first, "group", nil)
	h.join(h.second)
	if !h.setQueue(ids(1), 0, 0) {
		t.Fatal("setQueue")
	}
	return h
}

func (h *groupTest) commands() (l []dto.SendCommandType) {
	for _, s := range h.sent {
		if c, ok := s.data.(dto.SendCommand); ok {
			l = append(l, c.Command)
		}
	}
	return l
}

func (h *groupTest) sleep(d time.Duration) {
	h.mu.Unlock()
	defer h.mu.Lock()
	time.Sleep(d)
	synctest.Wait()
}

func (h *groupTest) expectState(want dto.GroupStateType) {
	h.t.Helper()
	equal(h.t, "Zustand", h.state.kind(), want)
}

func (h *groupTest) readyAt(position int64, isPlaying bool) dto.ReadyRequestDto {
	return dto.ReadyRequestDto{When: dto.Now(), PositionTicks: position, IsPlaying: isPlaying, PlaylistItemId: h.queue.playing().PlaylistItemId}
}

// Aus GroupTests.cs.
func TestCanAccess(t *testing.T) {
	t.Parallel()
	for _, visible := range []bool{true, false} {
		g := group{deps: &Deps{CanAccess: func(dto.ID, []dto.ID) bool { return visible }}}
		equal(t, "mit Einträgen", g.canAccess(dto.NewID(), ids(1)), visible)
		equal(t, "leere Warteschlange", g.canAccess(dto.NewID(), nil), true)
	}
}

// Aus WaitingGroupStateTests.cs.

func TestReady(t *testing.T) {
	t.Parallel()
	const waitingState = dto.GroupStateTypeWaiting
	for name, c := range map[string]struct {
		before    func(h *groupTest, w *waiting)
		position  func(h *groupTest) int64
		isPlaying bool
		want      []dto.SendCommandType
	}{
		"Position von vor dem Spulen wird berichtigt": {
			func(h *groupTest, w *waiting) {
				w.handle(h.group, h.second, dto.SeekRequestDto{PositionTicks: 40 * minute}, dto.GroupStateTypePlaying)
			},
			func(*groupTest) int64 { return 10 * minute }, true, []dto.SendCommandType{dto.SendCommandTypeSeek},
		},
		"nach langem Puffern wird nicht gespult": {
			func(h *groupTest, w *waiting) {
				w.handle(h.group, h.first, dto.BufferRequestDto{When: dto.Now(), PositionTicks: h.position, IsPlaying: true, PlaylistItemId: h.queue.playing().PlaylistItemId}, dto.GroupStateTypePlaying)
			},
			func(h *groupTest) int64 { return h.position - 45*dto.TicksPerSecond }, true, []dto.SendCommandType{dto.SendCommandTypeUnpause},
		},
		"wenig hinter der Gruppe holt auf": {
			func(h *groupTest, _ *waiting) { h.setAllBuffering(true) },
			func(h *groupTest) int64 { return h.position - 2*dto.TicksPerSecond }, true, []dto.SendCommandType{dto.SendCommandTypePause},
		},
		"pausiert an falscher Stelle wird berichtigt": {
			func(h *groupTest, _ *waiting) { h.setAllBuffering(true) },
			func(*groupTest) int64 { return 0 }, false, []dto.SendCommandType{dto.SendCommandTypeSeek},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newGroupTest(t)
				h.position, h.lastActivity = 10*minute, dto.Now()
				w := &waiting{resume: true}
				h.setState(w)
				c.before(h, w)
				h.sent = nil
				w.handle(h.group, h.first, h.readyAt(c.position(h), c.isPlaying), waitingState)
				equal(t, "Befehle", slices.Equal(h.commands(), c.want), true)
				equal(t, "puffert noch", h.buffering(), c.want[0] != dto.SendCommandTypeUnpause)
				h.clearDeadline()
			})
		})
	}
}

func TestReadyAppliesDefaultPingFloor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newGroupTest(t)
		h.setPing(h.first, 10)
		h.setPing(h.second, 10)
		h.position, h.lastActivity = 5*minute, dto.Now()
		w := &waiting{resume: true}
		h.setState(w)
		h.setBuffering(h.first, true)
		w.handle(h.group, h.first, h.readyAt(h.position, true), dto.GroupStateTypeWaiting)
		equal(t, "Vorlauf", time.Until(h.lastActivity.Time), 500*time.Millisecond)
		h.expectState(dto.GroupStateTypePlaying)
	})
}

func TestUnusablePingIsClamped(t *testing.T) {
	t.Parallel()
	for _, ping := range []int64{4_000_000_000, 1_000_000_000_000_000, math.MaxInt64, -1, math.MinInt64} {
		synctest.Test(t, func(t *testing.T) {
			h := newGroupTest(t)
			h.setPing(h.first, ping)
			if p := h.highestPing(); p < 0 || p > maxPing {
				t.Errorf("Ping %d ergibt %d", ping, p)
			}
			h.toPlaying(h.first, unpause{}, dto.GroupStateTypePaused, false)
			if d := time.Until(h.lastActivity.Time); d < 0 || d > time.Minute {
				t.Errorf("Ping %d ergibt einen Vorlauf von %v", ping, d)
			}
		})
	}
}

func TestJoinerNeverReady(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newGroupTest(t)
		h.position, h.lastActivity = 5*minute, dto.Now()
		h.setState(playing{})
		joiner := Session{"joiner", dto.NewID(), "joiner"}
		h.join(joiner)
		h.expectState(dto.GroupStateTypePlaying) // anders als im Original schauen die anderen weiter, erst sein Puffern hält sie an
		h.handle(joiner, dto.BufferRequestDto{When: dto.Now(), PlaylistItemId: h.queue.playing().PlaylistItemId})
		h.expectState(dto.GroupStateTypeWaiting)

		h.sleep(defaultWaitTimeout - time.Millisecond)
		h.expectState(dto.GroupStateTypeWaiting)
		h.sleep(time.Millisecond)
		h.expectState(dto.GroupStateTypePlaying)

		// Meldet sich der Nachzügler danach, hält er die Gruppe nicht wieder an …
		h.handle(joiner, dto.BufferRequestDto{When: dto.Now(), PlaylistItemId: h.queue.playing().PlaylistItemId})
		h.expectState(dto.GroupStateTypePlaying)

		// … aber nur, bis etwas anderes gespielt wird.
		h.handle(h.first, dto.SetPlaylistItemRequestDto{PlaylistItemId: h.queue.playing().PlaylistItemId})
		h.expectState(dto.GroupStateTypeWaiting)
		equal(t, "Frist läuft wieder", h.deadline.IsZero(), false)
		h.clearDeadline()
	})
}

func TestJoinerNeverReadyInPausedGroup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newGroupTest(t)
		h.position, h.lastActivity = 5*minute, dto.At(time.Now().Add(-2*time.Minute))
		h.setState(paused{})
		joiner := Session{"joiner", dto.NewID(), "joiner"}
		h.join(joiner)
		h.expectState(dto.GroupStateTypeWaiting)

		h.sent = nil
		h.sleep(defaultWaitTimeout)
		h.expectState(dto.GroupStateTypePaused)
		equal(t, "Position", h.position, 5*minute)
		for _, id := range []string{"first", "second", "joiner"} {
			equal(t, id+" erfährt es", slices.ContainsFunc(h.sent, func(s sent) bool {
				u, ok := s.data.(dto.SyncPlayStateUpdate)
				return ok && s.to == id && u.Data.State == dto.GroupStateTypePaused
			}), true)
		}
	})
}

func TestReadyBeforeDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newGroupTest(t)
		h.position, h.lastActivity = 5*minute, dto.Now()
		h.setState(playing{})
		joiner := Session{"joiner", dto.NewID(), "joiner"}
		h.join(joiner)
		h.expectState(dto.GroupStateTypePlaying) // anders als im Original schauen die anderen weiter, erst sein Puffern hält sie an
		h.handle(joiner, dto.BufferRequestDto{When: dto.Now(), PlaylistItemId: h.queue.playing().PlaylistItemId})
		h.expectState(dto.GroupStateTypeWaiting)
		h.handle(joiner, h.readyAt(h.position, true))
		h.expectState(dto.GroupStateTypePlaying)
		equal(t, "keine Frist mehr", h.deadline.IsZero(), true)

		h.sent = nil
		h.sleep(3 * defaultWaitTimeout)
		h.expectState(dto.GroupStateTypePlaying)
		equal(t, "Nachrichten", len(h.sent), 0)
	})
}

// Wiederholtes „puffert“ verlängert die Frist nicht, ein neuer Eintrag schon.
func TestDeadlineCoversWholeWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newGroupTest(t)
		h.setState(playing{})
		buffer := dto.BufferRequestDto{PlaylistItemId: h.queue.playing().PlaylistItemId}
		h.handle(h.first, buffer)
		deadline := h.deadline
		h.sleep(10 * time.Second)
		h.handle(h.first, buffer)
		equal(t, "Frist", h.deadline, deadline)
		h.handle(h.second, dto.SeekRequestDto{PositionTicks: minute})
		equal(t, "Frist nach dem Spulen", h.deadline.Sub(deadline), 10*time.Second)
		h.sleep(defaultWaitTimeout)
		h.expectState(dto.GroupStateTypePlaying)
	})
}
