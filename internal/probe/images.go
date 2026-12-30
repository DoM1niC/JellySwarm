package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	sdrImageTimeout = 10 * time.Second
	hdrImageTimeout = 20 * time.Second
	maxImageBytes   = 64 << 20
)

// ImageRequest beschreibt ein Einzelbild. Von Source zählen Path, Protocol, VideoType, IsoType und Container.
type ImageRequest struct {
	Source    *dto.MediaSourceInfo
	Stream    *dto.MediaStream // Bildspur; bestimmt Entflechtung und Tonemapping, darf fehlen
	MapIndex  *int             // Spurnummer für eingebettete Bilder, sonst wählt ffmpeg
	Audio     bool             // Titelbild einer Musikdatei
	Offset    *time.Duration
	Extension string // Ausgabeformat, „.jpg“ wenn leer
}

var imageExtension = regexp.MustCompile(`^\.(jpe?g|png|webp|gif|bmp|tiff?|avif)$`)

// ExtractImage liefert ein Einzelbild als Datei-Inhalt. Zuerst wird in der Nähe das aussagekräftigste Bild gesucht, bei einem
// Fehlschlag genau das Bild an der Stelle genommen.
func (s *Service) ExtractImage(ctx context.Context, r ImageRequest) ([]byte, error) {
	if r.Source == nil || r.Source.Path == "" {
		return nil, errors.New("Pfad fehlt")
	}
	if r.Extension == "" {
		r.Extension = ".jpg"
	}
	if !imageExtension.MatchString(strings.ToLower(r.Extension)) {
		return nil, fmt.Errorf("%w: Bildformat", ErrUnsupported)
	}
	input, err := InputPath(r.Source)
	if err != nil {
		return nil, err
	}
	if !r.Audio {
		img, err := s.extractImage(ctx, r, input, true)
		if err == nil || ctx.Err() != nil {
			return img, err
		}
		s.log.Warn("Einzelbild über Schlüsselbild fehlgeschlagen, zweiter Versuch auf üblichem Weg", "datei", redact([]string{r.Source.Path})[0], "fehler", err)
	}
	return s.extractImage(ctx, r, input, false)
}

