package store

import (
	"context"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// LibraryAllowed meldet, ob u die Bibliothek (CollectionFolder) sehen darf.
func (u *User) LibraryAllowed(id dto.ID) bool {
	if l := u.Policy.BlockedMediaFolders; len(l) > 0 {
		return !slices.Contains(l, id)
	}
	return u.Policy.EnableAllFolders || slices.Contains(u.Policy.EnabledFolders, id)
}

// PlaylistAccess meldet, ob u eine Wiedergabeliste sehen und ob er sie ändern darf.
func (i *Item) PlaylistAccess(user dto.ID) (sehen, aendern bool) {
	if i.Data.OwnerUserId == user && !user.IsEmpty() {
		return true, true
	}
	for _, s := range i.Data.Shares {
		if s.UserId == user {
			return true, s.CanEdit
		}
	}
	return i.Data.OpenAccess, false
}

// Visible ist IsVisibleStandalone: Jugendschutz, Schlagworte und freigegebene Bibliotheken für einen einzelnen Eintrag.
func (s *Store) Visible(ctx context.Context, u *User, i *Item) (bool, error) {
	if i.Kind == dto.BaseItemKindPlaylist && !i.Data.OwnerUserId.IsEmpty() {
		if ok, _ := i.PlaylistAccess(u.ID); !ok {
			return false, nil
		}
	}
	if i.Kind == dto.BaseItemKindUserView && !i.Data.UserId.IsEmpty() && i.Data.UserId != u.ID {
		return false, nil
	}
	// Sender, Sendungen und ihr Ordner gehören zum Recht auf Live-TV. Das Original gibt sie nach ihrer Kennung jedem heraus.
	if !u.Policy.EnableLiveTvAccess && (i.Is(dto.BaseItemKindLiveTvChannel, dto.BaseItemKindLiveTvProgram) || i.Kind == dto.BaseItemKindUserView && i.Data.ViewType == "livetv") {
		return false, nil
	}
	if !u.Restricted() || i.Kind == dto.BaseItemKindUserRootFolder {
		return true, nil
	}
	if i.Kind == dto.BaseItemKindUserView { // zeigt den Inhalt ihrer Bibliothek
		l, err := s.Items(ctx, []dto.ID{i.Data.DisplayParentId, i.ParentID}, Load{})
		return !slices.ContainsFunc(l, func(p *Item) bool { return p.Kind == dto.BaseItemKindCollectionFolder && !u.LibraryAllowed(p.ID) }), err
	}
	if i.Kind == dto.BaseItemKindCollectionFolder && !u.LibraryAllowed(i.ID) {
		return false, nil
	}
	f := NewQuery(u)
	if i.Kind == dto.BaseItemKindPerson {
		f.AllowedTags = nil
	}
	n, err := s.count(ctx, join(" AND ", append([]frag{q(`e."Id" = ?`, i.ID)}, s.parental("e.", f, true)...)))
	if err != nil || n == 0 {
		return false, err
	}
	t := s.NewTree(nil)
	eltern, err := t.parents(ctx, nodeOf(i))
	if err != nil {
		return false, err
	}
	ids := make([]dto.ID, 0, len(eltern))
	for _, p := range eltern {
		ids = append(ids, p.id)
	}
	if len(ids) > 0 {
		f.AllowedTags = nil // gelten nur für den Eintrag selbst
		if n, err = s.count(ctx, join(" AND ", append([]frag{s.in(`e."Id"`, ids)}, s.parental("e.", f, true)...))); err != nil || n < len(ids) {
			return false, err
		}
	}
	if u.Policy.EnableAllFolders && len(u.Policy.BlockedMediaFolders) == 0 {
		return true, nil
	}
	if i.Kind == dto.BaseItemKindBoxSet && len(i.Links) > 0 { // Sammlungen zählen über ihren Inhalt
		var l []dto.ID
		for _, x := range i.Links {
			l = append(l, x.ItemID)
		}
		kinder, err := s.Items(ctx, l, Load{})
		if err != nil {
			return false, err
		}
		for _, k := range kinder {
			if ok, err := s.inAllowedLibrary(ctx, t, u, k); ok || err != nil {
				return ok, err
			}
		}
		return false, nil
	}
	return s.inAllowedLibrary(ctx, t, u, i)
}

func (s *Store) inAllowedLibrary(ctx context.Context, t *Tree, u *User, i *Item) (bool, error) {
	l, err := t.LibrariesOf(ctx, i)
	if err != nil {
		return false, err
	}
	return len(l) == 0 || slices.ContainsFunc(l, u.LibraryAllowed), nil
}
