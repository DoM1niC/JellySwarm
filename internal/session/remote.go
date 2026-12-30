package session

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// maxPlayItems begrenzt die Titel eines Play-Befehls (ganze Bibliotheken).
const maxPlayItems = 10000

// control prüft, ob die Sitzung by die Sitzung id steuern darf (AssertCanControl), und liefert die Benutzer beider. by leer = der Server selbst.
// Immer erlaubt sind API-Schlüssel, Sitzungen ohne Benutzer und Sitzungen, zu denen der Benutzer gehört.
func (m *Manager) control(ctx context.Context, by, id string) (steuernder, ziel dto.ID, err error) {
	m.mu.Lock()
	s, b := m.byID[id], m.byID[by]
	if s == nil || by != "" && b == nil {
		m.mu.Unlock()
		return steuernder, ziel, ErrNotFound
	}
	ziel = s.user
	frei := b == nil || b.user.IsEmpty() || s.user.IsEmpty() || s.contains(b.user)
	if b != nil {
		steuernder = b.user
	}
	m.mu.Unlock()
	if frei {
		return steuernder, ziel, nil
	}
	u, err := m.Store.User(ctx, steuernder)
	if err != nil {
		return steuernder, ziel, err
	}
	if u == nil || !u.Policy.EnableRemoteControlOfOtherUsers {
		return steuernder, ziel, ErrForbidden
	}
	return steuernder, ziel, nil
}

// SendGeneralCommand schickt einen Befehl an eine andere Sitzung; by ist die Sitzung des Absenders.
func (m *Manager) SendGeneralCommand(ctx context.Context, by, id string, c dto.GeneralCommand) error {
	if _, _, err := m.control(ctx, by, id); err != nil {
		return err
	}
	if c.Arguments == nil {
		c.Arguments = map[string]string{}
	}
	return m.Send(ctx, id, dto.SessionMessageTypeGeneralCommand, c)
}

// SendMessage zeigt in einer anderen Sitzung eine Nachricht an.
func (m *Manager) SendMessage(ctx context.Context, by, id string, c dto.MessageCommand) error {
	a := map[string]string{"Header": c.Header, "Text": c.Text}
	if c.TimeoutMs != nil {
		a["TimeoutMs"] = strconv.FormatInt(*c.TimeoutMs, 10)
	}
	return m.SendGeneralCommand(ctx, by, id, dto.GeneralCommand{Name: dto.GeneralCommandTypeDisplayMessage, Arguments: a})
}

// SendBrowse öffnet in einer anderen Sitzung einen Eintrag.
func (m *Manager) SendBrowse(ctx context.Context, by, id string, art dto.BaseItemKind, item, name string) error {
	return m.SendGeneralCommand(ctx, by, id, dto.GeneralCommand{Name: dto.GeneralCommandTypeDisplayContent,
		Arguments: map[string]string{"ItemId": item, "ItemName": name, "ItemType": string(art)}})
}

// SendPlaystate steuert die Wiedergabe einer anderen Sitzung.
func (m *Manager) SendPlaystate(ctx context.Context, by, id string, c dto.PlaystateRequest) error {
	wer, _, err := m.control(ctx, by, id)
	if err != nil {
		return err
	}
	if !wer.IsEmpty() {
		c.ControllingUserId = wer.String()
	}
	return m.Send(ctx, id, dto.SessionMessageTypePlaystate, c)
}

// SendPlay lässt eine andere Sitzung Titel abspielen. Ordner, Genres, Künstler usw. werden in ihre Titel aufgelöst, eine einzelne Folge um die folgenden ergänzt.
func (m *Manager) SendPlay(ctx context.Context, by, id string, c dto.PlayRequest) error {
	wer, ziel, err := m.control(ctx, by, id)
	if err != nil {
		return err
	}
	var u *store.User
	if !ziel.IsEmpty() {
		if u, err = m.Store.User(ctx, ziel); err != nil {
			return err
		}
	}
	var ids []dto.ID
	var einzeln *store.Item
	for _, x := range c.ItemIds {
		i, err := m.Store.Item(ctx, x)
		if err != nil {
			return err
		}
		if i == nil {
			m.Log.Warn("Unbekannter Eintrag im Play-Befehl", "id", x)
			continue
		}
		einzeln = i
		var l []dto.ID
		if c.PlayCommand == dto.PlayCommandPlayInstantMix {
			l, err = m.mix(ctx, i, u)
		} else {
			l, err = m.leaves(ctx, i, u)
		}
		if err != nil {
			return err
		}
		if ids = append(ids, l...); len(ids) >= maxPlayItems {
			ids = ids[:maxPlayItems]
			break
		}
	}
	switch c.PlayCommand {
	case dto.PlayCommandPlayShuffle:
		rand.Shuffle(len(ids), func(a, b int) { ids[a], ids[b] = ids[b], ids[a] })
		c.PlayCommand = dto.PlayCommandPlayNow
	case dto.PlayCommandPlayInstantMix:
		c.PlayCommand = dto.PlayCommandPlayNow
	}
	if u != nil && len(ids) > 0 && !u.Policy.EnableMediaPlayback {
		return fmt.Errorf("%w: Benutzer darf nichts abspielen", ErrInvalid)
	}
	if u != nil && len(ids) == 1 && u.Config.EnableNextEpisodeAutoPlay {
		if einzeln == nil || einzeln.ID != ids[0] {
			if einzeln, err = m.Store.Item(ctx, ids[0]); err != nil {
				return err
			}
		}
		if einzeln != nil && einzeln.Kind == dto.BaseItemKindEpisode {
			if ids, err = m.following(ctx, u, einzeln); err != nil {
				return err
			}
		}
	}
	c.ItemIds = append([]dto.ID{}, ids...)
	if !wer.IsEmpty() {
		c.ControllingUserId = wer
	}
	return m.Send(ctx, id, dto.SessionMessageTypePlay, c)
}

