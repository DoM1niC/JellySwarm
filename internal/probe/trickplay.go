package probe

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	minTrickplayInterval = 1000
	maxTrickplayFrames   = 200_000        // falls die Laufzeit unbekannt ist
	maxTilePixels        = 65500          // Kantenlänge, mehr kann JPEG nicht
	trickplayTimeout     = 24 * time.Hour // eigentlich zählt der Fortschritt, siehe watchFrames
)

// FrameArguments sind fertige ffmpeg-Argumente für die Hardwarebeschleunigung; sie kommen aus internal/transcode.
type FrameArguments struct {
	Input   []string // alles bis einschließlich -i, -map und der Hardware-Angaben
	Filter  string   // Wert für -vf, muss die Bildrate begrenzen
	Encoder string   // mjpeg, mjpeg_vaapi …
}

// TrickplayRequest beschreibt eine Größe der Vorschaukacheln.
type TrickplayRequest struct {
	Source  *dto.MediaSourceInfo
	Stream  *dto.MediaStream
	Options dto.TrickplayOptions
	Width   int    // aus Options.WidthResolutions
	Folder  string // TrickplayFolder oder TrickplayFolderBeside
	Beside  bool   // Folder liegt neben dem Medium: zuerst das Schreibrecht prüfen
	// Hardware liefert die Argumente für eine Breite; nil = Software.
	Hardware func(width int, interval time.Duration, keyframesOnly bool) (*FrameArguments, error)
}

// CanCreateTrickplay entspricht TrickplayManager.CanGenerateTrickplay für die Medienquelle.
func CanCreateTrickplay(source *dto.MediaSourceInfo, interval int) bool {
	switch dto.V(source.VideoType) {
	case dto.VideoTypeIso, dto.VideoTypeDvd, dto.VideoTypeBluRay:
		return false
	}
	if source.Type == dto.MediaSourceTypePlaceholder || defaultProtocol(source.Protocol) != dto.MediaProtocolFile || hasSuffixFold(source.Path, ".strm") {
		return false
	}
	// Videohintergründe eines Themas brauchen keine Vorschau.
	if strings.EqualFold(filepath.Base(filepath.Dir(source.Path)), "backdrops") {
		return false
	}
	return dto.V(source.RunTimeTicks) >= int64(max(interval, 1))*dto.TicksPerMillisecond &&
		slices.ContainsFunc(source.MediaStreams, func(st dto.MediaStream) bool { return st.Type == dto.MediaStreamTypeVideo })
}

// TrickplayWidth macht die Breite gerade und begrenzt sie auf die des Videos.
func TrickplayWidth(width int, st *dto.MediaStream) int {
	if w := dto.V(st.Width); w > 0 && w < width {
		width = w
	}
	return width / 2 * 2
}

// TrickplayTileFolder liefert „<breite> - <spalten>x<zeilen>“ unterhalb von folder.
func TrickplayTileFolder(folder string, info dto.TrickplayInfoDto) string {
	return filepath.Join(folder, fmt.Sprintf("%d - %dx%d", info.Width, info.TileWidth, info.TileHeight))
}

// TrickplayTilePath liefert die Datei einer Kachel.
func TrickplayTilePath(folder string, info dto.TrickplayInfoDto, index int) string {
	return filepath.Join(TrickplayTileFolder(folder, info), strconv.Itoa(index)+".jpg")
}

func trickplayOptions(o dto.TrickplayOptions) (dto.TrickplayOptions, error) {
	o.Interval = max(o.Interval, minTrickplayInterval)
	if o.TileWidth <= 0 || o.TileHeight <= 0 || o.TileWidth > 100 || o.TileHeight > 100 {
		return o, fmt.Errorf("ungültige Kachelgröße %dx%d", o.TileWidth, o.TileHeight)
	}
	return o, nil
}

