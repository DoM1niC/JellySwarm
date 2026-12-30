package syncplay

import (
	"math/rand/v2"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const noItem = -1

type queueItem = dto.SyncPlayQueueItem

// playQueue entspricht PlayQueueManager. Gemischt wird in einer zweiten Liste, damit sich die Reihenfolge wiederherstellen lässt.
type playQueue struct {
	sorted, shuffled []queueItem
	index            int // in der gerade gültigen Liste, noItem = nichts läuft
	lastChange       dto.Time
	shuffle          dto.GroupShuffleMode
	repeat           dto.GroupRepeatMode
}

func newPlayQueue() playQueue {
	return playQueue{
		index: noItem, lastChange: dto.Now(),
		shuffle: dto.GroupShuffleModeSorted, repeat: dto.GroupRepeatModeRepeatNone,
	}
}

func (q *playQueue) isShuffled() bool { return q.shuffle == dto.GroupShuffleModeShuffle }

// list liefert die gerade gültige Liste.
func (q *playQueue) list() *[]queueItem {
	if q.isShuffled() {
		return &q.shuffled
	}
	return &q.sorted
}

func (q *playQueue) changed() { q.lastChange = dto.Now() }

func newItems(ids []dto.ID) []queueItem {
	l := make([]queueItem, len(ids))
	for i, id := range ids {
		l[i] = queueItem{ItemId: id, PlaylistItemId: dto.NewID()}
	}
	return l
}

func indexOf(l []queueItem, playlistItemID dto.ID) int {
	return slices.IndexFunc(l, func(i queueItem) bool { return i.PlaylistItemId == playlistItemID })
}

func shuffled(l []queueItem) []queueItem {
	l = slices.Clone(l)
	rand.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
	return l
}

// playing liefert den laufenden Eintrag; ohne laufenden Eintrag sind beide IDs leer.
func (q *playQueue) playing() queueItem {
	if l := *q.list(); q.index >= 0 && q.index < len(l) {
		return l[q.index]
	}
	return queueItem{}
}

func (q *playQueue) isPlaying() bool { return q.index != noItem }

func (q *playQueue) itemIDs() []dto.ID {
	l := *q.list()
	ids := make([]dto.ID, len(l))
	for i := range l {
		ids[i] = l[i].ItemId
	}
	return ids
}

// set ersetzt alle Einträge; danach läuft keiner.
func (q *playQueue) set(ids []dto.ID) {
	q.sorted, q.shuffled = newItems(ids), nil
	if q.isShuffled() {
		q.shuffled = shuffled(q.sorted)
	}
	q.index = noItem
	q.changed()
}

func (q *playQueue) add(ids []dto.ID) {
	items := newItems(ids)
	q.sorted = append(q.sorted, items...)
	if q.isShuffled() {
		q.shuffled = append(q.shuffled, items...)
	}
	q.changed()
}

// addNext reiht direkt hinter dem laufenden Eintrag ein.
func (q *playQueue) addNext(ids []dto.ID) {
	items := newItems(ids)
	if q.isShuffled() {
		q.sorted = slices.Insert(q.sorted, indexOf(q.sorted, q.playing().PlaylistItemId)+1, items...)
		q.shuffled = slices.Insert(q.shuffled, q.index+1, items...)
	} else {
		q.sorted = slices.Insert(q.sorted, q.index+1, items...)
	}
	q.changed()
}

func (q *playQueue) setShuffle(mode dto.GroupShuffleMode) {
	if mode == dto.GroupShuffleModeShuffle {
		q.mix()
	} else {
		q.unmix()
	}
	q.changed()
}

// mix mischt (auch erneut); der laufende Eintrag kommt an den Anfang.
func (q *playQueue) mix() {
	if q.index == noItem {
		q.shuffled = shuffled(q.sorted)
	} else {
		l := *q.list()
		playing := l[q.index]
		rest := slices.Delete(slices.Clone(l), q.index, q.index+1)
		q.shuffled = slices.Insert(shuffled(rest), 0, playing)
		q.index = 0
	}
	q.shuffle = dto.GroupShuffleModeShuffle
}

func (q *playQueue) unmix() {
	if q.isPlaying() && q.isShuffled() {
		q.index = indexOf(q.sorted, q.playing().PlaylistItemId)
	}
	q.shuffled = nil
	q.shuffle = dto.GroupShuffleModeSorted
}

func (q *playQueue) clear(clearPlaying bool) {
	playing := q.playing()
	keep := !clearPlaying && q.isPlaying()
	q.sorted, q.shuffled, q.index = nil, nil, noItem
	if keep {
		q.sorted = []queueItem{playing}
		if q.isShuffled() {
			q.shuffled = []queueItem{playing}
		}
		q.index = 0
	}
	q.changed()
}

func (q *playQueue) setPlayingByItem(id dto.ID) {
	q.index = slices.IndexFunc(*q.list(), func(i queueItem) bool { return i.ItemId == id })
	q.changed()
}

func (q *playQueue) setPlaying(playlistItemID dto.ID) bool {
	q.index = indexOf(*q.list(), playlistItemID)
	q.changed()
	return q.isPlaying()
}

func (q *playQueue) setPlayingByIndex(i int) {
	if i < 0 || i >= len(*q.list()) {
		i = noItem
	}
	q.index = i
	q.changed()
}

// remove meldet, ob der laufende Eintrag dabei war; dann rückt der vorige nach.
func (q *playQueue) remove(playlistItemIDs []dto.ID) bool {
	drop := make(map[dto.ID]bool, len(playlistItemIDs))
	for _, id := range playlistItemIDs {
		drop[id] = true
	}
	playing, wasPlaying := q.playing(), q.isPlaying()
	before := 0
	if wasPlaying {
		for _, i := range (*q.list())[:q.index] {
			if drop[i.PlaylistItemId] {
				before++
			}
		}
	}
	gone := func(i queueItem) bool { return drop[i.PlaylistItemId] }
	q.sorted = slices.DeleteFunc(q.sorted, gone)
	q.shuffled = slices.DeleteFunc(q.shuffled, gone)
	q.changed()
	if !wasPlaying {
		return false
	}
	if !drop[playing.PlaylistItemId] {
		q.index -= before
		return false
	}
	q.index -= before + 1
	if q.index < 0 {
		// Es war der erste: weiter mit dem neuen ersten, falls es einen gibt.
		q.index = noItem
		if len(*q.list()) > 0 {
			q.index = 0
		}
	}
	return true
}

func (q *playQueue) move(playlistItemID dto.ID, to int) bool {
	l := q.list()
	from := indexOf(*l, playlistItemID)
	if from < 0 {
		return false
	}
	playing, item := q.playing().PlaylistItemId, (*l)[from]
	*l = slices.Delete(*l, from, from+1)
	*l = slices.Insert(*l, min(max(to, 0), len(*l)), item)
	q.index = indexOf(*l, playing)
	q.changed()
	return true
}

func (q *playQueue) setRepeat(mode dto.GroupRepeatMode) {
	q.repeat = mode
	q.changed()
}

func (q *playQueue) next() bool     { return q.step(1) }
func (q *playQueue) previous() bool { return q.step(-1) }

// step geht einen Eintrag weiter oder zurück; false heißt: am Ende angekommen, es bleibt beim ersten bzw. letzten.
func (q *playQueue) step(by int) bool {
	n := len(*q.list())
	if n == 0 {
		return false
	}
	if q.repeat != dto.GroupRepeatModeRepeatOne {
		i := q.index + by
		inside := min(max(i, 0), n-1)
		if i != inside {
			if q.repeat != dto.GroupRepeatModeRepeatAll {
				q.index = inside
				return false
			}
			inside = n - 1 - inside // am anderen Ende weiter
		}
		q.index = inside
	}
	q.changed()
	return true
}
