package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

const ldapPage = 500 // Einträge je Seite beim Zählen

// LDAPServerTest ist das Ergebnis von TestServerBind; „Testing...“ steht bei dem Schritt, der gescheitert ist (so liest es die Seite).
type LDAPServerTest struct {
	Connect    string `json:",omitzero"`
	StartTls   string `json:",omitzero"`
	Bind       string `json:",omitzero"`
	BaseSearch string `json:",omitzero"`
	Error      string `json:",omitzero"`
}

// LDAPFilterTest ist das Ergebnis von TestFilters.
type LDAPFilterTest struct {
	Users, Admins int
	IsSubset      bool
}

// TestServerBind prüft Verbindung, StartTLS, Dienstkonto und Suchbasis mit einer eigenen, frischen Verbindung.
func (l *LDAP) TestServerBind(ctx context.Context) (r LDAPServerTest) {
	const started, success = "Testing...", "Success"
	c, err := l.config()
	fail := func(err error) LDAPServerTest { r.Error = err.Error(); return r }
	r.Connect = started
	if err != nil {
		return fail(err)
	}
	a := c.addresses()[0]
	t, err := c.tls(a[0])
	if err != nil {
		return fail(err)
	}
	conn, err := dialLDAP(ctx, a[1], c, t)
	if err != nil {
		if strings.HasPrefix(err.Error(), "StartTLS") {
			r.Connect, r.StartTls = success, started
		}
		return fail(err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	r.Connect = success
	if c.UseStartTls && !c.UseSsl {
		r.StartTls = success
	}
	r.Bind = started
	if err := bindService(conn, c); err != nil {
		return fail(err)
	}
	r.Bind = success
	if c.LdapBindUser == "" {
		r.Bind = "Anonymous"
	}
	r.BaseSearch = started
	list, err := countEntries(conn, c.LdapBaseDn, "(objectClass=*)")
	if err != nil {
		return fail(err)
	}
	r.BaseSearch = fmt.Sprintf("Found %d Entities", len(list))
	return r
}

// countEntries liefert die DNs aller Treffer, seitenweise wegen des Größenlimits vieler Server.
func countEntries(conn *ldap.Conn, base, filter string) (map[string]bool, error) {
	res, err := conn.SearchWithPaging(ldap.NewSearchRequest(base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0,
		int(ldapOpTimeout/time.Second), false, filter, []string{"1.1"}, nil), ldapPage)
	if err != nil {
		return nil, err
	}
	list := map[string]bool{}
	for _, e := range res.Entries {
		list[strings.ToLower(e.DN)] = true
	}
	return list, nil
}

// TestFilters zählt Nutzer und Administratoren. part sagt bei einem Fehler, welcher Filter es war.
func (l *LDAP) TestFilters(ctx context.Context) (r LDAPFilterTest, part string, err error) {
	c, err := l.config()
	if err != nil {
		return r, "", err
	}
	var users, admins map[string]bool
	err = l.withService(ctx, c, func(conn *ldap.Conn) (err error) {
		part = "User Filter: "
		if users, err = countEntries(conn, c.LdapBaseDn, parens(c.LdapSearchFilter)); err != nil || !c.hasAdminFilter() {
			return err
		}
		part = "Admin Filter: "
		admins, err = countEntries(conn, c.LdapBaseDn, parens(c.LdapAdminFilter))
		return err
	})
	if err != nil {
		return r, part, err
	}
	r = LDAPFilterTest{Users: len(users), Admins: len(admins), IsSubset: true}
	for dn := range admins {
		r.IsSubset = r.IsSubset && users[dn]
	}
	return r, "", nil
}

// FindUser liefert den DN zu einem Anmeldenamen; leer, wenn es keinen gibt.
func (l *LDAP) FindUser(ctx context.Context, name string) (string, error) {
	c, err := l.config()
	if err != nil {
		return "", err
	}
	e, err := l.findUser(ctx, c, name)
	if errors.Is(err, ErrInvalidCredentials) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return e.DN, nil
}

// Handler beantwortet die Prüfungen der Einstellungsseite: POST /Ldap/TestServerBind, TestLdapFilters und LdapUserSearch, nur für
// Administratoren. Wie im Plugin speichern sie die mitgeschickten Einstellungen, bevor sie prüfen.
func (l *LDAP) Handler(caller CallerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if c, err := caller(r); err != nil {
			writeJSON(w, http.StatusUnauthorized, message{"Nicht angemeldet"})
			return
		} else if !c.IsAdmin {
			writeJSON(w, http.StatusForbidden, message{ErrNotAllowed.Error()})
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, message{"Nur POST"})
			return
		}
		body, err := readJSON(w, r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, message{err.Error()})
			return
		}
		switch strings.ToLower(path.Base(r.URL.Path)) {
		case "testserverbind":
			l.handleServerBind(w, r, body)
		case "testldapfilters":
			l.handleFilters(w, r, body)
		case "ldapusersearch":
			l.handleUserSearch(w, r, body)
		default:
			writeJSON(w, http.StatusNotFound, message{ErrNotFound.Error()})
		}
	})
}

