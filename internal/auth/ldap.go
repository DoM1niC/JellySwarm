package auth

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"github.com/go-ldap/ldap/v3"
)

// Grenzen gegenüber dem Verzeichnis. Unser Verzeichnisdienst lässt 64 Verbindungen je Adresse zu, und hinter derselben Adresse stehen
// noch andere Dienste. Eine gebremste Anmeldung beantwortet er erst nach bis zu 8 s, ruhende Verbindungen trennt er nach 10 min.
const (
	ldapServiceConns = 4
	ldapUserBinds    = 8
	ldapSlotWait     = 5 * time.Second
	ldapDialTimeout  = 5 * time.Second
	ldapOpTimeout    = 10 * time.Second
	ldapBindTimeout  = 15 * time.Second
	ldapIdle         = 4 * time.Minute
	ldapRetryAfter   = 3 * time.Second // so lange gilt ein Verbindungsfehler für alle weiteren Versuche
	ldapMatches      = 20
	maxNameLen       = 256
)

const oidPasswordModify = "1.3.6.1.4.1.4203.1.11.1"

// LDAP meldet Nutzer an einem Verzeichnis an und legt ihre Konten an.
type LDAP struct {
	file  *configFile[LDAPConfig]
	users Users
	log   *slog.Logger

	service chan struct{} // belegte Verbindungen des Dienstkontos
	binds   chan struct{} // laufende Anmeldungen als Nutzer

	mu        sync.Mutex
	idle      []idleConn
	reaping   bool // Aufräumer ist vorgemerkt
	down      error
	downUntil time.Time
	downKey   string
	closed    bool

	accounts sync.Mutex // Anlegen und Verknüpfen nacheinander
	fetchURL func(ctx context.Context, url string) (Image, error)
}

type idleConn struct {
	*ldap.Conn
	key   string
	since time.Time
}

// NewLDAP liest LDAP-Auth.xml. Fehlt die Datei oder ist sie nicht lesbar, bleibt LDAP aus; lokale Konten sind nicht betroffen.
func NewLDAP(path string, users Users, log *slog.Logger) *LDAP {
	l := &LDAP{
		file: openConfig(path, defaultLDAPConfig), users: users, log: log,
		service: make(chan struct{}, ldapServiceConns), binds: make(chan struct{}, ldapUserBinds),
		fetchURL: func(ctx context.Context, url string) (Image, error) {
			return fetchImage(ctx, url, func(_ string, ip netip.Addr) bool { return !ip.IsLoopback() })
		},
	}
	if _, _, err := l.file.get(); err != nil {
		log.Error("LDAP-Einstellungen nicht lesbar, LDAP bleibt aus", "err", err)
	}
	return l
}

// Enabled meldet, ob ein Verzeichnis eingerichtet ist.
func (l *LDAP) Enabled() bool {
	_, err := l.config()
	return err == nil
}

// Config liefert die Einstellungen (nur lesen). Sie enthalten das Passwort des Dienstkontos.
func (l *LDAP) Config() *LDAPConfig { c, _, _ := l.file.get(); return c }

// SetConfigJSON speichert, was die Einstellungsseite schickt.
func (l *LDAP) SetConfigJSON(data []byte) error { return l.file.setJSON(data) }

// Reload liest die Datei neu ein.
func (l *LDAP) Reload() error { return l.file.reload() }

func (l *LDAP) config() (*LDAPConfig, error) {
	c, exists, err := l.file.get()
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrDirectoryConfig, err)
	case !exists || !c.configured():
		return nil, fmt.Errorf("%w: kein Server eingetragen", ErrDirectoryConfig)
	}
	return c, nil
}

// Close trennt die ruhenden Verbindungen.
func (l *LDAP) Close() {
	l.mu.Lock()
	l.closed = true
	idle := l.idle
	l.idle = nil
	l.mu.Unlock()
	for _, c := range idle {
		c.Close()
	}
}

// ── Verbindungen ──

