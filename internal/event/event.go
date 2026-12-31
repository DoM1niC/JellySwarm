// Package event verteilt Ereignisse zwischen den Diensten, damit sie einander nicht kennen müssen.
package event

import (
	"log/slog"
	"reflect"
	"runtime/debug"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// ItemsChanged meldet neue, geänderte und entfernte Einträge der Bibliothek.
type ItemsChanged struct {
	Added, Updated, Removed []*store.Item
	Reason                  Reason
}

// Reason sagt, was sich an Einträgen geändert hat (ItemUpdateType).
type Reason int

const (
	ReasonNone             Reason = 0
	ReasonImport           Reason = 1 << 0 // MetadataImport
	ReasonImages           Reason = 1 << 1 // ImageUpdate
	ReasonDownload         Reason = 1 << 2 // MetadataDownload
	ReasonEdit             Reason = 1 << 3 // MetadataEdit
	ReasonMetadataProvider Reason = ReasonImport | ReasonDownload
)

// UserDataSaved meldet geänderte Nutzerdaten (gesehen, Favorit, Position).
type UserDataSaved struct {
	User   dto.ID
	Item   *store.Item
	Data   *store.UserData
	Reason SaveReason
}

// SaveReason ist der Anlass einer Änderung an Nutzerdaten (UserDataSaveReason).
type SaveReason string

const (
	SavePlaybackStart    SaveReason = "PlaybackStart"
	SavePlaybackProgress SaveReason = "PlaybackProgress"
	SavePlaybackFinished SaveReason = "PlaybackFinished"
	SaveTogglePlayed     SaveReason = "TogglePlayed"
	SaveUpdateRating     SaveReason = "UpdateUserRating"
	SaveImport           SaveReason = "Import"
	SaveUserData         SaveReason = "UpdateUserData"
)

// UserChanged meldet ein neues, geändertes oder gelöschtes Konto.
type UserChanged struct {
	User                      *store.User
	Created, Deleted          bool
	Policy, Password, Lockout bool // nur diese Teile geändert
}

// Login meldet einen Anmeldeversuch.
type Login struct {
	User                                      *store.User // nil, wenn es das Konto nicht gibt
	Name                                      string
	Client, Device, DeviceID, Version, Remote string
	OK                                        bool
}

// SessionChanged meldet Beginn und Ende einer Sitzung.
type SessionChanged struct {
	Session dto.SessionInfoDto
	Ended   bool
	Lost    bool // beendet, weil die letzte Verbindung abriss
}

// PlaybackKind ist der Anlass einer Wiedergabemeldung.
type PlaybackKind int

const (
	PlaybackStarted PlaybackKind = iota
	PlaybackProgress
	PlaybackStopped
)

// Playback meldet Beginn, Fortschritt und Ende einer Wiedergabe.
type Playback struct {
	Kind               PlaybackKind
	Users              []*store.User
	Item               *store.Item // nil bei unbekannten Einträgen
	Session            dto.SessionInfoDto
	PositionTicks      *int64
	PlaySessionID      string
	MediaSourceID      string
	IsPaused           bool
	PlayedToCompletion bool
	IsAutomated        bool
}

// TaskDone meldet das Ende einer geplanten Aufgabe.
type TaskDone struct {
	Task   dto.TaskInfo
	Result dto.TaskResult
}

// RefreshProgress meldet den Stand einer laufenden Aktualisierung; Percent < 0 heißt fertig.
type RefreshProgress struct {
	Item    *store.Item
	Percent float64
}

// SubtitleFailed meldet einen gescheiterten Untertitel-Abruf.
type SubtitleFailed struct {
	Item     *store.Item
	Provider string
	Err      error
}

// LiveTV meldet eine angelegte oder abgesagte Aufnahme. Kind ist TimerCreated, TimerCancelled, SeriesTimerCreated oder SeriesTimerCancelled.
type LiveTV struct {
	Kind, Timer string
	Program     *dto.ID
}

// ConfigChanged meldet eine gespeicherte Konfiguration.
type ConfigChanged struct{ Key string }

// Bus verteilt Ereignisse. Der Nullwert ist benutzbar.
type Bus struct {
	mu sync.RWMutex
	m  map[reflect.Type][]func(any)
}

// On meldet f für Ereignisse der Art T an. f läuft beim Absender und muss schnell zurückkehren.
func On[T any](b *Bus, f func(T)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[reflect.Type][]func(any){}
	}
	t := reflect.TypeFor[T]()
	b.m[t] = append(b.m[t], func(x any) { f(x.(T)) })
}

// Publish verteilt ein Ereignis. Ein Absturz eines Empfängers trifft weder Absender noch andere Empfänger.
func (b *Bus) Publish(e any) {
	if b == nil {
		return
	}
	b.mu.RLock()
	l := b.m[reflect.TypeOf(e)]
	b.mu.RUnlock()
	for _, f := range l {
		func() {
			defer func() {
				if x := recover(); x != nil {
					slog.Error("Absturz bei einem Ereignis", "art", reflect.TypeOf(e).String(), "fehler", x, "stapel", string(debug.Stack()))
				}
			}()
			f(e)
		}()
	}
}
