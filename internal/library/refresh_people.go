package library

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

// Named liefert den Eintrag einer Person, eines Genres, Studios, Jahres oder Künstlers und legt ihn bei Bedarf an (GetItemByName).
func (s *Service) Named(ctx context.Context, kind store.Kind, name string) (*store.Item, error) {
	name = strings.TrimSpace(name)
	if name == "" || nameFolders[kind] == "" {
		return nil, errors.New("ungültiger Name")
	}
	if kind == dto.BaseItemKindMusicArtist { // ein Künstler mit eigenem Ordner geht vor
		m, err := s.Store.ItemsByNames(ctx, kind, []string{name}, store.LoadAll)
		if err != nil || m[name] != nil && !isRemote(m[name]) { // der eines verbundenen Servers verschwindet mit ihm
			return m[name], err
		}
	}
	id := NameID(s.Config, kind, name)
	defer s.Lock(id)()
	if i, err := s.Store.Item(ctx, id); err != nil || i != nil {
		return i, err
	}
	i, err := s.newNamed(kind, name)
	if err != nil {
		return nil, err
	}
	return i, s.saveNamed(ctx, i)
}

func (s *Service) newNamed(kind store.Kind, name string) (*store.Item, error) {
	path := NamePath(s.Config, kind, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	i := &store.Item{ID: NameID(s.Config, kind, name), Kind: kind, Name: name, Path: path, DateCreated: dto.Now(), DateModified: modified(path)}
	i.IsFolder = kind == dto.BaseItemKindMusicArtist
	return i, nil
}

func (s *Service) saveNamed(ctx context.Context, i *store.Item) error {
	i.SortName, i.PresentationUniqueKey = s.sortRules().SortNameOf(i), store.PresentationKey(i, nil, false, "", nil)
	i.DateLastSaved = dto.Now()
	return s.Store.Save(ctx, i)
}

// SetPeople ersetzt die Mitwirkenden eines Eintrags (UpdatePeople). Danach gehört der Eintrag gespeichert, damit seine NFO-Datei stimmt.
func (s *Service) SetPeople(ctx context.Context, i *store.Item, l []store.Person) error {
	if !supportsPeople(i) {
		return nil
	}
	if l == nil {
		l = []store.Person{}
	}
	return s.savePeople(ctx, i, l)
}

// savePeople speichert die Mitwirkenden eines Eintrags und legt für jede Person einen eigenen Eintrag an (UpdatePeopleAsync). Von ihrem Bild
// wird zunächst nur die Adresse gemerkt und die Datei im Hintergrund geholt: Darauf soll das Einlesen einer Bibliothek nicht warten.
func (s *Service) savePeople(ctx context.Context, i *store.Item, people []store.Person) error {
	if err := s.Store.SavePeople(ctx, i.ID, people); err != nil {
		return err
	}
	ids := make([]dto.ID, len(people))
	for n, p := range people {
		ids[n] = NameID(s.Config, dto.BaseItemKindPerson, strings.TrimSpace(p.Name))
	}
	l, err := s.Store.Items(ctx, ids, store.Load{Providers: true, Images: true})
	if err != nil {
		return err
	}
	known := make(map[dto.ID]*store.Item, len(l))
	for _, p := range l {
		known[p.ID] = p
	}
	for n, p := range people {
		if strings.TrimSpace(p.Name) == "" || known[ids[n]] != nil && !personDiffers(known[ids[n]], p) {
			continue
		}
		saved, err := s.savePerson(ctx, ids[n], p)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.Log.Warn("Person nicht gespeichert", "name", p.Name, "fehler", err)
			continue
		}
		known[ids[n]] = saved
	}
	return nil
}

func personDiffers(i *store.Item, p store.Person) bool {
	for k, v := range p.ProviderIDs {
		if !strings.EqualFold(i.Provider(k), v) {
			return true
		}
	}
	return strings.TrimSpace(p.ImageURL) != "" && i.Image(dto.ImageTypePrimary, 0) == nil
}

func (s *Service) savePerson(ctx context.Context, id dto.ID, p store.Person) (*store.Item, error) {
	defer s.Lock(id)()
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	if i == nil {
		if i, err = s.newNamed(dto.BaseItemKindPerson, strings.TrimSpace(p.Name)); err != nil {
			return nil, err
		}
	} else if !personDiffers(i, p) {
		return i, nil
	}
	for k, v := range p.ProviderIDs {
		if !strings.EqualFold(i.Provider(k), v) {
			i.SetProvider(k, v)
		}
	}
	if u := strings.TrimSpace(p.ImageURL); u != "" && i.Image(dto.ImageTypePrimary, 0) == nil {
		i.SetImage(store.Image{Type: dto.ImageTypePrimary, Path: u})
	}
	if err := s.saveNamed(ctx, i); err != nil {
		return nil, err
	}
	if b := i.Image(dto.ImageTypePrimary, 0); b != nil && !b.IsLocal() {
		s.metadata.later(id)
	}
	return i, nil
}

