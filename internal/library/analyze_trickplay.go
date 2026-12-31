package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type trickplayJob struct {
	item    *store.Item
	replace bool
	opt     *dto.LibraryOptions
}

// TrickplayHardware liefert ffmpeg-Argumente mit Hardwarebeschleunigung für die Einzelbilder; nil = Software.
type TrickplayHardware func(src *dto.MediaSourceInfo, st *dto.MediaStream, width int, interval time.Duration, keyframesOnly bool) (*probe.FrameArguments, error)

// SetTrickplayHardware ist vor dem ersten Durchsuchen aufzurufen. Gefragt wird nur, wenn TrickplayOptions.EnableHwAcceleration gesetzt ist.
func (s *Service) SetTrickplayHardware(f TrickplayHardware) { s.media.hardware = f }

// scanTrickplay erzeugt beim Durchsuchen Vorschaukacheln, wenn die Bibliothek das will: je nach Einstellung sofort oder im Hintergrund.
func (x *analyzer) scanTrickplay(ctx context.Context, i *store.Item, o RefreshOptions, opt *dto.LibraryOptions) error {
	if !opt.ExtractTrickplayImagesDuringLibraryScan || !o.scansMedia() {
		return nil
	}
	replace := o.RegenerateTrickplay && o.Metadata == dto.MetadataRefreshModeFullRefresh
	if x.s.Config.Server().TrickplayOptions.ScanBehavior == dto.TrickplayScanBehaviorBlocking {
		if err := x.refreshTrickplay(ctx, i, replace, opt); err != nil {
			x.s.Log.Error("Vorschau nicht erstellt", "datei", i.Path, "fehler", err)
		}
		return ctx.Err()
	}
	x.start.Do(func() {
		x.wg.Go(func() {
			for {
				select {
				case <-x.base.Done():
					return
				case j := <-x.background:
					if err := rescue.Call(x.s.Log, "Vorschau", func() error { return x.refreshTrickplay(x.base, j.item, j.replace, j.opt) }); err != nil && x.base.Err() == nil {
						x.s.Log.Error("Vorschau nicht erstellt", "datei", j.item.Path, "fehler", err)
					}
				}
			}
		})
	})
	c := *i // der Aufrufer ändert den Eintrag weiter
	c.Tags = slices.Clone(i.Tags)
	select {
	case x.background <- trickplayJob{&c, replace, opt}:
	default:
		x.s.Log.Info("Warteschlange für Vorschauen ist voll, die nächtliche Aufgabe holt sie nach", "datei", i.Path)
	}
	return nil
}

func (x *analyzer) trickplayFolder(i *store.Item, beside bool) string {
	if beside {
		return probe.TrickplayFolderBeside(i.Path)
	}
	return x.s.Probe.TrickplayFolder(i.ID)
}

func hasTiles(dir string) bool {
	l, err := os.ReadDir(dir)
	return err == nil && slices.ContainsFunc(l, func(e os.DirEntry) bool { return !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".jpg") })
}

// RefreshTrickplay gleicht Vorschaukacheln mit den Einstellungen ab und erzeugt fehlende (TrickplayManager.RefreshTrickplayDataAsync).
func (s *Service) RefreshTrickplay(ctx context.Context, i *store.Item, replace bool) error {
	return s.media.refreshTrickplay(ctx, i, replace, s.media.libOptions(ctx, i))
}

func (x *analyzer) trickplaySource(ctx context.Context, i *store.Item, o dto.TrickplayOptions) (*dto.MediaSourceInfo, error) {
	if i.IsVirtualItem || i.Path == "" || !i.IsVideo() || !x.complete(i) || isShortcut(i) {
		return nil, nil
	}
	src, err := x.s.MediaSource(ctx, i)
	if err != nil || !probe.CanCreateTrickplay(src, o.Interval) {
		return nil, err
	}
	return src, nil
}

