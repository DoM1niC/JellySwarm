package livetv

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

const (
	maxRetries  = 10
	retryAfter  = time.Minute
	cutShort    = 30 * time.Second // endet der Strom früher vor dem geplanten Ende, gilt die Aufnahme als abgebrochen
	stillAfter  = 20 * time.Second // so lange nach dem Ende hat die Bibliothek die fertige Datei sicher gelesen
	postTimeout = 12 * time.Hour   // Umwandeln und Werbung suchen dauert, aber nicht ewig
	firstRead   = 15 * time.Second // so lange läuft eine Aufnahme, bevor die Bibliothek die Datei zum ersten Mal liest
)

// recording ist eine laufende Aufnahme (ActiveRecordingInfo).
type recording struct {
	timer   Timer
	path    string // leer, bis die Datei angelegt ist
	stopped bool   // vom Benutzer beendet
	cancel  context.CancelFunc
	probed  sync.Mutex
	source  *dto.MediaSourceInfo // für Zuschauer, sobald die Spuren bekannt sind
}

var addresses = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s'"]+`)

type recordings struct {
	mu      sync.Mutex
	active  map[string]*recording // Timer → Aufnahme
	folders sync.Mutex
	keep    sync.Mutex
}

// activePath nennt die Datei einer laufenden Aufnahme; nil, wenn sie nicht läuft.
func (s *Service) activePath(id string) *string {
	s.recordings.mu.Lock()
	defer s.recordings.mu.Unlock()
	if r := s.recordings.active[strings.ToLower(id)]; r != nil {
		return dto.P(r.path)
	}
	return nil
}

func (s *Service) stopRecording(id string) {
	s.recordings.mu.Lock()
	defer s.recordings.mu.Unlock()
	if r := s.recordings.active[strings.ToLower(id)]; r != nil {
		r.stopped = true
		r.cancel()
	}
}

// ActiveRecording liefert die Datei einer laufenden Aufnahme nach der Kennung ihres Timers.
func (s *Service) ActiveRecording(id string) (path string, ok bool) {
	if p := s.activePath(id); p != nil && *p != "" {
		return *p, true
	}
	return "", false
}

// Recording ist die Aufnahme, die gerade in diese Datei schreibt (GetActiveRecordingInfo).
func (s *Service) Recording(path string) *present.Recording {
	s.recordings.mu.Lock()
	defer s.recordings.mu.Unlock()
	for _, r := range s.recordings.active {
		if r.path == "" || r.path != path || r.stopped {
			continue
		}
		t := &r.timer
		p := &present.Recording{TimerID: TimerID(t.ID), Status: string(dto.RecordingStatusInProgress), EpisodeTitle: t.EpisodeTitle, Channel: s.ChannelID(t.ChannelID), Start: t.StartDate.Time, End: t.EndDate.Time,
			IsRepeat: t.IsRepeat, IsMovie: t.IsMovie, IsSeries: t.IsProgramSeries, IsSports: t.IsSports, IsNews: t.IsNews, IsKids: t.IsKids, IsLive: t.tagged("Live"), IsPremiere: t.tagged("Premiere")}
		if !blank(t.SeriesTimerID) {
			p.SeriesTimerID = TimerID(t.SeriesTimerID)
		}
		return p
	}
	return nil
}

// RecordingSource ist die Quelle für alle, die eine laufende Aufnahme von Anfang an sehen wollen (GetRecordingStreamMediaSources). nil heißt, in diese
// Datei nimmt gerade niemand auf.
func (s *Service) RecordingSource(ctx context.Context, i *store.Item) *dto.MediaSourceInfo {
	s.recordings.mu.Lock()
	var r *recording
	for _, x := range s.recordings.active {
		if x.path != "" && x.path == i.Path && !x.stopped {
			r = x
		}
	}
	s.recordings.mu.Unlock()
	if r == nil {
		return nil
	}
	r.probed.Lock()
	defer r.probed.Unlock()
	if r.source == nil {
		q := newSource()
		q.Id, q.Name, q.Path, q.Protocol = i.ID.String(), i.Name, i.Path, dto.MediaProtocolFile // im Original die Kennung des Timers, die kein Client kennt
		q.EncoderPath, q.EncoderProtocol = s.localURL()+"/LiveTv/LiveRecordings/"+r.timer.ID+"/stream", dto.P(dto.MediaProtocolHttp)
		q.RequiresOpening, q.RequiresClosing, q.SupportsDirectPlay, q.SupportsDirectStream, q.BufferMs, q.IgnoreDts, q.IgnoreIndex = false, false, false, true, dto.P(0), true, true
		s.examine(ctx, &q, r.timer.ID, "", false)
		if len(q.MediaStreams) == 0 {
			return &q // vielleicht steht noch zu wenig in der Datei
		}
		r.source = &q
	}
	q := *r.source
	q.MediaStreams = slices.Clone(q.MediaStreams)
	return &q
}

