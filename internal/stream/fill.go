package stream

import (
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// UserPolicy sind die Rechte eines Nutzers, die die Wiedergabe betreffen.
type UserPolicy struct {
	AllowAudioTranscoding  bool // EnableAudioPlaybackTranscoding
	AllowVideoTranscoding  bool // EnableVideoPlaybackTranscoding
	AllowRemuxing          bool // EnablePlaybackRemuxing
	ForceRemoteTranscoding bool // ForceRemoteSourceTranscoding
	RemoteBitrateLimit     int  // RemoteClientBitrateLimit; 0 = Grenze des Servers
}

// Apply sperrt an der Quelle, was der Nutzer nicht darf. Gehört wie im Original (GetPlaybackMediaSources) vor FillSource.
func (p UserPolicy) Apply(src *dto.MediaSourceInfo, kind dto.MediaType) {
	switch kind {
	case dto.MediaTypeAudio:
		src.SupportsTranscoding = p.AllowAudioTranscoding
	case dto.MediaTypeVideo:
		src.SupportsTranscoding = p.AllowVideoTranscoding
		src.SupportsDirectStream = p.AllowRemuxing
	}
}

// Request sind die Angaben zu einer PlaybackInfo-Anfrage. Die Wahrheitswerte setzt NewRequest auf die Vorgaben.
type Request struct {
	ItemID          dto.ID
	MediaType       dto.MediaType // Audio oder Video
	IsLiveTvChannel bool          // bei Sendern prüft das Original die Rechte hier nicht
	Profile         *dto.DeviceProfile
	Policy          UserPolicy
	Support         TranscoderSupport

	DeviceID, AccessToken, PlaySessionID, MediaSourceID string

	MaxBitrate         *int // Wunsch des Clients, sonst MaxStreamingBitrate des Profils
	ServerBitrateLimit int  // RemoteClientBitrateLimit des Servers
	IsLocalNetwork     bool // im lokalen Netz gelten die Grenzen nicht

	StartTimeTicks                                          int64
	AudioStreamIndex, SubtitleStreamIndex, MaxAudioChannels *int
	AudioIndexSource                                        AudioIndexSource

	EnableDirectPlay, EnableDirectStream, EnableTranscoding bool
	AllowVideoStreamCopy, AllowAudioStreamCopy              bool
	AlwaysBurnInSubtitleWhenTranscoding                     bool
}

// NewRequest übernimmt die Angaben des Clients; was fehlt, ist erlaubt. Ziel, Nutzer und Sitzung ergänzt der Aufrufer.
func NewRequest(d *dto.PlaybackInfoDto) Request {
	if d == nil {
		d = &dto.PlaybackInfoDto{}
	}
	yes := func(p *bool) bool { return p == nil || *p }
	r := Request{
		MediaType: dto.MediaTypeVideo, Profile: d.DeviceProfile, MediaSourceID: d.MediaSourceId, MaxBitrate: d.MaxStreamingBitrate,
		StartTimeTicks: dto.V(d.StartTimeTicks), AudioStreamIndex: d.AudioStreamIndex, SubtitleStreamIndex: d.SubtitleStreamIndex,
		MaxAudioChannels: d.MaxAudioChannels, EnableDirectPlay: yes(d.EnableDirectPlay), EnableDirectStream: yes(d.EnableDirectStream),
		EnableTranscoding: yes(d.EnableTranscoding), AllowVideoStreamCopy: yes(d.AllowVideoStreamCopy), AllowAudioStreamCopy: yes(d.AllowAudioStreamCopy),
		AlwaysBurnInSubtitleWhenTranscoding: dto.V(d.AlwaysBurnInSubtitleWhenTranscoding),
	}
	if r.MaxBitrate == nil && r.Profile != nil {
		r.MaxBitrate = r.Profile.MaxStreamingBitrate
	}
	return r
}

// maxBitrate verbindet den Wunsch des Clients mit der Grenze für Zugriffe von außen.
func (r *Request) maxBitrate() *int {
	limit := r.Policy.RemoteBitrateLimit
	if limit <= 0 {
		limit = r.ServerBitrateLimit
	}
	if limit <= 0 || r.IsLocalNetwork {
		return r.MaxBitrate
	}
	if r.MaxBitrate != nil {
		limit = min(limit, *r.MaxBitrate)
	}
	return &limit
}

// FillSource entscheidet für eine Quelle und trägt das Ergebnis ein (SetDeviceSpecificData): Supports…, TranscodingUrl,
// Standardspuren, Adressen der Untertitel und Anhänge. nil ohne Fehler: Für diese Quelle geht nichts.
func FillSource(src *dto.MediaSourceInfo, r Request) (*Info, error) {
	o := Options{
		// EnableDirectStream bleibt aus: Umpacken über HTTP ist im Original abgeschaltet und läuft als Transcode mit Kopie.
		EnableDirectPlay: true, AllowAudioStreamCopy: r.AllowAudioStreamCopy, AllowVideoStreamCopy: r.AllowVideoStreamCopy,
		AlwaysBurnInSubtitleWhenTranscoding: r.AlwaysBurnInSubtitleWhenTranscoding,
		ItemID:                              r.ItemID, MediaSources: []*dto.MediaSourceInfo{src}, Profile: r.Profile, DeviceID: r.DeviceID,
		Support: r.Support, AudioIndexSource: r.AudioIndexSource, MaxAudioChannels: r.MaxAudioChannels, MaxBitrate: r.maxBitrate(),
	}
	if equal(r.MediaSourceID, src.Id) {
		o.MediaSourceID, o.AudioStreamIndex, o.SubtitleStreamIndex = r.MediaSourceID, r.AudioStreamIndex, r.SubtitleStreamIndex
	}
	src.SupportsDirectPlay = src.SupportsDirectPlay && r.EnableDirectPlay
	src.SupportsDirectStream = src.SupportsDirectStream && r.EnableDirectStream && r.AllowVideoStreamCopy
	src.SupportsTranscoding = src.SupportsTranscoding && r.EnableTranscoding
	slog.Debug("Rechte für die Wiedergabe", "umpacken", r.Policy.AllowRemuxing, "video", r.Policy.AllowVideoTranscoding, "ton", r.Policy.AllowAudioTranscoding)

	decide := BestVideo
	if r.MediaType == dto.MediaTypeAudio {
		decide = BestAudio
	}
	info, err := decide(o)
	if err != nil {
		return nil, err
	}
	if info != nil {
		info.PlaySessionID, info.StartPositionTicks = r.PlaySessionID, r.StartTimeTicks
		r.applyInfo(src, info)
	}
	for i := range src.MediaAttachments {
		a := &src.MediaAttachments[i]
		a.DeliveryUrl = "/Videos/" + r.ItemID.Dashed() + "/" + src.Id + "/Attachments/" + strconv.Itoa(a.Index)
	}
	return info, nil
}

func (r *Request) applyInfo(src *dto.MediaSourceInfo, info *Info) {
	src.SupportsDirectPlay = info.PlayMethod == dto.PlayMethodDirectPlay
	src.SupportsDirectStream = src.SupportsDirectPlay // Player werten das nicht als eigenen Weg
	src.SupportsTranscoding = r.mayTranscode() && (info.PlayMethod == dto.PlayMethodDirectStream || src.TranscodingContainer != "" ||
		slices.ContainsFunc(info.DeviceProfile.TranscodingProfiles, func(p dto.TranscodingProfile) bool {
			return p.Type == info.MediaType && p.Context == dto.EncodingContextStreaming
		}))

	burnIn := ""
	if info.AlwaysBurnInSubtitleWhenTranscoding {
		burnIn = "&alwaysBurnInSubtitleWhenTranscoding=true"
	}
	switch {
	case src.IsRemote && r.Policy.ForceRemoteTranscoding:
		src.SupportsDirectPlay, src.SupportsDirectStream = false, false
		src.TranscodingUrl = info.ToURL("", r.AccessToken, "&allowVideoStreamCopy=false&allowAudioStreamCopy=false") + burnIn
		src.TranscodingContainer, src.TranscodingSubProtocol = info.Container, info.SubProtocol
	case !src.SupportsDirectPlay && src.SupportsTranscoding:
		info.PlayMethod = dto.PlayMethodTranscode
		src.TranscodingUrl = info.ToURL("", r.AccessToken, "")
		if !r.AllowVideoStreamCopy {
			src.TranscodingUrl += "&allowVideoStreamCopy=false"
		}
		if !r.AllowAudioStreamCopy {
			src.TranscodingUrl += "&allowAudioStreamCopy=false"
		}
		src.TranscodingUrl += burnIn
	}

	src.DefaultSubtitleStreamIndex = info.SubtitleStreamIndex
	for _, s := range info.Subtitles(r.Support, false, false, "", r.AccessToken) {
		for i := range src.MediaStreams {
			m := &src.MediaStreams[i]
			if m.Type != dto.MediaStreamTypeSubtitle || m.Index != s.Index {
				continue
			}
			m.DeliveryMethod = dto.P(s.DeliveryMethod)
			if s.DeliveryMethod == dto.SubtitleDeliveryMethodExternal {
				m.DeliveryUrl, m.IsExternalUrl = s.URL, dto.P(s.IsExternalURL)
			}
		}
	}
	src.DefaultAudioStreamIndex = info.AudioStreamIndex
}

// mayTranscode: Bei Video genügt eines der Rechte; was davon wirklich erlaubt ist, prüft erst die Umwandlung.
func (r *Request) mayTranscode() bool {
	switch {
	case r.IsLiveTvChannel:
		return true
	case r.MediaType == dto.MediaTypeAudio:
		return r.Policy.AllowAudioTranscoding
	}
	return r.Policy.AllowAudioTranscoding || r.Policy.AllowVideoTranscoding || r.Policy.AllowRemuxing
}

// SortSources ordnet die Quellen einer Antwort: zuerst die des gefragten Titels (dort liegt der Stand des Nutzers),
// dann nach Aufwand und Bitrate.
func SortSources(l []dto.MediaSourceInfo, maxBitrate *int, preferred dto.ID) {
	key := func(s *dto.MediaSourceInfo) []int64 {
		file := def(s.Protocol) == dto.MediaProtocolFile
		fits := int64(1)
		if maxBitrate != nil && s.Bitrate != nil {
			fits = 2 * order(*s.Bitrate <= *maxBitrate)
		}
		return []int64{
			order(!preferred.IsEmpty() && equal(s.Id, preferred.String())),
			order(s.SupportsDirectPlay && file),
			order(s.SupportsDirectPlay || s.SupportsDirectStream),
			order(file),
			fits,
		}
	}
	slices.SortStableFunc(l, func(a, b dto.MediaSourceInfo) int { return slices.Compare(key(&a), key(&b)) })
}

const liveStreamFiles = "/livetv/livestreamfiles/"

// Published meldet, ob dieser Server den Live-Stream selbst ausliefert.
func Published(src *dto.MediaSourceInfo) bool {
	u, err := url.Parse(src.Path)
	return err == nil && strings.Contains(strings.ToLower(u.EscapedPath()), liveStreamFiles)
}

// PublishLiveStream ersetzt die interne Adresse eines geöffneten Live-Streams durch eine, die der Client erreicht.
// serverURL ist die Adresse des Servers aus Sicht des Clients, baseURL der eingestellte Pfad davor (z. B. „/jellyfin“).
func PublishLiveStream(src *dto.MediaSourceInfo, serverURL, baseURL string) {
	if src.LiveStreamId == "" {
		return // fremde oder noch nicht geöffnete Quellen
	}
	if p, ok := publishedPath(serverURL, src.Path, def(src.Protocol), baseURL); ok {
		src.Path = p
	}
}

func publishedPath(serverURL, localPath string, protocol dto.MediaProtocol, baseURL string) (string, bool) {
	u, err := url.Parse(localPath)
	if err != nil || protocol != dto.MediaProtocolHttp || !u.IsAbs() {
		return "", false
	}
	path := u.EscapedPath()
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if baseURL != "" {
		if !hasPrefixFold(path, baseURL+"/") {
			return "", false
		}
		path = path[len(baseURL):]
	}
	if !hasPrefixFold(path, liveStreamFiles) {
		return "", false
	}
	prefix := strings.TrimRight(serverURL, "/")
	if baseURL != "" {
		p, err := url.Parse(prefix)
		if err != nil || !p.IsAbs() || !strings.HasSuffix(strings.ToLower(strings.TrimRight(p.Path, "/")), strings.ToLower(baseURL)) {
			prefix += baseURL
		}
	}
	return prefix + path, true
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && equal(s[:len(prefix)], prefix)
}
