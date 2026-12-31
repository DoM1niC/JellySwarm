package session

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	maxBatch       = 2000 // so viele Änderungen warten höchstens auf das Ende des Zeitfensters
	userDataWindow = 500 * time.Millisecond
)

// subscribe verbindet den Manager mit dem Bus. Alles hier läuft beim Absender und reiht nur ein. Einträge werden dabei kopiert, denn der Absender
// arbeitet mit seinen weiter.
func (m *Manager) subscribe() {
	event.On(m.Bus, m.logSession)
	event.On(m.Bus, m.logPlayback)
	event.On(m.Bus, m.logLogin)
	event.On(m.Bus, m.logUser)
	event.On(m.Bus, m.logTask)
	event.On(m.Bus, m.logSubtitle)
	event.On(m.Bus, m.library.add)
	event.On(m.Bus, m.changes.add)
	event.On(m.Bus, func(e event.RefreshProgress) {
		if e.Item == nil {
			return
		}
		i := *e.Item
		e.Item = &i
		m.later(func(ctx context.Context) { m.refresh.send(ctx, e) })
	})
	event.On(m.Bus, m.userChanged)
	event.On(m.Bus, func(e event.LiveTV) { m.later(func(ctx context.Context) { m.recordingChanged(ctx, e) }) })
	event.On(m.Bus, func(e event.TaskDone) {
		m.SendToAdmins(m.ctx, dto.SessionMessageTypeScheduledTaskEnded, e.Result)
		m.feeds[feedTasks].ring()
	})
}

// recordingChanged meldet geplante und abgesagte Aufnahmen allen, die Live-TV sehen dürfen (RecordingNotifier).
func (m *Manager) recordingChanged(ctx context.Context, e event.LiveTV) {
	l, err := m.Store.Users(ctx)
	if err != nil {
		m.Log.Warn("Änderung an den Aufnahmen nicht gemeldet", "fehler", err)
		return
	}
	var ids []dto.ID
	for _, u := range l {
		if u.Policy.EnableLiveTvAccess {
			ids = append(ids, u.ID)
		}
	}
	m.SendToUsers(ctx, ids, dto.SessionMessageType(e.Kind), dto.TimerEventInfo{Id: e.Timer, ProgramId: e.Program})
}

func (m *Manager) userChanged(e event.UserChanged) {
	u := e.User
	switch {
	case e.Deleted:
		m.SendToUsers(m.ctx, []dto.ID{u.ID}, dto.SessionMessageTypeUserDeleted, u.ID.String())
		m.endWhere(func(s *sess) bool { return s.user == u.ID })
		m.mu.Lock()
		delete(m.admins, u.ID)
		delete(m.touched, u.ID)
		m.mu.Unlock()
		return
	case u.Policy.IsDisabled:
		m.endWhere(func(s *sess) bool { return s.user == u.ID })
	}
	if e.Created || e.Password || e.Lockout {
		return
	}
	m.mu.Lock()
	if _, da := m.admins[u.ID]; da {
		m.admins[u.ID] = u.Policy.IsAdministrator
	}
	m.mu.Unlock()
	m.sendWhere(dto.SessionMessageTypeUserUpdated, func() any { return m.userDto(u) }, func(s *sess) bool { return s.contains(u.ID) })
	if !u.Policy.EnableAllDevices {
		m.later(func(ctx context.Context) { m.checkDevices(ctx, u) })
	}
}

// userDto ist GetUserDto.
func (m *Manager) userDto(u *store.User) *dto.UserDto {
	if m.UserDto != nil {
		return m.UserDto(u)
	}
	k, p := u.Config, u.Policy
	apps := m.Config.Server().CastReceiverApplications
	if len(apps) > 0 && !slices.ContainsFunc(apps, func(a dto.CastReceiverApplication) bool { return a.Id == k.CastReceiverId }) {
		k.CastReceiverId = apps[0].Id
	}
	d := &dto.UserDto{Name: u.Name, DisplayName: u.DisplayName, Id: u.ID, ServerId: m.ServerID, EnableAutoLogin: &u.EnableAutoLogin, LastLoginDate: u.LastLoginDate.Ptr(), LastActivityDate: u.LastActivityDate.Ptr(), Configuration: &k, Policy: &p}
	if u.ImagePath != "" {
		d.PrimaryImageTag = images.CacheTag(u.ImagePath, u.ImageModified)
	}
	return d
}