func acquire(ctx context.Context, slots chan struct{}) error {
	select {
	case slots <- struct{}{}:
		return nil
	default:
	}
	t := time.NewTimer(ldapSlotWait)
	defer t.Stop()
	select {
	case slots <- struct{}{}:
		return nil
	case <-t.C:
		return fmt.Errorf("%w: alle Verbindungen zum Verzeichnis belegt", ErrDirectoryBusy)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *LDAP) connect(ctx context.Context, c *LDAPConfig) (*ldap.Conn, error) {
	key := c.connKey()
	l.mu.Lock()
	if l.downKey == key && time.Now().Before(l.downUntil) {
		defer l.mu.Unlock()
		return nil, l.down
	}
	l.mu.Unlock()
	err := fmt.Errorf("%w: kein Server eingetragen", ErrDirectoryConfig)
	for _, a := range c.addresses() {
		var t *tls.Config
		if t, err = c.tls(a[0]); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDirectoryConfig, err)
		}
		var conn *ldap.Conn
		if conn, err = dialLDAP(ctx, a[1], c, t); err == nil {
			return conn, nil
		}
		err = fmt.Errorf("%w: %v", ErrDirectoryUnavailable, err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	l.mu.Lock()
	l.down, l.downKey, l.downUntil = err, key, time.Now().Add(ldapRetryAfter)
	l.mu.Unlock()
	return nil, err
}

func dialLDAP(ctx context.Context, addr string, c *LDAPConfig, t *tls.Config) (*ldap.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, ldapDialTimeout)
	defer cancel()
	raw, err := (&net.Dialer{KeepAlive: time.Minute}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if c.UseSsl {
		s := tls.Client(raw, t)
		if err := s.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, err
		}
		raw = s
	}
	conn := ldap.NewConn(raw, c.UseSsl)
	conn.SetTimeout(ldapOpTimeout)
	conn.Start()
	if c.UseStartTls && !c.UseSsl {
		// Scheitert StartTLS, wird abgebrochen und nie im Klartext weitergemacht.
		_ = raw.SetDeadline(time.Now().Add(ldapDialTimeout))
		if err := conn.StartTLS(t); err != nil {
			conn.Close()
			return nil, fmt.Errorf("StartTLS: %w", err)
		}
		_ = raw.SetDeadline(time.Time{})
	}
	return conn, nil
}

// bindService meldet das Dienstkonto an. Ohne Namen bleibt die Verbindung anonym; einen Namen ohne Passwort nähme mancher Server als
// „unauthenticated bind“ an, das ist deshalb ein Einstellungsfehler.
func bindService(conn *ldap.Conn, c *LDAPConfig) error {
	if c.LdapBindUser == "" {
		return nil
	}
	if c.LdapBindPassword == "" {
		return fmt.Errorf("%w: Passwort des Dienstkontos fehlt", ErrDirectoryConfig)
	}
	err := conn.Bind(c.LdapBindUser, c.LdapBindPassword)
	if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
		return fmt.Errorf("%w: Dienstkonto abgelehnt: %v", ErrDirectoryConfig, err)
	}
	return directoryError(err)
}

// withService führt fn auf einer Verbindung des Dienstkontos aus. Eine wiederverwendete Verbindung kann der Server inzwischen getrennt
// haben, dann wird mit der nächsten wiederholt; fn muss also mehrfach laufen dürfen.
func (l *LDAP) withService(ctx context.Context, c *LDAPConfig, fn func(*ldap.Conn) error) error {
	if err := acquire(ctx, l.service); err != nil {
		return err
	}
	defer func() { <-l.service }()
	key := c.connKey()
	for {
		conn, err := l.takeIdle(key), error(nil)
		reused := conn != nil
		if !reused {
			if conn, err = l.connect(ctx, c); err != nil {
				return err
			}
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		if !reused {
			err = bindService(conn, c)
		}
		bound := err == nil
		if bound {
			err = directoryError(fn(conn))
		}
		if !stop() {
			return ctx.Err()
		}
		lost := lostConnection(err)
		if bound && !lost {
			l.putIdle(conn, key)
			return err
		}
		conn.Close()
		if !lost || !reused {
			return err
		}
	}
}

func (l *LDAP) takeIdle(key string) *ldap.Conn {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.idle) > 0 {
		c := l.idle[len(l.idle)-1]
		l.idle = l.idle[:len(l.idle)-1]
		if c.key == key && time.Since(c.since) < ldapIdle && !c.IsClosing() {
			return c.Conn
		}
		go c.Close()
	}
	return nil
}

func (l *LDAP) putIdle(conn *ldap.Conn, key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || conn.IsClosing() {
		go conn.Close()
		return
	}
	l.idle = append(l.idle, idleConn{conn, key, time.Now()})
	if !l.reaping {
		l.reaping = true
		time.AfterFunc(ldapIdle, l.reap)
	}
}

