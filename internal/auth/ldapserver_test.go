package auth

import (
	"crypto/tls"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
)

const (
	serviceDN = "cn=jellyfin,ou=Dienste,ou=3DNS Network,dc=home"
	servicePW = "dienst-geheim"
	usersDN   = "ou=3DNS Network,dc=home"
	warezDN   = "cn=Warez,ou=Gruppen,ou=3DNS Network,dc=home"
	adminsDN  = "cn=Admins,ou=Gruppen,ou=3DNS Network,dc=home"
)

type ldapEntry struct {
	dn, password string
	attrs        map[string][]string // Schlüssel klein
}

// fakeLDAP verhält sich wie der Verzeichnisdienst von 3DNS: nur lesen, nur Simple Bind, busy bei der Bremse, begrenzte Verbindungen,
// deaktivierte Konten (o≠true) können sich nicht anmelden.
type fakeLDAP struct {
	t    *testing.T
	ln   net.Listener
	tls  *tls.Config // für LDAPS oder StartTLS
	once sync.WaitGroup

	mu        sync.Mutex
	entries   []ldapEntry
	open      map[net.Conn]bool
	maxConns  int
	peak      int
	accepted  int
	busy      bool
	writable  bool
	bindDelay time.Duration
	limit     int
	binds     []string // DN der Bind-Anfragen
	emptyBind int
	searches  []string
	noClient  bool // kein Client-Zertifikat vorgelegt
}

func user(name string, groups []string, more ...string) ldapEntry {
	e := ldapEntry{dn: "cn=" + name + "," + usersDN, password: "pw-" + name, attrs: map[string][]string{
		"uid": {strings.ToLower(name)}, "cn": {name}, "mail": {strings.ToLower(name) + "@3dns.test"}, "displayname": {name}, "o": {"true"}, "memberof": groups,
	}}
	for i := 0; i+1 < len(more); i += 2 {
		e.attrs[more[i]] = []string{more[i+1]}
	}
	return e
}

// newLDAP startet den Server; ldaps setzt TLS gleich auf der Verbindung ein.
func newLDAPServer(t *testing.T, conf *tls.Config, ldaps bool, entries ...ldapEntry) *fakeLDAP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	if ldaps {
		ln = tls.NewListener(ln, conf)
	}
	s := &fakeLDAP{t: t, ln: ln, tls: conf, open: map[net.Conn]bool{}, maxConns: 64, limit: 1000}
	s.entries = append(entries, ldapEntry{dn: serviceDN, password: servicePW, attrs: map[string][]string{"cn": {"jellyfin"}, "o": {"true"}}})
	s.once.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.accepted++
			if len(s.open) >= s.maxConns {
				s.mu.Unlock()
				c.Close()
				continue
			}
			s.open[c] = true
			s.peak = max(s.peak, len(s.open))
			s.mu.Unlock()
			s.once.Go(func() { s.serve(c) })
		}
	})
	t.Cleanup(func() { ln.Close(); s.dropAll(); s.once.Wait() })
	return s
}

func (s *fakeLDAP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeLDAP) dropAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.open {
		c.Close()
	}
}

func (s *fakeLDAP) set(fn func(*fakeLDAP)) { s.mu.Lock(); defer s.mu.Unlock(); fn(s) }

func (s *fakeLDAP) serve(c net.Conn) {
	raw := c
	defer func() { c.Close(); s.set(func(s *fakeLDAP) { delete(s.open, raw) }) }()
	bound := ""
	for {
		p, err := ber.ReadPacket(c)
		if err != nil || len(p.Children) < 2 {
			return
		}
		id, op := p.Children[0].Value.(int64), p.Children[1]
		reply := func(tag ber.Tag, code uint16, text string, extra ...*ber.Packet) {
			r := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "")
			r.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, int64(code), ""))
			r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
			r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, text, ""))
			for _, x := range extra {
				r.AppendChild(x)
			}
			s.send(c, id, r)
		}
		switch op.Tag {
		case ldap.ApplicationBindRequest:
			dn, pw := op.Children[1].Value.(string), op.Children[2].Data.String()
			code, text := s.bind(dn, pw)
			bound = ""
			if code == 0 {
				bound = dn
			}
			reply(ldap.ApplicationBindResponse, code, text)
		case ldap.ApplicationUnbindRequest:
			return
		case ldap.ApplicationSearchRequest:
			code := s.search(c, id, op, bound)
			reply(ldap.ApplicationSearchResultDone, code, "")
		case ldap.ApplicationModifyRequest:
			dn := op.Children[0].Value.(string)
			change := op.Children[1].Children[0].Children[1]
			reply(ldap.ApplicationModifyResponse, s.setPassword(bound, dn, change.Children[1].Children[0].Data.String()), "")
		case ldap.ApplicationExtendedRequest:
			switch oid := op.Children[0].Data.String(); {
			case oid == "1.3.6.1.4.1.1466.20037" && s.tls != nil:
				reply(ldap.ApplicationExtendedResponse, 0, "")
				tc := tls.Server(c, s.tls)
				if tc.Handshake() != nil {
					return
				}
				c = tc
			case oid == oidPasswordModify:
				req := must(ber.DecodePacketErr(op.Children[1].Data.Bytes()))
				reply(ldap.ApplicationExtendedResponse, s.setPassword(bound, req.Children[0].Data.String(), req.Children[len(req.Children)-1].Data.String()), "")
			default:
				reply(ldap.ApplicationExtendedResponse, ldap.LDAPResultProtocolError, "")
			}
		default:
			reply(ldap.ApplicationModifyResponse, ldap.LDAPResultUnwillingToPerform, "nur lesend")
		}
	}
}

