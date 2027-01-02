package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	idleCheck     = 5 * time.Minute // so lange darf ein Client bei laufender Wiedergabe schweigen
	inactiveCheck = time.Minute
	reportTimeout = 30 * time.Second
	maxQueue      = 1000 // Titel der laufenden Warteschlange, die eine Sitzung nennt
)

// auto schreibt die Stelle einer laufenden Wiedergabe sekündlich fort, solange der Client nichts Neues meldet (StartAutomaticProgress).
type auto struct {
	t     *time.Timer
	info  dto.PlaybackProgressInfo
	item  *store.Item
	users []*store.User
}

// stopAuto: mu ist gehalten.
func (s *sess) stopAuto() {
	if s.auto != nil && s.auto.t != nil {
		s.auto.t.Stop()
	}
	s.auto = nil
}

// startAuto: mu ist gehalten.
func (m *Manager) startAuto(s *sess, i dto.PlaybackProgressInfo, item *store.Item, users []*store.User) {
	s.stopAuto()
	s.checkInPos = i.PositionTicks
	if s.ended {
		return
	}
	a := &auto{info: i, item: item, users: users}
	s.auto = a
	if !i.IsPaused {
		a.t = time.AfterFunc(time.Second, func() { m.tick(s, a) })
	}
}

func (m *Manager) tick(s *sess, a *auto) {
	defer rescue.Log(m.Log, "fortgeschriebene Wiedergabe")
	s.op.Lock()
	defer s.op.Unlock()
	m.mu.Lock()
	if s.auto != a || s.ended {
		m.mu.Unlock()
		return
	}
	pos := max(0, dto.V(a.info.PositionTicks)) + dto.TicksPerSecond
	if i := a.info.Item; i != nil && i.RunTimeTicks != nil && pos >= *i.RunTimeTicks {
		m.mu.Unlock()
		return // nicht über das Ende hinaus
	}
	a.info.PositionTicks, s.play.PositionTicks = &pos, &pos
	s.last = dto.Now()
	e := m.playback(event.PlaybackProgress, s, a.item, a.users, &pos, a.info.PlaySessionId)
	e.IsAutomated = true
	a.t.Reset(time.Second)
	m.mu.Unlock()
	m.Bus.Publish(e)
	m.notify(feedSessions, false)
}

// playback baut ein Ereignis; mu ist gehalten.
func (m *Manager) playback(k event.PlaybackKind, s *sess, i *store.Item, u []*store.User, pos *int64, playSession string) event.Playback {
	return event.Playback{Kind: k, Users: u, Item: i, Session: s.dto(m.ServerID), PositionTicks: pos, PlaySessionID: playSession, MediaSourceID: s.play.MediaSourceId, IsPaused: s.play.IsPaused}
}

// report löst eine Meldung von der Anfrage: Sie soll auch dann gespeichert werden, wenn der Client schon wieder weg ist.
func report(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), reportTimeout)
}

// visibleItem lädt einen Eintrag; nil, wenn es ihn nicht gibt oder der Benutzer ihn nicht sehen darf. Das Original prüft Letzteres nicht und
// verrät in der Sitzung so Einzelheiten gesperrter Titel.
func (m *Manager) visibleItem(ctx context.Context, user, id dto.ID) (*store.Item, error) {
	if id.IsEmpty() {
		return nil, nil
	}
	i, err := m.Store.Item(ctx, id)
	if err != nil || i == nil || user.IsEmpty() {
		return i, err
	}
	u, err := m.Store.User(ctx, user)
	if err != nil || u == nil {
		return nil, err
	}
	ok, err := m.Store.Visible(ctx, u, i)
	if err != nil || !ok {
		return nil, err
	}
	return i, nil
}

// playing liefert den Eintrag einer Meldung und merkt ihn sich für die nächsten; op ist gehalten.
func (m *Manager) playing(ctx context.Context, s *sess, id dto.ID) (*store.Item, error) {
	if id.IsEmpty() {
		return nil, nil
	}
	m.mu.Lock()
	i, user := s.item, s.user
	m.mu.Unlock()
	if i != nil && i.ID == id {
		return i, nil
	}
	i, err := m.visibleItem(ctx, user, id)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	s.item = i
	m.mu.Unlock()
	return i, nil
}