func (x *analyzer) refreshTrickplay(ctx context.Context, i *store.Item, replace bool, opt *dto.LibraryOptions) error {
	s, o := x.s, x.s.Config.Server().TrickplayOptions
	src, err := x.trickplaySource(ctx, i, o)
	if err != nil || src == nil {
		return err
	}
	select {
	case x.trickplay <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-x.trickplay }()

	beside := opt.SaveTrickplayWithMedia
	folder := x.trickplayFolder(i, beside)
	if beside {
		defer s.PauseWatch(folder)()
	}
	if !replace {
		if err := x.discoverTrickplay(ctx, i, folder, o.Interval); err != nil {
			return err
		}
		if !opt.EnableTrickplayImageExtraction && beside {
			return nil // vom Nutzer selbst abgelegt
		}
	}
	if !opt.EnableTrickplayImageExtraction || replace {
		if err := os.RemoveAll(folder); err != nil {
			s.Log.Warn("Vorschau nicht gelöscht", "ordner", folder, "fehler", err)
		}
		if err := s.Store.DeleteTrickplay(ctx, i.ID); err != nil || !replace {
			return err
		}
	}
	var errs []error
	st := videoStream(src, i.Data.DefaultVideoStreamIndex)
	for _, width := range o.WidthResolutions {
		if err := x.createTrickplay(ctx, i, src, st, width, o, folder, beside, replace); err != nil {
			errs = append(errs, fmt.Errorf("Breite %d: %w", width, err))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	rows, err := s.Store.Trickplay(ctx, i.ID)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	x.pruneTrickplay(folder, rows[i.ID])
	return errors.Join(errs...)
}

func (x *analyzer) createTrickplay(ctx context.Context, i *store.Item, src *dto.MediaSourceInfo, st *dto.MediaStream, width int, o dto.TrickplayOptions, folder string, beside, replace bool) error {
	s := x.s
	actual := probe.TrickplayWidth(width, st)
	if !replace {
		rows, err := s.Store.Trickplay(ctx, i.ID)
		if err != nil {
			return err
		}
		if _, ok := rows[i.ID][actual]; ok && hasTiles(probe.TrickplayTileFolder(folder, dto.TrickplayInfoDto{Width: actual, TileWidth: o.TileWidth, TileHeight: o.TileHeight})) {
			return nil
		}
	}
	if _, err := os.Stat(src.Path); err != nil {
		return err
	}
	r := probe.TrickplayRequest{Source: src, Stream: st, Options: o, Width: width, Folder: folder, Beside: beside}
	if o.EnableHwAcceleration && x.hardware != nil {
		r.Hardware = func(width int, interval time.Duration, keyframesOnly bool) (*probe.FrameArguments, error) {
			return x.hardware(src, st, width, interval, keyframesOnly)
		}
	}
	begin := time.Now()
	info, err := s.Probe.CreateTrickplay(ctx, r)
	if err != nil {
		return err
	}
	s.Log.Info("Vorschau erstellt", "datei", i.Path, "breite", info.Width, "bilder", info.ThumbnailCount, "dauer", time.Since(begin).Round(time.Millisecond))
	return s.Store.SaveTrickplay(ctx, i.ID, info)
}

// discoverTrickplay gleicht die Datenbank mit den Ordnern ab: Zeilen ohne Kacheln entfallen, von Hand abgelegte Kacheln kommen dazu.
func (x *analyzer) discoverTrickplay(ctx context.Context, i *store.Item, folder string, interval int) error {
	all, err := x.s.Store.Trickplay(ctx, i.ID)
	if err != nil {
		return err
	}
	rows := all[i.ID]
	for width, info := range rows {
		if hasTiles(probe.TrickplayTileFolder(x.trickplayFolder(i, false), info)) || hasTiles(probe.TrickplayTileFolder(x.trickplayFolder(i, true), info)) {
			continue
		}
		if err := x.s.Store.DeleteTrickplayWidth(ctx, i.ID, width); err != nil {
			return err
		}
		delete(rows, width)
	}
	found, err := probe.FindTrickplay(folder, interval, dto.V(i.RunTimeTicks))
	if err != nil {
		return err
	}
	for _, info := range found {
		if _, ok := rows[info.Width]; ok {
			continue
		}
		if err := x.s.Store.SaveTrickplay(ctx, i.ID, info); err != nil {
			return err
		}
	}
	return nil
}

var tileFolder = regexp.MustCompile(`^\d+ - \d+x\d+$`)

// pruneTrickplay löscht Kachelordner, zu denen es keine Angaben mehr gibt. Andere Ordner rührt es nicht an.
func (x *analyzer) pruneTrickplay(folder string, rows map[int]dto.TrickplayInfoDto) {
	l, err := os.ReadDir(folder)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, info := range rows {
		keep[probe.TrickplayTileFolder(folder, info)] = true
	}
	for _, e := range l {
		if p := filepath.Join(folder, e.Name()); e.IsDir() && !keep[p] && tileFolder.MatchString(e.Name()) {
			x.s.Log.Info("Alte Vorschau wird gelöscht", "ordner", p)
			if err := os.RemoveAll(p); err != nil {
				x.s.Log.Warn("Alte Vorschau nicht gelöscht", "ordner", p, "fehler", err)
			}
		}
	}
}

// MoveTrickplay bringt vorhandene Kacheln an den eingestellten Ort: neben das Medium oder in den Datenordner (MoveGeneratedTrickplayDataAsync).
func (s *Service) MoveTrickplay(ctx context.Context, i *store.Item) error {
	return s.media.moveTrickplay(ctx, i, s.media.libOptions(ctx, i))
}

func (x *analyzer) moveTrickplay(ctx context.Context, i *store.Item, opt *dto.LibraryOptions) error {
	s := x.s
	if !opt.EnableTrickplayImageExtraction {
		return nil
	}
	if src, err := x.trickplaySource(ctx, i, s.Config.Server().TrickplayOptions); err != nil || src == nil {
		return err
	}
	rows, err := s.Store.Trickplay(ctx, i.ID)
	if err != nil || len(rows[i.ID]) == 0 {
		return err
	}
	select {
	case x.trickplay <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-x.trickplay }()
	from, to := x.trickplayFolder(i, !opt.SaveTrickplayWithMedia), x.trickplayFolder(i, opt.SaveTrickplayWithMedia)
	defer s.PauseWatch(probe.TrickplayFolderBeside(i.Path))()
	for _, info := range rows[i.ID] {
		a, b := probe.TrickplayTileFolder(from, info), probe.TrickplayTileFolder(to, info)
		if !hasTiles(a) {
			continue
		}
		if err := moveFolder(ctx, a, b); err != nil {
			return err
		}
		_ = os.Remove(from) // nur wenn leer
		s.Log.Info("Vorschau verschoben", "von", a, "nach", b)
	}
	return nil
}

// moveFolder verschiebt einen Ordner mit Dateien, auch auf ein anderes Laufwerk; das Ziel wird ersetzt.
func moveFolder(ctx context.Context, from, to string) error {
	parent := filepath.Dir(to)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) && os.Rename(from, to) == nil {
		return nil
	}
	tmp, err := os.MkdirTemp(parent, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	l, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range l {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !e.Type().IsRegular() {
			continue
		}
		if err := copyFile(filepath.Join(from, e.Name()), filepath.Join(tmp, e.Name())); err != nil {
			return err
		}
	}
	if err := errors.Join(os.Chmod(tmp, 0o755), os.RemoveAll(to)); err != nil {
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return os.RemoveAll(from)
}

func copyFile(from, to string) error {
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return errors.Join(err, w.Close())
}

// TrickplayTile liefert die Datei einer Vorschaukachel; probe.ErrNotFound, wenn es sie nicht gibt.
func (s *Service) TrickplayTile(ctx context.Context, i *store.Item, width, index int) (string, error) {
	rows, err := s.Store.Trickplay(ctx, i.ID)
	if err != nil {
		return "", err
	}
	info, ok := rows[i.ID][width]
	if ok && index >= 0 {
		beside := s.media.libOptions(ctx, i).SaveTrickplayWithMedia
		for _, b := range []bool{beside, !beside} { // während eines Umzugs liegen sie noch am anderen Ort
			if b && (i.Path == "" || probe.PathProtocol(i.Path) != dto.MediaProtocolFile) {
				continue
			}
			p := probe.TrickplayTilePath(s.media.trickplayFolder(i, b), info, index)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%w: Vorschaukachel", probe.ErrNotFound)
}

// readFailures und writeFailures verwalten chapter-failures.txt im Format des Originals: Dateien, aus denen sich keine Bilder erstellen ließen.
func readFailures(path string) []string {
	b, err := readLimited(path, 32<<20)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(strings.Split(string(b), "|"), func(v string) bool { return v == "" })
}

func writeFailures(path string, l []string) error {
	return config.WriteFile(path, []byte(strings.Join(l, "|")))
}
