package session

import (
	"context"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/syncplay"
)

// NewSyncPlay legt den SyncPlay-Manager an und verbindet ihn mit den Sitzungen: Er sendet über sie, verlässt Gruppen mit ihnen und erfährt geänderte Rechte.
func (m *Manager) NewSyncPlay() *syncplay.Manager {
	sp := syncplay.New(syncplay.Deps{
		Log:  m.Log,
		Send: func(ctx context.Context, id string, t dto.SessionMessageType, data any) { _ = m.Send(ctx, id, t, data) },
		RunTimeTicks: func(id dto.ID) (int64, bool) {
			i, err := m.Store.Item(m.ctx, id)
			if err != nil || i == nil {
				return 0, false
			}
			return dto.V(i.RunTimeTicks), true
		},
		CanAccess:  func(user dto.ID, items []dto.ID) bool { return m.canAccess(m.ctx, user, items) },
		NowPlaying: m.nowPlayingFor,
		Connected:  m.connected,
	})
	m.attached = sp.SessionBack
	event.On(m.Bus, func(e event.SessionChanged) {
		switch {
		case e.Lost:
			sp.SessionLost(e.Session.Id)
		case e.Ended:
			sp.SessionEnded(e.Session.Id)
		}
	})
	event.On(m.Bus, func(e event.UserChanged) {
		if !e.Created && !e.Password {
			sp.UserAccessChanged(e.User.ID)
		}
	})
	return sp
}

func (m *Manager) connected(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	return s != nil && len(s.socks) > 0
}

func (m *Manager) nowPlayingFor(id string) (r syncplay.NowPlaying, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil || s.nowPlaying == nil {
		return r, false
	}
	r = syncplay.NowPlaying{ItemID: s.nowPlaying.Id, RunTimeTicks: dto.V(s.nowPlaying.RunTimeTicks), PositionTicks: dto.V(s.play.PositionTicks), Paused: s.play.IsPaused}
	for _, q := range s.queue {
		r.Queue = append(r.Queue, q.Id)
	}
	return r, true
}

// canAccess meldet, ob ein Benutzer alle Einträge sehen darf. Erst eine Abfrage für alle; einzeln geprüft wird nur, was dabei fehlt.
func (m *Manager) canAccess(ctx context.Context, user dto.ID, ids []dto.ID) bool {
	u, err := m.Store.User(ctx, user)
	if err != nil || u == nil {
		return false
	}
	if len(ids) == 0 {
		return true
	}
	bib, err := m.libraries(ctx, u)
	if err != nil {
		return false
	}
	ordner := []dto.ID{dto.NewID()}
	for _, b := range bib {
		ordner = append(ordner, b.Data.PhysicalFolderIds...)
	}
	ok, err := m.Store.VisibleAmong(ctx, u, ids, ordner)
	if err != nil {
		return false
	}
	var fehlt []dto.ID
	for _, id := range ids {
		if !ok[id] {
			fehlt = append(fehlt, id)
		}
	}
	l, err := m.Store.Items(ctx, fehlt, store.Load{Links: true})
	if err != nil || len(l) < len(fehlt) {
		return false
	}
	for _, i := range l {
		if ok, err := m.Store.Visible(ctx, u, i); err != nil || !ok {
			return false
		}
	}
	return true
}
