package syncplay

import (
	"log/slog"
	"slices"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	defaultPing = int64(500) // ms, gilt bis zur ersten Meldung und ist zugleich der kleinste Vorlauf beim Start
	maxPing     = int64(10_000)

	timeSyncOffset    = 2000 * dto.TicksPerMillisecond   // größte glaubhafte Abweichung der Client-Uhr
	maxPlaybackOffset = 500 * dto.TicksPerMillisecond    // größte Abweichung von der Gruppenposition
	maxCatchUpOffset  = 60_000 * dto.TicksPerMillisecond // dasselbe für Sitzungen, die nach dem Puffern aufholen

	defaultWaitTimeout = 30 * time.Second
)

// audience legt fest, wer eine Nachricht bekommt (SyncPlayBroadcastType).
type audience int

const (
	allGroup audience = iota
	currentSession
	allExceptCurrent
	allReady // alle, die nicht puffern
)

type member struct {
	Session
	ping       int64
	buffering  bool
	ignoreWait bool
	away       *time.Timer // läuft, solange die Verbindung fehlt; danach verlässt die Sitzung die Gruppe
}

// back meldet, ob die Sitzung gefehlt hat, und beendet die Frist.
func (m *member) back() bool {
	if m.away == nil {
		return false
	}
	m.away.Stop()
	m.away = nil
	return true
}

// group entspricht Group. Alle Methoden außer waitExpired setzen voraus, dass mu gehalten wird.
type group struct {
	mu   sync.Mutex
	id   dto.ID
	name string
	deps *Deps
	send func(sessionID string, kind dto.SessionMessageType, data any) // blockiert nicht
	log  *slog.Logger

	state        state
	members      []*member
	queue        playQueue
	runTime      int64 // Ticks
	position     int64 // Ticks zum Zeitpunkt lastActivity
	lastActivity dto.Time

	waitTimeout time.Duration
	deadline    time.Time // bis dahin wird auf alle gewartet; leer = es wird nicht gewartet
	timer       *time.Timer
}

func (g *group) member(sessionID string) *member {
	for _, m := range g.members {
		if m.ID == sessionID {
			return m
		}
	}
	return nil
}

func (g *group) addMember(s Session) {
	if g.member(s.ID) == nil {
		g.members = append(g.members, &member{Session: s, ping: defaultPing})
	}
}

// still meldet, ob genau dieser Teilnehmer noch fehlt (und nicht wiederkam oder neu beitrat).
func (g *group) still(m *member) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return m.away != nil && slices.Contains(g.members, m)
}

func (g *group) removeMember(sessionID string) {
	if m := g.member(sessionID); m != nil {
		m.back()
	}
	g.members = slices.DeleteFunc(g.members, func(m *member) bool { return m.ID == sessionID })
	g.updateDeadline(false)
}

func (g *group) canAccess(userID dto.ID, items []dto.ID) bool {
	return len(items) == 0 || g.deps.CanAccess(userID, items)
}

func (g *group) allCanAccess(items []dto.ID) bool {
	return !slices.ContainsFunc(g.members, func(m *member) bool { return !g.canAccess(m.UserID, items) })
}

func (g *group) info() dto.GroupInfoDto {
	var names dto.List[string]
	for _, m := range g.members {
		if !slices.Contains(names, m.UserName) {
			names = append(names, m.UserName)
		}
	}
	return dto.GroupInfoDto{GroupId: g.id, GroupName: g.name, State: g.state.kind(), Participants: names, LastUpdatedAt: dto.Now()}
}

// create nimmt die erste Sitzung auf und übernimmt, was sie gerade abspielt.
func (g *group) create(s Session, name string, now *NowPlaying) {
	g.name = name
	g.addMember(s)
	g.restartItem()
	if now != nil {
		g.queue = newPlayQueue()
		g.queue.set(now.Queue)
		g.queue.setPlayingByItem(now.ItemID)
		g.runTime, g.position = now.RunTimeTicks, now.PositionTicks
		g.setState(&waiting{resume: !now.Paused})
	}
	g.broadcast(s, currentSession, dto.SyncPlayGroupJoinedUpdate{Type: dto.GroupUpdateTypeGroupJoined, GroupId: g.id, Data: g.info()})
	g.state.joined(g, s, g.state.kind())
	g.log.Info("SyncPlay-Gruppe angelegt", "session", s.ID)
}