// RecordingPaths sind die Dateien aller laufenden Aufnahmen.
func (s *Service) RecordingPaths() (l []string) {
	s.recordings.mu.Lock()
	defer s.recordings.mu.Unlock()
	for _, r := range s.recordings.active {
		if r.path != "" {
			l = append(l, r.path)
		}
	}
	return l
}

// Planned ist AddRecordingInfo: was jetzt zu Sendungen geplant ist.
func (s *Service) Planned() func(program, series string) (timer, status, seriesTimer string) {
	single, series := map[string]*Timer{}, map[string]string{}
	for _, t := range slices.Backward(s.Timers()) { // die erste gilt
		single[strings.ToLower(t.ProgramID)] = &t
	}
	for _, t := range slices.Backward(s.SeriesTimers()) {
		series[strings.ToLower(t.SeriesID)] = TimerID(t.ID)
	}
	return func(program, show string) (timer, status, seriesTimer string) {
		if t := single[strings.ToLower(program)]; t != nil && !blank(program) {
			if t.Status != dto.RecordingStatusCancelled && t.Status != dto.RecordingStatusError {
				timer, status = TimerID(t.ID), string(t.Status)
			}
			if !blank(t.SeriesTimerID) {
				return timer, status, TimerID(t.SeriesTimerID)
			}
		}
		if !blank(show) {
			seriesTimer = series[strings.ToLower(show)]
		}
		return timer, status, seriesTimer
	}
}

// fire startet eine fällige Aufnahme (OnTimerManagerTimerFired).
func (s *Service) fire(t Timer) {
	if !t.stop().After(time.Now()) {
		s.log.Warn("Die Sendung ist schon vorbei, die Aufnahme entfällt", "sendung", t.Name)
		_ = s.deleteTimer(t.ID)
		return
	}
	ctx, cancel := context.WithCancel(s.base)
	r := &recording{timer: t, cancel: cancel}
	s.recordings.mu.Lock()
	if s.recordings.active == nil {
		s.recordings.active = map[string]*recording{}
	}
	s.recordings.active[strings.ToLower(t.ID)] = r
	s.recordings.mu.Unlock()
	s.wg.Go(func() {
		defer s.wakeTimers()
		defer func() {
			cancel()
			s.recordings.mu.Lock()
			delete(s.recordings.active, strings.ToLower(t.ID))
			s.recordings.mu.Unlock()
		}()
		if rescue.Call(s.log, "Aufnahme", func() error { s.record(ctx, r); return nil }) != nil {
			_ = s.editTimer(t.ID, func(x *Timer) bool { // sonst begänne sie sofort von vorn
				if x.Status == dto.RecordingStatusCompleted {
					return false
				}
				x.Status = dto.RecordingStatusCancelled
				return true
			})
		}
	})
}

