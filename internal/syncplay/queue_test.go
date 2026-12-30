package syncplay

import (
	"slices"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func ids(n int) []dto.ID {
	l := make([]dto.ID, n)
	for i := range l {
		l[i] = dto.NewID()
	}
	return l
}

func queueOf(n int) *playQueue {
	q := newPlayQueue()
	q.set(ids(n))
	return &q
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, erwartet %v", what, got, want)
	}
}

// Aus PlayQueueManagerTests.cs.

func TestRemove(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		items, playing int
		shuffle        bool
		remove         []int
		removed        bool
		index, item    int // item: bisherige Stelle des Eintrags, der danach läuft
	}{
		"laufender und ein vorheriger":     {5, 3, false, []int{0, 3}, true, 1, 2},
		"laufender und alle vorherigen":    {3, 2, false, []int{0, 2}, true, 0, 1},
		"gemischt":                         {5, 3, true, []int{0, 3}, true, 1, 2},
		"nur ein vorheriger":               {3, 2, false, []int{0}, false, 1, 2},
		"erster läuft, nächster rückt vor": {3, 0, false, []int{0}, true, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			q := queueOf(c.items)
			if c.shuffle {
				q.setShuffle(dto.GroupShuffleModeShuffle)
			}
			q.setPlayingByIndex(c.playing)
			before := slices.Clone(*q.list())
			var drop []dto.ID
			for _, i := range c.remove {
				drop = append(drop, before[i].PlaylistItemId)
			}
			equal(t, "remove", q.remove(drop), c.removed)
			equal(t, "Länge", len(*q.list()), c.items-len(c.remove))
			equal(t, "index", q.index, c.index)
			equal(t, "laufender Eintrag", q.playing(), before[c.item])
		})
	}
}

func TestRemoveAll(t *testing.T) {
	t.Parallel()
	q := queueOf(2)
	q.setPlayingByIndex(1)
	equal(t, "remove", q.remove([]dto.ID{q.sorted[0].PlaylistItemId, q.sorted[1].PlaylistItemId}), true)
	equal(t, "Länge", len(*q.list()), 0)
	equal(t, "isPlaying", q.isPlaying(), false)
	equal(t, "laufender Eintrag", q.playing(), queueItem{})
}

func TestStepEmpty(t *testing.T) {
	t.Parallel()
	for _, mode := range []dto.GroupRepeatMode{dto.GroupRepeatModeRepeatNone, dto.GroupRepeatModeRepeatOne, dto.GroupRepeatModeRepeatAll} {
		q := newPlayQueue()
		q.setRepeat(mode)
		if q.next() || q.previous() || q.isPlaying() || q.playing() != (queueItem{}) {
			t.Errorf("%s: leere Liste darf nicht weiterschalten", mode)
		}
	}
}

func TestSetPlayingByIndex(t *testing.T) {
	t.Parallel()
	for i, want := range map[int]int{-1: noItem, 0: 0, 1: 1, 2: noItem, 3: noItem} {
		q := queueOf(2)
		q.setPlayingByIndex(i)
		equal(t, "index", q.index, want)
		equal(t, "isPlaying", q.isPlaying(), want != noItem)
	}
}

func TestShuffleKeepsPlayingItem(t *testing.T) {
	t.Parallel()
	q := queueOf(5)
	q.setPlayingByIndex(2)
	order, playing := slices.Clone(q.sorted), q.playing()

	q.setShuffle(dto.GroupShuffleModeSorted) // war schon sortiert
	equal(t, "index", q.index, 2)

	for range 2 { // mischen und noch einmal mischen
		q.setShuffle(dto.GroupShuffleModeShuffle)
		equal(t, "Modus", q.shuffle, dto.GroupShuffleModeShuffle)
		equal(t, "index", q.index, 0)
		equal(t, "laufender Eintrag", q.playing(), playing)
		equal(t, "Länge", len(*q.list()), 5)
		for _, i := range order {
			equal(t, "Eintrag vorhanden", slices.Contains(*q.list(), i), true)
		}
	}
	for range 2 { // auch doppelt zurück
		q.setShuffle(dto.GroupShuffleModeSorted)
		equal(t, "Modus", q.shuffle, dto.GroupShuffleModeSorted)
		equal(t, "Reihenfolge wie vorher", slices.Equal(*q.list(), order), true)
		equal(t, "index", q.index, 2)
	}
}