// source sucht die laufende Quelle; nil, wenn es keine gibt.
func (m *Manager) source(ctx context.Context, i *store.Item, mediaSourceID, liveStreamID string) *dto.MediaSourceInfo {
	if !i.IsVideo() && !i.IsAudio() && !i.Is(dto.BaseItemKindTvChannel, dto.BaseItemKindLiveTvChannel) {
		return nil
	}
	if m.MediaSource != nil {
		q, err := m.MediaSource(ctx, i, mediaSourceID, liveStreamID)
		if err != nil {
			m.Log.Debug("Quelle der Wiedergabe nicht gefunden", "eintrag", i.ID, "fehler", err)
		}
		return q
	}
	v, err := m.version(ctx, i, mediaSourceID)
	if err == nil {
		var l map[dto.ID][]dto.MediaStream
		if l, err = m.Store.Streams(ctx, v.ID); err == nil {
			return &dto.MediaSourceInfo{Id: v.ID.String(), RunTimeTicks: v.RunTimeTicks, MediaStreams: l[v.ID]}
		}
	}
	m.Log.Warn("Spuren der Wiedergabe nicht lesbar", "eintrag", i.ID, "fehler", err)
	return nil
}

// describe ist GetItemInfo.
func (m *Manager) describe(ctx context.Context, i *store.Item, q *dto.MediaSourceInfo) *dto.BaseItemDto {
	var d *dto.BaseItemDto
	if m.ItemDto != nil {
		var err error
		if d, err = m.ItemDto(ctx, i); err != nil {
			m.Log.Warn("Eintrag der Wiedergabe unvollständig", "eintrag", i.ID, "fehler", err)
		}
	}
	if d == nil {
		d = &dto.BaseItemDto{Id: i.ID, ServerId: m.ServerID, Name: i.Name, Type: i.Kind, MediaType: i.MediaType, IsFolder: &i.IsFolder, RunTimeTicks: i.RunTimeTicks,
			SeriesName: i.SeriesName, SeriesId: i.SeriesID.Ptr(), IndexNumber: i.IndexNumber, ParentIndexNumber: i.ParentIndexNumber, Album: i.Album, Artists: i.Artists}
	}
	if q != nil {
		d.MediaStreams = append([]dto.MediaStream{}, q.MediaStreams...)
	}
	return d
}

// describePlaying füllt i.Item. Kennt der Server den Eintrag, gilt seine eigene Beschreibung und nicht die des Clients.
func (m *Manager) describePlaying(ctx context.Context, s *sess, item *store.Item, id dto.ID, mediaSourceID, liveStreamID string, vom *dto.BaseItemDto, laufzeit bool) *dto.BaseItemDto {
	if item == nil {
		return vom
	}
	m.mu.Lock()
	d := s.nowPlaying
	m.mu.Unlock()
	if d != nil && d.Id == id {
		return d
	}
	q := m.source(ctx, item, mediaSourceID, liveStreamID)
	d = m.describe(ctx, item, q)
	if laufzeit && q != nil {
		d.RunTimeTicks = q.RunTimeTicks
	}
	return d
}

