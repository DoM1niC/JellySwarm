// Package remote verbindet diesen Server mit anderen Jellyfin-Servern: Ihre Bibliotheken erscheinen hier als eigene, die Wiedergabe kommt
// vom anderen Server, auf Wunsch direkt oder durch diesen hindurch.
//
// sync.go gleicht den Bestand ab, item.go übersetzt Einträge, play.go gibt sie wieder.
package remote

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Betriebsarten der Wiedergabe.
const (
	ModeAuto   = "auto"   // direkt, wenn der Client den anderen Server erreichen kann, sonst durch diesen
	ModeDirect = "direct" // direkt, wo immer es geht
	ModeProxy  = "proxy"  // immer durch diesen Server
)

// PeerHeader trägt die Kennung des fragenden Servers. Wer sie sendet, bekommt keine Bibliotheken dritter Server, damit keine Kreise entstehen.
const PeerHeader = "X-Instant-Server"

// Prefix ist der Anfang der Platzhalter-Adressen übernommener Einträge und Bilder. „invalid“ ist reserviert, dorthin führt nie eine Verbindung.
const Prefix = "https://instant.invalid/"

// Deps sind die Dienste, die der Verbund braucht.
type Deps struct {
	Config   *config.Manager
	Store    *store.Store
	Library  *library.Service
	Bus      *event.Bus
	Log      *slog.Logger
	ServerID string
	Version  string
	Name     func() string
}

// Service verwaltet die verbundenen Server.
type Service struct {
	Deps
	api, media *http.Client

	mu      sync.RWMutex
	servers []*store.RemoteServer
	any     atomic.Bool

	busy sync.Map // dto.ID → *sync.Mutex, ein Abgleich je Server
	held sync.Map // dto.ID → bool, siehe Sync

	Host Host // gesetzt, bevor der Server Anfragen annimmt
	pair pairing

	plays plays
	base  context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup
}

// New lädt die verbundenen Server.
func New(ctx context.Context, d Deps) (*Service, error) {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Service{Deps: d}
	s.base, s.stop = context.WithCancel(context.Background())
	transport := func(plain bool) *http.Transport {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		t.MaxIdleConnsPerHost, t.DisableCompression = 32, plain
		t.ResponseHeaderTimeout = 2 * time.Minute // so lange kann eine Umwandlung bis zum ersten Abschnitt brauchen
		return t
	}
	s.api = &http.Client{Transport: transport(false), Timeout: 5 * time.Minute, CheckRedirect: sameHost}
	s.media = &http.Client{Transport: transport(true), CheckRedirect: sameHost}
	s.plays.init()
	if err := s.reload(ctx); err != nil {
		return nil, err
	}
	if d.Library != nil {
		d.Library.FetchVia(Prefix, s.picture)
	}
	event.On(d.Bus, s.playback)
	return s, nil
}

// Close beendet laufende Abgleiche.
func (s *Service) Close() {
	s.stop()
	s.wg.Wait()
	s.api.CloseIdleConnections()
	s.media.CloseIdleConnections()
}

func (s *Service) background(f func(ctx context.Context)) {
	if s.base.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer rescue.Log(s.Log, "Verbindung zu einem anderen Server")
		f(s.base)
	}()
}

// sameHost folgt nur Weiterleitungen auf demselben Rechner: Der Zugang gehört nicht an fremde Adressen.
func sameHost(r *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("zu viele Weiterleitungen")
	}
	if !strings.EqualFold(r.URL.Hostname(), via[0].URL.Hostname()) || via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
		return fmt.Errorf("Weiterleitung zu einer anderen Adresse (%s)", r.URL.Host)
	}
	if a := via[0].Header.Get("Authorization"); a != "" {
		r.Header.Set("Authorization", a)
	}
	return nil
}

func (s *Service) reload(ctx context.Context) error {
	l, err := s.Store.RemoteServers(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.servers = l
	s.mu.Unlock()
	s.any.Store(len(l) > 0)
	return nil
}

// Servers liefert alle verbundenen Server; die Werte nicht verändern.
func (s *Service) Servers() []*store.RemoteServer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.servers)
}

// Server sucht einen verbundenen Server.
func (s *Service) Server(id dto.ID) *store.RemoteServer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, x := range s.servers {
		if x.ID == id {
			return x
		}
	}
	return nil
}

// Owns meldet, ob ein Eintrag einem verbundenen Server gehört.
func (s *Service) Owns(id dto.ID) bool {
	if !s.any.Load() || id.IsEmpty() {
		return false
	}
	l, err := s.Store.RemoteLink(s.base, id)
	if err != nil {
		s.Log.Error("Herkunft eines Eintrags nicht lesbar", "eintrag", id, "fehler", err)
	}
	return l != nil
}

