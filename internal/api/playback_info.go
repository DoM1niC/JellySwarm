package api

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/stream"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// playbackInfo nennt nur die Quellen; ohne Geräteprofil gibt es nichts zu entscheiden.
func (s *Server) playbackInfo(c *Ctx) error {
	return s.answerPlaybackInfo(c, dto.PlaybackInfoDto{}, c.ID("userId"))
}

func (s *Server) postedPlaybackInfo(c *Ctx) error {
	var in dto.PlaybackInfoDto
	if err := c.BodyOptional(&in); err != nil {
		return err
	}
	// Ältere Clients schicken die Angaben in der Adresse; dort gehen sie vor
	id := c.ID("userId")
	if id.IsEmpty() && in.UserId != nil {
		id = *in.UserId
	}
	override(&in.MaxStreamingBitrate, c.Int("maxStreamingBitrate"))
	override(&in.StartTimeTicks, c.Int64("startTimeTicks"))
	override(&in.AudioStreamIndex, c.Int("audioStreamIndex"))
	override(&in.SubtitleStreamIndex, c.Int("subtitleStreamIndex"))
	override(&in.MaxAudioChannels, c.Int("maxAudioChannels"))
	override(&in.AutoOpenLiveStream, c.Bool("autoOpenLiveStream"))
	override(&in.EnableDirectPlay, c.Bool("enableDirectPlay"))
	override(&in.EnableDirectStream, c.Bool("enableDirectStream"))
	override(&in.EnableTranscoding, c.Bool("enableTranscoding"))
	override(&in.AllowVideoStreamCopy, c.Bool("allowVideoStreamCopy"))
	override(&in.AllowAudioStreamCopy, c.Bool("allowAudioStreamCopy"))
	if v := c.Str("mediaSourceId"); v != "" {
		in.MediaSourceId = v
	}
	if v := c.Str("liveStreamId"); v != "" {
		in.LiveStreamId = v
	}
	if in.DeviceProfile == nil && s.Sessions != nil {
		in.DeviceProfile = s.Sessions.Capabilities(c.Auth.DeviceID).DeviceProfile
	}
	return s.answerPlaybackInfo(c, in, id)
}

func override[T any](to **T, v *T) {
	if v != nil {
		*to = v
	}
}

func (s *Server) answerPlaybackInfo(c *Ctx, in dto.PlaybackInfoDto, userID dto.ID) error {
	u, err := c.playbackUser(userID)
	if err != nil {
		return err
	}
	i, err := s.Item(c.R.Context(), c.ID("itemId"), u)
	if err != nil {
		return err
	}
	if r := s.remote(i.ID); r != nil {
		if u != nil {
			in.UserId = &u.ID
		}
		a, err := r.PlaybackInfo(c, i, in)
		if err != nil {
			return err
		}
		return c.JSON(a)
	}
	if strings.TrimSpace(in.LiveStreamId) != "" {
		return ErrNotFound // Tuner gibt es nicht, also auch keine offenen Live-Streams; aus demselben Grund entfällt AutoOpenLiveStream
	}
	l, err := s.playbackSources(c.R.Context(), i, u, in.MediaSourceId)
	if err != nil {
		return err
	}
	a := dto.PlaybackInfoResponse{MediaSources: dto.List[dto.MediaSourceInfo]{}}
	if len(l) == 0 {
		a.ErrorCode = dto.P(dto.PlaybackErrorCodeNoCompatibleStream)
		return c.JSON(a)
	}
	a.PlaySessionId = dto.NewID().String()
	if in.DeviceProfile == nil {
		for _, q := range l {
			a.MediaSources = append(a.MediaSources, q.MediaSourceInfo)
		}
		return c.JSON(a)
	}
	r := stream.NewRequest(&in)
	r.PlaySessionID = a.PlaySessionId
	if a.MediaSources, _, err = s.decide(c, i, u, l, r, in.MaxStreamingBitrate); err != nil {
		return err
	}
	return c.JSON(a)
}

// playbackSources liefert die abspielbaren Quellen eines Eintrags, auf Wunsch nur eine (MediaInfoHelper.GetPlaybackInfo).
func (s *Server) playbackSources(ctx context.Context, i *store.Item, u *store.User, mediaSourceID string) ([]media.PlaybackSource, error) {
	if !media.Playable(i) {
		return nil, Bad("")
	}
	l, err := s.Media.PlaybackSources(ctx, i, u)
	if err != nil {
		return nil, err
	}
	if len(l) > 0 && unprobed(i, &l[0].MediaSourceInfo) {
		// Netzadressen aus .strm-Dateien liest erst die Wiedergabe aus; scheitert das, geht es mit den bekannten Angaben weiter
		o := library.RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, Images: dto.MetadataRefreshModeDefault, EnableRemoteContent: dto.P(true)}
		if _, err := s.Library.Refresh(ctx, i, o); err != nil {
			s.Log.Warn("Quelle nicht ausgelesen", "eintrag", i.ID, "fehler", err)
		} else if n, err := s.Store.Item(ctx, i.ID); err != nil {
			return nil, err
		} else if n != nil {
			if l, err = s.Media.PlaybackSources(ctx, n, u); err != nil {
				return nil, err
			}
		}
	}
	if strings.TrimSpace(mediaSourceID) != "" {
		l = slices.DeleteFunc(l, func(q media.PlaybackSource) bool { return !strings.EqualFold(q.Id, mediaSourceID) })
	}
	return l, nil
}