func (m *Manager) mix(ctx context.Context, i *store.Item, u *store.User) (ids []dto.ID, err error) {
	if m.InstantMix == nil {
		return m.leaves(ctx, i, u)
	}
	l, err := m.InstantMix(ctx, i, u)
	for _, x := range l {
		ids = append(ids, x.ID)
	}
	return ids, err
}

// following sind eine Folge und alle nach ihr.
func (m *Manager) following(ctx context.Context, u *store.User, e *store.Item) ([]dto.ID, error) {
	nur := []dto.ID{e.ID}
	serie, err := m.Store.Item(ctx, e.SeriesID)
	if err != nil || serie == nil {
		return nur, err
	}
	l, err := m.Store.SeriesEpisodes(ctx, u, serie, m.Config.Server().DisplaySpecialsWithinSeasons, u.Config.DisplayMissingEpisodes)
	if err != nil {
		return nil, err
	}
	ab := slices.IndexFunc(l, func(i *store.Item) bool { return i.ID == e.ID && !i.IsVirtualItem })
	if ab < 0 {
		return nur, nil
	}
	var ids []dto.ID
	for _, i := range l[ab:] {
		if !i.IsVirtualItem {
			ids = append(ids, i.ID)
		}
	}
	return ids, nil
}

// leaves ist TranslateItemForPlayback: der Eintrag selbst oder, bei allem, was andere enthält, die abspielbaren Titel darin.
func (m *Manager) leaves(ctx context.Context, i *store.Item, u *store.User) ([]dto.ID, error) {
	f := store.NewQuery(u)
	f.IsFolder, f.IsVirtual = dto.P(false), dto.P(false)
	f.OrderBy = []store.Order{{By: dto.ItemSortBySortName}}
	f.Limit, f.HasLimit = maxPlayItems, true
	id := []dto.ID{i.ID}
	musik := []store.Kind{dto.BaseItemKindMusicVideo, dto.BaseItemKindAudio, dto.BaseItemKindMusicAlbum}
	switch i.Kind {
	case dto.BaseItemKindGenre:
		f.GenreIDs, f.ExcludeTypes = id, append(musik, dto.BaseItemKindMusicArtist)
	case dto.BaseItemKindMusicGenre:
		f.GenreIDs, f.IncludeTypes = id, musik // Künstler zählen selbst nicht als Titel
	case dto.BaseItemKindMusicArtist:
		f.ArtistIDs, f.IncludeTypes = id, musik
	case dto.BaseItemKindStudio:
		f.StudioIDs = id
	case dto.BaseItemKindPerson:
		f.PersonIDs = id
	case dto.BaseItemKindYear:
		n, err := strconv.Atoi(i.Name)
		if err != nil {
			return nil, nil
		}
		f.Years = []int{n}
	default:
		if !i.IsFolder {
			return id, nil
		}
		if err := m.within(ctx, f, i, u); err != nil {
			return nil, err
		}
		ids, _, err := m.Store.QueryIDs(ctx, f)
		return ids, err
	}
	f.ExcludeTypes = append(f.ExcludeTypes, dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindMusicArtist, dto.BaseItemKindStudio, dto.BaseItemKindPerson, dto.BaseItemKindYear)
	if err := m.everywhere(ctx, f, u); err != nil {
		return nil, err
	}
	ids, _, err := m.Store.QueryIDs(ctx, f)
	return ids, err
}