func (g *group) join(s Session) {
	g.addMember(s)
	g.broadcast(s, currentSession, dto.SyncPlayGroupJoinedUpdate{Type: dto.GroupUpdateTypeGroupJoined, GroupId: g.id, Data: g.info()})
	g.broadcast(s, allExceptCurrent, dto.SyncPlayUserJoinedUpdate{Type: dto.GroupUpdateTypeUserJoined, GroupId: g.id, Data: s.UserName})
	g.state.joined(g, s, g.state.kind())
	g.log.Info("SyncPlay-Gruppe beigetreten", "session", s.ID)
}

// restore bringt eine Sitzung, die schon dabei ist, auf den Stand der Gruppe, ohne die anderen anzuhalten. Ein Client, der noch spielt, braucht nur
// den Befehl; einer, der neu geladen hat, fängt mit der Warteschlange von vorn an und meldet sich bereit.
func (g *group) restore(m *member) {
	s := m.Session
	g.broadcast(s, currentSession, dto.SyncPlayGroupJoinedUpdate{Type: dto.GroupUpdateTypeGroupJoined, GroupId: g.id, Data: g.info()})
	if g.queue.isPlaying() {
		g.sendQueue(s, currentSession, dto.PlayQueueUpdateReasonNewPlaylist)
	}
	kind := dto.SendCommandTypePause
	switch g.state.kind() {
	case dto.GroupStateTypeIdle:
		kind = dto.SendCommandTypeStop
	case dto.GroupStateTypePlaying:
		kind = dto.SendCommandTypeUnpause
	}
	g.sendCommand(s, currentSession, kind)
	g.log.Info("SyncPlay: Sitzung ist wieder da", "session", s.ID)
}

func (g *group) detail(sessionID string) Detail {
	d := Detail{ID: g.id, Name: g.name, State: g.state.kind(), ItemID: g.queue.playing().ItemId, PositionTicks: g.position}
	if d.State == dto.GroupStateTypePlaying {
		d.PositionTicks = g.sanitize(g.position + g.elapsed(dto.Now()))
	}
	for _, m := range g.members {
		x := Member{UserID: m.UserID, Name: m.UserName, State: MemberReady, Ping: m.ping}
		switch {
		case m.away != nil:
			x.State = MemberAway
		case m.ignoreWait:
			x.State = MemberAbsent
		case m.buffering && d.State == dto.GroupStateTypeWaiting:
			x.State = MemberLoading
		}
		d.Members, d.Own = append(d.Members, x), d.Own || m.ID == sessionID
	}
	return d
}

func (g *group) leave(s Session) {
	g.state.leaving(g, s, g.state.kind())
	g.removeMember(s.ID)
	g.send(s.ID, dto.SessionMessageTypeSyncPlayGroupUpdate, dto.SyncPlayGroupLeftUpdate{Type: dto.GroupUpdateTypeGroupLeft, GroupId: g.id, Data: g.id.Dashed()})
	g.broadcast(s, allExceptCurrent, dto.SyncPlayUserLeftUpdate{Type: dto.GroupUpdateTypeUserLeft, GroupId: g.id, Data: s.UserName})
	g.log.Info("SyncPlay-Gruppe verlassen", "session", s.ID)
}

func (g *group) handle(s Session, req any) {
	g.log.Debug("SyncPlay-Anfrage", "session", s.ID, "request", action(req), "state", g.state.kind())
	g.state.handle(g, s, req, g.state.kind())
}

// setState wechselt den Zustand; eine Wartefrist gibt es nur im Zustand Waiting.
func (g *group) setState(st state) {
	g.log.Debug("SyncPlay-Zustand", "from", g.state.kind(), "to", st.kind())
	g.state = st
	if st.kind() != dto.GroupStateTypeWaiting {
		g.clearDeadline()
	}
}

// Versand

