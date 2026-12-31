package transcode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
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
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// Job ist ein laufender ffmpeg-Prozess (TranscodingJob).
type Job struct {
	ID            string
	Type          JobType
	Path          string // Playlist oder Ausgabedatei
	PlaySessionID string
	LiveStreamID  string
	DeviceID      string
	Source        *Source

	owner *owner
	log   *slog.Logger
	done  chan struct{} // geschlossen, sobald ffmpeg beendet ist

	mu          sync.Mutex
	proc        *os.Process
	stdin       io.WriteCloser
	active      int
	exitCode    int
	paused      bool
	stopped     bool
	timer       *time.Timer
	timeout     time.Duration
	lastPing    time.Time
	served      map[int]int64 // Ende (Ticks) je ausgeliefertem Segment
	downloaded  int64         // Bytes, nur progressiv
	downloadPos int64
	position    int64
	transcoded  *int64
}

func (j *Job) exited() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func (j *Job) activeRequests() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.active
}

func (j *Job) addActive(n int) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.active += n
	return j.active
}

// segmentServed ist ReportSegmentDownloaded samt Fortschreiben der Abrufstelle.
func (j *Job) segmentServed(index int, end int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.downloadPos = max(j.downloadPos, end)
	if index >= 0 {
		if j.served == nil {
			j.served = map[int]int64{}
		}
		j.served[index] = end
	}
}

// highestServed ist GetHighestServedSegmentIndexEndingAtOrBefore; -1, wenn es keines gibt.
func (j *Job) highestServed(pos int64) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	best := -1
	for i, end := range j.served {
		if end <= pos {
			best = max(best, i)
		}
	}
	return best
}

func (j *Job) addDownloaded(n int) {
	j.mu.Lock()
	j.downloaded += int64(n)
	j.mu.Unlock()
}