// libraryNotifier sammelt Änderungen der Bibliothek und meldet sie gebündelt (LibraryChangedNotifier). Das Zeitfenster beginnt mit der ersten Änderung
// und wird nie verlängert, sonst bliebe es während eines ganzen Scans offen.
type libraryNotifier struct {
	m                       *Manager
	mu                      sync.Mutex
	t                       *time.Timer
	added, updated, removed map[dto.ID]*store.Item
}

// reported: Ordner und echte Dateien aus Bibliotheken, keine Genres, Personen usw.
func reported(i *store.Item) bool {
	switch i.Kind {
	case dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindStudio, dto.BaseItemKindPerson, dto.BaseItemKindYear, dto.BaseItemKindChannel,
		dto.BaseItemKindTvChannel, dto.BaseItemKindLiveTvChannel, dto.BaseItemKindProgram, dto.BaseItemKindTvProgram, dto.BaseItemKindLiveTvProgram:
		return false
	}
	return i.ChannelID.IsEmpty() && (i.IsFolder || i.Path != "" || i.Kind == dto.BaseItemKindMusicArtist)
}

func (n *libraryNotifier) add(e event.ItemsChanged) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.m == nil {
		return
	}
	if n.added == nil {
		n.added, n.updated, n.removed = map[dto.ID]*store.Item{}, map[dto.ID]*store.Item{}, map[dto.ID]*store.Item{}
	}
	for _, x := range []struct {
		l []*store.Item
		m map[dto.ID]*store.Item
	}{{e.Added, n.added}, {e.Updated, n.updated}, {e.Removed, n.removed}} {
		for _, i := range x.l {
			if reported(i) {
				c := *i
				x.m[i.ID] = &c
			}
		}
	}
	zahl := len(n.added) + len(n.updated) + len(n.removed)
	if zahl == 0 {
		return
	}
	if n.t == nil {
		n.t = time.AfterFunc(time.Duration(n.m.Config.Server().LibraryUpdateDuration)*time.Second, n.flush)
	}
	if zahl >= maxBatch {
		n.t.Reset(0)
	}
}

func (n *libraryNotifier) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.t != nil {
		n.t.Stop()
	}
	n.m, n.added, n.updated, n.removed = nil, nil, nil, nil
}

func (n *libraryNotifier) flush() {
	n.mu.Lock()
	m, added, updated, removed := n.m, n.added, n.updated, n.removed
	n.t, n.added, n.updated, n.removed = nil, nil, nil, nil
	n.mu.Unlock()
	if m == nil || len(added)+len(updated)+len(removed) == 0 {
		return
	}
	defer rescue.Log(m.Log, "Meldung über Bibliotheksänderungen")
	for id := range added {
		delete(updated, id)
	}
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	defer cancel()
	if err := m.libraryChanged(ctx, added, updated, removed); err != nil {
		m.Log.Error("Bibliotheksänderungen nicht gemeldet", "fehler", err)
	}
}

// online sind die Benutzer mit offener Verbindung.
func (m *Manager) online() (l []dto.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if len(s.socks) > 0 && !s.user.IsEmpty() && !slices.Contains(l, s.user) {
			l = append(l, s.user)
		}
	}
	return l
}

func keys(m map[dto.ID]*store.Item) []dto.ID {
	l := make([]dto.ID, 0, len(m))
	for id := range m {
		l = append(l, id)
	}
	return l
}

// parents lädt die Ordner, in denen die Einträge liegen oder lagen.
func (m *Manager) parents(ctx context.Context, items map[dto.ID]*store.Item) (map[dto.ID]*store.Item, error) {
	var ids []dto.ID
	for _, i := range items {
		if !i.ParentID.IsEmpty() && !slices.Contains(ids, i.ParentID) {
			ids = append(ids, i.ParentID)
		}
	}
	l, err := m.Store.Items(ctx, ids, store.Load{})
	r := map[dto.ID]*store.Item{}
	for _, i := range l {
		if i.IsFolder {
			r[i.ID] = i
		}
	}
	return r, err
}