func (g *group) broadcast(from Session, to audience, data any) {
	kind := dto.SessionMessageTypeSyncPlayGroupUpdate
	if _, ok := data.(dto.SendCommand); ok {
		kind = dto.SessionMessageTypeSyncPlayCommand
	}
	if to == currentSession {
		g.send(from.ID, kind, data)
		return
	}
	for _, m := range g.members {
		if to == allGroup || to == allExceptCurrent && m.ID != from.ID || to == allReady && !m.buffering {
			g.send(m.ID, kind, data)
		}
	}
}

func (g *group) newCommand(kind dto.SendCommandType) dto.SendCommand {
	return dto.SendCommand{
		GroupId: g.id, PlaylistItemId: g.queue.playing().PlaylistItemId, When: g.lastActivity,
		Command: kind, PositionTicks: dto.P(g.position), EmittedAt: dto.Now(),
	}
}

func (g *group) sendCommand(from Session, to audience, kind dto.SendCommandType) {
	g.broadcast(from, to, g.newCommand(kind))
}

func (g *group) sendQueue(from Session, to audience, reason dto.PlayQueueUpdateReason) {
	g.broadcast(from, to, dto.SyncPlayPlayQueueUpdate{Type: dto.GroupUpdateTypePlayQueue, GroupId: g.id, Data: g.queueUpdate(reason)})
}

func (g *group) sendState(from Session, st dto.GroupStateType, req any) {
	g.broadcast(from, allGroup, dto.SyncPlayStateUpdate{
		Type: dto.GroupUpdateTypeStateUpdate, GroupId: g.id, Data: dto.GroupStateUpdate{State: st, Reason: action(req)},
	})
}

func (g *group) queueUpdate(reason dto.PlayQueueUpdateReason) dto.PlayQueueUpdate {
	isPlaying := g.state.kind() == dto.GroupStateTypePlaying
	position := g.position
	if isPlaying {
		position += g.elapsed(dto.Now())
	}
	return dto.PlayQueueUpdate{
		Reason: reason, LastUpdate: g.queue.lastChange, Playlist: slices.Clone(*g.queue.list()), PlayingItemIndex: g.queue.index,
		StartPositionTicks: position, IsPlaying: isPlaying, ShuffleMode: g.queue.shuffle, RepeatMode: g.queue.repeat,
	}
}

// Position

// elapsed liefert die Ticks seit lastActivity. Beim Start liegt lastActivity wegen der Laufzeit der Nachrichten
// in der Zukunft; bis dahin steht die Wiedergabe noch.
func (g *group) elapsed(now dto.Time) int64 { return max(dto.Ticks(now.Sub(g.lastActivity.Time)), 0) }

// hold hält die Gruppe an der Stelle fest, an der sie jetzt ist.
func (g *group) hold() {
	now := dto.Now()
	g.position += g.elapsed(now)
	g.lastActivity = now
}

func (g *group) restartItem() {
	g.position = 0
	g.lastActivity = dto.Now()
}

func (g *group) sanitize(ticks int64) int64 { return min(max(ticks, 0), g.runTime) }

// loadRunTime liest die Laufzeit des laufenden Eintrags; unbekannt = 0.
func (g *group) loadRunTime() {
	g.runTime = 0
	if id := g.queue.playing().ItemId; !id.IsEmpty() {
		if t, ok := g.deps.RunTimeTicks(id); ok {
			g.runTime = max(t, 0)
		}
	}
}

func (g *group) setPing(s Session, ping int64) {
	if m := g.member(s.ID); m != nil {
		m.ping = min(max(ping, 0), maxPing)
	}
}

func (g *group) highestPing() int64 {
	if len(g.members) == 0 {
		return defaultPing
	}
	var ping int64
	for _, m := range g.members {
		ping = max(ping, m.ping)
	}
	return ping
}

// startDelay ist der Vorlauf (Ticks), mit dem alle den Startbefehl rechtzeitig bekommen.
func (g *group) startDelay() int64 {
	return max(g.highestPing()*2, defaultPing) * dto.TicksPerMillisecond
}

// Puffern und Warten

func (g *group) buffering() bool {
	return slices.ContainsFunc(g.members, func(m *member) bool { return m.buffering && !m.ignoreWait && m.away == nil })
}

func (g *group) setBuffering(s Session, buffering bool) {
	if m := g.member(s.ID); m != nil {
		m.buffering = buffering
	}
	g.updateDeadline(false)
}

