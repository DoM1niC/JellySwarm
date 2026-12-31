package session

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// rohr ist ein Netz im Speicher; so vergeht in synctest auch bei echten Verbindungen keine echte Zeit.
type rohr struct {
	c  chan net.Conn
	zu chan struct{}
}

func (r *rohr) Accept() (net.Conn, error) {
	select {
	case c := <-r.c:
		return c, nil
	case <-r.zu:
		return nil, net.ErrClosed
	}
}
func (r *rohr) Close() error   { close(r.zu); return nil }
func (r *rohr) Addr() net.Addr { return &net.UnixAddr{} }

type netz struct {
	e *umgebung
	c *http.Client
}

func (e *umgebung) netz(u *store.User) *netz {
	r := &rohr{make(chan net.Conn), make(chan struct{})}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if err := e.Socket(w, q, Info{"Test", "1", q.URL.Query().Get("geraet"), "Test", "127.0.0.1", q.URL.Query().Get("token")}, u); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	})}
	go srv.Serve(r)
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case r.c <- a:
			return b, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	e.t.Cleanup(func() { srv.Close(); tr.CloseIdleConnections() })
	return &netz{e, &http.Client{Transport: tr}}
}

func (n *netz) verbinde(geraet string) *websocket.Conn {
	n.e.t.Helper()
	ws, _, err := websocket.Dial(n.e.t.Context(), "ws://test/?geraet="+geraet, &websocket.DialOptions{HTTPClient: n.c})
	n.e.ok(err)
	n.e.t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func (n *netz) lies(ws *websocket.Conn) (r nachricht) {
	n.e.t.Helper()
	_, b, err := ws.Read(n.e.t.Context())
	n.e.ok(err)
	n.e.ok(json.Unmarshal(b, &r))
	return r
}

func (n *netz) schreib(ws *websocket.Conn, t string) {
	n.e.t.Helper()
	n.e.ok(ws.Write(n.e.t.Context(), websocket.MessageText, []byte(t)))
}

func (e *umgebung) anzahl() int {
	e.Manager.mu.Lock()
	defer e.Manager.mu.Unlock()
	return len(e.sessions)
}

func TestKeepAlive(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		n := e.netz(e.admin)
		start := time.Now()
		ws := n.verbinde("tv")
		if r := n.lies(ws); r.MessageType != dto.SessionMessageTypeForceKeepAlive || string(r.Data) != "60" || len(r.MessageId) != 32 {
			t.Fatalf("%+v", r)
		}
		time.Sleep(40 * time.Second)
		n.schreib(ws, `{"MessageType":"KeepAlive"} dahinter`)
		if r := n.lies(ws); r.MessageType != dto.SessionMessageTypeKeepAlive || r.Data != nil {
			t.Fatalf("%+v", r)
		}
		if r := n.lies(ws); r.MessageType != dto.SessionMessageTypeForceKeepAlive || time.Since(start) != 40*time.Second+keepAliveWarn {
			t.Fatalf("%+v nach %v", r, time.Since(start))
		}
		// Ohne Antwort ist die Verbindung verloren und mit ihr die Sitzung (SyncPlayLostWebSocketTests).
		if _, _, err := ws.Read(t.Context()); err == nil || time.Since(start) != 100*time.Second {
			t.Errorf("%v nach %v", err, time.Since(start))
		}
		synctest.Wait()
		if e.anzahl() != 0 {
			t.Error("Sitzung lebt noch")
		}
	})
}