// waitIdle ist WaitForActiveTranscodingRequests.
func waitIdle(ctx context.Context, j *Job) error {
	for j != nil && j.activeRequests() > 0 {
		if err := sleep(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// send schreibt eine Taste an ffmpeg; j.mu muss gehalten sein.
func (j *Job) send(s string) {
	if j.stdin == nil {
		return
	}
	if _, err := io.WriteString(j.stdin, s); err != nil && !j.exited() {
		j.log.Debug("ffmpeg nimmt keine Eingabe an", "fehler", err)
	}
}

// pause hält ffmpeg an oder lässt es weiterlaufen. Ohne Taste „p“ (nur jellyfin-ffmpeg) dient „c“, das bis 6.1 anhält.
func (j *Job) pause(on, pauseKey bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.paused == on || j.stopped {
		return
	}
	key := map[bool]map[bool]string{true: {true: "p", false: "u"}, false: {true: "c", false: "\n"}}[pauseKey][on]
	j.send(key)
	j.paused = on
}

// stop beendet ffmpeg: erst „q“, nach fünf Sekunden hart. Kehrt zurück, wenn der Prozess weg ist.
func (j *Job) stop(pauseKey bool) {
	j.pause(false, pauseKey)
	j.mu.Lock()
	if !j.stopped {
		j.stopped = true
		j.send("q\n")
	}
	p := j.proc
	j.mu.Unlock()
	if p == nil {
		return
	}
	select {
	case <-j.done:
	case <-time.After(5 * time.Second):
		j.log.Info("ffmpeg reagiert nicht und wird abgeschossen", "pfad", j.Path)
		_ = p.Kill()
		<-j.done
	}
}

// Manager ist der TranscodeManager.
type Manager struct {
	d   *Deps
	log *slog.Logger

	mu    sync.Mutex
	jobs  []*Job
	locks map[string]*pathLock
	// starting sind zugelassene Läufe, deren ffmpeg noch nicht läuft
	starting map[*owner]bool
	bg       sync.WaitGroup

	hlsPing, progressivePing, deleteDelay time.Duration // in Tests kürzer
}

type pathLock struct {
	ch   chan struct{}
	refs int
}

func newManager(d *Deps, log *slog.Logger) *Manager {
	return &Manager{d: d, log: log, locks: map[string]*pathLock{}, starting: map[*owner]bool{}, hlsPing: time.Minute,
		progressivePing: 10 * time.Second, deleteDelay: 1500 * time.Millisecond}
}

// owner ist, wem ein Lauf angerechnet wird.
type owner struct{ user, device, address string }

// So viele Umwandlungen laufen höchstens gleichzeitig. Angemeldete stoßen im Alltag nie daran; ein verbundener Server zählt mit allen seinen
// Zuschauern als ein Benutzer. Ohne Anmeldung lässt das Original nur /stream zu, und Clients schicken ihren Zugang auch dort mit.
const (
	maxPerDevice     = 6
	maxPerUser       = 40
	maxPerAddress    = 2
	maxWithoutSignIn = 6
)

var errBusy = errors.New("zu viele Umwandlungen gleichzeitig")

// admit lässt einen Lauf zu oder liefert errBusy. Vorher weicht der Lauf desselben Geräts, ohne Anmeldung derselben Adresse, der am längsten nicht mehr
// abgerufen wurde und gerade keinen Leser hat; braucht ihn doch noch jemand, startet er neu. Nach dem Start ist started aufzurufen.
func (m *Manager) admit(o *owner) error {
	m.mu.Lock()
	var idle *Job
	var since time.Time
	user, same := 0, 0
	count := func(x *owner) (mine bool) {
		if x == nil || x.user != o.user {
			return false
		}
		user++
		if mine = o.user == "" && x.address == o.address || o.user != "" && o.device != "" && eq(x.device, o.device); mine {
			same++
		}
		return mine
	}
	for x := range m.starting {
		count(x)
	}
	for _, j := range m.jobs {
		if j.exited() || !count(j.owner) {
			continue
		}
		j.mu.Lock()
		if j.active <= 0 && (idle == nil || j.lastPing.Before(since)) {
			idle, since = j, j.lastPing
		}
		j.mu.Unlock()
	}
	most, each := maxPerUser, maxPerDevice
	if o.user == "" {
		most, each = maxWithoutSignIn, maxPerAddress
	}
	full := user >= most || same >= each
	if full && idle == nil {
		m.mu.Unlock()
		return errBusy
	}
	if full {
		m.jobs = slices.DeleteFunc(slices.Clone(m.jobs), func(j *Job) bool { return j == idle })
	}
	m.starting[o] = true
	m.mu.Unlock()
	if full {
		m.log.Info("Eine nicht mehr abgerufene Umwandlung weicht einer neuen", "job", idle.ID)
		m.kill(idle, true, true)
	}
	return nil
}

func (m *Manager) started(o *owner) {
	m.mu.Lock()
	delete(m.starting, o)
	m.mu.Unlock()
}

// lock sperrt einen Ausgabepfad.
func (m *Manager) lock(ctx context.Context, path string) (func(), error) {
	m.mu.Lock()
	l := m.locks[path]
	if l == nil {
		l = &pathLock{ch: make(chan struct{}, 1)}
		m.locks[path] = l
	}
	l.refs++
	m.mu.Unlock()
	release := func() {
		m.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(m.locks, path)
		}
		m.mu.Unlock()
	}
	select {
	case l.ch <- struct{}{}:
		return sync.OnceFunc(func() { <-l.ch; release() }), nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

func (m *Manager) find(match func(*Job) bool) []*Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Job
	for _, j := range m.jobs {
		if match(j) {
			out = append(out, j)
		}
	}
	return out
}

func (m *Manager) byPath(path string, t JobType) *Job {
	for _, j := range m.find(func(j *Job) bool { return j.Type == t && eq(j.Path, path) }) {
		return j
	}
	return nil
}

func (m *Manager) bySession(playSessionID string) *Job {
	if strings.TrimSpace(playSessionID) == "" {
		return nil
	}
	for _, j := range m.find(func(j *Job) bool { return eq(j.PlaySessionID, playSessionID) }) {
		return j
	}
	return nil
}

// Active meldet, ob es zu einer Wiedergabe eine Umwandlung gibt (GetTranscodingJob). Eine schon fertige zählt mit, solange ihre Dateien noch
// abgerufen werden.
func (m *Manager) Active(playSessionID string) bool { return m.bySession(playSessionID) != nil }

// begin ist OnTranscodeBeginRequest: meldet eine Anfrage beim Lauf an.
func (m *Manager) begin(path string, t JobType) *Job {
	j := m.byPath(path, t)
	if j == nil {
		return nil
	}
	j.addActive(1)
	if j.PlaySessionID == "" || j.Type == Progressive {
		j.mu.Lock()
		if j.timer != nil {
			j.timer.Stop()
		}
		j.mu.Unlock()
	}
	return j
}

// end ist OnTranscodeEndRequest.
func (m *Manager) end(j *Job) {
	if j != nil && j.addActive(-1) <= 0 {
		m.ping(j, false)
	}
}

// Ping hält die Läufe einer Wiedergabe am Leben.
func (m *Manager) Ping(playSessionID string) {
	if strings.TrimSpace(playSessionID) == "" {
		return
	}
	for _, j := range m.find(func(j *Job) bool { return eq(j.PlaySessionID, playSessionID) }) {
		m.ping(j, true)
	}
}

// ping stellt die Frist neu, nach der ein Lauf samt Dateien verschwindet. Anders als im Original gilt sie auch für fertige Läufe,
// deren Dateien dort bis zum nächsten Start liegen bleiben, wenn der Client sein Ende nicht meldet.
func (m *Manager) ping(j *Job, checkIn bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.timer != nil {
		j.timer.Stop()
	}
	if j.stopped {
		return
	}
	j.timeout, j.lastPing = m.hlsPing, time.Now()
	if j.Type == Progressive {
		j.timeout = m.progressivePing
		if checkIn && (j.timer == nil || j.active > 0) {
			return // läuft, solange gelesen wird
		}
	}
	j.timer = time.AfterFunc(j.timeout, func() { m.expired(j) })
}

func (m *Manager) expired(j *Job) {
	defer rescue.Log(m.log, "Beenden einer Umwandlung")
	j.mu.Lock()
	if left := j.timeout - time.Since(j.lastPing); left > 0 && j.Type != Progressive && !j.stopped {
		j.timer = time.AfterFunc(left, func() { m.expired(j) })
		j.mu.Unlock()
		return
	}
	j.mu.Unlock()
	m.log.Info("Transkodierung wird nicht mehr abgerufen und beendet", "job", j.ID)
	m.kill(j, true, true)
}

// Stop beendet die Läufe einer Wiedergabe, ohne Wiedergabe-ID alle des Geräts, und löscht ihre Dateien.
func (m *Manager) Stop(deviceID, playSessionID string) { m.killAll(deviceID, playSessionID, "") }

// killAll ist Stop, lässt aber stehen, was unter dem Ziel keep schon erzeugt ist.
func (m *Manager) killAll(deviceID, playSessionID, keep string) {
	var wg sync.WaitGroup
	for _, j := range m.find(func(j *Job) bool {
		if strings.TrimSpace(playSessionID) == "" {
			return eq(j.DeviceID, deviceID)
		}
		return eq(j.PlaySessionID, playSessionID)
	}) {
		wg.Go(func() { rescue.Do(m.log, "Beenden einer Umwandlung", func() { m.kill(j, false, j.Path != keep) }) })
	}
	wg.Wait()
}

// Close beendet alle Läufe und wartet auf das Aufräumen.
func (m *Manager) Close() {
	var wg sync.WaitGroup
	for _, j := range m.find(func(*Job) bool { return true }) {
		wg.Go(func() { rescue.Do(m.log, "Beenden einer Umwandlung", func() { m.kill(j, true, true) }) })
	}
	wg.Wait()
	m.bg.Wait()
}

func (m *Manager) remove(j *Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.jobs {
		if x == j {
			m.jobs = append(m.jobs[:i:i], m.jobs[i+1:]...)
			return
		}
	}
}

func (m *Manager) kill(j *Job, closeLive, del bool) {
	j.mu.Lock()
	if j.timer != nil {
		j.timer.Stop()
	}
	j.mu.Unlock()
	m.remove(j)
	j.stop(m.d.Caps.PauseKey())
	if del {
		m.bg.Go(func() {
			defer rescue.Log(m.log, "Löschen einer Umwandlung")
			time.Sleep(m.deleteDelay) // wer noch liest, darf zu Ende lesen
			m.deleteOutput(j)
		})
	}
	if closeLive && j.LiveStreamID != "" && m.d.CloseLive != nil {
		m.d.CloseLive(j.LiveStreamID, j.PlaySessionID)
	}
}

// deleteOutput löscht, was der Lauf erzeugt hat, sofern inzwischen kein neuer mit demselben Ziel läuft.
func (m *Manager) deleteOutput(j *Job) {
	if m.byPath(j.Path, j.Type) != nil {
		return
	}
	paths := []string{j.Path}
	if j.Type != Progressive {
		paths = outputFiles(j.Path)
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.log.Error("Transkodierte Datei nicht gelöscht", "pfad", p, "fehler", err)
		}
	}
}

// outputFiles listet Playlist und Segmente eines HLS-Laufs.
func outputFiles(playlist string) []string {
	dir, name := filepath.Dir(playlist), filepath.Base(trimExt(playlist))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && contains(e.Name(), name) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// segmentIndex liest die Nummer aus einem Segmentnamen.
func segmentIndex(file, playlist string) (int, bool) {
	rest, ok := strings.CutPrefix(trimExt(filepath.Base(file)), filepath.Base(trimExt(playlist)))
	n, err := strconv.Atoi(rest)
	return n, ok && err == nil
}

// lastSegment ist GetLastTranscodingFile: das zuletzt geschriebene Segment.
func lastSegment(playlist, ext string) string {
	best, newest := "", time.Time{}
	for _, f := range outputFiles(playlist) {
		if !eq(filepath.Ext(f), ext) {
			continue
		}
		if i, err := os.Stat(f); err == nil && (best == "" || i.ModTime().After(newest)) {
			best, newest = f, i.ModTime()
		}
	}
	return best
}

// Fortschritt aus der Statuszeile von ffmpeg

var (
	fpsRE     = regexp.MustCompile(`(?i)\bfps=\s*([0-9.]+)`)
	timeRE    = regexp.MustCompile(`(?i)\btime=([0-9]+):([0-9]{2}):([0-9]{2}(?:\.[0-9]+)?)`)
	sizeRE    = regexp.MustCompile(`(?i)\bsize=\s*([0-9]+)ki?b\b`)
	bitrateRE = regexp.MustCompile(`(?i)\bbitrate=\s*([0-9.]+)kbits/s`)
)

type progress struct {
	fps, percent *float64
	position     *int64
	bytes        *int64
	bitrate      *int
}

func parseProgress(line string, start int64, runtime *int64) (progress, bool) {
	var p progress
	num := func(re *regexp.Regexp) *float64 {
		if m := re.FindStringSubmatch(line); m != nil {
			return parseFloat(m[1])
		}
		return nil
	}
	p.fps = num(fpsRE)
	if m := timeRE.FindStringSubmatch(line); m != nil && runtime != nil && *runtime > 0 {
		h, mi, s := parseFloat(m[1]), parseFloat(m[2]), parseFloat(m[3])
		if h != nil && mi != nil && s != nil && *h < 1e6 {
			pos := start + int64(((*h*60+*mi)*60+*s)*float64(dto.TicksPerSecond))
			p.position = &pos
			p.percent = dto.P(100 * float64(pos) / float64(*runtime))
		}
	}
	if p.fps == nil && p.percent == nil {
		return p, false
	}
	if n := num(sizeRE); n != nil {
		p.bytes = dto.P(int64(*n) * 1024)
	}
	if n := num(bitrateRE); n != nil {
		p.bitrate = dto.P(clamp32(int64(math.Ceil(*n * 1024))))
	}
	return p, true
}

func (m *Manager) report(j *Job, st *State, p progress) {
	if p.position != nil {
		j.mu.Lock()
		j.position, j.transcoded = *p.position, p.bytes
		j.mu.Unlock()
	}
	if j.DeviceID == "" || m.d.Report == nil {
		return
	}
	w, h := st.outputSize()
	rate := st.totalOutputBitrate()
	info := &dto.TranscodingInfo{Bitrate: some(p.bitrate, &rate), AudioCodec: st.actualAudioCodec(), VideoCodec: st.actualVideoCodec(),
		Container: st.OutputContainer, Framerate: p.fps, CompletionPercentage: p.percent, Width: w, Height: h,
		AudioChannels: st.OutputAudioChannels, IsAudioDirect: st.copyAudio(), IsVideoDirect: st.copyVideo(),
		HardwareAccelerationType: dto.NonZero(m.d.Options().HardwareAccelerationType), TranscodeReasons: st.TranscodeReasons()}
	m.d.Report(j.DeviceID, info)
}

// Protokoll

// redactor entfernt Zugangsdaten entfernter Quellen (Adresse, Kopfzeilen) aus Protokollen.
func redactor(st *State) *strings.Replacer {
	var pairs []string
	for _, p := range []string{st.MediaPath, st.MediaSource.Path, st.MediaSource.EncoderPath} {
		if u, err := url.Parse(p); err == nil && u.Host != "" && u.Scheme != "" {
			short := u.Scheme + "://" + u.Host + "/…"
			pairs = append(pairs, p, short, esc(p), short)
		}
	}
	for _, v := range st.RemoteHTTPHeader {
		if len(v) > 3 {
			pairs = append(pairs, v, "…", headerValue(v), "…")
		}
	}
	return strings.NewReplacer(pairs...)
}

var unsafeRE = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// openLog legt die Protokolldatei an: Quelle als JSON, Aufruf, danach die Ausgabe von ffmpeg.
func (m *Manager) openLog(st *State, args string, red *strings.Replacer) (io.WriteCloser, error) {
	prefix := "FFmpeg.Transcode-"
	switch {
	case st.IsVideoRequest && st.copyVideo() && !st.copyAudio():
		prefix = "FFmpeg.DirectStream-"
	case st.copyAudio() && (!st.IsVideoRequest || st.copyVideo()):
		prefix = "FFmpeg.Remux-"
	}
	id := unsafeRE.ReplaceAllString(st.Req.MediaSourceID, "")
	id = id[:min(len(id), 64)]
	if err := os.MkdirAll(m.d.LogDir, 0o755); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%s%s_%s_%s.log", prefix, time.Now().Format("2006-01-02_15-04-05"), id, dto.NewID().String()[:8])
	f, err := os.OpenFile(filepath.Join(m.d.LogDir, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o640)
	if err != nil {
		return nil, err
	}
	src := *st.MediaSource
	src.RequiredHttpHeaders = nil
	b, err := json.Marshal(&src)
	if err == nil {
		_, err = f.WriteString(red.Replace(string(b)) + "\n\n" + m.d.FFmpeg + " " + red.Replace(args) + "\n\n")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

const (
	maxLogLine = 64 << 10
	maxLogSize = 64 << 20
)

// splitLines trennt bei \n und \r, denn die Statuszeile endet nur mit \r. Überlange Zeilen werden geteilt.
func splitLines(data []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if len(data) >= maxLogLine || eof && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (m *Manager) copyLog(j *Job, st *State, r io.Reader, w io.Writer, red *strings.Replacer) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 2*maxLogLine)
	sc.Split(splitLines)
	written := 0
	for sc.Scan() {
		line := sc.Text()
		if p, ok := parseProgress(line, st.startTicks(), st.RunTimeTicks); ok {
			m.report(j, st, p)
		}
		if line != "" && written < maxLogSize {
			n, _ := io.WriteString(w, red.Replace(line)+"\n")
			written += n
		}
	}
	_, _ = io.Copy(io.Discard, r) // sonst bliebe ffmpeg an voller Leitung hängen
}

// start ist StartFfMpeg. Der Lauf hängt nicht an ctx; ctx begrenzt nur das Warten auf die erste Datei. Bei Erfolg ist die Anfrage
// beim Job angemeldet und muss mit end abgemeldet werden.
func (m *Manager) start(ctx context.Context, st *State, src *Source, o *owner, env []string, args, path string) (*Job, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	red := redactor(st)
	cmd := exec.Command(m.d.FFmpeg, SplitArgs(args)...)
	cmd.Env = append(os.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = pw
	logFile, err := m.openLog(st, args, red)
	if err != nil {
		pr.Close()
		pw.Close()
		return nil, err
	}
	j := &Job{ID: dto.NewID().String(), Type: st.Type, Path: path, PlaySessionID: st.Req.PlaySessionID,
		LiveStreamID: st.MediaSource.LiveStreamId, DeviceID: st.Req.DeviceID, Source: src, owner: o, log: m.log, done: make(chan struct{}),
		active: 1, stdin: stdin}
	m.log.Info("ffmpeg startet", "job", j.ID, "aufruf", red.Replace(args))
	err = cmd.Start()
	pw.Close()
	if err != nil {
		pr.Close()
		logFile.Close()
		if m.d.Report != nil && j.DeviceID != "" {
			m.d.Report(j.DeviceID, nil)
		}
		return nil, fmt.Errorf("ffmpeg startet nicht: %w", err)
	}
	j.proc = cmd.Process
	m.mu.Lock()
	m.jobs = append(m.jobs, j)
	delete(m.starting, o)
	m.mu.Unlock()
	m.report(j, st, progress{})

	m.bg.Go(func() {
		defer rescue.Log(m.log, "Ende einer Umwandlung")
		defer m.release(st)
		rescue.Do(m.log, "Protokoll einer Umwandlung", func() { m.copyLog(j, st, pr, logFile, red) })
		_, _ = io.Copy(io.Discard, pr) // nach einem Absturz liest sonst niemand mehr, und ffmpeg bliebe stehen
		pr.Close()
		logFile.Close()
		_ = cmd.Wait()
		j.mu.Lock()
		j.exitCode = cmd.ProcessState.ExitCode()
		j.mu.Unlock()
		close(j.done)
		m.report(j, st, progress{})
		if j.exitCode != 0 {
			m.log.Error("ffmpeg endete mit Fehler", "job", j.ID, "code", j.exitCode)
		} else {
			m.log.Info("ffmpeg ist fertig", "job", j.ID)
		}
	})

	target := path
	if st.WaitForPath != "" {
		target = st.WaitForPath
	}
	for !fileExists(target) && !j.exited() {
		select {
		case <-j.done:
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			m.end(j)
			return nil, ctx.Err()
		}
	}
	if st.IsInputVideo && st.Type == Progressive && !j.exited() {
		d := time.Second // Vorsprung, damit der Anfang nicht stockt
		if st.ReadNative {
			d += 1500 * time.Millisecond
		}
		select {
		case <-j.done:
		case <-time.After(d):
		case <-ctx.Done():
			m.end(j)
			return nil, ctx.Err()
		}
	}
	if j.exited() {
		if j.exitCode != 0 && !j.wasStopped() {
			m.kill(j, false, true)
			return nil, fmt.Errorf("ffmpeg endete mit Code %d", j.exitCode)
		}
		return j, nil
	}
	m.watch(j, st)
	return j, nil
}

func (j *Job) wasStopped() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stopped
}

// release schließt einen Live-Stream, der nur für diese Anfrage geöffnet wurde.
func (m *Manager) release(st *State) {
	s := st.MediaSource
	if s != nil && s.RequiresClosing && st.Req.LiveStreamID == "" && s.LiveStreamId != "" && m.d.CloseLive != nil {
		m.d.CloseLive(s.LiveStreamId, st.Req.PlaySessionID)
	}
}

// watch startet Drosselung und Aufräumen alter Segmente, beides erst ab fünf Minuten Laufzeit.
func (m *Manager) watch(j *Job, st *State) {
	if !st.IsInputVideo || st.RunTimeTicks == nil || *st.RunTimeTicks < 300*dto.TicksPerSecond {
		return
	}
	caps := m.d.Caps
	throttle := st.InputProtocol == dto.MediaProtocolFile && st.VideoType == dto.VideoTypeVideoFile &&
		(caps.PauseKey() || !caps.Version().AtLeast(ver(6, 1, 1)))
	clean := st.Type == Hls && (st.InputProtocol == dto.MediaProtocolFile || st.InputProtocol == dto.MediaProtocolHttp)
	if !throttle && !clean {
		return
	}
	m.bg.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for n := 1; ; n++ {
			select {
			case <-j.done:
				return
			case <-tick.C:
			}
			rescue.Do(m.log, "Drosseln und Aufräumen", func() {
				o := m.d.Options()
				if throttle {
					j.pause(o.EnableThrottling && j.tooFarAhead(int64(max(o.ThrottleDelaySeconds, 60))), caps.PauseKey())
				}
				if clean && n%4 == 0 && o.EnableSegmentDeletion {
					m.cleanSegments(j, int64(max(o.SegmentKeepSeconds, 20)))
				}
			})
		}
	})
}

// tooFarAhead ist IsThrottleAllowed.
func (j *Job) tooFarAhead(threshold int64) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	gap := threshold * dto.TicksPerSecond
	if j.position <= 0 {
		return false
	}
	if j.downloadPos > 0 {
		return j.position-j.downloadPos >= gap
	}
	if j.downloaded > 0 {
		n := int64(0)
		if j.transcoded != nil {
			n = *j.transcoded
		} else if i, err := os.Stat(j.Path); err == nil {
			n = i.Size()
		} else {
			return false
		}
		return float64(n-j.downloaded) >= float64(n)*float64(gap)/float64(j.position)
	}
	return false
}

// cleanSegments löscht abgerufene Segmente, die mehr als keep Sekunden hinter der Abrufstelle liegen.
func (m *Manager) cleanSegments(j *Job, keep int64) {
	j.mu.Lock()
	pos := j.downloadPos
	j.mu.Unlock()
	if pos <= keep*dto.TicksPerSecond {
		return
	}
	last := j.highestServed(pos - keep*dto.TicksPerSecond)
	if last <= 0 {
		return
	}
	for _, f := range outputFiles(j.Path) {
		if n, ok := segmentIndex(f, j.Path); ok && n >= 0 && n <= last {
			if err := os.Remove(f); err != nil {
				m.log.Debug("Segment nicht gelöscht", "pfad", f, "fehler", err)
			}
		}
	}
}

// Transcode-Ordner

const marker = ".jellyfin-transcode"

// prepareDir legt den Ordner samt Markierung an. Trägt er eine andere Markierung des Originals (Daten, Konfiguration …), ist er tabu.
func prepareDir(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("transcode-Ordner %q ist kein vollständiger Pfad", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil {
		return err
	} else if err := config.Foreign(real, true, "transcode"); err != nil { // auch darunter: Hier wird aufgeräumt
		return fmt.Errorf("transcode-Ordner: %w", err)
	}
	if !fileExists(filepath.Join(dir, marker)) {
		return os.WriteFile(filepath.Join(dir, marker), nil, 0o644)
	}
	return nil
}

// clearDir ist DeleteEncodedMediaCache: löscht beim Start alle Dateien, die vom letzten Mal übrig sind. Ordner bleiben stehen, auch dir selbst
// und Verweise auf andere Ordner; was hinter solchen Verweisen liegt, rührt es nicht an.
func (m *Manager) clearDir(dir string) {
	real, err := filepath.EvalSymlinks(dir) // WalkDir hielte einen Verweis für eine Datei
	if err != nil {
		m.log.Error("Alte Transkodierungen nicht gelöscht", "ordner", dir, "fehler", err)
		return
	}
	_ = filepath.WalkDir(real, func(p string, e os.DirEntry, err error) error {
		if err == nil && (e.IsDir() || e.Name() == marker) {
			return nil
		}
		if err == nil && e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				return nil
			}
		}
		if err == nil {
			err = os.Remove(p)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			m.log.Error("Alte Transkodierung nicht gelöscht", "pfad", p, "fehler", err)
		}
		return nil // der Rest soll trotzdem weg
	})
}
