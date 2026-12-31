package transcode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Source ist eine geöffnete Medienquelle.
type Source struct {
	Info  dto.MediaSourceInfo
	Video bool // Medientyp des Titels ist Video
	// Open liest einen offenen Live-Stream direkt; nil, wenn es keinen gibt.
	Open func(ctx context.Context) (io.ReadCloser, error)

	item dto.ID
	from string // Quellen-ID vor dem Öffnen
}

// Access beschreibt den Anfragenden, soweit es hier darauf ankommt.
type Access struct {
	Token              string // für Adressen in Playlists
	User               string // wem Umwandlungen angerechnet werden; leer ohne Anmeldung
	Device             string // falls die Anfrage selbst kein Gerät nennt
	Address            string // Netzadresse, zählt nur ohne Anmeldung
	Local              bool   // Anfrage aus dem Heimnetz
	NoVideoTranscoding bool   // Recht EnableVideoPlaybackTranscoding fehlt
	NoAudioTranscoding bool   // Recht EnableAudioPlaybackTranscoding fehlt
}

// DiscFile ist ein Teil des Hauptfilms einer DVD oder Blu-ray.
type DiscFile struct {
	Path     string
	Duration time.Duration
}

// Deps sind die Abhängigkeiten. Nötig sind Options, Caps, Source, FFmpeg, TranscodeDir und LogDir; was sonst fehlt, entfällt.
type Deps struct {
	Options func() *dto.EncodingOptions
	Caps    Capabilities
	// Source liefert die Quelle zu Titel und Quellen-ID oder den Live-Stream. Die Rechte am Titel hat der Aufrufer schon geprüft, die an
	// der gewählten Fassung prüft Source.
	// ErrNotFound, wenn es sie nicht gibt. Ohne Quellen-ID ist die erste gemeint.
	Source func(ctx context.Context, itemID dto.ID, mediaSourceID, liveStreamID string) (*Source, error)
	Access func(r *http.Request) Access

	// SubtitleFile liefert einen Textuntertitel der Quelle als Datei, SubtitleCharset den Zeichensatz eines externen.
	SubtitleFile    func(ctx context.Context, src *Source, index int) (string, error)
	SubtitleCharset func(ctx context.Context, src *Source, index int) string
	// Fonts legt die Schriften der Quelle und einer externen Untertiteldatei ab und liefert ihren Ordner, "" wenn es keine gibt.
	Fonts func(ctx context.Context, src *Source, index int) (string, error)
	// Keyframes liefert Schlüsselbilder und Dauer in Ticks.
	Keyframes func(ctx context.Context, src *Source) ([]int64, int64, error)
	Trickplay func(ctx context.Context, itemID dto.ID, mediaSourceID string) ([]dto.TrickplayInfoDto, error)
	DiscFiles func(ctx context.Context, src *Source) ([]DiscFile, error)

	// Report meldet den Stand für die Sitzungsanzeige; nil löscht ihn.
	Report func(deviceID string, info *dto.TranscodingInfo)
	// OpenLive öffnet eine Quelle mit RequiresOpening, CloseLive gibt einen Live-Stream wieder frei.
	OpenLive  func(ctx context.Context, src *Source) (*Source, error)
	CloseLive func(liveStreamID, playSessionID string)
	// UniversalAudio entscheidet für /Audio/…/universal wie PlaybackInfo über Direktwiedergabe oder Umwandlung.
	UniversalAudio func(ctx context.Context, r *http.Request, itemID dto.ID, q AudioQuery) (*AudioDecision, error)

	HTTP         *http.Client // für entfernte Quellen
	Log          *slog.Logger
	FFmpeg       string
	TranscodeDir func() string // GetTranscodePath; gilt ab der nächsten Umwandlung
	LogDir       string
}

// Service liefert HLS und progressive Ausgabe.
type Service struct {
	*Manager
	d *Deps
}

// New prüft die Abhängigkeiten, legt den Transcode-Ordner an und leert ihn.
func New(d Deps) (*Service, error) {
	if d.Options == nil || d.Caps == nil || d.Source == nil || d.TranscodeDir == nil || d.FFmpeg == "" || d.LogDir == "" {
		return nil, errors.New("transcode: Abhängigkeiten unvollständig")
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.HTTP == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 30 * time.Second
		d.HTTP = &http.Client{Transport: t}
	}
	s := &Service{Manager: newManager(&d, d.Log), d: &d}
	dir := s.dir()
	if err := prepareDir(dir); err != nil {
		return nil, err
	}
	s.clearDir(dir)
	return s, nil
}