func (l *LDAP) reap() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.idle = slices.DeleteFunc(l.idle, func(c idleConn) bool {
		old := time.Since(c.since) >= ldapIdle
		if old {
			go c.Close()
		}
		return old
	})
	if l.reaping = len(l.idle) > 0; l.reaping {
		time.AfterFunc(ldapIdle/2, l.reap)
	}
}

// lostConnection: kein Ergebnis des Servers, sondern ein Fehler der Verbindung.
func lostConnection(err error) bool {
	var le *ldap.Error
	if errors.As(err, &le) {
		return le.ResultCode == ldap.ErrorNetwork
	}
	return errors.Is(err, ErrDirectoryUnavailable)
}

func isDirectoryError(err error) bool {
	return errors.Is(err, ErrDirectoryUnavailable) || errors.Is(err, ErrDirectoryBusy) || errors.Is(err, ErrDirectoryConfig)
}

// directoryError ordnet Fehler des Verzeichnisses ein; falsche Zugangsdaten behandelt der Aufrufer.
func directoryError(err error) error {
	kind := ErrDirectoryUnavailable
	switch {
	case err == nil || isDirectoryError(err):
		return err
	case ldap.IsErrorWithCode(err, ldap.LDAPResultBusy):
		kind = ErrDirectoryBusy
	case ldap.IsErrorAnyOf(err, ldap.ErrorFilterCompile, ldap.LDAPResultInvalidDNSyntax, ldap.LDAPResultNoSuchObject,
		ldap.LDAPResultInsufficientAccessRights, ldap.LDAPResultAuthMethodNotSupported, ldap.LDAPResultConfidentialityRequired,
		ldap.LDAPResultStrongAuthRequired, ldap.LDAPResultInappropriateAuthentication, ldap.LDAPResultUnwillingToPerform):
		kind = ErrDirectoryConfig
	}
	return fmt.Errorf("%w: %w", kind, err)
}

func (l *LDAP) search(ctx context.Context, c *LDAPConfig, base string, scope, limit int, filter string, attrs []string) ([]*ldap.Entry, error) {
	var list []*ldap.Entry
	err := l.withService(ctx, c, func(conn *ldap.Conn) error {
		res, err := conn.Search(ldap.NewSearchRequest(base, scope, ldap.NeverDerefAliases, limit, int(ldapOpTimeout/time.Second), false, filter, attrs, nil))
		if res != nil {
			list = res.Entries
		}
		if ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) && len(list) > 0 {
			err = nil
		}
		return err
	})
	return list, err
}

// ── Anmeldung ──

// findUser sucht den Eintrag zu einem eingegebenen Namen. Bei mehreren Treffern zählt die Reihenfolge der Attribute (zuerst die Uid):
// sonst könnte ein selbst gewählter Anzeigename den Eintrag eines anderen verdecken.
func (l *LDAP) findUser(ctx context.Context, c *LDAPConfig, name string, extra ...string) (*ldap.Entry, error) {
	if name == "" || len(name) > maxNameLen {
		return nil, fmt.Errorf("%w: Name leer oder zu lang", ErrInvalidCredentials)
	}
	order := append([]string{c.LdapUidAttribute}, c.searchAttributes()...)
	attrs := slices.Concat([]string{c.LdapUsernameAttribute}, order, extra)
	slices.Sort(attrs)
	attrs = slices.DeleteFunc(slices.Compact(attrs), func(a string) bool { return a == "" })
	list, err := l.search(ctx, c, c.LdapBaseDn, ldap.ScopeWholeSubtree, ldapMatches, c.userFilter(name), attrs)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%w: kein Eintrag im Verzeichnis", ErrInvalidCredentials)
	}
	rank := func(e *ldap.Entry) int {
		for i, a := range order {
			if slices.ContainsFunc(e.GetEqualFoldAttributeValues(a), func(v string) bool { return strings.EqualFold(v, name) }) {
				return i
			}
		}
		return len(order)
	}
	if len(list) > 1 {
		l.log.Warn("Mehrere LDAP-Einträge passen zum Anmeldenamen", "treffer", len(list))
	}
	return slices.MinFunc(list, func(a, b *ldap.Entry) int { return rank(a) - rank(b) }), nil
}

