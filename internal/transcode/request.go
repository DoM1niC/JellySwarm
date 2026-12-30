package transcode

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var (
	// ErrNotFound führt zu 404: Titel, Quelle, Live-Stream oder Datei gibt es nicht (mehr).
	ErrNotFound = errors.New("nicht gefunden")
	// ErrBadRequest führt zu 400.
	ErrBadRequest = errors.New("ungültige Anfrage")
)

func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrBadRequest}, a...)...)
}

// maxQuery begrenzt die Abfrage: Sie steht in jeder Zeile der Playlist (Kestrel begrenzt die Anfragezeile ebenso).
const maxQuery = 8 << 10

type param struct{ key, value string }

// query hält Abfrageparameter in ihrer Reihenfolge; Namen gelten unabhängig von Groß- und Kleinschreibung.
type query []param

// parseQuery liest die Abfrage selbst: net/url verwirft Werte mit „;“, die das alte „params“ aber braucht.
func parseQuery(raw string) (query, error) {
	if len(raw) > maxQuery {
		return nil, badRequest("Abfrage zu lang")
	}
	var q query
	for _, part := range strings.Split(raw, "&") {
		k, v, _ := strings.Cut(part, "=")
		k, err1 := url.QueryUnescape(k)
		v, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			return nil, badRequest("Abfrage nicht readable")
		}
		if k != "" {
			q = append(q, param{k, v})
		}
	}
	return q, nil
}

func (q query) get(name string) string {
	for _, p := range q {
		if strings.EqualFold(p.key, name) {
			return p.value
		}
	}
	return ""
}

// with setzt einen Wert, alle gleichnamigen entfallen; das Original bleibt unverändert.
func (q query) with(name, value string) query {
	out, found := make(query, 0, len(q)+1), false
	for _, p := range q {
		if !strings.EqualFold(p.key, name) {
			out = append(out, p)
		} else if !found {
			out, found = append(out, param{p.key, value}), true
		}
	}
	if !found {
		out = append(out, param{name, value})
	}
	return out
}

// without liefert die Abfrage ohne diesen Namen.
func (q query) without(name string) query {
	return slices.DeleteFunc(slices.Clone(q), func(p param) bool { return strings.EqualFold(p.key, name) })
}

// readable lässt die Zeichen stehen, die auch UrlEncoder.Default stehen lässt.
var readable = strings.NewReplacer("+", "%20", "%21", "!", "%24", "$", "%28", "(", "%29", ")", "%2A", "*", "%2C", ",", "%3A", ":", "%3B", ";",
	"%40", "@")

func escape(s string) string { return readable.Replace(url.QueryEscape(s)) }

// String schreibt gleichnamige Parameter hintereinander, wie es QueryHelpers im Original tut.
func (q query) String() string {
	var b strings.Builder
	sep := byte('?')
	for i, p := range q {
		same := func(o param) bool { return strings.EqualFold(o.key, p.key) }
		if slices.ContainsFunc(q[:i], same) {
			continue
		}
		for _, o := range q[i:] {
			if same(o) {
				b.WriteByte(sep)
				b.WriteString(escape(p.key) + "=" + escape(o.value))
				sep = '&'
			}
		}
	}
	return b.String()
}

// binder liest typisierte Parameter; der erste Fehler bleibt stehen.
type binder struct {
	q   query
	err error
}

func (b *binder) fail(name string) {
	if b.err == nil {
		b.err = badRequest("Parameter %s", name)
	}
}

func (b *binder) str(name string) string { return b.q.get(name) }

// name liest Codec- und Containernamen gegen das Muster des Originals.
func (b *binder) name(name string) string {
	v := b.str(name)
	if !validName(v) {
		b.fail(name)
		return ""
	}
	return v
}