// dir ist GetTranscodePath.
func (s *Service) dir() string { return filepath.Clean(s.d.TranscodeDir()) }

func (s *Service) access(r *http.Request) Access {
	if s.d.Access == nil {
		return Access{User: "?"}
	}
	return s.d.Access(r)
}

// session ist eine Anfrage mit allem, was für den Aufruf von ffmpeg nötig ist.
type session struct {
	st  *State
	h   *EncodingHelper
	src *Source
	acc Access
	q   query
}

// open ist GetStreamingState.
func (s *Service) open(r *http.Request, req *Request, q query, t JobType, video bool) (*session, error) {
	ctx := r.Context()
	o := s.d.Options()
	h := NewEncodingHelper(s.d.Caps, o)
	x := &session{h: h, acc: s.access(r), q: q}
	url := r.URL.Path[strings.LastIndexByte(r.URL.Path, '.')+1:]
	if req.AudioCodec == "" {
		req.AudioCodec = inferAudioCodec(url)
	}
	st := &State{Req: req, Type: t, IsVideoRequest: video, RequestedURL: url, UserAgent: r.UserAgent(),
		NoVideoTranscoding: x.acc.NoVideoTranscoding, NoAudioTranscoding: x.acc.NoAudioTranscoding}
	x.st = st
	if video && strings.TrimSpace(req.VideoCodec) != "" {
		st.SupportedVideoCodecs = splitComma(req.VideoCodec)
		req.VideoCodec = first(st.SupportedVideoCodecs)
	}
	if strings.TrimSpace(req.AudioCodec) != "" {
		st.SupportedAudioCodecs = splitComma(req.AudioCodec)
		req.AudioCodec = firstMatch(st.SupportedAudioCodecs, h.canEncodeAudio)
	}
	if strings.TrimSpace(req.SubtitleCodec) != "" {
		st.SupportedSubtitleCodecs = splitComma(req.SubtitleCodec)
	}

	src, err := s.source(ctx, req)
	if err != nil {
		return nil, err
	}
	x.src = src
	st.IsInputVideo = src.Video
	h.attach(st, &src.Info)

	container := req.Container
	if container == "" && (strings.TrimSpace(req.LiveStreamID) != "" || src.Info.IsInfiniteStream) {
		container = "ts"
	}
	if container == "" {
		if req.Static {
			if container = st.InputContainer; strings.Contains(container, ",") {
				container = "" // eine Liste wie „mov,mp4,m4a“ sagt nichts über den Typ, der Dateiname schon
			}
		} else if container = outputExt(st, &src.Info); container == "" {
			return nil, badRequest("keine passende Dateiendung")
		}
	}
	st.OutputContainer = strings.TrimLeft(container, ".")

	st.OutputAudioCodec = req.AudioCodec
	st.OutputAudioChannels = h.audioChannels(st, st.AudioStream, st.OutputAudioCodec)
	if slices.Contains(losslessAudio, req.AudioCodec) {
		n := 0
		if st.AudioStream != nil {
			n = val(st.AudioStream.BitRate)
		}
		st.OutputAudioBitrate = &n
	} else {
		st.OutputAudioBitrate = dto.P(val(audioBitrate(req.AudioBitRate, req.AudioCodec, st.AudioStream, st.OutputAudioChannels)))
	}
	if video {
		h.chooseVideo(st)
	}

	ext := st.OutputContainer
	switch strings.ToLower(ext) {
	case "":
		ext = outputExt(st, &src.Info)
	case "mpegts":
		ext = "ts"
	case "matroska":
		ext = "mkv"
	}
	if !validName(ext) {
		return nil, badRequest("Container")
	}
	id := dto.MD5ID(st.MediaPath + "-" + st.UserAgent + "-" + req.DeviceID + "-" + req.PlaySessionID)
	st.OutputFilePath = filepath.Join(s.dir(), id.String()+"."+strings.ToLower(ext))
	return x, nil
}

