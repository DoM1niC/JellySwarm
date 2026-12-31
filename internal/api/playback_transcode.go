package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// FFmpegPath nennt das ffmpeg des Servers: Startangabe, dann Einstellung, dann das im Suchpfad.
func FFmpegPath(c *config.Manager) string {
	return cmp.Or(c.FFmpeg, c.Encoding().EncoderAppPath, "ffmpeg")
}

// BuildTranscode legt d.Transcode an. Vorher müssen Config, Store, Net, Library, Media, Probe und Sessions gesetzt sein; Transcode.Close beendet
// beim Herunterfahren alle Läufe. Dateien, die vom letzten Mal im Ordner für Umwandlungen liegen, werden gelöscht.
func BuildTranscode(ctx context.Context, d *Deps, ffmpeg string) error {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	caps, err := transcode.ProbeFFmpeg(ctx, ffmpeg)
	if err != nil {
		return err
	}
	s := &Server{} // nur für die Dienste; Wege hat er keine
	t := transcode.Deps{
		Options: d.Config.Encoding, Caps: caps, Source: s.streamSource, Access: s.streamAccess,
		SubtitleFile: s.burnInFile, SubtitleCharset: s.subtitleCharset, Fonts: s.fonts, Keyframes: s.keyframes, Trickplay: s.trickplayInfos,
		DiscFiles: s.discFiles,
		UniversalAudio: func(ctx context.Context, r *http.Request, id dto.ID, q transcode.AudioQuery) (*transcode.AudioDecision, error) {
			a, err := s.universalAudio(ctx, r, id, q)
			return a, streamError(err)
		},
		Log: d.Log, FFmpeg: ffmpeg, TranscodeDir: d.Config.Transcodes, LogDir: d.Config.Log,
	}
	if d.Sessions != nil {
		t.Report = d.Sessions.ReportTranscoding
	}
	if d.LiveTV != nil {
		t.OpenLive = func(ctx context.Context, src *transcode.Source) (*transcode.Source, error) {
			l, err := s.LiveTV.OpenStream(ctx, src.Info.OpenToken)
			if err != nil {
				return nil, streamError(asLiveError(err))
			}
			return liveSource(l, src.Video), nil
		}
		t.CloseLive = func(live, _ string) { d.LiveTV.CloseStream(live) }
		if d.Sessions != nil {
			t.CloseLive = d.Sessions.CloseLive
		}
	}
	if d.Transcode, err = transcode.New(t); err != nil {
		return err
	}
	s.Deps = *d
	if d.Bus != nil {
		event.On(d.Bus, func(e event.Playback) {
			if e.Kind != event.PlaybackStopped {
				d.Transcode.Ping(e.PlaySessionID) // auch bei Pause oder vollem Puffer, wenn keine Segmente mehr abgerufen werden
			}
		})
	}
	if d.Library != nil {
		d.Library.SetTrickplayHardware(func(src *dto.MediaSourceInfo, st *dto.MediaStream, width int, interval time.Duration, keyframesOnly bool) (*probe.FrameArguments, error) {
			a, err := s.Transcode.FrameArguments(src, st, width, interval, keyframesOnly, s.Config.Server().TrickplayOptions.EnableHwEncoding)
			return (*probe.FrameArguments)(a), err
		})
	}
	return nil
}

// streamError übersetzt Fehler der API für transcode, das seine Antworten selbst schreibt.
func streamError(err error) error {
	var e *Error
	if errors.As(err, &e) {
		switch e.Status {
		case http.StatusNotFound, http.StatusForbidden:
			return transcode.ErrNotFound
		case http.StatusBadRequest:
			return transcode.ErrBadRequest
		}
	}
	return err
}

// streamSource sucht die Quelle eines Streams und prüft, ob der Anfragende Titel und Fassung sehen darf.
func (s *Server) streamSource(ctx context.Context, id dto.ID, mediaSourceID, liveStreamID string) (*transcode.Source, error) {
	v := viewerOf(ctx)
	u := v.user
	if liveStreamID != "" {
		l, i, err := s.liveStream(ctx, liveStreamID, u)
		if err != nil {
			return nil, streamError(err)
		}
		return liveSource(l, i.MediaType == dto.MediaTypeVideo), nil
	}
	i, err := s.Item(ctx, id, u)
	if err != nil {
		return nil, streamError(err)
	}
	if !media.Playable(i) {
		return nil, transcode.ErrBadRequest
	}
	var l []dto.MediaSourceInfo
	if !s.live(i) {
		l, err = s.Media.LocalSources(ctx, i, u)
	} else if i.Kind != dto.BaseItemKindLiveTvChannel {
		if l, err = s.channelSources(ctx, i); err == nil && len(l) == 1 {
			return &transcode.Source{Info: l[0], Video: true, Open: follow(i.Path, func() bool { return s.live(i) })}, nil
		}
	} else if v.c == nil || u == nil && !v.c.Auth.IsAPIKey {
		return nil, transcode.ErrNotFound // einen Tuner belegt nur, wer angemeldet ist
	} else {
		l, err = s.channelSources(ctx, i)
	}
	if err != nil {
		return nil, err
	}
	n := 0
	if t := strings.TrimSpace(mediaSourceID); t != "" {
		want, err := dto.ParseID(t)
		if err != nil {
			return nil, transcode.ErrBadRequest
		}
		if n = slices.IndexFunc(l, func(q dto.MediaSourceInfo) bool { return q.Id == want.String() }); n < 0 && want == i.ID {
			n = 0 // der Titel selbst ist nur ein Platzhalter
		}
	}
	if n < 0 || n >= len(l) {
		return nil, transcode.ErrBadRequest
	}
	return &transcode.Source{Info: l[n], Video: i.MediaType == dto.MediaTypeVideo}, nil
}

