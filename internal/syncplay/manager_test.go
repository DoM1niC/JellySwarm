package syncplay

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

type inbox struct {
	kind dto.SessionMessageType
	data any
}

// server ist ein Manager samt Empfängern; läuft in einer synctest-Blase, die Uhr steht also zwischen den Schritten.
type server struct {
	*Manager
	t      *testing.T
	mu     sync.Mutex
	got    map[string][]inbox
	denied map[dto.ID]bool // Benutzer ohne Zugriff
	now    map[string]NowPlaying
}

func newServer(t *testing.T) *server {
	v := &server{t: t, got: map[string][]inbox{}, denied: map[dto.ID]bool{}, now: map[string]NowPlaying{}}
	v.Manager = New(Deps{
		Send: func(_ context.Context, id string, kind dto.SessionMessageType, data any) {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.got[id] = append(v.got[id], inbox{kind, data})
		},
		RunTimeTicks: func(dto.ID) (int64, bool) { return 120 * minute, true },
		CanAccess: func(user dto.ID, items []dto.ID) bool {
			v.mu.Lock()
			defer v.mu.Unlock()
			return !v.denied[user]
		},
		NowPlaying: func(id string) (NowPlaying, bool) { n, ok := v.now[id]; return n, ok },
		Log:        slog.New(slog.DiscardHandler),
	})
	t.Cleanup(v.Close)
	return v
}

// take liefert kurz beschrieben, was seit dem letzten Mal ankam, z. B. „PlayQueue:NewPlaylist“, „Pause@600s“.
func (v *server) take(s Session) []string {
	synctest.Wait()
	v.mu.Lock()
	defer v.mu.Unlock()
	l := []string{}
	for _, m := range v.got[s.ID] {
		kind, text := dto.SessionMessageTypeSyncPlayGroupUpdate, ""
		switch d := m.data.(type) {
		case dto.SendCommand:
			kind = dto.SessionMessageTypeSyncPlayCommand
			text = fmt.Sprintf("%s@%ds", d.Command, *d.PositionTicks/dto.TicksPerSecond)
		case dto.SyncPlayGroupJoinedUpdate:
			text = string(d.Type) + ":" + strings.Join(d.Data.Participants, ",")
		case dto.SyncPlayUserJoinedUpdate:
			text = string(d.Type) + ":" + d.Data
		case dto.SyncPlayUserLeftUpdate:
			text = string(d.Type) + ":" + d.Data
		case dto.SyncPlayStateUpdate:
			text = fmt.Sprintf("%s:%s", d.Data.State, d.Data.Reason)
		case dto.SyncPlayPlayQueueUpdate:
			text = fmt.Sprintf("%s:%s", d.Type, d.Data.Reason)
		case dto.SyncPlayGroupLeftUpdate:
			text = string(d.Type)
		case dto.SyncPlayNotInGroupUpdate:
			text = string(d.Type)
		case dto.SyncPlayGroupDoesNotExistUpdate:
			text = string(d.Type)
		case dto.SyncPlayLibraryAccessDeniedUpdate:
			text = string(d.Type)
		}
		equal(v.t, "Nachrichtenart von "+text, m.kind, kind)
		l = append(l, text)
	}
	delete(v.got, s.ID)
	return l
}

func (v *server) expect(s Session, want ...string) {
	v.t.Helper()
	if got := v.take(s); !slices.Equal(got, want) {
		v.t.Errorf("%s bekam %q, erwartet %q", s.UserName, got, want)
	}
}

func (v *server) expectState(s Session, id dto.ID, want dto.GroupStateType) {
	v.t.Helper()
	g, ok := v.Get(s, id)
	if !ok || g.State != want {
		v.t.Errorf("Zustand = %q (vorhanden: %v), erwartet %q", g.State, ok, want)
	}
}

// queue liefert die Warteschlange der Gruppe.
func (v *server) queue(s Session) playQueue {
	g := v.groupOf(s.ID)
	g.mu.Lock()
	defer g.mu.Unlock()
	q := g.queue
	q.sorted, q.shuffled = slices.Clone(q.sorted), slices.Clone(q.shuffled)
	return q
}

func (v *server) ready(s Session, position int64, isPlaying bool) {
	q := v.queue(s)
	v.Ready(s, dto.ReadyRequestDto{When: dto.Now(), PositionTicks: position, IsPlaying: isPlaying, PlaylistItemId: q.playing().PlaylistItemId})
}