func (s *fakeLDAP) send(c net.Conn, id int64, op *ber.Packet) {
	m := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
	m.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, ""))
	m.AppendChild(op)
	_, _ = c.Write(m.Bytes())
}

func (s *fakeLDAP) bind(dn, pw string) (uint16, string) {
	s.mu.Lock()
	delay, busy := s.bindDelay, s.busy && dn != serviceDN
	s.binds = append(s.binds, dn)
	if pw == "" {
		s.emptyBind++
	}
	e := s.find(dn)
	s.mu.Unlock()
	time.Sleep(delay)
	switch {
	case busy:
		return ldap.LDAPResultBusy, "zu viele Anmeldeversuche, später erneut versuchen"
	case dn != "" && pw == "":
		return ldap.LDAPResultUnwillingToPerform, ""
	case e == nil || e.password != pw || e.attrs["o"][0] != "true":
		return ldap.LDAPResultInvalidCredentials, ""
	}
	return 0, ""
}

func (s *fakeLDAP) find(dn string) *ldapEntry {
	for i := range s.entries {
		if strings.EqualFold(s.entries[i].dn, dn) {
			return &s.entries[i]
		}
	}
	return nil
}

func (s *fakeLDAP) setPassword(bound, dn, pw string) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.find(dn)
	switch {
	case !s.writable:
		return ldap.LDAPResultUnwillingToPerform
	case bound != serviceDN:
		return ldap.LDAPResultInsufficientAccessRights
	case e == nil:
		return ldap.LDAPResultNoSuchObject
	}
	e.password = pw
	return 0
}

func (s *fakeLDAP) search(c net.Conn, id int64, op *ber.Packet, bound string) uint16 {
	base, scope, limit := op.Children[0].Value.(string), op.Children[1].Value.(int64), op.Children[3].Value.(int64)
	s.mu.Lock()
	s.searches = append(s.searches, must(ldap.DecompileFilter(op.Children[6])))
	list, max := append([]ldapEntry(nil), s.entries...), s.limit
	if base == "" {
		root := ldapEntry{attrs: map[string][]string{"objectclass": {"top"}, "supportedextension": {"1.3.6.1.4.1.4203.1.11.3"}}}
		if s.writable {
			root.attrs["supportedextension"] = append(root.attrs["supportedextension"], oidPasswordModify)
		}
		list = []ldapEntry{root}
	}
	s.mu.Unlock()
	if base != "" && (bound == "" || !strings.HasSuffix(strings.ToLower(base), strings.ToLower(usersDN))) {
		return ldap.LDAPResultNoSuchObject
	}
	if limit > 0 {
		max = min(max, int(limit))
	}
	sent := 0
	for _, e := range list {
		dn, b := strings.ToLower(e.dn), strings.ToLower(base)
		if dn != b && (scope == int64(ldap.ScopeBaseObject) || !strings.HasSuffix(dn, ","+b)) || !matches(op.Children[6], e.attrs) {
			continue
		}
		if sent == max {
			return ldap.LDAPResultSizeLimitExceeded
		}
		sent++
		r := ber.Encode(ber.ClassApplication, ber.TypeConstructed, ldap.ApplicationSearchResultEntry, nil, "")
		r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, e.dn, ""))
		attrs := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
		for _, want := range op.Children[7].Children {
			name := want.Data.String()
			if v := e.attrs[strings.ToLower(name)]; len(v) > 0 {
				a := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
				a.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, name, ""))
				set := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "")
				for _, x := range v {
					set.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, x, ""))
				}
				a.AppendChild(set)
				attrs.AppendChild(a)
			}
		}
		r.AppendChild(attrs)
		s.send(c, id, r)
	}
	return 0
}

func matches(f *ber.Packet, attrs map[string][]string) bool {
	switch f.Tag {
	case ldap.FilterAnd:
		for _, c := range f.Children {
			if !matches(c, attrs) {
				return false
			}
		}
		return true
	case ldap.FilterOr:
		for _, c := range f.Children {
			if matches(c, attrs) {
				return true
			}
		}
		return false
	case ldap.FilterNot:
		return !matches(f.Children[0], attrs)
	case ldap.FilterPresent:
		return strings.EqualFold(f.Data.String(), "objectClass") || len(attrs[strings.ToLower(f.Data.String())]) > 0
	case ldap.FilterEqualityMatch:
		for _, v := range attrs[strings.ToLower(f.Children[0].Data.String())] {
			if strings.EqualFold(v, f.Children[1].Data.String()) {
				return true
			}
		}
	}
	return false
}
