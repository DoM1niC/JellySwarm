package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Wiedergabelisten (PlaylistsController).

func (s *Server) registerEditPlaylists() {
	s.on("CreatePlaylist", s.createPlaylist)
	s.on("UpdatePlaylist", s.updatePlaylist)
	s.on("GetPlaylist", s.getPlaylist)
	s.on("GetPlaylistUsers", s.playlistUsers)
	s.on("GetPlaylistUser", s.playlistUser)
	s.on("UpdatePlaylistUser", s.sharePlaylist)
	s.on("RemoveUserFromPlaylist", s.unsharePlaylist)
	s.on("AddItemToPlaylist", s.addToPlaylist)
	s.on("MoveItem", s.moveInPlaylist)
	s.on("RemoveItemFromPlaylist", s.removeFromPlaylist)
	s.on("GetPlaylistItems", s.playlistItems)
}

var errPlaylist = &Error{Status: http.StatusNotFound, Text: "Playlist not found"}

// playlist lädt eine Wiedergabeliste, die u sehen darf. edit verlangt das Recht, sie zu ändern, owner den Besitzer.
func (s *Server) playlist(c *Ctx, u *store.User) (i *store.Item, owner, edit bool, err error) {
	i, err = s.Item(c.R.Context(), c.ID("playlistId"), u)
	if err == ErrNotFound || err == nil && i.Kind != dto.BaseItemKindPlaylist {
		return nil, false, false, errPlaylist
	}
	if err != nil {
		return nil, false, false, err
	}
	if u != nil {
		owner = i.Data.OwnerUserId == u.ID
		_, edit = i.PlaylistAccess(u.ID)
	}
	return i, owner, edit, nil
}

func (s *Server) editablePlaylist(c *Ctx, u *store.User) (*store.Item, error) {
	i, _, edit, err := s.playlist(c, u)
	if err == nil && !edit {
		err = ErrForbidden
	}
	return i, err
}

func (s *Server) ownPlaylist(c *Ctx) (*store.Item, error) {
	i, owner, _, err := s.playlist(c, c.User())
	if err == nil && !owner {
		err = ErrForbidden
	}
	return i, err
}

func shares(l []dto.PlaylistUserPermissions) []store.PlaylistShare {
	r := make([]store.PlaylistShare, 0, len(l))
	for _, x := range l {
		if !x.UserId.IsEmpty() && !slices.ContainsFunc(r, func(o store.PlaylistShare) bool { return o.UserId == x.UserId }) {
			r = append(r, store.PlaylistShare{UserId: x.UserId, CanEdit: x.CanEdit})
		}
	}
	return r
}

func permissions(l []store.PlaylistShare) []dto.PlaylistUserPermissions {
	r := make([]dto.PlaylistUserPermissions, 0, len(l))
	for _, x := range l {
		r = append(r, dto.PlaylistUserPermissions{UserId: x.UserId, CanEdit: x.CanEdit})
	}
	return r
}

// playlistError sagt dem Benutzer, was an seinen Angaben nicht geht.
func playlistError(err error) error {
	if errors.Is(err, config.ErrInvalid) {
		return Bad(strings.TrimPrefix(err.Error(), config.ErrInvalid.Error()+": "))
	}
	return err
}

func (s *Server) createPlaylist(c *Ctx) error {
	var b *dto.CreatePlaylistDto
	if err := c.BodyOptional(&b); err != nil {
		return err
	}
	ids, name := c.IDs("ids"), c.Str("name")
	typ, _ := EnumOf[dto.MediaType](c, "mediaType")
	o := library.PlaylistOptions{MediaType: typ}
	user := c.User()
	if b != nil {
		if len(ids) == 0 {
			ids = b.Ids
		}
		if name == "" {
			name = b.Name
		}
		if o.MediaType == "" {
			o.MediaType = dto.V(b.MediaType)
		}
		o.Shares, o.Public = shares(b.Users), b.IsPublic
	}
	owner := c.ID("userId")
	if owner.IsEmpty() && b != nil {
		owner = dto.V(b.UserId)
	}
	if !owner.IsEmpty() && (user == nil || owner != user.ID) {
		if !c.IsAdmin() {
			return ErrForbidden
		}
		var err error
		if user, err = s.Store.User(c.R.Context(), owner); err != nil {
			return err
		}
	}
	if user == nil {
		return ErrNotFound
	}
	if strings.TrimSpace(name) == "" {
		return badField("Name", "The Name field is required.")
	}
	ctx := context.WithoutCancel(c.R.Context())
	if err := s.known(ctx, ids); err != nil {
		return err
	}
	o.Name, o.Owner, o.Items = name, user, ids
	i, err := s.Library.CreatePlaylist(ctx, o)
	if err != nil {
		return playlistError(err)
	}
	return c.JSON(dto.PlaylistCreationResult{Id: i.ID.String()})
}

func (s *Server) updatePlaylist(c *Ctx) error {
	i, err := s.editablePlaylist(c, c.User())
	if err != nil {
		return err
	}
	var b dto.UpdatePlaylistDto
	if err := c.Body(&b); err != nil {
		return err
	}
	ctx := context.WithoutCancel(c.R.Context())
	if err := s.Library.UpdatePlaylist(ctx, i.ID, c.User(), library.PlaylistChange{Name: b.Name, Items: b.Ids, Shares: shares(b.Users), SetShares: b.Users != nil, Public: b.IsPublic}); err != nil {
		return playlistError(err)
	}
	return c.NoContent()
}