// update ist UpdateNowPlayingItem. Wechselt die Wiedergabe den Live-Stream, ohne dass das Ende des vorigen gemeldet wurde, wird dieser frei.
func (m *Manager) update(ctx context.Context, s *sess, i *dto.PlaybackProgressInfo, item *store.Item) {
	if i.MediaSourceId == "" {
		i.MediaSourceId = i.ItemId.String()
	}
	i.Item = m.describePlaying(ctx, s, item, i.ItemId, i.MediaSourceId, i.LiveStreamId, i.Item, true)
	offen := i.LiveStreamId != "" && (m.LiveStreamOpen == nil || m.LiveStreamOpen(i.LiveStreamId)) // ohne mu: livetv fragt unter seiner Sperre UsesLive
	m.mu.Lock()
	alt := s.play.LiveStreamId
	_, haelt := m.live[alt][s.id]
	switch {
	case offen:
		s.liveItem = i.ItemId
		m.mapLive(i.LiveStreamId, s, i.PlaySessionId)
	case haelt && (i.LiveStreamId != "" || s.liveItem == i.ItemId): // verspätet zu einem schon geschlossenen Strom oder zum selben Sender ohne Kennung
		i.LiveStreamId = alt
	}
	if haelt && alt != i.LiveStreamId {
		defer m.leaveLive(alt, s.id)
	}
	defer m.mu.Unlock()
	delete(m.lost, s.id)
	jetzt := dto.Now()
	s.nowPlaying, s.last, s.checkIn = i.Item, jetzt, jetzt
	if !i.IsPaused {
		s.paused = dto.Time{}
	} else if s.paused.IsZero() {
		s.paused = jetzt
	}
	s.play = dto.PlayerStateInfo{IsPaused: i.IsPaused, PositionTicks: i.PositionTicks, MediaSourceId: i.MediaSourceId, LiveStreamId: i.LiveStreamId, CanSeek: i.CanSeek,
		IsMuted: i.IsMuted, VolumeLevel: i.VolumeLevel, AudioStreamIndex: i.AudioStreamIndex, SubtitleStreamIndex: i.SubtitleStreamIndex, PlayMethod: dto.P(i.PlayMethod),
		RepeatMode: i.RepeatMode, PlaybackOrder: i.PlaybackOrder}
	s.playlistItem, s.playSession = i.PlaylistItemId, i.PlaySessionId
	if l := i.NowPlayingQueue; l != nil {
		s.running = l[:min(len(l), maxQueue)]
	}
	if i.PlayMethod != dto.PlayMethodTranscode {
		m.setTranscoding(s.deviceID, nil)
	}
}

// users sind die Benutzer einer Sitzung, der eigentliche zuerst.
func (m *Manager) users(ctx context.Context, s *sess) ([]*store.User, error) {
	m.mu.Lock()
	ids := []dto.ID{s.user}
	for _, x := range s.extra {
		ids = append(ids, x.UserId)
	}
	m.mu.Unlock()
	if ids[0].IsEmpty() {
		return nil, nil
	}
	var l []*store.User
	for n, id := range ids {
		u, err := m.Store.User(ctx, id)
		if err != nil {
			return nil, err
		}
		if u != nil {
			l = append(l, u)
		} else if n == 0 {
			return nil, errors.New("Benutzer der Sitzung gibt es nicht mehr")
		}
	}
	return l, nil
}

func normalize(i *dto.PlaybackProgressInfo) {
	for _, id := range []*string{&i.LiveStreamId, &i.PlaySessionId} { // beide merkt sich der Server
		if len(*id) > maxField {
			*id = ""
		}
	}
	if i.PlayMethod == "" {
		i.PlayMethod = dto.PlayMethodTranscode
	}
	if i.RepeatMode == "" {
		i.RepeatMode = dto.RepeatModeRepeatNone
	}
	if i.PlaybackOrder == "" {
		i.PlaybackOrder = dto.PlaybackOrderDefault
	}
}

// PlaybackStart meldet den Beginn einer Wiedergabe (OnPlaybackStart).
func (m *Manager) PlaybackStart(ctx context.Context, id string, start dto.PlaybackStartInfo) error {
	i := dto.PlaybackProgressInfo(start)
	normalize(&i)
	s := m.find(id)
	if s == nil {
		return ErrNotFound
	}
	ctx, cancel := report(ctx)
	defer cancel()
	s.op.Lock()
	defer s.op.Unlock()
	if m.over(s) {
		return ErrNotFound
	}
	item, err := m.playing(ctx, s, i.ItemId)
	if err != nil {
		return err
	}
	m.update(ctx, s, &i, item)
	users, err := m.users(ctx, s)
	if err != nil {
		return err
	}
	if item != nil {
		v, err := m.version(ctx, item, i.MediaSourceId)
		if err != nil {
			return err
		}
		for _, u := range users {
			if err := m.started(ctx, u, v); err != nil {
				return err
			}
		}
	}
	m.mu.Lock()
	m.startAuto(s, i, item, users)
	m.startChecks()
	e := m.playback(event.PlaybackStarted, s, item, users, i.PositionTicks, i.PlaySessionId)
	m.mu.Unlock()
	m.Bus.Publish(e)
	m.notify(feedSessions, true)
	return nil
}