// change ändert die gespeicherten Angaben eines Servers.
func (s *Service) change(ctx context.Context, id dto.ID, do func(x *store.RemoteServer)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := slices.IndexFunc(s.servers, func(x *store.RemoteServer) bool { return x.ID == id })
	if n < 0 {
		return ErrUnknown
	}
	x := *s.servers[n]
	x.Libraries = slices.Clone(x.Libraries)
	do(&x)
	if err := s.Store.SaveRemoteServer(ctx, &x); err != nil {
		return err
	}
	s.servers = slices.Clone(s.servers)
	s.servers[n] = &x
	return nil
}

// Fehler, deren Text der Administrator sieht.
var (
	ErrUnknown = errors.New("Diesen Server gibt es nicht")
	errSelf    = errors.New("Das ist dieser Server selbst")
	errTwice   = errors.New("Mit diesem Server besteht schon eine Verbindung")
)

// StatusError ist eine Fehlerantwort des anderen Servers.
type StatusError struct {
	Status int
	Path   string
	Text   string // Begründung bei 400, sonst leer
}

func (e *StatusError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Der andere Server nimmt den Zugang nicht mehr an, bitte neu anmelden"
	case http.StatusForbidden:
		return "Dem Benutzer fehlt auf dem anderen Server das Recht dazu"
	}
	return fmt.Sprintf("Der andere Server antwortet mit %d (%s)", e.Status, e.Path)
}

// request baut eine Anfrage an einen Server. device unterscheidet Clients, damit ihre Umwandlungen dort getrennt bleiben.
func (s *Service) request(ctx context.Context, x *store.RemoteServer, method, path string, q url.Values, body io.Reader, device string) (*http.Request, error) {
	u := strings.TrimRight(x.URL, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	r, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	r.Header.Set("Authorization", s.authorization(x.Token, device))
	r.Header.Set("User-Agent", "InstantServer/"+s.Version)
	r.Header.Set(PeerHeader, s.ServerID)
	return r, nil
}

func (s *Service) authorization(token, device string) string {
	name := "Instant Server"
	if s.Name != nil {
		name = cmp.Or(s.Name(), name)
	}
	h := fmt.Sprintf(`MediaBrowser Client="Instant Server", Device="%s", DeviceId="%s", Version="%s"`, url.QueryEscape(name), s.device(device), s.Version)
	if token != "" {
		h += fmt.Sprintf(`, Token="%s"`, url.QueryEscape(token))
	}
	return h
}

// device ist die Gerätekennung dieses Servers beim anderen, je Client eine eigene.
func (s *Service) device(client string) string {
	if client == "" {
		return "instant-" + s.ServerID
	}
	return "instant-" + s.ServerID + "-" + dto.MD5ID(client).String()[:12]
}

const maxAnswer = 64 << 20

// call schickt eine Anfrage und liest die JSON-Antwort nach into.
func (s *Service) call(ctx context.Context, x *store.RemoteServer, method, path string, q url.Values, body, into any, device string) error {
	var src io.Reader
	if body != nil {
		b, err := dto.Encode(body, false)
		if err != nil {
			return err
		}
		src = bytes.NewReader(b)
	}
	r, err := s.request(ctx, x, method, path, q, src, device)
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Accept", "application/json")
	res, err := s.api.Do(r)
	if err != nil {
		return netError(err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		e := &StatusError{Status: res.StatusCode, Path: path}
		if res.StatusCode == http.StatusBadRequest {
			_ = json.Unmarshal(b, &e.Text)
		}
		return e
	}
	if into == nil {
		return nil
	}
	// encoding/json statt dto.Decode: Ein neueres Jellyfin darf Werte kennen, die es hier noch nicht gibt.
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(into); err != nil {
		return fmt.Errorf("Antwort des anderen Servers nicht lesbar (%s): %w", path, err)
	}
	return nil
}

// netError lässt die Adresse weg: Sie kann einen Schlüssel enthalten.
func netError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	for u := (*url.Error)(nil); errors.As(err, &u); {
		err = u.Err
	}
	return fmt.Errorf("Der andere Server ist nicht erreichbar: %w", err)
}

// CleanURL prüft eine eingegebene Adresse und bringt sie in Form.
func CleanURL(t string) (string, error) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", errors.New("Adresse fehlt")
	}
	if !strings.Contains(t, "://") {
		t = "https://" + t
	}
	u, err := url.Parse(t)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("Die Adresse ist ungültig, erwartet wird zum Beispiel https://filme.example.org")
	}
	p := strings.TrimRight(u.Path, "/")
	for _, end := range []string{"/web/index.html", "/web"} {
		p = strings.TrimSuffix(p, end)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + p, nil
}

type publicInfo struct{ Id, ServerName, Version, ProductName string }

