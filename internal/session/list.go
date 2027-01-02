package session

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	// maxSessions begrenzt die Sitzungen je Benutzer; darüber fällt die älteste ohne Verbindung und Wiedergabe weg. Das Original kennt keine Grenze.
	maxSessions = 100
	// maxField begrenzt die Angaben eines Clients über sich selbst.
	maxField = 4096
	maxCaps  = 5000
)

// sess ist SessionInfo. Alle Felder schützt Manager.mu; Zeiger auf Antworten (dto) werden nie verändert, sondern ersetzt.
type sess struct {
	op sync.Mutex // ordnet Wiedergabemeldungen und das Ende der Sitzung; wird vor Manager.mu genommen

	key, id                         string
	client, version, deviceID, name string
	customName                      bool
	remote                          string
	token                           string // Zugang der letzten Anfrage
	user                            dto.ID
	userName, imageTag              string
	extra                           []dto.SessionUserInfo
	caps                            *dto.ClientCapabilitiesDto
	last, checkIn, paused           dto.Time
	checkInPos                      *int64 // zuletzt vom Client gemeldete Stelle, ohne die automatische Fortschreibung
	play                            dto.PlayerStateInfo
	liveItem                        dto.ID // Sender zu play.LiveStreamId
	playSession                     string
	nowPlaying, nowViewing          *dto.BaseItemDto
	item                            *store.Item     // FullNowPlayingItem
	queue                           []dto.QueueItem // mit dem Ende der letzten Wiedergabe gemeldet; daraus entsteht wie im Original eine SyncPlay-Gruppe
	running                         []dto.QueueItem // Warteschlange der laufenden Wiedergabe, damit ein anderes Gerät sie übernehmen kann
	playlistItem                    string
	transcoding                     *dto.TranscodingInfo
	socks                           []*conn
	auto                            *auto
	ended                           bool
}

func (s *sess) contains(u dto.ID) bool {
	return s.user == u || slices.ContainsFunc(s.extra, func(x dto.SessionUserInfo) bool { return x.UserId == u })
}

func (s *sess) supportsControl() bool { return s.caps.SupportsMediaControl && len(s.socks) > 0 }

func newPlayState() dto.PlayerStateInfo {
	return dto.PlayerStateInfo{RepeatMode: dto.RepeatModeRepeatNone, PlaybackOrder: dto.PlaybackOrderDefault}
}

// dto ist ToSessionInfoDto; mu ist gehalten.
func (s *sess) dto(serverID string) dto.SessionInfoDto {
	play, queue := s.play, s.queue
	if s.running != nil {
		queue = s.running
	}
	return dto.SessionInfoDto{
		PlayState: &play, AdditionalUsers: append([]dto.SessionUserInfo{}, s.extra...), Capabilities: s.caps, RemoteEndPoint: s.remote,
		PlayableMediaTypes: s.caps.PlayableMediaTypes, SupportedCommands: s.caps.SupportedCommands, Id: s.id, UserId: s.user, UserName: s.userName, Client: s.client,
		LastActivityDate: s.last, LastPlaybackCheckIn: s.checkIn, LastPausedDate: s.paused.Ptr(), DeviceName: s.name, DeviceId: s.deviceID, HasCustomDeviceName: s.customName,
		NowPlayingItem: s.nowPlaying, NowViewingItem: s.nowViewing, NowPlayingQueue: append([]dto.QueueItem{}, queue...), PlaylistItemId: s.playlistItem,
		ApplicationVersion: s.version, TranscodingInfo: s.transcoding, IsActive: true, SupportsMediaControl: s.supportsControl(), SupportsRemoteControl: s.supportsControl(),
		ServerId: serverID, UserPrimaryImageTag: s.imageTag,
	}
}

func imageTag(u *store.User) string {
	if u == nil || u.ImagePath == "" {
		return ""
	}
	return images.CacheTag(u.ImagePath, u.ImageModified)
}

// Activity vermerkt eine Anfrage und liefert die Kennung der Sitzung (LogSessionActivity). u ist nil bei API-Schlüsseln.
func (m *Manager) Activity(ctx context.Context, i Info, u *store.User) (string, error) {
	s, err := m.activity(ctx, i, u)
	if err != nil {
		return "", err
	}
	return s.id, nil
}

