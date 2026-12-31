package livetv

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/media"
)

// tunerHost ist eine Art von Tuner (ITunerHost).
type tunerHost interface {
	typ() string
	name() string
	prefix() string
	load(ctx context.Context, t *dto.TunerHostInfo) ([]Channel, error)
	sources(ctx context.Context, t *dto.TunerHostInfo, c *Channel) ([]dto.MediaSourceInfo, error)
	// stream liefert die Quelle hinter einer Kennung aus sources und ob sich mehrere Zuschauer einen Abruf teilen können.
	stream(ctx context.Context, t *dto.TunerHostInfo, c *Channel, id string) (q dto.MediaSourceInfo, shared bool, err error)
	validate(ctx context.Context, t *dto.TunerHostInfo) error
	discover(ctx context.Context) ([]dto.TunerHostInfo, error)
}

func (s *Service) hosts() []tunerHost { return []tunerHost{hdHomeRun{s}, m3uTuner{s}} }

func (s *Service) host(typ string) tunerHost {
	for _, h := range s.hosts() {
		if strings.EqualFold(h.typ(), typ) {
			return h
		}
	}
	return nil
}

// newSource ist eine Quelle mit dem, was für alle Sender gilt.
func newSource() dto.MediaSourceInfo {
	var q dto.MediaSourceInfo
	q.SetDefaults()
	q.Type, q.RequiresOpening, q.RequiresClosing, q.IsInfiniteStream = dto.MediaSourceTypeDefault, true, true, true
	return q
}

// m3uTuner ist eine Senderliste als Datei oder aus dem Netz (M3UTunerHost).
type m3uTuner struct{ *Service }

func (m3uTuner) typ() string    { return "m3u" }
func (m3uTuner) name() string   { return "M3U Tuner" }
func (m3uTuner) prefix() string { return "m3u_" }

func (m m3uTuner) open(ctx context.Context, t *dto.TunerHostInfo) (io.ReadCloser, error) {
	if !isWeb(t.Url) {
		return openLocal(t.Url)
	}
	res, err := m.request(ctx, http.MethodGet, t.Url, t.UserAgent)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// openLocal öffnet nur gewöhnliche Dateien; ein Gerät oder eine Pipe hielte den Dienst auf.
func openLocal(path string) (*os.File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: keine Datei", ErrInvalid)
	}
	return os.Open(path)
}

func (m m3uTuner) load(ctx context.Context, t *dto.TunerHostInfo) ([]Channel, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	f, err := m.open(ctx, t)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseM3U(f, m.prefix()+md5(t.Url), t.Id, m.log)
}