func (v *server) buffering(s Session, position int64) {
	q := v.queue(s)
	v.Buffering(s, dto.BufferRequestDto{When: dto.Now(), PositionTicks: position, IsPlaying: true, PlaylistItemId: q.playing().PlaylistItemId})
}

func person(name string) Session {
	return Session{ID: "s-" + name, UserID: dto.NewID(), UserName: name}
}

// pair legt eine Gruppe mit zwei Teilnehmern an.
func (v *server) pair() (anna, ben Session, id dto.ID) {
	v.t.Helper()
	anna, ben = person("Anna"), person("Ben")
	info, err := v.New(anna, dto.NewGroupRequestDto{GroupName: "  Filmabend "})
	if err != nil || info.GroupName != "Filmabend" || info.State != dto.GroupStateTypeIdle || !slices.Equal(info.Participants, []string{"Anna"}) {
		v.t.Fatalf("New: %+v, %v", info, err)
	}
	v.expect(anna, "GroupJoined:Anna", "Stop@0s")
	v.Join(ben, dto.JoinGroupRequestDto{GroupId: info.GroupId})
	v.expect(ben, "GroupJoined:Anna,Ben", "Stop@0s")
	v.expect(anna, "UserJoined:Ben")
	return anna, ben, info.GroupId
}

// play startet n Einträge und wartet, bis die Wiedergabe wirklich läuft.
func (v *server) play(anna, ben Session, n int) []dto.ID {
	items := ids(n)
	v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: items})
	v.ready(anna, 0, false)
	v.ready(ben, 0, false)
	time.Sleep(time.Second) // Vorlauf beim Standard-Ping
	v.take(anna)
	v.take(ben)
	return items
}

func TestFlow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()

		// Start: Beide laden, erst danach geht es los.
		v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: ids(2), StartPositionTicks: 10 * minute})
		v.expect(anna, "PlayQueue:NewPlaylist")
		v.expect(ben, "PlayQueue:NewPlaylist")
		v.expectState(ben, id, dto.GroupStateTypeWaiting)
		v.ready(anna, 10*minute, false)
		v.expect(anna, "Pause@600s")
		v.expect(ben)
		v.expectState(ben, id, dto.GroupStateTypeWaiting)
		v.ready(ben, 10*minute, false)
		v.expect(anna, "Unpause@600s", "Playing:Ready")
		v.expect(ben, "Unpause@600s", "Playing:Ready")
		v.expectState(ben, id, dto.GroupStateTypePlaying)

		// Pause: Der Standard-Ping (500 ms) ergibt eine Sekunde Vorlauf, die nicht zur Wiedergabe zählt.
		time.Sleep(21 * time.Second)
		v.Pause(ben)
		v.expect(anna, "Pause@620s", "Paused:Pause")
		v.expect(ben, "Pause@620s", "Paused:Pause")
		time.Sleep(time.Minute)
		v.Pause(ben) // noch einmal: nur der aktuelle Stand für ihn
		v.expect(anna)
		v.expect(ben, "Pause@620s")

		// Weiter.
		v.Unpause(anna)
		v.expect(anna, "Unpause@620s", "Playing:Unpause")
		v.expect(ben, "Unpause@620s", "Playing:Unpause")
		time.Sleep(11 * time.Second)

		// Spulen: warten auf beide, wer woanders ist, wird berichtigt.
		v.Seek(ben, dto.SeekRequestDto{PositionTicks: 30 * minute})
		v.expect(anna, "Seek@1800s", "Waiting:Seek")
		v.expect(ben, "Seek@1800s", "Waiting:Seek")
		v.ready(ben, 30*minute, false)
		v.expect(ben, "Pause@1800s")
		v.ready(anna, 11*minute, true)
		v.expect(anna, "Seek@1800s", "Waiting:Ready")
		v.expect(ben, "Waiting:Ready")
		v.ready(anna, 30*minute, false)
		v.expect(anna, "Unpause@1800s", "Playing:Ready")
		v.expect(ben, "Unpause@1800s", "Playing:Ready")
		time.Sleep(31 * time.Second)

		// Puffern: Die anderen halten an der Stelle an, die alle erreicht haben.
		v.buffering(anna, 30*minute+30*dto.TicksPerSecond)
		v.expect(anna, "Waiting:Buffer")
		v.expect(ben, "Pause@1830s", "Waiting:Buffer")
		time.Sleep(5 * time.Second)
		v.ready(anna, 30*minute+30*dto.TicksPerSecond, true)
		v.expect(anna, "Unpause@1830s", "Playing:Ready")
		v.expect(ben, "Unpause@1830s", "Playing:Ready")
		time.Sleep(2 * time.Second)

		// Verlassen, während auf ihn gewartet wird: Die Gruppe läuft weiter.
		v.buffering(ben, 30*minute+31*dto.TicksPerSecond)
		v.expect(anna, "Pause@1831s", "Waiting:Buffer")
		v.take(ben)
		v.Leave(ben)
		v.expect(anna, "Unpause@1831s", "Playing:Unpause", "UserLeft:Ben")
		v.expect(ben, "Unpause@1831s", "Playing:Unpause", "GroupLeft")
		v.expectState(anna, id, dto.GroupStateTypePlaying)

		v.Pause(ben)
		v.expect(ben, "NotInGroup")
		v.Stop(anna)
		v.expect(anna, "Stop@1831s")
		v.expectState(anna, id, dto.GroupStateTypeIdle)
		v.Leave(anna)
		equal(t, "leere Gruppe ist weg", len(v.List(anna)), 0)
		v.Join(ben, dto.JoinGroupRequestDto{GroupId: id})
		v.expect(ben, "GroupDoesNotExist")
	})
}