func TestSocketMessages(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		n := e.netz(e.admin)
		ws := n.verbinde("tv")
		n.lies(ws)
		// Unlesbares stört nicht.
		for _, x := range []string{``, `{`, `[]`, `{"MessageType":"Quatsch"}`, `{"MessageType":7}`, `{"MessageType":"SessionsStart","Data":"x"}`, `{"MessageType":"SessionsStart","Data":{"a":1}}`} {
			n.schreib(ws, x)
		}
		n.schreib(ws, `{"messageType":"sessionsstart","data":"0,1500"}`)
		synctest.Wait()
		e.sitzung("zweites", e.admin)
		var l []dto.SessionInfoDto
		r := n.lies(ws)
		if r.lies(t, &l); r.MessageType != dto.SessionMessageTypeSessions || len(l) != 2 {
			t.Fatalf("%s %+v", r.MessageType, l)
		}
		n.schreib(ws, `{"MessageType":"SessionsStop"}`)
		synctest.Wait()
		e.sitzung("drittes", e.admin)
		synctest.Wait()
		n.schreib(ws, `{"MessageType":"KeepAlive"}`)
		if r := n.lies(ws); r.MessageType != dto.SessionMessageTypeKeepAlive {
			t.Errorf("nach dem Abbestellen: %+v", r)
		}
		// Zu große Nachrichten beenden die Verbindung.
		n.schreib(ws, strings.Repeat("x", maxMessage+1))
		if _, _, err := ws.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusMessageTooBig {
			t.Error(err)
		}
	})
}

func TestSocketClose(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		n := e.netz(e.admin)
		a, b := n.verbinde("tv"), n.verbinde("tv")
		n.lies(a)
		n.lies(b)
		synctest.Wait()
		go a.Close(websocket.StatusNormalClosure, "")
		synctest.Wait()
		if e.anzahl() != 1 {
			t.Fatal("Sitzung endet mit der ersten von zwei Verbindungen")
		}
		// Der Server verabschiedet sich, was noch ansteht, kommt an.
		e.Broadcast(t.Context(), dto.SessionMessageTypeRestartRequired, "")
		go e.Close()
		if r := n.lies(b); r.MessageType != dto.SessionMessageTypeRestartRequired {
			t.Errorf("%+v", r)
		}
		if r := n.lies(b); r.MessageType != dto.SessionMessageTypeServerShuttingDown || string(r.Data) != `""` {
			t.Errorf("%+v", r)
		}
		if _, _, err := b.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusNormalClosure || !strings.Contains(err.Error(), byeText) {
			t.Error(err)
		}
	})
}

// Eine Verbindung, die nicht liest, hält niemanden auf und wird getrennt.
// Eine Verbindung endet mit dem Zugang, über den sie geöffnet wurde, auch wenn sie eine andere Gerätekennung nennt.
func TestSocketEndsWithToken(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		n := e.netz(e.admin)
		r, err := e.Login(t.Context(), e.admin, Info{"App", "1.0", "tv", "TV", "", ""})
		e.ok(err)
		ende := func(ws *websocket.Conn) {
			t.Helper()
			if _, _, err := ws.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Error(err)
			}
			synctest.Wait()
		}
		ws, bleibt := n.verbinde("anderes&token="+r.AccessToken), n.verbinde("drittes&token=b")
		n.lies(ws)
		n.lies(bleibt)
		e.ok(e.LogoutToken(t.Context(), r.AccessToken))
		if ende(ws); e.anzahl() != 1 {
			t.Errorf("%d Sitzungen nach dem Abmelden", e.anzahl())
		}
		u := *e.admin
		u.Policy.IsDisabled = true
		e.Bus.Publish(event.UserChanged{User: &u, Lockout: true})
		if ende(bleibt); e.anzahl() != 0 {
			t.Errorf("%d Sitzungen nach dem Sperren", e.anzahl())
		}
	})
}

func TestSlowSocketIsDropped(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		n := e.netz(e.admin)
		n.verbinde("langsam")
		flott := n.verbinde("flott")
		n.lies(flott)
		start := time.Now()
		for range 2 * queueSize {
			e.Broadcast(t.Context(), dto.SessionMessageTypeRestartRequired, strings.Repeat("x", 1000))
			n.lies(flott)
		}
		if time.Since(start) != 0 {
			t.Error("Senden hat gewartet:", time.Since(start))
		}
		time.Sleep(2 * writeTimeout)
		synctest.Wait()
		if e.anzahl() != 1 {
			t.Errorf("%d Sitzungen", e.anzahl())
		}
	})
}