// CreateTrickplay erzeugt die Vorschaukacheln einer Breite und ersetzt vorhandene. Das Speichern der Angaben ist Sache des Aufrufers.
func (s *Service) CreateTrickplay(ctx context.Context, r TrickplayRequest) (dto.TrickplayInfoDto, error) {
	o, err := trickplayOptions(r.Options)
	if err != nil {
		return dto.TrickplayInfoDto{}, err
	}
	width := TrickplayWidth(r.Width, r.Stream)
	if width < 2 {
		return dto.TrickplayInfoDto{}, fmt.Errorf("ungültige Breite %d", r.Width)
	}
	r.Options, r.Width = o, width
	target := TrickplayTileFolder(r.Folder, dto.TrickplayInfoDto{Width: width, TileWidth: o.TileWidth, TileHeight: o.TileHeight})
	if r.Beside {
		probe := filepath.Join(target, ".jellyfin-trickplay")
		if err := writeFile(probe, nil); err != nil {
			return dto.TrickplayInfoDto{}, err
		}
		_ = os.Remove(probe)
		_ = os.Remove(target) // nur wenn leer
	}
	frames, err := s.tempDir("trickplay-*")
	if err != nil {
		return dto.TrickplayInfoDto{}, err
	}
	defer os.RemoveAll(frames)
	if err := s.extractFrames(ctx, r, frames); err != nil {
		return dto.TrickplayInfoDto{}, err
	}
	images, err := listJPEG(frames)
	if err != nil {
		return dto.TrickplayInfoDto{}, err
	}
	return CreateTiles(ctx, images, width, o, target)
}

// frameArguments baut die Argumente für die Einzelbilder ohne Hardware.
func (s *Service) frameArguments(r TrickplayRequest, input string, keyframesOnly bool) FrameArguments {
	st := r.Stream
	fps := fmt.Sprintf("fps=1000/%d", r.Options.Interval)
	if !keyframesOnly {
		// Ungültige Zeitstempel aus dem Container durch laufende ersetzen.
		rate := dto.V(st.ReferenceFrameRate)
		if rate <= 0 {
			rate = 30
		}
		fps = "setpts=N/" + strconv.FormatFloat(rate, 'f', 3, 64) + "/TB," + fps
	}
	rng, _ := VideoColorRange(st)
	tonemap := rng == dto.VideoRangeHDR && (st.BitDepth == nil || *st.BitDepth >= 10) && s.supportsFilter("tonemapx")
	color := "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709"
	if tonemap {
		trc := "smpte2084"
		if strings.EqualFold(st.ColorTransfer, "arib-std-b67") {
			trc = "arib-std-b67"
		}
		color = "setparams=color_primaries=bt2020:color_trc=" + trc + ":colorspace=bt2020nc"
	}
	scale := fmt.Sprintf(`scale=trunc(min(max(iw\,ih*(a*sar))\,%d)/2)*2:trunc(ow/(a*sar)/2)*2`, r.Width)
	format := "format=yuv420p"
	if tonemap {
		format = "tonemapx=tonemap=bt2390:desat=0:peak=100:t=bt709:m=bt709:p=bt709:format=yuv420p"
	}
	filters := []string{fps, color, scale, format}
	if st.IsInterlaced {
		filters = []string{color, "yadif=0:-1:0", scale, format, fps}
	}
	return FrameArguments{
		Input:   []string{"-threads", strconv.Itoa(s.trickplayThreads(r.Options)), "-i", input, "-map", "0:" + strconv.Itoa(StreamIndex(r.Source, st.Index))},
		Filter:  strings.Join(filters, ","),
		Encoder: "mjpeg",
	}
}

func (s *Service) trickplayThreads(o dto.TrickplayOptions) int {
	if o.ProcessThreads > 0 {
		return o.ProcessThreads
	}
	return s.threads()
}

