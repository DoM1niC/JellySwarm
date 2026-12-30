package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// MergeVersions verbindet Videos zu Fassungen eines Titels (MergeVersions). Hauptfassung wird, was schon eine ist, sonst die Datei mit dem
// breitesten Bild.
func (s *Service) MergeVersions(ctx context.Context, ids []dto.ID) error {
	all, err := s.Store.Items(ctx, ids, store.LoadAll)
	if err != nil {
		return err
	}
	var l []*store.Item
	for _, i := range all {
		// Eine Fassung aus demselben Ordner gehört fest zu ihrer Hauptfassung.
		if !i.OwnerID.IsEmpty() && i.OwnerID == i.PrimaryVersionID {
			if i, err = s.Store.Item(ctx, i.PrimaryVersionID); err != nil {
				return err
			}
		}
		if i != nil && i.IsVideo() && i.ExtraType == nil && !slices.ContainsFunc(l, func(o *store.Item) bool { return o.ID == i.ID }) {
			l = append(l, i)
		}
	}
	if len(l) < 2 {
		return fmt.Errorf("%w: Es braucht mindestens zwei Videos", config.ErrInvalid)
	}
	slices.SortFunc(l, func(a, b *store.Item) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	versions := map[dto.ID][]dto.ID{}
	head := -1
	for n, i := range l {
		if versions[i.ID], err = s.Store.LinkedVersions(ctx, i.ID); err != nil {
			return err
		}
		if head < 0 && i.PrimaryVersionID.IsEmpty() && len(versions[i.ID])+len(i.Data.LocalAlternateVersions) > 0 {
			head = n
		}
	}
	if head < 0 {
		streams, err := s.Store.Streams(ctx, idsOf(l)...)
		if err != nil {
			return err
		}
		special := func(i *store.Item) int {
			if i.Data.Video3DFormat != "" || i.Data.VideoType != "" && i.Data.VideoType != dto.VideoTypeVideoFile {
				return 1
			}
			return 0
		}
		width := func(i *store.Item) int {
			for _, t := range streams[i.ID] {
				if t.Type == dto.MediaStreamTypeVideo {
					return dto.V(t.Width)
				}
			}
			return 0
		}
		best := slices.MinFunc(l, func(a, b *store.Item) int {
			return cmp.Or(cmp.Compare(special(a), special(b)), cmp.Compare(width(b), width(a)))
		})
		head = slices.Index(l, best)
	}
	primary := l[head]
	var others []dto.ID
	for _, i := range l {
		if i != primary {
			others = append(append(others, i.ID), versions[i.ID]...)
		}
	}
	others = slices.DeleteFunc(others, func(id dto.ID) bool { return id == primary.ID })
	if err := s.setPrimary(ctx, others, primary.ID); err != nil {
		return err
	}
	// War die Hauptfassung selbst eine Fassung von etwas anderem, steht sie jetzt für sich.
	if !primary.PrimaryVersionID.IsEmpty() {
		if err := s.setPrimary(ctx, []dto.ID{primary.ID}, dto.EmptyID); err != nil {
			return err
		}
	}
	for _, id := range append(slices.Clone(others), primary.PrimaryVersionID, primary.ID) {
		if !id.IsEmpty() {
			if err := s.scanner.relink(ctx, id); err != nil {
				return err
			}
		}
	}
	for _, id := range others {
		if err := s.scanner.reroute(ctx, id, primary.ID); err != nil {
			return err
		}
	}
	return s.touch(ctx, primary.ID)
}

// SplitVersions trennt von Hand verbundene Fassungen wieder (DeleteAlternateSources).
func (s *Service) SplitVersions(ctx context.Context, i *store.Item) error {
	id := i.ID
	linked, err := s.Store.LinkedVersions(ctx, id)
	if err != nil {
		return err
	}
	if len(linked) == 0 && !i.PrimaryVersionID.IsEmpty() {
		id = i.PrimaryVersionID
		if linked, err = s.Store.LinkedVersions(ctx, id); err != nil {
			return err
		}
	}
	if err := s.setPrimary(ctx, linked, dto.EmptyID); err != nil {
		return err
	}
	if err := s.scanner.relink(ctx, id); err != nil {
		return err
	}
	return s.touch(ctx, id)
}

func (s *Service) setPrimary(ctx context.Context, ids []dto.ID, primary dto.ID) error {
	return s.EditAll(ctx, ids, event.ReasonEdit, func(i *store.Item) (bool, error) {
		i.PrimaryVersionID = primary
		return true, nil
	})
}

// touch speichert einen Eintrag neu, dessen Verknüpfungen sich geändert haben, und meldet ihn.
func (s *Service) touch(ctx context.Context, id dto.ID) error {
	_, err := s.Edit(ctx, id, event.ReasonEdit, func(*store.Item) error { return nil })
	return err
}

func idsOf(l []*store.Item) []dto.ID {
	ids := make([]dto.ID, len(l))
	for n, i := range l {
		ids[n] = i.ID
	}
	return ids
}
