package library

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type analyzer struct {
	s    *Service
	base context.Context // endet mit close
	stop context.CancelFunc
	wg   sync.WaitGroup

	trickplay  chan struct{} // eine Vorschau zur Zeit
	background chan trickplayJob
	start      sync.Once
	hardware   TrickplayHardware

	mu   sync.Mutex
	dirs map[string]sideFiles
}

func (x *analyzer) init(s *Service) {
	x.s = s
	x.base, x.stop = context.WithCancel(context.Background())
	x.trickplay = make(chan struct{}, 1)
	x.background = make(chan trickplayJob, 10_000)
	x.dirs = map[string]sideFiles{}
}

func (x *analyzer) close() {
	x.stop()
	x.wg.Wait()
}

// Analyze liest eine Mediendatei mit ffprobe aus (FFProbeVideoInfo, AudioFileProber), trägt Laufzeit, Größe, Container usw. in i ein
// und speichert Spuren, Anhänge, Kapitel und die Mitwirkenden aus der Datei. i selbst speichert der Aufrufer; der Eintrag muss dafür schon
// in der Datenbank stehen und i.DateModified dem Stand der Datei entsprechen. Vorschaukacheln entstehen im Hintergrund.
func (s *Service) Analyze(ctx context.Context, i *store.Item, o RefreshOptions) error {
	x := &s.media
	if _, _, remote := i.Remote(); remote || i.IsVirtualItem || i.Path == "" || !x.complete(i) {
		return nil
	}
	remote := o.EnableRemoteContent != nil && *o.EnableRemoteContent
	file := probe.PathProtocol(i.Path) == dto.MediaProtocolFile
	if file {
		if st, err := os.Stat(i.Path); err == nil && st.Mode().IsRegular() {
			i.Size = dto.P(st.Size())
		}
	}
	switch {
	case i.Kind == dto.BaseItemKindBook:
		return x.book(ctx, i)
	case i.Kind == dto.BaseItemKindPhoto && file:
		return x.photo(i)
	case !i.IsVideo() && !i.IsAudio(), i.Data.IsPlaceHolder, !file && !remote:
		return nil
	}
	if err := x.readShortcut(i); err != nil {
		return err
	}
	opt := x.options(ctx, i, o)
	if i.IsAudio() {
		return x.audio(ctx, i, o, opt, remote)
	}
	if err := x.video(ctx, i, o, opt, remote); err != nil {
		return err
	}
	return x.scanTrickplay(ctx, i, o, opt)
}

// MediaChanged meldet, ob die Datei neu auszulesen ist (ProbeProvider.HasChanged): andere Änderungszeit, nie ausgelesen oder andere
// Untertitel, Tonspuren und Liedtexte daneben.
func (s *Service) MediaChanged(i *store.Item) bool {
	x := &s.media
	video, audio := i.IsVideo(), i.IsAudio()
	photo := i.Kind == dto.BaseItemKindPhoto
	if !video && !audio && !photo && i.Kind != dto.BaseItemKindBook || i.IsVirtualItem || i.Path == "" || probe.PathProtocol(i.Path) != dto.MediaProtocolFile {
		return false
	}
	if t := i.Data.VideoType; !video || t == "" || t == dto.VideoTypeVideoFile || t == dto.VideoTypeIso {
		if st, err := os.Stat(i.Path); err == nil && st.ModTime().Sub(i.DateModified.Time).Abs() > time.Second {
			return true
		}
	}
	if photo && i.Image(dto.ImageTypePrimary, 0) == nil { // aus einer Fassung, die Fotos noch kein Bild gab
		return true
	}
	if (audio || video && !i.Data.IsPlaceHolder && x.complete(i)) && i.RunTimeTicks == nil && i.TotalBitrate == nil && !isShortcut(i) {
		return true
	}
	switch {
	case !local.SupportsLocalMetadata(i):
		return false
	case video && !i.Data.IsPlaceHolder:
		return !samePaths(x.sidePaths(i, dto.MediaStreamTypeSubtitle), i.Data.SubtitleFiles) || !samePaths(x.sidePaths(i, dto.MediaStreamTypeAudio), i.Data.AudioFiles)
	case audio:
		return !samePaths(x.sidePaths(i, dto.MediaStreamTypeLyric), i.Data.LyricFiles)
	}
	return false
}

func samePaths(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(p string) bool { return !slices.Contains(b, p) })
}

