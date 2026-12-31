// Package store bildet die Jellyfin-Datenbank ab: dieselben Tabellen, dieselben IDs, dieselben Werte.
package store

import (
	"encoding/json"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Kind ist die Art eines Eintrags (BaseItemKind der API).
type Kind = dto.BaseItemKind

// typeNames ordnet jeder Art den .NET-Typnamen zu, der in der Spalte Type steht und in die ID eingeht.
var typeNames = map[Kind]string{
	dto.BaseItemKindAggregateFolder:  "MediaBrowser.Controller.Entities.AggregateFolder",
	dto.BaseItemKindAudio:            "MediaBrowser.Controller.Entities.Audio.Audio",
	dto.BaseItemKindAudioBook:        "MediaBrowser.Controller.Entities.AudioBook",
	dto.BaseItemKindBasePluginFolder: "MediaBrowser.Controller.Entities.BasePluginFolder",
	dto.BaseItemKindBook:             "MediaBrowser.Controller.Entities.Book",
	dto.BaseItemKindBoxSet:           "MediaBrowser.Controller.Entities.Movies.BoxSet",
	dto.BaseItemKindChannel:          "MediaBrowser.Controller.Channels.Channel",
	dto.BaseItemKindCollectionFolder: "MediaBrowser.Controller.Entities.CollectionFolder",
	dto.BaseItemKindEpisode:          "MediaBrowser.Controller.Entities.TV.Episode",
	dto.BaseItemKindFolder:           "MediaBrowser.Controller.Entities.Folder",
	dto.BaseItemKindGenre:            "MediaBrowser.Controller.Entities.Genre",
	dto.BaseItemKindLiveTvChannel:    "MediaBrowser.Controller.LiveTv.LiveTvChannel",
	dto.BaseItemKindLiveTvProgram:    "MediaBrowser.Controller.LiveTv.LiveTvProgram",
	dto.BaseItemKindMovie:            "MediaBrowser.Controller.Entities.Movies.Movie",
	dto.BaseItemKindMusicAlbum:       "MediaBrowser.Controller.Entities.Audio.MusicAlbum",
	dto.BaseItemKindMusicArtist:      "MediaBrowser.Controller.Entities.Audio.MusicArtist",
	dto.BaseItemKindMusicGenre:       "MediaBrowser.Controller.Entities.Audio.MusicGenre",
	dto.BaseItemKindMusicVideo:       "MediaBrowser.Controller.Entities.MusicVideo",
	dto.BaseItemKindPerson:           "MediaBrowser.Controller.Entities.Person",
	dto.BaseItemKindPhoto:            "MediaBrowser.Controller.Entities.Photo",
	dto.BaseItemKindPhotoAlbum:       "MediaBrowser.Controller.Entities.PhotoAlbum",
	dto.BaseItemKindPlaylist:         "MediaBrowser.Controller.Playlists.Playlist",
	dto.BaseItemKindPlaylistsFolder:  "Emby.Server.Implementations.Playlists.PlaylistsFolder",
	dto.BaseItemKindSeason:           "MediaBrowser.Controller.Entities.TV.Season",
	dto.BaseItemKindSeries:           "MediaBrowser.Controller.Entities.TV.Series",
	dto.BaseItemKindStudio:           "MediaBrowser.Controller.Entities.Studio",
	dto.BaseItemKindTrailer:          "MediaBrowser.Controller.Entities.Trailer",
	dto.BaseItemKindUserRootFolder:   "MediaBrowser.Controller.Entities.UserRootFolder",
	dto.BaseItemKindUserView:         "MediaBrowser.Controller.Entities.UserView",
	dto.BaseItemKindVideo:            "MediaBrowser.Controller.Entities.Video",
	dto.BaseItemKindYear:             "MediaBrowser.Controller.Entities.Year",
}

var kindByType = func() map[string]Kind {
	m := make(map[string]Kind, len(typeNames))
	for k, t := range typeNames {
		m[t] = k
	}
	return m
}()

// TypeName liefert den .NET-Typnamen einer Art.
func TypeName(k Kind) string { return typeNames[k] }

// KindOf liefert die Art zu einem .NET-Typnamen, leer bei unbekannten Typen.
func KindOf(typeName string) Kind { return kindByType[typeName] }

// Image ist ein Bild eines Eintrags (Tabelle BaseItemImageInfos).
type Image struct {
	Type         dto.ImageType
	Path         string // Datei oder http(s)-Adresse
	DateModified dto.Time
	Width        int
	Height       int
	BlurHash     string
}

// IsLocal meldet, ob das Bild als Datei vorliegt.
func (b Image) IsLocal() bool {
	return !strings.HasPrefix(b.Path, "http://") && !strings.HasPrefix(b.Path, "https://")
}

// Person ist eine Mitwirkung (Peoples + PeopleBaseItemMap).
type Person struct {
	ID        dto.ID // ID in Peoples, nicht die des Person-Eintrags
	Name      string
	Type      dto.PersonKind
	Role      string
	SortOrder *int
	// Nur beim Einlesen von Metadaten gefüllt:
	ProviderIDs map[string]string
	ImageURL    string
}

// Chapter ist ein Kapitel.
type Chapter struct {
	StartPositionTicks int64
	Name               string
	ImagePath          string
	ImageDateModified  dto.Time
}

// LinkType ist die Art einer Verknüpfung (Tabelle LinkedChildren).
type LinkType int

const (
	LinkManual                 LinkType = 0
	LinkShortcut               LinkType = 1
	LinkLocalAlternateVersion  LinkType = 2
	LinkLinkedAlternateVersion LinkType = 3
)

// Link verweist auf einen anderen Eintrag.
type Link struct {
	ItemID dto.ID
	Type   LinkType
}

// Trailer ist ein Verweis auf einen Trailer im Netz.
type Trailer struct {
	Url  string `json:"Url,omitempty"`
	Name string `json:"Name,omitempty"`
}

// Item ist eine Zeile aus BaseItems mit allem, was im Original in der JSON-Spalte Data steht.
type Item struct {
	ID                                         dto.ID
	Kind                                       Kind
	ParentID, TopParentID, OwnerID, ChannelID  dto.ID
	SeriesID, SeasonID, PrimaryVersionID       dto.ID
	Name, SortName, ForcedSortName, CleanName  string
	OriginalTitle, OriginalLanguage            string
	Path                                       string
	Overview, Tagline                          string
	OfficialRating, CustomRating               string
	InheritedParentalRating                    *int
	InheritedParentalSubRating                 *int
	CommunityRating, CriticRating              *float64
	Genres, Studios, Tags, ProductionLocations []string
	Artists, AlbumArtists                      []string
	Album                                      string
	IndexNumber, ParentIndexNumber             *int
	ProductionYear                             *int
	PremiereDate, EndDate, StartDate           dto.Time
	DateCreated, DateModified                  dto.Time
	DateLastRefreshed, DateLastSaved           dto.Time
	DateLastMediaAdded                         dto.Time
	RunTimeTicks                               *int64
	Size                                       *int64
	TotalBitrate                               *int
	Width, Height                              int
	MediaType                                  dto.MediaType
	ExtraType                                  *dto.ExtraType
	IsFolder, IsInMixedFolder                  bool
	IsLocked, IsVirtualItem                    bool
	IsMovie, IsSeries, IsRepeat                bool
	SeriesName, SeasonName                     string
	PresentationUniqueKey                      string
	SeriesPresentationUniqueKey                string
	PreferredMetadataLanguage                  string
	PreferredMetadataCountryCode               string
	ExternalID, ExternalSeriesID               string
	ExternalServiceID, EpisodeTitle, ShowID    string
	LUFS, NormalizationGain                    *float64
	UnratedType                                string

	// Nebentabellen
	ProviderIDs  map[string]string
	Images       []Image
	LockedFields []dto.MetadataField
	Links        []Link

	// Aus der JSON-Spalte Data
	Data ItemData

	// Extra enthält Felder aus Data, die dieser Server nicht kennt; sie bleiben beim Speichern erhalten.
	Extra map[string]json.RawMessage
}

// ItemData sind die Felder der JSON-Spalte Data (Namen wie im Original).
type ItemData struct {
	// Video
	TmdbCollectionName      string            `json:"TmdbCollectionName,omitempty"`
	AdditionalParts         []string          `json:"AdditionalParts,omitzero"`
	LocalAlternateVersions  []string          `json:"LocalAlternateVersions,omitzero"`
	SubtitleFiles           []string          `json:"SubtitleFiles,omitzero"`
	AudioFiles              []string          `json:"AudioFiles,omitzero"`
	HasSubtitles            bool              `json:"HasSubtitles,omitempty"`
	IsPlaceHolder           bool              `json:"IsPlaceHolder,omitempty"`
	DefaultVideoStreamIndex *int              `json:"DefaultVideoStreamIndex,omitempty"`
	VideoType               dto.VideoType     `json:"VideoType,omitempty"`
	IsoType                 dto.IsoType       `json:"IsoType,omitempty"`
	Video3DFormat           dto.Video3DFormat `json:"Video3DFormat,omitempty"`
	Timestamp               string            `json:"Timestamp,omitempty"`
	AspectRatio             string            `json:"AspectRatio,omitempty"`
	Container               string            `json:"Container,omitempty"`
	IsShortcut              bool              `json:"IsShortcut,omitempty"`
	ShortcutPath            string            `json:"ShortcutPath,omitempty"`
	RemoteTrailers          []Trailer         `json:"RemoteTrailers,omitzero"`
	ExtraIds                []string          `json:"ExtraIds,omitzero"`
	// Serien
	AirDays      []string         `json:"AirDays,omitzero"`
	AirTime      string           `json:"AirTime,omitempty"`
	Status       dto.SeriesStatus `json:"Status,omitempty"`
	DisplayOrder string           `json:"DisplayOrder,omitempty"`
	// Folgen
	AirsBeforeSeasonNumber  *int `json:"AirsBeforeSeasonNumber,omitempty"`
	AirsAfterSeasonNumber   *int `json:"AirsAfterSeasonNumber,omitempty"`
	AirsBeforeEpisodeNumber *int `json:"AirsBeforeEpisodeNumber,omitempty"`
	IndexNumberEnd          *int `json:"IndexNumberEnd,omitempty"`
	// Ordner
	PhysicalLocationsList []string `json:"PhysicalLocationsList,omitzero"`
	PhysicalFolderIds     []dto.ID `json:"PhysicalFolderIds,omitzero"`
	CollectionType        string   `json:"CollectionType,omitempty"` // klein geschrieben: movies, tvshows, …
	IsRoot                bool     `json:"IsRoot,omitempty"`
	// UserView
	ViewType        string `json:"ViewType,omitempty"`
	DisplayParentId dto.ID `json:"DisplayParentId,omitzero"`
	UserId          dto.ID `json:"UserId,omitzero"`
	// Wiedergabelisten
	OwnerUserId       dto.ID          `json:"OwnerUserId,omitzero"`
	OpenAccess        bool            `json:"OpenAccess,omitempty"`
	Shares            []PlaylistShare `json:"Shares,omitzero"`
	PlaylistMediaType string          `json:"PlaylistMediaType,omitempty"`
	// Fotos
	CameraMake   string   `json:"CameraMake,omitempty"`
	CameraModel  string   `json:"CameraModel,omitempty"`
	Software     string   `json:"Software,omitempty"`
	ExposureTime *float64 `json:"ExposureTime,omitempty"`
	FocalLength  *float64 `json:"FocalLength,omitempty"`
	Aperture     *float64 `json:"Aperture,omitempty"`
	ShutterSpeed *float64 `json:"ShutterSpeed,omitempty"`
	Latitude     *float64 `json:"Latitude,omitempty"`
	Longitude    *float64 `json:"Longitude,omitempty"`
	Altitude     *float64 `json:"Altitude,omitempty"`
	Orientation  string   `json:"Orientation,omitempty"`
	IsoSpeed     *int     `json:"IsoSpeedRating,omitempty"`
	// Musik
	HasLyrics  bool     `json:"HasLyrics,omitempty"`
	LyricFiles []string `json:"LyricFiles,omitzero"`
	// Sender
	Number      string          `json:"Number,omitempty"`
	ChannelType dto.ChannelType `json:"ChannelType,omitempty"`
}

// PlaylistShare ist eine Freigabe einer Wiedergabeliste.
type PlaylistShare struct {
	UserId  dto.ID `json:"UserId"`
	CanEdit bool   `json:"CanEdit"`
}

// Is meldet, ob der Eintrag eine der genannten Arten hat.
func (i *Item) Is(kinds ...Kind) bool { return slices.Contains(kinds, i.Kind) }

// IsVideo meldet, ob der Eintrag im Original von Video erbt.
func (i *Item) IsVideo() bool {
	return i.Is(dto.BaseItemKindVideo, dto.BaseItemKindMovie, dto.BaseItemKindEpisode, dto.BaseItemKindTrailer, dto.BaseItemKindMusicVideo)
}

// IsAudio meldet, ob der Eintrag im Original von Audio erbt.
func (i *Item) IsAudio() bool { return i.Is(dto.BaseItemKindAudio, dto.BaseItemKindAudioBook) }

// IsLockedField meldet, ob ein Metadatenfeld gegen Überschreiben gesperrt ist.
func (i *Item) IsLockedField(f dto.MetadataField) bool { return slices.Contains(i.LockedFields, f) }

// Provider liest eine Anbieter-ID ohne Rücksicht auf Groß-/Kleinschreibung.
func (i *Item) Provider(name string) string {
	if v, ok := i.ProviderIDs[name]; ok {
		return v
	}
	for k, v := range i.ProviderIDs {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// SetProvider setzt oder löscht (leerer Wert) eine Anbieter-ID.
func (i *Item) SetProvider(name, value string) {
	for k := range i.ProviderIDs {
		if strings.EqualFold(k, name) {
			delete(i.ProviderIDs, k)
		}
	}
	if value = strings.TrimSpace(value); value == "" {
		return
	}
	if i.ProviderIDs == nil {
		i.ProviderIDs = map[string]string{}
	}
	i.ProviderIDs[name] = value
}

// ImagesOf liefert alle Bilder einer Art in ihrer Reihenfolge.
func (i *Item) ImagesOf(t dto.ImageType) []Image {
	var l []Image
	for _, b := range i.Images {
		if b.Type == t {
			l = append(l, b)
		}
	}
	return l
}

// Image liefert das n-te Bild einer Art oder nil.
func (i *Item) Image(t dto.ImageType, n int) *Image {
	for x := range i.Images {
		if i.Images[x].Type == t {
			if n == 0 {
				return &i.Images[x]
			}
			n--
		}
	}
	return nil
}

// SetImage ersetzt das Bild einer Art; bei Backdrop wird angehängt.
func (i *Item) SetImage(b Image) {
	if b.Type != dto.ImageTypeBackdrop {
		i.Images = slices.DeleteFunc(i.Images, func(x Image) bool { return x.Type == b.Type })
	}
	i.Images = append(i.Images, b)
}
