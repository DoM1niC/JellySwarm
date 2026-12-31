package remote

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Caller ist der Client hinter einer Anfrage.
type Caller struct {
	Token    string // sein Zugang hier; ersetzt in Adressen den dieses Servers beim anderen
	DeviceID string
	IP       netip.Addr
	Local    bool // aus dem Heimnetz
	Secure   bool // über https, dann muss auch der andere Server https sprechen
	Peer     bool // selbst ein Server
	User     *store.User
	// BitrateLimit gilt für Clients außerhalb des Heimnetzes; 0 = keine Grenze.
	BitrateLimit int
}

// ErrLoop: Zwei Server würden sich gegenseitig fragen.
var ErrLoop = errors.New("der Titel gehört einem dritten Server")

// ErrGone: Der andere Server gibt den Titel nicht heraus.
var ErrGone = errors.New("Titel ist auf dem anderen Server nicht verfügbar")

// play merkt sich eine laufende Wiedergabe, damit sie dort weiterläuft und am Ende aufgeräumt wird.
type play struct {
	server dto.ID
	device string
	pinged time.Time
	until  time.Time
}

type plays struct {
	mu      sync.Mutex
	m       map[string]*play     // PlaySessionId → Wiedergabe
	tickets map[string]ticket    // Server, Titel und Client → Karte
	blocked map[string]time.Time // Server und Client → so lange nur durch diesen Server
}

type ticket struct {
	Ticket, Id string
	Expires    time.Time
}

func (p *plays) init() {
	p.m, p.tickets, p.blocked = map[string]*play{}, map[string]ticket{}, map[string]time.Time{}
}

// prune verwirft Abgelaufenes; mu ist gehalten.
func (p *plays) prune(now time.Time) {
	for k, x := range p.m {
		if now.After(x.until) {
			delete(p.m, k)
		}
	}
	for k, x := range p.tickets {
		if now.After(x.Expires) {
			delete(p.tickets, k)
		}
	}
	for k, t := range p.blocked {
		if now.After(t) {
			delete(p.blocked, k)
		}
	}
}

func (s *Service) remember(id string, x *store.RemoteServer, device string) {
	if id == "" {
		return
	}
	now := time.Now()
	s.plays.mu.Lock()
	defer s.plays.mu.Unlock()
	s.plays.prune(now)
	s.plays.m[id] = &play{server: x.ID, device: device, pinged: now, until: now.Add(12 * time.Hour)}
}

// playback hält Umwandlungen auf dem anderen Server am Leben, solange hier jemand zusieht, und beendet sie danach.
func (s *Service) playback(e event.Playback) {
	s.plays.mu.Lock()
	p := s.plays.m[e.PlaySessionID]
	if p == nil {
		s.plays.mu.Unlock()
		return
	}
	now := time.Now()
	stopped := e.Kind == event.PlaybackStopped
	if stopped {
		delete(s.plays.m, e.PlaySessionID)
	} else if now.Sub(p.pinged) < 20*time.Second {
		s.plays.mu.Unlock()
		return
	}
	p.pinged, p.until = now, now.Add(12*time.Hour)
	c := *p
	s.plays.mu.Unlock()
	s.background(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if stopped {
			s.stopEncoding(ctx, c, e.PlaySessionID)
		} else if x := s.Server(c.server); x != nil {
			_ = s.call(ctx, x, "POST", "/Sessions/Playing/Ping", url.Values{"playSessionId": {e.PlaySessionID}}, nil, nil, "")
		}
	})
}

func (s *Service) stopEncoding(ctx context.Context, p play, id string) {
	if x := s.Server(p.server); x != nil {
		_ = s.call(ctx, x, "DELETE", "/Videos/ActiveEncodings", url.Values{"deviceId": {p.device}, "playSessionId": {id}}, nil, nil, "")
	}
}

// StopEncoding beendet die Umwandlung einer Wiedergabe, falls sie auf einem anderen Server läuft.
func (s *Service) StopEncoding(ctx context.Context, playSessionID string) {
	s.plays.mu.Lock()
	var c play
	p := s.plays.m[playSessionID]
	if p != nil {
		c = *p
	}
	s.plays.mu.Unlock()
	if p != nil {
		s.stopEncoding(ctx, c, playSessionID)
	}
}

// Active meldet, ob die Wiedergabe über einen verbundenen Server läuft.
func (s *Service) Active(playSessionID string) bool {
	s.plays.mu.Lock()
	defer s.plays.mu.Unlock()
	return s.plays.m[playSessionID] != nil
}