// complete schließt laufende Übertragungen eines Kanals aus.
func (x *analyzer) complete(i *store.Item) bool {
	return i.ChannelID.IsEmpty() || !slices.ContainsFunc(i.Tags, func(t string) bool { return strings.EqualFold(t, "livestream") })
}

// libOptions sind die Einstellungen der Bibliothek eines Eintrags, nie nil.
func (x *analyzer) libOptions(ctx context.Context, i *store.Item) *dto.LibraryOptions {
	if o := x.s.LibraryOptions(ctx, i); o != nil {
		return o
	}
	return config.DefaultLibraryOptions()
}

func (x *analyzer) options(ctx context.Context, i *store.Item, o RefreshOptions) *dto.LibraryOptions {
	if o.options != nil {
		return o.options
	}
	return x.libOptions(ctx, i)
}

func isShortcut(i *store.Item) bool {
	return i.Data.IsShortcut || strings.EqualFold(filepath.Ext(i.Path), ".strm")
}

const maxShortcut = 64 << 10

// readShortcut liest die Adresse aus einer .strm-Datei. Nur Netzadressen gelten: Sonst könnte sie auf beliebige Dateien des Servers zeigen.
func (x *analyzer) readShortcut(i *store.Item) error {
	if !isShortcut(i) {
		return nil
	}
	f, err := os.Open(i.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, maxShortcut)
	n, _ := f.Read(b)
	i.Data.ShortcutPath = shortcutTarget(string(b[:n]))
	return nil
}

func shortcutTarget(text string) string {
	for line := range strings.Lines(strings.TrimPrefix(text, "\ufeff")) {
		line = strings.TrimSpace(strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(line))
		if line == "" || line[0] == '#' {
			continue
		}
		scheme, _, _ := strings.Cut(line, "://")
		if slices.Contains([]string{"http", "https", "rtsp", "rtp"}, strings.ToLower(scheme)) && len(scheme) < len(line) {
			return line
		}
		return ""
	}
	return ""
}

// probeSource beschreibt die Datei für ffmpeg; Spuren und Anhänge fehlen noch.
func (x *analyzer) probeSource(i *store.Item) *dto.MediaSourceInfo {
	src := &dto.MediaSourceInfo{Id: i.ID.String(), Path: i.Path, Name: i.Name, Container: i.Data.Container, RunTimeTicks: i.RunTimeTicks, Size: i.Size, Bitrate: i.TotalBitrate}
	src.SetDefaults()
	if isShortcut(i) {
		src.Path, src.IsRemote = i.Data.ShortcutPath, true
	}
	src.Protocol = probe.PathProtocol(src.Path)
	if i.IsVideo() {
		t := i.Data.VideoType
		if t == "" {
			t = dto.VideoTypeVideoFile
		}
		src.VideoType, src.IsoType, src.Video3DFormat = &t, dto.NonZero(i.Data.IsoType), dto.NonZero(i.Data.Video3DFormat)
	}
	if i.Data.IsPlaceHolder || src.Path == "" {
		src.Type = dto.MediaSourceTypePlaceholder
	}
	return src
}