// Wer aufholt, während die Gruppe schon weiter ist: Die anderen warten genau so lange.
func TestCatchUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, _ := v.pair()
		v.play(anna, ben, 1)
		time.Sleep(20 * time.Second)
		v.buffering(anna, 15*dto.TicksPerSecond)
		v.take(anna)
		v.take(ben)
		v.ready(anna, 15*dto.TicksPerSecond, true)
		v.expect(anna, "Playing:Ready") // spielt schon, braucht keinen Befehl
		v.expect(ben, "Unpause@20s", "Playing:Ready")
		g := v.groupOf(ben.ID)
		equal(t, "Start in", time.Until(g.lastActivity.Time), 5*time.Second)
	})
}

func TestQueueFlow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()
		items := v.play(anna, ben, 3)
		all := func(want ...string) {
			t.Helper()
			v.expect(anna, want...)
			v.expect(ben, want...)
		}
		order := func(want ...dto.ID) {
			t.Helper()
			q := v.queue(anna)
			equal(t, "Reihenfolge", slices.Equal(q.itemIDs(), want), true)
		}

		q := v.queue(anna)
		v.MovePlaylistItem(ben, dto.MovePlaylistItemRequestDto{PlaylistItemId: q.sorted[0].PlaylistItemId, NewIndex: 1})
		all("PlayQueue:MoveItem")
		order(items[1], items[0], items[2])
		v.MovePlaylistItem(ben, dto.MovePlaylistItemRequestDto{PlaylistItemId: dto.NewID()})
		all()

		more := ids(2)
		v.Queue(ben, dto.QueueRequestDto{ItemIds: more[:1], Mode: dto.GroupQueueModeQueueNext})
		all("PlayQueue:QueueNext")
		v.Queue(ben, dto.QueueRequestDto{ItemIds: more[1:]})
		all("PlayQueue:Queue")
		order(items[1], items[0], more[0], items[2], more[1])

		v.SetShuffleMode(anna, dto.SetShuffleModeRequestDto{Mode: dto.GroupShuffleModeShuffle})
		all("PlayQueue:ShuffleMode")
		q = v.queue(anna)
		equal(t, "laufender Eintrag vorn", q.index == 0 && q.playing().ItemId == items[0], true)
		v.SetShuffleMode(anna, dto.SetShuffleModeRequestDto{Mode: dto.GroupShuffleModeSorted})
		all("PlayQueue:ShuffleMode")
		order(items[1], items[0], more[0], items[2], more[1])

		v.SetRepeatMode(anna, dto.SetRepeatModeRequestDto{Mode: dto.GroupRepeatModeRepeatAll})
		all("PlayQueue:RepeatMode")
		v.expectState(anna, id, dto.GroupStateTypePlaying) // all das hält die Wiedergabe nicht an

		// Beide schalten gleichzeitig weiter: Es geht nur einen Eintrag weiter.
		q = v.queue(anna)
		current := q.playing().PlaylistItemId
		v.NextItem(anna, dto.NextItemRequestDto{PlaylistItemId: current})
		v.NextItem(ben, dto.NextItemRequestDto{PlaylistItemId: current})
		all("PlayQueue:NextItem")
		q = v.queue(anna)
		equal(t, "nächster Eintrag", q.playing().ItemId, more[0])
		v.expectState(anna, id, dto.GroupStateTypeWaiting)

		// Wer noch den alten Eintrag lädt, bekommt den Stand der Gruppe.
		v.Ready(ben, dto.ReadyRequestDto{When: dto.Now(), PlaylistItemId: current})
		v.expect(ben, "PlayQueue:SetCurrentItem")
		v.PreviousItem(ben, dto.PreviousItemRequestDto{PlaylistItemId: q.playing().PlaylistItemId})
		all("PlayQueue:PreviousItem")
		q = v.queue(anna)
		v.SetPlaylistItem(ben, dto.SetPlaylistItemRequestDto{PlaylistItemId: q.sorted[4].PlaylistItemId})
		all("PlayQueue:SetCurrentItem")

		v.RemoveFromPlaylist(ben, dto.RemoveFromPlaylistRequestDto{PlaylistItemIds: []dto.ID{q.sorted[0].PlaylistItemId}})
		all("PlayQueue:RemoveItems")
		order(items[0], more[0], items[2], more[1])
		v.RemoveFromPlaylist(ben, dto.RemoveFromPlaylistRequestDto{ClearPlaylist: true})
		all("PlayQueue:RemoveItems")
		order(more[1])
		v.RemoveFromPlaylist(ben, dto.RemoveFromPlaylistRequestDto{ClearPlaylist: true, ClearPlayingItem: true})
		all("PlayQueue:RemoveItems", "Stop@0s")
		v.expectState(anna, id, dto.GroupStateTypeIdle)
	})
}

