package api

import (
	"net/http"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func (s *Server) registerReports() {
	s.on("ReportPlaybackStart", func(c *Ctx) error {
		var i dto.PlaybackStartInfo
		if err := c.report(&i); err != nil {
			return err
		}
		return s.playbackStart(c, i)
	})
	s.on("ReportPlaybackProgress", func(c *Ctx) error {
		var i dto.PlaybackProgressInfo
		if err := c.report(&i); err != nil {
			return err
		}
		return s.playbackProgress(c, i)
	})
	s.on("ReportPlaybackStopped", func(c *Ctx) error {
		var i dto.PlaybackStopInfo
		if err := c.report(&i); err != nil {
			return err
		}
		return s.playbackStopped(c, i)
	})
	s.on("PingPlaybackSession", func(c *Ctx) error {
		id := c.Need("playSessionId")
		if s.Transcode != nil {
			s.Transcode.Ping(id)
		}
		return c.NoContent()
	})
	// Die alten Wege nennen alles in der Adresse.
	s.on("OnPlaybackStart", func(c *Ctx) error {
		return s.playbackStart(c, dto.PlaybackStartInfo{ItemId: c.ID("itemId"), MediaSourceId: c.Str("mediaSourceId"), AudioStreamIndex: c.Int("audioStreamIndex"), SubtitleStreamIndex: c.Int("subtitleStreamIndex"),
			PlayMethod: c.playMethod(), LiveStreamId: c.Str("liveStreamId"), PlaySessionId: c.Str("playSessionId"), CanSeek: c.BoolOr("canSeek", false)})
	})
	s.on("OnPlaybackProgress", func(c *Ctx) error {
		wiederholen, _ := EnumOf[dto.RepeatMode](c, "repeatMode")
		return s.playbackProgress(c, dto.PlaybackProgressInfo{ItemId: c.ID("itemId"), MediaSourceId: c.Str("mediaSourceId"), PositionTicks: c.Int64("positionTicks"), AudioStreamIndex: c.Int("audioStreamIndex"),
			SubtitleStreamIndex: c.Int("subtitleStreamIndex"), VolumeLevel: c.Int("volumeLevel"), PlayMethod: c.playMethod(), LiveStreamId: c.Str("liveStreamId"), PlaySessionId: c.Str("playSessionId"),
			RepeatMode: wiederholen, IsPaused: c.BoolOr("isPaused", false), IsMuted: c.BoolOr("isMuted", false)})
	})
	s.on("OnPlaybackStopped", func(c *Ctx) error {
		return s.playbackStopped(c, dto.PlaybackStopInfo{ItemId: c.ID("itemId"), MediaSourceId: c.Str("mediaSourceId"), NextMediaType: c.Str("nextMediaType"), PositionTicks: c.Int64("positionTicks"),
			LiveStreamId: c.Str("liveStreamId"), PlaySessionId: c.Str("playSessionId")})
	})
}

// report liest eine Wiedergabemeldung. Sie kann die ganze Warteschlange enthalten; die Sitzung behält sie, darum die engere Grenze.
func (c *Ctx) report(ziel any) error {
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, 4<<20)
	return c.Body(ziel)
}

func (c *Ctx) playMethod() dto.PlayMethod {
	if m, ok := EnumOf[dto.PlayMethod](c, "playMethod"); ok {
		return m
	}
	return dto.PlayMethodTranscode
}

// validPlayMethod ist ValidatePlayMethod: Ohne laufende Umwandlung ist es keine. Die eines verbundenen Servers zählt mit.
func (s *Server) validPlayMethod(m dto.PlayMethod, playSessionID string) dto.PlayMethod {
	if (m == dto.PlayMethodTranscode || m == "") && !(s.Transcode != nil && s.Transcode.Active(playSessionID) || s.Remote != nil && s.Remote.Active(playSessionID)) {
		return dto.PlayMethodDirectPlay
	}
	return m
}

func (s *Server) playbackStart(c *Ctx, i dto.PlaybackStartInfo) error {
	i.PlayMethod = s.validPlayMethod(i.PlayMethod, i.PlaySessionId)
	id, err := s.session(c)
	if err != nil {
		return err
	}
	return done(c, s.Sessions.PlaybackStart(c.R.Context(), id, i))
}

func (s *Server) playbackProgress(c *Ctx, i dto.PlaybackProgressInfo) error {
	i.PlayMethod = s.validPlayMethod(i.PlayMethod, i.PlaySessionId)
	id, err := s.session(c)
	if err != nil {
		return err
	}
	return done(c, s.Sessions.PlaybackProgress(c.R.Context(), id, i))
}

func (s *Server) playbackStopped(c *Ctx, i dto.PlaybackStopInfo) error {
	if s.Transcode != nil && strings.TrimSpace(i.PlaySessionId) != "" {
		s.Transcode.Stop(c.Auth.DeviceID, i.PlaySessionId)
	}
	id, err := s.session(c)
	if err != nil {
		return err
	}
	return done(c, s.Sessions.PlaybackStopped(c.R.Context(), id, i))
}
