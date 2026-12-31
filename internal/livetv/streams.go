package livetv

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Kennungen enthalten den Namen der Klasse, die im Original zuständig ist.
var (
	providerPrefix = md5("Jellyfin.LiveTv.LiveTvMediaSourceProvider") + "_"
	servicePrefix  = ServiceID + "_"
)

// ServiceID ist die Kennung des einzigen Dienstes.
var ServiceID = md5("Jellyfin.LiveTv.DefaultLiveTvService")

const (
	sharedIdle = time.Minute      // so lange bleibt ein geteilter Strom ohne Leser offen
	directIdle = 10 * time.Minute // so lange eine Quelle, die ffmpeg selbst abruft und von der hier niemand mehr spricht
	pausedTime = 10 * time.Minute // so lange ein geteilter Strom ohne Leser, den eine Sitzung noch als laufend meldet
	leaveTime  = 3 * time.Second  // so lange haben Leser nach der letzten Abmeldung, um zu gehen
	openTime   = time.Minute
)

// LiveStream ist ein geöffneter Sender. Mehrere Zuschauer teilen ihn sich, wenn der Tuner es erlaubt.
type LiveStream struct {
	ID, tuner string // LiveStreamId und Tuner
	original  string // Kennung der Quelle, bevor sie geöffnet wurde
	channel   dto.ID
	source    dto.MediaSourceInfo // nach dem Öffnen unverändert
	shared    *sharedStream       // nil: ffmpeg und Zuschauer rufen den Sender einzeln ab
	manifest  *manifest           // gekürzte Liste eines HLS-Senders, die ffmpeg statt der ganzen bekommt
	users     int                 // geschützt durch streams.mu
	ready     chan struct{}       // zu, sobald source ausgelesen ist
	used      atomic.Int64
}

// Source ist die Quelle mit den Pfaden für den Server selbst.
func (l *LiveStream) Source() dto.MediaSourceInfo { return cloneSource(&l.source) }

// Channel ist der Sender.
func (l *LiveStream) Channel() dto.ID { return l.channel }

// Shared meldet, ob der Strom über diesen Server läuft.
func (l *LiveStream) Shared() bool { return l.shared != nil }

// Open liest den Strom ab jetzt; nur bei geteilten.
func (l *LiveStream) Open(ctx context.Context) (io.ReadCloser, error) {
	if l.shared == nil {
		return nil, ErrNotFound
	}
	return l.shared.open(ctx)
}

func (l *LiveStream) touch() { l.used.Store(time.Now().UnixNano()) }

func cloneSource(q *dto.MediaSourceInfo) dto.MediaSourceInfo {
	c := *q
	c.MediaStreams, c.MediaAttachments, c.Formats = slices.Clone(q.MediaStreams), slices.Clone(q.MediaAttachments), slices.Clone(q.Formats)
	c.RequiredHttpHeaders = map[string]string{}
	for k, v := range q.RequiredHttpHeaders {
		c.RequiredHttpHeaders[k] = v
	}
	return c
}

type streams struct {
	mu      sync.Mutex
	open    map[string]*LiveStream // nach LiveStreamId
	pending map[string]int         // Tuner → gerade beim Öffnen
	locks   keyLocks               // je Quelle
	watch   sync.Once
}

// Sources sind die Quellen eines Senders für die Wiedergabe, noch ungeöffnet (GetMediaSources).
func (s *Service) Sources(ctx context.Context, i *store.Item) ([]dto.MediaSourceInfo, error) {
	l, err := s.ChannelSources(ctx, i.ExternalID)
	if err != nil {
		return nil, err
	}
	for n := range l {
		q := &l[n]
		normalize(q, i.MediaType != dto.MediaTypeAudio)
		if q.BufferMs == nil {
			q.BufferMs = dto.P(1500)
		}
		q.SupportsDirectStream = q.SupportsDirectStream && media.SupportsDirectStream(q.Path, q.Protocol)
		q.OpenToken = providerPrefix + "LiveTvChannel_" + i.ID.String() + "_" + q.Id
	}
	return l, nil
}