func (m m3uTuner) validate(ctx context.Context, t *dto.TunerHostInfo) error {
	if blank(t.Url) {
		return fmt.Errorf("%w: Adresse der Senderliste fehlt", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	f, err := m.open(ctx, t)
	if err != nil {
		return err
	}
	return f.Close()
}

func (m m3uTuner) discover(context.Context) ([]dto.TunerHostInfo, error) { return nil, nil }

// manifests sind Wiedergabelisten. Direkt weitergereicht zeigten ihre Adressen ins Leere, deshalb werden sie immer umgepackt.
var manifests = []string{".m3u8", ".m3u", ".mpd"}

// playlists sind davon die für HLS.
var playlists = manifests[:2]

func (m m3uTuner) source(t *dto.TunerHostInfo, c *Channel) dto.MediaSourceInfo {
	q := newSource()
	q.Id, q.Path, q.Protocol = md5(c.Path), c.Path, media.Protocol(c.Path)
	q.MediaStreams = []dto.MediaStream{{Type: dto.MediaStreamTypeVideo, Index: -1, IsInterlaced: true, VideoRange: dto.VideoRangeSDR, VideoRangeType: dto.VideoRangeTypeSDR, DisplayTitle: "SDR"}, {Type: dto.MediaStreamTypeAudio, Index: -1}}
	q.RequiresLooping, q.ReadAtNativeFramerate, q.IgnoreDts = t.EnableStreamLooping, t.ReadAtNativeFramerate, t.IgnoreDts
	q.SupportsDirectStream = !t.EnableStreamLooping
	q.SupportsDirectPlay = q.SupportsDirectStream && t.TunerCount == 0 && !slices.Contains(manifests, extension(c.Path))
	q.UseMostCompatibleTranscodingProfile, q.FallbackMaxStreamingBitrate = !t.AllowFmp4TranscodingContainer, &t.FallbackMaxStreamingBitrate
	if u, err := url.Parse(c.Path); err == nil {
		q.IsRemote = !m.local(u.Hostname())
	}
	if q.Protocol == dto.MediaProtocolHttp {
		q.RequiredHttpHeaders = map[string]string{"User-Agent": m3uAgent(t)}
	}
	return q
}

func m3uAgent(t *dto.TunerHostInfo) string {
	if blank(t.UserAgent) {
		return browser
	}
	return t.UserAgent
}

func (s *Service) local(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return s.IsLocal != nil && s.IsLocal(a)
	}
	return strings.EqualFold(host, "localhost") // Namen löst hier niemand auf; sie gelten als fremd
}

func (m m3uTuner) sources(_ context.Context, t *dto.TunerHostInfo, c *Channel) ([]dto.MediaSourceInfo, error) {
	return []dto.MediaSourceInfo{m.source(t, c)}, nil
}

func (m m3uTuner) stream(ctx context.Context, t *dto.TunerHostInfo, c *Channel, _ string) (dto.MediaSourceInfo, bool, error) {
	q := m.source(t, c)
	if !t.AllowStreamSharing || q.Protocol != dto.MediaProtocolHttp || q.RequiresLooping {
		return q, false, nil
	}
	ext := extension(c.Path)
	if ext != "" {
		return q, slices.Contains([]string{".ts", ".tsv", ".m2t"}, ext), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := m.request(ctx, http.MethodHead, c.Path, m3uAgent(t))
	if err != nil {
		m.log.Info("Art des Senders nicht zu erfragen, er wird nicht geteilt", "sender", c.Name, "fehler", err)
		return q, false, nil
	}
	res.Body.Close()
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	return q, strings.EqualFold(typ, "video/mp2t"), nil
}

// tunerChannels liefert die Sender eines Tuners, auf Wunsch die zuletzt gelesenen.
func (s *Service) tunerChannels(ctx context.Context, h tunerHost, t *dto.TunerHostInfo, cached bool) ([]Channel, error) {
	if v, ok := s.channels.Load(t.Id); ok && cached {
		return v.([]Channel), nil
	}
	l, err := h.load(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(l) > 0 && t.Id != "" {
		s.channels.Store(t.Id, l)
	}
	return l, nil
}

func (s *Service) channelFile(tuner string) (string, bool) {
	id, err := dto.ParseID(tuner)
	return filepath.Join(s.Config.Cache(), id.String()+"_channels"), err == nil
}

// Channels liefert die Sender aller Tuner, ergänzt um die Logos der Programmquellen. Ist ein Tuner nicht erreichbar, gelten mit cached
// die gespeicherten; sonst fehlen seine Sender und err nennt den Grund.
func (s *Service) Channels(ctx context.Context, cached bool) (l []Channel, err error) {
	c := s.Config.LiveTv()
	seen := map[string]bool{}
	for _, h := range s.hosts() {
		for n := range c.TunerHosts {
			t := &c.TunerHosts[n]
			if !strings.EqualFold(t.Type, h.typ()) {
				continue
			}
			file, ok := s.channelFile(t.Id)
			k, e := s.tunerChannels(ctx, h, t, cached)
			switch {
			case e == nil && !cached && ok:
				if b, x := json.Marshal(k); x == nil {
					if x = config.WriteFile(file, b); x != nil {
						s.log.Warn("Senderliste nicht zwischengespeichert", "fehler", x)
					}
				}
			case e != nil:
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				s.log.Error("Sender eines Tuners nicht gelesen", "tuner", Host(t.Url), "fehler", e)
				if cached && ok {
					if b, x := os.ReadFile(file); x == nil {
						_ = json.Unmarshal(b, &k)
					}
				} else {
					err = errors.Join(err, e)
				}
			}
			for _, x := range k {
				if id := strings.ToLower(x.ID); id != "" && !seen[id] {
					seen[id] = true
					l = append(l, x)
				}
			}
		}
	}
	s.addLogos(ctx, l, cached)
	return l, err
}

// ChannelSources sind die Quellen eines Senders nach seiner äußeren Kennung.
func (s *Service) ChannelSources(ctx context.Context, channel string) ([]dto.MediaSourceInfo, error) {
	var err error
	for _, x := range s.withChannel(ctx, channel) {
		var l []dto.MediaSourceInfo
		if l, err = x.host.sources(ctx, x.tuner, x.channel); err == nil && len(l) > 0 {
			return l, nil
		}
		if err != nil {
			s.log.Error("Quellen eines Senders nicht bestimmbar", "sender", x.channel.Name, "fehler", err)
		}
	}
	return nil, cmp.Or(err, error(ErrNotFound))
}

type tunedChannel struct {
	host    tunerHost
	tuner   *dto.TunerHostInfo
	channel *Channel
}

// withChannel sind alle Tuner, die einen Sender liefern.
func (s *Service) withChannel(ctx context.Context, channel string) (l []tunedChannel) {
	c := s.Config.LiveTv()
	for _, h := range s.hosts() {
		if !hasPrefixFold(channel, h.prefix()) {
			continue
		}
		for n := range c.TunerHosts {
			t := &c.TunerHosts[n]
			if !strings.EqualFold(t.Type, h.typ()) {
				continue
			}
			k, err := s.tunerChannels(ctx, h, t, true)
			if err != nil {
				s.log.Error("Sender eines Tuners nicht gelesen", "tuner", Host(t.Url), "fehler", err)
				file, ok := s.channelFile(t.Id)
				if b, e := os.ReadFile(file); !ok || e != nil || json.Unmarshal(b, &k) != nil {
					continue
				}
			}
			if i := slices.IndexFunc(k, func(x Channel) bool { return strings.EqualFold(x.ID, channel) }); i >= 0 {
				l = append(l, tunedChannel{h, t, &k[i]})
			}
		}
	}
	return l
}

// TunerTypes sind die Arten von Tunern nach Namen.
func (s *Service) TunerTypes() []dto.NameIdPair {
	var l []dto.NameIdPair
	for _, h := range s.hosts() {
		l = append(l, dto.NameIdPair{Name: h.name(), Id: h.typ()})
	}
	return l
}

// edit ändert die Einstellungen an einer Kopie und speichert sie.
func (s *Service) edit(do func(c *dto.LiveTvOptions) error) error {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	c := config.Clone(s.Config.LiveTv())
	if err := do(c); err != nil {
		return err
	}
	return s.SaveConfig(c)
}

// SaveTuner prüft und speichert einen Tuner und liest danach das Programm neu ein.
func (s *Service) SaveTuner(ctx context.Context, t dto.TunerHostInfo) (*dto.TunerHostInfo, error) {
	return s.saveTuner(ctx, t, true)
}

func (s *Service) saveTuner(ctx context.Context, t dto.TunerHostInfo, refresh bool) (*dto.TunerHostInfo, error) {
	h := s.host(t.Type)
	if h == nil {
		return nil, ErrNotFound
	}
	if err := h.validate(ctx, &t); err != nil {
		return nil, err
	}
	err := s.edit(func(c *dto.LiveTvOptions) error {
		n := slices.IndexFunc(c.TunerHosts, func(x dto.TunerHostInfo) bool { return strings.EqualFold(x.Id, t.Id) })
		if n < 0 || blank(t.Id) {
			t.Id = dto.NewID().String()
			c.TunerHosts = append(c.TunerHosts, t)
		} else {
			c.TunerHosts[n] = t
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.channels.Delete(t.Id)
	if refresh {
		s.queueGuide()
	}
	return &t, nil
}

// DeleteTuner entfernt einen Tuner; seine Sender verschwinden mit der nächsten Aktualisierung.
func (s *Service) DeleteTuner(id string) error {
	if err := s.edit(func(c *dto.LiveTvOptions) error {
		c.TunerHosts = slices.DeleteFunc(c.TunerHosts, func(t dto.TunerHostInfo) bool { return strings.EqualFold(t.Id, id) })
		return nil
	}); err != nil {
		return err
	}
	s.channels.Delete(id)
	if file, ok := s.channelFile(id); ok {
		_ = os.Remove(file)
	}
	s.queueGuide()
	return nil
}

// Discover sucht Tuner im Netz, auf Wunsch nur solche, die noch nicht eingerichtet sind.
func (s *Service) Discover(ctx context.Context, onlyNew bool) []dto.TunerHostInfo {
	l := []dto.TunerHostInfo{}
	for _, h := range s.hosts() {
		found, err := h.discover(ctx)
		if err != nil {
			s.log.Warn("Suche nach Tunern gescheitert", "art", h.name(), "fehler", err)
		}
		for _, t := range found {
			if !onlyNew || !slices.ContainsFunc(s.Config.LiveTv().TunerHosts, func(x dto.TunerHostInfo) bool { return x.DeviceId != "" && strings.EqualFold(x.DeviceId, t.DeviceId) }) {
				l = append(l, t)
			}
		}
	}
	return l
}

// followDevices trägt neue Adressen bekannter Geräte ein (ScanForTunerDeviceChanges).
func (s *Service) followDevices(ctx context.Context) {
	if !slices.ContainsFunc(s.Config.LiveTv().TunerHosts, func(t dto.TunerHostInfo) bool { return t.DeviceId != "" }) {
		return
	}
	for _, d := range s.Discover(ctx, false) {
		for _, t := range s.Config.LiveTv().TunerHosts {
			if t.DeviceId != "" && strings.EqualFold(t.DeviceId, d.DeviceId) && strings.EqualFold(t.Type, d.Type) && !sameDevice(t.Url, d.Url) {
				s.log.Info("Ein Tuner hat eine neue Adresse", "alt", Host(t.Url), "neu", Host(d.Url))
				t.Url = d.Url
				if _, err := s.saveTuner(ctx, t, false); err != nil {
					s.log.Error("Neue Adresse eines Tuners nicht gespeichert", "fehler", err)
				}
			}
		}
	}
}

// sameDevice vergleicht Adressen ohne „http://“ davor: Das Original speichert beide Schreibweisen.
func sameDevice(a, b string) bool {
	short := func(v string) string {
		if hasPrefixFold(v, "http://") {
			v = v[7:]
		}
		return strings.ToLower(strings.TrimRight(v, "/"))
	}
	return short(a) == short(b)
}
