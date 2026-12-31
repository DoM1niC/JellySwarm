// Package syncplay lässt mehrere Sitzungen gemeinsam abspielen (Port von Emby.Server.Implementations/SyncPlay und
// MediaBrowser.Controller/SyncPlay). Der Server führt nur den Stand der Gruppe und meldet Änderungen; angeglichen wird
// die Wiedergabe in den Clients anhand der Serverzeit (UtcTime).
package syncplay

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// Session ist die Sitzung, von der eine Anfrage kommt.
type Session struct {
	ID       string
	UserID   dto.ID
	UserName string
}

// NowPlaying ist, was eine Sitzung beim Anlegen einer Gruppe schon abspielt; die Gruppe übernimmt es.
type NowPlaying struct {
	ItemID        dto.ID
	RunTimeTicks  int64
	PositionTicks int64
	Paused        bool
	Queue         []dto.ID // Item-IDs der Warteschlange der Sitzung
}

// Deps ist, was SyncPlay vom übrigen Server braucht. RunTimeTicks und CanAccess laufen unter der Sperre einer Gruppe und
// dürfen nicht in den Manager zurückrufen (IsUserActive und Allowed ausgenommen).
type Deps struct {
	// Send stellt einer Sitzung eine Nachricht zu; unbekannte Sitzungen übergeht es. Es läuft außerhalb aller Sperren, je Sitzung
	// nacheinander, und muss ctx beachten. data ist ein dto.SendCommand oder eines der dto.SyncPlay…Update und darf nicht
	// verändert werden: Alle Empfänger bekommen denselben Wert.
	Send func(ctx context.Context, sessionID string, messageType dto.SessionMessageType, data any)
	// RunTimeTicks liefert die Laufzeit eines Eintrags; false, wenn sie oder der Eintrag unbekannt ist.
	RunTimeTicks func(itemID dto.ID) (int64, bool)
	// CanAccess meldet, ob es alle Einträge gibt und der Benutzer alle sehen darf.
	CanAccess func(userID dto.ID, items []dto.ID) bool

	NowPlaying func(sessionID string) (NowPlaying, bool) // darf fehlen: neue Gruppen beginnen dann immer leer
	// Connected meldet, ob die Sitzung gerade eine Dauerverbindung hat, ohne die sie keine Befehle bekommt. Darf fehlen: gilt dann als ja.
	Connected func(sessionID string) bool
	Log       *slog.Logger // darf fehlen
}

// ErrGroupName: Der Name einer neuen Gruppe ist zu lang (im Original Antwort 400).
var ErrGroupName = errors.New("Gruppenname darf höchstens 200 Zeichen lang sein")

const (
	maxGroupName = 200
	// So lange bleibt der Platz einer Sitzung frei, deren Verbindung abgerissen ist; das Original wirft sie sofort hinaus.
	defaultGrace = 30 * time.Second
)

// Manager verwaltet alle Gruppen. Alle Methoden dürfen gleichzeitig aufgerufen werden und warten nie auf den Versand.
//
// Sperren werden in dieser Reihenfolge genommen: membership, group.mu, mu.
type Manager struct {
	deps        Deps
	out         *outbox
	stop        context.CancelFunc
	waitTimeout time.Duration
	grace       time.Duration

	membership sync.Mutex // serialisiert Anlegen, Beitreten und Verlassen

	mu       sync.RWMutex // nur für die beiden Felder darunter, nie über Aufrufe hinweg gehalten
	groups   []*group     // in der Reihenfolge des Anlegens
	sessions map[string]seat
}

type seat struct {
	group  *group
	userID dto.ID
}

// New erzeugt den Manager; Close beendet ihn.
func New(deps Deps) *Manager {
	deps.Log = cmp.Or(deps.Log, slog.Default())
	ctx, stop := context.WithCancel(context.Background())
	return &Manager{
		deps:        deps,
		out:         &outbox{ctx: ctx, send: deps.Send, log: deps.Log, queues: map[string][]message{}},
		stop:        stop,
		waitTimeout: defaultWaitTimeout,
		grace:       defaultGrace,
		sessions:    map[string]seat{},
	}
}

// Close bricht den Versand ab und hält die Zeitgeber an.
func (m *Manager) Close() {
	m.stop()
	m.membership.Lock()
	defer m.membership.Unlock()
	for _, g := range m.allGroups() {
		g.mu.Lock()
		g.clearDeadline()
		for _, x := range g.members {
			x.back()
		}
		g.mu.Unlock()
	}
}

func (m *Manager) allGroups() []*group {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.groups)
}

func (m *Manager) groupOf(sessionID string) *group {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessions[sessionID].group
}

func (m *Manager) newGroup() *group {
	id := dto.NewID()
	return &group{
		id: id, deps: &m.deps, send: m.out.put, log: m.deps.Log.With("group", id.Dashed()),
		state: idle{}, queue: newPlayQueue(), waitTimeout: m.waitTimeout,
	}
}

