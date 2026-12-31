package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/network"
)

// Name und Vorschau der eigenen Oberfläche: Messenger und soziale Netze lesen nur die Seite selbst und führen kein JavaScript aus. Deshalb trägt
// der Server hier seinen Namen, eine Beschreibung und ein Bild ein. Welche Titel es gibt, steht nie darin; das sieht nur, wer angemeldet ist.

const (
	settingDescription = "web.description"
	maxDescription     = 200
	shareImage         = "og.jpg"
	brand              = "JellySwarm"
)

// previews sind die Kennungen der Dienste, die für einen geteilten Link eine Vorschau holen.
var previews = []string{"facebookexternalhit", "facebot", "twitterbot", "whatsapp/", "telegrambot", "discordbot", "slackbot", "linkedinbot", "skypeuripreview", "mastodon/",
	"synapse", "mattermost-bot", "redditbot", "pinterestbot", "cardyb", "nextcloud server crawler", "iframely"}

func linkPreview(r *http.Request) bool {
	ua := strings.ToLower(r.UserAgent())
	for _, x := range previews {
		if strings.Contains(ua, x) {
			return r.Method == http.MethodGet || r.Method == http.MethodHead
		}
	}
	return false
}

// shareRobots hält Suchmaschinen fern wie das Original und lässt nur die Vorschau-Dienste herein; einige fragen vorher nach.
func shareRobots() string {
	var b strings.Builder
	for _, n := range []string{"facebookexternalhit", "Facebot", "Twitterbot", "LinkedInBot", "Slackbot", "TelegramBot", "Discordbot", "WhatsApp", "redditbot", "Pinterestbot"} {
		b.WriteString("User-agent: " + n + "\n")
	}
	b.WriteString("Disallow:\n\nUser-agent: *\nDisallow: /\n")
	return b.String()
}

// shareName ist der eingestellte Name des Servers. Der Rechnername zählt nicht, im Container ist er eine Zufallszahl.
func (s *Server) shareName() string {
	n := []rune(strings.Join(strings.Fields(s.Config.Server().ServerName), " "))
	return string(n[:min(len(n), 100)])
}

func (s *Server) shareText(ctx context.Context) string {
	d, err := s.Store.Setting(ctx, settingDescription)
	if err != nil {
		s.Log.Warn("Beschreibung für Linkvorschauen nicht lesbar", "fehler", err)
	}
	if d == "" && strings.HasPrefix(strings.ToLower(s.Config.Server().UICulture), "de") {
		return "Filme, Serien und Musik streamen."
	}
	return cmp.Or(d, "Stream movies, shows and music.")
}

// shareBackground ist das Startbild, sofern es eingeschaltet ist; dann sieht es auch ohne Anmeldung jeder.
func (s *Server) shareBackground() (path, mark string) {
	b := s.Config.Branding()
	if !b.SplashscreenEnabled {
		return "", ""
	}
	for _, p := range []string{b.SplashscreenLocation, filepath.Join(s.Config.Data(), "splashscreen.png")} {
		if p == "" {
			continue
		}
		if i, err := os.Stat(p); err == nil && i.Mode().IsRegular() {
			return p, i.ModTime().UTC().Format(time.RFC3339Nano)
		}
	}
	return "", ""
}

// card beschreibt ein Vorschaubild; version ändert sich mit allem, was darauf zu sehen ist.
type card struct{ title, text, background, version string }

func (s *Server) card(ctx context.Context) card {
	k := card{title: cmp.Or(s.shareName(), brand), text: s.shareText(ctx)}
	mark := ""
	k.background, mark = s.shareBackground()
	h := sha256.Sum256([]byte(strings.Join([]string{Version, k.title, k.text, k.background, mark}, "\x00")))
	k.version = hex.EncodeToString(h[:6])
	return k
}

var pageTitle = regexp.MustCompile(`(?i)<title>[^<]*</title>`)

