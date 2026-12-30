package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	idpTimeout  = 10 * time.Second
	idpMaxBody  = 1 << 20
	idpCacheFor = time.Hour
)

const wellKnown = "/.well-known/openid-configuration"

// idpClient spricht mit dem Anbieter. Antworten sind begrenzt, und Weiterleitungen bleiben beim selben Server: Sonst wanderten Code und
// Geheimnis mit.
func idpClient(base http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout: idpTimeout, Transport: limitedTransport{base},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if first := via[0]; len(via) > 3 || first.Method != http.MethodGet || r.URL.Host != first.URL.Host || r.URL.Scheme != first.URL.Scheme {
				return errors.New("Weiterleitung des Anbieters nicht erlaubt")
			}
			return nil
		},
	}
}

type limitedTransport struct{ base http.RoundTripper }

func (t limitedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", userAgent)
	res, err := t.base.RoundTrip(r)
	if err == nil {
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(res.Body, idpMaxBody), res.Body}
	}
	return res, err
}

// idp ist ein Anbieter nach dem Lesen seiner Beschreibung.
type idp struct {
	Issuer      string   `json:"issuer"`
	AuthURL     string   `json:"authorization_endpoint"`
	TokenURL    string   `json:"token_endpoint"`
	UserInfoURL string   `json:"userinfo_endpoint"`
	JWKSURL     string   `json:"jwks_uri"`
	PARURL      string   `json:"pushed_authorization_request_endpoint"`
	Algorithms  []string `json:"id_token_signing_alg_values_supported"`
	IssInReply  bool     `json:"authorization_response_iss_parameter_supported"`

	host     string
	provider *oidc.Provider
	fetched  time.Time
}

var signingAlgs = []string{oidc.RS256, oidc.RS384, oidc.RS512, oidc.ES256, oidc.ES384, oidc.ES512, oidc.PS256, oidc.PS384, oidc.PS512, oidc.EdDSA}

func (s *SSO) discover(ctx context.Context, c *OidConfig) (*idp, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(c.OidEndpoint), "/")
	if n := len(endpoint) - len(wellKnown); n > 0 && strings.EqualFold(endpoint[n:], wellKnown) {
		endpoint = strings.TrimRight(endpoint[:n], "/")
	}
	key := fmt.Sprint(endpoint, c.DisableHttps, c.DoNotValidateEndpoints, c.DoNotValidateIssuerName)
	s.mu.Lock()
	p := s.idps[key]
	s.mu.Unlock()
	if p != nil && s.now().Sub(p.fetched) < idpCacheFor {
		return p, nil
	}
	p, err := s.fetchIDP(ctx, c, endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errIDP, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.idps) > 32 {
		clear(s.idps)
	}
	s.idps[key] = p
	return p, nil
}

func (s *SSO) fetchIDP(ctx context.Context, c *OidConfig, endpoint string) (*idp, error) {
	base, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkEndpoint(base, c.DisableHttps); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+wellKnown, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Beschreibung des Anbieters: %s", res.Status)
	}
	p := &idp{host: base.Hostname(), fetched: s.now()}
	if err := json.NewDecoder(res.Body).Decode(p); err != nil {
		return nil, fmt.Errorf("Beschreibung des Anbieters: %w", err)
	}
	if p.Issuer == "" || !c.DoNotValidateIssuerName && strings.TrimRight(p.Issuer, "/") != endpoint {
		return nil, fmt.Errorf("Aussteller %q passt nicht zu %q", p.Issuer, endpoint)
	}
	for name, e := range map[string]string{"authorization": p.AuthURL, "token": p.TokenURL, "jwks": p.JWKSURL, "userinfo": p.UserInfoURL, "par": p.PARURL} {
		if e == "" && (name == "userinfo" || name == "par") {
			continue
		}
		u, err := url.Parse(e)
		if err == nil {
			err = checkEndpoint(u, c.DisableHttps)
		}
		if err == nil && !c.DoNotValidateEndpoints && (u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host)) {
			err = errors.New("liegt auf einem anderen Server (DoNotValidateEndpoints erlaubt das)")
		}
		if err != nil {
			return nil, fmt.Errorf("Adresse %s: %w", name, err)
		}
	}
	p.Algorithms = slices.DeleteFunc(p.Algorithms, func(a string) bool { return !slices.Contains(signingAlgs, a) })
	if len(p.Algorithms) == 0 {
		p.Algorithms = []string{oidc.RS256}
	}
	p.provider = (&oidc.ProviderConfig{
		IssuerURL: p.Issuer, AuthURL: p.AuthURL, TokenURL: p.TokenURL, UserInfoURL: p.UserInfoURL, JWKSURL: p.JWKSURL, Algorithms: p.Algorithms,
	}).NewProvider(oidc.ClientContext(context.Background(), s.client))
	return p, nil
}

