package stream

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// testdata/golden-*.jsonl.gz: je Zeile ein Fall und, was der Code des Originals (12.4) daraus macht; erzeugt mit
// testdata/golden/erzeugen.sh. „p“ und „s“ sind Namen der Testdateien oder vollständige Objekte, „o“ die Angaben der
// Anfrage, „w“ das Ergebnis, mit Tabs getrennt (Entscheidung, FillSource, Spurwahl).
//
//	matrix:  jedes Geräteprofil mit jeder Quelle und sieben Anfragen
//	fuzz:    zufällig veränderte Profile, Quellen und Anfragen
//	missing: dazu fehlende Felder, ohne Fälle, in denen das Original abstürzt (NullReferenceException)
type goldenCase struct {
	P, S json.RawMessage
	O    goldenOptions
	W    string
}

type goldenOptions struct {
	Kind, Encode, Langs, Mode, Alang                                                                                    string
	A, S, Max, Ch, Ulimit, Slimit, Atb                                                                                  *int
	Start                                                                                                               int64
	Noacopy, Novcopy, Nodp, Nods, Notc, Burn, Nopa, Nopv, Nopr, Force, Local, Extract, Other, Pda, Ds, Fdp, Fds, Static bool
}

func (o *goldenOptions) CanEncodeToAudioCodec(c string) bool {
	return slices.Contains(strings.Split(o.Encode, ","), c)
}
func (o *goldenOptions) CanExtractSubtitles(string) bool { return o.Extract }

// goldenFiles merkt sich die ergänzten Testdateien, damit die Tabelle sie nicht tausendfach neu liest.
type goldenFiles map[string][]byte

func (f goldenFiles) get(t *testing.T, raw json.RawMessage, kind string, defaults func(map[string]any)) []byte {
	t.Helper()
	var name string
	if json.Unmarshal(raw, &name) != nil {
		return complete(t, raw, defaults)
	}
	name = kind + "-" + name
	if f[name] == nil {
		b, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		f[name] = complete(t, b, defaults)
	}
	return f[name]
}

func show(v any) string {
	deref := func(null bool, f func() any) string {
		if null {
			return "~"
		}
		return show(f())
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "1"
		}
		return "0"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return formatFloat(x, 64)
	case float32:
		return formatFloat(float64(x), 32)
	case *int:
		return deref(x == nil, func() any { return *x })
	case *int64:
		return deref(x == nil, func() any { return *x })
	case *bool:
		return deref(x == nil, func() any { return *x })
	case *float32:
		return deref(x == nil, func() any { return *x })
	case *float64:
		return deref(x == nil, func() any { return *x })
	case *dto.SubtitleDeliveryMethod:
		return deref(x == nil, func() any { return *x })
	case []string:
		return strings.Join(x, ",")
	}
	if s := fmt.Sprint(v); s != "" {
		return s
	}
	return "~"
}

func tabbed(v ...any) string {
	l := make([]string, len(v))
	for i := range v {
		l[i] = show(v[i])
	}
	return strings.Join(l, "\t")
}

var goldenItem = dto.MustID("11D229B7-2D48-4B95-9F9B-49F6AB75E613")

func goldenDirect(src *dto.MediaSourceInfo, p *dto.DeviceProfile, o *goldenOptions) string {
	opt := Options{
		ItemID: goldenItem, DeviceID: "dev 1", MediaSources: []*dto.MediaSourceInfo{src}, Profile: p, MediaSourceID: src.Id, Support: o,
		AudioStreamIndex: o.A, SubtitleStreamIndex: o.S, MaxBitrate: o.Max, MaxAudioChannels: o.Ch, AudioTranscodingBitrate: o.Atb,
		AllowAudioStreamCopy: !o.Noacopy, AllowVideoStreamCopy: !o.Novcopy, AlwaysBurnInSubtitleWhenTranscoding: o.Burn,
		EnableDirectPlay: !o.Nodp, EnableDirectStream: o.Ds, ForceDirectPlay: o.Fdp, ForceDirectStream: o.Fds,
	}
	if o.Static {
		opt.Context = dto.EncodingContextStatic
	}
	decide := BestVideo
	if o.Kind == "audio" {
		decide = BestAudio
	}
	i, err := decide(opt)
	if err != nil {
		return "E"
	}
	if i == nil {
		return "N"
	}
	i.StartPositionTicks, i.PlaySessionID = o.Start, "sess"
	var subs []string
	for _, s := range i.Subtitles(o, true, true, "/b", "TOK") {
		subs = append(subs, fmt.Sprintf("%d,%s,%s,%s,%s,%s", s.Index, s.DeliveryMethod, s.Format, s.URL, show(s.IsExternalURL), s.Name))
	}
	return tabbed(i.PlayMethod, int(i.TranscodeReasons), i.ToURL("/x/", "TOK", "&q=1"), i.Container, i.SubProtocol, src.Container,
		i.TargetAudioChannels(), i.TargetAudioBitDepth(), i.TargetVideoBitDepth(), i.TargetRefFrames(), i.TargetVideoLevel(),
		i.TargetVideoProfile(), i.TargetVideoRangeType(), i.TargetAudioSampleRate(), i.TargetFramerate(), i.TargetAudioBitrate(),
		i.TargetVideoBitrate(), i.TargetTotalBitrate(), i.TargetSize(), i.TargetPacketLength(), i.TargetVideoCodecTag(), i.TargetTimestamp(),
		i.IsTargetAnamorphic(), i.IsTargetInterlaced(), i.IsTargetAVC(), i.TargetWidth(), i.TargetHeight(),
		i.TargetVideoStreamCount(), i.TargetAudioStreamCount(), i.TargetAudioCodec(), i.TargetVideoCodec(), i.RunTimeTicks, strings.Join(subs, ";"))
}

