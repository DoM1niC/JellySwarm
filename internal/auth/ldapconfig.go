package auth

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"github.com/go-ldap/ldap/v3"
)

const defaultLDAPServer = "ldap-server.contoso.com" // Vorgabe des Plugins, heißt: nicht eingerichtet

// LDAPPluginID ist die Kennung des LDAP-Plugins (für /Plugins/{id}/Configuration).
var LDAPPluginID = dto.MustID("958aad6637844d2ab89aa7b6fab6e25c")

// LDAPConfig ist der Inhalt von LDAP-Auth.xml.
type LDAPConfig struct {
	LdapUsers                      []LdapUser `item:"LdapUser"`
	LdapServer                     string
	LdapPort                       int
	UseSsl                         bool
	UseStartTls                    bool
	SkipSslVerify                  bool
	LdapBindUser                   string
	LdapBindPassword               string
	LdapBaseDn                     string
	LdapSearchFilter               string
	LdapAdminBaseDn                string
	LdapAdminFilter                string
	EnableLdapAdminFilterMemberUid bool
	LdapSearchAttributes           string
	LdapClientCertPath             string
	LdapClientKeyPath              string
	LdapRootCaPath                 string
	CreateUsersFromLdap            bool
	AllowPassChange                bool
	LdapUidAttribute               string
	LdapUsernameAttribute          string
	LdapPasswordAttribute          string
	EnableLdapProfileImageSync     bool
	RemoveImagesNotInLdap          bool
	LdapProfileImageAttribute      string
	LdapProfileImageFormat         ImageFormat
	EnableAllFolders               bool
	EnabledFolders                 []string
	PasswordResetUrl               string  `cfg:",omit" json:",omitzero"`
	Unknown                        Unknown `json:"-"`
}

// LdapUser verknüpft einen Eintrag im Verzeichnis mit einem Konto.
type LdapUser struct {
	LinkedJellyfinUserId dto.ID
	LdapUid              string
	ProfileImageHash     string
	Unknown              Unknown `json:"-"`
}

// ImageFormat sagt, wie das Bild im Attribut liegt.
type ImageFormat string

const (
	ImageDefault ImageFormat = "Default" // selbst erkennen
	ImageBinary  ImageFormat = "Binary"
	ImageBase64  ImageFormat = "Base64"
	ImageURL     ImageFormat = "Url"
)

// Values liefert alle erlaubten Werte.
func (ImageFormat) Values() []string {
	return []string{string(ImageDefault), string(ImageBinary), string(ImageBase64), string(ImageURL)}
}

func defaultLDAPConfig() *LDAPConfig {
	return &LDAPConfig{
		LdapServer: defaultLDAPServer, LdapPort: 389, UseSsl: true,
		LdapBindUser: "CN=BindUser,DC=contoso,DC=com", LdapBindPassword: "password", LdapBaseDn: "o=domains,dc=contoso,dc=com",
		LdapSearchFilter: "(memberOf=CN=JellyfinUsers,DC=contoso,DC=com)", LdapAdminFilter: "(enabledService=JellyfinAdministrator)",
		LdapSearchAttributes: "uid, cn, mail, displayName", CreateUsersFromLdap: true,
		LdapUidAttribute: "uid", LdapUsernameAttribute: "cn", LdapPasswordAttribute: "userPassword",
		LdapProfileImageAttribute: "jpegphoto", LdapProfileImageFormat: ImageDefault,
		EnabledFolders: []string{}, LdapUsers: []LdapUser{},
	}
}

func (c *LDAPConfig) configured() bool {
	s := strings.TrimSpace(c.LdapServer)
	return s != "" && !strings.EqualFold(s, defaultLDAPServer)
}

// addUser ersetzt alle Einträge zu diesem Konto und zu dieser Uid (wie AddUser im Plugin).
func (c *LDAPConfig) addUser(u LdapUser) {
	c.LdapUsers = slices.DeleteFunc(c.LdapUsers, func(o LdapUser) bool {
		return o.LinkedJellyfinUserId == u.LinkedJellyfinUserId || o.LdapUid == u.LdapUid
	})
	c.LdapUsers = append(c.LdapUsers, u)
}

