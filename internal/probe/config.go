// Package probe liest Medien mit ffprobe/ffmpeg aus: Spuren, Kapitel und Tags, externe Untertitel- und Audiodateien,
// herausgelöste und umgewandelte Untertitel, Schriften, Einzelbilder, Trickplay-Kacheln und Schlüsselbilder.
// Vorbild sind MediaBrowser.MediaEncoding, MediaBrowser.Providers/MediaInfo und Jellyfin.MediaEncoding.Keyframes.
package probe

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"
	"golang.org/x/sync/singleflight"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Fehler, die Aufrufer unterscheiden müssen.
var (
	// ErrNoCache: Die Kennung der Medienquelle ist keine GUID (etwa Live-TV), dafür gibt es keinen Ablageort.
	ErrNoCache = errors.New("für diese Medienquelle gibt es keine Ablage")
	// ErrUnsupported: Das Format wird nicht unterstützt.
	ErrUnsupported = errors.New("nicht unterstütztes Format")
	// ErrNotFound: Spur oder Anhang gibt es nicht.
	ErrNotFound = errors.New("nicht gefunden")
)

// Config enthält Pfade und Grenzen. Nur FFmpegPath und FFprobePath sind Pflicht.
type Config struct {
	FFmpegPath  string
	FFprobePath string

	DataPath             string // darunter subtitles/ und attachments/
	TrickplayPath        string // im Original <DataPath>/trickplay
	InternalMetadataPath string // darunter library/… mit den Kapitelbildern
	TempPath             string // im Original <CachePath>/temp; leer = os.TempDir()

	Threads         int    // EncodingOptions.EncodingThreadCount: ≤ 0 überlässt es ffmpeg
	AnalyzeDuration string // FFmpeg:analyzeduration in µs, leer = Vorgabe von ffmpeg
	ProbeSize       string // FFmpeg:probesize, leer = Vorgabe von ffmpeg

	SubtitleTimeout        time.Duration       // EncodingOptions.SubtitleExtractionTimeoutMinutes, 0 = 30 min
	ImageTimeout           time.Duration       // 0 = 10 s, bei HDR 20 s
	ImageTradeoff          bool                // FFmpeg:imgExtractPerfTradeoff: nur Schlüsselbilder, keine Auswahl
	ChapterImageResolution dto.ImageResolution // MatchSource, wenn leer
	ParallelImages         int                 // gleichzeitige Einzelbilder, 0 = Anzahl Prozessoren

	AllowedImageBytes int64 // Grenze für ein Einzelbild, 0 = 64 MiB

	Texts  Texts
	Client *http.Client // für Untertitel unter einer http-Adresse; nil = nicht erlaubt
	Log    *slog.Logger
}

// Service bündelt alle Aufrufe von ffmpeg und ffprobe dieses Pakets. Er ist nebenläufig nutzbar.
type Service struct {
	cfg    Config
	log    *slog.Logger
	images *semaphore.Weighted
	heavy  *semaphore.Weighted // Prüfungen und Extraktionen
	texts  *semaphore.Weighted // Umwandlungen von Untertiteln
	flight singleflight.Group

	base  context.Context // endet mit Close
	close context.CancelFunc

	mu   sync.RWMutex
	caps *Capabilities
}

// New legt den Dienst an. caps darf nil sein (dann mit SetCapabilities nachreichen); ohne Fähigkeiten gelten vorsichtige Annahmen.
func New(cfg Config, caps *Capabilities) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	n := cfg.ParallelImages
	if n <= 0 {
		n = runtime.NumCPU()
	}
	base, stop := context.WithCancel(context.Background())
	return &Service{
		cfg: cfg, log: cfg.Log, caps: caps, base: base, close: stop,
		images: semaphore.NewWeighted(int64(n)),
		heavy:  semaphore.NewWeighted(int64(max(4, runtime.NumCPU()))),
		texts:  semaphore.NewWeighted(int64(min(8, max(2, runtime.NumCPU()/2)))),
	}
}

// Close bricht laufende zusammengefasste Arbeiten ab.
func (s *Service) Close() { s.close() }

// Capabilities liefert die zuletzt gesetzten Fähigkeiten, nil wenn noch nicht geprüft.
func (s *Service) Capabilities() *Capabilities {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.caps
}

// SetCapabilities übernimmt das Ergebnis von Validate.
func (s *Service) SetCapabilities(c *Capabilities) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.caps = c
}

func (s *Service) threads() int { return max(0, s.cfg.Threads) }

// Texts liefert die übersetzten Texte, mit denen der Dienst angelegt wurde.
func (s *Service) Texts() Texts { return s.cfg.Texts }