func (m *Manager) activity(ctx context.Context, i Info, u *store.User) (*sess, error) {
	if i.Client == "" || i.Version == "" || i.DeviceID == "" || max(len(i.Client), len(i.Version), len(i.DeviceID), len(i.Device)) > maxField {
		return nil, ErrInvalid
	}
	var user dto.ID
	if u != nil {
		user = u.ID
	}
	// Der Benutzer gehört zum Schlüssel, weil Client und Gerät nur Behauptungen des Clients sind: sonst könnte jeder fremde Sitzungen übernehmen.
	kennung := i.Client + i.DeviceID + user.String()
	key := strings.ToLower(kennung)
	m.mu.Lock()
	s := m.sessions[key]
	neu := false
	if s == nil {
		m.mu.Unlock()
		o, err := m.Store.DeviceOptions(ctx, i.DeviceID)
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		if s = m.sessions[key]; s == nil && !m.closed {
			neu = true
			s = &sess{key: key, id: dto.MD5ID(kennung).String(), deviceID: i.DeviceID, user: user, caps: m.capabilities(i.DeviceID), play: newPlayState()}
			if o != nil && o.CustomName != "" {
				s.name, s.customName = o.CustomName, true
			}
			m.sessions[key], m.byID[s.id] = s, s
		}
	}
	if m.closed {
		m.mu.Unlock()
		return nil, errClosed
	}
	s.remote, s.client, s.version, s.token = i.Remote, i.Client, i.Version, i.Token
	if !s.customName {
		s.name = cmp.Or(i.Device, "Network Device")
	}
	jetzt := dto.Now()
	still := jetzt.Sub(s.last.Time) > 10*time.Second
	s.last = jetzt
	beruehren := false
	if u == nil {
		s.extra = nil
	} else {
		s.userName, s.imageTag = u.Label(), imageTag(u)
		m.admins[user] = u.Policy.IsAdministrator
		if jetzt.Sub(u.LastActivityDate.Time) > time.Minute && jetzt.Sub(m.touched[user]) > time.Minute {
			m.touched[user], beruehren = jetzt.Time, true
		}
	}
	var info dto.SessionInfoDto
	var zuViel *sess
	if neu {
		info, zuViel = s.dto(m.ServerID), m.overflow(user)
	}
	m.mu.Unlock()

	if beruehren {
		if err := m.Store.TouchUser(ctx, user, false); err != nil {
			m.Log.Warn("Letzte Aktivität nicht gespeichert", "fehler", err)
		}
	}
	if zuViel != nil {
		m.end(zuViel, false)
	}
	if neu {
		m.Bus.Publish(event.SessionChanged{Session: info})
		m.notify(feedSessions, true)
	} else if still {
		m.notify(feedSessions, false)
	}
	return s, nil
}

// overflow sucht bei zu vielen Sitzungen eines Benutzers die, die am längsten still und verzichtbar ist.
func (m *Manager) overflow(user dto.ID) (alt *sess) {
	n := 0
	for _, s := range m.sessions {
		if s.user != user {
			continue
		}
		n++
		if len(s.socks) == 0 && s.nowPlaying == nil && (alt == nil || s.last.Before(alt.last.Time)) {
			alt = s
		}
	}
	if n <= maxSessions {
		return nil
	}
	return alt
}

// sorted sind alle Sitzungen, die zuletzt aktive zuerst; mu ist gehalten.
func (m *Manager) sorted() []*sess {
	l := make([]*sess, 0, len(m.sessions))
	for _, s := range m.sessions {
		l = append(l, s)
	}
	slices.SortFunc(l, func(a, b *sess) int { return cmp.Or(b.last.Compare(a.last.Time), strings.Compare(a.id, b.id)) })
	return l
}

func (m *Manager) find(id string) *sess {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[id]
}

// Get liefert eine Sitzung.
func (m *Manager) Get(id string) (dto.SessionInfoDto, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.byID[id]; s != nil {
		return s.dto(m.ServerID), true
	}
	return dto.SessionInfoDto{}, false
}

// Filter schränkt Sessions ein.
type Filter struct {
	User           *store.User // der Anfragende
	APIKey         bool
	DeviceID       string
	ActiveWithin   time.Duration
	ControllableBy dto.ID // nur Sitzungen, die dieser Benutzer fernsteuern darf
}