func goldenFill(src *dto.MediaSourceInfo, p *dto.DeviceProfile, o *goldenOptions) string {
	r := Request{
		ItemID: goldenItem, MediaType: dto.MediaTypeVideo, IsLiveTvChannel: o.Kind == "tv", Profile: p, Support: o, DeviceID: "dev 1", AccessToken: "TOK",
		PlaySessionID: "sess", MediaSourceID: src.Id, MaxBitrate: o.Max, ServerBitrateLimit: dto.V(o.Slimit), IsLocalNetwork: o.Local,
		Policy:         UserPolicy{AllowAudioTranscoding: !o.Nopa, AllowVideoTranscoding: !o.Nopv, AllowRemuxing: !o.Nopr, ForceRemoteTranscoding: o.Force, RemoteBitrateLimit: dto.V(o.Ulimit)},
		StartTimeTicks: o.Start, AudioStreamIndex: o.A, SubtitleStreamIndex: o.S, MaxAudioChannels: o.Ch,
		EnableDirectPlay: !o.Nodp, EnableDirectStream: !o.Nods, EnableTranscoding: !o.Notc,
		AllowVideoStreamCopy: !o.Novcopy, AllowAudioStreamCopy: !o.Noacopy, AlwaysBurnInSubtitleWhenTranscoding: o.Burn,
	}
	if o.Kind == "audio" {
		r.MediaType = dto.MediaTypeAudio
	}
	if o.Other {
		r.MediaSourceID = "other"
	}
	if _, err := FillSource(src, r); err != nil {
		return "E"
	}
	var subs, attachments []string
	for _, s := range src.MediaStreams {
		subs = append(subs, fmt.Sprintf("%d,%s,%s,%s", s.Index, show(s.DeliveryMethod), show(s.DeliveryUrl), show(s.IsExternalUrl)))
	}
	for _, a := range src.MediaAttachments {
		attachments = append(attachments, a.DeliveryUrl)
	}
	return tabbed(src.SupportsDirectPlay, src.SupportsDirectStream, src.SupportsTranscoding, src.TranscodingUrl, src.TranscodingContainer, def(src.TranscodingSubProtocol),
		src.Container, src.DefaultAudioStreamIndex, src.DefaultSubtitleStreamIndex, strings.Join(subs, ";"), strings.Join(attachments, ";"))
}

func goldenSelect(src *dto.MediaSourceInfo, o *goldenOptions) string {
	languages := strings.FieldsFunc(o.Langs, func(r rune) bool { return r == ',' })
	mode := dto.SubtitlePlaybackMode(o.Mode)
	ScoreSubtitles(src.MediaStreams, languages, mode, o.Alang)
	var scores, ranges []string
	for n := range src.MediaStreams {
		s := &src.MediaStreams[n]
		scores = append(scores, show(s.Score))
		r, k := VideoRange(s)
		ranges = append(ranges, fmt.Sprintf("%s,%s,%s,%s", r, k, show(referenceFrameRate(s)), show(IsTextSubtitle(s))))
	}
	return tabbed(DefaultAudioIndex(src.MediaStreams, languages, o.Pda), DefaultSubtitleIndex(src.MediaStreams, languages, mode, o.Alang)) + "\t" +
		strings.Join(scores, ";") + "\t" + strings.Join(ranges, ";")
}

func TestGolden(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"matrix", "fuzz", "missing"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, err := os.Open("testdata/golden-" + name + ".jsonl.gz")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			z, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewScanner(z)
			lines.Buffer(nil, 1<<20)
			files := goldenFiles{}
			n, bad := 0, 0
			shown := map[int]int{} // Beispiele je Feld
			for ; lines.Scan(); n++ {
				var c goldenCase
				if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
					t.Fatal(n+1, err)
				}
				p, s := files.get(t, c.P, "DeviceProfile", profileDefaults), files.get(t, c.S, "MediaSourceInfo", sourceDefaults)
				source := func() *dto.MediaSourceInfo { return decode[dto.MediaSourceInfo](t, s) } // wird verändert, daher je Teil neu
				profile := decode[dto.DeviceProfile](t, p)
				got := goldenDirect(source(), profile, &c.O) + "\t#\t" + goldenFill(source(), profile, &c.O) + "\t#\t" + goldenSelect(source(), &c.O)
				if got == c.W {
					continue
				}
				bad++
				a, b := strings.Split(got, "\t"), strings.Split(c.W, "\t")
				if len(a) != len(b) {
					a, b = []string{got}, []string{c.W}
				}
				for i := range a {
					if a[i] == b[i] {
						continue
					}
					if shown[i]++; shown[i] <= 3 {
						t.Errorf("Zeile %d, Feld %d\n   ist  %.600s\n   soll %.600s", n+1, i, a[i], b[i])
					}
				}
			}
			if bad > 0 {
				t.Errorf("%d von %d Fällen weichen ab, je Feld: %v", bad, n, shown)
			}
			if err := lines.Err(); err != nil {
				t.Fatal(err)
			}
			t.Logf("%d Fälle", n)
			if n == 0 {
				t.Error("keine Fälle")
			}
		})
	}
}
