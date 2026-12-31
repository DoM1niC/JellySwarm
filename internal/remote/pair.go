package remote

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Verbinden mit Schlüssel
//
// Ein Server erzeugt einen Schlüssel (seine Adresse, eine Kennung und ein Geheimnis), beliebig viele andere lösen ihn ein. Das Geheimnis geht dabei nie über
// die Leitung: Beide Seiten leiten daraus je Anfrage neue Schlüssel ab und verschlüsseln damit, was sie austauschen. Wer die Nachricht der Gegenseite lesen kann,
// weiß also, dass sie den Schlüssel kennt. Ausgetauscht wird je ein Zugang, gebunden an ein eigenes Konto ohne Verwaltungsrechte, das nur die freigegebenen
// eigenen Bibliotheken sieht; danach hängt keine Verbindung mehr am Schlüssel.
//
// Im Verbund (Group) macht jeder Server seine Partner miteinander bekannt: Wer hinzukommt, fragt nach den übrigen Mitgliedern, und jedes davon stellt über den
// gemeinsamen Bekannten einen Schlüssel aus, der nur für den Neuen und nur einmal gilt.

// Host sind die Dienste des eigenen Servers, die das Verbinden braucht.
type Host interface {
	// Grant legt das Konto eines anderen Servers an (user leer) oder gibt ihm einen weiteren Zugang.
	Grant(ctx context.Context, user dto.ID, name, device string, folders []dto.ID) (u *store.User, token string, err error)
	// Settle beendet alle Zugänge des Kontos außer den genannten.
	Settle(ctx context.Context, user dto.ID, keep ...string) error
	// Share stellt ein, welche Bibliotheken das Konto sieht.
	Share(ctx context.Context, user dto.ID, folders []dto.ID) error
	Revoke(ctx context.Context, user dto.ID) error
	// Holder nennt das Konto, dem ein Token gehört.
	Holder(ctx context.Context, token string) (dto.ID, error)
}

// Fehler beim Verbinden. ErrKey sagt Fremden nicht, woran es liegt.
var (
	ErrKey     = errors.New("Der Schlüssel ist ungültig, abgelaufen oder zurückgezogen")
	ErrNoPeer  = errors.New("Das dürfen nur Server, die mit einem Schlüssel verbunden sind")
	errPaired  = errors.New("Mit diesem Server besteht schon eine Verbindung. Bitte sie erst auf beiden Seiten trennen")
	errDropped = errors.New("Die Verbindung wurde dort getrennt. Es braucht einen neuen Schlüssel")
	errClock   = errors.New("Die Uhren der beiden Server gehen zu weit auseinander")
	errOldPeer = errors.New("Der andere Server versteht keine Schlüssel. Bei einem Original-Jellyfin geht es mit Benutzer und Passwort")
	errOwnURL  = errors.New("Die Adresse dieses Servers fehlt")
	errAnswer  = errors.New("Der Server hat nicht wie erwartet geantwortet")
)

// Refused meldet, ob ein Fehler von Accept eine Ablehnung ist, deren Text der andere Server sehen darf.
func Refused(err error) bool {
	return slices.ContainsFunc([]error{ErrKey, errSelf, errPaired, errDropped, errClock, errAnswer}, func(x error) bool { return errors.Is(err, x) })
}

const (
	keyPrefix  = "instant-"
	clockSkew  = 10 * time.Minute
	inviteLife = 10 * time.Minute
	settingURL = "pair.url"     // Adresse, unter der andere diesen Server erreichen
	settingOut = "pair.removed" // getrennte Server → Zeitpunkt; der Verbund bringt sie nicht wieder
)

type pairing struct {
	mu     sync.Mutex // Konten anlegen und Listen ändern
	nonces map[string]time.Time
	waits  map[string]int // Server des Verbunds, auf deren Meldung dieser wartet
}