// normalize ergänzt, was für Sender immer gilt.
func normalize(q *dto.MediaSourceInfo, video bool) {
	q.IsInfiniteStream = true
	if !video {
		q.MediaStreams = slices.DeleteFunc(q.MediaStreams, func(t dto.MediaStream) bool { return t.Type == dto.MediaStreamTypeVideo })
	}
}

// TokenChannel ist der Sender, den ein OpenToken meint.
func TokenChannel(token string) (dto.ID, error) {
	id, _, err := splitToken(token)
	return id, err
}

func splitToken(token string) (channel dto.ID, source string, err error) {
	rest, ok := strings.CutPrefix(token, providerPrefix)
	p := strings.SplitN(rest, "_", 3)
	if !ok || len(p) != 3 {
		return dto.EmptyID, "", ErrNotFound
	}
	if channel, err = dto.ParseID(p[1]); err != nil {
		return dto.EmptyID, "", ErrNotFound
	}
	return channel, p[2], nil
}

// OpenStream öffnet einen Sender oder schließt sich einem offenen an (OpenLiveStreamInternal). Jeder Aufruf braucht ein CloseStream.
func (s *Service) OpenStream(ctx context.Context, token string) (*LiveStream, error) {
	id, source, err := splitToken(token)
	if err != nil {
		return nil, err
	}
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	if i == nil || i.Kind != dto.BaseItemKindLiveTvChannel {
		return nil, ErrNotFound
	}
	s.streams.watch.Do(func() { s.wg.Go(s.watchStreams) })
	l, err := func() (*LiveStream, error) {
		defer s.streams.locks.lock(source)()
		if l := s.joinStream(source); l != nil {
			return l, nil
		}
		return s.openStream(ctx, i, source)
	}()
	if err != nil {
		return nil, err
	}
	if l.channel != id { // dieselbe Adresse unter zwei Sendern
		s.log.Debug("Zwei Sender teilen sich einen Strom", "sender", i.Name)
	}
	select {
	case <-l.ready:
		return l, nil
	case <-ctx.Done():
		s.CloseStream(l.ID)
		return nil, ctx.Err()
	}
}

func (s *Service) joinStream(source string) *LiveStream {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	for _, l := range s.streams.open {
		if l.original == source && l.shared != nil && !l.shared.ended() {
			l.users++
			l.touch()
			s.log.Info("Weiterer Zuschauer an einem offenen Sender", "quelle", l.ID, "zuschauer", l.users)
			return l
		}
	}
	return nil
}

