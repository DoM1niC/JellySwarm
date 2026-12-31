package transcode

import (
	"bufio"
	"context"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// hlsSession liest eine Anfrage an main, live oder ein Segment. Den Parameter container kennt nur live; sonst darf er alles
// enthalten, denn /universal reicht seine langen Listen durch.
func (s *Service) hlsSession(r *http.Request, itemID dto.ID, audio, live bool, adjust func(*Request, *binder) error) (*session, error) {
	q, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	known := q
	if !live {
		known = q.without("container")
	}
	req, err := parseRequest(known, itemID, dto.SubtitleDeliveryMethodExternal, dto.EncodingContextStreaming)
	if err != nil {
		return nil, err
	}
	if audio {
		req.AlwaysBurnInSubtitleWhenTranscoding = false
	}
	if adjust != nil {
		if err := adjust(req, &binder{q: q}); err != nil {
			return nil, err
		}
	}
	// ffmpeg schreibt nur diese beiden; alles andere ergäbe Dateien, die niemand abholt
	if c := req.SegmentContainer; c != "" && !eqAny(c, "ts", "mp4") {
		return nil, badRequest("segmentContainer")
	}
	req.SegmentContainer = strings.ToLower(req.SegmentContainer)
	return s.open(r, req, q, Hls, !audio)
}

// ServeMain liefert main.m3u8 mit allen Segmenten, bevor es sie gibt.
func (s *Service) ServeMain(w http.ResponseWriter, r *http.Request, itemID dto.ID, audio bool) {
	x, err := s.hlsSession(r, itemID, audio, false, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st := x.st
	defer s.release(st)
	length := st.segmentLength() * 1000
	// Bei krummer Bildrate liegen die Schlüsselbilder etwas weiter auseinander
	if fps := val(st.targetFramerate()); !st.copyVideo() && math.Abs(fps-math.Floor(fps+0.001)) > 0.001 {
		length = int(math.Ceil(float64(length) * (math.Ceil(fps) / fps)))
	}
	segments, err := s.segments(r.Context(), x, length)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mimePlaylist)
	if head(r) {
		return
	}
	if err := writeMainPlaylist(w, segments, length, st.Req.SegmentContainer, rawQuery(r)); err != nil {
		s.log.Debug("Playlist nicht zugestellt", "fehler", err)
	}
}

func (s *Service) segments(ctx context.Context, x *session, length int) ([]int64, error) {
	st := x.st
	if st.copyVideo() && st.Req.MediaSourceID != "" && s.d.Keyframes != nil &&
		extractionAllowed(st.MediaPath, x.h.o.AllowOnDemandMetadataBasedKeyframeExtractionForExtensions) {
		keys, total, err := s.d.Keyframes(ctx, x.src)
		if err == nil && (len(keys) > 0 || total > 0) {
			return computeSegments(keys, total, length), nil
		}
		if err != nil {
			s.log.Warn("Schlüsselbilder nicht lesbar, Segmente werden gleich lang", "fehler", err)
		}
	}
	segments, err := equalSegments(length, val(st.RunTimeTicks))
	if err != nil {
		return nil, badRequest("%v", err)
	}
	return segments, nil
}

// ServeLive startet eine fortlaufende Wiedergabe und liefert die Playlist, die ffmpeg selbst schreibt.
func (s *Service) ServeLive(w http.ResponseWriter, r *http.Request, itemID dto.ID) {
	x, err := s.hlsSession(r, itemID, false, true, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	text, err := s.live(r.Context(), x)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mimePlaylist)
	_, _ = io.WriteString(w, text)
}

func (s *Service) live(ctx context.Context, x *session) (string, error) {
	path := trimExt(x.st.OutputFilePath) + ".m3u8"
	unlock, err := s.lock(ctx, path)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Clients fragen erneut, wenn ihnen der Anfang zu lange dauert. Anders als im Original beginnt dann nicht alles von vorn: Sie warten auf den Lauf,
	// den es schon gibt.
	j := s.begin(path, Hls)
	if !fileExists(path) && (j == nil || j.exited()) {
		s.end(j)
		if j, err = s.run(ctx, x, path, func() string { return x.h.hlsArgs(x.st, path, true, 0) }); err != nil {
			return "", err
		}
	}
	defer s.end(j)
	if j != nil {
		want := x.st.minSegments()
		if err := waitSegments(ctx, j, path, want); err != nil {
			return "", err
		}
		if want < 3 { // Mit einem einzigen Stück reicht das Polster kaum bis zum nächsten Abruf der Liste. Meist ist das zweite gleich da.
			more, cancel := context.WithTimeout(ctx, secondSegment)
			_ = waitSegments(more, j, path, want+1)
			cancel()
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 32<<20))
	return liveText(string(b), path, x.st.Req.SegmentContainer), err
}

// secondSegment ist, was ein weiteres Stück am Anfang höchstens kosten darf.
const secondSegment = 500 * time.Millisecond

// waitSegments ist WaitForMinimumSegmentCount; endet ffmpeg vorher, gilt, was da ist.
func waitSegments(ctx context.Context, j *Job, path string, want int) error {
	for want > 0 {
		done := j.exited()
		if f, err := os.Open(path); err == nil {
			n := 0
			for sc := bufio.NewScanner(f); n < want && sc.Scan(); {
				if hasPrefix(sc.Text(), "#EXTINF:") {
					n++
				}
			}
			f.Close()
			if n >= want {
				return nil
			}
		}
		if done {
			return nil
		}
		if err := sleep(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

func segmentPath(playlist, container string, index int) string {
	return trimExt(playlist) + strconv.Itoa(index) + segmentExt(container)
}

// ServeSegment liefert /hls1/{playlistId}/{index}.{container} und startet ffmpeg, wenn die Stelle noch nicht bearbeitet wird.
// Nummer -1 ist die Init-Datei bei fMP4.
func (s *Service) ServeSegment(w http.ResponseWriter, r *http.Request, itemID dto.ID, audio bool, segment, container string) {
	index, err := strconv.ParseInt(segment, 10, 32)
	if err != nil || index < -1 || !validName(container) {
		s.fail(w, r, badRequest("Segment"))
		return
	}
	x, err := s.hlsSession(r, itemID, audio, false, func(req *Request, b *binder) error {
		start, length := b.int64("runtimeTicks", 0, maxTicks), b.int64("actualSegmentLengthTicks", 0, maxTicks)
		if start == nil || length == nil {
			b.fail("runtimeTicks, actualSegmentLengthTicks")
		}
		if val(req.StartTimeTicks) > 0 {
			b.fail("startTimeTicks")
		}
		req.Container, req.CurrentRuntimeTicks, req.ActualSegmentLengthTicks = container, val(start), val(length)
		return b.err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	path, j, err := s.segment(r.Context(), x, int(index))
	defer s.end(j)
	if err == nil {
		err = ServeFile(w, r, path, MimeType(path))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if j != nil {
		j.segmentServed(int(index), x.st.Req.CurrentRuntimeTicks+x.st.Req.ActualSegmentLengthTicks)
	}
}

// segment ist GetDynamicSegment. Der zurückgegebene Job zählt die Anfrage mit und muss mit end abgemeldet werden.
func (s *Service) segment(ctx context.Context, x *session, index int) (string, *Job, error) {
	st := x.st
	playlist := trimExt(st.OutputFilePath) + ".m3u8"
	path := segmentPath(playlist, st.Req.SegmentContainer, index)
	ext := segmentExt(st.Req.SegmentContainer)
	// Auswahl und Neustart unter derselben Sperre: Eine Anfrage außer der Reihe darf keinen Lauf ersetzen, den eine andere nutzt.
	unlock, err := s.lock(ctx, playlist)
	if err != nil {
		return "", nil, err
	}
	defer unlock()

	if fileExists(path) {
		j := s.begin(playlist, Hls)
		return path, j, s.waitReady(ctx, x, playlist, index, j)
	}
	running := s.byPath(playlist, Hls)
	current, ok := -1, false
	if running != nil && !running.exited() {
		current, ok = segmentIndex(lastSegment(playlist, ext), playlist)
	}
	start := max(index, 0)
	if index < 0 || !ok || index < current || index-current > 24/st.segmentLength() {
		s.log.Debug("ffmpeg wird für Segment neu gestartet", "segment", index, "aktuell", current, "läuft", ok)
		if err := waitIdle(ctx, running); err != nil {
			return "", nil, err
		}
		s.killAll(st.Req.DeviceID, st.Req.PlaySessionID, playlist)
		if running != nil {
			s.kill(running, false, false) // auch ohne Geräte- und Wiedergabe-ID nie zwei Läufe auf dieselben Dateien
		}
		if ok {
			if f := lastSegment(playlist, ext); f != "" {
				_ = os.Remove(f) // halb geschrieben
			}
		}
		st.Req.StartTimeTicks = dto.P(st.Req.CurrentRuntimeTicks)
		st.WaitForPath = path
		j, err := s.run(ctx, x, playlist, func() string { return x.h.hlsArgs(st, playlist, false, start) })
		if err != nil {
			return "", nil, err
		}
		return path, j, s.waitReady(ctx, x, playlist, index, j)
	}
	j := s.begin(playlist, Hls)
	if j != nil {
		j.pause(false, s.d.Caps.PauseKey())
	}
	return path, j, s.waitReady(ctx, x, playlist, index, j)
}

// waitReady wartet, bis ein Segment fertig geschrieben ist: ffmpeg ist beendet oder schon beim nächsten.
func (s *Service) waitReady(ctx context.Context, x *session, playlist string, index int, j *Job) error {
	container := x.st.Req.SegmentContainer
	path := segmentPath(playlist, container, index)
	if j == nil {
		return nil
	}
	if fileExists(path) && !j.exited() {
		if n, ok := segmentIndex(lastSegment(playlist, segmentExt(container)), playlist); ok && index < n {
			return nil
		}
	}
	next := segmentPath(playlist, container, index+1)
	for !j.exited() && !(fileExists(path) && fileExists(next)) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-j.done:
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !fileExists(path) {
		s.log.Warn("Segment fehlt, ffmpeg hat vorher aufgehört", "pfad", path)
	}
	return nil
}

// Ältere Adressen (HlsSegmentController)

// transcodeFile ist ValidateTranscodePath: ein Dateiname im Transcode-Ordner, nie außerhalb.
func (s *Service) transcodeFile(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", badRequest("Segment")
	}
	dir := s.dir()
	p := filepath.Join(dir, name)
	if filepath.Dir(p) != dir {
		return "", badRequest("Segment")
	}
	return p, nil
}

// ServeLegacyAudioSegment liefert /Audio/{id}/hls/{segmentId}/stream.(mp3|aac); ext mit Punkt.
func (s *Service) ServeLegacyAudioSegment(w http.ResponseWriter, r *http.Request, segmentID, ext string) {
	p, err := s.transcodeFile(segmentID + ext)
	if err == nil && !eqAny(ext, ".mp3", ".aac") {
		err = badRequest("Segment")
	}
	if err == nil {
		err = ServeFile(w, r, p, MimeType(p))
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

// ServeLegacyPlaylist liefert /Videos/{id}/hls/{playlistId}/stream.m3u8.
func (s *Service) ServeLegacyPlaylist(w http.ResponseWriter, r *http.Request, playlistID string) {
	p, err := s.transcodeFile(playlistID + ".m3u8")
	if err == nil {
		err = s.serveCounted(w, r, p, p)
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

// ServeLegacySegment liefert /Videos/{id}/hls/{playlistId}/{segmentId}.{container}, die Segmente aus live.m3u8.
func (s *Service) ServeLegacySegment(w http.ResponseWriter, r *http.Request, playlistID, segmentID, container string) {
	p, err := s.transcodeFile(segmentID + "." + container)
	if err == nil && (!validName(container) || playlistID == "") {
		err = badRequest("Segment")
	}
	if err == nil {
		playlist := ""
		entries, _ := os.ReadDir(s.dir())
		for _, e := range entries {
			if ext := filepath.Ext(e.Name()); !e.IsDir() && eqAny(ext, "."+container, ".m3u8") && contains(e.Name(), playlistID) {
				if playlist = filepath.Join(s.dir(), e.Name()); eq(ext, ".m3u8") {
					break // nur die Playlist führt zum Job
				}
			}
		}
		if err = ErrNotFound; playlist != "" {
			err = s.serveCounted(w, r, p, playlist)
		}
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

func (s *Service) serveCounted(w http.ResponseWriter, r *http.Request, path, playlist string) error {
	j := s.begin(playlist, Hls)
	defer s.end(j)
	return ServeFile(w, r, path, MimeType(path))
}

// ServeStopEncoding ist DELETE /Videos/ActiveEncodings.
func (s *Service) ServeStopEncoding(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery)
	device, session := q.get("deviceId"), q.get("playSessionId")
	if err == nil && (device == "" || session == "") {
		err = badRequest("deviceId und playSessionId fehlen")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.bg.Go(func() { rescue.Do(s.log, "Beenden einer Umwandlung", func() { s.Stop(device, session) }) })
	w.WriteHeader(http.StatusNoContent)
}