// secretKey ist der Inhalt eines Schlüssels.
type secretKey struct {
	id     string
	secret []byte
	url    string
}

func (k secretKey) String() string {
	id, _ := hex.DecodeString(k.id)
	return keyPrefix + base64.RawURLEncoding.EncodeToString(slices.Concat(id, k.secret, []byte(k.url)))
}

// parseKey liest einen Schlüssel. Umbrüche aus Nachrichtenprogrammen stören nicht.
func parseKey(t string) (k secretKey, err error) {
	t = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, t)
	rest, ok := strings.CutPrefix(t, keyPrefix)
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if !ok || err != nil || len(b) <= 48 || len(b) > 2048 {
		return k, errors.New("Das ist kein vollständiger Schlüssel")
	}
	k = secretKey{hex.EncodeToString(b[:16]), b[16:48], ""}
	k.url, err = CleanURL(string(b[48:]))
	return k, err
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// cipherFor leitet für eine Anfrage und eine Richtung einen eigenen Schlüssel ab.
func cipherFor(secret, nonce []byte, direction string) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, secret, nonce, "instant-server pair "+direction, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}

func sealBox(secret, nonce []byte, direction string, v any) ([]byte, error) {
	a, err := cipherFor(secret, nonce, direction)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return a.Seal(nil, nil, b, nil), nil
}

func openBox(secret, nonce, box []byte, direction string, into any) error {
	a, err := cipherFor(secret, nonce, direction)
	if err != nil {
		return err
	}
	b, err := a.Open(nil, nil, box, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

// PairRequest ist, was ein Server beim Einlösen schickt, PairAnswer die Antwort. Lesbar ist nur die Kennung des Schlüssels.
type (
	PairRequest struct {
		Key        string
		Nonce, Box []byte
	}
	PairAnswer struct{ Box []byte }
)

// hello stellt einen Server vor und enthält seinen Zugang für den anderen.
type hello struct {
	Time                    time.Time
	ServerId, Name, Version string
	Url                     string `json:",omitempty"`
	UserId                  dto.ID
	UserName, Token         string
	Current                 string `json:",omitempty"` // bisheriger Zugang beim anderen, wenn eine Verbindung nur erneuert wird
	Group                   bool   `json:",omitempty"`
	Warning                 string `json:",omitempty"`
}

func (s *Service) self() string {
	if s.Name != nil {
		return label(s.Name())
	}
	return label("")
}

// label macht einen fremden Namen anzeigbar.
func label(t string) string {
	t = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, t))
	if r := []rune(t); len(r) > 60 {
		t = strings.TrimSpace(string(r[:60]))
	}
	return cmp.Or(t, "Jellyfin")
}

func keyID(serverID string) dto.ID { return dto.MD5ID("instant-server:" + serverID) }

// OwnLibraries sind die Bibliotheken, die diesem Server selbst gehören.
func (s *Service) OwnLibraries(ctx context.Context) ([]*store.Item, error) {
	l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindCollectionFolder}}, store.Load{})
	return slices.DeleteFunc(l, func(i *store.Item) bool { _, _, there := i.Remote(); return there }), err
}

// folders sind die Kennungen zu einer Freigabe. Bibliotheken dritter Server sind nie dabei.
func (s *Service) folders(ctx context.Context, w store.Shared) ([]dto.ID, error) {
	own, err := s.OwnLibraries(ctx)
	l := []dto.ID{}
	for _, i := range own {
		if w.All || slices.Contains(w.Folders, i.ID) {
			l = append(l, i.ID)
		}
	}
	slices.SortFunc(l, func(a, b dto.ID) int { return strings.Compare(a.String(), b.String()) })
	return l, err
}

// OwnURL ist die Adresse, unter der andere Server diesen erreichen; leer, solange sie niemand angegeben hat.
func (s *Service) OwnURL(ctx context.Context) (string, error) {
	return s.Store.Setting(ctx, settingURL)
}

