package session

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	keepAliveLost = 60 * time.Second // so lange darf ein Client schweigen (WebSocketLostTimeout)
	keepAliveWarn = 48 * time.Second // dann wird er erinnert; das Original prüft alle 12 s, ob mehr als 45 s vergangen sind
	writeTimeout  = 10 * time.Second
	queueSize     = 256
	maxMessage    = 64 << 10 // Clients schicken nur kurze Befehle
	maxSockets    = 64       // je Sitzung, etwa Browser-Tabs

	byeCode = websocket.StatusNormalClosure
	byeText = "System Shutdown"
)

// conn ist eine WebSocket-Verbindung. Gesendet wird nur über die Warteschlange, damit eine langsame Verbindung niemanden aufhält; läuft sie voll, wird getrennt.
type conn struct {
	m     *Manager
	ws    *websocket.Conn
	user  dto.ID // leer bei API-Schlüsseln
	token string

	out  chan []byte
	quit chan struct{}
	done chan struct{} // geschlossen, wenn nichts mehr gesendet wird
	once sync.Once
	code websocket.StatusCode
	text string

	s     *sess     // schützt Manager.mu
	last  time.Time // letzte Nachricht, schützt Manager.mu
	alive time.Time // letztes KeepAlive, schützt Manager.mu
}

func (c *conn) close(code websocket.StatusCode, text string) {
	c.once.Do(func() {
		c.code, c.text = code, text
		close(c.quit)
	})
}

// send reiht eine Nachricht ein, ohne zu warten.
func (c *conn) send(b []byte) {
	select {
	case <-c.quit:
	case c.out <- b:
	default:
		c.m.Log.Info("WebSocket ist zu langsam und wird getrennt")
		c.close(websocket.StatusPolicyViolation, "")
	}
}

// busy meldet einen Rückstau; Verzichtbares wird dann ausgelassen.
func (c *conn) busy() bool { return len(c.out) > queueSize/4 }

func (c *conn) write(b []byte) bool {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, b) == nil
}

func (c *conn) writer() {
	defer close(c.done)
	defer c.ws.CloseNow() // beendet auch das Lesen
	defer rescue.Log(c.m.Log, "WebSocket")
	t := time.NewTimer(keepAliveWarn)
	defer t.Stop()
	for {
		select {
		case b := <-c.out:
			if !c.write(b) {
				return
			}
		case <-t.C:
			c.m.mu.Lock()
			seit := time.Since(c.alive)
			c.m.mu.Unlock()
			switch {
			case seit >= keepAliveLost:
				c.m.Log.Info("WebSocket antwortet nicht mehr und wird getrennt")
				return
			case seit >= keepAliveWarn:
				if !c.write(envelope(dto.SessionMessageTypeForceKeepAlive, int(keepAliveLost/time.Second))) {
					return
				}
				t.Reset(keepAliveLost - seit)
			default:
				t.Reset(keepAliveWarn - seit)
			}
		case <-c.quit:
			for c.code == byeCode && len(c.out) > 0 {
				if !c.write(<-c.out) {
					return
				}
			}
			_ = c.ws.Close(c.code, c.text)
			return
		}
	}
}

func (c *conn) reader(ctx context.Context) {
	for {
		_, b, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		c.m.mu.Lock()
		c.last = time.Now()
		c.m.mu.Unlock()
		c.receive(b)
	}
}

// inbound liest eine Nachricht. Wie im Original stört Text dahinter nicht.
func inbound(b []byte) (t dto.SessionMessageType, data string, err error) {
	var n struct {
		MessageType string
		Data        json.RawMessage
	}
	if err = json.NewDecoder(bytes.NewReader(b)).Decode(&n); err != nil {
		return "", "", err
	}
	if t, err = dto.ParseEnum[dto.SessionMessageType](n.MessageType); err != nil {
		return "", "", err
	}
	if json.Unmarshal(n.Data, &data) != nil {
		data = string(n.Data)
	}
	return t, data, nil
}

func (c *conn) receive(b []byte) {
	t, data, err := inbound(b)
	if err != nil {
		c.m.Log.Debug("Unlesbare WebSocket-Nachricht", "bytes", len(b), "fehler", err)
		return
	}
	if t == dto.SessionMessageTypeKeepAlive {
		c.m.mu.Lock()
		c.alive = time.Now()
		c.m.mu.Unlock()
		c.send([]byte(`{"MessageId":"` + dto.NewID().String() + `","MessageType":"KeepAlive"}`))
		return
	}
	for _, f := range c.m.feeds {
		f.receive(c, t, data)
	}
}

// envelope verpackt eine Nachricht.
func envelope(t dto.SessionMessageType, data any) []byte {
	b, err := dto.Encode(data, false)
	if err != nil {
		b = []byte("null")
	}
	return wrap(t, b)
}

func wrap(t dto.SessionMessageType, data []byte) []byte {
	r := make([]byte, 0, len(data)+100)
	r = append(r, `{"MessageId":"`+dto.NewID().String()+`","Data":`...)
	r = append(r, data...)
	return append(r, `,"MessageType":"`+string(t)+`"}`...)
}

