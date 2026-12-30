package library

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// persist speichert Einträge samt Bildern und Metadatendateien (UpdateItemsAsync ohne die Meldung an andere).
func (s *Service) persist(ctx context.Context, reason event.Reason, items ...*store.Item) error {
	for _, i := range items {
		x, err := s.newRun(ctx, i, RefreshOptions{})
		if err != nil {
			return err
		}
		if err := x.persist(ctx, reason); err != nil {
			return err
		}
	}
	return nil
}

func (x *run) persist(ctx context.Context, reason event.Reason) error {
	i := x.i
	if err := x.describe(ctx); err != nil {
		return err
	}
	if err := x.updateImages(ctx); err != nil {
		return err
	}
	x.writeFiles(ctx, reason)
	i.DateLastSaved = dto.Now() // jünger als die eben geschriebenen Dateien
	return x.s.Store.Save(ctx, i)
}

// Edit ändert einen Eintrag unter seiner Sperre, speichert ihn und meldet die Änderung. Ohne Eintrag kommt nil zurück.
func (s *Service) Edit(ctx context.Context, id dto.ID, reason event.Reason, do func(i *store.Item) error) (*store.Item, error) {
	defer s.Lock(id)()
	i, err := s.Store.Item(ctx, id)
	if err != nil || i == nil {
		return nil, err
	}
	if err := do(i); err != nil {
		return nil, err
	}
	if err := s.persist(ctx, reason, i); err != nil {
		return nil, err
	}
	s.updated(ctx, reason, i)
	return i, nil
}

// EditAll ist Edit für viele Einträge, die gemeinsam gemeldet werden. do meldet, ob sich etwas geändert hat; sonst bleibt der Eintrag, wie er ist.
func (s *Service) EditAll(ctx context.Context, ids []dto.ID, reason event.Reason, do func(i *store.Item) (bool, error)) error {
	var done []*store.Item
	defer func() {
		if len(done) > 0 {
			s.updated(ctx, reason, done...)
		}
	}()
	for _, id := range ids {
		if err := func() error {
			defer s.Lock(id)()
			i, err := s.Store.Item(ctx, id)
			if err != nil || i == nil {
				return err
			}
			if ok, err := do(i); err != nil || !ok {
				return err
			}
			if err := s.persist(ctx, reason, i); err != nil {
				return err
			}
			done = append(done, i)
			return nil
		}(); err != nil {
			return err
		}
	}
	return nil
}

// updated gibt Änderungen an Extras und Fassungen weiter und meldet alles.
func (s *Service) updated(ctx context.Context, reason event.Reason, items ...*store.Item) {
	ids := make([]dto.ID, len(items))
	for n, i := range items {
		ids[n] = i.ID
	}
	more, err := s.scanner.inherit(ctx, ids)
	if err != nil {
		s.Log.Warn("Extras und Fassungen nicht abgeglichen", "fehler", err)
	}
	s.Bus.Publish(event.ItemsChanged{Updated: append(slices.Clone(items), more...), Reason: reason})
}

func (s *Service) sortRules() store.SortRules {
	c := s.Config.Server()
	return store.SortRules{Replace: c.SortReplaceCharacters, Remove: c.SortRemoveCharacters, Words: c.SortRemoveWords}
}

// describe berechnet, was sich aus anderen Angaben ergibt.
func (x *run) describe(ctx context.Context) (err error) {
	x.i.SortName = x.s.sortRules().SortNameOf(x.i)
	x.inheritRating()
	x.i.PresentationUniqueKey, err = x.presentationKey(ctx)
	return err
}

// updateImages holt Bilder, von denen nur die Adresse bekannt ist, und trägt Größe und Vorschau nach (UpdateImagesAsync).
func (x *run) updateImages(ctx context.Context) error {
	i := x.i
	if i.Is(dto.BaseItemKindLiveTvProgram, dto.BaseItemKindLiveTvChannel) {
		return nil
	}
	for _, b := range slices.Clone(i.Images) {
		if !b.IsLocal() {
			x.localize(ctx, b)
		}
	}
	dropMissingImages(i)
	for n := range i.Images {
		if b := &i.Images[n]; b.IsLocal() && (b.Width == 0 || b.Height == 0 || b.BlurHash == "" && hashable(b) || outdated(b)) {
			x.s.FillImage(ctx, b)
		}
	}
	return ctx.Err()
}

