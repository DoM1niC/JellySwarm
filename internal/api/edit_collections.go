package api

import (
	"context"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Sammlungen (CollectionController).

func (s *Server) registerEditCollections() {
	s.on("CreateCollection", s.createCollection)
	s.on("AddToCollection", func(c *Ctx) error {
		return s.editCollection(c, func(ctx context.Context, id dto.ID, items []dto.ID) error {
			if err := s.known(ctx, items); err != nil {
				return err
			}
			_, err := s.Library.AddToCollection(ctx, id, items...)
			return err
		})
	})
	s.on("RemoveFromCollection", func(c *Ctx) error { return s.editCollection(c, s.Library.RemoveFromCollection) })
}

// known verlangt, dass es alle Einträge gibt.
func (s *Server) known(ctx context.Context, ids []dto.ID) error {
	l, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return err
	}
	if len(l) != len(ids) {
		return Bad("No item exists with the supplied Id")
	}
	return nil
}

func (s *Server) createCollection(c *Ctx) error {
	ctx, name := context.WithoutCancel(c.R.Context()), strings.TrimSpace(c.Str("name"))
	if name == "" {
		return badField("name", "The name field is required.")
	}
	ids := c.IDs("ids")
	if err := s.known(ctx, ids); err != nil {
		return err
	}
	i, err := s.Library.CreateCollection(ctx, name, c.BoolOr("isLocked", false), nil, ids...)
	if err != nil {
		return err
	}
	return c.JSON(dto.CollectionCreationResult{Id: i.ID})
}

func (s *Server) editCollection(c *Ctx, do func(ctx context.Context, id dto.ID, items []dto.ID) error) error {
	ctx, id := context.WithoutCancel(c.R.Context()), c.ID("collectionId")
	c.Need("ids")
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return err
	}
	if i == nil || i.Kind != dto.BaseItemKindBoxSet {
		return Bad("No collection exists with the supplied Id")
	}
	if err := do(ctx, id, c.IDs("ids")); err != nil {
		return err
	}
	return c.NoContent()
}