func (s *Service) setOwnURL(ctx context.Context, t string) (string, error) {
	if strings.TrimSpace(t) == "" {
		return "", errOwnURL
	}
	u, err := CleanURL(t)
	if err != nil {
		return "", err
	}
	return u, s.Store.SetSetting(ctx, settingURL, u)
}

// KeyOptions sind die Angaben zu einem neuen Schlüssel.
type KeyOptions struct {
	Url   string
	Hours int
	Group bool
	store.Shared
}

// CreateKey erzeugt einen Schlüssel für beliebig viele Server. Seinen Text gibt es nur dieses eine Mal.
func (s *Service) CreateKey(ctx context.Context, o KeyOptions) (string, *store.PairKey, error) {
	if o.Hours < 1 || o.Hours > 366*24 {
		return "", nil, errors.New("Ein Schlüssel gilt mindestens eine Stunde und höchstens ein Jahr")
	}
	u, err := s.setOwnURL(ctx, o.Url)
	if err != nil {
		return "", nil, err
	}
	k := &store.PairKey{URL: u, Group: o.Group, Shared: o.Shared, Expires: dto.At(time.Now().Add(time.Duration(o.Hours) * time.Hour))}
	text, err := s.addKey(ctx, k)
	return text, k, err
}

func (s *Service) addKey(ctx context.Context, k *store.PairKey) (string, error) {
	k.ID, k.Secret, k.Created = hex.EncodeToString(random(16)), random(32), dto.Now()
	return secretKey{k.ID, k.Secret, k.URL}.String(), s.Store.AddPairKey(ctx, k)
}

func (s *Service) peers(ctx context.Context, match func(p *store.Peer) bool) (*store.Peer, error) {
	l, err := s.Store.Peers(ctx)
	if n := slices.IndexFunc(l, match); err == nil && n >= 0 {
		return l[n], nil
	}
	return nil, err
}

func (s *Service) peer(ctx context.Context, serverID string) (*store.Peer, error) {
	return s.peers(ctx, func(p *store.Peer) bool { return p.ServerID == serverID })
}

// PeerOf nennt den Server, dem ein Konto gehört; nil bei gewöhnlichen Benutzern.
func (s *Service) PeerOf(ctx context.Context, u *store.User) (*store.Peer, error) {
	if u == nil {
		return nil, nil
	}
	return s.peers(ctx, func(p *store.Peer) bool { return p.UserID == u.ID })
}

// grant gibt einem Server einen Zugang hier oder erneuert ihn. fresh heißt, dass es vorher keinen gab.
func (s *Service) grant(ctx context.Context, serverID, name string, group bool, w store.Shared) (h hello, fresh bool, err error) {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	p, err := s.peer(ctx, serverID)
	if err != nil {
		return h, false, err
	}
	if fresh = p == nil; fresh {
		p = &store.Peer{ServerID: serverID, Created: dto.Now()}
	}
	p.Name, p.Group, p.All = name, group, w.All
	if p.Folders, err = s.folders(ctx, w); err != nil {
		return h, fresh, err
	}
	u, token, err := s.Host.Grant(ctx, p.UserID, name, "instant-"+serverID+"-"+hex.EncodeToString(random(4)), p.Folders)
	if err != nil {
		return h, fresh, err
	}
	p.UserID = u.ID
	h = hello{Time: time.Now(), ServerId: s.ServerID, Name: s.self(), Version: s.Version, UserId: u.ID, UserName: u.Name, Token: token, Group: group}
	return h, fresh, s.Store.SavePeer(ctx, p)
}

// revoke entzieht einem Server den Zugang hier.
func (s *Service) revoke(ctx context.Context, serverID string) error {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	p, err := s.peer(ctx, serverID)
	if err != nil {
		return err
	}
	if p != nil {
		if err := s.Host.Revoke(ctx, p.UserID); err != nil {
			return err
		}
	}
	return s.Store.DeletePeer(ctx, serverID)
}

