package transcode

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ServeVideo liefert /Videos/{id}/stream[.container]; container stammt aus dem Pfad und darf leer sein.
func (s *Service) ServeVideo(w http.ResponseWriter, r *http.Request, itemID dto.ID, container string) {
	s.serveStream(w, r, itemID, container, dto.EncodingContextStreaming, true)
}

// ServeAudio liefert /Audio/{id}/stream[.container].
func (s *Service) ServeAudio(w http.ResponseWriter, r *http.Request, itemID dto.ID, container string) {
	s.serveStream(w, r, itemID, container, dto.EncodingContextStatic, false)
}

func (s *Service) serveStream(w http.ResponseWriter, r *http.Request, itemID dto.ID, container string, ec dto.EncodingContext, video bool) {
	q, err := parseQuery(r.URL.RawQuery)
	if err == nil && !validName(container) {
		err = badRequest("Container")
	}
	if err == nil && container != "" {
		q = q.with("container", container)
	}
	if err == nil {
		var req *Request
		if req, err = parseRequest(q, itemID, dto.SubtitleDeliveryMethodEncode, ec); err == nil {
			err = s.stream(w, r, req, q, video)
		}
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

func (s *Service) stream(w http.ResponseWriter, r *http.Request, req *Request, q query, video bool) error {
	x, err := s.open(r, req, q, Progressive, video)
	if err != nil {
		return err
	}
	st := x.st
	if t := val(st.MediaSource.VideoType); req.Static && !(video && st.InputProtocol == dto.MediaProtocolFile &&
		(t == dto.VideoTypeDvd || t == dto.VideoTypeBluRay)) {
		defer s.release(st)
		return s.static(w, r, x)
	}

	path := st.OutputFilePath
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Content-Type", MimeType(path))
	if head(r) {
		s.release(st)
		return nil
	}
	j, err := s.progressive(r.Context(), x, path)
	if err != nil {
		w.Header().Del("Accept-Ranges")
		return err
	}
	defer s.end(j)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	s.pump(w, r, f, j, writeWait(st))
	return nil
}

func (s *Service) progressive(ctx context.Context, x *session, path string) (*Job, error) {
	unlock, err := s.lock(ctx, path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if fileExists(path) {
		s.release(x.st)
		return s.begin(path, Progressive), nil
	}
	return s.run(ctx, x, path, func() string {
		if x.st.IsVideoRequest {
			return x.h.progressiveVideo(x.st)
		}
		return x.h.progressiveAudio(x.st)
	})
}

// writeWait ist, wie lange ein Client nichts abnehmen darf, bevor er getrennt wird: Bei einem Live-Stream belegte er sonst weiter einen Tuner.
// Alles andere darf beliebig lange angehalten bleiben, dafür steht 0.
func writeWait(st *State) time.Duration {
	if st.MediaSource.LiveStreamId == "" {
		return 0
	}
	return 2 * time.Minute
}

// pump reicht eine wachsende Datei weiter (ProgressiveFileStream), bis der Lauf zu Ende ist oder 30 Sekunden nichts kommt. Mit wait > 0 endet
// es auch, wenn der Client so lange nichts abnimmt.
func (s *Service) pump(w http.ResponseWriter, r *http.Request, f io.Reader, j *Job, wait time.Duration) {
	rc := http.NewResponseController(w)
	if wait > 0 {
		defer rc.SetWriteDeadline(time.Time{})
	}
	buf := make([]byte, 128<<10)
	idle := time.Now()
	for {
		last := j != nil && j.exited()
		n, err := f.Read(buf)
		if n > 0 {
			if wait > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(wait))
			}
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			if j != nil {
				j.addDownloaded(n)
			}
			idle = time.Now()
			continue
		}
		if err != nil && err != io.EOF || last || j == nil && time.Since(idle) > 30*time.Second {
			return
		}
		_ = rc.Flush()
		if sleep(r.Context(), 50*time.Millisecond) != nil {
			return
		}
	}
}

// static liefert die Quelle unverändert.
func (s *Service) static(w http.ResponseWriter, r *http.Request, x *session) error {
	st := x.st
	if x.src.Open != nil {
		f, err := x.src.Open(r.Context())
		if err != nil {
			return err
		}
		defer f.Close()
		w.Header().Set("Content-Type", "video/mp2t")
		if !head(r) {
			s.pump(w, r, f, nil, writeWait(st))
		}
		return nil
	}
	switch st.InputProtocol {
	case dto.MediaProtocolHttp:
		return s.remote(w, r, st)
	case dto.MediaProtocolFile:
	default:
		return badRequest("Protokoll %s lässt sich nicht unverändert ausliefern", st.InputProtocol)
	}
	ct := mimeType("."+st.OutputContainer, "")
	if ct == "" {
		ct = MimeType(st.MediaPath)
	}
	if !st.MediaSource.IsInfiniteStream {
		return ServeFile(w, r, st.MediaPath, ct)
	}
	f, err := os.Open(st.MediaPath)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", ct)
	if !head(r) {
		s.pump(w, r, f, nil, writeWait(st))
	}
	return nil
}

// remote reicht eine entfernte Quelle durch (GetStaticRemoteStreamResult).
func (s *Service) remote(w http.ResponseWriter, r *http.Request, st *State) error {
	u, err := url.Parse(st.MediaPath)
	if err != nil || !eqAny(u.Scheme, "http", "https") {
		return badRequest("Quelle ist keine Webadresse")
	}
	out, err := http.NewRequestWithContext(r.Context(), http.MethodGet, st.MediaPath, nil)
	if err != nil {
		return badRequest("Quelle ist keine Webadresse")
	}
	if ua := header(st, "User-Agent"); ua != "" {
		out.Header.Set("User-Agent", ua)
	}
	if v := r.Header.Get("Range"); v != "" {
		out.Header.Set("Range", v)
	}
	res, err := s.d.HTTP.Do(out)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err // ohne Adresse, sie kann Zugangsdaten enthalten
		}
		return err
	}
	defer res.Body.Close()
	h := w.Header()
	for _, k := range []string{"Content-Range", "Content-Length", "Accept-Ranges"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	if h.Get("Accept-Ranges") == "" {
		h.Set("Accept-Ranges", map[bool]string{true: "bytes", false: "none"}[res.StatusCode == http.StatusPartialContent])
	}
	ct := res.Header.Get("Content-Type")
	if !hasPrefix(ct, "video/") && !hasPrefix(ct, "audio/") && !contains(ct, "mpegurl") {
		ct = "application/octet-stream" // sonst liefe fremdes HTML unter unserer Adresse
	}
	h.Set("Content-Type", ct)
	w.WriteHeader(res.StatusCode)
	if !head(r) {
		_, _ = io.Copy(w, res.Body)
	}
	return nil
}

