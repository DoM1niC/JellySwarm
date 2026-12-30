package online

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MaxImage begrenzt die Größe eines geladenen Bildes.
const MaxImage = 64 << 20

// ErrBlocked meldet eine Adresse, die nicht ins Netz führt, sondern in den Server oder das Heimnetz.
var ErrBlocked = errors.New("Adresse ist nicht erlaubt")

// publicOnly lehnt Verbindungen zu eigenen und privaten Adressen ab. Geprüft wird die aufgelöste Adresse, damit weder ein Name noch eine
// Weiterleitung daran vorbeiführt: Bildadressen stammen auch aus NFO-Dateien und Antworten der Anbieter.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if a = a.Unmap(); !a.IsGlobalUnicast() || a.IsPrivate() || carrierNAT.Contains(a) {
		return ErrBlocked
	}
	return nil
}

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

var imageClient = sync.OnceValue(func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 15 * time.Second}
	// Über einen Proxy (HTTPS_PROXY) sieht der Server das Ziel nicht; dann ist dessen Regel gefragt.
	if p, _ := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: "example.org"}}); p == nil {
		d.Control = publicOnly
	}
	t.DialContext = d.DialContext
	t.MaxConnsPerHost, t.MaxIdleConnsPerHost = 8, 4
	t.ResponseHeaderTimeout = 20 * time.Second
	return &http.Client{Transport: t, Timeout: 2 * time.Minute, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("zu viele Weiterleitungen")
		}
		return nil
	}}
})

// Download lädt ein Bild. Antwortet der Server mit einem Fehlerstatus, ist der Fehler ein *StatusError.
func (s *Set) Download(ctx context.Context, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("ungültige Bildadresse")
	}
	c, agent := s.pictures, s.userAgent
	if c == nil {
		c = imageClient()
	}
	if agent == "" {
		agent = defaultUserAgent
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("ungültige Bildadresse")
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", "image/*")
	res, err := c.Do(req)
	if err != nil {
		return nil, downloadError(u, err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, &StatusError{u.Host, res.StatusCode, u.Path}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, MaxImage+1))
	if err != nil {
		return nil, downloadError(u, err)
	}
	if len(b) > MaxImage {
		return nil, fmt.Errorf("%s: Bild ist zu groß", u.Host)
	}
	return b, nil
}

// downloadError lässt die Abfrage der Adresse weg, sie kann einen Schlüssel enthalten.
func downloadError(u *url.URL, err error) error {
	for ue := (*url.Error)(nil); errors.As(err, &ue); {
		err = ue.Err
	}
	return fmt.Errorf("%s: %s: %w", u.Host, strings.TrimSuffix(u.Path, "/"), err)
}
