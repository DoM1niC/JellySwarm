package api

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func webServer(t testing.TB, aendern ...func(*Deps)) (string, *systemEnv) {
	t.Helper()
	d := t.TempDir()
	for n, inhalt := range map[string]string{
		"web/index.html": strings.Repeat("<p>Hallo</p>\n", 500), "web/main.js": strings.Repeat("let a = 1;\n", 1000), "web/robots.txt": "User-agent: *", "web/config.json": "{}",
		"web/assets/img/favicon.ico": "ico", "web/schrift.woff2": strings.Repeat("w", 5000), "web/themes/dark.css": "a{}", "web/.geheim.txt": "geheim", "web/.git/config.txt": "geheim",
		"web/ohneart.xyz": "x", "geheim.txt": "geheim",
	} {
		p := filepath.Join(d, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(inhalt), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(d, "geheim.txt"), filepath.Join(d, "web", "verweis.txt")); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(d, "web"), systemServer(t, append([]func(*Deps){func(x *Deps) { x.Config.Web = filepath.Join(d, "web") }}, aendern...)...)
}

func hole(t testing.TB, e *systemEnv, methode, pfad string, kopf ...string) (int, http.Header, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), methode, e.h.URL+pfad, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(kopf); i += 2 {
		r.Header.Set(kopf[i], kopf[i+1])
	}
	a, err := (&http.Transport{DisableCompression: true}).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	var q io.Reader = a.Body
	if a.Header.Get("Content-Encoding") == "gzip" && methode != http.MethodHead {
		if q, err = gzip.NewReader(a.Body); err != nil {
			t.Fatal(err)
		}
	}
	b, err := io.ReadAll(q)
	if err != nil {
		t.Fatal(err)
	}
	return a.StatusCode, a.Header, string(b)
}

func TestWebRedirects(t *testing.T) {
	t.Parallel()
	_, e := webServer(t)
	for p, soll := range map[string][2]string{
		"/": {"302", "web/"}, "/web": {"301", "web/"}, "/web?x=1": {"301", "web/?x=1"},
		"/robots.txt":  {"302", "web/robots.txt"}, // RobotsRedirectionMiddlewareTests
		"/favicon.ico": {"302", "web/assets/img/favicon.ico"},
	} {
		st, h, _ := hole(t, e, "GET", p)
		if got := [2]string{map[int]string{301: "301", 302: "302"}[st], h.Get("Location")}; got != soll {
			t.Errorf("%s: %d %v", p, st, h)
		}
	}
	n := config.Clone(e.Config.Network())
	n.BaseUrl = "/jelly"
	if err := e.Config.Save("network", n); err != nil {
		t.Fatal(err)
	}
	for p, soll := range map[string]string{"/": "/jelly/web/", "/jelly": "/jelly/web/", "/web/index.html": "/jelly/web/", "/jelly/robots.txt": "web/robots.txt", "/jelly/web": "web/"} {
		if st, h, _ := hole(t, e, "GET", p); st/100 != 3 || h.Get("Location") != soll {
			t.Errorf("%s: %d %q statt %q", p, st, h.Get("Location"), soll)
		}
	}
	if st, _, b := hole(t, e, "GET", "/jelly/web/robots.txt"); st != 200 || b != "User-agent: *" {
		t.Error(st, b)
	}
}