// identify fragt einen Server, wer er ist und ob er mit derselben Software läuft.
func (s *Service) identify(ctx context.Context, x *store.RemoteServer) (publicInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	open := *x
	open.Token = "" // auch ein falscher Zugang soll hier keine Rolle spielen
	var i publicInfo
	if err := s.call(ctx, &open, "GET", "/System/Info/Public", nil, nil, &i, ""); err != nil {
		var e *StatusError
		if errors.As(err, &e) {
			return i, errors.New("Unter dieser Adresse antwortet kein Jellyfin-Server")
		}
		return i, err
	}
	if _, err := dto.ParseID(i.Id); err != nil {
		return i, errors.New("Unter dieser Adresse antwortet kein Jellyfin-Server")
	}
	var info struct{ Version string }
	x.Instant = s.call(ctx, &open, "GET", "/Instant/Info", nil, nil, &info, "") == nil && info.Version != ""
	return i, nil
}

// Login sind die Angaben zum Verbinden. Entweder Benutzer und Passwort oder ein API-Schlüssel, dann gelten die Rechte von Username.
type Login struct {
	Name, Url, PublicUrl, Mode string
	Username, Password, ApiKey string
}

// Connect verbindet einen Server oder meldet sich bei einem schon verbundenen neu an. Das Passwort wird nicht gespeichert.
func (s *Service) Connect(ctx context.Context, id dto.ID, l Login) (*store.RemoteServer, error) {
	x := &store.RemoteServer{Mode: ModeAuto, Enabled: true, Created: dto.Now()}
	if !id.IsEmpty() {
		old := s.Server(id)
		if old == nil {
			return nil, ErrUnknown
		}
		c := *old
		x = &c
	}
	var err error
	if x.URL, err = CleanURL(cmp.Or(l.Url, x.URL)); err != nil {
		return nil, err
	}
	if err := apply(x, l.PublicUrl, l.Mode); err != nil {
		return nil, err
	}
	i, err := s.identify(ctx, x)
	if err != nil {
		return nil, err
	}
	serverID, _ := dto.ParseID(i.Id)
	if i.Id == s.ServerID || serverID.String() == s.ServerID {
		return nil, errSelf
	}
	n := keyID(serverID.String())
	if id.IsEmpty() && s.Server(n) != nil {
		return nil, errTwice
	}
	if !id.IsEmpty() && n != id {
		return nil, errors.New("Unter dieser Adresse antwortet ein anderer Server als bisher")
	}
	x.ID, x.ServerID, x.Version = n, serverID.String(), i.Version
	x.Name = cmp.Or(strings.TrimSpace(l.Name), x.Name, i.ServerName, "Jellyfin")
	if err := s.login(ctx, x, l); err != nil {
		return nil, err
	}
	x.LastError = ""
	if x.Libraries, err = s.libraries(ctx, x); err != nil {
		return nil, err
	}
	if err := s.Store.SaveRemoteServer(ctx, x); err != nil {
		return nil, err
	}
	if err := s.reload(ctx); err != nil {
		return nil, err
	}
	s.SyncLater(x.ID)
	return x, nil
}

func apply(x *store.RemoteServer, public, mode string) (err error) {
	if x.PublicURL = strings.TrimSpace(public); x.PublicURL != "" {
		if x.PublicURL, err = CleanURL(public); err != nil {
			return err
		}
	}
	switch mode {
	case "":
	case ModeAuto, ModeDirect, ModeProxy:
		x.Mode = mode
	default:
		return errors.New("unbekannte Art der Wiedergabe")
	}
	return nil
}

func (s *Service) login(ctx context.Context, x *store.RemoteServer, l Login) error {
	if l.ApiKey == "" {
		if l.Username == "" {
			return errors.New("Benutzername fehlt")
		}
		x.Token = ""
		var a struct {
			AccessToken string
			User        struct {
				Id   dto.ID
				Name string
			}
		}
		err := s.call(ctx, x, "POST", "/Users/AuthenticateByName", nil, map[string]string{"Username": l.Username, "Pw": l.Password}, &a, "")
		var e *StatusError
		if errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden || e.Status == http.StatusBadRequest) {
			return errors.New("Benutzername oder Passwort sind auf dem anderen Server falsch")
		}
		if err != nil {
			return err
		}
		if a.AccessToken == "" || a.User.Id.IsEmpty() {
			return errors.New("Die Anmeldung beim anderen Server ist gescheitert")
		}
		x.Token, x.UserID, x.UserName = a.AccessToken, a.User.Id, a.User.Name
		return nil
	}
	x.Token = strings.TrimSpace(l.ApiKey)
	var users []struct {
		Id     dto.ID
		Name   string
		Policy struct{ IsAdministrator, IsDisabled bool }
	}
	if err := s.call(ctx, x, "GET", "/Users", nil, nil, &users, ""); err != nil {
		var e *StatusError
		if errors.As(err, &e) && e.Status == http.StatusUnauthorized {
			return errors.New("Der andere Server kennt diesen API-Schlüssel nicht")
		}
		return err
	}
	for _, u := range users {
		if !u.Policy.IsDisabled && (l.Username == "" && u.Policy.IsAdministrator || l.Username != "" && strings.EqualFold(u.Name, l.Username)) {
			x.UserID, x.UserName = u.Id, u.Name
			return nil
		}
	}
	return errors.New("Diesen Benutzer gibt es auf dem anderen Server nicht")
}