// frameQuality übersetzt Qscale (1 = beste, 31 = schlechteste) in die Angabe des Encoders.
func frameQuality(qscale int, encoder string) []string {
	if qscale == 0 {
		qscale = 4
	}
	q := min(max(qscale, 1), 31)
	switch {
	case strings.Contains(encoder, "vaapi"), strings.Contains(encoder, "qsv"):
		return []string{"-global_quality:v", strconv.Itoa(100 - (q-1)*(100/30))}
	case strings.Contains(encoder, "videotoolbox"):
		return []string{"-qscale:v", strconv.Itoa(118 - (q-1)*(118/30)), "-allow_sw", "1"}
	case strings.Contains(encoder, "rkmpp"):
		return []string{"-qp_init:v", strconv.Itoa(99 - (q-1)*(99/30))}
	}
	return []string{"-qscale:v", strconv.Itoa(q)}
}

func (s *Service) extractFrames(ctx context.Context, r TrickplayRequest, dir string) error {
	if StreamIndex(r.Source, r.Stream.Index) < 0 {
		return fmt.Errorf("%w: Bildspur %d", ErrNotFound, r.Stream.Index)
	}
	input, err := InputPath(r.Source)
	if err != nil {
		return err
	}
	keyframes := r.Options.EnableKeyFrameOnlyExtraction
	interval := time.Duration(r.Options.Interval) * time.Millisecond
	args := s.frameArguments(r, input, keyframes)
	if r.Hardware != nil {
		hw, err := r.Hardware(r.Width, interval, keyframes)
		if err != nil {
			return err
		}
		if hw != nil {
			args = *hw
		}
	}
	limit := maxTrickplayFrames
	if t := dto.V(r.Source.RunTimeTicks); t > 0 {
		limit = int(min(int64(maxTrickplayFrames), 2*t/dto.Ticks(interval)+100))
	}
	err = s.runFrames(ctx, r.Options, args, dir, keyframes, limit)
	if err == nil || !keyframes || ctx.Err() != nil {
		return err
	}
	s.log.Warn("Vorschaubilder nur aus Schlüsselbildern fehlgeschlagen, zweiter Versuch auf üblichem Weg", "datei", redact([]string{r.Source.Path})[0], "fehler", err)
	old, err := listJPEG(dir)
	for _, f := range old {
		err = errors.Join(err, os.Remove(f))
	}
	if err != nil {
		return err
	}
	return s.runFrames(ctx, r.Options, args, dir, false, limit)
}

func (s *Service) runFrames(ctx context.Context, o dto.TrickplayOptions, f FrameArguments, dir string, keyframesOnly bool, limit int) error {
	args := []string{"-nostdin", "-loglevel", "error"}
	if keyframesOnly {
		args = append(args, "-skip_frame", "nokey")
	}
	args = append(append(args, f.Input...), "-an", "-sn", "-vf", f.Filter, "-threads", strconv.Itoa(s.trickplayThreads(o)), "-c:v", f.Encoder)
	args = append(append(args, frameQuality(o.Qscale, f.Encoder)...), s.videoSync("passthrough", "0")...)
	args = append(args, "-frames:v", strconv.Itoa(limit), "-f", "image2", filepath.Join(strings.ReplaceAll(dir, "%", "%%"), "%08d.jpg"))

	if err := s.images.Acquire(ctx, 1); err != nil {
		return err
	}
	defer s.images.Release(1)
	idle := s.cfg.ImageTimeout
	if idle <= 0 {
		idle = hdrImageTimeout
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go watchFrames(ctx, cancel, dir, idle)
	quiet := o.ProcessPriority != dto.ProcessPriorityClassNormal && o.ProcessPriority != dto.ProcessPriorityClassHigh &&
		o.ProcessPriority != dto.ProcessPriorityClassAboveNormal && o.ProcessPriority != dto.ProcessPriorityClassRealTime
	_, err := run(ctx, s.log, command{tool: s.cfg.FFmpegPath, args: args, timeout: trickplayTimeout, maxOut: maxStderr, quiet: quiet})
	if cause := context.Cause(ctx); err != nil && errors.Is(cause, errStuck) {
		return cause
	}
	return err
}

var errStuck = errors.New("ffmpeg kommt bei den Vorschaubildern nicht voran")

// watchFrames bricht ab, wenn in einem Zeitraum kein neues Bild dazugekommen ist.
func watchFrames(ctx context.Context, cancel context.CancelCauseFunc, dir string, idle time.Duration) {
	defer rescue.Log(nil, "Überwachen der Vorschaubilder")
	t := time.NewTicker(idle)
	defer t.Stop()
	last := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) <= last {
			cancel(errStuck)
			return
		}
		last = len(entries)
	}
}

