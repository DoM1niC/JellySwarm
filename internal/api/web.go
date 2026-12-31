package api

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	openapi "git.3dns.eu/3DNS/instant-server/api"
)

// webTypes sind die Dateiarten, die unter /web ausgeliefert werden (Bezeichnungen wie im Original). Anderes gibt es dort nicht.
var webTypes = map[string]string{
	".avif": "image/avif", ".css": "text/css", ".csv": "text/csv", ".data": "application/octet-stream", ".eot": "application/vnd.ms-fontobject",
	".gif": "image/gif", ".htm": "text/html", ".html": "text/html", ".ico": "image/x-icon", ".jpeg": "image/jpeg", ".jpg": "image/jpeg",
	".js": "text/javascript", ".json": "application/json", ".m4a": "audio/mp4", ".map": "text/plain", ".md": "text/markdown", ".mem": "application/octet-stream",
	".mjs": "text/javascript", ".mp3": "audio/mpeg", ".mp4": "video/mp4", ".oga": "audio/ogg", ".ogg": "video/ogg", ".opus": "audio/ogg",
	".otf": "font/otf", ".pdf": "application/pdf", ".png": "image/png", ".svg": "image/svg+xml", ".ttf": "application/x-font-ttf", ".txt": "text/plain",
	".wasm": "application/wasm", ".wav": "audio/wav", ".webm": "video/webm", ".webmanifest": "application/manifest+json", ".webp": "image/webp",
	".woff": "application/font-woff", ".woff2": "font/woff2", ".xml": "text/xml",
}

// appPolicy: Titel verbundener Server kommen direkt von dort, daher Medien und Abfragen auch zu anderen Adressen. WebAssembly brauchen die ASS-Untertitel.
const appPolicy = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data: blob: https: http:; font-src 'self' data:; connect-src 'self' data: blob: https: http: ws: wss:; media-src 'self' blob: https: http:; worker-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

const (
	maxPacked      = 16 << 20 // größere Dateien gehen ungepackt hinaus
	maxPackedTotal = 64 << 20
)

// webClient liefert die Web-Oberfläche aus. Gepackte Dateien bleiben im Speicher, denn jeder Browser holt dieselben.
type webClient struct {
	dir    string
	mu     sync.Mutex
	packed map[string]packedFile // Pfad → gepackter Inhalt
	total  int
}

type packedFile struct {
	tag string
	b   []byte
}