func (l *LDAP) change(w http.ResponseWriter, body []byte, in any, apply func(*LDAPConfig) error) bool {
	err := json.Unmarshal(body, in)
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrBadRequest, err)
	} else {
		err = l.file.update(apply)
	}
	if err == nil {
		return true
	}
	code, text := Status(err)
	if code == http.StatusInternalServerError {
		l.log.Error("LDAP-Einstellungen nicht gespeichert", "err", err)
		text = "Die Einstellungen konnten nicht gespeichert werden"
	}
	writeJSON(w, code, message{text})
	return false
}

func (l *LDAP) handleServerBind(w http.ResponseWriter, r *http.Request, body []byte) {
	var in struct {
		LdapServer, LdapBaseDn                                *string
		LdapPort                                              *int
		UseSsl, UseStartTls, SkipSslVerify, AllowPassChange   bool
		LdapBindUser, LdapBindPassword, PasswordResetUrl      string
		LdapClientCertPath, LdapClientKeyPath, LdapRootCaPath string
	}
	ok := l.change(w, body, &in, func(c *LDAPConfig) error {
		if in.LdapServer == nil || in.LdapPort == nil || in.LdapBaseDn == nil {
			return ErrBadRequest
		}
		c.LdapServer, c.LdapPort, c.LdapBaseDn = *in.LdapServer, *in.LdapPort, *in.LdapBaseDn
		c.UseSsl, c.UseStartTls, c.SkipSslVerify, c.AllowPassChange = in.UseSsl, in.UseStartTls, in.SkipSslVerify, in.AllowPassChange
		c.LdapBindUser, c.LdapBindPassword, c.PasswordResetUrl = in.LdapBindUser, in.LdapBindPassword, in.PasswordResetUrl
		c.LdapClientCertPath, c.LdapClientKeyPath, c.LdapRootCaPath = in.LdapClientCertPath, in.LdapClientKeyPath, in.LdapRootCaPath
		return nil
	})
	if ok {
		writeJSON(w, http.StatusOK, l.TestServerBind(r.Context()))
	}
}

func (l *LDAP) handleFilters(w http.ResponseWriter, r *http.Request, body []byte) {
	var in struct {
		LdapSearchFilter, LdapAdminFilter string
		EnableLdapAdminFilterMemberUid    *bool
	}
	ok := l.change(w, body, &in, func(c *LDAPConfig) error {
		c.LdapSearchFilter, c.LdapAdminFilter = in.LdapSearchFilter, in.LdapAdminFilter
		// Die Seite schickt das Häkchen hier nicht mit; das Plugin löschte es dadurch bei jeder Prüfung.
		if in.EnableLdapAdminFilterMemberUid != nil {
			c.EnableLdapAdminFilterMemberUid = *in.EnableLdapAdminFilterMemberUid
		}
		return nil
	})
	if !ok {
		return
	}
	res, part, err := l.TestFilters(r.Context())
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case part == "" || errors.Is(err, ErrDirectoryUnavailable):
		writeJSON(w, http.StatusUnauthorized, message{err.Error()})
	default:
		writeJSON(w, http.StatusBadRequest, message{part + err.Error()})
	}
}

func (l *LDAP) handleUserSearch(w http.ResponseWriter, r *http.Request, body []byte) {
	var in struct{ LdapSearchAttributes, TestSearchUsername string }
	if !l.change(w, body, &in, func(c *LDAPConfig) error { c.LdapSearchAttributes = in.LdapSearchAttributes; return nil }) {
		return
	}
	var out struct {
		LocatedDn string `json:",omitzero"`
	}
	if in.TestSearchUsername != "" {
		dn, err := l.FindUser(r.Context(), in.TestSearchUsername)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, message{err.Error()})
			return
		}
		out.LocatedDn = dn
	}
	writeJSON(w, http.StatusOK, out)
}

type message struct{ Message string }

const maxBody = 1 << 20

func readJSON(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if kind = strings.ToLower(strings.TrimSpace(kind)); kind != "application/json" && kind != "text/json" && !strings.HasSuffix(kind, "+json") {
		return nil, fmt.Errorf("%w: JSON erwartet", ErrBadRequest)
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return b, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
