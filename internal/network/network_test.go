package network

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func manager(t *testing.T, cfg dto.NetworkConfiguration, ifaces string) *Manager {
	t.Helper()
	cfg.EnableIPv4 = true
	if cfg.InternalHttpPort == 0 {
		cfg.InternalHttpPort = 8096
	}
	m := &Manager{log: slog.New(slog.DiscardHandler), system: func() (l []Iface) {
		for _, x := range strings.Split(ifaces, "|") {
			f := strings.Split(x, ",")
			p, ok := prefix(f[0])
			if !ok {
				continue
			}
			n, _ := strconv.Atoi(f[1])
			l = append(l, Iface{f[2], n, p.Addr(), p})
		}
		return l
	}}
	m.Update(&cfg)
	return m
}

const zwei = "192.168.1.208/24,-16,eth16|200.200.200.200/24,11,eth11"

// Fälle aus NetworkParseTests des Originals (ohne Namensauflösung; jellyfin.org steht dort für eine fremde Adresse).
func TestBindAddress(t *testing.T) {
	t.Parallel()
	for _, x := range []struct{ ifaces, lan, bind, pub, src, want string }{
		{zwei, "", "eth16,eth11", "", "192.168.1.1", "192.168.1.208"},
		{zwei, "", "eth16,eth11", "", "8.8.8.8", "200.200.200.200"},
		{zwei, "", "eth16", "", "10.10.10.10", "192.168.1.208"},
		{zwei, "", "", "", "192.168.1.1", "192.168.1.208"},
		{zwei, "", "eth16", "", "9.9.9.9", "192.168.1.208"},
		{zwei, "", "", "", "9.9.9.9", "200.200.200.200"},
		{zwei, "", "", "", "", "192.168.1.208"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "192.168.1.0/24=internal.jellyfin", "192.168.1.1", "internal.jellyfin"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "all=http://helloworld.com", "8.8.8.8", "http://helloworld.com"},
		{zwei, "192.168.1.0/24", "eth16", "external=http://extern", "10.10.10.10", "http://extern"},
		{zwei, "192.168.1.0/24", "", "external=http://helloworld.com", "192.168.1.1", "192.168.1.208"},
		{zwei, "192.168.1.0/24", "", "all=http://helloworld.com", "", "192.168.1.208"},
		{zwei, "192.168.1.0/24", "", "eth16=http://helloworld.com", "192.168.1.1", "http://helloworld.com"},
		{"192.168.1.209/24,-16,eth16", "192.168.1.0/24", "", "", "", "192.168.1.209"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "10.0.0.1", "", "", "10.0.0.1"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "", "", "192.168.1.209", "192.168.1.208"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "", "", "8.8.8.8", "10.0.0.1"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "10.0.0.1", "", "192.168.1.209", "10.0.0.1"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "192.168.1.208,10.0.0.1", "", "8.8.8.8", "10.0.0.1"},
		{"192.168.1.208/24,-16,eth16|10.0.0.1/24,10,eth7", "192.168.1.0/24", "192.168.1.208,10.0.0.1", "", "192.168.1.210", "192.168.1.208"},
		{"192.168.1.208/24,-16,eth16|fd00::1/64,10,eth7", "192.168.1.0/24", "", "", "192.168.2.100", "192.168.1.208"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "192.168.1.0/24=internal.jellyfin:8097", "192.168.1.1", "internal.jellyfin:8097"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "all=[fd00:1234::1]:8097", "8.8.8.8", "fd00:1234::1:8097"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "all=fd00:1234::1", "8.8.8.8", "fd00:1234::1"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "all=https://secure.jellyfin.org:8920", "8.8.8.8", "https://secure.jellyfin.org:8920"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "internal=myhost.internal:8097", "192.168.1.1", "myhost.internal:8097"},
		{zwei, "192.168.1.0/24", "eth16,eth11", "external=myhost.external:9090", "8.8.8.8", "myhost.external:9090"},
	} {
		m := manager(t, dto.NetworkConfiguration{LocalNetworkSubnets: strings.Split(x.lan, ","), LocalNetworkAddresses: strings.Split(x.bind, ","), PublishedServerUriBySubnet: nonEmpty([]string{x.pub})}, x.ifaces)
		src, _ := netip.ParseAddr(x.src)
		g, port := m.BindAddress(src)
		if port != nil {
			g += ":" + strconv.Itoa(*port)
		}
		if g != x.want {
			t.Errorf("%+v: %s", x, g)
		}
	}
}