func (m *Manager) libraryChanged(ctx context.Context, added, updated, removed map[dto.ID]*store.Item) error {
	online := m.online()
	if len(online) == 0 {
		return nil
	}
	nach, err := m.parents(ctx, added)
	if err != nil {
		return err
	}
	aus, err := m.parents(ctx, removed)
	if err != nil {
		return err
	}
	for _, wer := range online {
		u, err := m.Store.User(ctx, wer)
		if err != nil {
			return err
		}
		if u == nil {
			continue
		}
		bib, err := m.libraries(ctx, u)
		if err != nil {
			return err
		}
		sichtbar := func(l map[dto.ID]*store.Item) dto.List[string] {
			r, e := m.visible(ctx, u, l, bib)
			if e != nil {
				err = e
			}
			return r
		}
		info := dto.LibraryUpdateInfo{ItemsAdded: sichtbar(added), ItemsUpdated: sichtbar(updated), FoldersAddedTo: sichtbar(nach), FoldersRemovedFrom: sichtbar(aus)}
		if err != nil {
			return err
		}
		for id := range removed {
			info.ItemsRemoved = append(info.ItemsRemoved, id.String())
		}
		slices.Sort(info.ItemsRemoved)
		if slices.ContainsFunc(append(values(nach), values(aus)...), func(i *store.Item) bool { return i.Kind != dto.BaseItemKindAggregateFolder }) {
			for _, b := range bib {
				info.CollectionFolders = append(info.CollectionFolders, b.ID.String())
			}
		}
		if len(info.ItemsAdded)+len(info.ItemsUpdated)+len(info.ItemsRemoved)+len(info.FoldersAddedTo)+len(info.FoldersRemovedFrom)+len(info.CollectionFolders) > 0 {
			m.SendToUsers(ctx, []dto.ID{wer}, dto.SessionMessageTypeLibraryChanged, info)
		}
	}
	return nil
}

func values(m map[dto.ID]*store.Item) []*store.Item {
	l := make([]*store.Item, 0, len(m))
	for _, i := range m {
		l = append(l, i)
	}
	return l
}

// visible sind die IDs der Einträge, die u sehen darf; bib sind seine Bibliotheken.
func (m *Manager) visible(ctx context.Context, u *store.User, items map[dto.ID]*store.Item, bib []*store.Item) (dto.List[string], error) {
	r := dto.List[string]{}
	var fragen []dto.ID
	for id, i := range items {
		switch {
		case i.Kind == dto.BaseItemKindCollectionFolder && !u.LibraryAllowed(id):
		case i.Is(dto.BaseItemKindPlaylist, dto.BaseItemKindBoxSet) && len(items) < 100, i.Kind == dto.BaseItemKindUserView:
			ok, err := m.Store.Visible(ctx, u, i)
			if err != nil {
				return nil, err
			}
			if ok {
				r = append(r, id.String())
			}
		case u.Restricted() && !i.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindUserRootFolder):
			fragen = append(fragen, id)
		default:
			r = append(r, id.String())
		}
	}
	if len(fragen) > 0 {
		ordner := []dto.ID{dto.NewID()} // ohne Bibliothek ist nichts sichtbar
		for _, b := range bib {
			ordner = append(ordner, b.Data.PhysicalFolderIds...)
		}
		ok, err := m.Store.VisibleAmong(ctx, u, fragen, ordner)
		if err != nil {
			return nil, err
		}
		for id := range ok {
			r = append(r, id.String())
		}
	}
	slices.Sort(r)
	return r, nil
}

// userDataNotifier meldet geänderte Nutzerdaten gebündelt an alle Geräte des Benutzers (UserDataChangeNotifier).
type userDataNotifier struct {
	m    *Manager
	mu   sync.Mutex
	t    *time.Timer
	l    map[dto.ID]map[dto.ID]*store.Item // Benutzer → geänderte Einträge
	zahl int
}

func (n *userDataNotifier) add(e event.UserDataSaved) {
	if e.Reason == event.SavePlaybackProgress || e.Item == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.m == nil {
		return
	}
	if n.l == nil {
		n.l = map[dto.ID]map[dto.ID]*store.Item{}
	}
	k := n.l[e.User]
	if k == nil {
		k = map[dto.ID]*store.Item{}
		n.l[e.User] = k
	}
	if k[e.Item.ID] == nil {
		n.zahl++
	}
	k[e.Item.ID] = e.Item
	if n.t == nil {
		n.t = time.AfterFunc(userDataWindow, n.flush)
	}
	if n.zahl >= maxBatch {
		n.t.Reset(0)
	}
}

func (n *userDataNotifier) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.t != nil {
		n.t.Stop()
	}
	n.m, n.l = nil, nil
}

