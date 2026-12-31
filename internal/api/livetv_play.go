package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/stream"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// Wiedergabe von Sendern: Ein Client fragt nach den Quellen, öffnet eine davon (LiveStreams/Open oder autoOpenLiveStream) und spielt den Strom
// mit seiner LiveStreamId ab. Die Adresse beim Tuner bekommt er nie zu sehen, sie kann Zugangsdaten enthalten.

// live meldet, was keine feste Länge hat: Sender und Dateien, in die gerade aufgenommen wird.
func (s *Server) live(i *store.Item) bool {
	return i.Kind == dto.BaseItemKindLiveTvChannel || s.LiveTV != nil && i.Path != "" && s.LiveTV.Recording(i.Path) != nil
}

// channelSources sind die noch ungeöffneten Quellen eines Senders oder die einer laufenden Aufnahme. Ist kein Tuner mehr dafür da, gibt es keine.
func (s *Server) channelSources(ctx context.Context, i *store.Item) ([]dto.MediaSourceInfo, error) {
	if i.Kind != dto.BaseItemKindLiveTvChannel {
		if q := s.LiveTV.RecordingSource(ctx, i); q != nil {
			return []dto.MediaSourceInfo{*q}, nil
		}
		return nil, nil
	}
	l, err := s.LiveTV.Sources(ctx, i)
	if err != nil && ctx.Err() == nil {
		if !errors.Is(err, livetv.ErrNotFound) {
			s.Log.Warn("Quellen des Senders nicht zu ermitteln", "sender", i.Name, "fehler", err)
		}
		return nil, nil
	}
	return l, err
}

// liveStream liefert einen offenen Strom und seinen Sender, wenn u diesen sehen darf.
func (s *Server) liveStream(ctx context.Context, id string, u *store.User) (*livetv.LiveStream, *store.Item, error) {
	if s.LiveTV == nil {
		return nil, nil, ErrNotFound
	}
	l := s.LiveTV.Stream(id)
	if l == nil {
		return nil, nil, ErrNotFound
	}
	i, err := s.Item(ctx, l.Channel(), u)
	return l, i, err
}

func liveSource(l *livetv.LiveStream, video bool) *transcode.Source {
	src := &transcode.Source{Info: l.Source(), Video: video}
	if l.Shared() {
		src.Open = l.Open
	}
	return src
}

// viaServer sperrt die direkte Wiedergabe, wenn der Client dafür die Adresse des Tuners bräuchte. Geteilte Ströme liefert der Server aus, die
// übrigen packt er um.
func viaServer(l []media.PlaybackSource) {
	for n := range l {
		if l[n].LiveStreamId != "" && !stream.Published(&l[n].MediaSourceInfo) {
			l[n].SupportsDirectPlay = false
		}
	}
}

// publish ersetzt die Adressen geöffneter Ströme durch die des Servers aus Sicht des Clients und nimmt fremde heraus.
func (s *Server) publish(c *Ctx, l []dto.MediaSourceInfo) {
	for n := range l {
		q := &l[n]
		if q.LiveStreamId != "" && stream.Published(q) {
			stream.PublishLiveStream(q, s.Net.APIURL(c.Client), network.BasePath(s.Config.Network()))
			continue
		}
		q.Path, q.EncoderPath, q.RequiredHttpHeaders = "", "", map[string]string{}
	}
}

// openedSource öffnet einen Sender für u und bereitet ihn für das Gerät auf (MediaInfoHelper.OpenMediaSource).
func (s *Server) openedSource(c *Ctx, u *store.User, token string, in *dto.PlaybackInfoDto, playSession string) (*dto.MediaSourceInfo, error) {
	ctx := c.R.Context()
	id, err := livetv.TokenChannel(token)
	if err != nil {
		return nil, err
	}
	i, err := s.Item(ctx, id, u)
	if err != nil {
		return nil, err
	}
	l, err := s.LiveTV.OpenStream(ctx, token)
	if err != nil {
		if e := asError(asLiveError(err)); e.Status != http.StatusInternalServerError {
			return nil, e
		}
		s.Log.Error("Sender nicht geöffnet", "sender", i.Name, "fehler", err)
		return nil, &Error{Status: http.StatusBadGateway, Text: "Der Sender liefert nichts."}
	}
	q, ask := l.Source(), *in
	ask.MediaSourceId = q.Id
	r, err := s.sourcesFor(c, i, u, []dto.MediaSourceInfo{q}, &ask, playSession)
	if err != nil {
		s.LiveTV.CloseStream(l.ID)
		return nil, err
	}
	return &r[0], nil
}

