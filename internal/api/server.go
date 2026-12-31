// Package api ist die HTTP-Schnittstelle von Jellyfin 12.4: Wege und Typen kommen aus deren OpenAPI-Beschreibung (routes_gen.go, internal/dto).
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/syncplay"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// Version ist die Jellyfin-Version, als die sich der Server Clients gegenüber ausgibt. Viele Clients prüfen sie.
const Version = "12.4.0"

// Deps sind die Dienste, auf die die Handler zugreifen.
type Deps struct {
	Config       *config.Manager
	Store        *store.Store
	Net          *network.Manager
	Bus          *event.Bus
	Tasks        *tasks.Manager
	Library      *library.Service
	Sessions     *session.Manager
	SyncPlay     *syncplay.Manager
	Login        *auth.Service
	LDAP         *auth.LDAP
	SSO          *auth.SSO
	QuickConnect *auth.QuickConnect
	Media        *media.Service
	Present      *present.Service
	Probe        *probe.Service
	Online       *online.Set
	Transcode    *transcode.Service
	Images       *images.Processor
	LiveTV       *livetv.Service
	Remote       *remote.Service
	Stats        *stats.Service
	Log          *slog.Logger

	Restart  func() // Neustart und Beenden auf Wunsch eines Administrators
	Shutdown func()
}

// Server nimmt HTTP-Anfragen an.
type Server struct {
	Deps
	ID          string // SystemId
	routes      *node
	ops         map[string]Handler
	similarSeen similarCache
	tickets     tickets
	shared      shareCache
	elsewhere   remotePlayback // Titel verbundener Server
	extra       http.Handler   // alles außerhalb der API (/web, /sso, …), gesetzt in web.go
}