// Fehlende Angaben gelten wie im Original als erster Wert der Aufzählung.
func TestDefaultModes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, _, _ := v.pair()
		v.SetRepeatMode(anna, dto.SetRepeatModeRequestDto{})
		v.SetShuffleMode(anna, dto.SetShuffleModeRequestDto{})
		q := v.queue(anna)
		equal(t, "Wiederholung", q.repeat, dto.GroupRepeatModeRepeatOne)
		equal(t, "Reihenfolge", q.shuffle, dto.GroupShuffleModeSorted)
	})
}

// Zwei Eigenheiten des Originals, die absichtlich erhalten sind.
func TestOriginalQuirks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()

		// Wer beim Warten Pause drückt, spult die Gruppe um die Wartezeit vor.
		v.play(anna, ben, 2)
		time.Sleep(20 * time.Second)
		v.buffering(anna, 20*dto.TicksPerSecond)
		v.Pause(ben)
		time.Sleep(10 * time.Second)
		v.take(ben)
		v.ready(anna, 20*dto.TicksPerSecond, false)
		v.expect(ben, "Pause@30s", "Paused:Pause")

		// Ein verspätetes „nächster Eintrag“ lässt die Gruppe ohne Frist warten, und Pause hält niemanden mehr an.
		v.Unpause(ben)
		v.take(anna)
		v.take(ben)
		v.NextItem(ben, dto.NextItemRequestDto{PlaylistItemId: dto.NewID()})
		time.Sleep(2 * defaultWaitTimeout)
		v.expectState(anna, id, dto.GroupStateTypeWaiting)
		v.Pause(ben)
		v.expect(anna, "Waiting:Pause")
	})
}

func TestIgnoreWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()
		v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: ids(1)})
		v.ready(anna, 0, false)
		v.expectState(anna, id, dto.GroupStateTypeWaiting)
		v.SetIgnoreWait(ben, dto.IgnoreWaitRequestDto{IgnoreWait: true})
		v.expectState(anna, id, dto.GroupStateTypePlaying)
		v.buffering(ben, 0)
		v.expectState(anna, id, dto.GroupStateTypeWaiting) // wie im Original: erst die nächste Meldung beendet das Warten
		v.ready(ben, 0, false)
		v.expectState(anna, id, dto.GroupStateTypePlaying)
	})
}

func TestForcedStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()
		v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: ids(1)})
		v.take(anna)
		v.take(ben)
		v.Pause(ben)
		v.expect(anna, "Waiting:Pause")
		v.Unpause(ben)
		v.expect(anna, "Waiting:Unpause")
		v.Unpause(ben)
		v.expect(anna, "Unpause@0s", "Playing:Unpause")
		v.buffering(anna, 0)
		v.expectState(anna, id, dto.GroupStateTypePlaying)
	})
}