// PlaybackProgress meldet den Stand einer Wiedergabe (OnPlaybackProgress). Eine unbekannte Sitzung ist wie im Original kein Fehler.
func (m *Manager) PlaybackProgress(ctx context.Context, id string, i dto.PlaybackProgressInfo) error {
	normalize(&i)
	s := m.find(id)
	if s == nil {
		return nil
	}
	ctx, cancel := report(ctx)
	defer cancel()
	s.op.Lock()
	defer s.op.Unlock()
	if m.over(s) {
		return nil
	}
	item, err := m.playing(ctx, s, i.ItemId)
	if err != nil {
		return err
	}
	m.update(ctx, s, &i, item)
	users, err := m.users(ctx, s)
	if err != nil {
		return err
	}
	if item != nil {
		v, err := m.version(ctx, item, i.MediaSourceId)
		if err != nil {
			return err
		}
		for _, u := range users {
			if err := m.progressed(ctx, u, v, &i); err != nil {
				return err
			}
		}
	}
	m.mu.Lock()
	m.startAuto(s, i, item, users)
	m.startChecks()
	e := m.playback(event.PlaybackProgress, s, item, users, i.PositionTicks, i.PlaySessionId)
	m.mu.Unlock()
	m.Bus.Publish(e)
	m.notify(feedSessions, true)
	return nil
}

// PlaybackStopped meldet das Ende einer Wiedergabe (OnPlaybackStopped).
func (m *Manager) PlaybackStopped(ctx context.Context, id string, i dto.PlaybackStopInfo) error {
	s := m.find(id)
	if s == nil {
		return ErrNotFound
	}
	ctx, cancel := report(ctx)
	defer cancel()
	s.op.Lock()
	defer s.op.Unlock()
	m.mu.Lock()
	gemeldet := s.ended && s.nowPlaying == nil
	m.mu.Unlock()
	if gemeldet { // vom Ende der Sitzung
		return ErrNotFound
	}
	return m.stopped(ctx, s, i)
}

// over meldet, ob die Sitzung endete, während eine Meldung auf op wartete.
func (m *Manager) over(s *sess) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.ended
}

// stopInfo ist das Ende der laufenden Wiedergabe an der zuletzt gemeldeten Stelle; mu ist gehalten. Endet die Sitzung, bleibt der Wiedergabestand, wie
// ihn die letzte Meldung hinterließ: Der Benutzer kann inzwischen woanders weitergesehen haben.
func (s *sess) stopInfo() dto.PlaybackStopInfo {
	d := s.nowPlaying
	i := dto.PlaybackStopInfo{Item: d, ItemId: d.Id, SessionId: s.id, MediaSourceId: s.play.MediaSourceId, LiveStreamId: s.play.LiveStreamId, PositionTicks: s.checkInPos, Failed: s.ended}
	if p := i.PositionTicks; p != nil && *p < 0 {
		i.PositionTicks, i.Failed = nil, true
	}
	return i
}

