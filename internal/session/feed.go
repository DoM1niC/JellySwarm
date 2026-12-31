package session

import (
	"slices"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	feedSessions = iota
	feedActivity
	feedTasks
)

// maxSubs begrenzt die Abos einer Verbindung je Liste. Mehrfache Abos sind im Original möglich; ein Stop nimmt eines zurück.
const maxSubs = 8

type sub struct {
	c     *conn
	every time.Duration
	last  time.Time
}

// feed ist eine abonnierbare Liste (BasePeriodicWebSocketListener). Geschickt wird nur, wenn etwas geschieht: Wichtiges sofort,
// anderes höchstens im gewünschten Abstand.
type feed struct {
	m                *Manager
	typ, start, stop dto.SessionMessageType
	adminOnly        bool
	poll             func() (jetzt, etwas bool) // für Quellen ohne Ereignisse, jede Sekunde, solange es Abos gibt
	data             func() func(c *conn) []byte
	wake             chan struct{}
	mu               sync.Mutex
	subs             []*sub
	force, unforced  bool
}

func (m *Manager) newFeeds() []*feed {
	l := []*feed{
		feedSessions: {typ: dto.SessionMessageTypeSessions, start: dto.SessionMessageTypeSessionsStart, stop: dto.SessionMessageTypeSessionsStop, data: m.sessionData},
		// Wie im Original ohne Inhalt: Clients laden das Protokoll daraufhin neu.
		feedActivity: {typ: dto.SessionMessageTypeActivityLogEntry, start: dto.SessionMessageTypeActivityLogEntryStart, stop: dto.SessionMessageTypeActivityLogEntryStop, adminOnly: true,
			data: func() func(*conn) []byte { return func(*conn) []byte { return []byte("[]") } }},
		// Das Original beschränkt diese Liste nicht auf Administratoren, die zugehörige API schon.
		feedTasks: {typ: dto.SessionMessageTypeScheduledTasksInfo, start: dto.SessionMessageTypeScheduledTasksInfoStart, stop: dto.SessionMessageTypeScheduledTasksInfoStop, adminOnly: true},
	}
	t := &taskState{list: m.Tasks}
	l[feedTasks].poll, l[feedTasks].data = t.poll, t.data
	for _, f := range l {
		f.m, f.wake = m, make(chan struct{}, 1)
	}
	return l
}

// notify meldet einem Feed eine Änderung; force schickt sie ohne Rücksicht auf den Abstand.
func (m *Manager) notify(n int, force bool) { m.feeds[n].notify(force) }

func (f *feed) notify(force bool) {
	f.mu.Lock()
	leer := len(f.subs) == 0
	if !leer {
		f.force, f.unforced = f.force || force, true
	}
	f.mu.Unlock()
	if !leer {
		f.ring()
	}
}

func (f *feed) ring() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *feed) receive(c *conn, t dto.SessionMessageType, data string) {
	switch t {
	case f.start:
		every, ok := periods(data)
		if !ok || f.adminOnly && !f.m.isAdmin(c) {
			return
		}
		f.mu.Lock()
		n := 0
		for _, s := range f.subs {
			if s.c == c {
				n++
			}
		}
		if n < maxSubs {
			f.subs = append(f.subs, &sub{c: c, every: every})
		}
		f.mu.Unlock()
		f.ring()
	case f.stop:
		f.mu.Lock()
		if i := slices.IndexFunc(f.subs, func(s *sub) bool { return s.c == c }); i >= 0 {
			f.subs = slices.Delete(f.subs, i, i+1)
		}
		f.mu.Unlock()
	}
}

func (f *feed) drop(c *conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = slices.DeleteFunc(f.subs, func(s *sub) bool { return s.c == c })
}

func (m *Manager) isAdmin(c *conn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return c.user.IsEmpty() || m.admins[c.user]
}