func (g *group) setAllBuffering(buffering bool) {
	for _, m := range g.members {
		m.buffering = buffering
	}
	g.updateDeadline(buffering)
}

func (g *group) setIgnoreWait(s Session, ignore bool) {
	if m := g.member(s.ID); m != nil {
		m.ignoreWait = ignore
	}
	g.updateDeadline(false)
}

// updateDeadline startet die Frist, sobald auf jemanden gewartet wird. Eine laufende Frist gilt für das ganze Warten:
// wer beim Laden immer wieder „puffert“ meldet, verlängert sie nicht.
func (g *group) updateDeadline(restart bool) {
	if g.state.kind() != dto.GroupStateTypeWaiting || !g.buffering() {
		g.clearDeadline()
		return
	}
	if g.deadline.IsZero() || restart {
		g.clearDeadline()
		g.deadline = time.Now().Add(g.waitTimeout)
		g.timer = time.AfterFunc(g.waitTimeout, g.waitExpired)
	}
}

func (g *group) clearDeadline() {
	g.deadline = time.Time{}
	if g.timer != nil {
		g.timer.Stop()
	}
}

// waitExpired läuft im Zeitgeber: Wer bis zur Frist nicht bereit war, hält die Gruppe nicht länger auf.
func (g *group) waitExpired() {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer rescue.Log(g.log, "Warten von SyncPlay")
	if g.deadline.IsZero() || time.Now().Before(g.deadline) {
		return // inzwischen aufgehoben oder neu gesetzt
	}
	g.clearDeadline()
	w, ok := g.state.(*waiting)
	if !ok {
		return
	}
	var late []string
	var s Session // handelt stellvertretend; die Nachrichten gehen ohnehin an alle
	for _, m := range g.members {
		if m.buffering && !m.ignoreWait && m.away == nil {
			if late = append(late, m.ID); len(late) == 1 {
				s = m.Session
			}
		}
	}
	if len(late) == 0 {
		return
	}
	g.log.Warn("SyncPlay: Sitzungen wurden nicht rechtzeitig bereit, es geht ohne sie weiter", "sessions", late)
	if w.resume {
		w.handle(g, s, unpause{}, dto.GroupStateTypeWaiting)
		return
	}
	// Während des Wartens standen alle, die Position bleibt also, wo sie war.
	g.setAllBuffering(false)
	g.setState(paused{})
	g.sendCommand(s, allGroup, dto.SendCommandTypePause)
	g.sendState(s, dto.GroupStateTypePaused, pause{})
}

// Warteschlange

func (g *group) setQueue(items []dto.ID, playing int, start int64) bool {
	if playing < 0 || playing >= len(items) || !g.allCanAccess(items) {
		return false
	}
	g.queue = newPlayQueue()
	g.queue.set(items)
	g.queue.setPlayingByIndex(playing)
	g.loadRunTime()
	g.position = start
	g.lastActivity = dto.Now()
	return true
}

func (g *group) addToQueue(items []dto.ID, mode dto.GroupQueueMode) bool {
	if len(items) == 0 || !g.allCanAccess(items) {
		return false
	}
	if mode == dto.GroupQueueModeQueueNext {
		g.queue.addNext(items)
	} else {
		g.queue.add(items)
	}
	return true
}

func (g *group) setPlayingItem(playlistItemID dto.ID) bool {
	found := g.queue.setPlaying(playlistItemID)
	g.loadRunTime()
	g.restartItem()
	return found
}

func (g *group) clearQueue(clearPlaying bool) {
	g.queue.clear(clearPlaying)
	if clearPlaying {
		g.restartItem()
	}
}

func (g *group) removeFromQueue(playlistItemIDs []dto.ID) bool {
	removed := g.queue.remove(playlistItemIDs)
	if removed {
		g.loadRunTime()
		g.restartItem()
	}
	return removed
}

func (g *group) nextItem() bool     { return g.afterStep(g.queue.next()) }
func (g *group) previousItem() bool { return g.afterStep(g.queue.previous()) }

func (g *group) afterStep(moved bool) bool {
	if moved {
		g.loadRunTime()
		g.restartItem()
	}
	return moved
}