func (s *Service) removed(ctx context.Context) (map[string]time.Time, error) {
	m := map[string]time.Time{}
	t, err := s.Store.Setting(ctx, settingOut)
	if err != nil || t == "" {
		return m, err
	}
	return m, json.Unmarshal([]byte(t), &m)
}

// markRemoved hält fest, dass ein Server getrennt wurde (out) oder wieder dazugehört.
func (s *Service) markRemoved(ctx context.Context, serverID string, out bool) error {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	m, err := s.removed(ctx)
	if err != nil {
		return err
	}
	if _, there := m[serverID]; !there && !out {
		return nil
	}
	if delete(m, serverID); out {
		m[serverID] = time.Now().UTC()
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, settingOut, string(b))
}

// adopt übernimmt den Zugang, den der andere Server ausgestellt hat.
func adopt(x *store.RemoteServer, serverID string, h hello) {
	x.ID, x.ServerID, x.Instant = keyID(serverID), serverID, true
	x.Name, x.Version = cmp.Or(x.Name, label(h.Name)), label(h.Version)
	x.Token, x.UserID, x.UserName, x.LastError = h.Token, h.UserId, label(h.UserName), ""
}

func (s *Service) keep(ctx context.Context, x *store.RemoteServer) error {
	if err := s.Store.SaveRemoteServer(ctx, x); err != nil {
		return err
	}
	return s.reload(ctx)
}

func checkHello(h hello) (serverID string, err error) {
	id, err := dto.ParseID(h.ServerId)
	if err != nil || id.IsEmpty() || h.UserId.IsEmpty() || h.Token == "" || len(h.Token) > 256 {
		return "", errAnswer
	}
	return id.String(), nil
}

// Accept beantwortet das Einlösen eines Schlüssels, den dieser Server ausgestellt hat.
func (s *Service) Accept(ctx context.Context, in PairRequest) (a PairAnswer, err error) {
	keys, err := s.Store.PairKeys(ctx)
	if err != nil {
		return a, err
	}
	n := slices.IndexFunc(keys, func(k *store.PairKey) bool { return k.ID == in.Key })
	if n < 0 || len(in.Nonce) != 32 {
		return a, ErrKey
	}
	k := keys[n]
	var h hello
	if err := openBox(k.Secret, in.Nonce, in.Box, "request", &h); err != nil {
		return a, ErrKey
	}
	if d := time.Since(h.Time).Abs(); d > clockSkew {
		return a, errClock
	}
	if !s.once(in.Nonce) {
		return a, ErrKey
	}
	serverID, err := checkHello(h)
	switch {
	case err != nil:
		return a, err
	case serverID == s.ServerID:
		return a, errSelf
	case k.ForServer != "" && k.ForServer != serverID:
		return a, ErrKey
	}
	address, err := CleanURL(h.Url)
	if err != nil {
		return a, errAnswer
	}
	if out, err := s.removed(ctx); err != nil {
		return a, err
	} else if t, ok := out[serverID]; ok && !k.Created.After(t) {
		return a, errDropped
	}
	x := &store.RemoteServer{Mode: ModeAuto, Enabled: true, Created: dto.Now()}
	if old := s.Server(keyID(serverID)); old != nil {
		// Eine Kennung ist kein Geheimnis: Wer eine Verbindung übernehmen will, die schon funktioniert hat, muss ihren Zugang haben.
		if !old.LastSync.IsZero() {
			if ok, err := s.holds(ctx, serverID, h.Current); err != nil {
				return a, err
			} else if !ok {
				return a, errPaired
			}
		}
		c := *old
		x = &c
	}
	if ok, err := s.Store.UsePairKey(ctx, k.ID); err != nil {
		return a, err
	} else if !ok {
		return a, ErrKey
	}
	own, _, err := s.grant(ctx, serverID, label(h.Name), k.Group && h.Group, k.Shared)
	if err != nil {
		return a, err
	}
	// Der bisherige Zugang gilt weiter, bis der andere den neuen benutzt: Diese Antwort kann verloren gehen.
	if err := s.Host.Settle(ctx, own.UserId, own.Token, h.Current); err != nil {
		return a, err
	}
	x.URL = address
	adopt(x, serverID, h)
	if err := s.reach(ctx, x); err != nil { // Die Verbindung bleibt trotzdem: Der Abgleich versucht es immer wieder
		x.LastError = err.Error()
		own.Warning = "Er erreicht diesen Server nicht unter " + address + ". Solange das so ist, erscheinen die Bibliotheken von hier dort nicht."
	}
	if err := s.keep(ctx, x); err != nil {
		return a, err
	}
	if err := s.markRemoved(ctx, serverID, false); err != nil {
		return a, err
	}
	s.Log.Info("Server mit Schlüssel verbunden", "server", x.Name, "adresse", x.URL)
	s.SyncLater(x.ID)
	a.Box, err = sealBox(k.Secret, in.Nonce, "answer", own)
	return a, err
}

