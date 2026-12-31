package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	quickLifetime = 10 * time.Minute
	// quickMax begrenzt offene Anfragen; bei 900 000 Codes bleibt ein Tippfehler damit fast sicher folgenlos.
	quickMax = 500
	// quickPerOwner: Darüber fällt die älteste eigene weg, damit ein Anschluss nicht alle Plätze belegt.
	quickPerOwner = 20
	quickField    = 1024 // so viel behält der Server von jeder Angabe zum Gerät
)

// ClientInfo beschreibt das Gerät aus dem Authorization-Header.
type ClientInfo struct{ App, Device, DeviceID, Version string }

// QuickConnect entspricht dem QuickConnectManager: Ein Gerät zeigt einen Code, ein angemeldeter Nutzer gibt ihn frei.
type QuickConnect struct {
	enabled       func() bool
	createSession SessionFunc
	log           *slog.Logger
	now           func() time.Time

	mu       sync.Mutex
	requests map[string]*quickRequest // nach Code
	secrets  map[string]quickSession  // nach Geheimnis
}

type quickRequest struct {
	dto.QuickConnectResult
	pending bool   // Freigabe läuft
	owner   string // Anschluss, leer im lokalen Netz
}

type quickSession struct {
	at     time.Time
	result dto.AuthenticationResult
}

// NewQuickConnect baut den Verwalter; enabled liest QuickConnectAvailable.
func NewQuickConnect(enabled func() bool, createSession SessionFunc, log *slog.Logger) *QuickConnect {
	return &QuickConnect{
		enabled: enabled, createSession: createSession, log: log, now: time.Now,
		requests: map[string]*quickRequest{}, secrets: map[string]quickSession{},
	}
}

// Enabled meldet, ob Quick Connect eingeschaltet ist.
func (q *QuickConnect) Enabled() bool { return q.enabled() }

// begin prüft den Schalter, sperrt und räumt Abgelaufenes weg.
func (q *QuickConnect) begin() error {
	if !q.enabled() {
		return ErrQuickConnectDisabled
	}
	q.mu.Lock()
	oldest := q.now().Add(-quickLifetime)
	for code, r := range q.requests {
		if r.DateAdded.Before(oldest) {
			delete(q.requests, code)
		}
	}
	for secret, s := range q.secrets {
		if s.at.Before(oldest) {
			delete(q.secrets, secret)
		}
	}
	return nil
}

// shorten kürzt eine Angabe des Clients.
func shorten(s string) string {
	if len(s) > quickField {
		return strings.ToValidUTF8(s[:quickField], "")
	}
	return s
}

// makeRoom verwirft die älteste offene Anfrage eines Anschlusses, der schon genug hat; mu ist gehalten.
func (q *QuickConnect) makeRoom(owner string) {
	n, oldest := 0, ""
	for code, r := range q.requests {
		if r.owner != owner || r.pending || r.Authenticated {
			continue
		}
		if n++; oldest == "" || r.DateAdded.Before(q.requests[oldest].DateAdded.Time) {
			oldest = code
		}
	}
	if owner != "" && n >= quickPerOwner {
		delete(q.requests, oldest)
	}
}

// TryConnect beginnt eine Anfrage und liefert Code und Geheimnis.
func (q *QuickConnect) TryConnect(c ClientInfo, remoteIP string) (dto.QuickConnectResult, error) {
	var zero dto.QuickConnectResult
	if c.DeviceID == "" || c.Device == "" || c.App == "" || c.Version == "" {
		return zero, fmt.Errorf("%w: Angaben zum Gerät fehlen", ErrBadRequest)
	}
	if err := q.begin(); err != nil {
		return zero, err
	}
	defer q.mu.Unlock()
	owner := publicOwner(remoteIP)
	q.makeRoom(owner)
	if len(q.requests) >= quickMax {
		return zero, ErrServerBusy
	}
	code := ""
	for code == "" || q.requests[code] != nil {
		n, err := rand.Int(rand.Reader, big.NewInt(900000))
		if err != nil {
			return zero, err
		}
		code = strconv.FormatInt(100000+n.Int64(), 10)
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	r := &quickRequest{owner: owner, QuickConnectResult: dto.QuickConnectResult{
		Secret: strings.ToUpper(hex.EncodeToString(b)), Code: code, DateAdded: dto.At(q.now()),
		DeviceId: shorten(c.DeviceID), DeviceName: shorten(c.Device), AppName: shorten(c.App), AppVersion: shorten(c.Version),
	}}
	q.requests[code] = r
	return r.QuickConnectResult, nil
}

// CheckRequestStatus liefert den Stand zu einem Geheimnis.
func (q *QuickConnect) CheckRequestStatus(secret string) (dto.QuickConnectResult, error) {
	if err := q.begin(); err != nil {
		return dto.QuickConnectResult{}, err
	}
	defer q.mu.Unlock()
	for _, r := range q.requests {
		if r.Secret == secret {
			return r.QuickConnectResult, nil
		}
	}
	return dto.QuickConnectResult{}, fmt.Errorf("%w: Anfrage zu diesem Geheimnis", ErrNotFound)
}

// AuthorizeRequest gibt die Anfrage mit diesem Code für den Nutzer frei. Ob der Aufrufer für ihn handeln darf, ist vorher zu prüfen.
func (q *QuickConnect) AuthorizeRequest(ctx context.Context, userID dto.ID, code string) error {
	if err := q.begin(); err != nil {
		return err
	}
	r := q.requests[code]
	if r == nil || r.Authenticated || r.pending {
		q.mu.Unlock()
		if r == nil {
			return fmt.Errorf("%w: Anfrage zu diesem Code", ErrNotFound)
		}
		return ErrAlreadyAuthorized
	}
	r.pending = true
	// Wie im Original um eine Minute verlängert, damit das Gerät die Freigabe noch abholen kann.
	r.DateAdded = dto.At(q.now().Add(time.Minute))
	q.mu.Unlock()

	res, err := q.createSession(ctx, userID, r.AppName, r.DeviceName, r.DeviceId, r.AppVersion)

	q.mu.Lock()
	defer q.mu.Unlock()
	r.pending = false
	if err != nil {
		return err
	}
	q.secrets[r.Secret] = quickSession{q.now(), res}
	r.Authenticated = true
	q.log.Info("Quick Connect freigegeben", "nutzer", userID, "gerät", r.DeviceName, "app", r.AppName)
	return nil
}

// AuthorizedRequest liefert die Anmeldung zu einem freigegebenen Geheimnis (POST /Users/AuthenticateWithQuickConnect).
func (q *QuickConnect) AuthorizedRequest(secret string) (dto.AuthenticationResult, error) {
	if err := q.begin(); err != nil {
		return dto.AuthenticationResult{}, err
	}
	defer q.mu.Unlock()
	s, ok := q.secrets[secret]
	if !ok {
		return dto.AuthenticationResult{}, fmt.Errorf("%w: Anfrage zu diesem Geheimnis", ErrNotFound)
	}
	return s.result, nil
}