// AudioQuery ist, was die Entscheidung für /universal braucht.
type AudioQuery struct {
	MediaSourceID          string
	Profile                *dto.DeviceProfile
	TranscodingContainer   string
	TranscodingProtocol    *dto.MediaStreamProtocol
	MaxStreamingBitrate    *int
	MaxAudioChannels       *int
	StartTimeTicks         int64
	EnableAudioVbrEncoding bool
}

// AudioDecision ist die gewählte Quelle mit SupportsDirectPlay/-Stream, TranscodingContainer und TranscodingSubProtocol.
type AudioDecision struct {
	Source        *dto.MediaSourceInfo
	PlaySessionID string
	Reasons       []dto.TranscodeReason
}

// ServeUniversalAudio liefert /Audio/{id}/universal: Direktwiedergabe, HLS oder progressive Umwandlung nach den Fähigkeiten des Geräts.
func (s *Service) ServeUniversalAudio(w http.ResponseWriter, r *http.Request, itemID dto.ID) {
	if err := s.universal(w, r, itemID); err != nil {
		s.fail(w, r, err)
	}
}

func (s *Service) universal(w http.ResponseWriter, r *http.Request, itemID dto.ID) error {
	if s.d.UniversalAudio == nil {
		return ErrNotFound
	}
	q, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		return err
	}
	b := &binder{q: q}
	codec, container := b.name("audioCodec"), b.name("transcodingContainer")
	sampleRate := b.int("maxAudioSampleRate", 1, maxRate)
	bitDepth := b.int("maxAudioBitDepth", 1, 64)
	channels := b.int("maxAudioChannels", 1, maxChannels)
	transcodeChannels := b.int("transcodingAudioChannels", 1, maxChannels)
	maxRate, rate := b.int("maxStreamingBitrate", 0, maxBits), b.int("audioBitRate", 0, maxBits)
	start := b.int64("startTimeTicks", 0, maxTicks)
	vbr := b.bool("enableAudioVbrEncoding", true)
	redirect, remote := b.bool("enableRedirection", true), b.bool("enableRemoteMedia", false)
	var proto *dto.MediaStreamProtocol
	if b.str("transcodingProtocol") != "" {
		proto = dto.P(enum(b, "transcodingProtocol", dto.MediaStreamProtocolHttp))
	}
	if b.err != nil {
		return b.err
	}
	source := q.get("mediaSourceId")
	profile := audioProfile(splitComma(q.get("container")), container, codec, proto, transcodeChannels, sampleRate, bitDepth, channels)
	dec, err := s.d.UniversalAudio(r.Context(), r, itemID, AudioQuery{MediaSourceID: source, Profile: profile,
		TranscodingContainer: container, TranscodingProtocol: proto, MaxStreamingBitrate: maxRate, MaxAudioChannels: channels,
		StartTimeTicks: val(start), EnableAudioVbrEncoding: vbr})
	if err != nil {
		return err
	}
	if dec == nil || dec.Source == nil {
		return ErrNotFound
	}
	src := dec.Source
	if src.SupportsDirectPlay && src.Protocol == dto.MediaProtocolHttp && redirect && src.IsRemote && remote {
		http.Redirect(w, r, src.Path, http.StatusFound)
		return nil
	}

	req := NewRequest()
	req.ID, req.MediaSourceID, req.DeviceID, req.PlaySessionID = itemID, source, q.get("deviceId"), dec.PlaySessionID
	req.AudioCodec, req.EnableAudioVbrEncoding, req.StartTimeTicks = codec, vbr, start
	req.AudioSampleRate, req.MaxAudioBitDepth, req.MaxAudioChannels = sampleRate, bitDepth, channels
	req.AudioBitRate = some(rate, maxRate)
	req.TranscodeReasons = reasonString(dec.Reasons)
	req.Context = dto.EncodingContextStatic
	for _, p := range q {
		if c := p.key[0]; c >= 'a' && c <= 'z' {
			req.StreamOptions[strings.ToLower(p.key)] = p.value
		}
	}
	static := src.SupportsDirectStream
	if !static && src.TranscodingSubProtocol == dto.MediaStreamProtocolHls {
		seg := "ts" // HLS kennt nur ts und fMP4
		for _, c := range []string{container, src.TranscodingContainer} {
			if eqAny(c, "ts", "mp4") {
				seg = strings.ToLower(c)
			}
		}
		req.Container, req.SegmentContainer = "m3u8", seg
		if req.TranscodeReasons == string(dto.TranscodeReasonContainerNotSupported) {
			req.AudioCodec = "copy"
		}
		req.SubtitleMethod = dto.SubtitleDeliveryMethodHls
		return s.master(w, r, req, q, true)
	}
	req.Static = static
	if static {
		req.AudioBitRate = nil
	} else {
		if !validName(src.TranscodingContainer) {
			return badRequest("Container")
		}
		req.Container = src.TranscodingContainer
	}
	req.AudioChannels, req.CopyTimestamps, req.SubtitleMethod = channels, true, dto.SubtitleDeliveryMethodEmbed
	req.EnableAudioVbrEncoding = false // das Original reicht die Angabe nur bei HLS weiter
	return s.stream(w, r, req, q, false)
}