func (s *Service) holds(ctx context.Context, serverID, token string) (bool, error) {
	p, err := s.peer(ctx, serverID)
	if err != nil || p == nil || token == "" {
		return false, err
	}
	u, err := s.Host.Holder(ctx, token)
	return u == p.UserID, err
}

// once meldet, ob diese Anfrage zum ersten Mal kommt.
func (s *Service) once(nonce []byte) bool {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	now := time.Now()
	for n, t := range s.pair.nonces {
		if now.Sub(t) > 2*clockSkew {
			delete(s.pair.nonces, n)
		}
	}
	_, seen := s.pair.nonces[string(nonce)]
	if s.pair.nonces == nil {
		s.pair.nonces = map[string]time.Time{}
	}
	s.pair.nonces[string(nonce)] = now
	return !seen
}

// reach prüft, ob unter der Adresse der richtige Server antwortet und den Zugang annimmt.
func (s *Service) reach(ctx context.Context, x *store.RemoteServer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := *x
	i, err := s.identify(ctx, &c)
	if err != nil {
		return err
	}
	if id, _ := dto.ParseID(i.Id); id.String() != x.ServerID {
		return errors.New("Unter der Adresse antwortet ein anderer Server")
	}
	x.Libraries, err = s.libraries(ctx, x)
	return err
}

// JoinOptions sind die Angaben beim Einlösen eines Schlüssels.
type JoinOptions struct {
	Key, Url string
	Group    bool // auch mit den übrigen Servern des Verbunds verbinden
	store.Shared
}

// Joined ist das Ergebnis je Server.
type Joined struct{ Name, Error, Warning string }

// Join löst einen Schlüssel ein und verbindet diesen Server danach mit dem übrigen Verbund.
func (s *Service) Join(ctx context.Context, o JoinOptions) ([]Joined, error) {
	k, err := parseKey(o.Key)
	if err != nil {
		return nil, err
	}
	if _, err := s.setOwnURL(ctx, o.Url); err != nil {
		return nil, err
	}
	x, warning, err := s.join(ctx, k, o.Group, o.Shared)
	if err != nil {
		return nil, err
	}
	l := []Joined{{Name: x.Name, Warning: warning}}
	if o.Group {
		l = append(l, s.meet(ctx, x, true)...)
	}
	return l, nil
}

