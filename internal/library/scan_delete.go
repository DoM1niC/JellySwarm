package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// ErrProtected meldet, dass etwas nicht gelöscht werden darf: ein Ordner einer Bibliothek oder etwas außerhalb.
var ErrProtected = errors.New("darf nicht gelöscht werden")

// Update speichert Einträge samt Bildern, schreibt NFO-Dateien, wenn eingestellt, und meldet die Änderung (UpdateItemsAsync).
// Extras und andere Fassungen übernehmen, was sie mit ihrem Besitzer teilen.
func (s *Service) Update(ctx context.Context, reason event.Reason, items ...*store.Item) error {
	if len(items) == 0 {
		return nil
	}
	if err := s.persist(ctx, reason, items...); err != nil {
		return err
	}
	if slices.ContainsFunc(items, func(i *store.Item) bool {
		return i.Is(dto.BaseItemKindCollectionFolder, dto.BaseItemKindAggregateFolder)
	}) {
		s.scanner.forget()
	}
	s.updated(ctx, reason, items...)
	return nil
}

// Delete löscht Einträge mit allem darunter, auf Wunsch samt Dateien (DeleteItem). Mit KeepChildren rückt der Inhalt eine Ebene auf.
func (s *Service) Delete(ctx context.Context, o DeleteOptions, items ...*store.Item) error {
	var errs []error
	for _, i := range items {
		if err := s.scanner.delete(ctx, i.ID, o); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", i.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (x *scanner) delete(ctx context.Context, id dto.ID, o DeleteOptions) error {
	i, err := x.s.Store.Item(ctx, id)
	if err != nil || i == nil {
		return err
	}
	l, err := x.current()
	if err != nil {
		return err
	}
	if i.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindCollectionFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindBasePluginFolder) || l.byID[i.ID] != nil {
		return fmt.Errorf("%w: Ordner einer Bibliothek", ErrProtected)
	}
	if o.Files && isRemote(i) { // nur hier zu verschwinden hülfe nicht: Der Titel gehört dem anderen Server
		return fmt.Errorf("%w: gehört einem verbundenen Server", ErrProtected)
	}
	x.s.Log.Info("Eintrag wird gelöscht", "art", i.Kind, "name", i.Name, "pfad", i.Path, "id", i.ID.String(), "dateien", o.Files)

	// Andere Fassungen bleiben; die erste rückt nach.
	versions, err := x.heirs(ctx, i)
	if err != nil {
		return err
	}
	named := nameFolders[i.Kind] != "" && byName(i)
	if o.Files && !named && i.Path != "" && fromFile(i.Path) {
		if err := x.deleteFiles(ctx, l, i, len(versions) > 0 || !i.PrimaryVersionID.IsEmpty()); err != nil {
			return err
		}
	}
	switch {
	case len(versions) > 0:
		if err := x.promote(ctx, i, versions); err != nil {
			return err
		}
	case !i.PrimaryVersionID.IsEmpty():
		if err := x.leave(ctx, i); err != nil {
			return err
		}
	}
	if o.KeepChildren && i.IsFolder {
		children, err := x.s.Store.Children(ctx, i.ID)
		if err != nil {
			return err
		}
		for _, c := range children {
			c.ParentID = i.ParentID
		}
		if err := x.save(ctx, children...); err != nil {
			return err
		}
	}
	// Die Sperre wartet ein laufendes Auffrischen ab, das den Eintrag sonst danach wieder speichern würde.
	unlock := x.s.Lock(i.ID)
	err = x.remove(ctx, []*store.Item{i})
	unlock()
	if err != nil {
		return err
	}
	if o.Files && named {
		x.removeNamed(i)
	}
	return nil
}