// Aus SyncPlayManagerTests.cs.

func TestIsUserActive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna := person("Anna")
		second := Session{"s-Anna-2", anna.UserID, "Anna"}
		info, _ := v.New(anna, dto.NewGroupRequestDto{GroupName: "group"})
		equal(t, "nach New", v.IsUserActive(anna.UserID), true)
		v.Join(anna, dto.JoinGroupRequestDto{GroupId: info.GroupId}) // noch einmal beitreten zählt nicht doppelt
		v.Join(second, dto.JoinGroupRequestDto{GroupId: info.GroupId})
		g, _ := v.Get(anna, info.GroupId)
		equal(t, "Teilnehmer ohne Doppelte", slices.Equal(g.Participants, []string{"Anna"}), true)
		v.Leave(anna)
		equal(t, "zweite Sitzung ist noch da", v.IsUserActive(anna.UserID), true)
		v.Leave(second)
		equal(t, "nach Leave", v.IsUserActive(anna.UserID), false)
	})
}

func TestWaitTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, _, id := v.pair()
		v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: ids(1)})
		v.expectState(anna, id, dto.GroupStateTypeWaiting)
		time.Sleep(defaultWaitTimeout)
		synctest.Wait()
		v.expectState(anna, id, dto.GroupStateTypePlaying)
	})
}

// Eigene Tests.

func TestMembership(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, first := v.pair()

		// Eine neue Gruppe ersetzt die alte.
		info, _ := v.New(anna, dto.NewGroupRequestDto{GroupName: "zweite"})
		v.expect(anna, "GroupLeft", "GroupJoined:Anna", "Stop@0s")
		v.expect(ben, "UserLeft:Anna")
		equal(t, "Gruppen", len(v.List(anna)), 2)

		// Ein Wechsel räumt die leere Gruppe auf.
		v.Join(ben, dto.JoinGroupRequestDto{GroupId: info.GroupId})
		v.expect(ben, "GroupLeft", "GroupJoined:Anna,Ben", "Stop@0s")
		_, ok := v.Get(anna, first)
		equal(t, "alte Gruppe", ok, false)

		v.SessionEnded(ben.ID)
		v.SessionEnded("unbekannt")
		v.expect(anna, "UserJoined:Ben", "UserLeft:Ben")
		v.SessionEnded(anna.ID)
		equal(t, "Gruppen", len(v.allGroups()), 0)
		equal(t, "Sitzungen", len(v.sessions), 0)
		equal(t, "aktiv", v.IsUserActive(anna.UserID), false)

		v.take(ben)
		v.Leave(ben)
		v.expect(ben, "NotInGroup")
		_, err := v.New(anna, dto.NewGroupRequestDto{GroupName: strings.Repeat("ä", 201)})
		equal(t, "zu langer Name", err, ErrGroupName)
	})
}

func TestAccess(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()
		clara := person("Clara")
		v.denied[clara.UserID] = true
		equal(t, "leere Warteschlange sieht jeder", len(v.List(clara)), 1)

		v.play(anna, ben, 1)
		equal(t, "List", len(v.List(clara)), 0)
		_, ok := v.Get(clara, id)
		equal(t, "Get", ok, false)
		v.Join(clara, dto.JoinGroupRequestDto{GroupId: id})
		v.expect(clara, "LibraryAccessDenied")

		// Rechte entzogen: Neues lässt sich nicht einreihen, und nach der Meldung ist Ben draußen.
		v.UserAccessChanged(ben.UserID)
		v.expect(ben)
		v.denied[ben.UserID] = true
		v.Queue(anna, dto.QueueRequestDto{ItemIds: ids(1)})
		v.expect(anna)
		v.UserAccessChanged(ben.UserID)
		v.expect(ben, "LibraryAccessDenied", "GroupLeft")
		v.expect(anna, "UserLeft:Ben")
		v.expectState(anna, id, dto.GroupStateTypePlaying)
	})
}

