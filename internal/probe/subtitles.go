package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe/charset"
	"git.3dns.eu/3DNS/instant-server/internal/probe/subtitle"
)

// SubtitleFile ist eine lesbare Untertiteldatei zu einer Spur.
type SubtitleFile struct {
	Path     string
	Protocol dto.MediaProtocol
	Format   string // srt, vtt, ass, ssa, ttml, pgssub, mks …
	External bool   // Datei des Nutzers mit unbekanntem Zeichensatz
}

// SubtitleContent ist entweder eine fertige Datei (Path) oder umgewandelter Text (Data).
type SubtitleContent struct {
	Path string
	Data []byte
}

func isMKS(path string) bool { return hasSuffixFold(path, ".mks") }

// extractedFormat nennt Format und Endung, in denen eine eingebettete Spur abgelegt wird.
func extractedFormat(st *dto.MediaStream) (format, extension string) {
	switch c := strings.ToLower(st.Codec); {
	case c == "ass", c == "ssa":
		return c, "." + c
	case c == "pgssub":
		return c, ".sup"
	case IsVobSubFormat(c):
		return "mks", ".mks" // ffmpeg kann kein .idx/.sub schreiben
	}
	return "srt", ".srt"
}

func copyableSubtitle(codec string) bool {
	switch strings.ToLower(codec) {
	case "ass", "ssa", "srt", "subrip", "pgssub":
		return true
	}
	return IsVobSubFormat(codec)
}

// cacheStamp kennzeichnet den Stand der Quelldatei („<größe>:<änderungszeit>“); „“, wenn sie nicht lokal vorliegt.
func cacheStamp(source string) string {
	st, err := os.Stat(source)
	if source == "" || err != nil {
		return ""
	}
	return strconv.FormatInt(st.Size(), 10) + ":" + strconv.FormatInt(NetTicks(st.ModTime()), 10)
}

// freshCache sagt, ob eine abgelegte Datei zum heutigen Stand der Quelle passt.
func freshCache(cache, source string) bool {
	if fileSize(cache) == 0 {
		return false
	}
	want := cacheStamp(source)
	if want == "" {
		return true
	}
	have, err := os.ReadFile(cache + ".meta")
	return err == nil && string(have) == want
}

type subtitleJob struct {
	name  string // Dateiname in der Ablage
	index int
	codec string
	mks   bool
}

// ExtractSubtitles löst alle eingebetteten Untertitel (auch die aus .mks-Dateien) heraus, die noch nicht aktuell abgelegt sind.
// Ein Fehler wird erst gemeldet, nachdem alles Mögliche abgelegt ist.
func (s *Service) ExtractSubtitles(ctx context.Context, source *dto.MediaSourceInfo) error {
	folder, ok := s.SubtitleFolder(source.Id)
	if !ok {
		return ErrNoCache
	}
	src := *source
	src.MediaStreams = slices.Clone(source.MediaStreams)
	_, err := s.once(ctx, "subtitles:"+folder, func(ctx context.Context) (any, error) { return nil, s.extractSubtitles(ctx, &src, folder) })
	return err
}

