package syncplay

import "git.3dns.eu/3DNS/instant-server/internal/dto"

// Anfragen ohne eigene Angaben; alle anderen sind die Typen der API.
type (
	unpause struct{}
	pause   struct{}
	stop    struct{}
)

// action nennt die Art der Anfrage, wie sie in Zustandsmeldungen steht.
func action(req any) dto.PlaybackRequestType {
	switch req.(type) {
	case dto.PlayRequestDto:
		return dto.PlaybackRequestTypePlay
	case dto.SetPlaylistItemRequestDto:
		return dto.PlaybackRequestTypeSetPlaylistItem
	case dto.RemoveFromPlaylistRequestDto:
		return dto.PlaybackRequestTypeRemoveFromPlaylist
	case dto.MovePlaylistItemRequestDto:
		return dto.PlaybackRequestTypeMovePlaylistItem
	case dto.QueueRequestDto:
		return dto.PlaybackRequestTypeQueue
	case unpause:
		return dto.PlaybackRequestTypeUnpause
	case pause:
		return dto.PlaybackRequestTypePause
	case stop:
		return dto.PlaybackRequestTypeStop
	case dto.SeekRequestDto:
		return dto.PlaybackRequestTypeSeek
	case dto.BufferRequestDto:
		return dto.PlaybackRequestTypeBuffer
	case dto.ReadyRequestDto:
		return dto.PlaybackRequestTypeReady
	case dto.NextItemRequestDto:
		return dto.PlaybackRequestTypeNextItem
	case dto.PreviousItemRequestDto:
		return dto.PlaybackRequestTypePreviousItem
	case dto.SetRepeatModeRequestDto:
		return dto.PlaybackRequestTypeSetRepeatMode
	case dto.SetShuffleModeRequestDto:
		return dto.PlaybackRequestTypeSetShuffleMode
	case dto.PingRequestDto:
		return dto.PlaybackRequestTypePing
	case dto.IgnoreWaitRequestDto:
		return dto.PlaybackRequestTypeIgnoreWait
	}
	return ""
}

// state ist einer der vier Gruppenzustände. prev ist der Zustand, in dem das Ereignis eintraf: Beim Wechsel reicht
// der alte Zustand die Anfrage an den neuen weiter, der daran erkennt, woher die Gruppe kommt.
type state interface {
	kind() dto.GroupStateType
	joined(g *group, s Session, prev dto.GroupStateType)
	leaving(g *group, s Session, prev dto.GroupStateType)
	handle(g *group, s Session, req any, prev dto.GroupStateType)
}

// handleCommon bearbeitet, was in allen Zuständen gleich abläuft (AbstractGroupState).
func (g *group) handleCommon(s Session, req any, current dto.GroupStateType) {
	switch r := req.(type) {
	case dto.SetPlaylistItemRequestDto:
		g.wait(s, req, current)
	case dto.RemoveFromPlaylistRequestDto:
		removed := r.ClearPlayingItem
		if r.ClearPlaylist {
			g.clearQueue(r.ClearPlayingItem)
		} else {
			removed = g.removeFromQueue(r.PlaylistItemIds)
		}
		g.sendQueue(s, allGroup, dto.PlayQueueUpdateReasonRemoveItems)
		if removed && !g.queue.isPlaying() {
			g.toIdle(s, current)
		}
	case dto.MovePlaylistItemRequestDto:
		if !g.queue.move(r.PlaylistItemId, r.NewIndex) {
			g.log.Warn("SyncPlay: Eintrag lässt sich nicht verschieben", "session", s.ID)
			return
		}
		g.sendQueue(s, allGroup, dto.PlayQueueUpdateReasonMoveItem)
	case dto.QueueRequestDto:
		if !g.addToQueue(r.ItemIds, r.Mode) {
			g.log.Warn("SyncPlay: Einträge lassen sich nicht einreihen", "session", s.ID)
			return
		}
		reason := dto.PlayQueueUpdateReasonQueue
		if r.Mode == dto.GroupQueueModeQueueNext {
			reason = dto.PlayQueueUpdateReasonQueueNext
		}
		g.sendQueue(s, allGroup, reason)
	case dto.SetRepeatModeRequestDto:
		g.queue.setRepeat(r.Mode)
		g.sendQueue(s, allGroup, dto.PlayQueueUpdateReasonRepeatMode)
	case dto.SetShuffleModeRequestDto:
		g.queue.setShuffle(r.Mode)
		g.sendQueue(s, allGroup, dto.PlayQueueUpdateReasonShuffleMode)
	case dto.PingRequestDto:
		g.setPing(s, r.Ping)
	case dto.IgnoreWaitRequestDto:
		g.setIgnoreWait(s, r.IgnoreWait)
	default:
		g.log.Warn("SyncPlay: Anfrage passt nicht zum Zustand", "request", action(req), "state", current)
	}
}