// record nimmt eine Sendung auf und hält den Ausgang fest (RecordStream).
func (s *Service) record(ctx context.Context, r *recording) {
	t := r.timer
	if p, err := s.findProgram(ctx, &t); err == nil && p != nil && t.RetryCount == 0 {
		if c, err := s.channelNames(ctx, p); err == nil {
			describe(&t, p, c)
			t.fix()
			_ = s.editTimer(t.ID, func(x *Timer) bool { *x = t; return true })
			s.recordings.mu.Lock()
			r.timer = t
			s.recordings.mu.Unlock()
		}
	}
	var path string
	err := rescue.Call(s.log, "Aufnahme", func() (err error) { path, err = s.capture(ctx, r, t); return err })
	s.recordings.mu.Lock()
	stopped := r.stopped
	s.recordings.mu.Unlock()
	size := int64(-1)
	if path != "" {
		if st, e := os.Stat(path); e == nil {
			if size = st.Size(); size == 0 {
				_ = os.Remove(path)
				size = -1
			}
		}
		s.Library.ReadNow(path)
	}
	if s.base.Err() != nil && !stopped {
		s.log.Info("Der Server endet, die Aufnahme geht nach dem Neustart weiter", "sendung", t.Name)
		return // bleibt „InProgress“ und ist damit beim Start sofort wieder fällig
	}
	if err != nil && !stopped && time.Now().Before(t.EndDate.Time) && t.RetryCount < maxRetries {
		s.log.Error("Aufnahme abgebrochen, neuer Versuch folgt", "sendung", t.Name, "versuch", t.RetryCount+1, "fehler", err)
		_ = s.editTimer(t.ID, func(x *Timer) bool {
			x.Status, x.PrePaddingSeconds, x.StartDate = dto.RecordingStatusNew, 0, dto.At(time.Now().Add(retryAfter))
			x.RetryCount++
			return true
		})
		return
	}
	if size < 0 {
		s.log.Error("Aufnahme gescheitert", "sendung", t.Name, "fehler", err)
		_ = s.deleteTimer(t.ID)
		return
	}
	s.log.Info("Aufnahme fertig", "sendung", t.Name, "datei", filepath.Base(path), "bytes", size, "abgesagt", stopped)
	t.Status, t.RecordingPath = dto.RecordingStatusCompleted, path
	_ = s.changeTimers(func(l []Timer) ([]Timer, bool) { // eine abgesagte ist schon gelöscht und kommt als fertige zurück
		if n := timerIndex(l, t.ID); n >= 0 {
			l[n].Status, l[n].RecordingPath = t.Status, t.RecordingPath
			return l, true
		}
		return append(l, t), true
	})
	s.postProcess(path, postTimeout)
	s.wg.Go(func() {
		select {
		case <-time.After(stillAfter):
			rescue.Do(s.log, "Standbild einer Aufnahme", func() { s.still(path) })
		case <-s.base.Done():
		}
	})
}

// still holt einer fertigen Aufnahme ohne Bild ein Standbild. Ihre NFO sperrt sie gegen Anbieter und damit auch dagegen; im Original
// bleibt sie deshalb meist ohne.
func (s *Service) still(path string) {
	l, err := s.Store.ByPath(s.base, path, store.Load{Images: true})
	if err != nil || len(l) != 1 || l[0].Image(dto.ImageTypePrimary, 0) != nil {
		return
	}
	s.Library.QueueRefresh(l[0].ID, library.RefreshOptions{Images: dto.MetadataRefreshModeFullRefresh})
}

