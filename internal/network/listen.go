package network

import (
	"net/netip"
	"slices"
	"strings"
)

// Listen nennt die Adressen, an denen der Server lauscht (GetAllBindInterfaces). Schnittstellen von virtuellen Maschinen fallen heraus; ein
// leerer Eintrag in VirtualInterfaceNames trifft dabei wie im Original jede. Bleibt keine Schnittstelle übrig, gelten alle Adressen.
func (m *Manager) Listen() []netip.Addr {
	cfg := m.st.Load().cfg
	var l []netip.Addr
	if len(cfg.LocalNetworkAddresses) > 0 && strings.TrimSpace(cfg.LocalNetworkAddresses[0]) != "" {
		ifaces := m.system()
		for _, a := range []string{"127.0.0.1", "::1"} { // stehen sie in der Liste, gelten sie auch ohne Schnittstelle
			a := netip.MustParseAddr(a)
			if !slices.ContainsFunc(ifaces, func(i Iface) bool { return i.Addr == a }) {
				ifaces = append(ifaces, Iface{Name: "lo", Addr: a})
			}
		}
		for _, i := range ifaces {
			named := slices.ContainsFunc(cfg.LocalNetworkAddresses, func(b string) bool {
				p, ok := prefix(b)
				return ok && p.Addr().Unmap() == i.Addr || strings.EqualFold(b, i.Name)
			})
			virtual := cfg.IgnoreVirtualInterfaces && slices.ContainsFunc(cfg.VirtualInterfaceNames, func(n string) bool {
				return strings.HasPrefix(strings.ToLower(i.Name), strings.ToLower(strings.ReplaceAll(n, "*", "")))
			})
			if named && !virtual && (i.Addr.Is4() && cfg.EnableIPv4 || i.Addr.Is6() && cfg.EnableIPv6) && !slices.Contains(l, i.Addr) {
				l = append(l, i.Addr)
			}
		}
	}
	switch {
	case len(l) > 0:
	case cfg.EnableIPv4 && cfg.EnableIPv6:
		l = append(l, netip.IPv6Unspecified()) // nimmt auch IPv4 an
	case cfg.EnableIPv6:
		for _, i := range m.system() {
			if i.Addr.Is6() {
				l = append(l, i.Addr)
			}
		}
	default:
		l = append(l, netip.IPv4Unspecified())
	}
	return l
}