// heirs sind die Fassungen eines Videos, die es überleben: Dateien im selben Ordner zuerst, dann von Hand verbundene.
func (x *scanner) heirs(ctx context.Context, i *store.Item) ([]*store.Item, error) {
	if !i.IsVideo() || !i.PrimaryVersionID.IsEmpty() || i.ExtraType != nil {
		return nil, nil
	}
	near, err := x.s.Store.LocalVersions(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	far, err := x.s.Store.LinkedVersions(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	l, err := x.s.Store.Items(ctx, append(near, far...), store.LoadAll)
	return slices.DeleteFunc(l, func(v *store.Item) bool {
		_, err := x.disk().Stat(v.Path)
		return v.Path != "" && fromFile(v.Path) && errors.Is(err, fs.ErrNotExist)
	}), err
}

// promote macht die erste Fassung zur Hauptfassung und hängt alles um, was an der alten hing.
func (x *scanner) promote(ctx context.Context, old *store.Item, heirs []*store.Item) error {
	head := heirs[0]
	for _, v := range heirs {
		near := v.OwnerID == old.ID
		v.PrimaryVersionID, v.PresentationUniqueKey = head.ID, ""
		if near {
			v.OwnerID = head.ID
		}
		if v == head {
			v.PrimaryVersionID, v.OwnerID = dto.EmptyID, dto.EmptyID
		}
	}
	if head.Path != "" && slices.Contains(old.Data.LocalAlternateVersions, head.Path) {
		head.Data.LocalAlternateVersions = slices.DeleteFunc(slices.Clone(old.Data.LocalAlternateVersions), func(p string) bool { return p == head.Path })
	}
	owned, err := x.s.Store.Owned(ctx, old.ID)
	if err != nil {
		return err
	}
	for _, e := range owned { // Extras, die noch da sind, gehören jetzt der neuen Hauptfassung
		if _, err := x.disk().Stat(e.Path); e.ExtraType != nil && err == nil {
			e.OwnerID = head.ID
			heirs = append(heirs, e)
		}
	}
	if err := x.save(ctx, heirs...); err != nil {
		return err
	}
	if err := x.relink(ctx, head.ID); err != nil {
		return err
	}
	x.publish(event.ItemsChanged{Updated: heirs, Reason: event.ReasonEdit})
	return x.reroute(ctx, old.ID, head.ID)
}

// leave löst eine Fassung von ihrer Hauptfassung, bevor sie gelöscht wird.
func (x *scanner) leave(ctx context.Context, i *store.Item) error {
	head, err := x.s.Store.Item(ctx, i.PrimaryVersionID)
	if err != nil || head == nil {
		return err
	}
	if slices.Contains(head.Data.LocalAlternateVersions, i.Path) {
		head.Data.LocalAlternateVersions = slices.DeleteFunc(head.Data.LocalAlternateVersions, func(p string) bool { return p == i.Path })
		if err := x.save(ctx, head); err != nil {
			return err
		}
	}
	return x.reroute(ctx, i.ID, head.ID)
}

// remove nimmt Einträge mit allem darunter aus der Datenbank und räumt ihre Ordner im Datenordner auf. Mediendateien bleiben.
func (x *scanner) remove(ctx context.Context, items []*store.Item) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]dto.ID, len(items))
	for n, i := range items {
		ids[n] = i.ID
	}
	below, err := x.s.Store.Below(ctx, store.LoadAll, ids...)
	if err != nil {
		return err
	}
	all := slices.Concat(items, below)
	keys, err := x.s.Store.KeysFor(ctx, all)
	if err != nil {
		return err
	}
	gone, removed := map[string]bool{}, map[dto.ID]bool{}
	for id, l := range keys {
		removed[id] = true
		for _, k := range l {
			gone[k] = true
		}
	}
	if _, err := x.s.Store.Delete(ctx, ids...); err != nil {
		return err
	}
	for _, i := range all {
		x.removeData(i)
	}
	// Dieselbe Folge in besserer Qualität: Der Stand geht auf die Datei über, die bleibt.
	if detached, err := x.s.Store.HasDetached(ctx); err != nil {
		return err
	} else if detached {
		if err := x.reattachSiblings(ctx, items, removed, gone); err != nil {
			return err
		}
	}
	slices.Reverse(below)
	x.publish(event.ItemsChanged{Removed: append(below, items...)}) // erst der Inhalt, dann der Ordner
	return nil
}