// checkPassword meldet sich als der Eintrag an. Ein leeres Passwort wird nie gesendet.
func (l *LDAP) checkPassword(ctx context.Context, c *LDAPConfig, dn, password string) error {
	if dn == "" || password == "" {
		return ErrInvalidCredentials
	}
	if err := acquire(ctx, l.binds); err != nil {
		return err
	}
	defer func() { <-l.binds }()
	conn, err := l.connect(ctx, c)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetTimeout(ldapBindTimeout)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	err = conn.Bind(dn, password)
	if !stop() {
		return ctx.Err()
	}
	// Gesperrte und abgelaufene Konten melden Verzeichnisse mit verschiedenen Codes; für den Nutzer ist das alles „falsch“.
	if ldap.IsErrorAnyOf(err, ldap.LDAPResultInvalidCredentials, ldap.LDAPResultNoSuchObject, ldap.LDAPResultInappropriateAuthentication,
		ldap.LDAPResultInsufficientAccessRights, ldap.LDAPResultUnwillingToPerform, ldap.LDAPResultConstraintViolation) {
		return fmt.Errorf("%w: %v", ErrInvalidCredentials, err)
	}
	return directoryError(err)
}

// isAdmin prüft den Admin-Filter. Statt wie das Plugin alle Administratoren zu lesen, fragt es nach genau diesem Eintrag; das Ergebnis
// ist dasselbe, hängt aber nicht am Größenlimit des Servers.
func (l *LDAP) isAdmin(ctx context.Context, c *LDAPConfig, dn, username string) (bool, error) {
	if !c.hasAdminFilter() {
		return false, nil
	}
	base := c.LdapAdminBaseDn
	if base == "" {
		base = c.LdapBaseDn
	}
	filter, _ := replaceFold(parens(c.LdapAdminFilter), "{username}", ldap.EscapeFilter(username))
	scope := ldap.ScopeWholeSubtree
	if !c.EnableLdapAdminFilterMemberUid {
		top, err1 := ldap.ParseDN(base)
		own, err2 := ldap.ParseDN(dn)
		if err := errors.Join(err1, err2); err != nil {
			return false, fmt.Errorf("%w: %v", ErrDirectoryConfig, err)
		}
		if !top.EqualFold(own) && !top.AncestorOfFold(own) {
			return false, nil
		}
		base, scope = dn, ldap.ScopeBaseObject
	}
	list, err := l.search(ctx, c, base, scope, 1, filter, []string{"1.1"})
	return len(list) > 0, err
}

// Authenticate prüft das Passwort im Verzeichnis und liefert das zugehörige Konto; bei Bedarf wird es angelegt.
func (l *LDAP) Authenticate(ctx context.Context, name, password string) (*User, error) {
	c, err := l.config()
	if err != nil {
		return nil, err
	}
	if password == "" {
		return nil, ErrInvalidCredentials
	}
	entry, err := l.findUser(ctx, c, name, nameAttributes...)
	if err != nil {
		return nil, err
	}
	if err := l.checkPassword(ctx, c, entry.DN, password); err != nil {
		return nil, err
	}
	uid, username := entry.GetEqualFoldAttributeValue(c.LdapUidAttribute), entry.GetEqualFoldAttributeValue(c.LdapUsernameAttribute)
	if username == "" {
		return nil, fmt.Errorf("%w: Attribut %q fehlt bei %s", ErrDirectoryConfig, c.LdapUsernameAttribute, entry.DN)
	}
	admin, err := l.isAdmin(ctx, c, entry.DN, username)
	if err != nil {
		return nil, err
	}
	u, created, err := l.account(ctx, uid, username, admin)
	if u != nil && err == nil {
		takeDisplayName(ctx, l.users, l.log, u, entryName(entry, username))
	}
	if err != nil || !created || !c.EnableLdapProfileImageSync {
		return u, err
	}
	if err := l.firstImage(ctx, c, u.ID, entry.DN, uid); err != nil {
		l.log.Warn("Profilbild aus LDAP nicht übernommen", "nutzer", u.Name, "err", err)
	}
	return u, nil
}

