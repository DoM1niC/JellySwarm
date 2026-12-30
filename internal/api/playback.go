package api

import (
	"context"
	"net/http"
	"path"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// remotePlayback gibt Einträge verbundener Server wieder (remote.go). Die Rechte am Eintrag sind vorher geprüft.
type remotePlayback interface {
	// Owns meldet, ob ein Eintrag einem anderen Server gehört.
	Owns(id dto.ID) bool
	// PlaybackInfo beantwortet PlaybackInfo. In in stehen die Angaben aus Adresse und Inhalt zusammengeführt, das Geräteprofil auch aus der Sitzung.
	PlaybackInfo(c *Ctx, i *store.Item, in dto.PlaybackInfoDto) (*dto.PlaybackInfoResponse, error)
	// Stream beantwortet alles, was Inhalt liefert: Streams, HLS samt Segmenten, Datei und Download. c.Op nennt die Operation.
	Stream(c *Ctx, i *store.Item) error
}

// SetRemote gibt Anfragen zu Einträgen, die r besitzt, an r weiter.
func (s *Server) SetRemote(r remotePlayback) { s.elsewhere = r }

// remote ist die Wiedergabe des Servers, dem ein Eintrag gehört; nil = diesem.
func (s *Server) remote(id dto.ID) remotePlayback {
	if s.elsewhere != nil && s.elsewhere.Owns(id) {
		return s.elsewhere
	}
	return nil
}

// registerPlayback meldet an, was beim Abspielen gebraucht wird: playback_info.go, playback_files.go und hier die Streams.
func (s *Server) registerPlayback() {
	s.on("GetPlaybackInfo", s.playbackInfo)
	s.on("GetPostedPlaybackInfo", s.postedPlaybackInfo)
	s.on("OpenLiveStream", s.openLiveStream)
	s.on("CloseLiveStream", s.closeLiveStream)
	s.on("GetBitrateTestBytes", s.bitrateTest)
	s.on("GetFile", s.file)
	s.on("GetDownload", s.download)
	s.on("GetAdditionalPart", s.additionalParts)

	type serve = func(t *transcode.Service, c *Ctx, id dto.ID)
	video := func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeVideo(c.W, c.R, id, c.path["container"]) }
	audio := func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeAudio(c.W, c.R, id, c.path["container"]) }
	master := func(audio bool) serve {
		return func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeMaster(c.W, c.R, id, audio) }
	}
	variant := func(audio bool) serve {
		return func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeMain(c.W, c.R, id, audio) }
	}
	segment := func(audio bool) serve {
		return func(t *transcode.Service, c *Ctx, id dto.ID) {
			t.ServeSegment(c.W, c.R, id, audio, c.path["segmentid"], c.path["container"])
		}
	}
	for op, h := range map[string]serve{
		"GetVideoStream": video, "GetVideoStreamByContainer": video, "GetAudioStream": audio, "GetAudioStreamByContainer": audio,
		"GetMasterHlsVideoPlaylist": master(false), "GetMasterHlsAudioPlaylist": master(true),
		"GetVariantHlsVideoPlaylist": variant(false), "GetVariantHlsAudioPlaylist": variant(true),
		"GetHlsVideoSegment": segment(false), "GetHlsAudioSegment": segment(true),
		"GetLiveHlsStream":     func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeLive(c.W, c.R, id) },
		"GetHlsPlaylistLegacy": func(t *transcode.Service, c *Ctx, _ dto.ID) { t.ServeLegacyPlaylist(c.W, c.R, c.path["playlistid"]) },
		"GetHlsVideoSegmentLegacy": func(t *transcode.Service, c *Ctx, _ dto.ID) {
			t.ServeLegacySegment(c.W, c.R, c.path["playlistid"], c.path["segmentid"], c.path["segmentcontainer"])
		},
		"GetHlsAudioSegmentLegacy": func(t *transcode.Service, c *Ctx, _ dto.ID) {
			t.ServeLegacyAudioSegment(c.W, c.R, c.path["segmentid"], strings.ToLower(path.Ext(c.R.URL.Path)))
		},
	} {
		s.on(op, func(c *Ctx) error { return s.content(c, c.User(), h) })
	}
	s.on("GetUniversalAudioStream", func(c *Ctx) error {
		u, err := c.playbackUser(c.ID("userId"))
		if err != nil {
			return err
		}
		return s.content(c, u, func(t *transcode.Service, c *Ctx, id dto.ID) { t.ServeUniversalAudio(c.W, c.R, id) })
	})
	s.on("StopEncodingProcess", func(c *Ctx) error {
		c.Need("deviceId")
		c.Need("playSessionId")
		if s.Transcode == nil {
			return errNoTranscoder
		}
		s.Transcode.ServeStopEncoding(c.W, c.R)
		return nil
	})
}

var errNoTranscoder = &Error{Status: http.StatusServiceUnavailable, Text: "ffmpeg fehlt"}

// content lässt serve den Eintrag der Anfrage ausliefern. Die Rechte von u prüft streamSource; u ist nil bei API-Schlüsseln und ohne Anmeldung,
// die das Original für einige dieser Wege nicht verlangt.
func (s *Server) content(c *Ctx, u *store.User, serve func(*transcode.Service, *Ctx, dto.ID)) error {
	id := c.ID("itemId")
	if r := s.remote(id); r != nil {
		i, err := s.Item(c.R.Context(), id, u)
		if err != nil {
			return err
		}
		return r.Stream(c, i)
	}
	if s.Transcode == nil {
		return errNoTranscoder
	}
	c.R = c.R.WithContext(context.WithValue(c.R.Context(), viewerKey{}, viewer{c, u}))
	serve(s.Transcode, c, id)
	return nil
}

// viewer ist der Anfragende hinter einem Stream; transcode reicht ihn im Kontext an die Funktionen aus BuildTranscode durch.
type viewer struct {
	c    *Ctx
	user *store.User
}

type viewerKey struct{}

func viewerOf(ctx context.Context) viewer {
	v, _ := ctx.Value(viewerKey{}).(viewer)
	return v
}

// playbackUser ist UserFor, zählt aber einen unbekannten Benutzer wie das Original als keinen.
func (c *Ctx) playbackUser(id dto.ID) (*store.User, error) {
	u := c.User()
	if id.IsEmpty() || u != nil && id == u.ID {
		return u, nil
	}
	if !c.IsAdmin() {
		return nil, ErrForbidden
	}
	return c.S.Store.User(c.R.Context(), id)
}