func (x *scanner) reattachSiblings(ctx context.Context, items []*store.Item, removed map[dto.ID]bool, gone map[string]bool) error {
	seen := map[dto.ID]bool{}
	for _, i := range items {
		if p := i.ParentID; !p.IsEmpty() && !removed[p] && !seen[p] {
			seen[p] = true
			children, err := x.s.Store.Children(ctx, p)
			if err != nil {
				return err
			}
			keys, err := x.s.Store.KeysFor(ctx, children)
			if err != nil {
				return err
			}
			for _, c := range children {
				if slices.ContainsFunc(keys[c.ID], func(k string) bool { return gone[k] }) {
					if err := x.s.Store.Reattach(ctx, c); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// removeData löscht, was der Server zu einem Eintrag selbst abgelegt hat: Metadaten, Kacheln, ausgelesene Untertitel und Anhänge.
// Alle Pfade entstehen nur aus der ID.
func (x *scanner) removeData(i *store.Item) {
	c, id := x.s.Config, i.ID.Dashed()
	dirs := []string{local.InternalMetadataPath(c.Metadata(), i)}
	if i.IsVideo() {
		dirs = append(dirs, filepath.Join(c.Trickplay(), id[:2], id))
	}
	if i.IsVideo() || i.IsAudio() {
		dirs = append(dirs, filepath.Join(c.Data(), "subtitles", id[:2], id), filepath.Join(c.Data(), "attachments", id[:2], id))
	}
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			x.s.Log.Error("Ordner eines gelöschten Eintrags nicht entfernt", "pfad", d, "fehler", err)
		}
	}
}

// removeNamed löscht den Ordner einer Person, eines Genres usw. im Metadaten-Ordner.
func (x *scanner) removeNamed(i *store.Item) {
	folder, ok := nameFolders[i.Kind]
	if !ok || i.Path == "" {
		return
	}
	base := filepath.Join(x.s.Config.Metadata(), folder)
	if err := removeBelow(base, i.Path); err != nil && !errors.Is(err, ErrProtected) {
		x.s.Log.Error("Ordner nicht entfernt", "pfad", i.Path, "fehler", err)
	}
}

// sideExtensions sind die Beilagen einer Mediendatei, die mit ihr gehen (BaseItem._supportedExtensions).
var sideExtensions = []string{".png", ".jpg", ".jpeg", ".webp", ".tbn", ".gif", ".svg", ".nfo", ".xml", ".srt", ".vtt", ".sub", ".sup", ".idx", ".txt",
	".edl", ".bif", ".smi", ".ttml", ".lrc", ".elrc", ".ass", ".ssa"}

// deleteFiles löscht die Dateien eines Eintrags. Ein Video in eigenem Ordner nimmt den ganzen Ordner mit (Video.GetDeletePaths),
// aber nur, wenn darin nichts anderes liegt; sonst gehen nur seine Dateien und deren Beilagen.
func (x *scanner) deleteFiles(ctx context.Context, l *layout, i *store.Item, shared bool) error {
	bases := []string{filepath.Join(x.s.Config.Data(), "playlists"), filepath.Join(x.s.Config.Data(), "collections")}
	for _, b := range l.libs {
		for _, p := range b.Locations {
			bases = append(bases, trimSlash(p))
		}
	}
	baseOf := func(p string) (string, error) {
		p = trimSlash(p)
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return "", fmt.Errorf("%w: %s", ErrProtected, p)
		}
		if slices.ContainsFunc(bases, func(b string) bool { return resolve.Within(b, []string{p}) }) {
			return "", fmt.Errorf("%w: %s enthält eine Bibliothek", ErrProtected, p)
		}
		if n := slices.IndexFunc(bases, func(b string) bool { return resolve.Within(p, []string{b}) }); n >= 0 {
			return bases[n], nil
		}
		return "", fmt.Errorf("%w: %s liegt in keiner Bibliothek", ErrProtected, p)
	}

	var paths []string
	dir := local.ContainingFolder(i)
	if i.IsVideo() && !i.IsInMixedFolder && !shared && !i.Is(dto.BaseItemKindEpisode) && i.ExtraType == nil && dir != "" {
		if _, err := baseOf(dir); err == nil {
			alone, err := x.alone(ctx, l, i, dir)
			if err != nil {
				return err
			}
			if alone {
				paths = []string{dir}
			}
		}
	}
	if paths == nil {
		paths = []string{i.Path}
		if !i.IsFolder {
			paths = append(paths, i.Data.AdditionalParts...)
			for _, p := range slices.Clone(paths) {
				if i.Kind == dto.BaseItemKindPhoto { // „IMG_1 (2).jpg“ ist keine Beilage von „IMG_1.jpg“, sondern ein eigenes Foto
					break
				}
				for _, f := range sideFilesOf(p) {
					own, err := x.s.Store.ByPath(ctx, f, store.Load{})
					if err != nil {
						return err
					}
					if len(own) == 0 { // was selbst in der Bibliothek steht, bleibt
						paths = append(paths, f)
					}
				}
			}
		}
	}
	defer x.s.PauseWatch(paths...)()
	for n, p := range paths {
		base, err := baseOf(p)
		if err == nil {
			err = removeBelow(base, p)
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if n == 0 { // nur der erste Pfad muss gelingen
			return fmt.Errorf("Datei nicht gelöscht: %w", err)
		}
		x.s.Log.Error("Datei nicht gelöscht", "pfad", p, "fehler", err)
	}
	return nil
}

// alone meldet, ob in einem Ordner nur der Eintrag und das liegt, was ihm gehört.
func (x *scanner) alone(ctx context.Context, l *layout, i *store.Item, dir string) (bool, error) {
	f := l.at(i.Path)
	if f == nil {
		return false, nil
	}
	rows, err := x.s.Store.ScanRows(ctx, f.id)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if !resolve.Within(r.Path, []string{dir}) || r.ID == i.ID || r.IsFolder && r.Path == dir {
			continue
		}
		mine := false
		for o, k := r.OwnerID, 0; !o.IsEmpty() && k < 8 && !mine; k++ {
			if mine = o == i.ID; !mine && rows[o] != nil {
				o = rows[o].OwnerID
			}
		}
		if !mine {
			return false, nil
		}
	}
	return true, nil
}

// sideFilesOf sucht Beilagen: „Film.nfo“ und „Film-poster.jpg“ gehören zu „Film.mkv“, „Film 2.nfo“ nicht.
func sideFilesOf(path string) (l []string) {
	dir, stem := filepath.Dir(path), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries, err := os.ReadDir(dir)
	if err != nil || stem == "" {
		return nil
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || len(n) <= len(stem) || !strings.EqualFold(n[:len(stem)], stem) || !slices.Contains(sideExtensions, strings.ToLower(filepath.Ext(n))) {
			continue
		}
		rest := n[len(stem):]
		if r, _ := utf8.DecodeRuneInString(rest); r == ' ' {
			r, _ = utf8.DecodeRuneInString(strings.TrimLeft(rest, " "))
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				continue
			}
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		l = append(l, filepath.Join(dir, n))
	}
	return l
}

// removeBelow löscht einen Pfad unterhalb von base. os.Root verhindert, dass Verknüpfungen aus dem Ordner hinausführen; eine
// Verknüpfung selbst wird entfernt, nicht ihr Ziel.
func removeBelow(base, path string) error {
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return fmt.Errorf("%w: %s", ErrProtected, path)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(rel); err != nil {
		return err
	}
	return root.RemoveAll(rel)
}
