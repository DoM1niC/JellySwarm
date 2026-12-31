// Package session verwaltet Sitzungen, Geräte-Token und WebSocket-Verbindungen (SessionManager und DeviceManager des Originals).
//
// Aufteilung: list.go Sitzungen, socket.go Verbindungen, feed.go abonnierte Listen, playback.go Wiedergabemeldungen, userdata.go Wiedergabestände,
// remote.go Fernsteuerung, login.go Token und Geräte, activity.go Aktivitätsprotokoll, notify.go Meldungen an Clients, syncplay.go Anbindung von SyncPlay.
package session

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

var (
	// ErrNotFound meldet eine unbekannte Sitzung (404).
	ErrNotFound = errors.New("Sitzung nicht gefunden")
	// ErrInvalid meldet unvollständige oder unzulässige Angaben (400).
	ErrInvalid = errors.New("ungültige Angaben zur Sitzung")
	// ErrForbidden meldet, dass der Benutzer eine fremde Sitzung nicht steuern darf (403).
	ErrForbidden = errors.New("keine Rechte an dieser Sitzung")
	// ErrDeviceDenied und ErrTooManySessions meldet Login (403).
	ErrDeviceDenied    = errors.New("Benutzer darf dieses Gerät nicht verwenden")
	ErrTooManySessions = errors.New("Benutzer hat schon die erlaubte Zahl an Sitzungen")

	errClosed = errors.New("Sitzungsverwaltung ist beendet")
)

// Info sind die Angaben, mit denen sich ein Client meldet.
type Info struct {
	Client, Version, DeviceID, Device, Remote string
	Token                                     string // sein Zugang; mit ihm enden Sitzung und Verbindungen. Nie ins Protokoll.
}

// Deps sind die Dienste, die der Manager braucht. Nötig sind Config, Store und ServerID, alles andere darf fehlen.
type Deps struct {
	Config   *config.Manager
	Store    *store.Store
	Bus      *event.Bus
	ServerID string
	Log      *slog.Logger
	// ItemDto baut die Kurzfassung eines Eintrags für NowPlayingItem und NowViewingItem.
	ItemDto func(ctx context.Context, i *store.Item) (*dto.BaseItemDto, error)
	// UserDataDto baut die Nutzerdaten für UserDataChanged (present.Service.UserData).
	UserDataDto func(ctx context.Context, i *store.Item, u *store.User) (*dto.UserItemDataDto, error)
	// UserDto baut den Benutzer für UserUpdated; ohne sie entsteht er hier.
	UserDto func(u *store.User) *dto.UserDto
	// MediaSource liefert die laufende Quelle mit Spuren und Laufzeit, auch die eines Live-Streams; ohne sie zählt die Datenbank.
	MediaSource func(ctx context.Context, i *store.Item, mediaSourceID, liveStreamID string) (*dto.MediaSourceInfo, error)
	// CloseLiveStream gibt einen Live-Stream frei.
	CloseLiveStream func(id string)
	// LiveStreamOpen meldet, ob es einen Live-Stream gibt; ohne sie gilt jede Kennung.
	LiveStreamOpen func(id string) bool
	// InstantMix liefert zu einem Eintrag passende Musik für PlayInstantMix.
	InstantMix func(ctx context.Context, i *store.Item, u *store.User) ([]*store.Item, error)
	// Tasks liefert die geplanten Aufgaben für das Dashboard.
	Tasks func() []dto.TaskInfo
}

// Manager kennt alle Sitzungen.
type Manager struct {
	Deps
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	work   chan func(context.Context)

	mu       sync.Mutex // schützt alles bis zur Leerzeile, auch den Inhalt der Sitzungen; darunter weder Datenbank noch Netz
	closed   bool
	sessions map[string]*sess // Schlüssel klein geschrieben
	byID     map[string]*sess
	caps     map[string]*dto.ClientCapabilitiesDto // je Gerät, nur im Speicher wie im Original
	admins   map[dto.ID]bool
	touched  map[dto.ID]time.Time
	live     map[string]map[string]string // offener Live-Stream → Sitzung → Wiedergabe
	lost     map[string]*sess             // Verbindung abgerissen, während etwas lief: beendet, wenn sich der Client nicht wieder meldet
	idle     *time.Timer
	inactive *time.Timer

	login    sync.Mutex
	userData [64]sync.Mutex
	feeds    []*feed
	library  libraryNotifier
	changes  userDataNotifier
	refresh  refreshNotifier
	attached func(id string) // eine Sitzung hat eine neue Verbindung (SyncPlay)
}

// New legt einen Manager an und meldet ihn beim Bus an.
func New(d Deps) *Manager {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Bus == nil {
		d.Bus = &event.Bus{}
	}
	m := &Manager{Deps: d, work: make(chan func(context.Context), 1024), sessions: map[string]*sess{}, byID: map[string]*sess{},
		caps: map[string]*dto.ClientCapabilitiesDto{}, admins: map[dto.ID]bool{}, touched: map[dto.ID]time.Time{}, live: map[string]map[string]string{},
		lost: map[string]*sess{}}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.library.m, m.changes.m, m.refresh.m = m, m, m
	m.feeds = m.newFeeds()
	for _, f := range m.feeds {
		m.wg.Go(f.run)
	}
	m.wg.Go(m.worker)
	m.subscribe()
	return m
}

// worker erledigt nacheinander, was beim Absender eines Ereignisses zu lange dauern würde.
func (m *Manager) worker() {
	for f := range m.work {
		func() {
			defer m.guard("Hintergrundarbeit der Sitzungen")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			f(ctx)
		}()
	}
}

func (m *Manager) guard(was string) {
	if x := recover(); x != nil {
		m.Log.Error("Absturz", "bei", was, "fehler", x)
	}
}

// later reiht Arbeit ein; ist der Stau zu groß, entfällt sie.
func (m *Manager) later(f func(context.Context)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	select {
	case m.work <- f:
	default:
		m.Log.Warn("Zu viele Ereignisse auf einmal, eines entfällt")
	}
}

// Close verabschiedet sich von den Clients (ServerShuttingDown) und trennt alle Verbindungen.
func (m *Manager) Close() { m.Shutdown(false) }

// Shutdown ist Close; mit restart erfahren die Clients, dass der Server gleich wiederkommt (ServerRestarting).
func (m *Manager) Shutdown(restart bool) {
	t := dto.SessionMessageTypeServerShuttingDown
	if restart {
		t = dto.SessionMessageTypeServerRestarting
	}
	m.Broadcast(context.Background(), t, "")
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.work)
	var l []*conn
	for _, s := range m.sessions {
		l = append(l, s.socks...)
		s.ended = true
		s.stopAuto()
	}
	clear(m.sessions)
	clear(m.byID)
	clear(m.live)
	clear(m.lost)
	for _, t := range []*time.Timer{m.idle, m.inactive} {
		if t != nil {
			t.Stop()
		}
	}
	m.mu.Unlock()
	m.library.stop()
	m.changes.stop()
	for _, c := range l {
		c.close(byeCode, byeText)
	}
	t0 := time.NewTimer(5 * time.Second)
	defer t0.Stop()
	for _, c := range l {
		select {
		case <-c.done:
		case <-t0.C:
			t0.Reset(0)
			_ = c.ws.CloseNow()
		}
	}
	m.cancel()
	m.wg.Wait()
}