func (s *Service) extractImage(ctx context.Context, r ImageRequest, input string, iframe bool) ([]byte, error) {
	dir, err := s.tempDir("bild-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "bild"+strings.ToLower(r.Extension))
	args, hdr := s.imageArguments(r, input, out, iframe)
	timeout := s.cfg.ImageTimeout
	if timeout <= 0 {
		timeout = sdrImageTimeout
		if hdr {
			timeout = hdrImageTimeout
		}
	}
	if err := s.images.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer s.images.Release(1)
	if _, err := run(ctx, s.log, command{tool: s.cfg.FFmpegPath, args: args, timeout: timeout, maxOut: maxStderr, quiet: true}); err != nil {
		return nil, err
	}
	limit := s.cfg.AllowedImageBytes
	if limit <= 0 {
		limit = maxImageBytes
	}
	switch size := fileSize(out); {
	case size == 0:
		return nil, errors.New("ffmpeg lieferte kein Bild")
	case size > limit:
		return nil, ErrOutputLimit
	}
	return os.ReadFile(out)
}

// Filter für räumliche Aufnahmen: ein Auge ausschneiden, Seitenverhältnis herstellen, entstandene Ränder abschneiden.
const eyeTail = `setdar=dar=a,crop=min(iw\,ih*dar):min(ih\,iw/dar):(iw-min(iw\,iw*sar))/2:(ih - min (ih\,ih/sar))/2,setsar=sar=1`

func imageScaler(f *dto.Video3DFormat) string {
	switch dto.V(f) {
	case dto.Video3DFormatHalfSideBySide:
		return "crop=iw/2:ih:0:0,scale=(iw*2):ih," + eyeTail
	case dto.Video3DFormatFullSideBySide:
		return "crop=iw/2:ih:0:0," + eyeTail
	case dto.Video3DFormatHalfTopAndBottom:
		return "crop=iw:ih/2:0:0,scale=(iw*2):ih," + eyeTail
	case dto.Video3DFormatFullTopAndBottom:
		return "crop=iw:ih/2:0:0," + eyeTail
	}
	return "scale=round(iw*sar/2)*2:round(ih/2)*2"
}

var imageSizes = map[dto.ImageResolution]string{
	dto.ImageResolutionP144: "256x144", dto.ImageResolutionP240: "426x240", dto.ImageResolutionP360: "640x360",
	dto.ImageResolutionP480: "854x480", dto.ImageResolutionP720: "1280x720", dto.ImageResolutionP1080: "1920x1080",
	dto.ImageResolutionP1440: "2560x1440", dto.ImageResolutionP2160: "3840x2160",
}

func (s *Service) supportsFilter(name string) bool {
	c := s.Capabilities()
	return c != nil && c.SupportsFilter(name)
}

// videoSync liefert -fps_mode bzw. vor ffmpeg 5.1 -vsync.
func (s *Service) videoSync(mode, legacy string) []string {
	if c := s.Capabilities(); c != nil && len(c.Version) > 0 && !c.Version.AtLeast(5, 1) {
		return []string{"-vsync", legacy}
	}
	return []string{"-fps_mode", mode}
}

func (s *Service) imageArguments(r ImageRequest, input, out string, iframe bool) (args []string, hdr bool) {
	var filters []string
	if r.Stream != nil && r.Stream.IsInterlaced {
		filters = append(filters, "bwdif=0:-1:0")
	}
	filters = append(filters, imageScaler(r.Source.Video3DFormat))
	container := r.Source.Container
	if iframe && !s.cfg.ImageTradeoff && !strings.EqualFold(container, "wtv") {
		filters = append(filters, "thumbnail=n=24")
	}
	// Tonemapping erst nach der Auswahl, dann läuft es nur für ein Bild.
	if r.Stream != nil {
		if rng, kind := VideoColorRange(r.Stream); rng == dto.VideoRangeHDR {
			dovi := kind == dto.VideoRangeTypeDOVI
			if s.supportsFilter("tonemapx") {
				peak := "100"
				if dovi {
					peak = "400"
				}
				hdr = true
				filters = append(filters, "tonemapx=tonemap=bt2390:desat=0:peak="+peak+":t=bt709:m=bt709:p=bt709:format=yuv420p:range=full")
			} else if s.supportsFilter("zscale") && !dovi {
				hdr = true
				filters = append(filters, "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0:peak=100,zscale=t=bt709:m=bt709:out_range=full,format=yuv420p")
			}
		}
	}
	args = []string{"-nostdin"}
	if f := inputFormat(container); f != "" {
		args = append(args, "-f", f)
	}
	// Bei mpegts springt ffmpeg nicht auf Schlüsselbilder; ohne diese Angabe käme ein kaputtes Bild heraus.
	if iframe && (s.cfg.ImageTradeoff || r.Offset != nil && strings.EqualFold(container, "mpegts")) {
		args = append(args, "-skip_frame", "nokey")
	}
	if r.Offset != nil {
		args = append(args, "-ss", timeParameter(*r.Offset))
	}
	args = append(args, "-i", input)
	if r.MapIndex != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(*r.MapIndex))
	}
	args = append(args, "-threads", strconv.Itoa(s.threads()), "-v", "error", "-vframes", "1", "-vf", strings.Join(filters, ","))
	if size := imageSizes[s.cfg.ChapterImageResolution]; size != "" && !r.Audio {
		args = append(args, "-s", size)
	}
	args = append(args, s.videoSync("auto", "-1")...)
	return append(args, "-f", "image2", "-update", "1", out), hdr
}

// timeParameter schreibt eine Position als hh:mm:ss.fff.
func timeParameter(d time.Duration) string {
	ms := max(0, d.Milliseconds())
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000)
}

var containerName = regexp.MustCompile(`^[a-zA-Z0-9\-._,|]{1,40}$`)

// inputFormat übersetzt den Container in den Namen des ffmpeg-Demuxers; „“ = ffmpeg soll selbst erkennen.
func inputFormat(container string) string {
	if !containerName.MatchString(container) {
		return ""
	}
	c, _ := replaceFold(container, "mkv", "matroska")
	switch strings.ToLower(c) {
	case "ts":
		return "mpegts"
	case "m2ts", "wmv", "mts", "vob", "mpg", "mpeg", "rec", "dvr-ms", "ogm", "divx", "tp", "rmvb", "rtp", "m4v", "strm", "iso":
		return ""
	}
	return c
}