func (s *Service) join(ctx context.Context, k secretKey, group bool, w store.Shared) (x *store.RemoteServer, warning string, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	own, err := s.OwnURL(ctx)
	if err != nil {
		return nil, "", err
	}
	if own == "" {
		return nil, "", errOwnURL
	}
	x = &store.RemoteServer{URL: k.url, Mode: ModeAuto, Enabled: true, Created: dto.Now()}
	i, err := s.identify(ctx, x)
	if err != nil {
		return nil, "", err
	}
	id, _ := dto.ParseID(i.Id)
	serverID := id.String()
	switch {
	case serverID == s.ServerID:
		return nil, "", errSelf
	case !x.Instant:
		return nil, "", errOldPeer
	}
	current := ""
	if old := s.Server(keyID(serverID)); old != nil {
		if old.URL != x.URL { // sonst ginge der bisherige Zugang an eine fremde Adresse
			return nil, "", errPaired
		}
		c := *old
		x, current = &c, old.Token
	}
	h, fresh, err := s.grant(ctx, serverID, label(i.ServerName), group, w)
	if err != nil {
		return nil, "", err
	}
	h.Url, h.Current = own, current
	a, err := s.present(ctx, x.URL, k, h)
	if err == nil {
		var there string
		if there, err = checkHello(a); err == nil && there != serverID {
			err = errAnswer
		}
	}
	if err != nil {
		if fresh {
			_ = s.revoke(context.WithoutCancel(ctx), serverID)
		}
		return nil, "", err
	}
	if group && !a.Group { // der andere hat diesen Schlüssel nicht für den Verbund ausgestellt
		if p, err := s.peer(ctx, serverID); err == nil && p != nil {
			p.Group = false
			if err := s.Store.SavePeer(ctx, p); err != nil {
				return nil, "", err
			}
		}
	}
	if err := s.Host.Settle(ctx, h.UserId, h.Token); err != nil {
		return nil, "", err
	}
	adopt(x, serverID, a)
	if x.Libraries, err = s.libraries(ctx, x); err != nil {
		x.LastError = err.Error()
	}
	if err := s.keep(ctx, x); err != nil {
		return nil, "", err
	}
	if err := s.markRemoved(ctx, serverID, false); err != nil {
		return nil, "", err
	}
	s.Log.Info("Server mit Schlüssel verbunden", "server", x.Name, "adresse", x.URL)
	s.SyncLater(x.ID)
	return x, shorten(a.Warning), nil
}

func shorten(t string) string {
	if t == "" {
		return ""
	}
	if r := []rune(t); len(r) > 400 {
		t = string(r[:400])
	}
	return t
}

// present schickt die Vorstellung und liest die Antwort. Nur wer das Geheimnis kennt, kann sie lesbar verfassen.
func (s *Service) present(ctx context.Context, address string, k secretKey, h hello) (a hello, err error) {
	nonce := random(32)
	box, err := sealBox(k.secret, nonce, "request", h)
	if err != nil {
		return a, err
	}
	var r PairAnswer
	if err := s.call(ctx, &store.RemoteServer{URL: address}, "POST", "/Instant/Pair", nil, PairRequest{k.id, nonce, box}, &r, ""); err != nil {
		var e *StatusError
		if errors.As(err, &e) && e.Text != "" {
			return a, errors.New(shorten(e.Text))
		}
		return a, err
	}
	if err := openBox(k.secret, nonce, r.Box, "answer", &a); err != nil {
		return a, errors.New("Der andere Server kennt den Schlüssel nicht")
	}
	return a, nil
}

// Member ist ein Server des Verbunds, wie ihn ein anderer nennt.
type Member struct{ ServerId, Name string }

// Members nennt einem Server des Verbunds die übrigen.
func (s *Service) Members(ctx context.Context, caller *store.Peer) ([]Member, error) {
	l := []Member{}
	if !caller.Group {
		return l, nil
	}
	all, err := s.Store.Peers(ctx)
	for _, p := range all {
		if p.Group && p.ServerID != caller.ServerID && s.Server(keyID(p.ServerID)) != nil {
			l = append(l, Member{p.ServerID, p.Name})
		}
	}
	return l, err
}

type keyText struct{ Key string }