// origin sucht Server und Kennung eines Eintrags.
func (s *Service) origin(i *store.Item, c Caller) (*store.RemoteServer, dto.ID, error) {
	server, key, ok := i.Remote()
	id, err := dto.ParseID(key)
	x := s.Server(server)
	if !ok || err != nil || x == nil || !x.Enabled {
		return nil, id, ErrGone
	}
	if c.Peer {
		return nil, id, ErrLoop
	}
	return x, id, nil
}

// there übersetzt eine Kennung von hier in die des anderen Servers; unbekannte bleiben, wie sie sind.
func (s *Service) there(ctx context.Context, x *store.RemoteServer, t string) string {
	id, err := dto.ParseID(t)
	if err != nil {
		return t
	}
	if l, err := s.Store.RemoteLink(ctx, id); err == nil && l != nil && l.Server == x.ID && !strings.Contains(l.Key, ":") {
		return l.Key
	}
	return t
}

// here ist die Umkehrung von there.
func (s *Service) here(ctx context.Context, x *store.RemoteServer, t string) string {
	id, err := dto.ParseID(t)
	if err != nil {
		return t
	}
	n := localID(x, id.String())
	if l, err := s.Store.RemoteLink(ctx, n); err == nil && l != nil {
		return n.String()
	}
	return t
}

// PlaybackInfo fragt den anderen Server und stellt die Antwort so um, dass alle Adressen wieder hierher führen.
func (s *Service) PlaybackInfo(ctx context.Context, i *store.Item, in dto.PlaybackInfoDto, c Caller) (*dto.PlaybackInfoResponse, error) {
	x, id, err := s.origin(i, c)
	if err != nil {
		return nil, err
	}
	in.UserId, in.LiveStreamId, in.MediaSourceId = &x.UserID, "", s.there(ctx, x, in.MediaSourceId)
	restrict(&in, i, c)
	var a dto.PlaybackInfoResponse
	if err := s.call(ctx, x, "POST", "/Items/"+id.String()+"/PlaybackInfo", url.Values{"userId": {x.UserID.String()}}, in, &a, c.DeviceID); err != nil {
		var e *StatusError
		if errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusForbidden) {
			return nil, ErrGone
		}
		return nil, err
	}
	s.remember(a.PlaySessionId, x, s.device(c.DeviceID))
	for n := range a.MediaSources {
		q := &a.MediaSources[n]
		remoteID := cmp.Or(q.Id, id.String())
		q.Id = s.here(ctx, x, q.Id)
		q.Path = itemAddress(x, dto.MustID(idOr(remoteID, id)), q.Path, q.Container)
		q.EncoderPath, q.OpenToken, q.LiveStreamId = "", "", ""
		if q.IsRemote { // eine Netzadresse hinter dem anderen Server erreicht der Client nur über ihn
			q.IsRemote, q.Protocol, q.RequiredHttpHeaders = false, dto.MediaProtocolFile, map[string]string{}
		}
		q.TranscodingUrl = s.inbound(ctx, x, q.TranscodingUrl, c.Token)
		for k := range q.MediaStreams {
			m := &q.MediaStreams[k]
			if m.Path != "" {
				m.Path = address(x, "/Items/"+idOr(remoteID, id)+"/"+cmp.Or(url.PathEscape(fileName(m.Path)), "spur"))
			}
			if !dto.V(m.IsExternalUrl) {
				m.DeliveryUrl = s.inbound(ctx, x, m.DeliveryUrl, c.Token)
			}
		}
		for k := range q.MediaAttachments {
			q.MediaAttachments[k].DeliveryUrl = s.inbound(ctx, x, q.MediaAttachments[k].DeliveryUrl, c.Token)
		}
	}
	return &a, nil
}

func idOr(t string, id dto.ID) string {
	if v, err := dto.ParseID(t); err == nil {
		return v.String()
	}
	return id.String()
}

