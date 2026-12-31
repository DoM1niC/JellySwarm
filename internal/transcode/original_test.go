package transcode

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Die Aufzeichnung stammt von einem echten Jellyfin 12.4, siehe testdata/original/erzeugen.sh.
func recording(t *testing.T, name string) map[string]map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata/original", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]map[string]string{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return all
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		dir, name := path.Split(path.Clean(h.Name))
		if all[dir] == nil {
			all[dir] = map[string]string{}
		}
		all[dir][name] = string(b)
	}
}

var (
	subtitleFileRE = regexp.MustCompile(`subtitles=f='([^']+)'`)
	// Das Original nennt den Ordner auch, wenn die Datei keine Schriften enthält; hier fehlt die Angabe dann.
	fontsDirRE = regexp.MustCompile(`:fontsdir='[^']+'`)
	outputRE   = regexp.MustCompile(`[0-9a-f]{32}\.mp4`)
	charencRE  = regexp.MustCompile(`:charenc=([\w-]+)`)
	logNameRE  = regexp.MustCompile(`\d{4}-\d\d-\d\d_\d\d-\d\d-\d\d|_[0-9a-f]{8}\.log$`)
)

// commandLine ist die dritte Zeile des Protokolls ohne den Namen des Programms.
func commandLine(log string) string {
	l := strings.SplitN(log, "\n", 4)
	if len(l) < 3 {
		return "?" + log
	}
	_, args, _ := strings.Cut(strings.TrimSpace(l[2]), " ")
	return args
}

// diff zeigt nur die Stellen, an denen sich zwei Aufrufe unterscheiden.
func diff(got, wants string) string {
	a, b := SplitArgs(got), SplitArgs(wants)
	i, j := 0, 0
	for i < min(len(a), len(b)) && a[i] == b[i] {
		i++
	}
	for j < min(len(a), len(b))-i && a[len(a)-1-j] == b[len(b)-1-j] {
		j++
	}
	from := max(i-1, 0)
	return "\n  hier:     " + strings.Join(a[from:len(a)-j], " ") + "\n  Original: " + strings.Join(b[from:len(b)-j], " ")
}

// recordedSources sind die Quellen, wie sie das Original in PlaybackInfo nennt.
func recordedSources(t *testing.T, base map[string]string) map[dto.ID]*Source {
	t.Helper()
	sources := map[dto.ID]*Source{}
	for name, text := range base {
		id, ok := strings.CutPrefix(strings.TrimSuffix(name, ".json"), "quelle-")
		if !ok {
			continue
		}
		var p struct{ MediaSources []dto.MediaSourceInfo }
		if err := json.Unmarshal([]byte(text), &p); err != nil || len(p.MediaSources) != 1 {
			t.Fatal(name, err)
		}
		k, err := dto.ParseID(id)
		if err != nil {
			t.Fatal(err)
		}
		src := &Source{Info: p.MediaSources[0]}
		src.Video = strings.Contains(src.Info.Path, "/Filme/")
		sources[k] = src
	}
	return sources
}

// recordedCase liefert Einstellungen und Fähigkeiten eines Falls.
func recordedCase(t *testing.T, base, c map[string]string) (*dto.EncodingOptions, *fakeCaps) {
	t.Helper()
	o := defaults()
	if err := json.Unmarshal([]byte(c["encoding.json"]), o); err != nil {
		t.Fatal(err)
	}
	version, ok := parseFFmpegVersion(base["version"])
	if !ok {
		t.Fatal(base["version"])
	}
	caps := &fakeCaps{encoders: strings.Fields(base["encoders"]), decoders: strings.Fields(base["decoders"]),
		filters: strings.Fields(base["filters"]), hwaccel: strings.Fields(base["hwaccels"]), bsf: true, options: true, version: version}
	g := c["geraet"]
	switch strings.TrimSpace(c["treiber"]) {
	case "echt":
		caps.device = VaapiDevice{AMD: strings.Contains(g, "is AMD"), VulkanDrmModifier: strings.Contains(g, "DRM modifier"),
			VulkanDrmInterop: strings.Contains(g, "DRM interop")}
	case "Intel iHD":
		caps.device.IntelIHD = true
	case "Intel i965":
		caps.device.IntelI965 = true
	}
	return o, caps
}