// localize ersetzt eine Bildadresse durch die geladene Datei. Gibt es das Bild nicht mehr, entfällt es; bei anderen Fehlern bleibt die Adresse.
func (x *run) localize(ctx context.Context, b store.Image) {
	same := func(o store.Image) bool { return o.Type == b.Type && o.Path == b.Path }
	for url := range strings.SplitSeq(b.Path, "|") {
		data, err := x.s.metadata.fetch(ctx, url)
		if err != nil {
			if !gone(err) {
				x.s.Log.Debug("Bild nicht geladen", "eintrag", x.name(), "fehler", err)
				return
			}
			continue
		}
		before := x.i.Images
		x.i.Images = slices.DeleteFunc(slices.Clone(before), same)
		_, err = x.s.imageSaver().Save(ctx, x.i, local.ImageTarget{Type: b.Type, Series: x.series, SaveLocal: x.lib.SaveLocalMetadata}, bytes.NewReader(data))
		if err == nil {
			return
		}
		x.i.Images = before
		if !errors.Is(err, images.ErrNoImage) {
			x.s.Log.Warn("Bild nicht gespeichert", "eintrag", x.name(), "fehler", err)
			return
		}
	}
	x.i.Images = slices.DeleteFunc(slices.Clone(x.i.Images), same)
}

type saver struct {
	name, path string
	save       func(*local.SaveData) error
}

// savers sind die eingeschalteten Speicherer für einen Eintrag (IsSaverEnabledForItem).
func (x *run) savers(reason event.Reason) (l []saver) {
	i, u, nfo := x.i, updateType(reason), x.s.nfoOptions()
	if p := local.ListPath(i); p != "" && local.ListEnabledFor(i, u) && x.choice.saves(i, local.XMLProvider, p, u) {
		l = append(l, saver{local.XMLProvider, p, local.SaveList})
	}
	if local.NfoEnabledFor(i, u, nfo) {
		if p := local.NfoSavePath(i); p != "" && x.choice.saves(i, local.NfoProvider, p, u) {
			l = append(l, saver{local.NfoProvider, p, func(d *local.SaveData) error { return local.SaveNfo(d, nfo) }})
		}
	}
	return l
}

// writeFiles schreibt NFO- und XML-Dateien. Ein Fehler hält das Speichern nicht auf: Der Medienordner ist oft schreibgeschützt.
func (x *run) writeFiles(ctx context.Context, reason event.Reason) {
	if _, _, remote := x.i.Remote(); remote {
		return
	}
	l := x.savers(reason)
	if len(l) == 0 {
		return
	}
	d, err := x.saveData(ctx)
	for _, w := range l {
		if err == nil {
			resume := x.s.PauseWatch(w.path)
			err = w.save(d)
			resume()
		}
		if err != nil {
			x.s.Log.Warn("Metadatendatei nicht geschrieben", "art", w.name, "datei", w.path, "fehler", err)
			err = nil
		}
	}
}

