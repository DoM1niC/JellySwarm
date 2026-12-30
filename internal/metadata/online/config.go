// Package online holt Metadaten und Bilder aus dem Netz: TheMovieDb, OMDb, TheTVDB, TVmaze, AniList, Fanart,
// MusicBrainz, TheAudioDB und die Studio-Bilder. Namen und IDs entsprechen Jellyfin 12.4 bzw. den jeweiligen Plugins.
package online

import (
	"context"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/metadata"
)

// Vorgaben aus dem offenen Quelltext von Jellyfin bzw. der Plugins (tvdb, fanart).
const (
	defaultTMDbKey    = "4219e299c89411838049ab0dab19ebd5"
	defaultOMDbKey    = "2c9d9507"
	defaultTVDBKey    = "7f7eed88-2530-4f84-8ee7-f154471b8f87"
	defaultFanartKey  = "184e1a2b1fe3b94935365411f919f638"
	defaultAudioDBKey = "195003"

	defaultUserAgent = "MediaServer/1.0"
	defaultMBServer  = "https://musicbrainz.org"
	defaultStudios   = "https://raw.githubusercontent.com/jellyfin/emby-artwork/master/studios"
)

// Config stellt die Anbieter ein; der Nullwert ist benutzbar.
type Config struct {
	CacheDir  string       // Cache-Ordner des Servers; leer = nur im Arbeitsspeicher
	UserAgent string       // MusicBrainz verlangt einen aussagekräftigen Namen, am besten mit Kontaktadresse
	Client    *http.Client // leer = eigener mit Zeitlimit
	Logger    *slog.Logger

	TMDb        TMDbConfig
	OMDb        OMDbConfig
	TVDB        TVDBConfig
	Fanart      FanartConfig
	MusicBrainz MusicBrainzConfig
	AudioDB     AudioDBConfig
	StudioURL   string // Ablage der Studio-Bilder

	base    map[string]string // andere Adressen (Tests)
	backoff time.Duration     // kürzeste Wartezeit vor einer Wiederholung, dann auch ohne Ratenbegrenzung (Tests)
}

// TMDbConfig entspricht den Einstellungen des TMDb-Plugins.
type TMDbConfig struct {
	APIKey                               string
	IncludeAdult                         bool
	ExcludeTagsMovies, ExcludeTagsSeries bool
	ImportSeasonName                     bool
	MaxCast, MaxCrew                     int // 0 = 15
	HideMissingCast, HideMissingCrew     bool
	PosterSize, BackdropSize, LogoSize   string // leer = original
	ProfileSize, StillSize               string
}

// OMDbConfig entspricht den Einstellungen des OMDb-Plugins.
type OMDbConfig struct {
	APIKey      string
	CastAndCrew bool
}

// TVDBConfig entspricht den Einstellungen des TheTVDB-Plugins.
type TVDBConfig struct {
	APIKey, PIN      string
	ImportSeasonName bool
}

// FanartConfig enthält den Projekt- und den persönlichen Schlüssel.
type FanartConfig struct{ APIKey, PersonalKey string }

// MusicBrainzConfig entspricht den Einstellungen des MusicBrainz-Plugins.
type MusicBrainzConfig struct {
	Server            string
	RateLimit         float64 // Sekunden zwischen zwei Anfragen; beim offiziellen Server mindestens 1
	ReplaceArtistName bool
}

// AudioDBConfig entspricht den Einstellungen des AudioDB-Plugins.
type AudioDBConfig struct {
	APIKey           string
	ReplaceAlbumName bool
}

// Set enthält alle Anbieter.
type Set struct {
	Metadata []metadata.Provider
	Images   []metadata.ImageProvider

	tmdb      *tmdb
	pictures  *http.Client // zum Laden der Bilder; nil = eigener, der nur öffentliche Adressen erreicht
	userAgent string
}

// Similar verweist auf einen ähnlichen Titel über dessen Anbieter-ID.
type Similar struct{ Provider, ID string }

// Similar liefert Empfehlungen zu einem Film oder einer Serie mit TMDb-ID, die besten zuerst.
// Bei einem Fehler kommt zurück, was bis dahin gefunden wurde.
func (s *Set) Similar(ctx context.Context, l metadata.Lookup, limit int) ([]Similar, error) {
	return s.tmdb.similar(ctx, l, limit)
}