func (c *LDAPConfig) linked(uid string) dto.ID {
	for _, u := range c.LdapUsers {
		if uid != "" && u.LdapUid == uid {
			return u.LinkedJellyfinUserId
		}
	}
	return dto.EmptyID
}

func (c *LDAPConfig) hasAdminFilter() bool {
	return c.LdapAdminFilter != "" && c.LdapAdminFilter != "_disabled_"
}

func (c *LDAPConfig) searchAttributes() []string {
	return strings.FieldsFunc(c.LdapSearchAttributes, func(r rune) bool { return r == ',' || r == ' ' })
}

// userFilter bildet den Suchfilter wie das Plugin; der Name ist nach RFC 4515 maskiert.
func (c *LDAPConfig) userFilter(name string) string {
	name = ldap.EscapeFilter(name)
	filter := parens(c.LdapSearchFilter)
	if s, ok := replaceFold(filter, "{username}", name); ok {
		return s
	}
	var b strings.Builder
	b.WriteString("(&" + filter + "(|")
	for _, a := range c.searchAttributes() {
		b.WriteString("(" + a + "=" + name + ")")
	}
	b.WriteString("))")
	return b.String()
}

// parens ergänzt fehlende äußere Klammern.
func parens(filter string) string {
	filter = strings.TrimSpace(filter)
	if filter != "" && filter[0] != '(' {
		return "(" + filter + ")"
	}
	return filter
}

// replaceFold ersetzt alle Vorkommen von old (ASCII) ohne Rücksicht auf Groß-/Kleinschreibung.
func replaceFold(s, old, new string) (string, bool) {
	var b strings.Builder
	found := false
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && strings.EqualFold(s[i:i+len(old)], old) {
			b.WriteString(new)
			i, found = i+len(old), true
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), found
}

// addresses liefert Name und Adresse der Server; wie im Original mehrere, durch Leerzeichen getrennt, auch als name:port.
func (c *LDAPConfig) addresses() (list [][2]string) {
	for _, s := range strings.Fields(c.LdapServer) {
		host, port, err := net.SplitHostPort(s)
		if err != nil {
			host, port = strings.Trim(s, "[]"), strconv.Itoa(c.LdapPort)
		}
		list = append(list, [2]string{host, net.JoinHostPort(host, port)})
	}
	return list
}

// tls lädt eigene CA und Client-Zertifikat. Mit eigener CA gilt nur diese.
func (c *LDAPConfig) tls(host string) (*tls.Config, error) {
	if !c.UseSsl && !c.UseStartTls {
		return nil, nil
	}
	t := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: c.SkipSslVerify}
	if c.LdapRootCaPath != "" && !c.SkipSslVerify {
		pem, err := os.ReadFile(c.LdapRootCaPath)
		if err != nil {
			return nil, fmt.Errorf("Stammzertifikat: %w", err)
		}
		if t.RootCAs = x509.NewCertPool(); !t.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("Stammzertifikat: keine PEM-Zertifikate in der Datei")
		}
	}
	if c.LdapClientCertPath != "" && c.LdapClientKeyPath != "" {
		cert, err := tls.LoadX509KeyPair(c.LdapClientCertPath, c.LdapClientKeyPath)
		if err != nil {
			return nil, fmt.Errorf("Client-Zertifikat: %w", err)
		}
		t.Certificates = []tls.Certificate{cert}
	}
	return t, nil
}

// connKey ändert sich, sobald offene Verbindungen des Dienstkontos nicht mehr zu den Einstellungen passen.
func (c *LDAPConfig) connKey() string {
	return fmt.Sprintf("%#v", []any{c.LdapServer, c.LdapPort, c.UseSsl, c.UseStartTls, c.SkipSslVerify, c.LdapBindUser, c.LdapBindPassword,
		c.LdapClientCertPath, c.LdapClientKeyPath, c.LdapRootCaPath})
}

// folderIDs liest die Bibliotheken aus den Einstellungen; Unlesbares entfällt.
func folderIDs(list []string) []dto.ID {
	ids := []dto.ID{}
	for _, s := range list {
		if id, err := dto.ParseID(s); err == nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