// restrict wendet die Rechte des Benutzers hier an; der andere Server kennt nur den gemeinsamen Zugang.
func restrict(in *dto.PlaybackInfoDto, i *store.Item, c Caller) {
	limit := 0
	if !c.Local {
		limit = c.BitrateLimit
	}
	if u := c.User; u != nil {
		if !c.Local && u.Policy.RemoteClientBitrateLimit > 0 {
			limit = u.Policy.RemoteClientBitrateLimit
		}
		if i.IsAudio() && !u.Policy.EnableAudioPlaybackTranscoding || !i.IsAudio() && !u.Policy.EnableVideoPlaybackTranscoding && !u.Policy.EnableAudioPlaybackTranscoding {
			in.EnableTranscoding = dto.P(false)
		}
		if !i.IsAudio() && !u.Policy.EnablePlaybackRemuxing && !u.Policy.EnableVideoPlaybackTranscoding {
			in.EnableDirectStream, in.EnableTranscoding = dto.P(false), dto.P(false)
		}
	}
	if limit > 0 && (in.MaxStreamingBitrate == nil || *in.MaxStreamingBitrate > limit) {
		in.MaxStreamingBitrate = &limit
	}
}

func isKey(k string) bool { return strings.EqualFold(k, "ApiKey") || strings.EqualFold(k, "api_key") }

// query baut die Parameter einer Adresse um: value bekommt Name und Wert und liefert den neuen Wert, false lässt ihn weg.
// Die Reihenfolge bleibt, denn manche Clients vergleichen Adressen.
func query(raw string, value func(k, v string) (string, bool)) string {
	var b strings.Builder
	for p := range strings.SplitSeq(raw, "&") {
		k, v, eq := strings.Cut(p, "=")
		if k == "" {
			continue
		}
		name, e1 := url.QueryUnescape(k)
		old, e2 := url.QueryUnescape(v)
		if e1 != nil || e2 != nil {
			continue
		}
		n, ok := value(name, old)
		if !ok {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		if eq {
			b.WriteByte('=')
		}
		if n == old {
			b.WriteString(v)
		} else {
			b.WriteString(url.QueryEscape(n))
		}
	}
	return b.String()
}

func join(path, query string) string {
	if query == "" {
		return path
	}
	return path + "?" + query
}

// inbound stellt eine Adresse des anderen Servers auf diesen um: Kennungen, Zugang und Rechnername. Führt sie woandershin, kommt nichts zurück.
func (s *Service) inbound(ctx context.Context, x *store.RemoteServer, t, token string) string {
	if t == "" {
		return ""
	}
	u, err := url.Parse(t)
	if err != nil || u.Opaque != "" || u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" || (u.Scheme != "") != (u.Host != "") {
		return ""
	}
	p := u.EscapedPath()
	if u.Host != "" {
		b, err := url.Parse(x.URL)
		if err != nil || !strings.EqualFold(b.Host, u.Host) {
			return ""
		}
		p = strings.TrimPrefix(p, b.EscapedPath())
	}
	if strings.HasPrefix(p, "//") {
		return "" // Browser lesen das als Rechnername
	}
	parts := strings.Split(p, "/")
	for n := range parts {
		parts[n] = s.here(ctx, x, parts[n])
	}
	return join(strings.Join(parts, "/"), query(u.RawQuery, func(k, v string) (string, bool) {
		switch {
		case isKey(k):
			return token, token != ""
		case strings.EqualFold(k, "MediaSourceId"), strings.EqualFold(k, "ItemId"):
			return s.here(ctx, x, v), true
		}
		return v, true
	}))
}

// outbound ist die Adresse einer Anfrage auf dem anderen Server, ohne Zugang. path ist der Weg ohne die Basis dieses Servers.
func (s *Service) outbound(ctx context.Context, x *store.RemoteServer, path, raw string) string {
	parts := strings.Split(path, "/")
	for n := range parts {
		parts[n] = s.there(ctx, x, parts[n])
	}
	return join(strings.Join(parts, "/"), query(raw, func(k, v string) (string, bool) {
		switch {
		case isKey(k):
			return "", false
		case strings.EqualFold(k, "userId"):
			return x.UserID.String(), true
		case strings.EqualFold(k, "mediaSourceId"), strings.EqualFold(k, "itemId"):
			return s.there(ctx, x, v), true
		}
		return v, true
	}))
}

// Kind sagt, was eine Anfrage liefert.
type Kind int

const (
	Small    Kind = iota // Untertitel, Vorschaubilder, Liedtexte: immer durch diesen Server
	Segment              // Abschnitte und Listen einer laufenden Umwandlung: folgen dem Weg, auf dem sie begonnen hat
	Static               // die Datei, wie sie ist, für jeden abrufbar, der die Kennung hat
	Playlist             // Einstieg in HLS
	Stream               // fortlaufende Umwandlung oder Herunterladen
)

