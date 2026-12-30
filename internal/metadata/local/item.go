package local

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// imageExts in der Reihenfolge, in der bei mehreren Treffern ausgewählt wird.
var imageExts = []string{".png", ".jpg", ".jpeg", ".webp", ".tbn", ".gif", ".svg"}

// IsImageFile meldet, ob der Name eine der Bildendungen des Originals trägt.
func IsImageFile(name string) bool { return imageExtIndex(name) >= 0 }

func imageExtIndex(name string) int {
	return slices.Index(imageExts, strings.ToLower(filepath.Ext(name)))
}

// isFile meldet, ob ein Pfad im Dateisystem liegt (PathProtocol im Original).
func isFile(path string) bool {
	if path == "" {
		return false
	}
	low := strings.ToLower(path[:min(len(path), 4)])
	for _, p := range []string{"rtsp", "rtmp", "http", "rtp", "ftp", "udp"} {
		if strings.HasPrefix(low, p) {
			return false
		}
	}
	return true
}

func hasDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func changeExt(path, ext string) string { return strings.TrimSuffix(path, filepath.Ext(path)) + ext }

func stem(path string) string { return changeExt(filepath.Base(path), "") }

// ContainingFolder ist der Ordner, in dem Bilder und NFO-Dateien zu einem Eintrag liegen.
func ContainingFolder(it *store.Item) string {
	switch {
	case it.Path == "":
		return ""
	case it.IsVideo():
		disc := it.Data.VideoType == dto.VideoTypeBluRay || it.Data.VideoType == dto.VideoTypeDvd
		if len(it.Data.AdditionalParts) == 0 && disc && !it.Data.IsPlaceHolder {
			return it.Path
		}
	case it.Kind == kPlaylist:
		if !isPlaylistFile(it.Path) {
			return it.Path
		}
	case it.IsFolder || it.Is(kSeries, kSeason, kMusicAlbum, kMusicArtist, kBoxSet, kPerson, dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre,
		dto.BaseItemKindStudio, dto.BaseItemKindYear, dto.BaseItemKindLiveTvProgram, dto.BaseItemKindCollectionFolder, dto.BaseItemKindPhotoAlbum):
		return it.Path
	}
	return filepath.Dir(it.Path)
}

// isPlaylistFile unterscheidet eine Datei (m3u, …) von einem Ordner mit Punkt im Namen.
func isPlaylistFile(path string) bool { return filepath.Ext(path) != "" && !hasDir(path) }

func fileStem(it *store.Item) string {
	if !isFile(it.Path) {
		return ""
	}
	if it.IsVideo() && (it.Data.VideoType == dto.VideoTypeBluRay || it.Data.VideoType == dto.VideoTypeDvd) {
		return filepath.Base(it.Path)
	}
	return stem(it.Path)
}

// SupportsLocalMetadata meldet, ob zu einem Eintrag Dateien neben dem Medium gelesen und geschrieben werden dürfen.
func SupportsLocalMetadata(it *store.Item) bool {
	return it.ChannelID.IsEmpty() && it.Kind != kPhoto && isFile(it.Path)
}

// SavesLocally verknüpft die Bibliotheksoption SaveLocalMetadata mit den Arten, deren Ordner dem Server selbst gehört.
func SavesLocally(it *store.Item, libraryOption bool) bool {
	if _, _, remote := it.Remote(); remote { // sein Ordner liegt auf einem anderen Server
		return false
	}
	if it.Is(kPerson, dto.BaseItemKindGenre, dto.BaseItemKindMusicGenre, dto.BaseItemKindYear, dto.BaseItemKindStudio,
		dto.BaseItemKindBasePluginFolder, dto.BaseItemKindPlaylistsFolder, dto.BaseItemKindUserView, dto.BaseItemKindCollectionFolder,
		kBoxSet, kPlaylist) || it.Kind == kMusicArtist && it.ParentID.IsEmpty() {
		return true
	}
	return it.ChannelID.IsEmpty() && libraryOption
}

// InternalMetadataPath ist der Ordner eines Eintrags unter <programdata>/metadata (base).
func InternalMetadataPath(base string, it *store.Item) string {
	id := it.ID.String()
	switch {
	case it.Kind == dto.BaseItemKindLiveTvChannel:
		return filepath.Join(base, "livetv", id, "metadata")
	case it.Kind == dto.BaseItemKindLiveTvProgram:
		return filepath.Join(base, "livetv", id)
	case it.Kind == dto.BaseItemKindChannel:
		return filepath.Join(base, "channels", id, "metadata")
	case !it.ChannelID.IsEmpty():
		return filepath.Join(base, "channels", it.ChannelID.String(), id)
	}
	return filepath.Join(base, "library", id[:2], id)
}

// File ist ein Eintrag einer Ordnerliste.
type File struct {
	Path     string
	Size     int64
	IsDir    bool
	Modified time.Time
}

// Lister liefert den Inhalt eines Ordners. Beim Durchsuchen einer Bibliothek lohnt sich eine Fassung mit Zwischenspeicher.
type Lister func(dir string) ([]File, error)

// ListDir liest einen Ordner von der Platte. Verweise werden aufgelöst.
func ListDir(dir string) ([]File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	l := make([]File, 0, len(entries))
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		l = append(l, File{Path: path, Size: st.Size(), IsDir: st.IsDir(), Modified: st.ModTime()})
	}
	return l, nil
}