// later holt das Bild einer Person im Hintergrund. Ist die Schlange voll, geschieht es, wenn das Bild zum ersten Mal angezeigt wird.
func (x *refresher) later(id dto.ID) {
	x.faces.Do(func() {
		for range 4 {
			x.wg.Go(func() {
				for {
					select {
					case <-x.base.Done():
						return
					case id := <-x.pending:
						rescue.Do(x.s.Log, "Bild einer Person", func() {
							if i, err := x.s.Store.Item(x.base, id); err == nil && i != nil && i.Image(dto.ImageTypePrimary, 0) != nil {
								_, _ = x.s.LocalImage(x.base, i, dto.ImageTypePrimary, 0)
							}
						})
					}
				}
			})
		}
	})
	select {
	case x.pending <- id:
	default:
	}
}

const staleAfter = 30 * 24 * time.Hour

// PeopleTask ist die Aufgabe „Personen aktualisieren“ (PeopleValidationTask).
func (s *Service) PeopleTask() tasks.Task {
	return tasks.Task{Key: "RefreshPeople", Name: "Refresh People", Description: "Updates metadata for actors and directors in your media library.", Category: "Library",
		Class: "Emby.Server.Implementations.ScheduledTasks.Tasks.PeopleValidationTask", Triggers: []dto.TaskTriggerInfo{tasks.Every(7 * 24 * time.Hour)}, Run: s.RefreshPeople}
}

// RefreshPeople räumt Personen auf: Doppelte werden zusammengelegt, fehlende Einträge angelegt, nicht mehr Genannte gelöscht, und wer kein Bild
// oder keine Beschreibung hat, wird alle 30 Tage noch einmal gesucht.
func (s *Service) RefreshPeople(ctx context.Context, progress func(percent float64)) error {
	if s.Scanning() { // der Scan legt gerade selbst Personen an
		return nil
	}
	if err := s.Store.MergeDuplicatePeople(ctx); err != nil {
		return err
	}
	progress(33)
	names, err := s.Store.PeopleNames(ctx)
	if err != nil {
		return err
	}
	states, err := s.Store.PersonStates(ctx)
	if err != nil {
		return err
	}
	named := make(map[dto.ID]bool, len(names))
	for n, name := range names {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := NameID(s.Config, dto.BaseItemKindPerson, strings.TrimSpace(name))
		if name = strings.TrimSpace(name); name == "" || named[id] {
			continue
		}
		named[id] = true
		if !states[id].Refreshed {
			i, err := s.Named(ctx, dto.BaseItemKindPerson, name)
			if err == nil {
				_, err = s.Refresh(ctx, i, RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault, Automated: true})
			}
			if err != nil && ctx.Err() == nil {
				s.Log.Warn("Person nicht aktualisiert", "name", name, "fehler", err)
			}
		}
		progress(33 + 33*float64(n+1)/float64(len(names)))
	}
	var dead []dto.ID
	for id, p := range states {
		if !named[id] && !p.Locked {
			dead = append(dead, id)
		}
	}
	l, err := s.Store.Items(ctx, dead, store.LoadAll)
	if err != nil {
		return err
	}
	if len(l) > 0 {
		s.Log.Info("Personen ohne Mitwirkung werden gelöscht", "anzahl", len(l))
		if err := s.Delete(ctx, DeleteOptions{}, l...); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			return err
		}
	}
	progress(66)
	stale, err := s.Store.StalePeople(ctx, dto.At(time.Now().Add(-staleAfter)))
	if err != nil {
		return err
	}
	for n, id := range stale {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		i, err := s.Store.Item(ctx, id)
		if err != nil {
			return err
		}
		if i != nil {
			o := RefreshOptions{Metadata: dto.MetadataRefreshModeValidationOnly, Images: dto.MetadataRefreshModeValidationOnly, Automated: true}
			if i.Overview == "" {
				o.Metadata = dto.MetadataRefreshModeFullRefresh
			}
			if i.Image(dto.ImageTypePrimary, 0) == nil {
				o.Images = dto.MetadataRefreshModeFullRefresh
			}
			r, err := s.Refresh(ctx, i, o)
			if err != nil && ctx.Err() == nil {
				s.Log.Warn("Person nicht aktualisiert", "name", i.Name, "fehler", err)
			}
			if r != 0 && err == nil {
				s.Bus.Publish(event.ItemsChanged{Updated: []*store.Item{i}, Reason: r})
			}
		}
		progress(66 + 34*float64(n+1)/float64(len(stale)))
	}
	progress(100)
	return nil
}
