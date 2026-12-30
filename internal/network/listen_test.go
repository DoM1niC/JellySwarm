package network

import (
	"fmt"
	"log/slog"
	"net/netip"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestListen(t *testing.T) {
	t.Parallel()
	ifaces := func() []Iface {
		return []Iface{{Name: "lo", Index: 1, Addr: netip.MustParseAddr("127.0.0.1")}, {Name: "eth0", Index: 2, Addr: netip.MustParseAddr("172.18.0.2")},
			{Name: "eth0", Index: 2, Addr: netip.MustParseAddr("fd00::2")}, {Name: "veth1", Index: 3, Addr: netip.MustParseAddr("10.9.0.1")}}
	}
	for _, x := range []struct {
		bind, virtual []string
		v4, v6        bool
		want          string
	}{
		{nil, []string{"veth"}, true, false, "[0.0.0.0]"},
		{nil, []string{"veth"}, true, true, "[::]"},
		{nil, nil, false, true, "[fd00::2]"},
		{[]string{"127.0.0.1"}, []string{"veth"}, true, false, "[127.0.0.1]"},
		{[]string{"127.0.0.1"}, []string{""}, true, false, "[0.0.0.0]"}, // leerer Eintrag: alles gilt als virtuell, also überall lauschen
		{[]string{"eth0"}, []string{"veth"}, true, true, "[172.18.0.2 fd00::2]"},
		{[]string{"172.18.0.2", "10.9.0.1"}, []string{"veth*"}, true, false, "[172.18.0.2]"},
		{[]string{"192.0.2.1"}, []string{"veth"}, true, false, "[0.0.0.0]"}, // gibt es hier nicht
		{[]string{""}, []string{"veth"}, true, false, "[0.0.0.0]"},
	} {
		m := &Manager{log: slog.New(slog.DiscardHandler), system: ifaces}
		m.Update(&dto.NetworkConfiguration{LocalNetworkAddresses: x.bind, VirtualInterfaceNames: x.virtual, IgnoreVirtualInterfaces: true, EnableIPv4: x.v4, EnableIPv6: x.v6})
		if got := fmt.Sprint(m.Listen()); got != x.want {
			t.Errorf("%q ohne %q: %s statt %s", x.bind, x.virtual, got, x.want)
		}
	}
}