// Socket nimmt eine WebSocket-Verbindung an und kehrt zurück, wenn sie endet. Einen Fehler gibt es nur, solange noch nichts geantwortet wurde.
func (m *Manager) Socket(w http.ResponseWriter, r *http.Request, i Info, u *store.User) error {
	s, err := m.activity(r.Context(), i, u)
	if err != nil {
		return err
	}
	// Die Herkunft wird wie im Original nicht geprüft: Das Token schickt kein Browser von selbst mit, und Clients laufen auf fremden Adressen.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		m.Log.Debug("WebSocket nicht angenommen", "fehler", err)
		return nil
	}
	ws.SetReadLimit(maxMessage)
	jetzt := time.Now()
	c := &conn{m: m, ws: ws, token: i.Token, out: make(chan []byte, queueSize), quit: make(chan struct{}), done: make(chan struct{}), last: jetzt, alive: jetzt}
	if u != nil {
		c.user = u.ID
	}
	c.send(envelope(dto.SessionMessageTypeForceKeepAlive, int(keepAliveLost/time.Second)))
	for !m.attach(c, s) { // Sitzung inzwischen beendet
		if s, err = m.activity(r.Context(), i, u); err != nil {
			_ = ws.Close(websocket.StatusTryAgainLater, "")
			return nil
		}
	}
	go c.writer()
	if m.attached != nil {
		m.attached(s.id)
	}
	defer func() {
		c.close(websocket.StatusNormalClosure, "")
		m.detach(c)
		<-c.done
	}()
	c.reader(r.Context())
	return nil
}

func (m *Manager) attach(c *conn, s *sess) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.ended {
		return false
	}
	if len(s.socks) >= maxSockets {
		s.socks[0].close(websocket.StatusPolicyViolation, "")
		s.socks = slices.Delete(s.socks, 0, 1)
	}
	c.s, s.socks = s, append(s.socks, c)
	return true
}

// detach löst eine beendete Verbindung. War es die letzte, endet auch die Sitzung.
func (m *Manager) detach(c *conn) {
	for _, f := range m.feeds {
		f.drop(c)
	}
	m.mu.Lock()
	s := c.s
	n := len(s.socks)
	s.socks = slices.DeleteFunc(s.socks, func(x *conn) bool { return x == c })
	war := len(s.socks) < n
	m.mu.Unlock()
	if war {
		m.end(s, true)
	}
}

// deliver reiht eine fertige Nachricht bei der Verbindung ein, über die der Client zuletzt etwas geschickt hat; mu ist gehalten.
func (s *sess) deliver(b []byte) {
	var c *conn
	for _, x := range s.socks {
		if c == nil || x.last.After(c.last) {
			c = x
		}
	}
	if c != nil {
		c.send(b)
	}
}

// Send schickt eine Nachricht an eine Sitzung. Ohne offene Verbindung geht sie wie im Original verloren.
func (m *Manager) Send(ctx context.Context, sessionID string, t dto.SessionMessageType, data any) error {
	b := envelope(t, data)
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[sessionID]
	if s == nil {
		return ErrNotFound
	}
	s.deliver(b)
	return nil
}

// sendWhere schickt dieselbe Nachricht an alle passenden Sitzungen; data wird nur gebaut, wenn es welche gibt.
func (m *Manager) sendWhere(t dto.SessionMessageType, data func() any, f func(*sess) bool) {
	waehle := func() (l []*sess) {
		for _, s := range m.sessions {
			if len(s.socks) > 0 && f(s) {
				l = append(l, s)
			}
		}
		return l
	}
	m.mu.Lock()
	n := len(waehle())
	m.mu.Unlock()
	if n == 0 {
		return
	}
	d := data()
	if d == nil {
		return
	}
	b := envelope(t, d)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range waehle() {
		s.deliver(b)
	}
}

func fixed(d any) func() any { return func() any { return d } }

// SendToUsers schickt eine Nachricht an alle Sitzungen der Benutzer.
func (m *Manager) SendToUsers(ctx context.Context, users []dto.ID, t dto.SessionMessageType, data any) {
	m.sendWhere(t, fixed(data), func(s *sess) bool { return slices.ContainsFunc(users, s.contains) })
}

// SendToAdmins schickt eine Nachricht an alle Sitzungen von Administratoren.
func (m *Manager) SendToAdmins(ctx context.Context, t dto.SessionMessageType, data any) {
	m.sendWhere(t, fixed(data), func(s *sess) bool {
		return m.admins[s.user] || slices.ContainsFunc(s.extra, func(x dto.SessionUserInfo) bool { return m.admins[x.UserId] })
	})
}

// Broadcast schickt eine Nachricht an alle Sitzungen.
func (m *Manager) Broadcast(ctx context.Context, t dto.SessionMessageType, data any) {
	m.sendWhere(t, fixed(data), func(*sess) bool { return true })
}

// periods liest „Verzögerung,Abstand“ in Millisekunden.
func periods(data string) (time.Duration, bool) {
	_, t, ok := strings.Cut(data, ",")
	if !ok {
		return 0, false
	}
	t, _, _ = strings.Cut(t, ",")
	ms, err := time.ParseDuration(strings.TrimSpace(t) + "ms")
	return max(0, ms), err == nil
}