// wait wechselt ins Warten und lässt die Anfrage dort bearbeiten.
func (g *group) wait(s Session, req any, prev dto.GroupStateType) {
	w := &waiting{}
	g.setState(w)
	w.handle(g, s, req, prev)
}

func (g *group) toIdle(s Session, prev dto.GroupStateType) {
	g.setState(idle{})
	idle{}.handle(g, s, stop{}, prev)
}

func (g *group) toPlaying(s Session, req any, prev dto.GroupStateType, ignoreBuffering bool) {
	p := playing{ignoreBuffering: ignoreBuffering}
	g.setState(p)
	p.handle(g, s, req, prev)
}

func (g *group) toPaused(s Session, req any, prev dto.GroupStateType) {
	g.setState(paused{})
	paused{}.handle(g, s, req, prev)
}

// idle: Es läuft nichts.
type idle struct{}

func (idle) kind() dto.GroupStateType { return dto.GroupStateTypeIdle }

func (i idle) joined(g *group, s Session, _ dto.GroupStateType) { i.sendStop(g, s, i.kind()) }

func (idle) leaving(*group, Session, dto.GroupStateType) {}

func (i idle) handle(g *group, s Session, req any, prev dto.GroupStateType) {
	switch req.(type) {
	case dto.PlayRequestDto, unpause, dto.NextItemRequestDto, dto.PreviousItemRequestDto:
		g.wait(s, req, i.kind())
	case pause, stop, dto.SeekRequestDto, dto.BufferRequestDto, dto.ReadyRequestDto:
		i.sendStop(g, s, prev)
	default:
		g.handleCommon(s, req, i.kind())
	}
}

func (i idle) sendStop(g *group, s Session, prev dto.GroupStateType) {
	to := allGroup
	if prev == i.kind() {
		to = currentSession
	}
	g.sendCommand(s, to, dto.SendCommandTypeStop)
}

// playing: Die Wiedergabe läuft (oder beginnt bei lastActivity).
type playing struct {
	ignoreBuffering bool // der Start wurde erzwungen, wer noch lädt, hält die Gruppe nicht wieder an
}

func (playing) kind() dto.GroupStateType { return dto.GroupStateTypePlaying }

// joined lässt die anderen weiterschauen (das Original hält alle an, bis der Neue geladen hat): Er lädt für sich, meldet sich bereit und bekommt
// darauf den laufenden Stand, wie jede Sitzung, die aus dem Tritt ist.
func (playing) joined(g *group, s Session, _ dto.GroupStateType) {
	g.sendQueue(s, currentSession, dto.PlayQueueUpdateReasonNewPlaylist)
}

func (playing) leaving(*group, Session, dto.GroupStateType) {}

