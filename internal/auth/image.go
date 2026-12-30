package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	_ "golang.org/x/image/webp"
)

const (
	imageMaxBytes  = 10 << 20
	imageMaxPixels = 50_000_000
	imageTimeout   = 10 * time.Second
	userAgent      = "instant-server"
)

// checkImage nimmt nur an, was sich als Bild lesen lässt; Angaben aus dem Netz zum Typ zählen nicht.
func checkImage(b []byte) (Image, error) {
	if len(b) > imageMaxBytes {
		return Image{}, errors.New("Bild zu groß")
	}
	c, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return Image{}, fmt.Errorf("kein lesbares Bild: %w", err)
	}
	if c.Width < 1 || c.Height < 1 || c.Width > imageMaxPixels/c.Height {
		return Image{}, fmt.Errorf("Bildmaße %d×%d nicht erlaubt", c.Width, c.Height)
	}
	ext := "." + kind
	if kind == "jpeg" {
		ext = ".jpg"
	}
	return Image{b, "image/" + kind, ext}, nil
}

// fetchImage lädt ein Bild. Die Adresse stammt aus dem Verzeichnis oder vom SSO-Anbieter: Interne Ziele sind nur erlaubt, wenn internal
// sie freigibt, link-lokale (Metadatendienste) nie. Geprüft wird die Adresse, zu der wirklich verbunden wird.
func fetchImage(ctx context.Context, address string, internal func(host string, ip netip.Addr) bool) (Image, error) {
	ctx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	t := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			d := net.Dialer{Control: func(_, real string, _ syscall.RawConn) error { return checkTarget(real, host, internal) }}
			return d.DialContext(ctx, network, addr)
		},
	}
	defer t.CloseIdleConnections()
	client := &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("zu viele Weiterleitungen")
		}
		return checkWebURL(r.URL)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Image{}, errors.New("ungültige Bildadresse")
	}
	if err := checkWebURL(req.URL); err != nil {
		return Image{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		return Image{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Image{}, fmt.Errorf("Bild: %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, imageMaxBytes+1))
	if err != nil {
		return Image{}, err
	}
	return checkImage(b)
}

func checkWebURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("nur http(s)-Adressen ohne Zugangsdaten erlaubt")
	}
	return nil
}

var sharedNet = netip.MustParsePrefix("100.64.0.0/10")

func checkTarget(addr, host string, internal func(string, netip.Addr) bool) error {
	a, err := netip.ParseAddrPort(addr)
	if err != nil {
		return err
	}
	ip := a.Addr().Unmap()
	switch {
	case ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast():
		return fmt.Errorf("Ziel %s nicht erlaubt", ip)
	case (ip.IsLoopback() || ip.IsPrivate() || sharedNet.Contains(ip)) && !internal(host, ip):
		return fmt.Errorf("internes Ziel %s nicht erlaubt", ip)
	}
	return nil
}
