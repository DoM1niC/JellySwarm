package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/pkcs12"

	"git.3dns.eu/3DNS/instant-server/internal/api"
)

// listen öffnet die Anschlüsse aus network.xml. Scheitert später einer, steht der Fehler in failed.
func listen(app *api.App, log *slog.Logger) (l []*http.Server, failed <-chan error, err error) {
	n := app.Config.Network()
	var cert *tls.Certificate
	if n.EnableHttps {
		if cert, err = certificate(n.CertificatePath, n.CertificatePassword); err != nil {
			log.Error("HTTPS bleibt aus: Zertifikat nicht lesbar", "datei", n.CertificatePath, "fehler", err)
		}
	}
	var h http.Handler = app
	if n.RequireHttps && cert != nil {
		h = redirect(app, n.InternalHttpsPort)
	}
	errs := make(chan error, 16)
	serve := func(at net.Listener, h http.Handler, c *tls.Certificate) {
		// Kein WriteTimeout: Filme und Umwandlungen laufen stundenlang.
		s := &http.Server{Handler: limitBody(h, bodyWait, bodyRate), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 130 * time.Second, MaxHeaderBytes: 128 << 10, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
		l = append(l, s)
		go func() {
			var err error
			if c != nil {
				s.TLSConfig = &tls.Config{Certificates: []tls.Certificate{*c}, MinVersion: tls.VersionTLS12}
				err = s.ServeTLS(at, "", "")
			} else {
				err = s.Serve(at)
			}
			if !errors.Is(err, http.ErrServerClosed) {
				errs <- err
			}
		}()
	}
	fail := func(err error) ([]*http.Server, <-chan error, error) {
		for _, s := range l {
			s.Close()
		}
		return nil, nil, err
	}
	for _, a := range app.Net.Listen() {
		at, err := open(a, n.InternalHttpPort)
		if err != nil {
			return fail(err)
		}
		log.Info("Anschluss offen", "adresse", at.Addr().String())
		serve(at, h, nil)
		if cert != nil {
			if at, err = open(a, n.InternalHttpsPort); err != nil {
				return fail(err)
			}
			log.Info("Anschluss offen", "adresse", at.Addr().String(), "https", true)
			serve(at, app, cert)
		}
	}
	if path := socketPath(); path != "" {
		at, err := unix(path)
		if err != nil {
			return fail(err)
		}
		log.Info("Anschluss offen", "adresse", path)
		serve(at, h, nil)
	}
	return l, errs, nil
}

func open(a netip.Addr, port int) (net.Listener, error) {
	at, err := net.Listen("tcp", net.JoinHostPort(a.String(), strconv.Itoa(port)))
	if err != nil && a == netip.IPv6Unspecified() { // ohne IPv6 im Kernel
		return net.Listen("tcp4", ":"+strconv.Itoa(port))
	}
	return at, err
}

// socketPath: JELLYFIN_kestrel__socket und JELLYFIN_kestrel__socketPath wie beim Original.
func socketPath() string {
	if !strings.EqualFold(os.Getenv("JELLYFIN_kestrel__socket"), "true") {
		return ""
	}
	if p := os.Getenv("JELLYFIN_kestrel__socketPath"); p != "" {
		return p
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d + "/jellyfin.sock"
	}
	return "/tmp/jellyfin.sock"
}

func unix(path string) (net.Listener, error) {
	if i, err := os.Lstat(path); err == nil && i.Mode().Type() == os.ModeSocket { // Rest eines früheren Laufs
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	at, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if p := os.Getenv("JELLYFIN_kestrel__socketPermissions"); p != "" {
		mode, err := strconv.ParseUint(p, 8, 9)
		if err == nil {
			err = os.Chmod(path, os.FileMode(mode))
		}
		if err != nil {
			at.Close()
			return nil, fmt.Errorf("Rechte des Sockets: %w", err)
		}
	}
	return at, nil
}

// redirect schickt unverschlüsselte Anfragen auf HTTPS (RequireHttps).
func redirect(app *api.App, port int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app.Net.ClientOf(r).Scheme == "https" {
			app.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if port != 443 {
			host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	})
}

// certificate liest PKCS#12 wie das Original oder PEM mit Zertifikat und Schlüssel in einer Datei.
func certificate(path, password string) (*tls.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if p, _ := pem.Decode(b); p == nil {
		l, err := pkcs12.ToPEM(b, strings.TrimSpace(password))
		if err != nil {
			return nil, fmt.Errorf("%w (neuere PKCS#12-Dateien bitte in PEM umwandeln: openssl pkcs12 -in … -out … -nodes)", err)
		}
		b = nil
		for _, p := range l {
			b = append(b, pem.EncodeToMemory(p)...)
		}
	}
	c, err := tls.X509KeyPair(b, b)
	if err != nil {
		return nil, err
	}
	if c.Leaf == nil {
		if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return nil, err
		}
	}
	return &c, nil
}
