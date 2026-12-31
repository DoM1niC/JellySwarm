package api

import (
	"bytes"
	"context"
	"net"
	"net/netip"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const discoveryPort = 7359

// discovery beantwortet die Suche der Clients nach Servern im Heimnetz (AutoDiscoveryHost), bis ctx endet.
func (s *Server) discovery(ctx context.Context) {
	if !s.Config.Network().AutoDiscovery {
		return
	}
	k, err := net.ListenUDP("udp4", &net.UDPAddr{Port: discoveryPort})
	if err != nil {
		s.Log.Warn("Die Suche im Heimnetz ist nicht möglich", "port", discoveryPort, "fehler", err)
		return
	}
	defer context.AfterFunc(ctx, func() { k.Close() })()
	b := make([]byte, 1024)
	for {
		n, von, err := k.ReadFromUDPAddrPort(b)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.Log.Debug("Suche im Heimnetz", "fehler", err)
			continue
		}
		rescue.Do(s.Log, "Suche im Heimnetz", func() {
			if t := s.discovered(b[:n], von.Addr().Unmap()); t != nil {
				if _, err := k.WriteToUDPAddrPort(t, von); err != nil {
					s.Log.Debug("Antwort auf die Suche im Heimnetz", "fehler", err)
				}
			}
		})
	}
}

// discovered ist die Antwort auf eine Anfrage, nil bei allem anderen. Anfragen von außen bleiben unbeantwortet, sonst ließe sich der Server
// als Verstärker für gefälschte Absender missbrauchen.
func (s *Server) discovered(anfrage []byte, von netip.Addr) []byte {
	if !bytes.Contains(bytes.ToLower(anfrage), []byte("who is jellyfinserver?")) || !s.Net.IsLocal(von) {
		return nil
	}
	b, err := dto.Encode(struct {
		Address, Id, Name string
		EndpointAddress   *string
	}{Address: s.Net.APIURL(network.Client{IP: von}), Id: s.ID, Name: s.Name()}, false)
	if err != nil {
		return nil
	}
	return b
}