func (p playing) handle(g *group, s Session, req any, prev dto.GroupStateType) {
	switch req.(type) {
	case dto.PlayRequestDto, dto.SeekRequestDto, dto.NextItemRequestDto, dto.PreviousItemRequestDto:
		g.wait(s, req, p.kind())
	case dto.BufferRequestDto:
		if !p.ignoreBuffering {
			g.wait(s, req, p.kind())
		}
	case unpause:
		if prev == p.kind() {
			// Client ist aus dem Tritt: aktuellen Stand schicken.
			g.sendCommand(s, currentSession, dto.SendCommandTypeUnpause)
			return
		}
		// Der Start liegt so weit in der Zukunft, dass der Befehl alle vorher erreicht.
		g.lastActivity = dto.At(dto.Now().Add(dto.FromTicks(g.startDelay())))
		g.sendCommand(s, allGroup, dto.SendCommandTypeUnpause)
		g.sendState(s, p.kind(), req)
	case pause:
		g.toPaused(s, req, p.kind())
	case stop:
		g.toIdle(s, p.kind())
	case dto.ReadyRequestDto:
		switch prev {
		case p.kind():
			g.sendCommand(s, currentSession, dto.SendCommandTypeUnpause)
		case dto.GroupStateTypeWaiting:
			g.sendState(s, p.kind(), req)
		}
	default:
		g.handleCommon(s, req, p.kind())
	}
}

// waitForJoined hält die Gruppe an, bis die neue Sitzung geladen hat.
func (g *group) waitForJoined(s Session, prev dto.GroupStateType) {
	w := &waiting{}
	g.setState(w)
	w.joined(g, s, prev)
}

// paused: Es ist etwas geladen, steht aber.
type paused struct{}

func (paused) kind() dto.GroupStateType { return dto.GroupStateTypePaused }

func (p paused) joined(g *group, s Session, _ dto.GroupStateType) { g.waitForJoined(s, p.kind()) }

func (paused) leaving(*group, Session, dto.GroupStateType) {}

func (p paused) handle(g *group, s Session, req any, prev dto.GroupStateType) {
	switch req.(type) {
	case dto.PlayRequestDto, dto.SeekRequestDto, dto.BufferRequestDto, dto.NextItemRequestDto, dto.PreviousItemRequestDto:
		g.wait(s, req, p.kind())
	case unpause:
		g.toPlaying(s, req, p.kind(), false)
	case pause:
		if prev == p.kind() {
			g.sendCommand(s, currentSession, dto.SendCommandTypePause)
			return
		}
		g.hold()
		g.sendCommand(s, allGroup, dto.SendCommandTypePause)
		g.sendState(s, p.kind(), req)
	case stop:
		g.toIdle(s, p.kind())
	case dto.ReadyRequestDto:
		switch prev {
		case p.kind():
			g.sendCommand(s, currentSession, dto.SendCommandTypePause)
		case dto.GroupStateTypeWaiting:
			g.sendCommand(s, allGroup, dto.SendCommandTypePause)
			g.sendState(s, p.kind(), req)
		}
	default:
		g.handleCommon(s, req, p.kind())
	}
}

// waiting: Es geht weiter, sobald alle Sitzungen bereit sind (geladen bzw. nachgepuffert haben).
type waiting struct {
	resume  bool               // danach abspielen (sonst Pause)
	initial dto.GroupStateType // Zustand vor dem Warten
	jumped  bool               // die Gruppenposition ist während des Wartens gesprungen
}

func (*waiting) kind() dto.GroupStateType { return dto.GroupStateTypeWaiting }

func (w *waiting) first(prev dto.GroupStateType) {
	if w.initial == "" {
		w.initial = prev
	}
}

func (w *waiting) joined(g *group, s Session, prev dto.GroupStateType) {
	w.first(prev)
	if prev == dto.GroupStateTypePlaying {
		w.resume = true
		g.hold()
	}
	g.sendQueue(s, currentSession, dto.PlayQueueUpdateReasonNewPlaylist)
	g.setBuffering(s, true)
	g.sendCommand(s, allReady, dto.SendCommandTypePause)
}

func (w *waiting) leaving(g *group, s Session, prev dto.GroupStateType) {
	w.first(prev)
	g.setBuffering(s, false)
	w.finish(g, s)
}

// finish beendet das Warten, wenn niemand mehr fehlt.
func (w *waiting) finish(g *group, s Session) {
	switch {
	case g.buffering():
	case w.resume:
		g.toPlaying(s, unpause{}, w.kind(), false)
	default:
		g.setState(paused{})
	}
}