// MediaSource beschreibt die Datei eines Eintrags mit Spuren und Anhängen für den Gebrauch im Server: Der Pfad ist der echte, Ersetzungen und
// Rechte eines Benutzers spielen keine Rolle.
func (s *Service) MediaSource(ctx context.Context, i *store.Item) (*dto.MediaSourceInfo, error) {
	src := s.media.probeSource(i)
	streams, err := s.Store.Streams(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	src.MediaStreams = streams[i.ID]
	probe.FinishAll(src.MediaStreams, s.Probe.Texts())
	src.MediaAttachments, err = s.Store.Attachments(ctx, i.ID)
	return src, err
}

func videoStream(src *dto.MediaSourceInfo, index *int) *dto.MediaStream {
	var first *dto.MediaStream
	for n := range src.MediaStreams {
		st := &src.MediaStreams[n]
		if st.Type != dto.MediaStreamTypeVideo {
			continue
		}
		if index != nil && st.Index == *index {
			return st
		}
		if first == nil {
			first = st
		}
	}
	return first
}

// sideFiles sind die Dateien eines Ordners, die zu einem Medium gehören können.
type sideFiles struct {
	modified time.Time
	files    map[dto.MediaStreamType][]string
}

const (
	maxSideDirs  = 512
	dirSettled   = 3 * time.Second // jünger geänderte Ordner könnten sich im selben Zeitschritt noch einmal ändern
	maxSideFiles = 100_000
)

var sideKinds = map[dto.MediaStreamType]naming.ExternalKind{
	dto.MediaStreamTypeSubtitle: naming.ExternalSubtitle, dto.MediaStreamTypeAudio: naming.ExternalAudio, dto.MediaStreamTypeLyric: naming.ExternalLyric,
}

// list liest einen Ordner nur neu, wenn er sich geändert hat: Beim Durchsuchen fragt jeder Titel eines Albums danach.
func (x *analyzer) list(dir string, kind dto.MediaStreamType) ([]string, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	d, ok := x.dirs[dir]
	x.mu.Unlock()
	if ok && d.modified.Equal(st.ModTime()) {
		return d.files[kind], nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := naming.Default()
	d = sideFiles{modified: st.ModTime(), files: map[dto.MediaStreamType][]string{}}
	for _, e := range entries[:min(len(entries), maxSideFiles)] {
		if e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		for k := range sideKinds {
			if k == dto.MediaStreamTypeSubtitle && (names.IsSubtitleFile(path) || strings.EqualFold(filepath.Ext(path), ".idx")) ||
				k == dto.MediaStreamTypeAudio && names.IsAudioFile(path) || k == dto.MediaStreamTypeLyric && names.IsLyricFile(path) {
				d.files[k] = append(d.files[k], path)
			}
		}
	}
	for _, l := range d.files {
		slices.SortStableFunc(l, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	}
	if time.Since(st.ModTime()) > dirSettled {
		x.mu.Lock()
		if len(x.dirs) >= maxSideDirs {
			clear(x.dirs)
		}
		x.dirs[dir] = d
		x.mu.Unlock()
	}
	return d.files[kind], nil
}

func trackLanguage(code string) string {
	c := localize.Culture(code)
	switch {
	case c == nil:
		return ""
	case strings.Contains(c.Name, "-"):
		return c.Name
	case len(c.ThreeLetterISOLanguageNames) > 0:
		return c.ThreeLetterISOLanguageNames[0]
	}
	return c.ThreeLetterISOLanguageName
}

func parseSideFile(kind dto.MediaStreamType, path, extra string) *probe.ExternalFile {
	k, ok := sideKinds[kind]
	if !ok {
		return nil
	}
	e := naming.Default().ParseExternal(path, extra, k, trackLanguage)
	if e == nil {
		return nil
	}
	return &probe.ExternalFile{Path: e.Path, Language: e.Language, Title: e.Title, IsDefault: e.IsDefault, IsForced: e.IsForced, IsHearingImpaired: e.IsHearingImpaired}
}

// external sucht Dateien einer Art neben dem Medium und im Metadatenordner des Eintrags.
func (x *analyzer) external(i *store.Item, kind dto.MediaStreamType) probe.External {
	return probe.External{
		Path: i.Path, Folder: local.ContainingFolder(i), MetadataPath: x.metadataFolder(i), Protocol: probe.PathProtocol(i.Path), Parse: parseSideFile,
		List: func(dir string) ([]string, error) { return x.list(dir, kind) },
	}
}

func (x *analyzer) metadataFolder(i *store.Item) string {
	return local.InternalMetadataPath(x.s.Config.Metadata(), i)
}

func (x *analyzer) sidePaths(i *store.Item, kind dto.MediaStreamType) []string {
	l := []string{}
	for _, f := range x.external(i, kind).Files(kind) {
		if !slices.Contains(l, f.Path) {
			l = append(l, f.Path)
		}
	}
	return l
}

// writeSide schreibt eine Datei des Nutzers neben ein Medium, ohne dass die Ordnerüberwachung darauf anspringt. Mit unique bekommt sie bei
// einem vorhandenen Namen eine Nummer, sonst wird ersetzt. Zurück kommt der endgültige Pfad.
func (x *analyzer) writeSide(path string, data []byte, unique bool) (string, error) {
	defer x.s.PauseWatch(path)()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return "", err
	}
	if !unique {
		return path, os.Rename(f.Name(), path)
	}
	ext := filepath.Ext(path)
	stem, target := strings.TrimSuffix(path, ext), path
	for n := 0; n < 1000; n++ {
		if err = os.Link(f.Name(), target); err == nil {
			return target, nil
		}
		if !errors.Is(err, fs.ErrExist) { // Dateisystem ohne Verknüpfungen
			if _, e := os.Lstat(target); errors.Is(e, fs.ErrNotExist) {
				return target, os.Rename(f.Name(), target)
			}
		}
		target = stem + "." + strconv.Itoa(n) + ext
	}
	return "", err
}