// unprobed meldet Netzadressen und Quellen, von denen die eigentliche Spur nicht bekannt ist.
func unprobed(i *store.Item, q *dto.MediaSourceInfo) bool {
	if strings.HasSuffix(strings.ToLower(i.Path), ".strm") {
		return true
	}
	want := dto.MediaStreamTypeVideo
	switch i.MediaType {
	case dto.MediaTypeAudio:
		want = dto.MediaStreamTypeAudio
	case dto.MediaTypeVideo:
	default:
		return false
	}
	return !slices.ContainsFunc(q.MediaStreams, func(st dto.MediaStream) bool { return st.Type == want })
}

// decide wählt für jede Quelle den Weg zum Gerät und ordnet sie danach (SetDeviceSpecificData, SortMediaSources). Die Gründe für eine Umwandlung
// stehen je Quelle in der zweiten Antwort. r enthält, was der Client angibt; maxBitrate ist sein Wunsch ohne die Vorgabe des Profils.
func (s *Server) decide(c *Ctx, i *store.Item, u *store.User, l []media.PlaybackSource, r stream.Request, maxBitrate *int) (
	[]dto.MediaSourceInfo, map[string][]dto.TranscodeReason, error) {
	if u == nil {
		return nil, nil, Bad("") // die Rechte hängen am Benutzer; ein API-Schlüssel muss einen nennen
	}
	p := &u.Policy
	r.ItemID, r.MediaType, r.DeviceID, r.AccessToken = i.ID, i.MediaType, c.Auth.DeviceID, c.Auth.Token
	r.Policy = stream.UserPolicy{
		AllowAudioTranscoding: p.EnableAudioPlaybackTranscoding, AllowVideoTranscoding: p.EnableVideoPlaybackTranscoding,
		AllowRemuxing: p.EnablePlaybackRemuxing, ForceRemoteTranscoding: p.ForceRemoteSourceTranscoding, RemoteBitrateLimit: p.RemoteClientBitrateLimit,
	}
	r.ServerBitrateLimit, r.IsLocalNetwork = s.Config.Server().RemoteClientBitrateLimit, s.Net.IsLocal(c.Client.IP)
	if s.Transcode != nil {
		r.Support = s.Transcode
	}
	out, reasons := make([]dto.MediaSourceInfo, len(l)), map[string][]dto.TranscodeReason{}
	for n := range l {
		r.AudioIndexSource = l[n].AudioIndexSource
		info, err := stream.FillSource(&l[n].MediaSourceInfo, r)
		if err != nil {
			s.Log.Warn("Geräteprofil nicht auswertbar", "gerät", c.Auth.Device, "fehler", err)
			return nil, nil, Bad("")
		}
		if info != nil {
			reasons[l[n].Id] = info.TranscodeReasons.List()
		}
		out[n] = l[n].MediaSourceInfo
	}
	stream.SortSources(out, maxBitrate, i.ID)
	return out, reasons, nil
}

// universalAudio entscheidet für /Audio/…/universal.
func (s *Server) universalAudio(ctx context.Context, _ *http.Request, id dto.ID, q transcode.AudioQuery) (*transcode.AudioDecision, error) {
	v := viewerOf(ctx)
	i, err := s.Item(ctx, id, v.user)
	if err != nil {
		return nil, err
	}
	l, err := s.playbackSources(ctx, i, v.user, q.MediaSourceID)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrNotFound
	}
	for n := range l {
		l[n].TranscodingContainer = q.TranscodingContainer
		if q.TranscodingProtocol != nil {
			l[n].TranscodingSubProtocol = *q.TranscodingProtocol
		}
	}
	r := stream.NewRequest(&dto.PlaybackInfoDto{DeviceProfile: q.Profile, MediaSourceId: q.MediaSourceID, MaxStreamingBitrate: q.MaxStreamingBitrate,
		MaxAudioChannels: q.MaxAudioChannels, StartTimeTicks: &q.StartTimeTicks})
	r.PlaySessionID = dto.NewID().String()
	out, reasons, err := s.decide(v.c, i, v.user, l, r, q.MaxStreamingBitrate)
	if err != nil {
		return nil, err
	}
	best := &out[0]
	best.Container = stream.NormalizeContainer(best.Container, q.Profile, dto.DlnaProfileTypeVideo, nil)
	return &transcode.AudioDecision{Source: best, PlaySessionID: r.PlaySessionID, Reasons: reasons[best.Id]}, nil
}

// openLiveStream: Kennungen zum Öffnen vergeben nur Tuner und Plugins, die es hier nicht gibt.
func (s *Server) openLiveStream(c *Ctx) error {
	var in dto.OpenLiveStreamDto
	if err := c.BodyOptional(&in); err != nil {
		return err
	}
	if c.Str("openToken") == "" && in.OpenToken == "" {
		return Bad("")
	}
	return ErrNotFound
}

func (s *Server) closeLiveStream(c *Ctx) error {
	c.Need("liveStreamId")
	return c.NoContent()
}

const maxBitrateTest = 100_000_000

// bitrateTest liefert Zufallsdaten, damit kein Vermittler auf dem Weg sie packt.
func (s *Server) bitrateTest(c *Ctx) error {
	n := 102400
	if v := c.Int("size"); v != nil {
		n = *v
	}
	if n < 1 || n > maxBitrateTest {
		return badField("size", "The requested size must be greater than or equal to 1 and less than or equal to "+strconv.Itoa(maxBitrateTest))
	}
	h := c.W.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.Itoa(n))
	var seed [32]byte
	for i := range seed {
		seed[i] = byte(rand.Uint32())
	}
	_, _ = io.CopyN(c.W, rand.NewChaCha8(seed), int64(n)) // bricht ab, wenn der Client geht
	return nil
}