// Settings sind die Angaben, die sich ohne neue Anmeldung ändern lassen. nil bleibt, wie es ist.
type Settings struct {
	Name, Url, PublicUrl, Mode *string
	Enabled                    *bool
	Libraries                  []LibrarySettings
}

// LibrarySettings bestimmt, ob und unter welchem Namen eine Bibliothek hier erscheint.
type LibrarySettings struct {
	Id     dto.ID
	Title  string
	Hidden bool
}

// Update ändert Einstellungen und gleicht danach ab.
func (s *Service) Update(ctx context.Context, id dto.ID, e Settings) error {
	x := s.Server(id)
	if x == nil {
		return ErrUnknown
	}
	n := *x
	if e.Url != nil {
		u, err := CleanURL(*e.Url)
		if err != nil {
			return err
		}
		if u != n.URL {
			n.URL = u
			if i, err := s.identify(ctx, &n); err != nil {
				return err
			} else if o, _ := dto.ParseID(i.Id); o.String() != n.ServerID {
				return errors.New("Unter dieser Adresse antwortet ein anderer Server als bisher")
			}
		}
	}
	if err := apply(&n, dto.V(cmp.Or(e.PublicUrl, &n.PublicURL)), dto.V(e.Mode)); err != nil {
		return err
	}
	if err := s.change(ctx, id, func(x *store.RemoteServer) {
		x.URL, x.PublicURL, x.Mode, x.Instant = n.URL, n.PublicURL, n.Mode, n.Instant
		if e.Name != nil && strings.TrimSpace(*e.Name) != "" {
			x.Name = strings.TrimSpace(*e.Name)
		}
		if e.Enabled != nil {
			x.Enabled = *e.Enabled
		}
		for _, l := range e.Libraries {
			for k := range x.Libraries {
				if x.Libraries[k].ID == l.Id {
					x.Libraries[k].Title, x.Libraries[k].Hidden = strings.TrimSpace(l.Title), l.Hidden
				}
			}
		}
	}); err != nil {
		return err
	}
	s.SyncLater(id)
	return nil
}

// Remove trennt die Verbindung und entfernt alles, was von diesem Server stammt. Wiedergabestände kehren beim Wiederverbinden zurück.
func (s *Service) Remove(ctx context.Context, id dto.ID) error {
	x := s.Server(id)
	if x == nil {
		return ErrUnknown
	}
	if err := s.markRemoved(ctx, x.ServerID, true); err != nil {
		return err
	}
	if err := s.revoke(ctx, x.ServerID); err != nil {
		return err
	}
	if err := s.forget(ctx, x); err != nil {
		return err
	}
	s.background(func(ctx context.Context) { s.part(ctx, x) })
	return nil
}

// forget entfernt die Verbindung und alles, was von diesem Server stammt.
func (s *Service) forget(ctx context.Context, x *store.RemoteServer) error {
	defer s.lock(x.ID)()
	if err := s.drop(ctx, x, func(string) bool { return true }); err != nil {
		return err
	}
	if err := s.Store.DeleteRemoteServer(ctx, x.ID); err != nil {
		return err
	}
	return s.reload(ctx)
}

// address ist die Platzhalter-Adresse von etwas auf dem anderen Server. Sie bleibt gültig, wenn sich dessen Adresse ändert, und verrät sie nicht.
func address(x *store.RemoteServer, path string) string {
	return Prefix + x.ID.String() + path
}

// resolve findet zu einer Platzhalter-Adresse den Server und den Weg dort.
func (s *Service) resolve(address string) (*store.RemoteServer, *url.URL) {
	rest, ok := strings.CutPrefix(address, Prefix)
	server, path, _ := strings.Cut(rest, "/")
	id, err := dto.ParseID(server)
	if !ok || err != nil {
		return nil, nil
	}
	u, err := url.Parse("/" + path)
	if err != nil {
		return nil, nil
	}
	return s.Server(id), u
}

// publicHost meldet, ob ein Rechnername von überall erreichbar aussieht.
func publicHost(ctx context.Context, host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return publicAddr(a)
	}
	l, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return err == nil && len(l) > 0 && !slices.ContainsFunc(l, func(a netip.Addr) bool { return !publicAddr(a) })
}

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}