func (s *Server) streamAccess(r *http.Request) transcode.Access {
	v := viewerOf(r.Context())
	if v.c == nil {
		return transcode.Access{}
	}
	a := transcode.Access{Token: v.c.Auth.Token, Local: s.Net.IsLocal(v.c.Client.IP), Device: v.c.Auth.DeviceID, Address: subnet(v.c.Client.IP)}
	if v.c.Auth.IsAPIKey {
		a.User = "ApiKey"
	}
	if v.user != nil {
		a.User = v.user.ID.String()
		a.NoVideoTranscoding = !v.user.Policy.EnableVideoPlaybackTranscoding
		a.NoAudioTranscoding = !v.user.Policy.EnableAudioPlaybackTranscoding
	}
	return a
}

// subnet fasst zusammen, was hinter einem Anschluss liegt: bei IPv6 ein /64.
func subnet(ip netip.Addr) string {
	if ip = ip.Unmap(); ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}

func track(q *dto.MediaSourceInfo, index int) (*dto.MediaStream, error) {
	n := slices.IndexFunc(q.MediaStreams, func(st dto.MediaStream) bool { return st.Index == index })
	if n < 0 {
		return nil, transcode.ErrNotFound
	}
	return &q.MediaStreams[n], nil
}

// burnInFile löst einen Textuntertitel zum Einbrennen heraus.
func (s *Server) burnInFile(ctx context.Context, src *transcode.Source, index int) (string, error) {
	st, err := track(&src.Info, index)
	if err != nil {
		return "", err
	}
	f, err := s.Probe.SubtitleFile(ctx, &src.Info, st)
	return f.Path, err
}

func (s *Server) subtitleCharset(ctx context.Context, src *transcode.Source, index int) string {
	st, err := track(&src.Info, index)
	if err != nil {
		return ""
	}
	name, err := s.Probe.SubtitleCharset(ctx, &src.Info, st)
	if err != nil {
		s.Log.Warn("Zeichensatz der Untertitel unbekannt", "datei", st.Path, "fehler", err)
	}
	return name
}

// fonts löst die Schriften aus der Mediendatei und aus einer externen .mks-Datei heraus.
func (s *Server) fonts(ctx context.Context, src *transcode.Source, index int) (string, error) {
	dir, ok := s.Probe.AttachmentFolder(src.Info.Id)
	if !ok {
		return "", nil
	}
	var err error
	any := false
	if len(src.Info.MediaAttachments) > 0 {
		any, err = true, s.Probe.ExtractAttachments(ctx, &src.Info, "")
	}
	if st, e := track(&src.Info, index); e == nil && st.IsExternal && strings.EqualFold(filepath.Ext(st.Path), ".mks") {
		any, err = true, errors.Join(err, s.Probe.ExtractAttachments(ctx, &src.Info, st.Path))
	}
	if !any {
		return "", nil
	}
	return dir, err
}

// keyframes liest die Schlüsselbilder aus der Datenbank, beim ersten Mal aus dem Index der Matroska-Datei.
func (s *Server) keyframes(ctx context.Context, src *transcode.Source) ([]int64, int64, error) {
	id, err := dto.ParseID(src.Info.Id)
	if err != nil {
		return nil, 0, err
	}
	if duration, ticks, ok := s.Store.Keyframes(ctx, id); ok {
		return ticks, duration, nil
	}
	k, err := probe.MatroskaKeyframes(src.Info.Path)
	if err != nil {
		return nil, 0, err
	}
	if err := s.Store.SaveKeyframes(ctx, id, k.DurationTicks, k.Ticks); err != nil {
		s.Log.Warn("Schlüsselbilder nicht gespeichert", "fehler", err)
	}
	return k.Ticks, k.DurationTicks, nil
}

// trickplayInfos nennt die Größen der Vorschaukacheln, die kleinste zuerst.
func (s *Server) trickplayInfos(ctx context.Context, id dto.ID, mediaSourceID string) ([]dto.TrickplayInfoDto, error) {
	if q, err := dto.ParseID(mediaSourceID); err == nil {
		id = q
	}
	m, err := s.Store.Trickplay(ctx, id)
	var l []dto.TrickplayInfoDto
	for _, width := range slices.Sorted(maps.Keys(m[id])) {
		l = append(l, m[id][width])
	}
	return l, err
}

// discFiles nennt die Dateien des Hauptfilms einer DVD oder Blu-ray mit ihrer Laufzeit.
func (s *Server) discFiles(ctx context.Context, src *transcode.Source) ([]transcode.DiscFile, error) {
	list := transcode.BluRayFiles
	if dto.V(src.Info.VideoType) == dto.VideoTypeDvd {
		list = func(dir string) ([]string, error) { return probe.DVDFiles(dir, 0) }
	}
	files, err := list(src.Info.Path)
	if err != nil {
		return nil, err
	}
	l := make([]transcode.DiscFile, len(files))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for n, f := range files {
		g.Go(func() (err error) {
			defer rescue.Error(s.Log, "Auslesen einer Disc", &err)
			i, err := s.Probe.Probe(ctx, probe.Request{Source: &dto.MediaSourceInfo{Path: f, Protocol: dto.MediaProtocolFile}})
			if err != nil {
				return err
			}
			l[n] = transcode.DiscFile{Path: f, Duration: time.Duration(dto.V(i.RunTimeTicks)) * 100}
			return nil
		})
	}
	return l, g.Wait()
}