func (l *LDAP) account(ctx context.Context, uid, username string, admin bool) (u *User, created bool, err error) {
	l.accounts.Lock()
	defer l.accounts.Unlock()
	c, err := l.config()
	if err != nil {
		return nil, false, err
	}
	linked := c.linked(uid)
	if !linked.IsEmpty() {
		if u, err = l.users.ByID(ctx, linked); err != nil {
			return nil, false, err
		}
	}
	if u == nil {
		// Nicht verknüpft, oder die Uid hat sich geändert: über den Namen suchen, aber nur unter Konten, die LDAP gehören.
		if u, err = l.users.ByName(ctx, username); err != nil {
			return nil, false, err
		}
		linked = dto.EmptyID
		if u != nil {
			if err := l.checkRelink(ctx, c, u, uid); err != nil {
				return nil, false, err
			}
		}
	}
	if u != nil && !strings.EqualFold(u.AuthProviderID, LDAPProviderID) {
		return nil, false, fmt.Errorf("%w: %s (%s)", ErrAccountConflict, u.Name, u.AuthProviderID)
	}
	if u == nil {
		if !c.CreateUsersFromLdap {
			return nil, false, fmt.Errorf("%w: %s", ErrCreationDisabled, username)
		}
		if u, err = l.create(ctx, c, username, admin); err != nil {
			return nil, false, err
		}
		created = true
	} else {
		if u.Name != username {
			if !ValidUsername(username) {
				err = ErrBadRequest
			} else if err = l.users.Rename(ctx, u.ID, username); err == nil {
				u.Name = username
			}
			if err != nil {
				l.log.Warn("Name aus LDAP nicht übernommen", "nutzer", u.Name, "neu", username, "err", err)
			}
		}
		if c.hasAdminFilter() && u.IsAdmin != admin {
			if err := l.users.SetAccess(ctx, u.ID, Access{Admin: &admin}); err != nil {
				return nil, false, err
			}
			u.IsAdmin = admin
			l.log.Info("Administratorrecht aus LDAP übernommen", "nutzer", u.Name, "admin", admin)
		}
	}
	if linked != u.ID && uid != "" {
		err := l.file.update(func(c *LDAPConfig) error { c.addUser(LdapUser{LinkedJellyfinUserId: u.ID, LdapUid: uid}); return nil })
		if err != nil {
			l.log.Error("Verknüpfung mit LDAP nicht gespeichert", "nutzer", u.Name, "err", err)
		}
	}
	return u, created, nil
}

// checkRelink verhindert, dass ein zweiter Eintrag mit gleichem Namen das Konto des ersten bekommt: Ein Konto wechselt die Uid nur,
// wenn es die bisherige im Verzeichnis nicht mehr gibt.
func (l *LDAP) checkRelink(ctx context.Context, c *LDAPConfig, u *User, uid string) error {
	i := slices.IndexFunc(c.LdapUsers, func(o LdapUser) bool { return o.LinkedJellyfinUserId == u.ID })
	if i < 0 || c.LdapUsers[i].LdapUid == uid || c.LdapUsers[i].LdapUid == "" || c.LdapUidAttribute == "" {
		return nil
	}
	filter := "(" + c.LdapUidAttribute + "=" + ldap.EscapeFilter(c.LdapUsers[i].LdapUid) + ")"
	list, err := l.search(ctx, c, c.LdapBaseDn, ldap.ScopeWholeSubtree, 1, filter, []string{"1.1"})
	if err == nil && len(list) > 0 {
		err = fmt.Errorf("%w: %s gehört im Verzeichnis zu einer anderen Uid", ErrAccountConflict, u.Name)
	}
	return err
}

func (l *LDAP) create(ctx context.Context, c *LDAPConfig, username string, admin bool) (*User, error) {
	if !ValidUsername(username) {
		return nil, fmt.Errorf("%w: %q ist als Benutzername nicht erlaubt", ErrCreationDisabled, username)
	}
	// Das Konto bekommt ein unbekanntes Passwort: Stellt jemand es später auf „Default“ um, wäre es sonst ohne Passwort offen.
	a := Access{Admin: &admin, AllFolders: &c.EnableAllFolders}
	if !c.EnableAllFolders {
		a.Folders = folderIDs(c.EnabledFolders)
	}
	u, err := l.users.Create(ctx, NewUser{username, unusableHash().String(), LDAPProviderID, LDAPProviderID, a})
	if err == nil {
		l.log.Info("Konto aus LDAP angelegt", "nutzer", username, "admin", admin)
	}
	return u, err
}