// Serve beantwortet eine Anfrage nach Inhalten eines übernommenen Eintrags. path ist der Weg ohne die Basis dieses Servers.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, i *store.Item, path string, kind Kind, c Caller) error {
	ctx := r.Context()
	x, id, err := s.origin(i, c)
	if err != nil {
		return err
	}
	target := s.outbound(ctx, x, path, r.URL.RawQuery)
	if kind == Static || kind == Playlist || kind == Stream {
		if to := s.direct(ctx, x, id, target, kind, c); to != "" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, to, http.StatusFound)
			return nil
		}
	}
	return s.proxy(w, r, x, target, c)
}

// direct liefert die Adresse, unter der sich der Client selbst bedienen kann, oder nichts.
func (s *Service) direct(ctx context.Context, x *store.RemoteServer, id dto.ID, target string, kind Kind, c Caller) string {
	if x.Mode == ModeProxy || !x.Instant && kind != Static {
		return "" // Beim Original bräuchte der Client dafür den Zugang dieses Servers, und den bekommt er nie
	}
	base := x.PublicURL
	if base == "" {
		u, err := url.Parse(x.URL)
		if err != nil {
			return ""
		}
		if !c.Local && !s.reachable(ctx, u.Hostname()) {
			return ""
		}
		base = x.URL
	}
	if c.Secure && !strings.HasPrefix(base, "https://") {
		return "" // Browser verweigern das
	}
	client := x.ID.String() + "|" + c.IP.String()
	if x.Mode == ModeAuto {
		s.plays.mu.Lock()
		until := s.plays.blocked[client]
		s.plays.mu.Unlock()
		if time.Now().Before(until) {
			return ""
		}
	}
	if !x.Instant {
		return base + target
	}
	t, err := s.ticket(ctx, x, id, client, c)
	if err != nil {
		s.Log.Warn("Keine Karte vom verbundenen Server, die Wiedergabe läuft über diesen", "server", x.Name, "fehler", err)
		return ""
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	return base + target + sep + "ApiKey=" + url.QueryEscape(t)
}

// ticket holt eine Karte, mit der ein Client genau diesen einen Titel abspielen darf.
func (s *Service) ticket(ctx context.Context, x *store.RemoteServer, id dto.ID, client string, c Caller) (string, error) {
	key := client + "|" + id.String() + "|" + dto.MD5ID(c.Token+"|"+c.DeviceID+"|"+x.Token).String() // mit unserem Zugang dort endet auch die Karte
	now := time.Now()
	s.plays.mu.Lock()
	s.plays.prune(now)
	t, ok := s.plays.tickets[key]
	s.plays.mu.Unlock()
	if ok && t.Expires.Sub(now) > 4*time.Hour {
		return t.Ticket, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.call(ctx, x, "POST", "/Instant/Tickets", url.Values{"userId": {x.UserID.String()}}, map[string]string{"ItemId": id.String()}, &t, c.DeviceID); err != nil {
		return "", err
	}
	if t.Ticket == "" || !t.Expires.After(now) {
		return "", errors.New("leere Antwort")
	}
	s.plays.mu.Lock()
	s.plays.tickets[key] = t
	s.plays.mu.Unlock()
	if x.Mode == ModeAuto {
		s.background(func(ctx context.Context) { s.checkTicket(ctx, x, t, key, client) })
	}
	return t.Ticket, nil
}

// checkTicket fragt nach, ob der Client beim anderen Server angekommen ist. Wenn nicht, geht es für ihn eine Stunde lang durch diesen.
func (s *Service) checkTicket(ctx context.Context, x *store.RemoteServer, t ticket, key, client string) {
	select {
	case <-time.After(8 * time.Second):
	case <-ctx.Done():
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var a struct{ Used bool }
	if err := s.call(ctx, x, "GET", "/Instant/Tickets/"+url.PathEscape(t.Id), nil, nil, &a, ""); err != nil || a.Used {
		return
	}
	s.Log.Info("Ein Client erreicht den verbundenen Server nicht selbst, die Wiedergabe läuft über diesen", "server", x.Name)
	s.plays.mu.Lock()
	defer s.plays.mu.Unlock()
	delete(s.plays.tickets, key)
	s.plays.blocked[client] = time.Now().Add(time.Hour)
}

var reach struct {
	sync.Mutex
	m map[string]reached
}

type reached struct {
	ok    bool
	until time.Time
}

// reachable ist publicHost mit Gedächtnis.
func (s *Service) reachable(ctx context.Context, host string) bool {
	now := time.Now()
	reach.Lock()
	r, ok := reach.m[host]
	reach.Unlock()
	if ok && now.Before(r.until) {
		return r.ok
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r = reached{publicHost(ctx, host), now.Add(10 * time.Minute)}
	reach.Lock()
	defer reach.Unlock()
	if reach.m == nil || len(reach.m) > 100 {
		reach.m = map[string]reached{}
	}
	reach.m[host] = r
	return r.ok
}

// Kopfzeilen, die ein Proxy weiterreicht.
var (
	forward  = []string{"Accept", "Range", "If-Range", "If-None-Match", "If-Modified-Since"}
	backward = []string{"Content-Range", "Accept-Ranges", "Etag", "Last-Modified", "Cache-Control", "Expires", "Retry-After"}
)

// contentTypes sind neben Video, Audio und Schriften die Typen, unter denen Inhalte des anderen Servers hier erscheinen dürfen.
var contentTypes = map[string]bool{
	"image/jpeg": true, "image/jpg": true, "image/png": true, "image/webp": true, "image/gif": true, "image/avif": true, "image/bmp": true, "image/heic": true, "image/heif": true, "image/tiff": true,
	"text/vtt": true, "text/plain": true, "text/x-ssa": true, "text/x-ass": true, "text/srt": true, "application/x-subrip": true, "application/ttml+xml": true,
	"application/json": true, "text/json": true, "application/vnd.apple.mpegurl": true, "application/x-mpegurl": true,
	"application/mp4": true, "application/ogg": true, "application/vnd.ms-opentype": true, "application/x-truetype-font": true, "application/x-font-ttf": true,
}

// contentType liefert den Typ einer Antwort des anderen Servers. Unbekanntes wird zu Binärdaten, denn es erschiene unter der Adresse dieses Servers.
func contentType(v string) string {
	t, p, err := mime.ParseMediaType(v)
	if err != nil || !contentTypes[t] && !strings.HasPrefix(t, "video/") && !strings.HasPrefix(t, "audio/") && !strings.HasPrefix(t, "font/") {
		return "application/octet-stream"
	}
	if c := p["charset"]; c != "" {
		if v := mime.FormatMediaType(t, map[string]string{"charset": c}); v != "" {
			return v
		}
	}
	return t
}

const maxText = 16 << 20 // Listen und JSON, die umgeschrieben werden

// proxy reicht eine Anfrage durch.
func (s *Service) proxy(w http.ResponseWriter, r *http.Request, x *store.RemoteServer, target string, c Caller) error {
	path, raw, _ := strings.Cut(target, "?")
	req, err := s.request(r.Context(), x, r.Method, path, nil, nil, c.DeviceID)
	if err != nil {
		return err
	}
	req.URL.RawQuery = raw
	for _, k := range forward {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := s.media.Do(req)
	if err != nil {
		if r.Context().Err() != nil {
			return r.Context().Err()
		}
		return netError(err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &StatusError{Status: res.StatusCode, Path: path} // nicht an den Client: Er würde sich hier abmelden
	case http.StatusNotFound:
		return ErrGone
	}
	if n := res.StatusCode / 100; n != 2 && n != 4 && n != 5 && res.StatusCode != http.StatusNotModified {
		return &StatusError{Status: res.StatusCode, Path: path}
	}
	h := w.Header()
	for _, k := range backward {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	typ, body := contentType(res.Header.Get("Content-Type")), bufio.NewReader(res.Body)
	if b, _ := body.Peek(7); string(b) == "#EXTM3U" { // Player erkennen eine Liste daran, nicht am Typ
		typ = "application/vnd.apple.mpegurl"
	}
	if res.StatusCode != http.StatusNotModified {
		h.Set("Content-Type", typ)
	}
	list := strings.Contains(typ, "mpegurl")
	if res.StatusCode/100 == 2 && r.Method != http.MethodHead && (list || strings.Contains(typ, "json")) {
		b, err := io.ReadAll(io.LimitReader(body, maxText+1))
		if err != nil || len(b) > maxText {
			return errors.Join(errors.New("Antwort des anderen Servers unvollständig"), err)
		}
		if list {
			token := ""
			if hasKey(r.URL.RawQuery) {
				token = c.Token
			}
			b = s.playlist(r.Context(), x, b, token)
		} else {
			b = s.ids(r.Context(), x, b)
		}
		h.Del("Etag")
		h.Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(res.StatusCode)
		_, err = w.Write(b)
		return ignore(err)
	}
	if res.ContentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead {
		return nil
	}
	return ignore(pump(w, body, res.ContentLength < 0))
}

func hasKey(raw string) bool {
	found := false
	query(raw, func(k, v string) (string, bool) { found = found || isKey(k) && v != ""; return v, true })
	return found
}

// ignore: Sind die Kopfzeilen draußen, lässt sich ein Abbruch nicht mehr melden.
func ignore(error) error { return nil }

var buffers = sync.Pool{New: func() any { b := make([]byte, 256<<10); return &b }}

// pump kopiert; bei unbekannter Länge (laufende Umwandlung) geht jedes Stück sofort hinaus.
func pump(w http.ResponseWriter, r io.Reader, flush bool) error {
	b := buffers.Get().(*[]byte)
	defer buffers.Put(b)
	if !flush {
		_, err := io.CopyBuffer(struct{ io.Writer }{w}, r, *b)
		return err
	}
	c := http.NewResponseController(w)
	for {
		n, err := r.Read(*b)
		if n > 0 {
			if _, e := w.Write((*b)[:n]); e != nil {
				return e
			}
			_ = c.Flush()
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

var (
	uriAttribute = regexp.MustCompile(`URI="([^"]*)"`)
	uriName      = regexp.MustCompile(`(?i)uri\s*=`)
	// listTags sind die Zeilen einer Liste ohne Adressen und die, deren Adressen playlist kennt. Andere, etwa Variablen und Verweise auf
	// weitere Rechner, fallen weg.
	listTags = regexp.MustCompile(`^#(?:EXTM3U|EXTINF|EXT-X-(?:VERSION|TARGETDURATION|MEDIA-SEQUENCE|DISCONTINUITY|DISCONTINUITY-SEQUENCE|ENDLIST|PLAYLIST-TYPE|` +
		`ALLOW-CACHE|INDEPENDENT-SEGMENTS|START|BYTERANGE|PROGRAM-DATE-TIME|GAP|BITRATE|MAP|KEY|SESSION-KEY|STREAM-INF|MEDIA|I-FRAME-STREAM-INF|` +
		`I-FRAMES-ONLY|IMAGE-STREAM-INF|IMAGES-ONLY|TILES))(?::|\s*$)`)
)

// playlist stellt die Adressen in einer m3u8-Liste um. Sie sind relativ und führen dadurch wieder hierher; ihnen fehlt nur der Zugang. Was
// woandershin führt, fällt weg.
func (s *Service) playlist(ctx context.Context, x *store.RemoteServer, b []byte, token string) []byte {
	fix := func(t string) string {
		t = s.inbound(ctx, x, t, "")
		if token == "" || t == "" {
			return t
		}
		if strings.Contains(t, "?") {
			return t + "&ApiKey=" + url.QueryEscape(token)
		}
		return t + "?ApiKey=" + url.QueryEscape(token)
	}
	var out bytes.Buffer
	out.Grow(len(b) + len(b)/4)
	for line := range bytes.Lines(b) {
		t := strings.TrimRight(string(line), "\r\n")
		switch {
		case t == "":
		case t[0] == '#':
			if !listTags.MatchString(t) || uriName.MatchString(uriAttribute.ReplaceAllString(t, "")) {
				continue
			}
			foreign := false
			t = uriAttribute.ReplaceAllStringFunc(t, func(m string) string {
				a := fix(m[5 : len(m)-1])
				foreign = foreign || a == ""
				return `URI="` + a + `"`
			})
			if foreign {
				continue
			}
		default:
			if t = fix(strings.TrimSpace(t)); t == "" {
				continue
			}
		}
		out.WriteString(t)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

var idPattern = regexp.MustCompile(`"(?:[0-9a-fA-F]{32}|[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12})"`)

// ids ersetzt in einer kurzen JSON-Antwort die Kennungen übernommener Einträge.
func (s *Service) ids(ctx context.Context, x *store.RemoteServer, b []byte) []byte {
	seen := map[string]string{}
	return idPattern.ReplaceAllFunc(b, func(m []byte) []byte {
		t := string(m[1 : len(m)-1])
		n, ok := seen[t]
		if !ok {
			n = s.here(ctx, x, t)
			seen[t] = n
		}
		return []byte(`"` + n + `"`)
	})
}