func TestWebFiles(t *testing.T) {
	t.Parallel()
	d, e := webServer(t)
	seite, _ := os.ReadFile(filepath.Join(d, "index.html"))
	for _, p := range []string{"/web/", "/web/index.html", "/WEB/index.html"} {
		st, h, b := hole(t, e, "GET", p)
		if st != 200 || h.Get("Content-Type") != "text/html" || h.Get("Cache-Control") != "no-cache" || h.Get("Last-Modified") == "" || b != string(seite) || h.Get("Content-Encoding") != "" {
			t.Error(p, st, h, len(b))
		}
	}
	for p, art := range map[string]string{"main.js": "text/javascript", "schrift.woff2": "font/woff2", "themes/dark.css": "text/css", "config.json": "application/json", "robots.txt": "text/plain",
		"assets/img/favicon.ico": "image/x-icon"} {
		if st, h, _ := hole(t, e, "GET", "/web/"+p); st != 200 || h.Get("Content-Type") != art || h.Get("Cache-Control") != "" || h.Get("ETag") == "" {
			t.Error(p, st, h)
		}
	}
	for _, p := range []string{"/web/fehlt.js", "/web/themes/", "/web/themes", "/web/%2e%2e/geheim.txt", "/web/..%2fgeheim.txt", "/web/../geheim.txt", "/web/verweis.txt", "/web/.geheim.txt", "/web/.git/config.txt",
		"/web/ohneart.xyz", "/web//index.html", "/web/index.html/", "/web/a%00.js", "/web/INDEX.html", "/api-docs", "/api-docs/x"} {
		if st, _, b := hole(t, e, "GET", p); st != 404 || strings.Contains(b, "geheim") {
			t.Error(p, st, b)
		}
	}
	if st, _, _ := hole(t, e, "POST", "/web/index.html"); st != 404 {
		t.Error("POST", st)
	}
	if _, h, _ := hole(t, e, "GET", "/web/"); h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "frame-ancestors 'self'" {
		t.Error(h)
	}

	// Gepackt und ungepackt
	gz := []string{"Accept-Encoding", "gzip, br"}
	st, h, b := hole(t, e, "GET", "/web/main.js", gz...)
	if st != 200 || h.Get("Content-Encoding") != "gzip" || h.Get("Vary") != "Accept-Encoding" || len(b) != 11000 {
		t.Error(st, h, len(b))
	}
	if st, h, _ := hole(t, e, "GET", "/web/schrift.woff2", gz...); st != 200 || h.Get("Content-Encoding") != "" {
		t.Error("Schrift gepackt", st, h)
	}
	if st, h, b := hole(t, e, "HEAD", "/web/main.js", gz...); st != 200 || b != "" || h.Get("Content-Length") == "" {
		t.Error(st, h)
	}
	for _, k := range [][]string{{"If-None-Match", h.Get("ETag")}, {"If-None-Match", strings.TrimPrefix(h.Get("ETag"), "W/")}, {"If-Modified-Since", h.Get("Last-Modified")}} {
		for _, x := range [][]string{k, append(k, gz...)} {
			if st, h, b := hole(t, e, "GET", "/web/main.js", x...); st != 304 || b != "" || h.Get("Content-Encoding") != "" {
				t.Error(x, st, h)
			}
		}
	}
	if st, h, b := hole(t, e, "GET", "/web/main.js", append(gz, "Range", "bytes=0-9")...); st != 206 || b != "let a = 1;" || h.Get("Content-Range") != "bytes 0-9/11000" {
		t.Error(st, h, b)
	}

	// Nach einer Aktualisierung gilt sofort die neue Datei.
	if err := os.WriteFile(filepath.Join(d, "main.js"), []byte(strings.Repeat("let b = 2;\n", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	neu := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(d, "main.js"), neu, neu); err != nil {
		t.Fatal(err)
	}
	if st, _, b := hole(t, e, "GET", "/web/main.js", append(gz, "If-None-Match", h.Get("ETag"))...); st != 200 || !strings.HasPrefix(b, "let b") {
		t.Error(st, b[:min(len(b), 20)])
	}
	// Ohne index.html ist es kein Ordner mit einer Oberfläche.
	if err := os.Remove(filepath.Join(d, "index.html")); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := hole(t, e, "GET", "/web/main.js"); st != 404 {
		t.Error(st)
	}
}

// Die Kennung stammt von einem Jellyfin 12.4 (index.html, 5441 Bytes).
func TestFileTag(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(p, make([]byte, 5441), 0o644); err != nil {
		t.Fatal(err)
	}
	z := time.Unix(1793049575, 5)
	if err := os.Chtimes(p, z, z); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if x := fileTag(st); x != "1dd658fb311d8c1" {
		t.Error(x)
	}
}

func TestOpenApi(t *testing.T) {
	t.Parallel()
	_, e := webServer(t)
	for _, k := range [][]string{nil, {"Accept-Encoding", "gzip"}} {
		st, h, b := hole(t, e, "GET", "/api-docs/openapi.json", k...)
		if st != 200 || !strings.HasPrefix(h.Get("Content-Type"), "application/json") || !strings.Contains(b, `"openapi"`) || (h.Get("Content-Encoding") == "gzip") != (k != nil) {
			t.Error(st, h, len(b))
		}
		if st, _, _ := hole(t, e, "GET", "/api-docs/openapi.json", append(k, "If-None-Match", h.Get("ETag"))...); st != 304 {
			t.Error(st)
		}
	}
}

// Die eigenen Oberflächen gibt es nur für erlaubte Adressen; die des Originals liefert auch dieses jedem.
func TestPagesNeedAccess(t *testing.T) {
	t.Parallel()
	_, e := webServer(t)
	n := config.Clone(e.Config.Network())
	n.EnableRemoteAccess, n.KnownProxies = false, dto.List[string]{"127.0.0.1"}
	e.Net.Update(n)
	for p, want := range map[string]int{"/app": 503, "/app/": 503, "/admin": 503, "/admin/": 503, "/Admin/index.html": 503, "/web/": 200} {
		if st, _, _ := hole(t, e, "GET", p, "X-Forwarded-For", "203.0.113.5"); st != want {
			t.Errorf("%s: %d statt %d", p, st, want)
		}
	}
	if st, _, _ := hole(t, e, "GET", "/admin/", "X-Forwarded-For", "192.168.1.5"); st != 200 {
		t.Error("Heimnetz abgewiesen", st)
	}
}

func TestLoginPaths(t *testing.T) {
	t.Parallel()
	_, e := webServer(t)
	for _, p := range []string{"/sso/OID/States", "/ldap/ldap_config"} { // ohne Anmeldung verweigert, also beim richtigen Dienst
		if st, _, _ := hole(t, e, "GET", p); st == 404 || st >= 500 {
			t.Error(p, st)
		}
	}
	s, h := testServer(t) // ohne diese Dienste
	if st, _, _ := call(t, h, "GET", "/sso/OID/States", "", ""); st != 404 || s.SSO != nil {
		t.Error(st)
	}
}

// Das Vorschaubild kann jeder abrufen: Es wird für alle Wartenden nur einmal gezeichnet, nach einem Fehler nicht sofort wieder.
func TestShareCache(t *testing.T) {
	t.Parallel()
	var c shareCache
	var drawn atomic.Int32
	begin := make(chan struct{})
	draw := func() ([]byte, error) { drawn.Add(1); <-begin; return []byte("bild"), nil }
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if b, err := c.get("1", draw); err != nil || string(b) != "bild" {
				t.Errorf("%q %v", b, err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	if !c.mu.TryLock() {
		t.Error("beim Zeichnen gesperrt")
	} else {
		c.mu.Unlock()
	}
	close(begin)
	wg.Wait()
	fail := func() ([]byte, error) { drawn.Add(1); return nil, errors.New("kaputt") }
	for range 3 {
		if b, _ := c.get("2", fail); b != nil {
			t.Errorf("%q", b)
		}
	}
	if n := drawn.Load(); n != 2 {
		t.Errorf("%d Mal gezeichnet", n)
	}
}