func TestNewFromNowPlaying(t *testing.T) {
	t.Parallel()
	for _, isPaused := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			v := newServer(t)
			anna, items := person("Anna"), ids(3)
			v.now[anna.ID] = NowPlaying{ItemID: items[1], RunTimeTicks: 60 * minute, PositionTicks: 5 * minute, Paused: isPaused, Queue: items}
			info, _ := v.New(anna, dto.NewGroupRequestDto{GroupName: "g"})
			equal(t, "Zustand", info.State, dto.GroupStateTypeWaiting)
			v.expect(anna, "GroupJoined:Anna", "PlayQueue:NewPlaylist")
			q := v.queue(anna)
			equal(t, "Eintrag", q.playing().ItemId, items[1])
			v.ready(anna, 5*minute, !isPaused)
			if isPaused {
				v.expectState(anna, info.GroupId, dto.GroupStateTypePaused)
			} else {
				v.expect(anna, "Unpause@300s", "Playing:Ready")
			}
		})
	}
}

func TestAllowed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, other := person("Anna"), dto.NewID()
		_, _ = v.New(anna, dto.NewGroupRequestDto{})
		const create, join, none = dto.SyncPlayUserAccessTypeCreateAndJoinGroups, dto.SyncPlayUserAccessTypeJoinGroups, dto.SyncPlayUserAccessTypeNone
		for _, c := range []struct {
			policy string
			user   dto.ID
			access dto.SyncPlayUserAccessType
			want   bool
		}{
			{"SyncPlayHasAccess", other, join, true},
			{"SyncPlayHasAccess", other, none, false},
			{"SyncPlayHasAccess", anna.UserID, none, true}, // ist schon in einer Gruppe
			{"SyncPlayCreateGroup", other, create, true},
			{"SyncPlayCreateGroup", anna.UserID, join, false},
			{"SyncPlayJoinGroup", other, create, true},
			{"SyncPlayJoinGroup", other, join, true},
			{"SyncPlayJoinGroup", anna.UserID, none, false},
			{"SyncPlayIsInGroup", anna.UserID, none, true},
			{"SyncPlayIsInGroup", other, create, false},
			{"SyncPlayHasAccess", dto.EmptyID, create, false}, // API-Schlüssel
			{"anderes", anna.UserID, create, false},
		} {
			equal(t, fmt.Sprintf("%s/%s", c.policy, c.access), v.Allowed(c.policy, c.user, c.access), c.want)
		}
	})
}

// Die Nachrichten müssen im JSON Feld für Feld denen des Originals entsprechen.
func TestJSON(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { // die Uhr steht auf 2000-01-01T00:00:00Z
		v := newServer(t)
		anna, _, id := v.pair()
		v.SetNewQueue(anna, dto.PlayRequestDto{PlayingQueue: ids(1), StartPositionTicks: 7})
		v.Pause(anna)
		v.Stop(anna)
		v.Leave(anna)
		v.Leave(anna)
		v.Join(anna, dto.JoinGroupRequestDto{GroupId: dto.NewID()})
		synctest.Wait()
		entry := v.got[anna.ID][0].data.(dto.SyncPlayPlayQueueUpdate).Data.Playlist[0]
		const now = "2000-01-01T00:00:00.0000000Z"
		group := `{"GroupId":"` + id.String() + `",`
		want := []string{
			group + `"Type":"PlayQueue","Data":{"Reason":"NewPlaylist","LastUpdate":"` + now + `","Playlist":[{"ItemId":"` + entry.ItemId.String() +
				`","PlaylistItemId":"` + entry.PlaylistItemId.String() + `"}],"PlayingItemIndex":0,"StartPositionTicks":7,"IsPlaying":false,"ShuffleMode":"Sorted","RepeatMode":"RepeatNone"}}`,
			group + `"Type":"StateUpdate","Data":{"State":"Waiting","Reason":"Pause"}}`,
			group + `"PlaylistItemId":"` + entry.PlaylistItemId.String() + `","When":"` + now + `","PositionTicks":7,"Command":"Stop","EmittedAt":"` + now + `"}`,
			group + `"Type":"GroupLeft","Data":"` + id.Dashed() + `"}`,
			`{"GroupId":"00000000000000000000000000000000","Type":"NotInGroup","Data":""}`,
			`{"GroupId":"00000000000000000000000000000000","Type":"GroupDoesNotExist","Data":""}`,
		}
		equal(t, "Anzahl", len(v.got[anna.ID]), len(want))
		for i, w := range want {
			equal(t, "JSON", canonical(t, v.got[anna.ID][i].data), canonical(t, json.RawMessage(w)))
		}
	})
}

// canonical sortiert die Felder; ihre Reihenfolge ist in JSON ohne Bedeutung.
func canonical(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	b, _ = json.Marshal(tree)
	return string(b)
}