// openStream sucht einen freien Tuner und öffnet den Sender.
func (s *Service) openStream(ctx context.Context, i *store.Item, source string) (*LiveStream, error) {
	hosts := s.withChannel(ctx, i.ExternalID)
	if len(hosts) == 0 {
		return nil, ErrNotFound
	}
	var last error
	for _, x := range hosts {
		l, err := s.openOn(ctx, x, i, source)
		if err == nil {
			return l, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.log.Error("Sender lässt sich nicht öffnen", "sender", i.Name, "tuner", Host(x.tuner.Url), "fehler", err)
		if last == nil || errors.Is(err, ErrBusy) {
			last = err
		}
	}
	return nil, last
}

func (s *Service) openOn(ctx context.Context, x tunedChannel, i *store.Item, source string) (*LiveStream, error) {
	free, err := s.reserve(x.tuner)
	if errors.Is(err, ErrBusy) && s.evict(x.tuner.Id) {
		free, err = s.reserve(x.tuner)
	}
	if err != nil {
		return nil, err
	}
	defer free()
	q, shared, err := x.host.stream(ctx, x.tuner, x.channel, source)
	if err != nil {
		return nil, err
	}
	normalize(&q, i.MediaType != dto.MediaTypeAudio)
	l := &LiveStream{tuner: x.tuner.Id, original: q.Id, channel: i.ID, users: 1, ready: make(chan struct{})}
	// Jedes Öffnen bekommt eine eigene Kennung, anders als im Original: Endet ein alter Lauf von ffmpeg erst nach dem erneuten Einschalten, meldete
	// er sonst den neuen Strom ab.
	l.ID = providerPrefix + servicePrefix + q.Id + "_" + dto.NewID().String()
	if q.Protocol == dto.MediaProtocolHttp && !q.RequiresLooping && slices.Contains(playlists, extension(q.Path)) {
		var apart bool
		if l.manifest, apart = s.shorten(ctx, q.Path, q.RequiredHttpHeaders["User-Agent"]); apart {
			q.IgnoreDts = false // mit diesem Schalter verliert ffmpeg den getrennten Ton und wartet zehn Sekunden auf ihn
		}
		if l.manifest != nil {
			// Nur für ffmpeg: In der Liste stehen die Adressen des Anbieters, Clients erfahren sie nicht.
			q.EncoderPath, q.EncoderProtocol = s.localURL()+"/LiveTv/LiveStreamFiles/"+l.manifest.id+"/stream.m3u8", dto.P(dto.MediaProtocolHttp)
		}
	}
	if shared {
		if l.shared, err = s.share(ctx, q.Path, q.RequiredHttpHeaders["User-Agent"]); err != nil {
			return nil, err
		}
		q.Path, q.Protocol, q.RequiredHttpHeaders = s.localURL()+"/LiveTv/LiveStreamFiles/"+l.shared.id+"/stream.ts", dto.MediaProtocolHttp, map[string]string{}
	}
	q.LiveStreamId = l.ID
	q.OpenToken = providerPrefix + "LiveTvChannel_" + i.ID.String() + "_" + q.Id
	q.SupportsDirectStream = q.SupportsDirectStream && media.SupportsDirectStream(q.Path, q.Protocol)
	l.source = q
	l.touch()
	s.streams.mu.Lock()
	if s.streams.open == nil {
		s.streams.open = map[string]*LiveStream{}
	}
	s.streams.open[l.ID] = l
	s.streams.mu.Unlock()
	s.log.Info("Sender geöffnet", "sender", i.Name, "tuner", Host(x.tuner.Url), "geteilt", shared)
	s.wg.Go(func() { // läuft weiter, auch wenn der erste Zuschauer schon wieder weg ist
		defer close(l.ready)
		defer rescue.Log(s.log, "Auslesen eines Senders")
		ctx, cancel := context.WithTimeout(s.base, openTime)
		defer cancel()
		s.examine(ctx, &l.source, l.ID, q.OpenToken, l.manifest != nil)
	})
	return l, nil
}

// reserve hält einen Platz auf dem Tuner frei, bis der Strom eingetragen ist.
func (s *Service) reserve(t *dto.TunerHostInfo) (free func(), err error) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	n := s.streams.pending[t.Id]
	for _, l := range s.streams.open {
		if l.tuner == t.Id {
			n++
		}
	}
	if t.TunerCount > 0 && n >= t.TunerCount {
		return nil, fmt.Errorf("%w (%d)", ErrBusy, t.TunerCount)
	}
	if s.streams.pending == nil {
		s.streams.pending = map[string]int{}
	}
	s.streams.pending[t.Id]++
	return func() {
		s.streams.mu.Lock()
		if s.streams.pending[t.Id]--; s.streams.pending[t.Id] <= 0 {
			delete(s.streams.pending, t.Id)
		}
		s.streams.mu.Unlock()
	}, nil
}

func (s *Service) localURL() string {
	if s.LocalURL == nil {
		return "http://127.0.0.1:8096"
	}
	return s.LocalURL()
}