// web beantwortet alles, was nicht zur API gehört: Web-Oberfläche, Startseite, Anmeldung über SSO und LDAP und die Schnittstellenbeschreibung.
func (s *Server) web() http.Handler {
	client := &webClient{dir: s.Config.Web, packed: map[string]packedFile{}}
	app := &webClient{dir: s.Config.App, packed: map[string]packedFile{}}
	spec := sync.OnceValue(func() []byte { return pack(openapi.JSON) })
	login := http.NotFoundHandler()
	if s.SSO != nil && s.LDAP != nil {
		login = s.authHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.ToLower(r.URL.Path)
		if strings.HasPrefix(p, "/sso/") || strings.HasPrefix(p, "/ldap/") {
			login.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Dateien unter /web liefert schon das Original vor dieser Prüfung aus.
		if (p == "/app" || strings.HasPrefix(p, "/app/") || p == "/admin" || strings.HasPrefix(p, "/admin/")) && !s.admit(w, s.Net.ClientOf(r).IP) {
			return
		}
		// Ziele sind wie im Original relativ, so stimmen sie auch hinter einem Proxy, der einen Vorsatz entfernt.
		switch {
		case p == "/":
			w.Header().Set("Cache-Control", "no-cache")
			if s.appFor(r) {
				redirect(w, http.StatusFound, "app/")
			} else {
				redirect(w, http.StatusFound, "web/")
			}
		case (p == "/web/" || p == "/web/index.html") && s.appFor(r):
			// Lesezeichen und geteilte Links: Der Browser nimmt den Teil hinter # mit, die eigene Oberfläche übersetzt ihn (src/lib/classic.ts dort).
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Vary", "User-Agent")
			redirect(w, http.StatusFound, "../app/")
		case p == "/app":
			redirect(w, http.StatusMovedPermanently, "app/")
		case strings.HasPrefix(p, "/app/"):
			name := r.URL.Path[len("/app/"):]
			h := w.Header()
			h.Set("Content-Security-Policy", appPolicy)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "same-origin")
			if strings.HasPrefix(name, "assets/") { // der Name enthält eine Prüfsumme des Inhalts
				h.Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				h.Set("Cache-Control", "no-cache")
			}
			switch name {
			case "", "index.html", "manifest.webmanifest":
				s.sharePage(w, r, app, name)
			case shareImage:
				s.shareCard(w, r)
			default:
				app.serve(w, r, name)
			}
		case p == "/web":
			ziel := "web/"
			if r.URL.RawQuery != "" {
				ziel += "?" + r.URL.RawQuery
			}
			redirect(w, http.StatusMovedPermanently, ziel)
		case p == "/robots.txt" && s.home(r.Context()) != homeClassic:
			w.Header().Set("Content-Type", "text/plain")
			serveWhole(w, r, []byte(shareRobots()))
		case p == "/robots.txt":
			redirect(w, http.StatusFound, "web/robots.txt")
		case p == "/favicon.ico":
			if ziel := client.favicon(); ziel != "" {
				redirect(w, http.StatusFound, "web/"+ziel)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case p == "/api-docs/openapi.json":
			h := w.Header()
			h.Set("Content-Type", "application/json;charset=utf-8")
			h.Set("ETag", `W/"`+Version+`"`)
			h.Set("Vary", "Accept-Encoding")
			b := openapi.JSON
			if gzipAllowed(r) {
				b = spec()
				h.Set("Content-Encoding", "gzip")
			}
			serveWhole(w, r, b)
		case p == "/admin":
			redirect(w, http.StatusMovedPermanently, "admin/")
		case strings.HasPrefix(p, "/admin/"):
			s.admin(w, r, r.URL.Path[len("/admin/"):])
		case strings.HasPrefix(p, "/web/"):
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Content-Security-Policy", "frame-ancestors 'self'")
			client.serve(w, r, r.URL.Path[len("/web/"):])
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// appFor meldet, ob dieser Aufruf zur eigenen Oberfläche gehört: Sie ist als Startseite gewählt, und es fragt ein gewöhnlicher Browser
// oder ein Dienst, der einen geteilten Link ansieht.
// Mit ?classic verlangt er ausdrücklich die des Originals; das lässt sich sperren.
func (s *Server) appFor(r *http.Request) bool {
	if !plainBrowser(r) && !linkPreview(r) {
		return false
	}
	h := s.home(r.Context())
	return h == homeOnly || h == homeApp && !r.URL.Query().Has("classic")
}

// embedded kennzeichnet Programme, die Jellyfin Web vom Server in ihr eigenes Fenster laden und dort ihre Brücke erwarten: die Apps für Android
// („; wv)“), Windows, Mac und Linux, Xbox, LG und Fire TV (Kepler), dazu Fernseher, deren Browser für die eigene Oberfläche oft zu alt sind.
var embedded = []string{"; wv)", "jellyfin", "webview2", "qtwebengine", "electron/", "web0s", "webos", "kepler", "tizen", "smarttv", "smart-tv", "xbox", "playstation", "crkey"}

// plainBrowser erkennt Browser an der Kennung. Im Zweifel gilt: keiner, dann bleibt alles wie beim Original. Die App für iPhone und iPad nennt als
// einzige AppleWebKit ohne Safari.
func plainBrowser(r *http.Request) bool {
	ua := strings.ToLower(r.UserAgent())
	if r.Method != http.MethodGet || !strings.HasPrefix(ua, "mozilla/") || r.Header.Get("X-Requested-With") != "" {
		return false
	}
	for _, x := range embedded {
		if strings.Contains(ua, x) {
			return false
		}
	}
	return strings.Contains(ua, " safari/") || strings.Contains(ua, " firefox/")
}

func redirect(w http.ResponseWriter, status int, ziel string) {
	w.Header().Set("Location", ziel)
	w.WriteHeader(status)
}

func pack(b []byte) []byte {
	var p bytes.Buffer
	p.Grow(len(b) / 4)
	w := packer.Get().(*gzip.Writer)
	defer packer.Put(w)
	w.Reset(&p)
	_, _ = w.Write(b)
	_ = w.Close()
	return p.Bytes()
}

// serveWhole schreibt b vollständig, auch auf Teilanfragen: Bei gepackten Antworten bezögen sich die Bereiche auf den falschen Inhalt.
func serveWhole(w http.ResponseWriter, r *http.Request, b []byte) {
	h := w.Header()
	if t := h.Get("ETag"); t != "" && matchesTag(r.Header.Get("If-None-Match"), t) {
		h.Del("Content-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

func matchesTag(liste, tag string) bool {
	tag = strings.TrimPrefix(tag, "W/")
	for _, t := range strings.Split(liste, ",") {
		if t = strings.TrimSpace(t); t == "*" || strings.TrimPrefix(t, "W/") == tag {
			return true
		}
	}
	return false
}

// open öffnet eine Datei der Oberfläche. os.Root hält auch Verknüpfungen im Ordner; versteckte Dateien gibt es nicht. Ohne index.html ist es keine
// Oberfläche, dann wird aus dem Ordner nichts ausgeliefert.
func (w *webClient) open(name string) (*os.File, fs.FileInfo, error) {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		return nil, nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if st, err := root.Stat("index.html"); err != nil || !st.Mode().IsRegular() {
		return nil, nil, fs.ErrNotExist
	}
	if st, err := root.Stat(name); err != nil || !st.Mode().IsRegular() { // vor dem Öffnen, sonst bliebe es an einer benannten Pipe hängen
		return nil, nil, fs.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fs.ErrNotExist
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

func (w *webClient) favicon() string {
	for _, n := range []string{"favicon.ico", "assets/img/favicon.ico"} {
		if f, _, err := w.open(n); err == nil {
			f.Close()
			return n
		}
	}
	l, _ := filepath.Glob(filepath.Join(globEscape(w.dir), "favicon.*.ico"))
	for _, p := range l {
		n := filepath.Base(p)
		if f, _, err := w.open(n); err == nil {
			f.Close()
			return n
		}
	}
	return ""
}

func (w *webClient) serve(rw http.ResponseWriter, r *http.Request, name string) {
	if name == "" || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	art := webTypes[strings.ToLower(path.Ext(name))]
	if art == "" {
		rw.WriteHeader(http.StatusNotFound)
		return
	}
	f, st, err := w.open(name)
	if err != nil {
		rw.Header().Del("Cache-Control")
		if !errors.Is(err, fs.ErrNotExist) {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusNotFound)
		return
	}
	defer f.Close()
	h := rw.Header()
	h.Set("Content-Type", art)
	if path.Base(name) == "index.html" {
		h.Set("Cache-Control", "no-cache")
	}
	tag := fileTag(st)
	h.Set("ETag", `"`+tag+`"`)
	if packable(art) && st.Size() > 1400 && st.Size() <= maxPacked {
		h.Set("Vary", "Accept-Encoding")
		if gzipAllowed(r) && r.Header.Get("Range") == "" {
			b, err := w.pack(name, tag, f)
			if err != nil {
				rw.WriteHeader(http.StatusInternalServerError)
				return
			}
			h.Set("ETag", `W/"`+tag+`"`)
			h.Set("Last-Modified", st.ModTime().UTC().Format(http.TimeFormat))
			h.Set("Content-Encoding", "gzip")
			if r.Header.Get("If-None-Match") == "" && notModified(r, st.ModTime()) {
				h.Del("Content-Encoding")
				rw.WriteHeader(http.StatusNotModified)
				return
			}
			serveWhole(rw, r, b)
			return
		}
	}
	http.ServeContent(rw, r, "", st.ModTime(), f)
}

func notModified(r *http.Request, t time.Time) bool {
	seit, err := http.ParseTime(r.Header.Get("If-Modified-Since"))
	return err == nil && !t.Truncate(time.Second).After(seit)
}

// fileTag berechnet die Kennung wie das Original (Änderungszeit in Windows-Zählung, verknüpft mit der Größe): Was Browser schon haben, bleibt gültig.
func fileTag(st fs.FileInfo) string {
	return strconv.FormatInt((st.ModTime().Unix()+11_644_473_600)*10_000_000^st.Size(), 16)
}

func (w *webClient) pack(name, tag string, f io.Reader) ([]byte, error) {
	w.mu.Lock()
	x, ok := w.packed[name]
	w.mu.Unlock()
	if ok && x.tag == tag {
		return x.b, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPacked+1))
	if err != nil {
		return nil, err
	}
	b = pack(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.total+len(b) > maxPackedTotal { // nach vielen Aktualisierungen; danach füllt es sich wieder
		clear(w.packed)
		w.total = 0
	}
	w.total += len(b) - len(w.packed[name].b)
	w.packed[name] = packedFile{tag, b}
	return b, nil
}