func (f *feed) run() {
	var takt *time.Ticker
	var tick <-chan time.Time
	for {
		select {
		case <-f.m.ctx.Done():
			if takt != nil {
				takt.Stop()
			}
			return
		case <-f.wake:
		case <-tick:
		}
		f.step()
		if f.poll == nil {
			continue
		}
		f.mu.Lock()
		n := len(f.subs)
		f.mu.Unlock()
		if n > 0 && takt == nil {
			takt = time.NewTicker(time.Second)
			tick = takt.C
		} else if n == 0 && takt != nil {
			takt.Stop()
			takt, tick = nil, nil
		}
	}
}

func (f *feed) step() {
	defer rescue.Log(f.m.Log, "abonnierte Liste "+string(f.typ))
	jetzt, etwas := false, false
	if f.poll != nil {
		jetzt, etwas = f.poll()
	}
	f.mu.Lock()
	jetzt, etwas = jetzt || f.force, etwas || f.unforced
	f.force, f.unforced = false, false
	var l []*conn
	if jetzt || etwas {
		n := time.Now()
		for _, s := range f.subs {
			if jetzt || n.Sub(s.last) >= s.every {
				s.last = n
				l = append(l, s.c)
			}
		}
	}
	f.mu.Unlock()
	if len(l) == 0 {
		return
	}
	data := f.data()
	for _, c := range l {
		if c.busy() || f.adminOnly && !f.m.isAdmin(c) {
			continue
		}
		if b := data(c); b != nil {
			c.send(wrap(f.typ, b))
		}
	}
}

// sessionData: Administratoren und API-Schlüssel sehen alle Sitzungen, andere nur ihre eigenen.
func (m *Manager) sessionData() func(*conn) []byte {
	m.mu.Lock()
	sorted := m.sorted()
	alle := make([]dto.SessionInfoDto, len(sorted))
	for i, s := range sorted {
		alle[i] = s.dto(m.ServerID)
	}
	m.mu.Unlock()
	fertig := map[dto.ID][]byte{}
	return func(c *conn) []byte {
		wer := c.user
		if m.isAdmin(c) {
			wer = dto.EmptyID
		}
		if b := fertig[wer]; b != nil {
			return b
		}
		l := dto.List[dto.SessionInfoDto]{}
		for _, d := range alle {
			if wer.IsEmpty() || d.UserId == wer || slices.ContainsFunc(d.AdditionalUsers, func(x dto.SessionUserInfo) bool { return x.UserId == wer }) {
				l = append(l, d)
			}
		}
		b, err := dto.Encode(l, false)
		if err != nil {
			return nil
		}
		fertig[wer] = b
		return b
	}
}

// taskState erkennt Änderungen an den geplanten Aufgaben; nur der Feed benutzt es.
type taskState struct {
	list func() []dto.TaskInfo
	alt  []dto.TaskInfo
	da   bool
}

func (t *taskState) poll() (jetzt, etwas bool) {
	if t.list == nil {
		return false, false
	}
	neu := slices.DeleteFunc(t.list(), func(i dto.TaskInfo) bool { return i.IsHidden })
	alt, da := t.alt, t.da
	t.alt, t.da = neu, true
	if !da {
		return false, false
	}
	if len(alt) != len(neu) {
		return true, true
	}
	ende := func(i dto.TaskInfo) (e dto.Time) {
		if r := i.LastExecutionResult; r != nil {
			e = r.EndTimeUtc
		}
		return e
	}
	for i, n := range neu {
		a := alt[i]
		if a.Id != n.Id || a.State != n.State || !ende(a).Equal(ende(n).Time) {
			return true, true
		}
		etwas = etwas || dto.V(a.CurrentProgressPercentage) != dto.V(n.CurrentProgressPercentage)
	}
	return false, etwas
}

func (t *taskState) data() func(*conn) []byte {
	b, err := dto.Encode(dto.List[dto.TaskInfo](t.alt), false)
	if err != nil {
		b = nil
	}
	return func(*conn) []byte { return b }
}