func (w *waiting) handle(g *group, s Session, req any, prev dto.GroupStateType) {
	w.first(prev)
	switch r := req.(type) {
	case dto.PlayRequestDto:
		w.resume = true
		w.itemChanged(g, s, prev, g.setQueue(r.PlayingQueue, r.PlayingItemPosition, r.StartPositionTicks), dto.PlayQueueUpdateReasonNewPlaylist)
	case dto.SetPlaylistItemRequestDto:
		w.resume = true
		w.itemChanged(g, s, prev, g.setPlayingItem(r.PlaylistItemId), dto.PlayQueueUpdateReasonSetCurrentItem)
	case dto.NextItemRequestDto:
		w.resume = true
		if r.PlaylistItemId == g.queue.playing().PlaylistItemId { // sonst hat schon jemand anderes weitergeschaltet
			w.itemChanged(g, s, prev, g.nextItem(), dto.PlayQueueUpdateReasonNextItem)
		}
	case dto.PreviousItemRequestDto:
		w.resume = true
		if r.PlaylistItemId == g.queue.playing().PlaylistItemId {
			w.itemChanged(g, s, prev, g.previousItem(), dto.PlayQueueUpdateReasonPreviousItem)
		}
	case unpause:
		w.unpause(g, s, prev)
	case pause:
		w.resume = false
		g.sendState(s, w.kind(), req)
	case stop:
		g.toIdle(s, w.kind())
	case dto.SeekRequestDto:
		switch prev {
		case dto.GroupStateTypePlaying:
			w.resume = true
		case dto.GroupStateTypePaused:
			w.resume = false
		}
		g.position, g.lastActivity = g.sanitize(r.PositionTicks), dto.Now()
		w.jumped = true
		g.sendCommand(s, allGroup, dto.SendCommandTypeSeek)
		g.setAllBuffering(true)
		g.sendState(s, w.kind(), req)
	case dto.BufferRequestDto:
		w.buffer(g, s, r, prev)
	case dto.ReadyRequestDto:
		w.ready(g, s, r)
	case dto.IgnoreWaitRequestDto:
		g.setIgnoreWait(s, r.IgnoreWait)
		w.finish(g, s)
	default:
		g.handleCommon(s, req, w.kind())
	}
}

// itemChanged verteilt den neuen Eintrag und wartet auf alle; ging der Wechsel nicht, gilt wieder der alte Zustand.
func (w *waiting) itemChanged(g *group, s Session, prev dto.GroupStateType, ok bool, reason dto.PlayQueueUpdateReason) {
	w.jumped = ok
	if ok {
		g.sendQueue(s, allGroup, reason)
		g.setAllBuffering(true)
		return
	}
	g.log.Debug("SyncPlay: Eintrag lässt sich nicht wechseln", "session", s.ID, "reason", reason)
	switch prev {
	case dto.GroupStateTypePlaying:
		g.setState(playing{})
	case dto.GroupStateTypePaused:
		g.setState(paused{})
	default:
		g.setState(idle{})
	}
}

func (w *waiting) unpause(g *group, s Session, prev dto.GroupStateType) {
	switch {
	case prev == dto.GroupStateTypeIdle:
		w.resume = true
		g.restartItem()
		w.jumped = true
		g.sendQueue(s, allGroup, dto.PlayQueueUpdateReasonNewPlaylist)
		g.setAllBuffering(true)
	case w.resume:
		// Zweites „Abspielen“ während des Wartens: sofort los, ohne die, die noch laden.
		g.setAllBuffering(false)
		g.toPlaying(s, unpause{}, w.kind(), true)
	default:
		w.resume = true
		g.sendState(s, w.kind(), unpause{})
	}
}

// otherItem bringt eine Sitzung, die einen anderen Eintrag spielt, auf den Stand der Gruppe.
func (w *waiting) otherItem(g *group, s Session, playlistItemID dto.ID) bool {
	if playlistItemID == g.queue.playing().PlaylistItemId {
		return false
	}
	g.sendQueue(s, currentSession, dto.PlayQueueUpdateReasonSetCurrentItem)
	g.setBuffering(s, true)
	return true
}