// stopped: op ist gehalten. Der Live-Stream wird auch frei, wenn die Meldung seine Kennung nicht nennt oder etwas schiefgeht; sonst bliebe der Tuner belegt.
func (m *Manager) stopped(ctx context.Context, s *sess, i dto.PlaybackStopInfo) error {
	m.mu.Lock()
	s.stopAuto()
	delete(m.lost, s.id)
	frei := func() {}
	if live := s.play.LiveStreamId; live != "" && i.LiveStreamId == "" && (i.ItemId.IsEmpty() || i.ItemId == s.liveItem) {
		i.LiveStreamId, s.play.LiveStreamId = live, ""
		frei = sync.OnceFunc(func() { m.leaveLive(live, s.id) })
	} else if i.LiveStreamId != "" {
		if live == i.LiveStreamId {
			s.play.LiveStreamId = ""
		}
		frei = sync.OnceFunc(func() { m.closeLive(i.LiveStreamId, s.id) })
	}
	m.mu.Unlock()
	defer frei()
	if i.PositionTicks != nil && *i.PositionTicks < 0 {
		return fmt.Errorf("%w: negative Stelle", ErrInvalid)
	}
	item, err := m.playing(ctx, s, i.ItemId)
	if err != nil {
		return err
	}
	if i.MediaSourceId == "" {
		i.MediaSourceId = i.ItemId.String()
	}
	i.Item = m.describePlaying(ctx, s, item, i.ItemId, i.MediaSourceId, i.LiveStreamId, i.Item, false)
	m.mu.Lock()
	if i.NowPlayingQueue != nil {
		s.queue = i.NowPlayingQueue
	}
	live := s.play.LiveStreamId
	s.playlistItem, s.nowPlaying, s.item, s.running, s.play = i.PlaylistItemId, nil, nil, nil, newPlayState()
	if _, haelt := m.live[live][s.id]; haelt { // gehört schon zur nächsten Wiedergabe, das Ende der vorigen kam verspätet
		s.play.LiveStreamId = live
	}
	if !s.ended {
		m.setTranscoding(s.deviceID, nil)
	}
	m.mu.Unlock()

	users, err := m.users(ctx, s)
	fertig := false
	if err == nil && item != nil && !i.Failed {
		fertig, err = m.finishedBy(ctx, users, item, i)
	}
	frei()
	m.mu.Lock()
	e := m.playback(event.PlaybackStopped, s, item, users, i.PositionTicks, i.PlaySessionId)
	m.mu.Unlock()
	e.MediaSourceID, e.PlayedToCompletion = i.MediaSourceId, fertig
	// Wer das Ereignis liest, will wissen, was lief; in der Sitzung selbst steht es nicht mehr.
	e.Session.NowPlayingItem = i.Item
	m.Bus.Publish(e) // auch nach einem Fehler: Die Wiedergabe ist vorbei
	m.notify(feedSessions, true)
	return err
}

func (m *Manager) finishedBy(ctx context.Context, users []*store.User, item *store.Item, i dto.PlaybackStopInfo) (fertig bool, err error) {
	v, err := m.version(ctx, item, i.MediaSourceId)
	if err != nil {
		return false, err
	}
	for _, u := range users {
		if fertig, err = m.finished(ctx, u, v, i.PositionTicks); err != nil {
			return false, err
		}
	}
	return fertig, nil
}

// mapLive vermerkt, welche Wiedergabe einen offenen Live-Stream benutzt; mu ist gehalten.
func (m *Manager) mapLive(live string, s *sess, wiedergabe string) {
	if m.closed || s.ended {
		return
	}
	l := m.live[live]
	if l == nil {
		l = map[string]string{}
		m.live[live] = l
	}
	if _, da := l[s.id]; !da || wiedergabe != "" {
		l[s.id] = wiedergabe
	}
}

// CloseLive ist closeLive für das Ende einer Umwandlung.
func (m *Manager) CloseLive(live, playSession string) { m.closeLive(live, playSession) }

// ForgetLive vermerkt, dass die Sitzung einen Live-Stream selbst geschlossen hat; sonst zählte ihr Ende ein zweites Mal.
func (m *Manager) ForgetLive(live, sessionID string) { m.unmapLive(live, sessionID) }

// UsesLive meldet, ob eine Wiedergabe den Live-Stream noch benutzt.
func (m *Manager) UsesLive(live string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.live[live]) > 0
}

// closeLive gibt einen Live-Stream frei, den die Sitzung oder Wiedergabe wer benutzt hat (CloseLiveStreamIfNeeded).
func (m *Manager) closeLive(live, wer string) {
	if da, eigen := m.unmapLive(live, wer); (!da || eigen) && m.CloseLiveStream != nil {
		m.CloseLiveStream(live)
	}
}

