package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// So schreibt der XmlSerializer von .NET die Dateien der Plugins; dazu Elemente, die dieses Programm nicht kennt.
const ldapXML = `<?xml version="1.0" encoding="utf-8"?>
<PluginConfiguration xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
  <LdapUsers>
    <LdapUser>
      <LinkedJellyfinUserId>0a1b2c3d-4e5f-6071-8293-a4b5c6d7e8f9</LinkedJellyfinUserId>
      <LdapUid>max</LdapUid>
      <ProfileImageHash>1B2M2Y8AsgTpgAmY7PhCfg==</ProfileImageHash>
      <Extra a="1">x &amp; y</Extra>
    </LdapUser>
  </LdapUsers>
  <LdapServer>ldap.example.test</LdapServer>
  <LdapPort>636</LdapPort>
  <UseSsl>true</UseSsl>
  <UseStartTls>false</UseStartTls>
  <SkipSslVerify>false</SkipSslVerify>
  <LdapBindUser>cn=dienst,dc=home</LdapBindUser>
  <LdapBindPassword>a&lt;b&amp;c"ü </LdapBindPassword>
  <LdapBaseDn>dc=home</LdapBaseDn>
  <LdapSearchFilter>(&amp;(memberOf=cn=Warez,dc=home)(o=true))</LdapSearchFilter>
  <LdapAdminBaseDn />
  <LdapAdminFilter>_disabled_</LdapAdminFilter>
  <EnableLdapAdminFilterMemberUid>false</EnableLdapAdminFilterMemberUid>
  <LdapSearchAttributes>uid, cn, mail, displayName</LdapSearchAttributes>
  <LdapClientCertPath />
  <LdapClientKeyPath />
  <LdapRootCaPath />
  <CreateUsersFromLdap>true</CreateUsersFromLdap>
  <AllowPassChange>false</AllowPassChange>
  <LdapUidAttribute>uid</LdapUidAttribute>
  <LdapUsernameAttribute>cn</LdapUsernameAttribute>
  <LdapPasswordAttribute>userPassword</LdapPasswordAttribute>
  <EnableLdapProfileImageSync>true</EnableLdapProfileImageSync>
  <RemoveImagesNotInLdap>true</RemoveImagesNotInLdap>
  <LdapProfileImageAttribute>jpegphoto</LdapProfileImageAttribute>
  <LdapProfileImageFormat>Default</LdapProfileImageFormat>
  <EnableAllFolders>false</EnableAllFolders>
  <EnabledFolders>
    <string>f137a2dd21bbc1b99aa5c0f6bf02a805</string>
    <string>a656b907eb3a73532e40e44b968d0225</string>
  </EnabledFolders>
  <Neues xsi:type="xsd:string"><Tief>wert</Tief><Leer /></Neues>
</PluginConfiguration>`

const ssoXML = `<?xml version="1.0" encoding="utf-8"?>
<PluginConfiguration xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
  <SamlConfigs>
    <item>
      <key>
        <string>alt</string>
      </key>
      <value>
        <PluginConfiguration>
          <SamlEndpoint>https://saml.example.test/</SamlEndpoint>
          <Enabled>false</Enabled>
          <EnableAuthorization>false</EnableAuthorization>
          <EnableAllFolders>false</EnableAllFolders>
          <Roles />
          <EnableFolderRoles>false</EnableFolderRoles>
          <EnableLiveTvRoles>false</EnableLiveTvRoles>
          <EnableLiveTv>false</EnableLiveTv>
          <EnableLiveTvManagement>false</EnableLiveTvManagement>
          <NewPath>false</NewPath>
          <CanonicalLinks />
        </PluginConfiguration>
      </value>
    </item>
  </SamlConfigs>
  <OidConfigs>
    <item>
      <key>
        <string>3DNS</string>
      </key>
      <value>
        <PluginConfiguration>
          <OidEndpoint>https://sso.example.test/oidc</OidEndpoint>
          <OidClientId>jellyfin</OidClientId>
          <OidSecret>geheim</OidSecret>
          <Enabled>true</Enabled>
          <EnableAuthorization>true</EnableAuthorization>
          <EnableAllFolders>false</EnableAllFolders>
          <EnabledFolders />
          <AdminRoles>
            <string>Admins</string>
          </AdminRoles>
          <Roles>
            <string>Warez</string>
          </Roles>
          <EnableFolderRoles>true</EnableFolderRoles>
          <EnableLiveTvRoles>false</EnableLiveTvRoles>
          <EnableLiveTv>false</EnableLiveTv>
          <EnableLiveTvManagement>false</EnableLiveTvManagement>
          <FolderRoleMappings>
            <FolderRoleMappings>
              <Role>Warez</Role>
              <Folders>
                <string>f137a2dd21bbc1b99aa5c0f6bf02a805</string>
              </Folders>
            </FolderRoleMappings>
          </FolderRoleMappings>
          <RoleClaim>groups</RoleClaim>
          <OidScopes>
            <string>groups</string>
          </OidScopes>
          <SchemeOverride>https</SchemeOverride>
          <PortOverride>443</PortOverride>
          <NewPath>true</NewPath>
          <CanonicalLinks>
            <item>
              <key>
                <string>max</string>
              </key>
              <value>
                <guid>0a1b2c3d-4e5f-6071-8293-a4b5c6d7e8f9</guid>
              </value>
            </item>
          </CanonicalLinks>
          <DisableHttps>false</DisableHttps>
          <DisablePushedAuthorization>false</DisablePushedAuthorization>
          <DoNotValidateEndpoints>false</DoNotValidateEndpoints>
          <DoNotValidateIssuerName>false</DoNotValidateIssuerName>
          <DoNotLoadProfile>false</DoNotLoadProfile>
          <Zukunft>1</Zukunft>
        </PluginConfiguration>
      </value>
    </item>
  </OidConfigs>
</PluginConfiguration>`