// within schränkt eine Abfrage auf den Inhalt eines Ordners ein, auch mittelbar (Folder.QueryRecursive).
func (m *Manager) within(ctx context.Context, f *store.Query, i *store.Item, u *store.User) error {
	switch i.Kind {
	case dto.BaseItemKindUserRootFolder, dto.BaseItemKindAggregateFolder:
		return m.everywhere(ctx, f, u)
	case dto.BaseItemKindUserView:
		if id := i.Data.DisplayParentId; !id.IsEmpty() || !i.ParentID.IsEmpty() {
			if id.IsEmpty() {
				id = i.ParentID
			}
			p, err := m.Store.Item(ctx, id)
			if err != nil {
				return err
			}
			if p != nil && p.Kind != dto.BaseItemKindUserView {
				return m.within(ctx, f, p, u)
			}
		}
	case dto.BaseItemKindCollectionFolder:
		if len(i.Data.PhysicalFolderIds) > 0 {
			f.TopParentIDs = i.Data.PhysicalFolderIds
			return nil
		}
	case dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist:
		if len(i.Links) > 0 {
			f.DescendantOf = i.ID
			return nil
		}
	}
	f.AncestorIDs = []dto.ID{i.ID}
	return nil
}

// libraries sind die Bibliotheken, die u sehen darf.
func (m *Manager) libraries(ctx context.Context, u *store.User) ([]*store.Item, error) {
	f := store.NewQuery(nil)
	f.IncludeTypes = []store.Kind{dto.BaseItemKindCollectionFolder}
	l, _, err := m.Store.Find(ctx, f, store.Load{})
	return slices.DeleteFunc(l, func(i *store.Item) bool { return u != nil && !u.LibraryAllowed(i.ID) }), err
}

// everywhere schränkt eine Abfrage auf die Bibliotheken ein, die u sehen darf (AddUserToQuery).
func (m *Manager) everywhere(ctx context.Context, f *store.Query, u *store.User) error {
	if u == nil {
		return nil
	}
	l, err := m.libraries(ctx, u)
	if err != nil {
		return err
	}
	for _, i := range l {
		f.TopParentIDs = append(f.TopParentIDs, i.Data.PhysicalFolderIds...)
	}
	if len(f.TopParentIDs) == 0 {
		f.TopParentIDs = []dto.ID{dto.NewID()} // keine Bibliothek heißt nichts, nicht alles
	}
	return nil
}

// AddUser ergänzt eine Sitzung um einen weiteren Benutzer, dessen Wiedergabestand dann mitgeführt wird. Andere als sich selbst fügen nur Administratoren hinzu.
func (m *Manager) AddUser(ctx context.Context, by, id string, user dto.ID) error {
	wer, ziel, err := m.control(ctx, by, id)
	if err != nil {
		return err
	}
	if !wer.IsEmpty() && wer != user {
		u, err := m.Store.User(ctx, wer)
		if err != nil {
			return err
		}
		if u == nil || !u.Policy.IsAdministrator {
			return ErrForbidden
		}
	}
	if ziel == user {
		return fmt.Errorf("%w: Benutzer gehört die Sitzung schon", ErrInvalid)
	}
	u, err := m.Store.User(ctx, user)
	if err != nil {
		return err
	}
	if u == nil {
		return fmt.Errorf("%w: Benutzer gibt es nicht", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return ErrNotFound
	}
	if !s.contains(user) {
		s.extra = append(slices.Clip(s.extra), dto.SessionUserInfo{UserId: user, UserName: u.Label()})
		m.admins[user] = u.Policy.IsAdministrator
	}
	return nil
}

// RemoveUser nimmt einen weiteren Benutzer wieder aus einer Sitzung.
func (m *Manager) RemoveUser(ctx context.Context, by, id string, user dto.ID) error {
	_, ziel, err := m.control(ctx, by, id)
	if err != nil {
		return err
	}
	if ziel == user {
		return fmt.Errorf("%w: Benutzer gehört die Sitzung", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.byID[id]; s != nil {
		s.extra = slices.DeleteFunc(slices.Clone(s.extra), func(x dto.SessionUserInfo) bool { return x.UserId == user })
	}
	return nil
}

// ReportCapabilities vermerkt, was ein Gerät kann. c danach nicht mehr verändern.
func (m *Manager) ReportCapabilities(ctx context.Context, by, id string, c *dto.ClientCapabilitiesDto) error {
	if _, _, err := m.control(ctx, by, id); err != nil {
		return err
	}
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	s.caps = c
	if _, da := m.caps[s.deviceID]; !da && len(m.caps) >= maxCaps {
		for k := range m.caps { // irgendeines
			delete(m.caps, k)
			break
		}
	}
	m.caps[s.deviceID] = c
	m.mu.Unlock()
	m.notify(feedSessions, true)
	return nil
}

// ReportViewing vermerkt, welchen Eintrag eine Sitzung gerade zeigt.
func (m *Manager) ReportViewing(ctx context.Context, by, id string, item dto.ID) error {
	_, ziel, err := m.control(ctx, by, id)
	if err != nil {
		return err
	}
	i, err := m.visibleItem(ctx, ziel, item)
	if err != nil {
		return err
	}
	if i == nil {
		return ErrNotFound
	}
	d := m.describe(ctx, i, nil)
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.byID[id]; s != nil {
		s.nowViewing = d
	}
	return nil
}
