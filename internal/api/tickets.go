package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Karten: Ein verbundener Server holt hier eine für seinen Client, damit der den Titel direkt von diesem Server beziehen kann. Eine Karte steht
// anstelle des Zugangs in der Adresse, gilt nur für einen Titel, nur für die Wiedergabe und nur einige Stunden, und sie endet mit dem Zugang, mit dem
// sie geholt wurde.

const (
	ticketPrefix = "it-"
	ticketLife   = 12 * time.Hour
	ticketSize   = 16 + 16 + 8 + 8 + 8 // Titel, Benutzer, Ablauf, Nummer, Aussteller
	ticketPlays  = 8                   // so viele Wiedergaben merkt sich der Server je Karte
)

type ticket struct {
	item, user dto.ID
	expires    time.Time
	number     string
	issuer     int64 // Zeile des Geräts, mit dem sie geholt wurde, oder negativ die des API-Schlüssels
}

// ticketUse hält fest, was mit einer Karte geschah.
type ticketUse struct {
	at    time.Time // erste Nutzung
	plays []string  // PlaySessionIds
}

type tickets struct {
	mu   sync.Mutex
	key  []byte
	used map[string]*ticketUse // nach Nummer
}

func (s *Server) ticketKey(ctx context.Context) ([]byte, error) {
	s.tickets.mu.Lock()
	defer s.tickets.mu.Unlock()
	if s.tickets.key != nil {
		return s.tickets.key, nil
	}
	const name = "ticket.key"
	v, err := s.Store.Setting(ctx, name)
	if err != nil {
		return nil, err
	}
	k, err := hex.DecodeString(v)
	if err != nil || len(k) != 32 {
		k = make([]byte, 32)
		_, _ = rand.Read(k)
		if err := s.Store.SetSetting(ctx, name, hex.EncodeToString(k)); err != nil {
			return nil, err
		}
	}
	s.tickets.key = k
	return k, nil
}

// seal unterschreibt eine Karte. Der Zugang des Ausstellers fließt mit ein: Ist er weg, lässt sie sich nicht mehr prüfen.
func seal(key, data []byte, token string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("instant-ticket\x00"))
	m.Write(data)
	m.Write([]byte(token))
	return m.Sum(nil)
}

func (s *Server) newTicket(ctx context.Context, item, user dto.ID, by Identity) (text string, t ticket, err error) {
	key, err := s.ticketKey(ctx)
	if err != nil {
		return "", t, err
	}
	t = ticket{item: item, user: user, expires: time.Now().Add(ticketLife).Truncate(time.Second)}
	token := ""
	switch {
	case by.Row != nil:
		t.issuer, token = by.Row.ID, by.Row.AccessToken
	case by.key != nil:
		t.issuer, token = -by.key.ID, by.key.AccessToken
	default:
		return "", t, ErrForbidden
	}
	b := make([]byte, 0, ticketSize+sha256.Size)
	b = append(append(b, item[:]...), user[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(t.expires.Unix()))
	number := make([]byte, 8)
	_, _ = rand.Read(number)
	b, t.number = append(b, number...), hex.EncodeToString(number)
	b = binary.BigEndian.AppendUint64(b, uint64(t.issuer))
	return ticketPrefix + base64.RawURLEncoding.EncodeToString(append(b, seal(key, b, token)...)), t, nil
}

// openTicket prüft eine Karte; nil heißt, dass sie nicht echt oder der Zugang ihres Ausstellers erloschen ist. Abgelaufen kann sie trotzdem sein.
func (s *Server) openTicket(ctx context.Context, text string) (*ticket, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, ticketPrefix))
	if err != nil || len(b) != ticketSize+sha256.Size {
		return nil, nil
	}
	t := &ticket{expires: time.Unix(int64(binary.BigEndian.Uint64(b[32:])), 0), number: hex.EncodeToString(b[40:48]), issuer: int64(binary.BigEndian.Uint64(b[48:]))}
	copy(t.item[:], b)
	copy(t.user[:], b[16:])
	key, err := s.ticketKey(ctx)
	if err != nil {
		return nil, err
	}
	token, err := s.issuerToken(ctx, t)
	if err != nil || token == "" || !hmac.Equal(b[ticketSize:], seal(key, b[:ticketSize], token)) {
		return nil, err
	}
	return t, nil
}

// issuerToken ist der Zugang, mit dem eine Karte geholt wurde; leer, wenn er nicht mehr gilt.
func (s *Server) issuerToken(ctx context.Context, t *ticket) (string, error) {
	if t.issuer < 0 {
		k, err := s.Store.APIKeyByID(ctx, -t.issuer)
		if err != nil || k == nil {
			return "", err
		}
		return k.AccessToken, nil
	}
	d, err := s.Store.DeviceByID(ctx, t.issuer)
	if err != nil || d == nil {
		return "", err
	}
	if d.UserID != t.user { // den Benutzer der Karte prüft identifyTicket
		if u, err := s.Store.User(ctx, d.UserID); err != nil || u == nil || u.Policy.IsDisabled {
			return "", err
		}
	}
	return d.AccessToken, nil
}

func (s *Server) identifyTicket(ctx context.Context, i Identity, t *ticket, query map[string][]string) (Identity, error) {
	i.ticket = t
	if i.DeviceID == "" {
		if l := query["deviceid"]; len(l) > 0 {
			i.DeviceID = l[0]
		} else {
			i.DeviceID = "ticket-" + t.number
		}
	}
	u, err := s.Store.User(ctx, t.user)
	if err != nil || u == nil {
		return i, err
	}
	i.User, i.Valid = u, !u.Policy.IsDisabled && time.Now().Before(t.expires)
	return i, nil
}