func (w *waiting) buffer(g *group, s Session, r dto.BufferRequestDto, prev dto.GroupStateType) {
	if w.otherItem(g, s, r.PlaylistItemId) {
		return
	}
	g.setBuffering(s, true)
	switch prev {
	case dto.GroupStateTypePlaying:
		w.resume = true
		g.hold()
		g.sendCommand(s, allReady, dto.SendCommandTypePause)
	case dto.GroupStateTypePaused:
		w.resume = false
		g.sendCommand(s, currentSession, dto.SendCommandTypePause)
	case dto.GroupStateTypeWaiting:
		if !w.resume {
			g.sendCommand(s, currentSession, dto.SendCommandTypePause)
		}
	}
	g.sendState(s, w.kind(), r)
}

func (w *waiting) ready(g *group, s Session, r dto.ReadyRequestDto) {
	if w.otherItem(g, s, r.PlaylistItemId) {
		return
	}
	// Läuft der Client schon, ist er seit seiner Meldung weiter – außer seine Uhr stimmt erkennbar nicht.
	now := dto.Now()
	elapsed := dto.Ticks(now.Sub(r.When.Time))
	if tooFar(elapsed, timeSyncOffset) {
		g.log.Warn("SyncPlay: Uhr der Sitzung ist nicht abgeglichen", "session", s.ID)
		elapsed = 0
	}
	if !r.IsPlaying {
		elapsed = 0
	}
	position := g.sanitize(r.PositionTicks)

	if !w.resume {
		if tooFar(g.position-position, maxPlaybackOffset) {
			w.correct(g, s, r)
			return
		}
		g.setBuffering(s, false)
		if g.buffering() {
			return
		}
		switch w.initial {
		case dto.GroupStateTypePlaying: // während des Wartens wurde Pause gedrückt
			g.toPaused(s, pause{}, w.kind())
		case dto.GroupStateTypePaused:
			g.toPaused(s, r, w.kind())
		default:
			g.setState(paused{})
		}
		return
	}

	// Nach einem Sprung kennt die Sitzung die neue Position womöglich noch nicht. Ohne Sprung holt sie nach dem
	// Puffern auf und darf deutlich zurückliegen.
	delay, limit := g.position-(position+elapsed), maxPlaybackOffset
	if r.IsPlaying && !w.jumped {
		limit = maxCatchUpOffset
	}
	if tooFar(delay, limit) {
		w.correct(g, s, r)
		return
	}
	g.setBuffering(s, false)
	if g.buffering() {
		// Andere laden noch: Diese Sitzung hält an, sobald sie die Gruppenposition erreicht.
		c := g.newCommand(dto.SendCommandTypePause)
		c.When = dto.At(now.Add(dto.FromTicks(delay)))
		g.broadcast(s, currentSession, c)
		return
	}
	// Alle bereit: Die anderen starten, wenn die zuletzt puffernde Sitzung sie einholt, frühestens aber nach startDelay.
	to := allGroup
	if delay <= g.highestPing()*2*dto.TicksPerMillisecond {
		delay = g.startDelay()
	} else if r.IsPlaying {
		to = allExceptCurrent
	}
	g.lastActivity = dto.At(now.Add(dto.FromTicks(delay)))
	g.sendCommand(s, to, dto.SendCommandTypeUnpause)
	g.toPlaying(s, r, w.kind(), false)
}

// correct schickt eine Sitzung, die an der falschen Stelle ist, an die der Gruppe; so lange gilt sie als nicht bereit.
func (w *waiting) correct(g *group, s Session, r dto.ReadyRequestDto) {
	g.log.Debug("SyncPlay: Sitzung ist an der falschen Stelle", "session", s.ID)
	g.setBuffering(s, true)
	g.sendCommand(s, currentSession, dto.SendCommandTypeSeek)
	g.sendState(s, w.kind(), r)
}

func tooFar(ticks, limit int64) bool { return ticks > limit || ticks < -limit }