// sourcesFor trägt in Quellen eines Senders ein, was u und das Gerät damit anfangen können.
func (s *Server) sourcesFor(c *Ctx, i *store.Item, u *store.User, l []dto.MediaSourceInfo, in *dto.PlaybackInfoDto, playSession string) ([]dto.MediaSourceInfo, error) {
	p, err := s.Media.Prepare(c.R.Context(), i, u, l)
	if err != nil {
		return nil, err
	}
	viaServer(p)
	out := make([]dto.MediaSourceInfo, len(p))
	for n := range p {
		out[n] = p[n].MediaSourceInfo
	}
	if in.DeviceProfile != nil {
		r := stream.NewRequest(in)
		r.PlaySessionID, r.IsLiveTvChannel = playSession, i.Kind == dto.BaseItemKindLiveTvChannel
		if out, _, err = s.decide(c, i, u, p, r, in.MaxStreamingBitrate); err != nil {
			return nil, err
		}
	}
	s.publish(c, out)
	for n := range out {
		out[n].Container = stream.NormalizeContainer(out[n].Container, in.DeviceProfile, dto.DlnaProfileTypeVideo, nil)
	}
	return out, nil
}

// livePlaybackInfo ist PlaybackInfo für Sender: ungeöffnete Quellen, eine geöffnete (liveStreamId) oder, mit autoOpenLiveStream, gleich eine neue.
func (s *Server) livePlaybackInfo(c *Ctx, i *store.Item, u *store.User, in *dto.PlaybackInfoDto) error {
	ctx := c.R.Context()
	var l []dto.MediaSourceInfo
	if in.LiveStreamId != "" {
		x, channel, err := s.liveStream(ctx, in.LiveStreamId, u)
		if err != nil {
			return err
		}
		i, l = channel, []dto.MediaSourceInfo{x.Source()}
		in.MediaSourceId = l[0].Id
	} else {
		var err error
		if l, err = s.channelSources(ctx, i); err != nil {
			return err
		}
		if in.MediaSourceId != "" && in.MediaSourceId != i.ID.String() { // der Sender selbst ist nur ein Platzhalter
			l = slices.DeleteFunc(l, func(q dto.MediaSourceInfo) bool { return q.Id != in.MediaSourceId })
		}
	}
	a := dto.PlaybackInfoResponse{MediaSources: dto.List[dto.MediaSourceInfo]{}}
	if len(l) == 0 {
		a.ErrorCode = dto.P(dto.PlaybackErrorCodeNoCompatibleStream)
		return c.JSON(a)
	}
	a.PlaySessionId = dto.NewID().String()
	if q := &l[0]; dto.V(in.AutoOpenLiveStream) && q.RequiresOpening && q.LiveStreamId == "" {
		x, err := s.openedSource(c, u, q.OpenToken, in, a.PlaySessionId)
		if err != nil {
			return err
		}
		a.MediaSources = append(a.MediaSources, *x)
		return c.JSON(a)
	}
	var err error
	if a.MediaSources, err = s.sourcesFor(c, i, u, l, in, a.PlaySessionId); err != nil {
		return err
	}
	return c.JSON(a)
}