// capture schreibt den Sender in eine Datei, bis die Sendung vorbei ist oder ctx endet. path ist leer, wenn es gar nicht so weit kam.
func (s *Service) capture(ctx context.Context, r *recording, t Timer) (path string, err error) {
	channel, err := s.Store.Item(ctx, s.ChannelID(t.ChannelID))
	if err != nil {
		return "", err
	}
	if channel == nil {
		return "", fmt.Errorf("der Sender: %w", ErrNotFound)
	}
	path, series := s.recordingPath(&t, s.seriesYear(ctx, &t))
	sources, err := s.Sources(ctx, channel)
	if err != nil {
		return "", err
	}
	if len(sources) == 0 {
		return "", fmt.Errorf("der Sender: %w", ErrNotFound)
	}
	l, err := s.OpenStream(ctx, sources[0].OpenToken)
	if err != nil {
		return "", err
	}
	defer s.CloseStream(l.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	s.recordings.mu.Lock()
	path = unique(path, func(p string) bool {
		for _, o := range s.recordings.active {
			if o != r && strings.EqualFold(o.path, p) {
				return true
			}
		}
		return false
	})
	r.path, r.timer.Status = path, dto.RecordingStatusInProgress
	s.recordings.mu.Unlock()
	defer s.Library.PauseWatch(path)()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	end := t.stop()
	s.log.Info("Aufnahme beginnt", "sendung", t.Name, "sender", channel.Name, "datei", path, "minuten", int(time.Until(end).Minutes()))
	if err := s.editTimer(t.ID, func(x *Timer) bool { x.Status = dto.RecordingStatusInProgress; return true }); err != nil {
		return path, err
	}
	run, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	s.wg.Go(func() { // darf die Aufnahme nicht aufhalten
		defer rescue.Log(s.log, "Angaben zu einer Aufnahme")
		s.saveMetadata(run, &t, path, series)
		s.recordingFolders(run)
		s.keepUpTo(run, &t, path, series)
		select {
		case <-time.After(firstRead):
			s.Library.ReadNow(path)
		case <-run.Done():
		}
	})
	q := l.Source()
	ts := strings.HasSuffix(strings.ToLower(q.Container), "ts") || q.Container == "" && l.Shared() // geteilt wird praktisch nur MPEG-TS
	if q.RequiresLooping || !ts || q.Protocol != dto.MediaProtocolFile && q.Protocol != dto.MediaProtocolHttp {
		f.Close()
		err = s.encode(run, &q, path)
	} else {
		err = s.copyStream(run, l, &q, f)
	}
	if run.Err() != nil { // Ende der Sendung oder abgesagt
		return path, nil
	}
	if left := time.Until(end); err == nil && left > cutShort { // Das Original hielte die Aufnahme für fertig.
		err = fmt.Errorf("der Sender endete %d Minuten zu früh", int(left.Minutes()))
	}
	return path, err
}

func (s *Service) copyStream(ctx context.Context, l *LiveStream, q *dto.MediaSourceInfo, f *os.File) error {
	var in io.ReadCloser
	if l.Shared() {
		r, err := l.Open(ctx)
		if err != nil {
			return err
		}
		in = r
	} else {
		res, err := s.request(ctx, http.MethodGet, q.Path, q.RequiredHttpHeaders["User-Agent"])
		if err != nil {
			return err
		}
		in = res.Body
	}
	defer in.Close()
	_, err := io.Copy(f, in)
	return errors.Join(err, f.Close())
}

// encode nimmt mit ffmpeg auf, was sich nicht einfach mitschreiben lässt, etwa HLS oder RTSP (EncodedRecorder). Umgerechnet wird nichts.
func (s *Service) encode(ctx context.Context, q *dto.MediaSourceInfo, path string) error {
	args := []string{"-hide_banner", "-async", "1"}
	flags := ""
	for _, x := range []struct {
		on   bool
		name string
	}{{q.IgnoreDts, "+igndts"}, {q.IgnoreIndex, "+ignidx"}, {q.GenPtsInput, "+genpts"}} {
		if x.on {
			flags += x.name
		}
	}
	if flags != "" {
		args = append(args, "-fflags", flags)
	}
	if q.ReadAtNativeFramerate {
		args = append(args, "-re")
		if s.FFmpegSince != nil && s.FFmpegSince(8) {
			args = append(args, "-readrate_catchup", "100")
		}
	}
	if q.RequiresLooping {
		args = append(args, "-stream_loop", "-1", "-reconnect_at_eof", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2")
	}
	if ua := q.RequiredHttpHeaders["User-Agent"]; ua != "" && q.Protocol == dto.MediaProtocolHttp {
		args = append(args, "-user_agent", strings.NewReplacer("\r", "", "\n", "").Replace(ua))
	}
	args = append(args, "-analyzeduration", "5000000", "-i", cmp.Or(q.EncoderPath, q.Path), "-codec:v:0", "copy", "-fflags", "+genpts", "-map_metadata", "-1", "-threads", strconv.Itoa(max(0, s.Config.Encoding().EncodingThreadCount)),
		"-codec:a:0", "copy", "-sn", "-y", path)
	// Erst höflich beenden, damit die Datei ordentlich schließt.
	cmd := exec.Command(cmp.Or(s.FFmpeg, "ffmpeg"), args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Config.Log, 0o755); err != nil {
		return err
	}
	protocol, err := os.OpenFile(filepath.Join(s.Config.Log, "record-transcode-"+dto.NewID().Dashed()+".txt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer protocol.Close()
	hide := strings.NewReplacer(q.Path, "<"+Host(q.Path)+">")
	fmt.Fprintf(protocol, "%s %s\n\n", cmd.Path, hide.Replace(strings.Join(args, " ")))
	if err := cmd.Start(); err != nil {
		return err
	}
	logged := make(chan struct{})
	go func() {
		defer close(logged)
		defer io.Copy(io.Discard, stderr) // sonst bliebe ffmpeg an voller Leitung hängen
		defer rescue.Log(s.log, "Protokoll einer Aufnahme")
		sc, written := bufio.NewScanner(stderr), 0
		for sc.Scan() {
			if written < 16<<20 { // Adressen von Teilstücken können Zugangsdaten enthalten
				n, _ := fmt.Fprintln(protocol, addresses.ReplaceAllStringFunc(hide.Replace(sc.Text()), func(a string) string { return "<" + Host(a) + ">" }))
				written += n
			}
		}
	}()
	stop := context.AfterFunc(ctx, func() {
		_, _ = io.WriteString(stdin, "q\n")
		select {
		case <-logged:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	})
	defer stop()
	<-logged
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}

// postProcess ruft das eingestellte Programm zu einer fertigen Aufnahme auf. Hängt es, endet es samt allem, was es gestartet hat.
func (s *Service) postProcess(path string, limit time.Duration) {
	c := s.Config.LiveTv()
	if blank(c.RecordingPostProcessor) {
		return
	}
	args := transcode.SplitArgs(c.RecordingPostProcessorArguments) // erst zerlegen, dann einsetzen: Der Titel stammt aus dem Netz
	for n := range args {
		args[n] = strings.NewReplacer("{path}", path, "{Path}", path, "{PATH}", path).Replace(args[n])
	}
	s.log.Info("Nachbearbeitung beginnt", "programm", c.RecordingPostProcessor, "datei", filepath.Base(path))
	ctx, cancel := context.WithTimeout(s.base, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.RecordingPostProcessor, args...)
	cmd.WaitDelay = 10 * time.Second
	probe.OwnGroup(cmd)
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("nach %v beendet", limit)
		}
		s.log.Error("Nachbearbeitung gescheitert", "programm", c.RecordingPostProcessor, "fehler", err)
		return
	}
	s.Library.ReadNow(path)
}

// seriesYear fragt die Anbieter nach dem Jahr einer Serie; es steht im Ordnernamen (FetchInternetMetadata).
func (s *Service) seriesYear(ctx context.Context, t *Timer) *int {
	if !t.IsSeries || len(t.SeriesProviderIDs) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	l, err := s.Library.Search(ctx, library.SearchQuery{Lookup: metadata.Lookup{Kind: dto.BaseItemKindSeries, Name: t.Name, ProviderIDs: t.SeriesProviderIDs}})
	if err != nil || len(l) == 0 {
		return nil
	}
	return l[0].ProductionYear
}

// RecordingFolders sind die Aufnahmeordner, die es gibt.
func (s *Service) RecordingFolders() (l []dto.VirtualFolderInfo) {
	c, def := s.Config.LiveTv(), s.defaultPath()
	add := func(path, name string, typ dto.CollectionTypeOptions) {
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return
		}
		f := dto.VirtualFolderInfo{Name: name, Locations: []string{path}}
		if typ != "" {
			f.CollectionType = &typ
		}
		l = append(l, f)
	}
	add(def, "Recordings", "")
	for _, x := range []struct {
		path, name string
		typ        dto.CollectionTypeOptions
	}{{c.MovieRecordingPath, "Recorded Movies", dto.CollectionTypeOptionsMovies}, {c.SeriesRecordingPath, "Recorded Shows", dto.CollectionTypeOptionsTvshows}} {
		if !blank(x.path) && !strings.EqualFold(filepath.Clean(x.path), def) {
			add(filepath.Clean(x.path), x.name, x.typ)
		}
	}
	return l
}

// recordingFolders macht aus den Aufnahmeordnern Bibliotheken und nimmt wieder heraus, was früher einer war (CreateRecordingFolders).
func (s *Service) recordingFolders(ctx context.Context) {
	s.recordings.folders.Lock()
	defer s.recordings.folders.Unlock()
	defer rescue.Log(s.log, "Eintragen der Aufnahmeordner")
	if err := s.syncFolders(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("Aufnahmeordner nicht als Bibliothek eingetragen", "fehler", err)
	}
}

func (s *Service) syncFolders(ctx context.Context) error {
	libs, err := s.Config.Libraries()
	if err != nil {
		return err
	}
	known := func(path string) bool {
		return slices.ContainsFunc(libs, func(l config.Library) bool {
			return slices.ContainsFunc(l.Locations, func(p string) bool { return filepath.Clean(p) == path })
		})
	}
	var current, added, removed []string
	resume := func() {}
	pause := func() {
		if len(added)+len(removed) == 0 {
			resume = s.Library.PauseWatch(s.Config.Paths.Libraries())
		}
	}
	defer func() { resume() }()
	for _, f := range s.RecordingFolders() {
		p := f.Locations[0]
		current = append(current, p)
		if known(p) {
			continue
		}
		pause()
		o := config.DefaultLibraryOptions()
		o.PathInfos = []dto.MediaPathInfo{{Path: p}}
		if _, err := s.Config.AddLibrary(f.Name, dto.V(f.CollectionType), o); err != nil {
			return err
		}
		added = append(added, p)
	}
	for _, p := range s.Config.LiveTv().MediaLocationsCreated {
		if slices.Contains(current, p) {
			continue
		}
		pause()
		removed = append(removed, p)
		for _, l := range libs {
			if !slices.ContainsFunc(l.Locations, func(x string) bool { return strings.EqualFold(x, p) }) {
				continue
			}
			if len(l.Locations) == 1 {
				err = s.Config.RemoveLibrary(l.Name)
			} else {
				err = s.Config.RemovePath(l.Name, p)
			}
			if err != nil {
				return err
			}
		}
	}
	if len(added)+len(removed) == 0 {
		return nil
	}
	if err := s.edit(func(c *dto.LiveTvOptions) error {
		c.MediaLocationsCreated = slices.DeleteFunc(append(c.MediaLocationsCreated, added...), func(p string) bool { return slices.Contains(removed, p) })
		slices.Sort(c.MediaLocationsCreated)
		c.MediaLocationsCreated = slices.Compact(c.MediaLocationsCreated)
		return nil
	}); err != nil {
		return err
	}
	if err := s.Library.ScanTop(ctx); err != nil {
		return err
	}
	s.Library.ReadNow(added...)
	return nil
}

// keepUpTo löscht die ältesten Aufnahmen einer Serie, wenn nur eine bestimmte Zahl bleiben soll (EnforceKeepUpTo). Die laufende zählt mit.
func (s *Service) keepUpTo(ctx context.Context, t *Timer, current, series string) {
	if blank(t.SeriesTimerID) || series == "" {
		return
	}
	st, ok := s.SeriesTimer(t.SeriesTimerID)
	if !ok || st.KeepUpTo <= 0 {
		return
	}
	s.recordings.keep.Lock()
	defer s.recordings.keep.Unlock()
	exists := func(p string) bool { x, err := os.Stat(p); return err == nil && x.Mode().IsRegular() }
	old := slices.DeleteFunc(s.allTimers(), func(x Timer) bool {
		return x.Status != dto.RecordingStatusCompleted || !strings.EqualFold(x.SeriesTimerID, st.ID) || x.RecordingPath == "" || x.RecordingPath == current || !exists(x.RecordingPath)
	})
	slices.SortFunc(old, func(a, b Timer) int { return b.EndDate.Compare(a.EndDate.Time) })
	remove := func(path string, items ...*store.Item) error {
		if len(items) > 0 {
			return s.Library.Delete(ctx, library.DeleteOptions{Files: true}, items...)
		}
		return os.Remove(path)
	}
	for _, x := range old[min(st.KeepUpTo-1, len(old)):] {
		l, err := s.Store.ByPath(ctx, x.RecordingPath, store.Load{})
		if err == nil {
			err = remove(x.RecordingPath, l...)
		}
		if err != nil {
			s.log.Error("Alte Aufnahme nicht gelöscht", "datei", filepath.Base(x.RecordingPath), "fehler", err)
			continue
		}
		s.log.Info("Alte Aufnahme gelöscht", "datei", filepath.Base(x.RecordingPath), "behalten", st.KeepUpTo)
		_ = s.deleteTimer(x.ID)
	}
	f, err := s.Store.ByPath(ctx, series, store.Load{})
	if err != nil || len(f) == 0 {
		return
	}
	l, _, err := s.Store.Find(ctx, &store.Query{AncestorIDs: []dto.ID{f[0].ID}, IsVirtual: dto.P(false), IsFolder: dto.P(false), OrderBy: []store.Order{{By: dto.ItemSortByDateCreated, Desc: true}}}, store.Load{})
	if err != nil {
		return
	}
	l = slices.DeleteFunc(l, func(i *store.Item) bool { return i.Path == current || !exists(i.Path) })
	for _, i := range l[min(st.KeepUpTo-1, len(l)):] {
		if err := remove(i.Path, i); err != nil {
			s.log.Error("Alte Folge nicht gelöscht", "datei", filepath.Base(i.Path), "fehler", err)
		}
	}
}
