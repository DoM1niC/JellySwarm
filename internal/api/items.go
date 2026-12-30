package api

import (
	"context"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// loadAll lädt einen Eintrag vollständig.
var loadAll = store.Load{Providers: true, Images: true, Locked: true, Links: true}

// Item lädt einen Eintrag, den u sehen darf (GetItemById<BaseItem>(id, user)); u nil prüft nichts. Fehlt er oder ist er verboten, ist das Ergebnis ErrNotFound.
func (s *Server) Item(ctx context.Context, id dto.ID, u *store.User) (*store.Item, error) {
	if id.IsEmpty() {
		return nil, ErrNotFound
	}
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	if i == nil {
		return nil, ErrNotFound
	}
	if u != nil {
		ok, err := s.Store.Visible(ctx, u, i)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrNotFound
		}
	}
	return i, nil
}

// ItemParam lädt den Eintrag aus dem Parameter name für den angemeldeten Benutzer.
func (c *Ctx) ItemParam(name string) (*store.Item, error) {
	return c.S.Item(c.R.Context(), c.ID(name), c.User())
}

func (s *Server) registerItems() {
	s.on("GetItems", s.getItems)
	s.on("GetTrailers", func(c *Ctx) error { return s.listItems(c, []store.Kind{dto.BaseItemKindTrailer}) })
	s.registerHome()
	s.registerShows()
	s.registerNames()
	s.registerSingle()
	s.registerSearch()
}