func (x *run) saveData(ctx context.Context) (*local.SaveData, error) {
	i, s := x.i, x.s
	d := &local.SaveData{Item: i, Language: x.language(), MapPath: s.mapPath}
	people, err := s.Store.People(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	d.People = people[i.ID]
	if nfo := s.nfoOptions(); nfo.SaveImagePathsInNfo && len(d.People) > 0 {
		faces := map[string]string{}
		ids := make([]dto.ID, len(d.People))
		for n, p := range d.People {
			ids[n] = NameID(s.Config, dto.BaseItemKindPerson, p.Name)
		}
		l, err := s.Store.Items(ctx, ids, store.Load{Images: true})
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			if b := p.Image(dto.ImageTypePrimary, 0); b != nil {
				faces[p.Name] = b.Path
			}
		}
		d.PersonImage = func(name string) string { return faces[name] }
	}
	switch {
	case i.IsVideo() || i.IsAudio():
		m, err := s.Store.Streams(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		d.Streams = m[i.ID]
	case i.Kind == dto.BaseItemKindMusicAlbum:
		if d.Tracks, err = s.Store.Descendants(ctx, i.ID, store.Load{}, dto.BaseItemKindAudio); err != nil {
			return nil, err
		}
	case i.Kind == dto.BaseItemKindMusicArtist:
		if d.Albums, err = s.Store.Descendants(ctx, i.ID, store.Load{}, dto.BaseItemKindMusicAlbum); err != nil {
			return nil, err
		}
	case len(i.Links) > 0:
		l, err := s.Store.Items(ctx, linkedIDs(i), store.Load{})
		if err != nil {
			return nil, err
		}
		for _, c := range l {
			d.LinkedPaths = append(d.LinkedPaths, c.Path)
		}
	}
	if u, err := dto.ParseID(s.Config.Nfo().UserId); err == nil && !u.IsEmpty() && !i.IsFolder {
		v, err := s.Store.UserData(ctx, u, i)
		if err != nil {
			return nil, err
		}
		if v != nil {
			d.UserData = &dto.UserItemDataDto{ItemId: i.ID, Key: v.Key, IsFavorite: v.IsFavorite, Played: v.Played, PlayCount: v.PlayCount, Rating: v.Rating,
				PlaybackPositionTicks: v.PlaybackPositionTicks, Likes: v.Likes, LastPlayedDate: v.LastPlayedDate.Ptr()}
		}
	}
	return d, nil
}

// mapPath ersetzt Pfadanfänge für Geräte, die direkt auf die Dateien zugreifen (GetPathAfterNetworkSubstitution).
func (s *Service) mapPath(path string) string {
	for _, m := range s.Config.Server().PathSubstitutions {
		if rest, ok := strings.CutPrefix(path, m.From); ok && m.From != "" && m.To != "" {
			if strings.Contains(m.To, `\`) {
				rest = strings.ReplaceAll(rest, "/", `\`)
			}
			return m.To + rest
		}
	}
	return path
}

// resolveLinks findet die Einträge, auf die eine Sammlung oder Wiedergabeliste verweist; Unbekanntes entfällt. Nur in Wiedergabelisten darf
// ein Titel mehrmals stehen.
func (s *Service) resolveLinks(ctx context.Context, k store.Kind, l []local.LinkedChild) ([]store.Link, error) {
	var r []store.Link
	for _, c := range l {
		var id dto.ID
		if v, err := dto.ParseID(c.ItemID); err == nil && s.Store.Exists(ctx, v) {
			id = v
		} else if c.Path != "" {
			items, err := s.Store.ByPath(ctx, c.Path, store.Load{})
			if err != nil {
				return nil, err
			}
			if len(items) > 0 {
				id = items[0].ID
			}
		}
		if !id.IsEmpty() && (k == dto.BaseItemKindPlaylist || !slices.ContainsFunc(r, func(x store.Link) bool { return x.ItemID == id })) {
			r = append(r, store.Link{ItemID: id})
		}
	}
	return r, nil
}

// importUserData übernimmt den Wiedergabestand aus einer NFO-Datei für den Benutzer, der in den NFO-Einstellungen steht.
func (s *Service) importUserData(ctx context.Context, i *store.Item, u *local.UserData) error {
	user := s.nfoOptions().UserID
	if u == nil || user.IsEmpty() {
		return nil
	}
	if k, err := s.Store.User(ctx, user); err != nil || k == nil {
		return err
	}
	v, err := s.Store.UserData(ctx, user, i)
	if err != nil || v == nil {
		return err
	}
	before := *v
	if u.Played != nil {
		v.Played = *u.Played
	}
	if u.PlayCount != nil {
		v.PlayCount = *u.PlayCount
	}
	if u.LastPlayed != nil {
		v.LastPlayedDate = *u.LastPlayed
	}
	if v.Played == before.Played && v.PlayCount == before.PlayCount && v.LastPlayedDate.Equal(before.LastPlayedDate.Time) {
		return nil
	}
	v.UserID = user
	if err := s.Store.SaveUserData(ctx, i, v); err != nil {
		return err
	}
	s.Bus.Publish(event.UserDataSaved{User: user, Item: i, Data: v, Reason: event.SaveImport})
	return nil
}
