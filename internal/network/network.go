// Package network beantwortet Fragen zur Herkunft von Anfragen: Heimnetz, vertraute Proxys, erlaubter Zugriff und die Adresse, unter der Clients den Server erreichen.
package network

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Iface ist eine Netzwerkadresse dieses Rechners.
type Iface struct {
	Name   string
	Index  int
	Addr   netip.Addr
	Prefix netip.Prefix
}

type published struct {
	prefix             netip.Prefix
	anyAddr            bool
	uri                string
	internal, external bool
}

type state struct {
	cfg             *dto.NetworkConfiguration
	lan, excluded   []netip.Prefix
	remote, proxies []netip.Prefix
	ifaces          []Iface
	published       []published
	trustIPv6       bool
	warned          atomic.Bool // nicht eingetragener Proxy schon gemeldet
}

// Manager wertet die Netzwerkeinstellungen aus.
type Manager struct {
	Override string // PublishedServerUrl aus Umgebung oder Startparameter
	log      *slog.Logger
	st       atomic.Pointer[state]
	system   func() []Iface
}

// New liest die Einstellungen ein; bei Änderungen Update aufrufen.
func New(cfg *dto.NetworkConfiguration, override string, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	m := &Manager{Override: override, log: log, system: systemInterfaces}
	m.Update(cfg)
	return m
}

func systemInterfaces() []Iface {
	var l []Iface
	all, _ := net.Interfaces()
	for _, i := range all {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		a, _ := i.Addrs()
		for _, x := range a {
			if p, err := netip.ParsePrefix(x.String()); err == nil {
				l = append(l, Iface{i.Name, i.Index, p.Addr().Unmap(), p})
			}
		}
	}
	return l
}

func prefix(s string) (netip.Prefix, bool) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, true
	}
	if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		a = a.Unmap().WithZone("")
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func resolve(host string) (l []netip.Addr) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	for _, x := range a {
		l = append(l, x.Unmap())
	}
	return l
}

func must(l ...string) (r []netip.Prefix) {
	for _, s := range l {
		r = append(r, netip.MustParsePrefix(s))
	}
	return r
}

var linkLocal = netip.MustParsePrefix("169.254.0.0/16")

// Update übernimmt geänderte Einstellungen.
func (m *Manager) Update(cfg *dto.NetworkConfiguration) {
	s := &state{cfg: cfg}
	for _, t := range cfg.LocalNetworkSubnets {
		aus := strings.HasPrefix(strings.TrimSpace(t), "!")
		if p, ok := prefix(strings.TrimPrefix(strings.TrimSpace(t), "!")); ok {
			if aus {
				s.excluded = append(s.excluded, p)
			} else {
				s.lan = append(s.lan, p)
			}
		} else if strings.TrimSpace(t) != "" {
			m.log.Warn("Heimnetz-Angabe nicht lesbar", "eintrag", t)
		}
	}
	if len(s.lan) == 0 {
		if cfg.EnableIPv6 {
			s.lan = append(s.lan, must("::1/128", "fe80::/10", "fc00::/7")...)
		}
		if cfg.EnableIPv4 {
			s.lan = append(s.lan, must("127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")...)
		}
	}
	for _, t := range cfg.RemoteIPFilter {
		if p, ok := prefix(t); ok {
			s.remote = append(s.remote, p)
		}
	}
	for _, t := range cfg.KnownProxies {
		if p, ok := prefix(t); ok {
			s.proxies = append(s.proxies, p)
			continue
		}
		for _, a := range resolve(t) {
			s.proxies = append(s.proxies, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	for _, i := range m.system() {
		if i.Addr.Is4() && !cfg.EnableIPv4 || i.Addr.Is6() && !cfg.EnableIPv6 {
			continue
		}
		if cfg.IgnoreVirtualInterfaces && slices.ContainsFunc(cfg.VirtualInterfaceNames, func(n string) bool {
			n = strings.ReplaceAll(n, "*", "")
			return n != "" && strings.HasPrefix(strings.ToLower(i.Name), strings.ToLower(n))
		}) {
			continue
		}
		s.ifaces = append(s.ifaces, i)
	}
	bind := nonEmpty(cfg.LocalNetworkAddresses)
	if len(bind) > 0 {
		var l []Iface
		for _, i := range s.ifaces {
			if slices.ContainsFunc(bind, func(b string) bool {
				a, err := netip.ParseAddr(b)
				return strings.EqualFold(b, i.Name) || err == nil && a.Unmap() == i.Addr
			}) {
				l = append(l, i)
			}
		}
		if len(l) > 0 {
			s.ifaces = l
		}
	}
	slices.SortStableFunc(s.ifaces, func(a, b Iface) int { return a.Index - b.Index })
	m.overrides(s)
	m.st.Store(s)
}

func nonEmpty(l []string) (r []string) {
	for _, s := range l {
		if s = strings.TrimSpace(s); s != "" {
			r = append(r, s)
		}
	}
	return r
}

func (m *Manager) overrides(s *state) {
	alle := func(uri string, innen, aussen bool) {
		s.published = append(s.published, published{must("0.0.0.0/0")[0], true, uri, innen, aussen}, published{must("::/0")[0], true, uri, innen, aussen})
	}
	if m.Override != "" {
		alle(m.Override, true, true)
		return
	}
	for _, e := range s.cfg.PublishedServerUriBySubnet {
		teile := strings.Split(e, "=")
		if len(teile) != 2 {
			m.log.Error("Veröffentlichte Serveradresse nicht lesbar", "eintrag", e)
			return
		}
		uri := strings.TrimSpace(teile[1])
		switch id := teile[0]; {
		case strings.EqualFold(id, "all"):
			s.published = nil
			alle(uri, true, true)
			return
		case strings.EqualFold(id, "external"):
			alle(uri, false, true)
		case strings.EqualFold(id, "internal"):
			for _, p := range s.lan {
				s.published = append(s.published, published{p, false, uri, true, false})
			}
		default:
			if p, ok := prefix(id); ok {
				s.published = append(s.published, published{p, p.Addr().IsUnspecified(), uri, true, true})
				continue
			}
			gefunden := false
			for _, i := range s.ifaces {
				if strings.EqualFold(i.Name, id) {
					s.published = append(s.published, published{i.Prefix, false, uri, true, true})
					gefunden = true
				}
			}
			if !gefunden {
				m.log.Error("Veröffentlichte Serveradresse nicht lesbar", "eintrag", e)
			}
		}
	}
}

func contains(l []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a) })
}