func (s *Service) extractSubtitles(ctx context.Context, src *dto.MediaSourceInfo, folder string) error {
	jobs := map[string][]subtitleJob{}
	var origins []string
	for i := range src.MediaStreams {
		st := &src.MediaStreams[i]
		if !IsExtractableStream(st) || !supportsExternalStream(st) || st.IsExternal && !isMKS(st.Path) {
			continue
		}
		origin := src.Path
		if isMKS(st.Path) {
			origin = st.Path
		}
		_, ext := extractedFormat(st)
		job := subtitleJob{name: strconv.Itoa(st.Index) + ext, index: StreamIndex(src, st.Index), codec: "srt", mks: ext == ".mks"}
		if copyableSubtitle(st.Codec) {
			job.codec = "copy"
		}
		if freshCache(filepath.Join(folder, job.name), origin) {
			continue
		}
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
		jobs[origin] = append(jobs[origin], job)
	}
	var errs []error
	for _, origin := range origins {
		input := InputArgument(origin, &dto.MediaSourceInfo{Protocol: PathProtocol(origin)})
		if origin == src.Path {
			var err error
			if input, err = InputPath(src); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		errs = append(errs, s.extractSubtitleJobs(ctx, folder, origin, input, jobs[origin]))
	}
	return errors.Join(errs...)
}

func (s *Service) extractSubtitleJobs(ctx context.Context, folder, origin, input string, jobs []subtitleJob) error {
	return s.intoCache(folder, func(tmp string) error {
		stamp := cacheStamp(origin)
		args := []string{"-nostdin", "-y", "-i", input}
		for _, j := range jobs {
			args = append(args, "-map", "0:"+strconv.Itoa(j.index), "-an", "-vn", "-c:s", j.codec)
			if j.mks {
				args = append(args, "-f", "matroska")
			}
			args = append(args, "-flush_packets", "1", filepath.Join(tmp, j.name))
		}
		err := s.runExtraction(ctx, args)
		if err != nil && !isExit(err) {
			return err
		}
		var failed []string
		for _, j := range jobs {
			file := filepath.Join(tmp, j.name)
			if fileSize(file) == 0 {
				failed = append(failed, j.name)
				continue
			}
			if strings.HasSuffix(j.name, ".ass") {
				if err := setAssFont(file); err != nil {
					return err
				}
			}
			if err := keepExtracted(file, filepath.Join(folder, j.name), stamp); err != nil {
				return err
			}
		}
		if len(failed) == 0 {
			return nil
		}
		if err == nil {
			err = errors.New("ffmpeg lieferte keine Einträge")
		}
		return fmt.Errorf("Untertitel %s nicht herausgelöst: %w", strings.Join(failed, ", "), err)
	})
}

// intoCache stellt einen Arbeitsordner neben der Ablage bereit, damit Umbenennen genügt.
func (s *Service) intoCache(folder string, work func(tmp string) error) error {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(folder, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	return work(tmp)
}

func isExit(err error) bool {
	var exit *ExitError
	return errors.As(err, &exit)
}

func (s *Service) runExtraction(ctx context.Context, args []string) error {
	if err := s.heavy.Acquire(ctx, 1); err != nil {
		return err
	}
	defer s.heavy.Release(1)
	timeout := s.cfg.SubtitleTimeout
	if timeout <= 0 {
		timeout = extractTimeout
	}
	_, err := run(ctx, s.log, command{tool: s.cfg.FFmpegPath, args: args, timeout: timeout, maxOut: maxStderr})
	return err
}

func keepExtracted(file, target, stamp string) error {
	// Erst die alte Kennung weg: Bricht es zwischendrin ab, gilt die Ablage als veraltet statt als falsch aktuell.
	if err := os.Remove(target + ".meta"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(file, target); err != nil {
		return err
	}
	if stamp == "" {
		return nil
	}
	return writeFile(target+".meta", []byte(stamp))
}

func setAssFont(file string) error {
	if fileSize(file) > subtitle.MaxSize {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if n := bytes.ReplaceAll(b, []byte(",Arial,"), []byte(",Arial Unicode MS,")); !bytes.Equal(n, b) {
		return os.WriteFile(file, n, 0o644)
	}
	return nil
}

// subtitleExtension liest die Endung aus Pfad oder Adresse; ohne Endung gilt der Codec.
func subtitleExtension(st *dto.MediaStream) string {
	p := st.Path
	if PathProtocol(p) != dto.MediaProtocolFile {
		if u, err := url.Parse(p); err == nil {
			p = u.Path
		}
	}
	if e := strings.TrimPrefix(filepath.Ext(p), "."); e != "" {
		return subtitle.Extension(e)
	}
	return subtitle.Extension(st.Codec)
}

// SubtitleFile liefert eine lesbare Datei zur Spur: eingebettete werden herausgelöst, Formate ohne eigenen Leser zu srt gewandelt.
func (s *Service) SubtitleFile(ctx context.Context, source *dto.MediaSourceInfo, st *dto.MediaStream) (SubtitleFile, error) {
	if !st.IsExternal || isMKS(st.Path) {
		format, ext := extractedFormat(st)
		target, ok := s.SubtitlePath(source.Id, st.Index, ext)
		if !ok {
			return SubtitleFile{}, ErrNoCache
		}
		origin := source.Path
		if isMKS(st.Path) {
			origin = st.Path
		}
		if !freshCache(target, origin) {
			err := s.ExtractSubtitles(ctx, source)
			if !freshCache(target, origin) {
				if err == nil {
					err = fmt.Errorf("%w: Untertitelspur %d", ErrNotFound, st.Index)
				}
				return SubtitleFile{}, err
			}
		}
		return SubtitleFile{Path: target, Protocol: dto.MediaProtocolFile, Format: format}, nil
	}
	file := SubtitleFile{Path: st.Path, Protocol: PathProtocol(st.Path), Format: subtitleExtension(st), External: true}
	switch {
	case IsPgsFormat(file.Format) || file.Format == "sup":
		file.Format = "pgssub"
		return file, nil
	case subtitle.CanParse(file.Format):
		return file, nil
	}
	target, ok := s.SubtitlePath(source.Id, st.Index, ".srt")
	if !ok {
		return SubtitleFile{}, ErrNoCache
	}
	if !freshCache(target, st.Path) {
		path := st.Path
		if _, err := s.once(ctx, "subtitle:"+target, func(ctx context.Context) (any, error) { return nil, s.convertToSRT(ctx, path, target) }); err != nil {
			return SubtitleFile{}, err
		}
	}
	return SubtitleFile{Path: target, Protocol: dto.MediaProtocolFile, Format: "srt", External: true}, nil
}

// convertToSRT lässt ffmpeg ein Format ohne eigenen Leser umwandeln (etwa .smi oder MicroDVD).
func (s *Service) convertToSRT(ctx context.Context, path, target string) error {
	if freshCache(target, path) {
		return nil
	}
	name, err := s.detectCharset(ctx, path)
	if err != nil {
		return err
	}
	return s.intoCache(filepath.Dir(target), func(tmp string) error {
		stamp := cacheStamp(path)
		out := filepath.Join(tmp, filepath.Base(target))
		args := []string{"-nostdin", "-y"}
		if PathProtocol(path) == dto.MediaProtocolFile {
			args = append(args, "-protocol_whitelist", "file")
		}
		// UTF-16 erkennt ffmpeg selbst und lehnt dann eine Angabe ab.
		if name != "" && !strings.HasPrefix(name, "utf-16") {
			args = append(args, "-sub_charenc", name)
		}
		err := s.runExtraction(ctx, append(args, "-i", InputArgument(path, &dto.MediaSourceInfo{Protocol: PathProtocol(path)}), "-c:s", "srt", out))
		if err != nil && !isExit(err) {
			return err
		}
		if fileSize(out) == 0 {
			return errors.Join(fmt.Errorf("%w: %s", ErrUnsupported, filepath.Ext(path)), err)
		}
		return keepExtracted(out, target, stamp)
	})
}

// readSubtitle liest eine Untertiteldatei bis zur Größengrenze, auch unter einer http-Adresse.
func (s *Service) readSubtitle(ctx context.Context, path string) ([]byte, error) {
	var r io.ReadCloser
	if PathProtocol(path) == dto.MediaProtocolFile {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			_ = f.Close()
			return nil, errors.Join(errors.New("keine lesbare Datei"), err)
		}
		r = f
	} else {
		if PathProtocol(path) != dto.MediaProtocolHttp || s.cfg.Client == nil {
			return nil, fmt.Errorf("%w: Untertitel unter dieser Adresse", ErrUnsupported)
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, errors.New("ungültige Adresse der Untertitel")
		}
		resp, err := s.cfg.Client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("Untertitel nicht abrufbar: %w", errors.Unwrap(err)) // ohne Adresse, sie kann Zugangsdaten enthalten
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("Untertitel nicht abrufbar: %s", resp.Status)
		}
		r = resp.Body
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, subtitle.MaxSize+1))
	if err == nil && len(b) > subtitle.MaxSize {
		err = subtitle.ErrSize
	}
	return b, err
}

func (s *Service) detectCharset(ctx context.Context, path string) (string, error) {
	b, err := s.readSubtitle(ctx, path)
	return charset.Detect(b), err
}

// SubtitleCharset nennt den Zeichensatz für -sub_charenc; „“ = weglassen.
func (s *Service) SubtitleCharset(ctx context.Context, source *dto.MediaSourceInfo, st *dto.MediaStream) (string, error) {
	path := st.Path
	if isMKS(path) {
		file, err := s.SubtitleFile(ctx, source, st)
		if err != nil {
			return "", err
		}
		path = file.Path
	}
	name, err := s.detectCharset(ctx, path)
	if strings.HasPrefix(name, "utf-16") && (hasSuffixFold(path, ".ass") || hasSuffixFold(path, ".ssa") || hasSuffixFold(path, ".srt")) {
		name = ""
	}
	return name, err
}

// Subtitles liefert eine Untertitelspur im gewünschten Format. Bei gleichem Format bleibt der Inhalt unverändert, auch der Ausschnitt
// gilt dann nicht (wie im Original).
func (s *Service) Subtitles(ctx context.Context, source *dto.MediaSourceInfo, index int, format string, w subtitle.Window) (SubtitleContent, error) {
	i := slices.IndexFunc(source.MediaStreams, func(st dto.MediaStream) bool {
		return st.Type == dto.MediaStreamTypeSubtitle && st.Index == index
	})
	if i < 0 {
		return SubtitleContent{}, fmt.Errorf("%w: Untertitelspur %d", ErrNotFound, index)
	}
	file, err := s.SubtitleFile(ctx, source, &source.MediaStreams[i])
	if err != nil {
		return SubtitleContent{}, err
	}
	format = subtitle.Extension(format)
	same, text, local := subtitle.SameFormat(file.Format, format), IsTextFormat(file.Format), file.Protocol == dto.MediaProtocolFile
	if same && local && !(file.External && text) {
		return SubtitleContent{Path: file.Path}, nil
	}
	if !same && (!text || !subtitle.CanWrite(format)) {
		return SubtitleContent{}, fmt.Errorf("%w: %s nach %s", ErrUnsupported, file.Format, format)
	}
	if err := s.texts.Acquire(ctx, 1); err != nil {
		return SubtitleContent{}, err
	}
	defer s.texts.Release(1)
	data, err := s.readSubtitle(ctx, file.Path)
	if err != nil {
		return SubtitleContent{}, err
	}
	if file.External && text {
		out, name, ok := charset.ToUTF8(data)
		if !ok {
			s.log.Warn("Zeichensatz der Untertitel wird nicht unterstützt", "zeichensatz", name, "datei", redact([]string{file.Path})[0])
		} else if same && local && bytes.Equal(out, data) {
			return SubtitleContent{Path: file.Path}, nil
		}
		data = out
	}
	data, err = subtitle.Convert(ctx, data, file.Format, format, w)
	return SubtitleContent{Data: data}, err
}

const maxPlaylistEntries = 200_000

// SubtitlePlaylist baut die HLS-Liste zu einer Untertitelspur; die Abschnitte holt der Client einzeln als vtt.
func SubtitlePlaylist(runtimeTicks int64, segmentSeconds int, token string) (string, error) {
	if runtimeTicks <= 0 {
		return "", errors.New("HLS-Untertitel brauchen eine bekannte Laufzeit")
	}
	if segmentSeconds <= 0 || segmentSeconds > 86400 {
		return "", errors.New("ungültige Abschnittslänge")
	}
	step := int64(segmentSeconds) * dto.TicksPerSecond
	if runtimeTicks/step >= maxPlaylistEntries {
		return "", errors.New("zu viele Abschnitte")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-TARGETDURATION:%d\n#EXT-X-VERSION:3\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n", segmentSeconds)
	for pos := int64(0); pos < runtimeTicks; pos += step {
		end := min(runtimeTicks, pos+step)
		fmt.Fprintf(&b, "#EXTINF:%s,\nstream.vtt?CopyTimestamps=true&AddVttTimeMap=true&StartPositionTicks=%d&EndPositionTicks=%d&ApiKey=%s\n",
			strconv.FormatFloat(float64(end-pos)/float64(dto.TicksPerSecond), 'f', -1, 64), pos, end, url.QueryEscape(token))
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String(), nil
}