func (n *userDataNotifier) flush() {
	n.mu.Lock()
	m, l := n.m, n.l
	n.t, n.l, n.zahl = nil, nil, 0
	n.mu.Unlock()
	if m == nil {
		return
	}
	defer rescue.Log(m.Log, "Meldung über Nutzerdaten")
	for user, items := range l {
		m.sendWhere(dto.SessionMessageTypeUserDataChanged, func() any {
			ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
			defer cancel()
			d, err := m.userDataInfo(ctx, user, items)
			if err != nil {
				m.Log.Error("Nutzerdaten nicht gemeldet", "fehler", err)
				return nil
			}
			return d
		}, func(s *sess) bool { return s.contains(user) })
	}
}

// userDataInfo enthält neben den geänderten Einträgen auch, worin sie liegen, für die Zahl der ungesehenen Titel.
func (m *Manager) userDataInfo(ctx context.Context, user dto.ID, items map[dto.ID]*store.Item) (any, error) {
	u, err := m.Store.User(ctx, user)
	if err != nil || u == nil {
		return nil, err
	}
	var eltern []dto.ID
	for _, i := range items {
		p := i.OwnerID
		if p.IsEmpty() {
			p = i.ParentID
		}
		if !p.IsEmpty() && items[p] == nil && !slices.Contains(eltern, p) {
			eltern = append(eltern, p)
		}
	}
	l, err := m.Store.Items(ctx, eltern, store.Load{Providers: true, Links: true})
	if err != nil {
		return nil, err
	}
	r := dto.UserDataChangeInfo{UserId: user}
	for _, i := range append(values(items), l...) {
		d, err := m.userDataDto(ctx, i, u)
		if err != nil {
			return nil, err
		}
		if d != nil {
			d.ItemId = i.ID
			r.UserDataList = append(r.UserDataList, *d)
		}
	}
	return r, nil
}

func (m *Manager) userDataDto(ctx context.Context, i *store.Item, u *store.User) (*dto.UserItemDataDto, error) {
	if m.UserDataDto != nil {
		return m.UserDataDto(ctx, i, u)
	}
	d, err := m.Store.UserData(ctx, u.ID, i)
	if err != nil || d == nil {
		return nil, err
	}
	return &dto.UserItemDataDto{ItemId: i.ID, Key: d.Key, Rating: d.Rating, PlaybackPositionTicks: d.PlaybackPositionTicks, PlayCount: d.PlayCount, IsFavorite: d.IsFavorite,
		Likes: d.Likes, LastPlayedDate: d.LastPlayedDate.Ptr(), Played: d.Played}, nil
}

// refreshNotifier zeigt Administratoren, wie weit das Einlesen einer Bibliothek ist. Nur worker benutzt ihn.
type refreshNotifier struct {
	m       *Manager
	stand   map[dto.ID]float64 // laufende Ordner
	zuletzt map[dto.ID]time.Time
}

func (n *refreshNotifier) send(ctx context.Context, e event.RefreshProgress) {
	i := e.Item
	if i == nil {
		return
	}
	bibliothek := i.Kind == dto.BaseItemKindCollectionFolder
	if !bibliothek && (!i.IsFolder || i.Data.IsRoot || i.TopParentID != i.ID || i.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindUserView, dto.BaseItemKindChannel)) {
		return
	}
	if n.stand == nil {
		n.stand, n.zuletzt = map[dto.ID]float64{}, map[dto.ID]time.Time{}
	}
	p := e.Percent
	if fertig := p < 0; fertig {
		p = 100
		delete(n.stand, i.ID)
		delete(n.zuletzt, i.ID)
	} else {
		if p > 0 && p < 100 && time.Since(n.zuletzt[i.ID]) < time.Second {
			return
		}
		n.stand[i.ID], n.zuletzt[i.ID] = p, time.Now()
	}
	melde := func(id dto.ID, p float64) {
		n.m.SendToAdmins(ctx, dto.SessionMessageTypeRefreshProgress, map[string]string{"ItemId": id.String(), "Progress": strconv.FormatFloat(p, 'f', -1, 64)})
	}
	melde(i.ID, p)
	if bibliothek {
		return
	}
	ids, err := n.m.Store.NewTree(nil).LibrariesOf(ctx, i)
	if err != nil {
		n.m.Log.Warn("Bibliotheken des Ordners nicht gefunden", "fehler", err)
		return
	}
	l, err := n.m.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return
	}
	for _, b := range l { // Mittel über die Ordner der Bibliothek, die gerade eingelesen werden
		summe, zahl := 0.0, 0.0
		for _, f := range b.Data.PhysicalFolderIds {
			if s, da := n.stand[f]; da {
				summe, zahl = summe+s, zahl+1
			}
		}
		melde(b.ID, summe/max(1, zahl))
	}
}