func (m *Manager) update(sessionID string, data any) {
	m.out.put(sessionID, dto.SessionMessageTypeSyncPlayGroupUpdate, data)
}

func (m *Manager) notInGroup(s Session) {
	m.deps.Log.Warn("SyncPlay: Sitzung ist in keiner Gruppe", "session", s.ID)
	m.update(s.ID, dto.SyncPlayNotInGroupUpdate{Type: dto.GroupUpdateTypeNotInGroup})
}

// New legt eine Gruppe an und nimmt die Sitzung auf; eine bisherige Gruppe verlässt sie.
func (m *Manager) New(s Session, req dto.NewGroupRequestDto) (dto.GroupInfoDto, error) {
	if len(utf16.Encode([]rune(req.GroupName))) > maxGroupName {
		return dto.GroupInfoDto{}, ErrGroupName
	}
	var now *NowPlaying
	if m.deps.NowPlaying != nil {
		if n, ok := m.deps.NowPlaying(s.ID); ok {
			now = &n
		}
	}
	m.membership.Lock()
	defer m.membership.Unlock()
	m.leave(s)

	g := m.newGroup()
	g.mu.Lock()
	defer g.mu.Unlock()
	m.mu.Lock()
	m.groups = append(m.groups, g)
	m.sessions[s.ID] = seat{g, s.UserID}
	m.mu.Unlock()
	g.create(s, strings.TrimSpace(req.GroupName), now)
	m.missing(g, s.ID)
	return g.info(), nil
}

// Join nimmt die Sitzung in eine bestehende Gruppe auf. Ist sie schon darin, bekommt sie deren Stand noch einmal.
func (m *Manager) Join(s Session, req dto.JoinGroupRequestDto) {
	m.membership.Lock()
	defer m.membership.Unlock()
	groups := m.allGroups()
	i := slices.IndexFunc(groups, func(g *group) bool { return g.id == req.GroupId })
	if i < 0 {
		m.deps.Log.Warn("SyncPlay: Gruppe gibt es nicht", "session", s.ID, "group", req.GroupId.Dashed())
		m.update(s.ID, dto.SyncPlayGroupDoesNotExistUpdate{Type: dto.GroupUpdateTypeGroupDoesNotExist})
		return
	}
	g := groups[i]
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.canAccess(s.UserID, g.queue.itemIDs()) {
		g.log.Warn("SyncPlay: Benutzer darf nicht alles in der Warteschlange sehen", "session", s.ID)
		m.update(s.ID, dto.SyncPlayLibraryAccessDeniedUpdate{Type: dto.GroupUpdateTypeLibraryAccessDenied, GroupId: g.id})
		return
	}
	if x := g.member(s.ID); x != nil {
		x.back()
		g.restore(x)
	} else {
		m.leave(s) // sperrt eine zweite Gruppe; das geht, weil es nur unter membership vorkommt
		m.mu.Lock()
		m.sessions[s.ID] = seat{g, s.UserID}
		m.mu.Unlock()
		g.join(s)
	}
	m.missing(g, s.ID)
}

// Leave nimmt die Sitzung aus ihrer Gruppe; eine leere Gruppe verschwindet.
func (m *Manager) Leave(s Session) {
	m.membership.Lock()
	defer m.membership.Unlock()
	if !m.leave(s) {
		m.notInGroup(s)
	}
}

// leave setzt membership voraus und meldet, ob die Sitzung in einer Gruppe war.
func (m *Manager) leave(s Session) bool {
	g := m.groupOf(s.ID)
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	m.mu.Lock()
	delete(m.sessions, s.ID)
	m.mu.Unlock()
	g.leave(s)
	if len(g.members) == 0 {
		m.mu.Lock()
		m.groups = slices.DeleteFunc(m.groups, func(o *group) bool { return o == g })
		m.mu.Unlock()
		g.log.Info("SyncPlay-Gruppe ist leer und wird entfernt")
	}
	return true
}

// missing gibt einer Sitzung ohne Verbindung noch eine Weile Zeit; bis dahin wartet niemand auf sie. Setzt membership und g.mu voraus.
func (m *Manager) missing(g *group, sessionID string) {
	x := g.member(sessionID)
	if x == nil || x.away != nil || m.deps.Connected == nil || m.deps.Connected(sessionID) {
		return
	}
	x.away = time.AfterFunc(m.grace, func() {
		m.membership.Lock()
		defer m.membership.Unlock()
		defer rescue.Log(g.log, "Verlassen von SyncPlay")
		if g := m.groupOf(sessionID); g != nil && g.still(x) {
			g.log.Info("SyncPlay: Sitzung kam nicht zurück", "session", sessionID)
			m.leave(x.Session)
		}
	})
	g.state.leaving(g, x.Session, g.state.kind())
}

