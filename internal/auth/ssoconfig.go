package auth

import (
	"net/url"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// SSOPluginID ist die Kennung des SSO-Plugins (für /Plugins/{id}/Configuration).
var SSOPluginID = dto.MustID("505ce9d1d91642fa86ca673ef241d7df")

// SSOConfig ist der Inhalt von SSO-Auth.xml.
type SSOConfig struct {
	SamlConfigs map[string]SamlConfig
	OidConfigs  map[string]OidConfig
	Unknown     Unknown `json:"-"`
}

func defaultSSOConfig() *SSOConfig {
	return &SSOConfig{SamlConfigs: map[string]SamlConfig{}, OidConfigs: map[string]OidConfig{}}
}

// OidConfig beschreibt einen OpenID-Anbieter.
type OidConfig struct {
	OidEndpoint                string `cfg:",omit" json:",omitzero"`
	OidClientId                string `cfg:",omit" json:",omitzero"`
	OidSecret                  string `cfg:",omit" json:",omitzero"`
	Enabled                    bool
	EnableAuthorization        bool
	EnableAllFolders           bool
	EnabledFolders             []string `json:",omitzero"`
	AdminRoles                 []string `json:",omitzero"`
	Roles                      []string `json:",omitzero"`
	EnableFolderRoles          bool
	EnableLiveTvRoles          bool
	EnableLiveTv               bool
	EnableLiveTvManagement     bool
	LiveTvRoles                []string        `json:",omitzero"`
	LiveTvManagementRoles      []string        `json:",omitzero"`
	FolderRoleMapping          []FolderRoleMap `cfg:"FolderRoleMappings" item:"FolderRoleMappings" json:",omitzero"`
	RoleClaim                  string          `cfg:",omit" json:",omitzero"`
	OidScopes                  []string        `json:",omitzero"`
	DefaultProvider            string          `cfg:",omit" json:",omitzero"`
	SchemeOverride             string          `cfg:",omit" json:",omitzero"`
	PortOverride               *int            `json:",omitzero"`
	NewPath                    bool
	CanonicalLinks             map[string]dto.ID
	DefaultUsernameClaim       *string `json:",omitzero"` // fehlt: preferred_username; leer: sub (so verhält sich das Plugin)
	AvatarUrlFormat            string  `cfg:",omit" json:",omitzero"`
	DisableHttps               bool
	DisablePushedAuthorization bool
	DoNotValidateEndpoints     bool
	DoNotValidateIssuerName    bool
	DoNotLoadProfile           bool
	Unknown                    Unknown `json:"-"`
}

// SamlConfig wird nur erhalten; SAML-Anmeldungen gibt es hier nicht.
type SamlConfig struct {
	SamlEndpoint           string `cfg:",omit" json:",omitzero"`
	SamlClientId           string `cfg:",omit" json:",omitzero"`
	SamlCertificate        string `cfg:",omit" json:",omitzero"`
	Enabled                bool
	EnableAuthorization    bool
	EnableAllFolders       bool
	EnabledFolders         []string `json:",omitzero"`
	AdminRoles             []string `json:",omitzero"`
	Roles                  []string `json:",omitzero"`
	EnableFolderRoles      bool
	EnableLiveTvRoles      bool
	EnableLiveTv           bool
	EnableLiveTvManagement bool
	LiveTvRoles            []string        `json:",omitzero"`
	LiveTvManagementRoles  []string        `json:",omitzero"`
	FolderRoleMapping      []FolderRoleMap `cfg:"FolderRoleMappings" item:"FolderRoleMappings" json:",omitzero"`
	DefaultProvider        string          `cfg:",omit" json:",omitzero"`
	SchemeOverride         string          `cfg:",omit" json:",omitzero"`
	PortOverride           *int            `json:",omitzero"`
	NewPath                bool
	CanonicalLinks         map[string]dto.ID
	Unknown                Unknown `json:"-"`
}

// FolderRoleMap gibt einer Rolle Bibliotheken.
type FolderRoleMap struct {
	Role    string   `cfg:",omit" json:",omitzero"`
	Folders []string `json:",omitzero"`
	Unknown Unknown  `json:"-"`
}

// base entspricht GetRequestBase: Schema und Port lassen sich für Anlagen hinter einem Proxy vorgeben.
func (c *OidConfig) base(scheme, hostport, basePath string) string {
	u := url.URL{Host: hostport}
	host, port := u.Hostname(), u.Port()
	if c.PortOverride != nil {
		port = itoa(*c.PortOverride)
	}
	if port == "80" && scheme == "http" || port == "443" && scheme == "https" {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return c.scheme(scheme) + "://" + host + strings.TrimRight(basePath, "/")
}

func (c *OidConfig) scheme(scheme string) string {
	if c.SchemeOverride == "http" || c.SchemeOverride == "https" {
		return c.SchemeOverride
	}
	return scheme
}

func (c *OidConfig) scopes() string {
	list := []string{"openid", "profile"}
	for _, s := range c.OidScopes {
		for _, x := range strings.Fields(s) {
			if !slices.Contains(list, x) {
				list = append(list, x)
			}
		}
	}
	return strings.Join(list, " ")
}

// grant ist, was der Anbieter über einen Nutzer aussagt, übersetzt in Rechte.
type grant struct {
	username, avatar, label  string // label ist der Anzeigename
	admin                    bool
	folders                  []string
	liveTV, liveTVManagement bool
}

// evaluate wertet die Angaben des Anbieters aus wie OidPost im Plugin. ok ist false, wenn der Zugang fehlt.
func (c *OidConfig) evaluate(claims []claim) (g grant, ok bool) {
	g.liveTV, g.liveTVManagement = c.EnableLiveTv, c.EnableLiveTvManagement
	if !c.EnableFolderRoles {
		g.folders = slices.Clone(c.EnabledFolders)
	}
	g.avatar = c.AvatarUrlFormat
	nameClaim := "preferred_username"
	if c.DefaultUsernameClaim != nil {
		nameClaim = strings.TrimSpace(*c.DefaultUsernameClaim)
	}
	unverified := false
	sub, full, given, family := "", "", "", ""
	for _, x := range claims {
		g.avatar = strings.ReplaceAll(g.avatar, "@{"+x.name+"}", x.value)
		switch x.name {
		case "name":
			full = x.value
		case "given_name":
			given = x.value
		case "family_name":
			family = x.value
		}
		switch {
		case x.value == "":
		case x.name == nameClaim:
			g.username = x.value
		case x.name == "sub":
			sub = x.value
		case x.name == "email_verified":
			unverified = x.value != "true"
		}
	}
	if nameClaim == "email" && unverified {
		return g, false // sonst übernähme jeder fremde Konten, der beim Anbieter eine beliebige Adresse eintragen darf
	}
	if g.username == "" {
		g.username = sub
	}
	g.label = displayName(g.username, full, given, family)
	ok = len(c.Roles) == 0
	for _, role := range rolesIn(c.RoleClaim, claims) {
		ok = ok || slices.Contains(c.Roles, role)
		g.admin = g.admin || slices.Contains(c.AdminRoles, role)
		if c.EnableFolderRoles {
			for _, m := range c.FolderRoleMapping {
				if role == strings.TrimSpace(m.Role) {
					g.folders = append(g.folders, m.Folders...)
				}
			}
		}
		if c.EnableLiveTvRoles {
			g.liveTV = g.liveTV || slices.Contains(c.LiveTvRoles, role)
			g.liveTVManagement = g.liveTVManagement || slices.Contains(c.LiveTvManagementRoles, role)
		}
	}
	return g, ok && g.username != "" && len(g.username) <= maxNameLen
}

// access sind die Rechte, die ins Konto geschrieben werden.
func (c *OidConfig) access(g grant) Access {
	a := Access{LiveTV: &g.liveTV, LiveTVManagement: &g.liveTVManagement}
	if c.EnableAuthorization {
		a.Admin, a.AllFolders = &g.admin, &c.EnableAllFolders
		if !c.EnableAllFolders {
			a.Folders = folderIDs(g.folders)
		}
	}
	return a
}
