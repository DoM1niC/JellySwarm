// Package livetv ist das Live-TV des Originals (Jellyfin.LiveTv): Sender aus Tunern, Programm aus XMLTV, gemeinsame Ströme und Aufnahmen.
//
// Aufteilung: tuner.go, m3u.go und hdhomerun.go kennen die Sender, listings.go und xmltv.go das Programm, guide.go überträgt beides in die
// Datenbank. streams.go öffnet Sender, timers.go und recordings.go nehmen auf. Alles aus dem Netz gilt als nicht vertrauenswürdig.
package livetv

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

var (
	// ErrNotFound: Tuner, Programmquelle, Sender oder Aufnahme gibt es nicht.
	ErrNotFound = errors.New("nicht gefunden")
	// ErrInvalid: Die Angaben sind unvollständig oder falsch.
	ErrInvalid = errors.New("ungültige Angabe")
	// ErrUnsupported: Diese Art von Programmquelle gibt es hier nicht.
	ErrUnsupported = errors.New("wird nicht unterstützt")
	// ErrBusy: Alle Tuner sind belegt.
	ErrBusy = errors.New("alle Tuner sind belegt")
)

// Library ist, was Live-TV von der Bibliothek braucht.
type Library interface {
	Score(i *store.Item)
	Search(ctx context.Context, q library.SearchQuery) ([]dto.RemoteSearchResult, error)
	LocalImage(ctx context.Context, i *store.Item, t dto.ImageType, n int) (*store.Image, error)
	Delete(ctx context.Context, o library.DeleteOptions, items ...*store.Item) error
	PauseWatch(paths ...string) (resume func())
	ScanTop(ctx context.Context) error
	ReadNow(paths ...string)
	QueueRefresh(id dto.ID, o library.RefreshOptions)
}

// Deps sind die Dienste, die Live-TV braucht.
type Deps struct {
	Config  *config.Manager
	Store   *store.Store
	Bus     *event.Bus
	Library Library
	Log     *slog.Logger
	Version string

	Save        func(*dto.LiveTvOptions) error                                   // speichert die Einstellungen und meldet die Änderung
	Refresh     func()                                                           // stößt die Aufgabe „Programm aktualisieren“ an
	View        func(context.Context) (*store.Item, error)                       // die Ansicht „Live-TV“ über allen Sendern
	Probe       func(context.Context, *dto.MediaSourceInfo) (*probe.Info, error) // liest einen Sender aus; nil = es bleibt bei Annahmen
	LocalURL    func() string                                                    // eigene Adresse für ffmpeg, mit Unterpfad
	FFmpeg      string
	FFmpegSince func(version ...int) bool
	InUse       func(liveStreamID string) bool // spielt eine Sitzung den Strom noch?
	IsLocal     func(netip.Addr) bool          // gehört eine Adresse zum eigenen Netz?
}

// Service ist der LiveTvManager samt TunerHostManager, ListingsManager und GuideManager.
type Service struct {
	Deps
	log    *slog.Logger
	client *http.Client
	agent  string

	configMu     sync.Mutex
	channels     sync.Map // Tuner → []Channel
	devices      sync.Map // Tuner → *hdDevice
	guides       sync.Map // Programmquelle → *guideChannels
	failures     sync.Map // Adresse → Zeitpunkt des letzten Fehlers
	listingLocks keyLocks
	streams      streams
	timers       timers
	recordings   recordings

	base context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
}

// New legt den Dienst an.
func New(d Deps) *Service {
	s := &Service{Deps: d, log: d.Log, client: newClient(), agent: "Jellyfin-Server/" + d.Version}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.base, s.stop = context.WithCancel(context.Background())
	s.timers.wake = make(chan struct{}, 1)
	return s
}

// Start nimmt den Aufnahmebetrieb auf. Was beim letzten Ende des Servers noch lief, geht sofort weiter.
func (s *Service) Start() {
	if s.Bus != nil {
		event.On(s.Bus, func(e event.ConfigChanged) {
			if strings.EqualFold(e.Key, "livetv") && s.base.Err() == nil {
				s.wg.Go(func() { s.recordingFolders(s.base) })
			}
		})
	}
	s.wg.Go(func() {
		s.recordingFolders(s.base)
		s.schedule()
	})
}

// Close beendet Ströme und Aufnahmen.
func (s *Service) Close() {
	s.stop()
	s.wg.Wait()
	s.client.CloseIdleConnections()
}

// Enabled meldet, ob überhaupt ein Tuner eingerichtet ist.
func (s *Service) Enabled() bool { return len(s.Config.LiveTv().TunerHosts) > 0 }

func (s *Service) queueGuide() {
	if s.Refresh != nil {
		s.Refresh()
	}
}

// keyLocks sind Sperren nach Namen.
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	users int
}

func (l *keyLocks) lock(key string) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*keyLock{}
	}
	k := l.m[key]
	if k == nil {
		k = &keyLock{}
		l.m[key] = k
	}
	k.users++
	l.mu.Unlock()
	k.Lock()
	return func() {
		k.Unlock()
		l.mu.Lock()
		if k.users--; k.users == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
}

// ownHost meldet, ob ein Bild vom selben Rechner stammt wie ein eingerichteter Tuner oder eine Programmquelle.
func (s *Service) ownHost(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	same := func(a string) bool {
		if !isWeb(a) {
			a = "http://" + a
		}
		v, err := url.Parse(a)
		return err == nil && v.Hostname() != "" && strings.EqualFold(u.Hostname(), v.Hostname())
	}
	c := s.Config.LiveTv()
	return slices.ContainsFunc(c.TunerHosts, func(t dto.TunerHostInfo) bool { return same(t.Url) }) ||
		slices.ContainsFunc(c.ListingProviders, func(p dto.ListingsProviderInfo) bool { return same(p.Path) })
}

const maxPicture = 20 << 20

// Pictures sagt der Bibliothek, wie sie Logos von eingerichteten Quellen holt. Diese stehen oft im Heimnetz, das für Bilder sonst gesperrt ist;
// der Administrator hat die Rechner aber selbst eingetragen. Weiterleitungen dürfen ihn nicht verlassen.
func (s *Service) Pictures() (match func(string) bool, fetch func(context.Context, string) ([]byte, error)) {
	c := &http.Client{Transport: s.client.Transport, Timeout: time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !strings.EqualFold(r.URL.Hostname(), via[0].URL.Hostname()) {
			return errors.New("unerlaubte Weiterleitung")
		}
		return nil
	}}
	return s.ownHost, func(ctx context.Context, address string) ([]byte, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, errors.New("ungültige Bildadresse")
		}
		r.Header.Set("User-Agent", s.agent)
		res, err := c.Do(r)
		if err != nil {
			return nil, errors.New(Host(address) + ": Bild nicht erreichbar")
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return nil, &statusError{Host(address), res.StatusCode}
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, maxPicture+1))
		if err == nil && len(b) > maxPicture {
			err = errors.New("das Bild ist zu groß")
		}
		return b, err
	}
}