func TestAllowed(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		filter, ip    string
		remote, black bool
		want          bool
	}{
		{"185.10.10.10,200.200.200.200", "79.2.3.4", true, false, false},
		{"185.10.10.10", "185.10.10.10", true, false, true},
		{"", "100.100.100.100", true, false, true},
		{"185.10.10.10,200.200.200.200", "79.2.3.4", false, false, false},
		{"185.10.10.10", "127.0.0.1", false, false, true},
		{"", "100.100.100.100", false, false, false},
		{"185.10.10.10", "79.2.3.4", true, true, true},
		{"185.10.10.10", "185.10.10.10", true, true, false},
		{"", "100.100.100.100", true, true, true},
		{"", "::ffff:192.168.3.4", false, false, true},
	} {
		m := manager(t, dto.NetworkConfiguration{RemoteIPFilter: strings.Split(x.filter, ","), EnableRemoteAccess: x.remote, IsRemoteIPFilterBlacklist: x.black}, zwei)
		if ok, _ := m.Allowed(netip.MustParseAddr(x.ip)); ok != x.want {
			t.Errorf("%+v: %v", x, ok)
		}
	}
}

func TestClientOf(t *testing.T) {
	t.Parallel()
	for _, x := range []struct{ proxies, remote, xff, proto, host, want string }{
		{"", "10.0.0.1:55", "1.2.3.4", "https", "a.de", "http 10.0.0.1 intern"},                       // kein vertrauter Proxy
		{"10.0.0.1", "10.0.0.1:55", "1.2.3.4", "https", "a.de", "https 1.2.3.4 a.de"},                 // ein Proxy
		{"10.0.0.1", "10.0.0.2:55", "1.2.3.4", "https", "a.de", "http 10.0.0.2 intern"},               // fremde Verbindung mit gefälschten Kopfzeilen
		{"10.0.0.1", "10.0.0.1:55", "6.6.6.6, 1.2.3.4", "", "", "http 1.2.3.4 intern"},                // Vorspann des Clients zählt nicht
		{"10.0.0.0/8", "10.0.0.1:55", "1.2.3.4, 10.0.0.9", "https, http", "", "https 1.2.3.4 intern"}, // zwei Stationen
		{"10.0.0.1", "10.0.0.1:55", "[2001:db8::1]:99", "", "a.de/x", "http 2001:db8::1 intern"},
	} {
		m := manager(t, dto.NetworkConfiguration{KnownProxies: nonEmpty([]string{x.proxies})}, zwei)
		r := &http.Request{RemoteAddr: x.remote, Host: "intern", Header: http.Header{"X-Forwarded-For": {x.xff}, "X-Forwarded-Proto": {x.proto}, "X-Forwarded-Host": {x.host}}}
		c := m.ClientOf(r)
		if g := c.Scheme + " " + c.IP.String() + " " + c.Host; g != x.want {
			t.Errorf("%+v: %s", x, g)
		}
	}
}

func TestUnknownProxyIsReported(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	m := manager(t, dto.NetworkConfiguration{}, zwei)
	m.log = slog.New(slog.NewTextHandler(&log, nil))
	ask := func(from string, want int) {
		t.Helper()
		m.ClientOf(&http.Request{RemoteAddr: from, Header: http.Header{"X-Forwarded-For": {"1.2.3.4"}}})
		if n := strings.Count(log.String(), "X-Forwarded-For"); n != want {
			t.Errorf("%s: %d Meldungen", from, n)
		}
	}
	ask("8.8.8.8:1", 0)
	ask("172.18.0.2:1", 1)
	ask("172.18.0.2:1", 1)
	m.Update(&dto.NetworkConfiguration{EnableIPv4: true, KnownProxies: dto.List[string]{"172.18.0.2"}})
	ask("172.18.0.2:1", 1)
}

func TestAPIURL(t *testing.T) {
	t.Parallel()
	m := manager(t, dto.NetworkConfiguration{EnablePublishedServerUriByRequest: true, BaseUrl: "jelly/"}, zwei)
	if g := m.APIURL(Client{Scheme: "https", Host: "a.de:443"}); g != "https://a.de/jelly" {
		t.Error(g)
	}
	m = manager(t, dto.NetworkConfiguration{}, zwei)
	if g := m.APIURL(Client{IP: netip.MustParseAddr("192.168.1.3")}); g != "http://192.168.1.208:8096" {
		t.Error(g)
	}
	m.Override = "https://tv.example/"
	if g := m.APIURL(Client{}); g != "https://tv.example" {
		t.Error(g)
	}
}
