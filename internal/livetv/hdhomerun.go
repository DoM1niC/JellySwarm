package livetv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// hdHomeRun spricht mit Netzwerktunern von SiliconDust und allem, was sich so ausgibt (HdHomerunHost).
type hdHomeRun struct{ *Service }

func (hdHomeRun) typ() string    { return "hdhomerun" }
func (hdHomeRun) name() string   { return "HD Homerun" }
func (hdHomeRun) prefix() string { return "hdhr_" }

// boolean liest auch 0 und 1.
type boolean bool

func (b *boolean) UnmarshalJSON(v []byte) error {
	*b = boolean(!bytes.Equal(v, []byte("false")) && !bytes.Equal(v, []byte("0")) && !bytes.Equal(v, []byte("null")))
	return nil
}

type hdDevice struct {
	FriendlyName, ModelNumber, FirmwareName, FirmwareVersion string
	DeviceID, DeviceAuth, BaseURL, LineupURL                 string
	TunerCount                                               int
}

func (d *hdDevice) transcodes() bool { return strings.Contains(strings.ToLower(d.ModelNumber), "hdtc") }

type hdChannel struct {
	GuideNumber, GuideName, VideoCodec, AudioCodec, URL string
	Favorite, DRM, HD                                   boolean
}

// hdURL ist GetApiUrl: die Adresse des Geräts ohne Schrägstrich am Ende.
func hdURL(t *dto.TunerHostInfo) (string, error) {
	a := strings.TrimSpace(t.Url)
	if a == "" {
		return "", fmt.Errorf("%w: Adresse des Tuners fehlt", ErrInvalid)
	}
	if !isWeb(a) {
		a = "http://" + a
	}
	u, err := url.Parse(a)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%w: Adresse des Tuners", ErrInvalid)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// device fragt das Gerät nach seinen Angaben. strict meldet auch, wenn es diese Abfrage nicht kennt (HDHR4).
func (h hdHomeRun) device(ctx context.Context, t *dto.TunerHostInfo, strict bool) (*hdDevice, error) {
	if d, ok := h.devices.Load(t.Id); ok && t.Id != "" {
		return d.(*hdDevice), nil
	}
	base, err := hdURL(t)
	if err != nil {
		return nil, err
	}
	d := &hdDevice{}
	if err := h.getJSON(ctx, base+"/discover.json", d); err != nil {
		var se *statusError
		if strict || !errors.As(err, &se) || se.code != http.StatusNotFound {
			return nil, err
		}
		d = &hdDevice{ModelNumber: "HDHR"}
	}
	if t.Id != "" {
		h.devices.Store(t.Id, d)
	}
	return d, nil
}

func (h hdHomeRun) lineup(ctx context.Context, t *dto.TunerHostInfo) ([]hdChannel, error) {
	d, err := h.device(ctx, t, false)
	if err != nil {
		return nil, err
	}
	a := d.LineupURL
	if a == "" {
		if a = d.BaseURL; a == "" {
			if a, err = hdURL(t); err != nil {
				return nil, err
			}
		}
		a += "/lineup.json"
	}
	var l []hdChannel
	if err := h.getJSON(ctx, a, &l); err != nil {
		return nil, err
	}
	if len(l) > maxChannels {
		return nil, fmt.Errorf("die Senderliste hat mehr als %d Einträge", maxChannels)
	}
	return slices.DeleteFunc(l, func(c hdChannel) bool { return bool(c.DRM) || t.ImportFavoritesOnly && !bool(c.Favorite) }), nil
}

func (h hdHomeRun) load(ctx context.Context, t *dto.TunerHostInfo) ([]Channel, error) {
	l, err := h.lineup(ctx, t)
	if err != nil {
		return nil, err
	}
	var r []Channel
	for _, c := range l {
		if u, err := url.Parse(c.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			h.log.Warn("Sender übergangen: Sehr alte HDHomeRun-Geräte ohne HTTP werden nicht unterstützt", "sender", c.GuideName)
			continue
		}
		r = append(r, Channel{Name: c.GuideName, Number: c.GuideNumber, ID: h.prefix() + c.GuideNumber, Path: c.URL, TunerHostID: t.Id,
			IsFavorite: dto.P(bool(c.Favorite)), IsHD: dto.P(bool(c.HD)), AudioCodec: c.AudioCodec, VideoCodec: c.VideoCodec})
	}
	return r, nil
}

type hdProfile struct {
	name          string
	width, height int
	bitrate       int
}

var hdProfiles = []hdProfile{{"heavy", 1920, 1080, 15_000_000}, {"internet540", 960, 540, 2_500_000}, {"internet480", 848, 480, 2_000_000},
	{"internet360", 640, 360, 1_500_000}, {"internet240", 432, 240, 1_000_000}, {"mobile", 1280, 720, 2_000_000}, {"internet720", 1280, 720, 8_000_000}}

// source ist GetMediaSource; ein unbekanntes Profil gilt als native.
func (h hdHomeRun) source(t *dto.TunerHostInfo, c *Channel, profile string) (dto.MediaSourceInfo, error) {
	base, err := hdURL(t)
	if err != nil {
		return dto.MediaSourceInfo{}, err
	}
	hd := c.IsHD == nil || *c.IsHD
	v := dto.MediaStream{Type: dto.MediaStreamTypeVideo, Index: -1, IsInterlaced: true, VideoRange: dto.VideoRangeSDR, VideoRangeType: dto.VideoRangeTypeSDR, Codec: c.VideoCodec, BitRate: dto.P(2_000_000)}
	a := dto.MediaStream{Type: dto.MediaStreamTypeAudio, Index: -1, Codec: c.AudioCodec, BitRate: dto.P(192_000)}
	if hd {
		v.BitRate, a.BitRate = dto.P(15_000_000), dto.P(448_000)
	}
	if n := slices.IndexFunc(hdProfiles, func(p hdProfile) bool { return strings.EqualFold(p.name, profile) }); n >= 0 {
		p := hdProfiles[n]
		v.IsInterlaced, v.Codec, v.Width, v.Height, v.BitRate = false, "h264", dto.P(p.width), dto.P(p.height), dto.P(p.bitrate)
	} else {
		profile = "native"
		if hd {
			v.Width, v.Height = dto.P(1920), dto.P(1080)
		}
	}
	switch {
	case strings.EqualFold(v.Codec, "mpeg2"):
		v.Codec = "mpeg2video"
	case strings.EqualFold(v.Codec, "h264"):
		v.NalLengthSize = "0"
	}
	s := newSource()
	s.Id = profile + "_" + md5(strings.SplitN(c.ID, "_", 3)[1]) + "_" + md5(base)
	s.Path, s.Protocol, s.MediaStreams, s.Container = base, dto.MediaProtocolUdp, []dto.MediaStream{v, a}, "ts"
	s.BufferMs, s.IgnoreDts, s.UseMostCompatibleTranscodingProfile = dto.P(0), true, true // das verlangen alle diese Tuner
	s.FallbackMaxStreamingBitrate, s.Bitrate = &t.FallbackMaxStreamingBitrate, dto.P(*v.BitRate+*a.BitRate)
	return s, nil
}

func (h hdHomeRun) sources(ctx context.Context, t *dto.TunerHostInfo, c *Channel) ([]dto.MediaSourceInfo, error) {
	d, err := h.device(ctx, t, false)
	if err != nil {
		return nil, err
	}
	names := []string{"native"}
	if d.transcodes() && t.AllowHWTranscoding {
		names = []string{"heavy", "internet540", "internet480", "internet360", "internet240", "mobile", "native"}
	}
	var l []dto.MediaSourceInfo
	for _, n := range names {
		q, err := h.source(t, c, n)
		if err != nil {
			return nil, err
		}
		l = append(l, q)
	}
	return l, nil
}

func (h hdHomeRun) stream(ctx context.Context, t *dto.TunerHostInfo, c *Channel, id string) (dto.MediaSourceInfo, bool, error) {
	profile, _, _ := strings.Cut(id, "_")
	d, err := h.device(ctx, t, false)
	if err != nil {
		return dto.MediaSourceInfo{}, false, err
	}
	if !d.transcodes() {
		profile = "native"
	}
	q, err := h.source(t, c, profile)
	if err != nil {
		return q, false, err
	}
	q.Protocol, q.Path = dto.MediaProtocolHttp, c.Path
	if profile = strings.SplitN(q.Id, "_", 2)[0]; profile != "native" { // sonst kennt der Tuner keine Angaben
		q.Path += "?transcode=" + profile
	}
	return q, true, nil
}

func (h hdHomeRun) validate(ctx context.Context, t *dto.TunerHostInfo) error {
	h.devices.Clear()
	d, err := h.device(ctx, t, true)
	var se *statusError
	if errors.As(err, &se) && se.code == http.StatusNotFound {
		return nil // HDHR4 kennt die Abfrage nicht
	}
	if err != nil {
		return err
	}
	t.DeviceId = d.DeviceID
	return nil
}

func (h hdHomeRun) info(ctx context.Context, address string) (*dto.TunerHostInfo, error) {
	t := &dto.TunerHostInfo{}
	t.SetDefaults()
	t.Type, t.Url = h.typ(), address
	d, err := h.device(ctx, t, false)
	if err != nil {
		return nil, err
	}
	t.DeviceId, t.FriendlyName, t.TunerCount = d.DeviceID, d.FriendlyName, d.TunerCount
	return t, nil
}

const discoverTime = 3 * time.Second

// discover sucht Geräte über einen Rundruf im Netz. Nur wer auf dem eigenen Port antwortet, wird anschließend über HTTP befragt.
func (h hdHomeRun) discover(ctx context.Context) ([]dto.TunerHostInfo, error) {
	h.devices.Clear()
	ctx, cancel := context.WithTimeout(ctx, discoverTime)
	defer cancel()
	c, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp4", ":0") // Go erlaubt Rundrufe von sich aus
	if err != nil {
		return nil, err
	}
	defer c.Close()
	question := []byte{0, 2, 0, 12, 1, 4, 255, 255, 255, 255, 2, 4, 255, 255, 255, 255, 115, 204, 125, 143}
	if _, err := c.WriteTo(question, &net.UDPAddr{IP: net.IPv4bcast, Port: 65001}); err != nil {
		return nil, err
	}
	_ = c.SetReadDeadline(time.Now().Add(discoverTime - time.Second))
	var seen []netip.Addr
	b := make([]byte, 8192)
	for len(seen) < 32 {
		n, from, err := c.ReadFrom(b)
		if err != nil {
			break // Zeit abgelaufen: alle haben geantwortet
		}
		if a, err := netip.ParseAddrPort(from.String()); err == nil && n > 13 && b[1] == 3 && a.Port() == 65001 && !slices.Contains(seen, a.Addr()) {
			seen = append(seen, a.Addr())
		}
	}
	var l []dto.TunerHostInfo
	for _, a := range seen {
		if t, err := h.info(ctx, "http://"+a.String()); err != nil {
			h.log.Warn("Gefundener Tuner antwortet nicht", "adresse", a, "fehler", err)
		} else {
			l = append(l, *t)
		}
	}
	return l, nil
}
