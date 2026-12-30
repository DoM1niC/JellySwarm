package api

import (
	"net/http"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (s *Server) registerUserData() {
	s.on("MarkFavoriteItem", s.userData(true, "", func(c *Ctx, u *store.User, i *store.Item) error {
		return s.Sessions.SetFavorite(c.R.Context(), u, i, true)
	}))
	s.on("UnmarkFavoriteItem", s.userData(true, "", func(c *Ctx, u *store.User, i *store.Item) error {
		return s.Sessions.SetFavorite(c.R.Context(), u, i, false)
	}))
	s.on("UpdateUserItemRating", s.userData(true, "", func(c *Ctx, u *store.User, i *store.Item) error {
		return s.Sessions.SetLikes(c.R.Context(), u, i, c.Bool("likes"))
	}))
	s.on("DeleteUserItemRating", s.userData(true, "", func(c *Ctx, u *store.User, i *store.Item) error { return s.Sessions.SetLikes(c.R.Context(), u, i, nil) }))
	s.on("MarkPlayedItem", s.userData(false, "", func(c *Ctx, u *store.User, i *store.Item) error {
		datum := c.Time("datePlayed")
		return s.together(c, u, func(u *store.User) error { return s.Sessions.MarkPlayed(c.R.Context(), u, i, datum) })
	}))
	s.on("MarkUnplayedItem", s.userData(false, "", func(c *Ctx, u *store.User, i *store.Item) error {
		return s.together(c, u, func(u *store.User) error { return s.Sessions.MarkUnplayed(c.R.Context(), u, i) })
	}))
	s.on("GetItemUserData", s.userData(false, "User is not allowed to view this item user data.", func(*Ctx, *store.User, *store.Item) error { return nil }))
	s.on("UpdateItemUserData", s.userData(false, "User is not allowed to update this item user data.", func(c *Ctx, u *store.User, i *store.Item) error {
		var b dto.UpdateUserItemDataDto
		if err := c.Body(&b); err != nil {
			return err
		}
		return s.Sessions.SaveUserData(c.R.Context(), u, i, b)
	}))
}

// userData ist ein Handler, der etwas am Stand eines Benutzers zu einem Eintrag tut und mit dem neuen Stand antwortet. wurzel: Die leere ID steht für den obersten Ordner.
// verbot: Diese Antwort bekommt, wer seine eigenen Einstellungen nicht ändern darf (AssertCanUpdateUser); leer = jeder darf.
func (s *Server) userData(wurzel bool, verbot string, f func(c *Ctx, u *store.User, i *store.Item) error) Handler {
	return func(c *Ctx) error {
		ctx := c.R.Context()
		u, err := c.NeedUser("userId")
		if err != nil {
			return err
		}
		if verbot != "" && !c.IsAdmin() && !u.Policy.EnableUserPreferenceAccess {
			return &Error{Status: http.StatusForbidden, Text: verbot}
		}
		var i *store.Item
		if id := c.ID("itemId"); wurzel && id.IsEmpty() {
			i, err = s.userRoot(ctx)
		} else {
			i, err = s.Item(ctx, id, u)
		}
		if err != nil {
			return err
		}
		if err := f(c, u, i); err != nil {
			return sessionError(err)
		}
		d, err := s.Present.UserData(ctx, i, u)
		if err != nil {
			return err
		}
		return c.JSON(d)
	}
}

// together wiederholt f für alle, die in derselben Sitzung mitsehen.
func (s *Server) together(c *Ctx, u *store.User, f func(*store.User) error) error {
	id, err := s.sessionOf(c, u)
	if err != nil {
		return err
	}
	if err := f(u); err != nil {
		return err
	}
	i, _ := s.Sessions.Get(id)
	for _, x := range i.AdditionalUsers {
		m, err := s.Store.User(c.R.Context(), x.UserId)
		if err != nil {
			return err
		}
		if m == nil {
			return ErrNotFound
		}
		if err := f(m); err != nil {
			return err
		}
	}
	return nil
}