// Stürzt der Versand einer Nachricht ab, folgen die nächsten trotzdem.
func TestSendPanic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := 0
		o := outbox{ctx: t.Context(), log: slog.New(slog.DiscardHandler), queues: map[string][]message{},
			send: func(context.Context, string, dto.SessionMessageType, any) {
				if n++; n == 1 {
					panic("oh")
				}
			}}
		for range 3 {
			o.put("s", dto.SessionMessageTypeSyncPlayCommand, nil)
		}
		synctest.Wait()
		equal(t, "Versuche", n, 3)
		equal(t, "Rückstau", len(o.queues), 0)
	})
}

// Ein Empfänger, der nichts abnimmt, hält weder die Gruppe noch den Manager auf.
func TestSlowReceiver(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		got := 0
		m := New(Deps{
			Send: func(ctx context.Context, id string, _ dto.SessionMessageType, _ any) {
				if id == "s-Ben" {
					<-ctx.Done()
					return
				}
				mu.Lock()
				defer mu.Unlock()
				got++
			},
			RunTimeTicks: func(dto.ID) (int64, bool) { return 0, false },
			CanAccess:    func(dto.ID, []dto.ID) bool { return true },
			Log:          slog.New(slog.DiscardHandler),
		})
		anna, ben := person("Anna"), person("Ben")
		info, _ := m.New(anna, dto.NewGroupRequestDto{})
		m.Join(ben, dto.JoinGroupRequestDto{GroupId: info.GroupId})
		start := time.Now()
		for range 2 * maxPending {
			m.Queue(ben, dto.QueueRequestDto{ItemIds: ids(1)})
			synctest.Wait()
		}
		equal(t, "Wartezeit", time.Since(start), 0)
		mu.Lock()
		equal(t, "Anna bekam alles", got, 2*maxPending+3)
		mu.Unlock()
		m.out.mu.Lock()
		equal(t, "Rückstau", len(m.out.queues[ben.ID]), maxPending)
		m.out.mu.Unlock()

		m.Close()
		synctest.Wait()
		equal(t, "Rückstau nach Close", len(m.out.queues), 0)
		m.Pause(anna)
		synctest.Wait()
		equal(t, "nichts mehr nach Close", got, 2*maxPending+3)
	})
}

// Viele Sitzungen gleichzeitig, in erster Linie für go test -race. Jeder Empfänger muss die Stände seiner Gruppe
// in der Reihenfolge sehen, in der sie entstanden sind.
func TestConcurrent(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	last := map[string]dto.Time{}
	m := New(Deps{
		Send: func(_ context.Context, id string, _ dto.SessionMessageType, data any) {
			if q, ok := data.(dto.SyncPlayPlayQueueUpdate); ok {
				mu.Lock()
				defer mu.Unlock()
				key := id + q.GroupId.String()
				if q.Data.LastUpdate.Before(last[key].Time) {
					t.Errorf("%s: veralteter Stand kam später an", id)
				}
				last[key] = q.Data.LastUpdate
			}
		},
		RunTimeTicks: func(dto.ID) (int64, bool) { return minute, true },
		CanAccess:    func(dto.ID, []dto.ID) bool { return true },
		Log:          slog.New(slog.DiscardHandler),
	})
	defer m.Close()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			s := person(fmt.Sprint(i))
			for n := range 60 {
				if l := m.List(s); n%3 > 0 && len(l) > 0 {
					m.Join(s, dto.JoinGroupRequestDto{GroupId: l[n%len(l)].GroupId})
				} else {
					_, _ = m.New(s, dto.NewGroupRequestDto{})
				}
				m.SetNewQueue(s, dto.PlayRequestDto{PlayingQueue: ids(3)})
				m.SetShuffleMode(s, dto.SetShuffleModeRequestDto{Mode: dto.GroupShuffleModeShuffle})
				m.Ready(s, dto.ReadyRequestDto{When: dto.Now()})
				m.Unpause(s)
				m.Ping(s, dto.PingRequestDto{Ping: int64(n)})
				m.UserAccessChanged(s.UserID)
				m.IsUserActive(s.UserID)
				if n%2 == 0 {
					m.Leave(s)
				}
			}
			m.SessionEnded(s.ID)
		})
	}
	wg.Wait()
	equal(t, "Gruppen", len(m.allGroups()), 0)
	equal(t, "Sitzungen", len(m.sessions), 0)
}