// Vorschaubilder mit Hardware: dieselben Aufrufe wie die Aufgabe „Generate Trickplay Images“ des Originals.
func TestOriginalFrames(t *testing.T) {
	t.Parallel()
	all := recording(t, "bilder.tgz")
	byPath := map[string]*Source{}
	for _, s := range recordedSources(t, all[""]) {
		byPath["file:"+s.Info.Path] = s
	}
	software := 0
	for _, dir := range slices.Sorted(maps.Keys(all)) {
		c, name := all[dir], path.Base(dir)
		if !strings.HasPrefix(dir, "bilder/") {
			continue
		}
		o, caps := recordedCase(t, all[""], c)
		h := NewEncodingHelper(caps, o)
		width, err := strconv.Atoi(strings.TrimSpace(c["breite"]))
		if err != nil {
			t.Fatal(dir, err)
		}
		calls := 0
		for file, text := range c {
			if !strings.HasPrefix(file, "aufruf") {
				continue
			}
			calls++
			args := strings.Split(strings.TrimSpace(text), "\n")
			end, filter, enc := slices.Index(args, "-an"), slices.Index(args, "-vf"), slices.Index(args, "-c:v")
			for e := end; e >= 0 && e < len(args) && enc < e; e++ { // -c:v kann auch den Dekoder nennen
				if args[e] == "-c:v" {
					enc = e
				}
			}
			in := slices.Index(args, "-i")
			if end < 0 || filter < end || enc < filter || in < 0 {
				t.Fatal(dir, file, args)
			}
			src := byPath[args[in+1]]
			if src == nil {
				t.Fatal(dir, file, args[in+1])
			}
			v := src.Info.MediaStreams[slices.IndexFunc(src.Info.MediaStreams, func(s dto.MediaStream) bool { return s.Type == dto.MediaStreamTypeVideo })]
			keys := strings.HasSuffix(name, "-schluessel")
			got, err := h.frames(&src.Info, &v, width, 2*time.Second, keys, true)
			if err != nil {
				t.Fatal(err)
			}
			wants := slices.DeleteFunc(slices.Clone(args[2:end]), func(s string) bool { return s == "-skip_frame" || s == "nokey" })
			if got == nil {
				software++
				if wants[0] != "-threads" {
					t.Errorf("%s: hier in Software, im Original %q", dir+file, wants)
				}
				continue
			}
			input := strings.ReplaceAll(strings.Join(got.Input, " "), "=va:,driver=", "=va:/dev/dri/renderD128,driver=")
			if w := strings.Join(wants, " "); input != w {
				t.Errorf("%s:\n  hier:     %s\n  Original: %s", dir+file, input, w)
			}
			if got.Filter != args[filter+1] || got.Encoder != args[enc+1] {
				t.Errorf("%s:\n  hier:     %s %s\n  Original: %s %s", dir+file, got.Filter, got.Encoder, args[filter+1], args[enc+1])
			}
		}
		if calls < 6 {
			t.Error(dir, calls)
		}
	}
	t.Log("in Software:", software)
}