// sharePage liefert index.html und das Manifest der eigenen Oberfläche mit dem Namen des Servers.
func (s *Server) sharePage(w http.ResponseWriter, r *http.Request, app *webClient, name string) {
	name = cmp.Or(name, "index.html")
	f, _, err := app.open(name)
	if err != nil {
		app.serve(w, r, name) // antwortet passend zum Fehler
		return
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	f.Close()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	k := s.card(r.Context())
	if name == "index.html" {
		if at := pageTitle.FindIndex(b); at != nil {
			b = append(append(append([]byte{}, b[:at[0]]...), s.shareHead(r, k)...), b[at[1]:]...)
		}
	} else {
		var m map[string]any
		if json.Unmarshal(b, &m) == nil && m != nil {
			m["name"], m["description"] = k.title, k.text
			if len([]rune(k.title)) <= 14 { // steht auf dem Telefon unter dem Zeichen
				m["short_name"] = k.title
			}
			if x, err := json.Marshal(m); err == nil {
				b = x
			}
		}
	}
	sum := sha256.Sum256(b)
	h := w.Header()
	h.Set("Content-Type", webTypes[filepath.Ext(name)])
	h.Set("ETag", `W/"`+hex.EncodeToString(sum[:8])+`"`)
	h.Set("Vary", "Accept-Encoding")
	if gzipAllowed(r) {
		b = pack(b)
		h.Set("Content-Encoding", "gzip")
	}
	serveWhole(w, r, b)
}

// shareHead sind Titel und Angaben für den Kopf der Seite. Adressen müssen dort vollständig sein.
func (s *Server) shareHead(r *http.Request, k card) string {
	c := s.Net.ClientOf(r)
	base := c.Scheme + "://" + c.Host + network.BasePath(s.Config.Network()) + "/app/"
	var b strings.Builder
	b.WriteString("<title>" + html.EscapeString(k.title) + "</title>")
	add := func(kind, key, value string) {
		b.WriteString("\n<meta " + kind + `="` + key + `" content="` + html.EscapeString(value) + `">`)
	}
	add("name", "description", k.text)
	add("name", "application-name", k.title)
	add("name", "apple-mobile-web-app-title", k.title)
	add("property", "og:type", "website")
	add("property", "og:title", k.title)
	add("property", "og:description", k.text)
	if k.title != brand {
		add("property", "og:site_name", brand)
	}
	add("property", "og:url", base)
	add("property", "og:image", base+shareImage+"?v="+k.version)
	add("property", "og:image:type", "image/jpeg")
	add("property", "og:image:width", strconv.Itoa(images.CardSize.Width))
	add("property", "og:image:height", strconv.Itoa(images.CardSize.Height))
	add("property", "og:image:alt", k.title)
	add("name", "twitter:card", "summary_large_image")
	return b.String()
}

// shareCache hält das zuletzt gezeichnete Bild: Es gibt nur eines, und jeder darf es abrufen.
type shareCache struct {
	flight  singleflight.Group
	mu      sync.Mutex
	version string
	b       []byte // nil, wenn es sich nicht zeichnen ließ
	tried   time.Time
}

// get liefert das Bild zu version. Gezeichnet wird es für alle Wartenden nur einmal, nach einem Fehler erst eine Minute später wieder.
func (c *shareCache) get(version string, draw func() ([]byte, error)) ([]byte, error) {
	known := func() ([]byte, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.b, c.version == version && (c.b != nil || time.Since(c.tried) < time.Minute)
	}
	if b, ok := known(); ok {
		return b, nil
	}
	b, err, _ := c.flight.Do(version, func() (any, error) {
		if b, ok := known(); ok { // eben fertig geworden
			return b, nil
		}
		b, err := draw()
		if err != nil {
			b = nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.version, c.b, c.tried = version, b, time.Now()
		return b, err
	})
	return b.([]byte), err
}

func (s *Server) shareCard(w http.ResponseWriter, r *http.Request) {
	if !s.appPresent() || s.Images == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	k := s.card(r.Context())
	b, _ := s.shared.get(k.version, func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
		defer cancel()
		b, err := s.Images.Card(ctx, k.background, filepath.Join(s.Config.App, "icon-512.png"), k.title, k.text)
		if err != nil {
			s.Log.Warn("Bild für Linkvorschauen ließ sich nicht zeichnen", "fehler", err)
		}
		return b, err
	})
	if b == nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("ETag", `"`+k.version+`"`)
	if r.URL.Query().Get("v") == k.version {
		h.Set("Cache-Control", "public, max-age=604800")
	}
	serveWhole(w, r, b)
}
