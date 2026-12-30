// Package metadata legt fest, wie Anbieter für Metadaten und Bilder aussehen. Die Anbieter selbst liegen
// in den Unterpaketen online (TMDb, OMDb, TheTVDB, …) und local (NFO, Bilddateien neben den Medien).
package metadata

import (
	"context"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Lookup beschreibt, was gesucht wird. Bei Staffeln und Folgen stehen die Angaben der Serie in Series*.
type Lookup struct {
	Kind        store.Kind
	Name        string // aus dem Dateinamen bereinigt
	Year        *int
	Path        string
	ProviderIDs map[string]string // bekannte IDs: Tmdb, Imdb, Tvdb, TvMaze, AniList, AniDB, MusicBrainz…
	Language    string            // z. B. de
	Country     string            // z. B. DE

	IndexNumber, ParentIndexNumber, IndexNumberEnd *int
	PremiereDate                                   dto.Time
	SeriesName                                     string
	SeriesProviderIDs                              map[string]string
	SeriesDisplayOrder                             string // aired, dvd, absolute, …

	Album, AlbumArtists []string // Musik
	IsAutomated         bool     // false bei der Suche „Identifizieren“ in der Oberfläche
}

// Result ist, was ein Anbieter gefunden hat. In Item sind nur die Felder gesetzt, die er kennt.
type Result struct {
	Item     *store.Item
	People   []store.Person
	Language string // Sprache, in der der Text wirklich vorlag
	Provider string
}

// RemoteImage ist ein Bild, das ein Anbieter kennt.
type RemoteImage struct {
	Provider   string
	URL        string
	ThumbURL   string
	Type       dto.ImageType
	Width      int
	Height     int
	Language   string // leer = ohne Text
	Rating     *float64
	VoteCount  *int
	RatingType dto.RatingType
}

// Provider liefert Metadaten aus dem Netz. Nicht gefunden ist kein Fehler: (nil, nil).
type Provider interface {
	Name() string // Name wie in den Bibliotheksoptionen des Originals, z. B. „TheMovieDb“
	Supports(k store.Kind) bool
	Metadata(ctx context.Context, l Lookup) (*Result, error)
	Search(ctx context.Context, l Lookup) ([]dto.RemoteSearchResult, error)
}

// ImageProvider liefert Bilder zu einem Eintrag mit bekannten Anbieter-IDs.
type ImageProvider interface {
	Name() string
	SupportsImages(k store.Kind) []dto.ImageType // leer = nicht unterstützt
	Images(ctx context.Context, l Lookup) ([]RemoteImage, error)
}