// examine liest die Spuren aus (AddMediaInfoWithProbe). Mit token wird das Ergebnis gemerkt, damit der Sender beim nächsten Mal sofort läuft.
func (s *Service) examine(ctx context.Context, q *dto.MediaSourceInfo, id, token string, short bool) {
	if q.SupportsProbing && !slices.ContainsFunc(q.MediaStreams, func(t dto.MediaStream) bool { return t.Index != -1 }) && s.Probe != nil {
		key := token
		if short { // nicht mit dem verwechseln, was für die ganze Liste gemerkt ist: Dort steht die erste Größe, nicht die beste
			key += "_best"
		}
		file := filepath.Join(s.Config.Cache(), "mediainfo", md5(key)+".json")
		var m dto.MediaSourceInfo
		b, err := []byte(nil), os.ErrNotExist
		if token != "" {
			if b, err = os.ReadFile(file); err == nil {
				err = json.Unmarshal(b, &m)
			}
		}
		if err != nil || len(m.MediaStreams) == 0 {
			q.AnalyzeDurationMs = dto.P(3000)
			begin := time.Now()
			var p *probe.Info
			in := *q
			if short {
				in.Path = q.EncoderPath
			}
			if p, err = s.Probe(ctx, &in); err == nil && len(p.Streams) > 0 {
				m = dto.MediaSourceInfo{Bitrate: p.Bitrate, Container: p.Container, MediaStreams: p.Streams, Size: p.Size, Timestamp: p.Timestamp, Video3DFormat: p.Video3DFormat, VideoType: p.VideoType}
				if b, e := json.Marshal(&m); e == nil && token != "" {
					if e = config.WriteFile(file, b); e != nil {
						s.log.Warn("Angaben zum Sender nicht gemerkt", "fehler", e)
					}
				}
				s.log.Info("Sender ausgelesen", "quelle", id, "dauer", time.Since(begin).Round(time.Millisecond))
			}
		}
		if err != nil {
			s.log.Error("Sender lässt sich nicht auslesen", "quelle", id, "fehler", err)
		} else if len(m.MediaStreams) > 0 {
			t := m.MediaStreams
			first := func(typ dto.MediaStreamType) int {
				return slices.IndexFunc(m.MediaStreams, func(x dto.MediaStream) bool { return x.Type == typ })
			}
			if token != "" {
				t = nil
				for _, typ := range []dto.MediaStreamType{dto.MediaStreamTypeVideo, dto.MediaStreamTypeAudio} {
					if n := first(typ); n >= 0 {
						x := m.MediaStreams[n]
						x.Index, x.Language = -1, "" // der Sender darf beides jederzeit ändern
						t = append(t, x)
					}
				}
			}
			q.MediaStreams, q.Container, q.Formats = t, m.Container, nil
			q.Size, q.Timestamp, q.Video3DFormat, q.VideoType = m.Size, m.Timestamp, m.Video3DFormat, m.VideoType
			q.DefaultAudioStreamIndex, q.DefaultSubtitleStreamIndex, q.RunTimeTicks = nil, nil, nil
			if n := first(dto.MediaStreamTypeAudio); n >= 0 && token == "" {
				q.DefaultAudioStreamIndex = &t[n].Index
			}
		}
	}
	sum := 0
	for n := range q.MediaStreams {
		t := &q.MediaStreams[n]
		if t.Type == dto.MediaStreamTypeVideo {
			t.IsAVC = nil // stimmt hier nicht und verhinderte das Durchreichen
			if t.BitRate == nil {
				switch w := cmp.Or(dto.V(t.Width), 1920); {
				case w >= 3000:
					t.BitRate = dto.P(30_000_000)
				case w >= 1900:
					t.BitRate = dto.P(20_000_000)
				case w >= 1200:
					t.BitRate = dto.P(8_000_000)
				case w >= 700:
					t.BitRate = dto.P(2_000_000)
				}
			}
		}
		sum += dto.V(t.BitRate)
	}
	q.Bitrate, q.AnalyzeDurationMs = dto.NonZero(sum), dto.P(3000)
}

// Stream liefert einen offenen Strom nach seiner Kennung; nil, wenn es ihn nicht (mehr) gibt.
func (s *Service) Stream(id string) *LiveStream {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	l := s.streams.open[id]
	if l != nil {
		l.touch()
	}
	return l
}

// StreamOpen meldet, ob es den Strom gibt, ohne ihn als benutzt zu vermerken.
func (s *Service) StreamOpen(id string) bool {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	return s.streams.open[id] != nil
}

// SharedStream liefert einen geteilten Strom nach der zufälligen Kennung in seiner Adresse.
func (s *Service) SharedStream(id string) *LiveStream {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	for _, l := range s.streams.open {
		if l.shared != nil && l.shared.id == id {
			return l
		}
	}
	return nil
}