func (s *Server) openLiveStream(c *Ctx) error {
	var in dto.OpenLiveStreamDto
	if err := c.BodyOptional(&in); err != nil {
		return err
	}
	text := func(to *string, name string) {
		if v := c.Str(name); v != "" {
			*to = v
		}
	}
	text(&in.OpenToken, "openToken")
	text(&in.PlaySessionId, "playSessionId")
	if in.OpenToken == "" {
		return Bad("")
	}
	id := c.ID("userId")
	if id.IsEmpty() {
		id = dto.V(in.UserId)
	}
	u, err := c.playbackUser(id)
	if err != nil {
		return err
	}
	override(&in.MaxStreamingBitrate, c.Int("maxStreamingBitrate"))
	override(&in.StartTimeTicks, c.Int64("startTimeTicks"))
	override(&in.AudioStreamIndex, c.Int("audioStreamIndex"))
	override(&in.SubtitleStreamIndex, c.Int("subtitleStreamIndex"))
	override(&in.MaxAudioChannels, c.Int("maxAudioChannels"))
	override(&in.EnableDirectPlay, c.Bool("enableDirectPlay"))
	override(&in.EnableDirectStream, c.Bool("enableDirectStream"))
	override(&in.AlwaysBurnInSubtitleWhenTranscoding, c.Bool("alwaysBurnInSubtitleWhenTranscoding"))
	if in.DeviceProfile == nil && s.Sessions != nil {
		in.DeviceProfile = s.Sessions.Capabilities(c.Auth.DeviceID).DeviceProfile
	}
	q, err := s.openedSource(c, u, in.OpenToken, &dto.PlaybackInfoDto{
		DeviceProfile: in.DeviceProfile, MaxStreamingBitrate: in.MaxStreamingBitrate, StartTimeTicks: in.StartTimeTicks, AudioStreamIndex: in.AudioStreamIndex, SubtitleStreamIndex: in.SubtitleStreamIndex,
		MaxAudioChannels: in.MaxAudioChannels, EnableDirectPlay: in.EnableDirectPlay, EnableDirectStream: in.EnableDirectStream, AlwaysBurnInSubtitleWhenTranscoding: in.AlwaysBurnInSubtitleWhenTranscoding,
	}, in.PlaySessionId)
	if err != nil {
		return err
	}
	return c.JSON(dto.LiveStreamResponse{MediaSource: *q})
}

func (s *Server) closeLiveStream(c *Ctx) error {
	live := c.Need("liveStreamId")
	if id, err := s.session(c); err == nil {
		s.Sessions.ForgetLive(live, id)
	}
	s.LiveTV.CloseStream(live)
	return c.NoContent()
}

// liveStreamFile liefert einen geteilten Strom, solange er läuft. Der Weg braucht wie im Original keine Anmeldung: Die Kennung ist zufällig, steht
// nur in Antworten an Berechtigte und gilt nur, bis der Strom endet.
func (s *Server) liveStreamFile(c *Ctx) error {
	id := c.Need("streamId")
	if c.Need("container") == "m3u8" { // die gekürzte Liste eines HLS-Senders für ffmpeg
		text, ok := s.LiveTV.Manifest(c.R.Context(), id)
		if !ok {
			return ErrNotFound
		}
		h := c.W.Header()
		h.Set("Content-Type", transcode.MimeType("file.m3u8"))
		h.Set("Cache-Control", "no-store")
		_, err := io.WriteString(c.W, text)
		return err
	}
	l := s.LiveTV.SharedStream(id)
	if l == nil {
		return ErrNotFound
	}
	return s.pumpLive(c, transcode.MimeType("file."+c.Need("container")), l.Open)
}

// liveRecordingFile liefert die Datei einer laufenden Aufnahme und folgt ihr, solange sie wächst.
func (s *Server) liveRecordingFile(c *Ctx) error {
	id := c.Need("recordingId")
	path, ok := s.LiveTV.ActiveRecording(id)
	if !ok {
		return ErrNotFound
	}
	return s.pumpLive(c, transcode.MimeType(path), follow(path, func() bool { _, ok := s.LiveTV.ActiveRecording(id); return ok }))
}

func follow(path string, running func() bool) func(context.Context) (io.ReadCloser, error) {
	return func(ctx context.Context) (io.ReadCloser, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		return &growing{File: f, ctx: ctx, running: running}, nil
	}
}

func (s *Server) pumpLive(c *Ctx, contentType string, open func(context.Context) (io.ReadCloser, error)) error {
	h := c.W.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if c.R.Method == http.MethodHead {
		return nil
	}
	f, err := open(c.R.Context())
	if err != nil {
		return err
	}
	defer f.Close()
	rc, b := http.NewResponseController(c.W), make([]byte, 128<<10)
	defer rc.SetWriteDeadline(time.Time{})
	for {
		n, err := f.Read(b)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute)) // ein angehaltener Client darf puffern, aber nicht ewig einen Tuner halten
			if _, err := c.W.Write(b[:n]); err != nil {
				return nil
			}
			_ = rc.Flush()
		}
		if err != nil {
			return nil
		}
	}
}

// growing liest eine Datei, die noch geschrieben wird (ProgressiveFileStream).
type growing struct {
	*os.File
	ctx     context.Context
	running func() bool
}

func (g *growing) Read(b []byte) (int, error) {
	for {
		last := !g.running() // vor dem Lesen, sonst fehlte, was dazwischen noch kam
		n, err := g.File.Read(b)
		if n > 0 || err != io.EOF || last {
			return n, err
		}
		select {
		case <-g.ctx.Done():
			return 0, g.ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