// New baut die Wege auf. Wege ohne Handler antworten mit 501.
func New(d Deps) (*Server, error) {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Server{Deps: d, routes: &node{}, ops: map[string]Handler{}}
	var err error
	if s.ID, err = serverID(filepath.Join(d.Config.Data(), "device.txt")); err != nil {
		return nil, err
	}
	if d.Present != nil && d.Present.Scope == nil {
		d.Present.Scope = func(ctx context.Context, u *store.User) ([]dto.ID, error) {
			f := store.NewQuery(u)
			err := s.allLibraries(ctx, f)
			return f.TopParentIDs, err
		}
	}
	if s.LiveTV == nil { // ohne Tuner gibt es nur leere Antworten
		s.LiveTV = livetv.New(livetv.Deps{Config: d.Config, Store: d.Store, Bus: d.Bus, Log: d.Log, Version: Version, View: s.liveView})
	}
	s.register()
	s.extra = s.web()
	for _, l := range [][]ContractRoute{contract, legacy} {
		for _, x := range l {
			if err := s.routes.add(&route{ContractRoute: x, handle: s.handler(x)}); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// Name ist der eingestellte Servername, ersatzweise der Rechnername.
func (s *Server) Name() string {
	if n := s.Config.Server().ServerName; n != "" {
		return n
	}
	n, _ := os.Hostname()
	return n
}

// serverID liest die Kennung des Servers oder legt sie an (DeviceId des Originals).
func serverID(datei string) (string, error) {
	b, err := os.ReadFile(datei)
	if err == nil {
		t := strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff"))
		if _, err := dto.ParseID(t); err == nil {
			return t, nil
		}
		return "", fmt.Errorf("%s enthält keine gültige Kennung", datei)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	id := dto.NewID().String()
	return id, config.WriteSecret(datei, []byte(id))
}

// on verknüpft den Namen einer Operation mit ihrem Handler.
func (s *Server) on(op string, h Handler) {
	if s.ops[op] != nil {
		panic("Handler doppelt: " + op)
	}
	s.ops[op] = h
}

func (s *Server) handler(r ContractRoute) Handler {
	if h := s.ops[r.Operation]; h != nil {
		return h
	}
	if r.Method == http.MethodHead {
		for _, x := range contract {
			if x.Method == http.MethodGet && x.Path == r.Path && s.ops[x.Operation] != nil {
				return s.ops[x.Operation]
			}
		}
	}
	return func(c *Ctx) error { return &Error{Status: http.StatusNotImplemented, Text: "Nicht umgesetzt"} }
}

func (s *Server) cors(w http.ResponseWriter, r *http.Request) (fertig bool) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	h := w.Header()
	hosts := s.Config.Server().CorsHosts
	switch {
	case len(hosts) == 0 || len(hosts) == 1 && hosts[0] == "*":
		h.Set("Access-Control-Allow-Origin", "*")
	default:
		h.Add("Vary", "Origin")
		for _, x := range hosts {
			if strings.EqualFold(strings.TrimRight(x, "/"), origin) {
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Allow-Credentials", "true")
			}
		}
	}
	if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
		return false
	}
	if h.Get("Access-Control-Allow-Origin") != "" {
		h.Set("Access-Control-Allow-Methods", r.Header.Get("Access-Control-Request-Method"))
		if k := r.Header.Get("Access-Control-Request-Headers"); k != "" {
			h.Set("Access-Control-Allow-Headers", k)
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// ServeHTTP beantwortet eine Anfrage.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := &Ctx{W: w, R: r, S: s, start: time.Now(), Client: s.Net.ClientOf(r)}
	pfad := r.URL.EscapedPath()
	if basis := network.BasePath(s.Config.Network()); basis != "" {
		escaped := (&url.URL{Path: basis}).EscapedPath()
		switch {
		case strings.EqualFold(pfad, "/health"), strings.EqualFold(pfad, "/health/"):
			http.Redirect(w, r, basis+"/health", http.StatusFound)
			return
		case len(pfad) <= len(escaped)+1 || !strings.EqualFold(pfad[:len(escaped)], escaped) || pfad[len(escaped)] != '/':
			http.Redirect(w, r, basis+"/web/", http.StatusFound)
			return
		}
		pfad = pfad[len(escaped):]
		r2 := *r
		u := *r.URL
		u.Path, u.RawPath = strings.TrimPrefix(u.Path, u.Path[:min(len(basis), len(u.Path))]), ""
		if u.EscapedPath() != pfad {
			u.RawPath = pfad
		}
		r2.URL = &u
		c.R, r = &r2, &r2
	}
	if s.cors(w, r) {
		return
	}
	if s.extra != nil && s.outside(pfad) {
		s.extra.ServeHTTP(w, r)
		return
	}
	s.dispatch(c, pfad)
}

// outside meldet Pfade, die nicht zur API gehören: Web-Oberfläche, SSO und Startseite.
func (s *Server) outside(pfad string) bool {
	p := strings.ToLower(pfad)
	if strings.HasPrefix(p, "/web/configurationpage") {
		return false
	}
	return p == "/" || p == "/web" || strings.HasPrefix(p, "/web/") || p == "/admin" || strings.HasPrefix(p, "/admin/") || p == "/app" || strings.HasPrefix(p, "/app/") || strings.HasPrefix(p, "/sso/") || strings.HasPrefix(p, "/ldap/") || p == "/robots.txt" || p == "/favicon.ico" || strings.HasPrefix(p, "/api-docs")
}

func (s *Server) dispatch(c *Ctx, pfad string) {
	defer func() {
		switch x := recover().(type) {
		case nil:
		case abort:
			s.fail(c, x.err)
		default:
			if x == http.ErrAbortHandler {
				panic(x)
			}
			s.Log.Error("Absturz in einem Handler", "weg", c.Op, "fehler", x, "stapel", string(debug.Stack()))
			s.fail(c, &Error{Status: http.StatusInternalServerError})
		}
	}()
	c.query = newQuery(c.R.URL.RawQuery)
	socket := strings.EqualFold(c.R.Header.Get("Upgrade"), "websocket")
	var rt *route
	if !socket {
		if strings.EqualFold(strings.Trim(pfad, "/"), "health") {
			s.health(c)
			return
		}
		var status int
		if rt, c.path, status = s.routes.lookup(c.R.Method, pfad); rt == nil {
			c.W.WriteHeader(status)
			return
		}
		c.Op = rt.Operation
	}
	var err error
	if c.Auth, err = s.identify(c.R.Context(), c.R, c.query, !socket); err != nil {
		s.fail(c, err)
		return
	}
	if t := c.Auth.ticket; t != nil {
		ok, err := t.allows(c)
		if err == nil && !ok {
			err = &Error{Status: http.StatusUnauthorized, leer: true}
		}
		if err != nil {
			s.fail(c, err)
			return
		}
	}
	regeln := angemeldet
	if rt != nil {
		regeln = rt.Rules
	}
	if err := s.allow(c, regeln); err != nil {
		s.fail(c, err)
		return
	}
	if !s.admit(c.W, c.Client.IP) {
		return
	}
	if !c.Auth.Valid { // ungültige Angaben zählen wie keine
		c.Auth.User, c.Auth.Row, c.Auth.IsAPIKey = nil, nil, false
	}
	if socket {
		err = s.socket(c)
	} else {
		err = rt.handle(c)
	}
	if err != nil {
		s.fail(c, err)
	}
	if k := s.Config.Server(); k.EnableSlowResponseWarning && time.Since(c.start) > time.Duration(k.SlowResponseThresholdMs)*time.Millisecond && c.W.Header().Get("X-Response-Time-ms") != "" {
		s.Log.Warn("Langsame Antwort", "weg", c.Op, "dauer", time.Since(c.start).Round(time.Millisecond), "von", c.Client.IP)
	}
}

// admit wendet die Freigaben für Zugriffe von außen an.
func (s *Server) admit(w http.ResponseWriter, ip netip.Addr) bool {
	ok, grund := s.Net.Allowed(ip)
	if !ok {
		s.Log.Warn("Anfrage abgewiesen", "von", ip, "grund", grund)
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	return ok
}

func (s *Server) health(c *Ctx) {
	if err := s.Store.DB.Ping(c.R.Context()); err != nil {
		_ = c.Text(http.StatusServiceUnavailable, "Unhealthy")
		return
	}
	_ = c.Text(http.StatusOK, "Healthy")
}

func (s *Server) fail(c *Ctx, err error) {
	e := asError(err)
	if e.Status == 499 {
		return
	}
	if e.Status >= 500 && e.Status != http.StatusNotImplemented {
		s.Log.Error("Anfrage fehlgeschlagen", "weg", c.Op, "methode", c.R.Method, "fehler", err)
	}
	h := c.W.Header()
	for _, k := range []string{"Content-Length", "Content-Encoding", "Cache-Control", "Etag", "Last-Modified", "Content-Disposition", "Accept-Ranges"} {
		h.Del(k)
	}
	switch {
	case e.leer:
		c.W.WriteHeader(e.Status)
	case e.Status >= 500:
		_ = c.Text(e.Status, "Error processing request.")
	case e.Text != "":
		_ = c.JSONStatus(e.Status, e.Text)
	default:
		h.Set("Content-Type", "application/json; charset=utf-8")
		b, _ := dto.Encode(problemOf(e), false)
		c.W.WriteHeader(e.Status)
		if c.R.Method != http.MethodHead {
			_, _ = c.W.Write(b)
		}
	}
}