// ── Passwort ändern ──

// ChangePassword setzt das Passwort im Verzeichnis, wenn die Einstellungen das erlauben (AllowPassChange).
func (l *LDAP) ChangePassword(ctx context.Context, u *User, password string) error {
	c, err := l.config()
	if err != nil {
		return err
	}
	if !c.AllowPassChange || password == "" {
		return ErrPasswordUnsupported
	}
	entry, err := l.findUser(ctx, c, u.Name)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			err = fmt.Errorf("%w: %s nicht im Verzeichnis", ErrNotFound, u.Name)
		}
		return err
	}
	err = l.withService(ctx, c, func(conn *ldap.Conn) error {
		root, err := conn.Search(ldap.NewSearchRequest("", ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 5, false, "(objectClass=*)",
			[]string{"supportedExtension"}, nil))
		if err != nil {
			return err
		}
		if len(root.Entries) > 0 && slices.Contains(root.Entries[0].GetEqualFoldAttributeValues("supportedExtension"), oidPasswordModify) {
			_, err = conn.PasswordModify(ldap.NewPasswordModifyRequest(entry.DN, "", password))
			return err
		}
		if c.LdapPasswordAttribute == "" {
			return fmt.Errorf("%w: LdapPasswordAttribute fehlt", ErrDirectoryConfig)
		}
		m := ldap.NewModifyRequest(entry.DN, nil)
		m.Replace(c.LdapPasswordAttribute, []string{password})
		return conn.Modify(m)
	})
	if ldap.IsErrorAnyOf(err, ldap.LDAPResultUnwillingToPerform, ldap.LDAPResultInsufficientAccessRights) {
		return fmt.Errorf("%w: %v", ErrPasswordUnsupported, err)
	}
	return err
}

// ── Profilbilder ──

func (l *LDAP) firstImage(ctx context.Context, c *LDAPConfig, id dto.ID, dn, uid string) error {
	list, err := l.search(ctx, c, dn, ldap.ScopeBaseObject, 1, "(objectClass=*)", []string{c.LdapProfileImageAttribute})
	if err != nil || len(list) == 0 {
		return err
	}
	raw := list[0].GetEqualFoldRawAttributeValue(c.LdapProfileImageAttribute)
	if len(raw) == 0 {
		return nil
	}
	img, err := l.image(ctx, c, raw)
	if err != nil {
		return err
	}
	if err := l.users.SetImage(ctx, id, img); err != nil {
		return err
	}
	return l.setImageHashes(map[dto.ID]string{id: imageHash(img.Data)})
}

func (l *LDAP) setImageHashes(hashes map[dto.ID]string) error {
	if len(hashes) == 0 {
		return nil
	}
	return l.file.update(func(c *LDAPConfig) error {
		for i, u := range c.LdapUsers {
			if h, ok := hashes[u.LinkedJellyfinUserId]; ok {
				c.LdapUsers[i].ProfileImageHash = h
			}
		}
		return nil
	})
}

func imageHash(b []byte) string {
	h := md5.Sum(b) // Format des Plugins, nur zum Erkennen von Änderungen
	return base64.StdEncoding.EncodeToString(h[:])
}

func (l *LDAP) image(ctx context.Context, c *LDAPConfig, raw []byte) (Image, error) {
	format := c.LdapProfileImageFormat
	text := strings.Join(strings.Fields(string(raw)), "")
	if format == ImageDefault || format == "" {
		if slices.ContainsFunc(raw, func(b byte) bool { return b == 0x7f || b < 0x20 && b != '\n' && b != '\r' && b != '\t' }) {
			format = ImageBinary
		} else if _, err := base64.StdEncoding.DecodeString(text); err == nil {
			format = ImageBase64
		} else {
			format = ImageURL
		}
	}
	switch format {
	case ImageBinary:
		return checkImage(raw)
	case ImageBase64:
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return Image{}, err
		}
		return checkImage(b)
	case ImageURL:
		return l.fetchURL(ctx, string(raw))
	}
	return Image{}, fmt.Errorf("%w: Bildformat %q", ErrDirectoryConfig, format)
}

// nameAttributes sind die üblichen Attribute für den vollen Namen (inetOrgPerson, Active Directory).
var nameAttributes = []string{"displayName", "givenName", "sn"}