// SessionLost: Die Verbindung der Sitzung ist abgerissen, vielleicht nur kurz (Funkloch, neu geladene Seite).
func (m *Manager) SessionLost(sessionID string) {
	m.membership.Lock()
	defer m.membership.Unlock()
	if g := m.groupOf(sessionID); g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		m.missing(g, sessionID)
	}
}

// SessionBack: Die Sitzung hat wieder eine Verbindung. Fehlte sie in ihrer Gruppe, bekommt sie deren Stand; die anderen merken davon nichts.
func (m *Manager) SessionBack(sessionID string) {
	m.membership.Lock()
	defer m.membership.Unlock()
	if g := m.groupOf(sessionID); g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		if x := g.member(sessionID); x != nil && x.back() {
			g.restore(x)
		}
	}
}

// SessionEnded nimmt eine beendete Sitzung aus ihrer Gruppe.
func (m *Manager) SessionEnded(sessionID string) {
	m.membership.Lock()
	defer m.membership.Unlock()
	if s, _, ok := m.seated(sessionID); ok {
		m.leave(s)
	}
}

// seated liefert die Sitzung, wie sie der Gruppe beigetreten ist, und ob ihr Benutzer alles in der Warteschlange sehen darf.
func (m *Manager) seated(sessionID string) (s Session, access, ok bool) {
	g := m.groupOf(sessionID)
	if g == nil {
		return Session{}, false, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	member := g.member(sessionID)
	if member == nil {
		return Session{}, false, false
	}
	return member.Session, g.canAccess(member.UserID, g.queue.itemIDs()), true
}

// UserAccessChanged prüft nach geänderten Rechten, ob der Benutzer die laufende Warteschlange noch sehen darf. Wenn nicht,
// bekommen seine Sitzungen LibraryAccessDenied und verlassen die Gruppe.
func (m *Manager) UserAccessChanged(userID dto.ID) {
	m.membership.Lock()
	defer m.membership.Unlock()
	var ids []string
	m.mu.RLock()
	for id, seat := range m.sessions {
		if seat.userID == userID {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	for _, id := range ids {
		if s, access, ok := m.seated(id); ok && !access {
			m.update(id, dto.SyncPlayLibraryAccessDeniedUpdate{Type: dto.GroupUpdateTypeLibraryAccessDenied, GroupId: m.groupOf(id).id})
			m.leave(s)
		}
	}
}

// List liefert die Gruppen, deren Warteschlange der Benutzer ganz sehen darf.
func (m *Manager) List(s Session) dto.List[dto.GroupInfoDto] {
	var l dto.List[dto.GroupInfoDto]
	for _, g := range m.allGroups() {
		if info, ok := m.visible(g, s.UserID); ok {
			l = append(l, info)
		}
	}
	return l
}

// Zustand eines Teilnehmers in Details.
const (
	MemberReady   = "ready"
	MemberLoading = "loading" // auf ihn wird gewartet
	MemberAway    = "away"    // Verbindung abgerissen
	MemberAbsent  = "absent"  // schaut gerade nicht mit
)

type Member struct {
	UserID dto.ID
	Name   string
	State  string
	Ping   int64 // ms
}

// Detail ist, was die Gruppenliste des Originals nicht verrät.
type Detail struct {
	ID            dto.ID
	Name          string
	State         dto.GroupStateType
	ItemID        dto.ID // leer, wenn nichts geladen ist
	PositionTicks int64
	Members       []Member
	Own           bool // die fragende Sitzung ist dabei
}

// Details liefert dieselben Gruppen wie List samt Titel und Stand der Teilnehmer.
func (m *Manager) Details(s Session) (l []Detail) {
	for _, g := range m.allGroups() {
		if _, ok := m.visible(g, s.UserID); ok {
			g.mu.Lock()
			l = append(l, g.detail(s.ID))
			g.mu.Unlock()
		}
	}
	return l
}

// Get liefert eine Gruppe; false, wenn es sie nicht gibt oder der Benutzer sie nicht sehen darf.
func (m *Manager) Get(s Session, groupID dto.ID) (dto.GroupInfoDto, bool) {
	for _, g := range m.allGroups() {
		if g.id == groupID {
			return m.visible(g, s.UserID)
		}
	}
	return dto.GroupInfoDto{}, false
}

func (m *Manager) visible(g *group, userID dto.ID) (dto.GroupInfoDto, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.info(), len(g.members) > 0 && g.canAccess(userID, g.queue.itemIDs())
}

// IsUserActive meldet, ob eine Sitzung des Benutzers in einer Gruppe ist.
func (m *Manager) IsUserActive(userID dto.ID) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, seat := range m.sessions {
		if seat.userID == userID {
			return true
		}
	}
	return false
}

// Allowed prüft die SyncPlay-Regeln der API-Wege (SyncPlayAccessHandler); access ist die Einstellung des Benutzers.
func (m *Manager) Allowed(policy string, userID dto.ID, access dto.SyncPlayUserAccessType) bool {
	if userID.IsEmpty() {
		return false
	}
	create := access == dto.SyncPlayUserAccessTypeCreateAndJoinGroups
	join := create || access == dto.SyncPlayUserAccessTypeJoinGroups
	switch policy {
	case "SyncPlayHasAccess":
		return join || m.IsUserActive(userID)
	case "SyncPlayCreateGroup":
		return create
	case "SyncPlayJoinGroup":
		return join
	case "SyncPlayIsInGroup":
		return m.IsUserActive(userID)
	}
	return false
}

// handle gibt eine Anfrage an die Gruppe der Sitzung weiter.
func (m *Manager) handle(s Session, req any) {
	g := m.groupOf(s.ID)
	if g == nil {
		m.notInGroup(s)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if m.groupOf(s.ID) == g { // sonst hat sie die Gruppe verlassen, während die Anfrage wartete
		g.handle(s, req)
	}
}

// SetNewQueue ersetzt die Warteschlange und beginnt, sobald alle geladen haben.
func (m *Manager) SetNewQueue(s Session, req dto.PlayRequestDto) { m.handle(s, req) }

// SetPlaylistItem springt zu einem Eintrag der Warteschlange.
func (m *Manager) SetPlaylistItem(s Session, req dto.SetPlaylistItemRequestDto) { m.handle(s, req) }

// RemoveFromPlaylist entfernt Einträge oder leert die Warteschlange.
func (m *Manager) RemoveFromPlaylist(s Session, req dto.RemoveFromPlaylistRequestDto) {
	m.handle(s, req)
}

// MovePlaylistItem verschiebt einen Eintrag.
func (m *Manager) MovePlaylistItem(s Session, req dto.MovePlaylistItemRequestDto) { m.handle(s, req) }

// Queue reiht Einträge hinten oder direkt nach dem laufenden ein.
func (m *Manager) Queue(s Session, req dto.QueueRequestDto) {
	req.Mode = cmp.Or(req.Mode, dto.GroupQueueModeQueue)
	m.handle(s, req)
}

// Unpause startet die Wiedergabe; während auf andere gewartet wird, erzwingt es den Start.
func (m *Manager) Unpause(s Session) { m.handle(s, unpause{}) }

// Pause hält die Gruppe an.
func (m *Manager) Pause(s Session) { m.handle(s, pause{}) }

// Stop beendet die Wiedergabe; die Warteschlange bleibt.
func (m *Manager) Stop(s Session) { m.handle(s, stop{}) }

// Seek springt an eine Stelle und wartet, bis alle dort sind.
func (m *Manager) Seek(s Session, req dto.SeekRequestDto) { m.handle(s, req) }

// Buffering meldet, dass die Sitzung lädt.
func (m *Manager) Buffering(s Session, req dto.BufferRequestDto) { m.handle(s, req) }

// Ready meldet, dass die Sitzung fertig geladen hat.
func (m *Manager) Ready(s Session, req dto.ReadyRequestDto) { m.handle(s, req) }

// SetIgnoreWait legt fest, ob die Gruppe auf diese Sitzung wartet.
func (m *Manager) SetIgnoreWait(s Session, req dto.IgnoreWaitRequestDto) { m.handle(s, req) }

// NextItem schaltet weiter, sofern die Sitzung den laufenden Eintrag kennt.
func (m *Manager) NextItem(s Session, req dto.NextItemRequestDto) { m.handle(s, req) }

// PreviousItem schaltet zurück, sofern die Sitzung den laufenden Eintrag kennt.
func (m *Manager) PreviousItem(s Session, req dto.PreviousItemRequestDto) { m.handle(s, req) }

// SetRepeatMode stellt die Wiederholung ein. Ohne Angabe gilt wie im Original der erste Wert, RepeatOne.
func (m *Manager) SetRepeatMode(s Session, req dto.SetRepeatModeRequestDto) {
	req.Mode = cmp.Or(req.Mode, dto.GroupRepeatModeRepeatOne)
	m.handle(s, req)
}

// SetShuffleMode mischt die Warteschlange oder stellt die Reihenfolge wieder her.
func (m *Manager) SetShuffleMode(s Session, req dto.SetShuffleModeRequestDto) {
	req.Mode = cmp.Or(req.Mode, dto.GroupShuffleModeSorted)
	m.handle(s, req)
}

// Ping meldet die Laufzeit der Nachrichten in ms; der höchste Wert der Gruppe bestimmt den Vorlauf beim Start.
func (m *Manager) Ping(s Session, req dto.PingRequestDto) { m.handle(s, req) }