// leaveLive ist closeLive ohne Auftrag des Clients: Frei wird nur, was wer nachweislich noch hält.
func (m *Manager) leaveLive(live, wer string) {
	if _, eigen := m.unmapLive(live, wer); eigen && m.CloseLiveStream != nil {
		m.CloseLiveStream(live)
	}
}

func (m *Manager) unmapLive(live, wer string) (da, eigen bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, da := m.live[live]
	if _, eigen = l[wer]; !eigen {
		for sitzung, wiedergabe := range l {
			if wiedergabe != "" && wiedergabe == wer {
				wer, eigen = sitzung, true
				break
			}
		}
	}
	delete(l, wer)
	if da && len(l) == 0 {
		delete(m.live, live)
	}
	return da, eigen
}

// startChecks stellt die Prüfungen auf verstummte und zu lange angehaltene Wiedergaben scharf; mu ist gehalten.
func (m *Manager) startChecks() {
	if m.closed {
		return
	}
	if m.idle == nil {
		m.idle = time.AfterFunc(idleCheck, m.checkIdle)
	}
	if m.inactive == nil && m.Config.Server().InactiveSessionThreshold > 0 {
		m.inactive = time.AfterFunc(inactiveCheck, m.checkInactive)
	}
}

// checkIdle beendet Wiedergaben, von denen der Client nichts mehr hören lässt, an der zuletzt gemeldeten Stelle.
func (m *Manager) checkIdle() {
	defer rescue.Log(m.Log, "Leerlaufprüfung")
	m.mu.Lock()
	var l []*sess
	spielt := false
	for _, x := range []map[string]*sess{m.sessions, m.lost} {
		for _, s := range x {
			if s.nowPlaying != nil || s.play.LiveStreamId != "" {
				spielt = true
				if time.Since(s.checkIn.Time) >= idleCheck {
					l = append(l, s)
				}
			}
		}
	}
	m.idle = nil
	if spielt && !m.closed {
		m.idle = time.AfterFunc(idleCheck, m.checkIdle)
	}
	m.mu.Unlock()
	for _, s := range l {
		m.stopIdle(s)
	}
}

func (m *Manager) stopIdle(s *sess) {
	ctx, cancel := report(m.ctx)
	defer cancel()
	s.op.Lock()
	defer s.op.Unlock()
	m.mu.Lock()
	if s.ended && m.lost[s.id] != s || time.Since(s.checkIn.Time) < idleCheck { // inzwischen doch gemeldet
		m.mu.Unlock()
		return
	}
	if s.nowPlaying == nil {
		live := s.play.LiveStreamId
		s.play.LiveStreamId = ""
		m.mu.Unlock()
		m.leaveLive(live, s.id)
		return
	}
	i := s.stopInfo()
	m.mu.Unlock()
	if err := m.stopped(ctx, s, i); err != nil {
		m.Log.Warn("Verstummte Wiedergabe nicht beendet", "fehler", err)
	}
}

// checkInactive hält Wiedergaben an, die länger als erlaubt auf Pause stehen.
func (m *Manager) checkInactive() {
	defer rescue.Log(m.Log, "Pausenprüfung")
	grenze := time.Duration(m.Config.Server().InactiveSessionThreshold) * time.Minute
	type ziel struct {
		id, user string
		pos      *int64
	}
	var l []ziel
	spielt := false
	m.mu.Lock()
	for _, s := range m.sessions {
		if s.nowPlaying == nil {
			continue
		}
		spielt = true
		if grenze > 0 && s.play.IsPaused && !s.paused.IsZero() && time.Since(s.paused.Time) > grenze {
			l = append(l, ziel{s.id, s.user.Dashed(), s.play.PositionTicks})
		}
	}
	m.inactive = nil
	if spielt && grenze > 0 && !m.closed {
		m.inactive = time.AfterFunc(inactiveCheck, m.checkInactive)
	}
	m.mu.Unlock()
	for _, z := range l {
		_ = m.SendPlaystate(m.ctx, z.id, z.id, dto.PlaystateRequest{Command: dto.PlaystateCommandStop, ControllingUserId: z.user, SeekPositionTicks: z.pos})
	}
}
