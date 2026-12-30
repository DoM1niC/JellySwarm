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
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Karten: Ein verbundener Server holt hier eine für seinen Client, damit der den Titel direkt von diesem Server beziehen kann. Eine Karte steht
// anstelle des Zugangs in der Adresse, gilt nur für einen Titel, nur für die Wiedergabe und nur einige Stunden.

const (
	ticketPrefix = "it-"
	ticketLife   = 12 * time.Hour
	ticketSize   = 16 + 16 + 8 + 8 // Titel, Benutzer, Ablauf, Nummer
)

type ticket struct {
	item, user dto.ID
	expires    time.Time
	number     string
}

type tickets struct {
	mu   sync.Mutex
	key  []byte
	used map[string]time.Time // Nummer → erste Nutzung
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

func seal(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("instant-ticket\x00"))
	m.Write(data)
	return m.Sum(nil)
}

func (s *Server) newTicket(ctx context.Context, item, user dto.ID) (text string, t ticket, err error) {
	key, err := s.ticketKey(ctx)
	if err != nil {
		return "", t, err
	}
	t = ticket{item: item, user: user, expires: time.Now().Add(ticketLife).Truncate(time.Second)}
	b := make([]byte, 0, ticketSize+sha256.Size)
	b = append(append(b, item[:]...), user[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(t.expires.Unix()))
	number := make([]byte, 8)
	_, _ = rand.Read(number)
	b, t.number = append(b, number...), hex.EncodeToString(number)
	return ticketPrefix + base64.RawURLEncoding.EncodeToString(append(b, seal(key, b)...)), t, nil
}

// openTicket prüft eine Karte. ok heißt nur, dass es eine echte ist; abgelaufen kann sie trotzdem sein.
func (s *Server) openTicket(ctx context.Context, text string) (t ticket, ok bool) {
	rest, ok := strings.CutPrefix(text, ticketPrefix)
	if !ok {
		return t, false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(b) != ticketSize+sha256.Size {
		return t, false
	}
	key, err := s.ticketKey(ctx)
	if err != nil || !hmac.Equal(b[ticketSize:], seal(key, b[:ticketSize])) {
		return t, false
	}
	copy(t.item[:], b)
	copy(t.user[:], b[16:])
	t.expires, t.number = time.Unix(int64(binary.BigEndian.Uint64(b[32:])), 0), hex.EncodeToString(b[40:ticketSize])
	return t, true
}

func (s *Server) identifyTicket(ctx context.Context, i Identity, t ticket, query map[string][]string) (Identity, error) {
	i.ticket = &t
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

// ticketOps nennt die Operationen, die eine Karte öffnet, und wo darin der Titel steht.
var ticketOps = map[string]string{
	"GetVideoStream": "itemid", "GetVideoStreamByContainer": "itemid", "GetAudioStream": "itemid", "GetAudioStreamByContainer": "itemid", "GetUniversalAudioStream": "itemid",
	"GetMasterHlsVideoPlaylist": "itemid", "GetMasterHlsAudioPlaylist": "itemid", "GetVariantHlsVideoPlaylist": "itemid", "GetVariantHlsAudioPlaylist": "itemid",
	"GetLiveHlsStream": "itemid", "GetHlsVideoSegment": "itemid", "GetHlsAudioSegment": "itemid", "GetDownload": "itemid", "GetFile": "itemid",
	"GetSubtitlePlaylist": "itemid", "GetSubtitle": "routeitemid", "GetSubtitleWithTicks": "routeitemid", "GetAttachment": "videoid",
	"GetTrickplayHlsPlaylist": "itemid", "GetTrickplayTileImage": "itemid", "StopEncodingProcess": "",
}

func (t *ticket) allows(c *Ctx) bool {
	name, ok := ticketOps[getOp(c.Op)]
	if !ok || !c.Auth.Valid {
		return false
	}
	if name != "" {
		if id, err := dto.ParseID(c.path[name]); err != nil || id != t.item {
			return false
		}
	}
	k := &c.S.tickets
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, seen := k.used[t.number]; !seen {
		now := time.Now()
		for n, at := range k.used {
			if now.Sub(at) > ticketLife {
				delete(k.used, n)
			}
		}
		if k.used == nil {
			k.used = map[string]time.Time{}
		}
		k.used[t.number] = now
	}
	return true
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
		text, t, err := s.newTicket(c.R.Context(), i.ID, u.ID)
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