func entryName(e *ldap.Entry, username string) string {
	return displayName(username, e.GetEqualFoldAttributeValue("displayName"), e.GetEqualFoldAttributeValue("givenName"), e.GetEqualFoldAttributeValue("sn"))
}

// SyncNames übernimmt die Anzeigenamen aller Konten, die LDAP gehören, auch wenn sie sich länger nicht angemeldet haben.
func (l *LDAP) SyncNames(ctx context.Context, progress func(percent float64)) error {
	if !l.Enabled() {
		return nil
	}
	c, err := l.config()
	if err != nil {
		return err
	}
	all, err := l.users.All(ctx)
	if err != nil {
		return err
	}
	uids := map[dto.ID]string{}
	for _, x := range c.LdapUsers {
		uids[x.LinkedJellyfinUserId] = x.LdapUid
	}
	for i, u := range all {
		if progress != nil {
			progress(100 * float64(i) / float64(len(all)))
		}
		if !strings.EqualFold(u.AuthProviderID, LDAPProviderID) {
			continue
		}
		entry, err := l.findUser(ctx, c, cmp.Or(uids[u.ID], u.Name), nameAttributes...)
		if err != nil {
			if ctx.Err() != nil || isDirectoryError(err) {
				return err
			}
			l.log.Debug("Kein Anzeigename aus LDAP", "nutzer", u.Name, "err", err)
			continue
		}
		// Nur der eigene Eintrag: Über Suchattribute wie mail oder displayName träfe man sonst auf fremde.
		if !strings.EqualFold(entry.GetEqualFoldAttributeValue(c.LdapUidAttribute), uids[u.ID]) && !strings.EqualFold(entry.GetEqualFoldAttributeValue(c.LdapUsernameAttribute), u.Name) {
			continue
		}
		takeDisplayName(ctx, l.users, l.log, u, entryName(entry, u.Name))
	}
	if progress != nil {
		progress(100)
	}
	return nil
}

// SyncImages gleicht die Profilbilder mit dem Verzeichnis ab (Aufgabe „LdapProfileImageSync“, im Plugin alle 24 Stunden).
func (l *LDAP) SyncImages(ctx context.Context, progress func(percent float64)) error {
	if !l.Config().EnableLdapProfileImageSync {
		return nil // die Aufgabe läuft täglich, auch wenn gar kein Verzeichnis eingetragen ist
	}
	c, err := l.config()
	if err != nil {
		return err
	}
	hashes := map[dto.ID]string{}
	defer func() {
		if err := l.setImageHashes(hashes); err != nil {
			l.log.Error("Stand der Profilbilder nicht gespeichert", "err", err)
		}
	}()
	for i, link := range c.LdapUsers {
		if progress != nil {
			progress(100 * float64(i) / float64(len(c.LdapUsers)))
		}
		if err := l.syncImage(ctx, c, link, hashes); err != nil {
			// Ist das Verzeichnis weg, hört der Abgleich auf, statt Bilder für fehlend zu halten.
			if ctx.Err() != nil || isDirectoryError(err) {
				return err
			}
			l.log.Warn("Profilbild nicht abgeglichen", "uid", link.LdapUid, "err", err)
		}
	}
	if progress != nil {
		progress(100)
	}
	return nil
}

func (l *LDAP) syncImage(ctx context.Context, c *LDAPConfig, link LdapUser, hashes map[dto.ID]string) error {
	u, err := l.users.ByID(ctx, link.LinkedJellyfinUserId)
	if err != nil || u == nil {
		return err
	}
	entry, err := l.findUser(ctx, c, link.LdapUid, c.LdapProfileImageAttribute)
	if err != nil {
		return err
	}
	raw := entry.GetEqualFoldRawAttributeValue(c.LdapProfileImageAttribute)
	if len(raw) == 0 {
		if !c.RemoveImagesNotInLdap || !u.HasImage {
			return nil
		}
		hashes[u.ID] = ""
		return l.users.DeleteImage(ctx, u.ID)
	}
	img, err := l.image(ctx, c, raw)
	if err != nil {
		return err
	}
	hash := imageHash(img.Data)
	if u.HasImage && hash == link.ProfileImageHash {
		return nil
	}
	if err := l.users.SetImage(ctx, u.ID, img); err != nil {
		return err
	}
	hashes[u.ID] = hash
	return nil
}