// Introduce macht caller mit einem anderen Server des Verbunds bekannt: Der stellt dafür einen Schlüssel aus.
func (s *Service) Introduce(ctx context.Context, caller *store.Peer, serverID string) (string, error) {
	p, err := s.peer(ctx, serverID)
	x := s.Server(keyID(serverID))
	if err != nil {
		return "", err
	}
	if !caller.Group || p == nil || !p.Group || x == nil {
		return "", ErrUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var k keyText
	err = s.call(ctx, x, "POST", "/Instant/Peers/"+caller.ServerID+"/Invite", nil, struct{}{}, &k, "")
	return k.Key, err
}

// Invite stellt auf Bitte eines Servers des Verbunds einen Schlüssel aus, der nur für serverID und nur einmal gilt. Der Neue sieht hier dasselbe wie der Bittende.
func (s *Service) Invite(ctx context.Context, caller *store.Peer, serverID string) (string, error) {
	out, err := s.removed(ctx)
	if err != nil {
		return "", err
	}
	_, gone := out[serverID]
	if x := s.Server(keyID(serverID)); !caller.Group || gone || serverID == s.ServerID || x != nil && !x.LastSync.IsZero() {
		return "", ErrUnknown
	}
	u, err := s.OwnURL(ctx)
	if err != nil {
		return "", err
	}
	if u == "" {
		return "", errOwnURL
	}
	return s.addKey(ctx, &store.PairKey{URL: u, ForServer: serverID, MaxUses: 1, Group: true, Shared: caller.Shared, Expires: dto.At(time.Now().Add(inviteLife))})
}

// meet verbindet diesen Server mit allen Servern des Verbunds, die x kennt und dieser noch nicht. first: gerade beigetreten. Später, wenn ein Server beim Beitritt
// nicht erreichbar war, fängt der mit der kleineren Kennung an, damit sich nicht beide zugleich verbinden; bleibt der still, versucht es der andere.
func (s *Service) meet(ctx context.Context, x *store.RemoteServer, first bool) []Joined {
	p, err := s.peer(ctx, x.ServerID)
	if err != nil || p == nil || !p.Group {
		return nil
	}
	var r struct{ Members []Member }
	if err := s.call(ctx, x, "GET", "/Instant/Peers", nil, nil, &r, ""); err != nil {
		s.Log.Debug("Verbund nicht abgefragt", "server", x.Name, "fehler", err)
		return nil
	}
	out, err := s.removed(ctx)
	if err != nil {
		return nil
	}
	var l []Member
	for _, m := range r.Members[:min(len(r.Members), 100)] {
		id, err := dto.ParseID(m.ServerId)
		if err != nil {
			continue
		}
		m = Member{id.String(), label(m.Name)}
		if _, gone := out[m.ServerId]; gone || m.ServerId == s.ServerID || s.Server(keyID(m.ServerId)) != nil {
			continue
		}
		if !first && s.ServerID > m.ServerId && s.wait(m.ServerId) {
			continue
		}
		l = append(l, m)
	}
	found := make([]Joined, len(l))
	g := errgroup.Group{}
	g.SetLimit(4)
	for n, m := range l {
		g.Go(func() error {
			found[n] = Joined{Name: m.Name}
			err := rescue.Call(s.Log, "Verbinden mit "+m.Name, func() error {
				var k keyText
				err := s.call(ctx, x, "POST", "/Instant/Peers/"+url.PathEscape(m.ServerId)+"/Introduce", nil, struct{}{}, &k, "")
				if err != nil {
					return err
				}
				key, err := parseKey(k.Key)
				if err != nil {
					return err
				}
				_, found[n].Warning, err = s.join(ctx, key, true, p.Shared)
				return err
			})
			if err != nil {
				found[n].Error = err.Error()
				s.Log.Debug("Server des Verbunds nicht verbunden", "server", m.Name, "über", x.Name, "fehler", err)
			}
			return nil
		})
	}
	_ = g.Wait()
	return found
}

func (s *Service) wait(serverID string) bool {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	if s.pair.waits == nil {
		s.pair.waits = map[string]int{}
	}
	s.pair.waits[serverID]++
	return s.pair.waits[serverID] < 4
}

// tend hält Freigaben aktuell und vervollständigt den Verbund; läuft mit jedem Abgleich.
func (s *Service) tend(ctx context.Context) error {
	l, err := s.Store.Peers(ctx)
	if err != nil {
		return err
	}
	for _, p := range l {
		if err := s.refreshShare(ctx, p); err != nil {
			return err
		}
	}
	for _, p := range l {
		if x := s.Server(keyID(p.ServerID)); p.Group && x != nil && x.Enabled {
			s.meet(ctx, x, false)
		}
	}
	return ctx.Err()
}

// refreshShare gibt neue Bibliotheken frei, wenn der andere Server alle sehen soll. Hat der Administrator die Rechte am Konto selbst geändert, gilt seine Auswahl.
func (s *Service) refreshShare(ctx context.Context, p *store.Peer) error {
	if !p.All {
		return nil
	}
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	u, err := s.Store.User(ctx, p.UserID)
	if err != nil || u == nil {
		return err
	}
	now, err := s.folders(ctx, store.Shared{All: true})
	if err != nil {
		return err
	}
	set := func(l []dto.ID) map[dto.ID]bool {
		m := map[dto.ID]bool{}
		for _, id := range l {
			m[id] = true
		}
		return m
	}
	same := func(a, b []dto.ID) bool {
		x, y := set(a), set(b)
		return len(x) == len(y) && !slices.ContainsFunc(a, func(id dto.ID) bool { return !y[id] })
	}
	// Gelöschte Bibliotheken verschwinden von selbst aus den Rechten und sind keine Entscheidung.
	then := slices.DeleteFunc(slices.Clone(p.Folders), func(id dto.ID) bool {
		return !slices.Contains(now, id) && !slices.Contains(u.Policy.EnabledFolders, id)
	})
	if u.Policy.EnableAllFolders || len(u.Policy.BlockedMediaFolders) > 0 || !same(u.Policy.EnabledFolders, then) {
		p.All, p.Folders = false, slices.Clone(u.Policy.EnabledFolders)
		return s.Store.SavePeer(ctx, p)
	}
	if same(now, p.Folders) {
		return nil
	}
	if err := s.Host.Share(ctx, p.UserID, now); err != nil {
		return err
	}
	p.Folders = now
	return s.Store.SavePeer(ctx, p)
}

// Leave trennt auf Wunsch des anderen Servers. Seine Titel verschwinden im Hintergrund, denn vorher muss ein laufender Abgleich enden. Den Vermerk über die
// Trennung führt der andere: Mit einem gültigen Schlüssel darf er wiederkommen.
func (s *Service) Leave(ctx context.Context, caller *store.Peer) error {
	if err := s.revoke(ctx, caller.ServerID); err != nil {
		return err
	}
	s.Log.Info("Verbindung vom anderen Server getrennt", "server", caller.Name)
	if x := s.Server(keyID(caller.ServerID)); x != nil {
		s.background(func(ctx context.Context) {
			if err := s.forget(ctx, x); err != nil && ctx.Err() == nil {
				s.Log.Error("Titel eines getrennten Servers nicht entfernt", "server", x.Name, "fehler", err)
			}
		})
	}
	return nil
}

// part meldet dem anderen Server, dass die Verbindung endet. Gelingt das nicht, nimmt er sie hier trotzdem nicht mehr wahr: Sein Zugang ist schon weg.
func (s *Service) part(ctx context.Context, x *store.RemoteServer) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var e *StatusError
	if err := s.call(ctx, x, "POST", "/Instant/Peers/Leave", nil, struct{}{}, nil, ""); errors.As(err, &e) && e.Status != http.StatusUnauthorized {
		_ = s.call(ctx, x, "POST", "/Sessions/Logout", nil, nil, nil, "")
	}
}