// Eigene Tests.

func TestStep(t *testing.T) {
	t.Parallel()
	const none, one, all = dto.GroupRepeatModeRepeatNone, dto.GroupRepeatModeRepeatOne, dto.GroupRepeatModeRepeatAll
	for _, c := range []struct {
		mode        dto.GroupRepeatMode
		from        int
		next        int
		nextOK      bool
		previous    int
		previousOK  bool
		description string
	}{
		{none, 0, 1, true, 0, false, "Anfang"},
		{none, 2, 2, false, 1, true, "Ende"},
		{one, 1, 1, true, 1, true, "denselben wiederholen"},
		{all, 0, 1, true, 2, true, "rückwärts herum"},
		{all, 2, 0, true, 1, true, "vorwärts herum"},
		{none, noItem, 0, true, 0, false, "ohne laufenden Eintrag"},
		{all, noItem, 0, true, 2, true, "ohne laufenden Eintrag, alle wiederholen"},
	} {
		t.Run(c.description, func(t *testing.T) {
			q := queueOf(3)
			q.setRepeat(c.mode)
			q.setPlayingByIndex(c.from)
			equal(t, "next", q.next(), c.nextOK)
			equal(t, "index", q.index, c.next)
			q.setPlayingByIndex(c.from)
			equal(t, "previous", q.previous(), c.previousOK)
			equal(t, "index", q.index, c.previous)
		})
	}
}

func TestMove(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ from, to, index int }{
		{0, 3, 0}, {3, 0, 2}, {1, 2, 2}, {1, -5, 0}, {1, 99, 3}, {2, 2, 1},
	} {
		q := queueOf(4)
		q.setPlayingByIndex(1)
		playing, item := q.playing(), q.sorted[c.from]
		equal(t, "move", q.move(item.PlaylistItemId, c.to), true)
		equal(t, "neue Stelle", indexOf(q.sorted, item.PlaylistItemId), min(max(c.to, 0), 3))
		equal(t, "index", q.index, c.index)
		equal(t, "laufender Eintrag", q.playing(), playing)
	}
	q := queueOf(2)
	equal(t, "unbekannter Eintrag", q.move(dto.NewID(), 0), false)
	equal(t, "move", q.move(q.sorted[0].PlaylistItemId, 1), true)
	equal(t, "weiterhin nichts läuft", q.index, noItem)
}

func TestAddWhileShuffled(t *testing.T) {
	t.Parallel()
	q := queueOf(4)
	q.setPlayingByIndex(2)
	q.setShuffle(dto.GroupShuffleModeShuffle)
	add := ids(3)
	q.addNext(add[:2])
	q.add(add[2:])

	itemsAt := func(l []queueItem, from, n int) (r []dto.ID) {
		for _, i := range l[from : from+n] {
			r = append(r, i.ItemId)
		}
		return r
	}
	equal(t, "gemischt: hinter dem laufenden", slices.Equal(itemsAt(q.shuffled, 1, 2), add[:2]), true)
	equal(t, "gemischt: am Ende", q.shuffled[6].ItemId, add[2])
	equal(t, "sortiert: hinter dem laufenden", slices.Equal(itemsAt(q.sorted, 3, 2), add[:2]), true)
	equal(t, "sortiert: am Ende", q.sorted[6].ItemId, add[2])
	for _, i := range q.sorted {
		equal(t, "gleiche Einträge in beiden Listen", slices.Contains(q.shuffled, i), true)
	}
}

func TestClear(t *testing.T) {
	t.Parallel()
	for _, shuffle := range []dto.GroupShuffleMode{dto.GroupShuffleModeSorted, dto.GroupShuffleModeShuffle} {
		q := queueOf(4)
		q.setPlayingByIndex(2)
		q.setShuffle(shuffle)
		playing := q.playing()
		q.clear(false)
		equal(t, "laufender bleibt", len(*q.list()) == 1 && q.playing() == playing, true)
		q.clear(true)
		equal(t, "alles weg", len(*q.list()) == 0 && !q.isPlaying(), true)
	}
}