// chooseVideo legt Codec, Bitrate und Auflösung der Ausgabe fest.
func (h *EncodingHelper) chooseVideo(st *State) {
	r, v := st.Req, st.VideoStream
	st.OutputVideoCodec = r.VideoCodec
	rate := videoBitrate(r, v, st.OutputVideoCodec)
	st.OutputVideoBitrate = &rate
	h.tryStreamCopy(st)
	if !st.copyVideo() {
		if r.Width == nil && r.Height == nil && r.MaxWidth == nil && r.MaxHeight == nil && v != nil && r.VideoBitRate != nil &&
			v.BitRate != nil && *r.VideoBitRate >= *v.BitRate {
			// genug Bitrate und keine Auflösung verlangt: nicht verkleinern
			if v.Width != nil || v.Height != nil {
				r.MaxWidth, r.MaxHeight = v.Width, v.Height
			}
		} else {
			var in *int
			if v != nil {
				in = v.BitRate
			}
			r.MaxWidth, r.MaxHeight = normalizeResolution(in, rate, scaleBitrate(rate, st.actualVideoCodec(), "h264"), r.MaxWidth,
				r.MaxHeight, st.targetFramerate())
		}
	}
	if a := st.AudioStream; a != nil && !st.copyAudio() && eq(a.Codec, st.OutputAudioCodec) {
		st.OutputAudioCodec = ""
		for _, c := range st.SupportedAudioCodecs {
			if !slices.Contains(losslessAudio, c) && h.canEncodeAudio(c) {
				st.OutputAudioCodec = c
				break
			}
		}
	}
}

func splitComma(s string) []string {
	return slices.DeleteFunc(strings.Split(s, ","), func(p string) bool { return p == "" })
}

func firstMatch(l []string, ok func(string) bool) string {
	if i := slices.IndexFunc(l, ok); i >= 0 {
		return l[i]
	}
	return first(l)
}

// source sucht die Quelle. Hat ein laufender Job derselben Wiedergabe sie erst öffnen müssen, bleibt es bei dieser.
func (s *Service) source(ctx context.Context, req *Request) (*Source, error) {
	live := strings.TrimSpace(req.LiveStreamID)
	// Immer fragen, auch bei laufendem Job: Source prüft, ob der Anfragende die Quelle sehen darf
	src, err := s.d.Source(ctx, req.ID, req.MediaSourceID, live)
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, ErrNotFound
	}
	if j := s.bySession(req.PlaySessionID); live == "" && src.Info.RequiresOpening && j != nil && j.Source.item == req.ID && j.Source.from == src.Info.Id {
		src = j.Source
	}
	c := *src
	if c.item = req.ID; c.from == "" {
		c.from = c.Info.Id
	}
	if limit := c.Info.FallbackMaxStreamingBitrate; live != "" && limit != nil && req.VideoBitRate != nil {
		req.VideoBitRate = dto.P(min(*req.VideoBitRate, *limit))
	}
	return &c, nil
}

// outputExt ist GetOutputFileExtension.
func outputExt(st *State, src *dto.MediaSourceInfo) string {
	if st.IsVideoRequest {
		switch strings.ToLower(st.Req.VideoCodec) {
		case "h264":
			return "ts"
		case "hevc", "av1":
			return "mp4"
		case "theora":
			return "ogv"
		case "vp8", "vp9", "vpx":
			return "webm"
		case "wmv":
			return "asf"
		}
	} else {
		switch strings.ToLower(st.Req.AudioCodec) {
		case "aac", "mp3", "wma":
			return strings.ToLower(st.Req.AudioCodec)
		case "vorbis":
			return "ogg"
		}
	}
	c, _, _ := strings.Cut(src.Container, ",")
	return strings.TrimSpace(c)
}

// prepare holt vor dem Start, was der Aufruf an Dateien braucht: Live-Stream, Untertitel, Schriften, Teile einer Disc.
func (s *Service) prepare(ctx context.Context, x *session, path string) error {
	st := x.st
	if err := prepareDir(filepath.Dir(path)); err != nil {
		return err
	}
	if st.MediaSource.RequiresOpening && st.Req.LiveStreamID == "" && s.d.OpenLive != nil {
		src, err := s.d.OpenLive(ctx, x.src)
		if err != nil {
			return err
		}
		c := *src
		c.item, c.from = x.src.item, x.src.from
		x.src = &c
		x.h.attach(st, &c.Info)
		if st.IsVideoRequest {
			x.h.tryStreamCopy(st)
		}
	}
	if ms := val(st.MediaSource.BufferMs); ms > 0 {
		if err := sleep(ctx, time.Duration(min(ms, 60000))*time.Millisecond); err != nil {
			return err
		}
	}
	if st.IsVideoRequest && !st.copyVideo() && x.acc.NoVideoTranscoding {
		return badRequest("Benutzer darf Video nicht umwandeln")
	}
	if t := val(st.MediaSource.VideoType); t == dto.VideoTypeDvd || t == dto.VideoTypeBluRay {
		if err := s.writeConcat(ctx, x, trimExt(path)+".concat"); err != nil {
			return err
		}
	}
	sub := st.SubtitleStream
	if sub == nil || !encodeSubtitle(st) || !isTextSub(sub) || st.copyVideo() {
		return nil
	}
	if sub.IsExternal {
		if s.d.SubtitleCharset != nil {
			st.SubtitleCharset = s.d.SubtitleCharset(ctx, x.src, sub.Index)
		}
	} else {
		if s.d.SubtitleFile == nil {
			return errors.New("eingebettete Untertitel lassen sich nicht herausziehen")
		}
		p, err := s.d.SubtitleFile(ctx, x.src, sub.Index)
		if err != nil {
			return fmt.Errorf("Untertitel %d: %w", sub.Index, err)
		}
		st.SubtitlePath = p
	}
	if s.d.Fonts != nil {
		dir, err := s.d.Fonts(ctx, x.src, sub.Index)
		if err != nil {
			s.log.Warn("Schriften nicht herausgelöst", "fehler", err) // kostet nur die Schrift, nicht das Bild
		}
		st.AttachmentDir = dir
	}
	return nil
}