// Lesen und Schreiben ergibt dieselbe Datei, samt unbekannter Elemente.
func TestConfigRoundtrip(t *testing.T) {
	t.Parallel()
	l := defaultLDAPConfig()
	check(t, unmarshalConfig([]byte("\ufeff"+ldapXML), l))
	if got := string(marshalConfig(l)); got != ldapXML {
		t.Errorf("LDAP:\n%s", got)
	}
	if l.LdapBindPassword != `a<b&c"ü ` || l.LdapPort != 636 || !l.configured() || l.hasAdminFilter() || len(l.EnabledFolders) != 2 ||
		l.linked("max") != dto.MustID("0a1b2c3d4e5f60718293a4b5c6d7e8f9") {
		t.Errorf("%+v", l)
	}
	s := defaultSSOConfig()
	check(t, unmarshalConfig([]byte(ssoXML), s))
	if got := string(marshalConfig(s)); got != ssoXML {
		t.Errorf("SSO:\n%s", got)
	}
	c := s.OidConfigs["3DNS"]
	if c.PortOverride == nil || *c.PortOverride != 443 || c.FolderRoleMapping[0].Folders[0] == "" || c.DefaultUsernameClaim != nil || c.LiveTvRoles != nil {
		t.Errorf("%+v", c)
	}
	nilPort := strings.Replace(ssoXML, "<PortOverride>443</PortOverride>", `<PortOverride xsi:nil="true" />`, 1)
	check(t, unmarshalConfig([]byte(nilPort), s))
	if s.OidConfigs["3DNS"].PortOverride != nil {
		t.Error("xsi:nil nicht erkannt")
	}
}

func TestConfigFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "unter", "LDAP-Auth.xml")
	l := NewLDAP(path, newUsers(), quiet)
	if l.Enabled() || l.Config().LdapUidAttribute != "uid" {
		t.Error("fehlende Datei gilt als eingerichtet")
	}
	check(t, l.SetConfigJSON([]byte(`{"LdapServer":"ldap.test","LdapPort":"389","LdapProfileImageFormat":"base64","-":["<x/>"]}`)))
	if c := l.Config(); !l.Enabled() || c.LdapPort != 389 || !c.CreateUsersFromLdap || c.LdapProfileImageFormat != ImageBase64 || c.Unknown != nil {
		t.Errorf("%+v", c)
	}
	if st := must(os.Stat(path)); st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
	if files := must(os.ReadDir(filepath.Dir(path))); len(files) != 1 {
		t.Error("Zwischendatei bleibt liegen")
	}

	// Unbekanntes übersteht auch die Einstellungsseite.
	check(t, os.WriteFile(path, []byte(ldapXML), 0o600))
	check(t, os.Chmod(path, 0o640))
	check(t, l.Reload())
	check(t, l.SetConfigJSON(must(json.Marshal(l.Config()))))
	if got := string(must(os.ReadFile(path))); got != ldapXML {
		t.Errorf("%s", got)
	}
	if st := must(os.Stat(path)); st.Mode().Perm() != 0o600 {
		t.Error("Datei bleibt für andere lesbar")
	}
	old := l.Config()
	wantErr(t, l.SetConfigJSON([]byte(`{"LdapPort":"x"}`)), ErrBadRequest)
	if l.Config() != old {
		t.Error("fehlerhafte Eingabe übernommen")
	}

	// Eine kaputte Datei wird nicht überschrieben.
	for _, bad := range []string{"<PluginConfiguration><LdapPort>x</LdapPort></PluginConfiguration>", "<Andere/>", "", "<PluginConfiguration>",
		strings.Repeat("<PluginConfiguration>", 50)} {
		check(t, os.WriteFile(path, []byte(bad), 0o600))
		if l.Reload() == nil || l.Enabled() || l.SetConfigJSON([]byte(`{}`)) == nil || string(must(os.ReadFile(path))) != bad {
			t.Errorf("%.40q", bad)
		}
	}
}

func TestSSOConfigJSON(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "SSO-Auth.xml")
	check(t, os.WriteFile(path, []byte(ssoXML), 0o600))
	s := NewSSO(path, SSOOptions{Log: quiet})
	b := must(json.Marshal(s.Config()))
	if !strings.Contains(string(b), `"FolderRoleMapping":[{"Role":"Warez"`) || !strings.Contains(string(b), `"max":"0a1b2c3d4e5f60718293a4b5c6d7e8f9"`) {
		t.Errorf("%s", b)
	}
	before := s.Config()
	check(t, s.SetConfigJSON(b))
	if !reflect.DeepEqual(before, s.Config()) || string(must(os.ReadFile(path))) != ssoXML {
		t.Error("JSON verändert die Einstellungen")
	}
}