// CloseStream meldet einen Zuschauer ab. Mit dem letzten wird der Tuner frei. Liest dann noch jemand, hat sich ein anderer doppelt abgemeldet
// (Wiedergabe beendet und Strom geschlossen); der Strom bleibt, bis der Leser geht oder ein anderer Sender den Tuner braucht.
func (s *Service) CloseStream(id string) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	l := s.streams.open[id]
	if l == nil {
		return
	}
	if l.users = max(l.users-1, 0); l.users > 0 {
		s.log.Info("Ein Zuschauer weniger", "quelle", id, "zuschauer", l.users)
		return
	}
	if l.shared != nil {
		if reading, _ := l.shared.activity(); reading {
			time.AfterFunc(leaveTime, s.sweepStreams)
			return
		}
	}
	delete(s.streams.open, id)
	s.log.Info("Sender geschlossen", "quelle", id)
	l.end()
}

func (l *LiveStream) end() {
	if l.shared != nil {
		l.shared.close()
	}
}

// evict macht einen Platz auf dem Tuner frei, den niemand mehr beansprucht. Wer umschaltet, soll nicht warten, bis der alte Strom abläuft.
func (s *Service) evict(tuner string) bool {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	for id, l := range s.streams.open {
		if l.tuner != tuner || l.shared == nil {
			continue
		}
		reading, last := l.shared.activity()
		quiet := min(time.Since(last), time.Since(time.Unix(0, l.used.Load())))
		if l.users == 0 || !reading && quiet > leaveTime && !s.held(l, quiet) {
			delete(s.streams.open, id)
			s.log.Info("Sender weicht einem anderen", "quelle", id)
			l.end()
			return true
		}
	}
	return false
}

// held meldet, ob eine Sitzung den Strom noch beansprucht. Bei geteilten gilt das nur eine Weile ohne Leser: Wer angehalten hat, soll weitersehen
// können, ein vergessenes Gerät aber keinen Tuner belegen. Nicht geteilte holt ffmpeg direkt ab, von ihnen ist kein Leser bekannt.
func (s *Service) held(l *LiveStream, quiet time.Duration) bool {
	return s.InUse != nil && (l.shared == nil || quiet < pausedTime) && s.InUse(l.ID)
}

// watchStreams gibt Tuner frei, die niemand mehr benutzt: Ein Client kann verschwinden, ohne sich abzumelden. Das Original lässt sie belegt.
func (s *Service) watchStreams() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.base.Done():
			s.streams.mu.Lock()
			for id, l := range s.streams.open {
				l.end()
				delete(s.streams.open, id)
			}
			s.streams.mu.Unlock()
			return
		case <-t.C:
			s.sweepStreams()
		}
	}
}

func (s *Service) sweepStreams() {
	rescue.Do(s.log, "Freigeben von Sendern", func() { s.closeIdle(time.Now()) })
}

func (s *Service) closeIdle(now time.Time) {
	type candidate struct {
		*LiveStream
		used  int64
		users int
	}
	s.streams.mu.Lock()
	var l []candidate
	for _, x := range s.streams.open {
		l = append(l, candidate{x, x.used.Load(), x.users})
	}
	s.streams.mu.Unlock()
	for _, x := range l {
		used, limit := time.Unix(0, x.used), directIdle
		if x.shared != nil {
			reading, last := x.shared.activity()
			if reading {
				continue
			}
			limit = sharedIdle
			if last.After(used) {
				used = last
			}
		}
		if quiet := now.Sub(used); x.users > 0 && (quiet < limit || s.held(x.LiveStream, quiet)) {
			continue
		}
		s.streams.mu.Lock()
		if s.streams.open[x.ID] == x.LiveStream && x.LiveStream.used.Load() == x.used { // sonst kam gerade jemand dazu
			delete(s.streams.open, x.ID)
			s.log.Info("Sender freigegeben, weil ihn niemand mehr abruft", "quelle", x.ID)
			x.end()
		}
		s.streams.mu.Unlock()
	}
}