// CreateTiles setzt Einzelbilder zu Kacheln zusammen und legt sie als 0.jpg, 1.jpg … in target ab; ein vorhandener Ordner wird ersetzt.
func CreateTiles(ctx context.Context, images []string, width int, o dto.TrickplayOptions, target string) (dto.TrickplayInfoDto, error) {
	info := dto.TrickplayInfoDto{Width: width, Interval: o.Interval, TileWidth: o.TileWidth, TileHeight: o.TileHeight, ThumbnailCount: len(images)}
	if len(images) == 0 {
		return info, errors.New("keine Einzelbilder für die Vorschau")
	}
	if o.TileWidth <= 0 || o.TileHeight <= 0 || o.Interval <= 0 {
		return info, errors.New("ungültige Einstellungen für die Vorschau")
	}
	slices.Sort(images)
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return info, err
	}
	work, err := os.MkdirTemp(parent, ".tmp-*")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(work)
	quality := o.JpegQuality
	if quality <= 0 {
		quality = 90
	}
	n := 0
	for part := range slices.Chunk(images, o.TileWidth*o.TileHeight) {
		if err := ctx.Err(); err != nil {
			return info, err
		}
		path := filepath.Join(work, strconv.Itoa(n)+".jpg")
		if info.Height, err = writeTile(path, part, info, min(quality, 100)); err != nil {
			return info, err
		}
		info.Bandwidth = max(info.Bandwidth, tileBandwidth(fileSize(path), info))
		n++
	}
	if err := os.Chmod(work, 0o755); err != nil {
		return info, err
	}
	if err := os.RemoveAll(target); err != nil {
		return info, err
	}
	return info, os.Rename(work, target)
}

func writeTile(path string, images []string, info dto.TrickplayInfoDto, quality int) (int, error) {
	var grid *image.RGBA
	height := info.Height
	for i, name := range images {
		img, err := readFrame(name, info.Width, height)
		if err != nil {
			return 0, err
		}
		if grid == nil {
			height = img.Bounds().Dy()
			w, h := info.Width*info.TileWidth, height*info.TileHeight
			if w > maxTilePixels || h > maxTilePixels {
				return 0, fmt.Errorf("Kachel mit %dx%d Pixeln ist zu groß", w, h)
			}
			grid = image.NewRGBA(image.Rect(0, 0, w, h))
			draw.Draw(grid, grid.Bounds(), image.Black, image.Point{}, draw.Src)
		}
		at := image.Pt(i%info.TileWidth*info.Width, i/info.TileWidth*height)
		draw.Draw(grid, image.Rectangle{Min: at, Max: at.Add(img.Bounds().Size())}, img, img.Bounds().Min, draw.Src)
	}
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	err = jpeg.Encode(f, grid, &jpeg.Options{Quality: quality})
	return height, errors.Join(err, f.Close())
}

func readFrame(name string, width, height int) (image.Image, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c, err := jpeg.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("Einzelbild nicht lesbar: %w", err)
	}
	if c.Width != width || height > 0 && c.Height != height {
		return nil, fmt.Errorf("Einzelbild hat %dx%d Pixel, erwartet %dx%d", c.Width, c.Height, width, height)
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	return jpeg.Decode(f)
}

// tileBandwidth ist die Bitrate, die das Laden einer Kachel während ihrer Abspielzeit bedeutet.
func tileBandwidth(size int64, info dto.TrickplayInfoDto) int {
	return int(math.Ceil(float64(size) * 8 * 1000 / float64(info.TileWidth*info.TileHeight*info.Interval)))
}

var trickplayFolderName = regexp.MustCompile(`^(\d{1,5}) - (\d{1,3})x(\d{1,3})$`)