// Nachrichten gehen an die Verbindung, die zuletzt etwas geschickt hat.
func TestLatestSocketGetsMessages(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	id := e.sitzung("tv", e.admin)
	a, b := e.horche(id, e.admin), e.horche(id, e.admin)
	a.c.last = time.Now().Add(time.Second)
	e.ok(e.Send(t.Context(), id, dto.SessionMessageTypePlaystate, "x"))
	a.naechste(dto.SessionMessageTypePlaystate)
	b.leer(dto.SessionMessageTypePlaystate)
	e.will(e.Send(t.Context(), "gibt es nicht", dto.SessionMessageTypePlaystate, "x"), ErrNotFound)
}

func TestSocketLimit(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	id := e.sitzung("tv", e.admin)
	erste := e.horche(id, e.admin)
	for range maxSockets {
		e.horche(id, e.admin)
	}
	<-erste.c.done
	e.detach(erste.c)
	if n := len(e.find(id).socks); n != maxSockets {
		t.Error(n)
	}
}

func TestFeeds(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		var aufgabe atomic.Pointer[dto.TaskInfo]
		aufgabe.Store(&dto.TaskInfo{Id: "a", Name: "A", State: dto.TaskStateIdle})
		e := neu(t, nil, func(d *Deps) {
			d.Tasks = func() []dto.TaskInfo { return []dto.TaskInfo{*aufgabe.Load(), {Id: "h", IsHidden: true}} }
		})
		anna := e.benutzer("anna", nil)
		ha, hb := e.horche(e.sitzung("a", e.admin), e.admin), e.horche(e.sitzung("b", anna), anna)
		abo := func(h *horcher, arten ...dto.SessionMessageType) {
			for _, a := range arten {
				for _, f := range e.feeds {
					f.receive(h.c, a, "0,1000")
				}
			}
			synctest.Wait()
		}
		alle := []dto.SessionMessageType{dto.SessionMessageTypeSessionsStart, dto.SessionMessageTypeActivityLogEntryStart, dto.SessionMessageTypeScheduledTasksInfoStart}
		abo(ha, alle...)
		abo(hb, alle...)

		e.sitzung("c", e.admin)
		synctest.Wait()
		var l []dto.SessionInfoDto
		zuerst := ha.jede(dto.SessionMessageTypeSessions, dto.SessionMessageTypeActivityLogEntry)
		if zuerst[dto.SessionMessageTypeSessions].lies(t, &l); len(l) != 3 {
			t.Errorf("Admin: %d", len(l))
		}
		if hb.naechste(dto.SessionMessageTypeSessions).lies(t, &l); len(l) != 1 || l[0].UserId != anna.ID {
			t.Errorf("Anna: %+v", l)
		}
		if n := zuerst[dto.SessionMessageTypeActivityLogEntry]; string(n.Data) != "[]" {
			t.Errorf("%s", n.Data)
		}
		hb.leer(dto.SessionMessageTypeActivityLogEntry)

		// Aufgaben: Zustand sofort, Fortschritt im gewünschten Abstand
		ha.leer(dto.SessionMessageTypeScheduledTasksInfo)
		aufgabe.Store(&dto.TaskInfo{Id: "a", Name: "A", State: dto.TaskStateRunning})
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		var a []dto.TaskInfo
		if ha.naechste(dto.SessionMessageTypeScheduledTasksInfo).lies(t, &a); len(a) != 1 || a[0].State != dto.TaskStateRunning {
			t.Errorf("%+v", a)
		}
		aufgabe.Store(&dto.TaskInfo{Id: "a", Name: "A", State: dto.TaskStateRunning, CurrentProgressPercentage: dto.P(50.0)})
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		if ha.naechste(dto.SessionMessageTypeScheduledTasksInfo).lies(t, &a); dto.V(a[0].CurrentProgressPercentage) != 50 {
			t.Errorf("%+v", a)
		}
		hb.leer(dto.SessionMessageTypeScheduledTasksInfo)
		e.Bus.Publish(event.TaskDone{Task: a[0], Result: dto.TaskResult{Name: "A"}})
		ha.naechste(dto.SessionMessageTypeScheduledTaskEnded)
		hb.leer(dto.SessionMessageTypeScheduledTaskEnded)
	})
}