// checkEndpoint verlangt https; wie im Plugin geht http nur mit DisableHttps oder zum eigenen Rechner.
func checkEndpoint(u *url.URL, plain bool) error {
	if err := checkWebURL(u); err != nil {
		return err
	}
	ip, err := netip.ParseAddr(u.Hostname())
	local := err == nil && ip.IsLoopback() || u.Hostname() == "localhost"
	if u.Scheme != "https" && !plain && !local {
		return errors.New("https verlangt (DisableHttps erlaubt http)")
	}
	return nil
}

// login ist ein begonnener Anmeldeversuch.
type login struct {
	provider, nonce, verifier, redirectURI string
	browser                                [32]byte // Hash des Cookies
	linking, newPath                       bool
	target                                 string // targetWeb, targetAdmin, targetApp oder targetNative: von dort kommt die Anmeldung, dorthin geht sie zurück
	challenge                              string // targetNative: Prüfwert der App, siehe takeGrant
}

func (p *idp) oauth(c *OidConfig, redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: strings.TrimSpace(c.OidClientId), ClientSecret: strings.TrimSpace(c.OidSecret), RedirectURL: redirectURI,
		Endpoint: oauth2.Endpoint{AuthURL: p.AuthURL, TokenURL: p.TokenURL, AuthStyle: oauth2.AuthStyleInParams},
	}
}

// authURL baut die Adresse, zu der der Browser geht. Bietet der Anbieter Pushed Authorization, gehen die Angaben direkt an ihn.
func (s *SSO) authURL(ctx context.Context, c *OidConfig, p *idp, l login, state string) (string, error) {
	v := url.Values{
		"response_type": {"code"}, "client_id": {strings.TrimSpace(c.OidClientId)}, "redirect_uri": {l.redirectURI}, "scope": {c.scopes()},
		"state": {state}, "nonce": {l.nonce}, "code_challenge": {oauth2.S256ChallengeFromVerifier(l.verifier)}, "code_challenge_method": {"S256"},
	}
	if p.PARURL != "" && !c.DisablePushedAuthorization {
		uri, err := s.push(ctx, c, p, v)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errIDP, err)
		}
		v = url.Values{"client_id": v["client_id"], "request_uri": {uri}}
	}
	u, err := url.Parse(p.AuthURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, x := range v {
		q[k] = x
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *SSO) push(ctx context.Context, c *OidConfig, p *idp, v url.Values) (string, error) {
	form := url.Values{}
	for k, x := range v {
		form[k] = x
	}
	if secret := strings.TrimSpace(c.OidSecret); secret != "" {
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.PARURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		RequestURI string `json:"request_uri"`
		Error      string `json:"error"`
	}
	err = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK || out.RequestURI == "" {
		return "", fmt.Errorf("Pushed Authorization: %s %q", res.Status, clip(out.Error))
	}
	return out.RequestURI, err
}

// redeem tauscht den Code ein und prüft ID-Token, Nonce und Profil.
func (s *SSO) redeem(ctx context.Context, c *OidConfig, p *idp, l login, code string) ([]claim, error) {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, s.client), 2*idpTimeout)
	defer cancel()
	tok, err := p.oauth(c, l.redirectURI).Exchange(ctx, code, oauth2.VerifierOption(l.verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) { // nur die Kennung: Der Rumpf könnte Zugangsdaten wiederholen
			err = fmt.Errorf("Code abgelehnt: %q", clip(re.ErrorCode))
		}
		return nil, err
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return nil, errors.New("Antwort ohne ID-Token")
	}
	id, err := p.provider.VerifierContext(ctx, &oidc.Config{ClientID: strings.TrimSpace(c.OidClientId), SupportedSigningAlgs: p.Algorithms}).Verify(ctx, raw)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(l.nonce)) != 1 {
		return nil, errors.New("falsche Nonce")
	}
	if id.Subject == "" {
		return nil, errors.New("ID-Token ohne sub")
	}
	if id.AccessTokenHash != "" {
		if err := id.VerifyAccessToken(tok.AccessToken); err != nil {
			return nil, err
		}
	}
	var obj map[string]json.RawMessage
	if err := id.Claims(&obj); err != nil {
		return nil, err
	}
	claims := flattenClaims(obj)
	if c.DoNotLoadProfile || p.UserInfoURL == "" {
		return claims, nil
	}
	info, err := p.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	if err != nil {
		return nil, fmt.Errorf("Profil: %w", err)
	}
	if info.Subject != id.Subject {
		return nil, errors.New("Profil gehört zu einem anderen Nutzer")
	}
	clear(obj)
	if err := info.Claims(&obj); err != nil {
		return nil, err
	}
	for _, x := range flattenClaims(obj) {
		if !slices.Contains(claims, x) {
			claims = append(claims, x)
		}
	}
	return claims, nil
}

func idpTransport() http.RoundTripper {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 5 * time.Second, MaxIdleConns: 8, IdleConnTimeout: time.Minute, MaxResponseHeaderBytes: 64 << 10,
	}
}