func (s *Server) getPlaylist(c *Ctx) error {
	i, _, _, err := s.playlist(c, c.User())
	if err != nil {
		return err
	}
	r := dto.PlaylistDto{OpenAccess: i.Data.OpenAccess, Shares: permissions(i.Data.Shares)}
	for _, l := range i.Links {
		r.ItemIds = append(r.ItemIds, l.ItemID)
	}
	return c.JSON(r)
}

func (s *Server) playlistUsers(c *Ctx) error {
	i, err := s.ownPlaylist(c)
	if err != nil {
		return err
	}
	return c.JSON(permissions(i.Data.Shares))
}

var errShare = &Error{Status: http.StatusNotFound, Text: "User permissions not found"}

func (s *Server) playlistUser(c *Ctx) error {
	u, id := c.User(), c.ID("userId")
	i, owner, edit, err := s.playlist(c, u)
	if err != nil {
		return err
	}
	if owner {
		return c.JSON(dto.PlaylistUserPermissions{UserId: u.ID, CanEdit: true})
	}
	if !edit && (u == nil || u.ID != id) {
		return ErrForbidden
	}
	for _, x := range i.Data.Shares {
		if x.UserId == id {
			return c.JSON(dto.PlaylistUserPermissions{UserId: x.UserId, CanEdit: x.CanEdit})
		}
	}
	return errShare
}

func (s *Server) sharePlaylist(c *Ctx) error {
	i, err := s.ownPlaylist(c)
	if err != nil {
		return err
	}
	var b dto.UpdatePlaylistUserDto
	if err := c.BodyOptional(&b); err != nil {
		return err
	}
	id := c.ID("userId")
	if u, err := s.Store.User(c.R.Context(), id); err != nil {
		return err
	} else if u == nil {
		return ErrNotFound
	}
	return s.setShares(c, i, func(l []store.PlaylistShare) []store.PlaylistShare {
		return append(l, store.PlaylistShare{UserId: id, CanEdit: dto.V(b.CanEdit)})
	})
}

func (s *Server) unsharePlaylist(c *Ctx) error {
	i, err := s.editablePlaylist(c, c.User())
	if err != nil {
		return err
	}
	if id := c.ID("userId"); !slices.ContainsFunc(i.Data.Shares, func(x store.PlaylistShare) bool { return x.UserId == id }) {
		return errShare
	}
	return s.setShares(c, i, nil)
}

// setShares entfernt die Freigabe für den Benutzer aus dem Pfad; add ergänzt danach die neue.
func (s *Server) setShares(c *Ctx, i *store.Item, add func([]store.PlaylistShare) []store.PlaylistShare) error {
	id := c.ID("userId")
	if err := s.Library.EditPlaylist(context.WithoutCancel(c.R.Context()), i.ID, func(i *store.Item) error {
		l := slices.DeleteFunc(slices.Clone(i.Data.Shares), func(x store.PlaylistShare) bool { return x.UserId == id })
		if add != nil {
			l = add(l)
		}
		i.Data.Shares = l
		return nil
	}); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) addToPlaylist(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	i, err := s.editablePlaylist(c, u)
	if err != nil {
		return err
	}
	if err := s.Library.AddToPlaylist(context.WithoutCancel(c.R.Context()), i.ID, c.IDs("ids"), c.Int("position"), u); err != nil {
		return playlistError(err)
	}
	return c.NoContent()
}

func (s *Server) moveInPlaylist(c *Ctx) error {
	i, err := s.editablePlaylist(c, c.User())
	if err != nil {
		return err
	}
	at := c.Int("newIndex")
	if at == nil {
		return badField("newIndex", "The newIndex field is required.")
	}
	if err := s.Library.MoveInPlaylist(context.WithoutCancel(c.R.Context()), i.ID, c.ID("itemId"), *at, c.User()); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) removeFromPlaylist(c *Ctx) error {
	i, _, edit, err := s.playlist(c, c.User())
	if err != nil {
		return err
	}
	if !edit && !c.Auth.IsAPIKey {
		return ErrForbidden
	}
	ids := c.IDs("entryIds")
	if err := s.Library.EditPlaylist(context.WithoutCancel(c.R.Context()), i.ID, func(i *store.Item) error {
		i.Links = slices.DeleteFunc(slices.Clone(i.Links), func(l store.Link) bool { return slices.Contains(ids, l.ItemID) })
		return nil
	}); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) playlistItems(c *Ctx) error {
	u, err := c.UserFor("userId")
	if err != nil {
		return err
	}
	i, _, _, err := s.playlist(c, u)
	if err != nil {
		return err
	}
	if u != nil {
		if ok, _ := i.PlaylistAccess(u.ID); !ok {
			return ErrForbidden
		}
	}
	ctx := c.R.Context()
	ids := make([]dto.ID, len(i.Links))
	for n, l := range i.Links {
		ids[n] = l.ItemID
	}
	l, err := s.Store.Items(ctx, ids, loadAll)
	if err != nil {
		return err
	}
	if u != nil && u.Restricted() {
		seen := map[dto.ID]bool{}
		for _, x := range l {
			if _, ok := seen[x.ID]; !ok {
				if seen[x.ID], err = s.Store.Visible(ctx, u, x); err != nil {
					return err
				}
			}
		}
		l = slices.DeleteFunc(l, func(x *store.Item) bool { return !seen[x.ID] })
	}
	total, start := len(l), dto.V(c.Int("startIndex"))
	l = l[min(max(start, 0), len(l)):]
	if n := c.Int("limit"); n != nil {
		l = l[:min(max(*n, 0), len(l))]
	}
	d, err := s.Present.Items(ctx, l, u, c.options())
	if err != nil {
		return err
	}
	for n := range d {
		d[n].PlaylistItemId = d[n].Id.String()
	}
	return c.JSON(result(d, total, start))
}
