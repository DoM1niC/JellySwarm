package syncplay

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Wer zu einer laufenden Gruppe kommt, hält niemanden an und bekommt den Stand, sobald er geladen hat.
func TestJoinWhilePlaying(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		anna, ben, id := v.pair()
		v.play(anna, ben, 1)
		time.Sleep(9 * time.Second)
		clara := person("Clara")
		v.Join(clara, dto.JoinGroupRequestDto{GroupId: id})
		v.expect(clara, "GroupJoined:Anna,Ben,Clara", "PlayQueue:NewPlaylist")
		v.expect(anna, "UserJoined:Clara")
		v.expectState(anna, id, dto.GroupStateTypePlaying)
		time.Sleep(3 * time.Second)
		v.ready(clara, 0, false)
		v.expect(clara, "Unpause@0s")
		v.expect(anna)
	})
}

// Eine abgerissene Verbindung hält niemanden auf; wer rechtzeitig wiederkommt, ist einfach wieder da.
func TestGrace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v := newServer(t)
		var mu sync.Mutex
		gone := map[string]bool{}
		set := func(s Session, on bool) { mu.Lock(); gone[s.ID] = !on; mu.Unlock() }
		v.deps.Connected = func(id string) bool { mu.Lock(); defer mu.Unlock(); return !gone[id] }
		anna, ben, id := v.pair()
		v.play(anna, ben, 1)

		set(ben, false)
		v.SessionLost(ben.ID)
		v.expect(anna)
		equal(t, "Stand", v.Details(anna)[0].Members[1].State, MemberAway)
		v.Seek(anna, dto.SeekRequestDto{PositionTicks: minute})
		v.ready(anna, minute, false) // auf Ben wartet niemand
		v.expect(anna, "Seek@60s", "Waiting:Seek", "Unpause@60s", "Playing:Ready")
		v.take(ben)
		time.Sleep(20 * time.Second)
		set(ben, true)
		v.SessionBack(ben.ID)
		v.expect(ben, "GroupJoined:Anna,Ben", "PlayQueue:NewPlaylist", "Unpause@60s")
		v.SessionBack(ben.ID) // eine zweite Verbindung ändert nichts
		v.expect(ben)
		time.Sleep(time.Minute)
		v.expect(anna)
		equal(t, "Stand", v.Details(anna)[0].Members[1].State, MemberReady)

		// Kommt er mitten im Warten weg, geht es sofort weiter.
		v.Seek(anna, dto.SeekRequestDto{PositionTicks: 2 * minute})
		v.ready(anna, 2*minute, false)
		v.take(anna)
		set(ben, false)
		v.SessionLost(ben.ID)
		v.expect(anna, "Unpause@120s", "Playing:Unpause")

		// Danach ist sein Platz weg.
		v.take(ben)
		time.Sleep(defaultGrace - time.Millisecond)
		v.expect(anna)
		time.Sleep(2 * time.Millisecond)
		v.expect(anna, "UserLeft:Ben")
		v.SessionBack(ben.ID)
		v.expect(ben, "GroupLeft")
		v.expectState(anna, id, dto.GroupStateTypePlaying)

		// Überholt die neue Verbindung das Ende der alten, zählt sie.
		v.SessionLost(anna.ID)
		time.Sleep(time.Minute)
		equal(t, "noch dabei", v.IsUserActive(anna.UserID), true)

		// Wer nie eine Verbindung hatte, hinterlässt keine verwaiste Gruppe.
		clara := person("Clara")
		set(clara, false)
		_, _ = v.New(clara, dto.NewGroupRequestDto{GroupName: "ohne"})
		equal(t, "Gruppen", len(v.allGroups()), 2)
		time.Sleep(defaultGrace + time.Second)
		synctest.Wait()
		equal(t, "Gruppen", len(v.allGroups()), 1)
	})
}