func TestOriginal(t *testing.T) {
	t.Parallel()
	all := recording(t, "original.tgz")
	base := all[""]
	sources := recordedSources(t, base)
	for _, dir := range slices.Sorted(maps.Keys(all)) {
		if dir == "" {
			continue
		}
		c := all[dir]
		if strings.Contains(c["url"], "/subtitles.m3u8") {
			continue // liefert internal/api
		}
		t.Run(strings.Trim(dir, "/"), func(t *testing.T) {
			t.Parallel()
			o, caps := recordedCase(t, base, c)
			u, err := url.Parse(strings.TrimSpace(c["url"]))
			if err != nil {
				t.Fatal(err)
			}
			logs, wants := t.TempDir(), fontsDirRE.ReplaceAllString(commandLine(c["protokoll"]), "")
			charset := ""
			if m := charencRE.FindStringSubmatch(wants); m != nil {
				charset = m[1]
			}
			d := Deps{Options: func() *dto.EncodingOptions { return o }, Caps: caps, FFmpeg: "/bin/true", LogDir: logs,
				Source: func(_ context.Context, id dto.ID, _, _ string) (*Source, error) {
					if s := sources[id]; s != nil {
						return s, nil
					}
					return nil, ErrNotFound
				},
				Access:          func(*http.Request) Access { return Access{Token: "TOKEN", Local: true} },
				SubtitleCharset: func(context.Context, *Source, int) string { return charset },
				SubtitleFile: func(context.Context, *Source, int) (string, error) {
					if m := subtitleFileRE.FindStringSubmatch(wants); m != nil {
						return m[1], nil
					}
					return "", errors.New("das Original brennt nichts ein")
				},
				Keyframes: func(context.Context, *Source) ([]int64, int64, error) {
					return []int64{0, 2002 * ms, 4004 * ms, 6006 * ms, 8008 * ms, 10010 * ms}, val(sources[mustID(u.Path)].Info.RunTimeTicks), nil
				},
				UniversalAudio: func(_ context.Context, _ *http.Request, id dto.ID, q AudioQuery) (*AudioDecision, error) {
					src := sources[id].Info
					src.SupportsDirectPlay, src.SupportsDirectStream = false, false
					src.TranscodingContainer, src.TranscodingSubProtocol = q.TranscodingContainer, *q.TranscodingProtocol
					return &AudioDecision{Source: &src, PlaySessionID: "wiedergabe", Reasons: []dto.TranscodeReason{
						"ContainerNotSupported", "VideoCodecNotSupported", "AudioCodecNotSupported"}}, nil
				}}
			s := testService(t, d)
			r := httptest.NewRequest("GET", u.String(), nil)
			r.Header.Set("User-Agent", "Pruefer/1.0")
			w := httptest.NewRecorder()
			route(t, s, w, r)
			s.Close()

			if c["protokoll"] == "" {
				wantType, code := "", ""
				code, wantType, _ = strings.Cut(strings.TrimSpace(c["status"]), " ")
				if itoa(w.Code) != code || w.Header().Get("Content-Type") != wantType {
					t.Errorf("%d %q statt %s %q", w.Code, w.Header().Get("Content-Type"), code, wantType)
				}
				// Leerzeichen gehören in Adressen nicht, das Original lässt sie in den Gründen stehen
				got := strings.ReplaceAll(strings.ReplaceAll(w.Body.String(), "\r", ""), "Supported,%20", "Supported, ")
				if got != strings.ReplaceAll(c["antwort"], "\r", "") {
					t.Errorf("hier:\n%s\nOriginal:\n%s", got, c["antwort"])
				}
				return
			}
			files, _ := filepath.Glob(filepath.Join(logs, "FFmpeg*"))
			if len(files) != 1 {
				t.Fatalf("%d Protokolle, Antwort %d %s", len(files), w.Code, w.Body)
			}
			if a, b := logNameRE.ReplaceAllString(filepath.Base(files[0]), ""), logNameRE.ReplaceAllString(strings.TrimSpace(c["protokollname"]), ""); a != b {
				t.Errorf("Protokoll %s statt %s", a, b)
			}
			b, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			got := strings.ReplaceAll(commandLine(string(b)), s.dir(), "/cache/transcodes")
			// Beide setzen den Gerätepfad nur ein, wenn es das Gerät gibt; auf dem Prüfrechner fehlt es
			got = strings.ReplaceAll(got, "=va:,driver=", "=va:/dev/dri/renderD128,driver=")
			if strings.Contains(dir, "universal") { // die Wiedergabe-ID im Dateinamen ist dort Zufall
				got, wants = outputRE.ReplaceAllString(got, "x"), outputRE.ReplaceAllString(wants, "x")
			}
			got = strings.ReplaceAll(got, ` -bsf:a noise=drop='lt(pts\,0)'`, "") // bewusst anders, siehe audioBitStreamArgs
			if !slices.Equal(SplitArgs(got), SplitArgs(wants)) {
				t.Error(diff(got, wants))
			}
		})
	}
}

func mustID(p string) dto.ID {
	id, _ := dto.ParseID(strings.Split(p, "/")[2])
	return id
}

// route ruft die Funktion zur Adresse auf, wie es später der Router tut.
func route(t *testing.T, s *Service, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	id, err := dto.ParseID(p[1])
	if err != nil || len(p) < 3 {
		t.Errorf("%s: %v", r.URL.Path, err)
		return
	}
	audio, last := p[0] == "Audio", p[len(p)-1]
	name, ext, _ := strings.Cut(last, ".")
	switch {
	case p[2] == "hls1":
		s.ServeSegment(w, r, id, audio, name, ext)
	case p[2] == "hls" && last == "stream.m3u8":
		s.ServeLegacyPlaylist(w, r, p[3])
	case p[2] == "hls":
		s.ServeLegacySegment(w, r, p[3], name, ext)
	case last == "master.m3u8":
		s.ServeMaster(w, r, id, audio)
	case last == "main.m3u8":
		s.ServeMain(w, r, id, audio)
	case last == "live.m3u8":
		s.ServeLive(w, r, id)
	case last == "universal":
		s.ServeUniversalAudio(w, r, id)
	case name == "stream" && audio:
		s.ServeAudio(w, r, id, ext)
	case name == "stream":
		s.ServeVideo(w, r, id, ext)
	default:
		t.Error("keine Route", r.URL.Path)
	}
}