// New richtet alle Anbieter ein; Anfragen gehen erst beim ersten Aufruf hinaus.
func New(cfg Config) *Set {
	or := func(v *string, d string) {
		if *v = strings.TrimSpace(*v); *v == "" {
			*v = d
		}
	}
	or(&cfg.UserAgent, defaultUserAgent)
	or(&cfg.TMDb.APIKey, defaultTMDbKey)
	or(&cfg.OMDb.APIKey, defaultOMDbKey)
	or(&cfg.TVDB.APIKey, defaultTVDBKey)
	or(&cfg.Fanart.APIKey, defaultFanartKey)
	or(&cfg.AudioDB.APIKey, defaultAudioDBKey)
	or(&cfg.MusicBrainz.Server, defaultMBServer)
	or(&cfg.StudioURL, defaultStudios)
	if cfg.TMDb.MaxCast <= 0 {
		cfg.TMDb.MaxCast = 15
	}
	if cfg.TMDb.MaxCrew <= 0 {
		cfg.TMDb.MaxCrew = 15
	}
	cfg.MusicBrainz.Server = strings.TrimRight(cfg.MusicBrainz.Server, "/")
	if r := &cfg.MusicBrainz.RateLimit; *r <= 0 || (*r < 1 && cfg.MusicBrainz.Server == defaultMBServer) {
		*r = 1
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	images := cfg.Client
	if cfg.Client == nil {
		cfg.Client = newHTTPClient()
	}
	dir := ""
	if cfg.CacheDir != "" {
		dir = filepath.Join(cfg.CacheDir, "metadata-online")
	}
	c := newCache(dir)

	// Anfragen je Zeitraum: bekannte Grenzen der Anbieter, sonst zurückhaltend geschätzt.
	src := func(name string, every time.Duration, burst int, secrets ...string) *source {
		s := &source{
			name: name, client: cfg.Client, userAgent: cfg.UserAgent, cache: c, log: cfg.Logger,
			limit: limiter{every: every, burst: burst}, retries: defaultRetries, minDelay: time.Second, maxDelay: 15 * time.Second,
		}
		if cfg.backoff > 0 {
			s.minDelay, s.limit.every = cfg.backoff, 0
		}
		for _, x := range secrets {
			if x != "" {
				s.secrets = append(s.secrets, x)
			}
		}
		return s
	}
	base := func(name, url string) string {
		if b, ok := cfg.base[name]; ok {
			return b
		}
		return url
	}
	mbEvery := time.Duration(cfg.MusicBrainz.RateLimit * float64(time.Second))

	tm := &tmdb{cfg: cfg.TMDb, base: base("tmdb", "https://api.themoviedb.org/3"),
		src: src("tmdb", 25*time.Millisecond, 40, cfg.TMDb.APIKey)}
	om := &omdb{cfg: cfg.OMDb, base: base("omdb", "https://www.omdbapi.com/"),
		src: src("omdb", 200*time.Millisecond, 5, cfg.OMDb.APIKey)}
	om.src.patience, om.src.retries = 8*time.Second, 1 // lässt Anfragen gern ganz hängen; für ein paar Wertungen soll kein Scan warten
	tv := &tvdb{cfg: cfg.TVDB, base: base("tvdb", "https://api4.thetvdb.com/v4"),
		src: src("tvdb", 50*time.Millisecond, 20, cfg.TVDB.APIKey, cfg.TVDB.PIN)}
	mz := &tvmaze{base: base("tvmaze", "https://api.tvmaze.com"), src: src("tvmaze", 500*time.Millisecond, 10)}
	al := &anilist{base: base("anilist", "https://graphql.anilist.co/"), src: src("anilist", 2*time.Second, 10)}
	al.src.maxDelay = 65 * time.Second // AniList sperrt nach zu vielen Anfragen eine Minute lang
	fa := &fanart{cfg: cfg.Fanart, base: base("fanart", "https://webservice.fanart.tv/v3.2"),
		src: src("fanart", 200*time.Millisecond, 5, cfg.Fanart.APIKey, cfg.Fanart.PersonalKey)}
	mb := &musicbrainz{cfg: cfg.MusicBrainz, base: base("musicbrainz", cfg.MusicBrainz.Server),
		src: src("musicbrainz", mbEvery, 1)}
	mb.src.retries = 5 // der offizielle Server ist oft für alle zugleich überlastet (503)
	ad := &audiodb{cfg: cfg.AudioDB, base: base("audiodb", "https://www.theaudiodb.com/api/v1/json"),
		src: src("audiodb", 500*time.Millisecond, 5, cfg.AudioDB.APIKey)}
	st := &studios{base: base("studios", strings.TrimRight(cfg.StudioURL, "/")), src: src("studios", 100*time.Millisecond, 5)}

	return &Set{
		Metadata: []metadata.Provider{tm, tv, om, mz, al, mb, ad},
		Images:   []metadata.ImageProvider{tm, tv, fa, mz, al, om, ad, st},
		tmdb:     tm, pictures: images, userAgent: cfg.UserAgent,
	}
}