// writeConcat schreibt die Liste für den concat-Demuxer. Sie liegt neben der Ausgabe und verschwindet mit ihr.
func (s *Service) writeConcat(ctx context.Context, x *session, path string) error {
	if s.d.DiscFiles == nil {
		return errors.New("DVD- und Blu-ray-Ordner werden nicht unterstützt")
	}
	files, err := s.d.DiscFiles(ctx, x.src)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, f := range files {
		if strings.ContainsAny(f.Path, "\r\n\x00") {
			return fmt.Errorf("Dateiname mit Zeilenumbruch: %q", f.Path)
		}
		fmt.Fprintf(&b, "file '%s'\nduration %s\n", strings.ReplaceAll(f.Path, "'", `'\''`), f64(f.Duration.Seconds()))
	}
	x.st.ConcatPath = path
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// run startet ffmpeg für x. path muss gesperrt sein. Gelingt es nicht, verschwindet auch, was ein früherer Lauf dort hinterlassen hat: Es gehört dann
// zu keinem Lauf mehr und bliebe sonst bis zum nächsten Start liegen.
func (s *Service) run(ctx context.Context, x *session, path string, args func() string) (*Job, error) {
	j, err := s.tryRun(ctx, x, path, args)
	if err != nil {
		s.deleteOutput(&Job{Path: path, Type: x.st.Type})
	}
	return j, err
}

func (s *Service) tryRun(ctx context.Context, x *session, path string, args func() string) (*Job, error) {
	o := &owner{user: x.acc.User, device: cmp.Or(x.st.Req.DeviceID, x.acc.Device), address: x.acc.Address}
	if err := s.admit(o); err != nil {
		s.release(x.st)
		return nil, err
	}
	defer s.started(o)
	if err := s.prepare(ctx, x, path); err != nil {
		s.release(x.st)
		return nil, err
	}
	return s.start(ctx, x.st, x.src, o, x.h.Env(x.st), args(), path)
}

// fail beantwortet Fehler wie ExceptionMiddleware.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // der Client ist weg
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, os.ErrNotExist):
		code = http.StatusNotFound
	case errors.Is(err, ErrBadRequest):
		code = http.StatusBadRequest
	case errors.Is(err, errBusy):
		code = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "10")
	}
	s.log.Error("Anfrage gescheitert", "pfad", r.URL.Path, "fehler", err)
	http.Error(w, "Error processing request.", code)
}

// oneRange ist die einzige Form von Range, die das Original beachtet. Alles andere, auch mehrere Bereiche, beantwortet es mit der ganzen Datei.
var oneRange = regexp.MustCompile(`^\s*bytes\s*=\s*(\d+-\d*|-\d+)\s*$`)

// ServeFile liefert eine Datei mit Range-Unterstützung; os.ErrNotExist, wenn es keine gibt.
func ServeFile(w http.ResponseWriter, r *http.Request, path, contentType string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		return err
	}
	if !i.Mode().IsRegular() {
		return os.ErrNotExist
	}
	if v := r.Header.Get("Range"); v != "" && !oneRange.MatchString(v) {
		r = r.Clone(r.Context())
		r.Header.Del("Range")
	}
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", i.ModTime(), f)
	return nil
}

func head(r *http.Request) bool { return r.Method == http.MethodHead }
