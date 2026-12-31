package online

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	maxBody        = 32 << 20
	defaultRetries = 2
	// Obergrenze für eine Anfrage samt Wartezeiten und Wiederholungen
	totalTimeout = 4 * time.Minute
	missTTL      = time.Hour
)

func newHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxConnsPerHost = 8
	t.MaxIdleConnsPerHost = 4
	t.ResponseHeaderTimeout = 20 * time.Second
	return &http.Client{Transport: t, Timeout: 45 * time.Second}
}

// source ist der Zugang zu einem Anbieter: Ratenbegrenzung, Wiederholungen, Zwischenspeicher.
type source struct {
	name      string
	client    *http.Client
	userAgent string
	cache     *cache
	flight    singleflight.Group
	limit     limiter
	retries   int
	patience  time.Duration // so lange darf ein Versuch dauern; 0 = Grenzen des Clients
	minDelay  time.Duration
	maxDelay  time.Duration
	secrets   []string // Schlüssel, die in keiner Meldung und keinem Dateinamen vorkommen dürfen
	log       *slog.Logger
}

type request struct {
	url    string
	header http.Header
	body   []byte // gesetzt = POST mit JSON
	key    string // Schlüssel im Zwischenspeicher; leer = Adresse ohne Geheimnisse
	ttl    time.Duration
	text   bool // Antwort ist Text; kommt als JSON-Zeichenkette zurück
	// auth liefert den Wert für Authorization; renew verlangt nach einem 401 einen neuen.
	auth func(ctx context.Context, renew bool) (string, error)
}

// StatusError ist eine Antwort, mit der nichts anzufangen war.
type StatusError struct {
	Source string
	Status int
	Path   string // ohne Schlüssel
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: %s antwortet mit %d", e.Source, e.Path, e.Status)
}

func (s *source) redact(t string) string {
	for _, x := range s.secrets {
		t = strings.ReplaceAll(t, x, "***")
		if q := url.QueryEscape(x); q != x {
			t = strings.ReplaceAll(t, q, "***")
		}
	}
	return t
}

// path kürzt eine Adresse für Meldungen auf den Pfad.
func (s *source) path(u string) string {
	if p, err := url.Parse(u); err == nil {
		return s.redact(p.Path)
	}
	return "?"
}

// get liest eine JSON-Antwort nach out. false heißt: gibt es beim Anbieter nicht.
func (s *source) get(ctx context.Context, r request, out any) (bool, error) {
	b, err := s.fetch(ctx, r)
	if err != nil || b == nil {
		return false, err
	}
	err = json.Unmarshal(b, out)
	// Ein einzelnes Feld mit unerwartetem Typ soll nicht den ganzen Eintrag kosten; der Rest ist gelesen.
	if te := (*json.UnmarshalTypeError)(nil); errors.As(err, &te) && te.Field != "" {
		s.log.Debug("Feld mit unerwartetem Typ", "anbieter", s.name, "pfad", s.path(r.url), "feld", te.Field)
		err = nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: Antwort auf %s nicht lesbar: %w", s.name, s.path(r.url), err)
	}
	return true, nil
}

// fetch liefert den Inhalt aus dem Zwischenspeicher oder vom Anbieter; nil = gibt es nicht. Gleiche gleichzeitige
// Anfragen gehen nur einmal hinaus und laufen weiter, wenn einer der Wartenden abbricht.
func (s *source) fetch(ctx context.Context, r request) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := r.key
	if key == "" {
		key = s.redact(r.url)
	}
	if b, ok := s.cache.get(s.name, key); ok {
		return b, nil
	}
	ch := s.flight.DoChan(key, func() (_ any, err error) {
		defer rescue.Error(s.log, "Abruf bei "+s.name, &err) // singleflight beendete sonst den Server
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), totalTimeout)
		defer cancel()
		b, err := s.load(c, r)
		if err != nil {
			return nil, err
		}
		ttl := r.ttl
		if b == nil {
			ttl = min(ttl, missTTL)
		}
		if err := s.cache.put(s.name, key, b, ttl); err != nil {
			s.log.Warn("Zwischenspeicher nicht beschreibbar", "anbieter", s.name, "fehler", err)
		}
		return b, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		b, _ := res.Val.([]byte)
		return b, nil
	}
}

