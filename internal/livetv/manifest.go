package livetv

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Viele Sender sind HLS-Listen mit fünf bis zehn Bildgrößen, mehreren Tonspuren und Untertiteln. ffmpeg öffnet vor dem ersten Bild alles davon,
// auch wenn es nur eine Größe weitergibt: Das Einschalten dauert dann fünf Sekunden und mehr, und was es in der kurzen Zeit nicht zu sehen
// bekam, kann es nicht wählen. Anders als das Original bekommt ffmpeg deshalb eine Liste nur mit der besten Größe und ihrem Ton.

const (
	maxManifest  = 1 << 20
	manifestTime = 5 * time.Second
	manifestAge  = 20 * time.Second // danach wird die Liste neu geholt: Manche Anbieter geben befristete Adressen heraus
)

var hlsAttribute = regexp.MustCompile(`([A-Z0-9-]+)=("[^"]*"|[^",]*)`)

// manifest ist die gekürzte Liste eines Senders.
type manifest struct {
	id, address, agent string

	mu   sync.Mutex
	text string
	at   time.Time
}

// shorten holt die Liste eines Senders und kürzt sie; nil, wenn es nichts zu kürzen gibt. apart meldet, dass Bild und Ton getrennt kommen.
func (s *Service) shorten(ctx context.Context, address, agent string) (m *manifest, apart bool) {
	text, apart, err := s.bestVariant(ctx, address, agent)
	if err != nil {
		s.log.Debug("Senderliste bleibt, wie sie ist", "quelle", Host(address), "grund", err)
		return nil, apart
	}
	return &manifest{id: dto.NewID().String(), address: address, agent: agent, text: text, at: time.Now()}, apart
}

func (s *Service) bestVariant(ctx context.Context, address, agent string) (text string, apart bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, manifestTime)
	defer cancel()
	res, err := s.request(ctx, http.MethodGet, address, agent)
	if err != nil {
		return "", false, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxManifest+1))
	if err != nil {
		return "", false, err
	}
	if len(b) > maxManifest {
		return "", false, errors.New("die Liste ist zu groß")
	}
	text, apart, err = bestVariant(string(b), res.Request.URL)
	if err == nil && len(res.Header["Set-Cookie"]) > 0 { // ffmpeg reicht sie weiter, wenn es die Liste selbst holt
		err = errors.New("der Anbieter setzt Cookies")
	}
	return text, apart, err
}

// bestVariant kürzt eine Master-Liste. base ist ihre Adresse, denn die gekürzte steht woanders.
func bestVariant(text string, base *url.URL) (short string, apart bool, err error) {
	type variant struct {
		line, address           string
		pixels, bandwidth, h264 int
	}
	var best *variant
	var next string // STREAM-INF, dessen Adresse noch kommt
	var media []string
	count := 0
	lines := strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n")
	if !strings.HasPrefix(lines[0], "#EXTM3U") {
		return "", false, errors.New("keine HLS-Liste")
	}
	for _, l := range lines {
		switch l = strings.TrimSpace(l); {
		case strings.HasPrefix(l, "#EXT-X-DEFINE:"):
			return "", false, errors.New("die Liste benutzt Variablen")
		case strings.HasPrefix(l, "#EXT-X-MEDIA:"):
			media = append(media, l)
		case strings.HasPrefix(l, "#EXT-X-STREAM-INF:"):
			next = l
		case l == "" || l[0] == '#' || next == "":
		default:
			a := attributes(next)
			v := variant{line: next, address: l, pixels: pixels(a["RESOLUTION"])}
			v.bandwidth, _ = strconv.Atoi(a["BANDWIDTH"])
			if strings.Contains(a["CODECS"], "avc1") {
				v.h264 = 1
			}
			// Gleich groß: lieber das, was jeder Browser abspielt
			if best == nil || cmp.Or(v.pixels-best.pixels, v.h264-best.h264, v.bandwidth-best.bandwidth) > 0 {
				best = &v
			}
			count++
			next = ""
		}
	}
	if best == nil || count == 1 && len(media) == 0 {
		return "", false, errors.New("nur eine Variante")
	}
	a := attributes(best.line)
	if a["VIDEO"] != "" {
		return "", false, errors.New("Bild in einer eigenen Gruppe")
	}
	address, err := absolute(base, best.address)
	if err != nil {
		return "", false, err
	}
	out := []string{"#EXTM3U"}
	if group := a["AUDIO"]; group != "" {
		media = slices.DeleteFunc(media, func(l string) bool { m := attributes(l); return m["TYPE"] != "AUDIO" || m["GROUP-ID"] != group })
		n := max(0, slices.IndexFunc(media, func(l string) bool { return attributes(l)["DEFAULT"] == "YES" }))
		if len(media) == 0 {
			return "", false, errors.New("der Ton fehlt")
		}
		l := media[n]
		if u := attributes(l)["URI"]; u != "" { // ohne Adresse steckt der Ton im Bild
			if u, err = absolute(base, u); err != nil {
				return "", false, err
			}
			l, apart = replaceAttribute(l, "URI", `"`+u+`"`), true
		}
		out = append(out, l)
	}
	line := replaceAttribute(replaceAttribute(best.line, "SUBTITLES", ""), "CLOSED-CAPTIONS", "")
	return strings.Join(append(out, line, address), "\n") + "\n", apart, nil
}

func attributes(line string) map[string]string {
	m := map[string]string{}
	_, l, _ := strings.Cut(line, ":")
	for _, x := range hlsAttribute.FindAllStringSubmatch(l, 100) {
		m[x[1]] = strings.Trim(x[2], `"`)
	}
	return m
}

// replaceAttribute ersetzt ein Attribut; mit leerem Wert fällt es weg.
func replaceAttribute(line, name, value string) string {
	tag, l, _ := strings.Cut(line, ":")
	var out []string
	for _, x := range hlsAttribute.FindAllStringSubmatch(l, 100) {
		if x[1] == name {
			if value == "" {
				continue
			}
			x[2] = value
		}
		out = append(out, x[1]+"="+x[2])
	}
	return tag + ":" + strings.Join(out, ",")
}

func pixels(resolution string) int {
	w, h, _ := strings.Cut(strings.ToLower(resolution), "x")
	x, _ := strconv.Atoi(w)
	y, _ := strconv.Atoi(h)
	if x < 0 || y < 0 || x > 1<<15 || y > 1<<15 {
		return 0
	}
	return x * y
}

// absolute löst eine Adresse aus der Liste auf. Auf anderes als das Netz darf sie nicht zeigen.
func absolute(base *url.URL, address string) (string, error) {
	u, err := base.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || strings.ContainsAny(address, "\"\r\n") {
		return "", errors.New("unbrauchbare Adresse in der Liste")
	}
	return u.String(), nil
}

// Manifest ist die gekürzte Liste, möglichst frisch.
func (s *Service) Manifest(ctx context.Context, id string) (string, bool) {
	var m *manifest
	s.streams.mu.Lock()
	for _, l := range s.streams.open {
		if l.manifest != nil && l.manifest.id == id {
			m = l.manifest
			l.touch()
		}
	}
	s.streams.mu.Unlock()
	if m == nil {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.at) > manifestAge {
		if text, _, err := s.bestVariant(ctx, m.address, m.agent); err == nil {
			m.text, m.at = text, time.Now()
		} else {
			s.log.Info("Senderliste nicht erneuert, es gilt die vorige", "quelle", Host(m.address), "fehler", err)
		}
	}
	return m.text, true
}
