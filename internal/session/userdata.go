package session

import (
	"context"
	"fmt"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// supportsPlayed ist SupportsPlayedStatus: der Eintrag kann gesehen oder ungesehen sein.
func supportsPlayed(i *store.Item) bool {
	switch i.Kind {
	case dto.BaseItemKindAudio, dto.BaseItemKindAudioBook, dto.BaseItemKindBook, dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindBoxSet, dto.BaseItemKindFolder:
		return true
	case dto.BaseItemKindPlaylist:
		return i.Data.PlaylistMediaType == string(dto.MediaTypeVideo)
	}
	return i.IsVideo()
}

// supportsResume ist SupportsPositionTicksResume: eine Wiedergabe lässt sich an der alten Stelle fortsetzen.
func supportsResume(i *store.Item) bool {
	if i.IsVideo() {
		switch dto.V(i.ExtraType) {
		case dto.ExtraTypeSample, dto.ExtraTypeThemeVideo, dto.ExtraTypeTrailer:
			return false
		}
		return true
	}
	return i.Is(dto.BaseItemKindAudioBook, dto.BaseItemKindBook)
}

// updatePlayState wendet eine gemeldete Stelle auf den Stand an (UserDataManager.UpdatePlayState): Kaum Begonnenes zählt als nicht begonnen, fast
// Beendetes als gesehen. Das Ergebnis sagt, ob der Titel damit durch ist.
func updatePlayState(k *dto.ServerConfiguration, i *store.Item, d *store.UserData, pos int64) bool {
	fertig := false
	dauer := dto.V(i.RunTimeTicks)
	switch {
	case pos > 0 && dauer > 0 && !i.Is(dto.BaseItemKindAudioBook, dto.BaseItemKindBook):
		// Ganzzahlig, damit genau erreichte Grenzen wie im Original (decimal) zählen; pos ist beim Malnehmen immer kleiner als die Dauer.
		switch {
		case pos < dauer && pos*100 < int64(k.MinResumePct)*dauer:
			pos = 0
		case pos >= dauer-dto.TicksPerSecond, pos*100 > int64(k.MaxResumePct)*dauer:
			pos, d.Played, fertig = 0, true, true
		case dauer < int64(k.MinResumeDurationSeconds)*dto.TicksPerSecond: // zu kurz zum Fortsetzen
			pos, d.Played, fertig = 0, true, true
		}
	case pos > 0 && dauer > 0 && i.Kind == dto.BaseItemKindAudioBook:
		const minute = 60 * dto.TicksPerSecond
		switch {
		case pos < int64(k.MinAudiobookResume)*minute:
			pos = 0
		case pos >= dauer, dauer-pos < int64(k.MaxAudiobookResume)*minute:
			pos, d.Played, fertig = 0, true, true
		}
	case dauer <= 0: // Dauer unbekannt: gilt als gesehen
		pos, d.Played, fertig = 0, true, true
	}
	if !supportsPlayed(i) {
		pos, d.Played = 0, false
	}
	if !supportsResume(i) {
		pos = 0
	}
	d.PlaybackPositionTicks = pos
	return fertig
}

func setRating(d *store.UserData, r *float64) {
	d.Rating, d.Likes = r, nil
	if r != nil {
		d.Likes = dto.P(*r >= 6.5)
	}
}

// setLikes: „gefällt“ ist im Original eine Bewertung mit 10, „gefällt nicht“ eine mit 1.
func setLikes(d *store.UserData, l *bool) {
	switch {
	case l == nil:
		setRating(d, nil)
	case *l:
		setRating(d, dto.P(10.0))
	default:
		setRating(d, dto.P(1.0))
	}
}

// change liest den Stand, lässt f ihn ändern und speichert ihn, ohne dass eine andere Änderung dazwischenkommt. Meldet f falsch, bleibt alles, wie es ist.
func (m *Manager) change(ctx context.Context, user dto.ID, i *store.Item, why event.SaveReason, f func(d *store.UserData) bool) error {
	l := &m.userData[(user[15]^i.ID[15])%byte(len(m.userData))]
	l.Lock()
	d, err := m.Store.UserData(ctx, user, i)
	if err == nil && d == nil {
		err = fmt.Errorf("%w: kein Benutzer", ErrInvalid)
	}
	if err != nil || !f(d) {
		l.Unlock()
		return err
	}
	err = m.Store.SaveUserData(ctx, i, d)
	l.Unlock()
	if err == nil {
		m.Bus.Publish(event.UserDataSaved{User: user, Item: i, Data: d, Reason: why})
	}
	return err
}

// version ist GetProgressItem: Läuft eine andere Fassung des Titels, gilt der Stand für sie.
func (m *Manager) version(ctx context.Context, i *store.Item, mediaSourceID string) (*store.Item, error) {
	id, err := dto.ParseID(mediaSourceID)
	if err != nil || id == i.ID || !i.IsVideo() {
		return i, nil
	}
	l, err := m.Store.Versions(ctx, []*store.Item{i})
	for _, v := range l[i.ID] {
		if v.Item.ID == id && v.Item.IsVideo() {
			return v.Item, nil
		}
	}
	return i, err
}

// propagate überträgt gesehen/ungesehen auf die anderen Fassungen eines Titels (PropagatePlayedState).
func (m *Manager) propagate(ctx context.Context, user dto.ID, i *store.Item, played bool) error {
	if !i.IsVideo() {
		return nil
	}
	l, err := m.Store.Versions(ctx, []*store.Item{i})
	if err != nil {
		return err
	}
	for _, v := range l[i.ID] {
		if v.Item.ID == i.ID || !v.Item.IsVideo() {
			continue
		}
		if err := m.change(ctx, user, v.Item, event.SaveTogglePlayed, func(d *store.UserData) bool {
			if played {
				neu := !d.Played || d.PlaybackPositionTicks != 0
				d.Played, d.PlaybackPositionTicks = true, 0
				return neu
			}
			reset(d)
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

func reset(d *store.UserData) {
	d.Played, d.PlayCount, d.PlaybackPositionTicks, d.LastPlayedDate = false, 0, 0, dto.Time{}
}

func (m *Manager) started(ctx context.Context, u *store.User, i *store.Item) error {
	return m.change(ctx, u.ID, i, event.SavePlaybackStart, func(d *store.UserData) bool {
		d.PlayCount++
		// Ein schon gesehener Titel zählt erst als wieder angefangen, wenn eine Meldung über die Schwelle zum Fortsetzen kommt.
		if !d.Played || !supportsResume(i) {
			d.LastPlayedDate = dto.Now()
		}
		if supportsPlayed(i) && !supportsResume(i) {
			d.Played = true
		}
		return true
	})
}

func (m *Manager) progressed(ctx context.Context, u *store.User, i *store.Item, p *dto.PlaybackProgressInfo) error {
	gesehen := false
	if err := m.change(ctx, u.ID, i, event.SavePlaybackProgress, func(d *store.UserData) bool {
		neu := false
		if p.PositionTicks != nil {
			if updatePlayState(m.Config.Server(), i, d, *p.PositionTicks) || d.PlaybackPositionTicks > 0 {
				d.LastPlayedDate = dto.Now()
			}
			neu = true
		}
		spur := func(merken bool, gemeldet *int, ziel **int) {
			switch {
			case merken && gemeldet != nil && (*ziel == nil || **ziel != *gemeldet):
				*ziel, neu = gemeldet, true
			case !merken && *ziel != nil:
				*ziel, neu = nil, true
			}
		}
		spur(u.Config.RememberAudioSelections, p.AudioStreamIndex, &d.AudioStreamIndex)
		spur(u.Config.RememberSubtitleSelections, p.SubtitleStreamIndex, &d.SubtitleStreamIndex)
		gesehen = neu && d.Played
		return neu
	}); err != nil {
		return err
	}
	if gesehen {
		if err := m.propagate(ctx, u.ID, i, true); err != nil {
			return err
		}
	}
	if !u.Config.RememberAudioSelections && p.AudioStreamIndex != nil || !u.Config.RememberSubtitleSelections && p.SubtitleStreamIndex != nil {
		return m.Store.ClearStreamSelections(ctx, u.ID, i.ID)
	}
	return nil
}

func (m *Manager) finished(ctx context.Context, u *store.User, i *store.Item, pos *int64) (fertig bool, err error) {
	gesehen := false
	if err := m.change(ctx, u.ID, i, event.SavePlaybackFinished, func(d *store.UserData) bool {
		if pos != nil {
			if fertig = updatePlayState(m.Config.Server(), i, d, *pos); fertig || d.PlaybackPositionTicks > 0 {
				d.LastPlayedDate = dto.Now()
			}
		} else { // Der Client weiß die Stelle nicht: gilt als bis zum Ende gesehen
			d.PlayCount++
			d.Played, d.PlaybackPositionTicks, d.LastPlayedDate, fertig = supportsPlayed(i), 0, dto.Now(), true
		}
		gesehen = d.Played
		return true
	}); err != nil {
		return false, err
	}
	if gesehen {
		return fertig, m.propagate(ctx, u.ID, i, true)
	}
	return fertig, nil
}

// MarkPlayed markiert einen Eintrag als gesehen, bei Ordnern alles darin. Mit date zählt es als weitere Wiedergabe.
func (m *Manager) MarkPlayed(ctx context.Context, u *store.User, i *store.Item, date *dto.Time) error {
	return m.mark(ctx, u, i, 0, true, func(d *store.UserData) bool {
		if date != nil {
			d.PlayCount++
		}
		d.PlayCount = max(d.PlayCount, 1)
		d.PlaybackPositionTicks, d.Played = 0, true
		if date != nil {
			d.LastPlayedDate = *date
		} else if d.LastPlayedDate.IsZero() {
			d.LastPlayedDate = dto.Now()
		}
		return true
	})
}

// MarkUnplayed vergisst, dass ein Eintrag gesehen wurde, bei Ordnern alles darin.
func (m *Manager) MarkUnplayed(ctx context.Context, u *store.User, i *store.Item) error {
	return m.mark(ctx, u, i, 0, false, func(d *store.UserData) bool { reset(d); return true })
}

func (m *Manager) mark(ctx context.Context, u *store.User, i *store.Item, tiefe int, played bool, f func(*store.UserData) bool) error {
	if !i.IsFolder {
		if err := m.change(ctx, u.ID, i, event.SaveTogglePlayed, f); err != nil {
			return err
		}
		return m.propagate(ctx, u.ID, i, played)
	}
	if i.Kind == dto.BaseItemKindBoxSet && len(i.Links) > 0 {
		if tiefe > 3 { // Sammlungen könnten einander enthalten
			return nil
		}
		ids := make([]dto.ID, len(i.Links))
		for n, l := range i.Links {
			ids[n] = l.ItemID
		}
		l, err := m.Store.Items(ctx, ids, store.Load{Links: true})
		if err != nil {
			return err
		}
		for _, k := range l {
			ok, err := m.Store.Visible(ctx, u, k)
			if err == nil && ok {
				err = m.mark(ctx, u, k, tiefe+1, played, f)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	q := store.NewQuery(u)
	q.IsFolder = dto.P(false)
	if played && !u.Config.DisplayMissingEpisodes {
		q.IsVirtual = dto.P(false)
	}
	if err := m.within(ctx, q, i, u); err != nil {
		return err
	}
	l, _, err := m.Store.Find(ctx, q, store.Load{Providers: true})
	if err != nil {
		return err
	}
	for _, k := range l {
		if played && k.IsVirtualItem && k.Kind == dto.BaseItemKindEpisode && k.PremiereDate.After(time.Now()) {
			continue // noch nicht ausgestrahlt
		}
		if k.IsFolder {
			continue
		}
		if err := m.mark(ctx, u, k, tiefe, played, f); err != nil {
			return err
		}
	}
	return nil
}

// SetFavorite setzt oder löscht den Favoriten.
func (m *Manager) SetFavorite(ctx context.Context, u *store.User, i *store.Item, favorit bool) error {
	return m.change(ctx, u.ID, i, event.SaveUpdateRating, func(d *store.UserData) bool { d.IsFavorite = favorit; return true })
}

// SetLikes bewertet einen Eintrag; nil nimmt die Bewertung zurück.
func (m *Manager) SetLikes(ctx context.Context, u *store.User, i *store.Item, likes *bool) error {
	return m.change(ctx, u.ID, i, event.SaveUpdateRating, func(d *store.UserData) bool { setLikes(d, likes); return true })
}

// SaveUserData übernimmt die gesetzten Felder.
func (m *Manager) SaveUserData(ctx context.Context, u *store.User, i *store.Item, n dto.UpdateUserItemDataDto) error {
	return m.change(ctx, u.ID, i, event.SaveUserData, func(d *store.UserData) bool {
		if n.PlaybackPositionTicks != nil {
			d.PlaybackPositionTicks = *n.PlaybackPositionTicks
		}
		if n.PlayCount != nil {
			d.PlayCount = *n.PlayCount
		}
		if n.IsFavorite != nil {
			d.IsFavorite = *n.IsFavorite
		}
		if n.Likes != nil {
			setLikes(d, n.Likes)
		}
		if n.Played != nil {
			d.Played = *n.Played
		}
		if n.LastPlayedDate != nil {
			d.LastPlayedDate = *n.LastPlayedDate
		}
		if n.Rating != nil {
			setRating(d, n.Rating)
		}
		return true
	})
}