func (s *state) local(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLoopback() || contains(s.lan, a) && !contains(s.excluded, a)
}

// IsLocal ist IsInLocalNetwork.
func (m *Manager) IsLocal(a netip.Addr) bool { return m.st.Load().local(a) }

// Allowed ist ShouldAllowServerAccess; der Grund ist leer, wenn der Zugriff erlaubt ist.
func (m *Manager) Allowed(a netip.Addr) (ok bool, grund string) {
	s := m.st.Load()
	switch {
	case s.local(a):
		return true, ""
	case !s.cfg.EnableRemoteAccess:
		return false, "Zugriff von außen ist abgeschaltet"
	case len(s.remote) == 0:
		return true, ""
	case s.cfg.IsRemoteIPFilterBlacklist && contains(s.remote, a):
		return false, "Adresse steht auf der Sperrliste"
	case !s.cfg.IsRemoteIPFilterBlacklist && !contains(s.remote, a):
		return false, "Adresse steht nicht auf der Freigabeliste"
	}
	return true, ""
}

func addrOf(s string) netip.Addr {
	s = strings.TrimSpace(s)
	if p, err := netip.ParseAddrPort(s); err == nil {
		return p.Addr().Unmap()
	}
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// Client ist die Herkunft einer Anfrage nach Auswertung der Kopfzeilen vertrauter Proxys.
type Client struct {
	IP     netip.Addr
	Scheme string
	Host   string // wie im Host-Header, mit Port
}

// ClientOf entspricht UseForwardedHeaders: X-Forwarded-* zählen nur, wenn die Verbindung (und jede weitere Station) von einem vertrauten Proxy kommt.
func (m *Manager) ClientOf(r *http.Request) Client {
	c := Client{IP: addrOf(r.RemoteAddr), Scheme: "http", Host: r.Host}
	if r.TLS != nil {
		c.Scheme = "https"
	}
	s := m.st.Load()
	if (c.IP.IsPrivate() || c.IP.IsLoopback()) && r.Header.Get("X-Forwarded-For") != "" && !contains(s.proxies, c.IP) && s.warned.CompareAndSwap(false, true) {
		m.log.Warn("X-Forwarded-For von einer Adresse, die nicht als Proxy eingetragen ist: Alle Anfragen von dort zählen als Heimnetz. Ist es der eigene Proxy, gehört er unter „Bekannte Proxys“", "von", c.IP)
	}
	if len(s.proxies) == 0 {
		return c
	}
	reihe := func(name string) (l []string) {
		for _, v := range r.Header.Values(name) {
			l = append(l, strings.Split(v, ",")...)
		}
		return l
	}
	ips, protos, hosts := reihe("X-Forwarded-For"), reihe("X-Forwarded-Proto"), reihe("X-Forwarded-Host")
	for n := 0; contains(s.proxies, c.IP); n++ {
		letzter := func(l []string) string {
			if len(l) <= n {
				return ""
			}
			return strings.TrimSpace(l[len(l)-1-n])
		}
		ip, proto, host := addrOf(letzter(ips)), letzter(protos), letzter(hosts)
		if proto == "http" || proto == "https" {
			c.Scheme = proto
		}
		if host != "" && !strings.ContainsAny(host, "/\\@ \"<>") {
			c.Host = host
		}
		if !ip.IsValid() {
			break
		}
		c.IP = ip
	}
	return c
}

func (s *state) publishedFor(src netip.Addr, aussen bool) (string, *int, bool) {
	var l []published
	for _, p := range s.published {
		if (aussen && p.external || !aussen && p.internal) && p.prefix.Contains(src) {
			l = append(l, p)
		}
	}
	slices.SortStableFunc(l, func(a, b published) int { return b.prefix.Bits() - a.prefix.Bits() })
	for _, p := range l {
		if !p.anyAddr && !slices.ContainsFunc(s.ifaces, func(i Iface) bool { return p.prefix.Contains(i.Addr) }) || p.uri == "" {
			continue
		}
		if strings.Contains(p.uri, "://") {
			return p.uri, nil, true
		}
		if h, port, err := net.SplitHostPort(p.uri); err == nil {
			if n, err := strconv.Atoi(port); err == nil {
				return h, &n, true
			}
		}
		return p.uri, nil, true
	}
	return "", nil, false
}

// BindAddress ist GetBindAddress: die Adresse, unter der src diesen Server erreicht.
func (m *Manager) BindAddress(src netip.Addr) (string, *int) {
	s := m.st.Load()
	src = src.Unmap().WithZone("")
	var frei []Iface
	for _, i := range s.ifaces {
		if !i.Addr.IsLoopback() {
			frei = append(frei, i)
		}
	}
	if src.IsValid() {
		aussen := !s.local(src)
		if uri, port, ok := s.publishedFor(src, aussen); ok {
			return uri, port
		}
		var passend []Iface
		for _, i := range frei {
			if s.local(i.Addr) != aussen && !linkLocal.Contains(i.Addr) && !i.Addr.IsLinkLocalUnicast() {
				passend = append(passend, i)
			}
		}
		slices.SortStableFunc(passend, func(a, b Iface) int { // gleiches Teilnetz, dann das engste Netz
			x, y := a.Prefix.Contains(src), b.Prefix.Contains(src)
			switch {
			case x && !y:
				return -1
			case y && !x:
				return 1
			}
			return b.Prefix.Bits() - a.Prefix.Bits()
		})
		if len(passend) > 0 {
			return passend[0].Addr.String(), nil
		}
	}
	slices.SortStableFunc(frei, func(a, b Iface) int {
		x, y := s.local(a.Addr), s.local(b.Addr)
		switch {
		case x && !y:
			return -1
		case y && !x:
			return 1
		}
		return 0
	})
	if len(frei) == 0 {
		if src.IsValid() && src.Is6() && s.cfg.EnableIPv6 || !s.cfg.EnableIPv4 {
			return "::1", nil
		}
		return "127.0.0.1", nil
	}
	if src.IsValid() {
		for _, f := range []func(Iface) bool{func(i Iface) bool { return i.Prefix.Contains(src) }, func(i Iface) bool { return i.Addr.Is4() == src.Is4() }} {
			if n := slices.IndexFunc(frei, f); n >= 0 {
				return frei[n].Addr.String(), nil
			}
		}
	}
	return frei[0].Addr.String(), nil
}

// APIURL ist GetSmartApiUrl: die Adresse des Servers aus Sicht des Clients, ohne Schrägstrich am Ende.
func (m *Manager) APIURL(c Client) string {
	s := m.st.Load()
	if m.Override != "" && strings.Contains(m.Override, "://") {
		return strings.Trim(m.Override, "/")
	}
	if s.cfg.EnablePublishedServerUriByRequest && c.Host != "" {
		h := c.Host
		if x, port, err := net.SplitHostPort(h); err == nil && (port == "80" && c.Scheme == "http" || port == "443" && c.Scheme == "https") {
			h = bracket(x)
		}
		return strings.TrimRight((&url.URL{Scheme: c.Scheme, Host: h, Path: BasePath(s.cfg)}).String(), "/")
	}
	h, port := m.BindAddress(c.IP)
	return m.url(s, strings.Trim(h, "/"), port)
}

func bracket(h string) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

func (m *Manager) url(s *state, host string, port *int) string {
	if strings.HasPrefix(strings.ToLower(host), "http://") || strings.HasPrefix(strings.ToLower(host), "https://") {
		return strings.TrimRight(host, "/")
	}
	n := s.cfg.InternalHttpPort
	if port != nil {
		n = *port
	}
	return strings.TrimRight((&url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(n)), Path: BasePath(s.cfg)}).String(), "/")
}

// BasePath ist der BaseUrl ohne Schrägstrich am Ende, leer ohne eigenen Unterpfad.
func BasePath(c *dto.NetworkConfiguration) string {
	t := strings.Trim(strings.TrimSpace(c.BaseUrl), "/")
	if t == "" {
		return ""
	}
	return "/" + t
}