// FindTrickplay liest vorhandene Kacheln aus einem Ordner ein, auch von Hand abgelegte mit anderen Maßen. Anzahl und Abstand der Bilder
// stehen nirgends; sie werden aus Kachelzahl und Laufzeit geschätzt.
func FindTrickplay(folder string, interval int, runtimeTicks int64) ([]dto.TrickplayInfoDto, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []dto.TrickplayInfoDto
	for _, e := range entries {
		m := trickplayFolderName.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		var info dto.TrickplayInfoDto
		info.Width, _ = strconv.Atoi(m[1])
		info.TileWidth, _ = strconv.Atoi(m[2])
		info.TileHeight, _ = strconv.Atoi(m[3])
		tiles, err := listJPEG(filepath.Join(folder, e.Name()))
		if err != nil || len(tiles) == 0 || info.Width == 0 || info.TileWidth*info.TileHeight == 0 {
			continue
		}
		info.Interval, info.ThumbnailCount = guessTrickplay(len(tiles), info.TileWidth*info.TileHeight, interval, runtimeTicks)
		size, err := jpegSize(tiles[0])
		if err != nil {
			continue
		}
		info.Height = max(1, (size.Y+info.TileHeight-1)/info.TileHeight)
		for _, t := range tiles {
			info.Bandwidth = max(info.Bandwidth, tileBandwidth(fileSize(t), info))
		}
		out = append(out, info)
	}
	return out, nil
}

func guessTrickplay(tiles, perTile, configured int, runtimeTicks int64) (interval, count int) {
	most := tiles * perTile
	least := 1
	if tiles > 1 {
		least = (tiles-1)*perTile + 1
	}
	if runtimeTicks <= 0 {
		return max(minTrickplayInterval, configured), most
	}
	ms := float64(runtimeTicks / dto.TicksPerMillisecond)
	low := max(minTrickplayInterval, int(math.Ceil(ms/float64(most))))
	high := max(low, int(math.Floor(ms/float64(least))))
	interval = configured
	if interval < low || interval > high {
		middle := math.RoundToEven(float64(low+high)/2/1000) * 1000
		interval = min(max(int(middle), low), high)
	}
	return interval, min(max(int(math.RoundToEven(ms/float64(interval))), least), most)
}

func jpegSize(path string) (image.Point, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Point{}, err
	}
	defer f.Close()
	c, err := jpeg.DecodeConfig(f)
	return image.Pt(c.Width, c.Height), err
}

// listJPEG nennt die .jpg-Dateien eines Ordners nach Namen sortiert.
func listJPEG(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if !e.IsDir() && hasSuffixFold(e.Name(), ".jpg") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, err
}

// TrickplayPlaylist baut die HLS-Liste mit EXT-X-TILES; „“, wenn es keine Bilder gibt.
func TrickplayPlaylist(info dto.TrickplayInfoDto, sourceID dto.ID, token string) string {
	perTile := info.TileWidth * info.TileHeight
	if info.ThumbnailCount <= 0 || perTile <= 0 {
		return ""
	}
	decimal := func(f float64) string { return strconv.FormatFloat(math.Round(f*1000)/1000, 'f', -1, 64) }
	seconds := float64(info.Interval) / 1000
	tiles := (info.ThumbnailCount + perTile - 1) / perTile
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-TARGETDURATION:%d\n#EXT-X-VERSION:7\n#EXT-X-MEDIA-SEQUENCE:1\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-IMAGES-ONLY\n", tiles)
	for i := range tiles {
		n := min(perTile, info.ThumbnailCount-i*perTile)
		fmt.Fprintf(&b, "#EXTINF:%s,\n#EXT-X-TILES:RESOLUTION=%dx%d,LAYOUT=%dx%d,DURATION=%s\n%d.jpg?MediaSourceId=%s&ApiKey=%s\n",
			decimal(seconds*float64(n)), info.Width, info.Height, info.TileWidth, info.TileHeight, decimal(seconds), i, sourceID, url.QueryEscape(token))
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}