func number(s string, lo, hi int64) (*int64, bool) {
	if s = strings.TrimSpace(s); s == "" {
		return nil, true
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < lo || n > hi {
		return nil, false
	}
	return &n, true
}

func (b *binder) int64(name string, lo, hi int64) *int64 {
	n, ok := number(b.str(name), lo, hi)
	if !ok {
		b.fail(name)
	}
	return n
}

// int liest eine Zahl; 0 gilt als nicht angegeben, wo sie keinen Sinn ergibt.
func (b *binder) int(name string, lo, hi int64) *int {
	n := b.int64(name, min(lo, 0), hi)
	if n == nil || *n == 0 && lo > 0 {
		return nil
	}
	return dto.P(int(*n))
}

func (b *binder) float(name string, hi float64) *float64 {
	s := strings.TrimSpace(b.str(name))
	if s == "" {
		return nil
	}
	f := parseFloat(s)
	if f == nil || *f < 0 || *f > hi {
		b.fail(name)
		return nil
	}
	if *f == 0 {
		return nil
	}
	return f
}

func (b *binder) bool(name string, def bool) bool {
	switch v := strings.TrimSpace(b.str(name)); {
	case v == "":
		return def
	case eq(v, "true"):
		return true
	case !eq(v, "false"):
		b.fail(name)
	}
	return false
}

func enum[T dto.Enum](b *binder, name string, def T) T {
	v := b.str(name)
	if v == "" {
		return def
	}
	e, err := dto.ParseEnum[T](v)
	if err != nil {
		b.fail(name)
		return def
	}
	return e
}

// Grenzen: großzügig genug für jedes echte Gerät, aber ohne Zahlen, die ffmpeg den Speicher füllen lassen.
const (
	maxSide     = 16384
	maxChannels = 64
	maxRate     = 1 << 20
	maxIndex    = 1 << 16
	maxBits     = math.MaxInt32
	maxTicks    = math.MaxInt64 / 4
)

// parseRequest liest die Parameter der Streaming-Controller.
func parseRequest(q query, id dto.ID, method dto.SubtitleDeliveryMethod, ctx dto.EncodingContext) (*Request, error) {
	b := &binder{q: q}
	r := NewRequest()
	r.ID = id
	r.Container, r.SegmentContainer = b.name("container"), b.name("segmentContainer")
	r.AudioCodec, r.VideoCodec, r.SubtitleCodec = b.name("audioCodec"), b.name("videoCodec"), b.name("subtitleCodec")
	r.Static = b.bool("static", false)
	r.Params, r.Tag = b.str("params"), b.str("tag")
	r.PlaySessionID, r.MediaSourceID = b.str("playSessionId"), b.str("mediaSourceId")
	r.DeviceID, r.LiveStreamID = b.str("deviceId"), b.str("liveStreamId")
	r.SegmentLength = b.int("segmentLength", 1, 3600)
	r.MinSegments = b.int("minSegments", 0, 100)
	r.EnableAutoStreamCopy = b.bool("enableAutoStreamCopy", true)
	r.AllowVideoStreamCopy = b.bool("allowVideoStreamCopy", true)
	r.AllowAudioStreamCopy = b.bool("allowAudioStreamCopy", true)
	r.AudioSampleRate = b.int("audioSampleRate", 1, maxRate)
	r.MaxAudioBitDepth = b.int("maxAudioBitDepth", 1, 64)
	r.AudioBitRate = b.int("audioBitRate", 0, maxBits)
	r.AudioChannels = b.int("audioChannels", 1, maxChannels)
	r.MaxAudioChannels = b.int("maxAudioChannels", 1, maxChannels)
	r.TranscodingMaxAudioChannels = b.int("transcodingMaxAudioChannels", 1, maxChannels)
	r.Profile, r.Level = b.str("profile"), b.str("level")
	if r.Level != "" && !levelRE.MatchString(r.Level) {
		b.fail("level")
	}
	r.Framerate, r.MaxFramerate = b.float("framerate", 1000), b.float("maxFramerate", 1000)
	r.CopyTimestamps = b.bool("copyTimestamps", false)
	r.StartTimeTicks = b.int64("startTimeTicks", 0, maxTicks)
	r.Width, r.Height = b.int("width", 1, maxSide), b.int("height", 1, maxSide)
	r.MaxWidth, r.MaxHeight = b.int("maxWidth", 1, math.MaxInt32), b.int("maxHeight", 1, math.MaxInt32)
	r.VideoBitRate = b.int("videoBitRate", 0, maxBits)
	r.SubtitleStreamIndex = b.int("subtitleStreamIndex", -1, maxIndex)
	r.AudioStreamIndex = b.int("audioStreamIndex", -1, maxIndex)
	r.VideoStreamIndex = b.int("videoStreamIndex", -1, maxIndex)
	r.SubtitleMethod = enum(b, "subtitleMethod", method)
	r.MaxRefFrames = b.int("maxRefFrames", 0, 64)
	r.MaxVideoBitDepth = b.int("maxVideoBitDepth", 1, 64)
	r.RequireAvc = b.bool("requireAvc", false)
	r.DeInterlace = b.bool("deInterlace", false)
	r.RequireNonAnamorphic = b.bool("requireNonAnamorphic", false)
	r.CPUCoreLimit = b.int("cpuCoreLimit", 0, 1024)
	r.EnableMpegtsM2TsMode = b.bool("enableMpegtsM2TsMode", false)
	r.TranscodeReasons = b.str("transcodeReasons")
	r.Context = enum(b, "context", ctx)
	r.EnableAudioVbrEncoding = b.bool("enableAudioVbrEncoding", true)
	r.AlwaysBurnInSubtitleWhenTranscoding = b.bool("alwaysBurnInSubtitleWhenTranscoding", false)
	r.EnableSubtitlesInManifest = b.bool("enableSubtitlesInManifest", true)
	r.EnableTrickplay = b.bool("enableTrickplay", true)
	r.EnableAdaptiveBitrateStreaming = b.bool("enableAdaptiveBitrateStreaming", false)
	if b.err != nil {
		return nil, b.err
	}
	if err := r.applyParams(); err != nil {
		return nil, err
	}
	// Kleingeschriebene Namen sind Vorgaben je Codec, z. B. „h264-profile“.
	for _, p := range q {
		if c := p.key[0]; c >= 'a' && c <= 'z' {
			k := strings.ToLower(p.key)
			if old, ok := r.StreamOptions[k]; ok {
				p.value = old + "," + p.value
			}
			r.StreamOptions[k] = p.value
		}
	}
	return r, nil
}

// applyParams ist ParseParams: Werte alter Clients, nach Stellen durch „;“ getrennt.
func (r *Request) applyParams() error {
	var err error
	num := func(dst **int, lo, hi int64) func(string) {
		return func(v string) {
			n, ok := number(v, lo, hi)
			if !ok || n == nil {
				err = badRequest("params")
				return
			}
			*dst = dto.P(int(*n))
		}
	}
	flag := func(dst *bool) func(string) { return func(v string) { *dst = eq(v, "true") } }
	name := func(dst *string) func(string) {
		return func(v string) {
			if validName(v) {
				*dst = v
			}
		}
	}
	str := func(dst *string) func(string) { return func(v string) { *dst = v } }
	fields := map[int]func(string){
		1: str(&r.DeviceID), 2: str(&r.MediaSourceID), 3: flag(&r.Static), 4: name(&r.VideoCodec), 5: name(&r.AudioCodec),
		6: num(&r.AudioStreamIndex, -1, maxIndex), 7: num(&r.SubtitleStreamIndex, -1, maxIndex), 8: num(&r.VideoBitRate, 0, maxBits),
		9: num(&r.AudioBitRate, 0, maxBits), 10: num(&r.MaxAudioChannels, 1, maxChannels),
		11: func(v string) {
			f := parseFloat(v)
			if f == nil || *f <= 0 || *f > 1000 {
				err = badRequest("params")
				return
			}
			r.MaxFramerate = f
		},
		12: num(&r.MaxWidth, 1, math.MaxInt32), 13: num(&r.MaxHeight, 1, math.MaxInt32),
		14: func(v string) {
			n, ok := number(v, 0, maxTicks)
			if !ok {
				err = badRequest("params")
			}
			r.StartTimeTicks = n
		},
		15: func(v string) {
			if levelRE.MatchString(v) {
				r.Level = v
			}
		},
		16: num(&r.MaxRefFrames, 0, 64), 17: num(&r.MaxVideoBitDepth, 1, 64), 18: name(&r.Profile), 20: str(&r.PlaySessionID),
		22: str(&r.LiveStreamID), 24: flag(&r.CopyTimestamps),
		25: func(v string) {
			if m, e := dto.ParseEnum[dto.SubtitleDeliveryMethod](v); e == nil {
				r.SubtitleMethod = m
			}
		},
		26: num(&r.TranscodingMaxAudioChannels, 1, maxChannels), 27: flag(&r.EnableSubtitlesInManifest), 28: str(&r.Tag),
		29: flag(&r.RequireAvc), 30: name(&r.SubtitleCodec), 31: flag(&r.RequireNonAnamorphic), 32: flag(&r.DeInterlace),
		33: str(&r.TranscodeReasons),
	}
	for i, v := range strings.Split(r.Params, ";") {
		if f := fields[i]; f != nil && strings.TrimSpace(v) != "" {
			f(v)
		}
	}
	return err
}

// rawQuery liefert die Abfrage samt „?“ zum Weiterreichen in Playlists.
func rawQuery(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return "?"
	}
	return "?" + strings.NewReplacer(`"`, "%22", "\r", "", "\n", "").Replace(r.URL.RawQuery)
}