// ticketOps nennt die Operationen, die eine Karte öffnet.
var ticketOps = map[string]bool{
	"GetVideoStream": true, "GetVideoStreamByContainer": true, "GetAudioStream": true, "GetAudioStreamByContainer": true, "GetUniversalAudioStream": true,
	"GetMasterHlsVideoPlaylist": true, "GetMasterHlsAudioPlaylist": true, "GetVariantHlsVideoPlaylist": true, "GetVariantHlsAudioPlaylist": true,
	"GetLiveHlsStream": true, "GetHlsVideoSegment": true, "GetHlsAudioSegment": true, "GetDownload": true, "GetFile": true,
	"GetSubtitlePlaylist": true, "GetSubtitle": true, "GetSubtitleWithTicks": true, "GetAttachment": true,
	"GetTrickplayHlsPlaylist": true, "GetTrickplayTileImage": true, "StopEncodingProcess": true,
}

// ticketParams sind die Parameter, in denen diese Operationen einen Titel nennen, im Pfad oder in der Abfrage.
var ticketParams = []string{"itemId", "routeItemId", "videoId", "mediaSourceId", "routeMediaSourceId"}

// allows meldet, ob die Anfrage beim Titel der Karte und seinen Fassungen bleibt.
func (t *ticket) allows(c *Ctx) (bool, error) {
	op := getOp(c.Op)
	if !ticketOps[op] || !c.Auth.Valid {
		return false, nil
	}
	var others []dto.ID
	var plays []string
	ok := true
	look := func(k, v string) {
		is := func(n string) bool { return strings.EqualFold(k, n) } // so vergleicht auch transcode
		switch v = strings.TrimSpace(v); {
		case v == "":
		case is("liveStreamId"): // der gehört zu keinem Titel
			ok = false
		case is("playSessionId"):
			plays = append(plays, v)
		case slices.ContainsFunc(ticketParams, is):
			if id, err := dto.ParseID(v); err != nil {
				ok = false
			} else if id != t.item {
				others = append(others, id)
			}
		}
	}
	for k, v := range c.path {
		look(k, v)
	}
	for k, l := range c.query {
		for _, v := range l {
			look(k, v)
		}
	}
	if !ok {
		return false, nil
	}
	if op == "StopEncodingProcess" {
		return len(plays) > 0 && c.S.tickets.played(t.number, plays), nil
	}
	if len(others) > 0 {
		if ok, err := c.S.versionsOf(c.R.Context(), t.item, others, c.Auth.User); err != nil || !ok {
			return false, err
		}
	}
	c.S.tickets.use(t.number, plays)
	return true, nil
}

// versionsOf meldet, ob ids alle Fassungen des Titels sind, die u sehen darf.
func (s *Server) versionsOf(ctx context.Context, item dto.ID, ids []dto.ID, u *store.User) (bool, error) {
	i, err := s.Item(ctx, item, u)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		switch _, err := s.version(ctx, i, id.String(), u); {
		case err == ErrNotFound:
			return false, nil
		case err != nil:
			return false, err
		}
	}
	return true, nil
}

// use vermerkt die Nutzung einer Karte und die Wiedergaben, zu denen sie gehört.
func (k *tickets) use(number string, plays []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	x := k.used[number]
	if x == nil {
		now := time.Now()
		for n, u := range k.used {
			if now.Sub(u.at) > ticketLife {
				delete(k.used, n)
			}
		}
		if k.used == nil {
			k.used = map[string]*ticketUse{}
		}
		x = &ticketUse{at: now}
		k.used[number] = x
	}
	for _, p := range plays {
		if len(p) > 100 || slices.Contains(x.plays, p) {
			continue
		}
		if len(x.plays) >= ticketPlays {
			x.plays = slices.Delete(x.plays, 0, 1)
		}
		x.plays = append(x.plays, p)
	}
}

// played meldet, ob diese Wiedergaben alle mit der Karte liefen; nur solche darf sie beenden.
func (k *tickets) played(number string, plays []string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	x := k.used[number]
	return x != nil && !slices.ContainsFunc(plays, func(p string) bool { return !slices.Contains(x.plays, p) })
}

// getOp ist der Name der GET-Operation zu einer HEAD-Operation.
func getOp(op string) string {
	if r, ok := strings.CutPrefix(op, "Head"); ok {
		return "Get" + r
	}
	return op
}

func (s *Server) registerTickets() {
	s.on("CreateTicket", func(c *Ctx) error {
		var in struct{ ItemId dto.ID }
		if err := c.Body(&in); err != nil {
			return err
		}
		u, err := c.NeedUser("userId")
		if err != nil {
			return err
		}
		i, err := s.Item(c.R.Context(), in.ItemId, u)
		if err != nil {
			return err
		}
		if isRemote(i) {
			return &Error{Status: http.StatusLoopDetected, Text: "Der Titel gehört einem anderen Server."}
		}
		text, t, err := s.newTicket(c.R.Context(), i.ID, u.ID, c.Auth)
		if err != nil {
			return err
		}
		c.W.Header().Set("Cache-Control", "no-store")
		return c.JSON(struct {
			Ticket, Id string
			Expires    dto.Time
		}{text, t.number, dto.At(t.expires)})
	})
	s.on("GetTicket", func(c *Ctx) error {
		s.tickets.mu.Lock()
		_, used := s.tickets.used[strings.ToLower(c.path["ticketid"])]
		s.tickets.mu.Unlock()
		return c.JSON(struct{ Used bool }{used})
	})
}