// Sessions sind die Sitzungen, die der Anfragende sehen darf (GetSessions).
func (m *Manager) Sessions(ctx context.Context, f Filter) (dto.List[dto.SessionInfoDto], error) {
	admin, fremde := f.APIKey, f.APIKey
	var ich dto.ID
	if u := f.User; u != nil && !f.APIKey {
		ich, admin, fremde = u.ID, u.Policy.IsAdministrator, u.Policy.EnableRemoteControlOfOtherUsers
	}
	var ziel *store.User
	if !f.ControllableBy.IsEmpty() {
		var err error
		if ziel, err = m.Store.User(ctx, f.ControllableBy); err != nil || ziel == nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var l dto.List[dto.SessionInfoDto]
	for _, s := range m.sorted() {
		eigene := s.user.IsEmpty() || s.contains(ich)
		switch {
		case f.DeviceID != "" && !strings.EqualFold(s.deviceID, f.DeviceID), f.ActiveWithin > 0 && time.Since(s.last.Time) > f.ActiveWithin:
			continue
		case ziel != nil:
			if !s.supportsControl() || s.user.IsEmpty() && !ziel.Policy.EnableSharedDeviceControl || !fremde && !eigene ||
				!f.APIKey && (f.User == nil || !m.deviceAllowed(f.User, s.deviceID)) {
				continue
			}
		case !admin && !eigene:
			continue
		}
		d := s.dto(m.ServerID)
		if t := d.TranscodingInfo; t != nil && !admin {
			k := *t
			k.HardwareAccelerationType = dto.P(dto.HardwareAccelerationTypeNone)
			d.TranscodingInfo = &k
		}
		l = append(l, d)
	}
	return l, nil
}

// end beendet eine Sitzung (ReportSessionEnded); mit nurLeer nur, wenn keine Verbindung mehr besteht (CloseIfNeeded).
func (m *Manager) end(s *sess, nurLeer bool) {
	info, ok := m.remove(s, nurLeer)
	if !ok {
		return
	}
	m.Bus.Publish(event.SessionChanged{Session: info, Ended: true, Lost: nurLeer})
	m.notify(feedSessions, true)
}

// remove nimmt eine Sitzung heraus und beendet, was sie abspielt. Reißt nur die Verbindung ab, läuft die Wiedergabe oft weiter: Dann endet sie erst,
// wenn sich der Client nicht wieder meldet (checkIdle).
func (m *Manager) remove(s *sess, nurLeer bool) (info dto.SessionInfoDto, ok bool) {
	s.op.Lock()
	defer s.op.Unlock()
	m.mu.Lock()
	if s.ended || nurLeer && len(s.socks) > 0 {
		m.mu.Unlock()
		return info, false
	}
	s.ended = true
	delete(m.sessions, s.key)
	delete(m.byID, s.id)
	info = s.dto(m.ServerID)
	socks, live, spielt := s.socks, s.play.LiveStreamId, s.nowPlaying != nil
	s.socks, s.play.LiveStreamId = nil, ""
	s.stopAuto()
	var i dto.PlaybackStopInfo
	switch {
	case spielt && nurLeer && !m.closed:
		m.lost[s.id] = s
		m.startChecks()
	case spielt:
		i = s.stopInfo()
		i.PlaySessionId = s.playSession
	}
	m.mu.Unlock()
	for _, c := range socks {
		c.close(byeCode, byeText)
	}
	m.leaveLive(live, s.id)
	if spielt && !nurLeer {
		ctx, cancel := report(m.ctx)
		defer cancel()
		if err := m.stopped(ctx, s, i); err != nil {
			m.Log.Warn("Wiedergabe der beendeten Sitzung nicht abgeschlossen", "fehler", err)
		}
	}
	return info, true
}

// EndSession beendet eine Sitzung und trennt ihre Verbindungen.
func (m *Manager) EndSession(id string) {
	if s := m.find(id); s != nil {
		m.end(s, false)
	}
}

func (m *Manager) endWhere(f func(*sess) bool) {
	m.mu.Lock()
	var l []*sess
	for _, s := range m.sorted() {
		if f(s) {
			l = append(l, s)
		}
	}
	m.mu.Unlock()
	for _, s := range l {
		m.end(s, false)
	}
}

// ReportTranscoding vermerkt den Stand einer Umwandlung; nil löscht ihn.
func (m *Manager) ReportTranscoding(deviceID string, info *dto.TranscodingInfo) {
	if deviceID == "" {
		return
	}
	if info != nil {
		k := *info
		info = &k
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setTranscoding(deviceID, info)
}

// setTranscoding trifft wie im Original die zuletzt aktive Sitzung des Geräts; mu ist gehalten.
func (m *Manager) setTranscoding(deviceID string, info *dto.TranscodingInfo) {
	var s *sess
	for _, x := range m.sessions {
		if strings.EqualFold(x.deviceID, deviceID) && (s == nil || x.last.After(s.last.Time)) {
			s = x
		}
	}
	if s != nil {
		s.transcoding = info
	}
}
