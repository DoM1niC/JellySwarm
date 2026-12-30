package session

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (m *Manager) text(key string, werte ...any) string {
	return localize.Format(key, m.Config.Server().UICulture, werte...)
}

// record schreibt einen Eintrag ins Aktivitätsprotokoll, ohne den Absender aufzuhalten.
func (m *Manager) record(e dto.ActivityLogEntry) {
	e.Date = dto.Now()
	e.Severity = cmp.Or(e.Severity, dto.LogLevelInformation)
	m.later(func(ctx context.Context) {
		if err := m.Store.Log(ctx, e); err != nil {
			m.Log.Error("Aktivitätsprotokoll nicht geschrieben", "art", e.Type, "fehler", err)
			return
		}
		m.notify(feedActivity, true)
	})
}

func (m *Manager) address(ip string) string { return m.text("LabelIpAddressValue", ip) }

func (m *Manager) logSession(e event.SessionChanged) {
	s := e.Session
	if s.UserName == "" {
		return
	}
	key, art := "UserOnlineFromDevice", "SessionStarted"
	if e.Ended {
		key, art = "UserOfflineFromDevice", "SessionEnded"
	}
	m.record(dto.ActivityLogEntry{Name: m.text(key, s.UserName, s.DeviceName), Type: art, UserId: s.UserId, ShortOverview: m.address(s.RemoteEndPoint)})
}

func (m *Manager) logPlayback(e event.Playback) {
	i := e.Session.NowPlayingItem
	if e.Kind == event.PlaybackProgress || i == nil || len(e.Users) == 0 {
		return
	}
	if e.Item != nil && (dto.V(e.Item.ExtraType) == dto.ExtraTypeThemeSong || dto.V(e.Item.ExtraType) == dto.ExtraTypeThemeVideo) {
		return
	}
	key, art := "UserStartedPlayingItemWithValues", "Playback"
	if i.MediaType == dto.MediaTypeAudio || i.MediaType == dto.MediaTypeVideo {
		art = string(i.MediaType) + "Playback"
	}
	if e.Kind == event.PlaybackStopped {
		if art == "Playback" {
			return
		}
		key, art = "UserStoppedPlayingItemWithValues", art+"Stopped"
	}
	name := i.Name
	if i.SeriesName != "" {
		name = i.SeriesName + " - " + name
	}
	if len(i.Artists) > 0 {
		name = i.Artists[0] + " - " + name
	}
	z := dto.ActivityLogEntry{Name: m.text(key, e.Users[0].Name, name, e.Session.DeviceName), Type: art, UserId: e.Users[0].ID}
	if e.Item != nil {
		z.ItemId = e.Item.ID.String()
	}
	m.record(z)
}

func (m *Manager) logLogin(e event.Login) {
	if e.OK {
		if e.User != nil {
			m.record(dto.ActivityLogEntry{Name: m.text("AuthenticationSucceededWithUserName", e.User.Name), Type: "AuthenticationSucceeded", UserId: e.User.ID, ShortOverview: m.address(e.Remote)})
		}
		return
	}
	m.record(dto.ActivityLogEntry{Name: m.text("FailedLoginAttemptWithUserName", cut(e.Name, 256)), Type: "AuthenticationFailed", Severity: dto.LogLevelError, ShortOverview: m.address(e.Remote)})
}

// cut kürzt, was ohne Anmeldung ins Protokoll gelangt.
func cut(t string, n int) string {
	if r := []rune(t); len(r) > n {
		return string(r[:n]) + "…"
	}
	return t
}

func (m *Manager) logUser(e event.UserChanged) {
	key, art, id := "", "", e.User.ID
	var s dto.LogLevel
	switch {
	case e.Created:
		key, art = "UserCreatedWithName", "UserCreated"
	case e.Deleted:
		key, art, id = "UserDeletedWithName", "UserDeleted", dto.EmptyID
	case e.Lockout:
		key, art, s = "UserLockedOutWithName", "UserLockedOut", dto.LogLevelError
	case e.Password:
		key, art = "UserPasswordChangedWithName", "UserPasswordChanged"
	default:
		return
	}
	m.record(dto.ActivityLogEntry{Name: m.text(key, e.User.Name), Type: art, UserId: id, Severity: s})
}

func (m *Manager) logTask(e event.TaskDone) {
	r := e.Result
	if r.Status != dto.TaskCompletionStatusFailed {
		return
	}
	var l []string
	for _, t := range []string{r.ErrorMessage, r.LongErrorMessage} {
		if t != "" {
			l = append(l, t)
		}
	}
	m.record(dto.ActivityLogEntry{Name: m.text("ScheduledTaskFailedWithName", e.Task.Name), Type: "TaskFailed", Severity: dto.LogLevelError, Overview: strings.Join(l, "\n"),
		ShortOverview: m.text("LabelRunningTimeValue", friendly(r.EndTimeUtc.Sub(r.StartTimeUtc.Time)))})
}

// friendly schreibt eine Dauer wie das Original auf Englisch aus.
func friendly(d time.Duration) string {
	s := int(max(0, d) / time.Second)
	tage := s / 86400
	var l []string
	for _, t := range []struct {
		n    int
		name string
	}{{tage / 365, "year"}, {tage % 365 / 30, "month"}, {tage % 365 % 30, "day"}, {s / 3600 % 24, "hour"}, {s / 60 % 60, "minute"}, {s % 60, "second"}} {
		if t.n == 1 {
			l = append(l, "1 "+t.name)
		} else if t.n > 1 || t.name == "second" && len(l) == 0 {
			l = append(l, strconv.Itoa(t.n)+" "+t.name+"s")
		}
	}
	if n := len(l) - 1; n > 0 {
		return strings.Join(l[:n], ", ") + " and " + l[n]
	}
	return l[0]
}

func (m *Manager) logSubtitle(e event.SubtitleFailed) {
	if e.Item == nil || e.Err == nil {
		return
	}
	m.record(dto.ActivityLogEntry{Name: m.text("SubtitleDownloadFailureFromForItem", e.Provider, longName(e.Item)), Type: "SubtitleDownloadFailure", ItemId: e.Item.ID.String(), ShortOverview: e.Err.Error()})
}

func longName(i *store.Item) string {
	name := i.Name
	if i.Kind == dto.BaseItemKindEpisode {
		if i.IndexNumber != nil {
			name = fmt.Sprintf("Ep%d - %s", *i.IndexNumber, name)
		}
		if i.ParentIndexNumber != nil {
			name = fmt.Sprintf("S%d, %s", *i.ParentIndexNumber, name)
		}
	}
	if i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason, dto.BaseItemKindBook, dto.BaseItemKindAudioBook) {
		name = i.SeriesName + " - " + name
	}
	switch {
	case i.Is(dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindMusicAlbum):
		if len(i.AlbumArtists) > 0 {
			name = i.AlbumArtists[0] + " - " + name
		}
	case i.Kind == dto.BaseItemKindMusicVideo && len(i.Artists) > 0:
		name = i.Artists[0] + " - " + name
	}
	return name
}