func (s *source) load(ctx context.Context, r request) ([]byte, error) {
	renewed := false
	for try := 0; ; try++ {
		if err := s.limit.wait(ctx); err != nil {
			return nil, err
		}
		b, status, header, err := s.once(ctx, r, renewed)
		if err == nil {
			switch {
			case status/100 == 2:
				return b, nil
			case status == http.StatusNotFound:
				return nil, nil
			case status == http.StatusUnauthorized && r.auth != nil && !renewed:
				renewed = true
				continue
			}
			err = &StatusError{s.name, status, s.path(r.url)}
			if status != http.StatusTooManyRequests && status < 500 {
				return nil, err
			}
		}
		if try >= s.retries || ctx.Err() != nil {
			return nil, err
		}
		d := s.delay(header, try, time.Now())
		if status == http.StatusTooManyRequests {
			s.limit.pause(d)
		}
		s.log.Debug("Anfrage wird wiederholt", "anbieter", s.name, "pfad", s.path(r.url), "status", status, "wartezeit", d)
		if err := sleep(ctx, d); err != nil {
			return nil, err
		}
	}
}

func (s *source) once(ctx context.Context, r request, renew bool) ([]byte, int, http.Header, error) {
	if s.patience > 0 {
		c, cancel := context.WithTimeout(ctx, s.patience)
		defer cancel()
		ctx = c
	}
	method, body := http.MethodGet, io.Reader(nil)
	if r.body != nil {
		method, body = http.MethodPost, bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.url, body)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("%s: ungültige Adresse", s.name)
	}
	for k, v := range r.header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "application/json, text/plain;q=0.5")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.auth != nil {
		a, err := r.auth(ctx, renew)
		if err != nil {
			return nil, 0, nil, err
		}
		req.Header.Set("Authorization", a)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, 0, nil, s.netError(r.url, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, 0, nil, s.netError(r.url, err)
	}
	if len(b) > maxBody {
		return nil, http.StatusRequestEntityTooLarge, res.Header, nil
	}
	if res.StatusCode/100 == 2 {
		switch {
		case r.text:
			b, _ = json.Marshal(string(b))
		case !json.Valid(b):
			// Cloudflare und Wartungsseiten antworten gern mit 200 und HTML: nicht merken, noch einmal versuchen.
			return nil, 0, nil, fmt.Errorf("%s: %s liefert kein JSON", s.name, s.path(r.url))
		}
	}
	return b, res.StatusCode, res.Header, nil
}

// netError entfernt die Adresse (und damit den Schlüssel) aus Fehlern von net/http.
func (s *source) netError(u string, err error) error {
	for ue := (*url.Error)(nil); errors.As(err, &ue); {
		err = ue.Err
	}
	if m := err.Error(); s.redact(m) != m {
		err = errors.New(s.redact(m))
	}
	return fmt.Errorf("%s: %s: %w", s.name, s.path(u), err)
}

// delay ist die Wartezeit vor der nächsten Wiederholung: verdoppelnd, mindestens so lang, wie der Anbieter verlangt.
func (s *source) delay(h http.Header, try int, now time.Time) time.Duration {
	d := s.minDelay << try
	if v := h.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			d = max(d, time.Duration(n)*time.Second)
		} else if t, err := http.ParseTime(v); err == nil {
			d = max(d, t.Sub(now))
		}
	} else if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if n < 1e9 { // Sekunden statt Zeitpunkt
			d = max(d, time.Duration(n)*time.Second)
		} else {
			d = max(d, time.Unix(n, 0).Sub(now))
		}
	}
	return min(d, s.maxDelay)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// limiter lässt burst Anfragen auf einmal zu und danach eine je every.
type limiter struct {
	every time.Duration
	burst int

	mu   sync.Mutex
	next time.Time // rechnerischer Zeitpunkt der nächsten Anfrage
	hold time.Time // nach einem 429: vorher nichts mehr schicken
}

func (l *limiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next.Add(-l.every * time.Duration(max(l.burst, 1)-1))
	if at.Before(l.hold) {
		at = l.hold
	}
	l.next = l.next.Add(l.every)
	l.mu.Unlock()
	return sleep(ctx, at.Sub(now))
}

func (l *limiter) pause(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := time.Now().Add(d); t.After(l.hold) {
		l.hold = t
	}
}