// audioProfile ist GetDeviceProfile: ein Geräteprofil aus den Parametern. containers sind Einträge der Form „container|codec|codec“.
func audioProfile(containers []string, container, codec string, proto *dto.MediaStreamProtocol, transcodeChannels, sampleRate, bitDepth,
	channels *int) *dto.DeviceProfile {
	p := &dto.DeviceProfile{}
	for _, c := range containers {
		parts := strings.FieldsFunc(c, func(r rune) bool { return r == '|' })
		if len(parts) == 0 {
			continue
		}
		p.DirectPlayProfiles = append(p.DirectPlayProfiles, dto.DirectPlayProfile{Type: dto.DlnaProfileTypeAudio, Container: parts[0],
			AudioCodec: strings.Join(parts[1:], ",")})
	}
	if container == "" {
		container = "mp3"
	}
	if codec == "" {
		codec = "mp3"
	}
	t := dto.TranscodingProfile{Type: dto.DlnaProfileTypeAudio, Context: dto.EncodingContextStreaming, Container: container,
		AudioCodec: codec, Protocol: or(proto, dto.MediaStreamProtocolHttp)}
	if transcodeChannels != nil {
		t.MaxAudioChannels = itoa(*transcodeChannels)
	}
	p.TranscodingProfiles = append(p.TranscodingProfiles, t)
	var conds []dto.ProfileCondition
	limit := func(prop dto.ProfileConditionValue, v *int) {
		if v != nil {
			conds = append(conds, dto.ProfileCondition{Condition: dto.ProfileConditionTypeLessThanEqual, Property: prop, Value: itoa(*v)})
		}
	}
	limit(dto.ProfileConditionValueAudioSampleRate, sampleRate)
	limit(dto.ProfileConditionValueAudioBitDepth, bitDepth)
	limit(dto.ProfileConditionValueAudioChannels, channels)
	if len(conds) > 0 {
		p.CodecProfiles = append(p.CodecProfiles, dto.CodecProfile{Type: dto.CodecTypeAudio, Container: strings.Join(containers, ","),
			Conditions: conds})
	}
	return p
}

func reasonString(l []dto.TranscodeReason) string {
	s := make([]string, len(l))
	for i, r := range l {
		s[i] = string(r)
	}
	return strings.Join(s, ", ")
}
